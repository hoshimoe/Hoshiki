// Code in this interface describes site operations, independent of persistence.
package store

import (
	"context"
	"time"

	"github.com/hoshimoe/hoshiki/authstate"
)

// Repository preserves each operation's transactional and idempotency semantics.
// ExportSnapshot must observe one consistent database snapshot.
type Repository interface {
	authstate.Store
	LegacyNotice(context.Context) (string, error)
	PublicArchive(ctx context.Context, filters ListOptions, sortBy, direction string) ([]Entry, error)
	AvatarPreferences(ctx context.Context, memberID string) (AvatarPreferences, error)
	SetAvatarPreferences(ctx context.Context, memberID string, enabled bool, key string) (AvatarPreferences, error)
	CommentPolicy(ctx context.Context) (CommentPolicy, error)
	SetCommentPolicy(ctx context.Context, actor string, p CommentPolicy) error
	AddComment(ctx context.Context, actor string, in CommentInput, key string) (Comment, error)
	ListComments(ctx context.Context, entryID, memberID string, admin bool, page, limit int) ([]Comment, int, error)
	ListCommentsOrdered(ctx context.Context, entryID, memberID string, admin bool, page, limit int, requestedOrder string) ([]Comment, int, error)
	PublicCommentSnapshot(ctx context.Context, entryID, memberID, order string) ([]Comment, error)
	Comment(ctx context.Context, id string) (Comment, error)
	ChangeComment(ctx context.Context, actor, id string, expected int64, status, key string, admin bool) (Comment, error)
	ModerateComments(ctx context.Context, actor string, ids []string, status string) ([]ActionResult, error)
	RestrictMember(ctx context.Context, actor, memberID, reason string, until time.Time) error
	RestrictMemberAndHide(ctx context.Context, actor, memberID, reason string, until time.Time, hide bool) (int, error)
	UnrestrictMember(ctx context.Context, actor, memberID string) error
	AddMedia(ctx context.Context, actor string, m Media) error
	SaveMedia(ctx context.Context, actor string, m Media, key string) (Media, error)
	Media(ctx context.Context, id string) (Media, error)
	MediaByLegacyID(ctx context.Context, legacyID string) (Media, error)
	MediaByLegacyPath(ctx context.Context, path string) (Media, error)
	MediaPublic(ctx context.Context, id string) (bool, error)
	ListMedia(ctx context.Context, page, limit int) ([]Media, int, error)
	SetEmotePackName(ctx context.Context, actor string, site bool, name, key string) (string, error)
	EmotePack(ctx context.Context, actor string, site bool, page, limit int) (string, []Emote, int, error)
	Emote(ctx context.Context, id string) (Emote, error)
	AddEmote(ctx context.Context, actor string, siteOwned bool, label string, media Media, key string) (Emote, error)
	DeleteEmote(ctx context.Context, actor, id, key string, admin bool) error
	ListEmotes(ctx context.Context, actor string, admin bool, page, limit int) ([]Emote, int, error)
	RenderEmoteParts(ctx context.Context, body string) ([]CommentBodyPart, error)
	AllTaxonomies(ctx context.Context) ([]Taxonomy, error)
	CreateEntry(ctx context.Context, actor string, in EntryInput, key string) (Entry, error)
	SaveEntry(ctx context.Context, actor, id string, expected int64, in EntryInput, key string) (Entry, error)
	PublishEntry(ctx context.Context, actor, id string, expected int64, key string) (Entry, error)
	SetEntryState(ctx context.Context, actor, id string, expected int64, state, key string) (Entry, error)
	RestoreRevision(ctx context.Context, actor, id, revisionID string, expected int64, key string) (Entry, error)
	Entry(ctx context.Context, id string, public bool) (Entry, error)
	FindEntry(ctx context.Context, path string, public bool) (Entry, error)
	ListEntries(ctx context.Context, o ListOptions) ([]Entry, int, error)
	PublicSitemap(ctx context.Context) ([]Entry, error)
	Revisions(ctx context.Context, id string) ([]Revision, error)
	Taxonomies(ctx context.Context) ([]Taxonomy, error)
	HomepagePageSize(ctx context.Context, fallback int) (int, error)
	SetHomepagePageSize(ctx context.Context, actor string, size int, key string) error
	ImportSnapshot(ctx context.Context, snapshot Snapshot) (ImportReport, error)
	Aliases(ctx context.Context) ([]Alias, error)
	ExportSnapshot(ctx context.Context, publicOnly bool) (Snapshot, error)
	RestoreLegacyCommentAvatars(ctx context.Context, avatars map[string][]byte) (int, error)
	LegacyCommentAvatar(ctx context.Context, id string) ([]byte, error)
	MigrateLegacyCommentEmotes(ctx context.Context, mapping map[string]string, apply bool) (LegacyCommentEmoteReport, error)
	NotificationsReady(ctx context.Context) error
	ClaimNotification(ctx context.Context, ratePerMinute, maxAttempts int) (*NotificationJob, error)
	FinishNotification(ctx context.Context, job NotificationJob, errorCode string, permanent bool, maxAttempts int) error
	CancelRestoredNotifications(ctx context.Context) error
	CleanNotifications(ctx context.Context) error
	NotificationPreferences(ctx context.Context, memberID string) (NotificationPreferences, error)
	ConfigureNotifications(ctx context.Context, enabled bool, ownerEmail string) error
	SetNotificationPreferences(ctx context.Context, memberID, email string, replies bool, key string, available bool) (NotificationPreferences, error)
	ResendNotificationVerification(ctx context.Context, memberID, key string, available bool) (NotificationPreferences, error)
	VerifyNotificationEmail(ctx context.Context, token string) (NotificationPreferences, error)
	UnsubscribeNotifications(ctx context.Context, token string) error
	ReadingPolicy(ctx context.Context, fallbackHome int) (ReadingPolicy, error)
	SetReadingPolicy(ctx context.Context, actor string, patch ReadingPolicyPatch, key string, fallbackHome int) (ReadingPolicy, error)
	SecurityPolicy(ctx context.Context) (SecurityPolicy, error)
	SetSecurityPolicy(ctx context.Context, actor string, patch SecurityPolicyPatch, key string) (SecurityPolicy, error)
	CanComment(ctx context.Context, memberID string) (CommentAccess, error)
	Theme(ctx context.Context) (string, error)
	SetTheme(ctx context.Context, actor, id, key string) error
	Close() error
	Migrate() error
	Ready(ctx context.Context) error
	ResolveMember(ctx context.Context, issuer, subject, name string) (string, error)
	GetMember(ctx context.Context, id string) (Member, error)
}

var _ Repository = (*Store)(nil)
