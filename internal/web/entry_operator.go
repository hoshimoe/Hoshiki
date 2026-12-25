package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	hmedia "github.com/hoshimoe/hoshiki/media"
)

// EntryOperation describes a trusted local maintenance command. Input.Kind and
// Input.Slug also act as selectors for reads and state changes.
type EntryOperation struct {
	Mode, ID, Actor, Key string
	ExplicitActor        bool
	Revision             int64
	Publish              bool
	ExplicitKey          bool
	Input                store.EntryInput
	List                 store.ListOptions
}

// ValidateOperator normalizes audit fields and checks retry requirements before
// opening a provider. RunEntry applies the same checks for direct callers.
func (op *EntryOperation) ValidateOperator() error {
	op.Actor = strings.TrimSpace(op.Actor)
	if op.Actor == "" {
		op.Actor = "operator"
	}
	if len(op.Actor) > 160 {
		return errors.New("--actor exceeds 160 bytes")
	}
	if op.Revision < 0 {
		return errors.New("invalid --revision")
	}
	if !op.ExplicitKey && op.Key == "" {
		return nil
	}
	op.ExplicitKey = true
	op.Key = strings.TrimSpace(op.Key)
	maxKey := 160
	if op.Mode == "upsert" && op.Publish {
		maxKey -= len(":publish")
	}
	if len(op.Key) < 8 || len(op.Key) > maxKey {
		return fmt.Errorf("--idempotency-key must be 8 to %d bytes", maxKey)
	}
	if op.Revision == 0 {
		switch op.Mode {
		case "upsert":
			if op.ID == "" {
				return nil
			}
		case "publish", "withdraw", "trash", "restore":
		default:
			return nil
		}
		return errors.New("--idempotency-key requires a positive --revision for updates and state changes")
	}
	return nil
}

// RunEntry operates on working revisions, including private and trashed entries.
func RunEntry(ctx context.Context, cfg config.Config, db store.Repository, blobs hmedia.BlobStore, op EntryOperation) (any, error) {
	if err := op.ValidateOperator(); err != nil {
		return nil, err
	}
	if op.Mode == "list" {
		o := op.List
		o.Kind, o.Public = op.Input.Kind, false
		o.Page = min(max(o.Page, 1), 1000000)
		if o.Limit < 1 {
			o.Limit = 20
		}
		o.Limit = min(o.Limit, 100)
		items, total, err := db.ListEntries(ctx, o)
		if err != nil {
			return nil, err
		}
		if items == nil {
			items = []store.Entry{}
		}
		return map[string]any{"items": items, "total": total, "page": o.Page, "limit": o.Limit}, nil
	}
	if blobs == nil {
		blobs = hmedia.LocalDir(cfg.MediaDir)
	}
	s := &Server{cfg: cfg, db: db, blobs: blobs}
	if op.Key == "" {
		op.Key = store.ID()
	}
	if op.Mode == "upsert" {
		return s.upsertEntry(ctx, op)
	}

	current, err := lookupEntry(ctx, db, op.ID, op.Input.Kind, op.Input.Slug)
	if err != nil {
		return nil, err
	}
	if op.Revision == 0 {
		op.Revision = current.Revision
	}
	switch op.Mode {
	case "get":
		return current, nil
	case "publish":
		if err := validateEntryPublication(current); err != nil {
			return nil, err
		}
		return s.publishEntry(ctx, op.Actor, current.ID, op.Revision, op.Key)
	case "withdraw", "trash", "restore":
		state := op.Mode
		if state == "withdraw" {
			state = "draft"
		}
		return db.SetEntryState(ctx, op.Actor, current.ID, op.Revision, state, op.Key)
	default:
		return nil, store.ErrInvalid
	}
}

