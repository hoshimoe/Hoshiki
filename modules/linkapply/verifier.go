package linkapply

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/proxy"
	"golang.org/x/net/publicsuffix"
)

const maxHTMLBodyBytes = 2 << 20 // 2 MiB

var (
	errBlockedTarget       = errors.New("target address is blocked by SSRF policy")
	errTooManyHops         = errors.New("too many redirects")
	errCrossDomainRedirect = errors.New("redirect left applicant domain")
	ipv6GlobalUnicast      = netip.MustParsePrefix("2000::/3")
	blockedIPv4Prefixes    = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
	blockedIPv6Prefixes = []netip.Prefix{
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("3fff::/20"),
	}
)

// VerifyOptions controls runtime context around backlink verification.
// AllowLoopback is strictly for in-process Go tests and is never exposed to
// configuration or HTTP inputs.
type VerifyOptions struct {
	FallbackTargetURL string
	AllowLoopback     bool
}

// ValidatePublicURL verifies that raw is a clean http(s) URL pointing to a
// public network target (unless allowLoopback is set for unit tests).
func ValidatePublicURL(raw string, allowLoopback bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 || !validText(trimmed, false) {
		return nil, errors.New("網址格式無效")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, errors.New("無法解析網址")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("網址必須使用 http:// 或 https://")
	}
	if u.User != nil {
		return nil, errors.New("網址不可包含帳號或密碼資訊")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return nil, errors.New("網址缺少網域名稱")
	}
	if portStr := u.Port(); portStr != "" {
		port, convErr := strconv.Atoi(portStr)
		if convErr != nil || port < 1 || port > 65535 {
			return nil, errors.New("網址連接埠無效")
		}
	}
	if !allowLoopback {
		if isBlockedHost(host) {
			return nil, errBlockedTarget
		}
		if addr, err := netip.ParseAddr(host); err == nil && isBlockedAddr(addr) {
			return nil, errBlockedTarget
		}
		if ip := net.ParseIP(host); ip != nil && isBlockedIP(ip) {
			return nil, errBlockedTarget
		}
	}
	return u, nil
}

func isBlockedHost(host string) bool {
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".home.arpa") || strings.HasSuffix(host, ".lan") {
		return true
	}
	if net.ParseIP(host) == nil && !strings.Contains(host, ".") {
		return true
	}
	return false
}

func isBlockedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.Is4() {
		if !addr.IsGlobalUnicast() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
			return true
		}
		for _, blocked := range blockedIPv4Prefixes {
			if blocked.Contains(addr) {
				return true
			}
		}
		return false
	}
	if !ipv6GlobalUnicast.Contains(addr) {
		return true
	}
	for _, blocked := range blockedIPv6Prefixes {
		if blocked.Contains(addr) {
			return true
		}
	}
	return false
}

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return isBlockedAddr(addr)
}

func resolvePublicAddrs(ctx context.Context, host string, allowLoopback bool) ([]netip.Addr, error) {
	cleanHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if !allowLoopback && isBlockedHost(cleanHost) {
		return nil, errBlockedTarget
	}
	if addr, err := netip.ParseAddr(cleanHost); err == nil {
		if !allowLoopback && isBlockedAddr(addr) {
			return nil, errBlockedTarget
		}
		return []netip.Addr{addr.Unmap()}, nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", cleanHost)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, errors.New("dns returned no addresses")
	}
	allowed := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if !allowLoopback && isBlockedAddr(a) {
			return nil, errBlockedTarget
		}
		allowed = append(allowed, a.Unmap())
	}
	return allowed, nil
}

// RegistrableDomain extracts the registrable domain (eTLD+1) for a URL host.
func RegistrableDomain(host string) string {
	clean := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if clean == "" {
		return ""
	}
	if ip := net.ParseIP(clean); ip != nil {
		return clean
	}
	if etld, err := publicsuffix.EffectiveTLDPlusOne(clean); err == nil && etld != "" {
		return etld
	}
	return clean
}

func stripWWW(host string) string {
	clean := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return strings.TrimPrefix(clean, "www.")
}

