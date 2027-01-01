package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestWhenAsked(t *testing.T) {
	for text, want := range map[string]string{
		"Turn off the lights when the timer is done.":             "Turn off the lights|timer|",
		"When the timer goes off, turn off the lights and the TV": "turn off the lights and the TV|timer|",
		"Turn off the lights and the TV when the timer is done":   "Turn off the lights and the TV|timer|",
		"Stop the music after the timer":                          "Stop the music|timer|",
		"When the pasta timer is done, show PASTA on the board":   "show PASTA on the board|timer|pasta",
		"When it's done turn the lights red":                      "turn the lights red|timer|it",
		"Turn the lights blue when the eggs are done":             "Turn the lights blue|timer|eggs",
		"Turn on the lights when the door opens":                  "Turn on the lights|door open|",
		"When I get home, turn on the lights and play some jazz":  "turn on the lights and play some jazz|door open|",
		"Tell me when somebody opens the front door":              "Tell me|door open|",
		"Pause when this song is over":                            "Pause|song|",
		"Pause the music after this song":                         "Pause the music|song|",
		"Turn the lights on when the music stops":                 "Turn the lights on|music off|",
		"Dim the lights when the TV turns on":                     "Dim the lights|tv on|",
		"Remind me to check the oven when the timer is done":      "Remind me to check the oven|timer|",
		"Remind me when the timer is done to check the oven":      "Remind me to check the oven|timer|",

		"What happens when the timer is done?":               "||",
		"How do I know when the door opens":                  "||",
		"When does the song end?":                            "||",
		"When the timer is done":                             "||",
		"Play When the Music's Over":                         "||",
		"Play When the Party's Over by Billie Eilish":        "||",
		"Turn off the lights when I say so":                  "||",
		"Set a timer for 5 minutes":                          "||",
		"My mom called when the timer was done":              "||",
		"Volume down and turn off the lights when it's done": "||",
		"Who won when the song was over":                     "||",
	} {
		do, e, _ := whenAsked(text)
		if got := do + "|" + e.kind + "|" + e.name; got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
	for text, want := range map[string]string{
		"Turn off the lights when the timer is done and set a timer for 5 minutes": "Turn off the lights when the timer is done|set a timer for 5 minutes",
		"Set a timer for 10 minutes and then turn off the lights":                  "Set a timer for 10 minutes|turn off the lights when it's done",
		"Set a timer for 10 minutes and when it's done turn off the TV":            "Set a timer for 10 minutes|when it's done turn off the TV",
		"Set a timer for 10 minutes and turn off the lights when it's done":        "Set a timer for 10 minutes|turn off the lights when it's done",
	} {
		one, two, _ := bothAsked(text)
		if got := one + "|" + two; got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}

func TestWhenItHappens(t *testing.T) {
	p := planPanel(nil)
	room := p.room
	lit := func() bool { return p.roomNow(context.Background()).Lights[0].On }
	second := func() { p.comeUp(time.Now()) }
	second()

	if x := say(t, p, "turn on the lights when the timer is done"); !strings.Contains(x.Answer, "isn't running") || len(p.plans.snapshot()) != 0 {
		t.Errorf("no timer = %q", x.Answer)
	}
	x := say(t, p, "turn on the lights when the timer is done and set a timer for 1 second")
	if !strings.Contains(x.Answer, "I'll turn on the lights when the 1 second timer is done.") || lit() {
		t.Errorf("timer = %q", x.Answer)
	}
	wait(t, "the lights after the timer", lit)
	p.timers.silence()

	// Cancelling the timer cancels what waited for it.
	say(t, p, "set a timer for 20 minutes and then turn off the lights")
	if got := only(t, p); got.When != "when the 20 minute timer is done" {
		t.Errorf("waits %q", got.When)
	}
	p.timers.remove(p.timers.snapshot()[0].ID)
	second()
	if len(p.plans.snapshot()) != 0 || !lit() {
		t.Error("the cancelled timer still counts")
	}

	// The door, which Core looks at every second.
	if x := say(t, p, "turn off the lights when the door opens"); x.Answer != "Okay, I'll turn off the lights when the door opens." {
		t.Errorf("door = %q", x.Answer)
	}
	if x := say(t, p, "what are my reminders?"); !strings.Contains(x.Answer, "When the door opens: turn off the lights") {
		t.Errorf("list = %q", x.Answer)
	}
	second()
	if !lit() {
		t.Error("the door hasn't opened")
	}
	room.setDoor(true)
	second()
	wait(t, "the lights after the door", func() bool { return !lit() })
	room.setDoor(false)
	say(t, p, "tell me when the door opens")
	second()
	room.setDoor(true)
	second()
	if got := only(t, p); got.Say != "The door opened." {
		t.Errorf("said %+v", got)
	}
	p.plans.silence()

	// Songs and "never mind".
	say(t, p, "play some jazz")
	say(t, p, "pause the music when this song is over")
	if x := say(t, p, "never mind"); x.Answer != "Okay, cancelled." || len(p.plans.snapshot()) != 0 {
		t.Errorf("never mind = %q", x.Answer)
	}
	say(t, p, "pause the music when this song is over")
	second()
	if !p.player.now().On {
		t.Error("the song isn't over")
	}
	p.player.press(context.Background(), "next")
	second()
	wait(t, "the pause", func() bool { return !p.player.now().On })
	if x := say(t, p, "unlock the front door when the TV turns on"); !strings.HasPrefix(x.Answer, "ERROR") || len(p.plans.snapshot()) != 0 {
		t.Errorf("unlock = %q", x.Answer)
	}
	say(t, p, "turn on the lights when the door closes")
	p.comeUp(time.Now().Add(mostWait + time.Minute))
	if len(p.plans.snapshot()) != 0 {
		t.Error("it waits forever")
	}
}
