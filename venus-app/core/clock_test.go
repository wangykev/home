package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestTellTime(t *testing.T) {
	now := time.Date(2026, 12, 31, 0, 11, 0, 0, time.UTC)
	const clock, day = "It's 12:11 AM.", "It's Thursday, December 31."
	for text, want := range map[string]string{
		"What time is it?": clock, "Hey Venus, what time is it right now?": clock, "What’s the time?": clock, "Can you tell me the time, please?": clock, "Do you know what time it is?": clock, "the time": clock,
		"What is the date today?": day, "What's today's date?": day, "What day is it?": day, "What day is it today?": day, "What day of the week is it?": day, "Tell me what day it is": day, "What's the date?": day,
		"What's the date and time?": "It's 12:11 AM on Thursday, December 31.", "What day is tomorrow?": "Tomorrow is Friday, January 1.", "What year is it?": "It's 2026.",
		"What time is it in Tokyo?": "", "What time is it there?": "", "What time is the game?": "", "What's the date of Easter?": "", "What day is Christmas?": "", "What time is it on Mars": "", "What is the time limit in chess?": "",
		"Show the time on the board": "", "What's today's weather?": "", "What day is it in Sydney?": "", "Do you have time?": "", "What year is it from?": "", "Is it time to go?": "", "": "",
	} {
		if got := tellTime(text, now); got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}

func TestTimeNeedsNoGemini(t *testing.T) {
	asked := 0
	p := newPanel(panelConfig{lookups: newLive("key", ""), respond: func(context.Context, []message) (string, error) {
		asked++
		return "SEARCH: date today", nil
	}})
	for _, q := range []string{"What time is it?", "What is the date today?"} {
		x := exchange{Question: q}
		if err := p.carryOut(context.Background(), &x); err != nil || !strings.HasPrefix(x.Answer, "It's ") || x.To != "speak" || asked != 0 {
			t.Errorf("%q = %q, %v after %d", q, x.Answer, err, asked)
		}
	}
}
