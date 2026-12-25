package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/internal/web"
	"gopkg.in/yaml.v3"
)

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(value string) error {
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '，' || r == '、' }) {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*s = append(*s, trimmed)
		}
	}
	return nil
}

type entryFlags struct {
	web.EntryOperation
	input, markdown, bodyFile string
	title, summary, template  string
	visibility, authorName    string
	publishedAt               string
	categories, tags          stringListFlag
	allowComments, allowFeed  bool
	revisionSet, publishSet   bool
	commentsSet, feedSet      bool
	hasInlineContent          bool
	offlineOnly               bool
}

func (f *entryFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.ID, "id", "", "entry ID")
	fs.StringVar(&f.Input.Slug, "slug", "", "entry slug")
	fs.StringVar(&f.Input.Kind, "kind", "", "post or page")
	fs.Int64Var(&f.Revision, "revision", 0, "expected revision (defaults to current)")
	fs.StringVar(&f.input, "input", "", "upsert JSON file or - for stdin")
	fs.StringVar(&f.markdown, "markdown", "", "Markdown file (with optional YAML frontmatter) or - for stdin")
	fs.StringVar(&f.bodyFile, "body-file", "", "plain Markdown body file or - for stdin")
	fs.StringVar(&f.title, "title", "", "entry title")
	fs.StringVar(&f.summary, "summary", "", "entry excerpt / summary")
	fs.StringVar(&f.template, "template", "", "page template ID")
	fs.StringVar(&f.visibility, "visibility", "", "public or private")
	fs.StringVar(&f.authorName, "author-name", "", "author display name")
	fs.StringVar(&f.publishedAt, "published-at", "", "RFC3339 or YYYY-MM-DD publish time")
	fs.Var(&f.categories, "category", "category name or slug (repeatable or comma-separated)")
	fs.Var(&f.tags, "tag", "tag name or slug (repeatable or comma-separated)")
	fs.BoolVar(&f.allowComments, "allow-comments", true, "allow comments on this entry")
	fs.BoolVar(&f.allowFeed, "allow-feed", true, "include entry in RSS feed")
	fs.BoolVar(&f.Publish, "publish", false, "publish after upsert")
	fs.BoolVar(&f.offlineOnly, "offline", false, "require direct offline database access")
	fs.StringVar(&f.Actor, "actor", "operator", "audit actor")
	fs.StringVar(&f.Key, "idempotency-key", "", "mutation key (generated if omitted)")
	fs.StringVar(&f.List.Status, "status", "", "active, draft, published or trash")
	fs.StringVar(&f.List.Query, "query", "", "search title and body")
	fs.StringVar(&f.List.Taxonomy, "taxonomy", "", "taxonomy slug or ID")
	fs.StringVar(&f.List.TaxonomyKind, "taxonomy-kind", "", "category or tag")
	fs.IntVar(&f.List.Page, "page", 1, "list page")
	fs.IntVar(&f.List.Limit, "limit", 50, "entries per page (1-100)")
}

func isEntrySubcommand(arg string) bool {
	switch arg {
	case "list", "get", "upsert", "publish", "withdraw", "trash", "restore":
		return true
	default:
		return false
	}
}

