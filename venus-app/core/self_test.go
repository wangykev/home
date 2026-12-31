package main

import (
	"context"
	"strings"
	"testing"
)

func TestAsksHearing(t *testing.T) {
	for text, want := range map[string]bool{"Are you listening to me all the time?": true, "Hey Venus, are you always listening?": true, "Are you recording this?": true,
		"Do you record everything?": true, "Can you hear me?": true, "Is my phone listening to me?": true, "What music should I listen to?": false,
		"Who holds the record for the 100 meters?": false, "I was listening to jazz": false, "Can you hear thunder from ten miles away?": false} {
		if got := asksHearing(text); got != want {
			t.Errorf("%q = %v", text, got)
		}
	}
}

func TestHonestAnswersAreNotSearched(t *testing.T) {
	asked := 0
	p := newPanel(panelConfig{lookups: newLive("key", ""), respond: func(context.Context, []message) (string, error) {
		asked++
		return "CANT: I don't have access to your calendar.", nil
	}})
	x := exchange{Question: "What's on my calendar today?"}
	if err := p.carryOut(context.Background(), &x); err != nil || x.Answer != "I don't have access to your calendar." || asked != 1 {
		t.Errorf("answer = %q, %v after %d", x.Answer, err, asked)
	}
}

func TestHomeIsNotSearched(t *testing.T) {
	for text, want := range map[string]bool{"Did anyone come through the door today?": true, "What temperature is it in my living room?": true, "Is anyone home?": true, "Is my door locked?": true, "Did I lock the front door?": true,
		"What's the best paint for my living room?": false, "Who came in first in the marathon?": false, "Who won the game last night?": false} {
		asked := 0
		p := newPanel(panelConfig{lookups: newLive("key", ""), respond: func(context.Context, []message) (string, error) {
			asked++
			return "SEARCH: " + text, nil
		}})
		p.lookups.searchURL = "http://127.0.0.1:1"
		x := exchange{Question: text}
		p.carryOut(context.Background(), &x)
		if (x.Answer == cantSee) != want {
			t.Errorf("%q = %q", text, x.Answer)
		}
	}
}

func TestTwoTimers(t *testing.T) {
	p := newPanel(panelConfig{})
	x := exchange{Question: "Set a 10 minute timer for pasta and a 3 minute timer for eggs"}
	if err := p.carryOut(context.Background(), &x); err != nil {
		t.Fatal(err)
	}
	if list := p.timers.snapshot(); len(list) != 2 || !strings.Contains(x.Answer, "pasta") || !strings.Contains(x.Answer, "eggs") {
		t.Errorf("answer = %q, timers = %v", x.Answer, list)
	}
	for _, text := range []string{"set a 20 minute pasta timer", "set a timer for 1 hour and 30 minutes", "what's a timer and how does a timer work"} {
		if got := timersAsked(text); got != nil {
			t.Errorf("%q = %v", text, got)
		}
	}
}

func TestUnstarred(t *testing.T) {
	for text, want := range map[string]string{"I like *Dune* and **Emma**.": "I like Dune and Emma.", "2 * 3 is 6, and 4 * 5 is 20": "2 * 3 is 6, and 4 * 5 is 20", "CALC: (2*30*4)": "CALC: (2*30*4)"} {
		if got := unstarred(text); got != want {
			t.Errorf("%q = %q", text, got)
		}
	}
}
