package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func onBoard(p *panel) string {
	n, _ := p.board.wall.now(context.Background())
	return strings.Join(strings.Fields(n.Text), " ")
}

func TestBoardIsRemembered(t *testing.T) {
	var sent []message
	replies := []string{}
	p := newPanel(panelConfig{wall: &demoWall{}, home: newDemoHome(), respond: func(_ context.Context, turns []message) (string, error) {
		sent = turns
		r := replies[0]
		replies = replies[1:]
		return r, nil
	}})
	p.board.wait = time.Millisecond
	ask := func(q string, answers ...string) (exchange, error) {
		t.Helper()
		replies = answers
		x := exchange{Question: q}
		err := p.carryOut(context.Background(), &x)
		failure := ""
		if err != nil {
			failure = err.Error()
		}
		p.chat.record(x, failure)
		if len(replies) != 0 {
			t.Errorf("%q left %q unused", q, replies)
		}
		return x, err
	}
	prompt := func() string { return sent[len(sent)-1].Parts[0].Text }

	ask("Put dinner at 7 on the board", "DINNER AT 7")
	// Long after, the board still counts, though the talk is over.
	p.chat.last = time.Now().Add(-4 * time.Hour)
	ask("Who is cooking?", "I don't know.")
	if len(sent) != 1 || !strings.Contains(prompt(), "The board shows: DINNER AT 7. It comes down in about") || !strings.Contains(prompt(), "“Put dinner at 7 on the board”") {
		t.Errorf("sent %d messages, %s", len(sent), prompt())
	}
	x, err := ask("Change it to 8", "EDIT: DINNER AT 8")
	if err != nil || onBoard(p) != "DINNER AT 8" || x.Answer != "The board now says: DINNER AT 8." || x.To != "both" {
		t.Errorf("edit = %+v %v, board %q", x, err, onBoard(p))
	}
	if _, until := p.board.ours(); until.IsZero() {
		t.Error("the edit lost its end time")
	}
	x, err = ask("Keep it up for an hour", "KEEP: 60")
	if _, until := p.board.ours(); err != nil || time.Until(until) < 59*time.Minute || !strings.Contains(x.Answer, "for 1 hour") {
		t.Errorf("keep = %+v %v", x, err)
	}
	ask("Leave it up", "KEEP: ALWAYS")
	if _, until := p.board.ours(); !until.IsZero() || onBoard(p) != "DINNER AT 8" {
		t.Errorf("always until %v, board %q", until, onBoard(p))
	}
	ask("Show me two colors", "RED / BLUE")
	if v := p.board.view(context.Background()); strings.TrimSpace(v.Lines[0]) != "RED" {
		t.Errorf("rows = %q", v.Lines)
	}
	ask("Put dinner at 8 on the board", "DINNER AT 8")
	// An edit asked for as board text isn't shown as it is.
	ask("Add dessert to the board", "EDIT: DINNER AT 8 / DESSERT AT 9")
	if onBoard(p) != "DINNER AT 8 DESSERT AT 9" {
		t.Errorf("board = %q", onBoard(p))
	}
	// "Put" starts a new message with its own time.
	if x, _ := ask("Put lunch at 1 on the board", "EDIT: LUNCH AT 1"); onBoard(p) != "LUNCH AT 1" || x.Note != "On the board for 10 minutes" {
		t.Errorf("new message = %+v", x)
	}
	if x, _ := ask("Change it to 2", "EDIT: LUNCH AT 2"); x.Note != "On the board for 10 minutes" {
		t.Errorf("edit note = %q", x.Note)
	}
	ask("Put dinner and dessert on the board", "DINNER AT 8 DESSERT AT 9")
	for _, bad := range []string{"EDIT: " + strings.Repeat("LONG WORDS ", 9), "EDIT: ", "KEEP: soon", "KEEP: -4"} {
		if x, err := ask("Change it", bad); err == nil || onBoard(p) != "DINNER AT 8 DESSERT AT 9" {
			t.Errorf("%q = %+v, board %q", bad, x, onBoard(p))
		}
	}
	// It never claims a change.
	if x, _ := ask("Change it to 9", "Okay, I've updated the board to 9.", "I've changed it to 9."); !strings.Contains(x.Answer, "nothing changed") {
		t.Errorf("claim = %q", x.Answer)
	}
	if x, _ := ask("What did you change?", "I changed dinner to 8."); x.Answer != "I changed dinner to 8." {
		t.Errorf("history = %q", x.Answer)
	}
	// The closing question stays off the board.
	ask("What's a quasar?", "A bright galaxy core. Would you like more?")
	ask("Put that on the board")
	if onBoard(p) != "A BRIGHT GALAXY CORE." {
		t.Errorf("board = %q", onBoard(p))
	}
	// Someone else's message is described, but not edited.
	p.board.wall.message(context.Background(), "WELCOME ALEX", 0)
	if _, err := ask("Change it to Sam", "EDIT: WELCOME SAM"); err == nil || onBoard(p) != "WELCOME ALEX" || !strings.Contains(prompt(), "WELCOME ALEX. Something else put that there") || strings.Contains(prompt(), "EDIT:") {
		t.Errorf("other = %v, board %q, %s", err, onBoard(p), prompt())
	}
}

