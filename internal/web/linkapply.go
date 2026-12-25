package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/linkapply"
)

// linkapplyModule mounts the standalone friend-link application page, public
// submission/config endpoints, and admin management/settings endpoints.
type linkapplyModule struct{}

func (linkapplyModule) ID() string { return linkapply.ModuleID }

func (linkapplyModule) Available(db store.Repository) bool {
	_, ok := db.(moduledata.Provider)
	return ok
}

func (linkapplyModule) Routes(s *Server) {
	s.mux.HandleFunc("GET /links/apply", s.linkApplyPage)
	s.mux.HandleFunc("GET /links/apply/", s.linkApplyPage)
	s.mux.HandleFunc("GET /api/v1/link-apply/config", s.publicLinkApplyConfig)
	s.mux.HandleFunc("POST /api/v1/link-apply", s.publicLinkApplySubmit)

	s.mux.HandleFunc("GET /api/v1/admin/link-apply/applications", s.adminLinkApplyList)
	s.mux.HandleFunc("GET /api/v1/admin/link-apply/applications/{id}", s.adminLinkApplyItem)
	s.mux.HandleFunc("PUT /api/v1/admin/link-apply/applications/{id}", s.adminLinkApplyItem)
	s.mux.HandleFunc("DELETE /api/v1/admin/link-apply/applications/{id}", s.adminLinkApplyItem)
	s.mux.HandleFunc("POST /api/v1/admin/link-apply/applications/{id}/recheck", s.adminLinkApplyRecheck)
	s.mux.HandleFunc("POST /api/v1/admin/link-apply/applications/{id}/approve", s.adminLinkApplyApprove)
	s.mux.HandleFunc("POST /api/v1/admin/link-apply/applications/{id}/reject", s.adminLinkApplyReject)
	s.mux.HandleFunc("POST /api/v1/admin/link-apply/applications/{id}/revoke", s.adminLinkApplyRevoke)

	s.mux.HandleFunc("GET /api/v1/admin/link-apply-settings", s.adminLinkApplySettings)
	s.mux.HandleFunc("PUT /api/v1/admin/link-apply-settings", s.adminLinkApplySettings)
	s.mux.HandleFunc("POST /api/v1/admin/link-apply-settings/test-fetch", s.adminLinkApplyTestFetch)
}

func (linkapplyModule) AdminAPIPermissions() map[string]string {
	return map[string]string{
		"link-apply":          store.PermissionLinksManage,
		"link-apply-settings": store.PermissionSettingsManage,
	}
}

func resolveLinkApply(ctx context.Context, db store.Repository) (*linkapply.Repository, error) {
	provider, ok := db.(moduledata.Provider)
	if !ok {
		return nil, nil
	}
	return linkapply.Open(ctx, provider)
}

