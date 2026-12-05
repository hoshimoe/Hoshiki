package web

import (
	"github.com/hoshimoe/hoshiki/modules"
	"net/http"
)

// SetDataModules receives validated metadata at startup. Module documents stay
// private behind each module's own domain API.
func (s *Server) SetDataModules(items []modules.Manifest) { s.dataModules = items }

func (s *Server) dataModuleList(w http.ResponseWriter, r *http.Request) {
	if s.identity(w, r, true, false) == nil {
		return
	}
	items := s.dataModules
	if items == nil {
		items = []modules.Manifest{}
	}
	jsonResponse(w, http.StatusOK, map[string]any{"items": items, "storage": "moduledata.v1", "data_retained_on_disable": true})
}
