package sites

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestInjectBaseTag(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"with head", "<html><head><title>x</title></head><body>hi</body></html>",
			`<html><head><base href="/spark-proxy/abc/">` + "<title>x</title></head><body>hi</body></html>"},
		{"head with attrs", "<head lang=\"zh\"><meta></head>",
			`<head lang="zh"><base href="/spark-proxy/abc/">` + "<meta></head>"},
		{"no head html", "<div>hello</div>",
			`<base href="/spark-proxy/abc/">` + "<div>hello</div>"},
	}
	for _, c := range cases {
		got := string(injectBaseTag([]byte(c.in), "/spark-proxy/abc/"))
		if got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestLastTargetForOrigin(t *testing.T) {
	proxyLastDocs.Lock()
	saved := proxyLastDocs.byOrigin
	proxyLastDocs.byOrigin = map[string]string{}
	proxyLastDocs.Unlock()
	defer func() {
		proxyLastDocs.Lock()
		proxyLastDocs.byOrigin = saved
		proxyLastDocs.Unlock()
	}()

	rememberLastTarget("https://panel.example.com:8443/home")
	if got := lastTargetForOrigin("https://panel.example.com:8443/5c908a52"); got != "https://panel.example.com:8443/home" {
		t.Fatalf("unexpected last target: %q", got)
	}
	if got := lastTargetForOrigin("https://other.example.com/"); got != "" {
		t.Fatalf("different origin should not reuse target: %q", got)
	}
}

func TestProxyRecordsLastVisitedTarget(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><head></head><body>"+r.URL.Path+"</body></html>")
	}))
	defer target.Close()

	svc := &SiteService{}
	for _, p := range []string{"/login", "/home"} {
		proxyURL, err := svc.ProxyUrl(target.URL + p)
		if err != nil {
			t.Fatalf("ProxyUrl: %v", err)
		}
		req, _ := http.NewRequest(http.MethodGet, proxyURL, nil)
		req.Header.Set("Sec-Fetch-Dest", "iframe")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("get %s: %v", p, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if got := svc.LastVisitedTarget(target.URL + "/login"); got != target.URL+"/home" {
		t.Fatalf("LastVisitedTarget = %q, want %q", got, target.URL+"/home")
	}
}

func TestInjectNavBridge(t *testing.T) {
	in := `<html><head><title>x</title></head><body>hi</body></html>`
	got := string(injectNavBridge([]byte(in)))
	if !strings.Contains(got, `data-spark-proxy-bridge="1"`) || !strings.Contains(got, "__sparkProxyNav") {
		t.Fatalf("bridge script not injected: %s", got)
	}
	if !strings.HasPrefix(got, `<html><head><script `) {
		t.Fatalf("bridge should be injected after <head>: %s", got)
	}
	// 无 head 时退化为前置注入
	got = string(injectNavBridge([]byte(`<div>hi</div>`)))
	if !strings.HasPrefix(got, `<script `) {
		t.Fatalf("bridge should prepend when no <head>: %s", got)
	}
}

func TestRewriteAbsURLs(t *testing.T) {
	in := `<html><head></head><body>
<script src="https://host/app.js"></script>
<link rel="stylesheet" href="https://host/style.css">
<img src="https://host/img.png" srcset="https://host/a.png 1x, https://host/b.png 2x">
<a href="https://other.com/x">x</a>
<div style="background:url('https://host/bg.png')"></div>
<span>text https://not-a-tag should NOT rewrite</span>
</body></html>`
	got := string(rewriteAbsURLs([]byte(in)))
	if strings.Contains(got, "https://host/app.js") {
		t.Fatalf("absolute script URL not rewritten: %s", got)
	}
	if strings.Contains(got, "https://host/style.css") {
		t.Fatalf("absolute css URL not rewritten: %s", got)
	}
	if strings.Contains(got, "https://host/img.png") || strings.Contains(got, "https://host/a.png") {
		t.Fatalf("absolute img/srcset URL not rewritten: %s", got)
	}
	if strings.Contains(got, "https://other.com/x") {
		t.Fatalf("absolute link URL not rewritten: %s", got)
	}
	if strings.Contains(got, "https://host/bg.png") {
		t.Fatalf("absolute style url() not rewritten: %s", got)
	}
	if !strings.Contains(got, "/spark-proxy/") {
		t.Fatalf("no proxy paths found: %s", got)
	}
	// 纯文本中的 URL 不应被改写（改写会破坏页面显示），由 <base> 处理相对链接
	if strings.Contains(got, "/spark-proxy/") && strings.Contains(got, "text https://not-a-tag") {
		if strings.Contains(got, "text /spark-proxy/") {
			t.Fatalf("plain-text URL should not be rewritten: %s", got)
		}
	}
}

// JS 代码（<script> 内容）里的 URL 字符串不得被改写，否则脚本会损坏
func TestRewritePreservesScriptContent(t *testing.T) {
	in := `<html><head></head><body>
<script>
  const API = "https://api.example.com/v1";
  fetch("https://api.example.com/data").then(r => r.json());
  let img = '<img src="https://static.example.com/x.png">';
</script>
<script src="https://cdn.example.com/lib.js"></script>
<p>hi</p>
</body></html>`
	got := string(rewriteHTML([]byte(in), "https://example.com/"))
	if !strings.Contains(got, `const API = "https://api.example.com/v1"`) {
		t.Fatalf("script content corrupted: %s", got)
	}
	if !strings.Contains(got, `fetch("https://api.example.com/data")`) {
		t.Fatalf("script content corrupted: %s", got)
	}
	if !strings.Contains(got, `<img src="https://static.example.com/x.png">`) {
		t.Fatalf("script content corrupted: %s", got)
	}
	// 外部脚本 <script src> 属性必须被改写（否则直连原站仍受证书问题影响）
	if strings.Contains(got, "https://cdn.example.com/lib.js") {
		t.Fatalf("external script src not rewritten: %s", got)
	}
	if !strings.Contains(got, "/spark-proxy/") {
		t.Fatalf("no proxy paths found: %s", got)
	}
}

// 页面自带的 CSP meta 必须被移除，否则会拦截改写后的代理地址资源导致空白
func TestStripCSPMeta(t *testing.T) {
	in := `<html><head>
<meta http-equiv="Content-Security-Policy" content="default-src 'self' https://example.com">
<meta http-equiv="Content-Security-Policy-Report-Only" content="default-src 'self'">
<script src="https://host/app.js"></script>
</head><body>hi</body></html>`
	got := string(rewriteHTML([]byte(in), "https://example.com/"))
	if strings.Contains(strings.ToLower(got), "content-security-policy") {
		t.Fatalf("CSP meta not stripped: %s", got)
	}
	if !strings.Contains(got, "hi") {
		t.Fatalf("page content missing: %s", got)
	}
}

// 带 query 的目标 URL + 相对路径：按浏览器语义解析到目标页面的"目录"下
func TestJoinProxyPath(t *testing.T) {
	cases := []struct {
		target string
		sub    string
		want   string
	}{
		{"https://example.com/", "foo", "https://example.com/foo"},
		{"https://example.com/show_list.php?id=61", "js/main.js", "https://example.com/js/main.js"},
		{"https://example.com/base", "foo/bar", "https://example.com/foo/bar"},
		{"https://example.com/?a=1", "foo", "https://example.com/foo"},
		{"https://example.com/p?x=1&y=2", "sub", "https://example.com/sub"},
		{"https://example.com/a/b/", "c", "https://example.com/a/b/c"},
		{"https://example.com/a/b/page.html", "img/x.png", "https://example.com/a/b/img/x.png"},
	}
	for _, c := range cases {
		got := joinProxyPath(c.target, c.sub)
		if got != c.want {
			t.Errorf("joinProxyPath(%q, %q) = %q, want %q", c.target, c.sub, got, c.want)
		}
	}
}

func TestProxyEndToEnd(t *testing.T) {
	// 目标站点：本地测试服务器，返回带相对链接的 HTML
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/page" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head><title>t</title></head><body><a href="sub.html">x</a></body></html>`)
			return
		}
		if r.URL.Path == "/sub.html" {
			_, _ = io.WriteString(w, "sub ok")
			return
		}
		http.NotFound(w, r)
	}))
	defer target.Close()

	svc := &SiteService{}
	proxyURL, err := svc.ProxyUrl(target.URL + "/page")
	if err != nil {
		t.Fatalf("ProxyUrl: %v", err)
	}
	if !strings.HasPrefix(proxyURL, "http://127.0.0.1:") || !strings.Contains(proxyURL, "/spark-proxy/") {
		t.Fatalf("unexpected proxy url: %s", proxyURL)
	}

	resp, err := http.Get(proxyURL)
	if err != nil {
		t.Fatalf("get proxy page: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	s := string(body)
	if !strings.Contains(s, `<base href="/spark-proxy/`) {
		t.Fatalf("base tag not injected: %s", s)
	}
	if !strings.Contains(s, "sub.html") {
		t.Fatalf("original content missing: %s", s)
	}

	// 页面里的相对链接已被改写为代理地址，应能通过代理继续访问
	wantSubPath := string(proxyPathFor([]byte(target.URL + "/sub.html")))
	if !strings.Contains(s, `href="`+wantSubPath+`"`) {
		t.Fatalf("relative link not rewritten to proxy path: %s", s)
	}
	origin := proxyURL[:strings.Index(proxyURL, "/spark-proxy/")]
	subURL := origin + wantSubPath
	resp2, err := http.Get(subURL)
	if err != nil {
		t.Fatalf("get proxy sub page: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if string(body2) != "sub ok" {
		t.Fatalf("sub page content wrong: %q", string(body2))
	}
}

// 根相对路径（/static/...）必须改写为代理路径：<base> 只能影响不带前导
// 斜杠的相对路径，根相对路径会被浏览器解析到代理服务器根目录而绕开代理
func TestRewriteRootRelative(t *testing.T) {
	in := `<html><head></head><body>
<link rel="stylesheet" href="/static/style.css?v=1">
<script src="/static/app.js"></script>
<img src="/img/a.png" srcset="/img/a.png 1x, /img/b.png 2x">
<a href="/">home</a>
<a href="/page/1">page</a>
<div style="background:url('/img/bg.png')"></div>
<script src="//cdn.example.com/lib.js"></script>
<script src="https://cdn.example.com/lib2.js"></script>
<p>text /plain/path</p>
</body></html>`
	got := string(rewriteHTML([]byte(in), "https://example.com/panel/"))
	if strings.Contains(got, `href="/static/style.css`) {
		t.Fatalf("root-relative css not rewritten: %s", got)
	}
	if strings.Contains(got, `src="/static/app.js"`) {
		t.Fatalf("root-relative js not rewritten: %s", got)
	}
	if strings.Contains(got, `src="/img/a.png"`) || strings.Contains(got, `srcset="/img/a.png`) {
		t.Fatalf("root-relative img/srcset not rewritten: %s", got)
	}
	if strings.Contains(got, `url('/img/bg.png')`) {
		t.Fatalf("root-relative css url not rewritten: %s", got)
	}
	expectCSS := string(proxyPathFor([]byte("https://example.com/static/style.css?v=1")))
	if !strings.Contains(got, `href="`+expectCSS) {
		t.Fatalf("css proxy path missing: %s", got)
	}
	// 协议相对 // 也要改写（代理页面是 http，//host 会被解析成 http 而失败）；
	// 绝对地址照常改写
	if strings.Contains(got, "//cdn.example.com/lib.js") {
		t.Fatalf("protocol-relative url should be rewritten: %s", got)
	}
	if !strings.Contains(got, string(proxyPathFor([]byte("https://cdn.example.com/lib.js")))) {
		t.Fatalf("protocol-relative proxy path missing: %s", got)
	}
	if strings.Contains(got, "https://cdn.example.com/lib2.js") {
		t.Fatalf("absolute url should be rewritten: %s", got)
	}
	// 已改写的代理路径不会被二次改写
	if strings.Count(got, expectCSS) != 1 {
		t.Fatalf("proxy path duplicated or lost: %s", got)
	}
	// 纯文本里的 /path 不受影响
	if !strings.Contains(got, "text /plain/path") {
		t.Fatalf("plain text changed: %s", got)
	}
}

// CSS 响应中的 url() 根相对路径也要改写
func TestRewriteCSSRootRelative(t *testing.T) {
	in := `body { background: url('/img/bg.png'); }
.icon { background-image: url(https://cdn.example.com/icon.png); }
.logo { background: url("/logo.svg"); }
@font-face { src: url("../font/svgtofont.ttf?t=1731579762035"); }`
	got := string(rewriteCSS([]byte(in), "https://example.com/static/css/login.min.css"))
	if !strings.Contains(got, "spark-proxy/") {
		t.Fatalf("no proxy paths in css: %s", got)
	}
	if strings.Contains(got, "url('/img/bg.png')") {
		t.Fatalf("root-relative url not rewritten: %s", got)
	}
	if strings.Contains(got, "https://cdn.example.com/icon.png") {
		t.Fatalf("absolute url not rewritten: %s", got)
	}
	// ../font/svgtofont.ttf 相对 CSS 目录 /static/css/ 解析 → /static/font/svgtofont.ttf
	if strings.Contains(got, "../font/svgtofont.ttf") {
		t.Fatalf("dot-relative url not rewritten: %s", got)
	}
	if !strings.Contains(got, string(proxyPathFor([]byte("https://example.com/static/font/svgtofont.ttf?t=1731579762035")))) {
		t.Fatalf("font proxy path missing: %s", got)
	}
}

// 协议相对地址（//host/...）与 srcset 多条目、data-src 懒加载也要改写：
// 代理页面跑在 http://127.0.0.1 上，//host 会被解析成 http://host 而绕开代理
func TestRewriteProtocolRelativeAndSrcset(t *testing.T) {
	in := `<html><head></head><body>
<img srcset="/img/a.png 1x, //cdn.example.com/b.png 2x, https://cdn.example.com/c.png 3x">
<img data-src="/lazy/x.png">
<link rel="stylesheet" href="//cdn.example.com/style.css">
<script data-src="//cdn.example.com/legacy.js"></script>
<div style="background:url('//cdn.example.com/bg.png')"></div>
<a href="//www.bt.cn/help">外部链接</a>
</body></html>`
	got := string(rewriteHTML([]byte(in), "https://example.com/panel/"))
	// srcset 三个条目全部改写（首个根相对、后两个协议相对/绝对）
	pp := proxyPrefix()
	for _, want := range []string{
		string(proxyPathFor([]byte("https://example.com/img/a.png"))),
		string(proxyPathFor([]byte("https://cdn.example.com/b.png"))),
		string(proxyPathFor([]byte("https://cdn.example.com/c.png"))),
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("srcset entry not rewritten, missing %s: %s", want, got)
		}
	}
	// data-src 改写
	if !strings.Contains(got, `data-src="`+pp) {
		t.Fatalf("data-src not rewritten: %s", got)
	}
	// 属性与 CSS url() 里的协议相对地址改写
	if strings.Contains(got, `href="//cdn.example.com/style.css"`) {
		t.Fatalf("protocol-relative href not rewritten: %s", got)
	}
	if strings.Contains(got, "url('//cdn.example.com/bg.png')") {
		t.Fatalf("protocol-relative css url not rewritten: %s", got)
	}
	// 纯文本/相对路径不受影响
	if !strings.Contains(got, `href="`+string(proxyPathFor([]byte("https://www.bt.cn/help")))+`"`) {
		t.Fatalf("external protocol-relative link should be proxied too: %s", got)
	}
}

// 含 .. 段的相对路径必须服务端改写：浏览器相对 <base> 解析并归一化时会
// 吃掉代理路径里的编码段（../font/x.ttf → /spark-proxy/font/x.ttf）
func TestRewriteDotRelative(t *testing.T) {
	in := `<html><head></head><body>
<link rel="stylesheet" href="../css/main.css">
<img src="../images/logo.png">
<div style="background:url('../img/bg.png')"></div>
<a href="sub/page.html">普通相对</a>
<a href="#anchor">锚点</a>
</body></html>`
	got := string(rewriteHTML([]byte(in), "https://example.com/panel/show.php?id=1"))
	// 页面目录 /panel/，../css/main.css → https://example.com/css/main.css；
	// <base> 固定指向 origin 根，普通相对路径也解析后显式改写
	enc := func(u string) string { return string(proxyPathFor([]byte(u))) }
	for _, want := range []string{
		enc("https://example.com/css/main.css"),
		enc("https://example.com/images/logo.png"),
		enc("https://example.com/img/bg.png"),
		enc("https://example.com/panel/sub/page.html"),
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("dot/relative missing %s: %s", want, got)
		}
	}
	// 锚点不改写（由浏览器自身处理）
	if !strings.Contains(got, `href="#anchor"`) {
		t.Fatalf("anchor should not be rewritten: %s", got)
	}
}

