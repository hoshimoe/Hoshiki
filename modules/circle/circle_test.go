package circle

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseRobotsAndHoshikiBotDirectives(t *testing.T) {
	base, _ := url.Parse("https://friend.example.org/")

	// 1. Specific HoshikiBot group overrides wildcard "*".
	robots := `
User-agent: *
Disallow: /

User-agent: HoshikiBot
Allow: /feed/
Disallow: /private/
Hoshiki-Feed: /custom-rss.xml
Crawl-delay: 2
`
	pol := ParseRobots(robots, "HoshikiBot", base)
	if pol.ExplicitDisallowed {
		t.Fatalf("HoshikiBot should not be disallowed: %+v", pol)
	}
	if pol.ExplicitFeedURL != "https://friend.example.org/custom-rss.xml" {
		t.Fatalf("unexpected Hoshiki-Feed: %q", pol.ExplicitFeedURL)
	}
	if ok, _ := pol.Allowed("/feed/"); !ok {
		t.Fatal("expected /feed/ allowed for HoshikiBot")
	}
	if ok, rule := pol.Allowed("/private/secret"); ok || !strings.Contains(rule, "Disallow: /private/") {
		t.Fatalf("expected /private/ disallowed, got ok=%v rule=%q", ok, rule)
	}

	// 2. Explicit Hoshiki-Bot: disallow disables crawling.
	robotsDisable := `
User-agent: HoshikiBot
Hoshiki-Bot: disallow
`
	pol2 := ParseRobots(robotsDisable, "HoshikiBot", base)
	if !pol2.ExplicitDisallowed {
		t.Fatal("expected Hoshiki-Bot: disallow to set ExplicitDisallowed")
	}
	if ok, _ := pol2.Allowed("/feed/"); ok {
		t.Fatal("expected Allowed to return false when ExplicitDisallowed")
	}

	// 3. Fallback to User-agent: * with wildcard and $ anchor.
	robotsWild := `
User-agent: *
Disallow: /*.xml$
Allow: /atom.xml$
`
	pol3 := ParseRobots(robotsWild, "HoshikiBot", base)
	if ok, _ := pol3.Allowed("/rss.xml"); ok {
		t.Fatal("expected /rss.xml disallowed by /*.xml$")
	}
	if ok, _ := pol3.Allowed("/atom.xml"); !ok {
		t.Fatal("expected /atom.xml allowed by longer Allow rule")
	}
}

func TestParseFeedFormatsAndSanitization(t *testing.T) {
	base, _ := url.Parse("https://blog.example.org/feed.xml")
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	// RSS 2.0 with HTML & script injection + javascript: link rejected.
	rss := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Example &amp; Blog</title>
  <item>
    <title>Hello &lt;b&gt;World&lt;/b&gt;</title>
    <link>/posts/hello</link>
    <description><![CDATA[<script>alert(1)</script><p>Safe <em>summary</em> text.</p><img src="https://tracker.evil/pixel.gif">]]></description>
    <pubDate>Wed, 09 Dec 2026 12:00:00 +0000</pubDate>
  </item>
  <item>
    <title>Bad Scheme</title>
    <link>javascript:alert(1)</link>
    <pubDate>Wed, 09 Dec 2026 11:00:00 +0000</pubDate>
  </item>
</channel></rss>`
	p1, err := ParseFeed([]byte(rss), base, 5, 180, now)
	if err != nil || p1.Title != "Example & Blog" || len(p1.Items) != 1 {
		t.Fatalf("RSS parse failed: %+v %v", p1, err)
	}
	if p1.Items[0].URL != "https://blog.example.org/posts/hello" || strings.Contains(p1.Items[0].Summary, "alert") || strings.Contains(p1.Items[0].Summary, "tracker.evil") || !strings.Contains(p1.Items[0].Summary, "Safe summary text.") {
		t.Fatalf("unexpected sanitized RSS item: %+v", p1.Items[0])
	}

	// Atom 1.0
	atom := `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>Atom Feed</title>
  <entry>
    <id>urn:uuid:1</id>
    <title>Atom Entry</title>
    <link rel="alternate" href="https://blog.example.org/atom-1"/>
    <published>2026-12-08T10:00:00Z</published>
    <summary>Atom excerpt</summary>
  </entry>
</feed>`
	p2, err := ParseFeed([]byte(atom), base, 5, 180, now)
	if err != nil || len(p2.Items) != 1 || p2.Items[0].Title != "Atom Entry" {
		t.Fatalf("Atom parse failed: %+v %v", p2, err)
	}

	// JSON Feed 1.1
	jf := `{"version":"https://jsonfeed.org/version/1.1","title":"JSON Blog","items":[{"id":"j1","url":"https://blog.example.org/j1","title":"JSON Post","content_html":"<p>Hello JSON</p>","date_published":"2026-12-09T09:00:00Z"}]}`
	p3, err := ParseFeed([]byte(jf), base, 5, 180, now)
	if err != nil || len(p3.Items) != 1 || p3.Items[0].Summary != "Hello JSON" {
		t.Fatalf("JSON Feed parse failed: %+v %v", p3, err)
	}

	// Hugo-style RSS with year-0001 undated utility pages alongside dated posts:
	// undated utility entries must be dropped rather than promoted to "now".
	hugoRSS := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Hugo Blog</title>
	  <item><title>Real Post</title><link>https://hugo.example.org/p/real/</link><pubDate>Sun, 22 Nov 2026 02:01:49 +0800</pubDate></item>
	  <item><title>Search</title><link>https://hugo.example.org/search/</link><pubDate>Mon, 01 Jan 0001 00:00:00 +0000</pubDate></item>
	  <item><title>Friends</title><link>https://hugo.example.org/friends/</link></item>
	</channel></rss>`
	p4, err := ParseFeed([]byte(hugoRSS), base, 5, 0, now)
	if err != nil || len(p4.Items) != 1 || p4.Items[0].Title != "Real Post" {
		t.Fatalf("Hugo undated utility items should be filtered out: %+v %v", p4, err)
	}
}

