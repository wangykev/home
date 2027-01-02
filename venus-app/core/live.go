package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // Market times need zones even where the system has none.
)

// Live questions, such as today's news or why a stock moved. The everyday
// Gemini key decides what a question needs. A price comes straight from a quote
// feed in about a second. The search key is used only when nothing else will
// do, or when someone asks for a search, because it is slower and Google
// charges for it. Search results disagree about prices, so those always come
// from the feed.

const (
	searchURL = "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.8-flash:generateContent"
	quoteURL  = "https://query1.finance.yahoo.com/v8/finance/chart/"
	// Asked of the everyday key.
	clockStyle = "\n\n(It is now %s. Most questions need nothing special: answer those yourself, including general knowledge, history, definitions, how-tos, advice, " +
		"jokes and opinions. "
	priceStyle = "If they only want to know a price, or how much a stock, index, currency or crypto moved, reply only with PRICE: and up to five Yahoo Finance symbols, " +
		"such as PRICE: AAPL. “Is Netflix up or down today?” is about its stock. For the US stock market as a whole use PRICE: ^GSPC ^DJI ^IXIC. "
	searchStyle = "Only if a correct answer truly depends on something recent, such as news, why a price moved, recent sports results, weather, current events, a new release, or who holds a job, office, title or record now, " +
		"reply only with SEARCH: and one complete question that makes sense by itself. If that is about a stock or market, add STOCKS: and its symbols, " +
		"such as SEARCH: Why did Apple stock move today? STOCKS: AAPL. In those cases prefer SEARCH: over SAY: and over guessing, also when they follow up on news and the answer isn't in what was said, because your memory is out of date. Never search for something that happened years ago. "
	// Without this Gemini searches the web for the living room's temperature.
	selfStyle = "About yourself: you answer questions, set timers, show text on a split-flap board, keep a bar list and guide people through recipes, and lights only if this request says so. " +
		cantPlay + ", call, message, email, order, buy, do anything at a later time except ring a timer, or know who is home, who came in, the temperature inside or anything else about this home, its people or their plans that isn't written here. " +
		"If they want one of those, or anything from their calendar, mail, messages, orders or packages, reply with CANT: and one short sentence saying that you can't or don't know, such as CANT: I can't see your calendar. Never search the web for those, and never use CANT: for facts about the world. " +
		"If they ask who or what you are, what Venus is, or about yourself, reply with one short sentence such as “I'm Venus, your personal assistant, and I'm here to help.” " +
		"If they ask how you work, what you can do or how you can help, reply with one short sentence such as “Ask me anything, and I'll do my best to help.” " +
		"Never list your features and never explain how you work, but if they ask whether you can do one particular thing, answer that truthfully. Only if they ask directly which AI or company is behind you, or who made you, say truthfully that you are a home-made project that uses Google's Gemini. Asked whether you are ChatGPT, Alexa or another assistant, say no first. " +
		"But “you” often means people in general. After talk about a place, “what can you do there?” and “the things you can do there” ask what visitors can do in that place, so answer about the place. " +
		"What they say was turned into text by a microphone, so your name can come out as another word, such as “Hey Rienes” or “Hey Venice”. Never mention or correct that. Just answer. " +
		"Be truthful above all: never make up a fact, name, number, quote or source. If you aren't sure, say so. If something they say is wrong, say it kindly. "
	cantPlay           = "You can't play music or video"
	placeStyle         = "You don't know what town they are in. If they ask about the weather, or shops, places or events near them, without naming a place, reply with CANT: and ask which town. "
	askedStyle         = "They asked for a web search, so reply with SEARCH: this time. "
	tableStyle         = "If they only want league standings, or a team's record or place, reply only with STANDINGS: and NBA, WNBA, NFL, MLB or NHL. "
	searchInstructions = "You are Venus, a voice assistant. It is now %s. That date is real, even if it is later than your training data. " +
		"Always search Google before answering, and trust what you find over your memory. " +
		"Answer in natural spoken sentences and match the length to the question. " +
		"A plain factual question gets one or two sentences, without analysis. " +
		"News gets three or four: what happened, then why it matters. For a week's news, cover the two or three biggest stories. " +
		"For news, say which outlet reports it, such as “Reuters reports that”, and name only outlets you found it in. " +
		"When they ask for an analysis or explanation, give six to eight sentences, about 150 words: what happened with the key details, why each side did it, " +
		"what it changes, who gains or loses, and what to watch next. Take a clear view where the evidence supports one. " +
		"Say who thinks what when it is opinion. Give only reasons your sources report. If they give no clear reason, say so instead of guessing. " +
		"If the thing they ask about didn't happen, or you can't confirm it, say that first. " +
		"If the newest information isn't from today, say what day it is from. Use plain text without lists, links or citations. " +
		"After the answer, write BOARD: and its main point for a small sign, in capital letters, 40 characters at most, using short words. " +
		"Keep who did what to whom exactly right, such as BOARD: CUBA EXPELS US DIPLOMATS."
	maxSymbols = 5
	maxSources = 5
)

