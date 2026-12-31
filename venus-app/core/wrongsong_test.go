package main

import (
	"context"
	"strings"
	"testing"
)

func TestWrongSong(t *testing.T) {
	const asked = "play the song that goes like I stay up too late"
	reply, prompt := "", ""
	start := func() (*panel, *pretendPlayer) {
		reply = "PLAY: Stay by Rihanna"
		p, music := musicPanel(func(_ context.Context, turns []message) (string, error) {
			prompt = turns[len(turns)-1].Parts[0].Text
			return reply, nil
		})
		if x := say(t, p, asked); x.Answer != "Playing Stay by Rihanna." {
			t.Fatalf("start = %q", x.Answer)
		}
		return p, music
	}
	for _, text := range []string{"wrong song", "Hey Venus, wrong song.", "That's the wrong song!", "no, that's not the song", "That's not it.", "no", "Nope.", "not that one", "that's not what I asked for", "you played the wrong song", "this isn't the right song",
		"No, the one by Taylor Swift.", "I meant the Taylor Swift one", "no, I said Shake It Off", "that's the wrong version", "wrong", "I didn't ask for this", "play the right song", "the one from 1989", "No, that isn't it.", "no, that's not it, it's an older one", "wrong again, it's by a man", "wrong, I meant the Taylor Swift one"} {
		p, music := start()
		reply = "PLAY: Shake It Off by Taylor Swift. I'll get that started for you."
		if x := say(t, p, text); x.Answer != "Sorry about that. Playing Shake It Off by Taylor Swift." || music.now().name() != "Shake It Off by Taylor Swift" {
			t.Errorf("%q = %q", text, x.Answer)
		}
		for _, must := range []string{text, asked, "Stay by Rihanna", "never offer them again"} {
			if !strings.Contains(prompt, must) {
				t.Errorf("%q wasn't told %q", text, must)
			}
		}
	}
	// Other words after a song aren't about the song being wrong.
	for _, text := range []string{"what's wrong with this song?", "thanks", "no thanks", "what's the capital of Peru?", "turn on light 2", "I love it", "is this the wrong song?", "no, turn on the lights", "I said turn off the lights", "no not right now", "it's not that bad"} {
		p, music := start()
		reply = "Okay."
		if x := say(t, p, text); music.now().name() != "Stay by Rihanna" || strings.HasPrefix(x.Answer, "Sorry") {
			t.Errorf("%q = %q", text, x.Answer)
		}
	}
	// Away from music, only words that name the song count.
	p, music := start()
	reply = "Lima."
	say(t, p, "what's the capital of Peru?")
	if x := say(t, p, "that's not right"); strings.HasPrefix(x.Answer, "Sorry") {
		t.Errorf("about Peru = %q", x.Answer)
	}
	reply = "PLAY: Shake It Off by Taylor Swift"
	if say(t, p, "wrong song"); music.now().Title != "Shake It Off" {
		t.Errorf("wrong song later = %q", music.now().Title)
	}
	if say(t, p, "stop the music"); music.now().On {
		t.Error("still playing")
	}
}

func TestWrongSongOptions(t *testing.T) {
	const offer = "OPTIONS: Hello by Adele | Hello by Lionel Richie | Hello Again by Neil Diamond"
	for text, want := range map[string]string{
		"the second one": "Hello by Lionel Richie", "Number three.": "Hello Again by Neil Diamond", "first": "Hello by Adele", "the last one": "Hello Again by Neil Diamond", "play the first one": "Hello by Adele", "the Adele one": "Hello by Adele", "Lionel Richie": "Hello by Lionel Richie",
		"Hello by Adele": "Hello by Adele", "Yes, the one by Neil Diamond": "Hello Again by Neil Diamond",
		"hello": "Jolene", "is the second one good?": "Jolene", "the fourth one": "Jolene", "yes": "Jolene", "what's the capital of Peru?": "Jolene",
	} {
		reply := offer
		p, music := musicPanel(func(context.Context, []message) (string, error) { return reply, nil })
		say(t, p, "play Jolene")
		if x := say(t, p, "wrong song"); x.Answer != "Sorry, not Jolene then. Did you mean Hello by Adele, Hello by Lionel Richie or Hello Again by Neil Diamond?" || !music.now().On {
			t.Fatalf("offer = %q", x.Answer)
		}
		reply = "Okay."
		if x := say(t, p, text); music.now().name() != want {
			t.Errorf("%q played %q: %q", text, music.now().name(), x.Answer)
		}
	}
	// None of them, and Gemini repeating itself.
	prompt, reply := "", offer
	p, music := musicPanel(func(_ context.Context, turns []message) (string, error) {
		prompt = turns[len(turns)-1].Parts[0].Text
		return reply, nil
	})
	say(t, p, "play Jolene")
	say(t, p, "wrong song")
	if x := say(t, p, "none of those"); x.Answer != "Sorry, not Jolene then. Which song did you want?" || !strings.Contains(prompt, "Jolene; Hello by Adele; Hello by Lionel Richie") {
		t.Errorf("none = %q", x.Answer)
	}
	reply = "PLAY: Jolene"
	if x := say(t, p, "none of them, I want the original"); x.Answer != "Sorry, Jolene is still my best guess. What else do you remember about it?" {
		t.Errorf("same = %q", x.Answer)
	}
	for in, want := range map[string]string{"Still D.R.E. by Dr. Dre": "Still D.R.E. by Dr. Dre", "Is This It by The Strokes. Enjoy!": "Is This It by The Strokes", " Hello by Adele.\nI hope so": "Hello by Adele"} {
		if got := onlySong(in); got != want {
			t.Errorf("onlySong(%q) = %q", in, got)
		}
	}
	reply = "ASK: Do you remember who sings it?"
	if x := say(t, p, "still the wrong song"); x.Answer != "Sorry, not Jolene then. Do you remember who sings it?" || music.now().Title != "Jolene" {
		t.Errorf("ask = %q", x.Answer)
	}
	p, _ = musicPanel(nil) // Without Gemini.
	say(t, p, "play Jolene")
	if x := say(t, p, "wrong song"); x.Answer != "Sorry, not Jolene then. Which song did you want?" {
		t.Errorf("alone = %q", x.Answer)
	}
}
