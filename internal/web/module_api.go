package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

func (s *Server) SetModuleRuntime(runtime *modules.Runtime) {
	s.moduleRuntime = runtime
	if runtime != nil {
		s.SetDataModules(runtime.Manifests())
	}
}

func modulePrincipal(identity *auth.Identity) moduleapi.Principal {
	if identity == nil {
		return moduleapi.Principal{}
	}
	return moduleapi.Principal{MemberID: identity.MemberID, DisplayName: identity.DisplayName, Permissions: append([]string(nil), identity.Permissions...), CanAdmin: identity.CanAdmin, Owner: identity.IsAdmin}
}

func (s *Server) moduleIdentity(w http.ResponseWriter, r *http.Request, access moduleapi.Access, write bool) (moduleapi.Principal, bool) {
	if access.Public {
		return moduleapi.Principal{}, true
	}
	identity := s.identity(w, r, access.Admin, write)
	if identity == nil {
		return moduleapi.Principal{}, false
	}
	principal := modulePrincipal(identity)
	if err := access.Check(principal); err != nil {
		s.moduleFailure(w, r, err)
		return principal, false
	}
	return principal, true
}

func moduleQuery(values url.Values, allowed ...string) bool {
	for name, items := range values {
		found := false
		for _, key := range allowed {
			if name == key {
				found = true
			}
		}
		if !found || len(items) != 1 {
			return false
		}
	}
	return true
}

func (s *Server) moduleOperation(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("module"), r.PathValue("operation")
	typedNotices := s.moduleRuntime == nil && id == notices.ModuleID && s.noticesRepo != nil
	if s.moduleRuntime == nil && !typedNotices {
		s.fail(w, r, 404, "not_found")
		return
	}
	var op moduleapi.Descriptor
	if typedNotices {
		var ok bool
		op, ok = typedNoticeOperation(name)
		if !ok {
			s.moduleFailure(w, r, moduledata.ErrNotFound)
			return
		}
	} else {
		var err error
		op, err = s.moduleRuntime.Operation(id, name)
		if err != nil {
			s.moduleFailure(w, r, err)
			return
		}
	}
	principal, ok := s.moduleIdentity(w, r, op.Access, op.Kind == moduleapi.Command && r.Method == http.MethodPost)
	if !ok {
		return
	}
	expected := http.MethodGet
	if op.Kind == moduleapi.Command {
		expected = http.MethodPost
	}
	if r.Method != expected && !(expected == http.MethodGet && r.Method == http.MethodHead) {
		w.Header().Set("Allow", expected)
		s.fail(w, r, 405, "method_not_allowed")
		return
	}
	var input json.RawMessage
	if expected == http.MethodGet {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || !moduleQuery(query, "input") || r.ContentLength != 0 {
			s.fail(w, r, 422, "invalid_input")
			return
		}
		input = json.RawMessage(query.Get("input"))
		if len(input) > 8192 {
			s.fail(w, r, 422, "invalid_input")
			return
		}
	} else {
		if r.URL.RawQuery != "" {
			s.fail(w, r, 422, "invalid_input")
			return
		}
		var body struct {
			Input json.RawMessage `json:"input"`
		}
		if err := decode(r, &body); err != nil {
			s.failure(w, r, err)
			return
		}
		input = body.Input
	}
	var result json.RawMessage
	var err error
	if typedNotices {
		result, err = s.callTypedNoticeOperation(r.Context(), name, principal, input, r.Header.Get("Idempotency-Key"))
	} else {
		result, err = s.moduleRuntime.Call(r.Context(), id, name, principal, input, r.Header.Get("Idempotency-Key"))
	}
	if err != nil {
		s.moduleFailure(w, r, err)
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"api_version": moduleapi.Version, "module": id, "operation": name, "result": result})
}

