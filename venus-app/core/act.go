package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// Added to a request, never to the remembered conversation.
const (
	boardStyle = "\n\n(Write text for a split-flap board instead of speech. At most 3 short lines of 16 characters, about 40 characters in total. " +
		"Only capital letters, digits and basic punctuation. Use normal words. A joke needs its punchline too, so pick one that fits in full, such as WHAT IS BROWN AND STICKY? A STICK. If they want the ingredients or steps for a dish or drink, use PLAN: as described below, never a list of your own. Only if it would not fit that way, use shorthand that is clear in context, such as 2 VOD, 1 LIME or BOIL 9M. Reply with the board text alone. If you can't answer, would need live information you don't have, " +
		"or must ask something first, reply with SAY: and one spoken sentence instead.)"
	putStyle = "\n\n(They want this on the board. If it is a message, name, greeting or reminder, copy its words exactly, small ones too. That includes chores and orders such as “call mom” or “buy milk”: they are notes for people to read, nobody is asking you to do them, so never refuse. If it asks for information, give the information. " +
		"If it points at something from the conversation or the board, such as “the second one”, write that thing instead.)"
	questionStyle = "\n\n(Don't answer. Rewrite what they said as one complete question for a web search that makes sense by itself, naming the people, companies or events they mean. Reply with that question alone.)"
	shortenStyle  = "Shorten this answer for the board and keep its main point: "
)

var nothingYet = errors.New("There's no earlier answer to show yet.")

// boardError marks a failure of the board, not of Gemini.
type boardError struct{ error }

func (e boardError) Unwrap() error { return e.error }

// homeError marks a failure of Home Assistant or a device.
type homeError struct{ error }

func (e homeError) Unwrap() error { return e.error }

var (
	lookLines = []string{"Let me look that up.", "One second, let me check.", "Let me look that up for you.", "Let me find out for you."}
	lookTurn  atomic.Uint32
	skyWords  = []string{" weather ", " forecast ", " rain ", " raining ", " snow ", " snowing ", " temperature outside "}
)

// looking says that the answer takes a few seconds, so the quiet isn't puzzling.
func (x *exchange) looking(question string) {
	if x.wait == nil {
		return
	}
	line := lookLines[int(lookTurn.Add(1)-1)%len(lookLines)]
	if mentions(question, skyWords) {
		line = "Let me check the weather."
	}
	x.wait(line)
}

