// 站点内嵌浏览的本地代理：绕过浏览器对 SSL 证书的校验。
//
// WebView2 对证书无效 / 自签名 / 过期等站点会在 iframe 里直接显示错误页，
// 前端无法绕过。这里在 127.0.0.1 上起一个本地 HTTP 代理，用忽略证书校验的
// Go HTTP 客户端去抓取目标页面，再把内容回给 iframe，从而让"有安全性问题"
// 的站点也能打开。
//
// 路由约定：/spark-proxy/<token>/<base64url(目标 origin 根)>/<目标路径>?<查询串>
//   - <base64url> 只编码目标 origin 根（如 https://host:port/），同一站点的
//     所有页面共用同一编码段，路径与查询串保持原样。这样页面里的 SPA 路由
//     （history.pushState / 刷新 / 前进后退）看到的 base 始终稳定，不会出现
//     刷新后 base 变化导致 URL 被二次拼接、页面空白的问题；查询串对页面 JS
//     的 location.search 也保持可见
//   - 对 HTML 响应注入 <base href="/spark-proxy/<token>/<enc(origin)>/">，
//     使页面里的相对链接（img/script/a）继续走代理
//   - 同时把 HTML 标签属性 / CSS url() 中的绝对 http(s):// 地址改写为代理
//     地址，否则带绝对路径资源的站点（如 SPA）资源请求仍会直连原站而因
//     证书问题被浏览器拦截，导致页面空白
//   - <script> 内的 JS 代码一律不改写（避免把 JS 字符串里的 URL 破坏掉），
//     <base> 注入会保证 JS 里的相对路径仍走代理
//   - 移除页面自带的 <meta http-equiv="Content-Security-Policy">，避免站点
//     的 CSP 拦截"改写后的代理地址"资源导致整页空白
//
// 请求方法（GET / POST / …）与请求体透传，cookie 登录态由 jar 自动携带；
// 响应只转发少量安全头，X-Frame-Options / Content-Security-Policy 等反嵌入头
// 不会被带回浏览器，因此自签名、反 iframe 的内网站点也能嵌入打开。
// WebSocket：带 Upgrade: websocket 的请求（页面 JS 连 ws://127.0.0.1:代理端口
// 或相对地址命中兜底路由）会由代理直连目标并转发 101 握手与双向数据流，
// 因此宝塔面板等依赖 WebSocket 的后台在内嵌 iframe / 应用窗口里也能实时刷新。
package sites

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const proxyPathPrefix = "/spark-proxy/"

var (
	proxyOnce   sync.Once
	proxyBase   string
	proxyOrigin string
	proxyToken  string
	proxyErr    error
)

// 记录每个目标 origin 最近一次加载的 HTML 页面地址，用于已登录状态下
// 再次打开入口链接（窗口打开/关闭后重开/跨内嵌与窗口）时恢复到当前页，
// 避免重新加载登录入口在 SPA 中匹配不到路由而白屏。
var proxyLastDocs = struct {
	sync.Mutex
	byOrigin map[string]string
}{byOrigin: map[string]string{}}

func targetOriginKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func rememberLastTarget(target string) {
	key := targetOriginKey(target)
	if key == "" {
		return
	}
	proxyLastDocs.Lock()
	proxyLastDocs.byOrigin[key] = target
	proxyLastDocs.Unlock()
}

func lastTargetForOrigin(raw string) string {
	key := targetOriginKey(raw)
	if key == "" {
		return ""
	}
	proxyLastDocs.Lock()
	defer proxyLastDocs.Unlock()
	return proxyLastDocs.byOrigin[key]
}

// LastVisitedTarget 返回该链接所属站点最近一次实际访问的页面地址；
// 没有记录时返回空字符串。供内嵌标签/独立窗口打开前恢复当前页面。
func (s *SiteService) LastVisitedTarget(raw string) string {
	return lastTargetForOrigin(normalizeURL(raw))
}

// proxyPrefix 返回带随机令牌的代理路径前缀：/spark-proxy/<token>/。
// 令牌只在本进程启动代理时生成一次，用来阻止本机其它程序或恶意网页
// 直接命中 127.0.0.1 上的转发接口（没有令牌一律 403）。
// 令牌为空时（仅单元测试直接调用改写函数）退回无令牌前缀，保证改写
// 单元测试无需启动服务。
func proxyPrefix() string {
	if proxyToken == "" {
		return proxyPathPrefix
	}
	return proxyPathPrefix + proxyToken + "/"
}

func newProxyToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// proxyRequestAllowed 校验随机令牌与 Origin：
//   - 路径以 /spark-proxy/<token>/ 开头（正常代理请求与兜底根相对路径）
//   - 或 Referer 指向带令牌的代理页面（页面 JS 动态创建根相对地址时）
//   - 带了 Origin 头时必须是代理自身来源，拒绝跨站页面借浏览器发起请求
func proxyRequestAllowed(r *http.Request) bool {
	if proxyToken == "" {
		return false
	}
	prefix := proxyPrefix()
	ok := strings.HasPrefix(r.URL.Path, prefix)
	if !ok {
		if ref := r.Header.Get("Referer"); ref != "" {
			ok = strings.Contains(ref, prefix)
		}
	}
	if !ok {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && proxyOrigin != "" {
		if !strings.EqualFold(strings.TrimRight(o, "/"), proxyOrigin) {
			return false
		}
	}
	return true
}

// insecureTransport 跳过 TLS 证书校验（自签名 / 过期 / 无效证书等场景）。
// 仅用于用户明确选择"忽略证书"的内嵌浏览。
//
// 不设 Client.Timeout：总超时会连响应体读取一起掐断，导致大文件下载被截断、
// SSE / 长轮询在 30 秒后断开；只限制等待响应头的时间。
var insecureTransport = &http.Transport{
	TLSClientConfig:       &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // 用户显式开启
	ResponseHeaderTimeout: 30 * time.Second,
	MaxIdleConns:          100,
	IdleConnTimeout:       90 * time.Second,
}

// jar 按目标 origin（scheme://host:port）隔离：cookiejar 自身忽略端口，
// 若共用一个 jar，127.0.0.1:8888 与 127.0.0.1:8080 两个面板的 Cookie 会串。
var (
	jarMu sync.Mutex
	jars  = map[string]http.CookieJar{}
)

// mustCookieJar 创建 cookie jar（失败时返回 nil，仅退化为无 Cookie 行为）。
func mustCookieJar() http.CookieJar {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil
	}
	return jar
}

