package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// The home bar: what there is to drink. Alcohol stays until it runs out.
// Mixers are only for the night. Both are in a file, so a restart in the middle
// of a party loses nothing.

const (
	nightEnds = 6             // A party past midnight is still the same night.
	mixerRest = 8 * time.Hour // Never empty mixers sooner than this after a change.
	maxStock  = 80
	barStyle  = " When they say what drinks or mixers they have, bought, finished or ran out of, reply only with BAR: and what changed, using these parts with | between them: " +
		"ALCOHOL and bottles they have, MIXERS and what else they have, OUT and what is gone, NO MIXERS if all mixers are gone, BOUGHT, alone, only if they got everything on the shopping list. Things they name always go under ALCOHOL or MIXERS too. " +
		"Such as BAR: ALCOHOL vodka, triple sec | MIXERS lime juice, soda water | OUT gin. Spirits, liqueurs, vermouth, bitters, wine and beer are ALCOHOL. Juice, soda, syrup, cream, fruit, herbs and ice are MIXERS. " +
		"For OUT use the name from the lists. Give only what they say in this message, never something from earlier again, and write nothing after it. Not for food, and not when they only ask a question. " +
		"If they ask what to buy or get for drinks, a party or a kind of cocktail, reply only with SHOP: and what they want, such as SHOP: tropical cocktails for 8. " +
		"If they ask what they can make, name only drinks that need nothing beyond these lists, ice, water, sugar and salt, or say what one thing is missing. What they name in the question counts as something they have, even if it isn't in the lists. For how to make a drink, use PLAN:."
	shopRules = "Plan drinks for a home party and write the shopping list. Use this exact form and nothing else:\n" +
		"DRINKS: two to four cocktails that fit the request, with commas between them\n" +
		"ALCOHOL\nwhite rum, 1 bottle | WHITE RUM\n" +
		"MIXERS\npineapple juice, 2 cartons | PINEAPPLE JUICE\n\n" +
		"List everything those drinks need, including what they already have. One item on each line: its plain name, a comma, how much for the number of people, then | and the name for a small sign in capital letters, shortened where it stays clear and 12 characters at most, such as PINE JUICE, COCO CREAM or TRIP SEC. " +
		"If something they have works, use exactly the name they have. Choose drinks that use what they have where that fits the request, and as few different bottles as possible. " +
		"ALCOHOL is spirits, liqueurs, bitters, wine and beer. MIXERS is everything else, also fruit, herbs and ice."
)

type shopping struct {
	Want    string   `json:"want"`
	Drinks  string   `json:"drinks"`
	Alcohol []string `json:"alcohol"` // "white rum, 1 bottle"
	Mixers  []string `json:"mixers"`
	Signs   []string `json:"signs"` // Shorthand, alcohol first.
	Have    []string `json:"have"`  // Needed, but already there.
}

type barStock struct {
	Alcohol []string  `json:"alcohol"`
	Mixers  []string  `json:"mixers"`
	Mixed   time.Time `json:"mixed"` // When the mixers last changed.
	List    *shopping `json:"list,omitempty"`
}

type bar struct {
	mu   sync.Mutex
	file string // Empty keeps it in RAM.
	now  func() time.Time
	s    barStock
}

func newBar(dir string) *bar {
	b := &bar{now: time.Now}
	if dir == "" {
		return b
	}
	b.file = filepath.Join(dir, "bar.json")
	if !readFile(b.file, &b.s) {
		b.s = barStock{}
	}
	return b
}

// saveLocked replaces the file in one step.
func (b *bar) saveLocked() error {
	if b.file == "" {
		return nil
	}
	return replaceFile(b.file, b.s)
}

func night(t time.Time) string { return t.Add(-nightEnds * time.Hour).Format(time.DateOnly) }

// stock returns what there is now. Last night's mixers are gone.
func (b *bar) stock() barStock {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.freshenLocked()
	s := b.s
	s.Alcohol, s.Mixers = append([]string{}, s.Alcohol...), append([]string{}, s.Mixers...)
	return s
}

func (b *bar) freshenLocked() {
	if now := b.now(); len(b.s.Mixers) > 0 && night(now) != night(b.s.Mixed) && now.Sub(b.s.Mixed) > mixerRest {
		b.s.Mixers = nil
	}
}

