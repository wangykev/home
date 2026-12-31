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
