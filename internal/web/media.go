package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	hmedia "github.com/hoshimoe/hoshiki/media"
	_ "golang.org/x/image/webp"
)

func (s *Server) publishEntry(ctx context.Context, actor, id string, revision int64, key string) (store.Entry, error) {
	entry, err := s.db.Entry(ctx, id, false)
	if err != nil {
		return store.Entry{}, err
	}
	if entry.Revision == revision {
		if err = s.verifyEntryMedia(ctx, entry); err != nil {
			return store.Entry{}, err
		}
	}
	return s.db.PublishEntry(ctx, actor, id, revision, key)
}

// verifyEntryMedia makes sure that readers get every file of the entry. Files
// that are certainly gone or damaged are named in a store.MediaMissingError,
// which only a change of the entry or the file resolves. Any other error says
// that the storage could not answer, and the same request may succeed later.
func (s *Server) verifyEntryMedia(ctx context.Context, entry store.Entry) error {
	site, err := url.Parse(s.cfg.PublicURL)
	if err != nil {
		return err
	}
	ids := s.renderer.Media(entry.Body, entry.Format, site.Host)
	for _, translation := range entry.Translations {
		ids = append(ids, s.renderer.Media(translation.Body, translation.Format, site.Host)...)
	}
	if entry.CoverMediaID != "" {
		ids = append(ids, entry.CoverMediaID)
	}
	// The entry also refers to files that its text only mentions, such as in a
	// code sample. Readers do not need those.
	mentioned := mediaReferences(entry.Body, entry.Translations...)
	for _, id := range entry.MediaIDs {
		if !slices.Contains(mentioned, id) {
			ids = append(ids, id)
		}
	}
	checked := map[string]bool{}
	var missing []string
	for _, id := range ids {
		if checked[id] {
			continue
		}
		checked[id] = true
		if err = ctx.Err(); err != nil {
			return err
		}
		media, err := s.db.Media(ctx, id)
		if err == nil {
			err = s.verifyMedia(ctx, media)
		}
		switch {
		case errors.Is(err, store.ErrNotFound), errors.Is(err, hmedia.ErrNotFound), errors.Is(err, errMediaDamaged):
			missing = append(missing, id)
		case err != nil:
			return err
		}
	}
	if len(missing) > 0 {
		return &store.MediaMissingError{IDs: missing}
	}
	return nil
}

var errMediaDamaged = errors.New("media file does not match its record")

func (s *Server) verifyMedia(ctx context.Context, media store.Media) error {
	if err := hmedia.ValidateKey(media.StorageKey); err != nil {
		return errors.New("invalid media storage key")
	}
	info, err := s.blobs.Stat(ctx, media.StorageKey)
	if err != nil {
		return err
	}
	if info.Size != media.Size {
		return errMediaDamaged
	}
	file, _, err := s.blobs.Open(ctx, media.StorageKey)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != media.Checksum {
		return errMediaDamaged
	}
	return nil
}

func (s *Server) legacyMedia(w http.ResponseWriter, r *http.Request) {
	m, err := s.db.MediaByLegacyPath(r.Context(), r.URL.Path)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	r.SetPathValue("id", m.ID)
	r.SetPathValue("name", m.Name)
	s.media(w, r)
}

var mediaPattern = regexp.MustCompile(`/media/([a-f0-9]{32})/`)

func mediaReferences(body string, translations ...store.EntryTranslation) []string {
	var result []string
	seen := map[string]bool{}
	collect := func(body string) {
		for _, match := range mediaPattern.FindAllStringSubmatch(body, -1) {
			if !seen[match[1]] {
				result = append(result, match[1])
				seen[match[1]] = true
			}
		}
	}
	collect(body)
	for _, tr := range translations {
		collect(tr.Body)
	}
	return result
}