func plainName(s string) string {
	k := " " + split(s).keys() + " "
	for _, w := range []string{"a", "an", "the", "some", "of", "bottle", "bottles", "can", "cans", "carton", "cartons", "bag", "bags", "bunch", "bunches", "pack", "packs", "fresh", "my", "our"} {
		k = strings.ReplaceAll(k, " "+w+" ", " ")
	}
	k = strings.TrimSpace(k)
	if len(k) > 4 && strings.HasSuffix(k, "s") && !strings.HasSuffix(k, "ss") {
		k = k[:len(k)-1] // "Limes" and "lime".
	}
	return k
}

func has(list []string, name string) bool {
	return slices.ContainsFunc(list, func(s string) bool { return plainName(s) == plainName(name) })
}

func addTo(list []string, names []string) (out, added []string) {
	for _, n := range names {
		n = short(strings.Trim(strings.TrimSpace(n), ".;:"), 40)
		if n != "" && strings.Trim(plainName(n), "0123456789 ") != "" && !has(list, n) && len(list) < maxStock {
			list, added = append(list, n), append(added, n)
		}
	}
	return list, added
}

// takeFrom removes name. If several could be meant, it returns them instead.
func takeFrom(list []string, name string) (out []string, gone string, which []string) {
	key := plainName(name)
	if key == "" {
		return list, "", nil
	}
	for i, s := range list {
		if plainName(s) == key {
			return slices.Delete(slices.Clone(list), i, i+1), s, nil
		}
	}
	for _, s := range list { // "Rum" for "white rum", or "Tito's vodka" for "vodka".
		if k := " " + plainName(s) + " "; strings.Contains(k, " "+key+" ") || strings.Contains(" "+key+" ", k) {
			which = append(which, s)
		}
	}
	if len(which) == 1 {
		i := slices.Index(list, which[0])
		return slices.Delete(slices.Clone(list), i, i+1), which[0], nil
	}
	return list, "", which
}

func names(list string) (out []string) {
	for _, n := range strings.Split(strings.ReplaceAll(list, " and ", ","), ",") {
		n, more, ended := strings.Cut(strings.TrimSpace(n), ". ")
		if n = strings.TrimSpace(n); len(strings.Fields(n)) > 5 {
			break // That is talk, not a drink.
		}
		if n != "" {
			out = append(out, n)
		}
		if ended && more != "" {
			break
		}
	}
	return out
}

func spokenList(list []string) string {
	switch n := len(list); n {
	case 0:
		return "nothing"
	case 1:
		return list[0]
	default:
		return strings.Join(list[:n-1], ", ") + " and " + list[n-1]
	}
}

var mixerWords = []string{" juice ", " soda ", " water ", " tonic ", " cola ", " coke ", " sprite ", " ginger ", " syrup ", " cream ", " coconut ", " milk ", " sugar ", " salt ", " ice ", " mint ", " basil ", " lime ", " limes ", " lemon ", " lemons ",
	" orange ", " oranges ", " pineapple ", " cranberry ", " grenadine ", " cherry ", " cherries ", " olive ", " olives ", " berries ", " strawberries ", " cucumber ", " egg ", " eggs ", " honey ", " coffee ", " tea ", " fruit ", " puree ", " lemonade ", " seltzer ", " mixer ", " mixers "}

var (
	wholeList   = []string{" everything ", " all ", " list ", " rest ", " shopping ", " it ", " them ", " those "}
	boughtSmall = set("i", "ive", "we", "weve", "just", "have", "bought", "got", "picked", "up", "grabbed", "found", "everything", "all", "on", "from", "in", "the", "a", "an", "of", "my", "our", "that", "it", "them", "those", "list", "shopping", "rest",
		"and", "also", "plus", "too", "now", "okay", "ok", "so", "hey", "venus", "store", "at", "for", "tonight", "today", "party", "was", "is", "done", "with", "thats", "stuff", "things", "items", "im", "back", "you", "said", "told", "me", "to", "get", "yes", "finally", "here", "home", "already", "then", "went")
)

const moreBought = "\n\n(They got everything on their shopping list. Did they also name a drink or mixer they got besides? Reply only with BAR: ALCOHOL and MIXERS parts for those, such as BAR: ALCOHOL mezcal | MIXERS cola, or with NONE.)"

