package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBar(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 30, 18, 0, 0, 0, time.Local)
	open := func() *bar { b := newBar(dir); b.now = func() time.Time { return at }; return b }
	b := open()
	for _, c := range [][2]string{
		{"ALCOHOL vodka, white rum, dark rum and triple sec", "Added vodka, white rum, dark rum and triple sec to your bar."},
		{"ALCOHOL Vodka", "I already had that down."},
		{"MIXERS lime juice, soda water | OUT triple sec", "Added lime juice and soda water to tonight's mixers. Okay, you're out of triple sec."},
		{"OUT rum", "Which one are you out of: white rum or dark rum?"},
		{"OUT the lime juice", "Okay, you're out of lime juice."},
		{"OUT gin", "I didn't have gin down."},
		{"BOUGHT", "There's no shopping list right now."},
		{"ALCOHOL mezcal | BOUGHT", "Added mezcal to your bar. There's no shopping list right now."},
		{"ALCOHOL aperol | OUT rum", "Added aperol to your bar. Which one are you out of: white rum or dark rum?"},
		{"OUT mezcal, aperol", "Okay, you're out of mezcal and aperol."},
		{"dance", "I'm not sure what changed in your bar."},
	} {
		if got, err := b.change(c[0]); err != nil || got != c[1] {
			t.Errorf("%q = %q %v, want %q", c[0], got, err, c[1])
		}
	}
	// A restart, past midnight, in the same party.
	at = at.Add(8*time.Hour + 30*time.Minute)
	b = open()
	if s := b.stock(); !slices.Equal(s.Mixers, []string{"soda water"}) || !slices.Equal(s.Alcohol, []string{"vodka", "white rum", "dark rum"}) {
		t.Errorf("after midnight = %+v", s)
	}
	// The next evening the mixers are gone and the bottles aren't.
	at = at.Add(15 * time.Hour)
	if s := b.stock(); len(s.Mixers) != 0 || len(s.Alcohol) != 3 {
		t.Errorf("next day = %+v", s)
	}
	// Mixers named at 2 in the morning last past 6.
	at = time.Date(2027, 1, 1, 2, 0, 0, 0, time.Local)
	b.change("MIXERS cola")
	if at = at.Add(5 * time.Hour); len(b.stock().Mixers) != 1 {
		t.Error("mixers vanished five hours after they were named")
	}

	l, ok := readShopping("tiki", "DRINKS: Mai tai, daiquiri\nALCOHOL\n- white rum, 1 bottle | WHITE RUM\norange curacao, 1 bottle | CURACAO\nMIXERS\nLimes, 8 | LIMES\ncola, 1 bottle | COLA", b.stock())
	if !ok || !slices.Equal(l.Have, []string{"white rum", "cola"}) || !slices.Equal(l.items(), []string{"orange curacao, 1 bottle", "Limes, 8"}) || !slices.Equal(l.Signs, []string{"CURACAO", "LIMES"}) {
		t.Errorf("shopping = %+v", l)
	}
	b.s.List = l
	if got, _ := b.change("BOUGHT"); got != "Added orange curacao to your bar. Added Limes to tonight's mixers." || b.stock().List != nil {
		t.Errorf("bought = %q", got)
	}
	// Nothing is claimed when it can't be saved.
	b.file = filepath.Join(dir, "missing", "bar.json")
	if got, err := b.change("ALCOHOL gin"); err == nil || has(b.stock().Alcohol, "gin") {
		t.Errorf("unsaved = %q", got)
	}
	// A damaged file is kept aside.
	os.WriteFile(filepath.Join(dir, "bar.json"), []byte("{oops"), 0o600)
	if s := open().stock(); len(s.Alcohol) != 0 {
		t.Errorf("damaged = %+v", s)
	}
	if _, err := os.Stat(filepath.Join(dir, "bar.json.bad")); err != nil {
		t.Error(err)
	}
}

