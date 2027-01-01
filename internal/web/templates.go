package web

import (
	"embed"
	"html/template"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/modules/linkapply"
)

//go:embed assets/*
var assets embed.FS

//go:embed templates/page.gohtml
var pageTemplate string

//go:embed templates/common.gohtml
var commonTemplate string

//go:embed templates/appearance.gohtml
var appearanceTemplate string

//go:embed templates/visitor-settings.gohtml
var visitorSettingsTemplate string

//go:embed templates/admin-settings.gohtml
var adminSettingsTemplate string

//go:embed templates/page-templates.gohtml
var pageTemplatesSource string

var pageTemplates = template.Must(template.New("page-templates").Parse(pageTemplatesSource))

type entryView struct {
	store.Entry
	URL           string
	HTML          template.HTML
	Date          string
	CoverURL      string
	ExplicitCover bool
	// ExplicitExcerpt reports an excerpt the author wrote; otherwise Excerpt
	// repeats the start of the body, which a lede above the body would echo.
	ExplicitExcerpt bool
	ActiveLanguage  string
	Languages       []entryLanguageOption
	AvailableLangs  string
	UI              map[string]string
}

func (e entryView) T(key string) string {
	if e.UI != nil {
		if v, ok := e.UI[key]; ok {
			return v
		}
	}
	if v, ok := defaultUIStrings[defaultUILanguage][key]; ok {
		return v
	}
	return key
}

type notice struct {
	Title string
	HTML  template.HTML
}
type siteNoticeView struct {
	ID             string
	AckVersion     int64
	Kind           string
	Tone           string
	Title          string
	HTML           template.HTML
	ActionLabel    string
	ActionURL      string
	ActionExternal bool
	ConfirmLabel   string
	Dismissible    bool
}
type pageLink struct {
	Label, URL   string
	Current, Gap bool
}
type memberProfileCommentView struct {
	ID         string
	EntryTitle string
	EntryURL   string
	CommentURL string
	Body       string
	BodyParts  []store.CommentBodyPart
	Date       string
	DateTime   string
}
type memberProfileView struct {
	PublicKey      string
	DisplayName    string
	Initial        string
	AvatarURL      string
	Roles          []string
	JoinedDate     string
	PostCount      int
	CommentCount   int
	Tab            string
	Sort           string
	ShowPosts      bool
	ShowComments   bool
	Posts          []entryView
	PostsPage      int
	PostsPages     int
	PostsPrevious  string
	PostsNext      string
	PostsPageLinks []pageLink
	Comments       []memberProfileCommentView
	CommentPage    int
	CommentPages   int
	CommentPrev    string
	CommentNext    string
}
type page struct {
	Title, Description, Canonical, SiteTitle, SiteTagline, Author, View, Error string
	AccountName                                                                string
	Entries                                                                    []entryView
	Entry                                                                      *entryView
	PageBody                                                                   template.HTML
	Comments                                                                   []store.Comment
	CommentPage, CommentPageSize, CommentTotal, CommentPages                   int
	CommentPrevious, CommentNext                                               string
	Taxonomies                                                                 []store.Taxonomy
	PublicAuthors                                                              []store.PublicAuthor
	FilterAuthor, FilterAuthorName, FilterPinned, FilterSort, FilterDirection  string
	HasActiveFilters                                                           bool
	Profile                                                                    *memberProfileView
	Next, Previous                                                             string
	AuthEnabled                                                                bool
	CanAdmin                                                                   bool
	CanEditEntry                                                               bool
	FriendsEnabled                                                             bool
	Notices                                                                    []notice
	BannerNotices, HeroNotices, FullscreenNotices                              []siteNoticeView
	ThemeID, ThemeAssetBase                                                    string
	ThemeStyles                                                                []string
	SearchQuery, NotificationAction                                            string
	SearchScopeLabel                                                           string
	ClientSearch                                                               bool
	SearchTaxonomy, SearchTaxonomyKind                                         string
	SearchYear, SearchMonth, SearchPageSize                                    int
	PageNumber, PageCount                                                      int
	PageLinks                                                                  []pageLink
	ShowMasthead                                                               bool
	CommentsEnabled                                                            bool
	IsPreview                                                                  bool
	IsPreviewEmbed                                                             bool
	PreviewURL                                                                 string
	Friends                                                                    *store.FriendList
	FriendsVisible                                                             map[string]bool
	LinkApply                                                                  *linkapply.PublicConfig
	CircleEnabled                                                              bool
	Circle                                                                     *circlePageData
	Reading                                                                    store.ReadingPolicy
	ExternalNewTab                                                             bool
	FriendsPrevious, FriendsNext                                               string
	SiteLayout                                                                 store.SiteLayout
	HeaderNavigation, FooterNavigation, HeroNavigation                         []navigationLink
	HeaderGroups, FooterGroups                                                 []navigationGroup
	PageKind, PageURL                                                          string
	IndependentCommentPage                                                     bool
	ActiveLanguage                                                             string
	AuthoredLanguage                                                           bool
	UILanguage                                                                 string
	HTMLLang                                                                   string
	UI                                                                         map[string]string
	ClientI18nJSON                                                             string
	LangPromptJSON                                                             string
	SharedPrefsJSON                                                            string
	PublicOnly                                                                 bool
	Now                                                                        time.Time
}

// The built-in themes share one page template; each differs only in its stylesheets.
var templates = template.Must(template.New("page").Funcs(template.FuncMap{
	"date": func(t time.Time) string { return t.Format("2006.01.02") },
}).Parse(pageTemplate + commonTemplate + appearanceTemplate + visitorSettingsTemplate))
