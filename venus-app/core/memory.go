package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Everyone talks to Venus in one shared conversation. It remembers what was
// really said, done and shown, so "why?", "the second one" and "change it to 8"
// make sense. Whatever is on the board counts as said for as long as it's up.

const (
	contextLife = 3 * time.Hour // After the last exchange. Long enough to cook something slowly.
	keepTurns   = 60
	keepBytes   = 16 << 10 // Of answers, newest first.
	keepShown   = 5
	turnText    = 1800 // Bytes of one answer to remember.
)

// referStyle goes with every question.
const referStyle = "\n\n(Work out what they mean before answering. Something they name wins, wherever it came up. Words like “the board”, “up there” or “that sign” mean the board. " +
	"What they are working on step by step is still going, however long ago it was mentioned, and other questions don't end it. " +
	"Otherwise words like it, that, they, why and “what about” continue the latest thing said in the last few minutes, or the board if nothing was. “The second one” means the second item in the latest list, in its order. " +
	"A question that is complete by itself is a new topic: answer it without the earlier ones. If two meanings fit equally well, ask one short question. " +
	"Give new information instead of repeating what they were already told. If the conversation and the board don't hold the answer, don't say it is unknown unless you looked it up. " +
	"Don't end with an offer or a question, unless you need the answer. Never say you changed, added, saved, set or scheduled anything, except with the replies below.%s)"

// editStyle is added while a message of Venus's is up.
const editStyle = " If they want the message on the board itself changed, reply only with EDIT: and its complete new text, keeping everything they didn't ask to change, such as EDIT: DINNER AT 8. Never use EDIT: when they ask to see something new, such as the ingredients for a dish. " +
	"It has room for 3 lines of 16 characters." + keepStyle

const keepStyle = " To keep what is on the board up longer, reply only with KEEP: and a number of minutes from now, or KEEP: ALWAYS."

// turn is one exchange as Venus should remember it.
type turn struct {
	asked, said string
	live        bool
	at          time.Time
}

// shown is what is behind a message on the board.
type shown struct {
	lines  []string
	asked  string
	answer string // The full answer. The board has room for only a few words.
	live   bool
	at     time.Time
}

type conversation struct {
	turn chan struct{} // Holds one request at a time.

	mu        sync.Mutex
	last      time.Time
	turns     []turn
	guides    []*guide // The current one is last.
	pager     *pager   // The list on the board. Replaced, never changed.
	shown     []shown
	lastText  string // The last answer, for "show me that".
	lastBrief string
	exchanges []exchange
	version   int // Counts changes, so every open page can catch up.
}

func newConversation() *conversation { return &conversation{turn: make(chan struct{}, 1)} }

// current is how many exchanges the next question can refer to. Hold mu.
func (c *conversation) current() int {
	if time.Since(c.last) > contextLife {
		return 0
	}
	return len(c.turns)
}

// memory reports how many questions are remembered, for how long, and version.
func (c *conversation) memory() (questions, ms, version int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := c.current(); n > 0 {
		return n, int(time.Until(c.last.Add(contextLife)).Milliseconds()), c.version
	}
	return 0, 0, c.version
}

func (c *conversation) past() []turn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current() == 0 {
		c.turns, c.guides = nil, nil
	}
	return append([]turn(nil), c.turns...)
}

func short(s string, most int) string {
	if len(s) <= most {
		return s
	}
	return strings.ToValidUTF8(s[:most], "") + "…"
}

// record keeps an exchange, including one that failed: "why not?" is a fair
// question.
func (c *conversation) record(x exchange, failure string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = time.Now()
	story := x.Answer
	if len(x.Board) > 1 {
		story = boardOrder(x.Board, x.Answer)
		if x.To == "board" {
			x.said = story // They saw the board, and never heard the rest.
		}
	}
	// Notes go with the question. In the answer, Gemini would start copying them.
	asked, said := x.Question, x.Answer
	if x.said != "" {
		said = x.said
	}
	if failure != "" {
		said = "That didn't work. " + failure
	} else if len(x.Board) > 0 {
		asked += "\n(The answer went on the board as: " + strings.Join(x.Board, " / ") + ")"
	}
	if x.forget {
		c.turns, c.guides, c.lastText, c.lastBrief = nil, nil, "", ""
	} else if x.drop {
		c.turns = c.turns[:max(len(c.turns)-1, 0)]
	} else {
		c.turns = append(c.turns, turn{asked, short(said, turnText), x.live, time.Now()})
		if len(c.turns) > keepTurns {
			c.turns = append([]turn(nil), c.turns[1:]...)
		}
		size := 0
		for i := len(c.turns) - 1; i >= 0; i-- {
			if size += len(c.turns[i].asked) + len(c.turns[i].said); size > keepBytes {
				c.turns = append([]turn(nil), c.turns[i+1:]...)
				break
			}
		}
	}
	if failure != "" {
		return
	}
	if len(x.Board) > 0 {
		s := shown{x.Board, x.Question, short(story, turnText), x.live, time.Now()}
		if x.about != nil {
			s = *x.about
			s.lines = x.Board
		}
		c.shown = append(c.shown, s)
		if len(c.shown) > keepShown {
			c.shown = append([]shown(nil), c.shown[1:]...)
		}
	}
	if x.repeatable {
		c.lastText, c.lastBrief = x.Answer, x.brief
	}
	c.exchanges = append(c.exchanges, x)
	if len(c.exchanges) > keepExchanges {
		c.exchanges = append([]exchange(nil), c.exchanges[1:]...)
	}
	c.version++
}