func TestBought(t *testing.T) {
	b := newBar("")
	list := func() {
		b.s = barStock{List: &shopping{Alcohol: []string{"dark rum, 1 bottle", "falernum, 1 bottle"}, Mixers: []string{"limes, 8", "orgeat, 1 bottle"}, Signs: []string{"D RUM", "FALER", "LIMES", "ORGEAT"}}}
	}
	for _, c := range []struct {
		order, said, want string
		left              string
	}{
		{"BOUGHT mezcal", "I bought a bottle of mezcal and got everything on the list", "Added mezcal, dark rum and falernum to your bar. Added limes and orgeat to tonight's mixers.", ""},
		{"BOUGHT dark rum, orgeat", "I bought the dark rum and the orgeat", "Added dark rum to your bar. Added orgeat to tonight's mixers.", "FALER LIMES"},
		{"BOUGHT cranberry juice", "I bought cranberry juice", "Added cranberry juice to tonight's mixers.", "D RUM FALER LIMES ORGEAT"},
		{"ALCOHOL dark rum, 1 bottle | BOUGHT", "I bought the dark rum", "Added dark rum to your bar.", "FALER LIMES ORGEAT"},
		{"ALCOHOL gin, dark rum, 1 bottle | BOUGHT", "I have it all", "Added dark rum and falernum to your bar. Added limes and orgeat to tonight's mixers.", ""},
		{"ALCOHOL Campari | MIXERS cola | BOUGHT", "Okay got everything on the list", "Added dark rum and falernum to your bar. Added limes and orgeat to tonight's mixers.", ""},
		{"BOUGHT everything", "I got everything", "Added dark rum and falernum to your bar. Added limes and orgeat to tonight's mixers.", ""},
		{"ALCOHOL dark rum | HAVE cake", "I have dark rum and cake", "Added dark rum to your bar. I didn't catch “have cake”.", "FALER LIMES ORGEAT"},
	} {
		list()
		got, err := b.change(onlyNow(b.bought(c.order, c.said), c.said))
		left := ""
		if l := b.stock().List; l != nil {
			left = strings.Join(l.Signs, " ")
		}
		if err != nil || got != c.want || left != c.left {
			t.Errorf("%q = %q, left %q", c.said, got, left)
		}
	}
	for said, want := range map[string]bool{"I bought a bottle of mezcal and got everything on the list": true, "Okay I got everything on the list": false, "Hey Venus, we just picked it all up": false, "got the rest plus cola": true} {
		if alsoNamed(" BOUGHT", said) != want {
			t.Errorf("alsoNamed(%q) = %v", said, !want)
		}
	}
	// Gemini leaves the mezcal out at first.
	list()
	replies := []string{"BAR: BOUGHT", "BAR: ALCOHOL mezcal | BOUGHT", "BAR: BOUGHT"}
	p := newPanel(panelConfig{respond: func(context.Context, []message) (string, error) {
		r := replies[0]
		replies = replies[1:]
		return r, nil
	}})
	p.bar = b
	x := exchange{Question: "I bought a bottle of mezcal and got everything on the list"}
	if p.carryOut(context.Background(), &x); x.Answer != "Added mezcal, dark rum and falernum to your bar. Added limes and orgeat to tonight's mixers." {
		t.Errorf("left out = %q", x.Answer)
	}
	list()
	x = exchange{Question: "I bought stuff"}
	if p.carryOut(context.Background(), &x); !strings.HasPrefix(x.Answer, "What did you get?") || b.stock().List == nil {
		t.Errorf("vague = %q", x.Answer)
	}
	// With no list, nothing they named is lost.
	b.s = barStock{}
	if got, _ := b.change(b.bought("BOUGHT mezcal", "I bought a bottle of mezcal and got everything on the list")); got != "Added mezcal to your bar. There's no shopping list right now." {
		t.Errorf("no list = %q", got)
	}
}

