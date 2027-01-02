package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Demo mode runs the whole panel with invented answers and a pretend
// microphone. It needs no key, Pi or network and changes no real settings.
// With VENUS_GEMINI_KEY_FILE set, the answers are real and the home still isn't.
func demoPanel() (*panel, func(), error) {
	dir, err := os.MkdirTemp("", "venus-demo-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	c := panelConfig{demo: true, dataDir: os.Getenv("VENUS_DATA_DIR"), respond: demoAnswer, wall: &demoWall{}, home: newDemoHome()}
	if real := geminiFromEnv(); real != nil {
		c.respond, c.realChat = real, true
		c.lookups = liveFromEnv()
		c.hears = earsForVoice()
	}
	p := newPanel(c)
	p.home.refresh(context.Background())
	// Use a private copy, so saving in the demo can't touch voice.local.yaml.
	if b, err := os.ReadFile(filepath.Join("..", "voice", "voice.example.yaml")); err == nil {
		if err := os.WriteFile(filepath.Join(dir, "voice.example.yaml"), b, 0o600); err != nil {
			cleanup()
			return nil, nil, err
		}
		p.voice = &voiceFile{dir: dir}
	}
	go demoVoice(p.hub)
	return p, cleanup, nil
}

func demoVoice(h *hub) {
	h.setVoice(voiceIdle, false)
	for {
		for _, step := range []struct {
			state string
			hold  time.Duration
		}{
			{voiceIdle, 9 * time.Second}, {voiceListening, 1500 * time.Millisecond},
			{voiceCapturing, 2800 * time.Millisecond}, {voiceThinking, 2500 * time.Millisecond},
			{voiceSpeaking, 3 * time.Second}, {voiceFollowUp, 5 * time.Second},
		} {
			h.setVoice(step.state, step.state == voiceSpeaking)
			time.Sleep(step.hold)
		}
	}
}

func demoAnswer(ctx context.Context, turns []message) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(900 * time.Millisecond):
	}
	q := strings.ToLower(turns[len(turns)-1].Parts[0].Text)
	q, style, _ := strings.Cut(q, "\n\n(")
	onBoard := strings.Contains(style, "split-flap board instead of speech")
	switch {
	case strings.Contains(style, "do: per command") && strings.Contains(q, "dark"):
		return "DO: turn on the living room light", nil // A hint, not a command.
	case strings.Contains(style, "do: per command") && strings.Contains(q, "turn it off"):
		return "DO: turn off the living room light", nil
	case strings.Contains(style, "do: per command"):
		onBoard = false
	}
	switch {
	case strings.HasPrefix(q, strings.ToLower(shortenStyle)):
		return "MADE-UP DEMO ANSWER", nil
	case onBoard && strings.Contains(style, "copy its words") && !strings.Contains(q, "capital") && !strings.Contains(q, "score"):
		return q, nil
	case onBoard && strings.Contains(q, "score"):
		return "SAY: I can't look up live scores yet.", nil
	case onBoard && strings.Contains(q, "pasta"):
		return "PASTA\n8 TO 12 MINUTES", nil
	case onBoard && !strings.Contains(q, "fail") && !strings.Contains(q, "capital of france"):
		return "MADE-UP\nDEMO ANSWER", nil
	case strings.Contains(q, "fail"):
		return "", unreachable // Lets you see the error and retry states.
	case strings.Contains(q, "capital of france"):
		return "Paris.", nil
	case strings.Contains(q, "river"):
		return "The Seine runs through Paris.", nil
	case strings.Contains(q, "pasta"):
		return "Most dried pasta takes 8 to 12 minutes. Taste it a minute before the packet says, and stop when it still has a slight bite.", nil
	case strings.Contains(q, "joke"):
		return "I would tell you a joke about split-flap displays, but the timing has to click.", nil
	case len(turns) > 1:
		return "This is a made-up demo answer. A real one would build on what you asked before.", nil
	}
	return "This is a made-up demo answer. Add a Gemini key to get real ones.", nil
}

// demoWall behaves like the board through Home Assistant, including putting
// back what a timed message covered. Text containing "offline" fails.
type demoWall struct {
	mu    sync.Mutex
	under boardNow
	top   string
	until time.Time
}