// alsoNamed reports whether they named something while Gemini passed on only
// that they bought the list.
func alsoNamed(what, said string) bool {
	return strings.Trim(what, " .:|") == "BOUGHT" && namesGoods(said)
}

func namesGoods(said string) bool {
	return slices.ContainsFunc(split(said), func(w word) bool { return w.key != "" && !boughtSmall[w.key] })
}

// bought sorts out "BOUGHT mezcal", which names things instead of standing alone.
// The whole list counts only if they said so.
func (b *bar) bought(what, said string) string {
	if strings.Contains(what, "BOUGHT") && mentions(said, wholeList) && !namesGoods(said) {
		return "BOUGHT" // Any names are from earlier.
	}
	var out []string
	list := b.stock().List
	for _, part := range strings.Split(what, "|") {
		part = strings.TrimSpace(part)
		rest, ok := strings.CutPrefix(part, "BOUGHT")
		named := names(strings.Trim(rest, " :."))
		if ok && len(named) == 0 && !mentions(said, wholeList) {
			continue // They bought something, but didn't say it was all of it.
		}
		if !ok || len(named) == 0 {
			out = append(out, part)
			continue
		}
		var alcohol, mixers []string
		for _, n := range named {
			if k := plainName(n); k == "everything" || k == "all" || strings.HasSuffix(k, "list") {
				continue
			}
			if mixes := mentions(n, mixerWords); list != nil && has(itemNames(list.Mixers), n) || mixes && (list == nil || !has(itemNames(list.Alcohol), n)) {
				mixers = append(mixers, n)
			} else {
				alcohol = append(alcohol, n)
			}
		}
		if len(alcohol) > 0 {
			out = append(out, "ALCOHOL "+strings.Join(alcohol, ", "))
		}
		if len(mixers) > 0 {
			out = append(out, "MIXERS "+strings.Join(mixers, ", "))
		}
		if mentions(said, wholeList) {
			out = append(out, "BOUGHT")
		}
	}
	if i := slices.Index(out, "BOUGHT"); i >= 0 {
		out = append(slices.DeleteFunc(out, func(s string) bool { return s == "BOUGHT" }), "BOUGHT") // Once.
	}
	return strings.Join(out, " | ")
}

// crossOffLocked takes what is there now off the shopping list.
func (b *bar) crossOffLocked() {
	if b.s.List == nil {
		return
	}
	l := *b.s.List
	var signs []string
	keep := func(list []string, from int) (out []string) {
		for i, n := range list {
			if name, _, _ := strings.Cut(n, ","); !has(b.s.Alcohol, name) && !has(b.s.Mixers, name) {
				out = append(out, n)
				if from+i < len(l.Signs) {
					signs = append(signs, l.Signs[from+i])
				}
			}
		}
		return out
	}
	alcohol := keep(l.Alcohol, 0)
	l.Mixers = keep(l.Mixers, len(l.Alcohol))
	l.Alcohol, l.Signs = alcohol, signs
	if b.s.List = &l; len(l.items()) == 0 {
		b.s.List = nil
	}
}

// rejoin repairs "OUT | lime juice" and "OUT gin | lime juice", where Gemini put
// a | between things that belong together.
func rejoin(what, said string) string {
	parts, last := strings.Split(what, "|"), ""
	for i, part := range parts {
		part = strings.TrimSpace(part)
		word, _, _ := strings.Cut(part, " ")
		switch w := strings.Trim(word, ":."); {
		case w == "ALCOHOL" || w == "MIXERS" || w == "OUT":
			last = w
		case last == "" || w == "" || w == strings.ToUpper(w) || len(strings.Fields(part)) > 5 || shared(part, said) == 0:
		case last == "ALCOHOL" && mentions(part, mixerWords):
			parts[i] = " MIXERS " + part + " "
		default:
			parts[i] = " " + last + " " + part + " "
		}
	}
	return strings.Join(parts, "|")
}

var barQuestion = regexp.MustCompile(`^(?:so |and |okay |ok )*(?:what|which) (alcohol|liquor|liquors|booze|spirits|mixers) (?:(?:do|did) (?:i|we) (?:still |currently )?have|have (?:i|we) got|(?:i|we) have|is there|are there|is|are)(?: (?:left|now|right now|still|tonight|here|at home|in my bar|in our bar|in the bar))*$`)