func (s *Server) resolveOperatorOwner(ctx context.Context) (string, string) {
	accessRepo, ok := s.db.(store.AccessRepository)
	if !ok {
		return "", ""
	}
	lookup := func(issuer, subject string) (string, string) {
		if issuer == "" || subject == "" {
			return "", ""
		}
		items, _, err := accessRepo.ListMembers(ctx, 1, 50, subject, "")
		if err != nil {
			return "", ""
		}
		for _, item := range items {
			if item.Member.Issuer == issuer && item.Member.Subject == subject {
				name := strings.TrimSpace(item.Member.DisplayName)
				if name == "" {
					name = strings.TrimSpace(s.cfg.Author)
				}
				return item.Member.ID, name
			}
		}
		return "", ""
	}
	for _, admin := range s.cfg.Admins {
		if id, name := lookup(admin.Issuer, admin.Subject); id != "" {
			return id, name
		}
	}
	if s.cfg.AuthEnabled() && s.cfg.Setup.AdminEmail != "" {
		if subject, err := s.db.AuthAdministrator(ctx, "oidc_setup_admin_"+operatorDigest(s.cfg.OIDC.Issuer+"\x00"+s.cfg.Setup.AdminEmail)); err == nil && subject != "" {
			if id, name := lookup(s.cfg.OIDC.Issuer, subject); id != "" {
				return id, name
			}
		}
	}
	return "", ""
}

func operatorDigest(value string) string {
	// Keep consistent with internal/auth setupAdminKey.
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func entryByID(ctx context.Context, db store.Repository, id, kind, slug string) (store.Entry, error) {
	e, err := db.Entry(ctx, id, false)
	if err == nil && ((kind != "" && e.Kind != kind) || (slug != "" && e.Slug != slug)) {
		return store.Entry{}, errors.New("entry --id does not match --kind or --slug")
	}
	return e, err
}

func lookupEntry(ctx context.Context, db store.Repository, id, kind, slug string) (store.Entry, error) {
	if id != "" {
		return entryByID(ctx, db, id, kind, slug)
	}
	if slug == "" {
		return store.Entry{}, store.ErrInvalid
	}
	kinds := []string{kind}
	if kind == "" {
		kinds = []string{"post", "page"}
	}
	var found store.Entry
	var missing []string
	for _, k := range kinds {
		path := store.Path(store.Entry{Kind: k, Slug: slug})
		e, err := db.FindEntry(ctx, path, false)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return store.Entry{}, err
		}
		// Published routes can resolve aliases or an older slug. Only match the
		// current working copy, including drafts with no public route at all.
		if err == nil && e.Kind == k && e.Slug == slug {
			if found.ID != "" {
				return store.Entry{}, ambiguousSlug(slug)
			}
			found = e
		} else {
			missing = append(missing, k)
		}
	}
	// Probe both paths before scanning working revisions. Keep pages small
	// for providers with response budgets and count rows actually returned.
	for _, k := range missing {
		seen := 0
	pages:
		for page := 1; ; page++ {
			items, total, err := db.ListEntries(ctx, store.ListOptions{Kind: k, Page: page, Limit: 25})
			if err != nil {
				return store.Entry{}, err
			}
			for _, item := range items {
				if item.Kind == k && item.Slug == slug {
					// An adapter may only include summaries in its management list.
					if found.ID != "" {
						return store.Entry{}, ambiguousSlug(slug)
					}
					found, err = entryByID(ctx, db, item.ID, k, slug)
					if err != nil {
						return store.Entry{}, err
					}
					break pages
				}
			}
			seen += len(items)
			if len(items) == 0 || seen >= total {
				break
			}
		}
	}
	if found.ID != "" {
		return found, nil
	}
	return store.Entry{}, store.ErrNotFound
}

func ambiguousSlug(slug string) error {
	return fmt.Errorf("ambiguous slug %q matches both post and page, specify --kind or --id", slug)
}