// SameDomain checks whether verifyURL belongs to the same domain as siteURL
// under mode ("registrable" or "exact_host"), returning the canonical domain key.
func SameDomain(siteURL, verifyURL *url.URL, mode string) (string, bool) {
	if siteURL == nil || verifyURL == nil {
		return "", false
	}
	siteHost := strings.ToLower(strings.TrimSuffix(siteURL.Hostname(), "."))
	verifyHost := strings.ToLower(strings.TrimSuffix(verifyURL.Hostname(), "."))
	if siteHost == "" || verifyHost == "" {
		return "", false
	}
	domain := RegistrableDomain(siteHost)
	switch mode {
	case SameDomainExactHost:
		return domain, stripWWW(siteHost) == stripWWW(verifyHost)
	default:
		// Registrable eTLD+1 match: prevents cross-tenant hosting bypasses like
		// alice.github.io verifying against bob.github.io while permitting
		// blog.example.com <-> links.example.com.
		return domain, domain != "" && domain == RegistrableDomain(verifyHost)
	}
}

// CanonicalSiteKey normalizes a site URL for duplicate friend detection.
func CanonicalSiteKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	host := stripWWW(u.Hostname())
	port := u.Port()
	if port != "" && port != "80" && port != "443" {
		host += ":" + port
	}
	p := strings.TrimRight(u.Path, "/")
	return host + p
}

// Verify checks domain ownership, fetches verifyURL (optionally via configured
// proxy), and scans the returned HTML for a backlink to any configured target.
func Verify(ctx context.Context, cfg Config, rawSiteURL, rawVerifyURL string, opts VerifyOptions) CheckReport {
	return verifyInternal(ctx, cfg, rawSiteURL, rawVerifyURL, opts, true)
}

// TestFetch tests fetching any URL using cfg (proxy, timeout, targets) without
// enforcing the same-domain constraint against a separate site URL.
func TestFetch(ctx context.Context, cfg Config, targetPageURL string, opts VerifyOptions) CheckReport {
	return verifyInternal(ctx, cfg, targetPageURL, targetPageURL, opts, false)
}

