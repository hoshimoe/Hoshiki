package web

import "net/http"

func (s *Server) avatarPreferences(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, false, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	if r.Method == http.MethodPut {
		var input struct {
			Enabled bool `json:"enabled"`
		}
		if err := decode(r, &input); err != nil {
			s.failure(w, r, err)
			return
		}
		if _, err := s.db.SetAvatarPreferences(r.Context(), identity.MemberID, input.Enabled, r.Header.Get("Idempotency-Key")); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	prefs, err := s.db.AvatarPreferences(r.Context(), identity.MemberID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	prefs.AvatarURL = s.avatars.localURL(prefs.AvatarURL)
	jsonResponse(w, http.StatusOK, prefs)
}
