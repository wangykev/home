package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A guide is something Venus helps with step by step, such as a recipe. Gemini
// writes it out once, in full. Core keeps it apart from the conversation, so an
// hour of other questions can't push it out, and Core counts the steps.

const (
	keepGuides   = 3
	guideSeconds = 3600 // Steps stay on the board longer than a message.
	maxItems     = 25
)

const guideRules = "Write a guide someone can follow while they work, such as a recipe. Use this exact form and nothing else:\n" +
	"KIND: NEW, or CHANGED if this is the guide they already have with a change\n" +
	"TITLE: a short name, with any change or number of servings they asked for\n" +
	"TIME: the total time, such as 45 minutes\n" +
	"DRINK: YES if this is a cocktail or another mixed drink, otherwise NO\n" +
	"INGREDIENTS\n2 onions, finely chopped | 2 ONIONS | 2 ONION\n600 g chicken thighs, diced | 600 G CHICKEN | 600G CHKN\n" +
	"STEPS\nFry the onions in the oil over medium heat for 10 minutes, until golden. | FRY ONIONS FOR 10 MINUTES | FRY ONION 10M\n\n" +
	"Put one item on each line in three forms with | between them, without numbers or bullets in front of steps. First the full text, to be read aloud, with exact amounts, temperatures and times. " +
	"Second, the same for a small sign in capital letters and normal words, 16 characters at most for an ingredient and 32 for a step. " +
	"Third, shorthand for when the sign has no room, clear to someone who knows what they are making: about 8 characters for an ingredient and 28 at most for a step, with short words, abbreviations and 10M for 10 minutes. For food always keep the unit, such as 2T CURRY for 2 tablespoons, 1TSP SALT for 1 teaspoon, or 400G TOM. " +
	"For a drink, the shorthand gives liquids as proportions in small whole numbers without units, the same proportions as the full amounts, and other things without an amount: " +
	"2 oz vodka | 2 OZ VODKA | 2 VOD, then 1 oz lime juice | 1 OZ LIME JUICE | 1 LIME, then ice cubes | ICE | ICE. Never list glasses or shakers for a drink. " +
	"List tools or materials as ingredients if it isn't food. Use at most 15 ingredients and 12 steps. " +
	"For a changed guide, keep everything else, the order and the number of steps the same where you can."

const planStyle = " If they want to make, cook, build or do something that takes several steps, or ask for the ingredients or steps of something without a guide yet, such as a cocktail, reply only with PLAN: and what it is with any wishes they mentioned, such as PLAN: chicken curry for 4, and the full guide will be written. " +
	"Never do that for one fact, such as how long to boil an egg."

// item is one line of a guide: to say, for the board, and for a board without
// room for that.
type item struct{ full, plain, short string }

type guide struct {
	title, takes       string
	ingredients, steps []item
	step               int // The one they were last given. 0 is none yet.
	at                 time.Time
}

func readGuide(text string) (g guide, changed bool, ok bool) {
	var list *[]item
	drink := false
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(strings.Trim(strings.TrimSpace(l), "*#"))
		name, value, _ := strings.Cut(l, ":")
		switch strings.ToUpper(strings.TrimSpace(name)) {
		case "KIND":
			changed = strings.Contains(value, "CHANGED")
			continue
		case "TITLE":
			g.title = short(strings.TrimSpace(value), 80)
			continue
		case "TIME":
			g.takes = short(strings.TrimSpace(value), 40)
			continue
		case "DRINK":
			drink = strings.Contains(strings.ToUpper(value), "YES")
			continue
		case "INGREDIENTS":
			list = &g.ingredients
			continue
		case "STEPS":
			list = &g.steps
			continue
		}
		full, sign, _ := strings.Cut(l, "|")
		full = strings.TrimSpace(strings.TrimLeft(full, "-•* "))
		if list == &g.steps { // "3. Fry"
			if n, rest, found := strings.Cut(full, ". "); found {
				if _, err := strconv.Atoi(n); err == nil {
					full = rest
				}
			}
		}
		if full == "" || list == nil || len(*list) == maxItems {
			continue
		}
		plain, brief, _ := strings.Cut(sign, "|")
		if plain = strings.TrimSpace(plain); plain == "" {
			plain = full
		}
		if brief = strings.TrimSpace(brief); brief == "" {
			brief = plain
		}
		*list = append(*list, item{short(full, 500), plain, brief})
	}
	if drink {
		proportions(g.ingredients)
	}
	g.at = time.Now()
	return g, changed, g.title != "" && len(g.steps) > 1
}