func verifyInternal(ctx context.Context, cfg Config, rawSiteURL, rawVerifyURL string, opts VerifyOptions, enforceSameDomain bool) CheckReport {
	start := time.Now()
	report := CheckReport{CheckedAt: start.UTC()}
	finish := func(r CheckReport) CheckReport {
		r.LatencyMs = time.Since(start).Milliseconds()
		return r
	}

	siteU, err := ValidatePublicURL(rawSiteURL, opts.AllowLoopback)
	if err != nil {
		if errors.Is(err, errBlockedTarget) {
			report.FailureCode = "ssrf_blocked"
			report.FailureMessage = "網站網址不可指向本機或私有內網位址"
		} else {
			report.FailureCode = "invalid_url"
			report.FailureMessage = "網站網址無效：" + err.Error()
		}
		return finish(report)
	}
	verifyU, err := ValidatePublicURL(rawVerifyURL, opts.AllowLoopback)
	if err != nil {
		if errors.Is(err, errBlockedTarget) {
			report.FailureCode = "ssrf_blocked"
			report.FailureMessage = "友鏈驗證頁網址不可指向本機或私有內網位址"
		} else {
			report.FailureCode = "invalid_url"
			report.FailureMessage = "友鏈驗證頁網址無效：" + err.Error()
		}
		return finish(report)
	}
	if enforceSameDomain {
		if _, same := SameDomain(siteU, verifyU, cfg.SameDomainMode); !same {
			report.FailureCode = "same_domain_mismatch"
			if cfg.SameDomainMode == SameDomainExactHost {
				report.FailureMessage = "友鏈驗證頁必須與申請網站使用相同主機網域"
			} else {
				report.FailureMessage = "友鏈驗證頁必須與申請網站位於同一主網域下"
			}
			return finish(report)
		}
	}

	targets := resolveTargets(cfg, opts.FallbackTargetURL)
	if len(targets) == 0 {
		report.FailureCode = "no_required_targets"
		report.FailureMessage = "站長尚未設定需要包含的本站連結目標"
		return finish(report)
	}

	timeoutSec := cfg.TimeoutSeconds
	if timeoutSec < 3 || timeoutSec > 30 {
		timeoutSec = 15
	}
	fetchCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	var redirectOwner *url.URL
	if enforceSameDomain {
		redirectOwner = siteU
	}
	body, finalURL, statusCode, viaProxy, usedFallback, fetchErr := fetchPage(fetchCtx, cfg, verifyU.String(), redirectOwner, opts.AllowLoopback)
	report.ViaProxy = viaProxy
	report.UsedFallback = usedFallback
	report.HTTPStatus = statusCode
	report.FinalURL = finalURL

	if fetchErr != nil {
		if errors.Is(fetchErr, errBlockedTarget) {
			report.FailureCode = "ssrf_blocked"
			report.FailureMessage = "目標頁面或重新導向位址指向受限制的私有網路"
		} else if errors.Is(fetchErr, errCrossDomainRedirect) {
			report.FailureCode = "redirect_cross_domain"
			report.FailureMessage = "驗證頁重新導向到了其他網域，無法證明該頁面歸屬申請網站"
		} else if errors.Is(fetchErr, errTooManyHops) {
			report.FailureCode = "too_many_redirects"
			report.FailureMessage = "目標頁面重新導向次數過多"
		} else if errors.Is(fetchErr, context.DeadlineExceeded) {
			report.FailureCode = "fetch_timeout"
			report.FailureMessage = fmt.Sprintf("連線逾時（超過 %d 秒），請確認該頁面可公開存取後再試", timeoutSec)
		} else {
			report.FailureCode = "fetch_failed"
			report.FailureMessage = "無法抓取目標驗證頁：" + summarizeFetchError(fetchErr)
		}
		return finish(report)
	}

	if statusCode < 200 || statusCode >= 300 {
		report.FailureCode = "http_status"
		report.FailureMessage = fmt.Sprintf("目標頁面回傳 HTTP %d，需為可正常開啟的 2xx 頁面", statusCode)
		return finish(report)
	}

	baseURL, err := url.Parse(finalURL)
	if err != nil || baseURL.Host == "" {
		baseURL = verifyU
	}
	if enforceSameDomain {
		if _, same := SameDomain(siteU, baseURL, cfg.SameDomainMode); !same {
			report.FailureCode = "redirect_cross_domain"
			report.FailureMessage = "驗證頁最終落點網域與申請網站不符"
			return finish(report)
		}
	}
	scan := scanBacklinks(body, baseURL, targets, cfg.MatchMode, cfg.RejectNofollow)
	report.PageTitle = scan.Title
	report.CheckedLinks = scan.Anchors
	isJSON := looksLikeJSON(body)
	// HTML quoted inside JSON is escaped, so its rel cannot be read reliably.
	if scan.Matched && !(isJSON && cfg.RejectNofollow) {
		report.Verified = true
		report.MatchSource = "anchor"
		report.MatchedURL = scan.MatchedURL
		report.MatchedText = scan.MatchedText
		report.MatchedRel = scan.MatchedRel
		return finish(report)
	}
	isMarkup := !isJSON && looksLikeMarkup(body)
	var embCount int
	var embMatched string
	if !isMarkup {
		embCount, embMatched = scanEmbeddedURLs(string(body), targets, cfg.MatchMode)
	} else if scan.DataScripts != "" {
		embCount, embMatched = scanEmbeddedURLs(scan.DataScripts, targets, cfg.MatchMode)
	}
	report.CheckedLinks += embCount
	// A URL inside JSON carries no rel, and pages embed visitor-written text
	// (comments, reviews) in it. When nofollow links do not count, neither can a
	// match that hides whether it was one.
	if embMatched != "" && cfg.RejectNofollow && !scan.NofollowOnly {
		report.FailureCode = "nofollow_unverifiable"
		report.FailureMessage = "只在頁面的 JSON 資料中找到本站網址，無法確認連結是否帶有 rel=\"nofollow\"，依本站規則無法自動通過。請改填可直接看到本站連結的頁面。"
		report.MatchedURL = embMatched
		return finish(report)
	}
	if embMatched != "" && !cfg.RejectNofollow {
		report.Verified = true
		report.MatchedURL = embMatched
		if !isMarkup {
			report.MatchSource = "data_document"
			report.MatchedText = "（JSON／文字資料）"
		} else {
			report.MatchSource = "embedded_data"
			report.MatchedText = "（頁面內嵌 JSON 資料）"
		}
		return finish(report)
	}
	if scan.NofollowOnly {
		report.FailureCode = "nofollow_rejected"
		report.FailureMessage = "已找到本站連結，但該連結帶有 rel=\"nofollow\"，依本站規則無法自動通過"
		report.MatchedURL = scan.MatchedURL
		report.MatchedText = scan.MatchedText
		report.MatchedRel = scan.MatchedRel
		return finish(report)
	}
	if isMarkup && scan.Anchors <= 3 && scan.ScriptSrc && scan.MountShell {
		report.FailureCode = "client_rendered"
		report.FailureMessage = fmt.Sprintf("驗證頁是需要 JavaScript 才會顯示內容的單頁應用（伺服器抓到的 HTML 只有 %d 個連結），無法直接看到友鏈列表。請改填可直接看到本站連結的頁面", scan.Anchors)
		if cfg.RejectNofollow {
			report.FailureMessage += "。"
		} else {
			report.FailureMessage += "，或填寫同一主網域下輸出友鏈資料的 JSON／RSS 網址。"
		}
		return finish(report)
	}
	report.FailureCode = "link_not_found"
	report.FailureMessage = fmt.Sprintf("已成功開啟驗證頁（檢查了 %d 個連結），但尚未找到指向本站（%s）的連結", report.CheckedLinks, formatTargetList(targets))
	return finish(report)
}

