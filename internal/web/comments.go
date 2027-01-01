package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

type publicComment struct {
	store.Comment
	DisplayTime     string `json:"display_time,omitempty"`
	DisplayDateTime string `json:"display_datetime,omitempty"`
}

func filterCommentAvatars(comments []store.Comment, allowThirdParty bool) {
	if allowThirdParty {
		return
	}
	for index := range comments {
		comment := &comments[index]
		if comment.AvatarURL != store.LegacyCommentAvatarURL(comment.ID) && !strings.HasPrefix(comment.AvatarURL, "/avatars/") {
			comment.AvatarURL = ""
		}
	}
}

func (s *Server) legacyCommentAvatar(w http.ResponseWriter, r *http.Request) {
	image, err := s.db.LegacyCommentAvatar(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, no-cache, max-age=0, must-revalidate")
	_, _ = w.Write(image)
}

func (s *Server) comments(w http.ResponseWriter, r *http.Request) {
	member := ""
	i, err := s.currentIdentity(r, true)
	if err != nil && !errors.Is(err, auth.ErrUnauthenticated) {
		s.fail(w, r, 503, "identity_unavailable")
		return
	}
	if i != nil {
		member = i.MemberID
		w.Header().Set("Cache-Control", "private, no-store")
	}
	policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	limit := policy.CommentPageSize
	if r.URL.Query().Get("snapshot") == "1" {
		limit = 0
	}
	result, err := s.resolveCommentPage(r.Context(), r.PathValue("id"), member, commentPageNumber(r.URL.Query().Get("page")), limit, s.commentOrder(r, policy), r.URL.Query().Get("anchor"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.localizeCommentAvatars(result.Items)
	filterCommentAvatars(result.Items, s.visitorConsent(r).ThirdPartyAvatars)
	ui := s.publicUIMessages(r)
	preparePublicComments(result.Items, s.cfg.PublicURL, policy, ui)
	items := make([]publicComment, 0, len(result.Items))
	location, _ := time.LoadLocation(s.cfg.Timezone)
	now := time.Now().In(location)
	for _, row := range result.Items {
		item := publicComment{Comment: row}
		if policy.ShowCommentTime {
			item.DisplayTime, item.DisplayDateTime = formatCommentTime(row.CreatedAt, now, location, policy.ShowExactCommentTime, ui)
		}
		items = append(items, item)
	}
	total := result.Total
	if limit == 0 {
		total = len(result.Items)
	}
	jsonResponse(w, 200, map[string]any{"items": items, "total": total, "total_threads": result.Total, "page": result.Page, "page_size": result.PageSize, "pages": result.Pages})
}
func (s *Server) addComment(w http.ResponseWriter, r *http.Request) {
	if !s.attempt(r) {
		w.Header().Set("Retry-After", "600")
		s.fail(w, r, 429, "rate_limited")
		return
	}
	i := s.identity(w, r, false, true)
	if i == nil {
		return
	}
	var in struct {
		Body     string `json:"body"`
		ParentID string `json:"parent_id"`
	}
	if decode(r, &in) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	permission := "comments.create"
	if in.ParentID != "" {
		permission = "comments.reply"
	}
	if !permitted(i, permission) {
		s.fail(w, r, 403, "forbidden")
		return
	}
	row, err := s.db.AddComment(r.Context(), i.MemberID, store.CommentInput{EntryID: r.PathValue("id"), Body: in.Body, ParentID: in.ParentID, AuthorName: i.DisplayName}, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	row.MemberID = ""
	jsonResponse(w, 201, row)
}
func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, false, true)
	if i == nil {
		return
	}
	var in struct {
		Revision int64 `json:"revision"`
	}
	if decode(r, &in) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	id := r.PathValue("id")
	admin := permitted(i, "comments.moderate")
	key := r.Header.Get("Idempotency-Key")
	if repo, ok := s.db.(store.CommentPurgeRepository); ok {
		if err := repo.PurgeComment(r.Context(), i.MemberID, id, in.Revision, key, admin); err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"id": id, "status": "deleted", "deleted": true})
		return
	}
	row, err := s.db.ChangeComment(r.Context(), i.MemberID, id, in.Revision, "deleted", key, admin)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	row.MemberID = ""
	jsonResponse(w, 200, row)
}
func (s *Server) adminComments(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, false)
	if identity == nil {
		return
	}
	page, limit := pageNumber(r), adminPageSize(r, 20)
	var rows []store.Comment
	var total int
	var err error
	if repo, ok := s.db.(store.AdminQueryRepository); ok {
		rows, total, err = repo.AdminComments(r.Context(), store.AdminCommentOptions{Page: page, Limit: limit, Status: r.URL.Query().Get("status"), EntryID: r.URL.Query().Get("entry"), Query: r.URL.Query().Get("q")})
	} else if r.URL.Query().Get("status") != "" || r.URL.Query().Get("entry") != "" || r.URL.Query().Get("q") != "" {
		s.fail(w, r, 503, "storage_unavailable")
		return
	} else {
		rows, total, err = s.db.ListComments(r.Context(), "", "", true, page, limit)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	entries, err := s.adminCommentEntries(r.Context(), rows, identity.MemberID, permitted(identity, "entries.edit_all"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	members, err := s.adminCommentMembers(r.Context(), rows)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.localizeCommentAvatars(rows)
	filterCommentAvatars(rows, s.visitorConsent(r).ThirdPartyAvatars)
	jsonResponse(w, 200, map[string]any{"items": rows, "total": total, "page": page, "page_size": limit, "entries": entries, "members": members})
}

// adminCommentMember tells the moderation list whether a comment's author is
// restricted, so it offers either a restriction or lifting it.
type adminCommentMember struct {
	Restricted bool       `json:"restricted"`
	Until      *time.Time `json:"until,omitempty"`
	Reason     string     `json:"reason,omitempty"`
}

// adminCommentMembers looks up each distinct author of a page of comments once,
// keyed by member ID. Comments without a member account are left out.
func (s *Server) adminCommentMembers(ctx context.Context, rows []store.Comment) (map[string]adminCommentMember, error) {
	members := map[string]adminCommentMember{}
	for _, row := range rows {
		if row.MemberID == "" {
			continue
		}
		if _, done := members[row.MemberID]; done {
			continue
		}
		access, err := s.db.CanComment(ctx, row.MemberID)
		if err != nil {
			return nil, err
		}
		member := adminCommentMember{Restricted: access.Restricted}
		if access.Restricted {
			member.Reason = access.Reason
			if !access.Until.IsZero() {
				until := access.Until.UTC()
				member.Until = &until
			}
		}
		members[row.MemberID] = member
	}
	return members, nil
}

// adminCommentEntry names the entry a comment belongs to so the moderation
// list can show and link it without a request per comment.
type adminCommentEntry struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Kind  string `json:"kind"`
}

// adminCommentEntries looks up each distinct entry of a page of comments once,
// keyed by entry ID. Entries that no longer exist are left out.
func (s *Server) adminCommentEntries(ctx context.Context, rows []store.Comment, viewerID string, canViewAll bool) (map[string]adminCommentEntry, error) {
	entries := map[string]adminCommentEntry{}
	checked := map[string]bool{}
	prefix := s.postURLPrefix(ctx)
	for _, row := range rows {
		if checked[row.EntryID] {
			continue
		}
		checked[row.EntryID] = true
		entry, err := s.db.Entry(ctx, row.EntryID, false)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !canViewAll && entry.AuthorID != viewerID {
			if entry.PublishedRevisionID == "" || entry.Visibility != "public" || (entry.Status != "published" && entry.Status != "trash") {
				continue
			}
			if entry.WorkingRevisionID != entry.PublishedRevisionID {
				if revRepo, ok := s.db.(store.RevisionRepository); ok {
					rev, revErr := revRepo.Revision(ctx, row.EntryID, entry.PublishedRevisionID)
					if revErr != nil || rev.Input.Visibility != "public" {
						continue
					}
					entry = store.Entry{Title: rev.Input.Title, Slug: rev.Input.Slug, Kind: rev.Input.Kind, LegacyID: entry.LegacyID}
				} else {
					continue
				}
			}
		}
		entries[row.EntryID] = adminCommentEntry{Title: entry.Title, URL: entryURLWithPrefix(entry, prefix), Kind: entry.Kind}
	}
	return entries, nil
}
func (s *Server) moderate(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	var in struct {
		IDs   []string `json:"ids"`
		State string   `json:"state"`
	}
	if decode(r, &in) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	var result []store.ActionResult
	var err error
	if in.State == "deleted" {
		if repo, ok := s.db.(store.CommentPurgeRepository); ok {
			result, err = repo.PurgeComments(r.Context(), i.MemberID, in.IDs)
		} else {
			result, err = s.db.ModerateComments(r.Context(), i.MemberID, in.IDs, in.State)
		}
	} else {
		result, err = s.db.ModerateComments(r.Context(), i.MemberID, in.IDs, in.State)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"results": result})
}
func (s *Server) restrict(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	if r.Method != http.MethodDelete {
		target, err := s.db.GetMember(r.Context(), r.PathValue("id"))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		owner, err := auth.IsSetupAdministratorWithStore(r.Context(), s.db, s.cfg, target.Issuer, target.Subject)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if target.ID == i.MemberID || owner || auth.IsAdministrator(s.cfg.Admins, target.Issuer, target.Subject) {
			s.fail(w, r, 403, "forbidden")
			return
		}
		if !i.IsAdmin {
			repo, ok := s.db.(store.AccessRepository)
			if !ok {
				s.fail(w, r, 403, "forbidden")
				return
			}
			access, err := repo.MemberAccess(r.Context(), target.ID)
			if err != nil {
				s.failure(w, r, err)
				return
			}
			if access.Has("roles.manage") || access.Has("members.restrict") {
				s.fail(w, r, 403, "forbidden")
				return
			}
		}
	}
	var err error
	hidden := 0
	if r.Method == "DELETE" {
		err = s.db.UnrestrictMember(r.Context(), i.MemberID, r.PathValue("id"))
	} else {
		var in struct {
			Reason       string    `json:"reason"`
			Until        time.Time `json:"until"`
			HideComments bool      `json:"hide_comments"`
		}
		if decode(r, &in) != nil {
			s.fail(w, r, 422, "invalid_input")
			return
		}
		if in.HideComments && !permitted(i, "comments.moderate") {
			s.fail(w, r, 403, "forbidden")
			return
		}
		hidden, err = s.db.RestrictMemberAndHide(r.Context(), i.MemberID, r.PathValue("id"), in.Reason, in.Until, in.HideComments)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"ok": true, "hidden_comments": hidden})
}
func (s *Server) commentPolicy(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, r.Method != "GET")
	if i == nil {
		return
	}
	if r.Method == "GET" {
		p, err := s.db.CommentPolicy(r.Context())
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, p)
		return
	}
	var in store.CommentPolicy
	if decode(r, &in) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	if err := s.db.SetCommentPolicy(r.Context(), i.MemberID, in); err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, in)
}
