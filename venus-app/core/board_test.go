package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHomeAssistantCalls(t *testing.T) {
	status, inner, got := 200, 200, ""
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.String() + " " + r.Header.Get("Authorization") + " " + string(body)
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"changed_states": []any{}, "service_response": map[string]any{"status": inner,
			"content": map[string]any{"string": "HI", "active_app": nil, "transport": map[string]any{"connected": true}}}})
	}))
	defer s.Close()
	h := newHomeAssistant(s.URL+"/", "key")
	ctx := context.Background()
	if err := h.message(ctx, "72", 600); err != nil {
		t.Fatal(err)
	}
	if want := `POST /api/services/rest_command/venus_board_message?return_response Bearer key {"seconds":600,"text":"72"}`; got != want {
		t.Errorf("sent %s\nwant %s", got, want)
	}
	if n, err := h.now(ctx); err != nil || n != (boardNow{"HI", "", true}) {
		t.Errorf("now = %+v %v", n, err)
	}
	for code, want := range map[int]error{401: homeDenied, 400: homeSetup, 404: homeSetup, 500: boardDown, 302: homeDown, 503: homeDown} {
		status = code
		if err := h.stop(ctx); err != want {
			t.Errorf("%d = %v, want %v", code, err, want)
		}
	}
	status, inner = 200, 503
	if err := h.stop(ctx); err != boardDown {
		t.Errorf("Companion 503 = %v", err)
	}
	s.Close()
	if err := h.stop(ctx); err != homeDown {
		t.Errorf("stopped = %v", err)
	}
}

func TestHomeFromEnv(t *testing.T) {
	t.Setenv("VENUS_HOME_URL", "")
	t.Setenv("VENUS_HOME_TOKEN_FILE", "")
	if homeFromEnv() != nil {
		t.Error("on without settings")
	}
	t.Setenv("VENUS_HOME_URL", "http://127.0.0.1:8123")
	if homeFromEnv() != nil {
		t.Error("on without a key")
	}
}

// deafWall accepts messages that never reach the flaps.
type deafWall struct{ demoWall }

func (d *deafWall) now(ctx context.Context) (boardNow, error) {
	n, err := d.demoWall.now(ctx)
	n.Online = false
	return n, err
}

func quickBoard(w wall) *board {
	b := newBoard(w)
	b.wait = time.Millisecond
	return b
}

func TestTakingDownRestoresWhatWasThere(t *testing.T) {
	ctx, w := context.Background(), &demoWall{}
	b := quickBoard(w)
	b.wait = 200 * time.Millisecond
	if err := b.run(ctx, "weather"); err != nil {
		t.Fatal(err)
	}
	if err := b.show(ctx, []string{"HELLO"}, 600); err != nil {
		t.Fatal(err)
	}
	if v := b.view(ctx); v.Source != "venus" || v.Until == nil || strings.TrimSpace(v.Lines[1]) != "HELLO" {
		t.Fatalf("view = %+v", v)
	}
	if ok, err := b.clear(ctx, true); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if v := b.view(ctx); v.App != "weather" {
		t.Fatalf("after taking it down = %+v", v)
	}
	// Someone else's message is left alone.
	b.show(ctx, []string{"HELLO"}, 600)
	w.message(ctx, "WELCOME ALEX", 120)
	if ok, err := b.clear(ctx, true); ok || err != nil {
		t.Fatal("took down another message", err)
	}
	// The Companion still names the app underneath, so only the text is certain.
	if v := b.view(ctx); v.Source == "venus" || strings.TrimSpace(v.Lines[1]) != "WELCOME ALEX" {
		t.Fatalf("view = %+v", v)
	}
	if ok, err := b.clear(ctx, false); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if v := b.view(ctx); v.Source != "blank" {
		t.Fatalf("after clearing = %+v", v)
	}
	w.stop(ctx)
	w.under.Text = strings.Repeat(" ", 45)
	if v := b.view(ctx); !strings.Contains(v.Problem, "45 flaps") {
		t.Errorf("wrong size = %+v", v)
	}
	if err := quickBoard(&deafWall{}).show(ctx, []string{"HI"}, 60); !errors.Is(err, boardOffline) {
		t.Errorf("unplugged board = %v", err)
	}
}