// barAsked reads "what alcohol do I have?". Core has the list, while Gemini
// sometimes adds a bottle from earlier that is gone by now.
func barAsked(text string) (what string, ok bool) {
	m := barQuestion.FindStringSubmatch(commandWords(text).keys())
	if m == nil || strings.HasSuffix(m[0], " is") || strings.HasSuffix(m[0], " are") {
		return "", false
	}
	if m[1] == "mixers" {
		return "MIXERS", true
	}
	return "ALCOHOL", true
}

// onlyNow drops changes Gemini repeats from earlier. If it names something from
// this message, anything it adds that isn't in the message is a repeat.
func onlyNow(what, said string) string {
	if mentions(said, []string{" it ", " its ", " thats ", " that ", " them ", " those ", " these ", " both ", " usual ", " same "}) {
		return what
	}
	what = rejoin(what, said)
	parts, kept := strings.Split(what, "|"), []string{}
	named := false
	for _, part := range parts {
		word, rest, _ := strings.Cut(strings.TrimSpace(part), " ")
		if !slices.Contains([]string{"ALCOHOL", "MIXERS", "OUT"}, strings.Trim(strings.ToUpper(word), ":")) {
			kept = append(kept, part)
			continue
		}
		var now []string
		for _, n := range names(rest) {
			if shared(n, said) > 0 {
				now = append(now, n)
			}
		}
		if len(now) > 0 {
			named = true
			kept = append(kept, word+" "+strings.Join(now, ", "))
		}
	}
	if !named {
		return what // They used another word for it, such as seltzer.
	}
	return strings.Join(kept, "|")
}

var barNotSaved = errors.New("I couldn't save that, so your bar hasn't changed. Check Core's data folder.")

// change does what BAR: asks, and says what really changed.
func (b *bar) change(what string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.freshenLocked()
	before := b.s
	var alcohol, mixers, gone, missing, missed, said []string
	mixed, noList, ask := false, false, ""
	for _, part := range strings.Split(what, "|") {
		part = strings.TrimSpace(part)
		word, rest, _ := strings.Cut(part, " ")
		var added []string
		switch strings.Trim(strings.ToUpper(word), ":.") {
		case "ALCOHOL":
			b.s.Alcohol, added = addTo(b.s.Alcohol, names(rest))
			alcohol = append(alcohol, added...)
			said = append(said, "")
		case "MIXERS":
			b.s.Mixers, added = addTo(b.s.Mixers, names(rest))
			mixers, mixed = append(mixers, added...), true
			said = append(said, "")
		case "NO":
			b.s.Mixers, mixed = nil, true
			said = append(said, "Your mixers are cleared.")
		case "BOUGHT":
			if b.s.List == nil {
				noList = true // Anything else they said still counts.
				continue
			}
			plain := func(list []string) (out []string) {
				for _, l := range list {
					n, _, _ := strings.Cut(l, ",")
					out = append(out, n)
				}
				return out
			}
			b.s.Alcohol, added = addTo(b.s.Alcohol, plain(b.s.List.Alcohol))
			alcohol = append(alcohol, added...)
			b.s.Mixers, added = addTo(b.s.Mixers, plain(b.s.List.Mixers))
			mixers, mixed = append(mixers, added...), true
			b.s.List = nil
			said = append(said, "")
		case "OUT":
			for _, n := range names(rest) {
				var took string
				var which []string
				if b.s.Mixers, took, which = takeFrom(b.s.Mixers, n); took != "" {
					mixed = true
				} else if len(which) == 0 {
					b.s.Alcohol, took, which = takeFrom(b.s.Alcohol, n)
				}
				switch {
				case took != "":
					gone = append(gone, took)
				case len(which) > 0:
					ask = "Which one are you out of: " + strings.Join(which, " or ") + "?"
				default:
					missing = append(missing, n)
				}
			}
			said = append(said, "")
		default:
			if part != "" {
				missed = append(missed, "“"+strings.ToLower(part)+"”")
			}
		}
	}
	if len(said) == 0 && !noList {
		return "I'm not sure what changed in your bar.", nil
	}
	if mixed {
		b.s.Mixed = b.now()
	}
	if len(alcohol)+len(mixers) > 0 {
		b.crossOffLocked()
	}
	if err := b.saveLocked(); err != nil {
		log.Printf("save the bar: %v", err)
		b.s = before
		return "", homeSays{barNotSaved.Error()}
	}
	out := strings.TrimSpace(strings.Join(slices.Compact(said), " "))
	tell := func(s string) { out = strings.TrimSpace(out + " " + s) }
	if len(alcohol) > 0 {
		tell("Added " + spokenList(alcohol) + " to your bar.")
	}
	if len(mixers) > 0 {
		tell("Added " + spokenList(mixers) + " to tonight's mixers.")
	}
	if len(gone) > 0 {
		tell("Okay, you're out of " + spokenList(gone) + ".")
	}
	if len(missing) > 0 {
		tell("I didn't have " + spokenList(missing) + " down.")
	}
	if len(missed) > 0 {
		tell("I didn't catch " + spokenList(missed) + ".")
	}
	if noList {
		tell("There's no shopping list right now.")
	}
	if ask != "" {
		tell(ask)
	}
	if out == "" {
		out = "I already had that down."
	}
	return out, nil
}

