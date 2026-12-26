package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"golang.org/x/net/html"
)

type publicSearchTaxonomy struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type publicSearchItem struct {
	ID          string                 `json:"id"`
	Kind        string                 `json:"kind"`
	Title       string                 `json:"title"`
	URL         string                 `json:"url"`
	Date        string                 `json:"date"`
	Excerpt     string                 `json:"excerpt"`
	Text        string                 `json:"text"`
	AuthorName  string                 `json:"author_name,omitempty"`
	AuthorKey   string                 `json:"author_key,omitempty"`
	Pinned      int                    `json:"pinned,omitempty"`
	Priority    int                    `json:"priority,omitempty"`
	Taxonomies  []publicSearchTaxonomy `json:"taxonomies"`
	PublishedAt time.Time              `json:"published_at"`
}

func isSearchCollectionPage(templateID string) bool {
	switch templateID {
	case "builtin-home", "builtin-archive", "builtin-section":
		return true
	default:
		return false
	}
}

type publicSearchPayload struct {
	Version string             `json:"version"`
	Items   []publicSearchItem `json:"items"`
}

type publicSearchSnapshot struct {
	plain, compressed   []byte
	plainETag, gzipETag string
}

type publicSearchIndex struct {
	// Publishing mutations and builds share this lock. A build that read an
	// older state cannot replace the snapshot produced by a newer mutation.
	mu        sync.Mutex
	itemsByID map[string]publicSearchItem
	current   atomic.Pointer[publicSearchSnapshot]
}

func (s *Server) clientSearch() bool { return s.cfg.SearchMode != "server" }

// RebuildPublicSearch refreshes a public-only index after external publishing.
// Call after committing the publishing transaction. Requests read only the
// prebuilt bytes; a failed rebuild invalidates the previous snapshot.
func (s *Server) RebuildPublicSearch(ctx context.Context) error {
	if !s.clientSearch() {
		return nil
	}
	s.search.mu.Lock()
	defer s.search.mu.Unlock()
	s.search.itemsByID = nil
	s.search.current.Store(nil)
	return s.rebuildPublicSearchLocked(ctx)
}

func (s *Server) rebuildPublicSearchLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := s.publicSearchEntries(ctx)
	if err != nil {
		return err
	}
	prefix := s.postURLPrefix(ctx)
	location, _ := time.LoadLocation(s.cfg.Timezone)
	items := make([]publicSearchItem, 0, len(entries))
	itemsByID := make(map[string]publicSearchItem, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		item, ok := s.buildPublicSearchItem(entry, location, prefix)
		if !ok {
			continue
		}
		items = append(items, item)
		itemsByID[item.ID] = item
	}
	return s.storePublicSearchItemsLocked(ctx, items, itemsByID)
}

func (s *Server) buildPublicSearchItem(entry store.PublicSearchEntry, location *time.Location, prefix string) (publicSearchItem, bool) {
	kind := entry.Kind
	if kind == "" {
		kind = "post"
	}
	if (kind != "post" && kind != "page") || (kind == "page" && (isSearchCollectionPage(entry.PageTemplate) || isLegacyEmptyArchivePage(kind, entry.Slug, entry.PageTemplate, entry.Body))) {
		return publicSearchItem{}, false
	}
	rendered := string(s.renderer.HTML(entry.Body, entry.Format))
	text := searchPlainText(rendered)
	excerpt := strings.Join(strings.Fields(entry.Excerpt), " ")
	if excerpt == "" {
		excerpt = contentExcerpt(rendered, 140)
	}
	taxonomies := make([]publicSearchTaxonomy, 0, len(entry.Taxonomies))
	for _, taxonomy := range entry.Taxonomies {
		taxonomies = append(taxonomies, publicSearchTaxonomy{ID: taxonomy.ID, Kind: taxonomy.Kind, Slug: taxonomy.Slug, Name: taxonomy.Name})
	}
	return publicSearchItem{
		ID: entry.ID, Kind: kind, Title: entry.Title,
		URL:  entryURLWithPrefix(store.Entry{Kind: kind, Slug: entry.Slug, LegacyID: entry.LegacyID}, prefix),
		Date: entry.PublishedAt.In(location).Format("2006-01-02"), Excerpt: excerpt,
		Text: text, AuthorName: entry.AuthorName, AuthorKey: entry.AuthorKey,
		Pinned: entry.Pinned, Priority: entry.Priority,
		Taxonomies: taxonomies, PublishedAt: entry.PublishedAt,
	}, true
}

