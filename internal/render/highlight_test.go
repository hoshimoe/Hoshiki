package render

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func TestSyntaxHighlightingPreservesCode(t *testing.T) {
	tests := []struct {
		name, source, format, text string
	}{
		{"fenced C++", "```c++\nauto result = exec(func_ptr, 1);\n```", "markdown", "auto result = exec(func_ptr, 1);\n"},
		{"fenced Markdown", "```markdown\n# Heading\n[link](/page)\n```", "markdown", "# Heading\n[link](/page)\n"},
		{"raw HTML", `<pre class="lang-html"><code>&lt;section class="example"&gt;hello&lt;/section&gt;</code></pre>`,
			"html", `<section class="example">hello</section>`},
		{"raw HTML in Markdown", `<pre><code class="language-html">&lt;script&gt;example()&lt;/script&gt;</code></pre>`,
			"markdown", `<script>example()</script>`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output := string(HTML(test.source, test.format))
			if !strings.Contains(output, "syntax-chroma") || !strings.Contains(output, `<span class="syntax-`) {
				t.Fatalf("code not highlighted: %s", output)
			}
			nodes, err := html.ParseFragment(strings.NewReader(output), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
			if err != nil {
				t.Fatal(err)
			}
			var text strings.Builder
			var walk func(*html.Node, bool)
			walk = func(node *html.Node, inCode bool) {
				inCode = inCode || node.DataAtom == atom.Code
				if inCode && node.Type == html.TextNode {
					text.WriteString(node.Data)
				}
				if node.DataAtom == atom.Script {
					t.Fatal("code became executable markup")
				}
				for child := node.FirstChild; child != nil; child = child.NextSibling {
					walk(child, inCode)
				}
			}
			for _, node := range nodes {
				walk(node, false)
			}
			if text.String() != test.text {
				t.Fatalf("highlighting changed the source: %q", text.String())
			}
		})
	}
}

func TestPlainAndOversizedCodeStayReadable(t *testing.T) {
	for _, source := range []string{
		`<p><code class="language-cpp">auto x = 1;</code></p>`,
		`<pre><code class="language-not-a-real-language">unknown</code></pre>`,
		`<pre class="language-cpp"><code class="nohighlight">auto x = 1;</code></pre>`,
		`<pre><code class="language-cpp">` + strings.Repeat("x", 32<<10+1) + `</code></pre>`,
	} {
		if output := string(HTML(source, "html")); strings.Contains(output, "syntax-chroma") {
			t.Fatal("code that should remain plain was highlighted")
		}
	}
	if css := HighlightStyles(); !strings.Contains(css, `.syntax-chroma .syntax-k`) || !strings.Contains(css, `html[data-color-scheme="dark"]`) {
		t.Fatal("syntax colors missing from theme stylesheet")
	}
	if css := HighlightStyles(); strings.Contains(css, "html .syntax-chroma") || !strings.Contains(css, `html[data-color-scheme="light"] .syntax-chroma`) {
		t.Fatal("light syntax colors must not leak into dark mode")
	}
}