// amount reads "1.5 oz", "1 1/2 ounces" or "45 ml" at the start of an
// ingredient, in ounces.
func amount(text string) (oz float64) {
	text = strings.NewReplacer("½", " 1/2", "¼", " 1/4", "¾", " 3/4", "⅓", " 1/3", "⅔", " 2/3").Replace(text)
	for _, w := range strings.Fields(text) {
		w = strings.ToLower(strings.Trim(w, ",.()"))
		num := strings.TrimRight(w, "abcdefghijklmnopqrstuvwxyz")
		unit := w[len(num):]
		if num != "" {
			top, bottom, fraction := strings.Cut(num, "/")
			n, err := strconv.ParseFloat(top, 64)
			if fraction && err == nil {
				var d float64
				if d, err = strconv.ParseFloat(bottom, 64); d > 0 {
					n /= d
				}
			}
			if err != nil {
				return 0
			}
			oz += n
		}
		switch unit {
		case "":
			continue
		case "oz", "ounce", "ounces":
			return oz
		case "ml":
			return oz / 30
		case "cl":
			return oz / 3
		case "tbsp", "tablespoon", "tablespoons":
			return oz / 2
		case "tsp", "teaspoon", "teaspoons":
			return oz / 6
		}
		if strings.HasPrefix(unit, "oz") {
			return oz // "0.5 ozorgeat"
		}
		return 0
	}
	return 0
}

// proportions puts the ratio of a drink's liquids in their shorthand. Core works
// it out, because Gemini gets it wrong.
func proportions(list []item) {
	least := 0.0
	for _, i := range list {
		if a := amount(i.full); a >= .25 && (least == 0 || a < least) {
			least = a
		}
	}
	for n, i := range list {
		a := amount(i.full)
		if a < .25 {
			continue // A dash, or a wedge.
		}
		name := strings.TrimPrefix(strings.TrimLeft(i.short, "0123456789./ "), "OZ ")
		if name == "" {
			continue
		}
		list[n].short = strconv.FormatFloat(math.Round(a/least*2)/2, 'f', -1, 64) + " " + name
	}
}

// mentioned reports whether text is about the guide by name.
func (g *guide) mentioned(text string) bool {
	if mentions(text, []string{" step ", " steps ", " ingredient ", " ingredients ", " recipe "}) {
		return true
	}
	named := func(name string) bool { // Not by a small word such as "for".
		return slices.ContainsFunc(split(name), func(w word) bool { return len(w.key) > 3 && shared(w.key, text) > 0 })
	}
	return named(g.title) || slices.ContainsFunc(g.ingredients, func(i item) bool { return named(i.plain) })
}

func (g *guide) list() string {
	var out []string
	for _, i := range g.ingredients {
		out = append(out, i.full)
	}
	return strings.Join(out, "; ")
}

func (g *guide) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s)\n", g.title, g.takes)
	if len(g.ingredients) > 0 {
		b.WriteString("Ingredients:\n")
		for _, i := range g.ingredients {
			b.WriteString("- " + i.full + "\n")
		}
	}
	b.WriteString("Steps:\n")
	for i, s := range g.steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, s.full)
	}
	return strings.TrimSpace(b.String())
}

// style tells Gemini about the guide. onBoard is whether they asked for the board.
func (g *guide) style(others []string, onBoard bool) string {
	s := fmt.Sprintf(" They are working from this guide:\n%s\n", g.text())
	if g.step == 0 {
		s += "They haven't been given a step yet. "
	} else {
		s += fmt.Sprintf("They are on step %d, given %s ago. “Where was I” and “say that again” mean that one. ", g.step, ago(time.Since(g.at)))
	}
	if onBoard {
		s += fmt.Sprintf("To show part of it on the board, reply only with SHOW: INGREDIENTS or SHOW: STEP and a number, such as SHOW: STEP %d for the next one. “The steps” means the step they are on. ", min(g.step+1, len(g.steps)))
	} else {
		s += fmt.Sprintf("When they want a step, such as the next one, the one before or the first, reply only with STEP: and its number, such as STEP: %d for “what's next” or “I'm done with that”. ", min(g.step+1, len(g.steps)))
	}
	s += "“Tell me more about a step” or “how do I do that” wants a helpful explanation in words, not SHOW: or STEP:. "
	s += "Answer questions about it from the guide and what they said since, even after a long break or other topics, with the exact amounts and times. " +
		"If they tell you to change it, such as another ingredient or number of servings, reply only with PLAN: and the whole thing with that change. If they only ask whether they could, just answer. " +
		"If they ask about something else, answer that and leave the guide out."
	if len(others) > 0 {
		s += " Earlier guides: " + strings.Join(others, "; ") + ". To go back to one, reply only with PLAN: and its exact name."
	}
	return s
}

