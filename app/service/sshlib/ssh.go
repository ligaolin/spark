// Package sshlib builds SSH client configurations and manages host key
// verification against a persistent known_hosts file.
package sshlib

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"spark/app/service/settings"
	"spark/app/service/types"

	"github.com/wailsapp/wails/v3/pkg/application"
	xssh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// HostKeyUnknownError reports an unknown host key during connect.
type HostKeyUnknownError struct {
	Fingerprint string
}

func (e *HostKeyUnknownError) Error() string {
	return "HOSTKEY_UNKNOWN|" + e.Fingerprint
}

// HostKeyMismatchError reports a host key mismatch (possible MITM).
type HostKeyMismatchError struct {
	Fingerprint string
	Old         string
}

func (e *HostKeyMismatchError) Error() string {
	return "HOSTKEY_MISMATCH|" + e.Fingerprint + "|" + e.Old
}

// HostKeyRevokedError reports a revoked host key.
type HostKeyRevokedError struct {
	Fingerprint string
}

func (e *HostKeyRevokedError) Error() string {
	return "HOSTKEY_REVOKED|" + e.Fingerprint
}

// KnownHostsPath returns the path of the app's known_hosts file.
func KnownHostsPath() string {
	// On mobile the OS user-config/home dirs (e.g. /sdcard) are not writable;
	// use the app's private files directory instead.
	var dir string
	if mobile := application.Mobile.StoragePath(); mobile != "" {
		dir = mobile
	} else if d, err := os.UserConfigDir(); err == nil {
		dir = d
	} else {
		home, _ := os.UserHomeDir()
		dir = home
	}
	return filepath.Join(dir, "spark", "known_hosts")
}

// knownHostsMu 串行化 known_hosts 的读-改-写，避免多个标签/批量任务同时
// 信任或移除主机密钥时互相覆盖。
var knownHostsMu sync.Mutex

