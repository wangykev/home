package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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
	}, nil))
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
	exchange(chatEvent{Type: "ask", ID: sid, Reason: "wake_word", Text: "first"}, "done")
	if err := ws.WriteJSON(chatEvent{Type: "reset"}); err != nil {
		t.Fatal(err)
	}
	exchange(chatEvent{Type: "ask", ID: strings.Repeat("1", 32), Reason: "follow_up", Text: "orphan"}, "cancel")
	ws.WriteJSON(chatEvent{Type: "ask", ID: sid, Reason: "wake_word", Text: "wait"})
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
	server := httptest.NewServer(chatHandler("secret", demoReply, nil))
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
	if err := ws.WriteJSON(chatEvent{Type: "ask", ID: sid, Reason: "wake_word", Text: "hello"}); err != nil {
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

// slowSpeech gives one batch and a half, then waits for a stop if asked to.
type slowSpeech struct {
	hang bool
	err  error
}

func (s slowSpeech) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	if s.err != nil {
		return nil, s.err
	}
	r, w := io.Pipe()
	go func() {
		w.Write(make([]byte, speechBatch+speechBatch/2))
		if s.hang {
			<-ctx.Done()
			w.CloseWithError(ctx.Err())
		}
		w.Close()
	}()
	return r, nil
}

func TestChatSpeech(t *testing.T) {
	for _, tc := range []struct {
		name   string
		voice  speechSynthesizer
		asks   []string
		ready  int
		bytes  int
		reason any
	}{
		{"spoken", slowSpeech{}, []string{"text", "tts"}, 2, speechBatch + speechBatch/2, nil},
		{"stopped by reset", slowSpeech{hang: true}, []string{"text", "tts"}, 2, speechBatch, "stopped"},
		{"no credit", slowSpeech{err: noSpeechCredit}, []string{"text", "tts"}, 2, 0, noSpeechCredit.Error()},
		{"no provider", nil, []string{"text", "tts"}, 1, -1, nil},
		{"not asked for", slowSpeech{}, []string{"text"}, 1, -1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(chatHandler("secret", demoReply, tc.voice))
			defer server.Close()
			ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Authorization": {"Bearer secret"}})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.Close()
			ws.SetReadDeadline(time.Now().Add(3 * time.Second))
			var ready struct{ Capabilities []string }
			ws.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": tc.asks})
			if ws.ReadJSON(&ready) != nil || len(ready.Capabilities) != tc.ready {
				t.Fatal("unexpected ready", ready)
			}
			ask := func(id string) {
				t.Helper()
				var done map[string]any
				ws.WriteJSON(chatEvent{Type: "ask", ID: id, Reason: "wake_word", Text: "first"})
				if ws.ReadJSON(&done) != nil || done["type"] != "done" || done["answer"] == "" || (done["speech"] == true) != (tc.bytes >= 0) {
					t.Fatal("unexpected answer", done)
				}
			}
			ask(sid)
			total := 0
			for tc.bytes >= 0 {
				kind, data, err := ws.ReadMessage()
				if err != nil {
					t.Fatal(err)
				}
				if kind == websocket.BinaryMessage {
					total += len(data)
					if tc.reason == "stopped" {
						ws.WriteJSON(chatEvent{Type: "reset"})
					}
					continue
				}
				var end map[string]any
				json.Unmarshal(data, &end)
				if end["type"] != "tts_end" || end["session_id"] != sid || end["reason"] != tc.reason || total < tc.bytes {
					t.Fatal("unexpected end", end, total)
				}
				break
			}
			ask(strings.Repeat("1", 32)) // The connection still answers.
		})
	}
}
