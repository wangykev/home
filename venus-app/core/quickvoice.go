package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Pocket TTS continues a recording of the voice, stored as 80 ms slices. Eve's
// ends in silence, so she began every phrase with about 0.45 seconds more of it.
// Without the last three slices it's 0.25. With four or more gone she sometimes
// lost her first word.
const (
	silentSlices = 3
	fewestSlices = 50 // Anything shorter isn't the recording this was measured on.
	quickAddr    = "127.0.0.1:18116"
)

// quickEve makes that shorter copy of Eve in folder, and returns its path, or ""
// when Eve isn't there as expected.
func quickEve(folder, models string) string {
	found, _ := filepath.Glob(filepath.Join(models, "hub", "models--kyutai--pocket-tts*", "snapshots", "*", "languages", "english", "embeddings", "eve.safetensors"))
	if len(found) == 0 {
		return ""
	}
	path, err := filepath.Abs(filepath.Join(folder, "eve-quick.safetensors"))
	if err != nil {
		return ""
	}
	whole, err := os.ReadFile(found[0])
	if err == nil {
		whole, err = dropSlices(whole, silentSlices)
	}
	if err == nil {
		err = os.WriteFile(path+".new", whole, 0o644)
	}
	if err == nil {
		err = os.Rename(path+".new", path)
	}
	if err != nil {
		log.Printf("Eve starts a little later, because her voice couldn't be shortened: %v", err)
		return ""
	}
	return path
}

var strangeVoice = errors.New("unexpected voice file")

// dropSlices takes the last n time slices off a safetensors voice. Each layer
// has a cache of floats with shape [2, 1, slices, heads, width] and an offset
// that counts the slices.
func dropSlices(file []byte, n int) ([]byte, error) {
	type tensor struct {
		Kind  string `json:"dtype"`
		Shape []int  `json:"shape"`
		Span  [2]int `json:"data_offsets"`
	}
	if len(file) < 8 {
		return nil, strangeVoice
	}
	size := binary.LittleEndian.Uint64(file)
	if size > uint64(len(file)-8) {
		return nil, strangeVoice
	}
	data := file[8+size:]
	var parts map[string]json.RawMessage
	if json.Unmarshal(file[8:8+size], &parts) != nil {
		return nil, strangeVoice
	}
	delete(parts, "__metadata__")
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	slices.Sort(names)
	head := map[string]tensor{}
	var body []byte
	caches, offsets := 0, 0
	for _, name := range names {
		var t tensor
		if json.Unmarshal(parts[name], &t) != nil || t.Span[0] < 0 || t.Span[1] < t.Span[0] || t.Span[1] > len(data) {
			return nil, strangeVoice
		}
		from := len(body)
		part := data[t.Span[0]:t.Span[1]]
		switch {
		case strings.HasSuffix(name, "/cache"):
			if t.Kind != "F32" || len(t.Shape) != 5 || t.Shape[0] != 2 || t.Shape[1] != 1 || t.Shape[2] < fewestSlices+n ||
				t.Shape[3] < 1 || t.Shape[4] < 1 || len(part) != 8*t.Shape[2]*t.Shape[3]*t.Shape[4] {
				return nil, strangeVoice
			}
			half, cut := len(part)/2, 4*n*t.Shape[3]*t.Shape[4]
			body = append(append(body, part[:half-cut]...), part[half:len(part)-cut]...)
			t.Shape[2] -= n
			caches++
		case strings.HasSuffix(name, "/offset"):
			if t.Kind != "I64" || len(part) != 8 || binary.LittleEndian.Uint64(part) < uint64(fewestSlices+n) {
				return nil, strangeVoice
			}
			body = binary.LittleEndian.AppendUint64(body, binary.LittleEndian.Uint64(part)-uint64(n))
			offsets++
		default:
			body = append(body, part...)
		}
		t.Span = [2]int{from, len(body)}
		head[name] = t
	}
	if caches == 0 || caches != offsets {
		return nil, strangeVoice
	}
	text, err := json.Marshal(head)
	if err != nil {
		return nil, err
	}
	for len(text)%8 != 0 {
		text = append(text, ' ')
	}
	out := binary.LittleEndian.AppendUint64(nil, uint64(len(text)))
	return append(append(out, text...), body...), nil
}