/* ---------- Pages on the board ---------- */

func (c *conversation) page() *pager {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pager
}

func (c *conversation) setPage(p *pager) {
	c.mu.Lock()
	c.pager = p
	c.mu.Unlock()
}

// pager is something too long for the board, shown a page at a time.
type pager struct {
	name  string
	pages [][]string
	at    int
	full  string
}

func (g *guide) stepPage(n int) []string {
	rows, _ := fitBoard(g.steps[n-1].plain)
	if len(rows) > boardRows-1 {
		rows, _ = fitBoard(g.steps[n-1].short)
	}
	return append([]string{fmt.Sprintf("STEP %d OF %d", n, len(g.steps))}, rows[:min(len(rows), boardRows-1)]...)
}

func (g *guide) ingredientPages() *pager { return pagesOf("ingredients", g.ingredients, g.list()) }

// pagesOf shows a list in normal words if one page holds it. Otherwise it uses
// shorthand, on as many pages as that needs. full is for the Talk page.
func pagesOf(name string, items []item, full string) *pager {
	pack := func(form func(item) string) (rows []string) {
		for _, i := range items {
			fits, _ := fitBoard(form(i))
			if n := len(rows) - 1; n >= 0 && len(fits) == 1 && len(rows[n])+2+len(fits[0]) <= boardCols {
				rows[n] += ", " + fits[0]
				continue
			}
			rows = append(rows, fits...)
		}
		return rows
	}
	rows := pack(func(i item) string { return i.plain })
	if len(rows) > boardRows {
		rows = pack(func(i item) string { return i.short })
	}
	p := &pager{name: name, full: full}
	if len(rows) <= boardRows {
		p.pages = [][]string{rows}
		return p
	}
	per := boardRows - 1
	total := (len(rows) + per - 1) / per
	for i := 0; i < len(rows); i += per {
		page := append([]string(nil), rows[i:min(i+per, len(rows))]...)
		p.pages = append(p.pages, append(page, fmt.Sprintf("PAGE %d OF %d", len(p.pages)+1, total)))
	}
	return p
}

var (
	nextPage = set("next page", "the next page", "show more", "show me more", "show the next page", "show me the next page", "show the rest", "show me the rest", "more")
	lastPage = set("previous page", "the previous page", "last page", "page back", "show the previous page", "show me the previous page", "go back a page")
)

// turnPage moves through a list that is on the board now.
func (p *panel) turnPage(ctx context.Context, text string, show func([]string) error, x *exchange) (bool, error) {
	k := commandWords(text).keys()
	now := p.chat.page()
	if now == nil || p.board == nil || !nextPage[k] && !lastPage[k] {
		return false, nil
	}
	if lines, _ := p.board.ours(); letters(strings.Join(lines, "")) != letters(strings.Join(now.pages[now.at], "")) {
		return false, nil
	}
	to := now.at + 1
	if lastPage[k] {
		to = now.at - 1
	}
	if to < 0 || to >= len(now.pages) {
		return true, boardError{errors.New("That's all of the " + now.name + ".")}
	}
	if err := show(now.pages[to]); err != nil {
		return true, err
	}
	turned := *now
	turned.at = to
	p.chat.setPage(&turned)
	x.Answer = now.full
	return true, nil
}

// Core knows the step, so it answers these itself. Gemini sometimes skips ahead.
var (
	stepLeadIns = phrases("im back", "i am back", "im done", "im done with that", "i did that", "done", "thats done", "finished", "alright", "all right", "so", "now", "right", "ok", "okay", "got it", "whats", "what is", "show me", "tell me", "give me")
	nextSteps   = set("next", "next step", "the next step", "next one", "the next one", "what do i do next", "what do i do now", "what should i do next", "what comes next", "whats next", "what is next", "go to the next step", "move on")
	backSteps   = set("go back", "go back a step", "go back one step", "previous step", "the previous step", "the step before", "the step before that", "back a step", "back one step")
	sameSteps   = set("where was i", "where were we", "where am i", "what step am i on", "what step was i on", "which step am i on", "current step", "the current step", "my current step", "this step", "repeat the step", "repeat that step", "say that step again")
)

