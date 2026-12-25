package web

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/internal/theme"
)

const defaultBuiltinThemeID = "celestia"

func legacyBuiltinThemeFallback(id string) (string, bool) {
	switch id {
	case "", "paper", "midnight", "lumen":
		return defaultBuiltinThemeID, true
	default:
		return "", false
	}
}

func ThemeRegistry(cfg config.Config) (*theme.Registry, error) {
	static, err := fs.Sub(assets, "assets")
	if err != nil {
		return nil, err
	}
	builtins := []theme.Theme{
		&theme.TemplateTheme{Info: theme.Metadata{ID: "celestia", Name: "Celestia 星穹", Version: "1.0", Description: "星軌羅盤、靛藍暮光與星金流光的旗艦閱讀主題", Styles: []string{"base.css", "celestia.css"}, ColorModes: []string{"auto", "light", "dark"}, Emotes: []theme.Emote{{ID: "star", Label: "星芒", Text: "✦"}, {ID: "moon", Label: "月魄", Text: "☾"}, {ID: "stardust", Label: "星塵", Text: "✧･ﾟ"}}}, Templates: templates, TemplateName: "page", Files: static},
		&theme.TemplateTheme{Info: theme.Metadata{ID: "forum", Name: "Forum 社群與支援", Version: "1.0", Description: "論壇、板塊討論與幫助中心專用的結構化社群主題", Styles: []string{"base.css", "forum.css"}, ColorModes: []string{"auto", "light", "dark"}}, Templates: templates, TemplateName: "page", Files: static},
	}
	registry, err := theme.New(builtins, cfg.ThemesDir, commonTemplate, appearanceTemplate, visitorSettingsTemplate)
	if err != nil {
		return nil, err
	}
	if _, ok := registry.Get(cfg.Theme); !ok {
		if fallback, ok := legacyBuiltinThemeFallback(cfg.Theme); !ok {
			return nil, fmt.Errorf("configured theme is unavailable: %s", cfg.Theme)
		} else if _, ok := registry.Get(fallback); !ok {
			return nil, fmt.Errorf("configured theme is unavailable: %s", cfg.Theme)
		}
	}
	for _, metadata := range registry.List() {
		if metadata.PageTemplates == nil {
			continue
		}
		bundle, _ := registry.Get(metadata.ID)
		entry := &entryView{Entry: store.Entry{Kind: "page", Title: "Hoshiki", Slug: "sample"}, HTML: "<p>Hoshiki</p>"}
		const marker = `<p data-page-template-contract>Hoshiki</p>`
		sample := page{View: "entry", Title: "Hoshiki", SiteTitle: cfg.Title, Entry: entry, PageBody: marker}
		setThemeFields(&sample, bundle)
		var rendered bytes.Buffer
		if err := bundle.Render(&rendered, sample); err != nil || !bytes.Contains(rendered.Bytes(), []byte(marker)) {
			return nil, fmt.Errorf("theme %s must display .PageBody on pages", metadata.ID)
		}
		for _, layout := range metadata.PageTemplates {
			entry.PageTemplate = layout.ID
			if _, err := renderPageTemplate(bundle, entry); err != nil {
				return nil, fmt.Errorf("theme %s page template %s: %w", metadata.ID, layout.ID, err)
			}
		}
	}
	return registry, nil
}

// SetTheme is the offline operator entry point and shares HTTP validation.
func SetTheme(ctx context.Context, cfg config.Config, db store.Repository, id, actor, key string) error {
	registry, err := ThemeRegistry(cfg)
	if err != nil {
		return err
	}
	s := &Server{cfg: cfg, db: db, themes: registry}
	return s.setTheme(ctx, id, actor, key)
}

func (s *Server) selectedTheme(r *http.Request) (theme.Theme, error) {
	id, err := s.db.Theme(r.Context())
	if err != nil {
		return nil, err
	}
	if id == "" {
		id = s.cfg.Theme
	}
	if t, ok := s.themes.Get(id); ok {
		return t, nil
	}
	if fallback, ok := legacyBuiltinThemeFallback(id); ok {
		if t, ok := s.themes.Get(fallback); ok {
			return t, nil
		}
	}
	if t, ok := s.themes.Get(s.cfg.Theme); ok {
		return t, nil
	}
	t, _ := s.themes.Get(defaultBuiltinThemeID)
	return t, nil
}