func linkApplyError(err error) error {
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

func randomMutationKey(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func (s *Server) mutationKey(r *http.Request, prefix string) string {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(key) >= 8 && len(key) <= 160 {
		return key
	}
	return randomMutationKey(prefix)
}

func (s *Server) linkApplyVerifyOpts() linkapply.VerifyOptions {
	return linkapply.VerifyOptions{
		FallbackTargetURL: s.cfg.PublicURL,
		AllowLoopback:     s.linkApplyAllowLoopback,
	}
}

func (s *Server) linkApplyPublicConfig(ctx context.Context) (linkapply.PublicConfig, linkapply.Config, error) {
	cfg, err := s.linkApplyRepo.Config(ctx)
	if err != nil {
		return linkapply.PublicConfig{}, linkapply.Config{}, err
	}
	return cfg.Public(s.cfg.Title, s.cfg.PublicURL, s.cfg.Description), cfg, nil
}

func (s *Server) applyLinkApplyContext(ctx context.Context, p *page) error {
	if s.linkApplyRepo == nil {
		return nil
	}
	if p.View != "link-apply" && p.Friends == nil {
		return nil
	}
	pub, _, err := s.linkApplyPublicConfig(ctx)
	if err != nil {
		return err
	}
	p.LinkApply = &pub
	return nil
}

func (s *Server) linkApplyPage(w http.ResponseWriter, r *http.Request) {
	if s.linkApplyRepo == nil {
		s.view(w, r, page{View: "error", Title: "找不到這一頁", Error: "友鏈申請模組目前未啟用"}, http.StatusNotFound)
		return
	}
	pub, _, err := s.linkApplyPublicConfig(r.Context())
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	p := page{
		View:        "link-apply",
		Title:       "申請友鏈",
		Description: "自助提交友情鏈接申請並自動驗證回鏈",
		PageURL:     "/links/apply",
		LinkApply:   &pub,
	}
	s.view(w, r, p, http.StatusOK)
}

func (s *Server) publicLinkApplyConfig(w http.ResponseWriter, r *http.Request) {
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	pub, _, err := s.linkApplyPublicConfig(r.Context())
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	jsonResponse(w, http.StatusOK, pub)
}

type publicCheckReport struct {
	Verified       bool      `json:"verified"`
	FailureCode    string    `json:"failure_code,omitempty"`
	FailureMessage string    `json:"failure_message,omitempty"`
	HTTPStatus     int       `json:"http_status,omitempty"`
	FinalURL       string    `json:"final_url,omitempty"`
	MatchedURL     string    `json:"matched_url,omitempty"`
	MatchedText    string    `json:"matched_text,omitempty"`
	PageTitle      string    `json:"page_title,omitempty"`
	CheckedLinks   int       `json:"checked_links,omitempty"`
	LatencyMs      int64     `json:"latency_ms,omitempty"`
	CheckedAt      time.Time `json:"checked_at,omitempty"`
}

func toPublicCheckReport(r linkapply.CheckReport) publicCheckReport {
	return publicCheckReport{
		Verified:       r.Verified,
		FailureCode:    r.FailureCode,
		FailureMessage: r.FailureMessage,
		HTTPStatus:     r.HTTPStatus,
		FinalURL:       r.FinalURL,
		MatchedURL:     r.MatchedURL,
		MatchedText:    r.MatchedText,
		PageTitle:      r.PageTitle,
		CheckedLinks:   r.CheckedLinks,
		LatencyMs:      r.LatencyMs,
		CheckedAt:      r.CheckedAt,
	}
}

func (s *Server) sameOriginAllowed(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	expected, err := url.Parse(s.cfg.PublicURL)
	if err != nil || expected.Host == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Scheme, expected.Scheme) && strings.EqualFold(parsed.Host, expected.Host)
}

func ValidatePublicProxyURL(raw string, allowLoopback bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 {
		return nil, errors.New("proxy URL invalid")
	}
	pu, err := url.Parse(trimmed)
	if err != nil || pu.Host == "" {
		return nil, errors.New("proxy URL invalid")
	}
	switch strings.ToLower(pu.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errors.New("unsupported proxy scheme")
	}
	if !allowLoopback {
		// Temporarily strip userinfo and normalize scheme for public host/IP validation.
		checkU := &url.URL{Scheme: "http", Host: pu.Host}
		if _, vErr := linkapply.ValidatePublicURL(checkU.String(), false); vErr != nil {
			return nil, vErr
		}
	}
	return pu, nil
}

func redactProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	return u.Redacted()
}

func mergeProxyURL(submitted, stored string) string {
	sub := strings.TrimSpace(submitted)
	old := strings.TrimSpace(stored)
	if sub == "" || old == "" {
		return sub
	}
	su, err := url.Parse(sub)
	if err != nil || su.User == nil {
		return sub
	}
	pass, hasPass := su.User.Password()
	if !hasPass || pass != "xxxxx" {
		return sub
	}
	ou, err := url.Parse(old)
	if err != nil || ou.User == nil {
		return sub
	}
	oldPass, oldHasPass := ou.User.Password()
	if !oldHasPass {
		return sub
	}
	if strings.EqualFold(su.Scheme, ou.Scheme) && strings.EqualFold(su.Host, ou.Host) && su.User.Username() == ou.User.Username() {
		su.User = url.UserPassword(su.User.Username(), oldPass)
		return su.String()
	}
	return sub
}