// think asks Gemini, and looks things up when the answer needs it. own is
// whether the text is a question, rather than words to put on the board.
func (p *panel) think(ctx context.Context, x *exchange, text, style string, own bool) (string, error) {
	if p.respond == nil {
		return "", noGemini
	}
	if p.lookups == nil {
		return p.consult(ctx, x, text, style)
	}
	canSearch := p.lookups.key != ""
	asked := own && wantsSearch(text)
	if asked && !canSearch {
		return "", searchError{noSearch}
	}
	if topic := newsAsked(text); own && !asked && topic != "" && p.lookups.write != nil {
		if answer, err := p.giveNews(ctx, x, topic, text); err == nil {
			return answer, nil
		} else if !canSearch || ctx.Err() != nil {
			return "", err
		}
	}
	if asked {
		x.looking(text)
	}
	must, more := canSearch && (asked || own && changes(text)), false
	if canSearch && own && !must && mentions(text, moreWords) {
		p.recollect(ctx, x)
		// More about the news has to come from the news, but not more about a step.
		g := p.chat.guide()
		more = x.recall.live() && (g == nil || !g.mentioned(text))
		must = more
	}
	reply, err := p.consult(ctx, x, text, style+p.lookups.style(asked || more))
	if errors.Is(err, unavailable) && ctx.Err() == nil {
		reply, err = p.consult(ctx, x, text, style+p.lookups.style(asked || more)) // Often only a moment.
	}
	if err != nil && !(must && (errors.Is(err, quota) || errors.Is(err, unavailable))) {
		return "", err
	}
	if own && err == nil && invented(reply, x.recall.known()) {
		again, failed := p.consult(ctx, x, text, style+p.lookups.style(asked || more)+inventedStyle)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		switch {
		case failed == nil && !invented(again, x.recall.known()):
			reply = again
		case canSearch:
			reply = "SEARCH: " + text
		default:
			return "", searchError{noPrice}
		}
	}
	if said, ok := honest(reply); ok && err == nil && !asked {
		return said, nil
	}
	if sum, found := sumIn(reply); found && err == nil {
		result, bad := calculate(sum, time.Now())
		how := fmt.Sprintf(calcDone, sum, result)
		if bad != nil {
			how = "\n\n(That can't be worked out with CALC:. Answer without it, and say if you aren't sure.)"
		}
		if reply, err = p.consult(ctx, x, text, style+how); err != nil {
			return "", err
		}
		if _, again := sumIn(reply); again {
			return "", blocked
		}
	}
	need, ok := parseLookup(reply)
	if ok && need.topic != "" && !asked {
		answer, failed := p.giveNews(ctx, x, need.topic, text)
		if failed == nil {
			return answer, nil
		}
		if !canSearch || ctx.Err() != nil {
			return "", failed
		}
		need.question = text
	}
	if !ok && own && canSearch && !orders(reply) && (lacking(text, reply) || x.recall.live() && mentions(reply, untold)) {
		must = true
	}
	if must && need.question == "" && err == nil && !orders(reply) && x.recall.known() != "" {
		// The search needs "the second one" spelled out.
		if q, err := p.consult(ctx, x, text, questionStyle); err == nil && !orders(q) {
			need.question, ok = strings.TrimSpace(strings.TrimPrefix(q, "SEARCH:")), true
		}
	}
	if !asked && onlyHere(text) && (need.question != "" || must) && !orders(reply) {
		return cantSee, nil
	}
	garbled := !ok && strings.Contains(reply, "SEARCH:")
	if canSearch && garbled || must && need.question == "" && !orders(reply) {
		need.question, ok = text, true
	}
	if !ok {
		if garbled || strings.Contains(reply, "PRICE:") || strings.Contains(reply, "STANDINGS:") {
			return "", searchError{noPrice}
		}
		return reply, nil
	}
	if !canSearch {
		need.question = ""
	}

	prices := p.lookups.quotes(ctx, need.symbols)
	x.Sources, x.Note = quoteSources(prices), "Market price"
	answer := ""
	if len(prices) > 0 {
		answer, x.brief = spoken(prices), brief(prices)
	} else if t := (*table)(nil); need.league != "" && need.question == "" {
		if t = p.lookups.standings(ctx, need.league); t != nil {
			answer, x.brief = t.say(text)
			x.Note = "Standings"
			x.Sources = []source{{"ESPN standings", "https://www.espn.com/" + strings.ToLower(need.league) + "/standings"}}
		} else if canSearch {
			need.question = text
		}
	} else if need.question == "" && canSearch {
		need.question = text // The feed doesn't know it, so search after all.
	}
	var failed error
	if need.question != "" {
		if answer != "" && x.early != nil {
			x.early(answer) // The search takes a few seconds. This is ready now.
		}
		x.looking(need.question)
		var found finding
		if found, failed = p.lookups.search(ctx, need.question, text, x.recall.known(), prices); failed == nil {
			answer = strings.TrimSpace(answer + " " + found.text)
			x.Sources, x.Queries, x.Note = append(x.Sources, found.sources...), found.queries, "Searched the web"
			if found.board != "" {
				x.brief = found.board
			}
			p.hub.log("good", "Searched the web for an answer")
		} else if answer != "" && ctx.Err() == nil {
			answer += " I couldn't look up the reason just now."
			p.hub.log("bad", "A web search failed: %v", failed)
			failed = nil
		}
	}
	if failed == nil && answer == "" {
		failed = searchError{noPrice}
	}
	if failed != nil {
		return "", failed
	}
	x.live = true
	return answer, nil
}

var (
	dollars  = regexp.MustCompile(`\$ ?\d[\d,.]*`)
	nowWords = []string{" trading ", " trades ", " traded ", " today ", " currently ", " right now ", " share ", " shares ", " for the day ", " on the day "}
)

const inventedStyle = "\n\n(You don't know current prices, so never state one from memory. Look it up in the way described above.)"

// invented spots a current price that nobody looked up. 3.1 Flash-Lite makes
// them up now and then, and they sound just like real ones.
func invented(reply, known string) bool {
	if orders(reply) || !mentions(reply, nowWords) {
		return false
	}
	for _, a := range dollars.FindAllString(reply, -1) {
		if !strings.Contains(known, strings.TrimRight(a, ".,")) {
			return true
		}
	}
	return false
}