func (c *conversation) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.guides = nil
	c.exchanges, c.turns, c.lastText, c.lastBrief = nil, nil, "", ""
	c.version++
}

// guide is what they are working on, or nil.
func (c *conversation) guide() *guide {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.guides) == 0 || time.Since(c.last) > contextLife && time.Since(c.guides[len(c.guides)-1].at) > contextLife {
		return nil
	}
	g := *c.guides[len(c.guides)-1]
	return &g
}

func (c *conversation) otherGuides() (out []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, g := range c.guides[:max(len(c.guides)-1, 0)] {
		out = append(out, g.title)
	}
	return out
}

func (c *conversation) keepGuide(g *guide, instead bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if instead && len(c.guides) > 0 {
		c.guides = c.guides[:len(c.guides)-1]
	}
	if c.guides = append(c.guides, g); len(c.guides) > keepGuides {
		c.guides = append([]*guide(nil), c.guides[1:]...)
	}
}

// switchGuide makes an earlier guide the current one again.
func (c *conversation) switchGuide(title string) *guide {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, g := range c.guides {
		if letters(g.title) == letters(title) {
			c.guides = append(append(append([]*guide(nil), c.guides[:i]...), c.guides[i+1:]...), g)
			copied := *g
			return &copied
		}
	}
	return nil
}

func (c *conversation) atStep(g *guide, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.guides) > 0 && c.guides[len(c.guides)-1].title == g.title {
		c.guides[len(c.guides)-1].step, c.guides[len(c.guides)-1].at = n, time.Now()
	}
}

// behind finds what a message on the board was about. An older one can come
// back when a timed one ends.
func (c *conversation) behind(text string) (shown, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.shown) - 1; i >= 0; i-- {
		if letters(strings.Join(c.shown[i].lines, "")) == letters(text) {
			return c.shown[i], true
		}
	}
	return shown{}, false
}

/* ---------- What a question can refer to ---------- */

type recall struct {
	turns []turn
	board string // In words, for Gemini.
	shown shown  // What is behind the board, if Venus knows.
	ours  bool   // The board has a message of Venus's.
	made  bool   // It is a step, a list or a timer.
	extra string // The guide and timers.
}