func (g *guide) stepAsked(text string) (int, bool) {
	w := commandWords(text)
	for {
		k := w.keys()
		switch {
		case nextSteps[k]:
			return g.step + 1, true
		case backSteps[k]:
			return max(g.step-1, 1), true
		case sameSteps[k]:
			return max(g.step, 1), true
		}
		n := w.opens(stepLeadIns)
		if n == 0 {
			return 0, false
		}
		w = w[n:]
	}
}

/* ---------- What Gemini may ask Core to do ---------- */

func (p *panel) canPlan() bool { return p.lookups != nil && p.lookups.write != nil }

// writeGuide makes a new guide, or a changed copy of the current one.
func (p *panel) writeGuide(ctx context.Context, x *exchange, what string) (g *guide, changed bool, err error) {
	if g := p.chat.switchGuide(what); g != nil {
		return g, false, nil
	}
	if !p.canPlan() {
		return nil, false, noGemini
	}
	ask := "They want: " + what + "\nTheir words: " + x.Question
	old := p.chat.guide()
	if old != nil {
		ask += "\n\nThe guide they have now:\n" + old.text()
	}
	if s := p.bar.stock(); len(s.Alcohol)+len(s.Mixers) > 0 {
		ask += "\n\nOnly if it is a drink, use what they have, and list anything they still need as an ingredient ending in (you need this)." + s.describe()
	}
	if x.recall != nil {
		ask += "\n\nSaid before, for wishes such as allergies or amounts:\n"
		for _, t := range x.recall.turns[max(0, len(x.recall.turns)-6):] {
			ask += "They said: " + t.asked + "\nVenus: " + short(t.said, 300) + "\n"
		}
	}
	for range 2 {
		var text string
		if text, err = p.lookups.write(ctx, guideRules, ask); err != nil {
			return nil, false, err
		}
		if made, isChange, ok := readGuide(text); ok {
			if changed = isChange && old != nil; changed {
				made.step = min(old.step, len(made.steps))
			}
			p.chat.keepGuide(&made, changed)
			return &made, changed, nil
		}
		err = blocked
	}
	return nil, false, err
}

// orders reports a reply that is meant for Core, not for the listener.
func orders(reply string) bool {
	for _, o := range []string{"DO:", "EDIT:", "KEEP:", "PLAN:", "STEP:", "SHOW:", "TIMER:", "BAR:", "SHOP:", "MUSIC:", "TV:", "REMIND:", "LATER:"} {
		if strings.Contains(reply, o) {
			return true
		}
	}
	return false
}

// orderLine drops chatter on the lines after an order, which would otherwise
// end up inside it. Only EDIT: may take several lines.
func orderLine(reply string) string {
	for _, o := range []string{"KEEP:", "PLAN:", "STEP:", "SHOW:", "TIMER:", "BAR:", "SHOP:", "MUSIC:", "TV:"} {
		if i := strings.Index(reply, o); i >= 0 {
			line, _, _ := strings.Cut(strings.TrimSpace(reply[i+len(o):]), "\n")
			return o + " " + line
		}
	}
	return reply
}