func (s barStock) describe() string {
	alcohol, mixers := "none that you know of", "none that you know of"
	if len(s.Alcohol) > 0 {
		alcohol = strings.Join(s.Alcohol, ", ")
	}
	if len(s.Mixers) > 0 {
		mixers = strings.Join(s.Mixers, ", ")
	}
	return " Alcohol they have at home: " + alcohol + ". Mixers they have tonight: " + mixers + ". These lists are up to date, so they win over anything said earlier."
}

func (s barStock) style() string {
	out := s.describe()
	if s.List != nil {
		out += " Their shopping list for " + s.List.Want + ": " + s.List.text() + "."
	}
	return out + barStyle
}

func (l *shopping) items() []string {
	return append(append([]string{}, l.Alcohol...), l.Mixers...)
}

func (l *shopping) text() string {
	if len(l.items()) == 0 {
		return "nothing, they have it all"
	}
	return strings.Join(l.items(), "; ")
}

func (l *shopping) details() string {
	out := "Shopping list: " + l.Want + "\nDrinks: " + l.Drinks
	for _, part := range []struct {
		name string
		list []string
	}{{"Alcohol to get", l.Alcohol}, {"Mixers to get", l.Mixers}, {"You already have", l.Have}} {
		if len(part.list) > 0 {
			out += "\n\n" + part.name + ":\n- " + strings.Join(part.list, "\n- ")
		}
	}
	return out
}

// readShopping leaves out what is already there. Core checks that itself.
func readShopping(want, text string, s barStock) (*shopping, bool) {
	l := &shopping{Want: want}
	var mixers []string
	section, needed := "", 0
	for _, row := range strings.Split(text, "\n") {
		row = strings.TrimSpace(strings.Trim(strings.TrimSpace(row), "*#"))
		head, value, _ := strings.Cut(row, ":")
		switch h := strings.ToUpper(strings.TrimSpace(head)); h {
		case "DRINKS":
			l.Drinks = short(strings.TrimSpace(value), 200)
			continue
		case "ALCOHOL", "MIXERS":
			section = h
			continue
		}
		full, sign, _ := strings.Cut(row, "|")
		full = short(strings.TrimSpace(strings.TrimLeft(full, "-•* ")), 80)
		if len(full) > 6 && strings.EqualFold(full[:6], "fresh ") {
			full = full[6:]
		}
		name, _, _ := strings.Cut(full, ",")
		if name == "" || section == "" || needed >= 40 {
			continue
		}
		needed++
		if sign = strings.TrimSpace(sign); sign == "" || len(sign) > 12 && len(name) <= boardCols {
			sign = strings.ToUpper(name) // Gemini cuts long ones in the middle of a word.
		}
		switch {
		case has(s.Alcohol, name) || has(s.Mixers, name):
			l.Have = append(l.Have, name)
		case section == "ALCOHOL":
			l.Alcohol, l.Signs = append(l.Alcohol, full), append(l.Signs, sign)
		default:
			l.Mixers, mixers = append(l.Mixers, full), append(mixers, sign)
		}
	}
	l.Signs = append(l.Signs, mixers...)
	return l, needed > 1
}

/* ---------- Requests ---------- */

