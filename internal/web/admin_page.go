package web

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/adminui"
	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

//go:embed templates/admin.gohtml
var adminPageSource string

//go:embed templates/admin-views.gohtml
var adminViewsSource string

// adminPageData is shared by the shell and every view template.
type adminPageData struct {
	SiteTitle           string
	DisplayName         string
	Initial             string
	Sections            []adminSectionData
	NavItems            []adminNavItem
	Scripts             []string
	Styles              []string
	DefaultRoute        string
	SessionIdle         string
	SessionLimit        string
	CanManageSettings   bool
	CanManageMedia      bool
	FriendsEnabled      bool
	PostURLPrefix       string
	PostSlugMode        string
	FuturePublishPolicy string
}

type adminSectionData struct {
	adminSection
	Views        []adminViewData
	DefaultRoute string
}

type adminNavItem struct {
	IsGroup    bool
	GroupID    string
	GroupLabel string
	Section    adminSectionData
	Children   []adminSectionData
}

type adminViewData struct {
	adminView
	Route string
	HTML  template.HTML
}

func (adminPageData) T(key string) string {
	if v, ok := defaultUIStrings[defaultUILanguage][key]; ok {
		return v
	}
	return key
}

func (d adminPageData) Tf(key string, args ...any) string {
	return fmt.Sprintf(d.T(key), args...)
}

// parseAdminTemplates assembles the admin shell from the core views and the
// templates of every mounted module.
func (s *Server) parseAdminTemplates() error {
	t := template.New("admin-page")
	sources := []string{adminPageSource, adminViewsSource, adminSettingsTemplate, appearanceTemplate}
	for _, source := range sources {
		if _, err := t.Parse(source); err != nil {
			return err
		}
	}
	for _, section := range s.adminSections {
		for _, view := range section.Views {
			if section.Module == "" && t.Lookup(view.Template) == nil {
				return fmt.Errorf("admin view %s/%s has no template %q", section.ID, view.ID, view.Template)
			}
		}
	}
	s.adminTemplate = t
	s.moduleTemplates = map[string]*template.Template{}
	s.moduleAssets = map[string]map[string]adminui.Asset{}
	for id, c := range s.adminContributions {
		parsed, err := template.New("module." + id + ".").Parse(c.Templates)
		if err != nil {
			return err
		}
		s.moduleTemplates[id] = parsed
		s.moduleAssets[id] = map[string]adminui.Asset{}
		for _, asset := range c.Assets {
			s.moduleAssets[id][asset.Name] = asset
		}
	}
	s.moduleCompiled = compileModuleAssets(s.adminContributions)
	return nil
}

// adminPage renders the management shell for the identity the admin gate has
// already authorized. Sections and views the identity cannot use are omitted.
func (s *Server) adminPage(w http.ResponseWriter, r *http.Request) {
	identity, _ := r.Context().Value(adminIdentityKey{}).(*auth.Identity)
	if identity == nil || !identity.CanAdmin {
		s.renderForbidden(w, r, identity, "這個帳號目前沒有後臺管理權限。")
		return
	}
	postPrefix, postSlugMode, futurePublishPolicy := "posts", "date_id", "allow"
	if s.db != nil {
		if policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize); err == nil {
			postPrefix = store.NormalizePostURLPrefix(policy.PostURLPrefix)
			if policy.PostSlugMode != "" {
				postSlugMode = policy.PostSlugMode
			}
			futurePublishPolicy = store.NormalizeFuturePublishPolicy(policy.FuturePublishPolicy)
		}
	}
	data := adminPageData{
		CanManageSettings:   permitted(identity, "settings.manage"),
		CanManageMedia:      permitted(identity, "media.manage"),
		FriendsEnabled:      s.links != nil,
		PostURLPrefix:       postPrefix,
		PostSlugMode:        postSlugMode,
		FuturePublishPolicy: futurePublishPolicy,
		SiteTitle:           s.cfg.Title,
		DisplayName:         identity.DisplayName,
		SessionIdle:         durationLabel(s.cfg.SessionIdleMinutes),
		SessionLimit:        durationLabel(s.cfg.SessionAbsoluteHours * 60),
	}
	if data.DisplayName == "" {
		data.DisplayName = "管理者"
	}
	initial, _ := utf8.DecodeRuneInString(data.DisplayName)
	data.Initial = string(initial)
	scripts := map[string]bool{}
	styles := map[string]bool{}
	moduleScript := false
	for _, section := range s.visibleAdminSections(identity) {
		moduleScript = moduleScript || section.Module != ""
		view := adminSectionData{adminSection: section}
		for _, item := range section.Views {
			route := section.ID + "/" + item.ID
			view.Views = append(view.Views, adminViewData{adminView: item, Route: route})
			if view.DefaultRoute == "" && !item.Hidden {
				view.DefaultRoute = route
			}
		}
		if data.DefaultRoute == "" {
			data.DefaultRoute = view.DefaultRoute
		}
		for _, script := range section.Scripts {
			if !scripts[script] {
				scripts[script] = true
				data.Scripts = append(data.Scripts, script)
			}
		}
		for _, style := range section.Styles {
			if !styles[style] {
				styles[style] = true
				data.Styles = append(data.Styles, style)
			}
		}
		data.Sections = append(data.Sections, view)
	}
	if moduleScript {
		data.Scripts = append([]string{"/assets/admin-module-api.js"}, data.Scripts...)
	}
	var community []adminSectionData
	flushCommunity := func() {
		if len(community) >= 2 {
			data.NavItems = append(data.NavItems, adminNavItem{
				IsGroup:    true,
				GroupID:    "community",
				GroupLabel: "友鏈與社群",
				Children:   community,
			})
		} else {
			for _, sec := range community {
				data.NavItems = append(data.NavItems, adminNavItem{Section: sec})
			}
		}
		community = nil
	}
	for _, sec := range data.Sections {
		if sec.ID == "links" || sec.ID == "linkapply" || sec.ID == "circle" {
			community = append(community, sec)
			continue
		}
		flushCommunity()
		data.NavItems = append(data.NavItems, adminNavItem{Section: sec})
	}
	flushCommunity()
	for i := range data.Sections {
		for j := range data.Sections[i].Views {
			var body bytes.Buffer
			selected := s.adminTemplate
			var context any = data
			if id := data.Sections[i].Module; id != "" {
				selected = s.moduleTemplates[id]
				context = adminui.Context{SiteTitle: data.SiteTitle, DisplayName: data.DisplayName, MemberID: identity.MemberID, ModuleID: id, Permissions: append([]string(nil), identity.Permissions...)}
			}
			if err := selected.ExecuteTemplate(&body, data.Sections[i].Views[j].Template, context); err != nil {
				slog.Error("admin view render failed", "view", data.Sections[i].Views[j].Route, "error", err)
				s.fail(w, r, 500, "render_failed")
				return
			}
			data.Sections[i].Views[j].HTML = template.HTML(body.String())
		}
	}
	var page bytes.Buffer
	if err := s.adminTemplate.ExecuteTemplate(&page, "admin-shell", data); err != nil {
		slog.Error("admin shell render failed", "error", err)
		s.fail(w, r, 500, "render_failed")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(page.Bytes())
}

// durationLabel describes a sign-in lifetime in the largest whole unit.
func durationLabel(minutes int) string {
	switch {
	case minutes >= 1440 && minutes%1440 == 0:
		return fmt.Sprintf("%d 天", minutes/1440)
	case minutes >= 60 && minutes%60 == 0:
		return fmt.Sprintf("%d 小時", minutes/60)
	default:
		return fmt.Sprintf("%d 分鐘", minutes)
	}
}
