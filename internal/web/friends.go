package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduledata"
)

// friendsModule is the friend-link directory. It mounts the public listing
// API, the management API guarded by links.manage, its admin section and the
// admin browser script. The public page template and its reading options stay
// in the core reading policy so existing pages and exports keep working.
type friendsModule struct{}

// friendRepository is the storage capability the module depends on.
type friendRepository interface {
	Friend(ctx context.Context, id string) (store.Friend, error)
	CreateFriend(ctx context.Context, actor string, in store.FriendInput, key string) (store.Friend, error)
	UpdateFriend(ctx context.Context, actor, id string, expected int64, in store.FriendInput, key string) (store.Friend, error)
	DeleteFriend(ctx context.Context, actor, id string, expected int64, key string) error
	ListFriends(ctx context.Context, page, limit int, publicOnly bool) ([]store.Friend, int, error)
	PublicFriends(ctx context.Context, options store.FriendListOptions) (store.FriendList, error)
}

func (friendsModule) ID() string { return "friends" }

func (friendsModule) Available(db store.Repository) bool {
	if _, ok := db.(moduledata.Provider); ok {
		return true
	}
	_, ok := db.(friendRepository)
	return ok
}

func (friendsModule) Routes(s *Server) {
	s.mux.HandleFunc("GET /api/v1/links", s.publicLinks)
	s.mux.HandleFunc("GET /api/v1/admin/links", s.adminLinks)
	s.mux.HandleFunc("POST /api/v1/admin/links", s.adminLinks)
	s.mux.HandleFunc("GET /api/v1/admin/links/{id}", s.adminLink)
	s.mux.HandleFunc("PUT /api/v1/admin/links/{id}", s.adminLink)
	s.mux.HandleFunc("DELETE /api/v1/admin/links/{id}", s.adminLink)
}

func (friendsModule) AdminAPIPermissions() map[string]string {
	return map[string]string{"links": store.PermissionLinksManage}
}

type publicFriend struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	URL          string    `json:"url"`
	Category     string    `json:"category"`
	Description  string    `json:"description"`
	AvatarURL    string    `json:"avatar_url"`
	IconURL      string    `json:"icon_url"`
	PreviewURL   string    `json:"preview_url"`
	RSSURL       string    `json:"rss_url"`
	CardTemplate string    `json:"card_template,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

func (s *Server) publicLinks(w http.ResponseWriter, r *http.Request) {
	options, err := s.resolveLinkOptions(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	result, err := s.links.PublicFriends(r.Context(), options)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	allowAvatars := s.visitorConsent(r).ThirdPartyAvatars
	items := make([]publicFriend, 0, len(result.Items))
	for _, item := range result.Items {
		avatarURL := item.AvatarURL
		if !allowAvatars && avatarURL != "" && !strings.HasPrefix(avatarURL, "/avatars/") {
			avatarURL = ""
		}
		items = append(items, publicFriend{ID: item.ID, Name: item.Name, URL: item.URL, Category: item.Category, Description: item.Description, AvatarURL: avatarURL, IconURL: item.IconURL, PreviewURL: item.PreviewURL, RSSURL: item.RSSURL, CardTemplate: item.CardTemplate, CreatedAt: item.CreatedAt})
	}
	jsonResponse(w, 200, map[string]any{"items": items, "total": result.Total, "page": result.Page, "page_size": result.PageSize, "sort": result.Sort, "direction": result.Direction, "category": result.Category, "seed": result.Seed, "categories": result.Categories})
}

func (s *Server) adminLinks(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	if r.Method == http.MethodGet {
		limit := 50
		if value := r.URL.Query().Get("limit"); value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < 1 || parsed > 100 {
				s.fail(w, r, 422, "invalid_input")
				return
			}
			limit = parsed
		}
		page := pageNumber(r)
		items, total, err := s.links.ListFriends(r.Context(), page, limit, false)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"items": items, "total": total, "page": page, "page_size": limit})
		return
	}
	var input store.FriendInput
	if err := decode(r, &input); err != nil {
		s.failure(w, r, err)
		return
	}
	item, err := s.links.CreateFriend(r.Context(), identity.MemberID, input, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 201, item)
}

func (s *Server) adminLink(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	id := r.PathValue("id")
	if r.Method == http.MethodGet {
		item, err := s.links.Friend(r.Context(), id)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, item)
		return
	}
	if r.Method == http.MethodDelete {
		var input struct {
			Revision int64 `json:"revision"`
		}
		if err := decode(r, &input); err != nil {
			s.failure(w, r, err)
			return
		}
		if err := s.links.DeleteFriend(r.Context(), identity.MemberID, id, input.Revision, r.Header.Get("Idempotency-Key")); err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, map[string]bool{"deleted": true})
		return
	}
	var input struct {
		store.FriendInput
		Revision int64 `json:"revision"`
	}
	if err := decode(r, &input); err != nil {
		s.failure(w, r, err)
		return
	}
	item, err := s.links.UpdateFriend(r.Context(), identity.MemberID, id, input.Revision, input.FriendInput, r.Header.Get("Idempotency-Key"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, item)
}
