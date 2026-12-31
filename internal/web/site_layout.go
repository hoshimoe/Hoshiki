package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/store"
)

type navigationLink struct {
	Label, URL, Group, Icon string
	Current, External       bool
}

type navigationGroup struct {
	Label string
	Items []navigationLink
}

func (s *Server) loadSiteLayout(ctx context.Context) (store.SiteLayout, error) {
	layout := store.DefaultSiteLayout()
	if repo, ok := s.db.(store.SiteLayoutRepository); ok {
		var err error
		layout, err = repo.SiteLayout(ctx)
		if err != nil {
			return layout, err
		}
	}
	if layout.Revision == 1 {
		if layout.HeaderTitle == "" {
			layout.HeaderTitle = s.cfg.Title
		}
		if layout.FooterText == "" {
			layout.FooterText = "© " + s.cfg.Author
		}
		if s.links == nil && len(layout.HeaderLinks) > 0 {
			filtered := make([]store.SiteLayoutLink, 0, len(layout.HeaderLinks))
			for _, link := range layout.HeaderLinks {
				if link.PageID == "" && link.URL == "/links" {
					continue
				}
				filtered = append(filtered, link)
			}
			layout.HeaderLinks = filtered
		}
	}
	return layout, nil
}

func (s *Server) resolveNavigation(ctx context.Context, links []store.SiteLayoutLink, current, homePageID, uiLang string) ([]navigationLink, []navigationGroup, error) {
	result := []navigationLink{}
	groups := []navigationGroup{}
	for _, item := range links {
		target, label := item.URL, item.Label
		localizedPageTitle := ""
		if item.PageID != "" {
			entry, err := s.db.Entry(ctx, item.PageID, true)
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrForbidden) {
				continue
			}
			if err != nil {
				return nil, nil, err
			}
			if entry.Kind != "page" {
				continue
			}
			target = entryURL(entry)
			if entry.ID == homePageID {
				target = "/"
			}
			localized, _, _, _ := localizeEntry(entry, target, uiLang)
			localizedPageTitle = localized.Title
			if label == "" {
				label = localizedPageTitle
			}
		}
		if uiLang != "" && len(item.Labels) > 0 {
			if custom := strings.TrimSpace(item.Labels[uiLang]); custom != "" {
				label = custom
			} else if item.PageID != "" && item.Label == "" && localizedPageTitle != "" {
				label = localizedPageTitle
			} else {
				label = translateCommonLabel(label, uiLang)
			}
		} else if uiLang != "" {
			if item.PageID != "" && item.Label == "" && localizedPageTitle != "" {
				label = localizedPageTitle
			} else {
				label = translateCommonLabel(label, uiLang)
			}
		}
		groupLabel := item.Group
		if groupLabel != "" && uiLang != "" {
			if custom := strings.TrimSpace(item.GroupLabels[uiLang]); custom != "" {
				groupLabel = custom
			} else {
				groupLabel = translateCommonLabel(groupLabel, uiLang)
			}
		}
		parsed, err := url.Parse(target)
		if err != nil || target == "" {
			continue
		}
		if parsed.Host != "" && !parsed.IsAbs() || strings.HasPrefix(parsed.Path, "//") || strings.ContainsAny(parsed.Path, "\\\r\n\x00") {
			continue
		}
		if parsed.IsAbs() && parsed.Scheme != "http" && parsed.Scheme != "https" {
			continue
		}
		external := parsed.IsAbs()
		icon := item.Icon
		if icon == "" {
			icon = inferLinkIcon(target)
		} else if icon == "none" {
			icon = ""
		}
		link := navigationLink{Label: label, URL: target, Group: groupLabel, Icon: icon, External: external,
			Current: !external && strings.TrimRight(parsed.Path, "/") == strings.TrimRight(current, "/")}
		result = append(result, link)
		if groupLabel == "" {
			groups = append(groups, navigationGroup{Items: []navigationLink{link}})
			continue
		}
		found := false
		for i := range groups {
			if groups[i].Label == groupLabel {
				groups[i].Items = append(groups[i].Items, link)
				found = true
				break
			}
		}
		if !found {
			groups = append(groups, navigationGroup{Label: groupLabel, Items: []navigationLink{link}})
		}
	}
	return result, groups, nil
}