// cookieURLFor 把 ws/wss 归一化成 http/https，供 cookiejar 使用（jar 按域名
// 存储 Cookie 且用 https 判断 Secure，ws/wss 不能直接传入）。
func cookieURLFor(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	c := *u
	switch strings.ToLower(c.Scheme) {
	case "ws":
		c.Scheme = "http"
	case "wss":
		c.Scheme = "https"
	}
	return &c
}

// jarForURL 返回目标 origin 对应的 cookie jar。
func jarForURL(u *url.URL) http.CookieJar {
	cu := cookieURLFor(u)
	if cu == nil || cu.Host == "" {
		return nil
	}
	key := strings.ToLower(cu.Scheme + "://" + cu.Host)
	jarMu.Lock()
	defer jarMu.Unlock()
	jar := jars[key]
	if jar == nil {
		jar = mustCookieJar()
		jars[key] = jar
	}
	return jar
}

// 每个活动 SSH 隧道本地监听地址对应一个 Transport：DialContext 忽略请求里的
// 目标地址，全部拨到隧道本地端口。这样请求 URL 仍是原始站点地址（Host / SNI /
// Referer / Cookie 都是原始域名），不会因为转发变成 127.0.0.1 而被宝塔面板的
// 「域名绑定 / Host 校验」拒绝。
var (
	tunnelTransportMu sync.Mutex
	tunnelTransports  = map[string]*http.Transport{}
)

func tunnelTransportFor(localAddr string) *http.Transport {
	tunnelTransportMu.Lock()
	defer tunnelTransportMu.Unlock()
	if tr := tunnelTransports[localAddr]; tr != nil {
		return tr
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // 与代理一致：用户显式内嵌访问自签站点
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", localAddr)
		},
	}
	tunnelTransports[localAddr] = tr
	return tr
}

// dropTunnelTransport 在隧道关闭时清掉对应的回源连接池，避免复用已断开的连接。
func dropTunnelTransport(localAddr string) {
	tunnelTransportMu.Lock()
	tr := tunnelTransports[localAddr]
	delete(tunnelTransports, localAddr)
	tunnelTransportMu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// clientForTarget 返回访问 target 的 HTTP 客户端（共享连接池 + 该站点独立 jar）。
// 如果目标 host:port 有活动 SSH 隧道，则通过隧道拨号但保留原始 Host / SNI。
func clientForTarget(target string) *http.Client {
	u, err := url.Parse(target)
	if err != nil {
		return &http.Client{Transport: insecureTransport}
	}
	tr := insecureTransport
	if local, ok := tunnelLocalAddrForURL(u); ok {
		tr = tunnelTransportFor(local)
	}
	return &http.Client{Transport: tr, Jar: jarForURL(u)}
}

// fallbackUserAgent 兜底 UA：部分站点（如宝塔面板）会按 UA 判断是否放行
// （非浏览器 UA 直接 404）。iframe 请求一般会带 WebView2 的 UA，这里只在
// 请求没有 UA 时兜底，避免 Go 默认的 "Go-http-client/1.1" 被拒。
const fallbackUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// ProxyBase returns the local proxy base URL, starting the proxy on first use.
func (s *SiteService) ProxyBase() (string, error) {
	proxyOnce.Do(func() {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			proxyErr = err
			return
		}
		proxyBase = "http://" + ln.Addr().String()
		proxyOrigin = proxyBase
		proxyToken = newProxyToken()
		mux := http.NewServeMux()
		mux.HandleFunc(proxyPathPrefix, handleProxy)
		// 兜底路由：页面 JS 动态创建的根相对 / 协议相对地址（如
		// /static/icons/x.svg）会绕过 <base> 与 HTML 改写、直接请求到
		// 代理服务器根路径，用 Referer 里的页面地址解析目标
		mux.HandleFunc("/", handleCatchAll)
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !proxyRequestAllowed(r) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
		})
		go func() { _ = http.Serve(ln, handler) }()
	})
	return proxyBase, proxyErr
}

// ProxyUrl converts a raw URL into a proxy URL for the embedded iframe.
func (s *SiteService) ProxyUrl(raw string) (string, error) {
	base, err := s.ProxyBase()
	if err != nil {
		return "", err
	}
	u := normalizeURL(raw)
	if u == "" {
		return "", errors.New("链接地址不能为空")
	}
	return base + string(proxyPathFor([]byte(u))), nil
}

// handleProxy fetches the target URL through the insecure client and returns
// its content, injecting a <base> tag and rewriting absolute URLs for HTML.
func handleProxy(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, proxyPathPrefix)
	if proxyToken != "" {
		rest = strings.TrimPrefix(rest, proxyToken+"/")
	}
	enc, sub := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		enc, sub = rest[:i], rest[i+1:]
	}
	if enc == "" {
		http.Error(w, "missing target", http.StatusBadRequest)
		return
	}
	targetBytes, err := base64.RawURLEncoding.DecodeString(enc)
	recovered := false
	target := ""
	if err == nil && strings.Contains(string(targetBytes), "://") {
		target = string(targetBytes)
	} else {
		// 编码段不是合法 URL：通常是页面里的 ../ 相对路径被浏览器归一化时
		// 吃掉了编码段（如 /spark-proxy/<enc>/../font/x.ttf → /spark-proxy/font/x.ttf）。
		// 用 Referer 里的页面代理地址作为基准恢复目标。
		if page := pageURLFromReferer(r.Header.Get("Referer")); page != "" {
			// 请求路径 enc/sub 相对页面目录解析（等价于页面里的 ../ 相对路径）
			target = joinProxyPath(page, enc+"/"+sub)
			recovered = true
		}
		if !recovered {
			http.Error(w, "bad target encoding", http.StatusBadRequest)
			return
		}
		if isNavigationRequest(r) {
			redirectCanonicalProxy(w, r, target)
			return
		}
	}
	if !recovered && sub != "" {
		target = joinProxyPath(target, sub)
	}
	serveTarget(w, r, target)
}

