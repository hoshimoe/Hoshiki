package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/store"
)

var publicKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,64}$`)

func validPublicKey(key string) bool {
	return publicKeyPattern.MatchString(key)
}

func parsePublicEntryFilters(r *http.Request) (authorKey, pinned, sort string, err error) {
	query := r.URL.Query()
	for _, name := range []string{"author", "pinned", "sort"} {
		if len(query[name]) > 1 {
			return "", "", "", store.ErrInvalid
		}
	}
	authorKey = strings.TrimSpace(query.Get("author"))
	if authorKey != "" && !validPublicKey(authorKey) {
		return "", "", "", store.ErrInvalid
	}
	switch strings.TrimSpace(query.Get("pinned")) {
	case "", "all":
	case "1", "pinned":
		pinned = "pinned"
	case "0", "unpinned":
		pinned = "unpinned"
	default:
		return "", "", "", store.ErrInvalid
	}
	switch strings.TrimSpace(query.Get("sort")) {
	case "", "priority", "default":
		sort = "priority"
	case "newest", "published_desc":
		sort = "newest"
	case "oldest", "published_asc":
		sort = "oldest"
	default:
		return "", "", "", store.ErrInvalid
	}
	return authorKey, pinned, sort, nil
}

func parseArchiveFilters(r *http.Request, defaultSort, defaultDirection string) (authorKey, pinned, sortBy, direction string, err error) {
	query := r.URL.Query()
	for _, name := range []string{"author", "pinned", "sort", "direction"} {
		if len(query[name]) > 1 {
			return "", "", "", "", store.ErrInvalid
		}
	}
	authorKey = strings.TrimSpace(query.Get("author"))
	if authorKey != "" && !validPublicKey(authorKey) {
		return "", "", "", "", store.ErrInvalid
	}
	switch strings.TrimSpace(query.Get("pinned")) {
	case "", "all":
	case "1", "pinned":
		pinned = "pinned"
	case "0", "unpinned":
		pinned = "unpinned"
	default:
		return "", "", "", "", store.ErrInvalid
	}
	sortBy = strings.TrimSpace(query.Get("sort"))
	if sortBy == "" {
		sortBy = defaultSort
	}
	switch sortBy {
	case "date", "title", "priority":
	default:
		return "", "", "", "", store.ErrInvalid
	}
	direction = strings.TrimSpace(query.Get("direction"))
	if direction == "" {
		direction = defaultDirection
	}
	switch direction {
	case "asc", "desc":
	default:
		return "", "", "", "", store.ErrInvalid
	}
	return authorKey, pinned, sortBy, direction, nil
}

func (s *Server) publicAuthors(ctx context.Context) []store.PublicAuthor {
	repo, ok := s.db.(store.PublicProfileRepository)
	if !ok {
		return nil
	}
	authors, err := repo.PublicAuthors(ctx)
	if err != nil {
		return nil
	}
	return authors
}

func (s *Server) publicAuthorName(ctx context.Context, authors []store.PublicAuthor, publicKey string) string {
	if publicKey == "" {
		return ""
	}
	for _, author := range authors {
		if author.PublicKey == publicKey {
			return author.DisplayName
		}
	}
	if repo, ok := s.db.(store.PublicProfileRepository); ok {
		if profile, err := repo.PublicMemberProfile(ctx, publicKey); err == nil && profile.DisplayName != "" {
			return profile.DisplayName
		}
	}
	return ""
}

func (s *Server) resolvePublicRoleNames(ctx context.Context, profile store.PublicMemberProfile) []string {
	names := []string{}
	seen := map[string]bool{}
	add := func(label string) {
		label = strings.TrimSpace(label)
		if label == "" || seen[label] {
			return
		}
		seen[label] = true
		names = append(names, label)
	}
	if owner, err := s.siteOwner(ctx, store.Member{ID: profile.MemberID, Issuer: profile.Issuer, Subject: profile.Subject}); err == nil && owner {
		add("網站管理員")
	}
	if access, ok := s.db.(store.AccessRepository); ok {
		if memberAccess, err := access.MemberAccess(ctx, profile.MemberID); err == nil && len(memberAccess.RoleIDs) > 0 {
			if policy, err := access.AccessPolicy(ctx); err == nil {
				byID := map[string]string{}
				for _, role := range policy.Roles {
					byID[role.ID] = role.Name
				}
				for _, id := range memberAccess.RoleIDs {
					if id == "none" && len(names) > 0 {
						continue
					}
					if name := byID[id]; name != "" {
						add(name)
					}
				}
			}
		}
	}
	if len(names) == 0 {
		add("一般成員")
	}
	return names
}

func firstRune(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	r, _ := utf8.DecodeRuneInString(value)
	if r == utf8.RuneError {
		return fallback
	}
	return string(r)
}

func profileQueryURL(basePath string, tab, sort string, postPage, commentPage int) string {
	values := url.Values{}
	if tab != "" && tab != "all" {
		values.Set("tab", tab)
	}
	if sort != "" && sort != "priority" {
		values.Set("sort", sort)
	}
	if postPage > 1 {
		values.Set("page", strconv.Itoa(postPage))
	}
	if commentPage > 1 {
		values.Set("comment_page", strconv.Itoa(commentPage))
	}
	if len(values) == 0 {
		return basePath
	}
	return basePath + "?" + values.Encode()
}

func (s *Server) memberProfile(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("key"))
	if !validPublicKey(key) {
		s.view(w, r, page{View: "error", Title: "找不到這位成員", Error: "這位成員不存在或尚未建立公開檔案。"}, http.StatusNotFound)
		return
	}
	repo, ok := s.db.(store.PublicProfileRepository)
	if !ok {
		s.view(w, r, page{View: "error", Title: "找不到這位成員", Error: "目前儲存後端未提供公開檔案功能。"}, http.StatusNotFound)
		return
	}
	profile, err := repo.PublicMemberProfile(r.Context(), key)
	if errors.Is(err, store.ErrNotFound) {
		s.view(w, r, page{View: "error", Title: "找不到這位成員", Error: "這位成員不存在或尚未建立公開檔案。"}, http.StatusNotFound)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	query := r.URL.Query()
	for _, name := range []string{"tab", "sort"} {
		if len(query[name]) > 1 {
			s.failure(w, r, store.ErrInvalid)
			return
		}
	}
	tab := strings.TrimSpace(query.Get("tab"))
	if tab == "" {
		tab = "all"
	}
	switch tab {
	case "all", "posts", "comments":
	default:
		s.failure(w, r, store.ErrInvalid)
		return
	}
	sortMode := strings.TrimSpace(query.Get("sort"))
	if sortMode == "" {
		sortMode = "priority"
	}
	switch sortMode {
	case "priority", "newest", "oldest":
	default:
		s.failure(w, r, store.ErrInvalid)
		return
	}
	reading, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	prefs, err := repo.ProfilePreferences(r.Context(), profile.MemberID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	showPosts := prefs.EffectiveShowPosts
	showComments := prefs.EffectiveShowComments
	if tab == "comments" && !showComments {
		if showPosts {
			tab = "posts"
		} else {
			tab = "all"
		}
	}
	if tab == "posts" && !showPosts {
		if showComments {
			tab = "comments"
		} else {
			tab = "all"
		}
	}
	location, _ := time.LoadLocation(s.cfg.Timezone)
	basePath := "/people/" + url.PathEscape(profile.PublicKey)
	avatar := s.avatars.localURL(profile.AvatarURL)
	if avatar != "" && !strings.HasPrefix(avatar, "/avatars/") && !s.visitorConsent(r).ThirdPartyAvatars {
		avatar = ""
	}
	displayName := strings.TrimSpace(profile.DisplayName)
	if displayName == "" {
		displayName = "成員"
	}
	postCount := 0
	if showPosts {
		postCount = profile.PostCount
	}
	commentCount := 0
	if showComments {
		commentCount = profile.CommentCount
	}
	view := &memberProfileView{
		PublicKey:    profile.PublicKey,
		DisplayName:  displayName,
		Initial:      firstRune(displayName, "?"),
		AvatarURL:    avatar,
		Roles:        s.resolvePublicRoleNames(r.Context(), profile),
		PostCount:    postCount,
		CommentCount: commentCount,
		Tab:          tab,
		Sort:         sortMode,
		ShowPosts:    showPosts,
		ShowComments: showComments,
		PostsPage:    1,
		PostsPages:   1,
		CommentPage:  1,
		CommentPages: 1,
	}
	if !profile.CreatedAt.IsZero() {
		view.JoinedDate = profile.CreatedAt.In(location).Format("2006.01.02")
	}
	postPage := pageNumber(r)
	commentPage := commentPageNumber(query.Get("comment_page"))

	if showPosts && (tab == "all" || tab == "posts") {
		limit := reading.HomePageSize
		if limit < 1 {
			limit = 10
		}
		entries, total, err := s.db.ListEntries(r.Context(), store.ListOptions{
			Public:    true,
			Kind:      "post",
			AuthorKey: profile.PublicKey,
			Sort:      sortMode,
			Page:      postPage,
			Limit:     limit,
		})
		if err != nil {
			s.failure(w, r, err)
			return
		}
		view.PostsPages = max(1, (total+limit-1)/limit)
		if postPage > view.PostsPages {
			postPage = view.PostsPages
			entries, _, err = s.db.ListEntries(r.Context(), store.ListOptions{
				Public:    true,
				Kind:      "post",
				AuthorKey: profile.PublicKey,
				Sort:      sortMode,
				Page:      postPage,
				Limit:     limit,
			})
			if err != nil {
				s.failure(w, r, err)
				return
			}
		}
		view.PostsPage = postPage
		desiredLang, _ := s.preferredLanguage(r)
		for _, entry := range entries {
			ev := s.entryViewForLang(entry, desiredLang)
			if !ev.ExplicitCover && reading.DefaultCoverMediaID != "" {
				ev.CoverURL = "/media/" + reading.DefaultCoverMediaID + "/cover"
			}
			view.Posts = append(view.Posts, ev)
		}
		if view.PostsPage > 1 {
			view.PostsPrevious = profileQueryURL(basePath, tab, sortMode, view.PostsPage-1, commentPage) + "#profile-posts"
		}
		if view.PostsPage < view.PostsPages {
			view.PostsNext = profileQueryURL(basePath, tab, sortMode, view.PostsPage+1, commentPage) + "#profile-posts"
		}
		if view.PostsPages > 1 {
			baseVals := url.Values{}
			if tab != "all" {
				baseVals.Set("tab", tab)
			}
			if sortMode != "priority" {
				baseVals.Set("sort", sortMode)
			}
			if commentPage > 1 {
				baseVals.Set("comment_page", strconv.Itoa(commentPage))
			}
			view.PostsPageLinks = pageLinksWithQuery(basePath, baseVals, view.PostsPage, view.PostsPages)
			for i := range view.PostsPageLinks {
				if view.PostsPageLinks[i].URL != "" {
					view.PostsPageLinks[i].URL += "#profile-posts"
				}
			}
		}
	}

	if showComments && (tab == "all" || tab == "comments") {
		limit := max(10, reading.CommentPageSize)
		comments, total, err := repo.ListPublicMemberComments(r.Context(), profile.MemberID, commentPage, limit)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		view.CommentPages = max(1, (total+limit-1)/limit)
		if commentPage > view.CommentPages {
			commentPage = view.CommentPages
			comments, _, err = repo.ListPublicMemberComments(r.Context(), profile.MemberID, commentPage, limit)
			if err != nil {
				s.failure(w, r, err)
				return
			}
		}
		view.CommentPage = commentPage
		ui := s.publicUIMessages(r)
		now := time.Now().In(location)
		for _, item := range comments {
			targetURL := entryURLWithPrefix(store.Entry{Kind: item.EntryKind, Slug: item.EntrySlug, LegacyID: item.EntryLegacyID}, reading.PostURLPrefix)
			anchor := item.ID
			if item.LegacyID != "" {
				anchor = item.LegacyID
			}
			cv := memberProfileCommentView{
				ID:         item.ID,
				EntryTitle: item.EntryTitle,
				EntryURL:   targetURL,
				CommentURL: targetURL + "#comment-" + url.PathEscape(anchor),
				Body:       item.Body,
				BodyParts:  linkifyCommentParts(item.BodyParts, item.Body, s.cfg.PublicURL, reading.CommentExternalLinkHint, ui),
			}
			if reading.ShowCommentTime {
				cv.Date, cv.DateTime = formatCommentTime(item.CreatedAt, now, location, reading.ShowExactCommentTime, ui)
			}
			view.Comments = append(view.Comments, cv)
		}
		if view.CommentPage > 1 {
			view.CommentPrev = profileQueryURL(basePath, tab, sortMode, postPage, view.CommentPage-1) + "#profile-comments"
		}
		if view.CommentPage < view.CommentPages {
			view.CommentNext = profileQueryURL(basePath, tab, sortMode, postPage, view.CommentPage+1) + "#profile-comments"
		}
	}

	descParts := []string{}
	if showPosts {
		descParts = append(descParts, fmt.Sprintf("已發佈 %d 篇文章", postCount))
	}
	if showComments {
		descParts = append(descParts, fmt.Sprintf("%d 則公開留言", commentCount))
	}
	description := fmt.Sprintf("%s 的公開主頁", displayName)
	if len(descParts) > 0 {
		description += " · " + strings.Join(descParts, "、")
	}
	s.view(w, r, page{
		View:        "profile",
		Title:       displayName,
		Description: description,
		Canonical:   strings.TrimRight(s.cfg.PublicURL, "/") + basePath,
		Profile:     view,
	}, http.StatusOK)
}

func (s *Server) profilePreferences(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, false, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	repo, ok := s.db.(store.PublicProfileRepository)
	if !ok {
		s.fail(w, r, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	if r.Method == http.MethodPut {
		var input store.ProfilePreferencesInput
		if err := decode(r, &input); err != nil {
			s.failure(w, r, err)
			return
		}
		prefs, err := repo.SetProfilePreferences(r.Context(), identity.MemberID, input, r.Header.Get("Idempotency-Key"))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, http.StatusOK, prefs)
		return
	}
	prefs, err := repo.ProfilePreferences(r.Context(), identity.MemberID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, http.StatusOK, prefs)
}
