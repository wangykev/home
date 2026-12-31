package main

import (
	"context"
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// homeTV is a Google TV through Home Assistant's Android TV Remote connection.
// It follows that connection's documentation, and hasn't met a real TV yet.
type homeTV struct {
	home           *homeAssistant
	player, remote string // Entities.
	changed        func()
	pause          time.Duration // Between presses.
	path           []string      // Buttons from Spotify's first screen to its lyrics.
	appWait        time.Duration // How long an app needs once it is in front.

	mu    sync.Mutex
	s     screen
	video string // What Core put on, until the app changes.
}

var (
	tvButton = regexp.MustCompile(`^(?:WAIT|BACK|HOME|MENU|DPAD_(?:UP|DOWN|LEFT|RIGHT|CENTER))$`)
	tvEntity = regexp.MustCompile(`^media_player\.[a-z0-9_]{1,200}$`)
	tvGone   = homeSays{"The TV isn't responding. If it was off, turn it on with the remote, and switch on its Screenless service so I can do that next time."}
	tvEvery  = 5 * time.Second
)

// tvFromEnv returns nil unless VENUS_TV names the TV's media player.
func tvFromEnv(h *homeAssistant) *homeTV {
	name := os.Getenv("VENUS_TV")
	if name == "" {
		return nil
	}
	if h == nil || !tvEntity.MatchString(name) {
		log.Print("The TV is off. VENUS_TV needs Home Assistant and a name such as media_player.living_room_tv.")
		return nil
	}
	return newHomeTV(h, name)
}

func newHomeTV(h *homeAssistant, name string) *homeTV {
	remote := os.Getenv("VENUS_TV_REMOTE")
	if remote == "" {
		remote = "remote." + strings.TrimPrefix(name, "media_player.")
	}
	return &homeTV{home: h, player: name, remote: remote, changed: func() {}, pause: 120 * time.Millisecond, path: tvPath(os.Getenv("VENUS_TV_LYRICS")), appWait: 4 * time.Second, s: screen{Volume: -1, Note: tvGone.Error()}}
}

// tvPath reads buttons such as "DPAD_DOWN, WAIT, DPAD_CENTER".
func tvPath(s string) (out []string) {
	for _, b := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if b = strings.ToUpper(b); !tvButton.MatchString(b) || len(out) == 30 {
			log.Print("VENUS_TV_LYRICS needs up to 30 buttons with commas between them, such as DPAD_DOWN, DPAD_CENTER. It is ignored.")
			return nil
		}
		out = append(out, b)
	}
	return out
}

func (t *homeTV) onChange(f func()) { t.changed = f }

func (t *homeTV) now() screen {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.s
}

func (t *homeTV) watch() {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		t.read(ctx)
		cancel()
		time.Sleep(tvEvery)
	}
}

// read gets what the TV reports, and keeps what only Core knows.
func (t *homeTV) read(ctx context.Context) error {
	var got struct {
		State      string
		Attributes struct {
			AppID   string   `json:"app_id"`
			AppName string   `json:"app_name"`
			Volume  *float64 `json:"volume_level"`
			Muted   bool     `json:"is_volume_muted"`
		}
	}
	err := t.home.request(ctx, http.MethodGet, "/api/states/"+t.player, nil, &got)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	t.mu.Lock()
	before := t.s
	gone := err == nil && (got.State == "unavailable" || got.State == "unknown" || got.State == "")
	switch {
	case err != nil:
		t.s.On, t.s.Note = false, err.Error()
	case gone:
		t.s = screen{Volume: -1, Note: tvGone.Error()}
		err = tvGone
	default:
		a := got.Attributes
		app := a.AppName
		for _, known := range tvApps {
			if known.id == a.AppID {
				app = known.Name
			}
		}
		if strings.Contains(a.AppID, "launcher") {
			app = ""
		}
		t.s.On, t.s.Muted, t.s.Note, t.s.Volume = got.State != "off", a.Muted, "Google TV", -1
		if a.Volume != nil {
			t.s.Volume = int(math.Round(*a.Volume * 100))
		}
		if app != t.s.App || !t.s.On {
			t.s.App, t.s.Showing, t.s.Paused = app, "", false
		}
		if !t.s.On {
			t.s.App = ""
		}
		if t.s.App == "YouTube" && t.video != "" {
			t.s.Showing = t.video
		} else if t.s.App != "YouTube" && t.s.App != "" {
			t.video = ""
		}
	}
	changed := t.s != before
	t.mu.Unlock()
	if changed {
		t.changed()
	}
	return err
}

func (t *homeTV) service(ctx context.Context, name, entity string, more map[string]any) error {
	data := map[string]any{"entity_id": entity}
	for k, v := range more {
		data[k] = v
	}
	return t.home.request(ctx, http.MethodPost, "/api/services/"+name, data, nil)
}

// ready reports a TV that is gone, which would swallow a command.
func (t *homeTV) ready(ctx context.Context) error { return t.read(ctx) }

func (t *homeTV) settle(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(5 * t.pause):
	}
	t.read(ctx)
}

