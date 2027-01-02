package main

import (
	"context"
	"errors"
	"testing"
)

func TestMend(t *testing.T) {
	asked := ""
	reply := func(s string, err error) *panel {
		asked = ""
		return &panel{panelConfig: panelConfig{respond: func(_ context.Context, m []message) (string, error) { asked = "yes"; return s, err }}}
	}
	for _, c := range []struct{ said, want string }{ // Without Gemini.
		{"Set a timer for 10, no, 15 minutes.", "Set a timer for 15 minutes."},
		{"Set a timer for 10 minutes. No, 15 minutes.", "Set a timer for 15 minutes."},
		{"Set a timer for ten minutes, actually make it twelve.", "Set a timer for twelve minutes."},
		{"Set a timer for 5 minutes, sorry, 2 hours.", "Set a timer for 2 hours."},
		{"Set a timer for ten. Uh, no, twelve... no, twenty minutes.", "Set a timer for twenty minutes."},
		{"Remind me at 9, no, 10 to call mom.", "Remind me at 10 to call mom."},
		{"Set the volume to 30, I mean 50.", "Set the volume to 50."},
		{"Can you uh set a timer for, um, 3 minutes?", "Can you set a timer for 3 minutes?"},
		{"Set a timer for 1 minute, uh, 30 seconds.", "Set a timer for 1 minute 30 seconds."},
		{"Set a timer for 1 hour and 30 minutes.", "Set a timer for 1 hour and 30 minutes."},
		{"Play Sorry by Justin Bieber.", "Play Sorry by Justin Bieber."},
		{"Is there no milk?", "Is there no milk?"},
		{"What does actually mean?", "What does actually mean?"},
		{"No, turn them off.", "No, turn them off."},
		{"um", "um"},
	} {
		p := reply("WRONG", nil)
		if got := p.mend(context.Background(), c.said, false); got != c.want || asked != "" {
			t.Errorf("%q became %q, asked %q", c.said, got, asked)
		}
	}
	for _, said := range []string{"Turn on the TV, I mean the lights.", "Turn the lights blue. No wait, red.", "Turn off the lights. Actually, turn them on.", "Call mom, sorry, dad."} {
		if got := reply("“Mended.”", nil).mend(context.Background(), said, false); got != "Mended." {
			t.Errorf("%q became %q", said, got)
		}
		if got := reply("", errors.New("down")).mend(context.Background(), said, false); got != said {
			t.Errorf("without Gemini, %q became %q", said, got)
		}
	}
	if got := reply("Dim the lights.", nil).mend(context.Background(), "bailout money. Dim the lights. There has been", true); got != "Dim the lights." {
		t.Errorf("TV talk stayed: %q", got)
	}
}
