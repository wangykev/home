package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A news rundown comes from several newsrooms' public feeds, so it shows what
// editors put first today and costs nothing. The everyday Gemini key only picks
// and words the stories. Each must name the article it came from, or it's left
// out. Questions about one story use the search instead.

const (
	newsAge    = 30 * time.Hour
	feedItems  = 10
	maxStories = 6
	newsStyle  = "If they want the news, headlines or a rundown in general, or for one of these topics, reply only with NEWS: and TOP, WORLD, US, BUSINESS, TECH or SPORTS. Not for news about one company, person, team or event. "
	newsWriter = "You are Venus, a voice assistant giving a spoken news rundown. It is now %s. You get today's articles from several newsrooms, numbered. " +
		"Choose the %s most important stories%s. Judge importance by how many newsrooms cover a story, how many people it affects, and how new it is. " +
		"Leave out opinion, shopping, celebrity and soft features unless there is little else. Merge articles about the same story, and never give one story twice. Each line is about one story only: never join two different ones. " +
		"Write each story on its own line: two natural spoken sentences, about 35 words, saying what happened and then a key detail, reason or next step that the articles give. Start with the biggest story. " +
		"Use only facts from the articles, never your memory. Keep who did what to whom exactly right, and say who claims something that is disputed. Don't say which newsroom a story is from, because that is added. " +
		"Use plain text without headings, bullets or an introduction. End each line with its article numbers in brackets, such as [3, 17]. " +
		"After the stories, write one line starting with BOARD: and the three biggest stories as tiny headlines of at most 16 characters each, separated by |, " +
		"such as BOARD: FED CUTS RATES | STORM HITS OHIO | LAKERS WIN."
)

type feed struct {
	outlet, url string
	most        int // Articles to take, or 0 for the usual number.
}

const googleNews = "https://news.google.com/rss"
const googleUS = "?hl=en-US&gl=US&ceid=US:en"

var feeds = map[string][]feed{
	"TOP": {
		{"Google News", googleNews + googleUS, 20}, {"BBC", "https://feeds.bbci.co.uk/news/rss.xml?edition=us", 0}, {"NPR", "https://feeds.npr.org/1001/rss.xml", 0},
		{"CBS News", "https://www.cbsnews.com/latest/rss/main", 0}, {"PBS", "https://www.pbs.org/newshour/feeds/rss/headlines", 0}, {"ABC News", "https://abcnews.go.com/abcnews/topstories", 0},
		{"CNBC", "https://www.cnbc.com/id/100003114/device/rss/rss.html", 6}, {"BBC", "https://feeds.bbci.co.uk/news/technology/rss.xml", 4}, {"ESPN", "https://www.espn.com/espn/rss/news", 4},
	},
	"WORLD": {
		{"Google News", googleNews + "/headlines/section/topic/WORLD" + googleUS, 15}, {"BBC", "https://feeds.bbci.co.uk/news/world/rss.xml", 15}, {"NPR", "https://feeds.npr.org/1004/rss.xml", 0},
		{"PBS", "https://www.pbs.org/newshour/feeds/rss/world", 0},
	},
	"US": {
		{"Google News", googleNews + "/headlines/section/topic/NATION" + googleUS, 15}, {"BBC", "https://feeds.bbci.co.uk/news/world/us_and_canada/rss.xml", 0}, {"NPR", "https://feeds.npr.org/1003/rss.xml", 0},
		{"CBS News", "https://www.cbsnews.com/latest/rss/us", 0}, {"PBS", "https://www.pbs.org/newshour/feeds/rss/politics", 0},
	},
	"BUSINESS": {
		{"Google News", googleNews + "/headlines/section/topic/BUSINESS" + googleUS, 15}, {"CNBC", "https://www.cnbc.com/id/100003114/device/rss/rss.html", 15}, {"NPR", "https://feeds.npr.org/1006/rss.xml", 0},
		{"BBC", "https://feeds.bbci.co.uk/news/business/rss.xml", 0},
	},
	"TECH": {
		{"Google News", googleNews + "/headlines/section/topic/TECHNOLOGY" + googleUS, 15}, {"BBC", "https://feeds.bbci.co.uk/news/technology/rss.xml", 0}, {"NPR", "https://feeds.npr.org/1019/rss.xml", 0},
		{"TechCrunch", "https://techcrunch.com/feed/", 0}, {"Ars Technica", "https://feeds.arstechnica.com/arstechnica/index", 0},
	},
	"SPORTS": {
		{"Google News", googleNews + "/headlines/section/topic/SPORTS" + googleUS, 15}, {"ESPN", "https://www.espn.com/espn/rss/news", 20}, {"CBS Sports", "https://www.cbssports.com/rss/headlines/", 0},
	},
}

