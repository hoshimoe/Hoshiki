package render

import (
	"strings"
	"testing"
)

func TestLegacyEncodedClosingParenthesisLink(t *testing.T) {
	source := `**[閉合](https://en.wikipedia.org/wiki/Closure_(computer_programming%29)**體`
	want := `<strong>[閉合](https://en.wikipedia.org/wiki/Closure_%28computer_programming%29)</strong>體`
	if got := repairEncodedLinkParentheses(source); got != want {
		t.Fatalf("repair = %q, want %q", got, want)
	}
	rendered := string(HTML(source, "markdown"))
	if !strings.Contains(rendered, `<strong><a href="https://en.wikipedia.org/wiki/Closure_%28computer_programming%29"`) ||
		!strings.Contains(rendered, `>閉合</a></strong>體`) || strings.Contains(rendered, "[閉合]") {
		t.Fatal("legacy link was not rendered as a safe bold link", rendered)
	}
	if twice := repairEncodedLinkParentheses(want); twice != want {
		t.Fatal("repair is not idempotent", twice)
	}
}

func TestMarkdownCompatibilityPreservesValidAndLiteralSyntax(t *testing.T) {
	broken := `[x](https://example.test/Name_(topic%29)`
	for _, source := range []string{
		`[x](https://example.test/Name_(topic))`,
		`[x](https://example.test/Name_%28topic%29)`,
		`[x](https://example.test/Name_(topic%29))`,
		`[x](<https://example.test/Name_(topic%29>)`,
		`[x](https://example.test/Name_\(topic%29)`,
		`![x](https://example.test/Name_(topic%29)`,
		`\` + broken,
		"`" + broken + "`",
		"`**" + broken + "**體`",
		"```markdown\n" + broken + "\n```",
		"```markdown\n**" + broken + "**體\n```",
		"~~~\n" + broken + "\n~~~",
		"    " + broken + "\n",
		"<pre>" + broken + "</pre>",
		"<div>\n" + broken + "\n</div>",
		`<span title="` + broken + `">text</span>`,
		`[x](https://example.test/Name_(topic%29%29)`,
		`[x](javascript:alert(%29)`,
	} {
		t.Run(source, func(t *testing.T) {
			if got := repairEncodedLinkParentheses(source); got != source {
				t.Fatalf("changed working/literal syntax: %q", got)
			}
		})
	}
}

func TestMarkdownCompatibilityHandlesMultipleLinksWithoutChangingCode(t *testing.T) {
	source := "[one](https://example.test/a_(one%29) and `[code](https://example.test/a_(code%29)` and [two](https://example.test/b_(two%29)"
	got := repairEncodedLinkParentheses(source)
	if strings.Count(got, "%28") != 2 || !strings.Contains(got, "`[code](https://example.test/a_(code%29)`") {
		t.Fatal(got)
	}
	if rendered := string(HTML(source, "html")); strings.Contains(rendered, "%28") {
		t.Fatal("HTML input must not receive Markdown compatibility repairs", rendered)
	}
}
