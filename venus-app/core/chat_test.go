package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type mockTransport func(*http.Request) (*http.Response, error)

func (m mockTransport) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

func TestGeminiWire(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != geminiURL || r.Header.Get("x-goog-api-key") != "mock-secret" || r.Method != "POST" {
			t.Fatal("unexpected destination or authentication")
		}
		var req struct {
			Contents          []message
			SystemInstruction message
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Contents) != 1 || req.Contents[0].Parts[0].Text != "Where?" || len(req.SystemInstruction.Parts) != 1 {
			t.Fatal("missing text or instruction")
		}
		rec := httptest.NewRecorder()
		rec.WriteString(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"hidden"},{"text":"Paris."}]}}]}`)
		return rec.Result(), nil
	})
	got, err := gemini("mock-secret")(context.Background(), []message{line("user", "Where?")})
	if got != "Paris." || err != nil {
		t.Fatalf("unexpected answer %q %v", got, err)
	}
}

func TestGeminiFailures(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	for _, tc := range []struct {
		code int
		want error
	}{{429, quota}, {403, denied}, {500, unavailable}, {200, blocked}} {
		http.DefaultTransport = mockTransport(func(*http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			rec.WriteHeader(tc.code)
			rec.WriteString(`{"candidates":[{"finishReason":"SAFETY","content":{"parts":[{"text":"private"}]}}]}`)
			return rec.Result(), nil
		})
		if got, err := gemini("fake")(context.Background(), nil); !errors.Is(err, tc.want) || got != "" {
			t.Fatalf("status %d returned %q %v", tc.code, got, err)
		}
	}
}

func TestHistoryScope(t *testing.T) {
	var lengths []int
	d := dialogue{respond: func(ctx context.Context, turns []message) (string, error) {
		lengths = append(lengths, len(turns))
		if len(turns) > 1 && (turns[len(turns)-2].Role != "model" || turns[len(turns)-2].Parts[0].Text != "Tokyo.") {
			t.Fatal("missing answer")
		}
		return "Tokyo.", nil
	}}
	for i := 0; i < 7; i++ {
		if _, err := d.ask(context.Background(), "What about Japan?", i != 0 && i != 6); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(lengths, []int{1, 3, 5, 7, 9, 9, 1}) {
		t.Fatal(lengths)
	}
}

func TestChatDisconnectAndReset(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(chatHandler("secret", func(ctx context.Context, turns []message) (string, error) {
		if turns[0].Parts[0].Text == "wait" {
			close(started)
			<-ctx.Done()
			close(stopped)
			return "", ctx.Err()
		}
		return demoReply(ctx, turns)
	}))
	defer server.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Authorization": {"Bearer secret"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	exchange := func(input any, want string) {
		t.Helper()
		var result map[string]any
		if ws.WriteJSON(input) != nil || ws.ReadJSON(&result) != nil || result["type"] != want {
			t.Fatalf("expected %s", want)
		}
	}
	exchange(map[string]any{"type": "hello", "version": 1, "capabilities": []string{"text"}}, "ready")
	exchange(chatEvent{"ask", sid, "wake_word", "first"}, "done")
	if err := ws.WriteJSON(chatEvent{Type: "reset"}); err != nil {
		t.Fatal(err)
	}
	exchange(chatEvent{"ask", strings.Repeat("1", 32), "follow_up", "orphan"}, "cancel")
	ws.WriteJSON(chatEvent{"ask", sid, "wake_word", "wait"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("missing request")
	}
	ws.Close()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal(errors.New("disconnect did not cancel the request"))
	}
}

func TestChatWaitsBeyondHelloDeadline(t *testing.T) {
	server := httptest.NewServer(chatHandler("secret", demoReply))
	defer server.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"),
		http.Header{"Authorization": {"Bearer secret"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(8 * time.Second))
	if err := ws.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": []string{"text"}}); err != nil {
		t.Fatal(err)
	}
	var ready chatEvent
	if err := ws.ReadJSON(&ready); err != nil || ready.Type != "ready" {
		t.Fatal("handshake failed", err)
	}
	// Synthetic playback advances faster than real time. Wait like a person at IDLE.
	time.Sleep(3300 * time.Millisecond)
	if err := ws.WriteJSON(chatEvent{"ask", sid, "wake_word", "hello"}); err != nil {
		t.Fatal(err)
	}
	var reply map[string]string
	if err := ws.ReadJSON(&reply); err != nil || reply["type"] != "done" {
		t.Fatal("lost idle connection", err)
	}
}

func TestTypedChatRecoversAndKeepsSuccessfulTurns(t *testing.T) {
	var calls []int
	respond := func(ctx context.Context, turns []message) (string, error) {
		calls = append(calls, len(turns))
		if len(calls) == 2 {
			return "", unavailable
		}
		return "Paris.", nil
	}
	var output bytes.Buffer
	input := strings.NewReader("where?\n\x1b[A\nfail\nwhich river?\n/reset\nstart again\n/quit\n")
	if err := typedChat(respond, input, &output); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []int{1, 3, 3, 1}) || !strings.Contains(output.String(), unavailable.Error()) {
		t.Fatalf("unexpected turn sizes %v or missing provider error", calls)
	}
}
