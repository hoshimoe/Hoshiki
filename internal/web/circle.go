package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/circle"
)

// circleModule mounts the public 朋友圈 / 新鮮事 aggregator pages, public JSON
// endpoints, and admin management/settings endpoints.
type circleModule struct{}

func (circleModule) ID() string { return circle.ModuleID }

func (circleModule) Available(db store.Repository) bool {
	_, ok := db.(moduledata.Provider)
	return ok
}

func (circleModule) Routes(s *Server) {
	s.mux.HandleFunc("GET /circle", s.circlePage)
	s.mux.HandleFunc("GET /circle/", s.circlePage)
	s.mux.HandleFunc("GET /news", s.circlePage)
	s.mux.HandleFunc("GET /news/", s.circlePage)
	s.mux.HandleFunc("GET /api/v1/circle", s.publicCircleItems)
	s.mux.HandleFunc("GET /api/v1/circle/config", s.publicCircleConfig)

	s.mux.HandleFunc("GET /api/v1/admin/circle/sources", s.adminCircleSources)
	s.mux.HandleFunc("PUT /api/v1/admin/circle/sources/{id}", s.adminCircleSourceSave)
	s.mux.HandleFunc("POST /api/v1/admin/circle/sources/{id}/sync", s.adminCircleSourceSync)
	s.mux.HandleFunc("POST /api/v1/admin/circle/sync", s.adminCircleSyncAll)
	s.mux.HandleFunc("GET /api/v1/admin/circle/status", s.adminCircleSyncStatus)
	s.mux.HandleFunc("GET /api/v1/admin/circle/items", s.adminCircleItems)
	s.mux.HandleFunc("PUT /api/v1/admin/circle/items/{id}", s.adminCircleItemVisibility)
	s.mux.HandleFunc("DELETE /api/v1/admin/circle/items/{id}", s.adminCircleItemDelete)

	s.mux.HandleFunc("GET /api/v1/admin/circle-settings", s.adminCircleSettings)
	s.mux.HandleFunc("PUT /api/v1/admin/circle-settings", s.adminCircleSettings)
	s.mux.HandleFunc("POST /api/v1/admin/circle-settings/test-source", s.adminCircleTestSource)
}

func (circleModule) AdminAPIPermissions() map[string]string {
	return map[string]string{
		"circle":          store.PermissionLinksManage,
		"circle-settings": store.PermissionSettingsManage,
	}
}

type circleSyncStatus struct {
	Running      bool      `json:"running"`
	Trigger      string    `json:"trigger,omitempty"`
	StartedAt    time.Time `json:"started_at,omitempty"`
	FinishedAt   time.Time `json:"finished_at,omitempty"`
	TotalSources int       `json:"total_sources"`
	DoneSources  int       `json:"done_sources"`
	Succeeded    int       `json:"succeeded"`
	Disabled     int       `json:"disabled"`
	Failed       int       `json:"failed"`
	ItemsTotal   int       `json:"items_total"`
	LastError    string    `json:"last_error,omitempty"`
}

type circleItemView struct {
	circle.FeedItem
	Date     string
	DateTime string
	Host     string
	Initial  string
}

type circlePageData struct {
	Config        circle.PublicConfig
	Items         []circleItemView
	Friends       []circle.FriendSummary
	Total         int
	SourceCount   int
	FilterFriend  string
	SearchQuery   string
	LastSyncLabel string
	ActivePath    string
}

func resolveCircle(ctx context.Context, db store.Repository) (*circle.Repository, error) {
	provider, ok := db.(moduledata.Provider)
	if !ok {
		return nil, nil
	}
	return circle.Open(ctx, provider)
}

func circleError(err error) error {
	switch {
	case errors.Is(err, moduledata.ErrConflict):
		return store.ErrConflict
	case errors.Is(err, moduledata.ErrInvalid):
		return store.ErrInvalid
	case errors.Is(err, moduledata.ErrNotFound):
		return store.ErrNotFound
	}
	return err
}

