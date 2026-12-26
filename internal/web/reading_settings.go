package web

import (
	"github.com/hoshimoe/hoshiki/internal/store"
	"net/http"
)

func (s *Server) readingSettings(w http.ResponseWriter, r *http.Request) {
	identity := s.identity(w, r, true, r.Method != http.MethodGet)
	if identity == nil {
		return
	}
	if r.Method == http.MethodPut {
		var input store.ReadingPolicyPatch
		if err := decode(r, &input); err != nil {
			s.failure(w, r, err)
			return
		}
		if input.DefaultCoverMediaID != nil && *input.DefaultCoverMediaID != "" {
			if err := s.checkMediaPermission(r.Context(), identity, []string{*input.DefaultCoverMediaID}); err != nil {
				s.failure(w, r, err)
				return
			}
			media, err := s.db.Media(r.Context(), *input.DefaultCoverMediaID)
			if err == nil {
				err = s.verifyMedia(r.Context(), media)
			}
			if err != nil {
				s.failure(w, r, err)
				return
			}
		}
		if _, err := s.db.SetReadingPolicy(r.Context(), identity.MemberID, input, r.Header.Get("Idempotency-Key"), s.cfg.HomePageSize); err != nil {
			s.failure(w, r, err)
			return
		}
		if input.PostURLPrefix != nil && s.clientSearch() {
			_ = s.RebuildPublicSearch(r.Context())
		}
	}
	policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, http.StatusOK, policy)
}

func (s *Server) publicReadingSettings(w http.ResponseWriter, r *http.Request) {
	policy, err := s.db.ReadingPolicy(r.Context(), s.cfg.HomePageSize)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, http.StatusOK, policy)
}
