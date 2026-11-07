package main

import (
	"errors"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var errInvalidUpstream = errors.New("workbench web: invalid upstream URL")

// workbench-web serves the built frontend and reverse-proxies /api to the
// workbench API so the browser only ever talks to one origin.
func main() {
	if err := run(); err != nil {
		log.Printf("workbench web stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	distDir := getenv("DIST_DIR", "web/dist")
	upstream := getenv("UPSTREAM", "http://127.0.0.1:8080")
	address := ":" + getenv("PORT", "8090")
	handler, err := newHandler(distDir, upstream)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("workbench web serving %s from %s (upstream %s)", address, distDir, upstream)
	return server.ListenAndServe()
}

func newHandler(distDir, upstream string) (http.Handler, error) {
	root, err := filepath.Abs(distDir)
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(strings.TrimRight(upstream, "/"))
	if err != nil || target.Scheme == "" || target.Host == "" {
		return nil, errInvalidUpstream
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director
	proxy.Director = func(request *http.Request) {
		originalDirector(request)
		request.Host = target.Host
	}
	fileServer := http.FileServer(http.Dir(root))
	mux := http.NewServeMux()
	mux.Handle("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	mux.Handle("/api/", proxy)
	mux.HandleFunc("/", func(w http.ResponseWriter, request *http.Request) {
		name := filepath.Clean(request.URL.Path)
		if name == "/" {
			serveIndex(w, root)
			return
		}
		candidate := filepath.Join(root, strings.TrimPrefix(name, "/"))
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			fileServer.ServeHTTP(w, request)
			return
		}
		// SPA fallback: unknown paths render the app shell.
		serveIndex(w, root)
	})
	return securityHeaders(mux), nil
}

func serveIndex(w http.ResponseWriter, root string) {
	content, err := os.ReadFile(filepath.Join(root, "index.html"))
	if err != nil {
		http.Error(w, "frontend bundle missing", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(content)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, request)
	})
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
