package web

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDataModuleCatalogRequiresSettingsAndNeverExposesDocuments(t *testing.T) {
	a := newAdminSite(t)
	for _, session := range []string{"", "reader", "writer", "moderator", "linker"} {
		w := a.get(session, "/api/v1/admin/modules")
		if w.Code == 200 {
			t.Fatalf("%s could read admin module catalog", session)
		}
	}
	w := a.get("owner", "/api/v1/admin/modules")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Items []struct {
			ID   string
			Data struct {
				Version     int
				Collections []struct{ Name string }
			}
		}
		Storage string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Storage != "moduledata.v1" || len(result.Items) != 4 || result.Items[0].ID != "circle" || result.Items[0].Data.Version != 1 || result.Items[1].ID != "friends" || result.Items[1].Data.Version != 1 || result.Items[1].Data.Collections[0].Name != "links" || result.Items[2].ID != "linkapply" || result.Items[2].Data.Version != 1 || result.Items[3].ID != "notices" || result.Items[3].Data.Version != 1 || result.Items[3].Data.Collections[0].Name != "items" {
		t.Fatal(w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"records"`) || strings.Contains(w.Body.String(), `"mutations"`) {
		t.Fatal("raw module data exposed")
	}
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("admin catalog publicly cached")
	}
}
