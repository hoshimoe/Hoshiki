package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/database"
	"github.com/hoshimoe/hoshiki/internal/render"
)

var mediaReference = regexp.MustCompile(`/media/([a-f0-9]{32})(?:[/"\s)?]|$)`)

var mediaIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var pageTemplateID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)
var langTagPattern = regexp.MustCompile(`^[a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$`)

// NormalizeLanguageTag canonicalizes common BCP-47 language codes used across
// Hoshiki multilingual entries and browser preferences.
func NormalizeLanguageTag(tag string) string {
	raw := strings.TrimSpace(strings.ReplaceAll(tag, "_", "-"))
	if raw == "" || len(raw) > 16 {
		return ""
	}
	lower := strings.ToLower(raw)
	switch {
	case lower == "zh" || lower == "zh-cn" || lower == "zh-sg" || lower == "zh-my" || lower == "zh-hans" || strings.HasPrefix(lower, "zh-hans-"):
		return "zh"
	case lower == "zh-tw" || lower == "zh-hk" || lower == "zh-mo" || lower == "zh-hant" || strings.HasPrefix(lower, "zh-hant-"):
		return "zh-Hant"
	}
	parts := strings.Split(lower, "-")
	switch parts[0] {
	case "en", "ja", "ko", "fr", "de", "es", "pt", "ru", "vi", "th", "id":
		if len(parts) == 1 {
			return parts[0]
		}
		return parts[0]
	}
	if !langTagPattern.MatchString(raw) {
		return ""
	}
	return lower
}

func LanguageLabel(tag string) string {
	switch NormalizeLanguageTag(tag) {
	case "zh-Hant":
		return "繁體中文"
	case "zh":
		return "简体中文"
	case "en":
		return "English"
	case "ja":
		return "日本語"
	case "ko":
		return "한국어"
	case "fr":
		return "Français"
	case "de":
		return "Deutsch"
	case "es":
		return "Español"
	default:
		if tag == "" {
			return "原文"
		}
		return tag
	}
}

func ValidPageTemplate(id string) bool {
	return id != "default" && pageTemplateID.MatchString(id)
}

func includeCoverReference(in *EntryInput) error {
	if in.CoverMediaID != "" {
		if !mediaIDPattern.MatchString(in.CoverMediaID) {
			return ErrInvalid
		}
		if !contains(in.MediaIDs, in.CoverMediaID) {
			in.MediaIDs = append([]string(nil), in.MediaIDs...)
			in.MediaIDs = append(in.MediaIDs, in.CoverMediaID)
		}
	}
	if len(in.MediaIDs) > 200 {
		return ErrInvalid
	}
	return nil
}

func validateInput(in *EntryInput) error {
	if in.Kind == "" {
		in.Kind = "post"
	}
	if in.Format == "" {
		in.Format = "markdown"
	}
	if in.Visibility == "" {
		in.Visibility = "public"
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Slug = strings.TrimSpace(in.Slug)
	if in.Title == "" || len(in.Title) > 1000 || len(in.Body) > 2<<20 || len(in.Excerpt) > 16000 {
		return ErrInvalid
	}
	if in.Kind != "post" && in.Kind != "page" {
		return ErrInvalid
	}
	if in.PageTemplate != "" && (in.Kind != "page" || !ValidPageTemplate(in.PageTemplate)) {
		return ErrInvalid
	}
	if in.Format != "markdown" && in.Format != "html" {
		return ErrInvalid
	}
	if in.Visibility != "public" && in.Visibility != "private" {
		return ErrInvalid
	}
	if len(in.Slug) == 0 || len(in.Slug) > 240 {
		return ErrInvalid
	}
	for _, r := range in.Slug {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' {
			return ErrInvalid
		}
	}
	switch in.Slug {
	case "account", "auth", "admin", "api", "media", "assets", "avatars", "write", "search", "healthz", "readyz", "posts", "feed", "sitemap.xml", "robots.txt", "archive", "category", "tag", "people":
		return ErrInvalid
	}
	if in.Pinned < 0 || in.Pinned > 100000 || in.Priority < -100000 || in.Priority > 100000 {
		return ErrInvalid
	}
	if len(in.Taxonomies) > 100 || len(in.MediaIDs) > 200 {
		return ErrInvalid
	}
	for i := range in.Taxonomies {
		t := &in.Taxonomies[i]
		if t.Kind == "" {
			t.Kind = "tag"
		}
		if t.Kind != "tag" && t.Kind != "category" {
			return ErrInvalid
		}
		t.Name = strings.TrimSpace(t.Name)
		if t.Name == "" || utf8.RuneCountInString(t.Name) > 80 || strings.ContainsFunc(t.Name, unicode.IsControl) {
			return ErrInvalid
		}
		t.Slug = strings.TrimSpace(t.Slug)
		if t.Slug == "" {
			t.Slug = t.Name
		}
		if strings.ContainsFunc(t.Slug, unicode.IsControl) || utf8.RuneCountInString(t.Slug) > 120 {
			return ErrInvalid
		}
		if t.ID == "" {
			t.ID = LegacyID("taxonomy", t.Kind, t.Slug)
		}
	}
	if in.Language != "" {
		norm := NormalizeLanguageTag(in.Language)
		if norm == "" {
			return ErrInvalid
		}
		in.Language = norm
	}
	if len(in.Translations) > 20 {
		return ErrInvalid
	}
	if len(in.Translations) > 0 {
		cleaned := make([]EntryTranslation, 0, len(in.Translations))
		seenLang := map[string]bool{}
		for _, tr := range in.Translations {
			lang := NormalizeLanguageTag(tr.Lang)
			if lang == "" || (in.Language != "" && lang == in.Language) || seenLang[lang] {
				return ErrInvalid
			}
			seenLang[lang] = true
			tr.Lang = lang
			tr.Title = strings.TrimSpace(tr.Title)
			if tr.Format == "" {
				tr.Format = "markdown"
			}
			if tr.Title == "" || len(tr.Title) > 1000 || len(tr.Body) > 2<<20 || len(tr.Excerpt) > 16000 || (tr.Format != "markdown" && tr.Format != "html") {
				return ErrInvalid
			}
			cleaned = append(cleaned, tr)
		}
		in.Translations = cleaned
	}
	if in.MediaIDs == nil {
		in.MediaIDs = []string{}
	}
	for _, id := range textMedia(in.Body, in.Translations) {
		if !contains(in.MediaIDs, id) {
			in.MediaIDs = append(in.MediaIDs, id)
		}
	}
	return includeCoverReference(in)
}