// writeKnownHostsAtomic 通过同目录临时文件 + Rename 原子替换 known_hosts，
// 避免写入中途崩溃/断电留下截断文件。
func writeKnownHostsAtomic(data []byte) error {
	p := KnownHostsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".known_hosts-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, p); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ensureKnownHostsFile creates the known_hosts file if missing.
func ensureKnownHostsFile() error {
	p := KnownHostsPath()
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// hostKeyCallback verifies the remote host key against known_hosts and maps
// verification failures to structured marker errors carrying the fingerprint.
func hostKeyCallback() (xssh.HostKeyCallback, error) {
	if err := ensureKnownHostsFile(); err != nil {
		return nil, err
	}
	cb, err := knownhosts.New(KnownHostsPath())
	if err != nil {
		return nil, err
	}
	return func(hostname string, remote net.Addr, key xssh.PublicKey) error {
		err := cb(hostname, remote, key)
		if err == nil {
			return nil
		}
		fp := xssh.FingerprintSHA256(key)
		var ke *knownhosts.KeyError
		if errors.As(err, &ke) {
			if len(ke.Want) == 0 {
				return &HostKeyUnknownError{Fingerprint: fp}
			}
			olds := make([]string, 0, len(ke.Want))
			for _, w := range ke.Want {
				olds = append(olds, xssh.FingerprintSHA256(w.Key))
			}
			return &HostKeyMismatchError{Fingerprint: fp, Old: strings.Join(olds, ",")}
		}
		var re *knownhosts.RevokedError
		if errors.As(err, &re) {
			return &HostKeyRevokedError{Fingerprint: fp}
		}
		return err
	}, nil
}

// AsHostKeyError converts a dial error into the structured host-key error
// (unknown / mismatch / revoked), or nil if the error is unrelated.
func AsHostKeyError(err error) error {
	var hu *HostKeyUnknownError
	if errors.As(err, &hu) {
		return hu
	}
	var hm *HostKeyMismatchError
	if errors.As(err, &hm) {
		return hm
	}
	var hr *HostKeyRevokedError
	if errors.As(err, &hr) {
		return hr
	}
	return nil
}

// applyLegacyAlgorithms 在用户开启「兼容旧版 SSH 算法」时，把已被现代默认列表
// 移除的旧算法追加到客户端配置里（现代算法仍排在前面，优先协商）。
// 默认关闭，不改变普通连接的安全策略。
func applyLegacyAlgorithms(cfg *xssh.ClientConfig) {
	if cfg == nil || settings.GetString(settings.KeySSHLegacyAlgorithms, "0") != "1" {
		return
	}
	sup := xssh.SupportedAlgorithms()
	ins := xssh.InsecureAlgorithms()
	appendAll := func(dst []string, extra ...[]string) []string {
		seen := make(map[string]bool, len(dst))
		for _, v := range dst {
			seen[v] = true
		}
		for _, list := range extra {
			for _, v := range list {
				if v != "" && !seen[v] {
					seen[v] = true
					dst = append(dst, v)
				}
			}
		}
		return dst
	}
	cfg.KeyExchanges = appendAll(cfg.KeyExchanges, sup.KeyExchanges, ins.KeyExchanges)
	cfg.Ciphers = appendAll(cfg.Ciphers, sup.Ciphers, ins.Ciphers)
	cfg.MACs = appendAll(cfg.MACs, sup.MACs, ins.MACs)
	// 注意：不要覆盖 HostKeyAlgorithms。x/crypto 的默认顺序（ECDSA/ED25519 优先于 RSA）
	// 与 known_hosts 中保存的常见密钥类型一致；强行按 SupportedAlgorithms 顺序排列会让
	// RSA 排在前面，服务器多密钥时协商出 known_hosts 里没有的密钥类型，导致本可连接的
	// 主机被误报 HOSTKEY_MISMATCH。默认列表本身已包含 ssh-rsa / ssh-dss 等旧主机密钥算法。
}

// buildAuthMethods assembles SSH auth methods from connection options.
// 返回的 closers 需在连接关闭时释放（如 SSH Agent 连接）。
func buildAuthMethods(opts types.ConnectOptions) ([]xssh.AuthMethod, []io.Closer, error) {
	if strings.TrimSpace(opts.Username) == "" {
		return nil, nil, errors.New("用户名不能为空")
	}

	var auths []xssh.AuthMethod
	var closers []io.Closer
	switch {
	case opts.UseKey:
		if strings.TrimSpace(opts.PrivateKey) == "" {
			return nil, closers, errors.New("私钥内容不能为空")
		}
		key, err := ParsePrivateKey(opts.PrivateKey, opts.Passphrase)
		if err != nil {
			return nil, closers, err
		}
		if strings.TrimSpace(opts.Certificate) != "" {
			cert, cerr := parseUserCertificate(opts.Certificate)
			if cerr != nil {
				return nil, closers, cerr
			}
			if !bytes.Equal(key.PublicKey().Marshal(), cert.Key.Marshal()) {
				return nil, closers, errors.New("SSH 证书与私钥不匹配")
			}
			certSigner, serr := xssh.NewCertSigner(cert, key)
			if serr != nil {
				return nil, closers, fmt.Errorf("创建证书签名器失败：%w", serr)
			}
			auths = append(auths, xssh.PublicKeys(certSigner))
		} else {
			auths = append(auths, xssh.PublicKeys(key))
		}
	case opts.UseAgent:
		method, closer, err := agentAuthMethod(opts.AgentSocket, opts.Certificate)
		if err != nil {
			return nil, closers, err
		}
		if closer != nil {
			closers = append(closers, closer)
		}
		auths = append(auths, method)
	}
	if opts.Password != "" {
		auths = append(auths, xssh.Password(opts.Password))
		// keyboard-interactive：部分服务器只开放该方式（如 PasswordAuthentication no），
		// 对非回显的密码类提示用已填密码作答；回显提示（如验证码）留空。
		pw := opts.Password
		auths = append(auths, xssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				if i < len(echos) && echos[i] {
					continue
				}
				answers[i] = pw
			}
			return answers, nil
		}))
	}
	if len(auths) == 0 {
		if strings.TrimSpace(opts.Certificate) != "" {
			return nil, closers, errors.New("使用 SSH 证书时需要同时提供对应私钥或 SSH Agent")
		}
		return nil, closers, errors.New("需要提供密码、私钥或 SSH Agent")
	}
	return auths, closers, nil
}

// Client wraps the final SSH client together with every jump-host client it
// was tunneled through. The embedded *xssh.Client exposes the usual SSH API;
// Close releases the target connection and all intermediate hops so no
// sockets leak when a jump chain is in use.
type Client struct {
	*xssh.Client
	hops    []*xssh.Client
	closers []io.Closer
}

