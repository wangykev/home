package main

import (
	"strings"
	"testing"
)

// Every phrase here is a promise. Add one whenever Venus gets a phrase wrong.
func TestRoutes(t *testing.T) {
	names := map[routeKind]string{routeAnswer: "ask", routeMessage: "message", routeRepeat: "repeat", routeApp: "app",
		routeClear: "clear", routeTakeDown: "takedown", routeRead: "read"}
	for _, c := range []struct {
		said, kind, to, text string
		seconds              int
	}{
		{"Hey Venus, what does the board say?", "read", "speak", "", 0},
		{"What's written on the board?", "read", "speak", "", 0},
		// Show and display.
		{"Show me the weather", "app", "board", "weather", 0},
		{"Can you show me the weather for tomorrow?", "app", "board", "weather", 0},
		{"Hey Venus, could you please show us the time", "app", "board", "time", 0},
		{"Display Welcome on the board.", "message", "board", "Welcome", 0},
		{"Show happy birthday Sam on the board for an hour", "message", "board", "happy birthday Sam", 3600},
		{"Show me hello in Spanish", "ask", "board", "hello in Spanish", 0},
		{"Display the score", "ask", "board", "the score", 0},
		{"Show me how to boil pasta", "ask", "board", "how to boil pasta", 0},
		{"I want you to show the capital of France, please.", "ask", "board", "the capital of France", 0},
		{"Show me the capital of France on the board for 20 minutes", "ask", "board", "the capital of France", 1200},
		{"Show me my calendar", "ask", "board", "my calendar", 0},
		{"Pull up the forecast", "app", "board", "weather", 0},
		{"Show me what time it is", "app", "board", "time", 0},
		// Put and friends need the board.
		{"Put GOODNIGHT on the board", "message", "board", "GOODNIGHT", 0},
		{"put DINNER AT 7:30 on the board for an hour", "message", "board", "DINNER AT 7:30", 3600},
		{"Put “be right back” on the wall", "message", "board", "be right back", 0},
		{"Put goodnight on the bored", "ask", "board", "goodnight", 0},
		{"Write happy birthday Sam on the split-flap", "ask", "board", "happy birthday Sam", 0},
		{"Leave a note on the board saying dinner is ready", "message", "board", "dinner is ready", 0},
		{"Post a message that says back at 5 on our board", "message", "board", "back at 5", 0},
		{"Put on the board that dinner is ready", "ask", "board", "dinner is ready", 0},
		{"Can you put the weather up on the board?", "app", "board", "weather", 0},
		{"Throw the capital of France on the display", "ask", "board", "the capital of France", 0},
		{"PUT DINNER ON THE BOARD", "ask", "board", "DINNER", 0},
		// The last answer.
		{"Show me that", "repeat", "board", "", 0},
		{"Show me", "repeat", "board", "", 0},
		{"Put that on the board", "repeat", "board", "", 0},
		{"Send it to the board for half an hour", "repeat", "board", "", 1800},
		{"Put that up", "repeat", "board", "", 0},
		// Ending with the board.
		{"Weather tomorrow, on the board", "app", "board", "weather", 0},
		{"What's the capital of France on the board", "ask", "board", "What's the capital of France", 0},
		{"How long do I boil pasta, on the board", "ask", "board", "How long do I boil pasta", 0},
		// Both.
		{"Show and tell me the capital of France", "ask", "both", "the capital of France", 0},
		{"Tell me the capital of France and put it on the board", "ask", "both", "the capital of France", 0},
		{"Show me the capital of France and read it out", "ask", "both", "the capital of France", 0},
		// The board itself.
		{"Clear the board", "clear", "speak", "", 0},
		{"Please wipe the split flap display", "clear", "speak", "", 0},
		{"Take that down", "takedown", "speak", "", 0},
		{"Can you take that off the board?", "takedown", "speak", "", 0},
		{"Remove the message from the board", "takedown", "speak", "", 0},
		{"What's on the board?", "read", "speak", "", 0},
		{"Tell me what's on the board", "read", "speak", "", 0},
		// Everything else is spoken.
		{"What time is the show?", "ask", "speak", "What time is the show?", 0},
		{"Put the lights on", "ask", "speak", "Put the lights on", 0},
		{"What's the weather?", "ask", "speak", "What's the weather?", 0},
		{"Tell me about the show Friends", "ask", "speak", "Tell me about the show Friends", 0},
		{"Say goodnight", "ask", "speak", "Say goodnight", 0},
		{"Don't show me the weather", "ask", "speak", "Don't show me the weather", 0},
		{"How many letters fit on the board?", "ask", "speak", "How many letters fit on the board?", 0},
		{"Did you put that on the board?", "ask", "speak", "Did you put that on the board?", 0},
		{"Put the lamp on the wall next to the door", "ask", "speak", "Put the lamp on the wall next to the door", 0},
		{"How do I put up with noisy neighbors", "ask", "speak", "How do I put up with noisy neighbors", 0},
		{"Who is on board the ship", "ask", "speak", "Who is on board the ship", 0},
		{"Recommend a board game", "ask", "speak", "Recommend a board game", 0},
		{"Write a poem about the sea", "ask", "speak", "Write a poem about the sea", 0},
		{"please", "ask", "speak", "please", 0},
	} {
		r := decide(c.said)
		to := map[[2]bool]string{{true, false}: "board", {false, true}: "speak", {true, true}: "both"}[[2]bool{r.board, r.speak}]
		if names[r.kind] != c.kind || to != c.to || r.text != c.text || r.seconds != c.seconds {
			t.Errorf("%q\n got %s %s %q %d\nwant %s %s %q %d", c.said, names[r.kind], to, r.text, r.seconds, c.kind, c.to, c.text, c.seconds)
		}
	}
}

func FuzzDecide(f *testing.F) {
	for _, s := range []string{"", "put on the board", "show", "on the board for 10 minutes", "“”", "put that saying on the board"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if r := decide(s); !r.board && !r.speak {
			t.Errorf("%q goes nowhere", s)
		}
		lines, _ := fitBoard(s)
		if len(lines) > boardRows {
			t.Fatalf("%q gave %d lines", s, len(lines))
		}
		for _, l := range lines {
			if len(l) > boardCols || strings.Trim(l, boardChars) != "" {
				t.Fatalf("%q gave %q", s, l)
			}
		}
	})
}

func TestFitBoard(t *testing.T) {
	for in, want := range map[string]string{
		"It’s 72°F ☀️ café":               "IT'S 72 F CAFE",
		"Dinner at 7:30 — don't be late…": "DINNER AT 7:30 -|DON'T BE LATE...",
		"straße":                          "STRASSE",
		"abcdefghijklmnopqrst":            "ABCDEFGHIJKLMNOP|QRST",
		"one\n\nthree":                    "ONE||THREE",
		"☀️":                              "",
		"The weather today in San Francisco is mild with some fog": "THE WEATHER|TODAY IN SAN|FRANCISCO IS...",
	} {
		lines, _ := fitBoard(in)
		if got := strings.Join(lines, "|"); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}