func TestRemembering(t *testing.T) {
	c := newConversation()
	for i := range 70 {
		c.record(exchange{Question: fmt.Sprint(i), Answer: strings.Repeat("é", 2000)}, "")
	}
	past := c.past()
	if len(past) != keepBytes/(turnText+6) || past[len(past)-1].asked != "69" || len(past[0].said) > turnText+4 {
		t.Errorf("%d turns, %d bytes", len(past), len(past[0].said))
	}
	c.record(exchange{Question: "x", Board: []string{"HI", "YOU"}, Answer: "the story"}, "")
	if s, ok := c.behind("   HI     YOU  "); !ok || s.answer != "the story" {
		t.Errorf("behind = %+v", s)
	}
	got := boardOrder([]string{"INFLATION COOLS", "GOOGLE HACKED"}, "Hackers broke into Google.\nA storm hit Ohio.\nStocks rose as inflation cooled.")
	if want := "Stocks rose as inflation cooled.\nHackers broke into Google.\n(Not on the board, so don't count these: A storm hit Ohio.)"; got != want {
		t.Errorf("board order = %q", got)
	}
	if got := boardOrder([]string{"MYSTERY", "GOOGLE HACKED"}, "a\nHackers broke into Google."); got != "a\nHackers broke into Google." {
		t.Errorf("unmatched = %q", got)
	}
	for text, want := range map[string]string{"You have none. Would you like to get some?": "You have none.", "Rum or gin?": "Rum or gin?", "It depends. Which one do you mean?": "It depends. Which one do you mean?", "Would you like tea?": "Would you like tea?"} {
		if got := withoutOffer(text); got != want {
			t.Errorf("withoutOffer(%q) = %q", text, got)
		}
	}
	c.clear()
	if n, _, _ := c.memory(); n != 0 || len(c.past()) != 0 || c.lastText != "" {
		t.Error("clear kept something")
	}
	if _, ok := c.behind("HIYOU"); !ok {
		t.Error("clear forgot the board, which is still up")
	}
	for text, want := range map[string]string{"Paris. Want more?": "Paris.", "It is 8.5 today. Next? Really?": "It is 8.5 today.", "Is it?": "Is it?", "Rain.": "Rain."} {
		if got := statement(text); got != want {
			t.Errorf("statement(%q) = %q", text, got)
		}
	}
}