func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	m, err := s.db.Media(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, 404, "not_found")
		return
	}
	public, err := s.db.MediaPublic(r.Context(), m.ID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !public {
		identity, err := s.currentIdentity(r, true)
		if err != nil || !permitted(identity, "media.manage") {
			s.fail(w, r, 404, "not_found")
			return
		}
	} else {
		w.Header().Set("Cache-Control", "public, max-age=86400, stale-while-revalidate=604800")
		if m.Checksum != "" {
			etag := `"` + m.Checksum + `"`
			if _, hasWidth := r.URL.Query()["width"]; !hasWidth {
				w.Header().Set("ETag", etag)
				if matchETag(r.Header.Get("If-None-Match"), etag) {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
		}
	}
	if err := hmedia.ValidateKey(m.StorageKey); err != nil {
		s.fail(w, r, 404, "not_found")
		return
	}
	info, err := s.blobs.Stat(r.Context(), m.StorageKey)
	if err != nil {
		s.fail(w, r, 404, "not_found")
		return
	}
	if values, requested := r.URL.Query()["width"]; requested {
		if len(values) != 1 || info.Size != m.Size {
			s.fail(w, r, 422, "invalid_input")
			return
		}
		width, ok := thumbnailWidth(values[0])
		if !ok {
			s.fail(w, r, 422, "invalid_input")
			return
		}
		s.thumbnail(w, r, m, width)
		return
	}
	file, openInfo, err := s.blobs.Open(r.Context(), m.StorageKey)
	if err != nil {
		s.fail(w, r, 404, "not_found")
		return
	}
	defer file.Close()
	header := make([]byte, 512)
	n, readErr := file.Read(header)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		s.failure(w, r, readErr)
		return
	}
	actualType := http.DetectContentType(header[:n])
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		s.failure(w, r, err)
		return
	}
	contentType := "application/octet-stream"
	disposition := "attachment"
	if actualType == m.MIME && oneOf(actualType, []string{"image/jpeg", "image/png", "image/gif", "image/webp"}) {
		if dimensions, _, err := image.DecodeConfig(file); err == nil && imageDimensionsAllowed(dimensions.Width, dimensions.Height) {
			contentType, disposition = actualType, "inline"
		}
	} else if oneOf(actualType, []string{"application/pdf", "application/zip"}) || strings.HasPrefix(actualType, "text/plain") {
		contentType = actualType
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		s.failure(w, r, err)
		return
	}
	if disposition == "attachment" {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": safeName(m.Name)}))
	w.Header().Set("ETag", `"`+m.Checksum+`"`)
	http.ServeContent(w, r, m.Name, openInfo.ModTime, file)
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	select {
	case s.uploads <- struct{}{}:
		defer func() { <-s.uploads }()
	default:
		s.fail(w, r, 429, "rate_limited")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 11<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		s.fail(w, r, 413, "upload_too_large")
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (10<<20)+1))
	if err != nil || len(data) > 10<<20 {
		s.fail(w, r, 413, "upload_too_large")
		return
	}
	normalized, err := normalizeUploadedFile(data, header.Filename, header.Header.Get("Content-Type"))
	if err != nil {
		switch {
		case errors.Is(err, errUploadBusy):
			w.Header().Set("Retry-After", "2")
			s.fail(w, r, 429, "rate_limited")
		case errors.Is(err, errUploadTooLarge):
			s.fail(w, r, 413, "upload_too_large")
		default:
			s.fail(w, r, 422, "invalid_file")
		}
		return
	}
	id := store.ID()
	key := id + normalized.Extension
	if err := s.blobs.Put(r.Context(), key, normalized.Data); err != nil {
		s.failure(w, r, err)
		return
	}
	m := store.Media{ID: id, StorageKey: key, Name: strings.TrimSuffix(safeName(header.Filename), filepath.Ext(header.Filename)) + normalized.Extension, MIME: normalized.MIME, Size: int64(len(normalized.Data)), Checksum: checksum(normalized.Data), CreatedAt: time.Now().UTC(), CreatedBy: identity.MemberID}
	stored, err := s.saveUploadedMedia(r.Context(), identity.MemberID, m, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	groupID := strings.TrimSpace(r.FormValue("group_id"))
	if groupID != "" && groupID != "ungrouped" {
		if repo, ok := s.db.(store.MediaGroupRepository); ok {
			if err := repo.SetMediaGroup(r.Context(), identity.MemberID, []string{stored.ID}, groupID, r.Header.Get("Idempotency-Key")+"-group"); err == nil {
				stored.GroupID = groupID
			}
		}
	}
	jsonResponse(w, 201, map[string]any{"id": stored.ID, "name": stored.Name, "url": "/media/" + stored.ID + "/" + url.PathEscape(stored.Name), "size": stored.Size, "mime": stored.MIME, "group_id": stored.GroupID})
}

type mediaItem struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	URL       string            `json:"url"`
	MIME      string            `json:"mime"`
	Size      int64             `json:"size"`
	CreatedAt time.Time         `json:"created_at"`
	GroupID   string            `json:"group_id,omitempty"`
	GroupName string            `json:"group_name,omitempty"`
	Variants  map[string]string `json:"variants"`
}

