package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/hoshimoe/hoshiki/adminui"
)

type compiledAsset struct {
	name        string
	contentType string
	plain       []byte
	compressed  []byte
	version     string
	plainETag   string
	gzipETag    string
}

type assetStore struct {
	files map[string]*compiledAsset
}

func assetContentType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".txt", ".md":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func shouldGzipAsset(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs", ".css", ".json", ".svg", ".txt", ".md":
		return true
	default:
		return false
	}
}

func buildCompiledAsset(name string, data []byte) *compiledAsset {
	sum := sha256.Sum256(data)
	ver := hex.EncodeToString(sum[:])[:12]
	item := &compiledAsset{
		name:        name,
		contentType: assetContentType(name),
		plain:       data,
		version:     ver,
		plainETag:   `"` + ver + `-raw"`,
	}
	if shouldGzipAsset(name) && len(data) >= 256 {
		var buf bytes.Buffer
		w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err == nil {
			_, writeErr := w.Write(data)
			if writeErr == nil && w.Close() == nil && buf.Len() < len(data) {
				item.compressed = buf.Bytes()
				item.gzipETag = `"` + ver + `-gz"`
			}
		}
	}
	return item
}

func newAssetStore(static fs.FS, highlightCSS string) *assetStore {
	store := &assetStore{files: map[string]*compiledAsset{}}
	_ = fs.WalkDir(static, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(static, rel)
		if err != nil {
			return nil
		}
		clean := strings.TrimPrefix(path.Clean(rel), "/")
		store.files[clean] = buildCompiledAsset(clean, data)
		return nil
	})
	if highlightCSS != "" {
		store.files["code-highlight.css"] = buildCompiledAsset("code-highlight.css", []byte(highlightCSS))
	}
	return store
}

func (a *assetStore) versionedURL(rawURL string) string {
	if a == nil || !strings.HasPrefix(rawURL, "/assets/") || strings.Contains(rawURL, "?") {
		return rawURL
	}
	rel := strings.TrimPrefix(rawURL, "/assets/")
	if item, ok := a.files[rel]; ok {
		return rawURL + "?v=" + item.version
	}
	return rawURL
}

func (a *assetStore) serve(w http.ResponseWriter, r *http.Request, rel string, private bool) bool {
	if a == nil {
		return false
	}
	item, ok := a.files[strings.TrimPrefix(path.Clean(rel), "/")]
	if !ok {
		return false
	}
	writeCompiledAsset(w, r, item, private)
	return true
}

func writeCompiledAsset(w http.ResponseWriter, r *http.Request, item *compiledAsset, private bool) {
	if item == nil {
		http.NotFound(w, r)
		return
	}
	data, etag := item.plain, item.plainETag
	w.Header().Add("Vary", "Accept-Encoding")
	if len(item.compressed) > 0 && searchAcceptsGzip(r.Header.Get("Accept-Encoding")) {
		data, etag = item.compressed, item.gzipETag
		w.Header().Set("Content-Encoding", "gzip")
	}
	scope := "public"
	if private {
		scope = "private"
	}
	if private {
		w.Header().Set("Cache-Control", "private, no-store")
	} else if v := r.URL.Query().Get("v"); v == item.version {
		w.Header().Set("Cache-Control", scope+", max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=300, stale-while-revalidate=86400")
	}
	w.Header().Set("Content-Type", item.contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", etag)
	if matchETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func matchETag(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" {
		return false
	}
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		candidate = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(candidate), "W/"))
		if candidate == "*" || candidate == etag {
			return true
		}
	}
	return false
}

func (s *Server) serveStaticAsset(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/assets/")
	if rel == "" || strings.HasSuffix(rel, "/") || strings.Contains(rel, "..") {
		s.fail(w, r, http.StatusNotFound, "not_found")
		return
	}
	if s.staticAssets.serve(w, r, rel, false) {
		return
	}
	s.fail(w, r, http.StatusNotFound, "not_found")
}

func compileModuleAssets(contributions map[string]*adminui.Contribution) map[string]map[string]*compiledAsset {
	out := map[string]map[string]*compiledAsset{}
	for id, c := range contributions {
		if c == nil {
			continue
		}
		out[id] = map[string]*compiledAsset{}
		for _, asset := range c.Assets {
			out[id][asset.Name] = buildCompiledAsset(asset.Name, asset.Data)
		}
	}
	return out
}

func (s *Server) moduleAssetURL(moduleID, assetURL string) string {
	const prefix = "/assets/modules/"
	if strings.HasPrefix(assetURL, prefix) && !strings.Contains(assetURL, "?") {
		rest := strings.TrimPrefix(assetURL, prefix)
		mod, name, ok := strings.Cut(rest, "/")
		if ok && mod == moduleID {
			if item, exists := s.moduleCompiled[mod][name]; exists {
				return assetURL + "?v=" + item.version
			}
		}
	}
	return s.staticAssets.versionedURL(assetURL)
}