func resolveLocalizedCopy(base, explicitOverride, uiLang string) string {
	if explicitOverride != "" {
		return explicitOverride
	}
	return translateCommonLabel(base, uiLang)
}

func (s *Server) applySiteLayout(ctx context.Context, current string, p *page) error {
	layout, err := s.loadSiteLayout(ctx)
	if err != nil {
		return err
	}
	return s.applySiteLayoutWith(ctx, current, layout, p)
}

func (s *Server) applySiteLayoutWith(ctx context.Context, current string, layout store.SiteLayout, p *page) error {
	uiLang := p.UILanguage
	if uiLang == "" {
		uiLang = defaultUILanguage
	}
	tr := layout.Translations[uiLang]

	baseSiteTitle := layout.SiteTitle
	if baseSiteTitle == "" {
		baseSiteTitle = s.cfg.Title
	}
	resolvedSiteTitle := resolveLocalizedCopy(baseSiteTitle, tr.SiteTitle, uiLang)
	if p.Title == "" || p.Title == s.cfg.Title {
		p.Title = resolvedSiteTitle
	}
	p.SiteTitle = resolvedSiteTitle

	baseTagline := layout.SiteTagline
	if baseTagline == "" {
		baseTagline = s.cfg.Tagline
	}
	p.SiteTagline = resolveLocalizedCopy(baseTagline, tr.SiteTagline, uiLang)

	baseDesc := layout.SiteDescription
	if baseDesc == "" {
		baseDesc = s.cfg.Description
	}
	resolvedDesc := resolveLocalizedCopy(baseDesc, tr.SiteDescription, uiLang)
	if p.Description == "" || p.Description == s.cfg.Description {
		p.Description = resolvedDesc
	}

	if layout.HeaderEnabled {
		baseHeaderTitle := layout.HeaderTitle
		if baseHeaderTitle == "" && layout.SiteTitle != "" {
			baseHeaderTitle = layout.SiteTitle
		}
		if baseHeaderTitle != "" {
			layout.HeaderTitle = resolveLocalizedCopy(baseHeaderTitle, tr.HeaderTitle, uiLang)
		} else if tr.HeaderTitle != "" {
			layout.HeaderTitle = tr.HeaderTitle
		}
		var err error
		p.HeaderNavigation, p.HeaderGroups, err = s.resolveNavigation(ctx, layout.HeaderLinks, current, layout.HomePageID, uiLang)
		if err != nil {
			return err
		}
	} else {
		layout.HeaderTitle = ""
	}
	if layout.FooterEnabled {
		layout.FooterText = resolveLocalizedCopy(layout.FooterText, tr.FooterText, uiLang)
		var err error
		p.FooterNavigation, p.FooterGroups, err = s.resolveNavigation(ctx, layout.FooterLinks, current, layout.HomePageID, uiLang)
		if err != nil {
			return err
		}
	} else {
		layout.FooterText = ""
	}
	layout.HeroKicker = resolveLocalizedCopy(layout.HeroKicker, tr.HeroKicker, uiLang)
	layout.FeedHeading = resolveLocalizedCopy(layout.FeedHeading, tr.FeedHeading, uiLang)

	if layout.ShowHeroLinks() {
		heroLinks := layout.HeroLinks
		if len(heroLinks) == 0 {
			searchURL := "#journal"
			if p.ClientSearch || s.clientSearch() {
				searchURL = "/search"
			}
			heroLinks = store.DefaultHeroLinks(searchURL)
		}
		var err error
		p.HeroNavigation, _, err = s.resolveNavigation(ctx, heroLinks, current, layout.HomePageID, uiLang)
		if err != nil {
			return err
		}
	}

	// Localize taxonomy labels across page collections and entries.
	for i := range p.Taxonomies {
		p.Taxonomies[i].Name = localizeTaxonomyName(p.Taxonomies[i], layout, uiLang)
	}
	for i := range p.Entries {
		for j := range p.Entries[i].Taxonomies {
			p.Entries[i].Taxonomies[j].Name = localizeTaxonomyName(p.Entries[i].Taxonomies[j], layout, uiLang)
		}
	}
	if p.Entry != nil {
		for j := range p.Entry.Taxonomies {
			p.Entry.Taxonomies[j].Name = localizeTaxonomyName(p.Entry.Taxonomies[j], layout, uiLang)
		}
	}
	if p.Profile != nil {
		for i := range p.Profile.Posts {
			for j := range p.Profile.Posts[i].Taxonomies {
				p.Profile.Posts[i].Taxonomies[j].Name = localizeTaxonomyName(p.Profile.Posts[i].Taxonomies[j], layout, uiLang)
			}
		}
	}

	p.UI = buildUIMessages(uiLang, layout.UILabels)
	p.ClientI18nJSON = buildClientI18nJSON(uiLang, p.UI)
	if p.HTMLLang == "" {
		p.HTMLLang = htmlLangTag(uiLang)
	}
	for i := range p.Entries {
		p.Entries[i].UI = p.UI
	}
	if p.Entry != nil {
		p.Entry.UI = p.UI
	}
	if p.Profile != nil {
		for i := range p.Profile.Posts {
			p.Profile.Posts[i].UI = p.UI
		}
	}

	// Localize default view titles when not explicitly authored.
	switch p.View {
	case "search":
		if p.Title == "" || p.Title == "搜尋" || p.Title == "搜尋內容" {
			p.Title = p.T("search_heading")
		}
	case "settings":
		if p.Title == "" || p.Title == "閱讀設定" {
			p.Title = p.T("settings_title")
		}
	case "account":
		if p.Title == "" || p.Title == "我的帳號" {
			p.Title = p.T("account_title")
		}
	case "privacy":
		if p.Title == "" || p.Title == "隱私說明" {
			p.Title = translateCommonLabel(p.Title, uiLang)
		}
	case "archive":
		if p.Title == "歸檔" {
			p.Title = p.T("archive_heading")
		} else if p.SearchTaxonomy != "" {
			for _, tax := range p.Taxonomies {
				if tax.Slug == p.SearchTaxonomy || tax.ID == p.SearchTaxonomy {
					p.Title = tax.Name
					break
				}
			}
			p.Title = translateCommonLabel(p.Title, uiLang)
		}
	}

	// Templates receive only resolved public navigation. Raw draft references
	// and their configured labels stay inside the authenticated settings API.
	layout.HeaderLinks, layout.FooterLinks, layout.HeroLinks = nil, nil, nil
	layout.HomePageID = ""
	layout.Translations, layout.UILabels, layout.TaxonomyLabels = nil, nil, nil
	p.SiteLayout = layout
	return nil
}