func (s *Server) themeList(w http.ResponseWriter, r *http.Request) {
	if s.identity(w, r, true, false) == nil {
		return
	}
	t, err := s.selectedTheme(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	type choice struct {
		theme.Metadata
		Layouts []pageTemplateOption `json:"available_page_templates"`
	}
	metadatas := s.themes.List()
	items := make([]choice, 0, len(metadatas))
	for _, metadata := range metadatas {
		bundle, _ := s.themes.Get(metadata.ID)
		items = append(items, choice{Metadata: metadata, Layouts: pageTemplateOptions(bundle, s.links != nil)})
	}
	jsonResponse(w, 200, map[string]any{"items": items, "selected": t.Metadata().ID})
}

func (s *Server) selectTheme(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	var payload struct {
		ID string `json:"id"`
	}
	if err := decode(r, &payload); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.setTheme(r.Context(), payload.ID, i.MemberID, r.Header.Get("Idempotency-Key")); err != nil {
		s.failure(w, r, err)
		return
	}
	active, err := s.selectedTheme(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]string{"id": active.Metadata().ID})
}

func (s *Server) setTheme(ctx context.Context, id, actor, key string) error {
	t, ok := s.themes.Get(id)
	if !ok {
		return store.ErrInvalid
	}
	entries, _, err := s.db.ListEntries(ctx, store.ListOptions{Public: true, Limit: 1})
	if err != nil {
		return err
	}
	p := page{View: "home", Title: s.cfg.Title, SiteTitle: s.cfg.Title, Author: s.cfg.Author, Description: s.cfg.Description}
	for _, entry := range entries {
		p.Entries = append(p.Entries, s.entryView(entry))
	}
	setThemeFields(&p, t)
	if len(p.Entries) == 0 {
		p.Entry = &entryView{Entry: store.Entry{Title: s.cfg.Title}}
	} else {
		p.Entry = &p.Entries[0]
	}
	for _, view := range []string{"home", "archive", "entry"} {
		p.View = view
		if err = t.Render(&bytes.Buffer{}, p); err != nil {
			return fmt.Errorf("theme render failed: %w", store.ErrInvalid)
		}
	}
	return s.db.SetTheme(ctx, actor, id, key)
}

func allowedThemeAssetExt(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".css", ".js", ".mjs", ".svg", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".ico", ".woff", ".woff2", ".json", ".txt":
		return true
	default:
		return false
	}
}

func (s *Server) themeAsset(w http.ResponseWriter, r *http.Request) {
	t, ok := s.themes.Get(r.PathValue("theme"))
	name := r.PathValue("path")
	if !ok || !fs.ValidPath(name) || !allowedThemeAssetExt(path.Base(name)) {
		http.NotFound(w, r)
		return
	}
	file, err := t.Assets().Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	info, err := file.Stat()
	file.Close()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if strings.ToLower(path.Ext(name)) == ".svg" {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	copyRequest := r.Clone(r.Context())
	u := *r.URL
	u.Path = "/" + name
	u.RawPath = ""
	copyRequest.URL = &u
	http.FileServer(http.FS(t.Assets())).ServeHTTP(w, copyRequest)
}

func setThemeFields(p *page, t theme.Theme) {
	p.ThemeID = t.Metadata().ID
	p.ThemeAssetBase = "/themes/" + url.PathEscape(p.ThemeID) + "/assets"
	p.ThemeStyles = nil
	for _, style := range t.Metadata().Styles {
		p.ThemeStyles = append(p.ThemeStyles, p.ThemeAssetBase+"/"+path.Clean(style))
	}
	p.ThemeStyles = append(p.ThemeStyles, "/assets/appearance.css")
	p.ThemeStyles = append(p.ThemeStyles, "/assets/code-copy.css")
	if p.View == "entry" || p.View == "admin" || len(p.Notices) > 0 || len(p.BannerNotices) > 0 || len(p.HeroNotices) > 0 || len(p.FullscreenNotices) > 0 {
		p.ThemeStyles = append(p.ThemeStyles, "/assets/code-highlight.css")
	}
	if p.Entry != nil && p.Entry.PageTemplate != "" {
		p.ThemeStyles = append(p.ThemeStyles, "/assets/page-layouts.css")
	}
}
