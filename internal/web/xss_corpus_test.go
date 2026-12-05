package web

import (
	"encoding/json"
	"html/template"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// xssCorpus holds classic, encoding and mutation XSS payloads plus Markdown and
// Hoshiki shortcode variants. Every one is rendered by the same pipeline that
// produces public entries and the editor preview the admin injects as HTML.
var xssCorpus = []string{
	`<script>alert(1)</script>`,
	`<img src=x onerror=alert(1)>`,
	`<img src=x:alert(alt) onerror=eval(src) alt=0>`,
	`<svg onload=alert(1)>`,
	`<svg><script>alert(1)</script></svg>`,
	`<math><mtext><table><mglyph><style><img src=x onerror=alert(1)>`,
	`<noscript><p title="</noscript><img src=x onerror=alert(1)>">`,
	`<select><template><style><img src=x onerror=alert(1)>`,
	`<textarea><img src=x onerror=alert(1)></textarea>`,
	`<!--><img src=x onerror=alert(1)>-->`,
	`<![CDATA[><img src=x onerror=alert(1)>]]>`,
	`<a href="javascript:alert(1)">x</a>`,
	`<a href="JaVaScRiPt:alert(1)">x</a>`,
	`<a href="jav&#x09;ascript:alert(1)">x</a>`,
	`<a href="&#106;avascript:alert(1)">x</a>`,
	`<a href=" javascript:alert(1)">x</a>`,
	`<a href="vbscript:msgbox(1)">x</a>`,
	`<a href="data:text/html,<script>alert(1)</script>">x</a>`,
	`<iframe src="javascript:alert(1)"></iframe>`,
	`<iframe srcdoc="<script>alert(1)</script>"></iframe>`,
	`<object data="javascript:alert(1)"></object><embed src="javascript:alert(1)">`,
	`<form action="javascript:alert(1)"><button formaction="javascript:alert(1)">x</button></form>`,
	`<input autofocus onfocus=alert(1)>`,
	`<details open ontoggle=alert(1)><summary>x</summary></details>`,
	`<div style="background:url(javascript:alert(1))">x</div>`,
	`<style>@import 'https://evil.example/x.css';</style>`,
	`<base href="javascript:/"><meta http-equiv="refresh" content="0;url=javascript:alert(1)">`,
	`<link rel=stylesheet href="https://evil.example/x.css">`,
	`<img src="data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+">`,
	`<h2 id="x&quot; onmouseover=&quot;alert(1)">t</h2>`,
	`<pre class="language-go&quot; onmouseover=&quot;alert(1)"><code>x</code></pre>`,
	`<pre data-code-tab="<img src=x onerror=alert(1)>"><code>x</code></pre>`,
	`<table><tr><td><img src=x onerror=alert(1)></td></tr></table>`,
	"[x](javascript:alert(1))",
	"[x](JAVASCRIPT:alert(1))",
	"[x](<javascript:alert(1)>)",
	"![x](javascript:alert(1))",
	"<javascript:alert(1)>",
	"[x][ref]\n\n[ref]: javascript:alert(1)",
	"<div onmouseover=alert(1)>hi</div>",
	"```\" onmouseover=alert(1) x=\"\ncode\n```",
	"```html title=\"<img src=x onerror=alert(1)>\"\n<b>code</b>\n```",
	"```go tab='\"><script>alert(1)</script>'\nfunc main() {}\n```",
	`[collapse title="<img src=x onerror=alert(1)>"]body[/collapse]`,
	`[collapse title='"><script>alert(1)</script>']body[/collapse]`,
	`[photos]<img src=x onerror=alert(1)>,javascript:alert(1)|cap,//evil.example/x.png[/photos]`,
	`[notice]<script>alert(1)</script>[/notice]`,
	`[warn][notice]<img src=x onerror=alert(1)>[/notice][/warn]`,
	`[art]1" onmouseover="alert(1)[/art]`,
	`[code-tabs]<iframe src=javascript:alert(1)>[/code-tabs]`,
	"# <img src=x onerror=alert(1)>\n\n## [x](javascript:alert(1))",
	":emote_<img src=x onerror=alert(1)>:",
}

var forbiddenElements = map[string]bool{
	"script": true, "iframe": true, "frame": true, "frameset": true, "object": true, "embed": true, "applet": true,
	"form": true, "input": true, "button": true, "textarea": true, "select": true, "option": true, "style": true,
	"link": true, "meta": true, "base": true, "svg": true, "math": true, "template": true, "noscript": true,
	"xmp": true, "plaintext": true, "noembed": true, "noframes": true, "title": true, "video": true, "audio": true,
}

// unsafeMarkup reports the first construct in fragment that could run script
// or restyle the page.
func unsafeMarkup(t *testing.T, fragment string) string {
	t.Helper()
	nodes, err := html.ParseFragment(strings.NewReader(fragment), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		t.Fatal(err)
	}
	var problem string
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if problem != "" {
			return
		}
		if node.Type == html.ElementNode {
			if forbiddenElements[node.Data] {
				problem = "element <" + node.Data + ">"
				return
			}
			for _, attribute := range node.Attr {
				key := strings.ToLower(attribute.Key)
				value := strings.ToLower(strings.Join(strings.FieldsFunc(attribute.Val, func(r rune) bool { return r <= ' ' }), ""))
				switch {
				case strings.HasPrefix(key, "on"), key == "style", key == "srcdoc", key == "formaction", key == "action", strings.Contains(key, ":"):
					problem = "attribute " + key + " on <" + node.Data + ">"
				case key == "href" || key == "src" || key == "srcset" || key == "data-original" || key == "cite":
					for _, scheme := range []string{"javascript:", "vbscript:", "data:"} {
						if strings.Contains(value, scheme) {
							problem = key + "=" + attribute.Val + " on <" + node.Data + ">"
						}
					}
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	for _, node := range nodes {
		visit(node)
	}
	return problem
}

func TestXSSCorpusThroughRenderingPipeline(t *testing.T) {
	s, db, _ := fixture(t)
	owner, err := db.ResolveMember(t.Context(), "test", "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "owner"}}
	s.auth = &testIdentityService{Identity: &auth.Identity{MemberID: owner, Issuer: "test", Subject: "owner", CSRFToken: "test-csrf"}}
	preview := func(body, format string) string {
		payload, _ := json.Marshal(map[string]string{"body": body, "format": format, "kind": "post", "title": "t"})
		r := httptest.NewRequest("POST", "http://localhost:26820/api/v1/admin/preview", strings.NewReader(string(payload)))
		r.Header.Set("X-CSRF-Token", "test-csrf")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var result struct {
			HTML string `json:"html"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal("preview failed", w.Code, w.Body.String())
		}
		return result.HTML
	}
	for _, payload := range xssCorpus {
		for _, format := range []string{"markdown", "html"} {
			rendered := preview(payload, format)
			for stage, output := range map[string]string{
				"preview":        rendered,
				"external links": string(externalLinks(template.HTML(rendered), s.cfg.PublicURL)),
				"notice":         string(s.renderer.NoticeHTML(payload)),
				"feed":           string(s.renderer.HTML(payload, format)),
			} {
				if problem := unsafeMarkup(t, output); problem != "" {
					t.Errorf("%s/%s kept %s\npayload: %s\noutput: %s", format, stage, problem, payload, output)
				}
			}
		}
	}
	// The corpus must not be trivially passing because nothing renders, nor
	// because the checker cannot see the payloads it is meant to catch.
	if out := preview("**bold** [ok](https://example.test/) <b>b</b>", "markdown"); !strings.Contains(out, "<strong>bold</strong>") || !strings.Contains(out, `href="https://example.test/"`) {
		t.Fatal("benign markup no longer renders", out)
	}
	for _, raw := range []string{`<img src=x onerror=alert(1)>`, `<a href="jav&#x09;ascript:alert(1)">x</a>`, `<svg></svg>`, `<p style="x">`, `<iframe srcdoc="x">`, `<a href=" data:text/html,x">`, `<math></math>`} {
		if unsafeMarkup(t, raw) == "" {
			t.Fatal("the checker misses an unsafe construct", raw)
		}
	}
}

// A comment body is plain text; markup in it must reach the page as text.
func TestCommentMarkupIsEscapedOnEntryPages(t *testing.T) {
	s, db, _ := fixture(t)
	owner, _ := db.ResolveMember(t.Context(), "test", "owner", "Owner")
	entry, err := db.CreateEntry(t.Context(), owner, store.EntryInput{Kind: "post", Slug: "escaped", Title: "Escaped", Body: "body", Format: "markdown", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if entry, err = db.PublishEntry(t.Context(), owner, entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	payload := `<img src=x onerror=alert(1)><script>alert(2)</script>`
	if _, err = db.AddComment(t.Context(), "reader", store.CommentInput{EntryID: entry.ID, Body: payload, AuthorName: `"><svg onload=alert(3)>`}, store.ID()); err != nil {
		t.Fatal(err)
	}
	page := request(s, "GET", store.Path(entry), "").Body.String()
	start := strings.Index(page, `id="comment-list"`)
	if start < 0 {
		t.Fatal("comment list missing")
	}
	list := page[start:]
	if end := strings.Index(list, `id="comment-pagination"`); end > 0 {
		list = list[:end]
	}
	if strings.Contains(list, "<img src=x") || strings.Contains(list, "<script>alert") || strings.Contains(list, "<svg") || !strings.Contains(list, "&lt;img src=x onerror=alert(1)&gt;") {
		t.Fatal("comment markup not escaped", list)
	}
}
