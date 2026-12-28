package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/permissions"
)

var (
	ErrLastRoleManager = fmt.Errorf("last role manager cannot be removed: %w", ErrConflict)
	ErrSelfDelete      = errors.New("cannot delete current signed-in member")
	ErrOwnerProtected  = errors.New("deployment-bound site owner cannot be deleted")
	ErrRestricted      = errors.New("a restricted member cannot be deleted")
)

type MemberAdminMeta struct {
	Issuer        string    `json:"issuer,omitempty"`
	Subject       string    `json:"subject,omitempty"`
	Email         string    `json:"email,omitempty"`
	EmailVerified bool      `json:"email_verified,omitempty"`
	CreatedAt     time.Time `json:"created_at,omitempty"`
	PostCount     int       `json:"post_count"`
	CommentCount  int       `json:"comment_count"`
	Restricted    bool      `json:"restricted,omitempty"`
}

type MemberDeleteResult struct {
	ID               string `json:"id"`
	TransferredTo    string `json:"transferred_to,omitempty"`
	EntriesAffected  int64  `json:"entries_affected"`
	CommentsAffected int64  `json:"comments_affected"`
	MediaAffected    int64  `json:"media_affected"`
}

// MemberManagementRepository is an optional extension supplying admin-only
// member metadata and transactional member deletion.
type MemberManagementRepository interface {
	MemberMetadata(ctx context.Context, memberIDs []string) (map[string]MemberAdminMeta, error)
	DeleteMember(ctx context.Context, actor, targetID, transferToID, key string, owner, targetIsOwner bool) (MemberDeleteResult, error)
}

const (
	PermissionAdminAccess      = "admin.access"
	PermissionEntriesCreate    = "entries.create"
	PermissionEntriesEditOwn   = "entries.edit_own"
	PermissionEntriesEditAll   = "entries.edit_all"
	PermissionEntriesPublish   = "entries.publish"
	PermissionCommentsCreate   = "comments.create"
	PermissionCommentsReply    = "comments.reply"
	PermissionCommentsModerate = "comments.moderate"
	PermissionMembersRestrict  = "members.restrict"
	PermissionMediaManage      = "media.manage"
	PermissionEmotesManage     = "emotes.manage"
	PermissionLinksManage      = "links.manage"
	PermissionSettingsManage   = "settings.manage"
	PermissionRolesManage      = "roles.manage"
	PermissionDataExport       = "data.export"
)

var permissionCatalog = []string{
	PermissionAdminAccess, PermissionEntriesCreate, PermissionEntriesEditOwn,
	PermissionEntriesEditAll, PermissionEntriesPublish, PermissionCommentsCreate,
	PermissionCommentsReply, PermissionCommentsModerate, PermissionMembersRestrict,
	PermissionMediaManage, PermissionEmotesManage, PermissionLinksManage,
	PermissionSettingsManage, PermissionRolesManage, PermissionDataExport,
}

func PermissionCatalog() []string { return slices.Clone(permissionCatalog) }

type AccessRole struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
}

type AccessPolicy struct {
	Revision       int64        `json:"revision"`
	Roles          []AccessRole `json:"roles"`
	DefaultRoleIDs []string     `json:"default_role_ids"`
}

type MemberAccess struct {
	Member         Member   `json:"member"`
	Revision       int64    `json:"revision"`
	PolicyRevision int64    `json:"policy_revision"`
	RoleIDs        []string `json:"role_ids"`
	Permissions    []string `json:"permissions"`
}

func (a MemberAccess) Has(permission string) bool { return slices.Contains(a.Permissions, permission) }

// AccessRepository is an optional authority over dynamic site roles. Only
// callers that have verified an independent owner binding may pass owner=true.
type AccessRepository interface {
	AccessPolicy(context.Context) (AccessPolicy, error)
	SetAccessPolicy(ctx context.Context, actor string, expectedRevision int64, roles []AccessRole, defaultRoleIDs []string, key string, owner bool) (AccessPolicy, error)
	MemberAccess(ctx context.Context, memberID string) (MemberAccess, error)
	SetMemberRoles(ctx context.Context, actor, memberID string, expectedRevision int64, roleIDs []string, key string, owner bool) (MemberAccess, error)
	ListMembers(ctx context.Context, page, limit int, query, role string) ([]MemberAccess, int, error)
}

