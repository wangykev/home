package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLatencyRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "latency.jsonl")
	l := &latencyLog{path: path}
	clock := newTimeline()
	ctx := timed(context.Background(), clock)
	_, done := timeRequest(ctx, "gemini")
	done()
	_, done = timeRequest(ctx, "gemini")
	done()
	began := float64(clock.start.Add(-500*time.Millisecond).UnixMicro()) / 1000
	l.write(clock, map[string]float64{"word": 1234.5, "began": began, "Bad name": 1, "huge": 1e12})
	l.write(nil, nil) // Nothing was asked.
	data, err := os.ReadFile(path)
	if err != nil || strings.Count(string(data), "\n") != 1 {
		t.Fatalf("%q, %v", data, err)
	}
	var r latencyRecord
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	if r.Voice["word"] != 1234.5 || r.Voice["core"] < 499 || r.Voice["core"] > 501 || r.Voice["began"] != began || len(r.Voice) != 3 {
		t.Errorf("voice: %v", r.Voice)
	}
	if len(r.Core) != 4 || r.Core[0].Name != "gemini 1 asked" || r.Core[3].Name != "gemini 2 answered" {
		t.Errorf("core: %v", r.Core)
	}
}

func TestLatencyFileStaysSmall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "latency.jsonl")
	if err := os.WriteFile(path, make([]byte, latencyMost+1), 0o600); err != nil {
		t.Fatal(err)
	}
	(&latencyLog{path: path}).write(newTimeline(), nil)
	if info, err := os.Stat(path); err != nil || info.Size() > 1000 {
		t.Errorf("still large: %v", err)
	}
}

func TestNothingToTime(t *testing.T) {
	var none *latencyLog
	none.write(newTimeline(), nil)
	timelineOf(context.Background()).mark("nothing")
	_, done := timeRequest(context.Background(), "gemini")
	done()
}