// textMedia lists the files that the text or its translations mention. That
// includes code samples and other sites' addresses: referring to one file too
// many does no harm, see shownMedia for the files that readers need.
func textMedia(body string, translations []EntryTranslation) []string {
	ids := []string{}
	add := func(text string) {
		for _, m := range mediaReference.FindAllStringSubmatch(text, -1) {
			if !contains(ids, m[1]) {
				ids = append(ids, m[1])
			}
		}
	}
	add(body)
	for _, translation := range translations {
		add(translation.Body)
	}
	return ids
}

// shownMedia lists the files that readers of the text or its translations see.
// The store knows neither the site's own address nor its plugins, so files that
// the text names by their full address or through a plugin are left to the caller.
func shownMedia(entry Entry) []string {
	var r render.Renderer
	ids := r.Media(entry.Body, entry.Format, "")
	for _, translation := range entry.Translations {
		ids = append(ids, r.Media(translation.Body, translation.Format, "")...)
	}
	return ids
}
func contains(values []string, value string) bool {
	for _, s := range values {
		if s == value {
			return true
		}
	}
	return false
}
func IsReservedSlug(slug string) bool {
	switch slug {
	case "account", "auth", "admin", "api", "media", "assets", "avatars", "write", "search", "healthz", "readyz", "posts", "feed", "sitemap.xml", "robots.txt", "archive", "archives", "category", "tag", "people":
		return true
	}
	return false
}

