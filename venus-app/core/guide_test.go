package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const curry = `KIND: NEW
TITLE: Chicken curry for 4
TIME: 45 minutes
INGREDIENTS
- 2 onions, finely chopped | 2 ONIONS
3 garlic cloves, minced | 3 GARLIC
600 g chicken thighs, diced | 600G CHICKEN
2 tablespoons curry powder | CURRY POWDER
400 ml coconut milk | COCONUT MILK
Salt | SALT
STEPS
1. Fry the onions in oil over medium heat for 10 minutes. | FRY ONIONS 10 MIN
Add the garlic and curry powder and stir for 1 minute. | ADD GARLIC AND CURRY
Add the chicken and brown it for 5 minutes. | BROWN CHICKEN 5 MIN
Pour in the coconut milk and simmer for 20 minutes. | ADD MILK, SIMMER 20 MIN
Season with salt and serve. | SALT AND SERVE`

func TestGuide(t *testing.T) {
	g, changed, ok := readGuide(curry)
	if !ok || changed || g.title != "Chicken curry for 4" || len(g.ingredients) != 6 || len(g.steps) != 5 || !strings.HasPrefix(g.steps[0].full, "Fry the") || g.ingredients[0].full != "2 onions, finely chopped" {
		t.Fatalf("guide = %+v", g)
	}
	pages := g.ingredientPages().pages
	if len(pages) != 3 || pages[0][2] != "PAGE 1 OF 3" {
		t.Errorf("pages = %q", pages)
	}
	mixed, _, _ := readGuide("TITLE: Cosmo\nDRINK: YES\nINGREDIENTS\n1 1/2 oz vodka | 1.5 OZ VODKA | 3 VOD\n¾ ounce triple sec | 3/4 OZ TRIPLE SEC | 2 SEC\n0.75 ozlime juice | LIME | LIME\n1 oz cranberry | 1 OZ CRAN | 1 OZ CRAN\n2 dashes bitters | 2 DASH BITTERS | BITTERS\nIce | ICE | ICE\nSTEPS\nShake.\nStrain.")
	var signs []string
	for _, i := range mixed.ingredients {
		signs = append(signs, i.short)
	}
	if want := []string{"2 VOD", "1 SEC", "1 LIME", "1.5 CRAN", "BITTERS", "ICE"}; !slices.Equal(signs, want) {
		t.Errorf("proportions = %q", signs)
	}
	// Shorthand only when normal words don't fit.
	drink := &guide{ingredients: []item{{"2 oz vodka", "2 OZ VODKA", "2 VOD"}, {"1 oz lime juice", "1 OZ LIME JUICE", "1 LIME"}, {"ice", "ICE", "ICE"}},
		steps: []item{{"Shake.", "SHAKE WITH ICE FOR 15 SECONDS", "SHAKE 15S"}, {"Stir.", "STIR IT GENTLY WITH A LONG SPOON FOR THIRTY SECONDS", "STIR 30S"}}}
	if p := drink.ingredientPages().pages; len(p) != 1 || !slices.Equal(p[0], []string{"2 OZ VODKA", "1 OZ LIME JUICE", "ICE"}) {
		t.Errorf("roomy drink = %q", p)
	}
	drink.ingredients = append(drink.ingredients, item{"1 oz syrup", "1 OZ SYRUP", "1 SYRUP"}, item{"mint leaves", "MINT LEAVES", "MINT"})
	if p := drink.ingredientPages().pages; len(p) != 1 || !slices.Equal(p[0], []string{"2 VOD, 1 LIME", "ICE, 1 SYRUP", "MINT"}) {
		t.Errorf("tight drink = %q", p)
	}
	if a, b := drink.stepPage(1), drink.stepPage(2); !slices.Equal(a, []string{"STEP 1 OF 2", "SHAKE WITH ICE", "FOR 15 SECONDS"}) || !slices.Equal(b, []string{"STEP 2 OF 2", "STIR 30S"}) {
		t.Errorf("steps = %q %q", a, b)
	}
	for _, page := range append(pages, g.stepPage(4)) {
		for _, row := range page {
			if len(page) > boardRows || len(row) > boardCols {
				t.Errorf("page doesn't fit: %q", page)
			}
		}
	}
	if _, _, ok := readGuide("Sorry, I can't."); ok {
		t.Error("accepted a refusal")
	}

	written, wrote := curry, 0
	reply := ""
	var prompt string
	l := newLive("", "")
	l.write = func(_ context.Context, _, material string) (string, error) {
		wrote++
		prompt = material
		return written, nil
	}
	var seen []message
	p := newPanel(panelConfig{wall: &demoWall{}, lookups: l, respond: func(_ context.Context, m []message) (string, error) { seen = m; return reply, nil }})
	p.board.wait = time.Millisecond
	ask := func(q, r string) exchange {
		t.Helper()
		reply = r
		x := exchange{Question: q}
		if err := p.carryOut(context.Background(), &x); err != nil {
			x.Answer = "! " + explain(err)
		}
		p.chat.record(x, "")
		return x
	}
	x := ask("Help me make chicken curry", "PLAN: chicken curry for 4")
	if !strings.HasPrefix(x.Answer, "Chicken curry for 4 takes about 45 minutes, in 5 steps.") || x.To != "speak" || !strings.Contains(x.Details, "5. Season") || onBoard(p) != "" {
		t.Errorf("plan = %+v, board %q", x, onBoard(p))
	}
	if x := ask("What's next?", "STEP: 1"); !strings.HasPrefix(x.Answer, "Step 1 of 5. Fry the onions") || onBoard(p) != "" {
		t.Errorf("spoken step = %+v, board %q", x, onBoard(p))
	}
	if x := ask("Show me the next step", "SHOW: STEP 2"); onBoard(p) != "STEP 2 OF 5 ADD GARLIC AND CURRY" || x.To != "board" || x.Note != "On the board for 1 hour" {
		t.Errorf("shown step = %+v, board %q", x, onBoard(p))
	}
	if ask("What's next?", "STEP: 3"); !strings.HasPrefix(onBoard(p), "STEP 2 OF 5") {
		t.Errorf("a spoken step changed the board: %q", onBoard(p))
	}
	// Eighty other questions later, it still knows the recipe and the step.
	for range 80 {
		ask("What about something else?", strings.Repeat("Long answer. ", 60))
	}
	ask("Where was I?", "Step 3.")
	last := seen[len(seen)-1].Parts[0].Text
	if !strings.Contains(last, "4. Pour in the coconut milk") || !strings.Contains(last, "They are on step 3") {
		t.Errorf("forgot the guide: %s", last)
	}
	size := 0
	for _, m := range seen {
		size += len(m.Parts[0].Text)
	}
	if size > keepBytes+12000 {
		t.Errorf("sent %d bytes", size)
	}
	for q, want := range map[string]int{"Okay I'm back, where was I?": 3, "Done. What's next?": 4, "Hey Venus, next step please": 4, "Go back one step": 2, "What's the next step?": 4,
		"What's next on my calendar?": 0, "Where was I born?": 0, "Done": 0, "what is the next holiday": 0} {
		if n, _ := p.chat.guide().stepAsked(q); n != want {
			t.Errorf("%q = step %d, want %d", q, n, want)
		}
	}
	// Ingredients, a page at a time.
	if x := ask("Show me the ingredients", "SHOW: INGREDIENTS"); !strings.HasSuffix(onBoard(p), "PAGE 1 OF 3") || !strings.Contains(x.Answer, "600 g chicken") {
		t.Errorf("ingredients = %+v, board %q", x, onBoard(p))
	}
	if x := ask("Next page", "unused"); x.To != "board" {
		t.Errorf("a page was read out: %+v", x)
	}
	ask("show more", "unused")
	if !strings.HasSuffix(onBoard(p), "PAGE 3 OF 3") {
		t.Errorf("board = %q", onBoard(p))
	}
	if x := ask("next page", "unused"); !strings.HasPrefix(x.Answer, "! That's all") {
		t.Errorf("past the end = %+v", x)
	}
	// Only the recipe can change, not a page of it.
	if x := ask("Make it 900 g", "EDIT: 900 G CHICKEN"); !strings.HasSuffix(onBoard(p), "PAGE 3 OF 3") || strings.Contains(seen[len(seen)-1].Parts[0].Text, "EDIT:") {
		t.Errorf("edited a page: %+v, board %q", x, onBoard(p))
	}
	if ask("Keep it up for two hours", "KEEP: 120"); !p.board.isMade() {
		t.Error("keeping a page made it editable")
	}
	// A change keeps the place.
	written = strings.Replace(strings.Replace(curry, "NEW", "CHANGED", 1), "coconut milk", "yogurt", 2)
	if x := ask("Use yogurt instead of coconut milk", "PLAN: chicken curry for 4 with yogurt"); !strings.HasPrefix(x.Answer, "Okay") || !strings.Contains(prompt, "2 tablespoons curry powder") {
		t.Errorf("change = %+v", x)
	}
	if g := p.chat.guide(); g.step != 3 || !strings.Contains(g.text(), "yogurt") || len(p.chat.guides) != 1 {
		t.Errorf("changed guide = %+v", g)
	}
	// "Never mind" keeps it. A second guide can be left and returned to.
	ask("never mind", "unused")
	written = "KIND: NEW\nTITLE: Rice\nSTEPS\nRinse it. | RINSE\nBoil it. | BOIL"
	ask("Now help me make rice", "PLAN: rice")
	wrote = 0
	if x := ask("Back to the curry", "PLAN: Chicken curry for 4"); wrote != 0 || p.chat.guide().step != 3 {
		t.Errorf("back = %+v, wrote %d", x, wrote)
	}
	if x := ask("Tell me step nine", "STEP: 9"); !strings.Contains(x.Answer, "last step") {
		t.Errorf("end = %+v", x)
	}
	ask("new conversation", "unused")
	if p.chat.guide() != nil {
		t.Error("a new conversation kept the guide")
	}
	if x := ask("What's next?", "STEP: 1"); !strings.Contains(x.Answer, "Tell me what you're making") {
		t.Errorf("no guide = %+v", x)
	}
}

