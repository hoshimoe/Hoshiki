package render

import (
	"strings"
	"testing"
)

func TestLegacyNoticeCollapseAndArticle(t *testing.T) {
	source := `[notice]A **notice** with [link](https://example.test).[/notice]

[warn]A warning.[/warn]

[collapse title="Changes"]
## Version one

[notice]Nested content.[/notice]
[/collapse]

[art]501[/art]`
	result := string(HTML(source, "markdown"))
	for _, want := range []string{`class="legacy-notice"`, `<strong>notice</strong>`, `class="legacy-notice legacy-warning"`, `class="legacy-collapse"`, `<summary>Changes</summary>`, `<h2 id="version-one"><a href="#version-one" class="heading-text-link">Version one`, `href="/archives/501/"`} {
		if !strings.Contains(result, want) {
			t.Fatalf("missing %q in %s", want, result)
		}
	}
	if strings.Contains(result, "[notice]") || strings.Contains(result, "[collapse") || strings.Contains(result, "<details open") {
		t.Fatal("shortcode remained literal or default disclosure is open", result)
	}
}

func TestLegacyPhotosOnlyEmitSafeImages(t *testing.T) {
	source := `[photos]
Desktop,https://example.test/image.png?x=1&y=2|
Mobile,/media/0123456789abcdef0123456789abcdef/image.png|
Bad,javascript:alert(1)|Data,data:image/svg+xml;base64,evil|
Network,//example.test/image.png
[/photos]`
	result := string(HTML(source, "markdown"))
	if strings.Count(result, "<img ") != 2 || !strings.Contains(result, `class="image-gallery"`) || !strings.Contains(result, "<figcaption>Desktop</figcaption>") {
		t.Fatal(result)
	}
	for _, bad := range []string{"javascript:", "data:image", `src="//`} {
		if strings.Contains(result, bad) {
			t.Fatal("unsafe image URL", result)
		}
	}
}

func TestShortcodesRemainLiteralInsideCode(t *testing.T) {
	source := "~~~markdown\n[notice]fenced[/notice]\n~~~\n\n" +
		"`[collapse title=inline]inline[/collapse]`\n\n" +
		"    [photos]Indented,https://example.test/img[/photos]\n\n" +
		`<code>[notice]HTML code[/notice]</code>` + "\n\n" +
		`\[notice]escaped\[/notice]` + "\n\n" +
		`[[notice]]escaped brackets[[/notice]]`
	result := string(HTML(source, "markdown"))
	for _, class := range []string{"legacy-notice", "legacy-collapse", "image-gallery"} {
		if strings.Contains(result, `class="`+class) {
			t.Fatal("code sample was expanded", result)
		}
	}
	for _, literal := range []string{"[notice]fenced[/notice]", "[collapse title=inline]inline[/collapse]", "[notice]HTML code[/notice]"} {
		if !strings.Contains(result, literal) {
			t.Fatal("code sample lost", result)
		}
	}
}

func TestShortcodeSanitizationAndCodeClosingTag(t *testing.T) {
	source := `[notice]
Before ` + "`[/notice]`" + ` after.
[collapse title='"><script>alert(1)</script>']
<img src=x onerror="alert(2)"><a href="javascript:alert(3)">Bad</a>
[/collapse]
[/notice]`
	result := string(HTML(source, "markdown"))
	if strings.Count(result, `class="legacy-notice"`) != 1 || !strings.Contains(result, `<code>[/notice]</code>`) {
		t.Fatal("code close marker ended shortcode", result)
	}
	for _, bad := range []string{"<script", "onerror=", "javascript:"} {
		if strings.Contains(result, bad) {
			t.Fatal("unsafe shortcode output", result)
		}
	}
	attribute := string(HTML(`<span title="[notice]attribute[/notice]">Safe</span>`, "html"))
	if strings.Contains(attribute, "legacy-notice") {
		t.Fatal("attribute shortcode expanded", attribute)
	}
}

func TestShortcodeExpansionIsBounded(t *testing.T) {
	result := string(HTML(strings.Repeat("[notice]", 12)+"bounded"+strings.Repeat("[/notice]", 12), "markdown"))
	if strings.Count(result, `class="legacy-notice"`) > 8 || !strings.Contains(result, "bounded") {
		t.Fatal(result)
	}
}