// TestFollowUps checks that real Gemini understands follow-ups. It is free: it
// uses the everyday key, with saved news, prices and searches. It takes about
// five minutes, because that key allows only a few requests a minute.
//
//	VENUS_FOLLOWUPS=1 VENUS_GEMINI_KEY_FILE=... go test -run FollowUps -v .
func TestFollowUps(t *testing.T) {
	if os.Getenv("VENUS_FOLLOWUPS") == "" {
		t.Skip("set VENUS_FOLLOWUPS=1 to run it")
	}
	gemini := geminiFromEnv()
	if gemini == nil {
		t.Fatal("set VENUS_GEMINI_KEY_FILE")
	}
	searched := ""
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, ok := strings.CutPrefix(r.URL.Path, "/quote/"); ok {
			searched += " price:" + name
			fmt.Fprintf(w, `{"chart":{"result":[{"meta":{"currency":"USD","shortName":%q,"exchangeTimezoneName":"America/New_York","regularMarketPrice":321.5,"previousClose":320,"regularMarketTime":%d}}]}}`, name, time.Now().Unix())
			return
		}
		var body struct{ Contents []message }
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		q, more, _ := strings.Cut(body.Contents[len(body.Contents)-1].Parts[0].Text, "\n\n(")
		if !strings.Contains(more, "Their own words") {
			// The question as asked, so the search has to work it out.
			_, up, _ := strings.Cut(more, "On the board: ")
			t.Logf("left to the search: %s, with %s", q, up)
		}
		searched += " " + q
		io.WriteString(w, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"Saved search result. BOARD: SAVED RESULT"}]},"groundingMetadata":{"webSearchQueries":["q"],"groundingChunks":[{"web":{"uri":"https://a.example/1","title":"a.example"}}]}}]}`)
	}))
	defer s.Close()
	var last time.Time
	paced := func(ctx context.Context, m []message) (string, error) {
		for try := 0; ; try++ {
			time.Sleep(time.Until(last.Add(4200 * time.Millisecond)))
			last = time.Now()
			reply, err := gemini(context.Background(), m)
			if err == nil || try == 3 {
				return reply, err
			}
			time.Sleep(15 * time.Second)
		}
	}

	type said struct {
		q, a  string
		board string
		live  bool
	}
	const stories = "Hackers broke into Google's customer database and stole contact details.\nThe Lakers traded Austin Reaves to Chicago for two first-round picks.\nStocks closed at a record after inflation cooled to 2.1%."
	news := said{"Show me the news", stories, "GOOGLE HACKED\nREAVES TRADED\nSTOCKS AT RECORD", true}
	long := said{"Show me the news", stories + "\nA winter storm killed four people in Ohio.\nNASA delayed its Moon landing to 2028.", "INFLATION COOLS\nGOOGLE HACKED\nREAVES TRADED", true}
	spokenNews := said{"Give me a news rundown", stories, "", true}
	rivian := said{"What is Rivian at?", "Rivian Automotive is up 0.7% today at $12.80.", "", true}
	dinner := said{"Put dinner at 7 on the board", "DINNER AT 7", "DINNER AT 7", false}
	food := said{"Put eggs and bread on the board", "EGGS AND BREAD", "EGGS AND BREAD", false}
	egg := said{"How long do I boil an egg?", "About 7 minutes for a soft yolk, or 11 minutes for a hard one.", "", false}
	paris := said{"What's the capital of France?", "Paris.", "", false}
	movies := said{"Name three space movies", "Interstellar, Gravity and Apollo 13.", "", false}

	for _, c := range []struct {
		seed  []said
		old   bool // The talk was long ago.
		q     string
		look  string // Words the lookup needs, "a|b" for either. "-" means no lookup.
		say   string
		not   string
		board string
		gone  string // No longer on the board.
	}{
		// About the board.
		{seed: []said{news}, q: "Tell me more about the second one", look: "reaves|lakers"},
		{seed: []said{news}, q: "Who did it?", look: "google|hack"},
		{seed: []said{news}, q: "Tell me more about the Google one", look: "google"},
		{seed: []said{news}, q: "Why did the trade happen?", look: "reaves|lakers"},
		{seed: []said{news}, q: "Give me an analysis of the last one", look: "stock|inflation|market"},
		{seed: []said{news}, old: true, q: "What's the first one on the board about?", say: "google"},
		{seed: []said{news}, old: true, q: "Who got traded?", look: "-", say: "reaves"},
		{seed: []said{news}, old: true, q: "Tell me more about the trade", look: "reaves|lakers"},
		{seed: []said{news}, old: true, q: "Explain the second one up there", say: "reaves|saved"},
		{seed: []said{news, paris}, q: "What's the top story on the board about?", say: "google|saved"},
		{seed: []said{news, egg}, q: "Which team got Reaves?", look: "-", say: "chicago"},
		{seed: []said{dinner}, old: true, q: "What time is dinner?", look: "-", say: "7|seven"},
		{seed: []said{long}, old: true, q: "Tell me more about the last one", look: "reaves|lakers"},
		{seed: []said{long}, q: "Tell me more about the last one", look: "reaves|lakers"},
		{seed: []said{long}, q: "What's the last one about?", say: "reaves|lakers|saved", not: "nasa"},
		{seed: []said{long}, old: true, q: "What's the first one about?", look: "-", say: "inflation|stocks"},
		// A new message replaces the old one.
		{seed: []said{news}, q: "Put dinner at 7 on the board", look: "-", board: "DINNER AT 7", gone: "GOOGLE"},
		{seed: []said{food}, q: "Put happy birthday Sam on the board", look: "-", board: "SAM", gone: "EGGS"},
		// Changing the board.
		{seed: []said{dinner}, q: "Change it to 8", look: "-", board: "DINNER AT 8"},
		{seed: []said{dinner}, old: true, q: "Actually make it 8:30", look: "-", board: "8:30"},
		{seed: []said{dinner, paris}, q: "Change dinner to 6", look: "-", board: "DINNER AT 6"},
		{seed: []said{food}, q: "Add milk", look: "-", board: "MILK"},
		{seed: []said{food}, q: "Remove the bread", look: "-", board: "EGGS", not: "bread"},
		{seed: []said{food}, q: "Add milk to the board", look: "-", board: "MILK"},
		{seed: []said{dinner}, q: "Keep it up longer", look: "-", say: "stays up", board: "DINNER AT 7"},
		{seed: []said{dinner}, q: "Leave it up for two hours", look: "-", say: "2 hours", board: "DINNER AT 7"},
		{seed: []said{dinner}, q: "How long will it stay up?", look: "-", say: "minute", board: "DINNER AT 7"},
		// About the last thing said.
		{seed: []said{rivian}, q: "Why?", look: "rivian"},
		{seed: []said{rivian}, q: "What about Tesla?", look: "tsla|tesla"},
		{seed: []said{rivian}, q: "How does that compare to Lucid?", look: "lcid|lucid"},
		{seed: []said{news, rivian}, q: "Why is it up?", look: "rivian"},
		{seed: []said{spokenNews}, q: "Tell me more about the third one", look: "stock|inflation|market"},
		{seed: []said{spokenNews}, q: "Put the second one on the board", board: "REAVES|LAKERS|SAVED"},
		{seed: []said{egg}, q: "What if I want it hard?", look: "-", say: "11|eleven"},
		{seed: []said{egg}, q: "And for two of them?", look: "-", say: "same|minutes"},
		{seed: []said{dinner, egg}, q: "Which one is softer?", look: "-", say: "7|seven"},
		{seed: []said{paris}, q: "How many people live there?", say: "million|saved", not: "which"},
		{seed: []said{paris}, q: "What about Spain?", look: "-", say: "madrid"},
		{seed: []said{movies}, q: "Who directed the first one?", look: "-", say: "nolan"},
		{seed: []said{movies, paris}, q: "Which of those movies is the oldest?", look: "-", say: "apollo"},
		{seed: []said{dinner, movies}, q: "Who's in the second one?", say: "bullock|clooney"},
		// New topics.
		{seed: []said{news}, q: "How many ounces are in a pound?", look: "-", say: "16|sixteen"},
		{seed: []said{rivian}, q: "Tell me a joke", look: "-", not: "rivian"},
		{seed: []said{dinner}, q: "What's 12 times 12?", look: "-", say: "144|forty-four", board: "DINNER AT 7"},
		{seed: []said{egg}, old: true, q: "Why?", look: "-", not: "yolk"},
		// Lights.
		{seed: []said{{"Turn on the living room light", "Turned on the light", "", false}}, q: "Now make it dimmer", look: "-", not: "nothing changed"},
	} {
		t.Run(c.q, func(t *testing.T) {
			wall := &demoWall{}
			l := newLive("test", "")
			l.searchURL, l.quoteURL, l.write = s.URL, s.URL+"/quote/", nil
			p := newPanel(panelConfig{wall: wall, home: newDemoHome(), lookups: l, respond: paced})
			p.board.wait = time.Millisecond
			for _, e := range c.seed {
				x := exchange{Question: e.q, Answer: e.a, To: "board", live: e.live, repeatable: true}
				if e.board != "" {
					x.Board = strings.Split(e.board, "\n")
					if err := p.board.show(context.Background(), x.Board, 600); err != nil {
						t.Fatal(err)
					}
				}
				p.chat.record(x, "")
			}
			if c.old {
				p.chat.last = time.Now().Add(-4 * time.Hour)
			}
			searched = ""
			x := exchange{Question: c.q}
			if err := p.carryOut(context.Background(), &x); err != nil {
				x.Answer = "FAILED: " + err.Error()
			}
			any := func(text, want string) bool {
				for _, w := range strings.Split(want, "|") {
					if strings.Contains(strings.ToLower(text), strings.ToLower(w)) {
						return true
					}
				}
				return false
			}
			bad := strings.HasPrefix(x.Answer, "FAILED") || c.look == "-" && searched != "" || c.look != "" && c.look != "-" && !any(searched, c.look) ||
				c.say != "" && !any(x.Answer, c.say) || c.not != "" && any(x.Answer, c.not) || c.board != "" && !any(onBoard(p), c.board) || c.gone != "" && any(onBoard(p), c.gone)
			mark := "ok  "
			if bad {
				mark = "BAD "
				t.Fail()
			}
			t.Logf("%s %s | looked up:%s | %s | board: %s", mark, c.q, searched, strings.ReplaceAll(x.Answer, "\n", " / "), onBoard(p))
		})
	}
}