// handleCatchAll 兜底处理所有非 /spark-proxy/ 路径的请求。页面 JS 动态创建
// 的根相对地址（如 img.src = '/static/icons/x.svg'、fetch('/site?action=...')）
// 会绕过 <base> 与 HTML 改写、直接请求到代理服务器根路径（127.0.0.1:PORT/...）。
// 这里用 Referer 里的页面地址取目标 origin，把请求路径按「站点根目录」解析成
// 目标 URL；注意不能按页面目录拼接：宝塔面板页面在 /<安全入口>/ 下，但接口和
// 资源都是根路径（/site、/static/...），按页面目录拼会变成 /<安全入口>/site 而 404。
// 若是页面级导航（浏览器地址栏/iframe 跳到根路径），先 302 到带令牌的规范代理
// 地址，保证新页面里的相对资源与 Referer 仍能命中代理。
func handleCatchAll(w http.ResponseWriter, r *http.Request) {
	page := pageURLFromReferer(r.Header.Get("Referer"))
	if page == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/")
	// sub 为空表示页面脚本跳到了代理根路径（如登录成功后 location.href="/"），
	// 按目标站点根目录处理并重定向回规范代理地址。
	target := rootRelativeTarget(page, sub)
	if isNavigationRequest(r) {
		redirectCanonicalProxy(w, r, target)
		return
	}
	serveTarget(w, r, target)
}

// rootRelativeTarget 把代理根路径（/xxx）解析为页面所在站点的根路径 URL。
// 失败时退回按页面目录拼接。
func rootRelativeTarget(page, sub string) string {
	origin := originOf(page)
	if origin == "" {
		return joinProxyPath(page, sub)
	}
	return origin + "/" + strings.TrimLeft(sub, "/")
}

// redirectCanonicalProxy 把请求 302 到带随机令牌与目标编码的规范代理地址。
func redirectCanonicalProxy(w http.ResponseWriter, r *http.Request, target string) {
	if q := r.URL.RawQuery; q != "" {
		target += "?" + q
	}
	http.Redirect(w, r, string(proxyPathFor([]byte(target))), http.StatusFound)
}

// isNavigationRequest 判断请求是否为浏览器页面级导航（而非 XHR / 图片 / 脚本子资源）。
func isNavigationRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if isWebSocketUpgrade(r) {
		return false
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Dest")) {
	case "document", "iframe", "frame":
		return true
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

// forwardSetCookies 把目标站点的 Cookie 以适合浏览器保存的形式转发：
// 去掉 Domain / Secure 并把 Path 统一成 /，否则浏览器在 127.0.0.1 代理源上
// 会拒收或无法随页面请求携带，导致依赖 document.cookie 的管理面板（如宝塔的
// request_token）在校验时拿不到值。Go 侧 jar 仍独立保存原始 Cookie 用于回源。
func forwardCookies(w http.ResponseWriter, cookies []*http.Cookie) {
	for _, c := range cookies {
		if c == nil || c.Name == "" {
			continue
		}
		out := &http.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Path:     "/",
			MaxAge:   c.MaxAge,
			Expires:  c.Expires,
			HttpOnly: c.HttpOnly,
			SameSite: http.SameSiteLaxMode,
		}
		http.SetCookie(w, out)
	}
}

func forwardSetCookies(w http.ResponseWriter, resp *http.Response) {
	if resp == nil {
		return
	}
	forwardCookies(w, resp.Cookies())
}

// pageURLFromReferer 从代理页面的 Referer 里提取目标页面 URL（含子路径与查询串）。
func pageURLFromReferer(ref string) string {
	if ref == "" {
		return ""
	}
	// 用 url.Parse 拆出路径与查询串（Referer 里可能带 ?x=1）
	refURL, erru := url.Parse(ref)
	if erru != nil {
		return ""
	}
	i := strings.Index(refURL.Path, proxyPathPrefix)
	if i < 0 {
		return ""
	}
	rest := strings.TrimPrefix(refURL.Path[i+len(proxyPathPrefix):], "/")
	if proxyToken != "" {
		if !strings.HasPrefix(rest, proxyToken+"/") {
			return ""
		}
		rest = strings.TrimPrefix(rest, proxyToken+"/")
	}
	enc := rest
	sub := ""
	if j := strings.IndexByte(rest, '/'); j >= 0 {
		enc, sub = rest[:j], rest[j+1:]
	}
	b, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || !strings.Contains(string(b), "://") {
		return ""
	}
	target := string(b)
	if sub != "" {
		target = joinProxyPath(target, sub)
	}
	if refURL != nil && refURL.RawQuery != "" {
		if strings.Contains(target, "?") {
			target += "&" + refURL.RawQuery
		} else {
			target += "?" + refURL.RawQuery
		}
	}
	return target
}

