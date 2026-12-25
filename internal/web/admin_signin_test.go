package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

type adminEntryAuth struct {
	testIdentityService
	enabled     bool
	loginCalls  int
	loginReturn string
}

func (service *adminEntryAuth) Enabled() bool { return service.enabled }
func (service *adminEntryAuth) Login(w http.ResponseWriter, r *http.Request) {
	service.loginCalls++
	service.loginReturn = r.URL.Query().Get("return")
	http.Redirect(w, r, "https://identity.example.invalid/authorize", http.StatusFound)
}

func adminSignInFixture(t *testing.T) (*Server, *adminEntryAuth) {
	t.Helper()
	_, db, cfg := fixture(t)
	service := &adminEntryAuth{enabled: true}
	s, err := New(cfg, db, service)
	if err != nil {
		t.Fatal(err)
	}
	return s, service
}

func TestAdminSignInNavigationAndCallbackRetry(t *testing.T) {
	s, service := adminSignInFixture(t)
	for _, pathname := range []string{"/login", "/login?login=failed", "/login?login=cancelled"} {
		w := request(s, "GET", pathname, "")
		if w.Code != 200 {
			t.Fatal("configured OIDC entry unavailable", pathname, w.Code)
		}
		for _, marker := range []string{`id="hoshi-id-login"`, `href="/auth/login?return=%2Fsettings"`, `class="button admin-signin-button"`, `id="hoshi-id-login-button"`, `id="admin-signin-note"`, `前往登入`, `使用外部帳號繼續。`} {
			if !strings.Contains(w.Body.String(), marker) {
				t.Fatal("native sign-in control missing", marker)
			}
		}
		for _, removed := range []string{`type="password"`, `name="email"`, `<form`, `/auth/admin/login`, `/assets/admin-login.css`, `id="editor"`, `管理員`, `return=/admin`} {
			if strings.Contains(w.Body.String(), removed) {
				t.Fatal("superseded local credentials or admin editor exposed", removed)
			}
		}
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || w.Header().Get("Referrer-Policy") != "no-referrer" || strings.Contains(w.Header().Get("Content-Security-Policy"), "cloudflareinsights") || !strings.Contains(w.Body.String(), `content="noindex,nofollow,nosnippet"`) {
			t.Fatal("sign-in response privacy headers")
		}
	}
	if w := request(s, "GET", "/login?login=failed", ""); !strings.Contains(w.Body.String(), "登入未完成，請重試。") {
		t.Fatal("failed callback lacks retry guidance")
	}
	// The core names no particular provider; a deployment names its own.
	if body := request(s, "GET", "/login", "").Body.String(); strings.Contains(body, "Hoshi ID") {
		t.Fatal("sign-in page names a provider the deployment did not configure")
	}
	s.cfg.OIDC.DisplayName = "Example <ID>"
	body := request(s, "GET", "/login", "").Body.String()
	if !strings.Contains(body, "前往 Example &lt;ID&gt; 登入") || !strings.Contains(body, "使用 Example &lt;ID&gt; 帳號繼續。") || !strings.Contains(body, "本站使用 Example &lt;ID&gt; 提供身分認證服務，您即將前往 Example &lt;ID&gt; 登入與註冊。") || strings.Contains(body, "Example <ID>") {
		t.Fatal("configured provider name missing or unescaped on the sign-in page")
	}
	s.cfg.OIDC.DisplayName = ""
	origIssuer := s.cfg.OIDC.Issuer
	s.cfg.OIDC.Issuer = "https://id.example.invalid/realms/x"
	if hostBody := request(s, "GET", "/login", "").Body.String(); !strings.Contains(hostBody, "前往 id.example.invalid 登入") {
		t.Fatal("issuer hostname fallback missing on the sign-in page")
	}
	s.cfg.OIDC.Issuer = origIssuer
	if w := request(s, "GET", "/login?login=cancelled", ""); !strings.Contains(w.Body.String(), "已取消登入") {
		t.Fatal("cancelled callback lacks retry guidance")
	}
	untrusted := "<script>untrusted-callback-detail</script>"
	if w := request(s, "GET", "/login?login="+url.QueryEscape(untrusted), ""); strings.Contains(w.Body.String(), "untrusted-callback-detail") {
		t.Fatal("arbitrary callback details echoed")
	}
	if service.loginCalls != 0 {
		t.Fatal("viewing a sign-in page started an OAuth flow")
	}
	w := request(s, "GET", "/auth/login?return=%2Fsettings", "")
	if w.Code != http.StatusFound || service.loginCalls != 1 || service.loginReturn != "/settings" {
		t.Fatal("native navigation did not reach existing OIDC entry")
	}
}

