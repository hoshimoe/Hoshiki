package web

import (
	"github.com/hoshimoe/hoshiki/modules"
	"net/http"
)

// SetDataModules receives validated metadata at startup. Module documents stay
// private behind each module's own domain API.
func (s *Server) SetDataModules(items []modules.Manifest) { s.dataModules = items }

// SetDisabledDataModules records registered modules that were intentionally
// disabled via configuration so the admin modules view can display them clearly.
func (s *Server) SetDisabledDataModules(items []modules.Manifest) { s.disabledDataModules = items }

func (s *Server) dataModuleList(w http.ResponseWriter, r *http.Request) {
	if s.identity(w, r, true, false) == nil {
		return
	}
	items := s.dataModules
	if items == nil {
		items = []modules.Manifest{}
	}
	disabled := s.disabledDataModules
	if disabled == nil {
		disabled = []modules.Manifest{}
	}
	storageMode := "moduledata.v1"
	if s.moduleRuntime == nil {
		storageMode = "external"
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"items":                    items,
		"disabled":                 disabled,
		"storage":                  storageMode,
		"data_retained_on_disable": true,
	})
}