func (s *Server) upsertEntry(ctx context.Context, op EntryOperation) (store.Entry, error) {
	in := op.Input
	if op.ID == "" && in.Kind == "" {
		in.Kind = "post"
	}
	// A retry must take the same repository operation as its first attempt,
	// even after creation has made the slug discoverable.
	createOnly := op.ExplicitKey && op.ID == "" && op.Revision == 0
	if _, local := s.db.(*store.Store); createOnly && !local && in.Kind == "post" && strings.TrimSpace(in.Slug) == "" {
		return store.Entry{}, errors.New("external post creation with --idempotency-key requires --slug")
	}
	var current store.Entry
	var err error
	if op.ID != "" {
		current, err = s.db.Entry(ctx, op.ID, false)
		if err != nil {
			return store.Entry{}, err
		}
	} else if !createOnly && in.Slug != "" {
		current, err = lookupEntry(ctx, s.db, "", in.Kind, in.Slug)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return store.Entry{}, err
		}
	}
	if current.ID == "" && op.Revision != 0 {
		return store.Entry{}, store.ErrConflict
	}
	if current.ID != "" {
		if op.Revision == 0 {
			op.Revision = current.Revision
		}
		if in.Kind == "" {
			in.Kind = current.Kind
		}
		if in.Slug == "" {
			in.Slug = current.Slug
		}
		if strings.TrimSpace(in.AuthorName) == "" {
			in.AuthorName = current.AuthorName
		}
		if strings.TrimSpace(in.Visibility) == "" {
			in.Visibility = current.Visibility
		}
		if in.PublishedAt.IsZero() {
			in.PublishedAt = current.PublishedAt
		}
	} else if !op.ExplicitActor && (op.Actor == "" || op.Actor == "operator") {
		if ownerID, ownerName := s.resolveOperatorOwner(ctx); ownerID != "" {
			op.Actor = ownerID
			if strings.TrimSpace(in.AuthorName) == "" {
				in.AuthorName = ownerName
			}
		} else if strings.TrimSpace(in.AuthorName) == "" {
			if strings.TrimSpace(s.cfg.Author) != "" {
				in.AuthorName = strings.TrimSpace(s.cfg.Author)
			} else {
				in.AuthorName = "operator"
			}
		}
	} else if strings.TrimSpace(in.AuthorName) == "" {
		in.AuthorName = "operator"
	}
	if in.Taxonomies, err = resolveTaxonomies(ctx, s.db, in.Taxonomies); err != nil {
		return store.Entry{}, err
	}
	key := op.Key
	if op.Publish {
		key += ":save"
	}
	saved, err := s.persistEntry(ctx, op.Actor, current.ID, op.Revision, in, key)
	if createOnly && errors.Is(err, store.ErrConflict) {
		return store.Entry{}, fmt.Errorf("entry create conflict (key or slug already used), specify --id and --revision to update: %w", err)
	}
	if err != nil || !op.Publish {
		return saved, err
	}
	if err = validateEntryPublication(saved); err == nil {
		var published store.Entry
		published, err = s.publishEntry(ctx, op.Actor, saved.ID, saved.Revision, op.Key+":publish")
		if err == nil {
			return published, nil
		}
	}
	return store.Entry{}, fmt.Errorf("saved entry %s revision %d but publish failed: %w", saved.ID, saved.Revision, err)
}

