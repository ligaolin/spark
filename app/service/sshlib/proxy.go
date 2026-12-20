package sshlib

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"spark/app/service/types"
)

// dialTargetTCP 建立到 target 的 TCP 连接：配置了前置代理（SOCKS5 / HTTP
// CONNECT）时先与代理握手再经代理连接目标，否则直接拨号。
func dialTargetTCP(opts types.ConnectOptions, target string) (net.Conn, error) {
	proxyType := strings.ToLower(strings.TrimSpace(opts.ProxyType))
	if proxyType == "" {
		return net.DialTimeout("tcp", target, 15*time.Second)
	}
	host := strings.TrimSpace(opts.ProxyHost)
	if host == "" {
		return nil, errors.New("代理服务器地址不能为空")
	}
	port := opts.ProxyPort
	if port <= 0 || port > 65535 {
		if proxyType == "http" {
			port = 8080
		} else {
			port = 1080
		}
	}
	proxyAddr := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", proxyAddr, 15*time.Second)
	if err != nil {
		return nil, fmt.Errorf("连接代理服务器 %s 失败: %w", proxyAddr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var out net.Conn
	switch proxyType {
	case "socks5", "socks5h":
		out, err = socks5Connect(conn, target, opts.ProxyUser, opts.ProxyPass)
	case "http":
		out, err = httpConnect(conn, target, opts.ProxyUser, opts.ProxyPass)
	default:
		err = fmt.Errorf("不支持的代理类型 %q", opts.ProxyType)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = out.SetDeadline(time.Time{})
	return out, nil
}

// socks5Connect 在已建立的代理 TCP 连接上完成 SOCKS5 握手与 CONNECT，
// 支持无认证与用户名/密码认证（RFC 1928 / 1929）。
func socks5Connect(conn net.Conn, target, user, pass string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("目标地址无效: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("目标端口无效: %q", portStr)
	}

	methods := []byte{0x00}
	if user != "" {
		methods = append(methods, 0x02)
	}
	greeting := append([]byte{0x05, byte(len(methods))}, methods...)
	if _, err := conn.Write(greeting); err != nil {
		return nil, fmt.Errorf("SOCKS5 握手失败: %w", err)
	}
	var resp [2]byte
	if _, err := io.ReadFull(conn, resp[:]); err != nil {
		return nil, fmt.Errorf("SOCKS5 握手失败: %w", err)
	}
	if resp[0] != 0x05 {
		return nil, errors.New("SOCKS5 代理返回了无效版本")
	}
	switch resp[1] {
	case 0x00:
		// no auth
	case 0x02:
		if user == "" {
			return nil, errors.New("SOCKS5 代理需要用户名密码认证")
		}
		if len(user) > 255 || len(pass) > 255 {
			return nil, errors.New("SOCKS5 用户名或密码过长")
		}
		auth := make([]byte, 0, 3+len(user)+len(pass))
		auth = append(auth, 0x01, byte(len(user)))
		auth = append(auth, user...)
		auth = append(auth, byte(len(pass)))
		auth = append(auth, pass...)
		if _, err := conn.Write(auth); err != nil {
			return nil, fmt.Errorf("SOCKS5 认证失败: %w", err)
		}
		var ar [2]byte
		if _, err := io.ReadFull(conn, ar[:]); err != nil {
			return nil, fmt.Errorf("SOCKS5 认证失败: %w", err)
		}
		if ar[1] != 0x00 {
			return nil, errors.New("SOCKS5 用户名或密码错误")
		}
	case 0xFF:
		return nil, errors.New("SOCKS5 代理拒绝了认证方式")
	default:
		return nil, fmt.Errorf("SOCKS5 代理要求不支持的认证方式 0x%02x", resp[1])
	}

	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return nil, errors.New("目标域名过长")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	req = binary.BigEndian.AppendUint16(req, uint16(port))
	if _, err := conn.Write(req); err != nil {
		return nil, fmt.Errorf("SOCKS5 CONNECT 请求失败: %w", err)
	}

	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return nil, fmt.Errorf("SOCKS5 应答读取失败: %w", err)
	}
	if head[0] != 0x05 {
		return nil, errors.New("SOCKS5 代理返回了无效版本")
	}
	if head[1] != 0x00 {
		return nil, fmt.Errorf("SOCKS5 代理连接目标失败（错误码 0x%02x）", head[1])
	}
	// 读掉 BND.ADDR 与 BND.PORT
	var addrLen int
	switch head[3] {
	case 0x01:
		addrLen = 4
	case 0x04:
		addrLen = 16
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return nil, fmt.Errorf("SOCKS5 应答读取失败: %w", err)
		}
		addrLen = int(l[0])
	default:
		return nil, errors.New("SOCKS5 应答地址类型无效")
	}
	discard := make([]byte, addrLen+2)
	if _, err := io.ReadFull(conn, discard); err != nil {
		return nil, fmt.Errorf("SOCKS5 应答读取失败: %w", err)
	}
	return conn, nil
}

// bufConn 把 bufio.Reader 中已预读的数据与底层连接合并为 net.Conn。
type bufConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.br.Read(p) }

// httpConnect 通过 HTTP CONNECT 隧道连接目标（支持 Basic 代理认证）。
func httpConnect(conn net.Conn, target, user, pass string) (net.Conn, error) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if user != "" {
		// Basic 认证凭据是 user:pass 的原始明文拼接后 Base64，不能用
		// url.UserPassword().String()（会把特殊字符百分号编码导致认证失败）。
		cred := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		fmt.Fprintf(&sb, "Proxy-Authorization: Basic %s\r\n", cred)
	}
	sb.WriteString("\r\n")
	if _, err := conn.Write([]byte(sb.String())); err != nil {
		return nil, fmt.Errorf("HTTP 代理握手失败: %w", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return nil, fmt.Errorf("HTTP 代理应答读取失败: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP 代理连接目标失败：%s", resp.Status)
	}
	if br.Buffered() > 0 {
		return &bufConn{Conn: conn, br: br}, nil
	}
	return conn, nil
}
