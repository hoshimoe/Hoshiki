package web

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

const (
	previewSnapshotTTL   = 15 * time.Minute
	previewSnapshotLimit = 64
)

type previewSnapshot struct {
	MemberID   string
	Entry      store.Entry
	ActiveLang string
	ExpiresAt  time.Time
}

type previewSnapshotStore struct {
	mu    sync.Mutex
	items map[string]previewSnapshot
}

func newPreviewSnapshotStore() *previewSnapshotStore {
	return &previewSnapshotStore{items: map[string]previewSnapshot{}}
}

func (p *previewSnapshotStore) put(memberID string, entry store.Entry, activeLang string) string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, v := range p.items {
		if now.After(v.ExpiresAt) {
			delete(p.items, k)
		}
	}
	for len(p.items) >= previewSnapshotLimit {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range p.items {
			if oldestKey == "" || v.ExpiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.ExpiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(p.items, oldestKey)
	}
	p.items[token] = previewSnapshot{
		MemberID:   memberID,
		Entry:      entry,
		ActiveLang: activeLang,
		ExpiresAt:  now.Add(previewSnapshotTTL),
	}
	return token
}

func (p *previewSnapshotStore) get(token, memberID string) (previewSnapshot, bool) {
	if token == "" || memberID == "" {
		return previewSnapshot{}, false
	}
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	snap, ok := p.items[token]
	if !ok {
		return previewSnapshot{}, false
	}
	if now.After(snap.ExpiresAt) {
		delete(p.items, token)
		return previewSnapshot{}, false
	}
	if snap.MemberID != memberID {
		return previewSnapshot{}, false
	}
	return snap, true
}

