package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hoshimoe/hoshiki/adminui"
	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/render"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/internal/theme"
	"github.com/hoshimoe/hoshiki/internal/transfer"
	hmedia "github.com/hoshimoe/hoshiki/media"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/modules/circle"
	"github.com/hoshimoe/hoshiki/modules/linkapply"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

type Server struct {
	cfg                    config.Config
	db                     store.Repository
	blobs                  hmedia.BlobStore
	links                  store.FriendRepository
	noticesRepo            store.NoticeRepository
	linkApplyRepo          *linkapply.Repository
	linkApplyAllowLoopback bool
	circleRepo             *circle.Repository
	circleAllowLoopback    bool
	circleSyncMu           sync.Mutex
	circleSyncState        circleSyncStatus
	circleSyncWG           sync.WaitGroup
	circleBgCtx            context.Context
	circleBgCancel         context.CancelFunc
	auth                   auth.Service
	themes                 *theme.Registry
	renderer               render.Renderer
	mux                    *http.ServeMux
	uploads                chan struct{}
	exports                chan struct{}
	limiterMu              sync.Mutex
	attempts               map[string][]time.Time
	publicOnly             bool
	avatars                *avatarCache
	search                 publicSearchIndex
	operatorNonces         operatorNonceCache
	// Feature modules and the admin shell assembled from core and modules.
	modules             []module
	adminSections       []adminSection
	adminAPIPermissions map[string]string
	adminTemplate       *template.Template
	dataModules         []modules.Manifest
	disabledDataModules []modules.Manifest
	moduleRuntime       *modules.Runtime
	adminContributions  map[string]*adminui.Contribution
	moduleTemplates     map[string]*template.Template
	moduleAssets        map[string]map[string]adminui.Asset
	moduleCompiled      map[string]map[string]*compiledAsset
	staticAssets        *assetStore
	entryHTMLCache      *renderHTMLCache
	previewSnapshots    *previewSnapshotStore
}

func NewPublicReadOnly(cfg config.Config, db store.Repository, manager auth.Service) (*Server, error) {
	return NewPublicReadOnlyContext(context.Background(), cfg, db, manager)
}

func NewPublicReadOnlyContext(ctx context.Context, cfg config.Config, db store.Repository, manager auth.Service) (*Server, error) {
	return newContextWithModules(ctx, cfg, db, manager, nil, false, true)
}

func New(cfg config.Config, db store.Repository, manager auth.Service) (*Server, error) {
	return NewContext(context.Background(), cfg, db, manager)
}

func NewContext(ctx context.Context, cfg config.Config, db store.Repository, manager auth.Service) (*Server, error) {
	return newContextWithModules(ctx, cfg, db, manager, nil, false, false)
}

func NewContextWithModules(ctx context.Context, cfg config.Config, db store.Repository, manager auth.Service, manifests []modules.Manifest, publicOnly bool) (*Server, error) {
	return NewContextWithExtensions(ctx, cfg, db, manager, manifests, nil, publicOnly)
}

func NewContextWithExtensions(ctx context.Context, cfg config.Config, db store.Repository, manager auth.Service, manifests []modules.Manifest, contributions map[string]*adminui.Contribution, publicOnly bool) (*Server, error) {
	return newContextWithContributions(ctx, cfg, db, manager, manifests, contributions, true, publicOnly)
}

// SetMediaStore replaces the default local media directory store with an
// externally managed BlobStore. Call before serving requests.
func (s *Server) SetMediaStore(blobs hmedia.BlobStore) {
	if blobs != nil {
		s.blobs = blobs
	}
}

func newContextWithModules(ctx context.Context, cfg config.Config, db store.Repository, manager auth.Service, manifests []modules.Manifest, explicit, publicOnly bool) (*Server, error) {
	return newContextWithContributions(ctx, cfg, db, manager, manifests, nil, explicit, publicOnly)
}

