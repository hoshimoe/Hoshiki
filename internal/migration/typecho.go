// Package migration provides offline, bounded Typecho conversion.
package migration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

const conversionVersion = "typecho-v1.2"

type Source struct {
	Format         string            `json:"format"`
	Source         string            `json:"source"`
	CapturedAt     int64             `json:"captured_at"`
	TypechoVersion string            `json:"typecho_version"`
	Contents       []Content         `json:"contents"`
	Comments       []Comment         `json:"comments"`
	Metas          []Meta            `json:"metas"`
	Relationships  []Relationship    `json:"relationships"`
	Users          []User            `json:"users"`
	Fields         []Field           `json:"fields"`
	Attachments    []Attachment      `json:"attachments"`
	Files          []File            `json:"files"`
	Options        map[string]string `json:"options"`
	Links          []Link            `json:"links"`
	Notices        []json.RawMessage `json:"notices"`
}

type Link struct {
	ID          int    `json:"lid"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Sort        string `json:"sort"`
	Image       string `json:"image"`
	Description string `json:"description"`
	State       int    `json:"state"`
	Order       int    `json:"order"`
}
type Content struct {
	CID          int        `json:"cid"`
	Title        string     `json:"title"`
	Slug         string     `json:"slug"`
	Created      int64      `json:"created"`
	Modified     int64      `json:"modified"`
	Text         string     `json:"text"`
	Order        int        `json:"order"`
	AuthorID     int        `json:"authorId"`
	Template     string     `json:"template"`
	Type         string     `json:"type"`
	Status       string     `json:"status"`
	Parent       int        `json:"parent"`
	AllowComment sourceFlag `json:"allowComment"`
	AllowFeed    sourceFlag `json:"allowFeed"`
	Protected    bool       `json:"protected"`
}

// Typecho stores its permission flags as CHAR(1), while JSON exporters may
// normalize them to numbers. Both representations have the same meaning.
type sourceFlag int

func (f *sourceFlag) UnmarshalJSON(data []byte) error {
	if string(data) == "0" || string(data) == `"0"` {
		*f = 0
		return nil
	}
	if string(data) == "1" || string(data) == `"1"` {
		*f = 1
		return nil
	}
	return errors.New("invalid Typecho permission flag: want 0 or 1")
}

type Comment struct {
	COID     int    `json:"coid"`
	CID      int    `json:"cid"`
	Created  int64  `json:"created"`
	Author   string `json:"author"`
	AuthorID int    `json:"authorId"`
	OwnerID  int    `json:"ownerId"`
	Text     string `json:"text"`
	Type     string `json:"type"`
	Status   string `json:"status"`
	Parent   int    `json:"parent"`
}
type Meta struct {
	MID    int    `json:"mid"`
	Name   string `json:"name"`
	Slug   string `json:"slug"`
	Type   string `json:"type"`
	Parent int    `json:"parent"`
}
type Relationship struct {
	CID int `json:"cid"`
	MID int `json:"mid"`
}
type User struct {
	UID        int    `json:"uid"`
	Name       string `json:"name"`
	ScreenName string `json:"screenName"`
}
type Field struct {
	CID    int     `json:"cid"`
	Name   string  `json:"name"`
	Type   string  `json:"type"`
	String string  `json:"str_value"`
	Int    int     `json:"int_value"`
	Float  float64 `json:"float_value"`
}
type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type Attachment struct {
	CID    int    `json:"cid"`
	Path   string `json:"path"`
	Name   string `json:"name"`
	MIME   string `json:"mime"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type Report struct {
	SourceContents    int                 `json:"source_contents"`
	SourceComments    int                 `json:"source_comments"`
	Entries           int                 `json:"entries"`
	Published         int                 `json:"published"`
	Drafts            int                 `json:"drafts"`
	Quarantined       int                 `json:"quarantined"`
	Comments          int                 `json:"comments"`
	Files             int                 `json:"files"`
	AttachmentRecords int                 `json:"attachment_records"`
	Aliases           int                 `json:"aliases"`
	Friends           int                 `json:"friends"`
	Checksum          string              `json:"checksum"`
	Warnings          []string            `json:"warnings"`
	Import            *store.ImportReport `json:"import,omitempty"`
}
type PlanResult struct {
	Report     Report         `json:"report"`
	Snapshot   store.Snapshot `json:"-"`
	Files      []File         `json:"-"`
	SourceRoot string         `json:"-"`
}

func Load(path string) (*Source, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64*1024*1024+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > 64*1024*1024 {
		return nil, "", fmt.Errorf("snapshot exceeds 64 MiB")
	}
	var s Source
	if err = json.Unmarshal(data, &s); err != nil {
		var typeError *json.UnmarshalTypeError
		if errors.As(err, &typeError) {
			return nil, "", fmt.Errorf("invalid Typecho snapshot field %s: expected %s, received %s", typeError.Field, typeError.Type, typeError.Value)
		}
		var syntaxError *json.SyntaxError
		if errors.As(err, &syntaxError) {
			return nil, "", fmt.Errorf("invalid Typecho JSON syntax at byte %d", syntaxError.Offset)
		}
		return nil, "", fmt.Errorf("invalid Typecho snapshot")
	}
	if s.Format != "hoshiki.typecho/v1" || s.TypechoVersion != "1.3.0" || s.Source == "" || len(s.Contents) > 100000 || len(s.Comments) > 1000000 || len(s.Files) > 100000 {
		return nil, "", fmt.Errorf("unsupported Typecho snapshot format or limits")
	}
	sum := sha256.Sum256(data)
	return &s, hex.EncodeToString(sum[:]), nil
}

func safePath(root, name string) (string, error) {
	if name == "" || strings.Contains(name, "\\") || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return "", fmt.Errorf("invalid relative file path")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("file path escapes root")
	}
	target := filepath.Join(root, clean)
	current := root
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symlink in source path")
		}
	}
	return target, nil
}
func verifyFile(root string, f File) error {
	if f.Size < 0 || f.Size > 128*1024*1024 || len(f.SHA256) != 64 {
		return fmt.Errorf("invalid media manifest")
	}
	p, err := safePath(root, f.Path)
	if err != nil {
		return err
	}
	file, err := os.Open(p)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != f.Size {
		return fmt.Errorf("media size mismatch")
	}
	h := sha256.New()
	if _, err = io.Copy(h, file); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("media checksum mismatch")
	}
	return nil
}

