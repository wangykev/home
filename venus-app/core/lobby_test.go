package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// espPage is the page HomeSpan writes, newest line first.
func espPage(up string, lines ...string) string {
	page := "<html><body><table><tr><td>Up Time:</td><td>" + up + "</td></tr></table><table>"
	for i, l := range lines {
		at, said, _ := strings.Cut(l, " ")
		page += fmt.Sprintf("<tr><td>%d</td><td>%s</td><td>Fri Jan  1 12:00:00 2027</td><td>10.0.0.9</td><td>%s</td></tr>\n", len(lines)-i, at, said)
	}
	return page + "</table></body></html>"
}

func TestLobbyAges(t *testing.T) {
	got, ok := lobbyAges(espPage("1:00:10:30",
		"1:00:10:00 [door] OPEN (remote/Derek)  holding 4000ms  uptime 87000s",
		"1:00:09:30 [door] OPEN (homekit)  holding 4000ms  uptime 86970s",
		"1:00:09:00 [door] OPEN (web/Kevin)  holding 4000ms  uptime 86940s",
		"1:00:08:00 [door] refused (remote/Jaehyun)",
		"1:00:02:00 [door] OPEN (auto/Derek)  holding 4000ms  uptime 86520s",
		"0:23:59:00 [door] OPEN (remote/Jace)  holding 4000ms  uptime 86340s"))
	if !ok || len(got) != 2 || got["Derek"] != 30*time.Second || got["Kevin"] != 90*time.Second {
		t.Errorf("%v, %v", got, ok)
	}
	if _, ok := lobbyAges("<html>A router's page</html>"); ok {
		t.Error("read another page")
	}
}

func TestResident(t *testing.T) {
	for heard, want := range map[string]string{"Derek": "Derek", "derrick": "Derek", "Derreck": "Derek", "Kevin": "Kevin", "Jace": "Jace", "jase": "Jace", "Jay Hyun": "Jaehyun",
		"them": "", "my mom": "", "Dirk": "", "Jack": "", "Jason": "", "Drake": "", "Calvin": "", "": ""} {
		if got := resident(heard); got != want {
			t.Errorf("%q = %q, want %q", heard, got, want)
		}
	}
}

func TestLobbyPage(t *testing.T) {
	page, status := "", 200
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/status" {
			t.Errorf("asked %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		io.WriteString(w, page)
	}))
	l := newLobbyPage(s.URL)
	p := planPanel(nil)
	p.lobby = l
	derek := func(at string) string { return at + " [door] OPEN (remote/Derek)  holding 4000ms" }
	look := func(up string, lines ...string) {
		t.Helper()
		page = espPage(up, lines...)
		if err := l.check(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	open := func() bool {
		p.room.setDoor(false)
		p.comeUp(time.Now())
		p.room.setDoor(true)
		p.comeUp(time.Now())
		time.Sleep(30 * time.Millisecond)
		return len(p.plans.snapshot()) == 0 // It did it.
	}

	// He also came in before this was asked.
	page = espPage("0:01:00:00", derek("0:00:58:00"))
	if x := say(t, p, "When Derrick gets home, turn on the lights"); x.Answer != lobbyPlan("turn on the lights", "Derek") {
		t.Errorf("confirmed %q", x.Answer)
	}
	if open() {
		t.Error("counted an earlier time")
	}
	look("0:01:00:01", derek("0:00:58:00")) // The same one, a second off.
	if open() {
		t.Error("counted the earlier time again")
	}
	look("0:00:00:20") // It restarted.
	if open() {
		t.Error("counted a restart")
	}
	time.Sleep(10 * time.Millisecond)
	look("0:00:01:00", derek("0:00:01:00"))
	if !open() {
		t.Error("missed Derek")
	}

	status = 500
	if l.check(context.Background()) == nil {
		t.Error("an error page is fine")
	}
	s.Close()
	p = planPanel(nil)
	p.lobby = l
	if x := say(t, p, "When Derek gets home, turn on the lights"); !strings.Contains(x.Answer, "next time the door opens. The lobby door can't be reached") {
		t.Errorf("unreachable = %q", x.Answer)
	}
	p.comeUp(time.Now())
	if !open() {
		t.Error("the next time didn't count")
	}
}

func TestLobbyAddress(t *testing.T) {
	for url, want := range map[string]bool{"": false, "http://10.0.0.50": true, "http://10.0.0.50/": true, "10.0.0.50": false, "https://10.0.0.50": false, "http://10.0.0.50/open": false} {
		t.Setenv("VENUS_DOOR_URL", url)
		if got := lobbyFromEnv() != nil; got != want {
			t.Errorf("%q = %v", url, got)
		}
	}
}
