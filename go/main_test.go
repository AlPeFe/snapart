package main

import (
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestURLKeyParityWithPython(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://example.com/", "example-com"},
		{"https://example.com/article", "example-com-article"},
		{"https://example.com/guia/intro?lang=es#top", "example-com-guia-intro"},
		{"https://example.com:8443/a/b", "example-com-a-b"},
		{"example.com/artículo/ñandú", "example-com-articulo-nandu"},
		{"https://example.com/hola%20mundo", "example-com-hola-20mundo"},
		{
			"https://docs.example.com/very/long/path/segment/that/exceeds/ninety/characters/in/total/length/for/testing",
			"docs-example-com-very-long-path-segment-that-exceeds-ninety-characters-in-total-length-for",
		},
	}
	for _, tc := range cases {
		got := urlKey(tc.in)
		if got != tc.want {
			t.Errorf("urlKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func makeTestSnap(t *testing.T, dir string, files map[string]string, entry string) string {
	t.Helper()
	snapPath := filepath.Join(dir, "test.snap")
	f, err := os.Create(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	var mFiles []File
	var total int64
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		mFiles = append(mFiles, File{Path: name, Bytes: int64(len(body)), SHA256: strings.Repeat("a", 64)})
		total += int64(len(body))
	}
	m := Manifest{
		Schema:     "snapart/1",
		ID:         strings.Repeat("b", 64),
		IDAlgo:     "content-v1",
		Kind:       "site",
		URL:        "https://example.com/guia/intro",
		Entry:      entry,
		Created:    "2026-01-01T00:00:00+00:00",
		Files:      mFiles,
		FilesCount: len(mFiles),
		TotalBytes: total,
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	mw, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return snapPath
}

func TestGuessMemberAndHandler(t *testing.T) {
	dir := t.TempDir()
	snapPath := makeTestSnap(t, dir, map[string]string{
		"index.html":     "<h1>Inicio</h1>",
		"about.html":     "<p>Acerca</p>",
		"sub/index.html": "<p>Sub</p>",
	}, "index.html")

	a, err := openArtifact(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Reader.Close()

	h := handler(a)

	check := func(method, target string, wantCode int, wantBody string) {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != wantCode {
			t.Fatalf("%s %s: code = %d, want %d", method, target, rec.Code, wantCode)
		}
		if wantBody != "" && !strings.Contains(rec.Body.String(), wantBody) {
			t.Fatalf("%s %s: body %q missing %q", method, target, rec.Body.String(), wantBody)
		}
		if method == http.MethodHead && rec.Body.Len() != 0 {
			t.Fatalf("HEAD %s returned non-empty body (%d bytes)", target, rec.Body.Len())
		}
	}

	check(http.MethodGet, "/", http.StatusOK, "Inicio")
	check(http.MethodGet, "/sub", http.StatusOK, "Sub")
	check(http.MethodGet, "/about", http.StatusOK, "Acerca")
	check(http.MethodGet, "/about.png", http.StatusNotFound, "404")
	check(http.MethodGet, "/__snapart", http.StatusOK, "snapart/1")
	check(http.MethodGet, "/__snapart/manifest.json", http.StatusOK, "snapart/1")
	check(http.MethodHead, "/__snapart/manifest.json", http.StatusOK, "")
	check(http.MethodHead, "/about", http.StatusOK, "")
}

func TestRawGzipETagAndServeMode(t *testing.T) {
	dir := t.TempDir()
	bigHTML := "<!doctype html><h1>" + strings.Repeat("hola snapart ", 80) + "</h1>"
	snapPath := makeTestSnap(t, dir, map[string]string{
		"index.html": bigHTML,
	}, "index.html")

	a, err := openArtifact(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Reader.Close()
	a.Manifest.URL = "https://example.com/?x=<script>alert(1)</script>"

	h := handler(a, serverOpts{ServeMode: true, Quiet: true})

	// 1) Accept-Encoding: gzip -> Content-Encoding: gzip y descomprime byte-a-byte al HTML original
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", rec.Header().Get("Content-Encoding"))
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("missing ETag header")
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("invalid gzip stream: %v", err)
	}
	gotBytes, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("gzip read failed: %v", err)
	}
	gr.Close()
	if string(gotBytes) != bigHTML {
		t.Fatalf("decompressed mismatch: len %d != %d", len(gotBytes), len(bigHTML))
	}

	// 2) If-None-Match con el ETag -> 304 Not Modified sin cuerpo y con Vary: Accept-Encoding
	req304 := httptest.NewRequest(http.MethodGet, "/", nil)
	req304.Header.Set("Accept-Encoding", "gzip")
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("304 check: code = %d, want 304", rec304.Code)
	}
	if rec304.Body.Len() != 0 {
		t.Fatalf("304 returned %d bytes", rec304.Body.Len())
	}
	if !strings.Contains(rec304.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("304 missing Vary: Accept-Encoding")
	}

	// 2b) Accept-Encoding: gzip;q=0.0 -> NO sirve gzip y devuelve ETag distinto al de gzip
	reqNoGz := httptest.NewRequest(http.MethodGet, "/", nil)
	reqNoGz.Header.Set("Accept-Encoding", "gzip;q=0.0")
	recNoGz := httptest.NewRecorder()
	h.ServeHTTP(recNoGz, reqNoGz)
	if recNoGz.Code != http.StatusOK {
		t.Fatalf("q=0.0 code = %d, want 200", recNoGz.Code)
	}
	if recNoGz.Header().Get("Content-Encoding") != "" {
		t.Fatalf("q=0.0 unexpectedly returned Content-Encoding=%q", recNoGz.Header().Get("Content-Encoding"))
	}
	if recNoGz.Header().Get("ETag") == etag {
		t.Fatalf("plain and gzip responses must not share identical strong ETag %q", etag)
	}

	// 2c) POST -> 405 Method Not Allowed
	reqPost := httptest.NewRequest(http.MethodPost, "/", nil)
	recPost := httptest.NewRecorder()
	h.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST code = %d, want 405", recPost.Code)
	}

	// 3) Modo serve 404 devuelve listado HTML con XSS escapado
	req404 := httptest.NewRequest(http.MethodGet, "/no-existe", nil)
	rec404 := httptest.NewRecorder()
	h.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("404 code = %d", rec404.Code)
	}
	if !strings.Contains(rec404.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("404 Content-Type = %q, want text/html", rec404.Header().Get("Content-Type"))
	}
	body404 := rec404.Body.String()
	if strings.Contains(body404, "<script>alert(1)</script>") || !strings.Contains(body404, "&lt;script&gt;") {
		t.Fatalf("404 HTML not escaped properly: %s", body404)
	}
}

func TestResolveByURLWithPath(t *testing.T) {
	store := t.TempDir()
	t.Setenv("SNAPSTORE", store)

	id := strings.Repeat("c", 64)
	objDir := filepath.Join(store, "objects", id[:2])
	if err := os.MkdirAll(objDir, 0o755); err != nil {
		t.Fatal(err)
	}
	snapPath := filepath.Join(objDir, id+".snap")
	if err := os.WriteFile(snapPath, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	refDir := filepath.Join(store, "refs", "example-com-guia-intro")
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "latest.id"), []byte(id+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := resolve("https://example.com/guia/intro")
	if err != nil {
		t.Fatalf("resolve by URL failed: %v", err)
	}
	if got != snapPath {
		t.Fatalf("resolve = %q, want %q", got, snapPath)
	}
}

func TestCatalogHandler(t *testing.T) {
	store := t.TempDir()
	id := strings.Repeat("d", 64)
	objDir := filepath.Join(store, "objects", id[:2])
	if err := os.MkdirAll(objDir, 0o755); err != nil {
		t.Fatal(err)
	}
	snapTmp := makeTestSnap(t, t.TempDir(), map[string]string{
		"index.html": "<h1>Catalogo Go</h1>",
		"cover.png":  strings.Repeat("x", 5000),
	}, "index.html")
	rawSnap, err := os.ReadFile(snapTmp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(objDir, id+".snap"), rawSnap, 0o644); err != nil {
		t.Fatal(err)
	}

	pool := newArtifactPool(store)
	defer pool.closeAll()
	h := catalogHandler(pool, true)

	// 1) UI HTML embebida + cabeceras de seguridad
	recUI := httptest.NewRecorder()
	h.ServeHTTP(recUI, httptest.NewRequest(http.MethodGet, "/", nil))
	if recUI.Code != http.StatusOK || !strings.Contains(recUI.Body.String(), "catalog-table") {
		t.Fatalf("catalog UI failed: code=%d", recUI.Code)
	}
	if recUI.Header().Get("X-Content-Type-Options") != "nosniff" || recUI.Header().Get("Referrer-Policy") != "no-referrer" || recUI.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(recUI.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("catalog UI missing security headers: %+v", recUI.Header())
	}

	// 2) JSON catálogo
	recJSON := httptest.NewRecorder()
	h.ServeHTTP(recJSON, httptest.NewRequest(http.MethodGet, "/__snapart/catalog.json", nil))
	if recJSON.Code != http.StatusOK {
		t.Fatalf("catalog.json code=%d", recJSON.Code)
	}
	var payload catalogPayload
	if err := json.Unmarshal(recJSON.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Count != 1 || payload.Artifacts[0].ID == "" {
		t.Fatalf("unexpected catalog payload: %+v", payload)
	}

	// 3) Servir miembro dentro de /a/<id>/
	recArt := httptest.NewRecorder()
	h.ServeHTTP(recArt, httptest.NewRequest(http.MethodGet, "/a/"+id+"/", nil))
	if recArt.Code != http.StatusOK || !strings.Contains(recArt.Body.String(), "Catalogo Go") {
		t.Fatalf("/a/<id>/ failed: code=%d body=%q", recArt.Code, recArt.Body.String())
	}

	// 4) /download con extensión en mayúsculas y 404 en /a/<inexistente>
	recDL := httptest.NewRecorder()
	h.ServeHTTP(recDL, httptest.NewRequest(http.MethodGet, "/download/"+strings.ToUpper(id)+".SNAP", nil))
	if recDL.Code != http.StatusOK {
		t.Fatalf("/download uppercase failed: code=%d", recDL.Code)
	}
	rec404 := httptest.NewRecorder()
	h.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/a/deadbeef", nil))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("/a/deadbeef code=%d, want 404", rec404.Code)
	}

	// 5) Fuentes autoalojadas embebidas en /__snapart/fonts/ y bloqueo de traversal
	recFont := httptest.NewRecorder()
	h.ServeHTTP(recFont, httptest.NewRequest(http.MethodGet, "/__snapart/fonts/ark-pixel-12px-latin.woff2", nil))
	if recFont.Code != http.StatusOK || recFont.Header().Get("Content-Type") != "font/woff2" || !strings.HasPrefix(recFont.Body.String(), "wOF2") {
		t.Fatalf("font serve failed: code=%d ct=%q", recFont.Code, recFont.Header().Get("Content-Type"))
	}
	for _, bad := range []string{"/__snapart/fonts/inexistente.woff2", "/__snapart/fonts/sub/a.woff2", "/__snapart/fonts/main.go"} {
		recBad := httptest.NewRecorder()
		h.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, bad, nil))
		if recBad.Code != http.StatusNotFound {
			t.Fatalf("%s code=%d, want 404", bad, recBad.Code)
		}
	}
}

func TestReorderArgs(t *testing.T) {
	got := reorderArgs([]string{"2f9879", "--port", "9000", "--open"})
	want := []string{"--port", "9000", "--open", "2f9879"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("reorderArgs = %v, want %v", got, want)
	}
}
