package sshtunnel

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// handleSocks 实现 SOCKS5 服务端（RFC 1928 CONNECT，可选 RFC 1929 认证）。
// 先真正拨号成功再回应答，失败时回对应的 REP 码，避免客户端以为连上了。
func (t *Tunnel) handleSocks(conn net.Conn) {
	br := bufio.NewReader(conn)
	target, err := socks5Handshake(br, conn, t.socksUser, t.socksPass)
	if err != nil {
		return
	}
	remote, err := t.client.Dial("tcp", target)
	if err != nil {
		_ = writeSocksReply(conn, socksRepForErr(err))
		t.setErr(fmt.Sprintf("SOCKS5 连接 %s 失败：%v", target, err))
		return
	}
	defer remote.Close()
	t.clearErr()
	if err := writeSocksReply(conn, socksRepSucceeded); err != nil {
		return
	}

	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(remote, br); CloseWrite(remote); done <- struct{}{} }() // 客户端(可能含缓冲) → 远端
	go func() { _, _ = io.Copy(conn, remote); CloseWrite(conn); done <- struct{}{} }()
	<-done
	select {
	case <-done:
	case <-time.After(relayDrainTimeout):
	}
}

// SOCKS5 应答码（RFC 1928 §6）。
const (
	socksRepSucceeded       = 0x00
	socksRepGeneralFailure  = 0x01
	socksRepNetworkUnreach  = 0x03
	socksRepHostUnreach     = 0x04
	socksRepConnectionRefus = 0x05
	socksRepTTLExpired      = 0x06
)

// writeSocksReply 写 SOCKS5 应答，绑定地址固定回 0.0.0.0:0。
func writeSocksReply(w io.Writer, rep byte) error {
	_, err := w.Write([]byte{0x05, rep, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}

// socksRepForErr 把拨号错误映射成 SOCKS5 应答码，便于客户端给出准确提示。
func socksRepForErr(err error) byte {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return socksRepHostUnreach
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if opErr.Timeout() {
			return socksRepTTLExpired
		}
		msg := strings.ToLower(opErr.Err.Error())
		switch {
		case strings.Contains(msg, "refused"):
			return socksRepConnectionRefus
		case strings.Contains(msg, "unreachable"), strings.Contains(msg, "no route"):
			return socksRepNetworkUnreach
		}
	}
	return socksRepGeneralFailure
}

// socks5Handshake 完成 SOCKS5 协商与请求解析，返回要连接的目标 host:port。
// 只负责方法选择应答与请求读取，成功应答由调用方在真正拨号后发送。
// user 非空时启用 RFC 1929 用户名/密码认证。
func socks5Handshake(br *bufio.Reader, w io.Writer, user, pass string) (string, error) {
	// 1) 问候：VER + NMETHODS + METHODS
	var g [2]byte
	if _, err := io.ReadFull(br, g[:]); err != nil {
		return "", err
	}
	if g[0] != 0x05 {
		return "", errors.New("非 SOCKS5 协议")
	}
	methods := make([]byte, int(g[1]))
	if len(methods) > 0 {
		if _, err := io.ReadFull(br, methods); err != nil {
			return "", err
		}
	}
	// 需要的认证方式：有用户名则要求 0x02，否则要求 0x00（RFC 1928 §3）
	want := byte(0x00)
	if user != "" {
		want = 0x02
	}
	ok := false
	for _, m := range methods {
		if m == want {
			ok = true
			break
		}
	}
	if !ok {
		_, _ = w.Write([]byte{0x05, 0xFF}) // 没有可接受的方法
		return "", errors.New("客户端未提供所需的 SOCKS5 认证方式")
	}
	if _, err := w.Write([]byte{0x05, want}); err != nil {
		return "", err
	}
	if want == 0x02 {
		if err := socks5Auth(br, w, user, pass); err != nil {
			return "", err
		}
	}

	// 2) 请求：VER + CMD + RSV + ATYP + DST.ADDR + DST.PORT
	var h [4]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		return "", err
	}
	if h[0] != 0x05 || h[1] != 0x01 { // 仅支持 CONNECT
		_ = writeSocksReply(w, 0x07) // Command not supported
		return "", errors.New("仅支持 CONNECT 命令")
	}

	var host string
	switch h[3] {
	case 0x01: // IPv4
		var b [4]byte
		if _, err := io.ReadFull(br, b[:]); err != nil {
			return "", err
		}
		host = net.IP(b[:]).String()
	case 0x03: // 域名
		var lb [1]byte
		if _, err := io.ReadFull(br, lb[:]); err != nil {
			return "", err
		}
		db := make([]byte, int(lb[0]))
		if _, err := io.ReadFull(br, db); err != nil {
			return "", err
		}
		host = string(db)
	case 0x04: // IPv6
		var b [16]byte
		if _, err := io.ReadFull(br, b[:]); err != nil {
			return "", err
		}
		host = net.IP(b[:]).String()
	default:
		_ = writeSocksReply(w, 0x08) // Address type not supported
		return "", errors.New("不支持的地址类型")
	}

	var p [2]byte
	if _, err := io.ReadFull(br, p[:]); err != nil {
		return "", err
	}
	port := int(p[0])<<8 | int(p[1])
	if port == 0 {
		_ = writeSocksReply(w, socksRepGeneralFailure)
		return "", errors.New("目标端口无效")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// socks5Auth 完成 RFC 1929 用户名/密码认证。
func socks5Auth(br *bufio.Reader, w io.Writer, user, pass string) error {
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		return err
	}
	if h[0] != 0x01 {
		return errors.New("SOCKS5 认证版本错误")
	}
	ub := make([]byte, int(h[1]))
	if _, err := io.ReadFull(br, ub); err != nil {
		return err
	}
	var pl [1]byte
	if _, err := io.ReadFull(br, pl[:]); err != nil {
		return err
	}
	pb := make([]byte, int(pl[0]))
	if _, err := io.ReadFull(br, pb); err != nil {
		return err
	}
	if string(ub) == user && string(pb) == pass {
		_, err := w.Write([]byte{0x01, 0x00})
		return err
	}
	_, _ = w.Write([]byte{0x01, 0x01})
	return errors.New("SOCKS5 认证失败（用户名或密码错误）")
}