func (p *panel) giveNews(ctx context.Context, x *exchange, topic, words string) (string, error) {
	if x.wait != nil {
		x.wait("Let me check the news.")
	}
	f, err := p.lookups.rundown(ctx, topic, words)
	if err != nil {
		p.hub.log("bad", "A news rundown failed: %v", err)
		if errors.Is(err, noNews) {
			err = searchError{err}
		}
		return "", err
	}
	p.hub.log("good", "Gave a news rundown")
	x.Sources, x.Note, x.brief, x.live = f.sources, "News rundown", f.board, true
	return f.text, nil
}

// settle does what the answer asks Core to do, and never lets
// Gemini claim it did something itself.
func (p *panel) settle(ctx context.Context, x *exchange, text, answer string) (string, error) {
	if said, ok, err := p.command(ctx, x, answer, nil); ok {
		return said, err
	}
	if !claims(text, answer) {
		return withoutOffer(answer), nil
	}
	answer, err := p.consult(ctx, x, text, wordsStyle)
	if err != nil {
		return "", err
	}
	if claims(text, answer) || orders(answer) {
		return "I can't do that, so nothing changed.", nil
	}
	return answer, nil
}

// answerOrAct handles everything that isn't about the board. Home Assistant
// goes first, because it is quick, offline and exact. Gemini gets what it
// doesn't recognize, and may turn "it's dark in here" into a plain command.
func (p *panel) answerOrAct(ctx context.Context, x *exchange, text string) (string, error) {
	think := func(style string) (string, error) { return p.think(ctx, x, text, style, true) }
	if p.home == nil {
		answer, err := think(p.musicStyle() + p.tvStyle())
		if err != nil || x.live {
			return answer, err
		}
		return p.settle(ctx, x, text, answer)
	}
	off := doorsOff
	if p.gate() != nil {
		off = entryHint
	}
	act := func(sentence string) (string, error) {
		said, err := p.home.run(ctx, sentence)
		if errors.Is(err, doorsOff) {
			err = off
		}
		if err == nil {
			x.Note = "Home Assistant"
			p.hub.log("good", "Home Assistant answered a request")
		}
		return said, err
	}
	w := commandWords(text)
	var first error
	if !mentions(text, []string{" timer ", " timers "}) && (!aboutDoors(w) || isQuestion(w)) {
		// Without "could you please", which its sentences don't all allow.
		var said string
		if said, first = act(strings.TrimRight(w.raw(), "?!., ")); first == nil {
			return said, nil
		}
		// Gemini can't help with a dead device, and would only repeat the command.
		if dead := (notResponding{}); ctx.Err() != nil || errors.As(first, &dead) {
			return "", homeError{first}
		}
	}
	if !isQuestion(w) && aboutDoors(w) && doorCommand(w) {
		return "", homeError{off}
	}
	list, _ := p.home.lights(ctx) // Without them Gemini can still answer.
	style := styleWith(list)
	if p.room != nil {
		style += roomStyle
	}
	if p.gate() != nil {
		style = strings.Replace(style, cantDoors, sayDoors, 1)
	}
	style += p.musicStyle() + p.tvStyle()
	answer, err := think(style)
	if err != nil {
		// Without Gemini, Home Assistant's own reason is the useful one.
		switch {
		case aboutDoors(w) && !isQuestion(w):
			return "", homeError{off}
		case first != nil && !errors.Is(first, homeNoMatch) && !isQuestion(w):
			return "", homeError{first}
		case errors.Is(err, noGemini):
			return "", homeError{errors.New("I didn't recognize that as a device command, and Gemini isn't set up yet.")}
		}
		return "", err
	}
	// Text from the web must never run a command.
	if x.live {
		return answer, nil
	}
	if p.gate() != nil && (strings.HasPrefix(strings.TrimSpace(answer), doorMark) || !isQuestion(w) && refusesDoor.MatchString(answer)) {
		return entryHint.Error(), nil
	}
	answer = strings.TrimSpace(strings.ReplaceAll(answer, doorMark, "")) // Never read out.
	if !strings.Contains(answer, "DO:") {
		return p.settle(ctx, x, text, answer)
	}
	// Words before a command are dropped. They describe it as already done.
	commands := strings.Split(answer, "DO:")[1:]
	for _, c := range commands {
		if !plainCommand(strings.TrimSpace(c)) {
			words, err := p.consult(ctx, x, text, wordsStyle)
			if err != nil {
				return "", err
			}
			if orders(words) {
				words = "I'm not sure what to change. Try naming the light."
			}
			return words, nil
		}
	}
	// Gemini has answered "it's too bright" by switching on a light that was off.
	if strings.Contains(" "+w.keys()+" ", " too bright ") {
		for _, c := range commands {
			for _, l := range list {
				if l.Ready && !l.On && strings.Contains(strings.ToLower(c), strings.ToLower(l.Name)) {
					reply := l.Name + " is already off."
					return reply, nil
				}
			}
		}
	}
	var said []string
	var failed error
	for i, command := range commands {
		command = strings.TrimSpace(command)
		if command == "" {
			continue
		}
		if i == maxCommands {
			said = append(said, "I stopped after four.")
			break
		}
		did, err := act(command)
		if errors.Is(err, homeNoMatch) {
			err = homeSays{"I couldn't find a device for “" + command + "”."}
		}
		if err != nil {
			failed = err
			did = explain(homeError{err})
		}
		if n := len(said); n > 0 && err == nil {
			if both, ok := joinLight(said[n-1], did); ok {
				said[n-1] = both
				continue
			}
		}
		if len(said) == 0 || said[len(said)-1] != did {
			said = append(said, did)
		}
	}
	for i := range said[:max(len(said)-1, 0)] {
		if !strings.HasSuffix(said[i], ".") {
			said[i] += "."
		}
	}
	reply := strings.Join(said, " ")
	if reply == "" {
		reply = "I'm not sure which device you mean."
	}
	if failed != nil && len(said) == 1 {
		return "", homeError{failed}
	}
	return reply, nil
}