func mediaDTO(m store.Media) mediaItem {
	url := "/media/" + m.ID + "/" + url.PathEscape(m.Name)
	item := mediaItem{ID: m.ID, Name: m.Name, URL: url, MIME: m.MIME, Size: m.Size, CreatedAt: m.CreatedAt, GroupID: m.GroupID, GroupName: m.GroupName, Variants: map[string]string{}}
	if m.MIME == "image/jpeg" || m.MIME == "image/png" || m.MIME == "image/gif" || m.MIME == "image/webp" {
		for _, width := range thumbnailWidths {
			value := strconv.Itoa(width)
			item.Variants[value] = url + "?width=" + value
		}
	}
	return item
}

func (s *Server) mediaList(w http.ResponseWriter, r *http.Request) {
	if s.identity(w, r, true, false) == nil {
		return
	}
	page := pageNumber(r)
	limit := 24
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 100 {
			s.fail(w, r, 422, "invalid_input")
			return
		}
		limit = parsed
	}
	groupID := strings.TrimSpace(r.URL.Query().Get("group_id"))
	var rows []store.Media
	var total int
	var err error
	if repo, ok := s.db.(store.AdminQueryRepository); ok {
		rows, total, err = repo.AdminMedia(r.Context(), store.AdminMediaOptions{Page: page, Limit: limit, Kind: r.URL.Query().Get("kind"), Query: r.URL.Query().Get("q"), GroupID: groupID, ExcludeEmotes: r.URL.Query().Get("exclude_emotes") == "1"})
	} else if r.URL.Query().Get("kind") != "" || r.URL.Query().Get("q") != "" || groupID != "" {
		s.fail(w, r, 503, "storage_unavailable")
		return
	} else {
		rows, total, err = s.db.ListMedia(r.Context(), page, limit)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	items := make([]mediaItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, mediaDTO(row))
	}
	response := map[string]any{"items": items, "total": total, "page": page, "limit": limit}
	if grepo, ok := s.db.(store.MediaGroupRepository); ok {
		if groups, ungrouped, gerr := grepo.ListMediaGroups(r.Context()); gerr == nil {
			response["groups"] = groups
			response["ungrouped"] = ungrouped
			response["groups_supported"] = true
		}
	}
	jsonResponse(w, 200, response)
}

func (s *Server) mediaGroups(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, r.Method != http.MethodGet)
	if i == nil {
		return
	}
	repo, ok := s.db.(store.MediaGroupRepository)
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
		group, err := repo.CreateMediaGroup(r.Context(), i.MemberID, input.Name, r.Header.Get("Idempotency-Key"))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 201, map[string]any{"group": group})
		return
	}
	if !ok {
		jsonResponse(w, 200, map[string]any{"items": []store.MediaGroup{}, "ungrouped": 0, "supported": false})
		return
	}
	groups, ungrouped, err := repo.ListMediaGroups(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": groups, "ungrouped": ungrouped, "supported": true})
}