func resolveTaxonomies(ctx context.Context, db store.Repository, terms []store.Taxonomy) ([]store.Taxonomy, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	existing, err := db.AllTaxonomies(ctx)
	if err != nil {
		return nil, err
	}
	type termKey struct{ kind, slug string }
	byID := make(map[string]store.Taxonomy)
	bySlug := make(map[termKey]store.Taxonomy)
	for _, t := range existing {
		byID[t.ID] = t
		bySlug[termKey{t.Kind, t.Slug}] = t
	}
	seen := make(map[termKey]bool)
	out := make([]store.Taxonomy, 0, len(terms))
	for i, t := range terms {
		t.ID = strings.TrimSpace(t.ID)
		t.Kind = strings.TrimSpace(t.Kind)
		t.ParentID = strings.TrimSpace(t.ParentID)
		slug, name := strings.TrimSpace(t.Slug), strings.TrimSpace(t.Name)
		if (t.Slug != "" && slug == "") || (t.Name != "" && name == "") {
			return nil, fmt.Errorf("taxonomy %d has blank slug or name: %w", i, store.ErrInvalid)
		}
		t.Slug, t.Name = slug, name
		if match, ok := byID[t.ID]; ok && t.ID != "" {
			if t.Kind != "" && t.Kind != match.Kind || t.Slug != "" && t.Slug != match.Slug {
				return nil, fmt.Errorf("taxonomy %q conflicts with kind or slug: %w", t.ID, store.ErrInvalid)
			}
			t.Kind, t.Slug = match.Kind, match.Slug
		}
		if t.Kind == "" {
			t.Kind = "tag"
		}
		if t.Slug == "" {
			t.Slug = t.Name
		}
		if t.Slug == "" {
			return nil, fmt.Errorf("unknown taxonomy %q without slug or name: %w", t.ID, store.ErrInvalid)
		}
		k := termKey{t.Kind, t.Slug}
		if match, ok := bySlug[k]; ok {
			// Saving a revision also writes taxonomy metadata globally.
			if t.ID != "" && t.ID != match.ID || t.Name != "" && t.Name != match.Name || t.ParentID != "" && t.ParentID != match.ParentID {
				return nil, fmt.Errorf("taxonomy %s/%s conflicts with existing id, name or parent_id: %w", t.Kind, t.Slug, store.ErrInvalid)
			}
			t.ID, t.Name, t.ParentID = match.ID, match.Name, match.ParentID
		} else {
			if t.Name == "" {
				t.Name = t.Slug
			}
			if t.ID == "" {
				// Match the SQL store's default before it hashes the replay payload.
				t.ID = store.LegacyID("taxonomy", t.Kind, t.Slug)
				if _, used := byID[t.ID]; used {
					return nil, fmt.Errorf("taxonomy ID %q already used: %w", t.ID, store.ErrInvalid)
				}
			}
			byID[t.ID], bySlug[k] = t, t
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	return out, nil
}

func validateEntryPublication(e store.Entry) error {
	return validateManagedPage(store.EntryInput{Kind: e.Kind, PageTemplate: e.PageTemplate, Taxonomies: e.Taxonomies}, true)
}

// persistEntry applies the offline operator's slug policy.
// The SQL store resolves new slugs transactionally. External providers need
// the site's policy applied here, with retries only for generated slugs.
func (s *Server) persistEntry(ctx context.Context, actor, id string, revision int64, in store.EntryInput, key string) (store.Entry, error) {
	if err := validateManagedPage(in, false); err != nil {
		return store.Entry{}, err
	}
	in.MediaIDs = mediaReferences(in.Body, in.Translations...)
	if in.Kind == "" {
		in.Kind = "post"
	}
	auto := in.Kind == "post" && strings.TrimSpace(in.Slug) == ""
	if id != "" {
		return s.db.SaveEntry(ctx, actor, id, revision, in, key)
	}
	if _, local := s.db.(*store.Store); local || !auto {
		return s.db.CreateEntry(ctx, actor, in, key)
	}
	policy, _ := s.db.ReadingPolicy(ctx, s.cfg.HomePageSize)
	seq := int64(1)
	if store.NormalizePostSlugMode(policy.PostSlugMode) == "cid" {
		if _, total, err := s.db.ListEntries(ctx, store.ListOptions{Kind: "post", Page: 1, Limit: 1}); err == nil && total >= 0 {
			seq = int64(total) + 1
		}
	}
	for attempt := int64(0); ; attempt++ {
		in.Slug = store.GenerateAutoSlug(policy.PostSlugMode, in.Title, in.PublishedAt, seq+attempt, store.ID())
		e, err := s.db.CreateEntry(ctx, actor, in, key)
		if !errors.Is(err, store.ErrConflict) || attempt == 7 {
			return e, err
		}
	}
}