// 浏览器把 ../ 归一化后请求到代理的"坏编码"路径时，用 Referer 里的页面
// 地址恢复目标（对应真实场景 /spark-proxy/font/svgtofont.ttf）
func TestProxyRecoversDotNormalizedPath(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head></head><body><link rel="stylesheet" href="../font/x.ttf">page</body></html>`)
		case "/font/x.ttf":
			w.Header().Set("Content-Type", "font/ttf")
			_, _ = io.WriteString(w, "font-data")
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	svc := &SiteService{}
	pageProxy, err := svc.ProxyUrl(target.URL + "/page")
	if err != nil {
		t.Fatal(err)
	}

	// 模拟浏览器：../font/x.ttf 相对 base 解析被归一化成 /spark-proxy/font/x.ttf（编码段被吃掉）
	origin := pageProxy[:strings.Index(pageProxy, "/spark-proxy/")]
	broken := origin + proxyPrefix() + "font/x.ttf"
	req, _ := http.NewRequest(http.MethodGet, broken, nil)
	req.Header.Set("Referer", pageProxy)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get broken path: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "font-data" {
		t.Fatalf("recovery failed: status=%d body=%q", resp.StatusCode, body)
	}
}

// JS 动态创建的根相对地址（img.src='/static/icons/logo.svg'）绕过 <base>
// 与 HTML 改写、直接请求到代理服务器根路径时，兜底路由用 Referer 解析目标
func TestProxyCatchAllRootRelative(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head></head><body>page</body></html>`)
		case "/static/icons/logo.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = io.WriteString(w, `<svg/>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	svc := &SiteService{}
	pageProxy, err := svc.ProxyUrl(target.URL + "/page")
	if err != nil {
		t.Fatal(err)
	}
	origin := pageProxy[:strings.Index(pageProxy, "/spark-proxy/")]

	// 模拟 JS 创建的根相对请求：无 /spark-proxy/ 前缀，带页面 Referer
	req, _ := http.NewRequest(http.MethodGet, origin+"/static/icons/logo.svg", nil)
	req.Header.Set("Referer", pageProxy)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get catch-all: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "<svg/>" {
		t.Fatalf("catch-all failed: status=%d body=%q", resp.StatusCode, body)
	}

	// 无 Referer 且无令牌的请求应 403（不能瞎代理）
	req2, _ := http.NewRequest(http.MethodGet, origin+"/static/unknown.png", nil)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("catch-all without token should 403, got %d", resp2.StatusCode)
	}

	// 伪造的子资源请求缺少 Referer/令牌也必须被拒绝
	req3, _ := http.NewRequest(http.MethodGet, origin+"/spark-proxy/"+base64.RawURLEncoding.EncodeToString([]byte(target.URL+"/page"))+"/", nil)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusForbidden {
		t.Fatalf("proxy request without token should 403, got %d", resp3.StatusCode)
	}

	// 带令牌但 Origin 来自其它站点的跨站请求也必须被拒绝
	req4, _ := http.NewRequest(http.MethodGet, pageProxy, nil)
	req4.Header.Set("Origin", "https://evil.example")
	resp4, err := http.DefaultClient.Do(req4)
	if err != nil {
		t.Fatal(err)
	}
	resp4.Body.Close()
	if resp4.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin request should 403, got %d", resp4.StatusCode)
	}
}