func resolveTargets(cfg Config, fallback string) []*url.URL {
	rawList := cfg.RequiredTargets
	if len(rawList) == 0 && strings.TrimSpace(cfg.SiteURL) != "" {
		rawList = []string{cfg.SiteURL}
	}
	if len(rawList) == 0 && strings.TrimSpace(fallback) != "" {
		rawList = []string{fallback}
	}
	out := make([]*url.URL, 0, len(rawList))
	for _, raw := range rawList {
		norm, err := normalizeTargetURL(raw)
		if err != nil || norm == "" {
			continue
		}
		if u, err := url.Parse(norm); err == nil && u.Hostname() != "" {
			out = append(out, u)
		}
	}
	return out
}

func formatTargetList(targets []*url.URL) string {
	parts := make([]string, 0, len(targets))
	for _, t := range targets {
		parts = append(parts, t.String())
	}
	return strings.Join(parts, " / ")
}

func summarizeFetchError(err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "連線逾時"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "網域 DNS 解析失敗"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 160 {
		msg = msg[:160] + "…"
	}
	if msg == "" {
		return "連線失敗"
	}
	return msg
}

func fetchPage(ctx context.Context, cfg Config, targetURL string, redirectOwner *url.URL, allowLoopback bool) (body []byte, finalURL string, status int, viaProxy bool, usedFallback bool, err error) {
	proxyRaw := strings.TrimSpace(cfg.ProxyURL)
	if proxyRaw != "" {
		body, finalURL, status, err = doFetch(ctx, cfg, targetURL, proxyRaw, redirectOwner, allowLoopback)
		if err == nil || !cfg.ProxyFallbackDirect || errors.Is(err, errBlockedTarget) || errors.Is(err, errTooManyHops) || errors.Is(err, errCrossDomainRedirect) {
			return body, finalURL, status, true, false, err
		}
		// Fallback to direct connection when proxy transport fails and fallback is enabled.
		body, finalURL, status, err = doFetch(ctx, cfg, targetURL, "", redirectOwner, allowLoopback)
		return body, finalURL, status, false, true, err
	}
	body, finalURL, status, err = doFetch(ctx, cfg, targetURL, "", redirectOwner, allowLoopback)
	return body, finalURL, status, false, false, err
}