type article struct {
	outlet, title, about, link string
	at                         time.Time
}

/* ---------- Which rundown ---------- */

var (
	newsNouns  = set("news", "headlines", "rundown", "briefing")
	newsTopics = map[string]string{"world": "WORLD", "international": "WORLD", "global": "WORLD", "us": "US", "national": "US", "american": "US", "business": "BUSINESS",
		"financial": "BUSINESS", "finance": "BUSINESS", "tech": "TECH", "technology": "TECH", "sports": "SPORTS", "sport": "SPORTS"}
	newsFiller = set("give", "me", "a", "the", "of", "for", "on", "in", "to", "and", "is", "are", "whats", "what", "todays", "today", "tonight", "tonights", "this", "morning", "mornings",
		"evening", "evenings", "days", "day", "daily", "latest", "top", "current", "big", "biggest", "main", "full", "quick", "short", "good", "summary", "summarize", "stories", "story", "tell",
		"read", "get", "run", "down", "through", "happening", "going", "right", "now", "my", "some", "any", "i", "want", "need", "with", "up", "catch", "hows", "how", "about", "all", "just", "an", "analysis", "analyze", "please")
)

// newsAsked spots a plain request for the news, so it needs no decision from
// Gemini. "News about the storm" is about one story and isn't one.
func newsAsked(text string) string {
	topic, noun := "TOP", false
	w := commandWords(text)
	for i, x := range w {
		t := newsTopics[x.key]
		switch {
		case newsNouns[x.key], x.key == "down" && i > 0 && w[i-1].key == "run":
			noun = true
		case t != "" && topic != "TOP" && t != topic:
			return ""
		case t != "":
			topic = t
		case !newsFiller[x.key]:
			return ""
		}
	}
	if !noun {
		return ""
	}
	return topic
}

/* ---------- Reading the feeds ---------- */

var tags = regexp.MustCompile(`<[^>]*>`)

func plain(s string, most int) string {
	s = oneLine(html.UnescapeString(tags.ReplaceAllString(html.UnescapeString(s), " ")))
	if r := []rune(s); len(r) > most {
		s = strings.TrimSpace(string(r[:most])) + "…"
	}
	return s
}

func (l *live) readFeed(ctx context.Context, f feed) (out []article) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	res, err := l.feedClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var reply struct {
		Items []struct {
			Title string `xml:"title"`
			About string `xml:"description"`
			Link  string `xml:"link"`
			Date  string `xml:"pubDate"`
			From  string `xml:"source"`
		} `xml:"channel>item"`
	}
	d := xml.NewDecoder(io.LimitReader(res.Body, 4<<20))
	d.Strict, d.Entity = false, xml.HTMLEntity
	if res.StatusCode != http.StatusOK || d.Decode(&reply) != nil {
		return nil
	}
	most := f.most
	if most == 0 {
		most = feedItems
	}
	for _, i := range reply.Items {
		var at time.Time
		for _, layout := range []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 MST", "Mon, 2 Jan 2006 15:04:05 -0700"} {
			if t, err := time.Parse(layout, strings.TrimSpace(i.Date)); err == nil {
				at = t
				break
			}
		}
		a := article{outlet: f.outlet, title: plain(i.Title, 200), about: plain(i.About, 280), link: strings.TrimSpace(i.Link), at: at}
		if from := plain(i.From, 60); from != "" { // Google News lists other newsrooms' stories and repeats titles as text.
			a.outlet, a.title, a.about = from, strings.TrimSuffix(a.title, " - "+from), ""
		}
		if a.title == "" || !strings.HasPrefix(a.link, "https://") || at.IsZero() || time.Since(at) > newsAge {
			continue
		}
		if out = append(out, a); len(out) == most {
			break
		}
	}
	return out
}

func (l *live) articles(ctx context.Context, topic string) []article {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	list := l.feeds[topic]
	all := make([][]article, len(list))
	var wait sync.WaitGroup
	for i, f := range list {
		wait.Add(1)
		go func(i int, f feed) {
			defer wait.Done()
			all[i] = l.readFeed(ctx, f)
		}(i, f)
	}
	wait.Wait()
	var out []article
	seen := map[string]bool{}
	for _, some := range all {
		for _, a := range some {
			if k := strings.ToLower(a.title); !seen[k] {
				seen[k] = true
				out = append(out, a)
			}
		}
	}
	return out
}

/* ---------- Writing the rundown ---------- */