func (s *Server) mediaGroupByID(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	repo, ok := s.db.(store.MediaGroupRepository)
	if !ok {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	id := r.PathValue("id")
	if r.Method == http.MethodDelete {
		if err := repo.DeleteMediaGroup(r.Context(), i.MemberID, id, r.Header.Get("Idempotency-Key")); err != nil {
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
	group, err := repo.RenameMediaGroup(r.Context(), i.MemberID, id, input.Name, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"group": group})
}

func (s *Server) assignMediaGroup(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	repo, ok := s.db.(store.MediaGroupRepository)
	if !ok {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	var input struct {
		MediaIDs []string `json:"media_ids"`
		GroupID  string   `json:"group_id"`
	}
	if err := decode(r, &input); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := repo.SetMediaGroup(r.Context(), i.MemberID, input.MediaIDs, input.GroupID, r.Header.Get("Idempotency-Key")); err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteMedia(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	if !permitted(i, "media.manage") {
		s.fail(w, r, 403, "forbidden")
		return
	}
	repo, ok := s.db.(store.MediaDeletionRepository)
	if !ok {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	id := r.PathValue("id")
	m, err := repo.DeleteMedia(r.Context(), i.MemberID, id, r.Header.Get("Idempotency-Key"))
	if err != nil {
		var inUse *store.MediaInUseError
		if errors.As(err, &inUse) {
			parts := []string{}
			u := inUse.Usage
			if u.Entries > 0 {
				parts = append(parts, fmt.Sprintf("%d 篇文章／頁面", u.Entries))
			}
			if u.Emotes > 0 {
				parts = append(parts, fmt.Sprintf("%d 個貼圖（請在貼圖管理刪除）", u.Emotes))
			}
			if u.DefaultCover {
				parts = append(parts, "預設封面")
			}
			if u.Settings > 0 {
				parts = append(parts, fmt.Sprintf("%d 處網站設定", u.Settings))
			}
			if u.Modules > 0 {
				parts = append(parts, fmt.Sprintf("%d 筆模組資料", u.Modules))
			}
			reqID := make([]byte, 8)
			_, _ = rand.Read(reqID)
			jsonResponse(w, http.StatusConflict, map[string]any{
				"error": map[string]any{
					"code":       "hoshiki.media_in_use",
					"message":    "這個檔案仍在使用中，無法刪除：" + strings.Join(parts, "、"),
					"usage":      u,
					"request_id": hex.EncodeToString(reqID),
					"retryable":  false,
				},
			})
			return
		}
		s.failure(w, r, err)
		return
	}
	if err = s.blobs.Delete(r.Context(), m.StorageKey); err != nil {
		slog.Error("media blob delete failed", "id", m.ID, "error", err)
	}
	thumbDir := filepath.Join(s.cfg.MediaDir, ".thumbnails")
	for _, width := range thumbnailWidths {
		target := filepath.Join(thumbDir, thumbnailKey(m, width)+".image")
		if rmErr := os.Remove(target); rmErr != nil && !os.IsNotExist(rmErr) {
			slog.Error("media thumbnail delete failed", "id", m.ID, "width", width, "error", rmErr)
		}
	}
	jsonResponse(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) saveUploadedMedia(ctx context.Context, actor string, m store.Media, key string) (store.Media, error) {
	stored, err := s.db.SaveMedia(ctx, actor, m, key)
	if err != nil {
		// A canceled commit can have an uncertain result. Remove the file only
		// after a fresh database read confirms that no committed row owns it.
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if _, lookupErr := s.db.Media(checkCtx, m.ID); errors.Is(lookupErr, store.ErrNotFound) {
			_ = s.blobs.Delete(checkCtx, m.StorageKey)
		}
		return store.Media{}, err
	}
	if stored.ID != m.ID {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_ = s.blobs.Delete(cleanCtx, m.StorageKey)
		cancel()
		if err = s.verifyMedia(ctx, stored); err != nil {
			return store.Media{}, err
		}
	}
	return stored, nil
}

// Count all GIF image blocks before the full decoder allocates frame canvases.
func boundedGIF(data []byte, width, height int) bool {
	if len(data) < 13 {
		return false
	}
	offset := 13
	if data[10]&128 != 0 {
		offset += 3 * (1 << ((data[10] & 7) + 1))
	}
	frames := 0
	skipBlocks := func() bool {
		for offset < len(data) {
			size := int(data[offset])
			offset++
			if size == 0 {
				return true
			}
			offset += size
		}
		return false
	}
	for offset < len(data) {
		tag := data[offset]
		offset++
		switch tag {
		case 0x3b:
			return frames > 0
		case 0x21:
			if offset >= len(data) {
				return false
			}
			offset++
			if !skipBlocks() {
				return false
			}
		case 0x2c:
			if offset+9 > len(data) {
				return false
			}
			w := int(binary.LittleEndian.Uint16(data[offset+4:]))
			h := int(binary.LittleEndian.Uint16(data[offset+6:]))
			packed := data[offset+8]
			offset += 9
			frames++
			if w < 1 || h < 1 || frames > 100 || int64(width)*int64(height)*int64(frames) > 40_000_000 {
				return false
			}
			if packed&128 != 0 {
				offset += 3 * (1 << ((packed & 7) + 1))
			}
			if offset >= len(data) {
				return false
			}
			offset++
			if !skipBlocks() {
				return false
			}
		default:
			return false
		}
	}
	return false
}