func (s *Server) storePublicSearchItemsLocked(ctx context.Context, items []publicSearchItem, itemsByID map[string]publicSearchItem) error {
	encodedItems, err := json.Marshal(items)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(encodedItems)
	version := hex.EncodeToString(hash[:])
	plain, err := json.Marshal(publicSearchPayload{Version: version, Items: items})
	if err != nil {
		return err
	}
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(plain); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.search.itemsByID = itemsByID
	s.search.current.Store(&publicSearchSnapshot{plain: plain, compressed: compressed.Bytes(), plainETag: `"` + version + `-json"`, gzipETag: `"` + version + `-gzip"`})
	return nil
}

func (s *Server) patchPublicSearchEntryLocked(ctx context.Context, entry store.Entry) error {
	if _, isBuiltinStore := s.db.(*store.Store); !isBuiltinStore || s.search.itemsByID == nil {
		return s.rebuildPublicSearchLocked(ctx)
	}
	nextByID := make(map[string]publicSearchItem, len(s.search.itemsByID)+1)
	for k, v := range s.search.itemsByID {
		nextByID[k] = v
	}
	if entry.ID != "" {
		if entry.Status == "published" && entry.Visibility == "public" {
			location, _ := time.LoadLocation(s.cfg.Timezone)
			pub, err := s.db.Entry(ctx, entry.ID, true)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrForbidden) {
					delete(nextByID, entry.ID)
				} else {
					return err
				}
			} else if pub.Status == "published" && pub.Visibility == "public" {
				authorName := ""
				if pub.AuthorKey != "" {
					authorName = pub.AuthorName
				}
				prefix := s.postURLPrefix(ctx)
				if item, ok := s.buildPublicSearchItem(store.PublicSearchEntry{
					ID: pub.ID, Kind: pub.Kind, Slug: pub.Slug, LegacyID: pub.LegacyID,
					PageTemplate: pub.PageTemplate, Title: pub.Title, Body: pub.Body,
					Format: pub.Format, Excerpt: pub.Excerpt, AuthorName: authorName,
					AuthorKey: pub.AuthorKey, Pinned: pub.Pinned, Priority: pub.Priority,
					PublishedAt: pub.PublishedAt, Taxonomies: pub.Taxonomies,
				}, location, prefix); ok {
					nextByID[item.ID] = item
				} else {
					delete(nextByID, entry.ID)
				}
			} else {
				delete(nextByID, entry.ID)
			}
		} else {
			delete(nextByID, entry.ID)
		}
	}
	items := make([]publicSearchItem, 0, len(nextByID))
	for _, item := range nextByID {
		items = append(items, item)
	}
	// Deterministic order by PublishedAt desc, then ID.
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && (items[j].PublishedAt.After(items[j-1].PublishedAt) || (items[j].PublishedAt.Equal(items[j-1].PublishedAt) && items[j].ID < items[j-1].ID)); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
	return s.storePublicSearchItemsLocked(ctx, items, nextByID)
}