func (s *Server) createPreviewSession(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	var in struct {
		ID            string                   `json:"id"`
		Kind          string                   `json:"kind"`
		Slug          string                   `json:"slug"`
		Language      string                   `json:"language"`
		ActiveLang    string                   `json:"active_lang"`
		Title         string                   `json:"title"`
		Body          string                   `json:"body"`
		Format        string                   `json:"format"`
		Excerpt       string                   `json:"excerpt"`
		Translations  []store.EntryTranslation `json:"translations"`
		AuthorName    string                   `json:"author_name"`
		PublishedAt   time.Time                `json:"published_at"`
		Pinned        int                      `json:"pinned"`
		Priority      int                      `json:"priority"`
		AllowComments bool                     `json:"allow_comments"`
		PageTemplate  string                   `json:"page_template"`
		CoverMediaID  string                   `json:"cover_media_id"`
		Taxonomies    []store.Taxonomy         `json:"taxonomies"`
	}
	if decode(r, &in) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	if in.Kind == "" {
		in.Kind = "post"
	}
	if in.Kind != "post" && in.Kind != "page" {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	if in.Format == "" {
		in.Format = "markdown"
	}
	if in.Format != "markdown" && in.Format != "html" {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	if in.PageTemplate != "" && (in.Kind != "page" || !store.ValidPageTemplate(in.PageTemplate)) {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	if len(in.Taxonomies) > 100 || len(in.Translations) > 20 || len(in.Body) > 2<<20 || len(in.Title) > 1000 || len(in.Excerpt) > 16000 {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	if err := validateManagedPage(store.EntryInput{Kind: in.Kind, PageTemplate: in.PageTemplate, Taxonomies: in.Taxonomies}, false); err != nil {
		s.failure(w, r, err)
		return
	}
	var cover string
	if in.CoverMediaID != "" {
		if err := s.checkMediaPermission(r.Context(), identity, []string{in.CoverMediaID}); err == nil {
			if _, mErr := s.db.Media(r.Context(), in.CoverMediaID); mErr == nil {
				cover = in.CoverMediaID
			}
		}
	}
	authorName := strings.TrimSpace(in.AuthorName)
	var authorKey string
	if authorName == "" {
		authorName = identity.DisplayName
	}
	if member, mErr := s.db.GetMember(r.Context(), identity.MemberID); mErr == nil {
		if authorName == "" {
			authorName = member.DisplayName
		}
		authorKey = member.PublicKey
	}
	if in.ID != "" {
		if existing, eErr := s.db.Entry(r.Context(), in.ID, false); eErr == nil {
			if existing.AuthorID == identity.MemberID || permitted(identity, store.PermissionEntriesEditAll) {
				if existing.AuthorName != "" {
					authorName = existing.AuthorName
				}
				if existing.AuthorKey != "" {
					authorKey = existing.AuthorKey
				}
			}
		}
	}
	when := in.PublishedAt
	if when.IsZero() {
		when = time.Now().UTC()
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		if in.Kind == "page" {
			title = "未命名頁面"
		} else {
			title = "未命名文章"
		}
	}
	slug := strings.TrimSpace(in.Slug)
	if slug == "" {
		slug = "preview"
	}
	cleanTax := make([]store.Taxonomy, 0, len(in.Taxonomies))
	for _, t := range in.Taxonomies {
		t.Name = strings.TrimSpace(t.Name)
		if t.Name == "" {
			continue
		}
		if t.Kind != "category" {
			t.Kind = "tag"
		}
		if strings.TrimSpace(t.Slug) == "" {
			t.Slug = t.Name
		}
		cleanTax = append(cleanTax, t)
	}
	entry := store.Entry{
		Kind:          in.Kind,
		Slug:          slug,
		Language:      store.NormalizeLanguageTag(in.Language),
		Title:         title,
		Body:          in.Body,
		Format:        in.Format,
		Excerpt:       in.Excerpt,
		Translations:  in.Translations,
		AuthorID:      identity.MemberID,
		AuthorName:    authorName,
		AuthorKey:     authorKey,
		Visibility:    "public",
		Status:        "draft",
		PublishedAt:   when,
		AllowComments: in.AllowComments,
		Pinned:        in.Pinned,
		Priority:      in.Priority,
		Taxonomies:    cleanTax,
		CoverMediaID:  cover,
		PageTemplate:  in.PageTemplate,
	}
	activeLang := store.NormalizeLanguageTag(in.ActiveLang)
	token := s.previewSnapshots.put(identity.MemberID, entry, activeLang)
	url := "/admin/preview/" + token
	jsonResponse(w, http.StatusOK, map[string]string{
		"id":        token,
		"url":       url,
		"embed_url": url + "?embed=1",
	})
}

func (s *Server) adminPreviewSession(w http.ResponseWriter, r *http.Request) {
	identity, _ := r.Context().Value(adminIdentityKey{}).(*auth.Identity)
	if identity == nil || !identity.CanAdmin || !backendAllowed(identity, "entries") {
		s.renderForbidden(w, r, identity, "這個帳號沒有預覽內容的權限。")
		return
	}
	token := strings.TrimSpace(r.PathValue("token"))
	snap, ok := s.previewSnapshots.get(token, identity.MemberID)
	if !ok {
		s.view(w, r, page{View: "error", Title: "預覽已過期", Error: "這個臨時預覽已過期或不存在，請回到編輯器重新產生預覽。", IsPreview: true, IsPreviewEmbed: r.URL.Query().Get("embed") == "1"}, http.StatusNotFound)
		return
	}
	s.renderPreviewEntry(w, r, snap.Entry, r.URL.Query().Get("embed") == "1", snap.ActiveLang)
}

func (s *Server) adminPreviewEntry(w http.ResponseWriter, r *http.Request) {
	identity := s.entryIdentity(w, r, false)
	if identity == nil {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	e, err := s.db.Entry(r.Context(), id, false)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.renderPreviewEntry(w, r, e, r.URL.Query().Get("embed") == "1", "")
}

func (s *Server) renderPreviewEntry(w http.ResponseWriter, r *http.Request, e store.Entry, embed bool, activeLang string) {
	req := r
	if activeLang != "" && strings.TrimSpace(r.URL.Query().Get("lang")) == "" {
		cloned := r.Clone(r.Context())
		q := cloned.URL.Query()
		q.Set("lang", activeLang)
		cloned.URL.RawQuery = q.Encode()
		req = cloned
	}
	// Mark as unsaved preview so prepareEntryPage does not load or render interactive comments.
	previewCopy := e
	previewCopy.ID = ""
	previewCopy.AllowComments = false
	p, err := s.prepareEntryPage(req, previewCopy)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	p.IsPreview = true
	p.IsPreviewEmbed = embed
	p.CommentsEnabled = false
	p.CanEditEntry = false
	s.view(w, req, p, http.StatusOK)
}
