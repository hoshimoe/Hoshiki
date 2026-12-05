package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func (s *Server) notificationFailure(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotificationsUnavailable) {
		s.fail(w, r, http.StatusServiceUnavailable, "notifications_unavailable")
		return
	}
	s.failure(w, r, err)
}

func (s *Server) notificationPreferences(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, false, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	var preferences store.NotificationPreferences
	var err error
	if r.Method == http.MethodGet {
		preferences, err = s.db.NotificationPreferences(r.Context(), identity.MemberID)
	} else {
		var input struct {
			Email   string `json:"email"`
			Replies bool   `json:"replies"`
		}
		if decode(r, &input) != nil {
			s.fail(w, r, 422, "invalid_input")
			return
		}
		preferences, err = s.db.SetNotificationPreferences(r.Context(), identity.MemberID, input.Email, input.Replies, r.Header.Get("Idempotency-Key"), s.cfg.Notify.Enabled)
	}
	if err != nil {
		s.notificationFailure(w, r, err)
		return
	}
	preferences.Available = s.cfg.Notify.Enabled
	jsonResponse(w, 200, preferences)
}

func (s *Server) notificationVerification(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, false, true)
	if identity == nil {
		return
	}
	var input struct{}
	if decode(r, &input) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	preferences, err := s.db.ResendNotificationVerification(r.Context(), identity.MemberID, r.Header.Get("Idempotency-Key"), s.cfg.Notify.Enabled)
	if err != nil {
		s.notificationFailure(w, r, err)
		return
	}
	preferences.Available = s.cfg.Notify.Enabled
	jsonResponse(w, 200, preferences)
}

func (s *Server) notificationVerify(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != strings.TrimRight(s.cfg.PublicURL, "/") {
		s.fail(w, r, 403, "forbidden")
		return
	}
	var input struct {
		Token string `json:"token"`
	}
	if decode(r, &input) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	preferences, err := s.db.VerifyNotificationEmail(r.Context(), input.Token)
	if err != nil {
		s.notificationFailure(w, r, err)
		return
	}
	preferences.Available = s.cfg.Notify.Enabled
	jsonResponse(w, 200, preferences)
}

func (s *Server) notificationUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != strings.TrimRight(s.cfg.PublicURL, "/") {
		s.fail(w, r, 403, "forbidden")
		return
	}
	var input struct {
		Token string `json:"token"`
	}
	if decode(r, &input) != nil {
		s.fail(w, r, 422, "invalid_input")
		return
	}
	if err := s.db.UnsubscribeNotifications(r.Context(), input.Token); err != nil {
		s.notificationFailure(w, r, err)
		return
	}
	jsonResponse(w, 200, map[string]bool{"ok": true})
}
