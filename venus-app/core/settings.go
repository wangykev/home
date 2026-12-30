package main

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// limit mirrors voice/voice_config.py. Voice refuses to start on a bad file,
// so nothing outside these ranges may be written.
type limit struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
	Step float64 `json:"step"`
}

var limits = map[string]limit{
	"wake.threshold":                    {0.5, 0.99, 0.01},
	"speech.vad_aggressiveness":         {0, 3, 1},
	"speech.min_speech_dbfs":            {-90, 0, 1},
	"speech.silence_timeout_ms":         {10, 20000, 10},
	"conversation.no_speech_timeout_ms": {10, 60000, 10},
	"conversation.max_speech_seconds":   {1, 20, 1},
	"conversation.follow_up_seconds":    {0, 60, 1},
	"ring.breath_ms":                    {1000, 10000, 1},
	"ring.breath_min_percent":           {1, 100, 1},
}

var ringStates = []string{"idle", "listening", "capturing", "thinking", "speaking", "follow_up", "muted", "error"}
var hexColor = regexp.MustCompile("^#[0-9a-fA-F]{6}$")

type voiceValues struct {
	Values map[string]float64 `json:"values"`
	Colors map[string]string  `json:"colors"`
}

type settingsView struct {
	voiceValues
	Defaults voiceValues      `json:"defaults"`
	Limits   map[string]limit `json:"limits"`
	Custom   bool             `json:"custom"`
}

// voiceFile edits voice.local.yaml beside the committed example. The example
// is never changed, and comments and unrelated settings survive an edit.
type voiceFile struct {
	mu  sync.Mutex
	dir string
}

func (f *voiceFile) local() string   { return filepath.Join(f.dir, "voice.local.yaml") }
func (f *voiceFile) example() string { return filepath.Join(f.dir, "voice.example.yaml") }

func readYAML(path string) (*yaml.Node, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("expected settings in " + filepath.Base(path))
	}
	return &doc, nil
}

func child(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setScalar(m *yaml.Node, key, value, tag string, style yaml.Style) {
	node := child(m, key)
	if node == nil {
		node = &yaml.Node{}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node)
	}
	node.Kind, node.Tag, node.Value, node.Style = yaml.ScalarNode, tag, value, style
	node.Alias, node.Content = nil, nil
}

func extract(doc *yaml.Node) voiceValues {
	v := voiceValues{map[string]float64{}, map[string]string{}}
	root := doc.Content[0]
	for path := range limits {
		section, key, _ := strings.Cut(path, ".")
		if n := child(child(root, section), key); n != nil {
			if x, err := strconv.ParseFloat(n.Value, 64); err == nil {
				v.Values[path] = x
			}
		}
	}
	for _, name := range ringStates {
		if n := child(child(child(root, "ring"), "colors"), name); n != nil && hexColor.MatchString(n.Value) {
			v.Colors[name] = strings.ToUpper(n.Value)
		}
	}
	return v
}

// open returns the file in use, preferring the local copy like Voice does.
func (f *voiceFile) open() (doc *yaml.Node, custom bool, err error) {
	doc, err = readYAML(f.local())
	if err == nil {
		return doc, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err // Never replace a local file we can't understand.
	}
	doc, err = readYAML(f.example())
	return doc, false, err
}

func (f *voiceFile) view() (*settingsView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.viewLocked()
}

func (f *voiceFile) viewLocked() (*settingsView, error) {
	doc, custom, err := f.open()
	if err != nil {
		return nil, err
	}
	base, err := readYAML(f.example())
	if err != nil {
		return nil, err
	}
	view := &settingsView{extract(doc), extract(base), limits, custom}
	// Older local files can omit whole sections, which Voice allows. Fill only
	// keys missing from a section that exists.
	for path, x := range view.Defaults.Values {
		section, _, _ := strings.Cut(path, ".")
		if _, ok := view.Values[path]; !ok && child(doc.Content[0], section) != nil {
			view.Values[path] = x
		}
	}
	return view, nil
}

func (v voiceValues) check() error {
	if len(v.Values)+len(v.Colors) == 0 {
		return errors.New("no settings to save")
	}
	for path, x := range v.Values {
		l, ok := limits[path]
		if !ok {
			return fmt.Errorf("unknown setting %q", path)
		}
		steps := x / l.Step
		if math.IsNaN(x) || x < l.Low || x > l.High || math.Abs(steps-math.Round(steps)) > 1e-6 {
			return fmt.Errorf("%s must be %g to %g in steps of %g", path, l.Low, l.High, l.Step)
		}
	}
	for name, color := range v.Colors {
		known := false
		for _, s := range ringStates {
			known = known || s == name
		}
		if !known || !hexColor.MatchString(color) {
			return fmt.Errorf("ring color %q needs a #RRGGBB value", name)
		}
	}
	return nil
}

func (f *voiceFile) save(v voiceValues) (*settingsView, error) {
	if err := v.check(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	doc, _, err := f.open()
	if err != nil {
		return nil, err
	}
	root := doc.Content[0]
	for path, x := range v.Values {
		section, key, _ := strings.Cut(path, ".")
		m := child(root, section)
		if m == nil || m.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("the Voice settings file has no %s section", section)
		}
		if limits[path].Step < 1 {
			setScalar(m, key, strconv.FormatFloat(x, 'f', 2, 64), "!!float", 0)
		} else {
			setScalar(m, key, strconv.Itoa(int(math.Round(x))), "!!int", 0)
		}
	}
	if len(v.Colors) > 0 {
		m := child(child(root, "ring"), "colors")
		if m == nil || m.Kind != yaml.MappingNode {
			return nil, errors.New("the Voice settings file has no ring colors")
		}
		for name, color := range v.Colors {
			setScalar(m, name, strings.ToUpper(color), "!!str", yaml.DoubleQuotedStyle)
		}
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	enc.Close()
	// Replace in one step so Voice never reads half a file.
	tmp, err := os.CreateTemp(f.dir, "voice.local.yaml.*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(out.Bytes())
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), f.local())
	}
	if err != nil {
		return nil, err
	}
	return f.viewLocked()
}
