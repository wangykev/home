// Venus Core serves a local status page without contacting any devices.
package main

import (
	_ "embed"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"os"
	"time"
)

const defaultAddr = "127.0.0.1:18100"

// Override at build time with -ldflags "-X main.version=...".
var version = "dev"

//go:embed web/index.html
var indexHTML string

func listenAddr() string {
	if addr := os.Getenv("VENUS_LISTEN_ADDR"); addr != "" {
		return addr
	}
	return defaultAddr
}

func routes() http.Handler {
	// Both views describe Core itself. Voice and devices are optional.
	health := struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}{"ok", version}
	page := template.Must(template.New("status").Parse(indexHTML))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(health); err != nil {
			log.Printf("write health: %v", err)
		}
	})
	// Match only the root so missing API paths still return 404.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := page.Execute(w, health); err != nil {
			log.Printf("write status page: %v", err)
		}
	})
	return mux
}

func main() {
	server := &http.Server{
		Addr:              listenAddr(),
		Handler:           routes(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("Starting Venus Core %s on %s", version, server.Addr)
	log.Fatal(server.ListenAndServe())
}