func (s *Server) hashedClientIP(r *http.Request) string {
	ip := s.clientIP(r)
	if ip == "" {
		return ""
	}
	key := strings.TrimSpace(s.cfg.Secrets.IPHashKey)
	if key == "" {
		key = strings.TrimSpace(s.cfg.Secrets.TokenKey)
	}
	if key == "" {
		key = s.cfg.PublicURL + "\x00linkapply"
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("linkapply\x00"))
	mac.Write([]byte(ip))
	return hex.EncodeToString(mac.Sum(nil)[:8])
}

func (s *Server) friendAlreadyListed(ctx context.Context, rawURL string) (bool, error) {
	if s.links == nil {
		return false, nil
	}
	targetKey := linkapply.CanonicalSiteKey(rawURL)
	if targetKey == "" {
		return false, nil
	}
	for pg := 1; pg <= 20; pg++ {
		items, total, err := s.links.ListFriends(ctx, pg, 100, false)
		if err != nil {
			return false, err
		}
		for _, item := range items {
			if linkapply.CanonicalSiteKey(item.URL) == targetKey {
				return true, nil
			}
		}
		if pg*100 >= total || len(items) == 0 {
			break
		}
	}
	return false, nil
}

func formatApprovedFriendURL(rawSiteURL, publicURL string, appendFrom bool) string {
	trimmed := strings.TrimSpace(rawSiteURL)
	if !appendFrom || trimmed == "" {
		return trimmed
	}
	siteU, err := url.Parse(trimmed)
	if err != nil || siteU.RawQuery != "" {
		return trimmed
	}
	pubU, err := url.Parse(publicURL)
	if err != nil || pubU.Hostname() == "" {
		return trimmed
	}
	q := siteU.Query()
	q.Set("from", strings.ToLower(pubU.Hostname()))
	siteU.RawQuery = q.Encode()
	return siteU.String()
}

