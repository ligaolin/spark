package sshtunnel

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestNormalizeTarget(t *testing.T) {
	ok := map[string]string{
		"8080":             "127.0.0.1:8080",
		" 80 ":             "127.0.0.1:80",
		"example.com:443":  "example.com:443",
		"127.0.0.1:22":     "127.0.0.1:22",
		"[::1]:8080":       "[::1]:8080",
		"host.internal:81": "host.internal:81",
	}
	for in, want := range ok {
		got, err := NormalizeTarget(in)
		if err != nil {
			t.Errorf("NormalizeTarget(%q) 返回错误：%v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeTarget(%q) = %q，期望 %q", in, got, want)
		}
	}

	bad := []string{"", "  ", "0", "65536", "-1", "abc", "host:", ":80", "host:abc", "host:70000"}
	for _, in := range bad {
		if got, err := NormalizeTarget(in); err == nil {
			t.Errorf("NormalizeTarget(%q) 应报错，却返回 %q", in, got)
		}
	}
}

func TestNormalizeBindAddr(t *testing.T) {
	ok := map[string]string{
		"":                "127.0.0.1:0",
		"8080":            "127.0.0.1:8080",
		"0":               "127.0.0.1:0",
		"127.0.0.1:9000":  "127.0.0.1:9000",
		"0.0.0.0:9000":    "0.0.0.0:9000",
		":9000":           "127.0.0.1:9000",
		" [::1]:1000 ":    "[::1]:1000",
		"192.168.1.10:22": "192.168.1.10:22",
	}
	for in, want := range ok {
		got, err := NormalizeBindAddr(in)
		if err != nil {
			t.Errorf("NormalizeBindAddr(%q) 返回错误：%v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeBindAddr(%q) = %q，期望 %q", in, got, want)
		}
	}

	bad := []string{"-1", "65536", "abc", "host:", "host:abc", "host:70000"}
	for _, in := range bad {
		if got, err := NormalizeBindAddr(in); err == nil {
			t.Errorf("NormalizeBindAddr(%q) 应报错，却返回 %q", in, got)
		}
	}
}

func TestIsTransportDead(t *testing.T) {
	cases := map[string]bool{
		"":                                 false,
		"connection refused":               false,
		"ssh: disconnect, reason 11":       true,
		"use of closed network connection": true,
		"broken pipe":                      true,
		"unexpected EOF":                   true,
	}
	for msg, want := range cases {
		var err error
		if msg != "" {
			err = &testErr{msg}
		}
		if got := IsTransportDead(err); got != want {
			t.Errorf("IsTransportDead(%q) = %v，期望 %v", msg, got, want)
		}
	}
}

type testErr struct{ s string }

func (e *testErr) Error() string { return e.s }

// TestRelayHalfClose 验证 Relay 在客户端先半关闭（发完请求就 FIN）时，
// 仍会把服务端剩下的响应完整传回客户端，而不是提前整体关闭截断。
func TestRelayHalfClose(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起测试服务失败：%v", err)
	}
	defer echoLn.Close()
	go func() {
		c, err := echoLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		// 读完客户端全部请求（直到 EOF），再回写一段较长响应
		req, _ := io.ReadAll(c)
		_, _ = c.Write([]byte("resp:" + strings.ToUpper(string(req))))
	}()

	// 客户端侧 → 中继的连接对
	frontLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起中继入口失败：%v", err)
	}
	defer frontLn.Close()

	go func() {
		client, err := frontLn.Accept()
		if err != nil {
			return
		}
		backend, err := net.Dial("tcp", echoLn.Addr().String())
		if err != nil {
			_ = client.Close()
			return
		}
		Relay(client, backend)
		_ = client.Close()
		_ = backend.Close()
	}()

	conn, err := net.Dial("tcp", frontLn.Addr().String())
	if err != nil {
		t.Fatalf("连接中继入口失败：%v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatalf("写请求失败：%v", err)
	}
	// 半关闭写方向：只发 FIN
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		if err := cw.CloseWrite(); err != nil {
			t.Fatalf("CloseWrite 失败：%v", err)
		}
	} else {
		t.Fatal("TCP 连接不支持 CloseWrite")
	}
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("读响应失败：%v", err)
	}
	if string(got) != "resp:HELLO" {
		t.Fatalf("半关闭后响应被截断：得到 %q", string(got))
	}
}

// TestSocks5Handshake 用 net.Pipe 模拟客户端与服务端完成 SOCKS5 协商。
func TestSocks5Handshake(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	type result struct {
		target string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		br := bufio.NewReader(server)
		target, err := socks5Handshake(br, server, "", "")
		done <- result{target, err}
	}()

	// 问候：VER=5, NMETHODS=1, METHOD=0（无需认证）
	if _, err := client.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatalf("写问候失败：%v", err)
	}
	var sel [2]byte
	if _, err := io.ReadFull(client, sel[:]); err != nil {
		t.Fatalf("读方法应答失败：%v", err)
	}
	if sel != [2]byte{0x05, 0x00} {
		t.Fatalf("方法应答异常：%v", sel)
	}
	// 请求：CONNECT 127.0.0.1:8080
	req := []byte{0x05, 0x01, 0x00, 0x01, 127, 0, 0, 1, 0x1f, 0x90}
	if _, err := client.Write(req); err != nil {
		t.Fatalf("写请求失败：%v", err)
	}
	res := <-done
	if res.err != nil {
		t.Fatalf("握手失败：%v", res.err)
	}
	if res.target != "127.0.0.1:8080" {
		t.Fatalf("解析目标错误：%q", res.target)
	}
}

func TestSocks5Auth(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan error, 1)
	go func() {
		br := bufio.NewReader(server)
		_, err := socks5Handshake(br, server, "u", "p")
		done <- err
	}()

	// 声明支持用户名密码认证（0x02）
	if _, err := client.Write([]byte{0x05, 0x01, 0x02}); err != nil {
		t.Fatalf("写问候失败：%v", err)
	}
	var sel [2]byte
	if _, err := io.ReadFull(client, sel[:]); err != nil {
		t.Fatalf("读方法应答失败：%v", err)
	}
	if sel != [2]byte{0x05, 0x02} {
		t.Fatalf("应选择用户名密码认证，实际 %v", sel)
	}
	// RFC 1929：VER=1, ULEN, UNAME, PLEN, PASSWD
	if _, err := client.Write([]byte{0x01, 0x01, 'u', 0x01, 'p'}); err != nil {
		t.Fatalf("写认证失败：%v", err)
	}
	var authResp [2]byte
	if _, err := io.ReadFull(client, authResp[:]); err != nil {
		t.Fatalf("读认证结果失败：%v", err)
	}
	if authResp != [2]byte{0x01, 0x00} {
		t.Fatalf("认证应成功，实际 %v", authResp)
	}
	// 域名请求：CONNECT example.com:443
	writeHostReq := []byte{0x05, 0x01, 0x00, 0x03, byte(len("example.com"))}
	writeHostReq = append(writeHostReq, []byte("example.com")...)
	writeHostReq = append(writeHostReq, 0x01, 0xbb)
	if _, err := client.Write(writeHostReq); err != nil {
		t.Fatalf("写请求失败：%v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("握手失败：%v", err)
	}
}