func decodeOptional(r *http.Request, out any) error {
	data, err := io.ReadAll(io.LimitReader(r.Body, (2<<20)+1))
	if err != nil || len(data) > 2<<20 {
		return store.ErrInvalid
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return store.ErrInvalid
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return store.ErrInvalid
	}
	return nil
}

func (s *Server) circleCrawlOpts(forceRediscovery bool) circle.CrawlOptions {
	return circle.CrawlOptions{
		PublicURL:        s.cfg.PublicURL,
		AllowLoopback:    s.circleAllowLoopback,
		ForceRediscovery: forceRediscovery,
	}
}

func friendToCircleRef(f store.Friend) circle.FriendRef {
	return circle.FriendRef{
		ID:          f.ID,
		Name:        f.Name,
		URL:         f.URL,
		Category:    f.Category,
		AvatarURL:   f.AvatarURL,
		IconURL:     f.IconURL,
		RSSURL:      f.RSSURL,
		Visible:     f.Visible,
		Description: f.Description,
	}
}

func mergeCircleSource(cfg circle.Config, f circle.FriendRef, stored *circle.Source) circle.Source {
	src := circle.MergeSourceWithFriend(cfg, f, stored)
	if !f.Visible {
		src.State = circle.StateDisabled
		src.StateReason = "該友鏈目前於友人帳設為隱藏"
	}
	return src
}

func (s *Server) allCircleFriends(ctx context.Context, publicOnly bool) ([]circle.FriendRef, error) {
	if s.links == nil {
		return []circle.FriendRef{}, nil
	}
	out := make([]circle.FriendRef, 0, 64)
	for pg := 1; pg <= 50; pg++ {
		items, total, err := s.links.ListFriends(ctx, pg, 100, publicOnly)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			out = append(out, friendToCircleRef(item))
		}
		if pg*100 >= total || len(items) == 0 {
			break
		}
	}
	return out, nil
}

func (s *Server) circleDisabledFriendSet(ctx context.Context, cfg circle.Config) (map[string]bool, int, error) {
	friends, err := s.allCircleFriends(ctx, false)
	if err != nil {
		return nil, 0, err
	}
	stored, err := s.circleRepo.AllSources(ctx)
	if err != nil {
		return nil, 0, err
	}
	disabled := map[string]bool{}
	activeSources := 0
	for _, f := range friends {
		var stPtr *circle.Source
		if st, ok := stored[f.ID]; ok {
			copySt := st
			stPtr = &copySt
		}
		merged := mergeCircleSource(cfg, f, stPtr)
		if merged.State == circle.StateDisabled {
			disabled[f.ID] = true
			continue
		}
		if merged.State == circle.StateFetchable || merged.State == circle.StateExplicitRSS {
			activeSources++
		}
	}
	// Any stored source whose friend no longer exists in 友人帳 is excluded too.
	known := make(map[string]bool, len(friends))
	for _, f := range friends {
		known[f.ID] = true
	}
	for id := range stored {
		if !known[id] {
			disabled[id] = true
		}
	}
	return disabled, activeSources, nil
}

func (s *Server) applyCircleContext(ctx context.Context, p *page) error {
	if s.circleRepo == nil {
		return nil
	}
	cfg, err := s.circleRepo.Config(ctx)
	if err != nil {
		return err
	}
	p.CircleEnabled = cfg.Enabled
	return nil
}

func itemHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

func firstInitial(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "✦"
	}
	r, _ := utf8.DecodeRuneInString(trimmed)
	if r == utf8.RuneError {
		return "✦"
	}
	return strings.ToUpper(string(r))
}

// ----- Public pages & APIs ---------------------------------------------------

