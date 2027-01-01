// Package storage exposes site persistence operations and SQL backends.
package storage

import (
	"context"
	"database/sql"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/permissions"
)

type ActionResult = store.ActionResult
type AuthorEntryRepository = store.AuthorEntryRepository
type AutosaveEntryRepository = store.AutosaveEntryRepository
type AdminEntryCounts = store.AdminEntryCounts
type AdminEntryTallyRepository = store.AdminEntryTallyRepository
type AdminQueryRepository = store.AdminQueryRepository
type AdminCommentOptions = store.AdminCommentOptions
type AdminMediaOptions = store.AdminMediaOptions
type AccessPolicy = store.AccessPolicy
type AccessRepository = store.AccessRepository
type AccessRole = store.AccessRole
type PermissionDefinition = permissions.Definition
type PermissionProvider = permissions.Provider
type CategoryRepository = store.CategoryRepository
type CategoryManagementRepository = store.CategoryManagementRepository
type EntryDeletionRepository = store.EntryDeletionRepository
type Alias = store.Alias
type AvatarPreferences = store.AvatarPreferences
type AvatarTokenRepository = store.AvatarTokenRepository
type Comment = store.Comment
type CommentAccess = store.CommentAccess
type CommentBodyPart = store.CommentBodyPart
type CommentEmote = store.CommentEmote
type CommentInput = store.CommentInput
type CommentPolicy = store.CommentPolicy
type CommentPurgeRepository = store.CommentPurgeRepository
type Emote = store.Emote
type EmotePackInfo = store.EmotePackInfo
type EmotePackRepository = store.EmotePackRepository
type Entry = store.Entry
type EntryInput = store.EntryInput
type EntryTranslation = store.EntryTranslation
type ExportMember = store.ExportMember
type Friend = store.Friend
type FriendInput = store.FriendInput
type FriendList = store.FriendList
type FriendListOptions = store.FriendListOptions
type FriendRepository = store.FriendRepository
type ImportReport = store.ImportReport
type LegacyCommentEmoteReport = store.LegacyCommentEmoteReport
type ListOptions = store.ListOptions
type Media = store.Media
type MediaDeletionRepository = store.MediaDeletionRepository
type MediaGroup = store.MediaGroup
type MediaGroupRepository = store.MediaGroupRepository
type MediaInUseError = store.MediaInUseError
type MediaMissingError = store.MediaMissingError
type MediaUsage = store.MediaUsage
type Member = store.Member
type MemberAccess = store.MemberAccess
type MemberAdminMeta = store.MemberAdminMeta
type MemberDeleteResult = store.MemberDeleteResult
type MemberManagementRepository = store.MemberManagementRepository
type NotificationJob = store.NotificationJob
type NotificationPreferences = store.NotificationPreferences
type Notice = store.Notice
type NoticeInput = store.NoticeInput
type NoticeRepository = store.NoticeRepository
type VerifiedEmailRepository = store.VerifiedEmailRepository
type ReadingPolicy = store.ReadingPolicy
type ReadingPolicyPatch = store.ReadingPolicyPatch
type Repository = store.Repository
type PublicAuthor = store.PublicAuthor
type AdminAuthor = store.AdminAuthor
type PublicMemberProfile = store.PublicMemberProfile
type PublicMemberComment = store.PublicMemberComment
type ProfilePreferences = store.ProfilePreferences
type ProfilePreferencesInput = store.ProfilePreferencesInput
type PublicProfileRepository = store.PublicProfileRepository
type PublicSearchRepository = store.PublicSearchRepository
type PublicSearchEntry = store.PublicSearchEntry
type Restriction = store.Restriction
type Revision = store.Revision
type RevisionRepository = store.RevisionRepository
type RevisionSummary = store.RevisionSummary
type ScheduledEntryRepository = store.ScheduledEntryRepository
type SecurityPolicy = store.SecurityPolicy
type SecurityPolicyPatch = store.SecurityPolicyPatch
type SiteLayout = store.SiteLayout
type SiteLayoutLink = store.SiteLayoutLink
type SiteLayoutTranslation = store.SiteLayoutTranslation
type SiteLayoutRepository = store.SiteLayoutRepository
type Snapshot = store.Snapshot
type Taxonomy = store.Taxonomy

type SQL = store.Store

const (
	PermissionAdminAccess      = store.PermissionAdminAccess
	PermissionEntriesCreate    = store.PermissionEntriesCreate
	PermissionEntriesEditOwn   = store.PermissionEntriesEditOwn
	PermissionEntriesEditAll   = store.PermissionEntriesEditAll
	PermissionEntriesPublish   = store.PermissionEntriesPublish
	PermissionCommentsCreate   = store.PermissionCommentsCreate
	PermissionCommentsReply    = store.PermissionCommentsReply
	PermissionCommentsModerate = store.PermissionCommentsModerate
	PermissionMembersRestrict  = store.PermissionMembersRestrict
	PermissionMediaManage      = store.PermissionMediaManage
	PermissionEmotesManage     = store.PermissionEmotesManage
	PermissionLinksManage      = store.PermissionLinksManage
	PermissionSettingsManage   = store.PermissionSettingsManage
	PermissionRolesManage      = store.PermissionRolesManage
	PermissionDataExport       = store.PermissionDataExport
)

// ListStatusActive is a ListOptions.Status filter that matches every entry
// status except "trash". Custom repositories must support it in ListEntries and
// ListEntriesByAuthor.
const ListStatusActive = store.ListStatusActive

func DefaultAccessPolicy() AccessPolicy                  { return store.DefaultAccessPolicy() }
func PermissionCatalog() []string                        { return store.PermissionCatalog() }
func DefaultSiteLayout() SiteLayout                      { return store.DefaultSiteLayout() }
func DefaultHeroLinks(searchURL string) []SiteLayoutLink { return store.DefaultHeroLinks(searchURL) }

// WrapSQL adapts an existing connection pool without taking ownership of it.
func WrapSQL(db *sql.DB, driver string) *SQL { return store.WrapSQL(db, driver) }

// BindSQL joins an externally owned transaction using savepoints. The caller
// alone commits the outer transaction. Writes require READ COMMITTED or an
// isolation level for which the caller retries serialization failures.
// ExportSnapshot may hold a shared site lock until the outer transaction ends.
// Read-only PostgreSQL exports require REPEATABLE READ or SERIALIZABLE.
// SQLite exports require PRAGMA read_uncommitted=OFF.
// This free function has no source catalog: call ConfigurePermissions on its
// result for custom permissions, or use configuredStore.WithTx(tx) to inherit it.
func BindSQL(tx *sql.Tx, driver string) *SQL { return store.BindSQL(tx, driver) }

func OpenSQLite(path string) (*SQL, error)     { return store.Open(path) }
func OpenSQL(driver, dsn string) (*SQL, error) { return store.OpenSQL(driver, dsn) }

func OpenSQLContext(ctx context.Context, driver, dsn string) (*SQL, error) {
	return store.OpenSQLContext(ctx, driver, dsn)
}

var ErrConflict = store.ErrConflict
var ErrForbidden = store.ErrForbidden
var ErrInvalid = store.ErrInvalid
var ErrLastRoleManager = store.ErrLastRoleManager
var ErrNotFound = store.ErrNotFound
var ErrNotificationsUnavailable = store.ErrNotificationsUnavailable
var ErrOwnerProtected = store.ErrOwnerProtected
var ErrRestricted = store.ErrRestricted
var ErrRateLimited = store.ErrRateLimited
var ErrSelfDelete = store.ErrSelfDelete