func (f *entryFlags) prepare(fs *flag.FlagSet, mode string, stdin io.Reader) error {
	f.Mode = mode
	var flagErr error
	fs.Visit(func(opt *flag.Flag) {
		allowed := false
		switch opt.Name {
		case "config", "secrets", "mode", "kind", "offline":
			allowed = true
		case "status", "query", "taxonomy", "taxonomy-kind", "page", "limit":
			allowed = mode == "list"
		case "id", "slug":
			allowed = mode != "list"
		case "input":
			allowed = mode == "upsert"
		case "markdown", "body-file", "title", "summary", "template", "visibility", "author-name", "published-at", "category", "tag", "allow-comments", "allow-feed":
			allowed = mode == "upsert" || mode == "publish"
			if opt.Name == "allow-comments" {
				f.commentsSet = true
			}
			if opt.Name == "allow-feed" {
				f.feedSet = true
			}
			if opt.Name == "markdown" || opt.Name == "body-file" || opt.Name == "title" {
				f.hasInlineContent = true
			}
		case "publish":
			allowed = mode == "upsert"
			f.publishSet = true
		case "revision", "actor", "idempotency-key":
			allowed = mode != "list" && mode != "get"
			if opt.Name == "revision" {
				f.revisionSet = true
			}
			if opt.Name == "actor" {
				f.ExplicitActor = true
			}
			if opt.Name == "idempotency-key" {
				f.ExplicitKey = true
			}
		}
		if !allowed && flagErr == nil {
			flagErr = fmt.Errorf("entry %s does not accept --%s", mode, opt.Name)
		}
	})
	if flagErr != nil {
		return flagErr
	}
	f.ID = strings.TrimSpace(f.ID)
	f.Input.Slug = strings.TrimSpace(f.Input.Slug)
	switch mode {
	case "list":
		switch f.List.Status {
		case "", store.ListStatusActive, "draft", "published", "trash":
		default:
			return errors.New("invalid entry --status")
		}
		if f.List.Page < 1 || f.List.Page > 1000000 || f.List.Limit < 1 || f.List.Limit > 100 {
			return errors.New("entry requires --page 1-1000000 and --limit 1-100")
		}
		if k := f.List.TaxonomyKind; k != "" && k != "category" && k != "tag" {
			return errors.New("invalid --taxonomy-kind")
		}
	case "get", "withdraw", "trash", "restore":
		if f.ID == "" && f.Input.Slug == "" {
			return fmt.Errorf("entry %s requires --id or --slug", mode)
		}
	case "publish":
		if f.hasInlineContent {
			// "entry publish --markdown ..." acts as upsert + publish in one step.
			if f.input != "" && f.markdown != "" {
				return errors.New("cannot combine --input and --markdown")
			}
			f.Mode = "upsert"
			f.Publish = true
			if err := f.loadContent(stdin); err != nil {
				return err
			}
		} else if f.ID == "" && f.Input.Slug == "" {
			return errors.New("entry publish requires --id or --slug (or --markdown/--title)")
		}
	case "upsert":
		if f.input == "" && f.markdown == "" && f.bodyFile == "" && f.title == "" {
			return errors.New("entry upsert requires --input, --markdown or --title/--body-file")
		}
		if f.input != "" && f.markdown != "" {
			return errors.New("cannot combine --input and --markdown")
		}
		if f.input == "-" && f.bodyFile == "-" {
			return errors.New("cannot read both --input and --body-file from stdin")
		}
		if err := f.loadContent(stdin); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown entry mode %q", mode)
	}
	if k := f.Input.Kind; k != "" && k != "post" && k != "page" {
		return errors.New("entry --kind must be post or page")
	}
	return f.ValidateOperator()
}