func TestTimerWords(t *testing.T) {
	for text, want := range map[string]string{
		"Set a timer for 20 minutes": "20m0s|", "Hey Venus, set a 20-minute timer please": "20m0s|", "set a twenty five minute timer": "25m0s|",
		"Set a timer for an hour and a half": "1h30m0s|", "timer for 1 hour and 15 minutes": "1h15m0s|", "set a pasta timer for 9 minutes": "9m0s|pasta",
		"start a 1.5 hour timer for the roast chicken": "1h30m0s|roast chicken", "Set a half hour timer": "30m0s|", "10 minute timer": "10m0s|", "set timer for 45 seconds": "45s|",
		"put on a timer for half an hour": "30m0s|",
		// These need Gemini.
		"How long is left on the timer?": "", "add 5 minutes to the timer": "", "cancel the 20 minute timer": "", "set a timer": "", "is a 20 minute timer enough?": "",
		"set a timer for 20 minutes and another for 5 minutes for rice": "", "set a timer for step 3 for 5 minutes": "", "what's a timer": "",
		"the 20 minute timer finished": "",
	} {
		name, long, ok := timerAsked(text)
		got := ""
		if ok {
			got = long.String() + "|" + name
		}
		if got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}

func TestTimers(t *testing.T) {
	reply := ""
	ha := newDemoHome()
	p := newPanel(panelConfig{wall: &demoWall{}, home: ha, respond: func(context.Context, []message) (string, error) { return reply, nil }})
	p.board.wait, p.tick = time.Millisecond, 5*time.Millisecond
	ask := func(q, r string) string {
		t.Helper()
		reply = r
		x := exchange{Question: q}
		if err := p.carryOut(context.Background(), &x); err != nil {
			return "! " + explain(err)
		}
		return x.To + ": " + x.Answer
	}
	for _, c := range [][3]string{
		{"Set a timer for 20 minutes", "", "speak: Timer set for 20 minutes."},
		{"Start a 5 minute countdown to flip the chicken", "TIMER: SET 5 minutes flip the chicken", "speak: Timer set for 5 minutes: flip the chicken."},
		{"How long is left?", "TIMER: SHOW", "speak: Timers: flip the chicken has 5 minutes left; 20 minute timer has 20 minutes left."},
		{"Add 5 minutes to the timer", "TIMER: ADD 5 minutes", "speak: Which one: flip the chicken or 20 minute timer?"},
		{"Add 5 minutes to the chicken timer", "TIMER: ADD 5 minutes chicken", "speak: Okay, 10 minutes left on flip the chicken."},
		{"Cancel the rice timer", "TIMER: CANCEL rice", "speak: I don't have that timer. Timers: flip the chicken has 10 minutes left; 20 minute timer has 20 minutes left."},
		{"Set a timer for 30 hours", "", "! A timer can run for up to 24 hours."},
	} {
		if got := ask(c[0], c[1]); got != c[2] {
			t.Errorf("%q = %q, want %q", c[0], got, c[2])
		}
	}
	if onBoard(p) != "" {
		t.Errorf("a timer went on the board unasked: %q", onBoard(p))
	}
	if got := ask("Show me the timers", ""); !strings.HasPrefix(got, "board: ") || onBoard(p) != "CHICKEN 10 MIN TIMER 20 MIN" {
		t.Errorf("shown = %q, board %q", got, onBoard(p))
	}
	ask("Cancel them", "TIMER: CANCEL ALL")
	eventually := func(what, want string) {
		t.Helper()
		for range 200 {
			if onBoard(p) == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Errorf("%s: board = %q, want %q", what, onBoard(p), want)
	}
	eventually("cancelled", "")
	// It counts on the board, ends there, and rings until told to stop.
	if got := ask("Set a one second rice timer and show it", ""); !strings.HasPrefix(got, "both: Timer set for 1 second: rice") || onBoard(p) != "RICE 1 MIN" {
		t.Errorf("both = %q, board %q", got, onBoard(p))
	}
	eventually("finished", "RICE DONE")
	if s := p.status(); len(s.Timers) != 1 || !s.Timers[0].Done {
		t.Errorf("timers = %+v", s.Timers)
	}
	if got := ask("Stop", ""); got != "speak: Okay." || len(p.timers.snapshot()) != 0 {
		t.Errorf("stop = %q", got)
	}
	// Anything else on the board stays.
	ask("Set a one second rice timer and show it", "")
	p.board.show(context.Background(), []string{"DINNER AT 7"}, 600)
	time.Sleep(1200 * time.Millisecond)
	if onBoard(p) != "DINNER AT 7" {
		t.Errorf("a timer took over the board: %q", onBoard(p))
	}
	for range maxTimers {
		p.timers.set("x", time.Hour)
	}
	if got := ask("Set a timer for 20 minutes", ""); !strings.Contains(got, "already ten timers") {
		t.Errorf("eleventh = %q", got)
	}
	b := openPanel(t, p)
	b.want(200, "GET", "/api/state", "")
	if got := b.want(200, "POST", "/api/timers", `{"id":4}`); len(got["timers"].([]any)) > maxTimers {
		t.Errorf("stopped = %v", got)
	}
}

// age moves the past back, as if time had gone by.
func (p *panel) age(d time.Duration) {
	p.chat.last = p.chat.last.Add(-d)
	for i := range p.chat.turns {
		p.chat.turns[i].at = p.chat.turns[i].at.Add(-d)
	}
	for _, g := range p.chat.guides {
		g.at = g.at.Add(-d)
	}
	for i := range p.chat.shown {
		p.chat.shown[i].at = p.chat.shown[i].at.Add(-d)
	}
}

var lastAsked time.Time

// realPanel is a pretend home with real Gemini on the free key, slowed down to
// its limit.
func realPanel(t *testing.T, dir string) *panel {
	if os.Getenv("VENUS_FOLLOWUPS") == "" {
		t.Skip("set VENUS_FOLLOWUPS=1 to run it")
	}
	gemini, l := geminiFromEnv(), newLive("", "")
	if gemini == nil {
		t.Fatal("set VENUS_GEMINI_KEY_FILE")
	}
	pace := func() { time.Sleep(time.Until(lastAsked.Add(4200 * time.Millisecond))); lastAsked = time.Now() }
	write := geminiWriter(keyFromEnv("VENUS_GEMINI_KEY_FILE"))
	l.write = func(ctx context.Context, rules, m string) (string, error) {
		pace()
		return write(context.Background(), rules, m)
	}
	p := newPanel(panelConfig{dataDir: dir, wall: &demoWall{}, home: newDemoHome(), lookups: l, respond: func(ctx context.Context, m []message) (reply string, err error) {
		for range 4 {
			pace()
			if reply, err = gemini(context.Background(), m); err == nil {
				break
			}
			time.Sleep(12 * time.Second)
		}
		return reply, err
	}})
	p.board.wait = time.Millisecond
	return p
}

// TestCooking is an hour and a half in the kitchen with real Gemini, with long
// silences and other questions in between. See TestFollowUps for how to run it.
func TestCooking(t *testing.T) {
	p := realPanel(t, "")
	step := func(n int) func() bool {
		return func() bool { return p.chat.guide() != nil && p.chat.guide().step == n }
	}
	guide := func(word string) func() bool {
		return func() bool {
			return p.chat.guide() != nil && strings.Contains(strings.ToLower(p.chat.guide().text()), word)
		}
	}
	timers := func(n int) func() bool { return func() bool { return len(p.timers.snapshot()) == n } }
	for _, c := range []struct {
		wait  int // Minutes since the last question.
		q     string
		say   string // Words in the answer, "a|b" for either.
		board string // Words on the board. "=" means it must not change.
		check func() bool
	}{
		{0, "I want to cook chicken curry for four people tonight, can you help me?", "steps", "=", guide("chicken")},
		{0, "What do I need?", "chicken", "=", nil},
		{0, "Show me the ingredients", "chicken", "page 1", nil},
		{1, "next page", "", "page 2", nil},
		{2, "I don't have coconut milk, could I use yogurt?", "yogurt", "=", step(0)},
		{0, "Okay, use yogurt instead", "yogurt|okay", "=", guide("yogurt")},
		{3, "What's the first step?", "step 1", "=", step(1)},
		{5, "Done. What's next?", "step 2", "=", step(2)},
		{0, "How much garlic was that again?", "clove|garlic", "=", step(2)},
		{1, "Show me the next step", "step 3", "step 3", step(3)},
		{0, "Set a timer for 10 minutes", "10 minutes", "=", timers(1)},
		{2, "What's the capital of Australia?", "canberra", "=", step(3)},
		{0, "How many people live there?", "", "=", step(3)},
		{1, "Who wrote Hamlet?", "shakespeare", "=", step(3)},
		{1, "Okay, what's next?", "step 4", "=", step(4)},
		{0, "Why do I need to do that?", "", "=", step(4)},
		{0, "How long is left on the timer?", "minute", "=", timers(1)},
		{35, "Okay I'm back, where was I?", "step 4", "=", step(4)},
		{0, "Go back one step", "step 3", "=", step(3)},
		{0, "Show me step 4", "step 4", "step 4", step(4)},
		{0, "Turn on the living room light", "living room", "=", nil},
		{0, "Tell me a joke", "", "=", step(4)},
		{0, "next step", "step 5", "=", step(5)},
		{0, "Remind me to check the rice in 15 minutes", "15 minutes", "=", timers(2)},
		{0, "Show me the timer for the rice", "", "rice", nil},
		{0, "Cancel the rice timer", "cancel", "", timers(1)},
		{25, "Never mind", "okay", "", step(5)},
		{0, "Can I freeze the leftovers?", "freez|yes", "", step(5)},
		{0, "Is it too spicy for a kid?", "", "", step(5)},
		{0, "What was the second ingredient?", "", "=", nil},
		{0, "What did I swap out?", "coconut", "=", nil},
	} {
		p.age(time.Duration(c.wait) * time.Minute)
		before := onBoard(p)
		x := exchange{Question: c.q}
		err := p.carryOut(context.Background(), &x)
		failure := ""
		if err != nil {
			failure = explain(err)
			x.Answer = "FAILED " + failure
		}
		p.chat.record(x, failure)
		has := func(text, want string) bool {
			return slices.ContainsFunc(strings.Split(want, "|"), func(w string) bool { return strings.Contains(strings.ToLower(text), w) })
		}
		mark := "ok  "
		if err != nil || !has(x.Answer, c.say) || c.board == "=" && onBoard(p) != before || c.board != "=" && !has(onBoard(p), c.board) || c.check != nil && !c.check() {
			mark = "BAD "
			t.Fail()
		}
		t.Logf("%s +%dm %s | %s | board: %s", mark, c.wait, c.q, strings.ReplaceAll(x.Answer, "\n", " / "), onBoard(p))
	}
	t.Logf("guide:\n%s", p.chat.guide().text())
}

func TestLength(t *testing.T) {
	for d, want := range map[time.Duration]string{330 * time.Second: "5 minutes and 30 seconds", 5400 * time.Second: "1 hour and 30 minutes",
		3661 * time.Second: "1 hour, 1 minute and 1 second", 45 * time.Second: "45 seconds", time.Hour: "1 hour", 0: "1 second"} {
		if got := length(d); got != want {
			t.Errorf("%v = %q, want %q", d, got, want)
		}
	}
	if got := lengthName(330 * time.Second); got != "5 minute and 30 second timer" {
		t.Errorf("name = %q", got)
	}
}