func Inspect(sourcePath string) (Report, error) { p, err := Plan(sourcePath); return p.Report, err }
func Plan(sourcePath string) (PlanResult, error) {
	var out PlanResult
	s, digest, err := Load(sourcePath)
	if err != nil {
		return out, err
	}
	out.SourceRoot = filepath.Join(filepath.Dir(sourcePath), "source")
	out.Report = Report{SourceContents: len(s.Contents), SourceComments: len(s.Comments), Checksum: digest, AttachmentRecords: len(s.Attachments), Warnings: []string{}}
	conversionDigest := sha256.Sum256([]byte(digest + "\x00" + conversionVersion))
	out.Snapshot = store.Snapshot{Version: 1, Source: s.Source, Checksum: hex.EncodeToString(conversionDigest[:]), Entries: []store.Entry{}, Comments: []store.Comment{}, Media: []store.Media{}, Aliases: []store.Alias{}}
	friendRecords := make([]json.RawMessage, 0, len(s.Links))
	for _, link := range s.Links {
		data, err := json.Marshal(link)
		if err != nil {
			return out, err
		}
		friendRecords = append(friendRecords, data)
	}
	out.Snapshot.Friends, err = store.FriendsFromTypecho(s.Source, time.Unix(s.CapturedAt, 0).UTC(), friendRecords)
	if err != nil {
		return out, err
	}
	if len(s.Notices) != 0 {
		notices, err := json.Marshal(map[string]any{"source": s.Source, "items": s.Notices})
		if err != nil {
			return out, err
		}
		out.Snapshot.Settings = map[string]json.RawMessage{"legacy_notice": notices}
	}
	userNames := map[int]string{}
	for _, u := range s.Users {
		n := u.ScreenName
		if n == "" {
			n = u.Name
		}
		userNames[u.UID] = html.UnescapeString(n)
	}
	mediaPaths := map[string]store.Media{}
	attachments := map[string]Attachment{}
	for _, attachment := range s.Attachments {
		if _, exists := attachments[attachment.Path]; exists {
			return out, fmt.Errorf("duplicate attachment path")
		}
		attachments[attachment.Path] = attachment
	}
	for _, f := range s.Files {
		if err = verifyFile(out.SourceRoot, f); err != nil {
			return out, fmt.Errorf("media %q: %w", f.Path, err)
		}
		id := store.LegacyID(s.Source, "media", f.Path)
		contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(f.Path)))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		media := store.Media{ID: id, StorageKey: id, Name: filepath.Base(f.Path), MIME: contentType, Size: f.Size, Checksum: f.SHA256, CreatedAt: time.Unix(s.CapturedAt, 0).UTC(), LegacyPath: "/" + f.Path}
		if attachment, ok := attachments[f.Path]; ok {
			if attachment.Size != f.Size || attachment.SHA256 != f.SHA256 {
				return out, fmt.Errorf("attachment manifest differs from file")
			}
			media.LegacyID = strconv.Itoa(attachment.CID)
			if attachment.MIME != "" {
				media.MIME = attachment.MIME
			}
			for _, content := range s.Contents {
				if content.CID == attachment.CID {
					media.CreatedAt = time.Unix(content.Created, 0).UTC()
					break
				}
			}
		}
		mediaPaths[f.Path] = media
		out.Snapshot.Media = append(out.Snapshot.Media, media)
	}
	for path := range attachments {
		if _, exists := mediaPaths[path]; !exists {
			return out, fmt.Errorf("attachment is missing from upload files")
		}
	}
	entries := map[int]string{}
	for _, c := range s.Contents {
		if c.Type != "attachment" {
			entries[c.CID] = store.LegacyID(s.Source, "entry", strconv.Itoa(c.CID))
		}
	}
	taxonomies := map[int]store.Taxonomy{}
	canonicalTaxonomy := map[string]int{}
	for _, meta := range s.Metas {
		key := meta.Type + "\x00" + meta.Slug
		prior, exists := canonicalTaxonomy[key]
		if !exists || meta.MID < prior {
			canonicalTaxonomy[key] = meta.MID
		}
	}
	for _, m := range s.Metas {
		if m.Type != "category" && m.Type != "tag" {
			return out, fmt.Errorf("unrecognized taxonomy type")
		}
		parent := ""
		if m.Parent != 0 {
			parent = store.LegacyID(s.Source, "taxonomy", strconv.Itoa(m.Parent))
		}
		slug := m.Slug
		if canonicalTaxonomy[m.Type+"\x00"+m.Slug] != m.MID {
			slug += "-legacy-" + strconv.Itoa(m.MID)
			out.Report.Warnings = append(out.Report.Warnings, fmt.Sprintf("taxonomy %d shares its source URL; imported with a distinct legacy slug", m.MID))
		}
		taxonomies[m.MID] = store.Taxonomy{ID: store.LegacyID(s.Source, "taxonomy", strconv.Itoa(m.MID)), Kind: m.Type, Name: html.UnescapeString(m.Name), Slug: slug, ParentID: parent}
	}
	for _, meta := range s.Metas {
		out.Snapshot.Taxonomies = append(out.Snapshot.Taxonomies, taxonomies[meta.MID])
	}
	for _, c := range s.Contents {
		if c.Type == "attachment" {
			continue
		}
		kind, status := "post", "published"
		switch c.Type {
		case "post":
		case "page":
			kind = "page"
		case "post_draft":
			status = "draft"
		default:
			return out, fmt.Errorf("unrecognized content type %q", c.Type)
		}
		if c.Status != "publish" {
			status = "draft"
		}
		visibility := "public"
		if c.Protected || c.Status == "private" {
			visibility = "private"
			status = "draft"
			out.Report.Quarantined++
		}
		body := strings.TrimPrefix(c.Text, "<!--markdown-->")
		format := "markdown"
		if !strings.HasPrefix(c.Text, "<!--markdown-->") {
			format = "html"
		}
		if len(body) > 2*1024*1024 {
			return out, fmt.Errorf("entry %d exceeds source limit", c.CID)
		}
		e := store.Entry{ID: entries[c.CID], Kind: kind, Slug: strings.TrimSpace(c.Slug), Title: strings.TrimSpace(html.UnescapeString(c.Title)), Body: body, Format: format, AuthorName: userNames[c.AuthorID], Visibility: visibility, Status: status, Revision: 1, PublishedAt: time.Unix(c.Created, 0).UTC(), CreatedAt: time.Unix(c.Created, 0).UTC(), UpdatedAt: time.Unix(c.Modified, 0).UTC(), AllowComments: c.AllowComment != 0, AllowFeed: c.AllowFeed != 0, LegacyID: strconv.Itoa(c.CID), Taxonomies: []store.Taxonomy{}, MediaIDs: []string{}}
		metadata := map[string]any{"source_type": c.Type, "source_status": c.Status, "source_author_id": c.AuthorID, "source_title": c.Title, "template": c.Template, "fields": []Field{}}
		if c.Template == "link_modern.php" {
			metadata["friends_migrated"] = true
		}
		fields := []Field{}
		sourceTaxonomies := []Meta{}
		for _, field := range s.Fields {
			if field.CID == c.CID {
				fields = append(fields, field)
				if field.Name == "enableComment" {
					e.AllowComments = field.String != "0"
				}
			}
		}
		metadata["fields"] = fields
		for _, rel := range s.Relationships {
			if rel.CID == c.CID {
				t, ok := taxonomies[rel.MID]
				if !ok {
					return out, fmt.Errorf("missing taxonomy")
				}
				e.Taxonomies = append(e.Taxonomies, t)
				for _, meta := range s.Metas {
					if meta.MID == rel.MID {
						sourceTaxonomies = append(sourceTaxonomies, meta)
						break
					}
				}
			}
		}
		metadata["source_taxonomies"] = sourceTaxonomies
		// Longest paths first keeps prefix-related names from replacing one another.
		paths := make([]string, 0, len(mediaPaths))
		for p := range mediaPaths {
			paths = append(paths, p)
		}
		sort.Slice(paths, func(i, j int) bool { return len(paths[i]) > len(paths[j]) })
		for _, path := range paths {
			m := mediaPaths[path]
			replacement := "/media/" + m.ID + "/" + m.Name
			used := false
			for _, old := range []string{s.Source + "/" + path, strings.Replace(s.Source, "https://", "http://", 1) + "/" + path, "/" + path} {
				if strings.Contains(e.Body, old) {
					used = true
					e.Body = strings.ReplaceAll(e.Body, old, replacement)
				}
			}
			if used {
				e.MediaIDs = append(e.MediaIDs, m.ID)
			}
		}
		if strings.Contains(strings.ToLower(e.Body), "<script") || strings.Contains(strings.ToLower(e.Body), "<style") {
			out.Report.Warnings = append(out.Report.Warnings, fmt.Sprintf("entry %d retains legacy active markup in source; rendering sanitizes it", c.CID))
		}
		e.LegacyMetadata, _ = json.Marshal(metadata)
		out.Snapshot.Entries = append(out.Snapshot.Entries, e)
		path := "/archives/" + strconv.Itoa(c.CID) + "/"
		if kind == "page" {
			path = "/" + c.Slug
		}
		out.Snapshot.Aliases = append(out.Snapshot.Aliases, store.Alias{Path: path, EntryID: e.ID})
		if status == "published" {
			out.Report.Published++
		} else {
			out.Report.Drafts++
		}
	}
	for _, c := range s.Comments {
		if c.Type != "comment" {
			return out, fmt.Errorf("unsupported comment type %q", c.Type)
		}
		entry, ok := entries[c.CID]
		if !ok {
			return out, fmt.Errorf("comment %d references absent entry", c.COID)
		}
		status := map[string]string{"approved": "published", "waiting": "pending", "spam": "spam"}[c.Status]
		if status == "" {
			return out, fmt.Errorf("unsupported comment status")
		}
		parent := ""
		if c.Parent != 0 {
			parent = store.LegacyID(s.Source, "comment", strconv.Itoa(c.Parent))
		}
		out.Snapshot.Comments = append(out.Snapshot.Comments, store.Comment{ID: store.LegacyID(s.Source, "comment", strconv.Itoa(c.COID)), EntryID: entry, ParentID: parent, AuthorName: html.UnescapeString(c.Author), Body: c.Text, Status: status, Revision: 1, CreatedAt: time.Unix(c.Created, 0).UTC(), UpdatedAt: time.Unix(c.Created, 0).UTC(), LegacyID: strconv.Itoa(c.COID)})
	}
	out.Files = s.Files
	out.Report.Entries = len(out.Snapshot.Entries)
	out.Report.Comments = len(out.Snapshot.Comments)
	out.Report.Files = len(out.Snapshot.Media)
	out.Report.Aliases = len(out.Snapshot.Aliases)
	out.Report.Friends = len(out.Snapshot.Friends)
	return out, nil
}