// Close closes the target connection first, then the jump hosts from the
// innermost hop outwards, then any auxiliary connections (e.g. SSH Agent).
func (c *Client) Close() error {
	if c == nil || c.Client == nil {
		return nil
	}
	err := c.Client.Close()
	for i := len(c.hops) - 1; i >= 0; i-- {
		if c.hops[i] != nil {
			_ = c.hops[i].Close()
		}
	}
	for _, cl := range c.closers {
		if cl != nil {
			_ = cl.Close()
		}
	}
	return err
}

// Dial opens an SSH client connection to opts.Host, hopping through
// opts.Jump (outermost first) when a jump chain is configured. Every hop
// performs its own host key verification; a failure is reported with the
// hop's host in the message so the user knows which machine to trust.
func Dial(opts types.ConnectOptions) (*Client, error) {
	return dialWith(opts, nil)
}

// dialWith is Dial with an optional host key callback override (used by
// TestLogin to skip known_hosts verification on every hop).
func dialWith(opts types.ConnectOptions, hk xssh.HostKeyCallback) (*Client, error) {
	var allClosers []io.Closer
	build := func(o types.ConnectOptions) (*xssh.ClientConfig, error) {
		cfg, cs, err := buildClientConfigWith(o, hk)
		if err != nil {
			return nil, err
		}
		allClosers = append(allClosers, cs...)
		return cfg, nil
	}

	targetAddr := net.JoinHostPort(opts.Host, strconv.Itoa(normalizePort(opts.Port)))

	var cur *xssh.Client
	var hops []*xssh.Client
	closeAll := func() {
		for i := len(hops) - 1; i >= 0; i-- {
			if hops[i] != nil {
				_ = hops[i].Close()
			}
		}
		for _, c := range allClosers {
			if c != nil {
				_ = c.Close()
			}
		}
		allClosers = nil
	}
	for _, hop := range opts.Jump {
		hopAddr := net.JoinHostPort(hop.Host, strconv.Itoa(normalizePort(hop.Port)))
		cfg, err := build(hop)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("跳板机 %s 配置失败: %w", hop.Host, err)
		}
		if cur == nil {
			// 首个 TCP 连接按前置代理配置拨号；跳板机自身若配了代理优先用它的
			proxyOpts := opts
			if strings.TrimSpace(hop.ProxyType) != "" {
				proxyOpts = hop
			}
			conn, derr := dialTargetTCP(proxyOpts, hopAddr)
			if derr != nil {
				closeAll()
				return nil, fmt.Errorf("连接跳板机 %s 失败: %w", hop.Host, derr)
			}
			nc, chans, reqs, herr := xssh.NewClientConn(conn, hopAddr, cfg)
			if herr != nil {
				_ = conn.Close()
				closeAll()
				return nil, fmt.Errorf("跳板机 %s 认证失败: %w", hop.Host, herr)
			}
			cur = xssh.NewClient(nc, chans, reqs)
			hops = append(hops, cur)
			continue
		}
		conn, err := cur.Dial("tcp", hopAddr)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("经跳板机转发连接 %s 失败: %w", hop.Host, err)
		}
		nc, chans, reqs, err := xssh.NewClientConn(conn, hopAddr, cfg)
		if err != nil {
			_ = conn.Close()
			closeAll()
			return nil, fmt.Errorf("跳板机 %s 认证失败: %w", hop.Host, err)
		}
		cur = xssh.NewClient(nc, chans, reqs)
		hops = append(hops, cur)
	}

	cfg, err := build(opts)
	if err != nil {
		closeAll()
		return nil, err
	}
	if cur == nil {
		conn, derr := dialTargetTCP(opts, targetAddr)
		if derr != nil {
			closeAll()
			return nil, derr
		}
		nc, chans, reqs, herr := xssh.NewClientConn(conn, targetAddr, cfg)
		if herr != nil {
			_ = conn.Close()
			closeAll()
			return nil, herr
		}
		return &Client{Client: xssh.NewClient(nc, chans, reqs), closers: allClosers}, nil
	}
	conn, err := cur.Dial("tcp", targetAddr)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("经跳板机连接 %s 失败: %w", targetAddr, err)
	}
	nc, chans, reqs, err := xssh.NewClientConn(conn, targetAddr, cfg)
	if err != nil {
		_ = conn.Close()
		closeAll()
		return nil, err
	}
	return &Client{Client: xssh.NewClient(nc, chans, reqs), hops: hops, closers: allClosers}, nil
}

func normalizePort(port int) int {
	if port <= 0 || port > 65535 {
		return 22
	}
	return port
}