func (p *panel) shop(ctx context.Context, x *exchange, want string) (string, error) {
	if !p.canPlan() {
		return "", noGemini
	}
	s := p.bar.stock()
	ask := "They want: " + want + "\nTheir words: " + x.Question + "\n" + strings.TrimSpace(s.describe())
	if s.List != nil {
		ask += "\nThe list they have now, in case this changes it: " + s.List.details()
	}
	for range 2 {
		text, err := p.lookups.write(ctx, shopRules, ask)
		if err != nil {
			return "", err
		}
		l, ok := readShopping(want, text, s)
		if !ok {
			continue
		}
		p.bar.mu.Lock()
		old := p.bar.s.List
		p.bar.s.List = l
		if err = p.bar.saveLocked(); err != nil {
			p.bar.s.List = old
		}
		p.bar.mu.Unlock()
		if err != nil {
			log.Printf("save the bar: %v", err)
			return "", homeSays{barNotSaved.Error()}
		}
		x.Details = l.details()
		said := "For " + spokenList(names(strings.TrimSuffix(l.Drinks, "."))) + ", "
		if len(l.items()) == 0 {
			return said + "you already have everything.", nil
		}
		if len(l.Alcohol) > 0 {
			said += "get " + spokenList(itemNames(l.Alcohol))
			if len(l.Mixers) > 0 {
				said += ", and for mixers "
			}
		} else {
			said += "you have the alcohol. For mixers, get "
		}
		said += spokenList(itemNames(l.Mixers))
		if len(l.Mixers) == 0 {
			said = strings.TrimSuffix(said, "nothing")
		}
		said = strings.TrimSpace(said) + "."
		if len(l.Have) > 0 {
			said += " You already have " + spokenList(l.Have) + "."
		}
		return said, nil
	}
	return "", blocked
}

func itemNames(list []string) (out []string) {
	for _, l := range list {
		n, _, _ := strings.Cut(l, ",")
		out = append(out, n)
	}
	return out
}

// barPages is a list for the board. ok is false if what isn't one of the bar's.
func (p *panel) barPages(what string) (pages *pager, empty string, ok bool) {
	s := p.bar.stock()
	items := func(list []string) (out []item) {
		for _, n := range list {
			out = append(out, item{n, n, n})
		}
		return out
	}
	switch {
	case strings.HasPrefix(what, "SHOPPING"):
		if s.List == nil || len(s.List.items()) == 0 {
			return nil, "There's nothing on the shopping list.", true
		}
		var list []item
		for i, n := range itemNames(s.List.items()) {
			list = append(list, item{n, n, s.List.Signs[min(i, len(s.List.Signs)-1)]})
		}
		return pagesOf("shopping list", list, s.List.text()), "", true
	case strings.HasPrefix(what, "ALCOHOL"):
		if len(s.Alcohol) == 0 {
			return nil, "You haven't told me about any alcohol yet.", true
		}
		return pagesOf("alcohol", items(s.Alcohol), spokenList(s.Alcohol)), "", true
	case strings.HasPrefix(what, "MIXERS"):
		if len(s.Mixers) == 0 {
			return nil, "You haven't told me tonight's mixers yet.", true
		}
		return pagesOf("mixers", items(s.Mixers), spokenList(s.Mixers)), "", true
	}
	return nil, "", false
}

func (p *panel) readBar(w http.ResponseWriter, _ *http.Request, _ *session) {
	s := p.bar.stock()
	send(w, http.StatusOK, map[string]any{"alcohol": s.Alcohol, "mixers": s.Mixers, "list": s.List, "saved": p.bar.file != ""})
}

// changeBar is for the page's buttons, without Gemini.
func (p *panel) changeBar(w http.ResponseWriter, r *http.Request, s *session) {
	var body struct {
		Do   string `json:"do"` // alcohol, mixers or out
		Name string `json:"name"`
	}
	if !receive(w, r, &body) {
		return
	}
	do := map[string]string{"alcohol": "ALCOHOL", "mixers": "MIXERS", "out": "OUT"}[body.Do]
	if do == "" || strings.TrimSpace(body.Name) == "" || len(body.Name) > 300 || strings.ContainsAny(body.Name, "|\n") {
		fail(w, http.StatusBadRequest, "Type what you have.")
		return
	}
	if _, err := p.bar.change(do + " " + body.Name); err != nil {
		fail(w, http.StatusInternalServerError, explain(err))
		return
	}
	p.hub.log("info", "Changed the bar")
	p.readBar(w, r, s)
}
