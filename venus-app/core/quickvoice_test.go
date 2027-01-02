package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// fakeVoice has two layers. Every float in a cache is its slice's number.
func fakeVoice(slices int) []byte {
	head := map[string]any{"__metadata__": map[string]string{"format": "pt"}}
	var body []byte
	put := func(name, kind string, shape []int, data []byte) {
		head[name] = map[string]any{"dtype": kind, "shape": shape, "data_offsets": []int{len(body), len(body) + len(data)}}
		body = append(body, data...)
	}
	for layer := range 2 {
		var cache []byte
		for range 2 {
			for s := range slices {
				for range 6 {
					cache = binary.LittleEndian.AppendUint32(cache, uint32(s))
				}
			}
		}
		put(fmt.Sprintf("layers.%d/cache", layer), "F32", []int{2, 1, slices, 2, 3}, cache)
		put(fmt.Sprintf("layers.%d/offset", layer), "I64", []int{1}, binary.LittleEndian.AppendUint64(nil, uint64(slices)))
		put(fmt.Sprintf("layers.%d/pad", layer), "I64", []int{1}, make([]byte, 8))
	}
	text, _ := json.Marshal(head)
	return append(append(binary.LittleEndian.AppendUint64(nil, uint64(len(text))), text...), body...)
}

func TestDropSlices(t *testing.T) {
	same, err := dropSlices(fakeVoice(60), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := dropSlices(fakeVoice(63), 3); err != nil || !bytes.Equal(got, same) {
		t.Errorf("63 less 3 isn't 60: %v", err)
	}
	good := fakeVoice(60)
	for name, bad := range map[string][]byte{"empty": nil, "cut short": good[:len(good)-100], "not a voice": bytes.Repeat([]byte("x"), 100), "too short": fakeVoice(fewestSlices + 2)} {
		if _, err := dropSlices(bad, 3); err == nil {
			t.Errorf("took one that is %s", name)
		}
	}
}

func TestQuickEve(t *testing.T) {
	folder := t.TempDir()
	models := filepath.Join(folder, "models")
	if quickEve(folder, models) != "" {
		t.Error("made a voice from nothing")
	}
	in := filepath.Join(models, "hub", "models--kyutai--pocket-tts-without-voice-cloning", "snapshots", "1", "languages", "english", "embeddings")
	os.MkdirAll(in, 0o755)
	file := filepath.Join(in, "eve.safetensors")
	os.WriteFile(file, []byte("damaged"), 0o644)
	if quickEve(folder, models) != "" {
		t.Error("used a damaged voice")
	}
	os.WriteFile(file, fakeVoice(63), 0o644)
	for range 2 { // Again over the last one.
		path := quickEve(folder, models)
		got, _ := os.ReadFile(path)
		if want, _ := dropSlices(fakeVoice(63), silentSlices); path == "" || !bytes.Equal(got, want) {
			t.Error("wrong file")
		}
	}
}