func TestLoginPageSafeReturnAndAccountPrivacy(t *testing.T) {
	s, service := adminSignInFixture(t)
	for _, tc := range []struct{ target, want string }{
		{"/admin", "/admin"},
		{"/archives/文章?from=feed#comments", "/archives/%E6%96%87%E7%AB%A0?from=feed#comments"},
		{"https://outside.example/", "/"},
		{"//outside.example/", "/"},
		{"/%2foutside.example/", "/"},
		{"/login?return=/admin", "/settings"},
		{"/auth/login", "/settings"},
		{"/index.php/auth/login", "/settings"},
		{"/./login", "/settings"},
	} {
		w := request(s, "GET", "/login?return="+url.QueryEscape(tc.target), "")
		want := `href="/auth/login?return=` + url.QueryEscape(tc.want) + `"`
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatal("sign-in did not preserve a safe local return", tc.target, w.Code)
		}
	}
	service.Identity = &auth.Identity{MemberID: "reader", Issuer: "https://identity.example.invalid", Subject: "private-subject", DisplayName: "private-account-label"}
	w := request(s, "GET", "/login", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "你已登入") || !strings.Contains(w.Body.String(), `href="/settings">繼續瀏覽`) {
		t.Fatal("signed-in reader cannot continue from the general login page")
	}
	for _, private := range []string{"private-account-label", "private-subject", "管理員", `href="/admin"`} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatal("login page exposed account or role details")
		}
	}
}

// The page has one clear primary action in every state: signing in when signed
// out, continuing when already signed in (signing in again is only a quiet text
// link), and nothing to press while sign-in is closed. The OIDC entry and the
// return target are the ones the flow always used.
func TestLoginPageHasOnePrimaryAction(t *testing.T) {
	s, service := adminSignInFixture(t)
	const primary = `class="button admin-signin-button"`
	target := url.QueryEscape("/archives/post/")

	body := request(s, "GET", "/login?return="+target, "").Body.String()
	if strings.Count(body, primary) != 1 || !strings.Contains(body, `<a class="button admin-signin-button" id="hoshi-id-login-button" href="/auth/login?return=%2Farchives%2Fpost%2F" aria-describedby="admin-signin-note">前往登入</a>`) || !strings.Contains(body, `<a class="admin-signin-home" href="/archives/post/">返回原本頁面</a>`) || strings.Contains(body, "回到網站") || strings.Contains(body, "admin-signin-secondary") || strings.Contains(body, "你已登入") {
		t.Fatal("signed out: exactly one primary action, the sign-in link, and return link without redundant home link expected")
	}

	defaultBody := request(s, "GET", "/login", "").Body.String()
	if strings.Contains(defaultBody, "返回原本頁面") || !strings.Contains(defaultBody, "回到網站") {
		t.Fatal("default /login should show 回到網站 without 返回原本頁面")
	}

	service.Identity = &auth.Identity{MemberID: "reader", Issuer: "https://identity.example.invalid", Subject: "subject"}
	body = request(s, "GET", "/login?return="+target, "").Body.String()
	secondary := `<a class="admin-signin-secondary" id="hoshi-id-login-button" href="/auth/login?return=%2Farchives%2Fpost%2F">重新登入</a>`
	continueLink := `<a class="button admin-signin-button" href="/archives/post/">繼續瀏覽</a>`
	if strings.Count(body, primary) != 1 || !strings.Contains(body, continueLink) || !strings.Contains(body, secondary) || strings.Contains(body, "返回原本頁面") || strings.Index(body, continueLink) > strings.Index(body, secondary) {
		t.Fatal("signed in: continuing is the one primary action and signing in again a quiet link after it")
	}
	if strings.Count(body, `id="hoshi-id-login-button"`) != 1 || strings.Contains(body, "前往登入") || strings.Contains(body, "admin-signin-note") {
		t.Fatal("signed in: the sign-in link must not be offered twice and note must be hidden")
	}

	service.Identity = nil
	service.enabled = false
	w := request(s, "GET", "/login", "")
	body = w.Body.String()
	if w.Code != 503 || !strings.Contains(body, "登入暫時未開放") || strings.Contains(body, `class="button`) || strings.Contains(body, "admin-signin-secondary") || strings.Contains(body, `id="hoshi-id-login-button"`) || strings.Contains(body, "admin-signin-note") {
		t.Fatal("closed sign-in must explain itself without offering an action", w.Code)
	}
}

