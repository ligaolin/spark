// Package sshtunnel 是 SSH 端口转发 / 动态代理的共享核心实现：
// 终端服务的会话隧道（local / remote / socks）与站点管理的本地端口转发
// 都复用这里，避免维护两套转发、半关闭与 SOCKS5 实现。
//
//   - local ：ssh -L <本机监听>:<远端目标>
//   - remote：ssh -R <远端监听>:<本机目标>
//   - socks ：ssh -D <本机监听>（SOCKS5 CONNECT）
package sshtunnel

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	xssh "golang.org/x/crypto/ssh"
)

// Kind 是隧道类型。
type Kind string

const (
	KindLocal  Kind = "local"
	KindRemote Kind = "remote"
	KindSocks  Kind = "socks"
)

const (
	// relayDrainTimeout 是一个方向结束后，等待另一个方向把剩余数据传完的最长时间。
	relayDrainTimeout = 60 * time.Second
)

// Tunnel 是一个已建立监听的 SSH 转发隧道。
type Tunnel struct {
	kind     Kind
	bindAddr string
	target   string
	client   *xssh.Client
	listener net.Listener

	socksUser string
	socksPass string

	mu           sync.Mutex
	closed       bool
	lastErr      string
	conns        map[net.Conn]struct{}
	onDead       func()
	onDeadCalled bool
}

// New 创建隧道并开始监听（local/socks 绑定本机，remote 在远端监听）。
func New(client *xssh.Client, kind Kind, bindAddr, target, socksUser, socksPass string) (*Tunnel, error) {
	if client == nil {
		return nil, errors.New("SSH 连接未就绪")
	}
	var ln net.Listener
	var err error
	if kind == KindRemote {
		ln, err = client.Listen("tcp", bindAddr)
	} else {
		ln, err = net.Listen("tcp", bindAddr)
	}
	if err != nil {
		return nil, err
	}
	return NewWithListener(client, kind, ln, target, socksUser, socksPass), nil
}

// NewWithListener 使用已创建好的监听器启动隧道（站点转发需要复用固定端口时使用）。
func NewWithListener(client *xssh.Client, kind Kind, ln net.Listener, target, socksUser, socksPass string) *Tunnel {
	t := &Tunnel{
		kind:      kind,
		bindAddr:  ln.Addr().String(),
		target:    target,
		client:    client,
		listener:  ln,
		socksUser: strings.TrimSpace(socksUser),
		socksPass: socksPass,
		conns:     make(map[net.Conn]struct{}),
	}
	go t.acceptLoop()
	return t
}

// Addr 返回监听地址（host:port）。
func (t *Tunnel) Addr() string { return t.bindAddr }

// Kind 返回隧道类型。
func (t *Tunnel) Kind() Kind { return t.kind }

// Target 返回目标 host:port。
func (t *Tunnel) Target() string { return t.target }

// SetOnTransportDead 设置 SSH 传输层断开时的回调（用于自动摘除隧道）。
func (t *Tunnel) SetOnTransportDead(fn func()) {
	t.mu.Lock()
	t.onDead = fn
	t.mu.Unlock()
}

// LastError 返回最近一次转发失败原因（空表示正常）。
func (t *Tunnel) LastError() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastErr
}

// Closed 返回隧道是否已关闭。
func (t *Tunnel) Closed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

func (t *Tunnel) setErr(msg string) {
	t.mu.Lock()
	t.lastErr = msg
	t.mu.Unlock()
}

func (t *Tunnel) clearErr() {
	t.mu.Lock()
	t.lastErr = ""
	t.mu.Unlock()
}

// Close 关闭监听与所有活动连接。可重复调用。
func (t *Tunnel) Close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	conns := make([]net.Conn, 0, len(t.conns))
	for c := range t.conns {
		conns = append(conns, c)
	}
	t.mu.Unlock()
	_ = t.listener.Close()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (t *Tunnel) track(c net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.conns[c] = struct{}{}
	return true
}

