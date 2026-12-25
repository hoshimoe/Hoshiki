package web

import (
	"net/http"
)

// Module assets follow the same visible-section decision as the shell without
// hitting remote OIDC introspection for every JS/CSS file.
func (s *Server) moduleAsset(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("module"), r.PathValue("asset")
	compiled, ok := s.moduleCompiled[id][name]
	if !ok {
		asset, exists := s.moduleAssets[id][name]
		if !exists || s.publicOnly {
			s.fail(w, r, 404, "not_found")
			return
		}
		compiled = buildCompiledAsset(asset.Name, asset.Data)
	}
	if s.publicOnly {
		s.fail(w, r, 404, "not_found")
		return
	}
	identity := s.identity(w, r, false, false)
	if identity == nil {
		return
	}
	for _, section := range s.visibleAdminSections(identity) {
		if section.Module == id {
			writeCompiledAsset(w, r, compiled, true)
			return
		}
	}
	s.fail(w, r, http.StatusForbidden, "forbidden")
}

func (s *Server) legacyFriendAsset(w http.ResponseWriter, r *http.Request) {
	if compiled, ok := s.moduleCompiled["friends"]["admin-links.js"]; ok {
		writeCompiledAsset(w, r, compiled, false)
		return
	}
	asset, ok := s.moduleAssets["friends"]["admin-links.js"]
	if !ok {
		s.fail(w, r, 404, "not_found")
		return
	}
	writeCompiledAsset(w, r, buildCompiledAsset(asset.Name, asset.Data), false)
}
