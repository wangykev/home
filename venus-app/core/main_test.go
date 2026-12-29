package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListenAddr(t *testing.T) {
	t.Setenv("VENUS_LISTEN_ADDR", "")
	if got := listenAddr(); got != "127.0.0.1:18100" {
		t.Fatalf("default address = %q", got)
	}
	t.Setenv("VENUS_LISTEN_ADDR", "[::1]:9100")
	if got := listenAddr(); got != "[::1]:9100" {
		t.Fatalf("configured address = %q", got)
	}
}

func request(method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

func TestHealth(t *testing.T) {
	w := request("GET", "/health")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected response: %d %v", w.Code, w.Header())
	}
	var got map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["status"] != "ok" || got["version"] == "" || got["version"] != version {
		t.Errorf("unexpected health: %v", got)
	}
}

func TestEmbeddedPage(t *testing.T) {
	w := request("GET", "/")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("unexpected response: %d %v", w.Code, w.Header())
	}
	for _, want := range []string{"Venus Core", version, `href="/health"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("status page missing %q", want)
		}
	}
}

func TestRouteBoundaries(t *testing.T) {
	t.Setenv("VENUS_VOICE_TOKEN", "")
	if got := request("GET", "/ws/voice").Code; got != http.StatusNotFound {
		t.Errorf("GET /ws/voice = %d, want 404", got)
	}
	if got := request("POST", "/health").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("POST /health = %d, want 405", got)
	}
}