func TestBarIgnoresRepeats(t *testing.T) {
	for _, c := range [][3]string{
		{"ALCOHOL bourbon | OUT vodka, lime juice", "My friend brought bourbon", "ALCOHOL bourbon"},
		{"OUT soda water", "We ran out of seltzer", "OUT soda water"},
		{"OUT vodka | ALCOHOL gin", "it's finished but I have gin", "OUT vodka | ALCOHOL gin"},
		{"OUT limes", "ran out of lime", "OUT limes"},
		{"BOUGHT | MIXERS cola", "I bought cola too", "BOUGHT |MIXERS cola"},
		{"OUT | lime juice", "Ran out of lime juice", "OUT lime juice"},
		{"OUT vodka | lime juice", "Ran out of lime juice", "OUT lime juice"},
		{"ALCOHOL gin | lime juice | rye", "I have gin, lime juice and rye", "ALCOHOL gin|MIXERS lime juice|ALCOHOL rye"},
	} {
		if got := onlyNow(c[0], c[1]); got != c[2] {
			t.Errorf("onlyNow(%q, %q) = %q", c[0], c[1], got)
		}
	}
	if got := oneLine(orderLine("Sure!\nBAR: ALCOHOL gin, triple sec\nYou have everything for a margarita, with limes.")); got != "BAR: ALCOHOL gin, triple sec" {
		t.Errorf("order = %q", got)
	}
	if got := names("gin, triple sec. You can make a sidecar, too"); !slices.Equal(got, []string{"gin", "triple sec"}) {
		t.Errorf("names = %q", got)
	}
	p := newPanel(panelConfig{respond: func(_ context.Context, m []message) (string, error) {
		if strings.Contains(m[len(m)-1].Parts[0].Text, "only asked a question") {
			return "No, you're out of vodka.", nil
		}
		return "BAR: OUT gin", nil
	}})
	p.bar.change("ALCOHOL gin")
	x := exchange{Question: "Can I make a Moscow mule?"}
	if p.carryOut(context.Background(), &x); x.Answer != "No, you're out of vodka." || !has(p.bar.stock().Alcohol, "gin") {
		t.Errorf("a question changed the bar: %+v", x)
	}
}

// Core answers these from its own list. There is no Gemini here at all.
func TestBarAsked(t *testing.T) {
	p := newPanel(panelConfig{})
	p.bar.change("ALCOHOL gin, bourbon | MIXERS cola")
	for q, want := range map[string]string{
		"What alcohol do I have?":                  "You have gin and bourbon.",
		"Hey Venus, what liquor do we still have?": "You have gin and bourbon.",
		"What alcohol do I have left at home?":     "You have gin and bourbon.",
		"What mixers are left?":                    "You have cola.",
	} {
		x := exchange{Question: q}
		if err := p.carryOut(context.Background(), &x); err != nil || x.Answer != want || x.To != "speak" {
			t.Errorf("%q = %q to %q, %v", q, x.Answer, x.To, err)
		}
	}
	for _, q := range []string{"What alcohol do I need?", "What alcohol is in a mojito?", "What spirits are", "What mixers do I have to buy?", "What alcohol do I have that goes with cola?", "I have alcohol"} {
		if what, ok := barAsked(q); ok {
			t.Errorf("barAsked(%q) = %q", q, what)
		}
	}
}

func TestBarButtons(t *testing.T) {
	b := openPanel(t, newPanel(panelConfig{dataDir: t.TempDir()}))
	b.want(401, "GET", "/api/bar", "")
	b.want(200, "GET", "/api/state", "")
	b.want(200, "POST", "/api/bar", `{"do":"alcohol","name":"gin, vodka"}`)
	got := b.want(200, "POST", "/api/bar", `{"do":"out","name":"gin"}`)
	if list := got["alcohol"].([]any); len(list) != 1 || list[0] != "vodka" || got["saved"] != true {
		t.Errorf("bar = %v", got)
	}
	for _, bad := range []string{`{"do":"no","name":"mixers"}`, `{"do":"out","name":" "}`, `{"do":"out","name":"a | NO MIXERS"}`} {
		b.want(400, "POST", "/api/bar", bad)
	}
}

