package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The lobby door knows which resident let themselves in, by NFC tag, phone
// button or arriving phone. Its page lists each time (door/README.md). After that,
// the next time the apartment door opens is taken to be them. Reading the page
// can't open anything.

const (
	lobbyWindow = 10 * time.Minute // From the lobby to the apartment, as for guests.
	lobbyPause  = 5 * time.Second  // Between looks, while something waits for somebody.
)

var lobbyDown = errors.New("the lobby door can't be reached")

// lobby says who was let in downstairs.
type lobby interface {
	look()                       // Checks again soon, in the background.
	check(context.Context) error // Checks now.
	entered(who string) time.Time
}

type entries struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (e *entries) add(who string, at time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.last == nil {
		e.last = map[string]time.Time{}
	}
	if at.After(e.last[who].Add(2 * time.Second)) { // The page only has whole seconds.
		e.last[who] = at
	}
}

func (e *entries) entered(who string) time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.last[who]
}

// lobbyPage reads the log page of the ESP32 at the lobby door.
type lobbyPage struct {
	entries
	url    string
	client *http.Client

	busy   sync.Mutex
	looked time.Time
	down   bool
}

func lobbyFromEnv() lobby {
	base := strings.TrimRight(os.Getenv("VENUS_DOOR_URL"), "/")
	if base == "" {
		return nil
	}
	if u, err := url.Parse(base); err != nil || u.Scheme != "http" || u.Host == "" || u.Path != "" {
		log.Print("VENUS_DOOR_URL must look like http://10.0.0.50. Venus can't tell who comes in.")
		return nil
	}
	return newLobbyPage(base)
}

func newLobbyPage(base string) *lobbyPage {
	return &lobbyPage{url: base + "/status", client: &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}}
}

func (l *lobbyPage) look() {
	if !l.busy.TryLock() {
		return
	}
	if time.Since(l.looked) < lobbyPause {
		l.busy.Unlock()
		return
	}
	go func() {
		defer l.busy.Unlock()
		l.read(context.Background())
	}()
}

func (l *lobbyPage) check(ctx context.Context) error {
	l.busy.Lock()
	defer l.busy.Unlock()
	return l.read(ctx)
}

func (l *lobbyPage) read(ctx context.Context) error {
	l.looked = time.Now()
	err := l.fetch(ctx)
	if down := err != nil; down != l.down {
		if l.down = down; down {
			log.Print("The lobby door's page can't be read, so Venus can't tell who comes in.")
		} else {
			log.Print("The lobby door's page can be read again.")
		}
	}
	return err
}

func (l *lobbyPage) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.url, nil)
	if err != nil {
		return lobbyDown
	}
	res, err := l.client.Do(req)
	if err != nil {
		return lobbyDown
	}
	defer res.Body.Close()
	page, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	now := time.Now()
	if err != nil || res.StatusCode != http.StatusOK {
		return lobbyDown
	}
	ages, ok := lobbyAges(string(page))
	if !ok {
		return lobbyDown
	}
	for who, age := range ages {
		l.add(who, now.Add(-age))
	}
	return nil
}

var (
	lobbyUp   = regexp.MustCompile(`<td>Up Time:</td><td>(\d+):(\d+):(\d+):(\d+)</td>`)
	lobbyOpen = regexp.MustCompile(`<tr><td>\d+</td><td>(\d+):(\d+):(\d+):(\d+)</td><td>[^<]*</td><td>[^<]*</td><td>\[door\] OPEN \((?:remote|web|auto)/([^)<]+)\)`)
)

// lobbyAges is how long ago each person was last let in. It counts in the
// device's own running time, because its clock can be wrong. The Home app gives no name.
func lobbyAges(page string) (map[string]time.Duration, bool) {
	up := func(m []string) time.Duration {
		total := 0
		for i, unit := range []int{86400, 3600, 60, 1} {
			n, _ := strconv.Atoi(m[i+1])
			total += n * unit
		}
		return time.Duration(total) * time.Second
	}
	m := lobbyUp.FindStringSubmatch(page)
	if m == nil {
		return nil, false
	}
	now, out := up(m), map[string]time.Duration{}
	for _, m := range lobbyOpen.FindAllStringSubmatch(page, -1) {
		age := max(now-up(m), 0)
		if old, seen := out[m[5]]; age <= lobbyWindow && (!seen || age < old) {
			out[m[5]] = age
		}
	}
	return out, true
}

/* ---------- Residents ---------- */

// residents are the names the lobby door uses.
var residents = []string{"Kevin", "Derek", "Jace", "Jaehyun"}

// resident is the one a name that was heard means, or "". Whisper also writes
// "Derrick" and "Jay Hyun".
func resident(heard string) string {
	heard = strings.ReplaceAll(strings.ToLower(heard), " ", "")
	for _, r := range residents {
		name, most := strings.ToLower(r), 3
		if len(name) < 5 {
			most = 1
		}
		if strings.HasPrefix(heard, name[:2]) && bones(heard) == bones(name) && edits(heard, name) <= most {
			return r
		}
	}
	return ""
}

var boneSounds = strings.NewReplacer("ck", "k", "ce", "s", "ci", "s", "c", "k", "a", "", "e", "", "i", "", "o", "", "u", "", "y", "")

// bones is how a name sounds without its vowels.
func bones(name string) string {
	return string(slices.Compact([]byte(boneSounds.Replace(name))))
}

// edits counts the letters to add, drop or change to get from a to b.
func edits(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		corner := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			corner, row[j] = row[j], min(row[j]+1, row[j-1]+1, corner+cost)
		}
	}
	return row[len(b)]
}

// cameIn is whether the resident x waits for was let in downstairs since it was
// asked, and recently.
func (p *panel) cameIn(x plan) bool {
	at := p.lobby.entered(x.Who)
	return !at.Before(x.Since) && time.Since(at) <= lobbyWindow
}

/* ---------- The pretend lobby ---------- */

func (v *virtualHome) look()                        {}
func (v *virtualHome) check(context.Context) error  { return nil }
func (v *virtualHome) entered(who string) time.Time { return v.lobby.entered(who) }
func (v *virtualHome) letIn(who string) (ok bool) {
	for _, r := range residents {
		if r == who {
			v.lobby.add(who, time.Now())
			return true
		}
	}
	return false
}

func lobbyPlan(what, who string) string {
	return fmt.Sprintf("Okay, I'll %s when the apartment door opens, once %s has been let in downstairs.", what, who)
}
