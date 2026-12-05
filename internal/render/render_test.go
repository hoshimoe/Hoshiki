package render

import (
	"strings"
	"testing"
)

func TestUntrustedContent(t *testing.T) {
	for _, format := range []string{"markdown", "html"} {
		result := strings.ToLower(string(HTML(`<script>alert(1)</script><img src="x" onerror="alert(2)"><a href="javascript:alert(3)">test</a>`, format)))
		if strings.Contains(result, "<script") || strings.Contains(result, "onerror") || strings.Contains(result, "javascript:") {
			t.Fatal(result)
		}
	}
}
func TestMarkdown(t *testing.T) {
	result := string(HTML("# Title\n\n| A | B |\n|---|---|\n| 1 | 2 |", "markdown"))
	if !strings.Contains(result, "<table>") || !strings.Contains(result, `<h1 id="title"><a href="#title" class="heading-text-link">Title`) {
		t.Fatal(result)
	}
}