func (p *panel) recall(ctx context.Context) recall {
	r := recall{turns: p.chat.past()}
	if p.board == nil {
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	v := p.board.view(ctx)
	if v.Problem != "" {
		r.board = "The board can't be read right now."
		return r
	}
	rows := []string{}
	for _, l := range v.Lines {
		if l = strings.TrimSpace(l); l != "" {
			rows = append(rows, l)
		}
	}
	text := strings.Join(rows, " / ")
	switch v.Source {
	case "blank":
		r.board = "The board is blank."
		return r
	case "app":
		r.board = fmt.Sprintf("The board is running the %s app and shows: %s.", v.App, text)
		return r
	}
	r.ours = v.Source == "venus"
	r.made = r.ours && p.board.isMade()
	r.board = "The board shows: " + text + "."
	if v.Until != nil {
		r.board += " It comes down in about " + count(max(1, int(time.Until(*v.Until).Minutes()+.5)), "minute") + "."
	}
	if s, ok := p.chat.behind(strings.Join(v.Lines, "")); ok {
		r.shown = s
		r.board += fmt.Sprintf(" It went up %s ago, when they asked: “%s”", ago(time.Since(s.at)), s.asked)
		if letters(s.answer) != letters(strings.Join(s.lines, "")) {
			r.board += " What it is about, in the same order:\n" + s.answer
		}
	} else if !r.ours {
		r.board += " Something else put that there, such as a welcome for a guest."
	}
	return r
}

// boardOrder lists the stories behind a rundown the way the board shows them,
// so "the last one" is the last one they can see.
func boardOrder(rows []string, answer string) string {
	stories := strings.Split(answer, "\n")
	if len(stories) < 2 {
		return answer
	}
	used := make([]bool, len(stories))
	var out []string
	for _, row := range rows {
		best, most := -1, 0
		for i, s := range stories {
			if n := shared(row, s); n > most {
				best, most = i, n
			}
		}
		if best < 0 {
			return answer
		}
		if !used[best] { // One headline can take two rows.
			used[best] = true
			out = append(out, stories[best])
		}
	}
	var rest []string
	for i, s := range stories {
		if !used[i] {
			rest = append(rest, s)
		}
	}
	if len(rest) > 0 {
		out = append(out, "(Not on the board, so don't count these: "+strings.Join(rest, " ")+")")
	}
	return strings.Join(out, "\n")
}

// shared counts the words of a headline that a story has, in any form, such as
// "hacked" and "hackers".
func shared(row, story string) (n int) {
	stem := func(key string) string { return string([]rune(key)[:min(len([]rune(key)), 4)]) }
	has := map[string]bool{}
	for _, w := range split(story) {
		has[stem(w.key)] = true
	}
	for _, w := range split(row) {
		if len(w.key) > 1 && has[stem(w.key)] {
			n++
		}
	}
	return n
}

func ago(d time.Duration) string {
	if d < time.Minute {
		return "a moment"
	}
	if d < time.Hour {
		return count(int(d.Minutes()), "minute")
	}
	return count(int(d.Hours()), "hour")
}

func (r recall) messages() (out []message) {
	for _, t := range r.turns {
		asked := t.asked
		if since := time.Since(t.at); since > 2*time.Minute {
			asked += "\n(That was " + ago(since) + " ago.)"
		}
		out = append(out, line("user", asked), line("model", t.said))
	}
	return out
}

// style is what to add to a question. fresh is for a new message, which
// replaces what the board shows.
func (r recall) style(fresh bool) string {
	more := ""
	if r.board != "" {
		more = " " + r.board
	}
	if fresh {
		more += " What they want on the board now replaces all of that, so write only the new message."
	} else if r.made {
		more += keepStyle
	} else if r.ours {
		more += editStyle
	}
	return fmt.Sprintf(referStyle, more+r.extra)
}

// known is what the listener has already heard, for the web search.
func (r recall) known() string {
	var out []string
	if r.shown.answer != "" {
		out = append(out, "On the board: "+r.shown.answer)
	}
	for _, t := range r.turns[max(0, len(r.turns)-2):] {
		out = append(out, "They asked: "+t.asked+"\nThey were told: "+t.said)
	}
	return strings.Join(out, "\n")
}

// live reports whether the latest topic came from outside.
func (r recall) live() bool {
	if n := len(r.turns); n > 0 {
		return r.turns[n-1].live
	}
	return r.shown.live
}

// working describes the guide and the timers, and what Gemini may do with them.
func (p *panel) working(onBoard bool) (s string) {
	if p.canPlan() {
		s = planStyle
	}
	if g := p.chat.guide(); g != nil {
		s += g.style(p.chat.otherGuides(), onBoard)
	}
	s += p.timers.describe() + timerStyle + p.plans.describe() + fmt.Sprintf(planStyleNow, time.Now().Format("Monday 2006-01-02 15:04")) + p.bar.stock().style()
	if onBoard {
		s += " To show timers on the board, reply only with TIMER: SHOW and its name. To show a list of drinks on it, reply only with SHOW: ALCOHOL, SHOW: MIXERS or SHOW: SHOPPING LIST."
	}
	return s
}

// recollect looks up, once, everything the question could refer to.
func (p *panel) recollect(ctx context.Context, x *exchange) {
	if x.recall == nil {
		r := p.recall(ctx)
		r.extra = p.working(x.toBoard)
		x.recall = &r
	}
}

// consult asks Gemini with everything it may need to understand the question.
func (p *panel) consult(ctx context.Context, x *exchange, text, style string) (string, error) {
	p.recollect(ctx, x)
	return consult(ctx, p.respond, x.recall.messages(), text, style+x.recall.style(strings.HasPrefix(style, putStyle)))
}

/* ---------- Words about the conversation ---------- */

var (
	// The first list drops the last question. Only the second ends it all, so
	// "never mind" can't lose a recipe halfway.
	dropWords = set("never mind", "nevermind", "forget it", "forget that", "forget about it", "new topic", "new subject", "change the subject",
		"something else", "talk about something else", "never mind that")
	forgetWords = set("new conversation", "start a new conversation", "clear the conversation", "forget everything", "start fresh")
	moreWords   = []string{" tell me more ", " more about ", " more on ", " more detail ", " more details ", " more information ", " more info ", " go deeper ", " elaborate ", " expand on "}
)

func wantsToForget(text string) bool { return forgetWords[commandWords(text).keys()] }
func wantsToDrop(text string) bool   { return dropWords[commandWords(text).keys()] }

// claims spots Gemini saying it did something. Only Core does things, so that
// is never true.
func claims(question, reply string) bool {
	if mentions(question, []string{" did you ", " have you ", " what did ", " when did "}) {
		return false
	}
	w := split(reply)
	n := w.opens(phrases("got it", "sure", "sure thing", "okay", "ok", "done", "alright", "all right", "no problem", "of course", "absolutely"))
	w = w[n:]
	return w.opens(claimWords) > 0
}

var claimWords = func() (out [][]string) {
	for _, who := range []string{"ive", "i have", "i", "ive just", "ive now", "i will", "ill", "i have now"} {
		for _, did := range []string{"updated", "changed", "added", "removed", "set", "turned", "put", "moved", "extended", "scheduled", "saved", "switched", "dimmed", "noted", "marked", "crossed", "remembered", "remember", "kept", "keep", "update", "change", "add"} {
			out = append(out, strings.Fields(who+" "+did))
		}
	}
	return out
}()

// statement drops a closing "Would you like…?", which nobody wants on a board.
func statement(text string) string {
	t := strings.TrimSpace(text)
	for strings.HasSuffix(t, "?") {
		i := max(strings.LastIndex(t[:len(t)-1], ". "), strings.LastIndex(t[:len(t)-1], "! "), strings.LastIndex(t[:len(t)-1], "? "), strings.LastIndex(t[:len(t)-1], ".\n"))
		if i < 0 {
			return text
		}
		t = strings.TrimSpace(t[:i+1])
	}
	return t
}

// withoutOffer drops a closing "Would you like me to…?". A question Venus needs
// answered stays.
func withoutOffer(text string) string {
	kept := statement(text)
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), kept))
	if kept == text || split(rest).opens(phrases("would you like", "do you want", "want me", "shall i", "should i", "can i help", "is there anything", "want to know", "do you need")) == 0 {
		return text
	}
	return kept
}

