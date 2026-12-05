package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/hoshimoe/hoshiki/adminui"
)

// Module assets follow the same fresh identity and visible-section decision as
// the shell. No directory listing, filesystem path or undeclared asset escapes.
func (s *Server) moduleAsset(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("module"), r.PathValue("asset")
	asset, ok := s.moduleAssets[id][name]
	if !ok || s.publicOnly {
		s.fail(w, r, 404, "not_found")
		return
	}
	identity := s.identity(w, r, true, false)
	if identity == nil {
		return
	}
	for _, section := range s.visibleAdminSections(identity) {
		if section.Module == id {
			writeModuleAsset(w, r, asset)
			return
		}
	}
	s.fail(w, r, http.StatusForbidden, "forbidden")
}

func writeModuleAsset(w http.ResponseWriter, r *http.Request, asset adminui.Asset) {
	types := map[string]string{"js": "text/javascript; charset=utf-8", "css": "text/css; charset=utf-8", "json": "application/json; charset=utf-8", "svg": "image/svg+xml", "png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "webp": "image/webp", "gif": "image/gif", "woff2": "font/woff2"}
	extension := asset.Name[strings.LastIndex(asset.Name, ".")+1:]
	w.Header().Set("Content-Type", types[extension])
	w.Header().Set("Content-Length", strconv.Itoa(len(asset.Data)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodHead {
		_, _ = w.Write(asset.Data)
	}
}

// This historical built-in URL contained no private data. Preserve its public
// delivery while the administration shell now uses the scoped asset URL.
func (s *Server) legacyFriendAsset(w http.ResponseWriter, r *http.Request) {
	asset, ok := s.moduleAssets["friends"]["admin-links.js"]
	if !ok {
		s.fail(w, r, 404, "not_found")
		return
	}
	writeModuleAsset(w, r, asset)
}