func (p *panel) homeReady(w http.ResponseWriter) bool {
	if p.home == nil {
		fail(w, http.StatusConflict, "Home Assistant isn't connected to Venus yet.")
	}
	return p.home != nil
}

func (p *panel) sendLights(ctx context.Context, w http.ResponseWriter) {
	list, err := p.home.lights(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, explain(homeError{err}))
		return
	}
	send(w, http.StatusOK, map[string]any{"lights": list})
}

func (p *panel) readLights(w http.ResponseWriter, r *http.Request, _ *session) {
	if p.homeReady(w) {
		ctx, cancel := boardContext(w, r)
		defer cancel()
		p.sendLights(ctx, w)
	}
}

func (p *panel) changeLight(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		ID         string `json:"id"`
		On         bool   `json:"on"`
		Brightness int    `json:"brightness"` // 1 to 100, or 0 to leave it.
		Color      string `json:"color"`      // #RRGGBB, or nothing to leave it.
	}
	if !receive(w, r, &body) || !p.homeReady(w) {
		return
	}
	if !lightID.MatchString(body.ID) || body.Brightness < 0 || body.Brightness > 100 || body.Color != "" && !hexColor.MatchString(body.Color) {
		fail(w, http.StatusBadRequest, "That request wasn't understood.")
		return
	}
	ctx, cancel := boardContext(w, r)
	defer cancel()
	if err := p.home.setLight(ctx, body.ID, change{body.On, body.Brightness, body.Color}); err != nil {
		p.hub.log("bad", "A light didn't change")
		fail(w, http.StatusBadGateway, explain(homeError{err}))
		return
	}
	p.hub.log("good", "Changed a light")
	p.sendLights(ctx, w)
}

func lastingText(seconds int) string {
	switch {
	case seconds < 0:
		return "until something replaces it"
	case seconds >= 3600 && seconds%3600 == 0:
		return "for " + count(seconds/3600, "hour")
	case seconds >= 60 && seconds%60 == 0:
		return "for " + count(seconds/60, "minute")
	}
	return "for " + count(seconds, "second")
}

