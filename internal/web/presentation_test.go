package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/render"
	"github.com/hoshimoe/hoshiki/internal/store"
	"golang.org/x/net/html"
)

func TestResponsiveImagesKeepContentAndOriginal(t *testing.T) {
	source := render.HTML(`<p><a href="https://example.com/?a=1&amp;b=2">quoted &amp; escaped</a></p><img src="/media/0123456789abcdef0123456789abcdef/photo.jpg" alt="&quot;Hello&quot;"><img src="/media/0123456789abcdef0123456789abcdef/animation.gif">`, "html")
	result := string(responsiveImages(source, "https://blog.example.com"))
	for _, expected := range []string{"a=1&amp;b=2", "quoted &amp; escaped", "width=320 320w", "data-original=", "loading=\"lazy\"", "animation.gif\""} {
		if !strings.Contains(result, expected) {
			t.Fatal(expected, result)
		}
	}
	if strings.Contains(result, "animation.gif?width=") {
		t.Fatal("animated GIF was replaced by still image")
	}
	if strings.Contains(result, `alt=""Hello""`) {
		t.Fatal("image attribute escaping was lost")
	}
	tokens := html.NewTokenizer(strings.NewReader(result))
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		token := tokens.Token()
		if token.Data == "img" {
			for _, attribute := range token.Attr {
				if attribute.Key == "alt" && attribute.Val == `"Hello"` {
					return
				}
			}
		}
	}
	t.Fatal("quoted alternative text was lost")
}

func serverWithTagline(t *testing.T, tagline string) *Server {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults()
	cfg.DatabasePath = filepath.Join(root, "site.db")
	cfg.MediaDir = filepath.Join(root, "media")
	cfg.Tagline = tagline
	if err := os.Mkdir(cfg.MediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	manager, err := auth.New(db.DB(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	s, err := New(cfg, db, manager)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestHomePageTaglineRender(t *testing.T) {
	withTagline := serverWithTagline(t, "以筆觀星")
	home := request(withTagline, "GET", "/", "")
	if home.Code != 200 {
		t.Fatalf("GET / returned %d", home.Code)
	}
	homeHTML := home.Body.String()
	for _, want := range []string{
		`<title>Hoshiki · 以筆觀星</title>`,
		`<meta property="og:title" content="Hoshiki · 以筆觀星">`,
	} {
		if !strings.Contains(homeHTML, want) {
			t.Fatalf("home HTML missing %q", want)
		}
	}

	archives := request(withTagline, "GET", "/archives/", "")
	if archives.Code != 200 {
		t.Fatalf("GET /archives/ returned %d", archives.Code)
	}
	archivesHTML := archives.Body.String()
	if !strings.Contains(archivesHTML, `· Hoshiki</title>`) || strings.Contains(archivesHTML, `以筆觀星</title>`) {
		t.Fatalf("inner archive title unexpected: %s", archivesHTML)
	}

	withoutTagline := serverWithTagline(t, "")
	plainHome := request(withoutTagline, "GET", "/", "")
	if plainHome.Code != 200 {
		t.Fatalf("GET / without tagline returned %d", plainHome.Code)
	}
	plainHTML := plainHome.Body.String()
	if !strings.Contains(plainHTML, `<title>Hoshiki</title>`) {
		t.Fatalf("home HTML without tagline unexpected title: %s", plainHTML)
	}
}
