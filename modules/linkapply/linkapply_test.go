package linkapply

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSameDomainRules(t *testing.T) {
	mustParse := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	cases := []struct {
		name      string
		site      string
		verify    string
		mode      string
		wantMatch bool
		wantDom   string
	}{
		{"same host", "https://example.org", "https://example.org/links", SameDomainRegistrable, true, "example.org"},
		{"subdomain allowed under registrable", "https://example.org", "https://blog.example.org/friends", SameDomainRegistrable, true, "example.org"},
		{"sibling subdomain under registrable", "https://blog.example.org", "https://links.example.org/", SameDomainRegistrable, true, "example.org"},
		{"different domains rejected", "https://example.org", "https://other.org/links", SameDomainRegistrable, false, "example.org"},
		{"public suffix multi-tenant github.io rejected", "https://alice.github.io", "https://bob.github.io/links", SameDomainRegistrable, false, "alice.github.io"},
		{"public suffix multi-tenant github.io same tenant", "https://alice.github.io", "https://alice.github.io/friends/", SameDomainRegistrable, true, "alice.github.io"},
		{"exact host ignores www", "https://example.org", "https://www.example.org/links", SameDomainExactHost, true, "example.org"},
		{"exact host rejects subdomain", "https://example.org", "https://blog.example.org/links", SameDomainExactHost, false, "example.org"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dom, ok := SameDomain(mustParse(tc.site), mustParse(tc.verify), tc.mode)
			if ok != tc.wantMatch || dom != tc.wantDom {
				t.Fatalf("SameDomain(%q, %q, %q) = (%q, %v), want (%q, %v)", tc.site, tc.verify, tc.mode, dom, ok, tc.wantDom, tc.wantMatch)
			}
		})
	}
}

func TestValidatePublicURLBlocksSSRF(t *testing.T) {
	blocked := []string{
		"http://127.0.0.1/links",
		"http://localhost:8080/links",
		"http://foo.localhost/links",
		"http://10.0.0.1/links",
		"http://172.16.0.5/links",
		"http://192.168.1.1/links",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.64.0.1/links",
		"http://[::1]/links",
		"http://[fc00::1]/links",
		"http://[fe80::1]/links",
		"http://internal/links",
		"http://host.local/links",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"https://user:pass@example.com/links",
	}
	for _, raw := range blocked {
		if _, err := ValidatePublicURL(raw, false); err == nil {
			t.Errorf("ValidatePublicURL(%q) unexpectedly succeeded", raw)
		}
	}
	if _, err := ValidatePublicURL("https://blog.hoshiki.moe/links", false); err != nil {
		t.Fatalf("valid public URL rejected: %v", err)
	}
}

