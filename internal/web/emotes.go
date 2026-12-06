package web

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/internal/theme"
)

type emoteCatalogItem struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Text      string `json:"text,omitempty"`
	URL       string `json:"url,omitempty"`
	CanDelete bool   `json:"can_delete,omitempty"`
}
type emoteCatalogGroup struct {
	ID     string             `json:"id"`
	Label  string             `json:"label"`
	Source string             `json:"source"`
	Items  []emoteCatalogItem `json:"items"`
}

func emoteItem(e store.Emote) emoteCatalogItem {
	return emoteCatalogItem{ID: e.ID, Label: e.Label, URL: e.URL, CanDelete: e.CanDelete}
}

func (s *Server) emoteCatalog(w http.ResponseWriter, r *http.Request) {
	groups := defaultEmotes()
	selected, err := s.selectedTheme(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if source, ok := selected.(theme.EmoteSource); ok {
		group := emoteCatalogGroup{ID: "theme", Label: selected.Metadata().Name, Source: "theme", Items: []emoteCatalogItem{}}
		for _, e := range source.Emotes() {
			group.Items = append(group.Items, emoteCatalogItem{ID: e.ID, Label: e.Label, Text: e.Text})
		}
		if len(group.Items) > 0 {
			groups = append(groups, group)
		}
	}
	actor, admin := "", false
	if identity, err := s.currentIdentity(r, false); err == nil && identity != nil {
		actor, admin = identity.MemberID, permitted(identity, "emotes.manage")
		w.Header().Set("Cache-Control", "private, no-store")
	}
	items, total, err := s.db.ListEmotes(r.Context(), actor, admin, pageNumber(r), 100)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	indices := map[string]int{}
	for _, item := range items {
		index, ok := indices[item.PackID]
		if !ok {
			label, source := item.PackName, "users"
			if item.SiteOwned {
				source = "owner"
			}
			if label == "" {
				label = "讀者貼圖"
				if item.SiteOwned {
					label = "本站貼圖"
				}
			}
			index = len(groups)
			indices[item.PackID] = index
			groups = append(groups, emoteCatalogGroup{ID: "pack-" + item.PackID, Label: label, Source: source})
		}
		groups[index].Items = append(groups[index].Items, emoteItem(item))
	}
	jsonResponse(w, 200, map[string]any{"groups": groups, "page": pageNumber(r), "total": total, "page_size": 100})
}

func (s *Server) emotePack(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	if scope != "site" && scope != "personal" {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	site := scope == "site"
	identity := s.identity(w, r, site, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	if (site || r.Method != http.MethodGet) && (!identity.CanAdmin || !permitted(identity, "emotes.manage")) {
		s.fail(w, r, 403, "forbidden")
		return
	}
	packID := strings.TrimSpace(r.URL.Query().Get("pack_id"))
	if r.Method == http.MethodPut {
		var input struct {
			Name   string `json:"name"`
			PackID string `json:"pack_id"`
		}
		if err := decode(r, &input); err != nil {
			s.failure(w, r, err)
			return
		}
		targetPack := packID
		if strings.TrimSpace(input.PackID) != "" {
			targetPack = strings.TrimSpace(input.PackID)
		}
		if targetPack != "" && targetPack != "default" {
			repo, ok := s.db.(store.EmotePackRepository)
			if !ok {
				s.fail(w, r, 503, "storage_unavailable")
				return
			}
			info, err := repo.RenameEmotePack(r.Context(), identity.MemberID, site, targetPack, input.Name, r.Header.Get("Idempotency-Key"))
			if err != nil {
				s.failure(w, r, err)
				return
			}
			jsonResponse(w, 200, map[string]any{"id": info.ID, "name": info.Name, "pack": info})
			return
		}
		name, err := s.db.SetEmotePackName(r.Context(), identity.MemberID, site, input.Name, r.Header.Get("Idempotency-Key"))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, map[string]string{"id": "default", "name": name})
		return
	}
	const pageSize = 24
	page := pageNumber(r)
	if packID != "" && packID != "default" {
		repo, ok := s.db.(store.EmotePackRepository)
		if !ok {
			s.fail(w, r, 503, "storage_unavailable")
			return
		}
		info, items, total, err := repo.EmotePackByID(r.Context(), identity.MemberID, site, packID, page, pageSize)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		result := make([]emoteCatalogItem, 0, len(items))
		for _, item := range items {
			result = append(result, emoteItem(item))
		}
		resp := map[string]any{"id": info.ID, "name": info.Name, "is_default": info.IsDefault, "items": result, "page": page, "page_size": pageSize, "total": total}
		if packs, perr := repo.ListEmotePacks(r.Context(), identity.MemberID, site); perr == nil {
			resp["packs"] = packs
			resp["multi_pack"] = true
		}
		jsonResponse(w, 200, resp)
		return
	}
	name, items, total, err := s.db.EmotePack(r.Context(), identity.MemberID, site, page, pageSize)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	result := make([]emoteCatalogItem, 0, len(items))
	for _, item := range items {
		result = append(result, emoteItem(item))
	}
	resp := map[string]any{"id": "default", "name": name, "is_default": true, "items": result, "page": page, "page_size": pageSize, "total": total}
	if repo, ok := s.db.(store.EmotePackRepository); ok {
		if packs, perr := repo.ListEmotePacks(r.Context(), identity.MemberID, site); perr == nil {
			resp["packs"] = packs
			resp["multi_pack"] = true
		}
	}
	jsonResponse(w, 200, resp)
}

func (s *Server) emotePacks(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	if scope != "site" && scope != "personal" {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	site := scope == "site"
	identity := s.identity(w, r, site, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	if (site || r.Method != http.MethodGet) && (!identity.CanAdmin || !permitted(identity, "emotes.manage")) {
		s.fail(w, r, 403, "forbidden")
		return
	}
	repo, ok := s.db.(store.EmotePackRepository)
	if r.Method == http.MethodPost {
		if !ok {
			s.fail(w, r, 503, "storage_unavailable")
			return
		}
		var input struct {
			Name string `json:"name"`
		}
		if err := decode(r, &input); err != nil {
			s.failure(w, r, err)
			return
		}
		pack, err := repo.CreateEmotePack(r.Context(), identity.MemberID, site, input.Name, r.Header.Get("Idempotency-Key"))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 201, map[string]any{"pack": pack})
		return
	}
	if ok {
		packs, err := repo.ListEmotePacks(r.Context(), identity.MemberID, site)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"items": packs, "multi_pack": true})
		return
	}
	name, _, total, err := s.db.EmotePack(r.Context(), identity.MemberID, site, 1, 1)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{
		"items":      []store.EmotePackInfo{{ID: "default", Scope: scope, Name: name, Count: total, IsDefault: true}},
		"multi_pack": false,
	})
}

