package store

import (
	"encoding/json"
	"errors"
	"github.com/hoshimoe/hoshiki/moduledata"
	"time"
)

var (
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("revision conflict")
	ErrForbidden   = errors.New("forbidden")
	ErrRateLimited = errors.New("rate limited")
	ErrInvalid     = errors.New("invalid input")
)

type EntryTranslation struct {
	Lang    string `json:"lang"`
	Title   string `json:"title"`
	Excerpt string `json:"excerpt,omitempty"`
	Body    string `json:"body"`
	Format  string `json:"format,omitempty"`
}

type Entry struct {
	ID                  string             `json:"id"`
	Kind                string             `json:"kind"`
	Slug                string             `json:"slug"`
	Language            string             `json:"language,omitempty"`
	Title               string             `json:"title"`
	Body                string             `json:"body"`
	Format              string             `json:"format"`
	Excerpt             string             `json:"excerpt"`
	Translations        []EntryTranslation `json:"translations,omitempty"`
	AuthorID            string             `json:"author_id,omitempty"`
	AuthorName          string             `json:"author_name"`
	AuthorKey           string             `json:"author_key,omitempty"`
	Visibility          string             `json:"visibility"`
	Status              string             `json:"status"`
	Revision            int64              `json:"revision"`
	WorkingRevisionID   string             `json:"working_revision_id,omitempty"`
	PublishedRevisionID string             `json:"published_revision_id,omitempty"`
	PublishedAt         time.Time          `json:"published_at"`
	CreatedAt           time.Time          `json:"created_at"`
	UpdatedAt           time.Time          `json:"updated_at"`
	AllowComments       bool               `json:"allow_comments"`
	AllowFeed           bool               `json:"allow_feed"`
	Pinned              int                `json:"pinned"`
	Priority            int                `json:"priority,omitempty"`
	Taxonomies          []Taxonomy         `json:"taxonomies"`
	MediaIDs            []string           `json:"media_ids,omitempty"`
	CoverMediaID        string             `json:"cover_media_id,omitempty"`
	PageTemplate        string             `json:"page_template,omitempty"`
	LegacyID            string             `json:"legacy_id,omitempty"`
	LegacyMetadata      json.RawMessage    `json:"legacy_metadata,omitempty"`
}

type EntryInput struct {
	Kind           string             `json:"kind"`
	Slug           string             `json:"slug"`
	Language       string             `json:"language,omitempty"`
	Title          string             `json:"title"`
	Body           string             `json:"body"`
	Format         string             `json:"format"`
	Excerpt        string             `json:"excerpt"`
	Translations   []EntryTranslation `json:"translations,omitempty"`
	AuthorName     string             `json:"author_name"`
	Visibility     string             `json:"visibility"`
	PublishedAt    time.Time          `json:"published_at"`
	AllowComments  bool               `json:"allow_comments"`
	AllowFeed      bool               `json:"allow_feed"`
	Pinned         int                `json:"pinned"`
	Priority       int                `json:"priority,omitempty"`
	Taxonomies     []Taxonomy         `json:"taxonomies"`
	MediaIDs       []string           `json:"media_ids"`
	CoverMediaID   string             `json:"cover_media_id"`
	PageTemplate   string             `json:"page_template,omitempty"`
	LegacyMetadata json.RawMessage    `json:"legacy_metadata,omitempty"`
}

type Revision struct {
	ID        string     `json:"id"`
	EntryID   string     `json:"entry_id"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	Format    string     `json:"format"`
	Excerpt   string     `json:"excerpt"`
	AuthorID  string     `json:"author_id"`
	CreatedAt time.Time  `json:"created_at"`
	Input     EntryInput `json:"input"`
}

type Taxonomy struct {
	ID       string `json:"id,omitempty"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	ParentID string `json:"parent_id,omitempty"`
	Count    int    `json:"count,omitempty"`
}

// ListStatusActive is a ListOptions.Status filter for management lists that
// matches every entry status except "trash". Repositories that implement their
// own ListEntries and ListEntriesByAuthor must support it next to the concrete
// statuses.
const ListStatusActive = "active"

type ListOptions struct {
	Public bool
	Kind   string
	// Status filters management lists (Public false) by entry status: "draft",
	// "published", "trash" or ListStatusActive. Empty matches every status.
	Status       string
	Taxonomy     string
	TaxonomyKind string
	Year         int
	Month        int
	Query        string
	AuthorKey    string
	PinnedFilter string
	Sort         string
	Page         int
	Limit        int
}

type Comment struct {
	ID          string            `json:"id"`
	EntryID     string            `json:"entry_id"`
	ParentID    string            `json:"parent_id,omitempty"`
	MemberID    string            `json:"member_id,omitempty"`
	AuthorName  string            `json:"author_name"`
	AuthorKey   string            `json:"author_key,omitempty"`
	Body        string            `json:"body"`
	Status      string            `json:"status"`
	Revision    int64             `json:"revision"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	LegacyID    string            `json:"legacy_id,omitempty"`
	CanWithdraw bool              `json:"can_withdraw"`
	AvatarURL   string            `json:"avatar_url,omitempty"`
	BodyParts   []CommentBodyPart `json:"body_parts,omitempty"`
	ThreadDepth int               `json:"-"`
}

type CommentInput struct {
	EntryID    string `json:"entry_id"`
	ParentID   string `json:"parent_id"`
	Body       string `json:"body"`
	AuthorName string `json:"author_name"`
}

type Member struct {
	ID          string    `json:"id"`
	Issuer      string    `json:"-"`
	Subject     string    `json:"-"`
	DisplayName string    `json:"display_name"`
	PublicKey   string    `json:"public_key"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
}

