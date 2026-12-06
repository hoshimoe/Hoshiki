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
	Label, URL, Group string
	Current, External bool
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

func (s *Server) resolveNavigation(ctx context.Context, links []store.SiteLayoutLink, current, homePageID string) ([]navigationLink, []navigationGroup, error) {
	result := []navigationLink{}
	groups := []navigationGroup{}
	for _, item := range links {
		target, label := item.URL, item.Label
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
			if label == "" {
				label = entry.Title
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
		link := navigationLink{Label: label, URL: target, Group: item.Group, External: external,
			Current: !external && strings.TrimRight(parsed.Path, "/") == strings.TrimRight(current, "/")}
		result = append(result, link)
		if item.Group == "" {
			groups = append(groups, navigationGroup{Items: []navigationLink{link}})
			continue
		}
		found := false
		for i := range groups {
			if groups[i].Label == item.Group {
				groups[i].Items = append(groups[i].Items, link)
				found = true
				break
			}
		}
		if !found {
			groups = append(groups, navigationGroup{Label: item.Group, Items: []navigationLink{link}})
		}
	}
	return result, groups, nil
}

func (s *Server) applySiteLayout(ctx context.Context, current string, p *page) error {
	layout, err := s.loadSiteLayout(ctx)
	if err != nil {
		return err
	}
	if layout.HeaderEnabled {
		p.HeaderNavigation, p.HeaderGroups, err = s.resolveNavigation(ctx, layout.HeaderLinks, current, layout.HomePageID)
		if err != nil {
			return err
		}
	} else {
		layout.HeaderTitle = ""
	}
	if layout.FooterEnabled {
		p.FooterNavigation, p.FooterGroups, err = s.resolveNavigation(ctx, layout.FooterLinks, current, layout.HomePageID)
		if err != nil {
			return err
		}
	} else {
		layout.FooterText = ""
	}
	if len(layout.HeroLinks) > 0 {
		p.HeroNavigation, _, err = s.resolveNavigation(ctx, layout.HeroLinks, current, layout.HomePageID)
		if err != nil {
			return err
		}
	}
	// Templates receive only resolved public navigation. Raw draft references
	// and their configured labels stay inside the authenticated settings API.
	layout.HeaderLinks, layout.FooterLinks, layout.HeroLinks = nil, nil, nil
	layout.HomePageID = ""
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
	jsonResponse(w, 200, map[string]any{"layout": layout})
}

func (s *Server) pageOptions(w http.ResponseWriter, r *http.Request) {
	if s.requirePermission(w, r, "settings.manage", false) == nil {
		return
	}
	page, limit := pageNumber(r), adminPageSize(r, 30)
	items, total, err := s.db.ListEntries(r.Context(), store.ListOptions{Kind: "page", Page: page, Limit: limit, Query: r.URL.Query().Get("q")})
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