func (s *Server) emotePackByID(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	if scope != "site" && scope != "personal" {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	site := scope == "site"
	identity := s.identity(w, r, site, true)
	if identity == nil {
		return
	}
	if !identity.CanAdmin || !permitted(identity, "emotes.manage") {
		s.fail(w, r, 403, "forbidden")
		return
	}
	repo, ok := s.db.(store.EmotePackRepository)
	if !ok {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	packID := r.PathValue("id")
	if r.Method == http.MethodDelete {
		if err := repo.DeleteEmotePack(r.Context(), identity.MemberID, site, packID, r.Header.Get("Idempotency-Key")); err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, map[string]bool{"ok": true})
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	if err := decode(r, &input); err != nil {
		s.failure(w, r, err)
		return
	}
	pack, err := repo.RenameEmotePack(r.Context(), identity.MemberID, site, packID, input.Name, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"pack": pack})
}

func (s *Server) moveEmotePack(w http.ResponseWriter, r *http.Request) {
	i := s.requirePermission(w, r, "emotes.manage", true)
	if i == nil {
		return
	}
	if !i.CanAdmin {
		s.fail(w, r, 403, "forbidden")
		return
	}
	repo, ok := s.db.(store.EmotePackRepository)
	if !ok {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	var input struct {
		Scope  string `json:"scope"`
		PackID string `json:"pack_id"`
	}
	if err := decode(r, &input); err != nil {
		s.failure(w, r, err)
		return
	}
	if input.Scope != "site" && input.Scope != "personal" {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	if err := repo.SetEmotePack(r.Context(), i.MemberID, input.Scope == "site", r.PathValue("id"), input.PackID, r.Header.Get("Idempotency-Key")); err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (s *Server) emoteFile(w http.ResponseWriter, r *http.Request) {
	emote, err := s.db.Emote(r.Context(), r.PathValue("id"))
	if err != nil || emote.Status != "active" {
		s.fail(w, r, 404, "not_found")
		return
	}
	media, err := s.db.Media(r.Context(), emote.MediaID)
	if err != nil {
		s.fail(w, r, 404, "not_found")
		return
	}
	r.SetPathValue("id", media.ID)
	r.SetPathValue("name", media.Name)
	s.media(w, r)
}

func (s *Server) deleteEmote(w http.ResponseWriter, r *http.Request) {
	i := s.requirePermission(w, r, "emotes.manage", true)
	if i == nil {
		return
	}
	if !i.CanAdmin {
		s.fail(w, r, 403, "forbidden")
		return
	}
	if err := s.db.DeleteEmote(r.Context(), i.MemberID, r.PathValue("id"), r.Header.Get("Idempotency-Key"), true); err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (s *Server) uploadEmote(w http.ResponseWriter, r *http.Request) {
	if !s.attempt(r) {
		s.fail(w, r, 429, "rate_limited")
		return
	}
	i := s.requirePermission(w, r, "emotes.manage", true)
	if i == nil {
		return
	}
	if !i.CanAdmin {
		s.fail(w, r, 403, "forbidden")
		return
	}
	if key := r.Header.Get("Idempotency-Key"); len(key) < 8 || len(key) > 160 {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	access, err := s.db.CanComment(r.Context(), i.MemberID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if access.Restricted {
		s.fail(w, r, 403, "forbidden")
		return
	}
	select {
	case s.uploads <- struct{}{}:
		defer func() { <-s.uploads }()
	default:
		s.fail(w, r, 429, "rate_limited")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 600<<10)
	if err = r.ParseMultipartForm(256 << 10); err != nil {
		s.fail(w, r, 413, "upload_too_large")
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	siteOwned := true
	switch r.FormValue("scope") {
	case "site":
		if !permitted(i, "emotes.manage") {
			s.fail(w, r, 403, "forbidden")
			return
		}
	case "personal":
		siteOwned = false
	case "":
	default:
		s.fail(w, r, 422, "invalid_input")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (512<<10)+1))
	if err != nil || len(data) > 512<<10 {
		s.fail(w, r, 413, "upload_too_large")
		return
	}
	dimensions, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || dimensions.Width < 1 || dimensions.Height < 1 || dimensions.Width > 512 || dimensions.Height > 512 || (format != "png" && format != "jpeg" && format != "gif" && format != "webp") {
		s.fail(w, r, 422, "invalid_image")
		return
	}
	normalized, err := normalizeUploadedFile(data, header.Filename, header.Header.Get("Content-Type"))
	if errors.Is(err, errUploadBusy) {
		s.fail(w, r, 429, "rate_limited")
		return
	}
	if err != nil {
		s.fail(w, r, 422, "invalid_image")
		return
	}
	if len(normalized.Data) > 512<<10 {
		s.fail(w, r, 413, "upload_too_large")
		return
	}
	id := store.ID()
	storageKey := id + normalized.Extension
	if err = s.blobs.Put(r.Context(), storageKey, normalized.Data); err != nil {
		s.failure(w, r, err)
		return
	}
	media := store.Media{ID: id, StorageKey: storageKey, Name: strings.TrimSuffix(safeName(header.Filename), filepath.Ext(header.Filename)) + normalized.Extension, MIME: normalized.MIME, Size: int64(len(normalized.Data)), Checksum: checksum(normalized.Data), CreatedAt: time.Now().UTC()}
	item, err := s.db.AddEmote(r.Context(), i.MemberID, siteOwned, r.FormValue("label"), media, r.Header.Get("Idempotency-Key"))
	if err != nil {
		check, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
		defer cancel()
		if _, lookupErr := s.db.Media(check, id); errors.Is(lookupErr, store.ErrNotFound) {
			_ = s.blobs.Delete(check, storageKey)
		}
		s.failure(w, r, err)
		return
	}
	if item.MediaID != id {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
		_ = s.blobs.Delete(cleanCtx, storageKey)
		cancel()
		current, readErr := s.db.Emote(r.Context(), item.ID)
		if readErr != nil || current.Status != "active" {
			s.fail(w, r, 409, "revision_conflict")
			return
		}
		existing, readErr := s.db.Media(r.Context(), item.MediaID)
		if readErr == nil {
			readErr = s.verifyMedia(r.Context(), existing)
		}
		if readErr != nil {
			s.failure(w, r, readErr)
			return
		}
	}
	if packID := strings.TrimSpace(r.FormValue("pack_id")); packID != "" && packID != "default" {
		if repo, ok := s.db.(store.EmotePackRepository); ok {
			if err := repo.SetEmotePack(r.Context(), i.MemberID, siteOwned, item.ID, packID, r.Header.Get("Idempotency-Key")+"-pack"); err != nil {
				s.failure(w, r, err)
				return
			}
		}
	}
	item.CanDelete = true
	jsonResponse(w, 201, map[string]any{"item": emoteItem(item)})
}
