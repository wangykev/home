package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Home Assistant understands and carries out device commands. Core passes the
// sentence on, checks the result, and never retries a command by itself.

const (
	// The built-in agent works offline and only reaches exposed devices.
	homeAgent = "conversation.home_assistant"
	// Added to a question when Home Assistant didn't recognize it.
	deviceStyle = "\n\n(For this request you can control the home. Most requests aren't about devices: answer those normally, without DO:. " +
		"Only if they want a light or device changed, hint at it, or ask about a device's current state, reply with DO: and a short plain command that names the device or room, such as DO: turn off the bedroom lights. " +
		"Use one DO: per command, four at most, and nothing else in the reply. Use the earlier conversation to work out words like it. " +
		"If you can't tell which device they mean, or it is already how they want it, say so in words without any DO:. " +
		"You can't open doors or let anyone in, so say that if they ask, and don't do something else instead. " +
		"You can only change devices right away. If they want it later or on a schedule, say you can't do that yet, and don't set a timer instead. " +
		"Too bright means dim or turn off a light that is on, and never turn one on. Never say you did something.)"
	// Used when a DO: reply wasn't a clean command. Nothing has been done yet.
	wordsStyle  = "\n\n(Answer in words. You can't change any device for this request, so don't write DO: or say that you changed something.)"
	maxCommands = 4
)

var (
	homeNoMatch = errors.New("Home Assistant didn't recognize that")
	doorsOff    = errors.New("I don't control doors, locks or guest access. Use the Home Assistant app for that.")
	partyOpen   = errors.New("Device control is off, because Home Assistant's assistant can switch on party mode, which opens the lobby door. " +
		"In Home Assistant, open Settings, Voice assistants, Expose, and remove Party mode.")
)

// homeSays is Home Assistant's own explanation of why a command failed.
type homeSays struct{ text string }

func (e homeSays) Error() string { return e.text }

// notResponding means the command was understood, but the device is dead.
type notResponding struct{ homeSays }

type light struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	On         bool   `json:"on"`
	Ready      bool   `json:"ready"`
	Dims       bool   `json:"dims"`
	Brightness int    `json:"brightness"` // Percent.
	Colors     bool   `json:"colors"`
	Color      string `json:"color"` // #RRGGBB, or "" for white.
}

// change is what to do to a light. Zero values leave things as they are.
type change struct {
	On         bool
	Brightness int
	Color      string // #RRGGBB.
}

// devices is Home Assistant, apart from the board.
type devices interface {
	command(ctx context.Context, sentence string) (string, error)
	lights(ctx context.Context) ([]light, error)
	setLight(ctx context.Context, id string, to change) error
	check(ctx context.Context) error
}

/* ---------- Home Assistant ---------- */

func (h *homeAssistant) request(ctx context.Context, method, path string, data, into any) error {
	var body strings.Builder
	if data != nil {
		if err := json.NewEncoder(&body).Encode(data); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, strings.NewReader(body.String()))
	if err != nil {
		return homeDown
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return homeDown
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return homeDenied
	case res.StatusCode == http.StatusInternalServerError || res.StatusCode == http.StatusBadRequest:
		return homeSays{"Home Assistant couldn't do that. Its log has the reason."}
	case res.StatusCode != http.StatusOK:
		return homeDown
	}
	if into != nil && json.NewDecoder(http.MaxBytesReader(nil, res.Body, 8<<20)).Decode(into) != nil {
		return homeDown
	}
	return nil
}

type haState struct {
	ID         string `json:"entity_id"`
	State      string `json:"state"`
	Attributes struct {
		Name       string   `json:"friendly_name"`
		Brightness *float64 `json:"brightness"`
		Modes      []string `json:"supported_color_modes"`
		Mode       string   `json:"color_mode"`
		RGB        []int    `json:"rgb_color"`
		Members    any      `json:"entity_id"`
	} `json:"attributes"`
}