func doFetch(ctx context.Context, cfg Config, targetURL, proxyRaw string, redirectOwner *url.URL, allowLoopback bool) ([]byte, string, int, error) {
	transport, err := buildTransport(proxyRaw, allowLoopback)
	if err != nil {
		return nil, "", 0, err
	}
	defer transport.CloseIdleConnections()

	maxRedirects := cfg.MaxRedirects
	if maxRedirects < 0 {
		maxRedirects = 5
	}
	if proxyRaw != "" && !allowLoopback {
		parsed, pErr := url.Parse(targetURL)
		if pErr != nil || parsed.Hostname() == "" {
			return nil, "", 0, errBlockedTarget
		}
		if _, rErr := resolvePublicAddrs(ctx, parsed.Hostname(), false); rErr != nil {
			return nil, "", 0, rErr
		}
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errTooManyHops
			}
			if _, vErr := ValidatePublicURL(req.URL.String(), allowLoopback); vErr != nil {
				return errBlockedTarget
			}
			if proxyRaw != "" && !allowLoopback {
				if _, rErr := resolvePublicAddrs(req.Context(), req.URL.Hostname(), false); rErr != nil {
					return errBlockedTarget
				}
			}
			if redirectOwner != nil {
				if _, same := SameDomain(redirectOwner, req.URL, cfg.SameDomainMode); !same {
					return errCrossDomainRedirect
				}
			}
			return nil
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", 0, err
	}
	ua := strings.TrimSpace(cfg.UserAgent)
	if ua == "" {
		ua = DefaultUserAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-TW,zh;q=0.9,en;q=0.8")

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()

	finalURL := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxHTMLBodyBytes))
	if readErr != nil {
		return nil, finalURL, resp.StatusCode, readErr
	}
	return data, finalURL, resp.StatusCode, nil
}

func buildTransport(proxyRaw string, allowLoopback bool) (*http.Transport, error) {
	baseDialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 15 * time.Second,
	}
	tr := &http.Transport{
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		MaxIdleConns:          4,
		DisableKeepAlives:     true,
	}

	if proxyRaw == "" {
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return safeDialContext(ctx, baseDialer, network, addr, allowLoopback)
		}
		return tr, nil
	}

	pu, err := url.Parse(proxyRaw)
	if err != nil || pu.Host == "" {
		return nil, errors.New("代理網址設定無效")
	}
	switch strings.ToLower(pu.Scheme) {
	case "http", "https":
		tr.Proxy = http.ProxyURL(pu)
		tr.DialContext = baseDialer.DialContext
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if pu.User != nil {
			pass, _ := pu.User.Password()
			auth = &proxy.Auth{User: pu.User.Username(), Password: pass}
		}
		socksDialer, err := proxy.SOCKS5("tcp", pu.Host, auth, baseDialer)
		if err != nil {
			return nil, err
		}
		var dialFn func(context.Context, string, string) (net.Conn, error)
		if ctxDialer, ok := socksDialer.(proxy.ContextDialer); ok {
			dialFn = ctxDialer.DialContext
		} else {
			dialFn = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return socksDialer.Dial(network, addr)
			}
		}
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if allowLoopback {
				return dialFn(ctx, network, addr)
			}
			host, port, sErr := net.SplitHostPort(addr)
			if sErr != nil {
				return nil, sErr
			}
			addrs, rErr := resolvePublicAddrs(ctx, host, false)
			if rErr != nil {
				return nil, rErr
			}
			var lastErr error
			for _, a := range addrs {
				conn, dErr := dialFn(ctx, network, net.JoinHostPort(a.String(), port))
				if dErr == nil {
					return conn, nil
				}
				lastErr = dErr
			}
			return nil, lastErr
		}
	default:
		return nil, errors.New("不支援的代理協定")
	}
	return tr, nil
}

func safeDialContext(ctx context.Context, dialer *net.Dialer, network, addr string, allowLoopback bool) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	addrs, err := resolvePublicAddrs(ctx, host, allowLoopback)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, a := range addrs {
		conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
		if dErr == nil {
			return conn, nil
		}
		lastErr = dErr
	}
	return nil, lastErr
}

type scanResult struct {
	Title        string
	CheckedLinks int
	Anchors      int
	ScriptSrc    bool
	MountShell   bool
	DataScripts  string
	Matched      bool
	NofollowOnly bool
	MatchedURL   string
	MatchedText  string
	MatchedRel   string
}

var (
	embeddedURLNormalizer = strings.NewReplacer(
		`\/`, `/`,
		`\u002F`, `/`,
		`\u002f`, `/`,
		`\u0026`, `&`,
		`&amp;`, `&`,
		`&#x2F;`, `/`,
		`&#47;`, `/`,
	)
	embeddedURLPattern = regexp.MustCompile(`(?i)https?://[a-z0-9.-]+(?::\d{1,5})?(?:/[^\s"'<>\\` + "`" + `)\]}]*)?`)
)

