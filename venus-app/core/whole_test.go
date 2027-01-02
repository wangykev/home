package main

import "testing"

func TestWhole(t *testing.T) {
	for text, want := range map[string]int{
		"Turn on the kitchen lights.": endsCommand, "turn off the lights": endsCommand, "Turn on light two.": endsCommand, "Turn on the kitchen light.": endsCommand,
		"turn the lights off": endsCommand, "Set light 2 to 30%.": endsCommand, "Make the lights blue.": endsCommand, "Can you turn on the lights, please?": endsCommand,
		"Set a timer for 10 minutes.": endsCommand, "Set a 20 minute timer for pasta": endsCommand, "Cancel the pasta timer": endsCommand,
		"Volume down.": endsCommand, "pause the music": endsCommand, "Set the volume to 40%": endsCommand, "next song": endsCommand, "turn it up": endsCommand,
		"Open Netflix.": endsCommand, "Turn off the TV.": endsCommand, "Pause the TV": endsCommand,
		"What's the weather in San Francisco?": endsQuestion, "Who won the Lakers game last night?": endsQuestion,

		// More is likely to follow.
		"Turn on the kitchen": 0, "Turn on the": 0, "Turn on the light": 0, "Turn the lights": 0, "Set light 2": 0, "Set light 2 to": 0, "Dim the lights": 0, "Make the lights": 0,
		"Set a timer": 0, "Set a timer for": 0, "Set a timer for 10": 0, "Set a timer for 5 minutes and": 0, "Set a timer for 5 minutes and 30": 0, "Set a 20 minute": 0,
		"Turn off the lights and lock the": 0, "Turn off the lights and lock the front": 0,
		"Play": 0, "Play some music": 0, "Play Yellow": 0, "Play Yellow by": 0, "Play Hello by Ed": 0, "Play cat videos on YouTube": 0, "Stop": 0, "Set the volume": 0, "Set the volume to": 0,
		"What's the weather?": 0, "What's the weather in...": 0, "How far is it from here to": 0, "Remind me to call mom": 0, "Remind me tomorrow": 0, "Add milk": 0,
		"Can you": 0, "I was wondering": 0, "Tell me a joke": 0, "": 0,
	} {
		if got := whole(text, trailing(text)); got != want {
			t.Errorf("%q = %d, want %d", text, got, want)
		}
	}
}
