package webui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func testFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                {Data: []byte("<!doctype html><title>Panmail</title>")},
		"index.html.br":             {Data: []byte("br-index")},
		"index.html.gz":             {Data: []byte("gz-index")},
		"sw.js":                     {Data: []byte("const BUILD_ID='a';")},
		"manifest.webmanifest":      {Data: []byte(`{"name":"Panmail"}`)},
		"assets/index-abc123.js":    {Data: []byte("console.log(1)")},
		"assets/index-abc123.js.br": {Data: []byte("br-js")},
		"favicon.svg":               {Data: []byte("<svg/>")},
	}
}

func serve(t *testing.T, h http.Handler, method, target string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func setupDone(context.Context) (bool, error) { return true, nil }

func TestHashedAssetsAreImmutable(t *testing.T) {
	h := New(testFS(), Options{Immutable: true, IsSetup: setupDone})
	rec := serve(t, h, http.MethodGet, "/assets/index-abc123.js", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != cacheImmutable {
		t.Errorf("Cache-Control = %q, want %q", got, cacheImmutable)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if rec.Body.String() != "console.log(1)" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestShellFilesRevalidate(t *testing.T) {
	h := New(testFS(), Options{Immutable: true, IsSetup: setupDone})
	for _, p := range []string{"/", "/sw.js", "/manifest.webmanifest", "/favicon.svg", "/logs"} {
		rec := serve(t, h, http.MethodGet, p, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", p, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != cacheRevalidate {
			t.Errorf("%s: Cache-Control = %q, want %q", p, got, cacheRevalidate)
		}
		if rec.Header().Get("ETag") == "" {
			t.Errorf("%s: no ETag", p)
		}
	}
	rec := serve(t, h, http.MethodGet, "/manifest.webmanifest", nil)
	if got := rec.Header().Get("Content-Type"); got != "application/manifest+json" {
		t.Errorf("manifest Content-Type = %q", got)
	}
}

func TestMissingAssetIs404NotIndex(t *testing.T) {
	h := New(testFS(), Options{Immutable: true, IsSetup: setupDone})
	for _, p := range []string{"/assets/index-old999.js", "/assets/gone.css", "/missing.png"} {
		rec := serve(t, h, http.MethodGet, p, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", p, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct == "text/html; charset=utf-8" {
			t.Errorf("%s: served as HTML", p)
		}
	}
}

func TestClientRoutesFallBackToIndex(t *testing.T) {
	h := New(testFS(), Options{Immutable: true, IsSetup: setupDone})
	for _, p := range []string{"/logs", "/templates/123/edit", "/settings"} {
		rec := serve(t, h, http.MethodGet, p, nil)
		if rec.Code != http.StatusOK || rec.Body.String() != "<!doctype html><title>Panmail</title>" {
			t.Errorf("%s: status %d body %q", p, rec.Code, rec.Body.String())
		}
	}
}

func TestPrecompressedVariants(t *testing.T) {
	h := New(testFS(), Options{Immutable: true, IsSetup: setupDone})

	cases := []struct {
		accept, encoding, body string
	}{
		{"gzip, deflate, br", "br", "br-index"},
		{"gzip", "gzip", "gz-index"},
		{"br;q=0, gzip", "gzip", "gz-index"},
		{"", "", "<!doctype html><title>Panmail</title>"},
		{"identity", "", "<!doctype html><title>Panmail</title>"},
	}
	for _, c := range cases {
		rec := serve(t, h, http.MethodGet, "/", map[string]string{"Accept-Encoding": c.accept})
		if got := rec.Header().Get("Content-Encoding"); got != c.encoding {
			t.Errorf("accept %q: Content-Encoding = %q, want %q", c.accept, got, c.encoding)
		}
		if rec.Body.String() != c.body {
			t.Errorf("accept %q: body = %q", c.accept, rec.Body.String())
		}
		if rec.Header().Get("Vary") != "Accept-Encoding" {
			t.Errorf("accept %q: missing Vary", c.accept)
		}
	}
}

func TestConditionalRequest(t *testing.T) {
	h := New(testFS(), Options{Immutable: true, IsSetup: setupDone})
	first := serve(t, h, http.MethodGet, "/sw.js", nil)
	tag := first.Header().Get("ETag")

	again := serve(t, h, http.MethodGet, "/sw.js", map[string]string{"If-None-Match": tag})
	if again.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", again.Code)
	}
	if again.Body.Len() != 0 {
		t.Errorf("304 carried a body")
	}

	// The Brotli and identity representations must not share a tag.
	br := serve(t, h, http.MethodGet, "/", map[string]string{"Accept-Encoding": "br"})
	plain := serve(t, h, http.MethodGet, "/", nil)
	if br.Header().Get("ETag") == plain.Header().Get("ETag") {
		t.Errorf("br and identity share ETag %s", br.Header().Get("ETag"))
	}
}

func TestSetupRedirectsOnlyTouchTheirPaths(t *testing.T) {
	calls := 0
	notSetup := func(context.Context) (bool, error) { calls++; return false, nil }
	h := New(testFS(), Options{Immutable: true, IsSetup: notSetup})

	rec := serve(t, h, http.MethodGet, "/", nil)
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/setup" {
		t.Fatalf("/: status %d location %q", rec.Code, rec.Header().Get("Location"))
	}

	calls = 0
	serve(t, h, http.MethodGet, "/assets/index-abc123.js", nil)
	serve(t, h, http.MethodGet, "/sw.js", nil)
	if calls != 0 {
		t.Errorf("setup status read %d times for static files", calls)
	}

	done := New(testFS(), Options{Immutable: true, IsSetup: setupDone})
	rec = serve(t, done, http.MethodGet, "/setup", nil)
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/" {
		t.Fatalf("/setup: status %d location %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSetupErrorStillServesConsole(t *testing.T) {
	failing := func(context.Context) (bool, error) { return false, errors.New("db down") }
	h := New(testFS(), Options{Immutable: true, IsSetup: failing})
	if rec := serve(t, h, http.MethodGet, "/", nil); rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestHeadAndMethods(t *testing.T) {
	h := New(testFS(), Options{Immutable: true})
	head := serve(t, h, http.MethodHead, "/sw.js", nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Errorf("HEAD: status %d, body %d bytes, length %q", head.Code, head.Body.Len(), head.Header().Get("Content-Length"))
	}
	if rec := serve(t, h, http.MethodPost, "/", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status %d", rec.Code)
	}
}

func TestDiskModeSeesRebuilds(t *testing.T) {
	fsys := testFS()
	h := New(fsys, Options{Immutable: false})
	serve(t, h, http.MethodGet, "/sw.js", nil)
	fsys["sw.js"] = &fstest.MapFile{Data: []byte("const BUILD_ID='b';")}
	if rec := serve(t, h, http.MethodGet, "/sw.js", nil); rec.Body.String() != "const BUILD_ID='b';" {
		t.Errorf("served stale sw.js: %q", rec.Body.String())
	}
}

func TestPathTraversal(t *testing.T) {
	h := New(testFS(), Options{Immutable: true})
	rec := serve(t, h, http.MethodGet, "/../../etc/passwd", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "<!doctype html><title>Panmail</title>" {
		t.Errorf("traversal: status %d body %q", rec.Code, rec.Body.String())
	}
}