// command carries out what Gemini asked Core to do. show puts lines on the
// board, and is nil unless the person asked for the board. ok is false if reply
// is an ordinary answer.
func (p *panel) command(ctx context.Context, x *exchange, reply string, show func([]string) error) (said string, ok bool, err error) {
	if strings.Contains(reply, "REMIND:") || strings.Contains(reply, "LATER:") {
		said, err = p.planOrder(ctx, x, reply)
		return said, true, err
	}
	if _, what, found := strings.Cut(reply, "TIMER:"); found {
		said, err = p.timerCommand(ctx, x, strings.TrimSpace(what), show)
		return said, true, err
	}
	if _, what, found := strings.Cut(reply, "MUSIC:"); found {
		said, err = p.musicOrder(ctx, x, what)
		return said, true, err
	}
	if _, what, found := strings.Cut(reply, "TV:"); found {
		said, err = p.tvOrder(ctx, x, what)
		return said, true, err
	}
	if _, what, found := strings.Cut(reply, "BAR:"); found {
		if isQuestion(commandWords(x.Question)) || split(x.Question).opens(phrases("can i", "could i", "can we", "could we", "venus can i", "hey venus can i", "so can i")) > 0 {
			// "Can I make a mule?" changes nothing.
			said, err = p.consult(ctx, x, x.Question, "\n\n(They only asked a question, so answer it in words. Don't reply with BAR:.)")
			if err == nil && orders(said) {
				said = "I'm not sure. Try asking another way."
			}
			return said, true, err
		}
		if alsoNamed(what, x.Question) {
			extra, err := p.consult(ctx, x, x.Question, moreBought)
			if err != nil {
				return "", true, err // Nothing has changed yet, so they can say it again.
			}
			if _, named, ok := strings.Cut(extra, "BAR:"); ok {
				what = named + " | BOUGHT"
			}
		}
		if what = p.bar.bought(what, x.Question); what == "" {
			return "What did you get? Say “everything on the list” if you got it all.", true, nil
		}
		if said, err = p.bar.change(onlyNow(what, x.Question)); err == nil {
			p.hub.log("good", "Changed the bar")
		}
		return said, true, err
	}
	showPages := func(pages *pager) error {
		if err := show(pages.pages[0]); err != nil {
			return err
		}
		p.chat.setPage(pages)
		return nil
	}
	if _, what, found := strings.Cut(reply, "SHOP:"); found {
		if said, err = p.shop(ctx, x, short(strings.TrimSpace(what), 300)); err == nil && show != nil {
			if pages, _, _ := p.barPages("SHOPPING"); pages != nil {
				err = showPages(pages)
			}
		}
		return said, true, err
	}
	if _, what, found := strings.Cut(reply, "SHOW:"); found {
		if pages, empty, ours := p.barPages(strings.ToUpper(strings.TrimSpace(what))); ours {
			switch {
			case pages == nil:
				return empty, true, nil
			case show == nil:
				return "You have " + pages.full + ".", true, nil
			}
			return pages.full, true, showPages(pages)
		}
	}
	if _, what, found := strings.Cut(reply, "PLAN:"); found {
		g, changed, err := p.writeGuide(ctx, x, short(strings.TrimSpace(what), 300))
		if err != nil {
			return "", true, err
		}
		x.Details = g.text()
		asked := split(x.Question)
		wants := func(prefix string) bool {
			for _, w := range asked {
				if strings.HasPrefix(w.key, prefix) {
					return true
				}
			}
			return false
		}
		switch {
		case wants("ingredient") && len(g.ingredients) > 0:
			reply = "SHOW: INGREDIENTS"
		case wants("step") && !changed:
			reply = "STEP: " + strconv.Itoa(max(g.step, 1))
		case show != nil:
			card, _ := fitBoard(g.title + "\n" + count(len(g.steps), "step"))
			return g.title, true, show(card)
		case changed:
			return "Okay, the recipe is now " + g.title + ".", true, nil
		default:
			said = g.title + " takes about " + g.takes + ", in " + count(len(g.steps), "step") + "."
			if g.takes == "" {
				said = g.title + " has " + count(len(g.steps), "step") + "."
			}
			return said + " Ask me what you need, or for the first step.", true, nil
		}
	}
	_, what, step := strings.Cut(reply, "STEP:")
	_, part, page := strings.Cut(reply, "SHOW:")
	if !step && !page {
		return p.changeMessage(ctx, x, reply)
	}
	g := p.chat.guide()
	if g == nil {
		return "", true, homeSays{"I don't have any steps yet. Tell me what you're making."}
	}
	if page {
		what = strings.TrimSpace(part)
		if strings.HasPrefix(what, "INGREDIENT") {
			if len(g.ingredients) == 0 {
				return "This one has no list of ingredients.", true, nil
			}
			if show == nil {
				return "You need " + g.list() + ".", true, nil
			}
			pages := g.ingredientPages()
			return pages.full, true, showPages(pages)
		}
		what = strings.TrimPrefix(what, "STEP")
	}
	n := 0
	if f := strings.Fields(what); len(f) > 0 {
		n, _ = strconv.Atoi(strings.Trim(f[0], ".:"))
	}
	if n > len(g.steps) {
		return "That was the last step. " + g.title + " is done.", true, nil
	}
	n = max(n, 1)
	said = fmt.Sprintf("Step %d of %d. %s", n, len(g.steps), g.steps[n-1].full)
	if show != nil {
		if err := show(g.stepPage(n)); err != nil {
			return "", true, err
		}
	}
	p.chat.atStep(g, n)
	return said, true, nil
}
