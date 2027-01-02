package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/database"
)

func entryInput(e Entry) EntryInput {
	return EntryInput{Kind: e.Kind, Slug: e.Slug, Title: e.Title, Body: e.Body, Format: e.Format, Excerpt: e.Excerpt, AuthorName: e.AuthorName, Visibility: e.Visibility, PublishedAt: e.PublishedAt, AllowComments: e.AllowComments, AllowFeed: e.AllowFeed, Pinned: e.Pinned, Priority: e.Priority, Taxonomies: e.Taxonomies, MediaIDs: e.MediaIDs, CoverMediaID: e.CoverMediaID, PageTemplate: e.PageTemplate, LegacyMetadata: e.LegacyMetadata}
}

func (s *Store) ImportSnapshot(ctx context.Context, snapshot Snapshot) (ImportReport, error) {
	var report ImportReport
	if snapshot.Version != 1 || snapshot.Source == "" || snapshot.Checksum == "" || len(snapshot.Entries) > 100000 || len(snapshot.Comments) > 1000000 || len(snapshot.Media) > 100000 || len(snapshot.Friends) > 10000 || len(snapshot.Notices) > 10000 || len(snapshot.LegacyCommentAvatars) > 10000 {
		return report, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	var prior string
	err = tx.QueryRowContext(ctx, "SELECT checksum FROM imports WHERE source=?", snapshot.Source).Scan(&prior)
	if err == nil && prior == snapshot.Checksum {
		return ImportReport{Skipped: len(snapshot.Entries) + len(snapshot.Comments) + len(snapshot.Media) + len(snapshot.Friends) + len(snapshot.Notices) + len(snapshot.Emotes)}, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return report, err
	}
	if err = importModuleData(ctx, tx, snapshot.Modules); err != nil {
		return report, err
	}
	access, err := prepareAccessImport(ctx, tx, snapshot)
	if err != nil {
		return report, err
	}
	for key, value := range snapshot.Settings {
		if key == accessPolicyKey {
			continue
		}
		if !contains([]string{"comments", "legacy_notice", "theme", "home_page_size", "reading_policy", "security_policy", siteLayoutKey}, key) || !json.Valid(value) {
			return report, ErrInvalid
		}
		if key == "theme" {
			var id string
			if json.Unmarshal(value, &id) != nil || id == "" || len(id) > 128 {
				return report, ErrInvalid
			}
		}
		if key == "home_page_size" {
			var size int
			if json.Unmarshal(value, &size) != nil || size < 1 || size > 30 {
				return report, ErrInvalid
			}
		}
		if key == "reading_policy" {
			if _, err := decodeReadingPolicy(value, 7); err != nil {
				return report, err
			}
		}
		if key == "security_policy" {
			if _, err := decodeSecurityPolicy(value); err != nil {
				return report, err
			}
		}
		if key == siteLayoutKey {
			layout, err := decodeSiteLayout(value)
			if err != nil {
				return report, err
			}
			value, err = json.Marshal(layout)
			if err != nil {
				return report, err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES(?,?) ON CONFLICT(key) DO NOTHING", key, string(value)); err != nil {
			return report, err
		}
	}
	for _, member := range snapshot.Members {
		if _, err = tx.ExecContext(ctx, `INSERT INTO members VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, member.ID, member.Issuer, member.Subject, member.DisplayName, member.PublicKey, now()); err != nil {
			return report, constraint(err)
		}
	}
	if err = restoreAccess(ctx, tx, access); err != nil {
		return report, err
	}
	if err = importFriends(ctx, tx, snapshot.Friends); err != nil {
		return report, err
	}
	report.Friends = len(snapshot.Friends)
	if err = importNotices(ctx, tx, snapshot.Notices, snapshot.Modules); err != nil {
		return report, err
	}
	for _, t := range snapshot.Taxonomies {
		if t.ID == "" {
			t.ID = LegacyID(snapshot.Source, "taxonomy", t.Kind+":"+t.Slug)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO taxonomies VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,parent_id=excluded.parent_id`, t.ID, t.Kind, t.Name, t.Slug, t.ParentID); err != nil {
			return report, constraint(err)
		}
	}
	for _, m := range snapshot.Media {
		if m.ID == "" || m.StorageKey == "" || m.Checksum == "" || m.Size < 0 {
			return report, ErrInvalid
		}
		if m.CreatedAt.IsZero() {
			m.CreatedAt = time.Now().UTC()
		}
		var checksum string
		err := tx.QueryRowContext(ctx, "SELECT checksum FROM media WHERE id=?", m.ID).Scan(&checksum)
		if err == nil {
			if checksum != m.Checksum {
				return report, ErrConflict
			}
			report.Media++
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return report, err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO media VALUES(?,?,?,?,?,?,?,?,?,?)", m.ID, m.StorageKey, m.Name, m.MIME, m.Size, m.Checksum, stamp(m.CreatedAt), m.CreatedBy, m.LegacyPath, m.LegacyID)
		if err != nil {
			return report, err
		}
		report.Media++
	}
	if err = importMediaGroups(ctx, tx, snapshot.MediaGroups, snapshot.MediaGroupItems); err != nil {
		return report, err
	}
	if err = importEmotePackNames(ctx, tx, snapshot.EmotePackNames); err != nil {
		return report, err
	}
	if err = importEmotes(ctx, tx, snapshot.Emotes); err != nil {
		return report, err
	}
	report.Emotes = len(snapshot.Emotes)
	policy, err := readingPolicy(ctx, tx, 7)
	if err != nil {
		return report, err
	}
	if err = validateReadingMedia(ctx, tx, policy); err != nil {
		return report, err
	}
	if len(snapshot.Revisions) > 0 {
		if err = importNativeEntries(ctx, tx, snapshot); err != nil {
			return report, err
		}
		report.Entries = len(snapshot.Entries)
	}
	for _, e := range snapshot.Entries {
		if len(snapshot.Revisions) > 0 {
			break
		}
		if e.LegacyID == "" {
			return report, fmt.Errorf("legacy entry identity is required")
		}
		if e.ID == "" {
			e.ID = LegacyID(snapshot.Source, "entry", e.LegacyID)
		}
		in := entryInput(e)
		if err = validateInput(&in); err != nil {
			return report, fmt.Errorf("entry %s: %w", e.LegacyID, err)
		}
		if e.Status != "published" && e.Status != "draft" && e.Status != "trash" {
			return report, ErrInvalid
		}
		var existing int64
		err = tx.QueryRowContext(ctx, "SELECT revision FROM entries WHERE id=?", e.ID).Scan(&existing)
		if err == nil && existing > 1 {
			return report, fmt.Errorf("entry %s changed locally: %w", e.LegacyID, ErrConflict)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return report, err
		}
		if e.CreatedAt.IsZero() {
			e.CreatedAt = e.PublishedAt
		}
		if e.CreatedAt.IsZero() {
			e.CreatedAt = time.Now().UTC()
		}
		if e.UpdatedAt.IsZero() {
			e.UpdatedAt = e.CreatedAt
		}
		rid := ID()
		if _, err = tx.ExecContext(ctx, `INSERT INTO entries(id,kind,slug,author_id,author_name,status,revision,created_at,updated_at,legacy_id) VALUES(?,?,?,?,?,?,1,?,?,?) ON CONFLICT(id) DO UPDATE SET kind=excluded.kind,slug=excluded.slug,author_name=excluded.author_name,status=excluded.status,updated_at=excluded.updated_at`, e.ID, in.Kind, in.Slug, e.AuthorID, in.AuthorName, e.Status, stamp(e.CreatedAt), stamp(e.UpdatedAt), e.LegacyID); err != nil {
			return report, constraint(err)
		}
		if err = revisionInsert(ctx, tx, rid, e.ID, e.AuthorID, in); err != nil {
			return report, err
		}
		var published any
		if e.Status == "published" {
			published = rid
		}
		if _, err = tx.ExecContext(ctx, "UPDATE entries SET working_revision_id=?,published_revision_id=? WHERE id=?", rid, published, e.ID); err != nil {
			return report, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO legacy_map VALUES(?,?,?,?,?) ON CONFLICT(source,kind,legacy_id) DO UPDATE SET digest=excluded.digest", snapshot.Source, "entry", e.LegacyID, e.ID, ContentFingerprint(e)); err != nil {
			return report, err
		}
		report.Entries++
	}
	for _, a := range snapshot.Aliases {
		if err = insertAlias(ctx, tx, a.Path, a.EntryID); err != nil {
			return report, fmt.Errorf("alias: %w", err)
		}
	}
	// The complete parent graph is checked before inserting any comment.
	parents := map[string]Comment{}
	for _, c := range snapshot.Comments {
		if c.ID == "" {
			c.ID = LegacyID(snapshot.Source, "comment", c.LegacyID)
		}
		if _, ok := parents[c.ID]; ok {
			return report, ErrConflict
		}
		parents[c.ID] = c
	}
	for _, c := range parents {
		seen := map[string]bool{c.ID: true}
		parent := c.ParentID
		for parent != "" {
			p, ok := parents[parent]
			if !ok || p.EntryID != c.EntryID || seen[parent] {
				return report, fmt.Errorf("invalid comment parent chain")
			}
			seen[parent] = true
			parent = p.ParentID
		}
	}
	// Insert roots before descendants to satisfy foreign keys without disabling them.
	inserted := map[string]bool{}
	for len(inserted) < len(parents) {
		progress := false
		for id, c := range parents {
			if inserted[id] || (c.ParentID != "" && !inserted[c.ParentID]) {
				continue
			}
			if !contains([]string{"published", "pending", "spam", "hidden", "deleted"}, c.Status) {
				return report, ErrInvalid
			}
			if c.CreatedAt.IsZero() {
				return report, ErrInvalid
			}
			if c.UpdatedAt.IsZero() {
				c.UpdatedAt = c.CreatedAt
			}
			if c.Status == "deleted" {
				c.Body = ""
			}
			var rev int64
			err = tx.QueryRowContext(ctx, "SELECT revision FROM comments WHERE id=?", id).Scan(&rev)
			if err == nil && rev > 1 {
				return report, ErrConflict
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return report, err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO comments VALUES(?,?,?,?,?,?,?,1,?,?,?) ON CONFLICT(id) DO UPDATE SET parent_id=excluded.parent_id,author_name=excluded.author_name,body=excluded.body,status=excluded.status,updated_at=excluded.updated_at`, id, c.EntryID, nullString(c.ParentID), c.MemberID, c.AuthorName, c.Body, c.Status, stamp(c.CreatedAt), stamp(c.UpdatedAt), c.LegacyID)
			if err != nil {
				return report, err
			}
			inserted[id] = true
			progress = true
			report.Comments++
		}
		if !progress {
			return report, ErrInvalid
		}
	}
	for id, data := range snapshot.LegacyCommentAvatars {
		if !mediaIDPattern.MatchString(id) || parents[id].LegacyID == "" {
			return report, ErrInvalid
		}
		image, err := encodeLegacyCommentAvatar(data)
		if err != nil {
			return report, err
		}
		if _, err = tx.ExecContext(ctx, saveLegacyCommentAvatar, id, image); err != nil {
			return report, err
		}
	}
	if err = promoteLegacyFriends(ctx, tx); err != nil {
		return report, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO imports VALUES(?,?,?) ON CONFLICT(source) DO UPDATE SET checksum=excluded.checksum,completed_at=excluded.completed_at", snapshot.Source, snapshot.Checksum, now()); err != nil {
		return report, err
	}
	if err = audit(ctx, tx, "migration", "import", snapshot.Source, snapshot.Checksum); err != nil {
		return report, err
	}
	return report, tx.Commit()
}

func (s *Store) Aliases(ctx context.Context) ([]Alias, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT path,entry_id FROM aliases ORDER BY path")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Alias{}
	for rows.Next() {
		var a Alias
		if err = rows.Scan(&a.Path, &a.EntryID); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

type snapshotScope uint8

const (
	publicSnapshot snapshotScope = iota
	privateSnapshot
	nativeInventory
)

func (s *Store) ExportSnapshot(ctx context.Context, publicOnly bool) (Snapshot, error) {
	if publicOnly {
		return s.readSnapshot(ctx, publicSnapshot)
	}
	return s.readSnapshot(ctx, privateSnapshot)
}

// BackupInventory supplies counts and media for a physical SQLite copy.
// The database already holds every restriction, even when a former member
// cannot be identified for a portable import.
func BackupInventory(ctx context.Context, db *Store) (Snapshot, error) {
	data, err := db.readSnapshot(ctx, nativeInventory)
	if err != nil {
		return Snapshot{}, err
	}
	// An inventory is not a portable archive.
	return Snapshot{Entries: data.Entries, Comments: data.Comments, Media: data.Media}, nil
}

func (s *Store) readSnapshot(ctx context.Context, scope snapshotScope) (Snapshot, error) {
	tx, err := s.db.BeginSnapshot(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()
	snapshot := &Store{db: s.db.Within(tx)}
	out, err := snapshot.exportSnapshot(ctx, scope)
	if err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func (s *Store) exportSnapshot(ctx context.Context, scope snapshotScope) (Snapshot, error) {
	publicOnly := scope == publicSnapshot
	out := Snapshot{Version: 1, Source: "hoshiki-export", Entries: []Entry{}, Comments: []Comment{}, Media: []Media{}, Aliases: []Alias{}}
	for page := 1; ; page++ {
		entries, total, err := s.ListEntries(ctx, ListOptions{Public: publicOnly, Page: page, Limit: 100})
		if err != nil {
			return out, err
		}
		out.Entries = append(out.Entries, entries...)
		if len(out.Entries) >= total {
			break
		}
	}
	seenMedia := map[string]bool{}
	var err error
	out.Emotes, err = s.exportEmotes(ctx, publicOnly)
	if err != nil {
		return out, err
	}
	out.EmotePackNames, err = s.exportEmotePackNames(ctx, publicOnly)
	if err != nil {
		return out, err
	}
	out.MediaGroups, out.MediaGroupItems, err = s.exportMediaGroups(ctx, publicOnly)
	if err != nil {
		return out, err
	}
	for _, emote := range out.Emotes {
		seenMedia[emote.MediaID] = true
	}
	seenEntries := map[string]bool{}
	showComments := true
	if publicOnly {
		policy, err := s.SecurityPolicy(ctx)
		if err != nil {
			return out, err
		}
		showComments = policy.GlobalCommentsEnabled
	}
	for index, entry := range out.Entries {
		seenEntries[entry.ID] = true
		for page := 1; showComments; page++ {
			comments, total, err := s.ListComments(ctx, entry.ID, "", !publicOnly, page, 100)
			if err != nil {
				return out, err
			}
			out.Comments = append(out.Comments, comments...)
			if page*100 >= total {
				break
			}
		}
		if !publicOnly {
			revisions, err := s.revisions(ctx, entry.ID, 100000)
			if err != nil {
				return out, err
			}
			out.Revisions = append(out.Revisions, revisions...)
			for _, r := range revisions {
				for _, id := range r.Input.MediaIDs {
					seenMedia[id] = true
				}
			}
		} else {
			e, err := s.Entry(ctx, entry.ID, false)
			if err != nil {
				return out, err
			}
			var input string
			if err = s.db.QueryRowContext(ctx, "SELECT input FROM entry_revisions WHERE id=?", e.PublishedRevisionID).Scan(&input); err != nil {
				return out, err
			}
			var in EntryInput
			if err = json.Unmarshal([]byte(input), &in); err != nil {
				return out, err
			}
			for _, id := range in.MediaIDs {
				seenMedia[id] = true
			}
			publishedInput := entryInput(entry)
			publishedInput.MediaIDs = in.MediaIDs
			out.Revisions = append(out.Revisions, Revision{ID: entry.PublishedRevisionID, EntryID: entry.ID, Title: entry.Title, Body: entry.Body, Format: entry.Format, Excerpt: entry.Excerpt, CreatedAt: entry.UpdatedAt, Input: publishedInput})
			out.Entries[index].WorkingRevisionID = entry.PublishedRevisionID
			out.Entries[index].MediaIDs = in.MediaIDs
			out.Entries[index].Revision = 1
		}
	}
	out.LegacyCommentAvatars, err = s.exportLegacyCommentAvatars(ctx, out.Comments, publicOnly)
	if err != nil {
		return out, err
	}
	if publicOnly {
		policy, err := s.ReadingPolicy(ctx, 7)
		if err != nil {
			return out, err
		}
		if policy.DefaultCoverMediaID != "" {
			seenMedia[policy.DefaultCoverMediaID] = true
		}
	}
	aliases, err := s.Aliases(ctx)
	if err != nil {
		return out, err
	}
	if !publicOnly {
		out.Taxonomies, err = s.AllTaxonomies(ctx)
		if err != nil {
			return out, err
		}
		rows, err := s.db.QueryContext(ctx, "SELECT id,issuer,subject,display_name,public_key FROM members ORDER BY id")
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var member ExportMember
			if err = rows.Scan(&member.ID, &member.Issuer, &member.Subject, &member.DisplayName, &member.PublicKey); err != nil {
				rows.Close()
				return out, err
			}
			out.Members = append(out.Members, member)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return out, err
		}
	}
	for _, a := range aliases {
		if seenEntries[a.EntryID] {
			out.Aliases = append(out.Aliases, a)
		}
	}
	if !publicOnly {
		for page := 1; ; page++ {
			media, total, err := s.ListMedia(ctx, page, 100)
			if err != nil {
				return out, err
			}
			out.Media = append(out.Media, media...)
			if page*100 >= total {
				break
			}
		}
	} else {
		for id := range seenMedia {
			m, err := s.Media(ctx, id)
			if err != nil {
				return out, err
			}
			m.CreatedBy = ""
			out.Media = append(out.Media, m)
		}
	}
	for page := 1; ; page++ {
		friends, total, err := s.ListFriends(ctx, page, 100, publicOnly)
		if err != nil {
			return out, err
		}
		out.Friends = append(out.Friends, friends...)
		if page*100 >= total {
			break
		}
	}
	settings, err := s.db.QueryContext(ctx, "SELECT key,value FROM settings WHERE key IN ('comments','legacy_notice','theme','home_page_size','reading_policy','security_policy',?)", siteLayoutKey)
	if err != nil {
		return out, err
	}
	for settings.Next() {
		var key, value string
		if err = settings.Scan(&key, &value); err != nil {
			settings.Close()
			return out, err
		}
		if publicOnly && key != "theme" && key != "home_page_size" && key != "reading_policy" && key != siteLayoutKey {
			continue
		}
		if key == siteLayoutKey {
			layout, err := decodeSiteLayout([]byte(value))
			if err != nil {
				settings.Close()
				return out, err
			}
			if publicOnly {
				layout = publicSiteLayout(layout, out.Entries)
			}
			raw, err := json.Marshal(layout)
			if err != nil {
				settings.Close()
				return out, err
			}
			value = string(raw)
		}
		if out.Settings == nil {
			out.Settings = map[string]json.RawMessage{}
		}
		out.Settings[key] = json.RawMessage(value)
	}
	err = settings.Err()
	settings.Close()
	if err != nil {
		return out, err
	}
	if !publicOnly {
		out.Modules, err = s.exportModuleData(ctx)
		if err != nil {
			return out, err
		}
		if err = s.exportAccess(ctx, &out, scope == privateSnapshot); err != nil {
			return out, err
		}
	} else {
		activeNotices, err := s.ActiveNotices(ctx, time.Now().UTC())
		if err != nil {
			return out, err
		}
		if len(activeNotices) > 0 {
			out.Notices = activeNotices
		}
	}
	sort.Slice(out.Media, func(i, j int) bool { return out.Media[i].ID < out.Media[j].ID })
	out.Checksum = ContentFingerprint(out)
	return out, nil
}

func importNativeEntries(ctx context.Context, tx *database.Tx, snapshot Snapshot) error {
	for _, e := range snapshot.Entries {
		if e.ID == "" || e.WorkingRevisionID == "" || !contains([]string{"draft", "published", "trash"}, e.Status) {
			return ErrInvalid
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO entries VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", e.ID, e.Kind, e.Slug, e.AuthorID, e.AuthorName, e.Status, e.Revision, e.WorkingRevisionID, nullString(e.PublishedRevisionID), stamp(e.CreatedAt), stamp(e.UpdatedAt), e.LegacyID)
		if err != nil {
			return constraint(err)
		}
	}
	current := map[string]bool{}
	for _, e := range snapshot.Entries {
		current[e.WorkingRevisionID] = true
		current[e.PublishedRevisionID] = true
	}
	var lostCovers, coverless []string
	for _, r := range snapshot.Revisions {
		// The cover of a current version cannot be deleted. If it is missing, the
		// snapshot lost it, and dropping it would lose the author's choice silently.
		// Text may name missing files: it survives the import unchanged.
		cover := r.Input.CoverMediaID
		if err := dropMissingCover(ctx, tx, &r.Input); err != nil {
			return err
		}
		if cover != r.Input.CoverMediaID && current[r.ID] {
			lostCovers, coverless = append(lostCovers, cover), append(coverless, r.EntryID)
		}
		if err := revisionInsert(ctx, tx, r.ID, r.EntryID, r.AuthorID, r.Input); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE entry_revisions SET created_at=? WHERE id=?", stamp(r.CreatedAt), r.ID); err != nil {
			return err
		}
	}
	if len(lostCovers) > 0 {
		return fmt.Errorf("covers of entries %s: %w", strings.Join(coverless, ", "), &MediaMissingError{IDs: lostCovers})
	}
	for _, e := range snapshot.Entries {
		for _, rid := range []string{e.WorkingRevisionID, e.PublishedRevisionID} {
			if rid == "" {
				continue
			}
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM entry_revisions WHERE id=? AND entry_id=?", rid, e.ID).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				return ErrInvalid
			}
		}
	}
	return nil
}

func (s *Store) Backup(ctx context.Context, path string) error {
	if s.db.Dialect() != "sqlite" {
		return errors.New("file backups require the SQLite backend; use a consistent content export for SQL backends")
	}
	if _, err := os.Lstat(path); err == nil {
		return ErrConflict
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path)
	if err != nil {
		return err
	}
	return os.Chmod(path, 0600)
}
