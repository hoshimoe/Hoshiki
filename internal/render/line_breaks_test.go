package render

import (
	"strings"
	"testing"
)

func TestMarkdownPreservesSingleNewlinesWithoutTrailingSpaces(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		wantParts []string
		wantBR    int
	}{
		{
			name:      "lf single newline",
			source:    "第一行\n第二行",
			wantParts: []string{"<p>第一行<br/>\n第二行</p>"},
			wantBR:    1,
		},
		{
			name:      "crlf single newline",
			source:    "第一行\r\n第二行",
			wantParts: []string{"<p>第一行<br/>\n第二行</p>"},
			wantBR:    1,
		},
		{
			name:      "inline formatting before single newline",
			source:    "**粗體**\n[連結](https://example.test)\n`code`\n最後一行",
			wantParts: []string{"<strong>粗體</strong><br/>", `>連結</a><br/>`, "<code>code</code><br/>", "最後一行"},
			wantBR:    3,
		},
		{
			name:      "legacy two trailing spaces does not double break",
			source:    "第一行  \n第二行",
			wantParts: []string{"<p>第一行<br/>\n第二行</p>"},
			wantBR:    1,
		},
		{
			name:      "legacy backslash break does not double break",
			source:    "第一行\\\n第二行",
			wantParts: []string{"<p>第一行<br/>\n第二行</p>"},
			wantBR:    1,
		},
		{
			name:      "blockquote preserves single newline",
			source:    "> 引用第一行\n> 引用第二行",
			wantParts: []string{"<blockquote>", "引用第一行<br/>\n引用第二行"},
			wantBR:    1,
		},
		{
			name:      "multiline list item preserves newline but separate items do not",
			source:    "- 項目第一行\n  第二行\n- 下一個項目",
			wantParts: []string{"<li>項目第一行<br/>\n第二行</li>", "<li>下一個項目</li>"},
			wantBR:    1,
		},
		{
			name:      "distinct list items emit zero breaks",
			source:    "- 一\n- 二\n- 三",
			wantParts: []string{"<li>一</li>", "<li>二</li>", "<li>三</li>"},
			wantBR:    0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := string(HTML(tc.source, "markdown"))
			for _, part := range tc.wantParts {
				if !strings.Contains(got, part) {
					t.Errorf("HTML(%q) = %q, missing %q", tc.source, got, part)
				}
			}
			if count := strings.Count(got, "<br/>"); count != tc.wantBR {
				t.Errorf("HTML(%q) = %q, got %d <br/>, want %d", tc.source, got, count, tc.wantBR)
			}
		})
	}
}

func TestMarkdownHardWrapsDoNotAlterCodeTablesHeadingsOrHTMLBlocks(t *testing.T) {
	source := "# 標題\n\n```plain\nplain1\nplain2\n```\n\n```go\nline1()\nline2()\n```\n\n    indented1\n    indented2\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n<div>\nraw1\nraw2\n</div>"
	got := string(HTML(source, "markdown"))
	if strings.Contains(got, "<br") {
		t.Fatalf("unexpected <br> injected into structural/code/html blocks: %s", got)
	}
	for _, want := range []string{"plain1\nplain2\n", `class="language-go"`, "line1", "line2", "indented1\nindented2", "<table>", "raw1\nraw2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing expected content %q in %s", want, got)
		}
	}
}

func TestMarkdownShortcodesAndNoticesPreserveNewlines(t *testing.T) {
	sc := "前段\n\n[notice]\n第一行\n第二行\n[/notice]\n\n後段"
	got := string(HTML(sc, "markdown"))
	if !strings.Contains(got, "<p>第一行<br/>\n第二行</p>") {
		t.Fatalf("shortcode did not preserve single newline: %s", got)
	}
	if strings.Contains(got, "prose-blank") {
		t.Fatalf("shortcode expansion must not emit spurious prose-blank: %s", got)
	}

	notice := string(NoticeHTML("系統維護公告\n詳見https://example.test/status"))
	if !strings.Contains(notice, "系統維護公告<br/>") || !strings.Contains(notice, `href="https://example.test/status"`) {
		t.Fatalf("NoticeHTML did not preserve newline and link: %s", notice)
	}
}

func TestMarkdownPreservesExtraBlankLinesBetweenParagraphs(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		wantBlank int
	}{
		{
			name:      "double enter is standard paragraph break",
			source:    "第一段\n\n第二段",
			wantBlank: 0,
		},
		{
			name:      "triple enter emits one blank spacer",
			source:    "第一段\n\n\n第二段",
			wantBlank: 1,
		},
		{
			name:      "quadruple enter emits two blank spacers",
			source:    "第一段\n\n\n\n第二段",
			wantBlank: 2,
		},
		{
			name:      "crlf triple enter emits one blank spacer",
			source:    "第一段\r\n\r\n\r\n第二段",
			wantBlank: 1,
		},
		{
			name:      "whitespace-only blank lines count as blank",
			source:    "第一段  \n   \n\t\n第二段",
			wantBlank: 1,
		},
		{
			name:      "excessive blank lines capped",
			source:    "第一段" + strings.Repeat("\n", 20) + "第二段",
			wantBlank: maxExtraBlankLines,
		},
		{
			name:      "paragraph before heading emits zero blank spacers",
			source:    "第一段\n\n\n## 標題",
			wantBlank: 0,
		},
		{
			name:      "heading before paragraph emits zero blank spacers",
			source:    "## 標題\n\n\n正文",
			wantBlank: 0,
		},
		{
			name:      "paragraph before fenced code emits zero blank spacers",
			source:    "第一段\n\n\n```go\nfmt.Println()\n```",
			wantBlank: 0,
		},
		{
			name:      "link reference definition between paragraphs emits zero blank spacers",
			source:    "第一段\n\n[ref]: https://example.test\n\n第二段",
			wantBlank: 0,
		},
	}

	const blankTag = `<p class="prose-blank" aria-hidden="true"><br/></p>`
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := string(HTML(tc.source, "markdown"))
			if count := strings.Count(got, blankTag); count != tc.wantBlank {
				t.Errorf("HTML(%q) = %q, got %d blank spacers, want %d", tc.source, got, count, tc.wantBlank)
			}
		})
	}
}

func TestHTMLFormatRemainsUntouchedByLineBreakRules(t *testing.T) {
	source := "第一行\n第二行\n\n\n第三行"
	got := string(HTML(source, "html"))
	if strings.Contains(got, "<br") || strings.Contains(got, "prose-blank") {
		t.Fatalf("raw HTML format must not be transformed by Markdown line-break rules: %s", got)
	}
}