func count(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// carryOut decides where a reply goes and puts it there. The caller owns
// p.chat.turn. x arrives with the question filled in.
func (p *panel) carryOut(ctx context.Context, x *exchange) error {
	if x.greet {
		return p.greet(ctx, x)
	}
	if !x.planned {
		if said, ok, err := p.wait(ctx, x, x.Question); ok {
			x.Answer, x.To = said, "speak"
			return err
		}
	}
	if said, ok, err := p.enter(ctx, x); ok {
		if x.Answer = said; x.To == "" {
			x.To = "speak"
		}
		return err
	}
	if what, long, ok := forAWhile(x.Question); ok {
		return p.carryOutForAWhile(ctx, x, what, long)
	}
	if on, keep, ok := everythingAsked(x.Question); ok && (p.home != nil || p.tv != nil || p.player != nil) {
		return p.switchEverything(ctx, x, on, keep)
	}
	if list, whole := p.requests(ctx, x); list != nil {
		return p.carryOutBoth(ctx, x, whole, list...)
	}
	if !x.planned {
		if (p.plans.ringing() || p.timers.ringing()) && silenceWords[commandWords(x.Question).keys()] {
			p.plans.silence()
			p.timers.silence()
			p.hub.log("info", "Stopped a chime")
			x.Answer, x.To = "Okay.", "speak"
			return nil
		}
		if said, ok, err := p.later(ctx, x, x.Question); ok {
			if x.Answer = said; x.To == "" {
				x.To = "speak"
			}
			return err
		}
	}
	if x.forget, x.drop = wantsToForget(x.Question), wantsToDrop(x.Question); x.forget || x.drop {
		x.Answer, x.To = "Okay.", "speak"
		return nil
	}
	if silenceWords[commandWords(x.Question).keys()] && p.timers.silence() > 0 {
		p.hub.log("info", "Stopped a timer")
		x.Answer, x.To = "Okay.", "speak"
		return nil
	}
	if asksHearing(x.Question) {
		x.Answer, x.To = p.aboutHearing(), "speak"
		return nil
	}
	if said := tellTime(x.Question, time.Now()); said != "" {
		x.Answer, x.To = said, "speak"
		return nil
	}
	if said, ok, err := p.music(ctx, x); ok {
		x.Answer, x.To = said, "speak"
		return err
	}
	r := decide(x.Question)
	x.toBoard = r.board
	if r.board || r.kind == routeClear || r.kind == routeTakeDown || r.kind == routeRead {
		if p.board == nil {
			return boardError{boardUnset}
		}
	}
	chosen := r.seconds != 0
	if r.seconds == 0 {
		r.seconds = boardSeconds
	}
	if r.board && !r.speak {
		x.early = nil // Nothing is spoken.
	}
	say := func(text string) {
		x.Answer, x.To = text, "speak"
		if len(x.Board) > 0 {
			x.To = "both" // It changed the board.
		}
	}
	// put shows lines and fills in the reply.
	put := func(lines []string) error {
		if len(lines) == 0 {
			return boardError{errors.New("There's nothing in that the board can show.")}
		}
		if err := p.board.show(ctx, lines, r.seconds); err != nil {
			p.hub.log("bad", "A message didn't reach the board")
			return boardError{err}
		}
		p.hub.log("good", "Put a message on the board")
		x.Board, x.Note = lines, "On the board "+lastingText(r.seconds)
		x.To = "board"
		if r.speak {
			x.To = "both"
		}
		return nil
	}
	// showLong is for steps and timers, which are needed for longer.
	showLong := func(lines []string) error {
		if !chosen {
			r.seconds = guideSeconds
		}
		err := put(lines)
		if err == nil {
			p.board.setMade()
		}
		return err
	}
	// obey does what Gemini asked Core to do.
	obey := func(answer string) (bool, error) {
		show := showLong
		if !r.board {
			show = nil // Nothing goes up unless they asked.
		}
		said, ok, err := p.command(ctx, x, answer, show)
		if ok && err == nil {
			if x.Answer = said; x.To == "" {
				say(said)
			}
		}
		return ok, err
	}
	if turned, err := p.turnPage(ctx, x.Question, showLong, x); turned {
		if err == nil {
			x.To = "board" // Don't read the list out again.
		}
		return err
	}
	if g := p.chat.guide(); g != nil && r.kind == routeAnswer {
		if n, ok := g.stepAsked(r.text); ok {
			_, err := obey(fmt.Sprintf("STEP: %d", n))
			return err
		}
	}
	if what, ok := barAsked(r.text); ok && r.kind == routeAnswer {
		_, err := obey("SHOW: " + what)
		return err
	}
	if all := timersAsked(r.text); all != nil && r.kind == routeAnswer && !r.board {
		var done []string
		for _, one := range all {
			_, said, err := p.startTimer(one.name, one.long)
			if err != nil {
				return err
			}
			done = append(done, said)
		}
		x.Note = "Timer"
		say(strings.Join(done, " "))
		return nil
	}
	if name, long, ok := timerAsked(r.text); ok && r.kind == routeAnswer {
		t, said, err := p.startTimer(name, long)
		if err != nil {
			return err
		}
		x.Note = "Timer"
		if r.board {
			if err := p.showTimers(ctx, []timer{*t}, showLong); err != nil {
				said += " It isn't on the board, though. " + explain(err)
			}
		}
		x.Answer = said
		if x.To == "" {
			say(said)
		}
		return nil
	}
	if r.board && r.kind == routeAnswer {
		if a, ok := p.musicSays(r.text); ok && a.do == "what" || p.player != nil && theSong[commandWords(r.text).keys()] {
			now := p.player.now()
			if now.Title == "" {
				say("Nothing is playing.")
				return nil
			}
			lines, _ := fitBoard(now.name())
			x.Answer = now.name()
			return put(lines)
		}
	}
	if r.board && r.kind == routeAnswer && theTimer[commandWords(r.text).keys()] {
		_, err := obey("TIMER: SHOW")
		return err
	}
	ask := func(text, style string) (string, error) { return p.think(ctx, x, text, style, !r.put) }
	// shorten fits an answer, asking Gemini only when it is too long.
	shorten := func(answer string) []string {
		lines, cut := fitBoard(answer)
		if brief, tooLong := fitBoard(x.brief); cut && len(brief) > 0 && !tooLong {
			return brief
		}
		if !cut || p.respond == nil {
			return lines
		}
		short, err := p.respond(ctx, []message{line("user", shortenStyle+answer+boardStyle)})
		if err != nil || strings.HasPrefix(strings.TrimSpace(short), "SAY:") {
			return lines
		}
		if better, _ := fitBoard(short); len(better) > 0 {
			return better
		}
		return lines
	}

	switch r.kind {
	case routeClear, routeTakeDown:
		cleared, err := p.board.clear(ctx, r.kind == routeTakeDown)
		switch {
		case err != nil:
			return boardError{err}
		case !cleared:
			say("There's no message of mine on the board.")
		case r.kind == routeClear:
			say("The board is clear.")
		default:
			say("Taken down.")
		}
		if cleared {
			p.hub.log("info", "Cleared the board")
		}
	case routeRead:
		v := p.board.view(ctx)
		text := strings.Join(strings.Fields(strings.Join(v.Lines, " ")), " ")
		switch {
		case v.Problem != "":
			return boardError{errors.New(v.Problem)}
		case text == "" && v.App != "":
			say(fmt.Sprintf("The %s app is starting on the board.", v.App))
		case text == "":
			say("The board is blank.")
		default:
			say("The board says: " + text)
		}
	case routeApp:
		if err := p.board.run(ctx, r.text); err != nil {
			return boardError{err}
		}
		p.hub.log("good", "Started the %s app on the board", r.text)
		say(fmt.Sprintf("The %s is on the board and stays up to date.", r.text))
		x.To = "board"
		if r.speak {
			x.To = "both" // The board app has live data. Gemini doesn't.
		}
	case routeMessage:
		lines, _ := fitBoard(r.text)
		x.Answer = r.text
		return put(lines)
	case routeRepeat:
		p.chat.mu.Lock()
		last := statement(p.chat.lastText)
		x.brief = p.chat.lastBrief
		if n := len(p.chat.turns); n > 0 {
			x.live = p.chat.turns[n-1].live
		}
		p.chat.mu.Unlock()
		if last == "" {
			return boardError{nothingYet}
		}
		x.Answer = last
		return put(shorten(last))
	case routeAnswer:
		if !r.board {
			answer, err := p.answerOrAct(ctx, x, r.text)
			if err != nil {
				return err
			}
			say(answer)
			x.repeatable = true
			return nil
		}
		if r.put && p.respond == nil {
			lines, _ := fitBoard(r.text)
			x.Answer = r.text
			return put(lines)
		}
		if r.text == "" {
			return boardError{errors.New("Say what to show, like “show me the weather”.")}
		}
		if r.speak {
			answer, err := ask(r.text, "")
			if err != nil {
				return err
			}
			if !x.live {
				if ok, err := obey(answer); ok {
					return err
				}
			}
			x.Answer, x.To = answer, "speak"
			x.repeatable = true
			if err := put(shorten(answer)); err != nil {
				x.Note = "Not on the board. " + err.Error() // The spoken half still works.
			}
			return nil
		}
		style := boardStyle
		if _, _, named := commandWords(x.Question).cutBoard(); r.put || named {
			style = putStyle + boardStyle
		}
		answer, err := ask(r.text, style)
		if err != nil {
			return err
		}
		if x.live {
			x.Answer = answer
			x.repeatable = true
			return put(shorten(answer))
		}
		if _, text, ok := strings.Cut(answer, "EDIT:"); ok && r.put {
			answer = strings.TrimSpace(strings.ReplaceAll(text, " / ", "\n")) // "Put X on the board" is a new message.
		}
		if ok, err := obey(answer); ok {
			return err
		}
		if spoken, ok := strings.CutPrefix(answer, "SAY:"); ok {
			say(strings.TrimSpace(spoken))
			x.Note = "Not put on the board"
			return nil
		}
		x.Answer = answer
		x.repeatable = true
		lines, _ := fitBoard(strings.ReplaceAll(answer, " / ", "\n")) // Gemini marks new lines like that.
		return put(lines)
	}
	return nil
}

func (p *panel) boardReady(w http.ResponseWriter) bool {
	if p.board == nil {
		fail(w, http.StatusConflict, boardUnset.Error())
		return false
	}
	return true
}

func boardContext(w http.ResponseWriter, r *http.Request) (context.Context, context.CancelFunc) {
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
	return context.WithTimeout(r.Context(), 25*time.Second)
}

func (p *panel) readBoard(w http.ResponseWriter, r *http.Request, _ *session) {
	if !p.boardReady(w) {
		return
	}
	ctx, cancel := boardContext(w, r)
	defer cancel()
	send(w, http.StatusOK, p.board.view(ctx))
}

// changeBoard does what the Home tab's buttons ask, without Gemini.
func (p *panel) changeBoard(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		Do      string `json:"do"` // preview, message, app, clear or takedown
		Text    string `json:"text"`
		Minutes int    `json:"minutes"` // 0 keeps it until something replaces it.
	}
	if !receive(w, r, &body) {
		return
	}
	lines, cut := fitBoard(body.Text)
	if body.Do == "preview" {
		send(w, http.StatusOK, map[string]any{"lines": append([]string{}, lines...), "cut": cut})
		return
	}
	if !p.boardReady(w) {
		return
	}
	ctx, cancel := boardContext(w, r)
	defer cancel()
	var err error
	did := ""
	switch {
	case body.Do == "message" && len(lines) == 0:
		fail(w, http.StatusBadRequest, "Type something the board can show.")
		return
	case body.Do == "message" && (body.Minutes < 0 || body.Minutes > maxBoardSeconds/60):
		fail(w, http.StatusBadRequest, "Choose up to 24 hours.")
		return
	case body.Do == "message":
		seconds := body.Minutes * 60
		if seconds == 0 {
			seconds = -1
		}
		did, err = "Put a message on the board", p.board.show(ctx, lines, seconds)
	case body.Do == "app" && (body.Text == "time" || body.Text == "weather"):
		did, err = "Started the "+body.Text+" app on the board", p.board.run(ctx, body.Text)
	case body.Do == "clear", body.Do == "takedown":
		did = "Cleared the board"
		_, err = p.board.clear(ctx, body.Do == "takedown")
	default:
		fail(w, http.StatusBadRequest, "That request wasn't understood.")
		return
	}
	if err != nil {
		if r.Context().Err() == nil {
			p.hub.log("bad", "The board didn't change")
			fail(w, http.StatusBadGateway, explain(boardError{err}))
		}
		return
	}
	p.save()
	p.hub.log("good", "%s", did)
	send(w, http.StatusOK, p.board.view(ctx))
}