func (s *Server) publicLinkApplySubmit(w http.ResponseWriter, r *http.Request) {
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	if !s.sameOriginAllowed(r) {
		s.fail(w, r, http.StatusForbidden, "forbidden")
		return
	}
	if !s.attemptScoped(r, "link-apply", 12) {
		w.Header().Set("Retry-After", "60")
		s.fail(w, r, http.StatusTooManyRequests, "rate_limited")
		return
	}

	cfg, err := s.linkApplyRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	if !cfg.Enabled {
		jsonResponse(w, http.StatusForbidden, map[string]any{
			"ok":      false,
			"code":    "hoshiki.linkapply_closed",
			"message": "本站目前暫停接受自助友鏈申請",
		})
		return
	}

	var in linkapply.ApplicationInput
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	// Honeypot field: reject silent bot submissions without making outbound calls.
	if strings.TrimSpace(in.Website) != "" {
		s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
		return
	}
	if err := linkapply.ValidateApplicationInput(&in); err != nil {
		jsonResponse(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":      false,
			"code":    "hoshiki.invalid_input",
			"message": "申請表單欄位格式有誤，請檢查網站名稱、網址、驗證頁與選填欄位",
		})
		return
	}

	opts := s.linkApplyVerifyOpts()
	siteU, err := linkapply.ValidatePublicURL(in.URL, opts.AllowLoopback)
	if err != nil {
		jsonResponse(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":      false,
			"code":    "hoshiki.invalid_url",
			"message": "網站網址無效或指向受限制位址：" + err.Error(),
		})
		return
	}
	verifyU, err := linkapply.ValidatePublicURL(in.VerifyURL, opts.AllowLoopback)
	if err != nil {
		jsonResponse(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":      false,
			"code":    "hoshiki.invalid_url",
			"message": "驗證頁網址無效或指向受限制位址：" + err.Error(),
		})
		return
	}
	if strings.TrimSpace(in.AvatarURL) != "" {
		if _, err := linkapply.ValidatePublicURL(in.AvatarURL, opts.AllowLoopback); err != nil {
			jsonResponse(w, http.StatusUnprocessableEntity, map[string]any{
				"ok":      false,
				"code":    "hoshiki.invalid_url",
				"message": "頭像網址無效或指向受限制位址：" + err.Error(),
			})
			return
		}
	}
	var rssU *url.URL
	if strings.TrimSpace(in.RSSURL) != "" {
		rssU, err = linkapply.ValidatePublicURL(in.RSSURL, opts.AllowLoopback)
		if err != nil {
			jsonResponse(w, http.StatusUnprocessableEntity, map[string]any{
				"ok":      false,
				"code":    "hoshiki.invalid_url",
				"message": "RSS 網址無效或指向受限制位址：" + err.Error(),
			})
			return
		}
	}
	domain, same := linkapply.SameDomain(siteU, verifyU, cfg.SameDomainMode)
	if !same {
		msg := "驗證頁必須與申請網站位於同一主網域下"
		if cfg.SameDomainMode == linkapply.SameDomainExactHost {
			msg = "驗證頁必須與申請網站使用相同主機網域"
		}
		jsonResponse(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":           false,
			"code":         "hoshiki.same_domain_mismatch",
			"failure_code": "same_domain_mismatch",
			"message":      msg,
		})
		return
	}

	listed, err := s.friendAlreadyListed(r.Context(), in.URL)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if listed {
		jsonResponse(w, http.StatusConflict, map[string]any{
			"ok":      false,
			"code":    "hoshiki.already_listed",
			"message": "這個網站已經在友人帳列表中了，無需重複申請",
		})
		return
	}

	// Enforce per-domain cooldown (full cooldown after accepted/pending; short 30s
	// throttle after failed attempts so genuine bloggers can fix and retry soon).
	if cfg.CooldownMinutes > 0 {
		latest, found, err := s.linkApplyRepo.LatestByDomain(r.Context(), domain)
		if err != nil {
			s.failure(w, r, linkApplyError(err))
			return
		}
		if found {
			wait := time.Duration(cfg.CooldownMinutes) * time.Minute
			if latest.Status == linkapply.StatusFailed {
				if wait > 30*time.Second {
					wait = 30 * time.Second
				}
			}
			if elapsed := time.Since(latest.CreatedAt); elapsed < wait {
				remain := int((wait - elapsed).Seconds()) + 1
				w.Header().Set("Retry-After", strconv.Itoa(remain))
				jsonResponse(w, http.StatusTooManyRequests, map[string]any{
					"ok":            false,
					"code":          "hoshiki.domain_cooldown",
					"retry_seconds": remain,
					"message":       fmt.Sprintf("此網域剛送出過申請，請於 %d 秒後再試", remain),
				})
				return
			}
		}
	}

	// Perform outbound HTTP backlink verification OUTSIDE any database transaction.
	report := linkapply.Verify(r.Context(), cfg, in.URL, in.VerifyURL, opts)

	app := linkapply.Application{
		Name:         in.Name,
		URL:          in.URL,
		VerifyURL:    in.VerifyURL,
		Domain:       domain,
		Description:  in.Description,
		AvatarURL:    in.AvatarURL,
		RSSURL:       in.RSSURL,
		ContactEmail: in.ContactEmail,
		Note:         in.Note,
		IPHash:       s.hashedClientIP(r),
		LastCheck:    report,
		CheckCount:   1,
	}

	if report.Verified {
		allowAuto := cfg.AutoApprove && s.links != nil
		if allowAuto && rssU != nil {
			if _, sameRSS := linkapply.SameDomain(siteU, rssU, cfg.SameDomainMode); !sameRSS {
				allowAuto = false
			}
		}
		if allowAuto {
			friendIn := store.FriendInput{
				Name:        in.Name,
				URL:         formatApprovedFriendURL(in.URL, s.cfg.PublicURL, cfg.AppendFromParam),
				Category:    cfg.DefaultCategory,
				Description: in.Description,
				AvatarURL:   in.AvatarURL,
				RSSURL:      in.RSSURL,
				Visible:     cfg.DefaultVisible,
				SortOrder:   cfg.DefaultSortOrder,
			}
			friend, createErr := s.links.CreateFriend(r.Context(), "module:linkapply", friendIn, randomMutationKey("la-friend"))
			if createErr != nil {
				s.failure(w, r, createErr)
				return
			}
			app.Status = linkapply.StatusAutoApproved
			app.FriendID = friend.ID
		} else {
			app.Status = linkapply.StatusPending
		}

		saved, saveErr := s.linkApplyRepo.Create(r.Context(), "public:linkapply", app, s.mutationKey(r, "la-app"))
		if saveErr != nil {
			s.failure(w, r, linkApplyError(saveErr))
			return
		}
		autoApproved := saved.Status == linkapply.StatusAutoApproved
		msg := "回鏈驗證成功！你的友鏈已自動通過並加入友人帳"
		if !autoApproved {
			msg = "回鏈驗證成功！你的申請已送出，等待站長手動核准後即會顯示於友人帳"
		}
		jsonResponse(w, http.StatusCreated, map[string]any{
			"ok":             true,
			"status":         saved.Status,
			"auto_approved":  autoApproved,
			"application_id": saved.ID,
			"friend_id":      saved.FriendID,
			"message":        msg,
			"check":          toPublicCheckReport(report),
		})
		return
	}

	app.Status = linkapply.StatusFailed
	var appID string
	if cfg.RecordFailedAttempts {
		if saved, saveErr := s.linkApplyRepo.Create(r.Context(), "public:linkapply", app, s.mutationKey(r, "la-fail")); saveErr == nil {
			appID = saved.ID
		}
	}
	jsonResponse(w, http.StatusUnprocessableEntity, map[string]any{
		"ok":             false,
		"status":         linkapply.StatusFailed,
		"code":           "hoshiki.backlink_not_verified",
		"failure_code":   report.FailureCode,
		"application_id": appID,
		"message":        report.FailureMessage,
		"check":          toPublicCheckReport(report),
	})
}

