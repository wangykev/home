package main

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// hostStats reads what Linux exposes without extra permissions. Fields stay
// nil elsewhere, and the panel leaves them out.
type hostStats struct {
	Uptime    int64    `json:"uptime_s"` // Core, not the computer
	TempC     *float64 `json:"temp_c,omitempty"`
	Load      *float64 `json:"load,omitempty"`
	MemUsed   *int64   `json:"mem_used_mb,omitempty"`
	MemTotal  *int64   `json:"mem_total_mb,omitempty"`
	StartedAt string   `json:"started_at"`
}

var started = time.Now()

func readHost() hostStats {
	s := hostStats{Uptime: int64(time.Since(started).Seconds()), StartedAt: started.Format(time.RFC3339)}
	if b, err := os.ReadFile("/sys/class/thermal/thermal_zone0/temp"); err == nil {
		s.TempC = parseTemp(string(b))
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		s.Load = parseLoad(string(b))
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		s.MemUsed, s.MemTotal = parseMemory(string(b))
	}
	return s
}

func parseTemp(text string) *float64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil {
		return nil
	}
	n /= 1000
	return &n
}

func parseLoad(text string) *float64 {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil
	}
	n, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return nil
	}
	return &n
}

func parseMemory(text string) (used, total *int64) {
	kb := map[string]int64{}
	for _, row := range strings.Split(text, "\n") {
		if f := strings.Fields(row); len(f) >= 2 {
			if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				kb[f[0]] = n
			}
		}
	}
	all, free := kb["MemTotal:"], kb["MemAvailable:"]
	if all == 0 || free == 0 {
		return nil, nil
	}
	u, t := (all-free)/1024, all/1024
	return &u, &t
}
