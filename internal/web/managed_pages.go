package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func managedPageKind(e store.Entry) string {
	if e.Kind != "page" {
		return ""
	}
	switch e.PageTemplate {
	case "builtin-home":
		return "home"
	case "builtin-archive":
		return "archive"
	case "builtin-friends":
		return "friends"
	case "builtin-about":
		return "about"
	case "builtin-section":
		return "section"
	}
	if e.PageTemplate == "" && e.Slug == "links" {
		return "friends"
	}
	return ""
}

func isLegacyEmptyArchivePage(kind, slug, pageTemplate, body string) bool {
	return kind == "page" && slug == "archives" && pageTemplate == "" && strings.TrimSpace(body) == ""
}

func pageCategory(e store.Entry) string {
	for _, taxonomy := range e.Taxonomies {
		if taxonomy.Kind == "category" {
			if taxonomy.ID != "" {
				return taxonomy.ID
			}
			return taxonomy.Slug
		}
	}
	return ""
}

func validateManagedPage(in store.EntryInput, publishing bool) error {
	if in.Kind != "page" {
		return nil
	}
	kind := managedPageKind(store.Entry{Kind: in.Kind, PageTemplate: in.PageTemplate})
	if kind != "home" && kind != "archive" && kind != "section" {
		return nil
	}
	count := 0
	for _, t := range in.Taxonomies {
		if t.Kind == "category" {
			count++
		}
	}
	if count > 1 || publishing && kind == "section" && count != 1 {
		return store.ErrInvalid
	}
	return nil
}

func (s *Server) publicEntry(r *http.Request) (store.Entry, error) {
	e, err := s.db.FindEntry(r.Context(), r.URL.RequestURI(), true)
	if errors.Is(err, store.ErrNotFound) && r.URL.RequestURI() != r.URL.Path {
		e, err = s.db.FindEntry(r.Context(), r.URL.Path, true)
	}
	if errors.Is(err, store.ErrNotFound) && r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
		e, err = s.db.FindEntry(r.Context(), strings.TrimRight(r.URL.Path, "/"), true)
	}
	if errors.Is(err, store.ErrNotFound) {
		trimmed := strings.Trim(r.URL.Path, "/")
		prefix := s.postURLPrefix(r.Context())
		if prefix != "posts" {
			if slug, ok := strings.CutPrefix(trimmed, prefix+"/"); ok && slug != "" && !strings.Contains(slug, "/") {
				e, err = s.db.FindEntry(r.Context(), "/posts/"+slug, true)
			}
		}
		if errors.Is(err, store.ErrNotFound) && prefix != "archives" {
			if slug, ok := strings.CutPrefix(trimmed, "archives/"); ok && slug != "" && !strings.Contains(slug, "/") {
				e, err = s.db.FindEntry(r.Context(), "/posts/"+slug, true)
			}
		}
	}
	return e, err
}

func (s *Server) serveEntry(w http.ResponseWriter, r *http.Request, e store.Entry) {
	if s.clientSearch() && r.URL.Query().Has("q") {
		s.redirectPublicSearch(w, r, store.ListOptions{Taxonomy: pageCategory(e), TaxonomyKind: "category"})
		return
	}
	if r.URL.Query().Get("q") != "" && !s.attemptScoped(r, "search", 100) {
		s.fail(w, r, 429, "rate_limited")
		return
	}
	p, err := s.prepareEntryPage(r, e)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.view(w, r, p, 200)
}