func demoLayout(text string) string {
	lines := strings.Split(text, "\n")
	rows := make([]string, boardRows)
	for i, line := range lines {
		if row := (boardRows-len(lines))/2 + i; row < boardRows {
			rows[row] = strings.Repeat(" ", (boardCols-len(line))/2) + line
		}
	}
	for i := range rows {
		rows[i] += strings.Repeat(" ", boardCols-len(rows[i]))
	}
	return strings.Join(rows, "")
}

func (d *demoWall) message(_ context.Context, text string, seconds int) error {
	if strings.Contains(text, "OFFLINE") {
		return boardDown
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if seconds > 0 {
		d.top, d.until = demoLayout(text), time.Now().Add(time.Duration(seconds)*time.Second)
	} else {
		d.top, d.under = "", boardNow{Text: demoLayout(text)}
	}
	return nil
}

func (d *demoWall) app(_ context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.top, d.under = "", boardNow{App: name}
	return nil
}

func (d *demoWall) stop(context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.top, d.under = "", boardNow{}
	return nil
}

func (d *demoWall) now(context.Context) (boardNow, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := d.under
	switch n.App {
	case "time":
		n.Text = demoLayout(time.Now().Format("3:04 PM"))
	case "weather":
		n.Text = demoLayout("SUNNY\n72 F")
	}
	if d.top != "" && time.Now().Before(d.until) {
		n.Text = d.top
	}
	n.Online = true
	return n, nil
}

// demoHome has three lights, one of them unplugged.
type demoHome struct {
	mu   sync.Mutex
	list []light
}

func newDemoHome() *demoHome {
	return &demoHome{list: []light{
		{ID: "light.bedroom", Name: "Bedroom light", Ready: true, Dims: true},
		{ID: "light.living_room", Name: "Living room light", On: true, Ready: true, Dims: true, Brightness: 60},
		{ID: "light.shelf", Name: "Shelf light", Dims: true},
	}}
}

func (d *demoHome) check(context.Context) error { return nil }

func (d *demoHome) lights(context.Context) ([]light, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]light(nil), d.list...), nil
}

func (d *demoHome) setLight(_ context.Context, id string, to change) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.list {
		l := &d.list[i]
		if l.ID != id {
			continue
		}
		if !l.Ready {
			return notResponding{homeSays{l.Name + " isn't responding. Check that it has power and Wi-Fi."}}
		}
		if to.Color != "" && !l.Colors {
			return homeSays{l.Name + " can't change color."}
		}
		if to.Color != "" {
			l.Color = tint(to.Color)
		}
		if l.On = to.On; !to.On {
			l.Brightness = 0
		} else if to.Brightness > 0 {
			l.Brightness = to.Brightness
		} else if l.Brightness == 0 {
			l.Brightness = 100
		}
		return nil
	}
	return homeSays{"I don't know that light."}
}

// command understands a few plain sentences, like Home Assistant does.
func (d *demoHome) command(ctx context.Context, sentence string) (string, error) {
	k := " " + split(sentence).keys() + " "
	on, off, level := strings.Contains(k, " on "), strings.Contains(k, " off "), 0
	if n := percentIn(sentence); n >= 0 {
		level = n
		on, off = level > 0, level == 0
	}
	if on == off || isQuestion(split(sentence)) {
		return "", homeNoMatch
	}
	list, _ := d.lights(ctx)
	every := strings.Contains(k, " all ") || strings.Contains(k, " the lights ") || strings.Contains(k, " every ")
	var done []string
	for _, l := range list {
		room := strings.TrimSuffix(strings.ToLower(l.Name), " light")
		if named := strings.Contains(k, " "+room+" "); !named && (!every || !l.Ready) {
			continue
		}
		if err := d.setLight(ctx, l.ID, change{On: on, Brightness: level}); err != nil {
			return "", err
		}
		done = append(done, l.Name)
	}
	switch {
	case len(done) == 0:
		return "", homeNoMatch
	case level > 0:
		return brightnessSet(done, level), nil
	case on:
		return "Turned on " + listed(done), nil
	}
	return "Turned off " + listed(done), nil
}