/* ---------- Changing the board ---------- */

var notOurs = errors.New("There's no message of mine on the board to change.")

// changeMessage carries out EDIT: and KEEP:. ok is false if reply is neither.
func (p *panel) changeMessage(ctx context.Context, x *exchange, reply string) (said string, ok bool, err error) {
	_, text, edit := strings.Cut(reply, "EDIT:")
	_, keep, longer := strings.Cut(reply, "KEEP:")
	if !edit && !longer {
		return "", false, nil
	}
	if p.board == nil {
		return "", true, boardError{boardUnset}
	}
	lines, until := p.board.ours()
	if lines == nil || x.recall == nil || !x.recall.ours {
		return "", true, boardError{notOurs}
	}
	seconds := -1
	if !until.IsZero() {
		seconds = max(int(time.Until(until).Minutes()+.5), 1) * 60
	}
	about := x.recall.shown
	made := x.recall.made
	if edit && made {
		return "I can't change that part of the board by hand. Tell me what to change in the recipe, or what to show.", true, nil
	}
	if edit {
		var cut bool
		if lines, cut = fitBoard(strings.ReplaceAll(text, " / ", "\n")); len(lines) == 0 {
			return "", true, boardError{errors.New("There's nothing in that the board can show.")}
		} else if cut {
			return "", true, boardError{errors.New("That doesn't fit on the board. It has room for 3 lines of 16 letters.")}
		}
	} else {
		if keep = strings.Trim(strings.TrimSpace(keep), "."); strings.EqualFold(keep, "ALWAYS") {
			seconds = -1
		} else if n, err := strconv.Atoi(strings.Fields(keep + " x")[0]); err == nil && n > 0 {
			seconds = min(n*60, maxBoardSeconds)
		} else {
			return "", true, boardError{errors.New("I'm not sure how long to keep it up.")}
		}
	}
	if err := p.board.show(ctx, lines, seconds); err != nil {
		return "", true, boardError{err}
	}
	if made {
		p.board.setMade()
	}
	p.hub.log("good", "Changed the message on the board")
	if about.lines != nil && (longer || about.live) {
		x.about = &about // The story behind it stays the same.
	}
	x.Board, x.Note = lines, "On the board "+lastingText(seconds)
	if edit {
		return "The board now says: " + strings.Join(lines, " ") + ".", true, nil
	}
	return "It stays up " + lastingText(seconds) + ".", true, nil
}