// ----- Admin API handlers ----------------------------------------------------

func (s *Server) adminLinkApplyList(w http.ResponseWriter, r *http.Request) {
	if s.identity(w, r, true, false) == nil {
		return
	}
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
			return
		}
		limit = parsed
	}
	result, err := s.linkApplyRepo.List(r.Context(), linkapply.ListFilter{
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
		Query:  strings.TrimSpace(r.URL.Query().Get("q")),
		Page:   pageNumber(r),
		Limit:  limit,
	})
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	jsonResponse(w, http.StatusOK, result)
}

func (s *Server) adminLinkApplyItem(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	id := r.PathValue("id")
	switch r.Method {
	case http.MethodGet:
		item, err := s.linkApplyRepo.Get(r.Context(), id)
		if err != nil {
			s.failure(w, r, linkApplyError(err))
			return
		}
		jsonResponse(w, http.StatusOK, item)
	case http.MethodPut:
		var in struct {
			Revision    int64  `json:"revision"`
			Name        string `json:"name"`
			URL         string `json:"url"`
			VerifyURL   string `json:"verify_url"`
			Description string `json:"description"`
			AvatarURL   string `json:"avatar_url"`
			RSSURL      string `json:"rss_url"`
			Category    string `json:"category"`
			AdminNote   string `json:"admin_note"`
		}
		if err := decode(r, &in); err != nil {
			s.failure(w, r, err)
			return
		}
		valIn := linkapply.ApplicationInput{
			Name:        in.Name,
			URL:         in.URL,
			VerifyURL:   in.VerifyURL,
			Description: in.Description,
			AvatarURL:   in.AvatarURL,
			RSSURL:      in.RSSURL,
		}
		if err := linkapply.ValidateApplicationInput(&valIn); err != nil || len(in.AdminNote) > 1000 {
			s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
			return
		}
		siteU, err := linkapply.ValidatePublicURL(valIn.URL, s.linkApplyAllowLoopback)
		if err != nil {
			s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
			return
		}
		updated, err := s.linkApplyRepo.Update(r.Context(), identity.MemberID, "application.edit", id, in.Revision, s.mutationKey(r, "la-edit"), func(app *linkapply.Application) error {
			app.Name = valIn.Name
			app.URL = valIn.URL
			app.VerifyURL = valIn.VerifyURL
			app.Domain = linkapply.RegistrableDomain(siteU.Hostname())
			app.Description = valIn.Description
			app.AvatarURL = valIn.AvatarURL
			app.RSSURL = valIn.RSSURL
			app.AdminNote = strings.TrimSpace(in.AdminNote)
			return nil
		})
		if err != nil {
			s.failure(w, r, linkApplyError(err))
			return
		}
		jsonResponse(w, http.StatusOK, updated)
	case http.MethodDelete:
		var in struct {
			Revision int64 `json:"revision"`
		}
		if err := decode(r, &in); err != nil {
			s.failure(w, r, err)
			return
		}
		if err := s.linkApplyRepo.Delete(r.Context(), identity.MemberID, id, in.Revision, s.mutationKey(r, "la-del")); err != nil {
			s.failure(w, r, linkApplyError(err))
			return
		}
		jsonResponse(w, http.StatusOK, map[string]bool{"deleted": true})
	}
}