func (s *Server) siteLayoutSettings(w http.ResponseWriter, r *http.Request) {
	i := s.requirePermission(w, r, "settings.manage", r.Method == http.MethodPut)
	if i == nil {
		return
	}
	repo, ok := s.db.(store.SiteLayoutRepository)
	if !ok {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	if r.Method == http.MethodPut {
		var input store.SiteLayout
		if err := decode(r, &input); err != nil {
			s.failure(w, r, err)
			return
		}
		if input.HeaderLinks == nil || input.FooterLinks == nil {
			s.failure(w, r, store.ErrInvalid)
			return
		}
		result, err := repo.SetSiteLayout(r.Context(), i.MemberID, input.Revision, input, r.Header.Get("Idempotency-Key"))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, result)
		return
	}
	layout, err := s.loadSiteLayout(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	searchURL := "#journal"
	if s.clientSearch() {
		searchURL = "/search"
	}
	if layout.ShowHeroLinks() && len(layout.HeroLinks) == 0 {
		layout.HeroLinks = store.DefaultHeroLinks(searchURL)
	}
	taxonomies, _ := s.db.AllTaxonomies(r.Context())
	categories := make([]store.Taxonomy, 0)
	for _, tax := range taxonomies {
		if tax.Kind == "category" {
			categories = append(categories, tax)
		}
	}
	jsonResponse(w, 200, map[string]any{
		"layout": layout,
		"defaults": map[string]any{
			"site_title":       s.cfg.Title,
			"site_tagline":     s.cfg.Tagline,
			"site_description": s.cfg.Description,
			"author":           s.cfg.Author,
			"friends_enabled":  s.links != nil,
			"hero_links":       store.DefaultHeroLinks(searchURL),
		},
		"ui_catalog":    uiCatalogSpecs(),
		"taxonomies":    categories,
		"common_labels": commonLabelTranslations,
		"languages":     supportedUILanguages,
	})
}

func (s *Server) pageOptions(w http.ResponseWriter, r *http.Request) {
	identity := s.requirePermission(w, r, "settings.manage", false)
	if identity == nil {
		return
	}
	canViewAll := permitted(identity, "entries.edit_all")
	page, limit := pageNumber(r), adminPageSize(r, 30)
	opts := store.ListOptions{Kind: "page", Page: page, Limit: limit, Query: r.URL.Query().Get("q")}
	if !canViewAll {
		opts.Public = true
	}
	items, total, err := s.db.ListEntries(r.Context(), opts)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	type option struct {
		ID        string `json:"id"`
		Title     string `json:"title"`
		Path      string `json:"path"`
		Status    string `json:"status"`
		Published bool   `json:"published"`
	}
	out := []option{}
	for _, e := range items {
		published, readErr := s.db.Entry(r.Context(), e.ID, true)
		if readErr != nil && !errors.Is(readErr, store.ErrNotFound) && !errors.Is(readErr, store.ErrForbidden) {
			s.failure(w, r, readErr)
			return
		}
		out = append(out, option{e.ID, e.Title, entryURL(e), e.Status, readErr == nil && published.Kind == "page"})
	}
	jsonResponse(w, 200, map[string]any{"items": out, "total": total, "page": page, "page_size": limit})
}

func (s *Server) categories(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, r.Method == http.MethodPost)
	if i == nil {
		return
	}
	if r.Method == http.MethodPost {
		repo, ok := s.db.(store.CategoryRepository)
		if !ok {
			s.fail(w, r, 503, "storage_unavailable")
			return
		}
		var input struct {
			Name string `json:"name"`
			Slug string `json:"slug"`
		}
		if err := decode(r, &input); err != nil {
			s.failure(w, r, err)
			return
		}
		result, err := repo.CreateCategory(r.Context(), i.MemberID, input.Name, input.Slug, r.Header.Get("Idempotency-Key"))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 201, result)
		return
	}
	items, err := s.db.AllTaxonomies(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	categories := []store.Taxonomy{}
	for _, item := range items {
		if item.Kind == "category" {
			categories = append(categories, item)
		}
	}
	jsonResponse(w, 200, map[string]any{"items": categories})
}

