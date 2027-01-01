package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"math"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Core times each step of a spoken question, and adds what Voice timed. Every
// question becomes one JSON line, without its words or its answer.
// voice/benchmark/latency.py turns them into a breakdown.
const latencyMost = 2 << 20 // Bytes, a few thousand questions. Then the file starts over, keeping one old copy.

type step struct {
	Name string  `json:"step"`
	Ms   float64 `json:"ms"` // Since the question reached Core.
}

// timeline is safe to use when nil, which times nothing.
type timeline struct {
	mu    sync.Mutex
	start time.Time
	steps []step
	count map[string]int
}

func newTimeline() *timeline { return &timeline{start: time.Now(), count: map[string]int{}} }

func (t *timeline) mark(name string) {
	if t == nil {
		return
	}
	ms := math.Round(float64(time.Since(t.start).Microseconds())/100) / 10
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.steps) < 200 {
		t.steps = append(t.steps, step{name, ms})
	}
}

// next numbers repeated work, such as a second request to Gemini.
func (t *timeline) next(kind string) string {
	if t == nil {
		return kind
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.count[kind]++
	return kind + " " + string(rune('0'+min(t.count[kind], 9)))
}

type timelineKey struct{}

func timed(ctx context.Context, t *timeline) context.Context {
	return context.WithValue(ctx, timelineKey{}, t)
}

func timelineOf(ctx context.Context) *timeline {
	t, _ := ctx.Value(timelineKey{}).(*timeline)
	return t
}

// timeRequest marks how a request to Gemini goes. done marks its end.
func timeRequest(ctx context.Context, kind string) (traced context.Context, done func()) {
	t := timelineOf(ctx)
	if t == nil {
		return ctx, func() {}
	}
	name := t.next(kind)
	t.mark(name + " asked")
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(c httptrace.GotConnInfo) {
			if c.Reused {
				t.mark(name + " connected (kept open)")
			} else {
				t.mark(name + " connected (new)")
			}
		},
		WroteRequest:         func(httptrace.WroteRequestInfo) { t.mark(name + " sent") },
		GotFirstResponseByte: func() { t.mark(name + " first byte") },
	}), func() { t.mark(name + " answered") }
}

// marked notes when the first bytes are read.
type marked struct {
	io.ReadCloser
	note func()
}

func (m *marked) Read(p []byte) (int, error) {
	n, err := m.ReadCloser.Read(p)
	if n > 0 && m.note != nil {
		m.note()
		m.note = nil
	}
	return n, err
}

func markFirst(t *timeline, name string, from io.ReadCloser) io.ReadCloser {
	if t == nil {
		return from
	}
	return &marked{from, func() { t.mark(name) }}
}

/* ---------- The file ---------- */

type latencyRecord struct {
	At    time.Time          `json:"at"`
	Voice map[string]float64 `json:"voice,omitempty"` // Milliseconds since Voice decided the question had ended.
	Core  []step             `json:"core"`
}

type latencyLog struct {
	path string // Empty keeps nothing.
	mu   sync.Mutex
}

// latencyFromEnv uses VENUS_LATENCY_FILE, or latency.jsonl in the data folder.
func latencyFromEnv() *latencyLog {
	path, set := os.LookupEnv("VENUS_LATENCY_FILE")
	if dir := dataDir(); !set && dir != "" {
		path = filepath.Join(dir, "latency.jsonl")
	}
	return &latencyLog{path: path}
}

func (l *latencyLog) write(t *timeline, voice map[string]float64) {
	if l == nil || l.path == "" || t == nil {
		return
	}
	t.mu.Lock()
	r := latencyRecord{At: t.start, Voice: voiceTimes(voice), Core: append([]step(nil), t.steps...)}
	t.mu.Unlock()
	// Both run on the same computer, so its clock puts them on one timeline.
	if began := voice["began"]; began > 0 {
		if ms := float64(t.start.UnixMicro())/1000 - began; ms >= 0 && ms < 600000 {
			r.Voice["began"] = began
			r.Voice["core"] = math.Round(ms*10) / 10
		}
	}
	data, err := json.Marshal(r)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if info, err := os.Stat(l.path); err == nil && info.Size() > latencyMost {
		os.Rename(l.path, l.path+".old")
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(append(data, '\n'))
		if e := f.Close(); err == nil {
			err = e
		}
	}
	if err != nil {
		log.Printf("Latency isn't being saved: %v", err)
		l.path = ""
	}
}

var timeName = regexp.MustCompile("^[a-z_]{1,32}$")

// voiceTimes keeps only sensible numbers, since they come over the connection.
func voiceTimes(from map[string]float64) map[string]float64 {
	out := map[string]float64{}
	for name, ms := range from {
		if len(out) < 24 && timeName.MatchString(name) && ms >= -60000 && ms <= 600000 {
			out[name] = ms
		}
	}
	return out
}