func (h *homeAssistant) converse(ctx context.Context, sentence string) (kind, speech, code string, changed []string, err error) {
	var reply struct {
		Response struct {
			Type   string `json:"response_type"`
			Speech struct {
				Plain struct {
					Speech string `json:"speech"`
				} `json:"plain"`
			} `json:"speech"`
			Data struct {
				Code    string `json:"code"`
				Success []struct {
					Type string `json:"type"`
					ID   string `json:"id"`
				} `json:"success"`
			} `json:"data"`
		} `json:"response"`
	}
	err = h.request(ctx, http.MethodPost, "/api/conversation/process",
		map[string]string{"text": sentence, "language": "en", "agent_id": homeAgent}, &reply)
	r := reply.Response
	for _, s := range r.Data.Success {
		if s.Type == "entity" && s.ID != "" {
			changed = append(changed, s.ID)
		}
	}
	return r.Type, strings.TrimSpace(r.Speech.Plain.Speech), r.Data.Code, changed, err
}

func (h *homeAssistant) command(ctx context.Context, sentence string) (string, error) {
	kind, speech, code, changed, err := h.converse(ctx, sentence)
	switch {
	case err != nil:
		return "", err
	case kind == "error" && code == "no_intent_match":
		return "", homeNoMatch
	case kind == "error":
		if speech == "" {
			speech = "Home Assistant couldn't do that."
		}
		return "", homeSays{speech}
	case kind != "action_done" && kind != "query_answer":
		return "", homeNoMatch
	}
	if speech == "" {
		speech = "Okay." // "Never mind" has no reply.
	}
	if kind == "query_answer" {
		return speech, nil
	}
	// Home Assistant reports success even for a device that is switched off at
	// the wall, so look at each one.
	var dead []string
	var names []string
	for i, id := range changed {
		if i == 20 {
			break
		}
		var s haState
		if h.request(ctx, http.MethodGet, "/api/states/"+url.PathEscape(id), nil, &s) != nil {
			continue
		}
		names = append(names, named(s))
		if s.State == "unavailable" {
			dead = append(dead, named(s))
		}
	}
	if len(names) > 0 && len(names) == len(changed) {
		// Its own reply is only "Turned on the light".
		if done, ok := strings.CutSuffix(strings.TrimRight(speech, "."), " the light"); ok {
			speech = done + " " + listed(names)
		} else if speech == "Brightness set" {
			speech = brightnessSet(names, percentIn(sentence))
		} else if color := colorIn(split(sentence)); speech == "Color set" && color != "" {
			speech = "Set " + listed(names) + " to " + color
		}
	}
	if len(dead) > 0 {
		verb := " isn't responding."
		if len(dead) > 1 {
			verb = " aren't responding."
		}
		problem := listed(dead) + verb + " Check that it has power and Wi-Fi."
		if len(dead) == len(changed) {
			return "", notResponding{homeSays{problem}}
		}
		return strings.TrimRight(speech, ".") + ". " + problem, nil
	}
	return speech, nil
}

var percent = regexp.MustCompile(`(\d{1,3}) ?(%|percent)`)

// percentIn finds "40%", or returns -1.
func percentIn(sentence string) int {
	m := percent.FindStringSubmatch(sentence)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return min(n, 100)
}

func brightnessSet(names []string, level int) string {
	if level < 0 {
		return "Set the brightness of " + listed(names)
	}
	return fmt.Sprintf("Set %s to %d%%", listed(names), level)
}

// plainCommand spots a DO: line that Gemini went on talking in. Running half
// of a sentence could do the wrong thing.
func plainCommand(s string) bool {
	return len(strings.Fields(s)) <= 15 && !strings.ContainsAny(s, "?!\n") && !strings.Contains(s, ". ")
}

func named(s haState) string {
	if s.Attributes.Name != "" {
		return s.Attributes.Name
	}
	_, name, _ := strings.Cut(s.ID, ".")
	return strings.ReplaceAll(name, "_", " ")
}

