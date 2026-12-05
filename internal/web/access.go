package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/permissions"
)

func (s *Server) checkMediaPermission(ctx context.Context, identity *auth.Identity, ids []string) error {
	if permitted(identity, "media.manage") {
		return nil
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		media, err := s.db.Media(ctx, id)
		if err != nil {
			return err
		}
		if media.CreatedBy == identity.MemberID {
			continue
		}
		public, err := s.db.MediaPublic(ctx, id)
		if err != nil {
			return err
		}
		if !public {
			return store.ErrForbidden
		}
	}
	return nil
}

func permitted(identity *auth.Identity, permission string) bool {
	if identity == nil {
		return false
	}
	for _, value := range identity.Permissions {
		if value == permission {
			return true
		}
	}
	return false
}

func adminPageSize(r *http.Request, fallback int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n < 1 || n > 100 {
		return fallback
	}
	return n
}

func (s *Server) accessPolicy(w http.ResponseWriter, r *http.Request) {
	i := s.requirePermission(w, r, "roles.manage", r.Method == http.MethodPut)
	if i == nil {
		return
	}
	repo, ok := s.db.(store.AccessRepository)
	if !ok {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	if r.Method == http.MethodPut {
		var body store.AccessPolicy
		if err := decode(r, &body); err != nil {
			s.failure(w, r, err)
			return
		}
		if body.DefaultRoleIDs == nil {
			s.failure(w, r, store.ErrInvalid)
			return
		}
		policy, err := repo.SetAccessPolicy(r.Context(), i.MemberID, body.Revision, body.Roles, body.DefaultRoleIDs, r.Header.Get("Idempotency-Key"), i.IsAdmin)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, policy)
		return
	}
	policy, err := repo.AccessPolicy(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	definitions, ids := s.permissionCatalog()
	inactive := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	for _, role := range policy.Roles {
		for _, id := range role.Permissions {
			if !seen[id] {
				inactive = append(inactive, id)
				seen[id] = true
			}
		}
	}
	jsonResponse(w, 200, map[string]any{"policy": policy, "permissions": ids, "permission_definitions": definitions, "inactive_permissions": inactive})
}

func (s *Server) permissionCatalog() ([]permissions.Definition, []string) {
	if provider, ok := s.db.(permissions.Provider); ok {
		definitions := provider.PermissionCatalog()
		ids := make([]string, len(definitions))
		for i, p := range definitions {
			ids[i] = p.ID
		}
		return definitions, ids
	}
	return nil, store.PermissionCatalog()
}

func (s *Server) accessMembers(w http.ResponseWriter, r *http.Request) {
	i := s.requirePermission(w, r, "roles.manage", r.Method == http.MethodPut)
	if i == nil {
		return
	}
	repo, ok := s.db.(store.AccessRepository)
	if !ok {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	if r.Method == http.MethodPut {
		var body struct {
			Revision int64    `json:"revision"`
			RoleIDs  []string `json:"role_ids"`
		}
		if err := decode(r, &body); err != nil {
			s.failure(w, r, err)
			return
		}
		if body.RoleIDs == nil {
			s.failure(w, r, store.ErrInvalid)
			return
		}
		member, err := repo.SetMemberRoles(r.Context(), i.MemberID, r.PathValue("id"), body.Revision, body.RoleIDs, r.Header.Get("Idempotency-Key"), i.IsAdmin)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, member)
		return
	}
	page, limit := pageNumber(r), adminPageSize(r, 20)
	items, total, err := repo.ListMembers(r.Context(), page, limit, strings.TrimSpace(r.URL.Query().Get("q")), r.URL.Query().Get("role"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	listed := make([]adminMemberAccess, len(items))
	for index, item := range items {
		owner, err := s.siteOwner(r.Context(), item.Member)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		listed[index] = adminMemberAccess{MemberAccess: item, Owner: owner}
	}
	jsonResponse(w, 200, map[string]any{"items": listed, "total": total, "page": page, "page_size": limit})
}

// adminMemberAccess marks the members the deployment binds as site owners:
// they keep every permission whatever role groups they are in.
type adminMemberAccess struct {
	store.MemberAccess
	Owner bool `json:"owner,omitempty"`
}

// siteOwner reports whether the deployment configuration, or the one-time
// setup binding, makes a member a site owner.
func (s *Server) siteOwner(ctx context.Context, member store.Member) (bool, error) {
	if auth.IsAdministrator(s.cfg.Admins, member.Issuer, member.Subject) {
		return true, nil
	}
	return auth.IsSetupAdministratorWithStore(ctx, s.db, s.cfg, member.Issuer, member.Subject)
}

func (s *Server) requirePermission(w http.ResponseWriter, r *http.Request, permission string, write bool) *auth.Identity {
	identity := s.identity(w, r, false, write)
	if identity != nil && !permitted(identity, permission) {
		s.fail(w, r, http.StatusForbidden, "forbidden")
		return nil
	}
	return identity
}

func backendAllowed(identity *auth.Identity, permission string) bool {
	if permission == "entries" {
		return permitted(identity, "entries.create") || permitted(identity, "entries.edit_own") || permitted(identity, "entries.edit_all")
	}
	return permitted(identity, permission)
}

func (s *Server) entryIdentity(w http.ResponseWriter, r *http.Request, write bool) *auth.Identity {
	i := s.identity(w, r, false, write)
	if i == nil {
		return nil
	}
	id := r.PathValue("id")
	if id == "" {
		if permitted(i, "entries.create") {
			return i
		}
	} else {
		entry, err := s.db.Entry(r.Context(), id, false)
		if err != nil {
			s.failure(w, r, err)
			return nil
		}
		if permitted(i, "entries.edit_all") || entry.AuthorID == i.MemberID && (permitted(i, "entries.edit_own") || (!write || r.PathValue("action") == "publish") && permitted(i, "entries.create")) {
			return i
		}
	}
	s.fail(w, r, http.StatusForbidden, "forbidden")
	return nil
}
