package modules_test

import (
	"testing"

	"github.com/hoshimoe/hoshiki/adminui"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/permissions"
)

func TestRegisteredAdministrationAndPermissionsAreIsolated(t *testing.T) {
	entry := registration("notes")
	entry.Manifest.Permissions = []permissions.Definition{{ID: "notes.read", Title: "Read notes"}}
	entry.Admin = &adminui.Contribution{Templates: `{{define "module.notes.list"}}Notes{{end}}`, Assets: []adminui.Asset{{Name: "notes.js", Data: []byte("original")}}, Sections: []adminui.Section{{ID: "notes", Label: "Notes", Permissions: []string{"notes.read"}, Views: []adminui.View{{ID: "list", Label: "List", Template: "module.notes.list"}}, Scripts: []string{"notes.js"}}}}
	r, err := modules.New(entry)
	if err != nil {
		t.Fatal(err)
	}
	entry.Manifest.Permissions[0].Title = "changed"
	entry.Admin.Assets[0].Data[0] = 'X'
	entry.Admin.Sections[0].Label = "changed"
	copy := r.Administration()
	copy["notes"].Assets[0].Data[0] = 'Y'
	if r.Permissions()[0].Title != "Read notes" || r.Administration()["notes"].Sections[0].Label != "Notes" || string(r.Administration()["notes"].Assets[0].Data) != "original" {
		t.Fatal("registry aliases callers")
	}
	for _, id := range []string{"settings.manage", "notes.read"} {
		bad := registration("notes")
		bad.Manifest.Permissions = []permissions.Definition{{ID: id, Title: "One"}, {ID: id, Title: "Duplicate"}}
		if _, err := modules.New(bad); err == nil {
			t.Fatal("invalid permission ownership/duplicate accepted", id)
		}
	}
	for _, section := range []string{"settings", "notes"} {
		first := registration("first")
		first.Admin = adminui.Copy(r.Administration()["notes"])
		first.Admin.Templates = `{{define "module.first.list"}}First{{end}}`
		first.Admin.Sections[0].Views[0].Template = "module.first.list"
		first.Admin.Sections[0].ID = section
		second := registration("second")
		second.Admin = adminui.Copy(first.Admin)
		second.Admin.Templates = `{{define "module.second.list"}}Second{{end}}`
		second.Admin.Sections[0].Views[0].Template = "module.second.list"
		if _, err := modules.New(first, second); err == nil {
			t.Fatal("core/duplicate section accepted", section)
		}
	}
}