func (s *Server) adminLinkApplyRecheck(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	id := r.PathValue("id")
	var in struct {
		Revision  int64  `json:"revision"`
		URL       string `json:"url"`
		VerifyURL string `json:"verify_url"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	current, err := s.linkApplyRepo.Get(r.Context(), id)
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	cfg, err := s.linkApplyRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	siteURL := strings.TrimSpace(in.URL)
	if siteURL == "" {
		siteURL = current.URL
	}
	verifyURL := strings.TrimSpace(in.VerifyURL)
	if verifyURL == "" {
		verifyURL = current.VerifyURL
	}
	// Run outbound verification OUTSIDE database transaction.
	report := linkapply.Verify(r.Context(), cfg, siteURL, verifyURL, s.linkApplyVerifyOpts())

	updated, err := s.linkApplyRepo.Update(r.Context(), identity.MemberID, "application.recheck", id, in.Revision, s.mutationKey(r, "la-recheck"), func(app *linkapply.Application) error {
		app.URL = siteURL
		app.VerifyURL = verifyURL
		if u, uErr := url.Parse(siteURL); uErr == nil && u.Hostname() != "" {
			app.Domain = linkapply.RegistrableDomain(u.Hostname())
		}
		app.LastCheck = report
		app.CheckCount++
		if app.Status == linkapply.StatusFailed && report.Verified {
			app.Status = linkapply.StatusPending
		}
		return nil
	})
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"application": updated, "check": report})
}

func (s *Server) adminLinkApplyApprove(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	id := r.PathValue("id")
	var in struct {
		Revision    int64  `json:"revision"`
		Name        string `json:"name"`
		URL         string `json:"url"`
		VerifyURL   string `json:"verify_url"`
		Description string `json:"description"`
		AvatarURL   string `json:"avatar_url"`
		RSSURL      string `json:"rss_url"`
		Category    string `json:"category"`
		AdminNote   string `json:"admin_note"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	current, err := s.linkApplyRepo.Get(r.Context(), id)
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	if in.Revision > 0 && current.Revision != in.Revision {
		s.fail(w, r, http.StatusConflict, "revision_conflict")
		return
	}
	cfg, err := s.linkApplyRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = current.Name
	}
	siteURL := strings.TrimSpace(in.URL)
	if siteURL == "" {
		siteURL = current.URL
	}
	verifyURL := strings.TrimSpace(in.VerifyURL)
	if verifyURL == "" {
		verifyURL = current.VerifyURL
	}
	desc := strings.TrimSpace(in.Description)
	if in.Description == "" && in.Name == "" {
		desc = current.Description
	}
	avatarURL := strings.TrimSpace(in.AvatarURL)
	if in.AvatarURL == "" && in.Name == "" {
		avatarURL = current.AvatarURL
	}
	rssURL := strings.TrimSpace(in.RSSURL)
	if in.RSSURL == "" && in.Name == "" {
		rssURL = current.RSSURL
	}
	valIn := linkapply.ApplicationInput{
		Name:        name,
		URL:         siteURL,
		VerifyURL:   verifyURL,
		Description: desc,
		AvatarURL:   avatarURL,
		RSSURL:      rssURL,
	}
	if err := linkapply.ValidateApplicationInput(&valIn); err != nil {
		s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
		return
	}
	category := strings.TrimSpace(in.Category)
	if category == "" {
		category = cfg.DefaultCategory
	}

	friendID := current.FriendID
	var createdFriend *store.Friend
	if friendID == "" && s.links != nil {
		friendIn := store.FriendInput{
			Name:        valIn.Name,
			URL:         formatApprovedFriendURL(valIn.URL, s.cfg.PublicURL, cfg.AppendFromParam),
			Category:    category,
			Description: valIn.Description,
			AvatarURL:   valIn.AvatarURL,
			RSSURL:      valIn.RSSURL,
			Visible:     cfg.DefaultVisible,
			SortOrder:   cfg.DefaultSortOrder,
		}
		friend, createErr := s.links.CreateFriend(r.Context(), identity.MemberID, friendIn, randomMutationKey("la-approve"))
		if createErr != nil {
			s.failure(w, r, createErr)
			return
		}
		friendID = friend.ID
		createdFriend = &friend
	}

	updated, err := s.linkApplyRepo.Update(r.Context(), identity.MemberID, "application.approve", id, current.Revision, s.mutationKey(r, "la-approve"), func(app *linkapply.Application) error {
		app.Name = valIn.Name
		app.URL = valIn.URL
		app.VerifyURL = valIn.VerifyURL
		if u, uErr := url.Parse(valIn.URL); uErr == nil && u.Hostname() != "" {
			app.Domain = linkapply.RegistrableDomain(u.Hostname())
		}
		app.Description = valIn.Description
		app.AvatarURL = valIn.AvatarURL
		app.RSSURL = valIn.RSSURL
		app.AdminNote = strings.TrimSpace(in.AdminNote)
		app.FriendID = friendID
		app.Status = linkapply.StatusApproved
		return nil
	})
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"application": updated, "friend": createdFriend})
}