func newContextWithContributions(ctx context.Context, cfg config.Config, db store.Repository, manager auth.Service, manifests []modules.Manifest, contributions map[string]*adminui.Contribution, explicit, publicOnly bool) (*Server, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, db: db, blobs: hmedia.LocalDir(cfg.MediaDir), auth: manager, mux: http.NewServeMux(), uploads: make(chan struct{}, 2), exports: make(chan struct{}, 1), attempts: map[string][]time.Time{}, avatars: newAvatarCacheWithConfig(cfg), entryHTMLCache: newRenderHTMLCache(256), previewSnapshots: newPreviewSnapshotStore()}
	s.circleBgCtx, s.circleBgCancel = context.WithCancel(context.Background())
	s.publicOnly = publicOnly
	s.adminContributions = map[string]*adminui.Contribution{}
	for id, c := range contributions {
		if c != nil {
			s.adminContributions[id] = adminui.Copy(c)
		}
	}
	defaults, err := modules.New(modules.Builtins()...)
	if err != nil {
		return nil, err
	}
	for id, c := range defaults.Administration() {
		if _, ok := s.adminContributions[id]; !ok {
			s.adminContributions[id] = c
		}
	}
	featureModules := builtinModules()
	enableFriends := !explicit
	enableNotices := !explicit
	enableLinkApply := !explicit
	enableCircle := !explicit
	if explicit {
		enabled := map[string]bool{}
		for _, m := range manifests {
			enabled[m.ID] = true
		}
		for id := range s.adminContributions {
			if !enabled[id] {
				delete(s.adminContributions, id)
			}
		}
		enableFriends = enabled["friends"]
		enableNotices = enabled[notices.ModuleID]
		enableLinkApply = enabled[linkapply.ModuleID]
		enableCircle = enabled[circle.ModuleID]
		featureModules = nil
		for _, m := range builtinModules() {
			if enabled[m.ID()] {
				featureModules = append(featureModules, m)
			}
		}
		if !enabled["friends"] {
			s.links = nil
		}
		if !enabled[notices.ModuleID] {
			s.noticesRepo = nil
		}
		if !enabled[linkapply.ModuleID] {
			s.linkApplyRepo = nil
		}
		if !enabled[circle.ModuleID] {
			s.circleRepo = nil
		}
		s.SetDataModules(manifests)
	}
	if enableFriends {
		links, err := resolveFriends(ctx, db)
		if err != nil {
			return nil, err
		}
		s.links = links
	}
	if enableNotices {
		repo, err := resolveNotices(ctx, db)
		if err != nil {
			return nil, err
		}
		s.noticesRepo = repo
	}
	if enableLinkApply {
		repo, err := resolveLinkApply(ctx, db)
		if err != nil {
			return nil, err
		}
		s.linkApplyRepo = repo
	}
	if enableCircle {
		repo, err := resolveCircle(ctx, db)
		if err != nil {
			return nil, err
		}
		s.circleRepo = repo
	}
	if !explicit {
		_, hasModuleData := db.(moduledata.Provider)
		for _, registration := range modules.Builtins() {
			if hasModuleData || (registration.Manifest.ID == "friends" && s.links != nil) || (registration.Manifest.ID == notices.ModuleID && s.noticesRepo != nil) || (registration.Manifest.ID == linkapply.ModuleID && s.linkApplyRepo != nil) || (registration.Manifest.ID == circle.ModuleID && s.circleRepo != nil) {
				s.dataModules = append(s.dataModules, registration.Manifest)
			}
		}
	}
	if s.links == nil {
		delete(s.adminContributions, "friends")
	}
	if s.noticesRepo == nil {
		delete(s.adminContributions, notices.ModuleID)
	}
	if s.linkApplyRepo == nil {
		delete(s.adminContributions, linkapply.ModuleID)
	}
	if s.circleRepo == nil {
		delete(s.adminContributions, circle.ModuleID)
	}

	static, _ := fs.Sub(assets, "assets")
	s.staticAssets = newAssetStore(static, render.HighlightStyles())
	s.themes, err = ThemeRegistry(cfg)
	if err != nil {
		return nil, err
	}
	s.renderer, err = render.LoadPlugins(cfg.PluginsDir)
	if err != nil {
		return nil, err
	}
	if err := s.RebuildPublicSearch(ctx); err != nil {
		return nil, err
	}
	s.mux.HandleFunc("GET /search", s.searchPage)
	s.mux.HandleFunc("GET /search/index.json", s.publicSearchIndex)
	s.mux.HandleFunc("GET /people/{key}", s.memberProfile)
	s.mux.HandleFunc("GET /people/{key}/", s.memberProfile)
	s.mux.HandleFunc("GET /assets/", s.serveStaticAsset)
	s.mux.HandleFunc("GET /assets/modules/{module}/{asset...}", s.moduleAsset)
	// Keep the historical built-in asset URL for existing clients and themes.
	s.mux.HandleFunc("GET /assets/admin-links.js", s.legacyFriendAsset)
	s.mux.HandleFunc("GET /assets/code-highlight.css", func(w http.ResponseWriter, r *http.Request) {
		if s.staticAssets.serve(w, r, "code-highlight.css", false) {
			return
		}
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, render.HighlightStyles())
	})
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	s.mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	s.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ready(r.Context()); err != nil {
			s.fail(w, r, 503, "storage_unavailable")
			return
		}
		w.Write([]byte("ok"))
	})
	s.mux.HandleFunc("GET /login", s.loginPage)
	s.mux.HandleFunc("GET /auth/login", func(w http.ResponseWriter, r *http.Request) {
		if !s.attemptScoped(r, "login", 20) {
			s.fail(w, r, 429, "rate_limited")
			return
		}
		manager.Login(w, r)
	})
	s.mux.HandleFunc("GET /auth/callback", func(w http.ResponseWriter, r *http.Request) {
		if !s.attemptScoped(r, "auth-callback", 40) {
			s.fail(w, r, 429, "rate_limited")
			return
		}
		manager.Callback(w, r)
	})
	s.mux.HandleFunc("POST /auth/logout", manager.Logout)
	s.mux.HandleFunc("GET "+auth.LoggedOutPath, s.loggedOut)
	s.mux.HandleFunc("GET /api/v1/me", s.me)
	s.mux.HandleFunc("GET /api/v1/entries/{id}/comments", s.comments)
	s.mux.HandleFunc("GET /comment-avatars/{id}", s.legacyCommentAvatar)
	s.mux.HandleFunc("GET /avatars/{hash}", s.avatarProxy)
	s.mux.HandleFunc("POST /api/v1/entries/{id}/comments", s.addComment)
	s.mux.HandleFunc("DELETE /api/v1/comments/{id}", s.deleteComment)
	s.mux.HandleFunc("GET /api/v1/notifications/preferences", s.notificationPreferences)
	s.mux.HandleFunc("PUT /api/v1/notifications/preferences", s.notificationPreferences)
	s.mux.HandleFunc("POST /api/v1/notifications/verification", s.notificationVerification)
	s.mux.HandleFunc("POST /api/v1/notifications/verify", func(w http.ResponseWriter, r *http.Request) {
		if !s.attemptScoped(r, "notify-verify", 20) {
			s.fail(w, r, 429, "rate_limited")
			return
		}
		s.notificationVerify(w, r)
	})
	s.mux.HandleFunc("POST /api/v1/notifications/unsubscribe", func(w http.ResponseWriter, r *http.Request) {
		if !s.attemptScoped(r, "notify-unsub", 30) {
			s.fail(w, r, 429, "rate_limited")
			return
		}
		s.notificationUnsubscribe(w, r)
	})
	s.mux.HandleFunc("GET /api/v1/admin/entries", s.adminEntries)
	s.mux.HandleFunc("GET /api/v1/admin/roles", s.accessPolicy)
	s.mux.HandleFunc("PUT /api/v1/admin/roles", s.accessPolicy)
	s.mux.HandleFunc("GET /api/v1/admin/site-layout", s.siteLayoutSettings)
	s.mux.HandleFunc("PUT /api/v1/admin/site-layout", s.siteLayoutSettings)
	s.mux.HandleFunc("GET /api/v1/admin/page-options", s.pageOptions)
	s.mux.HandleFunc("GET /api/v1/admin/page-templates", s.pageTemplatesAPI)
	s.mux.HandleFunc("GET /api/v1/admin/categories", s.categories)
	s.mux.HandleFunc("POST /api/v1/admin/categories", s.categories)
	s.mux.HandleFunc("PUT /api/v1/admin/categories/{id}", s.categoryItem)
	s.mux.HandleFunc("DELETE /api/v1/admin/categories/{id}", s.categoryItem)
	s.mux.HandleFunc("GET /api/v1/admin/taxonomies", s.adminTaxonomies)
	s.mux.HandleFunc("GET /api/v1/admin/members", s.accessMembers)
	s.mux.HandleFunc("PUT /api/v1/admin/members/{id}/roles", s.accessMembers)
	s.mux.HandleFunc("DELETE /api/v1/admin/members/{id}", s.deleteMember)
	s.mux.HandleFunc("GET /api/v1/entries", s.adminEntries)
	s.mux.HandleFunc("POST /api/v1/entries", func(w http.ResponseWriter, r *http.Request) {
		if !s.attemptScoped(r, "entries-write", 120) {
			s.fail(w, r, 429, "rate_limited")
			return
		}
		s.saveEntry(w, r)
	})
	s.mux.HandleFunc("GET /api/v1/entries/{id}", s.adminEntry)
	s.mux.HandleFunc("GET /api/v1/entries/{id}/revisions", s.entryRevisions)
	s.mux.HandleFunc("GET /api/v1/entries/{id}/revisions/{revision}", s.entryRevisions)
	s.mux.HandleFunc("PUT /api/v1/entries/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.attemptScoped(r, "entries-write", 120) {
			s.fail(w, r, 429, "rate_limited")
			return
		}
		s.saveEntry(w, r)
	})
	s.mux.HandleFunc("POST /api/v1/entries/{id}/{action}", s.entryAction)
	s.mux.HandleFunc("DELETE /api/v1/entries/{id}", s.deleteEntry)
	s.mux.HandleFunc("GET /api/v1/admin/plugins", s.adminPlugins)
	s.mux.HandleFunc("POST /api/v1/admin/entries", s.saveEntry)
	s.mux.HandleFunc("GET /api/v1/admin/entries/{id}", s.adminEntry)
	s.mux.HandleFunc("GET /api/v1/admin/entries/{id}/revisions", s.entryRevisions)
	s.mux.HandleFunc("GET /api/v1/admin/entries/{id}/revisions/{revision}", s.entryRevisions)
	s.mux.HandleFunc("PUT /api/v1/admin/entries/{id}", s.saveEntry)
	s.mux.HandleFunc("DELETE /api/v1/admin/entries/{id}", s.deleteEntry)
	s.mux.HandleFunc("POST /api/v1/admin/entries/{id}/{action}", s.entryAction)
	s.mux.HandleFunc("POST /api/v1/admin/preview", s.preview)
	s.mux.HandleFunc("POST /api/v1/admin/preview/session", s.createPreviewSession)
	s.mux.HandleFunc("GET /admin/preview/entry/{id}", s.adminPreviewEntry)
	s.mux.HandleFunc("GET /admin/preview/{token}", s.adminPreviewSession)
	s.mux.HandleFunc("GET /api/v1/admin/comments", s.adminComments)
	s.mux.HandleFunc("POST /api/v1/admin/comments", s.moderate)
	s.mux.HandleFunc("PUT /api/v1/admin/members/{id}/restriction", s.restrict)
	s.mux.HandleFunc("DELETE /api/v1/admin/members/{id}/restriction", s.restrict)
	s.mux.HandleFunc("GET /api/v1/admin/comment-policy", s.commentPolicy)
	s.mux.HandleFunc("PUT /api/v1/admin/comment-policy", s.commentPolicy)
	s.mux.HandleFunc("POST /api/v1/admin/media", s.upload)
	s.mux.HandleFunc("GET /api/v1/admin/media", s.mediaList)
	s.mux.HandleFunc("DELETE /api/v1/admin/media/{id}", s.deleteMedia)
	s.mux.HandleFunc("PUT /api/v1/admin/media/group", s.assignMediaGroup)
	s.mux.HandleFunc("GET /api/v1/admin/media-groups", s.mediaGroups)
	s.mux.HandleFunc("POST /api/v1/admin/media-groups", s.mediaGroups)
	s.mux.HandleFunc("PUT /api/v1/admin/media-groups/{id}", s.mediaGroupByID)
	s.mux.HandleFunc("DELETE /api/v1/admin/media-groups/{id}", s.mediaGroupByID)
	s.mux.HandleFunc("GET /media/{id}/{name}", s.media)
	s.mux.HandleFunc("GET /usr/uploads/", s.legacyMedia)
	s.mux.HandleFunc("GET /attachment/{id}", s.attachment)
	s.mux.HandleFunc("GET /attachment/{id}/", s.attachment)
	s.mux.HandleFunc("GET /api/v1/admin/export", s.export)
	s.mux.HandleFunc("GET /api/v1/admin/modules", s.dataModuleList)
	s.mux.HandleFunc("POST "+OperatorEntryPath, s.operatorEntry)
	s.mux.HandleFunc("GET /api/v1/modules/{module}", s.moduleCatalog)
	s.mux.HandleFunc("GET /api/v1/modules/{module}/operations/{operation}", s.moduleOperation)
	s.mux.HandleFunc("POST /api/v1/modules/{module}/operations/{operation}", s.moduleOperation)
	s.mux.HandleFunc("GET /api/v1/modules/{module}/events", s.moduleEvents)
	s.mux.HandleFunc("GET /api/v1/admin/themes", s.themeList)
	s.mux.HandleFunc("PUT /api/v1/admin/theme", s.selectTheme)
	s.mux.HandleFunc("GET /api/v1/admin/reading-settings", s.readingSettings)
	s.mux.HandleFunc("PUT /api/v1/admin/reading-settings", s.readingSettings)
	s.mux.HandleFunc("GET /api/v1/reading-settings", s.publicReadingSettings)
	s.mux.HandleFunc("GET /api/v1/admin/security-policy", s.securityPolicy)
	s.mux.HandleFunc("PUT /api/v1/admin/security-policy", s.securityPolicy)
	s.mux.HandleFunc("GET /api/v1/avatar-preferences", s.avatarPreferences)
	s.mux.HandleFunc("PUT /api/v1/avatar-preferences", s.avatarPreferences)
	s.mux.HandleFunc("GET /api/v1/profile-preferences", s.profilePreferences)
	s.mux.HandleFunc("PUT /api/v1/profile-preferences", s.profilePreferences)
	s.mux.HandleFunc("GET /api/v1/emotes", s.emoteCatalog)
	s.mux.HandleFunc("POST /api/v1/emotes/upload", s.uploadEmote)
	s.mux.HandleFunc("GET /api/v1/emotes/pack", s.emotePack)
	s.mux.HandleFunc("PUT /api/v1/emotes/pack", s.emotePack)
	s.mux.HandleFunc("GET /api/v1/emotes/packs", s.emotePacks)
	s.mux.HandleFunc("POST /api/v1/emotes/packs", s.emotePacks)
	s.mux.HandleFunc("PUT /api/v1/emotes/packs/{id}", s.emotePackByID)
	s.mux.HandleFunc("DELETE /api/v1/emotes/packs/{id}", s.emotePackByID)
	s.mux.HandleFunc("PUT /api/v1/emotes/items/{id}/pack", s.moveEmotePack)
	s.mux.HandleFunc("DELETE /api/v1/emotes/{id}", s.deleteEmote)
	s.mux.HandleFunc("GET /emotes/{id}", s.emoteFile)
	s.mux.HandleFunc("GET /themes/{theme}/assets/{path...}", s.themeAsset)
	s.mux.HandleFunc("GET /feed/", s.feed)
	s.mux.HandleFunc("GET /feed", s.feed)
	s.mux.HandleFunc("GET /sitemap.xml", s.sitemap)
	s.mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "User-agent: *\nDisallow: /account\nDisallow: /login\nDisallow: /auth\nDisallow: /notifications\nDisallow: /api\nSitemap: %s/sitemap.xml\n", cfg.PublicURL)
	})
	s.mux.HandleFunc("GET /", s.public)
	if err := s.mountModules(featureModules); err != nil {
		return nil, err
	}
	if err := s.parseAdminTemplates(); err != nil {
		return nil, err
	}
	if !explicit {
		if provider, ok := db.(moduledata.Provider); ok {
			registry, err := modules.New(modules.Builtins()...)
			if err != nil {
				return nil, err
			}
			runtime, err := registry.Open(ctx, provider)
			if err != nil {
				return nil, err
			}
			if publicOnly {
				err = runtime.StartReadOnly(ctx)
			} else {
				err = runtime.Start(ctx)
			}
			if err != nil {
				return nil, err
			}
			s.SetModuleRuntime(runtime)
		}
	}
	return s, nil
}

