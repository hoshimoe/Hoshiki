package render

import (
	"strings"
	"testing"
)

func TestCodeTabsShortcodeAndFenceMetadata(t *testing.T) {
	source := "```cmd\necho hello\n```\n```pwsh title=\"PowerShell 7\"\nWrite-Host \"hello\"\n```\n```bash standalone\necho \"hello\"\n```\n\n[code-tabs]\n```bash tab=\"Ubuntu\"\nsudo apt install curl\n```\n```bash label=\"macOS\"\nbrew install curl\n```\n[/code-tabs]"
	output := string(HTML(source, "markdown"))
	for _, want := range []string{
		`class="language-cmd"`,
		`data-code-tab="PowerShell 7"`,
		`class="language-pwsh"`,
		`data-code-standalone="true"`,
		`class="language-bash"`,
		`<div class="code-tabs">`,
		`data-code-tab="Ubuntu"`,
		`data-code-tab="macOS"`,
		`syntax-chroma`,
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in:\n%s", want, output)
		}
	}
}

func TestCodeFenceMetadataSanitizesXSSAndProtectsCode(t *testing.T) {
	source := "```bash title='\"><script>alert(1)</script>'\necho safe\n```\n\n`[code-tabs]literal[/code-tabs]`"
	output := string(HTML(source, "markdown"))
	for _, bad := range []string{"<script", "alert(1)"} {
		if strings.Contains(strings.ToLower(output), bad) {
			t.Fatalf("unsafe output contained %q:\n%s", bad, output)
		}
	}
	if strings.Contains(output, `class="code-tabs"`) || !strings.Contains(output, `<code>[code-tabs]literal[/code-tabs]</code>`) {
		t.Fatalf("inline code shortcode was expanded:\n%s", output)
	}
}