func listed(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func (h *homeAssistant) lights(ctx context.Context) ([]light, error) {
	var all []haState
	if err := h.request(ctx, http.MethodGet, "/api/states", nil, &all); err != nil {
		return nil, err
	}
	out := []light{}
	for _, s := range all {
		if !strings.HasPrefix(s.ID, "light.") {
			continue
		}
		l := light{ID: s.ID, Name: named(s), On: s.State == "on", Ready: s.State == "on" || s.State == "off"}
		for _, m := range s.Attributes.Modes {
			l.Dims = l.Dims || (m != "onoff" && m != "unknown")
			l.Colors = l.Colors || colorModes[m]
		}
		if c := s.Attributes.RGB; colorModes[s.Attributes.Mode] && len(c) == 3 {
			l.Color = tint(fmt.Sprintf("#%02X%02X%02X", c[0], c[1], c[2]))
		}
		if s.Attributes.Brightness != nil {
			l.Brightness = max(1, int(*s.Attributes.Brightness/255*100+.5))
		}
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

var colorModes = set("hs", "xy", "rgb", "rgbw", "rgbww")

var lightID = regexp.MustCompile(`^light\.[a-z0-9_]{1,200}$`)

func (h *homeAssistant) setLight(ctx context.Context, id string, to change) error {
	if !lightID.MatchString(id) {
		return homeSays{"That isn't a light."}
	}
	var s haState
	if err := h.request(ctx, http.MethodGet, "/api/states/"+id, nil, &s); err != nil {
		return err
	}
	if s.State == "unavailable" || s.State == "unknown" {
		return notResponding{homeSays{named(s) + " isn't responding. Check that it has power and Wi-Fi."}}
	}
	data := map[string]any{"entity_id": id}
	service := "turn_off"
	if to.On {
		service = "turn_on"
		if to.Brightness > 0 {
			data["brightness_pct"] = min(to.Brightness, 100)
		}
		if r, g, b, ok := rgbOf(to.Color); ok {
			data["rgb_color"] = []int{r, g, b}
		}
	}
	return h.request(ctx, http.MethodPost, "/api/services/light/"+service, data, nil)
}

// check confirms that Home Assistant answers, accepts the key, and keeps party
// mode away from sentence commands. Switches are exposed to them by default.
func (h *homeAssistant) check(ctx context.Context) error {
	kind, _, code, _, err := h.converse(ctx, "is party mode on")
	switch {
	case err != nil:
		return err
	case kind == "query_answer" || kind == "action_done":
		return partyOpen
	case code != "no_valid_targets" && code != "no_intent_match":
		return errors.New("Device control is off, because Venus couldn't confirm that party mode is out of reach.")
	}
	return nil
}

/* ---------- Rules ---------- */

var (
	doorNouns = set("door", "doors", "gate", "gates", "lock", "locks", "garage", "lobby", "intercom", "buzzer", "entrance", "guest", "guests",
		"party", "visitor", "visitors", "deadbolt", "latch")
	openers   = set("open", "unlock", "unlatch", "release", "buzz", "unlocks", "opens", "disarm", "admit")
	lampWords = set("light", "lights", "lamp", "lamps", "brightness", "bulb")
	askWords  = phrases("is", "are", "was", "were", "what", "whats", "which", "who", "whos", "when", "where", "why", "how", "did", "does", "do i", "do we", "do you", "do they", "has", "have", "should", "tell me")
)

// commandWords drops "Hey Venus, could you please" from the front.
func commandWords(text string) words {
	w := split(text)
	for n := w.opens(leadIns); n > 0; n = w.opens(leadIns) {
		w = w[n:]
	}
	for n := w.closes(trailers); n > 0; n = w.closes(trailers) {
		w = w[:len(w)-n]
	}
	return w
}

// aboutDoors catches anything that could let someone in.
func aboutDoors(w words) bool {
	noun, opener, lamp := false, false, false
	for i, x := range w {
		noun = noun || doorNouns[x.key]
		opener = opener || openers[x.key]
		lamp = lamp || lampWords[x.key]
		if x.key == "let" && i+1 < len(w) && w[len(w)-1].key == "in" {
			return true
		}
	}
	// "Turn on the door light" is only about a light.
	return noun && (opener || !lamp) || opener && len(w) > 0 && strings.HasPrefix(w[0].key, "unlock")
}

// doorCommand tells "unlock the door" from "a story about a door".
func doorCommand(w words) bool {
	w = w[w.opens(phrases("do", "just", "go and", "go ahead and", "now")):]
	return len(w) > 0 && (openers[w[0].key] || w.opens(phrases("turn", "switch", "lock", "close", "shut", "start", "stop", "enable", "disable",
		"activate", "toggle", "add", "remove", "let", "set", "put")) > 0)
}

// styleWith tells Gemini which lights there are, so "it's dark in here" can become
// a command that names one.
func styleWith(list []light) string {
	if len(list) == 0 {
		return deviceStyle
	}
	var out []string
	colors := noColorStyle
	for i, x := range list {
		if i == 40 {
			break
		}
		state := "off"
		switch {
		case !x.Ready:
			state = "not responding"
		case x.On && x.Brightness > 0:
			state = fmt.Sprintf("on at %d%%", x.Brightness)
		case x.On:
			state = "on"
		}
		if x.Colors && x.Ready {
			if x.On {
				state += ", " + colorName(x.Color) + " now"
			}
			state += ", any color"
			colors = colorStyle
		}
		out = append(out, strings.Join(strings.Fields(x.Name), " ")+" ("+state+")")
	}
	return strings.TrimSuffix(deviceStyle, ")") + " The lights are: " + strings.Join(out, ", ") + ". Use these exact names. " +
		"To dim or brighten one, give a percentage, such as DO: set the desk lamp to 30%." + colors + ")"
}

func isQuestion(w words) bool { return w.opens(askWords) > 0 }

/* ---------- Connection ---------- */

const homeCheckEvery = 30 * time.Second

// homeLink keeps the last known state of Home Assistant for the page, and
// blocks device commands while party mode is within their reach.
type homeLink struct {
	devices
	hub *hub

	mu      sync.Mutex
	checked time.Time
	problem error
}

func newHomeLink(d devices, h *hub) *homeLink {
	if d == nil {
		return nil
	}
	return &homeLink{devices: d, hub: h, problem: errors.New("Checking Home Assistant…")}
}

func (l *homeLink) set(err error) {
	l.mu.Lock()
	before, first := l.problem, l.checked.IsZero()
	l.problem, l.checked = err, time.Now()
	l.mu.Unlock()
	switch {
	case err != nil && (first || before == nil || before.Error() != err.Error()):
		l.hub.log("bad", "%s", err.Error())
	case err == nil && (first || before != nil):
		l.hub.log("good", "Home Assistant connected")
	}
}

func (l *homeLink) refresh(ctx context.Context) error {
	err := l.check(ctx)
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = homeDown
	}
	l.set(err)
	return err
}

func (l *homeLink) watch() {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		l.refresh(ctx)
		cancel()
		time.Sleep(homeCheckEvery)
	}
}

func (l *homeLink) state() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.problem == nil {
		return "ok"
	}
	return l.problem.Error()
}

// run carries out one sentence, once it is safe to.
func (l *homeLink) run(ctx context.Context, sentence string) (string, error) {
	if w := commandWords(sentence); aboutDoors(w) && !isQuestion(w) {
		return "", doorsOff
	}
	// The setting can change at any time, so check just before acting.
	if err := l.refresh(ctx); err != nil {
		return "", err
	}
	return l.command(ctx, sentence)
}