// Health probes can be reached by listening address; all application routes
// retain the configured Host boundary. Only exact probe paths are exempt.
func probePath(path string) bool { return path == "/healthz" || path == "/readyz" }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	expected, _ := url.Parse(s.cfg.PublicURL)
	if !strings.EqualFold(r.Host, expected.Host) && !probePath(r.URL.Path) {
		s.fail(w, r, 400, "invalid_host")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/index.php/") {
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/index.php")
		r.URL.RawPath = ""
	}
	if s.publicOnly {
		r = r.Clone(r.Context())
		r.Header.Del("Cookie")
		r.Header.Del("Authorization")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	isAdminShell := r.URL.Path == "/admin" || r.URL.Path == "/admin/"
	isAdminPreview := strings.HasPrefix(r.URL.Path, "/admin/preview/")
	if isAdminPreview {
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	} else {
		w.Header().Set("X-Frame-Options", "DENY")
	}
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	scripts, connections := "'self'", "'self'"
	private := strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/") || strings.HasPrefix(r.URL.Path, "/notifications/") || strings.HasPrefix(r.URL.Path, "/admin") || r.URL.Path == "/account" || r.URL.Path == "/account/" || r.URL.Path == "/write" || r.URL.Path == "/settings" || r.URL.Path == "/login"
	if !private {
		// Deployments may allow origins their ingress injects into public HTML,
		// such as an analytics beacon. Validated as exact https origins.
		for _, source := range s.cfg.PublicCSP.ScriptSrc {
			scripts += " " + source
		}
		for _, source := range s.cfg.PublicCSP.ConnectSrc {
			connections += " " + source
		}
	}
	frameSrc, frameAncestors := "'none'", "'none'"
	if isAdminShell {
		frameSrc = "'self'"
	}
	if isAdminPreview {
		frameAncestors = "'self'"
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src "+scripts+"; style-src 'self'; img-src 'self' https:; connect-src "+connections+"; font-src 'self'; object-src 'none'; frame-src "+frameSrc+"; base-uri 'none'; form-action 'self'; frame-ancestors "+frameAncestors)
	w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
	if private {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if strings.HasPrefix(r.URL.Path, "/notifications/") {
		w.Header().Set("Referrer-Policy", "no-referrer")
	}
	if s.publicOnly && !s.modulePublicReadRequest(r) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
		}
		s.fail(w, r, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
	reqTimeout := 20 * time.Second
	if r.URL.Path == "/api/v1/link-apply" || strings.HasPrefix(r.URL.Path, "/api/v1/admin/link-apply/") || r.URL.Path == "/api/v1/admin/link-apply-settings/test-fetch" {
		reqTimeout = 35 * time.Second
	} else if strings.HasPrefix(r.URL.Path, "/api/v1/admin/circle/") || r.URL.Path == "/api/v1/admin/circle-settings/test-source" {
		reqTimeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), reqTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	defer func() {
		if recover() != nil {
			slog.Error("request failed", "path", r.URL.Path)
			s.fail(w, r, 500, "internal_error")
		}
	}()
	if adminPath(r.URL.Path) {
		current, err := s.currentIdentity(r, true)
		if errors.Is(err, auth.ErrUnauthenticated) || err == nil && current == nil {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				s.fail(w, r, 401, "unauthorized")
			} else {
				http.Redirect(w, r, "/login?"+url.Values{"return": {r.URL.RequestURI()}}.Encode(), http.StatusSeeOther)
			}
			return
		}
		if err != nil {
			s.fail(w, r, 503, "identity_unavailable")
			return
		}
		if !current.CanAdmin || strings.HasPrefix(r.URL.Path, "/api/") && !backendAllowed(current, s.backendPermission(r.URL.Path)) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				s.fail(w, r, http.StatusForbidden, "forbidden")
			} else {
				s.renderForbidden(w, r, current, "這個帳號目前沒有後臺管理權限。")
			}
			return
		}
		ctx = context.WithValue(ctx, adminIdentityKey{}, current)
	}
	s.mux.ServeHTTP(w, r.WithContext(ctx))
}

func publicReadRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	for _, key := range []string{"token", "code", "state", "binding", "session"} {
		if _, present := r.URL.Query()[key]; present {
			return false
		}
	}
	p := r.URL.Path
	for _, prefix := range []string{"/account", "/admin", "/auth", "/login", "/notifications", "/write"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return false
		}
	}
	if p == "/api" || strings.HasPrefix(p, "/api/") {
		switch p {
		case "/api/v1/links", "/api/v1/link-apply/config", "/api/v1/circle", "/api/v1/circle/config", "/api/v1/reading-settings", "/api/v1/emotes":
			return true
		}
		parts := strings.Split(strings.Trim(p, "/"), "/")
		return len(parts) == 5 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "entries" && parts[3] != "" && parts[4] == "comments"
	}
	return true
}

type adminIdentityKey struct{}

func adminPath(path string) bool {
	return path == "/admin" || strings.HasPrefix(path, "/admin/") || path == "/api/v1/admin" || strings.HasPrefix(path, "/api/v1/admin/")
}

func (s *Server) currentIdentity(r *http.Request, fresh bool) (*auth.Identity, error) {
	identity, err := s.auth.Current(r, fresh)
	if err != nil || identity == nil {
		return identity, err
	}
	if identity.Issuer == "" || identity.Subject == "" || identity.MemberID == "" {
		return nil, auth.ErrUnauthenticated
	}
	copy := *identity
	copy.IsAdmin = auth.IsAdministrator(s.cfg.Admins, copy.Issuer, copy.Subject)
	if !copy.IsAdmin {
		setupAdmin, err := auth.IsSetupAdministratorWithStore(r.Context(), s.db, s.cfg, copy.Issuer, copy.Subject)
		if err != nil {
			return nil, err
		}
		copy.IsAdmin = setupAdmin
	}
	if copy.IsAdmin {
		_, copy.Permissions = s.permissionCatalog()
		copy.Roles = []string{}
		// The recovery owner is independent of role IDs, including a renamed
		// or removed default admin group. Membership remains ordinary metadata.
		if access, ok := s.db.(store.AccessRepository); ok {
			if member, err := access.MemberAccess(r.Context(), copy.MemberID); err == nil {
				copy.Roles = member.RoleIDs
			}
		}
	} else if access, ok := s.db.(store.AccessRepository); ok {
		member, err := access.MemberAccess(r.Context(), copy.MemberID)
		if err != nil {
			return nil, err
		}
		copy.Permissions, copy.Roles = member.Permissions, member.RoleIDs
	} else {
		// Older external adapters retain their original reader access until
		// they explicitly implement role persistence; never grant backend access.
		copy.Permissions = []string{"comments.create", "comments.reply"}
		copy.Roles = []string{"member"}
	}
	copy.CanAdmin = permitted(&copy, "admin.access")
	return &copy, nil
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, status int, code string) {
	message := map[string]string{
		"unauthorized":             "請先登入。",
		"forbidden":                "你沒有執行這項操作的權限。",
		"revision_conflict":        "內容已有其他變更，請重新載入比較。",
		"invalid_input":            "輸入內容不符合限制。",
		"future_publish_forbidden": "目前網站設定不允許直接發佈未來時間的文章，請改用「定時發佈」或調整為目前／過去的時間。",
		"schedule_time_past":       "定時發佈時間必須晚於目前時間。",
		"rate_limited":             "操作太頻繁，請稍後再試。",
		"identity_unavailable":     "目前無法確認登入狀態，請保留文字後重試。",
		"not_found":                "找不到這項內容。",
		"member_restricted":        "這位成員正在禁言中，請先解除禁言再刪除。",
	}[code]
	if message == "" {
		message = "目前無法完成操作，請稍後重試。"
	}
	s.failMessage(w, r, status, code, message)
}

func (s *Server) failMessage(w http.ResponseWriter, _ *http.Request, status int, code, message string) {
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	jsonResponse(w, status, map[string]any{"error": map[string]any{"code": "hoshiki." + code, "message": message, "request_id": hex.EncodeToString(id), "retryable": status == 429 || status == 503}})
}

