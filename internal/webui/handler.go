// Package webui serves the console's single-page app (web/dist) from the
// gateway.
//
// Most of what makes the console load fast is decided here:
//
//   - Files under /assets/ are content-hashed by the build, so they are served
//     as immutable for a year. A browser that has seen a chunk never asks for
//     it again.
//   - Everything else (index.html, sw.js, the manifest, icons) is served
//     no-cache with a strong ETag, so the browser revalidates on every load and
//     a release is seen at once, at the cost of a 304.
//   - The build writes Brotli and gzip copies next to each file
//     (web/scripts/pwa.ts); the one the browser accepts is sent, so nothing is
//     compressed per request.
//   - A missing /assets/ file is a 404, never the index.html fallback. A tab
//     still running an old build that asks for a chunk the new build dropped
//     must see the failure (and reload onto the new build) rather than get
//     HTML back as JavaScript, which is a blank page.
//
// The setup redirects the old inline handler did are kept, but only for the two
// paths they concern, so loading a chunk no longer costs a database query.
package webui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

const (
	indexFile = "index.html"

	cacheImmutable  = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache"
)

// staticExt are extensions that name a file, never an SPA route. A request for
// one that does not exist is a 404 rather than index.html.
var staticExt = map[string]bool{
	".js": true, ".mjs": true, ".css": true, ".map": true, ".json": true,
	".webmanifest": true, ".svg": true, ".png": true, ".ico": true, ".jpg": true,
	".jpeg": true, ".webp": true, ".avif": true, ".woff": true, ".woff2": true,
	".txt": true, ".br": true, ".gz": true, ".wasm": true,
}

// Options configures a Handler.
type Options struct {
	// Immutable says the file system cannot change while it is served, which
	// is true of the embedded build. Files are then read and hashed once.
	// Serving web/dist from disk leaves it false so a rebuild shows up on the
	// next request.
	Immutable bool

	// IsSetup reports whether the instance has been set up. "/" redirects to
	// /setup until it has, and /setup redirects to "/" after. Nil skips both.
	IsSetup func(context.Context) (bool, error)
}

// Handler serves the built console.
type Handler struct {
	fsys fs.FS
	opts Options

	cache sync.Map // path -> *file, or missing{} when Immutable
}

type missing struct{}

type variant struct {
	body []byte
	etag string
}

type file struct {
	contentType string
	identity    variant
	br, gz      *variant
}

// New returns a Handler serving fsys, which holds the contents of web/dist.
func New(fsys fs.FS, opts Options) *Handler {
	return &Handler{fsys: fsys, opts: opts}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	urlPath := path.Clean("/" + r.URL.Path)

	if h.opts.IsSetup != nil && (urlPath == "/" || urlPath == "/setup") {
		isSetup, err := h.opts.IsSetup(r.Context())
		if err != nil {
			slog.Warn("could not read setup status; serving the console as is", "error", err)
		} else if urlPath == "/" && !isSetup {
			http.Redirect(w, r, "/setup", http.StatusTemporaryRedirect)
			return
		} else if urlPath == "/setup" && isSetup {
			http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
			return
		}
	}

	name := strings.TrimPrefix(urlPath, "/")
	if name == "" {
		name = indexFile
	}

	f, err := h.load(name)
	if err != nil {
		slog.Error("could not read console file", "path", name, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if f == nil {
		if strings.HasPrefix(urlPath, "/assets/") || staticExt[path.Ext(urlPath)] {
			w.Header().Set("Cache-Control", cacheRevalidate)
			http.NotFound(w, r)
			return
		}
		// Any other path is a client-side route.
		name = indexFile
		if f, err = h.load(name); err != nil || f == nil {
			http.Error(w, "index.html not found", http.StatusInternalServerError)
			return
		}
	}

	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", cacheImmutable)
	} else {
		w.Header().Set("Cache-Control", cacheRevalidate)
	}
	h.write(w, r, f)
}

func (h *Handler) write(w http.ResponseWriter, r *http.Request, f *file) {
	hdr := w.Header()
	hdr.Set("Content-Type", f.contentType)
	hdr.Set("X-Content-Type-Options", "nosniff")

	v := &f.identity
	if f.br != nil || f.gz != nil {
		hdr.Add("Vary", "Accept-Encoding")
		accept := r.Header.Get("Accept-Encoding")
		switch {
		case f.br != nil && accepts(accept, "br"):
			v = f.br
			hdr.Set("Content-Encoding", "br")
		case f.gz != nil && accepts(accept, "gzip"):
			v = f.gz
			hdr.Set("Content-Encoding", "gzip")
		}
	}

	hdr.Set("ETag", v.etag)
	if etagMatches(r.Header.Get("If-None-Match"), v.etag) {
		hdr.Del("Content-Encoding")
		w.WriteHeader(http.StatusNotModified)
		return
	}

	hdr.Set("Content-Length", strconv.Itoa(len(v.body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(v.body)
	}
}

// load returns the named file with its compressed copies, or nil when there is
// no such file.
func (h *Handler) load(name string) (*file, error) {
	if h.opts.Immutable {
		if cached, ok := h.cache.Load(name); ok {
			if f, ok := cached.(*file); ok {
				return f, nil
			}
			return nil, nil
		}
	}

	f, err := h.read(name)
	if err != nil {
		return nil, err
	}
	if h.opts.Immutable {
		if f == nil {
			h.cache.Store(name, missing{})
		} else {
			h.cache.Store(name, f)
		}
	}
	return f, nil
}

func (h *Handler) read(name string) (*file, error) {
	if !fs.ValidPath(name) {
		return nil, nil
	}
	body, err := h.readOptional(name)
	if err != nil || body == nil {
		return nil, err
	}

	f := &file{
		contentType: contentType(name),
		identity:    variant{body: body, etag: etag(body, "")},
	}
	// The suffix keeps each representation's tag distinct, as a strong ETag
	// must be.
	if br, err := h.readOptional(name + ".br"); err != nil {
		return nil, err
	} else if br != nil {
		f.br = &variant{body: br, etag: etag(body, "-br")}
	}
	if gz, err := h.readOptional(name + ".gz"); err != nil {
		return nil, err
	} else if gz != nil {
		f.gz = &variant{body: gz, etag: etag(body, "-gz")}
	}
	return f, nil
}

// readOptional reads a regular file, returning nil for one that does not exist
// or is a directory.
func (h *Handler) readOptional(name string) ([]byte, error) {
	info, err := fs.Stat(h.fsys, name)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.IsDir()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return fs.ReadFile(h.fsys, name)
}

func etag(body []byte, suffix string) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:8]) + suffix + `"`
}

func contentType(name string) string {
	switch path.Ext(name) {
	case ".webmanifest":
		return "application/manifest+json"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// accepts reports whether an Accept-Encoding header allows coding, honouring
// an explicit q=0.
func accepts(header, coding string) bool {
	for part := range strings.SplitSeq(header, ",") {
		token, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(token), coding) {
			continue
		}
		for param := range strings.SplitSeq(params, ";") {
			key, value, _ := strings.Cut(strings.TrimSpace(param), "=")
			if strings.EqualFold(key, "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				return err == nil && q > 0
			}
		}
		return true
	}
	return false
}

func etagMatches(header, tag string) bool {
	if header == "" {
		return false
	}
	for candidate := range strings.SplitSeq(header, ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == "*" || candidate == tag {
			return true
		}
	}
	return false
}
