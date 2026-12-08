package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestPageTemplatePluginPreviewAndPublication(t *testing.T) {
	setup, db := adminUploadFixture(t)
	cfg := setup.cfg
	cfg.PluginsDir = t.TempDir()
	writeFixture(t, cfg.PluginsDir, "guides.json", `{
		"id":"guides","name":"Guides","version":"1","api_version":1,
		"shortcodes":[{"id":"x-guide","label":"& <Guide>","style":"fold"}]
	}`)
	s, err := New(cfg, db, setup.auth)
	if err != nil {
		t.Fatal(err)
	}
	if response := request(s, "GET", "/api/v1/admin/plugins", ""); response.Code != 401 {
		t.Fatal("anonymous plugin API", response.Code)
	}
	if response := adminJSONRequest(t, s, "GET", "/api/v1/admin/plugins", nil); response.Code != 200 || !strings.Contains(response.Body.String(), "x-guide") {
		t.Fatal("admin plugin inventory", response.Code, response.Body.String())
	}
	draft := store.EntryInput{
		Kind: "page", Slug: "page-workflow", Title: "Layout fixture", PageTemplate: "landing",
		Body: "[x-guide]\n**Guide body**\n[/x-guide]\n\n```\n[x-guide]literal[/x-guide]\n```",
	}
	checkLayout := func(html string, marker string) {
		t.Helper()
		for _, value := range []string{marker, "<strong>Guide body</strong>", "<summary>&amp; &lt;Guide&gt;</summary>", "[x-guide]literal[/x-guide]"} {
			if !strings.Contains(html, value) {
				t.Fatalf("missing %q in rendered body", value)
			}
		}
	}
	preview := adminJSONRequest(t, s, "POST", "/api/v1/admin/preview", map[string]string{
		"kind": draft.Kind, "title": draft.Title, "body": draft.Body, "page_template": draft.PageTemplate,
	})
	var previewBody map[string]string
	if err = json.Unmarshal(preview.Body.Bytes(), &previewBody); err != nil || preview.Code != 200 {
		t.Fatal(preview.Code, preview.Body.String(), err)
	}
	checkLayout(previewBody["html"], `data-page-template="landing"`)
	response := adminJSONRequest(t, s, "POST", "/api/v1/admin/entries", draft)
	var entry store.Entry
	if err = json.Unmarshal(response.Body.Bytes(), &entry); err != nil || response.Code != 200 || entry.PageTemplate != "landing" {
		t.Fatal(response.Code, entry, err)
	}
	if response := adminJSONRequest(t, s, "POST", "/api/v1/admin/entries/"+entry.ID+"/publish", map[string]int64{"revision": entry.Revision}); response.Code != 200 {
		t.Fatal("publish failed", response.Code, response.Body.String())
	} else if err = json.Unmarshal(response.Body.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	checkLayout(request(s, "GET", "/page-workflow", "").Body.String(), `data-page-template="landing"`)

	draft.PageTemplate = "wide"
	response = adminJSONRequest(t, s, "PUT", "/api/v1/admin/entries/"+entry.ID, struct {
		store.EntryInput
		Revision int64 `json:"revision"`
	}{draft, entry.Revision})
	if response.Code != 200 {
		t.Fatal("draft save failed", response.Code, response.Body.String())
	}
	public := request(s, "GET", "/page-workflow", "").Body.String()
	checkLayout(public, `data-page-template="landing"`)
	if strings.Contains(public, `data-page-template="wide"`) {
		t.Fatal("unpublished template leaked into public page")
	}
	response = adminJSONRequest(t, s, "GET", "/api/v1/admin/entries?kind=page&status=published&q=fixture", nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"page_template":"wide"`) {
		t.Fatal("admin list filters missed working layout", response.Code, response.Body.String())
	}
	out, err := db.ExportSnapshot(t.Context(), true)
	if err != nil || len(out.Entries) != 1 || out.Entries[0].PageTemplate != "landing" {
		t.Fatal("public export changed the published layout", err)
	}
}

func TestExternalPageTemplateAndFallback(t *testing.T) {
	setup, db := adminUploadFixture(t)
	cfg := setup.cfg
	cfg.ThemesDir = t.TempDir()
	dir := filepath.Join(cfg.ThemesDir, "letter")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, dir, "theme.json", `{
		"id":"letter","name":"Letter","version":"1",
		"page_templates":[{"id":"contact","name":"Contact"}]
	}`)
	writeFixture(t, dir, "page.gohtml",
		`<!doctype html>{{if .PageBody}}{{.PageBody}}{{else}}{{with .Entry}}<h1>{{.Title}}</h1><div>{{.HTML}}</div>{{end}}{{end}}`)
	writeFixture(t, dir, "contact.gohtml",
		`{{define "page-template.contact"}}<article data-contact-layout><h1>{{.Title}}</h1>{{.HTML}}</article>{{end}}`)
	s, err := New(cfg, db, setup.auth)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{
		Kind: "page", Slug: "custom-page", Title: "Custom layout", PageTemplate: "contact", Body: "**Body content**",
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(t.Context(), "owner", entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	if err = s.setTheme(t.Context(), "letter", "owner", store.ID()); err != nil {
		t.Fatal(err)
	}
	if response := request(s, "GET", "/custom-page", ""); response.Code != 200 || !strings.Contains(response.Body.String(), "data-contact-layout") {
		t.Fatal("custom page template", response.Code, response.Body.String())
	}
	if err = s.setTheme(t.Context(), "celestia", "owner", store.ID()); err != nil {
		t.Fatal(err)
	}
	if response := request(s, "GET", "/custom-page", ""); response.Code != 200 || strings.Contains(response.Body.String(), "data-contact-layout") ||
		!strings.Contains(response.Body.String(), "<strong>Body content</strong>") {
		t.Fatal("standard fallback lost content", response.Code, response.Body.String())
	}
}

func writeFixture(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
