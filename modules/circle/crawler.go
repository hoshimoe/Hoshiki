package circle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

const (
	maxRobotsBytes = 256 << 10 // 256 KiB
	maxHTMLBytes   = 512 << 10 // 512 KiB
	maxFeedBytes   = 2 << 20   // 2 MiB
)

var (
	errBlockedTarget    = errors.New("target address is blocked by SSRF policy")
	errTooManyHops      = errors.New("too many redirects")
	ipv6GlobalUnicast   = netip.MustParsePrefix("2000::/3")
	blockedIPv4Prefixes = []netip.Prefix{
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

	// Common RSS/Atom/JSON-Feed endpoints probed when a friend has no rss_url
	// configured and HTML discovery finds no <link rel="alternate">.
	CommonFeedPaths = []string{
		"/feed/",
		"/feed",
		"/rss.xml",
		"/atom.xml",
		"/feed.xml",
		"/index.xml",
		"/rss/",
		"/rss",
		"/feed.json",
		"/rss2.xml",
		"/blog/feed/",
		"/blog/rss.xml",
		"/blog/atom.xml",
	}
)

// CrawlOptions holds runtime context. AllowLoopback is strictly for in-process
// Go tests and is never exposed through configuration or HTTP inputs.
type CrawlOptions struct {
	PublicURL        string
	AllowLoopback    bool
	ForceRediscovery bool
}

type CrawlResult struct {
	Source      Source
	Items       []FeedItem
	NotModified bool
	ClearItems  bool
}

// ValidatePublicURL enforces http/https and blocks loopback/private/SSRF targets.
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

type fetchResponse struct {
	Body         []byte
	FinalURL     string
	StatusCode   int
	Headers      http.Header
	ViaProxy     bool
	UsedFallback bool
	LatencyMs    int64
}

func (r fetchResponse) isNotModified() bool { return r.StatusCode == http.StatusNotModified }

func fetchURL(ctx context.Context, cfg Config, targetURL, acceptHeader, etag, lastMod string, maxBytes int64, opts CrawlOptions) (fetchResponse, error) {
	if _, err := ValidatePublicURL(targetURL, opts.AllowLoopback); err != nil {
		return fetchResponse{}, err
	}
	timeoutSec := cfg.TimeoutSeconds
	if timeoutSec < 3 || timeoutSec > 30 {
		timeoutSec = 15
	}
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	start := time.Now()
	proxyRaw := strings.TrimSpace(cfg.ProxyURL)
	if proxyRaw != "" {
		resp, err := doFetch(reqCtx, cfg, targetURL, proxyRaw, acceptHeader, etag, lastMod, maxBytes, opts)
		resp.ViaProxy = true
		resp.LatencyMs = time.Since(start).Milliseconds()
		if err == nil || !cfg.ProxyFallbackDirect || errors.Is(err, errBlockedTarget) || errors.Is(err, errTooManyHops) {
			return resp, err
		}
		resp, err = doFetch(reqCtx, cfg, targetURL, "", acceptHeader, etag, lastMod, maxBytes, opts)
		resp.ViaProxy = false
		resp.UsedFallback = true
		resp.LatencyMs = time.Since(start).Milliseconds()
		return resp, err
	}
	resp, err := doFetch(reqCtx, cfg, targetURL, "", acceptHeader, etag, lastMod, maxBytes, opts)
	resp.ViaProxy = false
	resp.LatencyMs = time.Since(start).Milliseconds()
	return resp, err
}

func doFetch(ctx context.Context, cfg Config, targetURL, proxyRaw, acceptHeader, etag, lastMod string, maxBytes int64, opts CrawlOptions) (fetchResponse, error) {
	tr, err := buildTransport(proxyRaw, opts.AllowLoopback)
	if err != nil {
		return fetchResponse{}, err
	}
	defer tr.CloseIdleConnections()

	maxRedirects := cfg.MaxRedirects
	if maxRedirects < 0 {
		maxRedirects = 5
	}
	if proxyRaw != "" && !opts.AllowLoopback {
		parsed, pErr := url.Parse(targetURL)
		if pErr != nil || parsed.Hostname() == "" {
			return fetchResponse{}, errBlockedTarget
		}
		if _, rErr := resolvePublicAddrs(ctx, parsed.Hostname(), false); rErr != nil {
			return fetchResponse{}, rErr
		}
	}
	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errTooManyHops
			}
			if _, vErr := ValidatePublicURL(req.URL.String(), opts.AllowLoopback); vErr != nil {
				return errBlockedTarget
			}
			if proxyRaw != "" && !opts.AllowLoopback {
				if _, rErr := resolvePublicAddrs(req.Context(), req.URL.Hostname(), false); rErr != nil {
					return errBlockedTarget
				}
			}
			return nil
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return fetchResponse{}, err
	}
	req.Header.Set("User-Agent", cfg.EffectiveUserAgent(opts.PublicURL))
	if acceptHeader != "" {
		req.Header.Set("Accept", acceptHeader)
	}
	req.Header.Set("Accept-Language", "zh-TW,zh;q=0.9,en;q=0.8")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastMod != "" {
		req.Header.Set("If-Modified-Since", lastMod)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fetchResponse{}, err
	}
	defer resp.Body.Close()

	finalURL := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	var body []byte
	if resp.StatusCode != http.StatusNotModified {
		body, err = io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		if err != nil {
			return fetchResponse{FinalURL: finalURL, StatusCode: resp.StatusCode, Headers: resp.Header}, err
		}
	}
	return fetchResponse{
		Body:       body,
		FinalURL:   finalURL,
		StatusCode: resp.StatusCode,
		Headers:    resp.Header,
	}, nil
}

