// snapview — sirve un artefacto .snap de snapart sin extraerlo y sin proceso residente
// pesado. Mismo formato y misma semántica de rutas que el CLI en Python, pero en un
// binario estático: arranque de milisegundos y unos pocos MB de RSS.
//
//	snapview <id|prefijo|fichero.snap|url> [--port 8790] [--bind 127.0.0.1] [--open]
package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const version = "1.0.0"

// ---------------------------------------------------------------- modelo

type File struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Schema     string `json:"schema"`
	ID         string `json:"id"`
	IDAlgo     string `json:"id_algo"`
	Kind       string `json:"kind"`
	URL        string `json:"url"`
	Entry      string `json:"entry"`
	Created    string `json:"created"`
	Files      []File `json:"files"`
	FilesCount int    `json:"files_count"`
	TotalBytes int64  `json:"total_bytes"`
}

type Artifact struct {
	Path     string
	Manifest Manifest
	Reader   *zip.ReadCloser
	Index    map[string]*zip.File
	Raw      []byte // manifest.json tal cual
}

func openArtifact(path string) (*Artifact, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	a := &Artifact{Path: path, Reader: zr, Index: make(map[string]*zip.File, len(zr.File))}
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
	raw, err := io.ReadAll(rc)
	if err != nil {
		zr.Close()
		return nil, err
	}
	a.Raw = raw
	if err := json.Unmarshal(raw, &a.Manifest); err != nil {
		zr.Close()
		return nil, fmt.Errorf("manifest inválido: %w", err)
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
	var urlPath string
	if err == nil {
		if h := strings.ToLower(parsed.Hostname()); h != "" {
			host = h
		}
		urlPath = parsed.EscapedPath()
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

// ---------------------------------------------------------------- servidor

func handler(a *Artifact) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		rel := strings.Trim(r.URL.Path, "/")

		if rel == "__snapart" || rel == "__snapart/manifest.json" || rel == "manifest.json" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Length", fmt.Sprint(len(a.Raw)))
			if r.Method != http.MethodHead {
				w.Write(a.Raw)
			}
			return
		}

		name := guessMember(a, rel)
		if name == "" {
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
		w.Header().Set("Content-Type", contentType(name))
		w.Header().Set("Content-Length", fmt.Sprint(f.UncompressedSize64))
		w.Header().Set("Cache-Control", "public, max-age=600")
		if r.Method == http.MethodHead {
			return
		}
		rc, err := f.Open()
		if err != nil {
			http.Error(w, "no se pudo descomprimir", http.StatusInternalServerError)
			return
		}
		defer rc.Close()
		n, _ := io.Copy(w, rc)
		if n != int64(f.UncompressedSize64) {
			log.Printf("aviso: %s servido incompleto (%d/%d)", name, n, f.UncompressedSize64)
		}
	})
	return mux
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("no pude abrir el navegador: %v", err)
	}
}

func main() {
	var (
		port  = flag.Int("port", 0, "puerto (0 = uno libre)")
		bind  = flag.String("bind", "127.0.0.1", "interfaz")
		open  = flag.Bool("open", false, "abrir el navegador al arrancar")
		quiet = flag.Bool("quiet", false, "sin log de peticiones")
		ver   = flag.Bool("version", false, "versión")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "snapview %s — sirve un .snap sin extraerlo\n\n", version)
		fmt.Fprintf(os.Stderr, "uso: snapview <id|prefijo|fichero.snap|url> [opciones]\n\n")
		flag.PrintDefaults()
	}
	// El paquete flag se detiene en el primer argumento posicional, así que
	// "snapview <id> --port 9000" dejaría --port sin parsear. Reordenamos.
	flag.CommandLine.Parse(reorderArgs(os.Args[1:]))
	if *ver {
		fmt.Printf("snapview %s\n", version)
		return
	}
	if flag.NArg() < 1 {
		flag.Usage()
		os.Exit(2)
	}

	path, err := resolve(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	a, err := openArtifact(path)
	if err != nil {
		log.Fatalf("no puedo abrir %s: %v", path, err)
	}
	defer a.Reader.Close()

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
	target := base + "/"
	if a.Manifest.Entry != "" && a.Manifest.Entry != "index.html" {
		target = base + "/" + a.Manifest.Entry
	}
	fmt.Printf("snapview %s · %s · %d ficheros · %s\n", short(a.Manifest.ID), a.Manifest.Kind,
		len(a.Manifest.Files), target)

	if *open {
		go func() { time.Sleep(40 * time.Millisecond); openBrowser(target) }()
	}
	if *quiet {
		log.SetOutput(io.Discard)
	}
	srv := &http.Server{Handler: handler(a), ReadHeaderTimeout: 10 * time.Second}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// reorderArgs permite poner las opciones delante o detrás de la referencia.
func reorderArgs(args []string) []string {
	withValue := map[string]bool{
		"-port": true, "--port": true, "-bind": true, "--bind": true,
		"-p": true,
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