func (f *entryFlags) loadContent(stdin io.Reader) error {
	if f.input != "" {
		if err := f.readInput(stdin); err != nil {
			return fmt.Errorf("entry --input: %w", err)
		}
	}
	if f.markdown != "" {
		raw, err := readSource(f.markdown, stdin)
		if err != nil {
			return fmt.Errorf("entry --markdown: %w", err)
		}
		if err := f.applyMarkdown(string(raw)); err != nil {
			return fmt.Errorf("entry --markdown: %w", err)
		}
	}
	if f.bodyFile != "" {
		raw, err := readSource(f.bodyFile, stdin)
		if err != nil {
			return fmt.Errorf("entry --body-file: %w", err)
		}
		f.Input.Body = string(raw)
		if f.Input.Format == "" {
			f.Input.Format = "markdown"
		}
	}
	if f.title != "" {
		f.Input.Title = strings.TrimSpace(f.title)
	}
	if f.summary != "" {
		f.Input.Excerpt = strings.TrimSpace(f.summary)
	}
	if f.template != "" {
		f.Input.PageTemplate = strings.TrimSpace(f.template)
	}
	if f.visibility != "" {
		f.Input.Visibility = strings.TrimSpace(f.visibility)
	}
	if f.authorName != "" {
		f.Input.AuthorName = strings.TrimSpace(f.authorName)
	}
	if f.publishedAt != "" {
		parsed, err := parseCLITime(f.publishedAt)
		if err != nil {
			return fmt.Errorf("invalid --published-at: %w", err)
		}
		f.Input.PublishedAt = parsed
	}
	if len(f.categories) > 0 || len(f.tags) > 0 {
		for _, c := range f.categories {
			f.Input.Taxonomies = append(f.Input.Taxonomies, store.Taxonomy{Kind: "category", Name: c, Slug: c})
		}
		for _, tg := range f.tags {
			f.Input.Taxonomies = append(f.Input.Taxonomies, store.Taxonomy{Kind: "tag", Name: tg, Slug: tg})
		}
	}
	if f.commentsSet {
		f.Input.AllowComments = f.allowComments
	} else if f.input == "" && f.markdown == "" {
		f.Input.AllowComments = true
	}
	if f.feedSet {
		f.Input.AllowFeed = f.allowFeed
	} else if f.input == "" && f.markdown == "" {
		f.Input.AllowFeed = true
	}
	if f.input == "" {
		if f.Input.Format == "" {
			f.Input.Format = "markdown"
		}
		if f.Input.Visibility == "" {
			f.Input.Visibility = "public"
		}
		if f.Input.Title == "" {
			f.Input.Title = extractMarkdownHeading(f.Input.Body)
		}
	}
	return nil
}

func readSource(path string, stdin io.Reader) ([]byte, error) {
	var r io.Reader
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		r = file
	} else if stdin != nil {
		r = stdin
	} else {
		r = os.Stdin
	}
	const maxInput = 8 << 20
	data, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxInput {
		return nil, errors.New("input exceeds 8 MiB")
	}
	return data, nil
}

type markdownFrontmatter struct {
	ID            string   `yaml:"id"`
	Slug          string   `yaml:"slug"`
	Kind          string   `yaml:"kind"`
	Language      string   `yaml:"language"`
	Title         string   `yaml:"title"`
	Excerpt       string   `yaml:"excerpt"`
	Summary       string   `yaml:"summary"`
	Categories    []string `yaml:"categories"`
	Tags          []string `yaml:"tags"`
	PublishedAt   string   `yaml:"published_at"`
	Date          string   `yaml:"date"`
	Visibility    string   `yaml:"visibility"`
	Pinned        *int     `yaml:"pinned"`
	Priority      *int     `yaml:"priority"`
	PageTemplate  string   `yaml:"page_template"`
	Template      string   `yaml:"template"`
	AllowComments *bool    `yaml:"allow_comments"`
	AllowFeed     *bool    `yaml:"allow_feed"`
	AuthorName    string   `yaml:"author_name"`
	Publish       *bool    `yaml:"publish"`
	Revision      *int64   `yaml:"revision"`
}

func splitFrontmatter(text string) (meta, body string, has bool) {
	normalized := strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\xef\xbb\xbf")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", text, false
	}
	rest := normalized[4:]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			return rest[:len(rest)-4], "", true
		}
		return "", text, false
	}
	return rest[:idx], rest[idx+5:], true
}

func extractMarkdownHeading(body string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
		}
		break
	}
	return ""
}

func parseCLITime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("expected RFC3339 or YYYY-MM-DD, got %q", value)
}