type source struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type finding struct {
	text    string
	board   string // The same in a few words. The writer of the answer knows best.
	sources []source
	queries []string // Google asks for these to be shown with the answer.
}

// searchError marks a failed lookup, not a failure of the everyday key.
type searchError struct{ error }

func (e searchError) Unwrap() error { return e.error }

var (
	noCredit = errors.New("no search credit left")
	noSearch = errors.New("no search key")
	noPrice  = errors.New("no price found")
)

func clock(place string) string {
	now := time.Now().Format("Monday, January 2, 2006, 3:04 PM MST")
	if place != "" {
		now += " in " + place
	}
	return now
}

type lookup struct {
	question string // Empty when only prices or standings are wanted.
	symbols  []string
	league   string
	topic    string // A news rundown.
}

// parseLookup reads "PRICE: A B" or "SEARCH: question STOCKS: A B".
func parseLookup(reply string) (l lookup, ok bool) {
	if _, rest, found := strings.Cut(reply, "SEARCH:"); found {
		rest, _, _ = strings.Cut(rest, "SEARCH:")
		question, list, _ := strings.Cut(rest, "STOCKS:")
		l = lookup{question: strings.TrimSpace(question), symbols: parseSymbols(list)}
		return l, l.question != "" && len(l.question) <= maxQuestion
	}
	if _, rest, found := strings.Cut(reply, "NEWS:"); found {
		l.topic = strings.Trim(strings.TrimSpace(rest), ".")
		return l, feeds[l.topic] != nil
	}
	if _, rest, found := strings.Cut(reply, "STANDINGS:"); found {
		for _, f := range strings.FieldsFunc(rest, func(r rune) bool { return r < 'A' || r > 'Z' }) {
			if leagues[f] != "" {
				l.league = f
				break
			}
		}
		return l, l.league != ""
	}
	if _, rest, found := strings.Cut(reply, "PRICE:"); found {
		l.symbols = parseSymbols(rest)
		return l, len(l.symbols) > 0
	}
	return l, false
}

