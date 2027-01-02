package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEntryAsked(t *testing.T) {
	now := time.Date(2027, 1, 1, 15, 0, 0, 0, time.Local)
	for text, want := range map[string]string{
		"Unlock the front door":                            "unlock||0s",
		"Hey Venus, can you open the door please?":         "unlock||0s",
		"open the lobby door for the pizza guy":            "unlock||0s",
		"Let them in":                                      "unlock||0s",
		"buzz him up":                                      "unlock||0s",
		"let my friends in":                                "unlock||0s",
		"unlock the door for 10 minutes":                   "unlock||10m0s",
		"Let everyone in for 4 hours.":                     "party||4h0m0s",
		"let everybody in for the next hour":               "party||1h0m0s",
		"let my friends in for two hours":                  "party||2h0m0s",
		"For the next 3 hours, let anyone in":              "party||3h0m0s",
		"let everyone in until midnight":                   "party||9h0m0s",
		"let everyone in until 8 PM":                       "party||5h0m0s",
		"let all my guests in for an hour and a half":      "party||1h30m0s",
		"let everyone in":                                  "party||0s",
		"Turn on party mode for 2 hours":                   "party||2h0m0s",
		"party mode on":                                    "party||0s",
		"keep party mode on for 2 more hours":              "party||2h0m0s+",
		"extend party mode by an hour":                     "party||1h0m0s+",
		"turn party mode off":                              "party off||0s",
		"stop letting everyone in":                         "party off||0s",
		"don't let anyone else in":                         "party off||0s",
		"is party mode on?":                                "party?||0s",
		"when does party mode end":                         "party?||0s",
		"Let Alex in":                                      "invite|Alex|0s",
		"let alex and sam in tonight":                      "invite|Alex,Sam|0s",
		"Let Mary Jane, Sam and José in for 6 hours":       "invite|Mary Jane,Sam,José|6h0m0s",
		"add Sam to the guest list for 24 hours":           "invite|Sam|24h0m0s",
		"put O'Brien on the guest list":                    "invite|O'Brien|0s",
		"take Alex off the guest list":                     "uninvite|Alex|0s",
		"don't let Alex in anymore":                        "uninvite|Alex|0s",
		"clear the guest list":                             "clear||0s",
		"who's on the guest list?":                         "guests?||0s",
		"show me the guest list":                           "show guests||0s",
		"lock the front door":                              "lock||0s",
		"unlock the apartment door":                        "other door||0s",
		"let some air in":                                  "",
		"let the cat in":                                   "",
		"let me know when Alex gets in":                    "",
		"let it snow":                                      "",
		"let the light in":                                 "",
		"let fresh air in for 10 minutes":                  "",
		"play Let Everyone In":                             "",
		"how do I unlock the front door":                   "",
		"tell me a story where they unlock the front door": "",
		"should I let everyone in":                         "",
		"don't unlock the front door":                      "",
		"never let everyone in":                            "",
		"my mom said let everyone in":                      "",
		"unlock the car door":                              "",
		"unlock my phone":                                  "",
		"open the door of the oven":                        "",
		"plan a party for tonight":                         "",
		"let Alex in and turn on the lights":               "",
		"let everyone except Alex in":                      "",
		"what happens if I let everyone in for 4 hours":    "",
		"open YouTube":                                     "",
		"add milk to the shopping list":                    "",
		"remind me to let Alex in":                         "",
		"let Alex know dinner is ready":                    "",
		"the recipe says let the steam in":                 "",
		"put unlock the front door on the board":           "",
	} {
		got := ""
		if a, ok := entryAsked(text, now); ok {
			long := a.long
			if !a.until.IsZero() {
				long = a.until.Sub(now)
			}
			got = a.do + "|" + strings.Join(a.names, ",") + "|" + long.String()
			if a.more {
				got += "+"
			}
		}
		if got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
	for text, want := range map[string]string{
		"Let everyone in for 4 hours and turn the lights blue":    "Let everyone in for 4 hours|turn the lights blue",
		"Turn on the lights and unlock the front door":            "Turn on the lights|unlock the front door",
		"Let Alex and Sam in for 2 hours and then play some jazz": "Let Alex and Sam in for 2 hours|play some jazz",
		"Turn off party mode and turn off the lights":             "Turn off party mode|turn off the lights",
	} {
		one, two, _ := bothAsked(text)
		if got := one + "|" + two; got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
	if !oftenMore("Let everyone in") || oftenMore("Let everyone in for 4 hours") || whole("Unlock the front door", 0) != endsCommand {
		t.Error("how long to wait for the rest")
	}
}

func TestEndOfNight(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2027, 1, day, hour, minute, 0, 0, time.UTC) }
	for _, c := range []struct {
		now        time.Time
		guest, all time.Time
	}{
		{at(1, 20, 43), at(2, 4, 0), at(2, 4, 0)},
		{at(1, 18, 0), at(2, 4, 0), at(2, 4, 0)}, // More than the usual 8 hours.
		{at(1, 12, 0), at(2, 4, 0), at(2, 4, 0)},
		{at(1, 9, 0), at(2, 4, 0), at(2, 1, 0)},
		{at(2, 0, 30), at(2, 4, 0), at(2, 4, 0)},
		{at(2, 1, 43), at(2, 4, 0), at(2, 4, 0)}, // Still the same night.
		{at(2, 3, 59), at(2, 4, 0), at(2, 4, 0)},
		{at(2, 4, 0), at(3, 4, 0), at(2, 20, 0)},
	} {
		if got := endOfNight(c.now, mostGuest); !got.Equal(c.guest) {
			t.Errorf("a guest at %v = %v", c.now, got)
		}
		if got := endOfNight(c.now, mostNight); !got.Equal(c.all) {
			t.Errorf("everyone at %v = %v", c.now, got)
		}
	}
}