// buildClientConfigWith 构建客户端配置；hk 为 nil 时按 known_hosts 校验主机密钥。
func buildClientConfigWith(opts types.ConnectOptions, hk xssh.HostKeyCallback) (*xssh.ClientConfig, []io.Closer, error) {
	auths, closers, err := buildAuthMethods(opts)
	if err != nil {
		return nil, closers, err
	}
	if hk == nil {
		hk, err = hostKeyCallback()
		if err != nil {
			for _, c := range closers {
				if c != nil {
					_ = c.Close()
				}
			}
			return nil, nil, err
		}
	}
	cfg := &xssh.ClientConfig{
		User:            opts.Username,
		Auth:            auths,
		HostKeyCallback: hk,
		Timeout:         15 * time.Second,
	}
	applyLegacyAlgorithms(cfg)
	return cfg, closers, nil
}

// BuildClientConfig creates an SSH client config from connection options.
// 生产连接统一走 Dial（由 Client.Close 释放额外资源）；此函数主要供测试/探测使用。
func BuildClientConfig(opts types.ConnectOptions) (*xssh.ClientConfig, error) {
	cfg, _, err := buildClientConfigWith(opts, nil)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// TestLogin attempts a full SSH authentication against the host using the
// given credentials. Host keys are verified against known_hosts exactly like
// Dial (an unknown key returns the same structured HOSTKEY_* error so the
// caller can show the fingerprint and ask the user to trust it first), so a
// test can never leak the password to an unverified/impostor host.
func TestLogin(opts types.ConnectOptions) error {
	hk, err := hostKeyCallback()
	if err != nil {
		return err
	}
	client, err := dialWith(opts, hk)
	if err != nil {
		return err
	}
	_ = client.Close()
	return nil
}

// ParsePrivateKey parses a PEM-encoded private key, optionally protected by a passphrase.
func ParsePrivateKey(pem, passphrase string) (xssh.Signer, error) {
	keyBytes := []byte(pem)
	if passphrase != "" {
		return xssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(passphrase))
	}
	return xssh.ParsePrivateKey(keyBytes)
}

// ProbeHostKey connects to the host and returns its current public key,
// without performing user authentication.
func ProbeHostKey(host string, port int) (xssh.PublicKey, error) {
	if port <= 0 || port > 65535 {
		port = 22
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	var captured xssh.PublicKey
	config := &xssh.ClientConfig{
		User: "probe",
		Auth: []xssh.AuthMethod{xssh.Password("__spark_probe__")},
		HostKeyCallback: func(_ string, _ net.Addr, key xssh.PublicKey) error {
			captured = key
			return nil
		},
		Timeout: 10 * time.Second,
	}
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("连接 %s 失败: %w", addr, err)
	}
	defer conn.Close()
	sshConn, _, _, err := xssh.NewClientConn(conn, addr, config)
	if sshConn != nil {
		_ = sshConn.Close()
	}
	if captured == nil {
		if err == nil {
			return nil, errors.New("未能获取主机密钥")
		}
		return nil, fmt.Errorf("SSH 握手失败: %w", err)
	}
	return captured, nil
}

// hostAddr is a minimal net.Addr used when checking host keys without a
// live connection (knownhosts requires a non-nil remote address).
type hostAddr struct {
	host string
	port int
}

func (a hostAddr) Network() string { return "tcp" }
func (a hostAddr) String() string  { return net.JoinHostPort(a.host, strconv.Itoa(a.port)) }