func (s *Server) publicSearchEntries(ctx context.Context) ([]store.PublicSearchEntry, error) {
	if provider, ok := s.db.(store.PublicSearchRepository); ok {
		return provider.PublicSearchEntries(ctx)
	}
	// Compatibility providers are read only during rebuilds, never on index GET.
	archive, err := s.db.PublicArchive(ctx, store.ListOptions{Public: true, Kind: "post"}, "date", "desc")
	if err != nil {
		return nil, err
	}
	items := []store.PublicSearchEntry{}
	for _, summary := range archive {
		entry, err := s.db.Entry(ctx, summary.ID, true)
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrForbidden) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if entry.Kind != "post" || entry.Visibility != "public" || entry.Status != "published" {
			continue
		}
		authorName := ""
		if entry.AuthorKey != "" {
			authorName = entry.AuthorName
		}
		items = append(items, store.PublicSearchEntry{ID: entry.ID, Kind: "post", Slug: entry.Slug, LegacyID: entry.LegacyID, Title: entry.Title, Body: entry.Body, Format: entry.Format, Excerpt: entry.Excerpt, AuthorName: authorName, AuthorKey: entry.AuthorKey, Pinned: entry.Pinned, Priority: entry.Priority, PublishedAt: entry.PublishedAt, Taxonomies: entry.Taxonomies})
	}
	for pageNum := 1; ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pages, total, err := s.db.ListEntries(ctx, store.ListOptions{Public: true, Kind: "page", Page: pageNum, Limit: 200})
		if err != nil {
			return nil, err
		}
		if len(pages) == 0 {
			break
		}
		for _, entry := range pages {
			if entry.Kind != "page" || entry.Visibility != "public" || entry.Status != "published" {
				continue
			}
			authorName := ""
			if entry.AuthorKey != "" {
				authorName = entry.AuthorName
			}
			items = append(items, store.PublicSearchEntry{ID: entry.ID, Kind: "page", Slug: entry.Slug, LegacyID: entry.LegacyID, PageTemplate: entry.PageTemplate, Title: entry.Title, Body: entry.Body, Format: entry.Format, Excerpt: entry.Excerpt, AuthorName: authorName, AuthorKey: entry.AuthorKey, Pinned: entry.Pinned, Priority: entry.Priority, PublishedAt: entry.PublishedAt, Taxonomies: entry.Taxonomies})
		}
		if pageNum*200 >= total {
			break
		}
	}
	return items, nil
}

func (s *Server) mutatePublicSearch(ctx context.Context, mutate func() (store.Entry, error)) (store.Entry, error) {
	if !s.clientSearch() {
		return mutate()
	}
	s.search.mu.Lock()
	defer s.search.mu.Unlock()
	entry, mutationErr := mutate()
	if mutationErr == nil && entry.ID != "" {
		// Atomic O(1) incremental swap for built-in Store; custom providers rebuild
		// directly so failure/revocation semantics remain exact.
		if err := s.patchPublicSearchEntryLocked(ctx, entry); err != nil {
			slog.Error("public search index patch failed", "code", "public_search_unavailable")
			if rebuildErr := s.rebuildPublicSearchLocked(ctx); rebuildErr != nil {
				s.search.itemsByID = nil
				s.search.current.Store(nil)
			}
		}
	} else if mutationErr == nil {
		if err := s.rebuildPublicSearchLocked(ctx); err != nil {
			slog.Error("public search index rebuild failed", "code", "public_search_unavailable")
			s.search.itemsByID = nil
			s.search.current.Store(nil)
		}
	}
	return entry, mutationErr
}