func (s *Server) circlePage(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.view(w, r, page{View: "error", Title: "找不到這一頁", Error: "朋友圈模組目前未啟用"}, http.StatusNotFound)
		return
	}
	cfg, err := s.circleRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	pub := cfg.Public(s.cfg.PublicURL)
	activePath := "/circle"
	if strings.HasPrefix(r.URL.Path, "/news") {
		activePath = "/news"
	}
	pageTitle := pub.PageTitle
	if pageTitle == "" {
		pageTitle = "朋友圈"
	}
	pageDesc := pub.PageSubtitle
	if pageDesc == "" {
		pageDesc = "匯聚友人帳最新動態，由伺服器定時聚合以保護訪客隱私"
	}

	data := &circlePageData{
		Config:     pub,
		ActivePath: activePath,
	}

	if !cfg.Enabled {
		p := page{
			View:        "circle",
			Title:       pageTitle,
			Description: pageDesc,
			PageURL:     activePath,
			Canonical:   strings.TrimRight(s.cfg.PublicURL, "/") + "/circle",
			Circle:      data,
		}
		s.view(w, r, p, http.StatusOK)
		return
	}

	friendFilter := strings.TrimSpace(r.URL.Query().Get("friend"))
	queryText := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(queryText) > 200 || len(friendFilter) > 128 {
		s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
		return
	}
	pageNum := pageNumber(r)
	const pageSize = 24

	disabledFriends, activeSources, err := s.circleDisabledFriendSet(r.Context(), cfg)
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	res, err := s.circleRepo.ListItems(r.Context(), circle.ItemListFilter{
		FriendID:      friendFilter,
		Query:         queryText,
		IncludeHidden: false,
		Page:          pageNum,
		Limit:         pageSize,
	}, disabledFriends)
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}

	location, _ := time.LoadLocation(s.cfg.Timezone)
	if location == nil {
		location = time.UTC
	}
	allowAvatars := s.visitorConsent(r).ThirdPartyAvatars
	views := make([]circleItemView, 0, len(res.Items))
	for _, it := range res.Items {
		if !allowAvatars {
			it.FriendAvatar = ""
		}
		localTime := it.PublishedAt.In(location)
		views = append(views, circleItemView{
			FeedItem: it,
			Date:     localTime.Format("2006.01.02"),
			DateTime: localTime.Format(time.RFC3339),
			Host:     itemHost(it.URL),
			Initial:  firstInitial(it.FriendName),
		})
	}
	friends := res.Friends
	if !allowAvatars {
		for i := range friends {
			friends[i].AvatarURL = ""
		}
	}

	data.Items = views
	data.Friends = friends
	data.Total = res.Total
	data.SourceCount = activeSources
	data.FilterFriend = friendFilter
	data.SearchQuery = queryText
	if !cfg.LastSyncAt.IsZero() {
		data.LastSyncLabel = cfg.LastSyncAt.In(location).Format("2006.01.02 15:04")
	}

	pageCount := max(1, (res.Total+pageSize-1)/pageSize)
	baseQuery := url.Values{}
	if friendFilter != "" {
		baseQuery.Set("friend", friendFilter)
	}
	if queryText != "" {
		baseQuery.Set("q", queryText)
	}

	p := page{
		View:        "circle",
		Title:       pageTitle,
		Description: pageDesc,
		PageURL:     activePath,
		Canonical:   strings.TrimRight(s.cfg.PublicURL, "/") + "/circle",
		Circle:      data,
		PageNumber:  pageNum,
		PageCount:   pageCount,
		PageLinks:   pageLinksWithQuery(activePath, baseQuery, pageNum, pageCount),
	}
	if pageNum > 1 {
		p.Previous = queryPageURL(activePath, baseQuery, pageNum-1)
	}
	if pageNum < pageCount {
		p.Next = queryPageURL(activePath, baseQuery, pageNum+1)
	}
	s.view(w, r, p, http.StatusOK)
}

func (s *Server) publicCircleConfig(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	cfg, err := s.circleRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	jsonResponse(w, http.StatusOK, cfg.Public(s.cfg.PublicURL))
}

