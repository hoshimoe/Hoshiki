package web

import (
	"bytes"
	_ "embed"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/auth"
)

//go:embed templates/admin-signin.gohtml
var adminSignInSource string

var adminSignInTemplate = template.Must(template.New("admin-signin").Parse(adminSignInSource))

// loggedOut is where the identity provider returns the browser after ending its
// own session. The page the reader left from rides along as the provider's
// state; it only ever leads to a validated local page, and never back into the
// sign-in flow or to a management page that is hidden once signed out.
func (s *Server) loggedOut(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	target := auth.SafeReturn(r.URL.Query().Get("state"))
	if parsed, err := url.Parse(target); err != nil {
		target = "/"
	} else {
		landing := strings.TrimPrefix(path.Clean(parsed.Path), "/index.php")
		if landing == "/login" || landing == "/auth" || strings.HasPrefix(landing, "/auth/") || adminPath(landing) {
			target = "/"
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// identityProviderName names the sign-in provider: the configured display
// name, else the issuer host, else "" (generic wording).
func (s *Server) identityProviderName() string {
	if name := strings.TrimSpace(s.cfg.OIDC.DisplayName); name != "" {
		return name
	}
	if u, err := url.Parse(strings.TrimSpace(s.cfg.OIDC.Issuer)); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return ""
}

// loginPage preserves a local destination while the identity provider signs in.
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	returnURL := "/settings"
	if target := r.URL.Query().Get("return"); target != "" {
		returnURL = auth.SafeReturn(target)
	}
	if target, err := url.Parse(returnURL); err == nil {
		landing := strings.TrimPrefix(path.Clean(target.Path), "/index.php")
		if landing == "/login" || landing == "/auth" || strings.HasPrefix(landing, "/auth/") {
			returnURL = "/settings"
		}
	}
	identity, identityError := s.currentIdentity(r, false)
	status, message := http.StatusOK, ""
	switch {
	case !s.auth.Enabled():
		status, message = http.StatusServiceUnavailable, "登入暫時未開放，請稍後再試。"
	case identityError != nil && !errors.Is(identityError, auth.ErrUnauthenticated):
		status, message = http.StatusServiceUnavailable, "登入服務暫時無法使用，請稍後重試。"
	default:
		switch r.URL.Query().Get("login") {
		case "failed":
			message = "登入未完成，請重試。"
		case "cancelled":
			message = "已取消登入，你可以再次嘗試。"
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	loginURL := "/auth/login?" + url.Values{"return": {returnURL}}.Encode()
	// The page wears the site's selected theme, like the public pages around it.
	// A theme that cannot be read must not lock anyone out of signing in.
	look := page{}
	chosen, err := s.selectedTheme(r)
	if err != nil || chosen == nil {
		chosen, _ = s.themes.Get(defaultBuiltinThemeID)
	}
	if chosen != nil {
		setThemeFields(&look, chosen)
	}
	var body bytes.Buffer
	authenticated := identityError == nil && identity != nil
	showReturnLink := !authenticated && returnURL != "/" && returnURL != "/settings"
	if showReturnLink {
		if target, err := url.Parse(returnURL); err == nil {
			landing := strings.TrimPrefix(path.Clean(target.Path), "/index.php")
			if adminPath(landing) {
				showReturnLink = false
			}
		}
	}
	if err := adminSignInTemplate.Execute(&body, struct {
		SiteTitle, Message, LoginURL, ReturnURL, ThemeID, ProviderName string
		ThemeStyles                                                    []string
		Enabled, Authenticated, ShowReturnLink                         bool
	}{s.cfg.Title, message, loginURL, returnURL, look.ThemeID, s.identityProviderName(), look.ThemeStyles, s.auth.Enabled(), authenticated, showReturnLink}); err != nil {
		http.Error(w, "登入頁面暫時無法使用。", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body.Bytes())
}
