package render

import (
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func TestHeadingPermalinksUnicodeAndCollisions(t *testing.T) {
	result := string(HTML("## 安全 設定\n\n## 安全 設定\n\n### C++ API\n\n```md\n# 程式碼\n```", "markdown"))
	for _, value := range []string{`id="安全-設定"`, `id="安全-設定-2"`, `href="#%E5%AE%89%E5%85%A8-%E8%A8%AD%E5%AE%9A"`, `id="c-api"`} {
		if !strings.Contains(result, value) {
			t.Fatal(value, result)
		}
	}
	if strings.Contains(result, `id="程式碼"`) {
		t.Fatal("code block became heading")
	}
	result = string(HTML(`<h2 id="existing">Existing</h2><h2>Existing</h2><img src=x onerror=alert(1)>`, "html"))
	if !strings.Contains(result, `id="existing-2"`) || strings.Contains(result, "onerror") {
		t.Fatal(result)
	}
}

func TestHeadingTextLinkPreservesInlineContent(t *testing.T) {
	for _, fixture := range []struct{ format, source string }{
		{"markdown", "## 閱讀 *重點* 與 `API` ![圖示](/icon.png)"},
		{"html", `<h2>閱讀 <em>重點</em> 與 <code>API</code> <img src="/icon.png" alt="圖示"></h2>`},
	} {
		t.Run(fixture.format, func(t *testing.T) {
			root := parseHeadingResult(t, string(HTML(fixture.source, fixture.format)))
			headings := headingDescendants(root, atom.H2)
			if len(headings) != 1 {
				t.Fatal("missing heading")
			}
			heading := headings[0]
			links := headingDescendants(heading, atom.A)
			if len(links) != 1 || heading.FirstChild != links[0] || heading.LastChild != links[0] {
				t.Fatal("heading text must be one native link and one keyboard stop")
			}
			link := links[0]
			fragment, err := url.Parse(headingAttribute(link, "href"))
			if err != nil || fragment.Fragment != headingAttribute(heading, "id") || fragment.Path != "" {
				t.Fatal("heading link changed the fragment", err)
			}
			if headingAttribute(link, "class") != "heading-text-link" || headingAttribute(link, "aria-label") != "" || headingAttribute(link, "tabindex") != "" {
				t.Fatal("visible heading text must name its native link")
			}
			for _, tag := range []atom.Atom{atom.Em, atom.Code, atom.Img} {
				if len(headingDescendants(link, tag)) != 1 {
					t.Fatalf("inline %s was lost", tag)
				}
			}
			marker := link.LastChild
			if marker.DataAtom != atom.Span || headingAttribute(marker, "class") != "heading-permalink" || headingAttribute(marker, "aria-hidden") != "true" || marker.FirstChild.Data != "#" {
				t.Fatal("the existing # must stay clickable inside the same link and out of its accessible name")
			}
		})
	}
}

func TestHeadingLinksPreserveAuthorDestinationsAndIDs(t *testing.T) {
	result := string(HTML(`<h2 id="custom%20anchor">Read <em><a href="https://example.com/guide#part">the guide</a></em> first</h2><h3 id="destination">Destination</h3><h4><a href="#destination">Jump</a> here</h4>`, "html"))
	root := parseHeadingResult(t, result)
	for _, tag := range []atom.Atom{atom.H2, atom.H4} {
		heading := headingDescendants(root, tag)[0]
		links := headingDescendants(heading, atom.A)
		if len(links) != 2 || len(headingDescendants(links[0], atom.A)) != 0 {
			t.Fatal("author links must never be nested or replaced", result)
		}
		want := "https://example.com/guide#part"
		if tag == atom.H4 {
			want = "#destination"
		}
		if headingAttribute(links[0], "href") != want || headingAttribute(links[1], "class") != "heading-permalink" || headingAttribute(links[1], "aria-label") != "此段連結" {
			t.Fatal("author destination or accessible fragment link changed", result)
		}
	}
	if headingAttribute(headingDescendants(root, atom.H2)[0], "id") != "custom%20anchor" || !strings.Contains(result, `href="#custom%2520anchor"`) {
		t.Fatal("an existing literal percent in an ID must survive fragment navigation", result)
	}
}

func TestHeadingTextLinksCoverContentLevelsAndEmptyFallback(t *testing.T) {
	root := parseHeadingResult(t, headingLinks(`<h1>One</h1><h2>Two</h2><h3>Three</h3><h4>Four</h4><h5>Five</h5><h6>Six</h6><h2 id="empty"></h2>`))
	if len(headingDescendants(root, atom.A)) != 7 {
		t.Fatal("every content heading needs a native fragment link")
	}
	for _, tag := range []atom.Atom{atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6} {
		heading := headingDescendants(root, tag)[0]
		if headingAttribute(heading.FirstChild, "class") != "heading-text-link" {
			t.Fatal("missing text link", tag)
		}
	}
	empty := headingDescendants(root, atom.H2)[1].FirstChild
	if headingAttribute(empty, "aria-label") != "此段連結" || headingAttribute(empty, "href") != "#empty" {
		t.Fatal("an empty heading still needs a named fragment link")
	}
}

func TestHeadingWithinAuthorLinkIsNotNested(t *testing.T) {
	root := parseHeadingResult(t, string(HTML(`<a href="https://example.com/guide"><h2 id="linked">Author-linked heading</h2></a>`, "html")))
	links := headingDescendants(root, atom.A)
	headings := headingDescendants(root, atom.H2)
	if len(links) != 1 || len(headings) != 1 || headingAttribute(links[0], "href") != "https://example.com/guide" || headingAttribute(headings[0], "id") != "linked" {
		t.Fatal("the enclosing author link and heading anchor must be preserved")
	}
	if len(headingDescendants(headings[0], atom.A)) != 0 {
		t.Fatal("a heading inside an author link must not introduce a nested link")
	}
}

func TestHeadingWithoutAccessibleTextHasNamedFragmentLink(t *testing.T) {
	for _, content := range []string{"", " \n ", `<img src="/icon.png" alt="">`} {
		root := parseHeadingResult(t, headingLinks(`<h2 id="empty">`+content+`</h2>`))
		links := headingDescendants(root, atom.A)
		if len(links) != 1 || headingAttribute(links[0], "aria-label") != "此段連結" {
			t.Fatal("headings without accessible text need a labelled fallback")
		}
	}
}

func parseHeadingResult(t *testing.T, source string) *html.Node {
	t.Helper()
	root, err := html.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func headingDescendants(root *html.Node, tag atom.Atom) []*html.Node {
	var found []*html.Node
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && child.DataAtom == tag {
				found = append(found, child)
			}
			visit(child)
		}
	}
	visit(root)
	return found
}

func headingAttribute(node *html.Node, name string) string {
	for _, attr := range node.Attr {
		if attr.Key == name {
			return attr.Val
		}
	}
	return ""
}
