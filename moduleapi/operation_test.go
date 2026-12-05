package moduleapi_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
)

func TestAccessRequiresHostIdentityAndEveryDeclaredBoundary(t *testing.T) {
	access := moduleapi.Access{Admin: true, Permission: "links.manage"}
	for _, test := range []struct {
		principal moduleapi.Principal
		want      error
	}{
		{moduleapi.Principal{}, moduleapi.ErrUnauthenticated},
		{moduleapi.Principal{Owner: true}, moduleapi.ErrUnauthenticated},
		{moduleapi.Principal{MemberID: "one", Permissions: []string{"links.manage"}}, moduleapi.ErrForbidden},
		{moduleapi.Principal{MemberID: "one", CanAdmin: true}, moduleapi.ErrForbidden},
		{moduleapi.Principal{MemberID: "one", CanAdmin: true, Permissions: []string{"links.manage"}}, nil},
		{moduleapi.Principal{MemberID: "owner", CanAdmin: true, Owner: true}, nil},
	} {
		if got := access.Check(test.principal); !errors.Is(got, test.want) {
			t.Fatal(test, got)
		}
	}
	if err := (moduleapi.Access{Public: true, Admin: true}).Check(moduleapi.Principal{}); !errors.Is(err, moduleapi.ErrForbidden) {
		t.Fatal("malformed public access widened permissions", err)
	}
}

func TestOperationJSONBoundary(t *testing.T) {
	for _, raw := range []string{`{"name":"ok","unknown":1}`, `{} {}`, `not-json`, string([]byte{'"', 0xff, '"'}), `"` + strings.Repeat("x", moduledata.MaxDataBytes) + `"`} {
		var value struct{ Name string }
		if err := moduleapi.Decode(json.RawMessage(raw), &value); !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatal("invalid input accepted", err)
		}
	}
	var value struct{ Name string }
	if err := moduleapi.Decode(json.RawMessage(`{"name":"ok"}`), &value); err != nil || value.Name != "ok" {
		t.Fatal(value, err)
	}
	if _, err := moduleapi.Result(make(chan int)); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatal(err)
	}
}