// 页面位于 /entrance/ 等非根路径时，JS 动态发出的根相对请求（/static/...、
// /site?action=...）必须按站点根解析，而不是拼到页面目录 /entrance/ 下
// （宝塔面板的安全入口就是这种结构）。
func TestProxyCatchAllRootRelativeUnderEntrance(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/entrance/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head></head><body>entrance</body></html>`)
		case "/static/app.js":
			if r.URL.RawQuery != "v=1" {
				http.Error(w, "query lost", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = io.WriteString(w, "window.panel = 1;")
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	svc := &SiteService{}
	pageProxy, err := svc.ProxyUrl(target.URL + "/entrance/page")
	if err != nil {
		t.Fatal(err)
	}
	origin := pageProxy[:strings.Index(pageProxy, "/spark-proxy/")]
	req, _ := http.NewRequest(http.MethodGet, origin+"/static/app.js?v=1", nil)
	req.Header.Set("Referer", pageProxy)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "window.panel = 1;" {
		t.Fatalf("root-relative request failed: status=%d body=%q", resp.StatusCode, body)
	}
}

// 页面级导航跳到根相对路径时需要 302 回带令牌的规范代理地址，避免后续
// 子资源请求缺少代理 URL 与 Referer。
func TestProxyCatchAllNavigationRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/entrance/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head></head><body>page</body></html>`)
		case "/dashboard":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head></head><body>dashboard</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	svc := &SiteService{}
	pageProxy, err := svc.ProxyUrl(target.URL + "/entrance/page")
	if err != nil {
		t.Fatal(err)
	}
	origin := pageProxy[:strings.Index(pageProxy, "/spark-proxy/")]
	req, _ := http.NewRequest(http.MethodGet, origin+"/dashboard", nil)
	req.Header.Set("Referer", pageProxy)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("navigation should redirect to canonical proxy url, got %d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, "/spark-proxy/") {
		t.Fatalf("unexpected redirect location: %q", loc)
	}
	resp2, err := http.Get(origin + loc)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || !strings.Contains(string(body), "dashboard") {
		t.Fatalf("canonical page failed: status=%d body=%q", resp2.StatusCode, body)
	}

	// 登录成功后脚本常执行 location.href = "/"（代理根路径），也必须 302 到
	// 目标站点根目录的规范代理地址，不能 404。
	reqRoot, _ := http.NewRequest(http.MethodGet, origin+"/", nil)
	reqRoot.Header.Set("Referer", pageProxy)
	reqRoot.Header.Set("Sec-Fetch-Dest", "document")
	respRoot, err := client.Do(reqRoot)
	if err != nil {
		t.Fatal(err)
	}
	respRoot.Body.Close()
	if respRoot.StatusCode != http.StatusFound || !strings.HasPrefix(respRoot.Header.Get("Location"), "/spark-proxy/") {
		t.Fatalf("root navigation: status=%d loc=%q", respRoot.StatusCode, respRoot.Header.Get("Location"))
	}
}

