package sites

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// WebSocket 升级请求应经代理直连目标并双向转发 101 之后的数据流
func TestProxyWebSocket(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen target: %v", err)
	}
	defer ln.Close()

	seenPath := make(chan string, 1)
	seenOrigin := make(chan string, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
					_, _ = io.WriteString(c, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
					return
				}
				seenPath <- req.URL.RequestURI()
				seenOrigin <- req.Header.Get("Origin")
				_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n")
				buf := make([]byte, 4096)
				for {
					n, rerr := br.Read(buf)
					if n > 0 {
						if _, werr := c.Write(buf[:n]); werr != nil {
							return
						}
					}
					if rerr != nil {
						return
					}
				}
			}(c)
		}
	}()

	svc := &SiteService{}
	target := "ws://" + ln.Addr().String() + "/socket?x=1"
	proxyURL, err := svc.ProxyUrl(target)
	if err != nil {
		t.Fatalf("ProxyUrl: %v", err)
	}
	pu, err := url.Parse(proxyURL)
	if err != nil {
		t.Fatalf("parse proxy url: %v", err)
	}
	conn, err := net.DialTimeout("tcp", pu.Host, 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	req := "GET " + pu.RequestURI() + " HTTP/1.1\r\n" +
		"Host: " + pu.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n" +
		"Origin: http://" + pu.Host + "\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatalf("write handshake: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("read handshake response: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want 101", resp.StatusCode)
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		t.Fatalf("missing Upgrade header in 101 response: %v", resp.Header)
	}

	// 握手后双向数据透传（模拟 WebSocket 帧）
	if _, err := conn.Write([]byte("ping-frame")); err != nil {
		t.Fatalf("write frame: %v", err)
	}
	buf := make([]byte, len("ping-frame"))
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("read echoed frame: %v", err)
	}
	if string(buf) != "ping-frame" {
		t.Fatalf("echo = %q", string(buf))
	}

	select {
	case got := <-seenPath:
		if got != "/socket?x=1" {
			t.Errorf("target path = %q, want /socket?x=1", got)
		}
	case <-time.After(time.Second):
		t.Error("target server did not receive handshake")
	}
	select {
	case got := <-seenOrigin:
		if got != "http://"+ln.Addr().String() {
			t.Errorf("Origin = %q, want target origin", got)
		}
	case <-time.After(time.Second):
		t.Error("target server did not receive Origin")
	}
}