func (s *Server) failure(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.fail(w, r, 404, "not_found")
	case errors.Is(err, store.ErrConflict):
		s.fail(w, r, 409, "revision_conflict")
	case errors.Is(err, store.ErrForbidden):
		s.fail(w, r, 403, "forbidden")
	case errors.Is(err, store.ErrInvalid):
		s.fail(w, r, 422, "invalid_input")
	case errors.Is(err, store.ErrRateLimited):
		w.Header().Set("Retry-After", "15")
		s.fail(w, r, 429, "rate_limited")
	default:
		slog.Error("operation failed", "path", r.URL.Path, "type", fmt.Sprintf("%T", err))
		s.fail(w, r, 503, "storage_unavailable")
	}
}

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func decode(r *http.Request, out any) error {
	data, err := io.ReadAll(io.LimitReader(r.Body, (2<<20)+1))
	if err != nil || len(data) > 2<<20 {
		return store.ErrInvalid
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

func pageNumber(r *http.Request) int {
	v, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if v < 1 {
		return 1
	}
	return v
}

func (s *Server) identity(w http.ResponseWriter, r *http.Request, admin, write bool) *auth.Identity {
	identity, _ := r.Context().Value(adminIdentityKey{}).(*auth.Identity)
	var err error
	if identity == nil {
		identity, err = s.currentIdentity(r, true)
	}
	if errors.Is(err, auth.ErrUnauthenticated) {
		s.fail(w, r, 401, "unauthorized")
		return nil
	}
	if err != nil {
		s.fail(w, r, 503, "identity_unavailable")
		return nil
	}
	if identity == nil {
		s.fail(w, r, 401, "unauthorized")
		return nil
	}
	if admin && !identity.CanAdmin {
		s.fail(w, r, 403, "forbidden")
		return nil
	}
	if write {
		if err := s.auth.CheckCSRF(r, identity); err != nil {
			s.fail(w, r, 403, "forbidden")
			return nil
		}
		access, err := s.db.CanComment(r.Context(), identity.MemberID)
		if err != nil {
			s.failure(w, r, err)
			return nil
		}
		ownerRecovery := false
		if identity.IsAdmin {
			switch r.Pattern {
			case "DELETE /api/v1/admin/members/{id}/restriction", "PUT /api/v1/admin/roles", "PUT /api/v1/admin/members/{id}/roles":
				ownerRecovery = true
			}
		}
		if access.Restricted && !ownerRecovery {
			s.fail(w, r, 403, "forbidden")
			return nil
		}
	}
	return identity
}

func (s *Server) renderForbidden(w http.ResponseWriter, r *http.Request, current *auth.Identity, message string) {
	w.Header().Set("Cache-Control", "private, no-store")
	name := ""
	if current != nil {
		name = current.DisplayName
	}
	if message == "" {
		message = "你沒有執行這項操作的權限。"
	}
	s.view(w, r, page{View: "forbidden", Title: "沒有存取權限", Error: message, AccountName: name}, http.StatusForbidden)
}

func (s *Server) resolveRoleNames(ctx context.Context, i *auth.Identity) []string {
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
	if i.IsAdmin {
		add("網站管理員")
	}
	if access, ok := s.db.(store.AccessRepository); ok && len(i.Roles) > 0 {
		if policy, err := access.AccessPolicy(ctx); err == nil {
			byID := map[string]string{}
			for _, role := range policy.Roles {
				byID[role.ID] = role.Name
			}
			for _, id := range i.Roles {
				if name := byID[id]; name != "" {
					add(name)
				}
			}
		}
	}
	if len(names) == 0 {
		add("一般成員")
	}
	return names
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	i, err := s.currentIdentity(r, false)
	if errors.Is(err, auth.ErrUnauthenticated) {
		i = nil
		err = nil
	}
	if err != nil {
		s.fail(w, r, 503, "identity_unavailable")
		return
	}
	security, _ := s.db.SecurityPolicy(r.Context())
	if i == nil {
		jsonResponse(w, 200, map[string]any{"authenticated": false, "login_available": s.auth.Enabled(), "global_comments_enabled": security.GlobalCommentsEnabled, "comments_paused": security.CommentsPaused})
		return
	}
	access, err := s.db.CanComment(r.Context(), i.MemberID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	avatarURL := ""
	if prefs, err := s.db.AvatarPreferences(r.Context(), i.MemberID); err == nil {
		avatarURL = s.avatars.localURL(prefs.AvatarURL)
	}
	publicKey := ""
	if member, err := s.db.GetMember(r.Context(), i.MemberID); err == nil {
		publicKey = member.PublicKey
	}
	jsonResponse(w, 200, map[string]any{
		"authenticated":           true,
		"display_name":            i.DisplayName,
		"member_id":               i.MemberID,
		"public_key":              publicKey,
		"email":                   i.Email,
		"email_verified":          i.EmailVerified,
		"avatar_url":              avatarURL,
		"admin":                   i.IsAdmin,
		"can_admin":               i.CanAdmin,
		"can_write":               permitted(i, "entries.create"),
		"permissions":             i.Permissions,
		"roles":                   i.Roles,
		"role_names":              s.resolveRoleNames(r.Context(), i),
		"csrf_token":              i.CSRFToken,
		"login_available":         true,
		"global_comments_enabled": security.GlobalCommentsEnabled,
		"comments_paused":         access.Paused,
		"can_comment":             access.CanComment && permitted(i, "comments.create"),
		"can_reply":               access.CanComment && permitted(i, "comments.reply"),
		"restriction":             map[string]any{"active": access.Restricted, "until": access.Until, "reason": access.Reason, "paused": access.Paused},
	})
}

func (s *Server) view(w http.ResponseWriter, r *http.Request, p page, status int) {
	p.SiteTitle = s.cfg.Title
	p.SiteTagline = s.cfg.Tagline
	p.Author = s.cfg.Author
	p.AuthEnabled = s.auth.Enabled()
	security, err := s.db.SecurityPolicy(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	p.CommentsEnabled = security.GlobalCommentsEnabled && !p.IsPreview
	if p.Entry != nil && security.CommentsPaused {
		p.Entry.AllowComments = false
	}
	reading, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	p.Reading = reading
	p.PublicOnly = s.publicOnly
	p.FriendsEnabled = s.links != nil
	p.ClientSearch = s.clientSearch()
	p.SearchPageSize = reading.HomePageSize
	if p.View != "admin" && s.auth.Enabled() {
		if id, idErr := s.currentIdentity(r, false); idErr == nil && id != nil {
			p.CanAdmin = id.CanAdmin
			if p.Entry != nil && p.Entry.ID != "" && id.CanAdmin {
				p.CanEditEntry = permitted(id, "entries.edit_all") || (p.Entry.AuthorID == id.MemberID && (permitted(id, "entries.edit_own") || permitted(id, "entries.create")))
			}
		}
	}
	if p.View != "admin" {
		rawLayout, err := s.loadSiteLayout(r.Context())
		if err != nil {
			s.failure(w, r, err)
			return
		}
		desiredLang, explicitLang := s.preferredLanguage(r)
		authoredLang := p.ActiveLanguage
		authoredMatch := p.AuthoredLanguage
		if !authoredMatch && desiredLang != "" && desiredLang != "original" {
			if p.Entry != nil && len(p.Entry.Languages) > 1 && p.Entry.ActiveLanguage == desiredLang {
				authoredLang = desiredLang
				authoredMatch = true
			} else {
				for _, item := range p.Entries {
					if len(item.Languages) > 1 && item.ActiveLanguage == desiredLang {
						authoredLang = desiredLang
						authoredMatch = true
						break
					}
				}
			}
		}
		uiLang := s.resolveUILanguage(r, rawLayout, authoredLang, authoredMatch)
		p.UILanguage = uiLang
		p.HTMLLang = htmlLangTag(uiLang)
		if err := s.applySiteLayoutWith(r.Context(), r.URL.Path, rawLayout, &p); err != nil {
			s.failure(w, r, err)
			return
		}
		if s.cfg.SharedPreferences.Enabled() {
			if raw, mErr := json.Marshal(s.cfg.SharedPreferences); mErr == nil {
				p.SharedPrefsJSON = string(raw)
			}
		}
		if !p.IsPreview && !p.IsPreviewEmbed && !explicitLang {
			p.LangPromptJSON = buildLangPromptJSON(rawLayout.UILabels)
		}
	} else {
		p.UILanguage = defaultUILanguage
		p.HTMLLang = htmlLangTag(defaultUILanguage)
		p.UI = buildUIMessages(defaultUILanguage, nil)
		p.ClientI18nJSON = buildClientI18nJSON(defaultUILanguage, p.UI)
	}
	p.ExternalNewTab = reading.OpenExternalNewTab
	if selected := s.visitorPreferences(r, reading).OpenExternalNewTab; selected != nil {
		p.ExternalNewTab = *selected
	}
	if err := s.applySiteNotices(r.Context(), r.URL.Path, &p); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.applyLinkApplyContext(r.Context(), &p); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.applyCircleContext(r.Context(), &p); err != nil {
		s.failure(w, r, err)
		return
	}
	for index := range p.Entries {
		p.Entries[index].URL = entryURLWithPrefix(p.Entries[index].Entry, reading.PostURLPrefix)
		if !p.Entries[index].ExplicitCover && reading.DefaultCoverMediaID != "" {
			p.Entries[index].CoverURL = "/media/" + reading.DefaultCoverMediaID + "/cover"
		}
	}
	if p.Entry != nil {
		p.Entry.URL = entryURLWithPrefix(p.Entry.Entry, reading.PostURLPrefix)
		if r.URL.Path != "/" {
			p.Canonical = s.cfg.PublicURL + p.Entry.URL
		}
		if !p.Entry.ExplicitCover && reading.DefaultCoverMediaID != "" {
			p.Entry.CoverURL = "/media/" + reading.DefaultCoverMediaID + "/cover"
		}
		if p.Entry.CoverURL != "" {
			p.PreviewURL = s.cfg.PublicURL + p.Entry.CoverURL
		}
		p.Entry.HTML, err = s.contentEmotes(r.Context(), p.Entry.HTML)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if p.ExternalNewTab {
			p.Entry.HTML = externalLinks(p.Entry.HTML, s.cfg.PublicURL)
		}
	}
	if p.PreviewURL == "" && reading.DefaultCoverMediaID != "" {
		p.PreviewURL = s.cfg.PublicURL + "/media/" + reading.DefaultCoverMediaID + "/cover"
	}
	s.localizeCommentAvatars(p.Comments)
	filterCommentAvatars(p.Comments, s.visitorConsent(r).ThirdPartyAvatars)
	_, hasPrefsCookie := r.Cookie("hoshiki.preferences")
	_, hasConsentCookie := r.Cookie("hoshiki.consent")
	_, hasLangCookie := r.Cookie("hoshiki.translation")
	hasSharedCookie := false
	sp := s.cfg.SharedPreferences
	for _, name := range []string{sp.LanguageCookie, sp.ConsentCookie, sp.ThemeCookie} {
		if name != "" {
			if _, err := r.Cookie(name); err == nil {
				hasSharedCookie = true
				break
			}
		}
	}
	if p.IsPreview {
		p.CanEditEntry = false
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if hasPrefsCookie == nil || hasConsentCookie == nil || hasLangCookie == nil || hasSharedCookie || r.URL.Query().Has("lang") {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Add("Vary", "Cookie")
	}
	p.ShowMasthead = p.View == "home" && p.PageNumber <= 1 && p.SearchQuery == "" && !p.HasActiveFilters
	location, _ := time.LoadLocation(s.cfg.Timezone)
	p.Now = time.Now().In(location)
	for i := range p.Comments {
		p.Comments[i].CreatedAt = p.Comments[i].CreatedAt.In(location)
	}
	preparePublicComments(p.Comments, s.cfg.PublicURL, reading, p.UI)
	if p.Canonical == "" {
		p.Canonical = strings.TrimRight(s.cfg.PublicURL, "/") + r.URL.Path
	}
	if p.Description == "" {
		p.Description = s.cfg.Description
	}
	t, err := s.selectedTheme(r)
	if p.View == "admin" {
		t, _ = s.themes.Get(defaultBuiltinThemeID)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if p.View == "search" || p.View == "link-apply" || p.View == "circle" {
		switch t.Metadata().ID {
		case "celestia", "forum", "paper":
		default:
			// External themes may predate the search/link-apply/circle view. The core
			// template guarantees a usable shell without changing their contract.
			t, _ = s.themes.Get(defaultBuiltinThemeID)
		}
	}
	if p.Entry != nil && len(p.Entry.Languages) > 1 {
		w.Header().Add("Vary", "Cookie")
		w.Header().Add("Vary", "Accept-Language")
	}
	setThemeFields(&p, t)
	p.PageBody, err = renderManagedPageTemplate(t, &p)
	if err != nil {
		s.fail(w, r, 500, "render_failed")
		return
	}
	var body bytes.Buffer
	if err := t.Render(&body, p); err != nil {
		s.fail(w, r, 500, "render_failed")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(body.Bytes())
}
func entryURLWithPrefix(e store.Entry, prefix string) string {
	return store.EntryPathWithPrefix(e, prefix)
}

func entryURL(e store.Entry) string {
	return store.EntryPathWithPrefix(e, "posts")
}

func (s *Server) postURLPrefix(ctx context.Context) string {
	policy, err := s.db.ReadingPolicy(ctx, s.cfg.HomePageSize)
	if err != nil {
		return "posts"
	}
	return store.NormalizePostURLPrefix(policy.PostURLPrefix)
}

func (s *Server) entryView(e store.Entry) entryView {
	return s.entryViewForLang(e, "")
}

func (s *Server) entryViewForLang(e store.Entry, desiredLang string) entryView {
	baseURL := entryURL(e)
	localized, activeLang, _, langOptions := localizeEntry(e, baseURL, desiredLang)
	location, _ := time.LoadLocation(s.cfg.Timezone)
	localized.PublishedAt = localized.PublishedAt.In(location)
	localized.CreatedAt = localized.CreatedAt.In(location)
	localized.UpdatedAt = localized.UpdatedAt.In(location)
	var body template.HTML
	cacheKey := ""
	if e.Status == "published" && e.ID != "" && e.Revision > 0 && localized.Body != "" {
		cacheKey = e.ID + ":" + strconv.FormatInt(e.Revision, 10) + ":" + activeLang + ":" + localized.Format
		body, _ = s.entryHTMLCache.get(cacheKey)
	}
	if body == "" {
		body = responsiveImages(s.renderer.HTML(localized.Body, localized.Format), s.cfg.PublicURL)
		if cacheKey != "" {
			s.entryHTMLCache.set(cacheKey, body)
		}
	}
	explicitExcerpt := strings.TrimSpace(localized.Excerpt) != ""
	if localized.Excerpt == "" {
		localized.Excerpt = contentExcerpt(string(body), 140)
	}
	cover := firstMediaImage(string(body), s.cfg.PublicURL)
	if localized.CoverMediaID != "" {
		cover = "/media/" + localized.CoverMediaID + "/cover"
	}
	return entryView{
		Entry:           localized,
		URL:             baseURL,
		HTML:            body,
		Date:            localized.PublishedAt.Format("2006.01.02"),
		CoverURL:        cover,
		ExplicitCover:   localized.CoverMediaID != "",
		ExplicitExcerpt: explicitExcerpt,
		ActiveLanguage:  activeLang,
		Languages:       langOptions,
		AvailableLangs:  availableLanguageCodes(langOptions),
	}
}

func (s *Server) public(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/write" {
		i, err := s.currentIdentity(r, true)
		if errors.Is(err, auth.ErrUnauthenticated) || err == nil && i == nil {
			http.Redirect(w, r, "/login?return=%2Fwrite", http.StatusSeeOther)
			return
		}
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if !permitted(i, "entries.create") {
			s.renderForbidden(w, r, i, "這個帳號目前沒有發表文章的權限。")
			return
		}
		s.view(w, r, page{View: "compose", Title: "發表文章"}, 200)
		return
	}
	if r.URL.Path == "/account" || r.URL.Path == "/account/" {
		s.view(w, r, page{View: "account", Title: "我的帳號"}, 200)
		return
	}
	if r.URL.Path == "/admin" || r.URL.Path == "/admin/" {
		s.adminPage(w, r)
		return
	}
	if r.URL.Path == "/privacy" || r.URL.Path == "/privacy/" {
		if entry, err := s.publicEntry(r); err == nil && entry.Kind == "page" {
			s.serveEntry(w, r, entry)
			return
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.failure(w, r, err)
			return
		}
		s.view(w, r, page{View: "privacy", Title: "隱私說明"}, 200)
		return
	}
	if r.URL.Path == "/settings" {
		s.view(w, r, page{View: "settings", Title: "閱讀設定"}, 200)
		return
	}
	if r.URL.Path == "/archives" || r.URL.Path == "/archives/" {
		if s.clientSearch() && r.URL.Query().Has("q") {
			s.redirectPublicSearch(w, r, store.ListOptions{})
			return
		}
		if entry, err := s.publicEntry(r); err == nil && entry.Kind == "page" && !isLegacyEmptyArchivePage(entry.Kind, entry.Slug, entry.PageTemplate, entry.Body) {
			s.serveEntry(w, r, entry)
			return
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.failure(w, r, err)
			return
		}
		s.archive(w, r, "歸檔", store.ListOptions{})
		return
	}
	if r.URL.Path == "/notifications/verify" || r.URL.Path == "/notifications/unsubscribe" {
		action, title := "verify", "驗證通知信箱"
		if r.URL.Path == "/notifications/unsubscribe" {
			action, title = "unsubscribe", "取消回覆通知"
		}
		s.view(w, r, page{View: "notification", Title: title, NotificationAction: action}, 200)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	opts := store.ListOptions{Public: true, Kind: "post", Page: pageNumber(r), Limit: 20, Query: query}
	p := page{View: "home", Title: s.cfg.Title, SearchQuery: query}
	switch {
	case r.URL.Path == "/":
		layout, err := s.loadSiteLayout(r.Context())
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if layout.HomePageID != "" {
			entry, err := s.db.Entry(r.Context(), layout.HomePageID, true)
			if err == nil && entry.Kind == "page" {
				s.serveEntry(w, r, entry)
				return
			}
			if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrForbidden) {
				s.failure(w, r, err)
				return
			}
		}
		limit, err := s.db.HomepagePageSize(r.Context(), s.cfg.HomePageSize)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		opts.Limit = limit
	case strings.HasPrefix(r.URL.Path, "/category/") || strings.HasPrefix(r.URL.Path, "/tag/"):
		opts.Taxonomy = strings.Trim(strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/category/"), "/tag/"), "/")
		opts.TaxonomyKind = "tag"
		if strings.HasPrefix(r.URL.Path, "/category/") {
			opts.TaxonomyKind = "category"
		}
		if opts.Taxonomy == "" {
			s.fail(w, r, 404, "not_found")
			return
		}
		p.View = "archive"
		p.Title = opts.Taxonomy
		name, err := s.publicTaxonomyName(r.Context(), opts.TaxonomyKind, opts.Taxonomy)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if name != "" {
			p.Title = name
		}
	case strings.HasPrefix(r.URL.Path, "/date/"):
		parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/date/"), "/"), "/")
		var dateErr error
		opts.Year, dateErr = strconv.Atoi(parts[0])
		if dateErr != nil || opts.Year < 1 || opts.Year > 9999 || len(parts) > 2 {
			s.fail(w, r, 404, "not_found")
			return
		}
		if len(parts) == 2 {
			opts.Month, dateErr = strconv.Atoi(parts[1])
			if dateErr != nil || opts.Month < 1 || opts.Month > 12 {
				s.fail(w, r, 404, "not_found")
				return
			}
		}
		p.View = "archive"
		p.Title = "日期歸檔"
	default:
		e, err := s.publicEntry(r)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				s.failure(w, r, err)
				return
			}
			s.view(w, r, page{View: "error", Title: "找不到這一頁", Error: "內容可能已移動或尚未公開。"}, 404)
			return
		}
		s.serveEntry(w, r, e)
		return
	}
	if s.clientSearch() && r.URL.Query().Has("q") {
		s.redirectPublicSearch(w, r, opts)
		return
	}
	if len(query) > 500 {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	if query != "" && !s.attemptScoped(r, "search", 100) {
		s.fail(w, r, 429, "rate_limited")
		return
	}
	if p.View == "archive" {
		s.archive(w, r, p.Title, opts)
		return
	}
	authorKey, pinnedFilter, sortMode, filterErr := parsePublicEntryFilters(r)
	if filterErr != nil {
		s.failure(w, r, filterErr)
		return
	}
	opts.AuthorKey = authorKey
	opts.PinnedFilter = pinnedFilter
	opts.Sort = sortMode
	if opts.Page > 1_000_000 {
		s.fail(w, r, 404, "not_found")
		return
	}
	entries, total, err := s.db.ListEntries(r.Context(), opts)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	p.PublicAuthors = s.publicAuthors(r.Context())
	p.FilterAuthor = authorKey
	p.FilterAuthorName = s.publicAuthorName(r.Context(), p.PublicAuthors, authorKey)
	p.FilterPinned = pinnedFilter
	p.FilterSort = sortMode
	p.HasActiveFilters = authorKey != "" || pinnedFilter != "" || (sortMode != "" && sortMode != "priority")
	p.PageNumber = opts.Page
	p.PageCount = max(1, (total+opts.Limit-1)/opts.Limit)
	if p.PageNumber > p.PageCount {
		s.view(w, r, page{View: "error", Title: "找不到這一頁", Error: "請選擇其他頁面。"}, 404)
		return
	}
	baseQuery := url.Values{}
	if query != "" {
		baseQuery.Set("q", query)
	}
	if authorKey != "" {
		baseQuery.Set("author", authorKey)
	}
	if pinnedFilter != "" {
		baseQuery.Set("pinned", pinnedFilter)
	}
	if sortMode != "" && sortMode != "priority" {
		baseQuery.Set("sort", sortMode)
	}
	p.PageLinks = pageLinksWithQuery(r.URL.Path, baseQuery, p.PageNumber, p.PageCount)
	if p.PageNumber > 1 {
		p.Canonical = s.cfg.PublicURL + queryPageURL(r.URL.Path, baseQuery, p.PageNumber)
	}
	desiredLang, _ := s.preferredLanguage(r)
	for _, e := range entries {
		p.Entries = append(p.Entries, s.entryViewForLang(e, desiredLang))
	}
	if p.View == "home" {
		p.Notices, err = s.notices(r)
		if err != nil {
			s.failure(w, r, err)
			return
		}
	}
	if opts.Page > 1 {
		p.Previous = queryPageURL(r.URL.Path, baseQuery, opts.Page-1)
	}
	if total > opts.Page*opts.Limit {
		p.Next = queryPageURL(r.URL.Path, baseQuery, opts.Page+1)
	}
	s.view(w, r, p, 200)
}

// publicTaxonomyName finds the display name of a published category or tag;
// it is empty when no public entry uses that slug.
func (s *Server) publicTaxonomyName(ctx context.Context, kind, slug string) (string, error) {
	taxonomies, err := s.db.Taxonomies(ctx)
	if err != nil {
		return "", err
	}
	for _, taxonomy := range taxonomies {
		if taxonomy.Kind == kind && taxonomy.Slug == slug {
			return taxonomy.Name, nil
		}
	}
	return "", nil
}

func (s *Server) archive(w http.ResponseWriter, r *http.Request, title string, filters store.ListOptions) {
	policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	authorKey, pinnedFilter, sortBy, direction, err := parseArchiveFilters(r, policy.ArchiveSort, policy.ArchiveDirection)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	filters.AuthorKey = authorKey
	filters.PinnedFilter = pinnedFilter
	entries, err := s.db.PublicArchive(r.Context(), filters, sortBy, direction)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	authors := s.publicAuthors(r.Context())
	p := page{
		View:               "archive",
		Title:              title,
		PageURL:            r.URL.Path,
		Entries:            make([]entryView, 0, len(entries)),
		SearchTaxonomy:     filters.Taxonomy,
		SearchTaxonomyKind: filters.TaxonomyKind,
		SearchYear:         filters.Year,
		SearchMonth:        filters.Month,
		PublicAuthors:      authors,
		FilterAuthor:       authorKey,
		FilterAuthorName:   s.publicAuthorName(r.Context(), authors, authorKey),
		FilterPinned:       pinnedFilter,
		FilterSort:         sortBy,
		FilterDirection:    direction,
		HasActiveFilters:   authorKey != "" || pinnedFilter != "",
	}
	if filters.Year == 0 && (filters.Taxonomy == "" || filters.TaxonomyKind == "category") {
		taxonomies, err := s.db.Taxonomies(r.Context())
		if err != nil {
			s.failure(w, r, err)
			return
		}
		for _, taxonomy := range taxonomies {
			if taxonomy.Kind == "category" {
				p.Taxonomies = append(p.Taxonomies, taxonomy)
			}
		}
	}
	location, _ := time.LoadLocation(s.cfg.Timezone)
	desiredLang, _ := s.preferredLanguage(r)
	for _, entry := range entries {
		localized, _, _, _ := localizeEntry(entry, entryURLWithPrefix(entry, policy.PostURLPrefix), desiredLang)
		p.Entries = append(p.Entries, entryView{Entry: localized, URL: entryURLWithPrefix(localized, policy.PostURLPrefix), Date: localized.PublishedAt.In(location).Format("2006.01.02")})
	}
	s.view(w, r, p, 200)
}

func (s *Server) adminEntries(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, false, false)
	if i == nil || !backendAllowed(i, "entries") {
		if i != nil {
			s.fail(w, r, 403, "forbidden")
		}
		return
	}
	query := r.URL.Query()
	// A filter given twice is ambiguous; Get would silently keep the first.
	for _, name := range []string{"kind", "status", "scope", "counts", "authors", "author", "pinned", "sort"} {
		if len(query[name]) > 1 {
			s.failure(w, r, store.ErrInvalid)
			return
		}
	}
	options := store.ListOptions{
		Page:         pageNumber(r),
		Limit:        adminPageSize(r, 20),
		Kind:         query.Get("kind"),
		Status:       query.Get("status"),
		Query:        strings.TrimSpace(query.Get("q")),
		PinnedFilter: strings.TrimSpace(query.Get("pinned")),
		Sort:         strings.TrimSpace(query.Get("sort")),
	}
	options.Taxonomy, options.TaxonomyKind = query.Get("category"), "category"
	if len(options.Query) > 512 || (options.Kind != "" && options.Kind != "post" && options.Kind != "page") || !adminEntryStatus(options.Status) || !adminEntryPinned(options.PinnedFilter) || !adminEntrySort(options.Sort) {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	// Members who may edit every entry see them all unless they ask for their
	// own. The scope parameter can only narrow the list: everyone else is
	// always limited to the entries they wrote.
	canViewAll := permitted(i, "entries.edit_all")
	scope := "mine"
	switch query.Get("scope") {
	case "", "all":
		if canViewAll {
			scope = "all"
		}
	case "mine":
	default:
		s.failure(w, r, store.ErrInvalid)
		return
	}
	requestedAuthor := strings.TrimSpace(query.Get("author"))
	if len(requestedAuthor) > 128 {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	if requestedAuthor != "" {
		if !canViewAll && requestedAuthor != i.MemberID {
			s.fail(w, r, 403, "forbidden")
			return
		}
		if scope == "mine" && requestedAuthor != i.MemberID {
			s.failure(w, r, store.ErrInvalid)
			return
		}
	}
	var list func(store.ListOptions) ([]store.Entry, int, error)
	if scope == "all" && requestedAuthor == "" {
		list = func(o store.ListOptions) ([]store.Entry, int, error) { return s.db.ListEntries(r.Context(), o) }
	} else if repo, ok := s.db.(store.AuthorEntryRepository); ok {
		targetAuthor := i.MemberID
		if scope == "all" && requestedAuthor != "" {
			targetAuthor = requestedAuthor
		}
		list = func(o store.ListOptions) ([]store.Entry, int, error) {
			return repo.ListEntriesByAuthor(r.Context(), o, targetAuthor)
		}
	} else {
		s.fail(w, r, 503, "storage_unavailable")
		return
	}
	e, total, err := list(options)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	var taxonomies []store.Taxonomy
	if canViewAll {
		taxonomies, err = s.db.AllTaxonomies(r.Context())
	} else {
		taxonomies, err = s.db.Taxonomies(r.Context())
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	result := map[string]any{"items": e, "total": total, "page": options.Page, "page_size": options.Limit, "taxonomies": taxonomies, "scope": scope, "can_view_all": canViewAll}
	if canViewAll && query.Get("authors") == "1" {
		if repo, ok := s.db.(store.PublicProfileRepository); ok {
			if authors, err := repo.AdminAuthors(r.Context(), options.Kind); err == nil {
				result["authors"] = authors
			}
		}
	}
	if query.Get("counts") == "1" {
		var counts adminEntryCounts
		var err error
		if tallyRepo, ok := s.db.(store.AdminEntryTallyRepository); ok {
			tallyAuthor := ""
			if scope != "all" {
				tallyAuthor = i.MemberID
			} else if requestedAuthor != "" {
				tallyAuthor = requestedAuthor
			}
			got, tallyErr := tallyRepo.AdminEntryTally(r.Context(), options.Kind, tallyAuthor)
			if tallyErr != nil {
				err = tallyErr
			} else {
				counts = adminEntryCounts{Active: got.Active, Published: got.Published, Scheduled: got.Scheduled, Draft: got.Draft, Trash: got.Trash}
			}
		} else {
			counts, err = adminEntryTally(list, options.Kind)
		}
		if err != nil {
			s.failure(w, r, err)
			return
		}
		result["counts"] = counts
	}
	jsonResponse(w, 200, result)
}

func adminEntryPinned(value string) bool {
	return value == "" || value == "pinned" || value == "unpinned"
}

func adminEntrySort(value string) bool {
	switch value {
	case "", "default", "priority", "published_desc", "published_asc", "priority_desc", "updated_desc":
		return true
	}
	return false
}

// adminEntryStatus reports whether the entry list accepts the status filter.
// "active" is every status except the trash.
func adminEntryStatus(status string) bool {
	switch status {
	case "", store.ListStatusActive, "published", "scheduled", "draft", "trash":
		return true
	}
	return false
}

// adminEntryCounts is the per-status tally behind the entry list tabs.
type adminEntryCounts struct {
	Active    int `json:"active"`
	Published int `json:"published"`
	Scheduled int `json:"scheduled"`
	Draft     int `json:"draft"`
	Trash     int `json:"trash"`
}

// adminEntryTally counts the entries of one kind per status within the author
// scope of list, ignoring the search text and category filters. A page of one
// entry is enough because the list functions return the unpaged total.
func adminEntryTally(list func(store.ListOptions) ([]store.Entry, int, error), kind string) (adminEntryCounts, error) {
	var counts adminEntryCounts
	for _, item := range []struct {
		status string
		total  *int
	}{{store.ListStatusActive, &counts.Active}, {"published", &counts.Published}, {"scheduled", &counts.Scheduled}, {"draft", &counts.Draft}, {"trash", &counts.Trash}} {
		_, total, err := list(store.ListOptions{Kind: kind, Status: item.status, Page: 1, Limit: 1})
		if err != nil {
			return adminEntryCounts{}, err
		}
		*item.total = total
	}
	return counts, nil
}

func (s *Server) adminPlugins(w http.ResponseWriter, r *http.Request) {
	if s.identity(w, r, true, false) == nil {
		return
	}
	jsonResponse(w, 200, map[string]any{"items": s.renderer.Plugins()})
}
func (s *Server) adminEntry(w http.ResponseWriter, r *http.Request) {
	if s.entryIdentity(w, r, false) == nil {
		return
	}
	e, err := s.db.Entry(r.Context(), r.PathValue("id"), false)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if r.URL.Query().Get("revision_history") == "paged" {
		history, err := s.revisionHistory(r.Context(), e.ID, pageNumber(r), adminPageSize(r, 20))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"entry": e, "revisions": history.Items, "revision_history": map[string]any{
			"total": history.Total, "page": history.Page, "page_size": history.PageSize, "complete": history.Complete,
		}})
		return
	}
	revisions, err := s.db.Revisions(r.Context(), e.ID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"entry": e, "revisions": revisions})
}
func (s *Server) saveEntry(w http.ResponseWriter, r *http.Request) {
	i := s.entryIdentity(w, r, true)
	if i == nil {
		return
	}
	var payload struct {
		store.EntryInput
		Revision int64 `json:"revision"`
		Autosave bool  `json:"autosave"`
	}
	if decode(r, &payload) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	if err := validateManagedPage(payload.EntryInput, false); err != nil {
		s.failure(w, r, err)
		return
	}
	payload.AuthorName = i.DisplayName
	if id := r.PathValue("id"); id != "" {
		// An editor who saves someone else's entry keeps that author's byline.
		if current, err := s.db.Entry(r.Context(), id, false); err == nil && current.AuthorID != i.MemberID {
			payload.AuthorName = current.AuthorName
		}
	}
	payload.MediaIDs = mediaReferences(payload.Body, payload.Translations...)
	if payload.Kind == "" {
		payload.Kind = "post"
	}
	if strings.TrimSpace(payload.Slug) == "" && payload.Kind == "post" {
		if id := r.PathValue("id"); id != "" {
			if current, readErr := s.db.Entry(r.Context(), id, false); readErr == nil && current.Slug != "" {
				payload.Slug = current.Slug
			}
		} else if _, isLocalSQL := s.db.(*store.Store); !isLocalSQL {
			// External repositories may not generate empty slugs internally;
			// compute one from the site's ReadingPolicy here so auto-slug works identically everywhere.
			policy, _ := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
			var baseSeq int64 = 1
			if store.NormalizePostSlugMode(policy.PostSlugMode) == "cid" {
				if _, total, listErr := s.db.ListEntries(r.Context(), store.ListOptions{Kind: "post", Page: 1, Limit: 1}); listErr == nil && total >= 0 {
					baseSeq = int64(total) + 1
				}
			}
			payload.Slug = store.GenerateAutoSlug(policy.PostSlugMode, payload.Title, payload.PublishedAt, baseSeq, store.ID())
		}
	}
	var e store.Entry
	var err error
	if r.PathValue("id") == "" {
		e, err = s.db.CreateEntry(r.Context(), i.MemberID, payload.EntryInput, r.Header.Get("Idempotency-Key"))
		if errors.Is(err, store.ErrConflict) && payload.Kind == "post" && strings.TrimSpace(payload.Slug) != "" {
			if _, isLocalSQL := s.db.(*store.Store); !isLocalSQL {
				policy, _ := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
				for attempt := int64(2); attempt <= 8 && errors.Is(err, store.ErrConflict); attempt++ {
					payload.Slug = store.GenerateAutoSlug(policy.PostSlugMode, payload.Title, payload.PublishedAt, attempt, store.ID())
					e, err = s.db.CreateEntry(r.Context(), i.MemberID, payload.EntryInput, r.Header.Get("Idempotency-Key"))
				}
			}
		}
	} else if payload.Autosave {
		if autoRepo, ok := s.db.(store.AutosaveEntryRepository); ok {
			e, err = autoRepo.AutosaveEntry(r.Context(), i.MemberID, r.PathValue("id"), payload.Revision, payload.EntryInput, r.Header.Get("Idempotency-Key"))
		} else {
			e, err = s.db.SaveEntry(r.Context(), i.MemberID, r.PathValue("id"), payload.Revision, payload.EntryInput, r.Header.Get("Idempotency-Key"))
		}
	} else {
		e, err = s.db.SaveEntry(r.Context(), i.MemberID, r.PathValue("id"), payload.Revision, payload.EntryInput, r.Header.Get("Idempotency-Key"))
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, e)
}

func (s *Server) deleteEntry(w http.ResponseWriter, r *http.Request) {
	i := s.entryIdentity(w, r, true)
	if i == nil {
		return
	}
	if !permitted(i, "entries.publish") {
		s.fail(w, r, http.StatusForbidden, "forbidden")
		return
	}
	delRepo, ok := s.db.(store.EntryDeletionRepository)
	if !ok {
		s.fail(w, r, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		s.fail(w, r, http.StatusUnprocessableEntity, "invalid_input")
		return
	}
	if err := delRepo.DeleteTrashedEntry(r.Context(), i.MemberID, id, r.Header.Get("Idempotency-Key")); err != nil {
		s.failure(w, r, err)
		return
	}
	if s.clientSearch() {
		_ = s.RebuildPublicSearch(r.Context())
	}
	jsonResponse(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}
func (s *Server) entryAction(w http.ResponseWriter, r *http.Request) {
	i := s.entryIdentity(w, r, true)
	if i == nil {
		return
	}
	if r.PathValue("action") != "restore-revision" && !permitted(i, "entries.publish") {
		s.fail(w, r, 403, "forbidden")
		return
	}
	var in struct {
		Revision   int64  `json:"revision"`
		RevisionID string `json:"revision_id"`
	}
	if decode(r, &in) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	var e store.Entry
	var err error
	switch r.PathValue("action") {
	case "publish":
		current, readErr := s.db.Entry(r.Context(), r.PathValue("id"), false)
		if readErr != nil {
			s.failure(w, r, readErr)
			return
		}
		if err := validateManagedPage(store.EntryInput{Kind: current.Kind, PageTemplate: current.PageTemplate, Taxonomies: current.Taxonomies}, true); err != nil {
			s.failure(w, r, err)
			return
		}
		if current.PublishedAt.After(time.Now().Add(time.Minute)) {
			policy, pErr := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
			if pErr != nil {
				s.failure(w, r, pErr)
				return
			}
			mode := store.NormalizeFuturePublishPolicy(policy.FuturePublishPolicy)
			if mode == "disallow" || (mode == "admins_only" && !i.IsAdmin && !permitted(i, store.PermissionEntriesEditAll)) {
				s.fail(w, r, http.StatusUnprocessableEntity, "future_publish_forbidden")
				return
			}
		}
		if !permitted(i, "media.manage") {
			if err := s.checkMediaPermission(r.Context(), i, append(current.MediaIDs, current.CoverMediaID)); err != nil {
				s.failure(w, r, err)
				return
			}
		}
		e, err = s.mutatePublicSearch(r.Context(), func() (store.Entry, error) {
			return s.publishEntry(r.Context(), i.MemberID, r.PathValue("id"), in.Revision, r.Header.Get("Idempotency-Key"))
		})
	case "schedule":
		schedRepo, ok := s.db.(store.ScheduledEntryRepository)
		if !ok {
			s.fail(w, r, http.StatusServiceUnavailable, "storage_unavailable")
			return
		}
		current, readErr := s.db.Entry(r.Context(), r.PathValue("id"), false)
		if readErr != nil {
			s.failure(w, r, readErr)
			return
		}
		if current.Status == "published" || current.Status == "trash" {
			s.failure(w, r, store.ErrConflict)
			return
		}
		if current.PublishedAt.IsZero() || !current.PublishedAt.After(time.Now()) {
			s.fail(w, r, http.StatusUnprocessableEntity, "schedule_time_past")
			return
		}
		if err := validateManagedPage(store.EntryInput{Kind: current.Kind, PageTemplate: current.PageTemplate, Taxonomies: current.Taxonomies}, true); err != nil {
			s.failure(w, r, err)
			return
		}
		if !permitted(i, "media.manage") {
			if err := s.checkMediaPermission(r.Context(), i, append(current.MediaIDs, current.CoverMediaID)); err != nil {
				s.failure(w, r, err)
				return
			}
		}
		if current.Revision == in.Revision {
			for _, mediaID := range current.MediaIDs {
				media, mErr := s.db.Media(r.Context(), mediaID)
				if mErr != nil {
					s.failure(w, r, mErr)
					return
				}
				if vErr := s.verifyMedia(r.Context(), media); vErr != nil {
					s.failure(w, r, vErr)
					return
				}
			}
		}
		e, err = schedRepo.ScheduleEntry(r.Context(), i.MemberID, r.PathValue("id"), in.Revision, r.Header.Get("Idempotency-Key"))
	case "restore-revision":
		e, err = s.mutatePublicSearch(r.Context(), func() (store.Entry, error) {
			return s.db.RestoreRevision(r.Context(), i.MemberID, r.PathValue("id"), in.RevisionID, in.Revision, r.Header.Get("Idempotency-Key"))
		})
	case "restore":
		if !permitted(i, "media.manage") {
			entry, readErr := s.db.Entry(r.Context(), r.PathValue("id"), false)
			if readErr != nil {
				s.failure(w, r, readErr)
				return
			}
			if entry.PublishedRevisionID != "" {
				revision, readErr := s.entryRevision(r.Context(), entry.ID, entry.PublishedRevisionID)
				if readErr != nil {
					s.failure(w, r, readErr)
					return
				}
				if err := s.checkMediaPermission(r.Context(), i, append(revision.Input.MediaIDs, revision.Input.CoverMediaID)); err != nil {
					s.failure(w, r, err)
					return
				}
			}
		}
		e, err = s.mutatePublicSearch(r.Context(), func() (store.Entry, error) {
			return s.db.SetEntryState(r.Context(), i.MemberID, r.PathValue("id"), in.Revision, "restore", r.Header.Get("Idempotency-Key"))
		})
	case "withdraw", "trash":
		state := map[string]string{"withdraw": "draft", "trash": "trash", "restore": "restore"}[r.PathValue("action")]
		e, err = s.mutatePublicSearch(r.Context(), func() (store.Entry, error) {
			return s.db.SetEntryState(r.Context(), i.MemberID, r.PathValue("id"), in.Revision, state, r.Header.Get("Idempotency-Key"))
		})
	default:
		s.fail(w, r, 404, "not_found")
		return
	}
	var missing *store.MediaMissingError
	if errors.As(err, &missing) {
		s.failMessage(w, r, http.StatusUnprocessableEntity, "media_missing", "內文或譯文引用的檔案不存在或已刪除，請移除或更換後再發佈："+strings.Join(missing.IDs, "、"))
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, 200, e)
}
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, true)
	if identity == nil {
		return
	}
	var in struct {
		Body         string           `json:"body"`
		Format       string           `json:"format"`
		Kind         string           `json:"kind"`
		PageTemplate string           `json:"page_template"`
		Title        string           `json:"title"`
		Excerpt      string           `json:"excerpt"`
		CoverMediaID string           `json:"cover_media_id"`
		Slug         string           `json:"slug"`
		Taxonomies   []store.Taxonomy `json:"taxonomies"`
	}
	if decode(r, &in) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	var cover string
	if in.CoverMediaID != "" {
		if err := s.checkMediaPermission(r.Context(), identity, []string{in.CoverMediaID}); err == nil {
			if _, mErr := s.db.Media(r.Context(), in.CoverMediaID); mErr == nil {
				cover = in.CoverMediaID
			}
		}
	}
	if len(in.Taxonomies) > 100 {
		s.failure(w, r, store.ErrInvalid)
		return
	}
	if err := validateManagedPage(store.EntryInput{Kind: in.Kind, PageTemplate: in.PageTemplate, Taxonomies: in.Taxonomies}, false); err != nil {
		s.failure(w, r, err)
		return
	}
	entry := s.entryView(store.Entry{Kind: in.Kind, Slug: in.Slug, Title: in.Title, Body: in.Body, Format: in.Format, Excerpt: in.Excerpt, PageTemplate: in.PageTemplate, CoverMediaID: cover, Taxonomies: in.Taxonomies})
	body, err := s.contentEmotes(r.Context(), entry.HTML)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if in.PageTemplate != "" {
		if in.Kind != "page" || !store.ValidPageTemplate(in.PageTemplate) {
			s.failure(w, r, store.ErrInvalid)
			return
		}
		selected, err := s.selectedTheme(r)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		entry.HTML = body
		previewPage, err := s.preparePagePreview(r, entry)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		previewPage.SiteTitle = s.cfg.Title
		previewPage.SiteTagline = s.cfg.Tagline
		previewPage.Author = s.cfg.Author
		previewPage.Description = s.cfg.Description
		for index := range previewPage.Entries {
			if !previewPage.Entries[index].ExplicitCover && previewPage.Reading.DefaultCoverMediaID != "" {
				previewPage.Entries[index].CoverURL = "/media/" + previewPage.Reading.DefaultCoverMediaID + "/cover"
			}
		}
		layout, err := renderManagedPageTemplate(selected, &previewPage)
		if err != nil {
			s.fail(w, r, 500, "render_failed")
			return
		}
		if layout != "" {
			body = layout
		}
	}
	jsonResponse(w, 200, map[string]template.HTML{"html": body})
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	for _, cidr := range s.cfg.TrustedProxies {
		_, network, _ := net.ParseCIDR(cidr)
		if network != nil && network.Contains(ip) {
			if forwarded := net.ParseIP(r.Header.Get("X-Real-IP")); forwarded != nil {
				return forwarded.String()
			}
		}
	}
	return host
}
func (s *Server) attempt(r *http.Request) bool {
	return s.attemptScoped(r, "write", 100)
}

const (
	// limiterWindow is how far back attemptScoped counts a client's requests.
	limiterWindow = 10 * time.Minute
	// limiterClients bounds the memory of the in-process limiter.
	limiterClients = 10000
)

// limiterClient names the network a request is rate limited as. An IPv6
// subscriber is usually given at least a /64, so counting individual addresses
// would let one client spread its requests across its own range.
func limiterClient(address string) string {
	ip := net.ParseIP(address)
	if ip == nil || ip.To4() != nil {
		return address
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

func (s *Server) attemptScoped(r *http.Request, scope string, limit int) bool {
	s.limiterMu.Lock()
	defer s.limiterMu.Unlock()
	now := time.Now()
	key := scope + ":" + limiterClient(s.clientIP(r))
	list, known := s.attempts[key]
	if !known && len(s.attempts) >= limiterClients {
		s.forgetIdleClients(now)
	}
	start := 0
	for start < len(list) && now.Sub(list[start]) > limiterWindow {
		start++
	}
	list = list[start:]
	if len(list) >= limit {
		s.attempts[key] = list
		return false
	}
	s.attempts[key] = append(list, now)
	return true
}

// forgetIdleClients keeps the limiter within limiterClients entries. Expired
// entries go first; if many distinct clients are active at once, the ones idle
// longest are forgotten too. Refusing every new client instead would let anyone
// with enough addresses lock all readers out of sign-in, comments and search.
func (s *Server) forgetIdleClients(now time.Time) {
	type client struct {
		key  string
		last time.Time
	}
	active := make([]client, 0, len(s.attempts))
	for key, list := range s.attempts {
		if len(list) == 0 || now.Sub(list[len(list)-1]) > limiterWindow {
			delete(s.attempts, key)
			continue
		}
		active = append(active, client{key, list[len(list)-1]})
	}
	if len(active) < limiterClients {
		return
	}
	// Free an eighth at once so a flood of new clients does not rescan the
	// table on every request.
	slices.SortFunc(active, func(a, b client) int { return a.last.Compare(b.last) })
	for _, idle := range active[:len(active)-limiterClients+limiterClients/8] {
		delete(s.attempts, idle.key)
	}
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	type item struct {
		Title       string `xml:"title"`
		Link        string `xml:"link"`
		GUID        string `xml:"guid"`
		Description string `xml:"description"`
		Date        string `xml:"pubDate"`
	}
	type channel struct {
		Title       string `xml:"title"`
		Link        string `xml:"link"`
		Description string `xml:"description"`
		Items       []item `xml:"item"`
	}
	v := struct {
		XMLName xml.Name `xml:"rss"`
		Version string   `xml:"version,attr"`
		Channel channel  `xml:"channel"`
	}{Version: "2.0", Channel: channel{Title: s.cfg.Title, Link: s.cfg.PublicURL, Description: s.cfg.Description}}
	entries, _, err := s.db.ListEntries(r.Context(), store.ListOptions{Public: true, Kind: "post", Limit: 100})
	if err != nil {
		s.failure(w, r, err)
		return
	}
	prefix := s.postURLPrefix(r.Context())
	for _, e := range entries {
		if e.AllowFeed {
			url := s.cfg.PublicURL + entryURLWithPrefix(e, prefix)
			guid := url
			if e.LegacyID != "" {
				guid = s.cfg.PublicURL + "/archives/" + e.LegacyID + "/"
			}
			v.Channel.Items = append(v.Channel.Items, item{e.Title, url, guid, string(s.renderer.HTML(e.Body, e.Format)), e.PublishedAt.Format(time.RFC1123Z)})
		}
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	_ = xml.NewEncoder(&buf).Encode(v)
	sum := sha256.Sum256(buf.Bytes())
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300, must-revalidate")
	w.Header().Set("ETag", etag)
	if matchETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf.Bytes())
	}
}
func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	type node struct {
		Loc      string `xml:"loc"`
		Modified string `xml:"lastmod"`
	}
	v := struct {
		XMLName xml.Name `xml:"urlset"`
		XMLNS   string   `xml:"xmlns,attr"`
		URLs    []node   `xml:"url"`
	}{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	entries, err := s.db.PublicSitemap(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	prefix := s.postURLPrefix(r.Context())
	for _, e := range entries {
		v.URLs = append(v.URLs, node{s.cfg.PublicURL + entryURLWithPrefix(e, prefix), e.UpdatedAt.Format(time.RFC3339)})
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(v)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	if s.identity(w, r, true, false) == nil {
		return
	}
	scope := r.URL.Query().Get("scope")
	if scope != "private" && scope != "public" {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	select {
	case s.exports <- struct{}{}:
		defer func() { <-s.exports }()
	default:
		s.fail(w, r, 429, "rate_limited")
		return
	}
	root, err := os.MkdirTemp("", "hoshiki-export-")
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer os.RemoveAll(root)
	destination := filepath.Join(root, "export")
	if _, err = transfer.CreateWithMedia(r.Context(), s.db, s.cfg, s.blobs, destination, "export", scope); err != nil {
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="hoshiki-`+scope+`-export.tar.gz"`)
	if err = transfer.Archive(r.Context(), destination, w); err != nil {
		slog.Error("export stream interrupted", "type", fmt.Sprintf("%T", err))
	}
}

func safeName(name string) string { return path.Base(strings.ReplaceAll(name, "\\", "/")) }
func checksum(b []byte) string    { v := sha256.Sum256(b); return hex.EncodeToString(v[:]) }