type PublicAuthor struct {
	DisplayName string `json:"display_name"`
	PublicKey   string `json:"public_key"`
	PostCount   int    `json:"post_count"`
}

type AdminAuthor struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	PublicKey   string `json:"public_key,omitempty"`
	Count       int    `json:"count"`
}

type PublicMemberProfile struct {
	MemberID     string    `json:"-"`
	Issuer       string    `json:"-"`
	Subject      string    `json:"-"`
	PublicKey    string    `json:"public_key"`
	DisplayName  string    `json:"display_name"`
	AvatarURL    string    `json:"avatar_url,omitempty"`
	CreatedAt    time.Time `json:"created_at,omitempty"`
	PostCount    int       `json:"post_count"`
	CommentCount int       `json:"comment_count"`
}

type PublicMemberComment struct {
	ID            string            `json:"id"`
	EntryID       string            `json:"entry_id"`
	EntryKind     string            `json:"entry_kind"`
	EntrySlug     string            `json:"entry_slug"`
	EntryLegacyID string            `json:"entry_legacy_id,omitempty"`
	EntryTitle    string            `json:"entry_title"`
	Body          string            `json:"body"`
	BodyParts     []CommentBodyPart `json:"body_parts,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	LegacyID      string            `json:"legacy_id,omitempty"`
}

type ProfilePreferences struct {
	ShowPosts             bool `json:"show_posts"`
	ShowComments          bool `json:"show_comments"`
	CommentsAvailable     bool `json:"comments_available"`
	EffectiveShowPosts    bool `json:"effective_show_posts"`
	EffectiveShowComments bool `json:"effective_show_comments"`
}

type ProfilePreferencesInput struct {
	ShowPosts    bool `json:"show_posts"`
	ShowComments bool `json:"show_comments"`
}

// ExportMember is only included in explicitly private portable exports.
type ExportMember struct {
	ID          string `json:"id"`
	Issuer      string `json:"issuer"`
	Subject     string `json:"subject"`
	DisplayName string `json:"display_name"`
	PublicKey   string `json:"public_key"`
}

type Restriction struct {
	MemberID string    `json:"member_id"`
	Reason   string    `json:"reason"`
	Until    time.Time `json:"until"`
}

type Media struct {
	ID         string    `json:"id"`
	StorageKey string    `json:"storage_key"`
	Name       string    `json:"name"`
	MIME       string    `json:"mime"`
	Size       int64     `json:"size"`
	Checksum   string    `json:"checksum"`
	CreatedAt  time.Time `json:"created_at"`
	CreatedBy  string    `json:"created_by,omitempty"`
	LegacyPath string    `json:"legacy_path,omitempty"`
	LegacyID   string    `json:"legacy_id,omitempty"`
	GroupID    string    `json:"group_id,omitempty"`
	GroupName  string    `json:"group_name,omitempty"`
}

type CommentPolicy struct {
	Paused     bool `json:"paused"`
	Moderated  bool `json:"moderated"`
	AllowLinks bool `json:"allow_links"`
}

type ActionResult struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type Alias struct {
	Path    string `json:"path"`
	EntryID string `json:"entry_id"`
}

type Snapshot struct {
	Version              int                        `json:"version"`
	Source               string                     `json:"source"`
	Checksum             string                     `json:"checksum"`
	Entries              []Entry                    `json:"entries"`
	Comments             []Comment                  `json:"comments"`
	LegacyCommentAvatars map[string][]byte          `json:"legacy_comment_avatars,omitempty"`
	Media                []Media                    `json:"media"`
	MediaGroups          []MediaGroup               `json:"media_groups,omitempty"`
	MediaGroupItems      map[string]string          `json:"media_group_items,omitempty"`
	Aliases              []Alias                    `json:"aliases"`
	Revisions            []Revision                 `json:"revisions,omitempty"`
	Taxonomies           []Taxonomy                 `json:"taxonomies,omitempty"`
	Members              []ExportMember             `json:"members,omitempty"`
	Friends              []Friend                   `json:"friends,omitempty"`
	Notices              []Notice                   `json:"notices,omitempty"`
	Modules              []moduledata.Snapshot      `json:"modules,omitempty"`
	Emotes               []Emote                    `json:"emotes,omitempty"`
	EmotePackNames       map[string]string          `json:"emote_pack_names,omitempty"`
	Settings             map[string]json.RawMessage `json:"settings,omitempty"`
}

type ImportReport struct {
	Entries  int `json:"entries"`
	Comments int `json:"comments"`
	Media    int `json:"media"`
	Friends  int `json:"friends"`
	Emotes   int `json:"emotes"`
	Skipped  int `json:"skipped"`
}
