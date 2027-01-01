package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestBothAsked(t *testing.T) {
	for text, want := range map[string]string{
		"Volume down and can you also remind me to call the dentist tomorrow.":    "Volume down|remind me to call the dentist tomorrow",
		"Volume down. And can you also remind me to call the dentist tomorrow?":   "Volume down|remind me to call the dentist tomorrow?",
		"Can you turn the volume down, and remind me at 9:30 to call the dentist": "turn the volume down|remind me at 9:30 to call the dentist",
		"Turn off the lights and set a timer for ten minutes":                     "Turn off the lights|set a timer for ten minutes",
		"Set a timer for ten minutes and turn off the lights":                     "Set a timer for ten minutes|turn off the lights",
		"Volume down and turn off the lights and remind me to stretch at 5":       "Volume down|turn off the lights and remind me to stretch at 5",
		"Turn off the lights and what's the weather in Paris?":                    "Turn off the lights|what's the weather in Paris?",
		"Remind me to call mom at 5 and remind me to call dad at 6":               "Remind me to call mom at 5|remind me to call dad at 6",
		"Remind me to call mom at 5 and can you also turn the volume down":        "Remind me to call mom at 5|turn the volume down",
		"Set an alarm for 7 am and turn off the lights, please":                   "Set an alarm for 7 am|turn off the lights",

		"Turn the volume down a bit for 5 minutes and then display Welcome on the board.": "Turn the volume down a bit for 5 minutes|display Welcome on the board",
		"Display Welcome on the board and turn off the lights.":                           "Display Welcome on the board|turn off the lights",
		"Put milk and eggs on the board and turn everything off":                          "Put milk and eggs on the board|turn everything off",
		"Volume down and put milk and eggs on the board":                                  "Volume down|put milk and eggs on the board",

		"Put Happy Birthday Sam on the board and play Happy Birthday":                     "Put Happy Birthday Sam on the board|play Happy Birthday",
		"Remind me to take out the trash at 8 PM tomorrow and set a timer for 20 minutes": "Remind me to take out the trash at 8 PM tomorrow|set a timer for 20 minutes",
		"Turn off the lights and lock the front door":                                     "Turn off the lights|lock the front door",

		// One request, or for the older rules.
		"Turn on light 2 and turn off the rest":                     "|",
		"Put milk and eggs on the board":                            "|",
		"Remind me to turn off the lights and lock the door at 9":   "|",
		"Remind me to turn off the lights and mute the TV at 9":     "|",
		"Remind me to buy milk and eggs tomorrow":                   "|",
		"At 9 turn off the lights and mute the TV":                  "|",
		"Turn off the lights and play jazz at 9":                    "|",
		"Play Hello and Goodbye by the Beatles":                     "|",
		"Play Turn off the Lights and Dance":                        "|",
		"Open YouTube and play cat videos":                          "|",
		"Set a timer for 5 minutes and 30 seconds":                  "|",
		"Turn off lights 1 and 2":                                   "|",
		"Turn on the lights and make them blue":                     "|",
		"Turn off the lights and tell me when that's done":          "|",
		"What's the weather and can you turn off the lights?":       "|",
		"Show me the recipe and set it on the board":                "|",
		"What is the difference between volume down and turn down?": "|",
	} {
		one, two, _ := bothAsked(text)
		if got := one + "|" + two; got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}

func TestBothDone(t *testing.T) {
	p := planPanel(nil)
	was := p.player.now().Volume
	x := say(t, p, "Volume down and can you also remind me to call the dentist tomorrow at 9:30 AM.")
	if got := only(t, p); got.Text != "call the dentist" || p.player.now().Volume >= was || !strings.Contains(x.Answer, "Volume") || !strings.Contains(x.Answer, "remind you tomorrow at 9:30 AM to call the dentist") {
		t.Errorf("%+v, %q", got, x.Answer)
	}
	// The second part can need an answer.
	p = planPanel(nil)
	say(t, p, "turn on the lights and set a timer for ten minutes and remind me to stretch")
	if x := say(t, p, "at 10:15 AM tomorrow"); !strings.Contains(x.Answer, "stretch") || len(p.timers.snapshot()) != 1 || len(p.plans.snapshot()) != 1 {
		t.Errorf("answered when = %q", x.Answer)
	}
}

func TestSwitches(t *testing.T) {
	for text, want := range map[string]string{
		"Turn the lights off and the TV off.":                     "turn off the lights|turn off the TV",
		"Turn off the lights, the TV and the music":               "turn off the lights|turn off the TV|pause the music",
		"Turn the TV and the lights off":                          "turn off the TV|turn off the lights",
		"Turn the lights on and the TV off":                       "turn on the lights|turn off the TV",
		"Turn off both the lights and the music, please":          "turn off the lights|pause the music",
		"Stop the music and turn off the TV":                      "pause the music|turn off the TV",
		"Turn on the TV, turn off the lights, and stop the music": "turn on the TV|turn off the lights|pause the music",
		"Turn off the lights":                                     "",
		"Turn off the kitchen lights and the TV":                  "",
		"Turn off light 2 and the TV":                             "",
		"Pause the TV and the music":                              "",
		"Turn off the lights and the":                             "",
		"Turn the lights and the TV":                              "",
		"Turn off the lights and the fan":                         "",
	} {
		if got := strings.Join(switches(text), "|"); got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}

func TestEverythingOff(t *testing.T) {
	for text, want := range map[string]string{
		"Turn everything off.": "", "Turn it all off": "", "Can you shut everything off please?": "", "Good night, turn everything off.": "", "I'm leaving, shut everything down.": "", "Everything off": "", "Turn off everything in here": "", "Turn everything back on": "",
		"Turn everything off except the lights": "lights", "Turn off everything but the music": "music", "Turn everything off except for light 2": "2", "Turn everything off except the TV and the music": "TV music",
	} {
		_, keep, ok := everythingAsked(text)
		for _, k := range strings.Fields(want) {
			ok = ok && keep[k]
		}
		if !ok || len(keep) != len(strings.Fields(want)) {
			t.Errorf("%q: %v, %v", text, keep, ok)
		}
	}
	for _, text := range []string{"Turn off the lights", "Turn everything down", "Turn everything off at 9", "Is everything off?", "Turn off everything except the fan", "Everything", "Make everything blue"} {
		if _, _, ok := everythingAsked(text); ok {
			t.Errorf("%q isn't that", text)
		}
	}
	p := planPanel(nil)
	say(t, p, "turn on the lights and the TV")
	say(t, p, "play some jazz")
	if x := say(t, p, "turn everything off except light 2"); x.Answer != "Turned off the lights, the TV and the music." || p.tv.now().On || p.player.now().On {
		t.Errorf("%q", x.Answer)
	}
	list, _ := p.home.lights(context.Background())
	if list[0].On || !list[1].On || list[2].On {
		t.Errorf("lights = %+v", list)
	}
	say(t, p, "turn off light 2")
	if x := say(t, p, "turn it all off"); x.Answer != "Everything is already off." {
		t.Errorf("%q", x.Answer)
	}
}

func TestForAWhile(t *testing.T) {
	for text, want := range map[string]string{
		"Turn the volume down a bit for 5 minutes.": "Turn the volume down a bit 5m0s", "Turn off the lights for half an hour": "Turn off the lights 30m0s", "Turn off the lights and the TV for 10 minutes": "Turn off the lights and the TV 10m0s",
		"Play some jazz for the next hour and a half": "Play some jazz 1h30m0s", "Turn everything off for an hour": "Turn everything off 1h0m0s",
		"Set a timer for 10 minutes": "", "Remind me to water the plants for 5 minutes": "", "Put dinner on the board for 5 minutes": "", "How long do I turn the lights off for 5 minutes?": "", "Turn off the lights for me": "",
		"Boil eggs for 5 minutes": "", "Pause the music and dim the lights for 5 minutes": "",
	} {
		what, long, ok := forAWhile(text)
		got := ""
		if ok {
			got = what + " " + long.String()
		}
		if got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}

	p := planPanel(nil)
	say(t, p, "play some jazz")
	say(t, p, "turn on the lights")
	say(t, p, "make light 1 blue")
	was := p.roomNow(context.Background())
	later := func() { p.comeUp(time.Now().Add(time.Hour + time.Second)) }
	if x := say(t, p, "turn the volume down for an hour"); x.Answer != "Volume 35% for 1 hour." {
		t.Errorf("volume = %q", x.Answer)
	}
	say(t, p, "turn the volume down for an hour") // Still back to where it started.
	if x := say(t, p, "make the lights red for an hour"); !strings.HasSuffix(x.Answer, " for 1 hour.") || len(p.plans.snapshot()) != 2 {
		t.Errorf("lights = %q, %+v", x.Answer, p.plans.snapshot())
	}
	say(t, p, "turn light 3 off") // Changed since, so it stays.
	later()
	wait(t, "put back", func() bool {
		n := p.roomNow(context.Background())
		return n.Volume == was.Volume && n.Lights[0] == was.Lights[0] && !n.Lights[2].On && colorName(n.Lights[1].Color) == "white"
	})
}

func TestGeminiSplits(t *testing.T) {
	asked := 0
	p := planPanel(func(_ context.Context, turns []message) (string, error) {
		if strings.Contains(turns[0].text(), "several separate requests") {
			asked++
			return "Turn the volume up.\nTurn light 2 on.\nSet a timer for 3 minutes.", nil
		}
		return "Hm.", nil
	})
	x := say(t, p, "Crank the sound up, get light 2 on and give me a three minute timer, and set it going")
	list, _ := p.home.lights(context.Background())
	if asked != 1 || !list[1].On || len(p.timers.snapshot()) != 1 || p.player.now().Volume != 65 {
		t.Errorf("%d, %q", asked, x.Answer)
	}
	for _, one := range []string{"Play Hello and Goodbye", "What's the weather in Paris and London?", "Remind me to turn off the TV and the lights at 9 PM tomorrow", "Tell me about salt and pepper", "turn off the lights and the TV"} {
		say(t, p, one)
	}
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
}