// prepareEntryPage supplies content only. Presentation is shared by the UI
// renderer, including previews, rather than tied to a particular page slug.
func (s *Server) prepareEntryPage(r *http.Request, e store.Entry) (page, error) {
	desiredLang, _ := s.preferredLanguage(r)
	prefix := s.postURLPrefix(r.Context())
	localized, activeLang, authoredMatch, langOptions := localizeEntry(e, entryURLWithPrefix(e, prefix), desiredLang)
	v := s.entryViewForLang(e, desiredLang)
	v.URL = entryURLWithPrefix(localized, prefix)
	v.Languages = langOptions
	v.AvailableLangs = availableLanguageCodes(langOptions)
	p := page{
		View:             "entry",
		Title:            v.Title,
		Description:      v.Excerpt,
		Canonical:        s.cfg.PublicURL + v.URL,
		Entry:            &v,
		PageKind:         managedPageKind(e),
		PageURL:          r.URL.Path,
		ClientSearch:     s.clientSearch(),
		ActiveLanguage:   activeLang,
		AuthoredLanguage: authoredMatch,
	}
	if p.PageKind == "home" || p.PageKind == "section" || p.PageKind == "archive" {
		p.SearchTaxonomy, p.SearchTaxonomyKind = pageCategory(e), "category"
	}
	if r.URL.Path == "/" {
		p.Canonical = s.cfg.PublicURL + "/"
	}
	p.IndependentCommentPage = p.PageKind == "friends" || p.PageKind == "home" || p.PageKind == "archive" || p.PageKind == "section"
	security, err := s.db.SecurityPolicy(r.Context())
	if err != nil {
		return p, err
	}
	reading, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		return p, err
	}
	p.Reading = reading
	if security.GlobalCommentsEnabled && e.ID != "" {
		requested := r.URL.Query().Get("comment_page")
		if requested == "" && !p.IndependentCommentPage {
			requested = r.URL.Query().Get("page")
		}
		order := s.commentOrder(r, reading)
		result, err := s.resolveCommentPage(r.Context(), e.ID, "", commentPageNumber(requested), reading.CommentPageSize, order, r.URL.Query().Get("anchor"))
		if err != nil {
			return p, err
		}
		p.Comments = result.Items
		p.CommentPage, p.CommentPageSize, p.CommentTotal, p.CommentPages = result.Page, result.PageSize, result.Total, result.Pages
		if result.Page > 1 {
			p.CommentPrevious = commentPageURL(r, result.Page-1, order)
		}
		if result.Page < result.Pages {
			p.CommentNext = commentPageURL(r, result.Page+1, order)
		}
	}
	return p, s.populatePageCollections(r, &p)
}

