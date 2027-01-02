package main

import (
	"context"
	"math/rand"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The same cases as door/visitor/test/wall.test.js.
func TestWelcomeText(t *testing.T) {
	for typed, want := range map[string]string{
		"Alex":                              "WELCOME ALEX",
		"Jennifer":                          "WELCOME JENNIFER",
		"Alexandra":                         "WELCOME/ALEXANDRA",
		"Alex Smith":                        "WELCOME/ALEX SMITH",
		"Christopher Montgomery":            "WELCOME/CHRISTOPHER/MONTGOMERY",
		"Maria Fernanda Gonzalez Rodriguez": "WELCOME/MARIA RODRIGUEZ",
		"Wolfeschlegelsteinhausen":          "WELCOME/WOLFESCHLEGELST.",
		"Al & Jo":                           "WELCOME AL & JO",
		"alex and sam":                      "WELCOME/ALEX & SAM",
		"Alex|Sam|alex":                     "WELCOME/ALEX & SAM",
		"Alex, Sam, Jordan":                 "WELCOME/ALEX, SAM/& JORDAN",
		"Christopher Montgomery & Alexandra Papadopoulos": "WELCOME/CHRISTOPHER/& ALEXANDRA",
		"Dr. Jane Montgomery, The Papadopouloses":         "WELCOME/JANE/& PAPADOPOULOSES",
		"Jane, Wolfeschlegelsteinhausen":                  "WELCOME/JANE/& WOLFESCHLEGEL.",
		"Alex, Sam, Jordan, Taylor, Morgan, Casey":        "WELCOME/ALEX, SAM,/JORDAN & 3 MORE",
		"Christopher, Alexandra, Maximilian":              "WELCOME/CHRISTOPHER/& 2 MORE",
		"José O’Brien-Søren":                              "WELCOME/JOSE/O'BRIEN-SOREN",
		"李雷":                                              "WELCOME!",
		"李雷, Sam":                                         "WELCOME SAM",
	} {
		if got := strings.ReplaceAll(welcomeText(strings.Split(typed, "|")), "\n", "/"); got != want {
			t.Errorf("%q = %q, want %q", typed, got, want)
		}
	}
	bits := []string{"Al", "Christopher", "Wolfeschlegelsteinhausen", "Mary Jane", "é", "李", "O'", "-", "The", "Dr. "}
	joins := []string{" ", ", ", " & ", ""}
	r, fine := rand.New(rand.NewSource(7)), regexp.MustCompile(`^[A-Z0-9 '.,&!-]{1,16}$`)
	for range 20000 {
		s := ""
		for n := 1 + r.Intn(12); n > 0; n-- {
			s += bits[r.Intn(len(bits))] + joins[r.Intn(len(joins))]
		}
		rows := strings.Split(welcomeText([]string{s}), "\n")
		for _, row := range rows {
			if len(rows) > boardRows || !fine.MatchString(row) {
				t.Fatalf("%q = %q", s, rows)
			}
		}
	}
}

func TestWelcome(t *testing.T) {
	p, ctx := planPanel(nil), context.Background()
	v := p.room
	shows := func(want string) {
		t.Helper()
		p.notice()
		now, _ := p.wall.now(ctx)
		if got := strings.Join(strings.Fields(now.Text), " "); got != want {
			t.Errorf("board = %q, want %q", got, want)
		}
	}
	p.wall.message(ctx, "DINNER AT 7", 0)
	p.notice()
	later := time.Now().Add(time.Hour)
	shut := func() { v.setDoor(false); p.notice() }

	v.setDoor(true) // A resident comes home.
	shows("DINNER AT 7")
	shut()
	v.arrive("Bo") // Waits, so isn't welcomed.
	v.setDoor(true)
	shows("DINNER AT 7")
	shut()

	v.invite(ctx, []guest{{"Alex", later}})
	v.arrive("Alex")
	shows("DINNER AT 7") // Still on the stairs.
	v.setDoor(true)
	shows("WELCOME ALEX")
	say(t, p, "let Bo in") // While the door is open.
	shows("WELCOME ALEX & BO")
	shut()
	shows("WELCOME ALEX & BO")

	// After the door closes, only new people. Nobody is welcomed twice.
	say(t, p, "let everyone in for 2 hours")
	v.arrive("Jax")
	v.setDoor(true)
	shows("WELCOME JAX")
	shut()
	p.wall.stop(ctx)
	v.setDoor(true)
	shows("")
	shut()
	time.Sleep(20 * time.Millisecond) // Windows' clock is coarse.

	// The door can open and close within a second.
	v.arrive("Kim")
	v.setDoor(true)
	v.setDoor(false)
	shows("WELCOME KIM")
	p.wall.stop(ctx)

	// Ten minutes later is too late.
	v.arrive("Lee")
	v.downstairs.arrived[0].Until = time.Now().Add(-time.Second)
	v.setDoor(true)
	shows("")

	// It isn't Venus's message, so Venus doesn't take it down.
	shut()
	v.arrive("Max")
	v.setDoor(true)
	shows("WELCOME MAX")
	if x := say(t, p, "take that down"); !strings.Contains(x.Answer, "no message of mine") {
		t.Errorf("take down = %q", x.Answer)
	}
	if x := say(t, p, "what's on the board?"); !strings.Contains(x.Answer, "WELCOME MAX") {
		t.Errorf("read = %q", x.Answer)
	}
}