func TestCrawlSourceFourStatesAndProxy(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.RequestURI, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		outReq.Header = r.Header.Clone()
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

	sampleRSS := `<?xml version="1.0"?><rss version="2.0"><channel><title>Friend RSS</title><item><title>Latest Post</title><link>https://friend.test/post-1</link><description>Hello Circle</description><pubDate>` + time.Now().UTC().Format(time.RFC1123Z) + `</pubDate></item></channel></rss>`

	// Site A: Explicit RSS URL + robots allows.
	siteExplicit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
		case "/my-feed.xml":
			if r.Header.Get("If-None-Match") == `"etag-1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"etag-1"`)
			_, _ = io.WriteString(w, sampleRSS)
		default:
			http.NotFound(w, r)
		}
	}))
	defer siteExplicit.Close()

	// Site B: No RSS configured, auto-guesses common path /rss.xml!
	siteGuess := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/":
			_, _ = io.WriteString(w, `<html><head><title>Plain Blog</title></head><body>Hi</body></html>`)
		case "/rss.xml":
			_, _ = io.WriteString(w, sampleRSS)
		default:
			http.NotFound(w, r)
		}
	}))
	defer siteGuess.Close()

	// Site C: Explicitly disabled via robots.txt for HoshikiBot.
	siteDisabled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = io.WriteString(w, "User-agent: HoshikiBot\nDisallow: /\n")
			return
		}
		_, _ = io.WriteString(w, sampleRSS)
	}))
	defer siteDisabled.Close()

	// Site D: No RSS anywhere -> remains auto_guess.
	siteNoFeed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = io.WriteString(w, `<html><head><title>Static Page</title></head><body>No feed</body></html>`)
			return
		}
		http.NotFound(w, r)
	}))
	defer siteNoFeed.Close()

	cfg := DefaultConfig()
	cfg.ProxyURL = proxySrv.URL
	opts := CrawlOptions{PublicURL: "https://blog.hoshiki.moe", AllowLoopback: true}

	// 1. Explicit RSS + conditional 304 check.
	resA := CrawlSource(context.Background(), cfg, FriendRef{ID: "f-a", Name: "Site A", URL: siteExplicit.URL, RSSURL: siteExplicit.URL + "/my-feed.xml"}, nil, opts)
	if resA.Source.State != StateExplicitRSS || !resA.Source.ViaProxy || len(resA.Items) != 1 || resA.Source.ETag != `"etag-1"` {
		t.Fatalf("unexpected explicit_rss result: %+v items=%d", resA.Source, len(resA.Items))
	}
	resA304 := CrawlSource(context.Background(), cfg, FriendRef{ID: "f-a", Name: "Site A", URL: siteExplicit.URL, RSSURL: siteExplicit.URL + "/my-feed.xml"}, &resA.Source, opts)
	if !resA304.NotModified || resA304.Source.State != StateExplicitRSS {
		t.Fatalf("expected 304 NotModified, got %+v", resA304)
	}

	// 2. Common-path auto-guess succeeds -> transitions to StateFetchable with DiscoveryCommonPath.
	resB := CrawlSource(context.Background(), cfg, FriendRef{ID: "f-b", Name: "Site B", URL: siteGuess.URL}, nil, opts)
	if resB.Source.State != StateFetchable || resB.Source.DiscoveryMethod != DiscoveryCommonPath || len(resB.Items) != 1 {
		t.Fatalf("unexpected auto-guess success result: %+v items=%d", resB.Source, len(resB.Items))
	}

	// 3. Disallowed by robots.txt -> StateDisabled + ClearItems.
	resC := CrawlSource(context.Background(), cfg, FriendRef{ID: "f-c", Name: "Site C", URL: siteDisabled.URL, RSSURL: siteDisabled.URL + "/feed.xml"}, nil, opts)
	if resC.Source.State != StateDisabled || !resC.ClearItems || resC.Source.RobotsStatus != RobotsDisallowed {
		t.Fatalf("expected robots.txt disabled state, got %+v", resC)
	}

	// 4. Missing RSS everywhere -> stays StateAutoGuess.
	resD := CrawlSource(context.Background(), cfg, FriendRef{ID: "f-d", Name: "Site D", URL: siteNoFeed.URL}, nil, opts)
	if resD.Source.State != StateAutoGuess || len(resD.Items) != 0 {
		t.Fatalf("expected auto_guess state when no feed found, got %+v", resD.Source)
	}

	if proxyHits.Load() < 5 {
		t.Fatalf("expected crawl requests to traverse HTTP proxy, hits=%d", proxyHits.Load())
	}
}