func (t *Tunnel) untrack(c net.Conn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
}

func (t *Tunnel) notifyTransportDead() {
	t.mu.Lock()
	fn := t.onDead
	if fn == nil || t.onDeadCalled {
		t.mu.Unlock()
		return
	}
	t.onDeadCalled = true
	t.mu.Unlock()
	go fn()
}

func (t *Tunnel) acceptLoop() {
	for {
		conn, err := t.listener.Accept()
		if err != nil {
			return
		}
		if !t.track(conn) {
			_ = conn.Close()
			return
		}
		go t.handle(conn)
	}
}

func (t *Tunnel) handle(conn net.Conn) {
	defer func() {
		t.untrack(conn)
		_ = conn.Close()
	}()

	switch t.kind {
	case KindSocks:
		t.handleSocks(conn)
	case KindRemote:
		// 远端收到的连接 → 本机目标
		local, err := net.Dial("tcp", t.target)
		if err != nil {
			t.setErr(fmt.Sprintf("连接本机目标 %s 失败：%v", t.target, err))
			return
		}
		defer local.Close()
		t.clearErr()
		Relay(conn, local)
	default: // local
		remote, err := t.client.Dial("tcp", t.target)
		if err != nil {
			t.setErr(fmt.Sprintf("连接远端目标 %s 失败：%v", t.target, err))
			if IsTransportDead(err) {
				t.notifyTransportDead()
			}
			return
		}
		defer remote.Close()
		t.clearErr()
		Relay(conn, remote)
	}
}

// Relay 双向拷贝两个连接。任一方向读到 EOF 时先半关闭对端写方向（把 EOF 传递
// 过去），再等另一个方向把剩余数据传完；只等一个方向就整体关闭会截断响应。
func Relay(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(b, a); CloseWrite(b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(a, b); CloseWrite(a); done <- struct{}{} }()
	<-done
	select {
	case <-done:
	case <-time.After(relayDrainTimeout):
	}
}

// CloseWrite 半关闭连接（只发 FIN，不再写）。不支持的连接类型退化为整体关闭。
func CloseWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// IsTransportDead 判断 Dial 报错是不是「SSH 连接已经没了」，
// 用来区分「目标服务没起来（隧道还能用）」和「隧道本身断了」。
func IsTransportDead(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, s := range []string{
		"use of closed network connection",
		"ssh: disconnect",
		"connection lost",
		"broken pipe",
		"eof",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// NormalizeTarget 规范化转发目标：必须是 host:port（裸端口按 127.0.0.1 处理）。
// 不校验会等到真正建连时才失败，而那时的错误只体现在某一次连接上，用户看不到。
func NormalizeTarget(target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", errors.New("地址不能为空")
	}
	// 允许只写端口：本机服务常见写法
	if p, err := strconv.Atoi(target); err == nil {
		if p < 1 || p > 65535 {
			return "", errors.New("端口超出范围（1-65535）")
		}
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(p)), nil
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return "", fmt.Errorf("格式应为 host:port（当前 %q）", target)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "", errors.New("缺少主机地址")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return "", fmt.Errorf("端口无效：%q", port)
	}
	return net.JoinHostPort(host, strconv.Itoa(p)), nil
}

// NormalizeBindAddr 规范化监听地址：空/纯端口补 127.0.0.1，host:port 校验合法性。
func NormalizeBindAddr(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "127.0.0.1:0", nil
	}
	if p, err := strconv.Atoi(addr); err == nil {
		if p < 0 || p > 65535 {
			return "", errors.New("端口超出范围（0-65535）")
		}
		return "127.0.0.1:" + addr, nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("监听地址格式应为 host:port（当前 %q）", addr)
	}
	if strings.TrimSpace(host) == "" {
		host = "127.0.0.1"
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 0 || p > 65535 {
		return "", fmt.Errorf("端口无效：%q", port)
	}
	return net.JoinHostPort(host, port), nil
}
