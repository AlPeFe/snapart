// snapview — visor y servidor HTTP estático en Go para artefactos .snap de snapart.
//
// Mismo formato y misma semántica de rutas que el CLI en Python, en un binario
// estático sin dependencias externas: arranque en ~5 ms, ~10 MB de RSS, HTTP/1.1
// keep-alive, ETag/304 y servido gzip sin descomprimir el Deflate del ZIP.
//
//	snapview <id|prefijo|fichero.snap|url> [--port 0] [--bind 127.0.0.1] [--serve] [--open] [--quiet]
package main

import (
	"archive/zip"
	"context"
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed catalog.html
var catalogHTML []byte

//go:embed fonts/*.woff2
var fontsFS embed.FS

const (
	version          = "1.0.0"
	maxManifestBytes = 32 << 20 // 32 MiB límite de seguridad contra ZIP bombs en manifest.json
	catalogCSP       = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'"
)

// ---------------------------------------------------------------- modelo

type File struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Schema     string   `json:"schema"`
	ID         string   `json:"id"`
	IDAlgo     string   `json:"id_algo"`
	Kind       string   `json:"kind"`
	URL        string   `json:"url"`
	Label      string   `json:"label"`
	Entry      string   `json:"entry"`
	Created    string   `json:"created"`
	Files      []File   `json:"files"`
	FilesCount int      `json:"files_count"`
	TotalBytes int64    `json:"total_bytes"`
	Tags       []string `json:"tags"`
	Source     struct {
		Depth int `json:"depth"`
	} `json:"source"`
}

type Artifact struct {
	Path     string
	Manifest Manifest
	Reader   *zip.ReadCloser
	Index    map[string]*zip.File
	Hashes   map[string]string // path -> sha256 para ETag
	Raw      []byte            // manifest.json tal cual
}

func openArtifact(p string) (*Artifact, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, err
	}
	a := &Artifact{
		Path:   p,
		Reader: zr,
		Index:  make(map[string]*zip.File, len(zr.File)),
	}
	for _, f := range zr.File {
		a.Index[f.Name] = f
	}
	mf, ok := a.Index["manifest.json"]
	if !ok {
		zr.Close()
		return nil, errors.New("el artefacto no tiene manifest.json")
	}
	rc, err := mf.Open()
	if err != nil {
		zr.Close()
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	if err != nil {
		zr.Close()
		return nil, err
	}
	if len(raw) > maxManifestBytes {
		zr.Close()
		return nil, errors.New("manifest.json excede el tamaño máximo permitido")
	}
	a.Raw = raw
	if err := json.Unmarshal(raw, &a.Manifest); err != nil {
		zr.Close()
		return nil, fmt.Errorf("manifest inválido: %w", err)
	}
	a.Hashes = make(map[string]string, len(a.Manifest.Files))
	for _, f := range a.Manifest.Files {
		if f.SHA256 != "" {
			a.Hashes[f.Path] = f.SHA256
		}
	}
	return a, nil
}

// ---------------------------------------------------------------- store

func expandUser(v string) string {
	if v == "~" || strings.HasPrefix(v, "~/") || strings.HasPrefix(v, "~\\") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if v == "~" {
				return home
			}
			return filepath.Join(home, v[2:])
		}
	}
	return v
}

func configPath() string {
	if v := os.Getenv("SNAPART_CONFIG"); v != "" {
		return expandUser(v)
	}
	if runtime.GOOS == "windows" {
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			return filepath.Join(v, "snapart", "config.json")
		}
	}
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, "Library", "Application Support", "snapart", "config.json")
	}
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return filepath.Join(v, "snapart", "config.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "snapart", "config.json")
}