func (s *Server) populatePageCollections(r *http.Request, p *page) error {
	if p.Entry == nil {
		return nil
	}
	e := p.Entry.Entry
	reading := p.Reading
	var err error
	if p.PageKind == "friends" && s.links != nil {
		options, err := s.resolveLinkOptions(r)
		if err != nil {
			return err
		}
		options.Snapshot = true
		links, err := s.links.PublicFriends(r.Context(), options)
		if err != nil {
			return err
		}
		if !s.visitorConsent(r).ThirdPartyAvatars {
			for idx := range links.Items {
				if links.Items[idx].AvatarURL != "" && !strings.HasPrefix(links.Items[idx].AvatarURL, "/avatars/") {
					links.Items[idx].AvatarURL = ""
				}
			}
		}
		p.Friends = &links
		p.FriendsVisible = map[string]bool{}
		for _, friend := range links.Items {
			p.FriendsVisible[friend.ID] = true
		}
		values := r.URL.Query()
		values.Set("sort", links.Sort)
		values.Set("direction", links.Direction)
		values.Set("category", links.Category)
		values.Set("seed", links.Seed)
		if links.Page > 1 {
			values.Set("page", strconv.Itoa(links.Page-1))
			p.FriendsPrevious = p.PageURL + "?" + values.Encode() + "#friends"
		}
		if links.Page*links.PageSize < links.Total {
			values.Set("page", strconv.Itoa(links.Page+1))
			p.FriendsNext = p.PageURL + "?" + values.Encode() + "#friends"
		}
	}
	if p.PageKind == "archive" || p.PageKind == "home" || p.PageKind == "section" {
		if p.PageKind == "section" && pageCategory(e) == "" {
			return nil
		}
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		if s.clientSearch() {
			query = ""
		}
		if len(query) > 500 {
			return store.ErrInvalid
		}
		filters := store.ListOptions{Kind: "post", Public: true, Taxonomy: pageCategory(e), TaxonomyKind: "category", Query: query, Page: pageNumber(r), Limit: reading.HomePageSize}
		p.PublicAuthors = s.publicAuthors(r.Context())
		var entries []store.Entry
		if p.PageKind == "archive" {
			authorKey, pinnedFilter, sortBy, direction, filterErr := parseArchiveFilters(r, reading.ArchiveSort, reading.ArchiveDirection)
			if filterErr != nil {
				return filterErr
			}
			filters.AuthorKey = authorKey
			filters.PinnedFilter = pinnedFilter
			p.FilterAuthor = authorKey
			p.FilterAuthorName = s.publicAuthorName(r.Context(), p.PublicAuthors, authorKey)
			p.FilterPinned = pinnedFilter
			p.FilterSort = sortBy
			p.FilterDirection = direction
			p.HasActiveFilters = authorKey != "" || pinnedFilter != ""
			entries, err = s.db.PublicArchive(r.Context(), filters, sortBy, direction)
		} else {
			authorKey, pinnedFilter, sortMode, filterErr := parsePublicEntryFilters(r)
			if filterErr != nil {
				return filterErr
			}
			filters.AuthorKey = authorKey
			filters.PinnedFilter = pinnedFilter
			filters.Sort = sortMode
			p.FilterAuthor = authorKey
			p.FilterAuthorName = s.publicAuthorName(r.Context(), p.PublicAuthors, authorKey)
			p.FilterPinned = pinnedFilter
			p.FilterSort = sortMode
			p.HasActiveFilters = authorKey != "" || pinnedFilter != "" || (sortMode != "" && sortMode != "priority")
			var total int
			entries, total, err = s.db.ListEntries(r.Context(), filters)
			p.PageCount = max(1, (total+filters.Limit-1)/filters.Limit)
			if err == nil && filters.Page > p.PageCount {
				filters.Page = p.PageCount
				entries, _, err = s.db.ListEntries(r.Context(), filters)
			}
			p.PageNumber = filters.Page
			p.SearchQuery = query
			if p.PageNumber > 1 {
				p.Previous = collectionPageURL(r, p.PageNumber-1)
			}
			if total > p.PageNumber*filters.Limit {
				p.Next = collectionPageURL(r, p.PageNumber+1)
			}
			p.PageLinks = pageLinks(p.PageURL, query, p.PageNumber, p.PageCount)
			for i := range p.PageLinks {
				if !p.PageLinks[i].Gap {
					number, _ := strconv.Atoi(p.PageLinks[i].Label)
					p.PageLinks[i].URL = collectionPageURL(r, number)
				}
			}
		}
		if err != nil {
			return err
		}
		zone, _ := time.LoadLocation(s.cfg.Timezone)
		desiredLang, _ := s.preferredLanguage(r)
		for _, entry := range entries {
			if p.PageKind == "archive" {
				localized, _, _, _ := localizeEntry(entry, entryURLWithPrefix(entry, reading.PostURLPrefix), desiredLang)
				p.Entries = append(p.Entries, entryView{Entry: localized, URL: entryURLWithPrefix(localized, reading.PostURLPrefix), Date: localized.PublishedAt.In(zone).Format("2006.01.02")})
			} else {
				p.Entries = append(p.Entries, s.entryViewForLang(entry, desiredLang))
			}
		}
	}
	return nil
}

func (s *Server) preparePagePreview(r *http.Request, entry entryView) (page, error) {
	policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		return page{}, err
	}
	p := page{View: "entry", Entry: &entry, Title: entry.Title, PageKind: managedPageKind(entry.Entry), PageURL: "/" + url.PathEscape(entry.Slug), Reading: policy, ClientSearch: s.clientSearch()}
	if p.PageKind == "home" || p.PageKind == "section" || p.PageKind == "archive" {
		p.SearchTaxonomy, p.SearchTaxonomyKind = pageCategory(entry.Entry), "category"
	}
	if err = s.populatePageCollections(r, &p); err != nil {
		return page{}, err
	}
	return p, nil
}

func collectionPageURL(r *http.Request, page int) string {
	values := r.URL.Query()
	values.Set("page", strconv.Itoa(page))
	values.Del("anchor")
	return r.URL.Path + "?" + values.Encode()
}

func (s *Server) pageTemplatesAPI(w http.ResponseWriter, r *http.Request) {
	if s.identity(w, r, true, false) == nil {
		return
	}
	selected, err := s.selectedTheme(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": pageTemplateOptions(selected, s.links != nil)})
}
