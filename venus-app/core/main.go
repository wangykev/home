// Venus Core serves the local web panel and the Voice connection.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const defaultAddr = "127.0.0.1:18100"

// Override at build time with -ldflags "-X main.version=...".
var version = "dev"

func listenAddr() string {
	if addr := os.Getenv("VENUS_LISTEN_ADDR"); addr != "" {
		return addr
	}
	return defaultAddr
}

func routes() http.Handler { return handler(panelFromEnv()) }

// handler serves everything on Core's own loopback address.
func handler(p *panel) http.Handler {
	mux := http.NewServeMux()
	if token := os.Getenv("VENUS_VOICE_TOKEN"); token != "" {
		host, _, err := net.SplitHostPort(listenAddr())
		if err == nil && net.ParseIP(host).IsLoopback() && tokenPattern.MatchString(token) {
			speech := p.mouth // The virtual home has picked one.
			if p.room == nil {
				speech = voiceFromEnv()
			}
			if p.mommy == nil {
				p.mommy = mommyFromEnv(speech)
			}
			mux.HandleFunc("GET /ws/voice", coreVoice(token, p, localWhisper(os.Getenv("VENUS_WHISPER_MODEL")), speech))
		} else {
			log.Print("Voice disabled. Use a loopback address and a 64-character lowercase hex token.")
		}
	}
	mountPages(mux, p)
	return secure(mux)
}

// mountPages adds the panel and health check, without the Voice connection.
func mountPages(mux *http.ServeMux, p *panel) {
	health := struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}{"ok", version}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(health); err != nil {
			log.Printf("write health: %v", err)
		}
	})
	p.mount(mux)
}

func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// serveNetwork opens the panel to other devices. Voice stays on loopback, and
// a problem here never stops Core.
func serveNetwork(addr string, p *panel) {
	if p.password == "" {
		log.Print("VENUS_WEB_ADDR ignored. Set VENUS_WEB_PASSWORD_FILE to open the panel to other devices.")
		return
	}
	mux := http.NewServeMux()
	mountPages(mux, p)
	log.Printf("Venus panel on http://%s", addr)
	log.Printf("Venus panel stopped: %v", newServer(addr, secure(mux)).ListenAndServe())
}

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--gemini" || os.Args[1] == "--check-chat") {
		if err := chatTrial(os.Args[1], os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	var p *panel
	if len(os.Args) == 2 && os.Args[1] == "--demo" {
		demo, cleanup, err := demoPanel()
		if err != nil {
			log.Fatal(err)
		}
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		go func() {
			<-stop
			cleanup()
			os.Exit(0)
		}()
		p = demo
		if p.realChat {
			log.Print("Demo mode with real Gemini. The board, lights and voice activity are made up.")
		} else {
			log.Print("Demo mode. Answers and voice activity are made up.")
		}
	} else if len(os.Args) == 2 && os.Args[1] == "--virtual" {
		p = virtualPanel()
		var helpers []interface{ stop() } // Programs that end with Core.
		if v, ok := p.mouth.(interface{ stop() }); ok {
			helpers = append(helpers, v)
		}
		if p.earsServer != nil {
			helpers = append(helpers, p.earsServer)
		}
		if s, ok := p.player.(*spotifyPlayer); ok {
			helpers = append(helpers, s)
		}
		if len(helpers) > 0 {
			stop := make(chan os.Signal, 1)
			signal.Notify(stop, os.Interrupt, syscall.SIGTERM) // Windows sends the second when the window closes.
			go func() {
				<-stop
				for _, h := range helpers {
					h.stop()
				}
				os.Exit(0)
			}()
		}
		log.Printf("Virtual home. The board, lights and door are pretend. Open http://%s", listenAddr())
	} else {
		p = panelFromEnv()
	}
	server := newServer(listenAddr(), handler(p))
	if addr := os.Getenv("VENUS_WEB_ADDR"); addr != "" {
		go serveNetwork(addr, p)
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