func parseSymbols(list string) (out []string) {
	seen := map[string]bool{}
	for _, s := range strings.FieldsFunc(list, func(r rune) bool { return r == ' ' || r == ',' || r == ';' }) {
		s = strings.ToUpper(strings.TrimRight(s, "."))
		if symbol.MatchString(s) && !seen[s] && len(out) < maxSymbols {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

var symbol = regexp.MustCompile(`^[A-Z0-9^][A-Z0-9.=^-]{0,14}$`)

var (
	newsWords = []string{" the news ", " news today ", " todays news ", " latest news ", " headlines ", " i heard ", " did you hear ", " have you heard ",
		" analysis ", " analyze ", " breaking "}
	recentWords = []string{" today ", " yesterday ", " tonight ", " last night ", " this morning ", " this week ", " this weekend ", " last week ", " just happened ", " latest ", " recently "}
	unsure      = []string{" no record ", " not aware of ", " no information ", " dont have information ", " dont have any information ", " dont have access ", " dont have real time ", " dont have live ",
		" cant confirm ", " cannot confirm ", " cant verify ", " havent heard ", " my last update ", " my knowledge ", " my training ", " cant look ", " cant check "}
	// Said when the news Venus gave doesn't hold the answer.
	untold     = []string{" havent named ", " hasnt named ", " not been named ", " havent been named ", " hasnt been named ", " havent said ", " hasnt said ", " no details ", " not mentioned ", " doesnt mention ", " dont mention ", " doesnt say ", " dont say ", " isnt specified ", " not specified "}
	searchAsks = []string{" look it up ", " look that up ", " look this up ", " search for ", " search the ", " search online ", " search google ", " google it ", " google that "}
	searchOpen = phrases("search", "google", "look up", "do a search", "do a google search")
)

// wantsSearch spots "search for…", "look it up" and "google…".
func wantsSearch(text string) bool {
	return commandWords(text).opens(searchOpen) > 0 || mentions(text, searchAsks)
}

// lacking spots an everyday answer that should have been looked up: it says it
// doesn't know, or it answers about this week from memory.
func lacking(text, reply string) bool {
	if mentions(reply, unsure) {
		return true
	}
	own := mentions(text, []string{" i ", " im ", " my ", " we ", " our "}) // "What should I cook today?"
	return mentions(text, recentWords) && isQuestion(commandWords(text)) && !own
}

// changes catches questions the everyday key tries to answer from an old
// memory: the news, and who holds a job. It named a former president.
func changes(text string) bool {
	if mentions(text, newsWords) {
		return true
	}
	w := commandWords(text)
	if w.opens(phrases("who is", "whos", "who are", "tell me who")) == 0 {
		return false
	}
	for _, x := range w {
		if jobs[x.key] {
			return true
		}
	}
	return false
}

var jobs = set("president", "ceo", "minister", "governor", "mayor", "chancellor", "senator", "senators", "secretary", "pope", "king", "queen",
	"champion", "champions", "coach", "quarterback", "speaker", "current", "currently", "richest", "now")

func mentions(text string, list []string) bool {
	k := " " + split(text).keys() + " "
	for _, w := range list {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

/* ---------- Google Search ---------- */

type live struct {
	key, place string // Without a key there are only prices.
	searchURL  string
	quoteURL   string
	tableURL   string
	client     *http.Client

	feeds      map[string][]feed
	feedClient *http.Client // Holds no key, so it may follow redirects.
	write      writer       // The everyday key, for wording a rundown.
	music, tv  bool         // Something here can play music, or is a TV.
}

func newLive(key, place string) *live {
	return &live{key: key, place: place, searchURL: searchURL, quoteURL: quoteURL, tableURL: tableURL, feeds: feeds, feedClient: &http.Client{Timeout: 5 * time.Second}, client: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// style tells the everyday key what can be looked up.
func (l *live) style(asked bool) string {
	self := selfStyle
	switch {
	case l.music && l.tv:
		self = strings.Replace(self, cantPlay, "You can play music and control the TV, but you can't choose a show inside an app", 1)
	case l.tv:
		self = strings.Replace(self, cantPlay, "You can control the TV, but you can't play music", 1)
	case l.music:
		self = strings.Replace(self, cantPlay, "You can play music, but you can't play video", 1)
	}
	style := fmt.Sprintf(clockStyle, clock(l.place)) + self + calcStyle + priceStyle + tableStyle
	if l.place == "" {
		style += placeStyle
	}
	if l.write != nil {
		style += newsStyle
	}
	if l.key != "" {
		style += searchStyle
		if asked {
			style += askedStyle
		}
	}
	return strings.TrimSpace(style) + ")"
}

// search answers a question. words is how the person put it, and known is what
// they were told before. They have just been told the prices.
func (l *live) search(ctx context.Context, question, words, known string, prices []quote) (finding, error) {
	ask := question
	if words != "" && words != question {
		ask += "\n\n(Their own words: “" + words + "”)"
	}
	if known != "" {
		ask += "\n\n(Earlier in this conversation:\n" + known + "\nIf the question continues from that, use it to work out what they mean, and give new details instead of repeating it. Otherwise ignore it.)"
	}
	if len(prices) > 0 {
		ask += "\n\n(The listener has just heard this, straight from the market: “" + spoken(prices) + "” Carry on from there with the reasons. " +
			"Don't repeat those figures, and don't give different ones.)"
	}
	found, err := l.google(ctx, ask)
	if err == nil && len(found.queries)+len(found.sources) == 0 {
		// It sometimes answers from memory. That is never good enough here.
		found, err = l.google(ctx, ask+"\n\n(Use the Google Search tool now. Don't answer from memory.)")
		if err == nil && len(found.queries)+len(found.sources) == 0 {
			err = blocked
		}
	}
	if err != nil {
		return finding{}, searchError{err}
	}
	return found, nil
}

func (l *live) google(ctx context.Context, ask string) (finding, error) {
	var result struct {
		Candidates []struct {
			Content           message
			FinishReason      string
			GroundingMetadata struct {
				WebSearchQueries []string
				GroundingChunks  []struct {
					Web struct{ URI, Title string }
				}
			}
		}
	}
	err := geminiPost(ctx, l.client, l.searchURL, l.key, map[string]any{
		"systemInstruction": line("", fmt.Sprintf(searchInstructions, clock(l.place))),
		"contents":          []message{line("user", ask)},
		"tools":             []any{map[string]any{"google_search": map[string]any{}}},
		"generationConfig":  map[string]any{"maxOutputTokens": 2048, "thinkingConfig": map[string]any{"thinkingLevel": "low"}},
	}, &result)
	if err != nil {
		return finding{}, err
	}
	if len(result.Candidates) == 0 || result.Candidates[0].FinishReason != "STOP" {
		return finding{}, blocked
	}
	c := result.Candidates[0]
	text, board, _ := strings.Cut(oneLine(c.Content.text()), "BOARD:")
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 2800 {
		return finding{}, blocked
	}
	found := finding{text: text, board: strings.TrimSpace(board)}
	for _, q := range c.GroundingMetadata.WebSearchQueries {
		if q = strings.TrimSpace(q); q != "" && len(found.queries) < maxSources {
			found.queries = append(found.queries, q)
		}
	}
	seen := map[string]bool{}
	for _, g := range c.GroundingMetadata.GroundingChunks {
		u, err := url.Parse(g.Web.URI)
		if err != nil || u.Scheme != "https" || g.Web.Title == "" || seen[g.Web.Title] || len(found.sources) == maxSources {
			continue
		}
		seen[g.Web.Title] = true
		found.sources = append(found.sources, source{g.Web.Title, g.Web.URI})
	}
	return found, nil
}

/* ---------- Prices ---------- */

type quote struct {
	symbol, name, currency string
	price, before          float64
	at                     time.Time
	closed                 bool
}

var companyEnding = regexp.MustCompile(`(?i),? (inc|corp|corporation|co|ltd|plc|n\.v|s\.a|ag|se)\.?$`)

func (q quote) percent() float64 { return (q.price - q.before) / q.before * 100 }

func (q quote) amount() string {
	places := 2
	if q.price < 1 {
		places = 4
	}
	n := grouped(q.price, places)
	switch {
	case strings.HasPrefix(q.symbol, "^") || q.currency == "":
		return n // An index is in points.
	case q.currency == "USD":
		return "$" + n
	case q.currency == "EUR":
		return "€" + n
	}
	return n + " " + q.currency
}

// grouped writes 50456.1 as 50,456.10.
func grouped(n float64, places int) string {
	whole, rest, _ := strings.Cut(fmt.Sprintf("%.*f", places, n), ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return whole + "." + rest
}

func move(change float64) string {
	switch {
	case change >= .05:
		return fmt.Sprintf("up %.1f%%", change)
	case change <= -.05:
		return fmt.Sprintf("down %.1f%%", -change)
	}
	return "about flat"
}

// spoken says prices the way a person would: "Apple closed down 0.1% today at
// $343.40."
func spoken(list []quote) string {
	var out []string
	last := ""
	for _, q := range list {
		if strings.HasPrefix(q.symbol, "^") && !strings.HasPrefix(strings.ToLower(q.name), "the ") {
			q.name = "the " + q.name
		}
		verb, day := "is", "today"
		if q.closed {
			verb = "closed"
		}
		if now := time.Now().In(q.at.Location()); now.Format(time.DateOnly) != q.at.Format(time.DateOnly) {
			verb, day = "closed", "on "+q.at.Format("Monday")
			if now.Sub(q.at) > 6*24*time.Hour {
				day = "on " + q.at.Format("January 2")
			}
		}
		if when := verb + day; when != last {
			last = when
			out = append(out, fmt.Sprintf("%s %s %s %s at %s", q.name, verb, move(q.percent()), day, q.amount()))
		} else {
			out = append(out, fmt.Sprintf("%s %s at %s", q.name, move(q.percent()), q.amount()))
		}
	}
	said := listed(out) + "."
	return strings.ToUpper(said[:1]) + said[1:]
}

var shortNames = map[string]string{"^GSPC": "S&P 500", "^DJI": "DOW", "^IXIC": "NASDAQ"}

// brief fits one price on each row of the board.
func brief(list []quote) string {
	var out []string
	for _, q := range list {
		change := fmt.Sprintf("%+.1f%%", q.percent())
		name, short := shortNames[q.symbol]
		if !short {
			places := 2
			if q.price >= 100 {
				places = 0
			}
			name = fmt.Sprintf("%s %.*f", strings.TrimPrefix(q.symbol, "^"), places, q.price)
		}
		if len(out) < boardRows {
			out = append(out, name+" "+change)
		}
	}
	return strings.Join(out, "\n")
}

func quoteSources(list []quote) []source {
	var out []source
	for _, q := range list {
		out = append(out, source{q.symbol + " price", "https://finance.yahoo.com/quote/" + url.PathEscape(q.symbol)})
	}
	return out
}

// quotes leaves out any price it can't get. The feed is unofficial, so an
// answer never depends on it.
func (l *live) quotes(ctx context.Context, symbols []string) []quote {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	all := make([]*quote, len(symbols))
	var wait sync.WaitGroup
	for i, s := range symbols {
		wait.Add(1)
		go func(i int, s string) {
			defer wait.Done()
			all[i] = l.quote(ctx, s)
		}(i, s)
	}
	wait.Wait()
	var out []quote
	for _, q := range all {
		if q != nil {
			out = append(out, *q)
		}
	}
	return out
}

func (l *live) quote(ctx context.Context, s string) *quote {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.quoteURL+url.PathEscape(s)+"?range=1d&interval=5m", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	res, err := l.client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var reply struct {
		Chart struct {
			Result []struct {
				Meta struct {
					Currency             string
					ShortName            string
					ExchangeTimezone     string  `json:"exchangeTimezoneName"`
					Price                float64 `json:"regularMarketPrice"`
					Time                 int64   `json:"regularMarketTime"`
					PreviousClose        float64
					ChartPreviousClose   float64
					CurrentTradingPeriod struct{ Regular struct{ Start, End int64 } }
				}
			}
		}
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&reply) != nil || len(reply.Chart.Result) == 0 {
		return nil
	}
	m := reply.Chart.Result[0].Meta
	q := &quote{symbol: s, name: strings.Join(strings.Fields(m.ShortName), " "), currency: m.Currency, price: m.Price, before: m.PreviousClose, at: time.Unix(m.Time, 0)}
	if q.before == 0 {
		q.before = m.ChartPreviousClose
	}
	if q.name = strings.TrimSuffix(companyEnding.ReplaceAllString(q.name, ""), " USD"); q.name == "" {
		q.name = s
	}
	now, open := time.Now().Unix(), m.CurrentTradingPeriod.Regular
	q.closed = m.ExchangeTimezone != "UTC" && open.End > 0 && (now >= open.End || now < open.Start)
	if zone, err := time.LoadLocation(m.ExchangeTimezone); err == nil && m.ExchangeTimezone != "UTC" { // Crypto never closes, so local time suits it.
		q.at = q.at.In(zone)
	}
	if q.price <= 0 || q.before <= 0 || m.Time <= 0 {
		return nil
	}
	return q
}