func (s *Server) adminTaxonomies(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, false, false)
	if i == nil || !backendAllowed(i, "entries") {
		if i != nil {
			s.fail(w, r, http.StatusForbidden, "forbidden")
		}
		return
	}
	allItems, err := s.db.AllTaxonomies(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	categories := make([]store.Taxonomy, 0)
	tags := make([]store.Taxonomy, 0)
	if permitted(i, store.PermissionEntriesEditAll) {
		for _, item := range allItems {
			if item.Kind == "category" {
				categories = append(categories, item)
			} else if item.Kind == "tag" {
				tags = append(tags, item)
			}
		}
	} else {
		for _, item := range allItems {
			if item.Kind == "category" {
				categories = append(categories, item)
			}
		}
		pubItems, pubErr := s.db.Taxonomies(r.Context())
		if pubErr != nil {
			s.failure(w, r, pubErr)
			return
		}
		for _, item := range pubItems {
			if item.Kind == "tag" {
				tags = append(tags, item)
			}
		}
	}
	items := make([]store.Taxonomy, 0, len(categories)+len(tags))
	items = append(items, categories...)
	items = append(items, tags...)
	jsonResponse(w, http.StatusOK, map[string]any{
		"items":      items,
		"categories": categories,
		"tags":       tags,
	})
}

func (s *Server) categoryItem(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	if !permitted(i, "entries.edit_all") {
		s.fail(w, r, http.StatusForbidden, "forbidden")
		return
	}
	repo, ok := s.db.(store.CategoryManagementRepository)
	if !ok {
		s.fail(w, r, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
		return
	}
	if r.Method == http.MethodDelete {
		if err := repo.DeleteCategory(r.Context(), i.MemberID, id, r.Header.Get("Idempotency-Key")); err != nil {
			s.failure(w, r, err)
			return
		}
		if s.clientSearch() {
			_ = s.RebuildPublicSearch(r.Context())
		}
		jsonResponse(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
		return
	}
	var input struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}
	if err := decode(r, &input); err != nil {
		s.failure(w, r, err)
		return
	}
	updated, err := repo.UpdateCategory(r.Context(), i.MemberID, id, input.Name, input.Slug, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if s.clientSearch() {
		_ = s.RebuildPublicSearch(r.Context())
	}
	jsonResponse(w, http.StatusOK, updated)
}
