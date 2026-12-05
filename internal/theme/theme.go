// Package theme loads independently selectable presentation bundles.
package theme

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type Metadata struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Version       string         `json:"version"`
	Description   string         `json:"description"`
	Styles        []string       `json:"styles"`
	ColorModes    []string       `json:"color_modes,omitempty"`
	Emotes        []Emote        `json:"emotes,omitempty"`
	PageTemplates []PageTemplate `json:"page_templates,omitempty"`
}

type PageTemplate struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Emote struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Text  string `json:"text"`
}

// Theme exposes presentation and assets without access to application storage.
type Theme interface {
	Metadata() Metadata
	Render(io.Writer, any) error
	Assets() fs.FS
}

type TemplateTheme struct {
	Info         Metadata
	Templates    *template.Template
	TemplateName string
	Files        fs.FS
}

func (t *TemplateTheme) Metadata() Metadata { return t.Info }
func (t *TemplateTheme) Render(w io.Writer, data any) error {
	return t.Templates.ExecuteTemplate(w, t.TemplateName, data)
}
func (t *TemplateTheme) Assets() fs.FS { return t.Files }

func (t *TemplateTheme) Emotes() []Emote { return t.Info.Emotes }

func (t *TemplateTheme) RenderPageTemplate(w io.Writer, id string, data any) (bool, error) {
	for _, layout := range t.Info.PageTemplates {
		if layout.ID == id {
			return true, t.Templates.ExecuteTemplate(w, "page-template."+id, data)
		}
	}
	return false, nil
}

type Registry struct{ themes map[string]Theme }

func New(builtins []Theme, directory string, sharedTemplates ...string) (*Registry, error) {
	r := &Registry{themes: map[string]Theme{}}
	for _, t := range builtins {
		if err := r.add(t); err != nil {
			return nil, err
		}
	}
	if directory == "" {
		return r, nil
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, err := load(filepath.Join(directory, entry.Name()), sharedTemplates...)
		if err != nil {
			return nil, fmt.Errorf("theme %s: %w", entry.Name(), err)
		}
		if t.Info.ID != entry.Name() {
			return nil, errors.New("theme directory must match its id")
		}
		if err = r.add(t); err != nil {
			return nil, err
		}
	}
	return r, nil
}

var validID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

func (r *Registry) add(t Theme) error {
	m := t.Metadata()
	if !validID.MatchString(m.ID) || m.Name == "" || m.Version == "" || len(m.Name) > 100 || len(m.Description) > 1000 {
		return errors.New("invalid theme metadata")
	}
	if _, exists := r.themes[m.ID]; exists {
		return errors.New("duplicate theme id")
	}
	for _, name := range m.Styles {
		if !fs.ValidPath(name) || !strings.HasSuffix(name, ".css") {
			return errors.New("invalid theme stylesheet")
		}
		if _, err := fs.Stat(t.Assets(), name); err != nil {
			return err
		}
	}
	seenModes := map[string]bool{}
	for _, mode := range m.ColorModes {
		if mode != "auto" && mode != "light" && mode != "dark" || seenModes[mode] {
			return errors.New("invalid theme color mode")
		}
		seenModes[mode] = true
	}
	if len(m.Emotes) > 100 {
		return errors.New("too many theme emotes")
	}
	for _, emote := range m.Emotes {
		if emote.ID == "" || len(emote.ID) > 64 || emote.Text == "" || len(emote.Text) > 200 || len(emote.Label) > 100 {
			return errors.New("invalid theme emote")
		}
	}
	seenTemplates := map[string]bool{}
	if len(m.PageTemplates) > 12 {
		return errors.New("too many page templates")
	}
	for _, layout := range m.PageTemplates {
		bundle, ok := t.(*TemplateTheme)
		if !ok || !validID.MatchString(layout.ID) || layout.ID == "wide" || layout.ID == "landing" ||
			layout.ID == "default" || strings.HasPrefix(layout.ID, "builtin-") || seenTemplates[layout.ID] || strings.TrimSpace(layout.Name) == "" ||
			len(layout.Name) > 180 || bundle.Templates.Lookup("page-template."+layout.ID) == nil {
			return fmt.Errorf("invalid page template: %s", layout.ID)
		}
		seenTemplates[layout.ID] = true
	}
	r.themes[m.ID] = t
	return nil
}

func (r *Registry) Get(id string) (Theme, bool) { t, ok := r.themes[id]; return t, ok }
func (r *Registry) List() []Metadata {
	result := make([]Metadata, 0, len(r.themes))
	for _, t := range r.themes {
		result = append(result, t.Metadata())
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func load(root string, sharedTemplates ...string) (*TemplateTheme, error) {
	count := 0
	var bytes int64
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("theme symlinks are not supported")
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("theme requires regular files")
		}
		count++
		bytes += info.Size()
		if count > 256 || info.Size() > 4<<20 || bytes > 16<<20 {
			return errors.New("theme bundle exceeds limits")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(root, "theme.json"))
	if err != nil {
		return nil, err
	}
	var m Metadata
	d := json.NewDecoder(io.LimitReader(f, 64<<10))
	d.DisallowUnknownFields()
	err = d.Decode(&m)
	var extra any
	if err == nil && d.Decode(&extra) != io.EOF {
		err = errors.New("theme metadata must be one JSON document")
	}
	f.Close()
	if err != nil {
		return nil, err
	}
	files := os.DirFS(filepath.Join(root, "assets"))
	templates := template.New("page.gohtml").Funcs(template.FuncMap{"date": func(t time.Time) string { return t.Format("2006.01.02") }})
	for _, shared := range sharedTemplates {
		if _, err = templates.Parse(shared); err != nil {
			return nil, err
		}
	}
	templates, err = templates.ParseFS(os.DirFS(root), "*.gohtml")
	if err != nil {
		return nil, err
	}
	if templates.Lookup("page.gohtml") == nil {
		return nil, errors.New("page.gohtml is required")
	}
	return &TemplateTheme{Info: m, Templates: templates, TemplateName: "page.gohtml", Files: files}, nil
}