func DefaultAccessPolicy() AccessPolicy {
	return AccessPolicy{Revision: 1, Roles: []AccessRole{
		{ID: "admin", Name: "管理員", Permissions: PermissionCatalog()},
		{ID: "moderator", Name: "版主", Permissions: []string{PermissionAdminAccess, PermissionCommentsCreate, PermissionCommentsReply, PermissionCommentsModerate, PermissionMembersRestrict}},
		{ID: "member", Name: "一般成員", Permissions: []string{PermissionCommentsCreate, PermissionCommentsReply}},
		{ID: "none", Name: "無權限", Permissions: []string{}},
	}, DefaultRoleIDs: []string{"member"}}
}

const maxAccessRoles = 128
const maxAccessPermissions = 1024

type accessRoles map[string]AccessRole

func (p AccessPolicy) index() accessRoles {
	roles := make(accessRoles, len(p.Roles))
	for _, role := range p.Roles {
		roles[role.ID] = role
	}
	return roles
}

func (roles accessRoles) grants(ids []string) []string {
	seen := make(map[string]bool)
	for _, id := range ids {
		for _, permission := range roles[id].Permissions {
			seen[permission] = true
		}
	}
	result := make([]string, 0, len(seen))
	for permission := range seen {
		result = append(result, permission)
	}
	slices.Sort(result)
	return result
}

func (roles accessRoles) permissions(ids []string, catalogs ...[]string) []string {
	grants := roles.grants(ids)
	catalog := permissionCatalog
	if len(catalogs) != 0 {
		catalog = catalogs[0]
	}
	result := make([]string, 0, len(grants))
	for _, permission := range catalog {
		if slices.Contains(grants, permission) {
			result = append(result, permission)
		}
	}
	return result
}

func roleManager(permissions []string) bool {
	return slices.Contains(permissions, PermissionAdminAccess) && slices.Contains(permissions, PermissionRolesManage)
}

func permissionSubset(want, have []string) bool {
	for _, permission := range want {
		if !slices.Contains(have, permission) {
			return false
		}
	}
	return true
}

func normalizeAccessText(value string, max int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= max &&
		strings.TrimSpace(value) == value && strings.IndexFunc(value, unicode.IsControl) < 0
}

func (roles accessRoles) normalizeIDs(ids []string) ([]string, error) {
	if len(ids) > maxAccessRoles {
		return nil, ErrInvalid
	}
	result := append([]string{}, ids...)
	slices.Sort(result)
	for index, id := range result {
		if _, exists := roles[id]; !exists || (index > 0 && result[index-1] == id) {
			return nil, ErrInvalid
		}
	}
	return result, nil
}

func normalizeAccessPolicy(input AccessPolicy) (AccessPolicy, error) {
	if input.Revision < 1 || len(input.Roles) == 0 || len(input.Roles) > maxAccessRoles {
		return AccessPolicy{}, ErrInvalid
	}
	policy := AccessPolicy{Revision: input.Revision, Roles: make([]AccessRole, 0, len(input.Roles))}
	allPermissions := []string{}
	seen := make(map[string]bool, len(input.Roles))
	for _, role := range input.Roles {
		if !normalizeAccessText(role.ID, 64) || !normalizeAccessText(role.Name, 128) || seen[role.ID] || len(role.Permissions) > maxAccessPermissions {
			return AccessPolicy{}, ErrInvalid
		}
		seen[role.ID] = true
		role.Permissions = append([]string{}, role.Permissions...)
		slices.Sort(role.Permissions)
		if len(slices.Compact(slices.Clone(role.Permissions))) != len(role.Permissions) {
			return AccessPolicy{}, ErrInvalid
		}
		for _, permission := range role.Permissions {
			if !permissions.ValidID(permission) {
				return AccessPolicy{}, ErrInvalid
			}
		}
		allPermissions = append(allPermissions, role.Permissions...)
		policy.Roles = append(policy.Roles, role)
	}
	if !roleManager(allPermissions) {
		return AccessPolicy{}, ErrInvalid
	}
	slices.SortFunc(policy.Roles, func(a, b AccessRole) int { return strings.Compare(a.ID, b.ID) })
	roles := policy.index()
	defaults, err := roles.normalizeIDs(input.DefaultRoleIDs)
	if err != nil {
		return AccessPolicy{}, err
	}
	policy.DefaultRoleIDs = defaults
	return policy, nil
}

// Dormant grants can remain on their existing role, but cannot be copied to a
// new role or newly added while the defining module is absent.
func validNewPermissionGrants(before, after accessRoles, active []string) bool {
	for id, role := range after {
		for _, permission := range role.Permissions {
			if !slices.Contains(active, permission) && !slices.Contains(before[id].Permissions, permission) {
				return false
			}
		}
	}
	return true
}
