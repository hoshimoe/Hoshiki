package web

import (
	"github.com/hoshimoe/hoshiki/internal/store"
	"net/http"
)

func (s *Server) securityPolicy(w http.ResponseWriter, r *http.Request) {
	i := s.identity(w, r, true, r.Method != http.MethodGet)
	if i == nil {
		return
	}
	if r.Method == http.MethodPut {
		var patch store.SecurityPolicyPatch
		if err := decode(r, &patch); err != nil {
			s.failure(w, r, err)
			return
		}
		if _, err := s.db.SetSecurityPolicy(r.Context(), i.MemberID, patch, r.Header.Get("Idempotency-Key")); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	policy, err := s.db.SecurityPolicy(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	jsonResponse(w, http.StatusOK, policy)
}