func SlugifyTitle(title string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(strings.ToLower(title)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 120 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || IsReservedSlug(out) {
		return ""
	}
	return out
}

func GenerateAutoSlug(mode, title string, when time.Time, seq int64, randomToken string) string {
	if when.IsZero() {
		when = time.Now().UTC()
	}
	token := strings.ToLower(strings.TrimSpace(randomToken))
	if len(token) < 8 {
		token = ID()
	}
	switch NormalizePostSlugMode(mode) {
	case "cid":
		if seq < 1 {
			seq = 1
		}
		return strconv.FormatInt(seq, 10)
	case "short_id":
		return token[:8]
	case "date":
		base := when.UTC().Format("2006-01-02")
		if seq > 1 {
			return fmt.Sprintf("%s-%d", base, seq)
		}
		return base
	case "title":
		if slug := SlugifyTitle(title); slug != "" {
			if seq > 1 {
				return fmt.Sprintf("%s-%d", slug, seq)
			}
			return slug
		}
		return fmt.Sprintf("%s-%s", when.UTC().Format("20060102"), token[:6])
	default: // date_id
		return fmt.Sprintf("%s-%s", when.UTC().Format("20060102"), token[:6])
	}
}

func EntryPathWithPrefix(e Entry, prefix string) string {
	if e.Kind == "page" {
		return "/" + e.Slug
	}
	if e.LegacyID != "" {
		return "/archives/" + e.LegacyID + "/"
	}
	return "/" + NormalizePostURLPrefix(prefix) + "/" + e.Slug
}

func Path(e Entry) string {
	if e.Kind == "page" {
		return "/" + e.Slug
	}
	return "/posts/" + e.Slug
}
func revisionInsert(ctx context.Context, tx *database.Tx, id, entryID, actor string, in EntryInput) error {
	if err := includeCoverReference(&in); err != nil {
		return err
	}
	if in.CoverMediaID != "" {
		var contentType string
		if err := tx.QueryRowContext(ctx, "SELECT mime FROM media WHERE id=?", in.CoverMediaID).Scan(&contentType); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrInvalid
			}
			return err
		}
		if !contains([]string{"image/jpeg", "image/png", "image/gif", "image/webp"}, contentType) {
			return ErrInvalid
		}
	}
	if err := dropMissingMedia(ctx, tx, &in); err != nil {
		return err
	}
	if in.PublishedAt.IsZero() {
		in.PublishedAt = time.Now().UTC()
	}
	in.Taxonomies = append([]Taxonomy(nil), in.Taxonomies...)
	for index, taxonomy := range in.Taxonomies {
		if taxonomy.ID != LegacyID("taxonomy", taxonomy.Kind, taxonomy.Slug) {
			continue
		}
		var existingID string
		err := tx.QueryRowContext(ctx, "SELECT id FROM taxonomies WHERE kind=? AND slug=?", taxonomy.Kind, taxonomy.Slug).Scan(&existingID)
		if err == nil {
			in.Taxonomies[index].ID = existingID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO entry_revisions(id,entry_id,input,author_id,created_at) VALUES(?,?,?,?,?)", id, entryID, string(b), actor, now()); err != nil {
		return err
	}
	if err = writeRevisionQuery(ctx, tx, id, in); err != nil {
		return err
	}
	for _, media := range in.MediaIDs {
		if _, err = tx.ExecContext(ctx, "INSERT INTO media_refs VALUES(?,?) ON CONFLICT(revision_id,media_id) DO NOTHING", id, media); err != nil {
			return constraint(err)
		}
	}
	for _, taxonomy := range in.Taxonomies {
		if _, err = tx.ExecContext(ctx, `INSERT INTO taxonomies VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, taxonomy.ID, taxonomy.Kind, taxonomy.Name, taxonomy.Slug, taxonomy.ParentID); err != nil {
			return constraint(err)
		}
	}
	return nil
}

func (s *Store) AllTaxonomies(ctx context.Context) ([]Taxonomy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.kind,t.name,t.slug,t.parent_id,
		(SELECT COUNT(DISTINCT e.id) FROM entries e JOIN revision_taxonomies rt ON (rt.revision_id=e.working_revision_id OR rt.revision_id=e.published_revision_id) WHERE rt.id=t.id AND e.status<>'trash')
		FROM taxonomies t ORDER BY t.kind,t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Taxonomy{}
	for rows.Next() {
		var t Taxonomy
		if err = rows.Scan(&t.ID, &t.Kind, &t.Name, &t.Slug, &t.ParentID, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func nextNumericSlug(ctx context.Context, q querier) (int64, error) {
	var count int64
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM entries WHERE kind='post'").Scan(&count); err != nil {
		return 1, err
	}
	if count < 0 {
		count = 0
	}
	return count + 1, nil
}

func resolveAutoSlug(ctx context.Context, tx *database.Tx, in EntryInput, excludeID string) (string, error) {
	policy, err := readingPolicy(ctx, tx, 7)
	if err != nil {
		policy = DefaultReadingPolicy(7)
	}
	mode := NormalizePostSlugMode(policy.PostSlugMode)
	when := in.PublishedAt
	if when.IsZero() {
		when = time.Now().UTC()
	}
	var baseSeq int64 = 1
	if mode == "cid" {
		if n, err := nextNumericSlug(ctx, tx); err == nil {
			baseSeq = n
		}
	}
	for attempt := int64(0); attempt < 32; attempt++ {
		seq := baseSeq + attempt
		candidate := GenerateAutoSlug(mode, in.Title, when, seq, ID())
		if candidate == "" || IsReservedSlug(candidate) {
			continue
		}
		inCheck := in
		inCheck.Slug = candidate
		if err := checkRoute(ctx, tx, inputPath(inCheck), excludeID); err == nil {
			var clash int
			rowErr := tx.QueryRowContext(ctx, "SELECT 1 FROM entries WHERE kind=? AND slug=? AND id<>? LIMIT 1", in.Kind, candidate, excludeID).Scan(&clash)
			if errors.Is(rowErr, sql.ErrNoRows) {
				return candidate, nil
			}
		}
	}
	return fmt.Sprintf("%s-%s", when.UTC().Format("20060102"), ID()[:8]), nil
}

func (s *Store) CreateEntry(ctx context.Context, actor string, in EntryInput, key string) (Entry, error) {
	if actor == "" {
		return Entry{}, ErrForbidden
	}
	replayInput := in
	if in.Kind == "" {
		in.Kind = "post"
	}
	autoSlug := strings.TrimSpace(in.Slug) == "" && in.Kind == "post"
	if !autoSlug {
		if err := validateInput(&in); err != nil {
			return Entry{}, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer tx.Rollback()
	var result Entry
	if ok, err := replay(ctx, tx, actor, "entry.create", key, replayInput, &result); err != nil || ok {
		return result, err
	}
	if autoSlug {
		generated, genErr := resolveAutoSlug(ctx, tx, in, "")
		if genErr != nil {
			return Entry{}, genErr
		}
		in.Slug = generated
		if err := validateInput(&in); err != nil {
			return Entry{}, err
		}
	}
	id, rid := ID(), ID()
	if err = checkRoute(ctx, tx, inputPath(in), id); err != nil {
		return Entry{}, err
	}
	t := now()
	_, err = tx.ExecContext(ctx, `INSERT INTO entries(id,kind,slug,author_id,author_name,status,revision,created_at,updated_at) VALUES(?,?,?,?,?,'draft',1,?,?)`, id, in.Kind, in.Slug, actor, in.AuthorName, t, t)
	if err != nil {
		return Entry{}, constraint(err)
	}
	if err = revisionInsert(ctx, tx, rid, id, actor, in); err != nil {
		return Entry{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE entries SET working_revision_id=? WHERE id=?", rid, id); err != nil {
		return Entry{}, err
	}
	result, err = entryQuery(ctx, tx, id, false)
	if err != nil {
		return result, err
	}
	if err = remember(ctx, tx, actor, "entry.create", key, replayInput, result); err != nil {
		return result, err
	}
	if err = audit(ctx, tx, actor, "entry.create", id, ""); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

// EntryDeletionRepository optionally supports permanently deleting entries
// that are already in the trash.
type EntryDeletionRepository interface {
	DeleteTrashedEntry(ctx context.Context, actor, id, key string) error
}

// AutosaveEntryRepository optionally coalesces rapid automatic saves into the
// current unpublished working revision without spamming revision history.
type AutosaveEntryRepository interface {
	AutosaveEntry(ctx context.Context, actor, id string, expected int64, in EntryInput, key string) (Entry, error)
}

// ScheduledEntryRepository optionally supports scheduling entries for
// automatic publication at their configured PublishedAt timestamp.
type ScheduledEntryRepository interface {
	ScheduleEntry(ctx context.Context, actor, id string, expected int64, key string) (Entry, error)
	PublishDueScheduledEntries(ctx context.Context, now time.Time, limit int) ([]Entry, error)
}

var _ EntryDeletionRepository = (*Store)(nil)
var _ AutosaveEntryRepository = (*Store)(nil)
var _ ScheduledEntryRepository = (*Store)(nil)

func (s *Store) DeleteTrashedEntry(ctx context.Context, actor, id, key string) error {
	if actor == "" {
		return ErrForbidden
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrInvalid
	}
	payload := struct{ ID string }{id}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if ok, err := replay(ctx, tx, actor, "entry.delete", key, payload, &done); err != nil || ok {
		return err
	}
	current, err := entryQuery(ctx, tx, id, false)
	if err != nil {
		return err
	}
	if current.Status != "trash" {
		return ErrConflict
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM notification_outbox WHERE comment_id IN (SELECT id FROM comments WHERE entry_id=?)", id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE comments SET parent_id=NULL WHERE entry_id=?", id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM legacy_comment_avatars WHERE comment_id IN (SELECT id FROM comments WHERE entry_id=?)", id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM comments WHERE entry_id=?", id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM aliases WHERE entry_id=?", id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM entries WHERE id=?", id); err != nil {
		return err
	}
	if err = remember(ctx, tx, actor, "entry.delete", key, payload, true); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "entry.delete", id, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SaveEntry(ctx context.Context, actor, id string, expected int64, in EntryInput, key string) (Entry, error) {
	return s.saveEntryInternal(ctx, actor, id, expected, in, key, false)
}

func (s *Store) AutosaveEntry(ctx context.Context, actor, id string, expected int64, in EntryInput, key string) (Entry, error) {
	return s.saveEntryInternal(ctx, actor, id, expected, in, key, true)
}

func (s *Store) saveEntryInternal(ctx context.Context, actor, id string, expected int64, in EntryInput, key string, coalesce bool) (Entry, error) {
	if actor == "" {
		return Entry{}, ErrForbidden
	}
	replayInput := in
	if in.Kind == "" {
		in.Kind = "post"
	}
	autoSlug := strings.TrimSpace(in.Slug) == "" && in.Kind == "post"
	if !autoSlug {
		if err := validateInput(&in); err != nil {
			return Entry{}, err
		}
	}
	action := "save"
	if coalesce {
		action = "autosave"
	}
	return s.changeEntry(ctx, actor, id, expected, action, key, replayInput, func(tx *database.Tx, current Entry) error {
		effective := in
		if autoSlug {
			if current.Slug != "" {
				effective.Slug = current.Slug
			} else {
				generated, genErr := resolveAutoSlug(ctx, tx, effective, id)
				if genErr != nil {
					return genErr
				}
				effective.Slug = generated
			}
			if err := validateInput(&effective); err != nil {
				return err
			}
		}
		if err := checkRoute(ctx, tx, inputPath(effective), id); err != nil {
			return err
		}
		if effective.PublishedAt.IsZero() {
			effective.PublishedAt = current.PublishedAt
		}
		rid := ID()
		reused := false
		if coalesce && current.WorkingRevisionID != "" && current.WorkingRevisionID != current.PublishedRevisionID {
			var revAuthor, revCreated string
			if qErr := tx.QueryRowContext(ctx, "SELECT author_id,created_at FROM entry_revisions WHERE id=? AND entry_id=?", current.WorkingRevisionID, id).Scan(&revAuthor, &revCreated); qErr == nil {
				if revAuthor == actor && time.Since(parseTime(revCreated)) < 5*time.Minute {
					if err := includeCoverReference(&effective); err != nil {
						return err
					}
					if effective.CoverMediaID != "" {
						var contentType string
						if err := tx.QueryRowContext(ctx, "SELECT mime FROM media WHERE id=?", effective.CoverMediaID).Scan(&contentType); err != nil {
							if errors.Is(err, sql.ErrNoRows) {
								return ErrInvalid
							}
							return err
						}
						if !contains([]string{"image/jpeg", "image/png", "image/gif", "image/webp"}, contentType) {
							return ErrInvalid
						}
					}
					if err := dropMissingMedia(ctx, tx, &effective); err != nil {
						return err
					}
					effective.Taxonomies = append([]Taxonomy(nil), effective.Taxonomies...)
					for index, taxonomy := range effective.Taxonomies {
						if taxonomy.ID != LegacyID("taxonomy", taxonomy.Kind, taxonomy.Slug) {
							continue
						}
						var existingID string
						err := tx.QueryRowContext(ctx, "SELECT id FROM taxonomies WHERE kind=? AND slug=?", taxonomy.Kind, taxonomy.Slug).Scan(&existingID)
						if err == nil {
							effective.Taxonomies[index].ID = existingID
						} else if !errors.Is(err, sql.ErrNoRows) {
							return err
						}
					}
					b, mErr := json.Marshal(effective)
					if mErr != nil {
						return mErr
					}
					if _, uErr := tx.ExecContext(ctx, "UPDATE entry_revisions SET input=? WHERE id=? AND entry_id=?", string(b), current.WorkingRevisionID, id); uErr != nil {
						return uErr
					}
					if _, err := tx.ExecContext(ctx, "DELETE FROM revision_taxonomies WHERE revision_id=?", current.WorkingRevisionID); err != nil {
						return err
					}
					if err := writeRevisionQuery(ctx, tx, current.WorkingRevisionID, effective); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, "DELETE FROM media_refs WHERE revision_id=?", current.WorkingRevisionID); err != nil {
						return err
					}
					for _, media := range effective.MediaIDs {
						if _, err := tx.ExecContext(ctx, "INSERT INTO media_refs VALUES(?,?) ON CONFLICT(revision_id,media_id) DO NOTHING", current.WorkingRevisionID, media); err != nil {
							return constraint(err)
						}
					}
					for _, taxonomy := range effective.Taxonomies {
						if _, err := tx.ExecContext(ctx, `INSERT INTO taxonomies VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, taxonomy.ID, taxonomy.Kind, taxonomy.Name, taxonomy.Slug, taxonomy.ParentID); err != nil {
							return constraint(err)
						}
					}
					rid = current.WorkingRevisionID
					reused = true
				}
			}
		}
		if !reused {
			if err := revisionInsert(ctx, tx, rid, id, actor, effective); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "UPDATE entries SET kind=?,slug=?,author_name=?,working_revision_id=?,revision=revision+1,updated_at=? WHERE id=?", effective.Kind, effective.Slug, effective.AuthorName, rid, now(), id)
		return constraint(err)
	})
}
func (s *Store) changeEntry(ctx context.Context, actor, id string, expected int64, action, key string, input any, change func(*database.Tx, Entry) error) (Entry, error) {
	if actor == "" {
		return Entry{}, ErrForbidden
	}
	payload := struct {
		ID       string
		Revision int64
		Input    any
	}{id, expected, input}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer tx.Rollback()
	var result Entry
	if ok, err := replay(ctx, tx, actor, "entry."+action, key, payload, &result); err != nil || ok {
		return result, err
	}
	current, err := entryQuery(ctx, tx, id, false)
	if err != nil {
		return result, err
	}
	if current.Revision != expected {
		return result, ErrConflict
	}
	if err = change(tx, current); err != nil {
		return result, err
	}
	result, err = entryQuery(ctx, tx, id, false)
	if err != nil {
		return result, err
	}
	if err = remember(ctx, tx, actor, "entry."+action, key, payload, result); err != nil {
		return result, err
	}
	if err = audit(ctx, tx, actor, "entry."+action, id, ""); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
func (s *Store) PublishEntry(ctx context.Context, actor, id string, expected int64, key string) (Entry, error) {
	return s.changeEntry(ctx, actor, id, expected, "publish", key, nil, func(tx *database.Tx, current Entry) error {
		if err := requireTextMedia(ctx, tx, current); err != nil {
			return err
		}
		if current.PublishedRevisionID != "" {
			old, err := entryQuery(ctx, tx, id, true)
			if err == nil && Path(old) != Path(current) {
				if err = insertAlias(ctx, tx, Path(old), id); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, "UPDATE entries SET published_revision_id=working_revision_id,status='published',revision=revision+1,updated_at=? WHERE id=?", now(), id)
		return err
	})
}

func (s *Store) ScheduleEntry(ctx context.Context, actor, id string, expected int64, key string) (Entry, error) {
	return s.changeEntry(ctx, actor, id, expected, "schedule", key, nil, func(tx *database.Tx, current Entry) error {
		if current.Status == "published" || current.Status == "trash" {
			return ErrConflict
		}
		if current.PublishedAt.IsZero() || !current.PublishedAt.After(nowTime()) {
			return ErrInvalid
		}
		if err := requireTextMedia(ctx, tx, current); err != nil {
			return err
		}
		if err := checkRoute(ctx, tx, Path(current), id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE entries SET published_revision_id=NULL,status='scheduled',revision=revision+1,updated_at=? WHERE id=?", now(), id)
		return err
	})
}

func (s *Store) PublishDueScheduledEntries(ctx context.Context, cutoff time.Time, limit int) ([]Entry, error) {
	if cutoff.IsZero() {
		cutoff = nowTime()
	}
	cutoff = cutoff.UTC()
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	batchSize := limit
	if batchSize < 50 {
		batchSize = 50
	}
	if batchSize > 100 {
		batchSize = 100
	}
	const maxScanned = 1000
	type dueItem struct {
		id       string
		revision int64
		pubUnix  int64
		pubNano  int64
	}
	published := make([]Entry, 0, limit)
	hasCursor := false
	var cursorUnix, cursorNano int64
	var cursorID string
	scanned := 0

	for len(published) < limit && scanned < maxScanned {
		var (
			rows *sql.Rows
			err  error
		)
		if !hasCursor {
			rows, err = s.db.QueryContext(ctx, `SELECT e.id, e.revision, r.query_published_unix, r.query_published_nano
				FROM entries e
				JOIN entry_revisions r ON r.id = e.working_revision_id
				WHERE e.status = 'scheduled'
				  AND (r.query_published_unix < ? OR (r.query_published_unix = ? AND r.query_published_nano <= ?))
				ORDER BY r.query_published_unix ASC, r.query_published_nano ASC, e.id ASC
				LIMIT ?`, cutoff.Unix(), cutoff.Unix(), cutoff.Nanosecond(), batchSize)
		} else {
			rows, err = s.db.QueryContext(ctx, `SELECT e.id, e.revision, r.query_published_unix, r.query_published_nano
				FROM entries e
				JOIN entry_revisions r ON r.id = e.working_revision_id
				WHERE e.status = 'scheduled'
				  AND (r.query_published_unix < ? OR (r.query_published_unix = ? AND r.query_published_nano <= ?))
				  AND (r.query_published_unix > ? OR (r.query_published_unix = ? AND (r.query_published_nano > ? OR (r.query_published_nano = ? AND e.id > ?))))
				ORDER BY r.query_published_unix ASC, r.query_published_nano ASC, e.id ASC
				LIMIT ?`, cutoff.Unix(), cutoff.Unix(), cutoff.Nanosecond(), cursorUnix, cursorUnix, cursorNano, cursorNano, cursorID, batchSize)
		}
		if err != nil {
			return published, err
		}
		due := make([]dueItem, 0, batchSize)
		for rows.Next() {
			var item dueItem
			if scanErr := rows.Scan(&item.id, &item.revision, &item.pubUnix, &item.pubNano); scanErr != nil {
				rows.Close()
				return published, scanErr
			}
			due = append(due, item)
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return published, err
		}
		rows.Close()
		if len(due) == 0 {
			break
		}
		scanned += len(due)
		last := due[len(due)-1]
		hasCursor, cursorUnix, cursorNano, cursorID = true, last.pubUnix, last.pubNano, last.id

		for _, item := range due {
			if len(published) >= limit {
				break
			}
			tx, txErr := s.db.BeginTx(ctx, nil)
			if txErr != nil {
				return published, txErr
			}
			current, qErr := entryQuery(ctx, tx, item.id, false)
			if qErr != nil {
				_ = tx.Rollback()
				if errors.Is(qErr, ErrNotFound) {
					continue
				}
				return published, qErr
			}
			if current.Status != "scheduled" || current.Revision != item.revision || current.PublishedAt.After(cutoff) {
				_ = tx.Rollback()
				continue
			}
			if mediaErr := requireTextMedia(ctx, tx, current); mediaErr != nil {
				_ = tx.Rollback()
				var missing *MediaMissingError
				if errors.As(mediaErr, &missing) || errors.Is(mediaErr, ErrInvalid) {
					continue
				}
				return published, mediaErr
			}
			if routeErr := checkRoute(ctx, tx, Path(current), item.id); routeErr != nil {
				_ = tx.Rollback()
				if errors.Is(routeErr, ErrConflict) {
					continue
				}
				return published, routeErr
			}
			res, updErr := tx.ExecContext(ctx, "UPDATE entries SET published_revision_id=working_revision_id,status='published',revision=revision+1,updated_at=? WHERE id=? AND status='scheduled' AND revision=?", now(), item.id, item.revision)
			if updErr != nil {
				_ = tx.Rollback()
				return published, updErr
			}
			if affected, _ := res.RowsAffected(); affected == 0 {
				_ = tx.Rollback()
				continue
			}
			if auditErr := audit(ctx, tx, "scheduler", "entry.publish.scheduled", item.id, ""); auditErr != nil {
				_ = tx.Rollback()
				return published, auditErr
			}
			entry, readErr := entryQuery(ctx, tx, item.id, false)
			if readErr != nil {
				_ = tx.Rollback()
				return published, readErr
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return published, commitErr
			}
			published = append(published, entry)
		}
		if len(due) < batchSize {
			break
		}
	}
	return published, nil
}
func (s *Store) SetEntryState(ctx context.Context, actor, id string, expected int64, state, key string) (Entry, error) {
	if state != "draft" && state != "trash" && state != "restore" {
		return Entry{}, ErrInvalid
	}
	return s.changeEntry(ctx, actor, id, expected, "state", key, state, func(tx *database.Tx, current Entry) error {
		status := state
		pub := current.PublishedRevisionID
		if state == "restore" {
			status = "draft"
			if pub != "" {
				status = "published"
			}
		}
		if state == "draft" {
			pub = ""
		}
		_, err := tx.ExecContext(ctx, "UPDATE entries SET status=?,published_revision_id=?,revision=revision+1,updated_at=? WHERE id=?", status, nullString(pub), now(), id)
		return err
	})
}
func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func (s *Store) RestoreRevision(ctx context.Context, actor, id, revisionID string, expected int64, key string) (Entry, error) {
	return s.changeEntry(ctx, actor, id, expected, "revision.restore", key, revisionID, func(tx *database.Tx, current Entry) error {
		var payload string
		if err := tx.QueryRowContext(ctx, "SELECT input FROM entry_revisions WHERE entry_id=? AND id=?", id, revisionID).Scan(&payload); err != nil {
			return notFound(err)
		}
		var in EntryInput
		if err := json.Unmarshal([]byte(payload), &in); err != nil {
			return err
		}
		if err := checkRoute(ctx, tx, inputPath(in), id); err != nil {
			return err
		}
		if err := dropMissingCover(ctx, tx, &in); err != nil {
			return err
		}
		rid := ID()
		if err := revisionInsert(ctx, tx, rid, id, actor, in); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE entries SET working_revision_id=?,slug=?,kind=?,author_name=?,revision=revision+1,updated_at=? WHERE id=?", rid, in.Slug, in.Kind, in.AuthorName, now(), id)
		return constraint(err)
	})
}

// Only the versions in use keep a file from being deleted, so an older version,
// or text restored from one, may name files that are gone. That text is still
// worth keeping: dropMissingMedia forgets those files instead of refusing the
// version, which would also reject every later save of a body that shows one.
func dropMissingMedia(ctx context.Context, tx *database.Tx, in *EntryInput) error {
	kept := make([]string, 0, len(in.MediaIDs))
	for _, id := range in.MediaIDs {
		found, err := mediaExists(ctx, tx, id)
		if err != nil {
			return err
		}
		if found {
			kept = append(kept, id)
		}
	}
	in.MediaIDs = kept
	return nil
}

// requireTextMedia keeps text that shows a deleted file from readers. Drafts may
// hold such text, see dropMissingMedia.
//
// A file may also have come back since the version was saved without it, for
// example by importing the old site again. Readers get it only once the version
// refers to it, which also keeps it from being deleted.
func requireTextMedia(ctx context.Context, tx *database.Tx, entry Entry) error {
	var missing, returned []string
	for _, id := range shownMedia(entry) {
		found, err := mediaExists(ctx, tx, id)
		if err != nil {
			return err
		}
		if !found && !contains(missing, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return &MediaMissingError{IDs: missing}
	}
	for _, id := range textMedia(entry.Body, entry.Translations) {
		if contains(entry.MediaIDs, id) {
			continue
		}
		found, err := mediaExists(ctx, tx, id)
		if err != nil {
			return err
		}
		if found {
			returned = append(returned, id)
		}
	}
	if len(returned) == 0 {
		return nil
	}
	var payload string
	if err := tx.QueryRowContext(ctx, "SELECT input FROM entry_revisions WHERE id=?", entry.WorkingRevisionID).Scan(&payload); err != nil {
		return err
	}
	var in EntryInput
	if err := json.Unmarshal([]byte(payload), &in); err != nil {
		return err
	}
	in.MediaIDs = append(in.MediaIDs, returned...)
	updated, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE entry_revisions SET input=? WHERE id=?", string(updated), entry.WorkingRevisionID); err != nil {
		return err
	}
	for _, id := range returned {
		if _, err = tx.ExecContext(ctx, "INSERT INTO media_refs VALUES(?,?) ON CONFLICT(revision_id,media_id) DO NOTHING", entry.WorkingRevisionID, id); err != nil {
			return constraint(err)
		}
	}
	return nil
}

// dropMissingCover is for versions saved earlier. Choosing a cover that does not
// exist is still an error in a new one.
func dropMissingCover(ctx context.Context, tx *database.Tx, in *EntryInput) error {
	if in.CoverMediaID == "" {
		return nil
	}
	found, err := mediaExists(ctx, tx, in.CoverMediaID)
	if err == nil && !found {
		in.CoverMediaID = ""
	}
	return err
}

func mediaExists(ctx context.Context, tx *database.Tx, id string) (bool, error) {
	var found int
	err := tx.QueryRowContext(ctx, "SELECT count(*) FROM media WHERE id=?", id).Scan(&found)
	return found > 0, err
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *database.Row
}

const entryColumns = `SELECT e.id,e.kind,e.slug,e.author_id,e.author_name,e.status,e.revision,coalesce(e.working_revision_id,''),coalesce(e.published_revision_id,''),e.created_at,e.updated_at,e.legacy_id,r.input,r.created_at,coalesce(m.public_key,'')`
const entrySelect = entryColumns + ` FROM entries e LEFT JOIN members m ON m.id=e.author_id JOIN entry_revisions r ON r.id=`
const publicEntryCondition = `e.status='published' AND r.query_visibility='public'`

func entryQuery(ctx context.Context, q querier, id string, public bool) (Entry, error) {
	which := "e.working_revision_id"
	condition := ""
	if public {
		which = "e.published_revision_id"
		condition = " AND " + publicEntryCondition
	}
	return scanEntry(q.QueryRowContext(ctx, entrySelect+which+" WHERE e.id=?"+condition, id), public)
}

func scanEntry(row scanner, public bool) (Entry, error) {
	var e Entry
	var created, updated, input, revisionCreated string
	err := row.Scan(&e.ID, &e.Kind, &e.Slug, &e.AuthorID, &e.AuthorName, &e.Status, &e.Revision, &e.WorkingRevisionID, &e.PublishedRevisionID, &created, &updated, &e.LegacyID, &input, &revisionCreated, &e.AuthorKey)
	if err != nil {
		return e, notFound(err)
	}
	var in EntryInput
	if err = json.Unmarshal([]byte(input), &in); err != nil {
		return e, err
	}
	e.Kind, e.Slug, e.Language, e.Title, e.Body, e.Format, e.Excerpt, e.Visibility = in.Kind, in.Slug, in.Language, in.Title, in.Body, in.Format, in.Excerpt, in.Visibility
	e.Translations = in.Translations
	e.AuthorName = in.AuthorName
	e.PageTemplate = in.PageTemplate
	e.PublishedAt = in.PublishedAt
	e.CreatedAt = parseTime(created)
	e.UpdatedAt = parseTime(updated)
	e.AllowComments = in.AllowComments
	e.AllowFeed = in.AllowFeed
	e.Pinned = in.Pinned
	e.Priority = in.Priority
	e.Taxonomies = in.Taxonomies
	e.MediaIDs = in.MediaIDs
	e.CoverMediaID = in.CoverMediaID
	e.LegacyMetadata = in.LegacyMetadata
	if e.Taxonomies == nil {
		e.Taxonomies = []Taxonomy{}
	}
	if public {
		e.WorkingRevisionID = ""
		e.AuthorID = ""
		e.MediaIDs = nil
		e.LegacyMetadata = nil
		e.Revision = 0
		e.UpdatedAt = parseTime(revisionCreated)
	}
	return e, nil
}
func (s *Store) Entry(ctx context.Context, id string, public bool) (Entry, error) {
	return entryQuery(ctx, s.db, id, public)
}
func (s *Store) FindEntry(ctx context.Context, path string, public bool) (Entry, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT e.id FROM entries e JOIN entry_revisions r ON r.id=e.published_revision_id WHERE e.status='published' AND r.query_path=?`, path).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRowContext(ctx, "SELECT entry_id FROM aliases WHERE path=?", path).Scan(&id)
	}
	if err != nil {
		return Entry{}, notFound(err)
	}
	return s.Entry(ctx, id, public)
}
func boundedPage(page, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if page > 1000000 {
		page = 1000000
	}
	return page, limit
}

var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

// containing returns a LIKE pattern that finds text anywhere in a column, with
// any % or _ it holds matched literally. Use it as `LIKE ? ESCAPE '!'`: SQLite,
// PostgreSQL and MySQL read '!' alike, while their defaults differ (PostgreSQL
// and MySQL treat a backslash as the escape, SQLite has none).
func containing(text string) string {
	return "%" + likeEscaper.Replace(text) + "%"
}
func entryListSource(o ListOptions) (string, []any) {
	return entryListSourceForAuthor(o, "")
}

func entryListSourceForAuthor(o ListOptions, authorID string) (string, []any) {
	which := "e.working_revision_id"
	where := "1=1"
	if o.Public {
		which = "e.published_revision_id"
		where = publicEntryCondition
	}
	args := []any{}
	if o.Kind != "" {
		where += " AND r.query_kind=?"
		args = append(args, o.Kind)
	}
	if !o.Public {
		switch o.Status {
		case "":
		case ListStatusActive:
			// Everything the management lists show by default: all but the trash.
			where += " AND e.status<>'trash'"
		default:
			where += " AND e.status=?"
			args = append(args, o.Status)
		}
	}
	if authorID != "" && !o.Public {
		where += " AND e.author_id=?"
		args = append(args, authorID)
	}
	if o.Query != "" {
		where += " AND (LOWER(r.query_title) LIKE LOWER(?) ESCAPE '!' OR LOWER(r.query_body) LIKE LOWER(?) ESCAPE '!')"
		args = append(args, containing(o.Query), containing(o.Query))
	}
	if o.Taxonomy != "" {
		where += " AND EXISTS(SELECT 1 FROM revision_taxonomies t WHERE t.revision_id=r.id AND (t.slug=? OR t.id=?)"
		args = append(args, o.Taxonomy, o.Taxonomy)
		if o.TaxonomyKind != "" {
			where += " AND t.kind=?"
			args = append(args, o.TaxonomyKind)
		}
		where += ")"
	}
	if o.AuthorKey != "" {
		where += " AND m.public_key=?"
		args = append(args, o.AuthorKey)
	}
	switch o.PinnedFilter {
	case "pinned":
		where += " AND r.query_pinned>0"
	case "unpinned":
		where += " AND r.query_pinned=0"
	}
	if o.Year > 0 {
		prefix := fmt.Sprintf("%04d", o.Year)
		if o.Month > 0 {
			prefix += fmt.Sprintf("-%02d", o.Month)
		}
		where += " AND r.query_published_at LIKE ?"
		args = append(args, prefix+"%")
	}
	return " FROM entries e LEFT JOIN members m ON m.id=e.author_id JOIN entry_revisions r ON r.id=" + which + " WHERE " + where, args
}

func validPinnedFilter(value string) bool {
	return value == "" || value == "pinned" || value == "unpinned"
}

func entryOrderClause(sort string) (string, error) {
	switch sort {
	case "", "default", "priority":
		return "(CASE WHEN r.query_pinned>0 THEN 1 ELSE 0 END) DESC,r.query_pinned DESC,r.query_priority DESC,r.query_published_unix DESC,r.query_published_nano DESC,e.id", nil
	case "published_desc", "newest":
		return "r.query_published_unix DESC,r.query_published_nano DESC,e.id", nil
	case "published_asc", "oldest":
		return "r.query_published_unix ASC,r.query_published_nano ASC,e.id", nil
	case "priority_desc":
		return "r.query_priority DESC,(CASE WHEN r.query_pinned>0 THEN 1 ELSE 0 END) DESC,r.query_pinned DESC,r.query_published_unix DESC,r.query_published_nano DESC,e.id", nil
	case "updated_desc":
		return "e.updated_at DESC,e.id", nil
	default:
		return "", ErrInvalid
	}
}

func (s *Store) ListEntries(ctx context.Context, o ListOptions) ([]Entry, int, error) {
	return s.listEntriesByAuthor(ctx, o, "")
}

func (s *Store) ListEntriesByAuthor(ctx context.Context, o ListOptions, authorID string) ([]Entry, int, error) {
	if o.Public || authorID == "" {
		return nil, 0, ErrInvalid
	}
	return s.listEntriesByAuthor(ctx, o, authorID)
}

func (s *Store) listEntriesByAuthor(ctx context.Context, o ListOptions, authorID string) ([]Entry, int, error) {
	if !validPinnedFilter(o.PinnedFilter) {
		return nil, 0, ErrInvalid
	}
	orderBy, err := entryOrderClause(o.Sort)
	if err != nil {
		return nil, 0, err
	}
	o.Page, o.Limit = boundedPage(o.Page, o.Limit)
	from, args := entryListSourceForAuthor(o, authorID)
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, entryColumns+from+" ORDER BY "+orderBy+" LIMIT ? OFFSET ?", append(args, o.Limit, (o.Page-1)*o.Limit)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	result := []Entry{}
	for rows.Next() {
		e, err := scanEntry(rows, o.Public)
		if err != nil {
			return nil, 0, err
		}
		result = append(result, e)
	}
	return result, total, rows.Err()
}

// PublicSitemap returns the fields needed for URLs without loading article bodies.
func (s *Store) PublicSitemap(ctx context.Context) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.id,r.query_kind,r.query_slug,e.legacy_id,r.created_at FROM entries e JOIN entry_revisions r ON r.id=e.published_revision_id WHERE `+publicEntryCondition+` ORDER BY e.id LIMIT 10000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []Entry{}
	for rows.Next() {
		var entry Entry
		var updated string
		if err := rows.Scan(&entry.ID, &entry.Kind, &entry.Slug, &entry.LegacyID, &updated); err != nil {
			return nil, err
		}
		entry.UpdatedAt = parseTime(updated)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
func (s *Store) Revisions(ctx context.Context, id string) ([]Revision, error) {
	return s.revisions(ctx, id, 200)
}
func (s *Store) revisions(ctx context.Context, id string, limit int) ([]Revision, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,input,author_id,created_at FROM entry_revisions WHERE entry_id=? ORDER BY created_at DESC,id DESC LIMIT ?", id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Revision{}
	for rows.Next() {
		var r Revision
		var payload, t string
		r.EntryID = id
		if err = rows.Scan(&r.ID, &payload, &r.AuthorID, &t); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(payload), &r.Input); err != nil {
			return nil, err
		}
		r.CreatedAt = parseTime(t)
		r.Title = r.Input.Title
		r.Body = r.Input.Body
		r.Format = r.Input.Format
		r.Excerpt = r.Input.Excerpt
		result = append(result, r)
	}
	return result, rows.Err()
}
func (s *Store) Taxonomies(ctx context.Context) ([]Taxonomy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,MIN(t.kind),MIN(t.name),MIN(t.slug),MIN(t.parent_id),count(DISTINCT e.id) FROM entries e JOIN entry_revisions r ON r.id=e.published_revision_id JOIN revision_taxonomies t ON t.revision_id=r.id WHERE e.status='published' AND r.query_visibility='public' GROUP BY t.id ORDER BY MIN(t.name),t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Taxonomy{}
	for rows.Next() {
		var t Taxonomy
		if err = rows.Scan(&t.ID, &t.Kind, &t.Name, &t.Slug, &t.ParentID, &t.Count); err != nil {
			return nil, err
		}
		result = append(result, t)
	}
	return result, rows.Err()
}
func insertAlias(ctx context.Context, tx *database.Tx, path, id string) error {
	if path == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\\r\n?#") {
		return ErrInvalid
	}
	for _, prefix := range []string{"/auth", "/admin", "/api", "/media", "/assets", "/avatars", "/write", "/search", "/healthz", "/readyz", "/people"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return ErrInvalid
		}
	}
	if err := checkRoute(ctx, tx, path, id); err != nil {
		return err
	}
	var prior string
	err := tx.QueryRowContext(ctx, "SELECT entry_id FROM aliases WHERE path=?", path).Scan(&prior)
	if err == nil {
		if prior != id {
			return ErrConflict
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO aliases VALUES(?,?)", path, id)
	return constraint(err)
}

func inputPath(in EntryInput) string {
	if in.Kind == "page" {
		return "/" + in.Slug
	}
	return "/posts/" + in.Slug
}
func checkRoute(ctx context.Context, q querier, path, id string) error {
	var other string
	err := q.QueryRowContext(ctx, `SELECT entry_id FROM aliases WHERE path=? AND entry_id<>? UNION SELECT e.id FROM entries e JOIN entry_revisions r ON r.id=e.published_revision_id WHERE e.id<>? AND r.query_path=? LIMIT 1`, path, id, id, path).Scan(&other)
	if err == nil {
		return ErrConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}