// serveTarget 抓取 target 并返回给浏览器（HTML/CSS 做 URL 改写）。
func serveTarget(w http.ResponseWriter, r *http.Request, target string) {
	// 子资源自身的 query（如 /js/main.js?v=2、file.php?id=5）透传给目标
	if q := r.URL.RawQuery; q != "" {
		target += "?" + q
	}

	// WebSocket 升级走原生 TCP/TLS 隧道（不缓冲响应体，保持长连接双向转发）
	if isWebSocketUpgrade(r) {
		serveWebSocket(w, r, target)
		return
	}

	// 透传请求体：登录表单 / XHR 等 POST 必须把 method + body 原样转发，
	// 否则目标站会按错误方法处理（宝塔面板登录 POST 被当 GET → 404）。
	var bodyBytes []byte
	if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
		b, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		if err != nil {
			http.Error(w, "read body failed: "+err.Error(), http.StatusBadRequest)
			return
		}
		bodyBytes = b
	}

	resp, cookies, err := doTargetRequest(r, target, bodyBytes)
	if err != nil {
		http.Error(w, "proxy fetch failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	// 以最终响应的 URL 作为相对链接基准（自动跟随重定向后仍正确）
	baseURL := target
	if resp.Request != nil && resp.Request.URL != nil {
		baseURL = resp.Request.URL.String()
	}

	// HTML / CSS 需要改写内容里的 URL；其它类型（下载、图片、视频、SSE 等）
	// 直接流式透传，不能整段读入内存（既会占内存，也会把 >64MB 的响应截断、
	// 让流式响应永远等不到结束）。
	if !isHTMLContent(ct) && !isCSSText(ct) {
		for _, h := range []string{
			"Content-Type", "Cache-Control", "Content-Language", "Last-Modified",
			"Content-Disposition", "Accept-Ranges", "Content-Range", "Etag",
		} {
			if v := resp.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		if resp.ContentLength >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
		}
		forwardCookies(w, cookies)
		w.WriteHeader(resp.StatusCode)
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, resp.Body)
		}
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20)) // 改写文本上限 64MB
	if err != nil {
		http.Error(w, "proxy read failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if isHTMLContent(ct) {
		if r.Method == http.MethodGet && resp.StatusCode >= 200 && resp.StatusCode < 300 && isNavigationRequest(r) {
			rememberLastTarget(baseURL)
		}
		body = rewriteHTML(body, baseURL)
	} else {
		body = rewriteCSS(body, baseURL)
	}
	for _, h := range []string{"Content-Type", "Cache-Control", "Content-Language", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	forwardCookies(w, cookies)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

// isRedirectStatus 判断是否为需要跟随的 HTTP 重定向状态码。
func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// doTargetRequest 向目标发起请求并手动跟随重定向。
// 手动跟随是为了收集每一跳响应里的 Set-Cookie：Go 的 http.Client 自动跟随
// 时只保留最终响应，若站点在 302 上写 Cookie（宝塔安全入口跳转登录页就是这种），
// 浏览器侧（document.cookie）会拿不到，导致登录校验缺 request_token。
// 返回最终响应、所有中间/最终响应下发的 Cookie。
func doTargetRequest(r *http.Request, target string, bodyBytes []byte) (*http.Response, []*http.Cookie, error) {
	cur, err := url.Parse(target)
	if err != nil || cur.Scheme == "" || cur.Host == "" {
		return nil, nil, errors.New("bad target url")
	}
	client := clientForTarget(target)
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	method := r.Method
	var cookies []*http.Cookie
	for hop := 0; hop < 10; hop++ {
		var body io.Reader
		if len(bodyBytes) > 0 && method != http.MethodGet && method != http.MethodHead {
			body = bytes.NewReader(bodyBytes)
		}
		req, rerr := http.NewRequestWithContext(r.Context(), method, cur.String(), body)
		if rerr != nil {
			return nil, nil, rerr
		}
		copyProxyRequestHeaders(req, r, cur.String())
		resp, derr := client.Do(req)
		if derr != nil {
			return nil, cookies, derr
		}
		if rc := resp.Cookies(); len(rc) > 0 {
			cookies = append(cookies, rc...)
		}
		loc := resp.Header.Get("Location")
		if !isRedirectStatus(resp.StatusCode) || loc == "" {
			return resp, cookies, nil
		}
		next, perr := cur.Parse(loc)
		if perr != nil || (next.Scheme != "http" && next.Scheme != "https") || next.Host == "" {
			return resp, cookies, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusSeeOther {
			if method != http.MethodGet && method != http.MethodHead {
				method = http.MethodGet
				bodyBytes = nil
			}
		}
		cur = next
	}
	return nil, cookies, errors.New("too many redirects")
}

// copyProxyRequestHeaders 把浏览器请求头透传给目标请求：
// 跳过 hop-by-hop 头与由代理自己处理的头，并把 Origin / Referer 从代理地址
// 改回目标站点地址，避免被目标站的 CSRF 校验当成跨站请求拒绝。
func copyProxyRequestHeaders(req, orig *http.Request, target string) {
	if ua := orig.Header.Get("User-Agent"); ua != "" {
		req.Header.Set("User-Agent", ua)
	} else {
		req.Header.Set("User-Agent", fallbackUserAgent)
	}
	skipReqHeaders := map[string]bool{
		"Connection": true, "Proxy-Connection": true, "Keep-Alive": true,
		"Proxy-Authenticate": true, "Proxy-Authorization": true, "Te": true,
		"Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
		"Host": true, "Content-Length": true, "Cookie": true,
		// 不转发浏览器压缩协商：Go 自动加 gzip 并透明解压，其它编码无法解码
		"Accept-Encoding": true,
	}
	for k, vs := range orig.Header {
		if skipReqHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if origin := orig.Header.Get("Origin"); origin != "" && proxyOrigin != "" &&
		strings.EqualFold(strings.TrimRight(origin, "/"), proxyOrigin) {
		if tu, perr := url.Parse(target); perr == nil && tu.Scheme != "" && tu.Host != "" {
			req.Header.Set("Origin", tu.Scheme+"://"+tu.Host)
		}
	}
	if ref := orig.Header.Get("Referer"); ref != "" {
		if page := pageURLFromReferer(ref); page != "" {
			req.Header.Set("Referer", page)
		} else {
			req.Header.Del("Referer")
		}
	}
}

// isWebSocketUpgrade 判断是否为 WebSocket 升级请求。
func isWebSocketUpgrade(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Upgrade")), "websocket")
}

// serveWebSocket 代理 WebSocket：直连目标（跳过 TLS 证书校验）转发 101 握手，
// 之后在两个方向上原样复制数据帧。目标 URL 由代理路由解析得到（http/https
// 或 ws/wss 均可）。
func serveWebSocket(w http.ResponseWriter, r *http.Request, target string) {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		http.Error(w, "bad websocket target", http.StatusBadRequest)
		return
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "ws":
		scheme = "http"
	case "wss":
		scheme = "https"
	}
	host := u.Host
	if u.Port() == "" {
		if scheme == "https" {
			host = net.JoinHostPort(u.Hostname(), "443")
		} else {
			host = net.JoinHostPort(u.Hostname(), "80")
		}
	}

	dialer := &net.Dialer{Timeout: 15 * time.Second}
	// 有活动 SSH 隧道时拨隧道本地端口，但 TLS SNI 与握手 Host 仍用原始站点域名
	dialAddr := host
	if local, ok := tunnelLocalAddrForURL(u); ok {
		dialAddr = local
	}
	var conn net.Conn
	if scheme == "https" {
		raw, derr := dialer.Dial("tcp", dialAddr)
		if derr != nil {
			http.Error(w, "websocket dial failed: "+derr.Error(), http.StatusBadGateway)
			return
		}
		tlsConn := tls.Client(raw, &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // 与整页代理一致：用户显式内嵌访问自签站点
			ServerName:         u.Hostname(),
		})
		if herr := tlsConn.Handshake(); herr != nil {
			_ = raw.Close()
			http.Error(w, "websocket dial failed: "+herr.Error(), http.StatusBadGateway)
			return
		}
		conn = tlsConn
	} else {
		conn, err = dialer.Dial("tcp", dialAddr)
	}
	if err != nil {
		http.Error(w, "websocket dial failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	// 构造发往目标的握手请求：路径保持目标站点的原始路径与查询串
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "GET %s HTTP/1.1\r\n", path)
	fmt.Fprintf(&sb, "Host: %s\r\n", u.Host)
	for _, h := range []string{
		"Upgrade", "Connection", "Sec-WebSocket-Key", "Sec-WebSocket-Version",
		"Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions", "User-Agent", "Accept-Language",
	} {
		for _, v := range r.Header.Values(h) {
			if v != "" {
				fmt.Fprintf(&sb, "%s: %s\r\n", h, v)
			}
		}
	}
	// 浏览器通常会带 Sec-WebSocket-Key；没有时仍按普通 HTTP 升级转发
	// Origin 改写成目标站点来源，避免服务端按 Origin 校验时被代理来源拦截
	origin := r.Header.Get("Origin")
	if origin == "" || strings.Contains(origin, "127.0.0.1") || strings.Contains(origin, "localhost") {
		origin = scheme + "://" + u.Host
	}
	fmt.Fprintf(&sb, "Origin: %s\r\n", origin)
	jar := jarForURL(u)
	cookieURL := cookieURLFor(u)
	if jar != nil && cookieURL != nil {
		for _, c := range jar.Cookies(cookieURL) {
			fmt.Fprintf(&sb, "Cookie: %s=%s\r\n", c.Name, c.Value)
		}
	}
	sb.WriteString("\r\n")
	if _, err := io.WriteString(conn, sb.String()); err != nil {
		http.Error(w, "websocket handshake write failed: "+err.Error(), http.StatusBadGateway)
		return
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		http.Error(w, "websocket handshake read failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if jar != nil && cookieURL != nil && len(resp.Cookies()) > 0 {
		jar.SetCookies(cookieURL, resp.Cookies())
	}
	_ = conn.SetDeadline(time.Time{})

	if resp.StatusCode != http.StatusSwitchingProtocols {
		// 握手被拒绝（401/403/404 等）：把目标响应回给浏览器后结束
		for k, vs := range resp.Header {
			if strings.EqualFold(k, "Set-Cookie") {
				continue
			}
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		forwardSetCookies(w, resp)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()

	// 回写 101 响应（状态行 + 全部响应头），保留 Upgrade/Connection 头
	var respSb strings.Builder
	respSb.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	for k, vs := range resp.Header {
		for _, v := range vs {
			fmt.Fprintf(&respSb, "%s: %s\r\n", k, v)
		}
	}
	respSb.WriteString("\r\n")
	if _, err := rw.WriteString(respSb.String()); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}

	// 双向透传：客户端→目标用 Hijack 返回的带缓冲读取器（可能已有预读字节），
	// 目标→客户端从 bufio.Reader（可能已缓存握手后的首帧）读取。
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(conn, rw)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, br)
		done <- struct{}{}
	}()
	<-done
}

func isHTMLContent(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml+xml")
}

func isCSSText(ct string) bool {
	return strings.Contains(strings.ToLower(ct), "text/css")
}

// joinProxyPath 把相对子路径 sub 按浏览器语义解析到 target 的"目录"下
// （而非直接拼在完整路径末尾）：
//   - 页面 https://host/show_list.php?id=61 里的 js/main.js → https://host/js/main.js
//   - 页面 https://host/a/b/page.html 里的 c.js → https://host/a/b/c.js
//
// 同时丢弃 target 自身的 query/fragment（相对路径解析时不会继承页面的 query）。
func joinProxyPath(target, sub string) string {
	u, err := url.Parse(target)
	if err != nil {
		// 解析失败时退化为目录拼接
		if i := strings.LastIndex(target, "/"); i >= 0 {
			return target[:i+1] + sub
		}
		return target + "/" + sub
	}
	dir := u.Path
	if i := strings.LastIndex(dir, "/"); i >= 0 {
		dir = dir[:i+1]
	} else {
		dir = "/"
	}
	u.Path = dir + sub
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// ---------- HTML 改写 ----------

// 匹配标签属性里的绝对 URL：src / href / action / poster / data / content / srcset
// （含 data-src / data-original 等常见懒加载资源属性）
var attrURLRe = regexp.MustCompile(`(?i)(\s(?:src|href|action|poster|data|content|srcset|data-src|data-original)\s*=\s*["'])(https?://[^"'\s>]+)`)

// 匹配 CSS url(...) 里的绝对 URL（覆盖 style 属性与 <style> 块）
var cssURLRe = regexp.MustCompile(`(?i)(url\(\s*["']?)(https?://[^)"'\s]+)`)

// 匹配标签属性值（不做内容限制，是否改写由回调判断）
var attrValueRe = regexp.MustCompile(`(?i)(\s(?:src|href|action|poster|data|content|srcset|data-src|data-original)\s*=\s*["'])([^"'\s>]+)`)

// 匹配 CSS url(...) 的值（不做内容限制，是否改写由回调判断）
var cssValueRe = regexp.MustCompile(`(?i)(url\(\s*["']?)([^)"'\s]+)`)

// 匹配 srcset 完整值（多条目，如 "/a.png 1x, /b.png 2x"）
var srcsetValueRe = regexp.MustCompile(`(?i)(\ssrcset\s*=\s*["'])([^"']*)`)

// 匹配 <script> 元素（含开标签与内容）
var scriptElemRe = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)

// 匹配 <script> 的开标签（其 src 等属性仍参与 URL 改写）
var scriptOpenRe = regexp.MustCompile(`(?is)<script\b[^>]*>`)

// 匹配页面自带的 CSP meta（阻止其拦截改写后的代理地址资源）
var cspMetaRe = regexp.MustCompile(`(?is)<meta\b[^>]*http-equiv\s*=\s*["']?content-security-policy(?:-report-only)?["']?[^>]*>`)

// 匹配页面自带的 referrer 策略 meta（标准拼写 referrer 与旧式拼写 referer 都算）：
// no-referrer / never 等策略会让 JS 发出的根相对请求不带 Referer，兜底路由就
// 无法恢复目标地址，因此移除它恢复浏览器默认策略。
var referrerMetaRe = regexp.MustCompile(`(?is)<meta\b[^>]*name\s*=\s*["']?referr?er["']?[^>]*>`)

// proxyPathPrefixBytes 代理路径前缀（[]byte 形式，供快速判断）
var proxyPathPrefixBytes = []byte(proxyPathPrefix)

// isRootRelative 判断值是否为根相对路径：以单个 / 开头（排除 // 协议相对、
// 以及已改写过的 /spark-proxy/ 代理路径）。
func isRootRelative(v []byte) bool {
	if len(v) == 0 || v[0] != '/' {
		return false
	}
	if len(v) > 1 && v[1] == '/' {
		return false
	}
	return !bytes.HasPrefix(v, proxyPathPrefixBytes)
}

// isProtocolRelative 判断值是否为协议相对地址（//host/...）。
func isProtocolRelative(v []byte) bool {
	return len(v) > 2 && v[0] == '/' && v[1] == '/'
}

// rewriteHTML 处理 HTML 响应：
//  1. 把 <script> 元素与其余内容分段：元素的开标签（src 等属性）参与 URL
//     改写，脚本内容（JS 代码）原样保留，避免破坏 JS 字符串
//  2. 改写标签属性与 CSS url() 中的绝对 http(s) 地址、根相对路径
//     （/static/...）以及含 .. 段的相对路径：<base> 只能影响不带前导斜杠
//     的相对路径；根相对路径会被解析到代理服务器根目录而绕开代理；含 ..
//     的相对路径会被浏览器归一化时吃掉代理路径里的编码段，两者都必须显式
//     改写为代理地址
//  3. 移除 CSP meta、注入 <base>，使普通相对链接继续走代理
func rewriteHTML(body []byte, baseURL string) []byte {
	var out bytes.Buffer
	last := 0
	for _, m := range scriptElemRe.FindAllIndex(body, -1) {
		out.Write(rewriteURLs(body[last:m[0]], baseURL))
		elem := body[m[0]:m[1]]
		if om := scriptOpenRe.FindIndex(elem); om != nil {
			out.Write(rewriteURLs(elem[om[0]:om[1]], baseURL))
			out.Write(elem[om[1]:])
		} else {
			out.Write(elem)
		}
		last = m[1]
	}
	out.Write(rewriteURLs(body[last:], baseURL))
	res := stripCSPMeta(out.Bytes())
	res = stripReferrerMeta(res)
	// <base> 固定指向目标 origin 根，同一站点所有页面/刷新后保持一致，
	// 否则 SPA 路由按 <base> 拼接路径时会在刷新后产生错位与二次拼接。
	baseTarget := originBaseOf(baseURL)
	if baseTarget == "" {
		baseTarget = baseURL
	}
	enc := base64.RawURLEncoding.EncodeToString([]byte(baseTarget))
	baseHref := proxyPrefix() + enc + "/"
	res = injectBaseTag(res, baseHref)
	// 注入导航桥接脚本：把页面实际地址（含 SPA 路由变化）通知父页面，
	// 以便标签刷新、全屏导致 iframe 重新挂载、关闭后重新打开时恢复到
	// 当前页面，而不是重新加载最初的登录入口地址（已登录时可能白屏）。
	return injectNavBridge(res)
}

// rewriteCSS 处理 CSS 响应：改写 url() 里的绝对地址、根相对路径与含 ..
// 的相对路径。
func rewriteCSS(body []byte, baseURL string) []byte {
	body = cssURLRe.ReplaceAllFunc(body, func(m []byte) []byte {
		idx := cssURLRe.FindSubmatchIndex(m)
		if len(idx) < 4 {
			return m
		}
		prefix := m[idx[2]:idx[3]]
		u := m[idx[4]:idx[5]]
		out := make([]byte, 0, len(m)+64)
		out = append(out, prefix...)
		out = append(out, proxyPathFor(u)...)
		return out
	})
	body = cssValueRe.ReplaceAllFunc(body, func(m []byte) []byte {
		idx := cssValueRe.FindSubmatchIndex(m)
		if len(idx) < 4 {
			return m
		}
		prefix := m[idx[2]:idx[3]]
		v := m[idx[4]:idx[5]]
		target := rewriteURLValue(v, baseURL)
		if target == nil {
			return m
		}
		out := make([]byte, 0, len(m)+64)
		out = append(out, prefix...)
		out = append(out, target...)
		return out
	})
	return body
}

// originOf 返回 URL 的 scheme://host（含端口），用于把根相对路径拼成完整地址。
func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// originBaseOf 返回 URL 的 origin 根（scheme://host/），作为代理编码段。
func originBaseOf(raw string) string {
	if o := originOf(raw); o != "" {
		return o + "/"
	}
	return ""
}

// rewriteURLs 依次改写绝对地址与根相对/协议相对/含 .. 的路径。
func rewriteURLs(body []byte, baseURL string) []byte {
	body = rewriteAbsURLs(body)
	body = rewriteRootURLs(body, baseURL)
	return body
}

// rewriteAbsURLs rewrites absolute http(s):// URLs in tag attributes and CSS
// url() expressions to proxy paths. <script> contents are excluded by the
// caller and plain text URLs are left as-is.
func rewriteAbsURLs(body []byte) []byte {
	body = attrURLRe.ReplaceAllFunc(body, func(m []byte) []byte {
		idx := attrURLRe.FindSubmatchIndex(m)
		if len(idx) < 4 {
			return m
		}
		prefix := m[idx[2]:idx[3]]
		u := m[idx[4]:idx[5]]
		out := make([]byte, 0, len(m)+64)
		out = append(out, prefix...)
		out = append(out, proxyPathFor(u)...)
		return out
	})
	body = cssURLRe.ReplaceAllFunc(body, func(m []byte) []byte {
		idx := cssURLRe.FindSubmatchIndex(m)
		if len(idx) < 4 {
			return m
		}
		prefix := m[idx[2]:idx[3]]
		u := m[idx[4]:idx[5]]
		out := make([]byte, 0, len(m)+64)
		out = append(out, prefix...)
		out = append(out, proxyPathFor(u)...)
		return out
	})
	return body
}

// rewriteRootURLs 把标签属性与 CSS url() 里的根相对路径（/xxx）、协议相对
// 地址（//host/...）和含 .. 段的相对路径改写为代理路径。普通相对路径（由
// <base> 处理）与 /spark-proxy/ 本身不改写。
// 协议相对与 .. 路径必须改写：代理页面运行在 http://127.0.0.1 上，协议相对
// 会被解析成 http://host/...（绕过代理且协议错误）；.. 路径会被浏览器归一化
// 时吃掉代理路径里的编码段，静态资源必然加载失败。
func rewriteRootURLs(body []byte, baseURL string) []byte {
	if baseURL == "" {
		return body
	}
	body = attrValueRe.ReplaceAllFunc(body, func(m []byte) []byte {
		idx := attrValueRe.FindSubmatchIndex(m)
		if len(idx) < 4 {
			return m
		}
		prefix := m[idx[2]:idx[3]]
		v := m[idx[4]:idx[5]]
		// content 属性常是 meta 描述（如 viewport 的 width=device-width），
		// 不能把普通文本当相对 URL 改写；仅改写其中明确的绝对/根/协议相对 URL
		allowPlainRelative := attrNameFromPrefix(prefix) != "content"
		target := rewriteURLValueEx(v, baseURL, allowPlainRelative)
		if target == nil {
			return m
		}
		out := make([]byte, 0, len(m)+64)
		out = append(out, prefix...)
		out = append(out, target...)
		return out
	})
	body = cssValueRe.ReplaceAllFunc(body, func(m []byte) []byte {
		idx := cssValueRe.FindSubmatchIndex(m)
		if len(idx) < 4 {
			return m
		}
		prefix := m[idx[2]:idx[3]]
		v := m[idx[4]:idx[5]]
		target := rewriteURLValue(v, baseURL)
		if target == nil {
			return m
		}
		out := make([]byte, 0, len(m)+64)
		out = append(out, prefix...)
		out = append(out, target...)
		return out
	})
	body = rewriteSrcset(body, baseURL)
	return body
}

// isDotRelative 判断值是否为含 .. 段的纯相对路径（这类路径被浏览器相对
// <base> 解析时会归一化掉代理路径里的编码段，必须服务端改写）。
func isDotRelative(v []byte) bool {
	if len(v) == 0 {
		return false
	}
	first := v[0]
	if first == '/' || first == '#' || first == '?' {
		return false
	}
	// 带 scheme 的（mailto:、data:、javascript: 等）不改写
	if i := bytes.IndexByte(v, ':'); i > 0 {
		schemeOK := true
		for j := 0; j < i; j++ {
			c := v[j]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.') {
				schemeOK = false
				break
			}
		}
		if schemeOK {
			return false
		}
	}
	for _, seg := range strings.Split(string(v), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func attrNameFromPrefix(prefix []byte) string {
	s := strings.TrimRight(string(prefix), "=\"' \t\r\n")
	if i := strings.LastIndexAny(s, " \t\r\n"); i >= 0 {
		s = s[i+1:]
	}
	return strings.ToLower(s)
}

// rewriteURLValue 返回 v 改写后的代理路径；无需改写（data:、锚点等）时返回 nil。
func rewriteURLValue(v []byte, baseURL string) []byte {
	return rewriteURLValueEx(v, baseURL, true)
}

func rewriteURLValueEx(v []byte, baseURL string, allowPlainRelative bool) []byte {
	switch {
	case bytes.HasPrefix(v, []byte("http://")) || bytes.HasPrefix(v, []byte("https://")):
		// 绝对地址（主要供 srcset 多条目使用；普通属性已被 attrURLRe 先改写）
		return proxyPathFor(v)
	case isRootRelative(v):
		return proxyPathFor(append([]byte(originOf(baseURL)), v...))
	case isProtocolRelative(v):
		// //host/path → https://host/path（原页面为 https）
		return proxyPathFor(append([]byte("https:"), v...))
	case isDotRelative(v):
		// ../xxx → 按页面目录解析成绝对地址再改写
		return resolveAndProxy(v, baseURL)
	default:
		// 普通相对路径（如 sub.html、static/a.js）：<base> 现在固定指向目标
		// origin 根，无法再替页面目录解析相对路径，必须按当前页面/资源 URL
		// 解析成绝对地址后显式改写
		if len(v) == 0 || !allowPlainRelative {
			return nil
		}
		switch v[0] {
		case '#', '?':
			return nil
		}
		if hasSchemePrefix(v) {
			return nil
		}
		return resolveAndProxy(v, baseURL)
	}
}

// resolveAndProxy 按 baseURL 解析相对地址 v 并转换成代理路径；解析失败或
// 结果不是 http(s) 时返回 nil。
func resolveAndProxy(v []byte, baseURL string) []byte {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil
	}
	rel, err := url.Parse(string(v))
	if err != nil {
		return nil
	}
	resolved := base.ResolveReference(rel)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return nil
	}
	return proxyPathFor([]byte(resolved.String()))
}

// hasSchemePrefix 判断值是否以 URL scheme 开头（javascript:、data:、mailto: 等）。
func hasSchemePrefix(v []byte) bool {
	for i, c := range v {
		if c == ':' {
			return i > 0
		}
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.') {
			return false
		}
	}
	return false
}

// rewriteSrcset 逐个改写 srcset 多条目里的 URL（跳过已改写的代理路径）。
func rewriteSrcset(body []byte, baseURL string) []byte {
	return srcsetValueRe.ReplaceAllFunc(body, func(m []byte) []byte {
		idx := srcsetValueRe.FindSubmatchIndex(m)
		if len(idx) < 4 {
			return m
		}
		prefix := m[idx[2]:idx[3]]
		val := string(m[idx[4]:idx[5]])
		parts := strings.Split(val, ",")
		changed := false
		for i, p := range parts {
			trimmed := strings.TrimLeft(p, " \t")
			sp := strings.IndexAny(trimmed, " \t")
			if sp < 0 {
				sp = len(trimmed)
			}
			urlPart := trimmed[:sp]
			target := rewriteURLValue([]byte(urlPart), baseURL)
			if target == nil {
				continue
			}
			parts[i] = strings.Replace(p, urlPart, string(target), 1)
			changed = true
		}
		if !changed {
			return m
		}
		out := make([]byte, 0, len(m)+128)
		out = append(out, prefix...)
		out = append(out, strings.Join(parts, ",")...)
		return out
	})
}

// proxyPathFor 把目标 URL 转换为代理路径：
// /spark-proxy/<token>/<base64url(origin 根)>/<目标路径>?<查询串>。
// 编码段只含 origin，路径与查询串保持明文原结构，保证 SPA 路由、刷新、
// location.search 与相对路径解析都按目标站点原本的层级工作。
func proxyPathFor(raw []byte) []byte {
	pp := proxyPrefix()
	parsed, err := url.Parse(string(raw))
	if err == nil && parsed.Scheme != "" && parsed.Host != "" {
		enc := base64.RawURLEncoding.EncodeToString([]byte(parsed.Scheme + "://" + parsed.Host + "/"))
		p := strings.TrimPrefix(parsed.EscapedPath(), "/")
		out := make([]byte, 0, len(pp)+len(enc)+len(p)+8)
		out = append(out, pp...)
		out = append(out, enc...)
		out = append(out, '/')
		out = append(out, p...)
		if parsed.RawQuery != "" {
			out = append(out, '?')
			out = append(out, parsed.RawQuery...)
		}
		if parsed.Fragment != "" {
			out = append(out, '#')
			out = append(out, parsed.EscapedFragment()...)
		}
		return out
	}
	// 无法解析为绝对 URL 时退回旧格式（整段编码，便于容错）
	enc := base64.RawURLEncoding.EncodeToString(raw)
	out := make([]byte, 0, len(pp)+len(enc)+1)
	out = append(out, pp...)
	out = append(out, enc...)
	out = append(out, '/')
	return out
}

// stripCSPMeta removes <meta http-equiv="Content-Security-Policy"> tags,
// which would otherwise block resources loaded through the proxy.
func stripCSPMeta(body []byte) []byte {
	return cspMetaRe.ReplaceAll(body, nil)
}

// stripReferrerMeta removes <meta name="referrer"> tags so root-relative XHR /
// WebSocket requests keep sending Referer to the local proxy catch-all route.
func stripReferrerMeta(body []byte) []byte {
	return referrerMetaRe.ReplaceAll(body, nil)
}

// injectBaseTag inserts a <base> element right after the opening <head> (or
// before <html> when <head> is missing). Per HTML spec the first <base> wins,
// so injecting before any existing one makes relative links go through proxy.
// proxyNavBridgeScript 在代理页面内运行（仅作为 iframe 时生效），
// 监听 history.pushState/replaceState、popstate、hashchange 与 load，
// 把当前地址 postMessage 给父页面。脚本注入在页面自身脚本之前，
// 因此能包住后续所有 SPA 路由变化。
const proxyNavBridgeScript = `<script data-spark-proxy-bridge="1">(function(){try{if(window.parent===window)return;var last="";function send(){var h=String(location.href);if(h===last)return;last=h;try{window.parent.postMessage({__sparkProxyNav:1,href:h},"*")}catch(e){}}["pushState","replaceState"].forEach(function(k){var f=history[k];if(typeof f!=="function")return;history[k]=function(){var r=f.apply(this,arguments);try{send()}catch(e){}return r}});window.addEventListener("popstate",send);window.addEventListener("hashchange",send);window.addEventListener("load",send);send()}catch(e){}})();</script>`

// injectNavBridge 把导航桥接脚本注入到 <head> 起始之后（无 head 时前置）。
func injectNavBridge(body []byte) []byte {
	script := []byte(proxyNavBridgeScript)
	if i := bytes.Index(body, []byte("<head")); i >= 0 {
		if j := bytes.IndexByte(body[i:], '>'); j >= 0 {
			pos := i + j + 1
			out := make([]byte, 0, len(body)+len(script))
			out = append(out, body[:pos]...)
			out = append(out, script...)
			out = append(out, body[pos:]...)
			return out
		}
	}
	out := make([]byte, 0, len(body)+len(script))
	out = append(out, script...)
	out = append(out, body...)
	return out
}

func injectBaseTag(body []byte, baseHref string) []byte {
	base := []byte(`<base href="` + baseHref + `">`)
	if i := bytes.Index(body, []byte("<head")); i >= 0 {
		// 找到 <head ...> 的结束 >，在其后插入
		if j := bytes.IndexByte(body[i:], '>'); j >= 0 {
			pos := i + j + 1
			out := make([]byte, 0, len(body)+len(base)+1)
			out = append(out, body[:pos]...)
			out = append(out, base...)
			out = append(out, body[pos:]...)
			return out
		}
	}
	if i := bytes.Index(body, []byte("<html")); i >= 0 {
		if j := bytes.IndexByte(body[i:], '>'); j >= 0 {
			pos := i + j + 1
			out := make([]byte, 0, len(body)+len(base)+1)
			out = append(out, body[:pos]...)
			out = append(out, base...)
			out = append(out, body[pos:]...)
			return out
		}
	}
	// 没有 head/html 标签（纯文本片段等），直接前置，多数页面仍可工作
	out := make([]byte, 0, len(body)+len(base))
	out = append(out, base...)
	out = append(out, body...)
	return out
}
