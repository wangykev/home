package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMoreAboutAStep(t *testing.T) {
	sent := ""
	l := newLive("paid", "")
	l.searchURL = "http://127.0.0.1:1/"
	p := newPanel(panelConfig{lookups: l, respond: func(_ context.Context, m []message) (string, error) {
		sent = m[len(m)-1].Parts[0].Text
		return "Simmer it gently.", nil
	}})
	g, _, _ := readGuide(curry)
	p.chat.keepGuide(&g, false)
	p.timers.set("rice", time.Hour)
	p.bar.change("ALCOHOL gin")
	for _, news := range []bool{false, true} { // The last answer may have been the news.
		p.chat.record(exchange{Question: "Give me the news", Answer: "A storm hit Ohio.", live: news}, "")
		x := exchange{Question: "Tell me more about step 4"}
		if err := p.carryOut(context.Background(), &x); err != nil || x.Answer != "Simmer it gently." {
			t.Errorf("after news %v: %q %v", news, x.Answer, err)
		}
		for _, want := range []string{"4. Pour in the coconut milk", "rice has", "at home: gin"} {
			if !strings.Contains(sent, want) {
				t.Errorf("Gemini wasn't told %q", want)
			}
		}
	}
	for text, want := range map[string]bool{"Tell me more about the storm for a minute": false, "more about the chicken": true, "tell me more about the coconut": true} {
		if g.mentioned(text) != want {
			t.Errorf("mentioned(%q) = %v", text, !want)
		}
	}
}

func TestRestart(t *testing.T) {
	dir := t.TempDir()
	reply := ""
	start := func(wall *demoWall) *panel {
		p := newPanel(panelConfig{dataDir: dir, wall: wall, respond: func(context.Context, []message) (string, error) { return reply, nil }})
		p.board.wait = time.Millisecond
		return p
	}
	stop := func(p *panel) { // As if its process had ended.
		p.saved.mu.Lock()
		p.saved.file = ""
		p.saved.mu.Unlock()
	}
	ask := func(p *panel, q, r string) exchange {
		t.Helper()
		reply = r
		x := exchange{Question: q, At: time.Now()}
		if err := p.carryOut(context.Background(), &x); err != nil {
			t.Errorf("%q: %v", q, err)
		}
		p.chat.record(x, "")
		p.save()
		return x
	}
	p := start(&demoWall{})
	g, _, _ := readGuide(curry)
	p.chat.keepGuide(&g, false)
	ask(p, "What's next?", "")
	ask(p, "Show me the next step", "")
	ask(p, "Set a timer for 20 minutes", "")
	ask(p, "Set a one second rice timer", "")
	ask(p, "Show me the ingredients", "SHOW: INGREDIENTS")
	stop(p)
	time.Sleep(1100 * time.Millisecond) // The rice ends while Core is off.

	wall := &demoWall{}
	wall.message(context.Background(), strings.Join(p.chat.page().pages[0], "\n"), 0)
	p = start(wall)
	if g := p.chat.guide(); g == nil || g.step != 2 || g.ingredients[2].plain != "600G CHICKEN" || len(p.chat.past()) != 5 || len(p.chat.exchanges) != 5 {
		t.Fatalf("after a restart: guide %+v, %d turns", g, len(p.chat.past()))
	}
	time.Sleep(100 * time.Millisecond)
	if l := p.timers.snapshot(); len(l) != 2 || !l[0].Done || l[0].Name != "rice" || time.Since(l[0].End) > time.Second || l[1].Done || time.Until(l[1].End) < 19*time.Minute {
		t.Errorf("timers = %+v", l)
	}
	if ask(p, "next page", ""); !strings.HasSuffix(onBoard(p), "PAGE 2 OF 3") {
		t.Errorf("board = %q", onBoard(p))
	}
	if x := ask(p, "Okay I'm back, where was I?", ""); !strings.HasPrefix(x.Answer, "Step 2 of 5") {
		t.Errorf("where was I = %q", x.Answer)
	}
	ask(p, "stop", "")
	ask(p, "Show me the timer", "")
	stop(p)

	// A timer on the board goes on counting.
	wall = &demoWall{}
	wall.message(context.Background(), onBoard(p), 0)
	p.timers.add(p.timers.snapshot()[0].ID, 0)
	text, _ := os.ReadFile(filepath.Join(dir, "now.json"))
	if !strings.Contains(string(text), `"TIMER 20 MIN"`) {
		t.Fatalf("saved = %s", text)
	}
	p = newPanel(panelConfig{dataDir: dir, wall: wall})
	if ids, rows := p.timers.counted(); len(ids) != 1 || len(rows) != 1 || !p.board.isMade() {
		t.Errorf("counting = %v %v", ids, rows)
	}
	// But it doesn't take the board back from something newer.
	p.board.wait = time.Millisecond
	p.board.show(context.Background(), []string{"DINNER AT 7"}, 600)
	p.save()
	stop(p)
	p = newPanel(panelConfig{dataDir: dir, wall: wall})
	if ids, _ := p.timers.counted(); len(ids) != 0 {
		t.Errorf("a timer would replace the message: %v", ids)
	}
	if lines, _ := p.board.ours(); len(lines) != 1 || lines[0] != "DINNER AT 7" {
		t.Errorf("our message = %q", lines)
	}
	ask(p, "forget everything", "")
	stop(p)
	p = newPanel(panelConfig{dataDir: dir, wall: wall})
	if p.chat.guide() != nil || len(p.chat.past()) != 0 || len(p.timers.snapshot()) != 1 {
		t.Error("forgetting everything didn't last")
	}
	stop(p)
	// An old conversation isn't picked up, and a damaged file stops nothing.
	os.WriteFile(filepath.Join(dir, "now.json"), []byte(`{"Last":"2020-01-01T00:00:00Z","Turns":[{"Asked":"a","Said":"b"}],"Timers":[{"id":1,"name":"x","end":"2020-01-01T00:00:00Z"}]}`), 0o600)
	if p := newPanel(panelConfig{dataDir: dir}); len(p.chat.turns) != 0 || len(p.timers.snapshot()) != 0 {
		t.Error("restored something old")
	}
	os.WriteFile(filepath.Join(dir, "now.json"), []byte("{oops"), 0o600)
	newPanel(panelConfig{dataDir: dir})
	if _, err := os.Stat(filepath.Join(dir, "now.json.bad")); err != nil {
		t.Error(err)
	}
}