// Cookie 需要以浏览器可保存的形式转发（去 Domain/Secure、Path=/），
// 供依赖 document.cookie 的站点（如宝塔的 request_token）读取。
func TestProxyForwardsSanitizedCookie(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "request_token=abc123; Domain=example.com; Path=/entrance; Secure; HttpOnly; SameSite=None")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head></head><body>ok</body></html>`)
	}))
	defer target.Close()

	svc := &SiteService{}
	proxyURL, err := svc.ProxyUrl(target.URL + "/entrance")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cookies := resp.Header.Values("Set-Cookie")
	if len(cookies) == 0 {
		t.Fatal("Set-Cookie not forwarded to browser")
	}
	sc := cookies[0]
	for _, bad := range []string{"Domain=", "Secure", "Path=/entrance"} {
		if strings.Contains(sc, bad) {
			t.Fatalf("cookie still contains %q: %s", bad, sc)
		}
	}
	for _, good := range []string{"request_token=abc123", "Path=/", "HttpOnly"} {
		if !strings.Contains(sc, good) {
			t.Fatalf("cookie missing %q: %s", good, sc)
		}
	}
}

// 302 跳转响应上设置的 Cookie 也必须转发给浏览器（宝塔安全入口跳登录页时
// 会在 302 上下发 request_token，自动跟随重定向会丢失中间响应头）。
func TestProxyForwardsCookiesOnRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/entrance":
			http.SetCookie(w, &http.Cookie{Name: "request_token", Value: "tok302", Path: "/"})
			http.Redirect(w, r, "/login", http.StatusFound)
		case "/login":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head></head><body>login page</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	svc := &SiteService{}
	proxyURL, err := svc.ProxyUrl(target.URL + "/entrance")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "login page") {
		t.Fatalf("redirect not followed: status=%d body=%q", resp.StatusCode, body)
	}
	found := false
	for _, sc := range resp.Header.Values("Set-Cookie") {
		if strings.Contains(sc, "request_token=tok302") {
			found = true
		}
	}
	if !found {
		t.Fatalf("cookie set on redirect missing: %v", resp.Header.Values("Set-Cookie"))
	}
}

// 页面自带的 no-referrer 策略会让兜底路由拿不到 Referer，必须移除
// （标准拼写 referrer 与旧式拼写 referer 都要处理）。
func TestStripReferrerMeta(t *testing.T) {
	in := `<html><head><meta name="referrer" content="no-referrer"><meta name="referer" content="never"><meta name="renderer" content="webkit"></head><body>hi</body></html>`
	got := string(rewriteHTML([]byte(in), "https://example.com/"))
	lower := strings.ToLower(got)
	if strings.Contains(lower, `name="referrer"`) || strings.Contains(lower, `name="referer"`) {
		t.Fatalf("referrer meta not stripped: %s", got)
	}
	if !strings.Contains(got, `name="renderer"`) || !strings.Contains(got, "hi") {
		t.Fatalf("unrelated content missing: %s", got)
	}
}

// 代理路径只编码目标 origin，路径与查询串保持原结构；同一站点不同页面的
// <base> 始终一致，保证 SPA 路由刷新后不会错位或二次拼接。
func TestProxyPathStableOriginBase(t *testing.T) {
	got := string(proxyPathFor([]byte("https://example.com:8443/a/b?x=1&y=2")))
	enc := base64.RawURLEncoding.EncodeToString([]byte("https://example.com:8443/"))
	want := proxyPrefix() + enc + "/a/b?x=1&y=2"
	if got != want {
		t.Fatalf("proxyPathFor = %q, want %q", got, want)
	}
	baseRe := regexp.MustCompile(`<base href="([^"]+)"`)
	h1 := rewriteHTML([]byte(`<html><head></head><body>1</body></html>`), "https://example.com/a/b")
	h2 := rewriteHTML([]byte(`<html><head></head><body>2</body></html>`), "https://example.com/c/d/e")
	m1, m2 := baseRe.FindStringSubmatch(string(h1)), baseRe.FindStringSubmatch(string(h2))
	if len(m1) < 2 || len(m2) < 2 || m1[1] != m2[1] {
		t.Fatalf("base href should be stable per origin: %v vs %v", m1, m2)
	}
	wantBase := proxyPrefix() + base64.RawURLEncoding.EncodeToString([]byte("https://example.com/")) + "/"
	if m1[1] != wantBase {
		t.Fatalf("base href = %q, want %q", m1[1], wantBase)
	}
}