func (s *Server) adminLinkApplyReject(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	id := r.PathValue("id")
	var in struct {
		Revision  int64  `json:"revision"`
		AdminNote string `json:"admin_note"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	if len(in.AdminNote) > 1000 {
		s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
		return
	}
	updated, err := s.linkApplyRepo.Update(r.Context(), identity.MemberID, "application.reject", id, in.Revision, s.mutationKey(r, "la-reject"), func(app *linkapply.Application) error {
		app.Status = linkapply.StatusRejected
		app.AdminNote = strings.TrimSpace(in.AdminNote)
		return nil
	})
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"application": updated})
}

func (s *Server) adminLinkApplyRevoke(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	id := r.PathValue("id")
	var in struct {
		Revision     int64  `json:"revision"`
		AdminNote    string `json:"admin_note"`
		DeleteFriend bool   `json:"delete_friend"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	current, err := s.linkApplyRepo.Get(r.Context(), id)
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	if in.Revision > 0 && current.Revision != in.Revision {
		s.fail(w, r, http.StatusConflict, "revision_conflict")
		return
	}

	friendRemoved := false
	if current.FriendID != "" && s.links != nil {
		friend, getErr := s.links.Friend(r.Context(), current.FriendID)
		if getErr == nil {
			if in.DeleteFriend {
				if delErr := s.links.DeleteFriend(r.Context(), identity.MemberID, friend.ID, friend.Revision, randomMutationKey("la-revoke")); delErr != nil && !errors.Is(delErr, store.ErrNotFound) {
					s.failure(w, r, delErr)
					return
				}
				friendRemoved = true
			} else {
				hideIn := store.FriendInput{
					Name:         friend.Name,
					URL:          friend.URL,
					Category:     friend.Category,
					Description:  friend.Description,
					AvatarURL:    friend.AvatarURL,
					IconURL:      friend.IconURL,
					PreviewURL:   friend.PreviewURL,
					RSSURL:       friend.RSSURL,
					CardTemplate: friend.CardTemplate,
					Visible:      false,
					SortOrder:    friend.SortOrder,
				}
				if _, updErr := s.links.UpdateFriend(r.Context(), identity.MemberID, friend.ID, friend.Revision, hideIn, randomMutationKey("la-hide")); updErr != nil {
					s.failure(w, r, updErr)
					return
				}
			}
		} else if errors.Is(getErr, store.ErrNotFound) {
			friendRemoved = true
		} else {
			s.failure(w, r, getErr)
			return
		}
	}

	updated, err := s.linkApplyRepo.Update(r.Context(), identity.MemberID, "application.revoke", id, current.Revision, s.mutationKey(r, "la-revoke"), func(app *linkapply.Application) error {
		app.Status = linkapply.StatusRevoked
		if strings.TrimSpace(in.AdminNote) != "" {
			app.AdminNote = strings.TrimSpace(in.AdminNote)
		}
		if friendRemoved {
			app.FriendID = ""
		}
		return nil
	})
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{"application": updated, "friend_removed": friendRemoved})
}