func (t *homeTV) power(ctx context.Context, on bool) error {
	if err := t.ready(ctx); err != nil {
		return err
	}
	name := "media_player/turn_off"
	if on {
		name = "media_player/turn_on"
	}
	if err := t.service(ctx, name, t.player, nil); err != nil {
		return err
	}
	t.mu.Lock()
	t.s.On, t.s.App, t.s.Showing, t.s.Paused, t.video = on, "", "", false, ""
	t.mu.Unlock()
	return nil
}

func (t *homeTV) launch(ctx context.Context, activity, app, showing string) error {
	if err := t.ready(ctx); err != nil {
		return err
	}
	if err := t.service(ctx, "remote/turn_on", t.remote, map[string]any{"activity": activity}); err != nil {
		return err
	}
	t.mu.Lock()
	t.s.On, t.s.App, t.s.Showing, t.s.Paused, t.video = true, app, showing, false, showing
	t.mu.Unlock()
	return nil
}

func (t *homeTV) open(ctx context.Context, a tvApp) error {
	activity := a.link
	if activity == "" {
		activity = a.id
	}
	return t.launch(ctx, activity, a.Name, "")
}

func (t *homeTV) youtube(ctx context.Context, v video) error {
	link := "https://www.youtube.com/watch?v=" + v.ID
	if v.ID == "" {
		link = "https://www.youtube.com/results?search_query=" + url.QueryEscape(v.Title)
	}
	return t.launch(ctx, link, "YouTube", v.Title)
}

// lyrics opens Spotify and walks to its lyrics. There is no link to them, and
// the TV can't say which screen it shows, so this trusts the buttons.
func (t *homeTV) lyrics(ctx context.Context) (bool, error) {
	i := slices.IndexFunc(tvApps, func(a tvApp) bool { return a.Name == "Spotify" })
	if err := t.open(ctx, tvApps[i]); err != nil || len(t.path) == 0 {
		return false, err
	}
	rest := func(d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
	// Buttons pressed too early would land in another app.
	front := false
	for range 10 {
		if err := rest(t.appWait / 4); err != nil {
			return false, err
		}
		if err := t.read(ctx); err != nil {
			return false, err
		}
		if front = t.now().App == "Spotify"; front {
			break
		}
	}
	if !front {
		return false, homeSays{"Spotify didn't open on the TV."}
	}
	if err := rest(t.appWait); err != nil {
		return false, err
	}
	for _, b := range t.path {
		if b == "WAIT" {
			if err := rest(t.appWait / 4); err != nil {
				return false, err
			}
			continue
		}
		if err := t.service(ctx, "remote/send_command", t.remote, map[string]any{"command": b}); err != nil {
			return false, err
		}
		if err := rest(4 * t.pause); err != nil {
			return false, err
		}
	}
	t.mu.Lock()
	t.s.Showing = lyricsShown
	t.mu.Unlock()
	return true, nil
}

var tvButtons = map[string]string{"play": "MEDIA_PLAY", "pause": "MEDIA_PAUSE", "next": "MEDIA_NEXT", "back": "MEDIA_PREVIOUS", "forward": "MEDIA_FAST_FORWARD", "rewind": "MEDIA_REWIND", "home": "HOME"}

func (t *homeTV) press(ctx context.Context, button string) error {
	if err := t.ready(ctx); err != nil {
		return err
	}
	switch button {
	case "mute", "unmute":
		err := t.service(ctx, "media_player/volume_mute", t.player, map[string]any{"is_volume_muted": button == "mute"})
		t.settle(ctx)
		return err
	case "louder", "quieter":
		err := t.steps(ctx, button == "louder", 3)
		t.settle(ctx)
		return err
	}
	command := tvButtons[button]
	if command == "" {
		return errors.New("unknown button")
	}
	if err := t.service(ctx, "remote/send_command", t.remote, map[string]any{"command": command}); err != nil {
		return err
	}
	t.mu.Lock()
	switch button {
	case "pause":
		t.s.Paused = true
	case "home":
		t.s.App, t.s.Showing, t.s.Paused, t.video = "", "", false, ""
	default:
		t.s.Paused = false
	}
	t.mu.Unlock()
	return nil
}

func (t *homeTV) steps(ctx context.Context, up bool, n int) error {
	name := "media_player/volume_down"
	if up {
		name = "media_player/volume_up"
	}
	for range n {
		if err := t.service(ctx, name, t.player, nil); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(t.pause):
		}
	}
	return nil
}

// setVolume steps to a level, because the TV only knows up and down. The first
// step shows how big they are.
func (t *homeTV) setVolume(ctx context.Context, percent int) error {
	if err := t.ready(ctx); err != nil {
		return err
	}
	from := t.now().Volume
	if from < 0 {
		return homeSays{"The TV doesn't tell me its volume, so I can only turn it up or down."}
	}
	if from == percent {
		return nil
	}
	up := percent > from
	if err := t.steps(ctx, up, 1); err != nil {
		return err
	}
	t.settle(ctx)
	size := t.now().Volume - from
	if !up {
		size = -size
	}
	if size <= 0 {
		return homeSays{"The TV's volume didn't move. Other speakers may be in charge of it."}
	}
	left := percent - t.now().Volume
	if !up {
		left = -left
	}
	if err := t.steps(ctx, up, min(max((left+size/2)/size, 0), 100)); err != nil {
		return err
	}
	t.settle(ctx)
	return nil
}