// marketLine adds exact figures on days when markets are open.
func (l *live) marketLine(ctx context.Context) string {
	prices := l.quotes(ctx, []string{"^GSPC", "^DJI", "^IXIC"})
	for _, q := range prices {
		if q.at.Format(time.DateOnly) != time.Now().In(q.at.Location()).Format(time.DateOnly) {
			return ""
		}
	}
	if len(prices) == 0 {
		return ""
	}
	said := spoken(prices)
	return "In the markets, " + strings.ToLower(said[:1]) + said[1:]
}

var cited = regexp.MustCompile(`\s*\[([\d,\s]+)\]\.?\s*`)

func (l *live) rundown(ctx context.Context, topic, words string) (finding, error) {
	if l.write == nil {
		return finding{}, noGemini
	}
	list := l.articles(ctx, topic)
	if len(list) < 5 {
		return finding{}, noNews
	}
	var ask strings.Builder
	for i, a := range list {
		fmt.Fprintf(&ask, "%d. %s, %s: %s", i+1, a.outlet, a.at.Local().Format("Mon 3:04 PM"), a.title)
		if a.about != "" {
			ask.WriteString(". " + a.about)
		}
		ask.WriteString("\n")
	}
	about := ""
	if topic != "TOP" {
		about = map[string]string{"WORLD": " outside the US", "US": " in the US", "BUSINESS": " in business", "TECH": " in technology", "SPORTS": " in sports"}[topic]
	} else {
		about = ", with some variety: one can be business or technology and one can be sports, if they are big enough"
	}
	markets := make(chan string, 1)
	if topic == "TOP" || topic == "BUSINESS" {
		go func() { markets <- l.marketLine(ctx) }()
	} else {
		markets <- ""
	}
	reply, err := l.write(ctx, fmt.Sprintf(newsWriter, clock(l.place), "five", about), "Articles:\n"+ask.String()+"\nThey asked: "+words)
	if err != nil {
		return finding{}, err
	}
	f, err := readRundown(reply, list)
	if m := <-markets; err == nil && m != "" {
		f.text += "\n" + m
	}
	return f, err
}

func readRundown(reply string, list []article) (finding, error) {
	var stories []string
	var f finding
	seen := map[string]bool{}
	for _, text := range strings.Split(reply, "\n") {
		text = oneLine(text)
		if board, ok := strings.CutPrefix(text, "BOARD:"); ok {
			f.board = tinyHeadlines(board)
			continue
		}
		var from []article
		for _, m := range cited.FindAllStringSubmatch(text, -1) {
			for _, n := range strings.FieldsFunc(m[1], func(r rune) bool { return r < '0' || r > '9' }) {
				if i, err := strconv.Atoi(n); err == nil && i >= 1 && i <= len(list) {
					from = append(from, list[i-1])
				}
			}
		}
		text = strings.TrimSpace(strings.TrimLeft(cited.ReplaceAllString(text, " "), "-*•0123456789. "))
		if len(from) == 0 || text == "" || len(stories) == maxStories {
			continue // Without an article there is nothing to back it up.
		}
		if !strings.ContainsAny(text[len(text)-1:], ".!?\"") {
			text += "."
		}
		stories = append(stories, "From "+outlets(from)+": "+text)
		// Google News links go through Google, so prefer a newsroom's own.
		sort.SliceStable(from, func(i, j int) bool {
			return !strings.HasPrefix(from[i].link, "https://news.google.") && strings.HasPrefix(from[j].link, "https://news.google.")
		})
		if a := from[0]; !seen[a.link] {
			seen[a.link] = true
			f.sources = append(f.sources, source{a.outlet + ": " + plain(a.title, 60), a.link})
		}
	}
	if len(stories) < 2 {
		return finding{}, blocked
	}
	f.text = strings.Join(stories, "\n")
	return f, nil
}

// outlets names the first two newsrooms a story came from. It goes by the
// articles, so Gemini can't credit the wrong one.
func outlets(from []article) string {
	var names []string
	for _, a := range from {
		name := a.outlet
		if name == "BBC" {
			name = "the BBC"
		}
		if !slices.Contains(names, name) && len(names) < 2 {
			names = append(names, name)
		}
	}
	return strings.Join(names, " and ")
}

// tinyHeadlines puts one story on each row, and leaves out any that don't fit.
func tinyHeadlines(text string) string {
	var rows []string
	for _, h := range strings.Split(text, "|") {
		if lines, _ := fitBoard(h); len(lines) == 1 && len(rows) < boardRows {
			rows = append(rows, lines[0])
		}
	}
	return strings.Join(rows, "\n")
}

var noNews = errors.New("the news feeds didn't answer")