func (s *Server) adminLinkApplySettings(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	if r.Method == http.MethodGet {
		cfg, err := s.linkApplyRepo.Config(r.Context())
		if err != nil {
			s.failure(w, r, linkApplyError(err))
			return
		}
		cfg.ProxyURL = redactProxyURL(cfg.ProxyURL)
		jsonResponse(w, http.StatusOK, cfg)
		return
	}
	var in struct {
		linkapply.ConfigInput
		Revision int64 `json:"revision"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	if current, curErr := s.linkApplyRepo.Config(r.Context()); curErr == nil {
		in.ProxyURL = mergeProxyURL(in.ProxyURL, current.ProxyURL)
		if !identity.IsAdmin && !s.linkApplyAllowLoopback && in.ProxyURL != "" && in.ProxyURL != current.ProxyURL {
			if _, pErr := ValidatePublicProxyURL(in.ProxyURL, false); pErr != nil {
				s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
				return
			}
		}
	}
	saved, err := s.linkApplyRepo.SaveConfig(r.Context(), identity.MemberID, in.Revision, in.ConfigInput, s.mutationKey(r, "la-cfg"))
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	saved.ProxyURL = redactProxyURL(saved.ProxyURL)
	jsonResponse(w, http.StatusOK, saved)
}

func (s *Server) adminLinkApplyTestFetch(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	if s.linkApplyRepo == nil {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	var in struct {
		URL    string `json:"url"`
		Config *struct {
			linkapply.ConfigInput
			Revision int64 `json:"revision"`
		} `json:"config"`
	}
	if err := decode(r, &in); err != nil {
		s.failure(w, r, err)
		return
	}
	if strings.TrimSpace(in.URL) == "" {
		s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
		return
	}
	cfg, err := s.linkApplyRepo.Config(r.Context())
	if err != nil {
		s.failure(w, r, linkApplyError(err))
		return
	}
	if in.Config != nil {
		draft := in.Config.ConfigInput
		draft.ProxyURL = mergeProxyURL(draft.ProxyURL, cfg.ProxyURL)
		if !identity.IsAdmin && !s.linkApplyAllowLoopback && draft.ProxyURL != "" && draft.ProxyURL != cfg.ProxyURL {
			if _, pErr := ValidatePublicProxyURL(draft.ProxyURL, false); pErr != nil {
				s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
				return
			}
		}
		if err := linkapply.ValidateConfig(&draft); err != nil {
			s.failure(w, r, linkApplyError(err))
			return
		}
		cfg.ConfigInput = draft
	}
	report := linkapply.TestFetch(r.Context(), cfg, in.URL, s.linkApplyVerifyOpts())
	jsonResponse(w, http.StatusOK, report)
}