func looksLikeJSON(raw []byte) bool {
	trimmed := bytes.TrimLeft(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), " \t\r\n")
	return len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')
}

func looksLikeMarkup(raw []byte) bool {
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	trimmed = bytes.TrimLeft(trimmed, " \t\r\n")
	if len(trimmed) > 4096 {
		trimmed = trimmed[:4096]
	}
	head := strings.ToLower(string(trimmed))
	return strings.Contains(head, "<html") ||
		strings.Contains(head, "<!doctype html") ||
		strings.Contains(head, "<body") ||
		strings.Contains(head, "<a ")
}

func scanEmbeddedURLs(text string, targets []*url.URL, matchMode string) (int, string) {
	if strings.TrimSpace(text) == "" {
		return 0, ""
	}
	normalized := embeddedURLNormalizer.Replace(text)
	matches := embeddedURLPattern.FindAllString(normalized, 10000)
	count := 0
	for _, raw := range matches {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		scheme := strings.ToLower(u.Scheme)
		if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
			continue
		}
		count++
		if matchesAnyTarget(u, targets, matchMode) {
			return count, u.String()
		}
	}
	return count, ""
}

func scanBacklinks(rawHTML []byte, baseURL *url.URL, targets []*url.URL, matchMode string, rejectNofollow bool) scanResult {
	var res scanResult
	z := html.NewTokenizer(strings.NewReader(string(rawHTML)))

	skipDepth := 0
	inDataScript := false
	dataScriptDepth := 0
	var dataBuf strings.Builder
	inTitle := false
	inAnchor := false
	var titleBuf strings.Builder
	var anchorText strings.Builder
	var currentHref, currentRel string
	var nofollowFallback struct {
		found bool
		url   string
		text  string
		rel   string
	}

	commitAnchor := func() {
		if !inAnchor {
			return
		}
		inAnchor = false
		href := strings.TrimSpace(currentHref)
		rel := strings.TrimSpace(currentRel)
		text := strings.Join(strings.Fields(anchorText.String()), " ")
		if len(text) > 160 {
			text = text[:160]
		}
		currentHref = ""
		currentRel = ""
		anchorText.Reset()

		if href == "" || strings.HasPrefix(href, "#") {
			return
		}
		resolved, err := baseURL.Parse(href)
		if err != nil {
			return
		}
		scheme := strings.ToLower(resolved.Scheme)
		if scheme != "http" && scheme != "https" || resolved.Hostname() == "" {
			return
		}
		res.CheckedLinks++
		res.Anchors++
		if res.Matched {
			return
		}
		if matchesAnyTarget(resolved, targets, matchMode) {
			// A quote or backslash inside rel means this markup is escaped in a
			// script or data file, where the value is cut at its first space.
			if rejectNofollow && (hasRelToken(rel, "nofollow") || strings.ContainsAny(rel, "\\\"'")) {
				if !nofollowFallback.found {
					nofollowFallback.found = true
					nofollowFallback.url = resolved.String()
					nofollowFallback.text = text
					nofollowFallback.rel = rel
				}
				return
			}
			res.Matched = true
			res.MatchedURL = resolved.String()
			res.MatchedText = text
			res.MatchedRel = rel
		}
	}

	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			commitAnchor()
			break
		}
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			nameBytes, hasAttr := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if tag == "script" || tag == "style" || tag == "template" {
				if tag == "script" && skipDepth == 0 {
					var scriptSrc, scriptType, scriptID string
					for hasAttr {
						k, v, more := z.TagAttr()
						key := strings.ToLower(string(k))
						switch key {
						case "src":
							scriptSrc = strings.TrimSpace(string(v))
						case "type":
							scriptType = strings.TrimSpace(string(v))
						case "id":
							scriptID = strings.TrimSpace(string(v))
						}
						hasAttr = more
					}
					if scriptSrc != "" || strings.EqualFold(scriptType, "module") {
						res.ScriptSrc = true
					}
					if tt == html.StartTagToken {
						skipDepth++
						lowerType := strings.ToLower(scriptType)
						if lowerType == "application/json" || lowerType == "application/ld+json" || scriptID == "__NEXT_DATA__" || scriptID == "__NUXT_DATA__" {
							inDataScript = true
							dataScriptDepth = skipDepth
							if dataBuf.Len() > 0 && dataBuf.Len() < maxHTMLBodyBytes {
								dataBuf.WriteByte('\n')
							}
						}
					}
					continue
				}
				if tt == html.StartTagToken {
					skipDepth++
				}
				continue
			}
			if skipDepth > 0 {
				continue
			}
			if tag == "noscript" {
				res.MountShell = true
				continue
			}
			if tag == "div" {
				for hasAttr {
					k, v, more := z.TagAttr()
					if strings.EqualFold(string(k), "id") {
						switch strings.ToLower(strings.TrimSpace(string(v))) {
						case "app", "root", "__nuxt", "__next", "q-app":
							res.MountShell = true
						}
					}
					hasAttr = more
				}
				continue
			}
			if tag == "title" && tt == html.StartTagToken && res.Title == "" {
				inTitle = true
				continue
			}
			if tag == "a" {
				commitAnchor()
				var href, rel string
				for hasAttr {
					k, v, more := z.TagAttr()
					key := strings.ToLower(string(k))
					if key == "href" {
						href = string(v)
					} else if key == "rel" {
						rel = string(v)
					}
					hasAttr = more
				}
				currentHref = href
				currentRel = rel
				anchorText.Reset()
				inAnchor = true
				if tt == html.SelfClosingTagToken {
					commitAnchor()
				}
			}
		case html.EndTagToken:
			nameBytes, _ := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if tag == "script" || tag == "style" || tag == "template" {
				if inDataScript && skipDepth == dataScriptDepth {
					inDataScript = false
					dataScriptDepth = 0
				}
				if skipDepth > 0 {
					skipDepth--
				}
				continue
			}
			if tag == "title" && inTitle {
				inTitle = false
				res.Title = strings.Join(strings.Fields(titleBuf.String()), " ")
				if len(res.Title) > 160 {
					res.Title = res.Title[:160]
				}
			}
			if tag == "a" && inAnchor {
				commitAnchor()
			}
		case html.TextToken:
			if inDataScript {
				if rem := maxHTMLBodyBytes - dataBuf.Len(); rem > 0 {
					txt := z.Text()
					if len(txt) > rem {
						txt = txt[:rem]
					}
					dataBuf.Write(txt)
				}
				continue
			}
			if skipDepth > 0 {
				continue
			}
			if inTitle && titleBuf.Len() < 320 {
				titleBuf.Write(z.Text())
			}
			if inAnchor && anchorText.Len() < 320 {
				anchorText.Write(z.Text())
			}
		}
	}

	res.DataScripts = dataBuf.String()
	if !res.Matched && nofollowFallback.found {
		res.NofollowOnly = true
		res.MatchedURL = nofollowFallback.url
		res.MatchedText = nofollowFallback.text
		res.MatchedRel = nofollowFallback.rel
	}
	return res
}