func buildTransport(proxyRaw string, allowLoopback bool) (*http.Transport, error) {
	baseDialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}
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

func fetchRobots(ctx context.Context, cfg Config, siteURL *url.URL, opts CrawlOptions) (RobotsPolicy, string, string) {
	if !cfg.RespectRobots {
		return RobotsPolicy{}, RobotsSkipped, "全域設定已關閉 robots.txt 檢查"
	}
	robotsU := &url.URL{Scheme: siteURL.Scheme, Host: siteURL.Host, Path: "/robots.txt"}
	resp, err := fetchURL(ctx, cfg, robotsU.String(), "text/plain, */*;q=0.5", "", "", maxRobotsBytes, opts)
	if err != nil {
		// Unreachable robots.txt: treat gracefully as error (allow crawl only if site itself works, per RFC 9309 2.3.1.4 soft handling for unreachable vs 5xx? Wait: RFC 9309 treats 4xx as allow, 5xx as disallow).
		return RobotsPolicy{}, RobotsError, "無法取得 robots.txt：" + summarizeError(err)
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return RobotsPolicy{}, RobotsNotFound, fmt.Sprintf("HTTP %d（無 robots.txt，預設允許）", resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return RobotsPolicy{ExplicitDisallowed: true, ExplicitReason: fmt.Sprintf("robots.txt 回傳 HTTP %d，依 RFC 9309 暫停抓取", resp.StatusCode)}, RobotsError, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RobotsPolicy{}, RobotsNotFound, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	policy := ParseRobots(string(resp.Body), cfg.EffectiveBotName(), siteURL)
	if policy.ExplicitDisallowed {
		return policy, RobotsDisallowed, policy.ExplicitReason
	}
	return policy, RobotsAllowed, ""
}

// CrawlSource executes the full Hoshiki Bot crawl flow for a single friend:
// policy check -> robots.txt -> explicit/discovered/auto-guessed RSS -> parse.
func CrawlSource(ctx context.Context, cfg Config, f FriendRef, stored *Source, opts CrawlOptions) CrawlResult {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	start := time.Now()
	now := start.UTC()
	src := MergeSourceWithFriend(cfg, f, stored)
	src.LastFetchedAt = now
	src.LastError = ""

	finish := func(res CrawlResult) CrawlResult {
		res.Source.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	// 1. Admin explicit disable or excluded category.
	if src.PolicyMode == StateDisabled {
		src.State = StateDisabled
		src.StateReason = "管理員手動禁用"
		return finish(CrawlResult{Source: src, ClearItems: true})
	}
	if src.PolicyMode == PolicyAuto && isCategoryExcluded(cfg.ExcludedCategories, f.Category) {
		src.State = StateDisabled
		src.StateReason = "所屬分類已於全域設定排除"
		return finish(CrawlResult{Source: src, ClearItems: true})
	}

	// Strip ?from=... query parameter when probing site root.
	siteU, err := ValidatePublicURL(f.URL, opts.AllowLoopback)
	if err != nil {
		src.LastError = "網站網址無效或受限：" + err.Error()
		return finish(CrawlResult{Source: src})
	}
	cleanSite := &url.URL{Scheme: siteU.Scheme, Host: siteU.Host, Path: siteU.Path}
	if cleanSite.Path == "" {
		cleanSite.Path = "/"
	}

	// 2. Fetch and apply site robots.txt (Hoshiki Bot protocol).
	robotsByHost := map[string]RobotsPolicy{}
	robotsPolicy, robotsStatus, robotsNote := fetchRobots(ctx, cfg, cleanSite, opts)
	robotsByHost[strings.ToLower(cleanSite.Host)] = robotsPolicy
	src.RobotsCheckedAt = now
	src.RobotsStatus = robotsStatus
	if robotsNote != "" {
		src.RobotsRule = robotsNote
	}
	if cfg.RespectRobots && robotsPolicy.ExplicitDisallowed {
		src.State = StateDisabled
		src.StateReason = robotsPolicy.ExplicitReason
		src.RobotsStatus = RobotsDisallowed
		src.RobotsRule = robotsPolicy.ExplicitReason
		return finish(CrawlResult{Source: src, ClearItems: true})
	}

	// Helper to verify a URL against its host's robots.txt.
	checkRobotsFor := func(rawTarget string) (bool, string) {
		if !cfg.RespectRobots {
			return true, ""
		}
		u, uErr := url.Parse(rawTarget)
		if uErr != nil || u.Host == "" {
			return false, "目標網址無效"
		}
		hostKey := strings.ToLower(u.Host)
		pol, ok := robotsByHost[hostKey]
		if !ok {
			var st, note string
			pol, st, note = fetchRobots(ctx, cfg, u, opts)
			robotsByHost[hostKey] = pol
			if st == RobotsDisallowed {
				return false, note
			}
		}
		return pol.Allowed(u.RequestURI())
	}

	// 3. Determine explicit RSS URL (if any).
	explicitURL := ""
	discoveryMethod := DiscoveryNone
	if src.PolicyMode == StateExplicitRSS && strings.TrimSpace(src.OverrideRSSURL) != "" {
		explicitURL = strings.TrimSpace(src.OverrideRSSURL)
		discoveryMethod = DiscoveryExplicitAdmin
	} else if strings.TrimSpace(src.OverrideRSSURL) != "" && src.PolicyMode == PolicyAuto {
		explicitURL = strings.TrimSpace(src.OverrideRSSURL)
		discoveryMethod = DiscoveryExplicitAdmin
	} else if strings.TrimSpace(f.RSSURL) != "" && src.PolicyMode != StateAutoGuess {
		explicitURL = strings.TrimSpace(f.RSSURL)
		discoveryMethod = DiscoveryExplicitFriend
	} else if robotsPolicy.ExplicitFeedURL != "" && src.PolicyMode != StateAutoGuess {
		explicitURL = robotsPolicy.ExplicitFeedURL
		discoveryMethod = DiscoveryHoshikiFeed
	}

	if explicitURL != "" {
		src.EffectiveRSSURL = explicitURL
		src.DiscoveryMethod = discoveryMethod
		allowed, rule := checkRobotsFor(explicitURL)
		if !allowed {
			src.State = StateDisabled
			src.RobotsStatus = RobotsDisallowed
			src.RobotsRule = rule
			src.StateReason = "robots.txt 禁止抓取該 RSS 路徑（" + rule + "）"
			return finish(CrawlResult{Source: src, ClearItems: true})
		}
		if rule != "" && src.RobotsRule == "" {
			src.RobotsRule = rule
		}
		res := fetchAndParseFeed(ctx, cfg, src, explicitURL, StateExplicitRSS, "明確指定 RSS 來源", opts)
		return finish(res)
	}

	// 4. No explicit RSS URL: auto-discover via HTML <link rel="alternate"> + common paths.
	if !cfg.AllowAutoGuess && src.PolicyMode != StateAutoGuess {
		src.State = StateAutoGuess
		src.StateReason = "未填寫 RSS 來源，且全域已關閉自動猜測"
		return finish(CrawlResult{Source: src})
	}

	// 4a. Reuse previously discovered RSS URL unless forcing rediscovery.
	if !opts.ForceRediscovery && src.DiscoveredRSSURL != "" {
		allowed, rule := checkRobotsFor(src.DiscoveredRSSURL)
		if !allowed {
			src.State = StateDisabled
			src.RobotsStatus = RobotsDisallowed
			src.RobotsRule = rule
			src.StateReason = "robots.txt 禁止抓取該 RSS 路徑（" + rule + "）"
			return finish(CrawlResult{Source: src, ClearItems: true})
		}
		targetState := StateFetchable
		if src.DiscoveryMethod == DiscoveryHoshikiFeed {
			targetState = StateExplicitRSS
		}
		res := fetchAndParseFeed(ctx, cfg, src, src.DiscoveredRSSURL, targetState, "已定位 RSS 來源並正常抓取", opts)
		if res.Source.LastError == "" {
			return finish(res)
		}
		// If cached feed broke (e.g. 404/changed), fall through to rediscover!
		src.ETag = ""
		src.LastModified = ""
	}

	// 4b. Inspect homepage HTML for Hoshiki-Bot opt-out, Hoshiki-Feed, and <link rel="alternate">.
	candidates := make([]struct {
		url    string
		method string
		state  string
	}, 0, len(CommonFeedPaths)+4)
	seenCand := map[string]bool{}
	addCand := func(rawURL, method, state string) {
		if rawURL == "" || seenCand[rawURL] || len(candidates) >= 12 {
			return
		}
		seenCand[rawURL] = true
		candidates = append(candidates, struct {
			url    string
			method string
			state  string
		}{url: rawURL, method: method, state: state})
	}

	homeAllowed, homeRule := checkRobotsFor(cleanSite.String())
	if !homeAllowed {
		src.State = StateDisabled
		src.RobotsStatus = RobotsDisallowed
		src.RobotsRule = homeRule
		src.StateReason = "robots.txt 禁止抓取站點首頁（" + homeRule + "）"
		return finish(CrawlResult{Source: src, ClearItems: true})
	}

	if homeResp, homeErr := fetchURL(ctx, cfg, cleanSite.String(), "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5", "", "", maxHTMLBytes, opts); homeErr == nil {
		src.ViaProxy = homeResp.ViaProxy
		homeBase, _ := url.Parse(homeResp.FinalURL)
		if homeBase == nil || homeBase.Host == "" {
			homeBase = cleanSite
		}
		if dis, reason, hdrFeed := CheckResponseBotHeaders(homeResp.Headers, homeBase, cfg.EffectiveBotName()); dis {
			src.State = StateDisabled
			src.RobotsStatus = RobotsDisallowed
			src.RobotsRule = reason
			src.StateReason = reason
			return finish(CrawlResult{Source: src, ClearItems: true})
		} else if hdrFeed != "" {
			addCand(hdrFeed, DiscoveryHoshikiFeed, StateExplicitRSS)
		}

		if homeResp.StatusCode >= 200 && homeResp.StatusCode < 300 {
			disc := InspectHTML(homeResp.Body, homeBase, cfg.EffectiveBotName())
			if disc.Disallowed {
				src.State = StateDisabled
				src.RobotsStatus = RobotsDisallowed
				src.RobotsRule = disc.DisallowReason
				src.StateReason = disc.DisallowReason
				return finish(CrawlResult{Source: src, ClearItems: true})
			}
			if disc.ExplicitFeedURL != "" {
				addCand(disc.ExplicitFeedURL, DiscoveryHoshikiFeed, StateExplicitRSS)
			}
			for _, alt := range disc.AlternateFeeds {
				addCand(alt, DiscoveryHTMLAlternate, StateFetchable)
			}
			// Use final host after redirect (e.g. http -> https or apex -> www) for common paths!
			cleanSite = &url.URL{Scheme: homeBase.Scheme, Host: homeBase.Host, Path: "/"}
		}
	}

	// 4c. Append common RSS/Atom/JSON-Feed paths.
	for _, pathSuffix := range CommonFeedPaths {
		probeU := &url.URL{Scheme: cleanSite.Scheme, Host: cleanSite.Host, Path: pathSuffix}
		addCand(probeU.String(), DiscoveryCommonPath, StateFetchable)
	}

	// Probe candidates sequentially (respecting robots.txt & crawl-delay if needed).
	var lastErr string
	for _, cand := range candidates {
		if ctx.Err() != nil {
			lastErr = "抓取已取消或逾時"
			break
		}
		allowed, _ := checkRobotsFor(cand.url)
		if !allowed {
			continue
		}
		resp, err := fetchURL(ctx, cfg, cand.url, "application/rss+xml, application/atom+xml, application/feed+json, application/xml, text/xml;q=0.9, */*;q=0.5", "", "", maxFeedBytes, opts)
		if err != nil {
			lastErr = summarizeError(err)
			continue
		}
		src.ViaProxy = resp.ViaProxy
		baseU, _ := url.Parse(resp.FinalURL)
		if baseU == nil {
			baseU, _ = url.Parse(cand.url)
		}
		if dis, reason, _ := CheckResponseBotHeaders(resp.Headers, baseU, cfg.EffectiveBotName()); dis {
			src.State = StateDisabled
			src.RobotsStatus = RobotsDisallowed
			src.RobotsRule = reason
			src.StateReason = reason
			return finish(CrawlResult{Source: src, ClearItems: true})
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			continue
		}
		parsed, pErr := ParseFeed(resp.Body, baseU, cfg.MaxItemsPerFriend, cfg.MaxItemAgeDays, now)
		if pErr != nil {
			continue
		}
		// Found a valid feed!
		src.DiscoveredRSSURL = resp.FinalURL
		src.EffectiveRSSURL = resp.FinalURL
		src.DiscoveryMethod = cand.method
		src.State = cand.state
		if cand.method == DiscoveryHoshikiFeed {
			src.StateReason = "透過 Hoshiki-Feed 協議宣告明確 RSS"
		} else if cand.method == DiscoveryHTMLAlternate {
			src.StateReason = "已從首頁自動探索 RSS 並驗證可抓取"
		} else {
			src.StateReason = "已按常見路徑自動猜測並驗證可抓取"
		}
		src.FeedTitle = parsed.Title
		src.LastHTTPStatus = resp.StatusCode
		src.ETag = strings.TrimSpace(resp.Headers.Get("ETag"))
		src.LastModified = strings.TrimSpace(resp.Headers.Get("Last-Modified"))
		src.LastSuccessAt = now
		src.LastError = ""
		return finish(CrawlResult{
			Source: src,
			Items:  toFeedItems(src, parsed.Items, now),
		})
	}

	// None of the guessed paths produced a valid feed: remain in StateAutoGuess.
	src.State = StateAutoGuess
	src.StateReason = "未填寫 RSS，已嘗試首頁探索與常見路徑但尚未找到有效訂閱源"
	if lastErr != "" {
		src.LastError = "猜測失敗：" + lastErr
	} else {
		src.LastError = "未偵測到有效的 RSS / Atom / JSON Feed"
	}
	return finish(CrawlResult{Source: src})
}

func fetchAndParseFeed(ctx context.Context, cfg Config, src Source, feedURL, okState, okReason string, opts CrawlOptions) CrawlResult {
	now := time.Now().UTC()
	resp, err := fetchURL(
		ctx,
		cfg,
		feedURL,
		"application/rss+xml, application/atom+xml, application/feed+json, application/xml, text/xml;q=0.9, */*;q=0.5",
		src.ETag,
		src.LastModified,
		maxFeedBytes,
		opts,
	)
	src.ViaProxy = resp.ViaProxy
	src.LastHTTPStatus = resp.StatusCode
	if err != nil {
		if errors.Is(err, errBlockedTarget) {
			src.LastError = "RSS 網址指向受限的私有網路"
		} else {
			src.LastError = "抓取 RSS 失敗：" + summarizeError(err)
		}
		src.State = okState
		return CrawlResult{Source: src}
	}

	baseU, _ := url.Parse(resp.FinalURL)
	if baseU == nil {
		baseU, _ = url.Parse(feedURL)
	}
	if dis, reason, _ := CheckResponseBotHeaders(resp.Headers, baseU, cfg.EffectiveBotName()); dis {
		src.State = StateDisabled
		src.RobotsStatus = RobotsDisallowed
		src.RobotsRule = reason
		src.StateReason = reason
		return CrawlResult{Source: src, ClearItems: true}
	}

	if resp.isNotModified() {
		src.State = okState
		src.StateReason = okReason
		src.LastSuccessAt = now
		src.LastError = ""
		return CrawlResult{Source: src, NotModified: true}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		src.State = okState
		src.LastError = fmt.Sprintf("RSS 來源回傳 HTTP %d", resp.StatusCode)
		return CrawlResult{Source: src}
	}

	parsed, pErr := ParseFeed(resp.Body, baseU, cfg.MaxItemsPerFriend, cfg.MaxItemAgeDays, now)
	if pErr != nil {
		src.State = okState
		src.LastError = "無法解析 RSS / Atom / JSON Feed 格式"
		return CrawlResult{Source: src}
	}

	src.State = okState
	src.StateReason = okReason
	src.EffectiveRSSURL = resp.FinalURL
	src.FeedTitle = parsed.Title
	src.ETag = strings.TrimSpace(resp.Headers.Get("ETag"))
	src.LastModified = strings.TrimSpace(resp.Headers.Get("Last-Modified"))
	src.LastSuccessAt = now
	src.LastError = ""
	return CrawlResult{
		Source: src,
		Items:  toFeedItems(src, parsed.Items, now),
	}
}

func toFeedItems(src Source, parsed []ParsedItem, now time.Time) []FeedItem {
	out := make([]FeedItem, 0, len(parsed))
	for _, p := range parsed {
		out = append(out, FeedItem{
			ID:           MakeItemID(src.FriendID, p.GUID),
			FriendID:     src.FriendID,
			FriendName:   src.FriendName,
			FriendURL:    src.FriendURL,
			FriendAvatar: src.FriendAvatar,
			Title:        p.Title,
			URL:          p.URL,
			Summary:      p.Summary,
			Author:       p.Author,
			PublishedAt:  p.PublishedAt,
			FetchedAt:    now,
		})
	}
	return out
}

func summarizeError(err error) string {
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
	if len(msg) > 140 {
		msg = msg[:140] + "…"
	}
	if msg == "" {
		return "連線失敗"
	}
	return msg
}