// 有活动 SSH 隧道时，代理应经隧道拨号但保留原始 Host（宝塔域名绑定校验依赖 Host），
// 而不是把 Host 变成 127.0.0.1:<本地端口>。
func TestProxyViaTunnelPreservesHost(t *testing.T) {
	seenHost := make(chan string, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost <- r.Host
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head></head><body>panel via tunnel</body></html>`)
	}))
	defer target.Close()

	fake := &sshTunnel{
		id:        "test-tunnel",
		seq:       99999,
		target:    "panel.example.com:8888",
		localAddr: target.Listener.Addr().String(),
		sourceURL: "http://panel.example.com:8888/entrance",
	}
	tunnelMu.Lock()
	tunnels[fake.id] = fake
	tunnelMu.Unlock()
	t.Cleanup(func() {
		tunnelMu.Lock()
		delete(tunnels, fake.id)
		tunnelMu.Unlock()
	})

	svc := &SiteService{}
	proxyURL, err := svc.ProxyUrl("http://panel.example.com:8888/entrance")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(proxyURL)
	if err != nil {
		t.Fatalf("proxy request via tunnel failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "panel via tunnel") {
		t.Fatalf("unexpected response: status=%d body=%q", resp.StatusCode, body)
	}
	select {
	case host := <-seenHost:
		if host != "panel.example.com:8888" {
			t.Fatalf("Host = %q, want original panel.example.com:8888", host)
		}
	default:
		t.Fatal("target not reached")
	}
}

// 站点首屏下发会话 Cookie、后续资源必须带 Cookie 才返回时，
// 代理必须在 Go 侧保存并自动携带（否则 SPA 资源 404 → 内嵌页空白）。
// 模拟：/page 下发 Cookie，/asset.js 无 Cookie 时返回 404。
func TestProxyKeepsSessionCookie(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc123", Path: "/", HttpOnly: true})
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><head></head><body><script src="/asset.js"></script>cookie page</body></html>`)
		case "/asset.js":
			if c, err := r.Cookie("sid"); err != nil || c.Value != "abc123" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = io.WriteString(w, "window.ok = 1;")
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	svc := &SiteService{}
	proxyURL, err := svc.ProxyUrl(target.URL + "/page")
	if err != nil {
		t.Fatalf("ProxyUrl: %v", err)
	}

	// 1) 打开页面：cookie 应被 jar 保存
	resp, err := http.Get(proxyURL)
	if err != nil {
		t.Fatalf("get proxy page: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "cookie page") {
		t.Fatalf("page content missing: %s", body)
	}

	// 2) 通过代理取子资源：应自动携带 cookie，返回 200 而非 404
	// 页面里 <script src="/asset.js"> 会被改写为独立的代理地址，这里同样
	// 用 ProxyUrl 生成（等价于浏览器改写后的请求）。
	assetURL, err := svc.ProxyUrl(target.URL + "/asset.js")
	if err != nil {
		t.Fatalf("ProxyUrl(asset): %v", err)
	}
	resp2, err := http.Get(assetURL)
	if err != nil {
		t.Fatalf("get proxy asset: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("asset without cookie persistence got %d: %s", resp2.StatusCode, body2)
	}
	if string(body2) != "window.ok = 1;" {
		t.Fatalf("asset content wrong: %q", string(body2))
	}
}

// newSelfSignedTLSServer 起一个使用自签名证书的 HTTPS 服务器（模拟有安全性问题的站点）
func newSelfSignedTLSServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ts := httptest.NewUnstartedServer(handler)
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts
}

// 有安全性问题（自签名证书）的站点也必须能通过代理打开
func TestProxyInsecureTLS(t *testing.T) {
	target := newSelfSignedTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head></head><body><script src="https://`+r.Host+`/app.js"></script>hello insecure</body></html>`)
	}))
	// 普通客户端应无法直接访问（证书无效）
	if _, err := http.Get(target.URL); err == nil {
		t.Fatal("direct client should fail on self-signed cert")
	}

	svc := &SiteService{}
	proxyURL, err := svc.ProxyUrl(target.URL + "/")
	if err != nil {
		t.Fatalf("ProxyUrl: %v", err)
	}
	resp, err := http.Get(proxyURL)
	if err != nil {
		t.Fatalf("proxy should bypass cert error: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	s := string(body)
	if !strings.Contains(s, "hello insecure") {
		t.Fatalf("insecure site content missing: %s", s)
	}
	// 页面里的绝对地址应被改写为代理地址
	if strings.Contains(s, "https://127.0.0.1") {
		t.Fatalf("absolute URL not rewritten: %s", s)
	}
	if !strings.Contains(s, "/spark-proxy/") {
		t.Fatalf("no proxy path in rewritten html: %s", s)
	}
}