func (s *Server) publicCircleItems(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	cfg, err := s.circleRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	if !cfg.Enabled {
		jsonResponse(w, http.StatusForbidden, map[string]any{
			"ok":      false,
			"code":    "hoshiki.circle_disabled",
			"message": "朋友圈聚合功能目前已於後臺停用",
		})
		return
	}
	friendFilter := strings.TrimSpace(r.URL.Query().Get("friend"))
	queryText := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 24
	}
	if limit > 60 {
		limit = 60
	}
	disabledFriends, activeSources, err := s.circleDisabledFriendSet(r.Context(), cfg)
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	res, err := s.circleRepo.ListItems(r.Context(), circle.ItemListFilter{
		FriendID:      friendFilter,
		Query:         queryText,
		IncludeHidden: false,
		Page:          pageNumber(r),
		Limit:         limit,
	}, disabledFriends)
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	if !s.visitorConsent(r).ThirdPartyAvatars {
		for idx := range res.Items {
			if !strings.HasPrefix(res.Items[idx].FriendAvatar, "/avatars/") {
				res.Items[idx].FriendAvatar = ""
			}
		}
		for idx := range res.Friends {
			if !strings.HasPrefix(res.Friends[idx].AvatarURL, "/avatars/") {
				res.Friends[idx].AvatarURL = ""
			}
		}
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"items":        res.Items,
		"total":        res.Total,
		"page":         res.Page,
		"page_size":    res.PageSize,
		"friends":      res.Friends,
		"source_count": activeSources,
		"config":       cfg.Public(s.cfg.PublicURL),
	})
}

// ----- Admin APIs (circle -> links.manage) -----------------------------------

func (s *Server) adminCircleSources(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	if s.identity(w, r, true, false) == nil {
		return
	}
	cfg, err := s.circleRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	friends, err := s.allCircleFriends(r.Context(), false)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	stored, err := s.circleRepo.AllSources(r.Context())
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}

	stateFilter := strings.TrimSpace(r.URL.Query().Get("state"))
	if stateFilter != "" && !circle.ValidState(stateFilter) {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	queryText := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if len(queryText) > 200 {
		s.failure(w, r, store.ErrInvalid)
		return
	}

	counts := circle.StateCounts{}
	totalItems := 0
	matched := make([]circle.Source, 0, len(friends))
	for _, f := range friends {
		var stPtr *circle.Source
		if st, ok := stored[f.ID]; ok {
			copySt := st
			stPtr = &copySt
		}
		src := mergeCircleSource(cfg, f, stPtr)
		counts.All++
		totalItems += src.ItemCount
		switch src.State {
		case circle.StateFetchable:
			counts.Fetchable++
		case circle.StateAutoGuess:
			counts.AutoGuess++
		case circle.StateDisabled:
			counts.Disabled++
		case circle.StateExplicitRSS:
			counts.ExplicitRSS++
		}
		if stateFilter != "" && src.State != stateFilter {
			continue
		}
		if queryText != "" {
			hay := strings.ToLower(src.FriendName + " " + src.FriendURL + " " + src.FriendCategory + " " + src.EffectiveRSSURL + " " + src.AdminNote)
			if !strings.Contains(hay, queryText) {
				continue
			}
		}
		matched = append(matched, src)
	}

	slices.SortFunc(matched, func(a, b circle.Source) int {
		rank := func(state string) int {
			switch state {
			case circle.StateExplicitRSS:
				return 0
			case circle.StateFetchable:
				return 1
			case circle.StateAutoGuess:
				return 2
			default:
				return 3
			}
		}
		if ra, rb := rank(a.State), rank(b.State); ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.FriendName), strings.ToLower(b.FriendName))
	})

	pageNum := pageNumber(r)
	limit := adminPageSize(r, 20)
	total := len(matched)
	start := (pageNum - 1) * limit
	var pageItems []circle.Source
	if start >= total {
		pageItems = []circle.Source{}
	} else {
		end := min(start+limit, total)
		pageItems = matched[start:end]
	}

	jsonResponse(w, http.StatusOK, circle.SourceListResult{
		Items:      pageItems,
		Total:      total,
		Page:       pageNum,
		PageSize:   limit,
		Counts:     counts,
		TotalItems: totalItems,
	})
}