func hasRelToken(rel, want string) bool {
	// Search engines also accept commas between the values.
	for _, token := range strings.Fields(strings.ReplaceAll(strings.ToLower(rel), ",", " ")) {
		if token == want {
			return true
		}
	}
	return false
}

func matchesAnyTarget(link *url.URL, targets []*url.URL, mode string) bool {
	linkHost := strings.ToLower(strings.TrimSuffix(link.Hostname(), "."))
	linkPath := cleanMatchPath(link.Path)
	for _, target := range targets {
		targetHost := strings.ToLower(strings.TrimSuffix(target.Hostname(), "."))
		if !hostMatchesTarget(linkHost, targetHost) {
			continue
		}
		if mode != MatchExact {
			return true
		}
		targetPath := cleanMatchPath(target.Path)
		if targetPath == "" {
			if linkPath == "" {
				return true
			}
			continue
		}
		if linkPath == targetPath || strings.HasPrefix(linkPath, targetPath+"/") {
			return true
		}
	}
	return false
}

func hostMatchesTarget(linkHost, targetHost string) bool {
	if linkHost == targetHost {
		return true
	}
	// Allow www.<target> <-> <target> equivalence when target is an apex or www host.
	if stripWWW(linkHost) == stripWWW(targetHost) {
		return true
	}
	return false
}

func cleanMatchPath(p string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(p), "/")
	if trimmed == "" || trimmed == "/" {
		return ""
	}
	return trimmed
}