// TestParty plans and hosts a party with real Gemini. See TestFollowUps.
func TestParty(t *testing.T) {
	dir := t.TempDir()
	p := realPanel(t, dir)
	at := time.Date(2026, 12, 30, 15, 0, 0, 0, time.Local)
	p.bar.now = func() time.Time { return at }
	alcohol := func(want string, there bool) func() bool {
		return func() bool { return has(p.bar.stock().Alcohol, want) == there }
	}
	mixer := func(want string, there bool) func() bool {
		return func() bool {
			return slices.ContainsFunc(p.bar.stock().Mixers, func(m string) bool { return strings.Contains(strings.ToLower(m), want) }) == there
		}
	}
	list := func() bool {
		l := p.bar.stock().List
		return l != nil && len(l.items()) > 1 && !slices.ContainsFunc(l.Alcohol, func(s string) bool { return strings.HasPrefix(s, "white rum") })
	}
	for _, c := range []struct {
		wait  time.Duration
		q     string
		say   string
		not   string
		board string // "=" means it must not change.
		check func() bool
	}{
		{0, "I have vodka, gin, tequila, white rum and triple sec at home", "added", "", "=", alcohol("triple sec", true)},
		{0, "I want to make some tropical cocktails tonight for 8 people. What do I need to get?", "get|have", "", "=", list},
		{0, "Show me the shopping list", "", "", "page 1|", nil},
		{0, "Which of those is the most expensive?", "", "", "=", nil},
		{time.Hour, "Okay I got everything on the list", "added", "", "=", func() bool { return p.bar.stock().List == nil && len(p.bar.stock().Mixers) > 1 }},
		{time.Hour, "I also have lime juice, cola and tonic water tonight", "", "", "=", mixer("tonic", true)},
		{0, "What cocktails can I make?", "", "whiskey", "=", nil},
		{0, "How do I make a gin and tonic?", "", "", "=", nil},
		{0, "Show me the ingredients", "ounce|oz", "", "gin", nil},
		{0, "Show me how to make a daiquiri", "", "", "step|rum|daiq", nil},
		{0, "Show me the ingredients for it", "", "", "rum", nil},
		{0, "We ran out of vodka", "vodka", "", "=", alcohol("vodka", false)},
		{0, "Can I make a Moscow mule?", "vodka|no|ginger", "", "=", alcohol("vodka", false)},
		{0, "Ran out of lime juice", "lime", "", "=", mixer("lime juice", false)},
		{0, "What's the capital of Peru?", "lima", "", "=", nil},
		{0, "My friend brought a bottle of bourbon", "bourbon", "", "=", alcohol("bourbon", true)},
		{0, "Is there any gin left?", "gin|yes", "", "=", alcohol("gin", true)},
		{0, "What alcohol do I have?", "bourbon", "vodka", "=", nil},
		{0, "Show me my alcohol", "", "", "gin", nil},
		{0, "Would mint go well with bourbon?", "", "", "=", alcohol("bourbon", true)},
		{24 * time.Hour, "What mixers do I have?", "", "tonic", "=", mixer("tonic", false)},
		{0, "What liquor do I have left?", "bourbon", "vodka", "=", alcohol("gin", true)},
		{0, "I finished the gin but bought more vodka", "gin", "", "=", alcohol("vodka", true)},
	} {
		if c.wait > 0 {
			at = at.Add(c.wait)
			p.age(c.wait)
			p.bar = newBar(dir) // Core restarted in between.
			p.bar.now = func() time.Time { return at }
		}
		before := onBoard(p)
		x := exchange{Question: c.q}
		err := p.carryOut(context.Background(), &x)
		failure := ""
		if err != nil {
			failure = explain(err)
			x.Answer = "FAILED " + failure
		}
		p.chat.record(x, failure)
		any := func(text, want string) bool {
			return slices.ContainsFunc(strings.Split(want, "|"), func(w string) bool { return strings.Contains(strings.ToLower(text), w) })
		}
		mark := "ok  "
		if err != nil || !any(x.Answer, c.say) || c.not != "" && any(x.Answer, c.not) || c.board == "=" && onBoard(p) != before || c.board != "=" && (onBoard(p) == before || !any(onBoard(p), c.board)) || c.check != nil && !c.check() {
			mark = "BAD "
			t.Fail()
		}
		t.Logf("%s %s | %s | board: %s", mark, c.q, strings.ReplaceAll(x.Answer, "\n", " / "), onBoard(p))
	}
	t.Logf("bar: %+v", p.bar.stock())
}