func TestAskingForTheBoard(t *testing.T) {
	var sent []message
	reply := "Paris is the capital of France, and it has been for many centuries."
	p := newPanel(panelConfig{wall: &demoWall{}, respond: func(_ context.Context, turns []message) (string, error) {
		sent = append([]message(nil), turns...)
		last := turns[len(turns)-1].Parts[0].Text
		switch {
		case strings.HasPrefix(last, shortenStyle):
			return "PARIS", nil
		case strings.Contains(last, "calendar"):
			return "SAY: I can't see your calendar yet.", nil
		case strings.Contains(last, "(Write text for a split-flap"):
			return "PARIS\nFRANCE", nil
		}
		return reply, nil
	}})
	p.board.wait = time.Millisecond
	b := openPanel(t, p)
	b.want(200, "GET", "/api/state", "")
	ask := func(text string) map[string]any {
		t.Helper()
		return b.want(200, "POST", "/api/ask", `{"text":"`+text+`"}`)["exchange"].(map[string]any)
	}
	showing := func() string {
		n, _ := p.board.wall.now(context.Background())
		return strings.Join(strings.Fields(n.Text), " ")
	}
	if got := b.want(502, "POST", "/api/ask", `{"text":"show me that"}`); got["error"] != nothingYet.Error() {
		t.Errorf("nothing yet = %v", got)
	}
	if x := ask("what is the capital of France"); x["to"] != "speak" || x["board"] != nil || showing() != "" {
		t.Fatalf("spoken = %v, board %q", x, showing())
	}
	if x := ask("show me that"); x["to"] != "board" || showing() != "PARIS" || x["note"] != "On the board for 10 minutes" {
		t.Fatalf("repeat = %v, board %q", x, showing())
	}
	if x := ask("show me the capital of France"); x["to"] != "board" || showing() != "PARIS FRANCE" {
		t.Fatalf("show = %v, board %q", x, showing())
	}
	ask("and Spain")
	for _, m := range sent {
		if strings.Contains(m.Parts[0].Text, "split-flap") {
			t.Error("board instructions leaked into the conversation")
		}
	}
	if x := ask("show me my calendar"); x["to"] != "speak" || x["answer"] != "I can't see your calendar yet." || showing() != "PARIS FRANCE" {
		t.Fatalf("can't answer = %v, board %q", x, showing())
	}
	if x := ask("show and tell me the capital of France"); x["to"] != "both" || x["answer"] != reply || showing() != "PARIS" {
		t.Fatalf("both = %v, board %q", x, showing())
	}
	if x := ask("put MOVIE NIGHT on the board for an hour"); x["note"] != "On the board for 1 hour" || showing() != "MOVIE NIGHT" {
		t.Fatalf("message = %v, board %q", x, showing())
	}
	if x := ask("what's on the board"); x["answer"] != "The board says: MOVIE NIGHT" {
		t.Fatalf("read = %v", x)
	}
	// A failed board never falls back to speaking the text.
	if got := b.want(502, "POST", "/api/ask", `{"text":"put \"offline secret\" on the board"}`); strings.Contains(got["error"].(string), "secret") {
		t.Errorf("failure = %v", got)
	}
	ask("clear the board")
	if showing() != "" {
		t.Errorf("after clearing = %q", showing())
	}
}

func TestBoardButtons(t *testing.T) {
	p := newPanel(panelConfig{wall: &demoWall{}}) // Without Gemini.
	p.board.wait = time.Millisecond
	b := openPanel(t, p)
	b.want(401, "POST", "/api/board", `{"do":"clear"}`)
	b.want(200, "GET", "/api/state", "")
	if got := b.want(200, "POST", "/api/board", `{"do":"preview","text":"Dinner at 7"}`); got["cut"] != false || got["lines"].([]any)[0] != "DINNER AT 7" {
		t.Errorf("preview = %v", got)
	}
	if got := b.want(200, "GET", "/api/board", ""); got["source"] != "blank" {
		t.Errorf("a preview changed the board: %v", got)
	}
	if got := b.want(200, "POST", "/api/board", `{"do":"message","text":"Dinner","minutes":0}`); got["source"] != "venus" || got["until"] != nil {
		t.Errorf("message = %v", got)
	}
	if got := b.want(200, "POST", "/api/board", `{"do":"app","text":"time"}`); got["app"] != "time" {
		t.Errorf("app = %v", got)
	}
	b.want(400, "POST", "/api/board", `{"do":"app","text":"../../homeassistant/stop"}`)
	b.want(400, "POST", "/api/board", `{"do":"message","text":"☀️","minutes":10}`)
	b.want(400, "POST", "/api/board", `{"do":"message","text":"hi","minutes":100000}`)
	b.want(400, "POST", "/api/board", `{"do":"unlock"}`)
	if x := b.want(200, "POST", "/api/ask", `{"text":"put goodnight on the board"}`)["exchange"].(map[string]any); x["to"] != "board" {
		t.Errorf("without Gemini = %v", x)
	}
	b.want(502, "POST", "/api/ask", `{"text":"what is the capital of France"}`)

	none := openPanel(t, newPanel(panelConfig{respond: echo}))
	none.want(200, "GET", "/api/state", "")
	none.want(409, "GET", "/api/board", "")
	none.want(502, "POST", "/api/ask", `{"text":"show me the weather"}`)
}
