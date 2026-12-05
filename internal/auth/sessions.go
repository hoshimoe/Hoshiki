package auth

import (
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/authstate"
	"github.com/hoshimoe/hoshiki/internal/store"
)

// createSession rotates the requesting browser's session and commits all server
// state before emitting its opaque cookie, for both OIDC and local owner login.
func (m *Manager) createSession(w http.ResponseWriter, r *http.Request, issuer, subject, display string, payload any) error {
	if m.resolver == nil {
		return ErrUnavailable
	}
	if len(display) > 256 {
		display = display[:256]
		for !utf8.ValidString(display) {
			display = display[:len(display)-1]
		}
	}
	member, err := m.resolver(r.Context(), issuer, subject, display)
	if err != nil || member == "" {
		return ErrUnavailable
	}
	session, err := randomToken()
	if err != nil {
		return ErrUnavailable
	}
	csrf, err := randomToken()
	if err != nil {
		return ErrUnavailable
	}
	sealed, err := m.seal(payload)
	if err != nil {
		return ErrUnavailable
	}
	now := time.Now().Unix()
	expire := now + int64(m.cfg.SessionAbsoluteHours)*3600
	previous := ""
	if old, err := r.Cookie(m.cookieName("session")); err == nil {
		previous = digest(old.Value)
	}
	next := authstate.Session{Hash: digest(session), MemberID: member, Issuer: issuer, Subject: subject, DisplayName: display, CSRF: csrf, Ciphertext: sealed, Created: now, LastSeen: now, Expires: expire}
	if err := m.state.RotateAuthSession(r.Context(), previous, next, now, int64(m.cfg.SessionIdleMinutes)*60); err != nil {
		return ErrUnavailable
	}
	if tok, ok := payload.(tokens); ok && tok.EmailVerified && strings.TrimSpace(tok.Email) != "" {
		if syncer, ok := m.state.(store.VerifiedEmailRepository); ok {
			if err := syncer.SyncVerifiedEmail(r.Context(), member, tok.Email); err != nil {
				slog.Warn("sync verified email failed", "code", "sync_verified_email")
			}
		}
	}
	m.cookie(w, "session", session, m.cfg.SessionAbsoluteHours*3600)
	return nil
}