func searchPlainText(source string) string {
	tokens := html.NewTokenizer(strings.NewReader(source))
	var out strings.Builder
	skip := 0
	var hidden decorationSkipper
	for {
		kind := tokens.Next()
		if kind == html.ErrorToken {
			break
		}
		token := tokens.Token()
		if hidden.skip(kind, token) {
			continue
		}
		if token.Data == "script" || token.Data == "style" || token.Data == "template" {
			if kind == html.StartTagToken {
				skip++
			} else if kind == html.EndTagToken && skip > 0 {
				skip--
			}
		}
		if skip != 0 {
			continue
		}
		if kind == html.TextToken {
			out.WriteString(token.Data)
		} else if kind == html.StartTagToken || kind == html.EndTagToken || kind == html.SelfClosingTagToken {
			switch token.Data {
			case "br", "p", "div", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6", "li", "tr", "td", "th", "pre", "blockquote", "details", "summary":
				out.WriteByte(' ')
			}
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func (s *Server) publicSearchIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Vary", "Accept-Encoding")
	snapshot := s.search.current.Load()
	if snapshot == nil || !s.clientSearch() {
		w.Header().Set("Cache-Control", "no-store")
		s.fail(w, r, http.StatusServiceUnavailable, "public_search_unavailable")
		return
	}
	data, etag := snapshot.plain, snapshot.plainETag
	if searchAcceptsGzip(r.Header.Get("Accept-Encoding")) {
		data, etag = snapshot.compressed, snapshot.gzipETag
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, no-cache, max-age=0, must-revalidate")
	w.Header().Set("ETag", etag)
	for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		candidate = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(candidate), "W/"))
		if candidate == "*" || candidate == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func searchAcceptsGzip(header string) bool {
	wildcard := false
	for _, part := range strings.Split(header, ",") {
		parts := strings.Split(part, ";")
		encoding := strings.TrimSpace(parts[0])
		quality := 1.0
		for _, option := range parts[1:] {
			key, value, ok := strings.Cut(strings.TrimSpace(option), "=")
			if ok && strings.EqualFold(key, "q") {
				parsed, err := strconv.ParseFloat(value, 64)
				if err != nil || parsed < 0 || parsed > 1 {
					quality = 0
				} else {
					quality = parsed
				}
			}
		}
		if strings.EqualFold(encoding, "gzip") {
			return quality > 0
		}
		if encoding == "*" {
			wildcard = quality > 0
		}
	}
	return wildcard
}

func searchScope(r *http.Request) (store.ListOptions, error) {
	values := r.URL.Query()
	options := store.ListOptions{Query: strings.TrimSpace(values.Get("q")), Page: min(pageNumber(r), 1000000)}
	if len(options.Query) > 500 || len(values.Get("category"))+len(values.Get("tag")) > 512 {
		return options, store.ErrInvalid
	}
	if category := values.Get("category"); category != "" {
		options.Taxonomy, options.TaxonomyKind = category, "category"
	}
	if tag := values.Get("tag"); tag != "" {
		if options.Taxonomy != "" {
			return options, store.ErrInvalid
		}
		options.Taxonomy, options.TaxonomyKind = tag, "tag"
	}
	for _, field := range []struct {
		key string
		out *int
		max int
	}{{"year", &options.Year, 9999}, {"month", &options.Month, 12}} {
		if raw := values.Get(field.key); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 1 || value > field.max {
				return options, store.ErrInvalid
			}
			*field.out = value
		}
	}
	if options.Month != 0 && options.Year == 0 {
		return options, store.ErrInvalid
	}
	if author := strings.TrimSpace(values.Get("author")); author != "" {
		if !validPublicKey(author) {
			return options, store.ErrInvalid
		}
		options.AuthorKey = author
	}
	switch strings.TrimSpace(values.Get("pinned")) {
	case "", "all":
	case "1", "pinned":
		options.PinnedFilter = "pinned"
	default:
		return options, store.ErrInvalid
	}
	switch strings.TrimSpace(values.Get("sort")) {
	case "", "relevance":
		options.Sort = "relevance"
	case "priority", "newest", "oldest":
		options.Sort = strings.TrimSpace(values.Get("sort"))
	default:
		return options, store.ErrInvalid
	}
	return options, nil
}

func (s *Server) searchPage(w http.ResponseWriter, r *http.Request) {
	options, err := searchScope(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !s.clientSearch() {
		path := "/"
		if options.Taxonomy != "" {
			path = "/" + options.TaxonomyKind + "/" + url.PathEscape(options.Taxonomy)
		} else if options.Year != 0 {
			path = "/date/" + strconv.Itoa(options.Year)
			if options.Month != 0 {
				path += "/" + strconv.Itoa(options.Month)
			}
		}
		values := url.Values{"q": {options.Query}}
		if options.Page > 1 {
			values.Set("page", strconv.Itoa(options.Page))
		}
		http.Redirect(w, r, path+"?"+values.Encode(), http.StatusSeeOther)
		return
	}
	taxonomies, err := s.db.Taxonomies(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	categories := make([]store.Taxonomy, 0, len(taxonomies))
	for _, taxonomy := range taxonomies {
		if taxonomy.Kind == "category" {
			categories = append(categories, taxonomy)
		}
	}
	var scopeParts []string
	if options.Taxonomy != "" {
		label := options.Taxonomy
		for _, taxonomy := range taxonomies {
			if taxonomy.Kind == options.TaxonomyKind && (taxonomy.Slug == options.Taxonomy || taxonomy.ID == options.Taxonomy) {
				if taxonomy.Name != "" {
					label = taxonomy.Name
				}
				break
			}
		}
		prefix := "分類："
		if options.TaxonomyKind == "tag" {
			prefix = "標籤："
		}
		scopeParts = append(scopeParts, prefix+label)
	}
	if options.Year != 0 {
		dateLabel := "日期：" + strconv.Itoa(options.Year) + " 年"
		if options.Month != 0 {
			dateLabel += " " + strconv.Itoa(options.Month) + " 月"
		}
		scopeParts = append(scopeParts, dateLabel)
	}
	authors := s.publicAuthors(r.Context())
	authorName := s.publicAuthorName(r.Context(), authors, options.AuthorKey)
	if options.AuthorKey != "" {
		label := authorName
		if label == "" {
			label = options.AuthorKey
		}
		scopeParts = append(scopeParts, "作者："+label)
	}
	if options.PinnedFilter == "pinned" {
		scopeParts = append(scopeParts, "僅看置頂")
	}
	s.view(w, r, page{
		View:               "search",
		Title:              "搜尋內容",
		Taxonomies:         categories,
		PublicAuthors:      authors,
		FilterAuthor:       options.AuthorKey,
		FilterAuthorName:   authorName,
		FilterPinned:       options.PinnedFilter,
		FilterSort:         options.Sort,
		SearchQuery:        options.Query,
		SearchScopeLabel:   strings.Join(scopeParts, " · "),
		SearchTaxonomy:     options.Taxonomy,
		SearchTaxonomyKind: options.TaxonomyKind,
		SearchYear:         options.Year,
		SearchMonth:        options.Month,
		PageNumber:         options.Page,
	}, http.StatusOK)
}

func (s *Server) redirectPublicSearch(w http.ResponseWriter, r *http.Request, scope store.ListOptions) {
	options, err := searchScope(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if scope.Taxonomy != "" {
		options.Taxonomy, options.TaxonomyKind = scope.Taxonomy, scope.TaxonomyKind
	}
	if scope.Year != 0 {
		options.Year, options.Month = scope.Year, scope.Month
	}
	values := url.Values{"q": {options.Query}}
	if options.Taxonomy != "" {
		values.Set(options.TaxonomyKind, options.Taxonomy)
	}
	if options.Year != 0 {
		values.Set("year", strconv.Itoa(options.Year))
	}
	if options.Month != 0 {
		values.Set("month", strconv.Itoa(options.Month))
	}
	if options.AuthorKey != "" {
		values.Set("author", options.AuthorKey)
	}
	if options.PinnedFilter != "" {
		values.Set("pinned", options.PinnedFilter)
	}
	if options.Sort != "" && options.Sort != "relevance" {
		values.Set("sort", options.Sort)
	}
	if options.Page > 1 {
		values.Set("page", strconv.Itoa(options.Page))
	}
	http.Redirect(w, r, "/search?"+values.Encode(), http.StatusSeeOther)
}