func (f *entryFlags) applyMarkdown(raw string) error {
	metaText, body, has := splitFrontmatter(raw)
	if has {
		var fm markdownFrontmatter
		if err := yaml.Unmarshal([]byte(metaText), &fm); err != nil {
			return err
		}
		if f.ID == "" && fm.ID != "" {
			f.ID = strings.TrimSpace(fm.ID)
		}
		if f.Input.Slug == "" && fm.Slug != "" {
			f.Input.Slug = strings.TrimSpace(fm.Slug)
		}
		if f.Input.Kind == "" && fm.Kind != "" {
			f.Input.Kind = strings.TrimSpace(fm.Kind)
		}
		if fm.Language != "" {
			f.Input.Language = strings.TrimSpace(fm.Language)
		}
		if fm.Title != "" {
			f.Input.Title = strings.TrimSpace(fm.Title)
		}
		if fm.Excerpt != "" {
			f.Input.Excerpt = strings.TrimSpace(fm.Excerpt)
		} else if fm.Summary != "" {
			f.Input.Excerpt = strings.TrimSpace(fm.Summary)
		}
		for _, c := range fm.Categories {
			if c = strings.TrimSpace(c); c != "" {
				f.Input.Taxonomies = append(f.Input.Taxonomies, store.Taxonomy{Kind: "category", Name: c, Slug: c})
			}
		}
		for _, tg := range fm.Tags {
			if tg = strings.TrimSpace(tg); tg != "" {
				f.Input.Taxonomies = append(f.Input.Taxonomies, store.Taxonomy{Kind: "tag", Name: tg, Slug: tg})
			}
		}
		dateRaw := fm.PublishedAt
		if dateRaw == "" {
			dateRaw = fm.Date
		}
		if dateRaw != "" {
			t, err := parseCLITime(dateRaw)
			if err != nil {
				return err
			}
			f.Input.PublishedAt = t
		}
		if fm.Visibility != "" {
			f.Input.Visibility = strings.TrimSpace(fm.Visibility)
		}
		if fm.Pinned != nil {
			f.Input.Pinned = *fm.Pinned
		}
		if fm.Priority != nil {
			f.Input.Priority = *fm.Priority
		}
		if fm.PageTemplate != "" {
			f.Input.PageTemplate = strings.TrimSpace(fm.PageTemplate)
		} else if fm.Template != "" {
			f.Input.PageTemplate = strings.TrimSpace(fm.Template)
		}
		if fm.AllowComments != nil {
			f.Input.AllowComments = *fm.AllowComments
		} else {
			f.Input.AllowComments = true
		}
		if fm.AllowFeed != nil {
			f.Input.AllowFeed = *fm.AllowFeed
		} else {
			f.Input.AllowFeed = true
		}
		if fm.AuthorName != "" {
			f.Input.AuthorName = strings.TrimSpace(fm.AuthorName)
		}
		if fm.Revision != nil && !f.revisionSet {
			f.Revision = *fm.Revision
		}
		if fm.Publish != nil && !f.publishSet {
			f.Publish = *fm.Publish
		}
	} else {
		f.Input.AllowComments = true
		f.Input.AllowFeed = true
	}
	f.Input.Body = strings.TrimLeft(body, "\n")
	f.Input.Format = "markdown"
	if f.Input.Visibility == "" {
		f.Input.Visibility = "public"
	}
	if f.Input.Title == "" {
		f.Input.Title = extractMarkdownHeading(f.Input.Body)
	}
	return nil
}

func (f *entryFlags) readInput(r io.Reader) error {
	data, err := readSource(f.input, r)
	if err != nil {
		return err
	}
	var payload *struct {
		store.EntryInput
		ID       string `json:"id"`
		Revision *int64 `json:"revision"`
		Publish  *bool  `json:"publish"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return err
	}
	if payload == nil {
		return errors.New("expected a JSON object")
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("unexpected data after JSON object")
	}
	payload.ID = strings.TrimSpace(payload.ID)
	payload.Slug = strings.TrimSpace(payload.Slug)
	for _, field := range []struct {
		name, flag string
		value      *string
	}{
		{"id", f.ID, &payload.ID}, {"slug", f.Input.Slug, &payload.Slug}, {"kind", f.Input.Kind, &payload.Kind},
	} {
		if field.flag != "" {
			if *field.value != "" && field.flag != *field.value {
				return fmt.Errorf("--%s conflicts with JSON", field.name)
			}
			*field.value = field.flag
		}
	}
	if payload.Revision != nil {
		if f.revisionSet && f.Revision != *payload.Revision {
			return errors.New("--revision conflicts with JSON")
		}
		f.Revision = *payload.Revision
	}
	if payload.Publish != nil {
		if f.publishSet && f.Publish != *payload.Publish {
			return errors.New("--publish conflicts with JSON")
		}
		f.Publish = *payload.Publish
	}
	f.ID, f.Input = payload.ID, payload.EntryInput
	return nil
}