func copyVerified(source, destination string, expected string) error {
	for path := destination; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in destination path")
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	if file, err := os.Open(destination); err == nil {
		defer file.Close()
		h := sha256.New()
		_, err = io.Copy(h, file)
		if err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != expected {
			return fmt.Errorf("existing destination media differs")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	from, err := os.Open(source)
	if err != nil {
		return err
	}
	defer from.Close()
	tmp, err := os.CreateTemp(filepath.Dir(destination), ".import-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), from)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return fmt.Errorf("source changed during copy")
	}
	return os.Rename(name, destination)
}
func Apply(ctx context.Context, s store.Repository, sourcePath, mediaRoot string) (Report, error) {
	p, err := Plan(sourcePath)
	if err != nil {
		return p.Report, err
	}
	for i, m := range p.Snapshot.Media {
		source, err := safePath(p.SourceRoot, p.Files[i].Path)
		if err != nil {
			return p.Report, err
		}
		if err = copyVerified(source, filepath.Join(mediaRoot, m.StorageKey), m.Checksum); err != nil {
			return p.Report, err
		}
	}
	report, err := s.ImportSnapshot(ctx, p.Snapshot)
	p.Report.Import = &report
	return p.Report, err
}
func Verify(ctx context.Context, s store.Repository, sourcePath, mediaRoot string) (Report, error) {
	p, err := Plan(sourcePath)
	if err != nil {
		return p.Report, err
	}
	for _, expected := range p.Snapshot.Friends {
		friends, ok := s.(store.FriendRepository)
		if !ok {
			return p.Report, fmt.Errorf("friend module storage unavailable")
		}
		actual, err := friends.Friend(ctx, expected.ID)
		if err != nil || actual.FriendInput != expected.FriendInput || actual.LegacyID != expected.LegacyID || actual.LegacySource != expected.LegacySource {
			return p.Report, fmt.Errorf("friend reconciliation failed for %s", expected.LegacyID)
		}
	}
	for _, e := range p.Snapshot.Entries {
		actual, err := s.Entry(ctx, e.ID, false)
		if err != nil {
			return p.Report, err
		}
		if !sameEntry(actual, e) {
			return p.Report, fmt.Errorf("entry reconciliation failed for %s", e.LegacyID)
		}
	}
	for _, m := range p.Snapshot.Media {
		actual, err := s.Media(ctx, m.ID)
		if err != nil || actual.StorageKey != m.StorageKey || actual.LegacyID != m.LegacyID || actual.LegacyPath != m.LegacyPath || actual.Checksum != m.Checksum || actual.Size != m.Size || actual.MIME != m.MIME {
			return p.Report, fmt.Errorf("media metadata reconciliation failed")
		}
		if err = verifyFile(mediaRoot, File{Path: m.StorageKey, Size: m.Size, SHA256: m.Checksum}); err != nil {
			return p.Report, err
		}
	}
	comments := map[string]store.Comment{}
	for _, e := range p.Snapshot.Entries {
		for page := 1; ; page++ {
			rows, total, err := s.ListComments(ctx, e.ID, "", true, page, 100)
			if err != nil {
				return p.Report, err
			}
			for _, c := range rows {
				comments[c.ID] = c
			}
			if page*100 >= total {
				break
			}
		}
	}
	for _, expected := range p.Snapshot.Comments {
		actual, ok := comments[expected.ID]
		if !ok || actual.Body != expected.Body || actual.AuthorName != expected.AuthorName || actual.Status != expected.Status || actual.ParentID != expected.ParentID || actual.EntryID != expected.EntryID || actual.LegacyID != expected.LegacyID || !actual.CreatedAt.Equal(expected.CreatedAt) {
			return p.Report, fmt.Errorf("comment reconciliation failed for %s", expected.LegacyID)
		}
	}
	aliases, err := s.Aliases(ctx)
	if err != nil {
		return p.Report, err
	}
	paths := map[string]string{}
	for _, a := range aliases {
		paths[a.Path] = a.EntryID
	}
	for _, a := range p.Snapshot.Aliases {
		if paths[a.Path] != a.EntryID {
			return p.Report, fmt.Errorf("alias reconciliation failed")
		}
	}
	taxonomies, err := s.AllTaxonomies(ctx)
	if err != nil {
		return p.Report, err
	}
	byID := map[string]store.Taxonomy{}
	for _, taxonomy := range taxonomies {
		byID[taxonomy.ID] = taxonomy
	}
	for _, expected := range p.Snapshot.Taxonomies {
		actual, exists := byID[expected.ID]
		if !exists || actual.Name != expected.Name || actual.Slug != expected.Slug || actual.Kind != expected.Kind || actual.ParentID != expected.ParentID {
			return p.Report, fmt.Errorf("taxonomy reconciliation failed")
		}
	}
	return p.Report, nil
}

func sameEntry(actual, expected store.Entry) bool {
	if actual.Kind != expected.Kind || actual.Slug != expected.Slug || actual.Title != expected.Title || actual.Body != expected.Body || actual.Format != expected.Format || actual.AuthorName != expected.AuthorName || actual.Status != expected.Status || actual.Visibility != expected.Visibility || actual.LegacyID != expected.LegacyID || actual.AllowComments != expected.AllowComments || actual.AllowFeed != expected.AllowFeed || !actual.CreatedAt.Equal(expected.CreatedAt) || !actual.UpdatedAt.Equal(expected.UpdatedAt) || !actual.PublishedAt.Equal(expected.PublishedAt) {
		return false
	}
	mediaIDs := append([]string(nil), actual.MediaIDs...)
	expectedIDs := append([]string(nil), expected.MediaIDs...)
	sort.Strings(mediaIDs)
	sort.Strings(expectedIDs)
	if strings.Join(mediaIDs, "\x00") != strings.Join(expectedIDs, "\x00") {
		return false
	}
	actualTaxonomies := map[string]bool{}
	for _, taxonomy := range actual.Taxonomies {
		actualTaxonomies[taxonomy.ID] = true
	}
	if len(actualTaxonomies) != len(expected.Taxonomies) {
		return false
	}
	for _, taxonomy := range expected.Taxonomies {
		if !actualTaxonomies[taxonomy.ID] {
			return false
		}
	}
	return true
}