// CheckHostKey returns "known"/"unknown"/"mismatch" for the host's current key.
func CheckHostKey(host string, port int, key xssh.PublicKey) (status string, oldFingerprint string, err error) {
	if err := ensureKnownHostsFile(); err != nil {
		return "", "", err
	}
	cb, err := knownhosts.New(KnownHostsPath())
	if err != nil {
		return "", "", err
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	err = cb(addr, hostAddr{host: host, port: port}, key)
	if err == nil {
		return "known", "", nil
	}
	var ke *knownhosts.KeyError
	if errors.As(err, &ke) {
		if len(ke.Want) == 0 {
			return "unknown", "", nil
		}
		olds := make([]string, 0, len(ke.Want))
		for _, w := range ke.Want {
			olds = append(olds, xssh.FingerprintSHA256(w.Key))
		}
		return "mismatch", strings.Join(olds, ","), nil
	}
	return "", "", err
}

// SaveHostKey writes the host key into known_hosts, replacing any existing
// entry for the same host (and same or different key).
func SaveHostKey(host string, port int, key xssh.PublicKey) error {
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	if err := ensureKnownHostsFile(); err != nil {
		return err
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	norm := knownhosts.Normalize(addr)
	newLine := knownhosts.Line([]string{addr}, key)

	data, err := os.ReadFile(KnownHostsPath())
	if err != nil {
		return err
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			out = append(out, line)
			continue
		}
		fields := strings.Fields(trimmed)
		keyIdx := -1
		for i, f := range fields {
			if isKeyType(f) {
				keyIdx = i
				break
			}
		}
		if keyIdx > 0 {
			hosts := strings.Split(fields[keyIdx-1], ",")
			matched := false
			for _, h := range hosts {
				if h == norm {
					matched = true
					break
				}
			}
			if matched {
				continue // 移除旧条目
			}
		}
		out = append(out, line)
	}
	out = append(out, newLine)
	result := strings.Join(out, "\n") + "\n"
	return writeKnownHostsAtomic([]byte(result))
}

// RemoveHostKey removes the known_hosts entry for the given host.
func RemoveHostKey(host string, port int) error {
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	if err := ensureKnownHostsFile(); err != nil {
		return err
	}
	norm := knownhosts.Normalize(net.JoinHostPort(host, strconv.Itoa(port)))
	data, err := os.ReadFile(KnownHostsPath())
	if err != nil {
		return err
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			out = append(out, line)
			continue
		}
		fields := strings.Fields(trimmed)
		keyIdx := -1
		for i, f := range fields {
			if isKeyType(f) {
				keyIdx = i
				break
			}
		}
		drop := false
		if keyIdx > 0 {
			for _, h := range strings.Split(fields[keyIdx-1], ",") {
				if h == norm {
					drop = true
					break
				}
			}
		}
		if !drop {
			out = append(out, line)
		}
	}
	return writeKnownHostsAtomic([]byte(strings.Join(out, "\n")))
}

// ListHostKeys parses known_hosts into structured entries for the management UI.
type HostKeyEntry struct {
	Host        string
	Port        int
	Fingerprint string
	KeyType     string
}

func ListHostKeys() ([]HostKeyEntry, error) {
	if err := ensureKnownHostsFile(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(KnownHostsPath())
	if err != nil {
		return nil, err
	}
	return parseKnownHostKeys(data), nil
}

// parseKnownHostKeys 解析 known_hosts 内容为结构化条目；畸形行直接跳过，不会 panic。
func parseKnownHostKeys(data []byte) []HostKeyEntry {
	var out []HostKeyEntry
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 3 {
			continue
		}
		if fields[0] == "@cert-authority" || fields[0] == "@revoked" {
			continue
		}
		keyIdx := -1
		for i, f := range fields {
			if isKeyType(f) {
				keyIdx = i
				break
			}
		}
		// keyIdx 必须大于 0：其前一个字段才是主机名模式，否则为畸形行。
		if keyIdx < 1 || keyIdx+1 >= len(fields) {
			continue
		}
		key, _, _, _, err := xssh.ParseAuthorizedKey([]byte(fields[keyIdx] + " " + fields[keyIdx+1]))
		if err != nil {
			continue
		}
		for _, h := range strings.Split(fields[keyIdx-1], ",") {
			host, port := splitKnownHost(h)
			out = append(out, HostKeyEntry{
				Host:        host,
				Port:        port,
				Fingerprint: xssh.FingerprintSHA256(key),
				KeyType:     key.Type(),
			})
		}
	}
	return out
}

func isKeyType(f string) bool {
	return strings.HasPrefix(f, "ssh-") ||
		strings.HasPrefix(f, "ecdsa-") ||
		strings.HasPrefix(f, "sk-")
}

// splitKnownHost parses "host" or "[host]:port" patterns from known_hosts.
func splitKnownHost(pattern string) (string, int) {
	if strings.HasPrefix(pattern, "[") {
		if idx := strings.Index(pattern, "]"); idx > 0 {
			host := pattern[1:idx]
			rest := pattern[idx+1:]
			if strings.HasPrefix(rest, ":") {
				if p, err := strconv.Atoi(strings.TrimPrefix(rest, ":")); err == nil {
					return host, p
				}
			}
			return host, 22
		}
	}
	return pattern, 22
}