func TestAdminEntryDenialAndProtectedRoutes(t *testing.T) {
	s, service := adminSignInFixture(t)
	for _, path := range []string{"/admin", "/admin/", "/admin/anything", "/index.php/admin", "/%61dmin"} {
		w := request(s, "GET", path, "")
		if w.Code != 303 || !strings.HasPrefix(w.Header().Get("Location"), "/login?") {
			t.Fatal(path, w.Code)
		}
	}
	for _, path := range []string{"/api/v1/admin", "/api/v1/admin/reading-settings", "/api/v1/admin/unknown"} {
		if w := request(s, "GET", path, ""); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
	}
	service.enabled = false
	if w := request(s, "GET", "/login", ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestAdminSignInFreshSessionAndOwnerSetting(t *testing.T) {
	s, service := adminSignInFixture(t)
	provider := "https://identity.example.invalid"
	member, err := s.db.ResolveMember(t.Context(), provider, "owner-subject", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Admins = []config.Admin{{Issuer: provider, Subject: "owner-subject"}}
	service.Identity = &auth.Identity{MemberID: member, Issuer: provider, Subject: "owner-subject", CSRFToken: "test-csrf"}
	if w := request(s, "GET", "/admin", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `id="logout"`) || !strings.Contains(w.Body.String(), `name="show_comment_time"`) {
		t.Fatal("allowlisted owner cannot use existing admin UI", w.Code)
	}
	r := httptest.NewRequest("PUT", "http://localhost:26820/api/v1/admin/reading-settings", strings.NewReader(`{"show_comment_time":true}`))
	r.Header.Set("Origin", s.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", "test-csrf")
	r.Header.Set("Idempotency-Key", store.ID())
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"show_comment_time":true`) {
		t.Fatal("allowlisted owner cannot change comment time", w.Code)
	}
	service.FreshError = auth.ErrUnauthenticated
	if w := request(s, "GET", "/admin", ""); w.Code != 303 {
		t.Fatal("expired session exposed the admin entry", w.Code)
	}
	if w := request(s, "GET", "/login?return=/admin", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `id="hoshi-id-login"`) {
		t.Fatal("expired session cannot retry on the public login page", w.Code)
	}
	if w := request(s, "GET", "/api/v1/admin/reading-settings", ""); w.Code != 401 {
		t.Fatal("expired session still has API authority", w.Code)
	}
	service.FreshError = auth.ErrUnavailable
	if w := request(s, "GET", "/admin", ""); w.Code != 503 || !strings.Contains(w.Body.String(), "hoshiki.identity_unavailable") || strings.Contains(w.Body.String(), `id="hoshi-id-login"`) {
		t.Fatal("temporary identity failure lacks generic retry", w.Code)
	}
}
