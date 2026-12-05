package web

import (
	"encoding/json"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduledata"
)

type genericFeatureStore struct {
	store.Repository
	moduledata.Provider
}

func TestFriendFeatureUsesGenericProviderWithoutFriendMethods(t *testing.T) {
	s, db := adminUploadFixture(t)
	provider := genericFeatureStore{Repository: db, Provider: db}
	if _, exists := any(provider).(store.FriendRepository); exists {
		t.Fatal("test accidentally exposes friend methods")
	}
	in := store.FriendInput{Name: "Generic provider friend", URL: "https://example.invalid", Visible: true}
	if _, err := db.CreateFriend(t.Context(), "owner", in, store.ID()); err != nil {
		t.Fatal(err)
	}
	handler, err := New(s.cfg, provider, s.auth)
	if err != nil {
		t.Fatal(err)
	}
	w := request(handler, "GET", "/api/v1/links", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct{ Items []store.Friend }
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Items) != 1 || result.Items[0].Name != in.Name {
		t.Fatal(w.Body.String(), err)
	}
	disabled, err := NewContextWithModules(t.Context(), s.cfg, provider, s.auth, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	w = request(disabled, "GET", "/api/v1/links", "")
	if w.Code != 404 {
		t.Fatal("disabled module route remains active", w.Code)
	}
	if _, total, err := db.ListFriends(t.Context(), 1, 20, false); err != nil || total != 1 {
		t.Fatal("disabled module lost data", total, err)
	}
}
