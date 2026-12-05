// Package adminui declares trusted modules' contributions to the Hoshiki
// administration shell. Declarations contain no HTTP handlers or identity
// providers; the host authorizes views and serves their bundled assets.
package adminui

import (
	"bytes"
	"errors"
	"html/template"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/template/parse"
	"unicode/utf8"
)

const Version = 1

var ErrInvalid = errors.New("invalid admin contribution")
var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)
var routeID = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)
var assetName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]*$`)

type View struct {
	ID          string
	Label       string
	Permissions []string // Any one grants access; empty inherits the section.
	Template    string   // A definition named module.<module ID>.<name>.
	Hidden      bool     // Routable, but omitted from the section navigation.
}

type Section struct {
	ID          string
	Label       string
	Description string
	Order       int
	Permissions []string
	Views       []View
	Scripts     []string // Relative names of bundled .js assets, in load order.
	Styles      []string // Relative names of bundled .css assets, in load order.
}

type Asset struct {
	Name string
	Data []byte
}

type Contribution struct {
	Sections  []Section
	Templates string
	Assets    []Asset
}

// Context is the complete template context. Private host configuration,
// provider tokens, sessions and arbitrary database access are never supplied.
type Context struct {
	SiteTitle   string
	DisplayName string
	MemberID    string
	ModuleID    string
	Permissions []string
}

func text(value string, limit int, required bool) bool {
	return (!required || strings.TrimSpace(value) != "") && len(value) <= limit && utf8.ValidString(value) && !strings.ContainsAny(value, "\x00\r\n")
}

func validPermissions(items []string) bool {
	seen := map[string]bool{}
	for _, value := range items {
		if len(value) > 96 || !identifier.MatchString(value) || seen[value] {
			return false
		}
		seen[value] = true
	}
	return len(items) <= 64
}

// Copy returns independent metadata and asset bytes. An application cannot
// change an already registered contribution by mutating the original slices.
func Copy(in *Contribution) *Contribution {
	if in == nil {
		return nil
	}
	out := *in
	out.Sections = slices.Clone(in.Sections)
	for i := range out.Sections {
		s := &out.Sections[i]
		s.Permissions = slices.Clone(s.Permissions)
		s.Scripts, s.Styles = slices.Clone(s.Scripts), slices.Clone(s.Styles)
		s.Views = slices.Clone(s.Views)
		for j := range s.Views {
			s.Views[j].Permissions = slices.Clone(s.Views[j].Permissions)
		}
	}
	out.Assets = slices.Clone(in.Assets)
	for i := range out.Assets {
		out.Assets[i].Data = slices.Clone(out.Assets[i].Data)
	}
	return &out
}

// Validate checks a bounded, self-contained contribution. Templates have a
// module-specific namespace and assets are never loaded from remote URLs.
func Validate(module string, in *Contribution) error {
	if in == nil {
		return nil
	}
	if len(module) > 64 || !identifier.MatchString(module) || len(in.Sections) == 0 || len(in.Sections) > 16 || len(in.Assets) > 64 || len(in.Templates) > 256<<10 || !utf8.ValidString(in.Templates) {
		return ErrInvalid
	}
	assets := map[string]bool{}
	total := 0
	for _, a := range in.Assets {
		ext := path.Ext(a.Name)
		if len(a.Name) > 160 || !assetName.MatchString(a.Name) || path.Clean(a.Name) != a.Name || strings.Contains(a.Name, "//") || assets[a.Name] || len(a.Data) > 2<<20 {
			return ErrInvalid
		}
		for _, segment := range strings.Split(a.Name, "/") {
			if segment == "." || segment == ".." || strings.HasPrefix(segment, ".") {
				return ErrInvalid
			}
		}
		if !slices.Contains([]string{".js", ".css", ".json", ".svg", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".woff2"}, ext) {
			return ErrInvalid
		}
		assets[a.Name] = true
		total += len(a.Data)
		if total > 8<<20 {
			return ErrInvalid
		}
	}
	prefix := "module." + module + "."
	t, err := template.New(prefix).Parse(in.Templates)
	if err != nil || !bytes.Equal(bytes.TrimSpace([]byte(t.Tree.Root.String())), nil) {
		return ErrInvalid
	}
	for _, part := range t.Templates() {
		if part.Name() != prefix && !strings.HasPrefix(part.Name(), prefix) {
			return ErrInvalid
		}
		if !validCalls(part.Tree.Root, t) {
			return ErrInvalid
		}
	}
	seen := map[string]bool{}
	for _, s := range in.Sections {
		if !routeID.MatchString(s.ID) || len(s.ID) > 48 || seen[s.ID] || !text(s.Label, 100, true) || !text(s.Description, 500, false) || s.Order < -10000 || s.Order > 10000 || !validPermissions(s.Permissions) || len(s.Views) == 0 || len(s.Views) > 32 {
			return ErrInvalid
		}
		seen[s.ID] = true
		views := map[string]bool{}
		visible := false
		for _, v := range s.Views {
			if !routeID.MatchString(v.ID) || len(v.ID) > 48 || views[v.ID] || !text(v.Label, 100, true) || !validPermissions(v.Permissions) || len(v.Permissions)+len(s.Permissions) == 0 || !strings.HasPrefix(v.Template, prefix) || t.Lookup(v.Template) == nil {
				return ErrInvalid
			}
			views[v.ID] = true
			visible = visible || !v.Hidden
		}
		if !visible {
			return ErrInvalid
		}
		for _, list := range []struct {
			paths []string
			ext   string
		}{{s.Scripts, ".js"}, {s.Styles, ".css"}} {
			if len(list.paths) > 16 {
				return ErrInvalid
			}
			for _, name := range list.paths {
				if !assets[name] || path.Ext(name) != list.ext {
					return ErrInvalid
				}
			}
		}
	}
	return nil
}

func validCalls(node parse.Node, t *template.Template) bool {
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return true
		}
		for _, child := range n.Nodes {
			if !validCalls(child, t) {
				return false
			}
		}
	case *parse.TemplateNode:
		return t.Lookup(n.Name) != nil
	case *parse.IfNode:
		return validCalls(n.List, t) && validCalls(n.ElseList, t)
	case *parse.RangeNode:
		return validCalls(n.List, t) && validCalls(n.ElseList, t)
	case *parse.WithNode:
		return validCalls(n.List, t) && validCalls(n.ElseList, t)
	}
	return true
}

func AssetURL(module, name string) string { return "/assets/modules/" + module + "/" + name }
