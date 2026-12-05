package theme

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func writeTheme(t *testing.T, root, id, text string) {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"theme.json": `{"id":"` + id + `","name":"Letter","version":"1.0","styles":["style.css"]}`, "page.gohtml": text, "assets/style.css": "body{color:#123}"}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExternalThemeLayoutAndAssets(t *testing.T) {
	root := t.TempDir()
	writeTheme(t, root, "letter", `<!doctype html><title>{{.Title}}</title><h1>Letter — {{.Title}}</h1>`)
	r, err := New(nil, root)
	if err != nil {
		t.Fatal(err)
	}
	theme, ok := r.Get("letter")
	if !ok {
		t.Fatal("theme not registered")
	}
	var out bytes.Buffer
	if err = theme.Render(&out, struct{ Title string }{"<script>x</script>"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("&lt;script&gt;")) {
		t.Fatal("theme output failed escaping")
	}
	f, err := theme.Assets().Open("style.css")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestRejectBrokenThemes(t *testing.T) {
	for _, test := range []struct{ name, template string }{
		{"syntax", `{{if}}`},
		{"unknown-function", `{{readFile "/etc/passwd"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			writeTheme(t, root, "letter", test.template)
			if _, err := New(nil, root); err == nil {
				t.Fatal("invalid template accepted")
			}
		})
	}
	root := t.TempDir()
	writeTheme(t, root, "letter", `{{.Title}}`)
	if err := os.WriteFile(filepath.Join(root, "letter", "theme.json"), []byte(`{"id":"letter","name":"Letter","version":"1","styles":["../secret.css"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(nil, root); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestRejectReservedBuiltinPageTemplates(t *testing.T) {
	for _, id := range []string{"builtin-home", "builtin-custom"} {
		t.Run(id, func(t *testing.T) {
			root := t.TempDir()
			writeTheme(t, root, "letter", `{{.PageBody}}`)
			dir := filepath.Join(root, "letter")
			if err := os.WriteFile(filepath.Join(dir, "theme.json"), []byte(`{"id":"letter","name":"Letter","version":"1","styles":["style.css"],"page_templates":[{"id":"`+id+`","name":"Custom"}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "custom.gohtml"), []byte(`{{define "page-template.`+id+`"}}<div>{{.Title}}</div>{{end}}`), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := New(nil, root); err == nil {
				t.Fatalf("reserved builtin page template %s accepted", id)
			}
		})
	}
}