func (s *Server) moduleCatalog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("module")
	typedNotices := s.moduleRuntime == nil && id == notices.ModuleID && s.noticesRepo != nil
	if s.moduleRuntime == nil && !typedNotices {
		s.fail(w, r, 404, "not_found")
		return
	}
	if r.URL.RawQuery != "" {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	identity, err := s.currentIdentity(r, true)
	if errors.Is(err, auth.ErrUnauthenticated) {
		identity = nil
		err = nil
	}
	if err != nil {
		s.fail(w, r, 503, "identity_unavailable")
		return
	}
	if typedNotices {
		jsonResponse(w, 200, s.typedNoticeCatalog(modulePrincipal(identity)))
		return
	}
	for _, item := range s.moduleRuntime.Catalog(modulePrincipal(identity)) {
		if item.ID == id {
			jsonResponse(w, 200, map[string]any{"api_version": moduleapi.Version, "id": item.ID, "name": item.Name, "version": item.Version, "operations": item.Operations, "events": item.Events})
			return
		}
	}
	s.fail(w, r, 404, "not_found")
}

func (s *Server) moduleEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("module")
	if s.moduleRuntime == nil {
		if id == notices.ModuleID && s.noticesRepo != nil {
			if _, ok := s.moduleIdentity(w, r, typedNoticeEventsAccess, false); !ok {
				return
			}
			s.moduleFailure(w, r, moduleapi.ErrUnsupported)
			return
		}
		s.fail(w, r, 404, "not_found")
		return
	}
	access, err := s.moduleRuntime.EventsAccess(id)
	if err != nil {
		s.moduleFailure(w, r, err)
		return
	}
	principal, ok := s.moduleIdentity(w, r, access, false)
	if !ok {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || !moduleQuery(query, "after", "limit") {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	after := int64(0)
	limit := 50
	if raw, ok := query["after"]; ok {
		after, err = strconv.ParseInt(raw[0], 10, 64)
		if err != nil || after < 0 {
			s.fail(w, r, 422, "invalid_input")
			return
		}
	}
	if raw, ok := query["limit"]; ok {
		limit, err = strconv.Atoi(raw[0])
		if err != nil || limit < 1 || limit > 100 {
			s.fail(w, r, 422, "invalid_input")
			return
		}
	}
	page, err := s.moduleRuntime.Events(r.Context(), id, principal, after, limit)
	if err != nil {
		s.moduleFailure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"api_version": moduleapi.Version, "items": page.Items, "next": page.Next})
}

func (s *Server) moduleFailure(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, moduleapi.ErrUnauthenticated):
		s.fail(w, r, 401, "unauthorized")
	case errors.Is(err, moduleapi.ErrForbidden):
		s.fail(w, r, 403, "forbidden")
	case errors.Is(err, moduledata.ErrInvalid):
		s.fail(w, r, 422, "invalid_input")
	case errors.Is(err, moduledata.ErrConflict):
		s.fail(w, r, 409, "revision_conflict")
	case errors.Is(err, moduledata.ErrNotFound):
		s.fail(w, r, 404, "not_found")
	case errors.Is(err, moduleapi.ErrClosed):
		s.fail(w, r, 503, "module_unavailable")
	case errors.Is(err, moduleapi.ErrUnsupported):
		s.fail(w, r, 503, "module_capability_unavailable")
	case errors.Is(err, moduledata.ErrNotReady):
		s.fail(w, r, 503, "module_not_ready")
	default:
		s.failure(w, r, err)
	}
}

func (s *Server) modulePublicReadRequest(r *http.Request) bool {
	if publicReadRequest(r) {
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 6 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "modules" || parts[4] != "operations" {
		return false
	}
	if s.moduleRuntime == nil {
		if parts[3] == notices.ModuleID && s.noticesRepo != nil {
			op, ok := typedNoticeOperation(parts[5])
			return ok && op.Kind == moduleapi.Query && op.Access.Public
		}
		return false
	}
	op, err := s.moduleRuntime.Operation(parts[3], parts[5])
	return err == nil && op.Kind == moduleapi.Query && op.Access.Public
}