// configStore respeta el mismo config.json que el CLI en Python.
func configStore() string {
	data, err := os.ReadFile(configPath())
	if err != nil {
		return ""
	}
	var cfg struct {
		Store string `json:"store"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return ""
	}
	return cfg.Store
}

func storeDir() string {
	if v := os.Getenv("SNAPSTORE"); v != "" {
		return expandUser(v)
	}
	if v := configStore(); v != "" {
		return expandUser(v)
	}
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return filepath.Join(v, "snapart", "store")
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			return filepath.Join(v, "snapart", "store")
		}
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "snapart", "store")
	}
	return filepath.Join(home, ".local", "share", "snapart", "store")
}

// foldASCII aproxima NFKD + encode("ascii", "ignore") de Python para diacríticos latinos.
func foldASCII(r rune) (rune, bool) {
	if r < 128 {
		return r, true
	}
	switch r {
	case 'á', 'à', 'â', 'ä', 'ã', 'å', 'Á', 'À', 'Â', 'Ä', 'Ã', 'Å':
		return 'a', true
	case 'é', 'è', 'ê', 'ë', 'É', 'È', 'Ê', 'Ë':
		return 'e', true
	case 'í', 'ì', 'î', 'ï', 'Í', 'Ì', 'Î', 'Ï':
		return 'i', true
	case 'ó', 'ò', 'ô', 'ö', 'õ', 'Ó', 'Ò', 'Ô', 'Ö', 'Õ':
		return 'o', true
	case 'ú', 'ù', 'û', 'ü', 'Ú', 'Ù', 'Û', 'Ü':
		return 'u', true
	case 'ñ', 'Ñ':
		return 'n', true
	case 'ç', 'Ç':
		return 'c', true
	case 'ý', 'ÿ', 'Ý', 'Ÿ':
		return 'y', true
	default:
		return 0, false
	}
}

func slug(s string, maxLen int) string {
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		a, ok := foldASCII(r)
		if !ok {
			continue
		}
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if (a >= 'a' && a <= 'z') || (a >= '0' && a <= '9') {
			b.WriteRune(a)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > maxLen {
		out = strings.TrimRight(out[:maxLen], "-")
	}
	if out == "" {
		return "snap"
	}
	return out
}

func urlKey(raw string) string {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	host := "desconocido"
	if err == nil {
		if h := strings.ToLower(parsed.Hostname()); h != "" {
			host = h
		}
	}
	// Ruta cruda antes de ?/# para coincidir con urlparse(url).path de Python sin re-escapar Unicode.
	var urlPath string
	if idx := strings.Index(raw, "://"); idx >= 0 {
		rest := raw[idx+3:]
		if q := strings.IndexAny(rest, "?#"); q >= 0 {
			rest = rest[:q]
		}
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			urlPath = rest[slash:]
		}
	}
	parts := []string{slug(host, 60)}
	for _, seg := range strings.Split(urlPath, "/") {
		if seg != "" {
			parts = append(parts, slug(seg, 60))
		}
	}
	key := strings.Join(parts, "-")
	if len(key) > 90 {
		key = key[:90]
	}
	if key == "" {
		return slug(host, 60)
	}
	return key
}

// resolve acepta un .snap, un id/prefijo o una URL (vía refs/<slug>/latest.id).
func resolve(ref string) (string, error) {
	cand := expandUser(strings.TrimSpace(ref))
	if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
		return cand, nil
	}
	store := storeDir()

	if strings.Contains(cand, "://") || (strings.Contains(cand, ".") && !isHex(cand)) {
		latest := filepath.Join(store, "refs", urlKey(cand), "latest.id")
		if data, err := os.ReadFile(latest); err == nil {
			return resolve(strings.TrimSpace(string(data)))
		}
	}

	clean := strings.ToLower(cand)
	clean = strings.NewReplacer("-", "", "_", "").Replace(clean)
	if len(clean) < 4 || !isHex(clean) {
		return "", fmt.Errorf("no encuentro el artefacto %q", ref)
	}
	matches, _ := filepath.Glob(filepath.Join(store, "objects", "*", "*.snap"))
	var hits []string
	for _, m := range matches {
		name := strings.TrimSuffix(filepath.Base(m), ".snap")
		if strings.HasPrefix(name, clean) {
			hits = append(hits, m)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("ningún artefacto empieza por %q en %s", clean, store)
	default:
		sort.Strings(hits)
		return "", fmt.Errorf("id ambiguo (%d coincidencias), usa más caracteres", len(hits))
	}
}

func isHex(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return s != ""
}

// ---------------------------------------------------------------- rutas

// guessMember: exacto, +/index.html, +.html, y sólo la raíz cae a la entry.
func guessMember(a *Artifact, rel string) string {
	if rel == "" {
		if a.Manifest.Entry != "" {
			if _, ok := a.Index[a.Manifest.Entry]; ok {
				return a.Manifest.Entry
			}
		}
		if _, ok := a.Index["index.html"]; ok {
			return "index.html"
		}
		return ""
	}
	if _, ok := a.Index[rel]; ok {
		return rel
	}
	if _, ok := a.Index[rel+"/index.html"]; ok {
		return rel + "/index.html"
	}
	if !strings.Contains(path.Base(rel), ".") {
		if _, ok := a.Index[rel+".html"]; ok {
			return rel + ".html"
		}
	}
	return ""
}

func contentType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".txt":
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

func human(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v := float64(n)
	for _, u := range units {
		if v < 1024 || u == "TB" {
			if u == "B" {
				return fmt.Sprintf("%.0f %s", v, u)
			}
			return fmt.Sprintf("%.1f %s", v, u)
		}
		v /= 1024
	}
	return fmt.Sprintf("%.1f TB", v)
}

func acceptsGzip(r *http.Request) bool {
	ae := strings.ToLower(r.Header.Get("Accept-Encoding"))
	for _, part := range strings.Split(ae, ",") {
		fields := strings.Split(part, ";")
		coding := strings.TrimSpace(fields[0])
		if coding != "gzip" {
			continue
		}
		q := 1.0
		for _, param := range fields[1:] {
			kv := strings.SplitN(param, "=", 2)
			if len(kv) == 2 && strings.TrimSpace(kv[0]) == "q" {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64); err == nil {
					q = parsed
				}
			}
		}
		return q > 0
	}
	return false
}

func canServeRawGzip(f *zip.File) bool {
	// Envolver el Deflate crudo del ZIP en cabecera+tráiler gzip (18 B) evita descomprimir
	// en CPU, siempre que el resultado sea estrictamente menor que el fichero sin comprimir.
	return f.Method == zip.Deflate &&
		f.UncompressedSize64 > 256 &&
		f.UncompressedSize64 < (1<<32) &&
		f.CompressedSize64+18 < f.UncompressedSize64
}

var gzipHeader = [10]byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff}

func writeRawGzipBody(w io.Writer, raw io.Reader, f *zip.File) error {
	if _, err := w.Write(gzipHeader[:]); err != nil {
		return err
	}
	if _, err := io.Copy(w, raw); err != nil {
		return err
	}
	var trailer [8]byte
	binary.LittleEndian.PutUint32(trailer[0:4], f.CRC32)
	binary.LittleEndian.PutUint32(trailer[4:8], uint32(f.UncompressedSize64))
	_, err := w.Write(trailer[:])
	return err
}

func etagMatches(headerVal, etag string) bool {
	if headerVal == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(headerVal, ",") {
		p := strings.TrimSpace(part)
		if p == "*" || p == etag || strings.TrimPrefix(p, "W/") == etag {
			return true
		}
	}
	return false
}

func escapeURLPath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func renderIndexHTML(a *Artifact) string {
	m := a.Manifest
	files := make([]File, len(m.Files))
	copy(files, m.Files)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if len(files) > 4000 {
		files = files[:4000]
	}
	var rows strings.Builder
	for _, f := range files {
		fmt.Fprintf(&rows, "<li><a href=\"/%s\">%s</a> <span>%s</span></li>\n",
			escapeURLPath(f.Path), html.EscapeString(f.Path), human(f.Bytes))
	}
	urlTxt := m.URL
	if urlTxt == "" {
		urlTxt = "local"
	}
	short16 := m.ID
	if len(short16) > 16 {
		short16 = short16[:16]
	}
	return fmt.Sprintf(`<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1"><title>snapart %s</title>
<style>:root{--bg:#d9dad3;--surface:#f4f4ef;--key-shadow:#b5b7ae;--ink:#1e1f1c;--ink-soft:#43453f;--muted:#676962;--accent:#2b7de9;--rule:rgba(28,29,26,.15)}
@media(prefers-color-scheme:dark){:root{--bg:#161715;--surface:#20221e;--key-shadow:#0a0b09;--ink:#e8e9e3;--ink-soft:#b6b8b0;--muted:#82857c;--accent:#5aa2ff;--rule:rgba(235,236,230,.12)}}
body{background:var(--bg);color:var(--ink);font:13.5px/1.5 "OpenMono",ui-monospace,SFMono-Regular,Menlo,monospace;font-variant-ligatures:none;margin:0;padding:24px 28px}
a{color:var(--ink);text-decoration:underline;text-decoration-color:var(--rule);text-underline-offset:3px}a:hover{color:var(--accent);text-decoration-color:var(--accent)}
h1{font-size:18px;margin:0 0 6px}code{color:var(--ink-soft);font-variant-ligatures:normal}
.meta{color:var(--muted);margin-bottom:16px;font-size:12px}
ul{margin:0;padding:12px 16px;background:var(--surface);border:1px solid var(--rule);border-bottom:3px solid var(--key-shadow);border-radius:9px}
li{margin:3px 0;list-style:none}li span{color:var(--muted);font-size:12px;margin-left:8px}</style>
<h1>%s</h1>
<div class="meta">%s · %d ficheros · %s · %s · id <code>%s</code></div>
<ul>%s</ul>`,
		html.EscapeString(short(m.ID)),
		html.EscapeString(urlTxt),
		html.EscapeString(m.Kind),
		m.FilesCount,
		human(m.TotalBytes),
		html.EscapeString(m.Created),
		html.EscapeString(short16),
		rows.String(),
	)
}

// ---------------------------------------------------------------- servidor

type serverOpts struct {
	ServeMode bool // listado HTML 404 + log de peticiones + cache más larga
	Quiet     bool
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func serveArtifactPath(w http.ResponseWriter, r *http.Request, a *Artifact, rel string, opt serverOpts) {
	cacheControl := "public, max-age=600"
	if opt.ServeMode {
		cacheControl = "public, max-age=3600"
	}
	rel = strings.Trim(rel, "/")
	w.Header().Set("Server", "snapview/"+version)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if rel == "__snapart" || rel == "__snapart/manifest.json" || rel == "manifest.json" {
		if a.Manifest.ID != "" {
			etag := `"` + a.Manifest.ID + `"`
			w.Header().Set("ETag", etag)
			if etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Length", fmt.Sprint(len(a.Raw)))
		if r.Method != http.MethodHead {
			w.Write(a.Raw)
		}
		return
	}

	name := guessMember(a, rel)
	if name == "" {
		code := http.StatusNotFound
		if opt.ServeMode && rel == "" {
			code = http.StatusOK
		}
		if opt.ServeMode {
			body := renderIndexHTML(a)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.WriteHeader(code)
			if r.Method != http.MethodHead {
				io.WriteString(w, body)
			}
			return
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "404 · no está en el artefacto: /%s\n\n", rel)
		for _, f := range a.Manifest.Files {
			sb.WriteString(f.Path)
			sb.WriteByte('\n')
		}
		body := sb.String()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		if r.Method != http.MethodHead {
			io.WriteString(w, body)
		}
		return
	}

	f := a.Index[name]
	gzipEligible := canServeRawGzip(f)
	useGzip := gzipEligible && acceptsGzip(r)
	if gzipEligible {
		w.Header().Add("Vary", "Accept-Encoding")
	}

	if sha, ok := a.Hashes[name]; ok {
		etag := `"` + sha + `"`
		if useGzip {
			etag = `"` + sha + `-gzip"`
		}
		w.Header().Set("ETag", etag)
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.Header().Set("Cache-Control", cacheControl)
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	if useGzip {
		var raw io.Reader
		if r.Method != http.MethodHead {
			var err error
			raw, err = f.OpenRaw()
			if err != nil {
				http.Error(w, "no se pudo leer el miembro comprimido", http.StatusInternalServerError)
				return
			}
		}
		w.Header().Set("Content-Type", contentType(name))
		w.Header().Set("Cache-Control", cacheControl)
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", fmt.Sprint(f.CompressedSize64+18))
		if r.Method == http.MethodHead {
			return
		}
		if err := writeRawGzipBody(w, raw, f); err != nil {
			log.Printf("aviso: fallo sirviendo gzip %s: %v", name, err)
		}
		return
	}

	var rc io.ReadCloser
	if r.Method != http.MethodHead {
		var err error
		rc, err = f.Open()
		if err != nil {
			http.Error(w, "no se pudo descomprimir", http.StatusInternalServerError)
			return
		}
		defer rc.Close()
	}
	w.Header().Set("Content-Type", contentType(name))
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("Content-Length", fmt.Sprint(f.UncompressedSize64))
	if r.Method == http.MethodHead {
		return
	}
	n, _ := io.Copy(w, rc)
	if n != int64(f.UncompressedSize64) {
		log.Printf("aviso: %s servido incompleto (%d/%d)", name, n, f.UncompressedSize64)
	}
}

func handler(a *Artifact, opts ...serverOpts) http.Handler {
	var opt serverOpts
	if len(opts) > 0 {
		opt = opts[0]
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		serveArtifactPath(w, r, a, r.URL.Path, opt)
	})

	if opt.ServeMode && !opt.Quiet {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			mux.ServeHTTP(rec, r)
			log.Printf("%s %s %s %d", r.RemoteAddr, r.Method, r.URL.RequestURI(), rec.status)
		})
	}
	return mux
}

// ---------------------------------------------------------------- catálogo multi-artefacto

type catalogItem struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	URL         string   `json:"url"`
	Label       string   `json:"label"`
	Entry       string   `json:"entry"`
	Created     string   `json:"created"`
	FilesCount  int      `json:"files_count"`
	TotalBytes  int64    `json:"total_bytes"`
	PackedBytes int64    `json:"packed_bytes"`
	Tags        []string `json:"tags"`
	Depth       int      `json:"depth,omitempty"`
}

type catalogPayload struct {
	Schema           string        `json:"schema"`
	Store            string        `json:"store"`
	Engine           string        `json:"engine"`
	Count            int           `json:"count"`
	TotalPackedBytes int64         `json:"total_packed_bytes"`
	TotalRawBytes    int64         `json:"total_raw_bytes"`
	Artifacts        []catalogItem `json:"artifacts"`
}

type pooledArtifact struct {
	art     *Artifact
	refs    int
	evicted bool
}

type artifactPool struct {
	mu    sync.Mutex
	store string
	cache map[string]*pooledArtifact
}

func newArtifactPool(store string) *artifactPool {
	return &artifactPool{store: store, cache: make(map[string]*pooledArtifact)}
}

func (p *artifactPool) resolvePath(aid string) string {
	clean := strings.ToLower(strings.TrimSpace(aid))
	if len(clean) < 4 || len(clean) > 64 || !isHex(clean) {
		return ""
	}
	if len(clean) == 64 {
		cand := filepath.Join(p.store, "objects", clean[:2], clean+".snap")
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
			return cand
		}
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(p.store, "objects", "*", "*.snap"))
	var hits []string
	for _, m := range matches {
		name := strings.TrimSuffix(filepath.Base(m), ".snap")
		if strings.HasPrefix(name, clean) {
			hits = append(hits, m)
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	return ""
}

func (p *artifactPool) acquire(aid string) (*pooledArtifact, error) {
	snapPath := p.resolvePath(aid)
	if snapPath == "" {
		return nil, os.ErrNotExist
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry, ok := p.cache[snapPath]; ok {
		entry.refs++
		return entry, nil
	}
	a, err := openArtifact(snapPath)
	if err != nil {
		return nil, err
	}
	if len(p.cache) >= 24 {
		for k, old := range p.cache {
			old.evicted = true
			delete(p.cache, k)
			if old.refs == 0 {
				old.art.Reader.Close()
			}
			break
		}
	}
	entry := &pooledArtifact{art: a, refs: 1}
	p.cache[snapPath] = entry
	return entry, nil
}

func (p *artifactPool) release(entry *pooledArtifact) {
	if entry == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entry.refs--
	if entry.refs <= 0 && entry.evicted {
		entry.art.Reader.Close()
	}
}

func (p *artifactPool) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, entry := range p.cache {
		entry.evicted = true
		delete(p.cache, k)
		if entry.refs == 0 {
			entry.art.Reader.Close()
		}
	}
}

func readManifestOnly(snapPath string) (Manifest, error) {
	a, err := openArtifact(snapPath)
	if err != nil {
		return Manifest{}, err
	}
	m := a.Manifest
	a.Reader.Close()
	return m, nil
}

func (p *artifactPool) buildCatalog() catalogPayload {
	matches, _ := filepath.Glob(filepath.Join(p.store, "objects", "*", "*.snap"))
	items := make([]catalogItem, 0, len(matches))
	var totalPacked, totalRaw int64
	for _, mpath := range matches {
		fi, err := os.Stat(mpath)
		if err != nil || fi.IsDir() {
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(mpath), ".snap")
		var m Manifest
		p.mu.Lock()
		cached, ok := p.cache[mpath]
		if ok {
			m = cached.art.Manifest
		}
		p.mu.Unlock()
		if !ok {
			var err error
			m, err = readManifestOnly(mpath)
			if err != nil {
				continue
			}
		}
		id := m.ID
		if id == "" {
			id = stem
		}
		packed := fi.Size()
		totalPacked += packed
		totalRaw += m.TotalBytes
		tags := m.Tags
		if tags == nil {
			tags = []string{}
		}
		items = append(items, catalogItem{
			ID:          id,
			Kind:        m.Kind,
			URL:         m.URL,
			Label:       m.Label,
			Entry:       m.Entry,
			Created:     m.Created,
			FilesCount:  m.FilesCount,
			TotalBytes:  m.TotalBytes,
			PackedBytes: packed,
			Tags:        tags,
			Depth:       m.Source.Depth,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Created > items[j].Created })
	return catalogPayload{
		Schema:           "snapart/1",
		Store:            p.store,
		Engine:           "go",
		Count:            len(items),
		TotalPackedBytes: totalPacked,
		TotalRawBytes:    totalRaw,
		Artifacts:        items,
	}
}

func catalogHandler(pool *artifactPool, quiet bool) http.Handler {
	opt := serverOpts{ServeMode: true, Quiet: quiet}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		p := r.URL.Path
		if p == "" || p == "/" || p == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Length", fmt.Sprint(len(catalogHTML)))
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Security-Policy", catalogCSP)
			w.Header().Set("X-Frame-Options", "DENY")
			if r.Method != http.MethodHead {
				w.Write(catalogHTML)
			}
			return
		}
		if p == "/__snapart/catalog.json" || p == "/__snapart" {
			raw, err := json.MarshalIndent(pool.buildCatalog(), "", " ")
			if err != nil {
				http.Error(w, "error generando catálogo", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Length", fmt.Sprint(len(raw)))
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != http.MethodHead {
				w.Write(raw)
			}
			return
		}
		if strings.HasPrefix(p, "/__snapart/fonts/") {
			name := strings.TrimPrefix(p, "/__snapart/fonts/")
			if name == "" || strings.ContainsAny(name, `/\`) || !strings.HasSuffix(name, ".woff2") {
				http.NotFound(w, r)
				return
			}
			data, err := fontsFS.ReadFile("fonts/" + name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "font/woff2")
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			if r.Method != http.MethodHead {
				w.Write(data)
			}
			return
		}
		if strings.HasPrefix(p, "/download/") && strings.HasSuffix(strings.ToLower(p), ".snap") {
			aid := p[len("/download/") : len(p)-len(".snap")]
			snapPath := pool.resolvePath(aid)
			if snapPath == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(snapPath)))
			http.ServeFile(w, r, snapPath)
			return
		}
		if strings.HasPrefix(p, "/a/") {
			rest := strings.TrimPrefix(p, "/a/")
			slash := strings.IndexByte(rest, '/')
			if slash < 0 {
				if pool.resolvePath(rest) == "" {
					http.NotFound(w, r)
					return
				}
				http.Redirect(w, r, "/a/"+rest+"/", http.StatusFound)
				return
			}
			aid := rest[:slash]
			sub := rest[slash+1:]
			entry, err := pool.acquire(aid)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			defer pool.release(entry)
			serveArtifactPath(w, r, entry.art, sub, opt)
			return
		}
		// Fallback por Referer para enlaces raíz absolutos desde /a/<id>/...
		if ref := r.Header.Get("Referer"); ref != "" {
			if u, err := url.Parse(ref); err == nil && strings.HasPrefix(u.Path, "/a/") {
				rest := strings.TrimPrefix(u.Path, "/a/")
				if slash := strings.IndexByte(rest, '/'); slash > 0 {
					aid := rest[:slash]
					if entry, err := pool.acquire(aid); err == nil {
						defer pool.release(entry)
						serveArtifactPath(w, r, entry.art, strings.TrimPrefix(p, "/"), opt)
						return
					}
				}
			}
		}
		http.NotFound(w, r)
	})
	if !quiet {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			mux.ServeHTTP(rec, r)
			log.Printf("%s %s %s %d", r.RemoteAddr, r.Method, r.URL.RequestURI(), rec.status)
		})
	}
	return mux
}

func openBrowser(u string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("no pude abrir el navegador: %v", err)
	}
}

func main() {
	var (
		port        = flag.Int("port", 0, "puerto (0 = uno libre)")
		bind        = flag.String("bind", "127.0.0.1", "interfaz")
		serveMode   = flag.Bool("serve", false, "modo servidor completo (listado HTML 404 y log)")
		catalogMode = flag.Bool("catalog", false, "catálogo HTTP multi-artefacto del store")
		open        = flag.Bool("open", false, "abrir el navegador al arrancar")
		quiet       = flag.Bool("quiet", false, "sin log de peticiones")
		ver         = flag.Bool("version", false, "versión")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "snapview %s — sirve un .snap (o el catálogo completo) sin extraer\n\n", version)
		fmt.Fprintf(os.Stderr, "uso: snapview <id|prefijo|fichero.snap|url> [opciones]\n")
		fmt.Fprintf(os.Stderr, "     snapview --catalog [--port 8790] [--bind 127.0.0.1] [--open]\n\n")
		flag.PrintDefaults()
	}
	// El paquete flag se detiene en el primer argumento posicional, así que
	// "snapview <id> --port 9000" dejaría --port sin parsear. Reordenamos.
	flag.CommandLine.Parse(reorderArgs(os.Args[1:]))
	if *ver {
		fmt.Printf("snapview %s\n", version)
		return
	}
	if !*catalogMode && flag.NArg() < 1 {
		flag.Usage()
		os.Exit(2)
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", *bind, *port))
	if err != nil {
		log.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	host := *bind
	if host == "0.0.0.0" || host == "" {
		host = "127.0.0.1"
	}
	base := fmt.Sprintf("http://%s:%d", host, addr.Port)

	var h http.Handler
	var target string

	if *catalogMode {
		store := storeDir()
		pool := newArtifactPool(store)
		defer pool.closeAll()
		h = catalogHandler(pool, *quiet)
		target = base + "/"
		fmt.Printf("snapart catálogo (%s) en %s [Go]\n", store, target)
	} else {
		p, err := resolve(flag.Arg(0))
		if err != nil {
			log.Fatal(err)
		}
		a, err := openArtifact(p)
		if err != nil {
			log.Fatalf("no puedo abrir %s: %v", p, err)
		}
		defer a.Reader.Close()
		target = base + "/"
		if a.Manifest.Entry != "" && a.Manifest.Entry != "index.html" {
			target = base + "/" + a.Manifest.Entry
		}
		if *serveMode {
			fmt.Printf("snapart sirviendo %s (%s, %d ficheros) en %s [Go]\n", short(a.Manifest.ID),
				a.Manifest.Kind, len(a.Manifest.Files), base)
			fmt.Printf("  abre: %s\n", target)
		} else {
			fmt.Printf("snapview %s · %s · %d ficheros · %s\n", short(a.Manifest.ID), a.Manifest.Kind,
				len(a.Manifest.Files), target)
		}
		h = handler(a, serverOpts{ServeMode: *serveMode, Quiet: *quiet})
	}

	if *open {
		go func() { time.Sleep(40 * time.Millisecond); openBrowser(target) }()
	}
	if *quiet {
		log.SetOutput(io.Discard)
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// reorderArgs permite poner las opciones delante o detrás de la referencia.
func reorderArgs(args []string) []string {
	withValue := map[string]bool{
		"-port": true, "--port": true, "-bind": true, "--bind": true,
	}
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && withValue[a] && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
