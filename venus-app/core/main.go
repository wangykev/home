// Venus Core serves a local status page without contacting any devices.
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net"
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
	if token := os.Getenv("VENUS_VOICE_TOKEN"); token != "" {
		host, _, err := net.SplitHostPort(listenAddr())
		if err == nil && net.ParseIP(host).IsLoopback() && tokenPattern.MatchString(token) {
			mux.HandleFunc("GET /ws/voice", voiceHandler(token, localWhisper(os.Getenv("VENUS_WHISPER_MODEL"))))
		} else {
			log.Print("Voice disabled. Use a loopback address and a 64-character lowercase hex token.")
		}
	}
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
	if len(os.Args) > 1 && (os.Args[1] == "--gemini" || os.Args[1] == "--check-chat") {
		if err := chatTrial(os.Args[1], os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	server := &http.Server{
		Addr:              listenAddr(),
		Handler:           routes(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		log.Fatal(err)
	}
	// Let development tools discover an OS-assigned port without parsing logs.
	if _, port, _ := net.SplitHostPort(server.Addr); port == "0" {
		fmt.Println(listener.Addr())
	}
	log.Printf("Starting Venus Core %s on %s", version, listener.Addr())
	log.Fatal(server.Serve(listener))
}