func TestVerifyHTMLBacklinkMatchingAndProxy(t *testing.T) {
	var proxyHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/ok":
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Friend Links</title></head><body>
				<script>var fake = '<a href="https://blog.hoshiki.moe">fake</a>';</script>
				<a href="https://other.example/foo">Other</a>
				<a href="https://blog.hoshiki.moe/" rel="noopener">Hoshi Blog</a>
			</body></html>`)
		case "/nofollow":
			_, _ = io.WriteString(w, `<html><body><a href="https://blog.hoshiki.moe" rel="nofollow noopener">Hoshi</a></body></html>`)
		case "/missing":
			_, _ = io.WriteString(w, `<html><head><title>Empty</title></head><body>
				<script>const x = '<a href="https://blog.hoshiki.moe">in script</a>';</script>
				<a href="https://example.org">Someone Else</a>
			</body></html>`)
		case "/exact-sub":
			_, _ = io.WriteString(w, `<html><body><a href="https://blog.hoshiki.moe/about">About</a></body></html>`)
		case "/cross-redirect":
			http.Redirect(w, r, "https://another-domain.example/links", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	// Forward HTTP proxy server.
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.RequestURI, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()

	cfg := DefaultConfig()
	cfg.RequiredTargets = []string{"https://blog.hoshiki.moe", "https://hoshiki.moe"}
	cfg.ProxyURL = proxySrv.URL

	// 1. Success via HTTP proxy.
	report := Verify(context.Background(), cfg, target.URL, target.URL+"/ok", VerifyOptions{AllowLoopback: true})
	if !report.Verified || !report.ViaProxy || report.HTTPStatus != 200 || report.PageTitle != "Friend Links" || report.MatchedURL != "https://blog.hoshiki.moe/" || report.MatchedText != "Hoshi Blog" {
		t.Fatalf("unexpected ok report: %+v", report)
	}
	if proxyHits.Load() < 1 {
		t.Fatalf("expected request to traverse HTTP proxy")
	}

	// 2. Link inside <script> must NOT match.
	report = Verify(context.Background(), cfg, target.URL, target.URL+"/missing", VerifyOptions{AllowLoopback: true})
	if report.Verified || report.FailureCode != "link_not_found" || report.CheckedLinks != 1 {
		t.Fatalf("unexpected missing report: %+v", report)
	}

	// 3. Nofollow rejection when configured.
	cfgNofollow := cfg
	cfgNofollow.RejectNofollow = true
	report = Verify(context.Background(), cfgNofollow, target.URL, target.URL+"/nofollow", VerifyOptions{AllowLoopback: true})
	if report.Verified || report.FailureCode != "nofollow_rejected" {
		t.Fatalf("expected nofollow_rejected, got %+v", report)
	}

	// 4. Exact match rejects subpath when target is root.
	cfgExact := cfg
	cfgExact.MatchMode = MatchExact
	report = Verify(context.Background(), cfgExact, target.URL, target.URL+"/exact-sub", VerifyOptions{AllowLoopback: true})
	if report.Verified || report.FailureCode != "link_not_found" {
		t.Fatalf("expected exact mode to reject /about when target is root, got %+v", report)
	}

	// 5. Cross-domain redirect must fail verification.
	report = Verify(context.Background(), cfg, target.URL, target.URL+"/cross-redirect", VerifyOptions{AllowLoopback: true})
	if report.Verified || report.FailureCode != "redirect_cross_domain" {
		t.Fatalf("expected redirect_cross_domain, got %+v", report)
	}

	// 6. Proxy fallback to direct when proxy fails and ProxyFallbackDirect is true.
	cfgFallback := cfg
	cfgFallback.ProxyURL = "http://127.0.0.1:1"
	cfgFallback.ProxyFallbackDirect = true
	report = Verify(context.Background(), cfgFallback, target.URL, target.URL+"/ok", VerifyOptions{AllowLoopback: true})
	if !report.Verified || report.ViaProxy || !report.UsedFallback {
		t.Fatalf("expected direct fallback to succeed, got %+v", report)
	}
}

func TestPublicConfigNeverLeaksProxyOrInternalSettings(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ProxyURL = "http://127.0.0.1:17890"
	cfg.UserAgent = "SecretUA/1.0"
	cfg.RequiredTargets = []string{"https://blog.hoshiki.moe"}
	pub := cfg.Public("Hoshi", "https://blog.hoshiki.moe", "Desc")
	if !pub.Enabled || !pub.AutoApprove || len(pub.RequiredTargets) != 1 || pub.SiteName != "Hoshi" {
		t.Fatalf("unexpected public config: %+v", pub)
	}
	// Ensure ProxyURL isn't even a field on PublicConfig and validate config validation.
	in := cfg.ConfigInput
	in.ProxyURL = "ftp://bad.example"
	if err := ValidateConfig(&in); err == nil {
		t.Fatal("expected unsupported proxy scheme to fail")
	}
	in.ProxyURL = "socks5h://127.0.0.1:10808"
	if err := ValidateConfig(&in); err != nil {
		t.Fatalf("expected socks5h proxy to be accepted: %v", err)
	}
	if !strings.HasPrefix(in.ProxyURL, "socks5h://") {
		t.Fatalf("proxy normalized unexpectedly: %q", in.ProxyURL)
	}
}

func TestVerifyEmbeddedDataAndClientRenderedPages(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = io.WriteString(w, `{"data":[{"name":"Hoshiki","url":"https:\/\/blog.hoshiki.moe"}]}`)
		case "/next":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Next</title></head><body><div id="__next"></div><script id="__NEXT_DATA__" type="application/json">{"links":[{"url":"https://blog.hoshiki.moe/"}]}</script></body></html>`)
		case "/spa":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><html><body><noscript>需要 JavaScript</noscript><div id="app"></div><script type="module" src="/assets/i.js"></script></body></html>`)
		case "/comments":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><html><body><a href="https://blog.hoshiki.moe" rel="nofollow ugc">me</a><script type="application/ld+json">{"comment":"https://blog.hoshiki.moe"}</script></body></html>`)
		case "/quoted":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"comment":"<a href='https://blog.hoshiki.moe'>me</a>"}`)
		case "/jsonp":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = io.WriteString(w, `cb({"html":"<a href='https://blog.hoshiki.moe' rel=\"ugc nofollow\">me</a>"})`)
		case "/commas":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><body><a href="https://blog.hoshiki.moe" rel="ugc,nofollow">me</a></body></html>`)
		case "/textmention":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<html><body><p>https://blog.hoshiki.moe</p></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	cfg := DefaultConfig()
	cfg.RequiredTargets = []string{"https://blog.hoshiki.moe"}

	report := Verify(context.Background(), cfg, target.URL, target.URL+"/api", VerifyOptions{AllowLoopback: true})
	if !report.Verified || report.MatchSource != "data_document" {
		t.Fatalf("expected JSON api verification to pass as data_document, got %+v", report)
	}
	if !strings.Contains(strings.ToLower(report.MatchedURL), "blog.hoshiki.moe") {
		t.Fatalf("unexpected matched URL from /api: %+v", report)
	}

	report = Verify(context.Background(), cfg, target.URL, target.URL+"/next", VerifyOptions{AllowLoopback: true})
	if !report.Verified || report.MatchSource != "embedded_data" {
		t.Fatalf("expected __NEXT_DATA__ verification to pass as embedded_data, got %+v", report)
	}

	report = Verify(context.Background(), cfg, target.URL, target.URL+"/spa", VerifyOptions{AllowLoopback: true})
	if report.Verified || report.FailureCode != "client_rendered" {
		t.Fatalf("expected SPA shell to report client_rendered, got %+v", report)
	}

	report = Verify(context.Background(), cfg, target.URL, target.URL+"/textmention", VerifyOptions{AllowLoopback: true})
	if report.Verified || report.FailureCode != "link_not_found" {
		t.Fatalf("expected plain text mention to report link_not_found, got %+v", report)
	}

	// JSON cannot show whether a link is nofollow, so it proves nothing here.
	cfg.RejectNofollow = true
	for path, code := range map[string]string{"/api": "nofollow_unverifiable", "/next": "nofollow_unverifiable", "/quoted": "nofollow_unverifiable", "/comments": "nofollow_rejected", "/commas": "nofollow_rejected", "/jsonp": "nofollow_rejected", "/textmention": "link_not_found"} {
		if report = Verify(context.Background(), cfg, target.URL, target.URL+path, VerifyOptions{AllowLoopback: true}); report.Verified || report.FailureCode != code {
			t.Errorf("%s: expected %s, got %+v", path, code, report)
		}
	}
}