func (s *Server) adminCircleSourceSave(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil || s.links == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	friendID := strings.TrimSpace(r.PathValue("id"))
	if friendID == "" {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	friend, err := s.links.Friend(r.Context(), friendID)
	if err != nil {
		s.failure(w, r, err)
		return
	}

	var in struct {
		PolicyMode     string `json:"policy_mode"`
		OverrideRSSURL string `json:"override_rss_url"`
		AdminNote      string `json:"admin_note"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	in.PolicyMode = strings.TrimSpace(in.PolicyMode)
	in.AdminNote = strings.TrimSpace(in.AdminNote)
	if !circle.ValidPolicyMode(in.PolicyMode) || len(in.AdminNote) > 500 {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	overrideRSS, err := circle.ValidateOptionalHTTPURL(in.OverrideRSSURL, 2048)
	if err != nil {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	if overrideRSS != "" {
		if _, err := circle.ValidatePublicURL(overrideRSS, s.circleAllowLoopback); err != nil {
			s.failure(w, r, store.ErrInvalid)
			return
		}
	}

	cfg, err := s.circleRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	stored, found, err := s.circleRepo.GetSource(r.Context(), friendID)
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	var stPtr *circle.Source
	if found {
		stPtr = &stored
	}
	fRef := friendToCircleRef(friend)
	src := mergeCircleSource(cfg, fRef, stPtr)

	if src.OverrideRSSURL != overrideRSS {
		src.ETag = ""
		src.LastModified = ""
	}
	if src.PolicyMode != in.PolicyMode {
		src.StateReason = ""
		src.LastError = ""
		if in.PolicyMode != circle.StateDisabled && src.RobotsStatus == circle.RobotsDisallowed {
			// Keep robots_status intact when robots.txt blocked it; admin note still saves.
		}
	}
	src.PolicyMode = in.PolicyMode
	src.OverrideRSSURL = overrideRSS
	src.AdminNote = in.AdminNote
	src = mergeCircleSource(cfg, fRef, &src)

	if src.State == circle.StateDisabled {
		if err := s.circleRepo.ClearFriendItems(r.Context(), i.MemberID, friendID, randomMutationKey("ci-clr")); err != nil {
			s.failure(w, r, circleError(err))
			return
		}
		src.ItemCount = 0
	}
	saved, err := s.circleRepo.SaveSource(r.Context(), i.MemberID, src, s.mutationKey(r, "ci-src"))
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	jsonResponse(w, http.StatusOK, saved)
}

func (s *Server) adminCircleSourceSync(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil || s.links == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	friendID := strings.TrimSpace(r.PathValue("id"))
	if friendID == "" {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	var body struct {
		ForceRediscovery bool `json:"force_rediscovery"`
	}
	if err := decodeOptional(r, &body); err != nil {
		s.failure(w, r, err)
		return
	}
	friend, err := s.links.Friend(r.Context(), friendID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	cfg, err := s.circleRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	stored, found, err := s.circleRepo.GetSource(r.Context(), friendID)
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	var stPtr *circle.Source
	if found {
		stPtr = &stored
	}
	fRef := friendToCircleRef(friend)

	// Hidden friends are never crawled and their cached items are cleared.
	if !fRef.Visible {
		src := mergeCircleSource(cfg, fRef, stPtr)
		src.ItemCount = 0
		if err := s.circleRepo.ClearFriendItems(r.Context(), i.MemberID, friendID, randomMutationKey("ci-clr")); err != nil {
			s.failure(w, r, circleError(err))
			return
		}
		saved, err := s.circleRepo.SaveSource(r.Context(), i.MemberID, src, s.mutationKey(r, "ci-one"))
		if err != nil {
			s.failure(w, r, circleError(err))
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{"ok": true, "source": saved, "items_count": 0, "not_modified": false})
		return
	}

	// Outbound RSS/robots fetch runs strictly OUTSIDE any DB transaction.
	res := circle.CrawlSource(r.Context(), cfg, fRef, stPtr, s.circleCrawlOpts(body.ForceRediscovery))

	var saved circle.Source
	var count int
	if res.ClearItems {
		if err := s.circleRepo.ClearFriendItems(r.Context(), i.MemberID, friendID, randomMutationKey("ci-clr")); err != nil {
			s.failure(w, r, circleError(err))
			return
		}
		res.Source.ItemCount = 0
		saved, err = s.circleRepo.SaveSource(r.Context(), i.MemberID, res.Source, s.mutationKey(r, "ci-one"))
	} else {
		saved, count, err = s.circleRepo.ReplaceFriendItems(r.Context(), i.MemberID, res.Source, res.Items, res.NotModified, s.mutationKey(r, "ci-one"))
	}
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"ok":           true,
		"source":       saved,
		"items_count":  count,
		"not_modified": res.NotModified,
	})
}

func (s *Server) adminCircleSyncAll(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil || s.links == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	status, _ := s.startCircleSync("manual:" + i.MemberID)
	jsonResponse(w, http.StatusAccepted, status)
}

func (s *Server) adminCircleSyncStatus(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	if s.identity(w, r, true, false) == nil {
		return
	}
	s.circleSyncMu.Lock()
	status := s.circleSyncState
	s.circleSyncMu.Unlock()
	jsonResponse(w, http.StatusOK, status)
}

func (s *Server) adminCircleItems(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	if s.identity(w, r, true, false) == nil {
		return
	}
	friendFilter := strings.TrimSpace(r.URL.Query().Get("friend"))
	queryText := strings.TrimSpace(r.URL.Query().Get("q"))
	res, err := s.circleRepo.ListItems(r.Context(), circle.ItemListFilter{
		FriendID:      friendFilter,
		Query:         queryText,
		IncludeHidden: true,
		Page:          pageNumber(r),
		Limit:         adminPageSize(r, 20),
	}, nil)
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	jsonResponse(w, http.StatusOK, res)
}

func (s *Server) adminCircleItemVisibility(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Revision int64 `json:"revision"`
		Hidden   bool  `json:"hidden"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	updated, err := s.circleRepo.SetItemHidden(r.Context(), i.MemberID, id, in.Revision, in.Hidden, s.mutationKey(r, "ci-vis"))
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	jsonResponse(w, http.StatusOK, updated)
}

func (s *Server) adminCircleItemDelete(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Revision int64 `json:"revision"`
	}
	if err := decodeOptional(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.circleRepo.DeleteItem(r.Context(), i.MemberID, id, in.Revision, s.mutationKey(r, "ci-del")); err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	jsonResponse(w, http.StatusOK, map[string]bool{"deleted": true})
}

// ----- Admin Settings APIs (circle-settings -> settings.manage) --------------

func (s *Server) adminCircleSettings(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	if r.Method == http.MethodGet {
		if s.identity(w, r, true, false) == nil {
			return
		}
		cfg, err := s.circleRepo.Config(r.Context())
		if err != nil {
			s.failure(w, r, circleError(err))
			return
		}
		cfg.ProxyURL = redactProxyURL(cfg.ProxyURL)
		jsonResponse(w, http.StatusOK, cfg)
		return
	}
	i := s.identity(w, r, true, true)
	if i == nil {
		return
	}
	var in struct {
		Revision int64 `json:"revision"`
		circle.ConfigInput
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	if current, curErr := s.circleRepo.Config(r.Context()); curErr == nil {
		in.ProxyURL = mergeProxyURL(in.ProxyURL, current.ProxyURL)
		if !i.IsAdmin && !s.circleAllowLoopback && in.ProxyURL != "" && in.ProxyURL != current.ProxyURL {
			if _, pErr := ValidatePublicProxyURL(in.ProxyURL, false); pErr != nil {
				s.failure(w, r, store.ErrInvalid)
				return
			}
		}
	}
	saved, err := s.circleRepo.SaveConfig(r.Context(), i.MemberID, in.Revision, in.ConfigInput, s.mutationKey(r, "ci-cfg"))
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	saved.ProxyURL = redactProxyURL(saved.ProxyURL)
	jsonResponse(w, http.StatusOK, saved)
}

func (s *Server) adminCircleTestSource(w http.ResponseWriter, r *http.Request) {
	if s.circleRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	var in struct {
		URL    string              `json:"url"`
		RSSURL string              `json:"rss_url"`
		Config *circle.ConfigInput `json:"config"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	u, err := circle.ValidatePublicURL(in.URL, s.circleAllowLoopback)
	if err != nil {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	rssURL, err := circle.ValidateOptionalHTTPURL(in.RSSURL, 2048)
	if err != nil {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	if rssURL != "" {
		if _, err := circle.ValidatePublicURL(rssURL, s.circleAllowLoopback); err != nil {
			s.failure(w, r, store.ErrInvalid)
			return
		}
	}

	cfg, err := s.circleRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, circleError(err))
		return
	}
	if in.Config != nil {
		draft := *in.Config
		draft.ProxyURL = mergeProxyURL(draft.ProxyURL, cfg.ProxyURL)
		if !identity.IsAdmin && !s.circleAllowLoopback && draft.ProxyURL != "" && draft.ProxyURL != cfg.ProxyURL {
			if _, pErr := ValidatePublicProxyURL(draft.ProxyURL, false); pErr != nil {
				s.failure(w, r, store.ErrInvalid)
				return
			}
		}
		if err := circle.ValidateConfig(&draft); err != nil {
			s.failure(w, r, circleError(err))
			return
		}
		cfg.ConfigInput = draft
	}

	res := circle.CrawlSource(r.Context(), cfg, circle.FriendRef{
		ID:      "test-source",
		Name:    u.Hostname(),
		URL:     strings.TrimSpace(in.URL),
		RSSURL:  rssURL,
		Visible: true,
	}, nil, s.circleCrawlOpts(true))

	items := res.Items
	if items == nil {
		items = []circle.FeedItem{}
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"source": res.Source,
		"items":  items,
	})
}

// ----- Background sync engine & periodic scheduler ---------------------------

func (s *Server) startCircleSync(trigger string) (circleSyncStatus, bool) {
	s.circleSyncMu.Lock()
	if s.circleSyncState.Running {
		st := s.circleSyncState
		s.circleSyncMu.Unlock()
		return st, false
	}
	now := time.Now().UTC()
	s.circleSyncState = circleSyncStatus{
		Running:   true,
		Trigger:   trigger,
		StartedAt: now,
	}
	st := s.circleSyncState
	bgCtx := s.circleBgCtx
	if bgCtx == nil {
		bgCtx = context.Background()
	}
	s.circleSyncWG.Add(1)
	s.circleSyncMu.Unlock()

	go func() {
		defer s.circleSyncWG.Done()
		syncCtx, cancel := context.WithTimeout(bgCtx, 10*time.Minute)
		defer cancel()
		s.runCircleSyncAll(syncCtx, trigger)
	}()
	return st, true
}

func (s *Server) runCircleSyncAll(ctx context.Context, trigger string) {
	finishWithErr := func(errMsg string) {
		s.circleSyncMu.Lock()
		s.circleSyncState.Running = false
		s.circleSyncState.FinishedAt = time.Now().UTC()
		if errMsg != "" {
			s.circleSyncState.LastError = errMsg
		}
		s.circleSyncMu.Unlock()
	}

	if s.circleRepo == nil || s.links == nil {
		finishWithErr("朋友圈或友鏈模組未啟用")
		return
	}

	cfg, err := s.circleRepo.Config(ctx)
	if err != nil {
		finishWithErr(err.Error())
		return
	}
	friends, err := s.allCircleFriends(ctx, true)
	if err != nil {
		finishWithErr(err.Error())
		return
	}
	stored, err := s.circleRepo.AllSources(ctx)
	if err != nil {
		finishWithErr(err.Error())
		return
	}

	s.circleSyncMu.Lock()
	s.circleSyncState.TotalSources = len(friends)
	s.circleSyncMu.Unlock()

	workers := cfg.Concurrency
	if workers < 1 {
		workers = 1
	}
	if workers > 8 {
		workers = 8
	}

	jobs := make(chan circle.FriendRef, len(friends))
	for _, f := range friends {
		jobs <- f
	}
	close(jobs)

	var validMu sync.Mutex
	validFriendIDs := map[string]bool{}
	opts := s.circleCrawlOpts(false)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range jobs {
				if ctx.Err() != nil {
					return
				}
				var stPtr *circle.Source
				if st, ok := stored[f.ID]; ok {
					copySt := st
					stPtr = &copySt
				}
				res := circle.CrawlSource(ctx, cfg, f, stPtr, opts)
				if ctx.Err() != nil {
					return
				}

				var persistErr error
				if res.ClearItems {
					persistErr = s.circleRepo.ClearFriendItems(ctx, "scheduler:circle", f.ID, randomMutationKey("ci-clr"))
					if persistErr == nil {
						res.Source.ItemCount = 0
						_, persistErr = s.circleRepo.SaveSource(ctx, "scheduler:circle", res.Source, randomMutationKey("ci-src"))
					}
				} else {
					_, _, persistErr = s.circleRepo.ReplaceFriendItems(ctx, "scheduler:circle", res.Source, res.Items, res.NotModified, randomMutationKey("ci-sync"))
				}

				if persistErr != nil {
					slog.Warn("circle sync persist failed", "friend", f.ID, "err", persistErr)
				}

				if res.Source.State != circle.StateDisabled {
					validMu.Lock()
					validFriendIDs[f.ID] = true
					validMu.Unlock()
				}

				s.circleSyncMu.Lock()
				s.circleSyncState.DoneSources++
				switch {
				case res.Source.State == circle.StateDisabled:
					s.circleSyncState.Disabled++
				case persistErr == nil && res.Source.LastError == "" && (res.Source.State == circle.StateFetchable || res.Source.State == circle.StateExplicitRSS):
					s.circleSyncState.Succeeded++
				default:
					s.circleSyncState.Failed++
				}
				s.circleSyncMu.Unlock()
			}
		}()
	}
	wg.Wait()

	if ctx.Err() != nil {
		finishWithErr("同步已中斷")
		return
	}

	if err := s.circleRepo.PruneExcessItems(ctx, "scheduler:circle", cfg.MaxTotalItems, validFriendIDs, randomMutationKey("ci-prune")); err != nil {
		slog.Warn("circle prune failed", "err", err)
	}
	if err := s.circleRepo.TouchLastSync(ctx, "scheduler:circle", time.Now().UTC(), randomMutationKey("ci-touch")); err != nil {
		slog.Warn("circle touch last sync failed", "err", err)
	}

	itemsTotal := 0
	if list, listErr := s.circleRepo.ListItems(ctx, circle.ItemListFilter{IncludeHidden: false, Page: 1, Limit: 1}, nil); listErr == nil {
		itemsTotal = list.Total
	}

	s.circleSyncMu.Lock()
	s.circleSyncState.Running = false
	s.circleSyncState.FinishedAt = time.Now().UTC()
	s.circleSyncState.ItemsTotal = itemsTotal
	s.circleSyncMu.Unlock()

	slog.Info("circle sync finished", "trigger", trigger, "total", len(friends), "items", itemsTotal)
}

// RunCircleScheduler periodically checks the circle module configuration and
// triggers server-side RSS aggregation when enabled and due.
func (s *Server) RunCircleScheduler(ctx context.Context) {
	if s.publicOnly || s.circleRepo == nil || s.links == nil {
		return
	}
	defer s.StopBackground()

	// Short startup delay so HTTP serving becomes ready immediately.
	startupTimer := time.NewTimer(20 * time.Second)
	select {
	case <-ctx.Done():
		startupTimer.Stop()
		return
	case <-s.circleBgCtx.Done():
		startupTimer.Stop()
		return
	case <-startupTimer.C:
	}

	checkAndRun := func() {
		cfg, err := s.circleRepo.Config(ctx)
		if err != nil || !cfg.Enabled || !cfg.SchedulerEnabled {
			return
		}
		interval := time.Duration(cfg.SyncIntervalMinutes) * time.Minute
		if interval < 15*time.Minute {
			interval = 15 * time.Minute
		}
		if cfg.LastSyncAt.IsZero() || time.Since(cfg.LastSyncAt) >= interval {
			s.startCircleSync("scheduler")
		}
	}

	checkAndRun()

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.circleBgCtx.Done():
			return
		case <-ticker.C:
			checkAndRun()
		}
	}
}

// StopBackground cancels any in-flight circle background sync and waits for it
// to finish before storage providers are closed.
func (s *Server) StopBackground() {
	if s.circleBgCancel != nil {
		s.circleBgCancel()
	}
	s.circleSyncWG.Wait()
}
