package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestTrailing(t *testing.T) {
	for text, want := range map[string]bool{
		"I think I wanted to ask": true, "I think I wanted to ask.": true, "Hey Venus, I was wondering": true, "Hey Venus.": true, "Hey, Venus": true, "Heaviness.": true, "Haveness": true, "Venus?": true, "Stop!": false, "Blue.": false, "36": false, "Two.": false, "Hey Rienes,": true, "Hey Venice.": true, "Hey there!": false, "Okay thanks": false, "What is heaviness?": false, "Hey Rienes, what time is it?": false, "Can you": true,
		"What is the capital of": true, "Set a timer for": true, "Turn on the lights and": true, "Turn on the...": true, "So, um": true, "Let me think.": true, "How do I": true, "What's": true,
		"What day is it today?": false, "Turn the lights blue.": false, "Okay.": false, "Thank you.": false, "Okay, thanks Venus.": false, "Yes": false, "Turn it on": false, "I think so.": false,
		"Turn them off": false, "What time is it?": false, "": false, "What do you want?": false, "Never mind.": false, "Is it on?": false, "Show me that.": false, "What can you do there?": false,
	} {
		if got := trailing(text) > 0; got != want {
			t.Errorf("%q = %v", text, got)
		}
	}
}

func TestStranded(t *testing.T) {
	for text, want := range map[string]int{
		"Who are you talking to?": 0, "Hey Venus, who are you talking to?": 0, "What is that for?": 0, "What's this made of?": 0, "What is the table made of?": 0, "Where are you from?": 0,
		"What is that song about?": 0, "What's the movie about?": 0, "Who did you go with?": 0, "What are you thinking about?": 0, "What are you listening to?": 0, "Who is it from?": 0,
		"What is the capital of": waitShort, "Who is the president of": waitShort, "Set a timer for": waitShort, "What is the recipe for": waitShort, "What's the best recipe for": waitShort,
		"What do I need to": waitShort, "What happened to": waitShort, "What is the best way to": waitShort, "What do you know about": waitShort, "What goes well with": waitShort,
		"How far is it from": waitShort, "Where is the nearest": 0, "What is the answer to": waitShort, "Remind me about": waitShort, "Who is going to": waitShort,
	} {
		if got := trailing(text); got != want {
			t.Errorf("%q = %d", text, got)
		}
	}
	for _, c := range []struct {
		answer, text string
		want         int
	}{{"Which town are you in?", "Paris.", 0}, {"The lights are on.", "Paris.", waitLong}, {"Which town?", "Venus", waitLong}, {"How long?", "Um", waitLong}, {"How long?", "For the...", waitLong}} {
		if got := replies(c.answer, c.text); got != c.want {
			t.Errorf("%q after %q = %d", c.text, c.answer, got)
		}
	}
}

// TestTurnHelper is the other process in TestTurnJudge.
func TestTurnHelper(t *testing.T) {
	mode := os.Getenv("VENUS_TURN_HELPER")
	if mode == "" {
		return
	}
	defer os.Exit(0)
	if mode == "broken" {
		return
	}
	fmt.Println("ready")
	for in := bufio.NewReader(os.Stdin); ; {
		head := make([]byte, 4)
		if _, err := io.ReadFull(in, head); err != nil {
			return
		}
		n := binary.LittleEndian.Uint32(head)
		io.CopyN(io.Discard, in, int64(n))
		if n == 2 {
			return // Crashes.
		}
		fmt.Printf("0.%d\n", n)
	}
}

func helper(mode string) (*turnJudge, *int) {
	starts := new(int)
	return &turnJudge{command: func() *exec.Cmd {
		*starts++
		cmd := exec.Command(os.Args[0], "-test.run=TestTurnHelper$")
		cmd.Env = append(os.Environ(), "VENUS_TURN_HELPER="+mode)
		return cmd
	}}, starts
}

func TestTurnJudge(t *testing.T) {
	j, starts := helper("good")
	for size, want := range map[int]float64{10: .10, 64: .64, turnWindow + 500: .256} {
		if got, err := j.score(make([]byte, size)); err != nil || got < want-.001 || got > want+.001 {
			t.Errorf("%d = %v, %v", size, got, err)
		}
	}
	if *starts != 1 {
		t.Errorf("started %d times", *starts)
	}
	if _, err := j.score(make([]byte, 2)); !errors.Is(err, noTurn) {
		t.Errorf("crash = %v", err)
	}
	if got, err := j.score(make([]byte, 10)); err != nil || got < .09 || *starts != 2 {
		t.Errorf("after a crash = %v, %v, started %d times", got, err, *starts)
	}
	j, starts = helper("broken")
	for range 3 {
		if _, err := j.score(make([]byte, 10)); !errors.Is(err, noTurn) {
			t.Errorf("broken = %v", err)
		}
	}
	if *starts != 1 {
		t.Errorf("a broken one was started %d times", *starts)
	}
}

func TestTurnEnd(t *testing.T) {
	b, p := virtualFor(t, nil)
	b.want(200, "GET", "/api/state", "")
	b.want(409, "POST", "/api/turn", "abab", "Content-Type", "audio/L16")
	p.turns = func(_ context.Context, pcm []byte) (float64, error) { return .25, nil }
	if got := b.want(200, "POST", "/api/turn", "abab", "Content-Type", "audio/L16"); got["finished"] != .25 {
		t.Errorf("got %v", got)
	}
	b.want(400, "POST", "/api/turn", "aba", "Content-Type", "audio/L16")
	b.want(400, "POST", "/api/turn", strings.Repeat("ab", turnWindow), "Content-Type", "audio/L16")
	b.want(403, "POST", "/api/turn", "abab", "Content-Type", "audio/L16", "Origin", "http://elsewhere.test")
	p.ears = func(context.Context, []byte) (string, error) { return "I think I wanted to ask", nil }
	if got := b.want(200, "POST", "/api/hear", strings.Repeat("ab", minHeard), "Content-Type", "audio/L16"); got["wait"] != float64(waitLong) {
		t.Errorf("heard %v", got)
	}
}