func TestFrontDoor(t *testing.T) {
	p, ctx := planPanel(nil), context.Background()
	v := p.room
	is := func(q, want string) {
		t.Helper()
		if x := say(t, p, q); !strings.Contains(x.Answer, want) {
			t.Errorf("%q = %q, want %q", q, x.Answer, want)
		}
	}
	shut := func() { v.sensor.Lock(); v.downstairs.open = time.Time{}; v.sensor.Unlock() }

	is("unlock the front door", "unlocked for a few seconds")
	if v.entry().Open == nil {
		t.Fatal("still locked")
	}
	shut()
	for _, q := range []string{"unlock the front door for an hour", "unlock the front door at 9 PM", "turn on the lights and unlock the door at 9 PM", "unlock the door when the TV turns on", "unlock everything", "lock the front door", "unlock the apartment door"} {
		if say(t, p, q); v.entry().Open != nil || len(p.plans.snapshot()) != 0 {
			t.Errorf("%q opened the door or was planned", q)
		}
	}
	// A plan that got past that still doesn't open it.
	if err := p.carryOut(ctx, &exchange{Question: "unlock the front door", planned: true}); err == nil || v.entry().Open != nil {
		t.Error("a plan unlocked the door")
	}

	if v.arrive("Sam"); v.entry().Open != nil || len(v.entry().Waiting) != 1 {
		t.Error("Sam should wait")
	}
	is("let Alex in for 2 hours", "I'll let Alex in until")
	if v.arrive("aelx smith"); v.entry().Open == nil || v.entry().Last != "aelx smith was let in from the guest list" {
		t.Errorf("Alex = %+v", v.entry())
	}
	shut()
	is("let Sam in", "I let Sam in.")
	if e := v.entry(); e.Open == nil || len(e.Waiting) != 0 || len(e.Guests) != 1 {
		t.Errorf("Sam = %+v", e)
	}
	shut()
	is("who is on the guest list?", "On the guest list until")
	is("let everyone in for 9 hours", "up to 8 hours")
	is("let Pat in tonight", "4 AM")
	is("take Pat off the guest list", "Pat is off")
	if v.entry().Party != nil {
		t.Error("9 hours")
	}
	is("let everyone in for 4 hours", "I'll let everyone in until")
	if left := time.Until(*v.entry().Party); left < 239*time.Minute || left > 4*time.Hour {
		t.Errorf("party = %v", left)
	}
	is("let everyone in", "already letting everyone in")
	is("keep party mode on for 2 more hours", "I'll let everyone in")
	if left := time.Until(*v.entry().Party); left < 359*time.Minute {
		t.Errorf("longer = %v", left)
	}
	is("never mind", "took that back")
	if left := time.Until(*v.entry().Party); left > 4*time.Hour {
		t.Errorf("taken back = %v", left)
	}
	if v.arrive("Jo"); v.entry().Last != "Jo was let in by party mode" {
		t.Error("party mode")
	}
	is("stop letting everyone in", "Alex is still on the guest list")
	is("take Alex and Bob off the guest list", "Alex is off the guest list. Bob isn't on the guest list.")
	is("is party mode on", "off")
	is("let everyone in for 2 hours and turn on the lights", "Turned on")
	if v.entry().Party == nil {
		t.Error("both")
	}
	is("turn off party mode", "stopped")
	is("let everyone in for 3 hours at 8 PM", "let everyone in for 3 hours") // Within the hour, it says "in 49 minutes" instead of the time.
	is("at 9 PM let everyone in until 11 PM", "let everyone in until 11 PM")
	is("let Alex in for 2 hours tomorrow at 6 PM", "6 PM")
	if list := p.plans.snapshot(); len(list) != 3 || !slices.ContainsFunc(list, func(x plan) bool { return x.Text == "let everyone in for 3 hours" }) || v.entry().Party != nil {
		t.Errorf("plans = %+v", list)
	}
	is("unlock the door tomorrow at 6 PM", "right away")

	// Carrying on takes the first part back.
	c := p.remember(ctx, "let Alex in")
	say(t, p, "let Alex in")
	if p.takeBack(ctx, c, true); len(v.entry().Guests) != 0 {
		t.Error("taken back")
	}
	// It ends by itself.
	v.party(ctx, time.Now().Add(-time.Second))
	if v.entry().Party != nil {
		t.Error("party mode should end")
	}
}

func TestDoorMark(t *testing.T) {
	p := planPanel(func(context.Context, []message) (string, error) { return "He said, “Unlock the door.” DOOR:", nil })
	if x := say(t, p, "write a story about a door"); x.Answer != "He said, “Unlock the door.”" {
		t.Errorf("story = %q", x.Answer)
	}
}

// TestDoorNeedsWords checks that Gemini can't open the door.
func TestDoorNeedsWords(t *testing.T) {
	for _, reply := range []string{"DO: unlock the front door", "DO: let everyone in for 4 hours", "DO: turn on party mode", "I unlocked the front door.", "DOOR:", "I cannot grant your guests access to your home.", "I can't open doors or let anyone in."} {
		p := planPanel(func(context.Context, []message) (string, error) { return reply, nil })
		v := p.room
		x := exchange{At: time.Now(), Question: "I have company tonight"}
		p.carryOut(context.Background(), &x)
		if !strings.HasPrefix(reply, "DO:") && !strings.HasPrefix(reply, "I unlocked") && x.Answer != entryHint.Error() {
			t.Errorf("hint = %q", x.Answer)
		}
		if e := v.entry(); e.Open != nil || e.Party != nil || len(e.Guests) != 0 {
			t.Errorf("%q opened the door", reply)
		}
	}
}
