package adminui_test

import (
	"errors"
	"testing"

	"github.com/hoshimoe/hoshiki/adminui"
)

func contribution() *adminui.Contribution {
	return &adminui.Contribution{Templates: `{{define "module.notes.list"}}<h1>{{.SiteTitle}}</h1>{{end}}`, Assets: []adminui.Asset{{Name: "notes.js", Data: []byte(`console.log("notes")`)}, {Name: "notes.css", Data: []byte(`h1{color:red}`)}}, Sections: []adminui.Section{{ID: "notes", Label: "Notes", Permissions: []string{"notes.read"}, Scripts: []string{"notes.js"}, Styles: []string{"notes.css"}, Views: []adminui.View{{ID: "list", Label: "List", Template: "module.notes.list"}}}}}
}

func TestContributionValidationAndIsolation(t *testing.T) {
	valid := contribution()
	if err := adminui.Validate("notes", valid); err != nil {
		t.Fatal(err)
	}
	clone := adminui.Copy(valid)
	valid.Assets[0].Data[0] = 'X'
	valid.Sections[0].Permissions[0] = "other"
	valid.Sections[0].Views[0].Label = "Changed"
	if string(clone.Assets[0].Data) != `console.log("notes")` || clone.Sections[0].Permissions[0] != "notes.read" || clone.Sections[0].Views[0].Label != "List" {
		t.Fatal("contribution aliases caller data")
	}
	for name, change := range map[string]func(*adminui.Contribution){
		"cross module template": func(c *adminui.Contribution) { c.Templates = `{{define "admin-shell"}}Override{{end}}` },
		"traversal":             func(c *adminui.Contribution) { c.Assets[0].Name = "../notes.js" },
		"remote script":         func(c *adminui.Contribution) { c.Sections[0].Scripts[0] = "https://example.invalid/a.js" },
		"missing script":        func(c *adminui.Contribution) { c.Sections[0].Scripts[0] = "missing.js" },
		"active document":       func(c *adminui.Contribution) { c.Assets[0].Name = "page.html" },
		"unbounded asset":       func(c *adminui.Contribution) { c.Assets[0].Data = make([]byte, (2<<20)+1) },
		"unprotected view":      func(c *adminui.Contribution) { c.Sections[0].Permissions = nil },
		"missing template":      func(c *adminui.Contribution) { c.Sections[0].Views[0].Template = "module.notes.absent" },
		"missing partial": func(c *adminui.Contribution) {
			c.Templates = `{{define "module.notes.list"}}{{template "core.secret"}}{{end}}`
		},
		"duplicate route": func(c *adminui.Contribution) { c.Sections = append(c.Sections, c.Sections[0]) },
		"route escape":    func(c *adminui.Contribution) { c.Sections[0].ID = "notes/other" },
	} {
		t.Run(name, func(t *testing.T) {
			c := contribution()
			change(c)
			if err := adminui.Validate("notes", c); !errors.Is(err, adminui.ErrInvalid) {
				t.Fatal(err)
			}
		})
	}
}
