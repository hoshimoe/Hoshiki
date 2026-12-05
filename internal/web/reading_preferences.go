package web

import (
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/hoshimoe/hoshiki/internal/store"
)

type readerPreferences struct {
	OpenExternalNewTab *bool  `json:"open_external_new_tab"`
	CommentOrder       string `json:"comment_order"`
	LinksSort          string `json:"links_sort"`
	LinksDirection     string `json:"links_direction"`
	LinksCategory      string `json:"links_category"`
}

type cookieConsent struct {
	Preferences       bool `json:"preferences"`
	ThirdPartyAvatars bool `json:"third_party_avatars"`
}

func readCookieJSON[T any](r *http.Request, name string) T {
	var empty, result T
	cookie, err := r.Cookie(name)
	if err != nil || len(cookie.Value) > 4096 {
		return empty
	}
	value, err := url.PathUnescape(cookie.Value)
	if err != nil || json.Unmarshal([]byte(value), &result) != nil {
		return empty
	}
	return result
}

func visitorConsent(r *http.Request) cookieConsent {
	result := cookieConsent{Preferences: true, ThirdPartyAvatars: true}
	cookie, err := r.Cookie("hoshiki.consent")
	if err != nil || len(cookie.Value) > 4096 {
		return result
	}
	value, err := url.PathUnescape(cookie.Value)
	if err != nil {
		return result
	}
	var parsed cookieConsent
	if json.Unmarshal([]byte(value), &parsed) != nil {
		return result
	}
	return parsed
}

func visitorPreferences(r *http.Request, policy store.ReadingPolicy) readerPreferences {
	var prefs readerPreferences
	if visitorConsent(r).Preferences {
		prefs = readCookieJSON[readerPreferences](r, "hoshiki.preferences")
	}
	if !policy.AllowExternalTargetOverride {
		prefs.OpenExternalNewTab = nil
	}
	prefs.CommentOrder = policy.ResolveCommentOrder(prefs.CommentOrder)
	allowed := false
	for _, value := range policy.AllowedLinksSorts {
		if value == prefs.LinksSort {
			allowed = true
		}
	}
	if !allowed {
		prefs.LinksSort = policy.LinksSort
	}
	if !policy.AllowLinksDirectionOverride || prefs.LinksDirection != "asc" && prefs.LinksDirection != "desc" {
		prefs.LinksDirection = policy.LinksDirection
	}
	if !policy.AllowLinksCategoryFilter || len(prefs.LinksCategory) > 200 {
		prefs.LinksCategory = ""
	}
	return prefs
}

func (s *Server) resolveLinkOptions(r *http.Request) (store.FriendListOptions, error) {
	policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		return store.FriendListOptions{}, err
	}
	prefs := visitorPreferences(r, policy)
	options := store.FriendListOptions{Sort: prefs.LinksSort, Direction: prefs.LinksDirection, Category: prefs.LinksCategory, Page: pageNumber(r), Seed: r.URL.Query().Get("seed")}
	if value := r.URL.Query().Get("sort"); value != "" {
		options.Sort = value
	}
	if value := r.URL.Query().Get("direction"); value != "" {
		options.Direction = value
	}
	if r.URL.Query().Has("category") {
		options.Category = r.URL.Query().Get("category")
	}
	return options, nil
}

func commentOrder(r *http.Request, policy store.ReadingPolicy) string {
	order := visitorPreferences(r, policy).CommentOrder
	if r.URL.Query().Has("order") {
		order = r.URL.Query().Get("order")
	}
	return policy.ResolveCommentOrder(order)
}
