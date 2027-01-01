package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Plans are for later: a reminder, an alarm, or a request such as "show the
// weather at 10". Fixed words read the plain ones. Gemini gets the rest, and
// answers with a time that Core checks. They are kept in a file, so a restart
// doesn't lose them. To teach Venus a new phrase, add an example to TestPlans.

const (
	maxPlans     = 30
	maxAhead     = 366 * 24 * time.Hour
	reminderRing = 12               // Seconds of chimes.
	alarmRing    = 120              // The same for an alarm.
	lateRequest  = 10 * time.Minute // Later than this, doing it would be a surprise.
	lateAlarm    = time.Hour
	snoozeFor    = 10 * time.Minute
	planStyleNow = " To remind them of something at a time, reply only with REMIND:, the local date and time, then | and what they have to do, such as REMIND: 2027-01-05 21:30 | call mom, or | do the laundry if they only said laundry. To carry out a request later, use LATER: the same way with the request in plain words, such as LATER: 2027-01-05 22:00 | show the weather. " +
		"If it repeats, add | EVERY DAY, | EVERY WEEKDAY or a day such as | EVERY MONDAY. Use one line for each. If the time isn't clear, ask for it. To cancel one, reply only with REMIND: CANCEL and what it is for. Do these only when they ask. It is now %s."
)

type plan struct {
	ID    int       `json:"id"`
	Do    bool      `json:"do"`    // A request to carry out. Otherwise a reminder.
	Alarm bool      `json:"alarm"` // Rings for longer.
	Text  string    `json:"text"`  // "call your mom" or "show the weather". It can be empty.
	Link  string    `json:"link"`  // to, that or about, before a reminder's text.
	At    time.Time `json:"at"`
	Days  int       `json:"days"`            // A bit for each weekday it repeats on, from Sunday. 0 is once.
	Done  bool      `json:"done"`            // It came up at At, and is on the page a while longer.
	Say   string    `json:"say"`             // What to say about it then.
	Ring  int       `json:"ring"`            // Seconds of chimes.
	When  string    `json:"when"`            // For the page.
	Back  *putBack  `json:"back,omitempty"`  // Puts things back instead of carrying out Text.
	After string    `json:"after,omitempty"` // What it waits for instead of a time. Then At is when to forget it.
	Event string    `json:"event,omitempty"` // The same in words.
	Song  string    `json:"song,omitempty"`  // What played when they asked.
	Voice string    `json:"voice,omitempty"` // Whose voice says it. Empty is the usual one.
	Who   string    `json:"who,omitempty"`   // Who should come in.
	Greet bool      `json:"greet,omitempty"` // Text is what to say to them.
	Lobby bool      `json:"lobby,omitempty"` // Who must have been let in downstairs first.
	Since time.Time `json:"since,omitzero"`  // When it was asked.
}

type plans struct {
	mu   sync.Mutex
	list []*plan
	next int
	last int        // The newest, for "cancel that".
	file string     // Empty keeps them in RAM.
	said func(plan) // Hears what came up. May be nil.

	// Waiting for an answer to "When?". Held with chat.turn.
	asking *plan
}

func (s *plans) load() {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []*plan
	if s.file == "" || !readFile(s.file, &list) {
		return
	}
	for _, x := range list {
		if x != nil && x.ID > 0 && !x.At.IsZero() {
			s.list, s.next = append(s.list, x), max(s.next, x.ID)
		}
	}
}

func (s *plans) saveLocked() {
	if s.file == "" {
		return
	}
	if err := replaceFile(s.file, s.list); err != nil {
		log.Printf("save the reminders: %v", err)
	}
}

func (s *plans) snapshot() []plan {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]plan, 0, len(s.list))
	for _, x := range s.list {
		one := *x
		if one.When = sayWhen(x.At, time.Now(), x.Days); x.After != "" {
			one.When = x.Event
		}
		out = append(out, one)
	}
	slices.SortStableFunc(out, func(a, b plan) int { return a.At.Compare(b.At) })
	return out
}

func (s *plans) add(x plan) (plan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.list) >= maxPlans {
		return x, homeSays{"There are already 30 reminders. Cancel one first."}
	}
	s.next++
	x.ID = s.next
	s.last = x.ID
	s.list = append(s.list, &x)
	s.saveLocked()
	return x, nil
}

func (s *plans) remove(id int) (plan, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, x := range s.list {
		if x.ID == id {
			s.list = slices.Delete(s.list, i, i+1)
			s.saveLocked()
			return *x, true
		}
	}
	return plan{}, false
}

func (s *plans) newest() (plan, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.list {
		if x.ID == s.last && !x.Done {
			return *x, true
		}
	}
	return plan{}, false
}

func (s *plans) ringing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.list, func(x *plan) bool {
		return x.Done && time.Since(x.At) < time.Duration(x.Ring)*time.Second
	})
}

// silence dismisses what is ringing.
func (s *plans) silence() (n int) {
	for _, x := range s.snapshot() {
		if x.Done && time.Since(x.At) < time.Duration(x.Ring)*time.Second {
			s.remove(x.ID)
			n++
		}
	}
	return n
}

// due takes out what has to happen now. It compares clock times, because a
// computer that slept has missed some of its own.
func (s *plans) due(now time.Time) (out []plan, changed bool) {
	now = now.Round(0)
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []*plan
	for _, x := range s.list {
		switch {
		case x.Done && now.Sub(x.At) > ringFor:
			changed = true
			continue
		case x.Done || now.Before(x.At):
			kept = append(kept, x)
			continue
		case x.After != "": // It never happened.
			changed = true
			continue
		}
		changed = true
		out = append(out, *x)
		if x.Days != 0 {
			again := *x
			again.At = nextDay(x.At, now, x.Days)
			kept = append(kept, &again)
		}
	}
	if changed {
		s.list = kept
		s.saveLocked()
	}
	return out, changed
}

// finish keeps something that came up on the page for a while.
func (s *plans) finish(x plan, say string, ring int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	x.ID, x.Done, x.Days, x.Say, x.Ring, x.At = s.next, true, 0, say, ring, time.Now()
	s.list = append(s.list, &x)
	s.saveLocked()
	if s.said != nil {
		s.said(x)
	}
}

func (x plan) what() string {
	switch {
	case x.Text != "":
		return x.Text
	case x.Alarm:
		return "alarm"
	}
	return "reminder"
}

func (s *plans) describe() string {
	var out []string
	for _, x := range s.snapshot() {
		if x.Done {
			out = append(out, "just came up: "+x.what())
		} else {
			when := x.When
			if x.After == "" && time.Until(x.At) < time.Hour {
				when += ", in " + left(x.At)
			}
			out = append(out, when+": "+x.what())
		}
	}
	if len(out) == 0 {
		return " No reminders are set."
	}
	return " Reminders and plans: " + strings.Join(out, "; ") + "."
}

// shift moves a plan's time.
func (s *plans) shift(id int, more time.Duration) (at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.list {
		if x.ID == id {
			x.At = x.At.Add(more)
			at = x.At
			s.saveLocked()
		}
	}
	return at
}

/* ---------- Times ---------- */

const (
	hourWord = `one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve`
	minWord  = `(?:oh|o) (?:one|two|three|four|five|six|seven|eight|nine)|ten|fifteen|twenty(?: five)?|thirty(?: five)?|forty(?: five)?|fifty(?: five)?`
	dayPart  = `morning|afternoon|evening|night`
	dayName  = `sunday|monday|tuesday|wednesday|thursday|friday|saturday`
	aDay     = `today|tonight|tomorrow(?: (?:` + dayPart + `))?|this (?:` + dayPart + `)|(?:on |next |this )?(?:` + dayName + `)(?: (?:` + dayPart + `))?`
	anEvery  = `(?:every ?day|each day|daily)(?: in the (?:` + dayPart + `))?|(?:every|each) (?:` + dayPart + `)|(?:(?:every|each) weekday|(?:on )?weekdays)(?: (?:` + dayPart + `))?|(?:every|each) weekend|(?:on )?weekends|(?:every|each) (?:` + dayName + `)(?: (?:` + dayPart + `))?|on (?:` + dayName + `)s`
	aNumber  = `\d+(?:\.\d+)?|an?|(?:twenty|thirty|forty|fifty)(?: (?:one|two|three|four|five|six|seven|eight|nine))?|` + hourWord + `|fifteen|sixty|ninety`
	aUnit    = `(?:seconds?|secs?|minutes?|mins?|hours?|hrs?)`
	aLength  = `half an? hour|an? half hour|(?:an?|the) couple (?:of )?(?:minutes|hours)|a few minutes|(?:` + aNumber + `) (?:and a half )?` + aUnit + `(?: and (?:a half|(?:` + aNumber + `) ` + aUnit + `))?`
)

var (
	inRE    = regexp.MustCompile(`^(?:(?:in|after) (?:about |another |exactly )?(` + aLength + `)(?: from now| time)?|(` + aLength + `) from now)(?: |$)`)
	clockRE = regexp.MustCompile(`^(?:(` + aDay + `|` + anEvery + `) )?(?:(at|by|around|for) (?:about |around |exactly )?)?(?:(noon|midday|midnight)|(?:(half past|quarter past|quarter to|a quarter past|a quarter to) )?(\d{1,2}:\d{2}|\d{1,4}|` + hourWord + `)(?: (` + minWord + `))?(?: ?oclock)?(?: ?(am|pm|a m|p m))?)(?: (?:in the (morning|afternoon|evening)|at (night)))?(?: (?:for )?(` + aDay + `|` + anEvery + `))?(?: |$)`)
	dayRE   = regexp.MustCompile(`^(` + aDay + `|` + anEvery + `)(?: |$)`)
	oftenRE = regexp.MustCompile(`\bevery (?:other|few|couple|half|hour|minute|\d+|` + hourWord + `|fifteen|twenty|thirty|forty)\b|\bhourly\b`)
	// Dates that only Gemini works out, and times counted from another.
	dateRE  = regexp.MustCompile(`\b(?:\d{1,2}(?:st|nd|rd|th)|january|february|march \d+|april|june|july|august|september|october|november|december|may \d+|day after tomorrow|next (?:week|month|year)|(?:in|after) (?:\w+ )?(?:days?|weeks?|months?)|(?:days?|weeks?|months?) from)\b`)
	unread  = regexp.MustCompile(`\b(?:hours?|minutes?|mins?|noon|midnight|sunset|sunrise|\d{1,2}:\d{2})\b`)
	notHour = set("percent", "dollars", "degrees", "miles", "people", "of", "and", "or", "minutes", "minute", "hours", "seconds", "songs", "times")
	glued   = regexp.MustCompile(`^(\d{1,2}(?::\d{2})?|\d{3,4})(am|pm)$`)
	dayAt   = map[string]int{"morning": 9, "afternoon": 14, "evening": 18, "night": 20}
	tied    = regexp.MustCompile(`(?i)\b(twenty|thirty|forty|fifty|half|nine|ten|eight|seven|six)-(\w+)`)
	asPast  = homeSays{"That time has already passed. When should it be?"}
)

// moment is a time phrase found in a request.
type moment struct {
	from, to int // Words.
	at       time.Time
	days     int
	past     bool
	length   bool // "In 20 minutes".
	clock    bool // Has an hour. "Tomorrow" alone doesn't.
	bare     bool // Only a number, such as "at 10".
	word     bool // Noon or midnight.
	lead     string
}

// untie makes "forty-five" two words.
func untie(s string) string { return tied.ReplaceAllString(s, "$1 $2") }

// timeTokens is w in a form for the patterns above. Each has one token, so
// positions match.
func timeTokens(w words) []string {
	out := make([]string, len(w))
	for i, x := range w {
		t := strings.Trim(strings.ToLower(strings.NewReplacer("'", "", "’", "").Replace(x.raw)), `,.;:!?"“”()`)
		if n := strings.ReplaceAll(t, ".", ""); n == "am" || n == "pm" || glued.MatchString(n) && !strings.Contains(n, ":") && !strings.Contains(strings.TrimRight(t, "apm."), ".") {
			t = n
		} else if dot := regexp.MustCompile(`^\d{1,2}\.\d{2}(?:[ap]\.?m)?$`); dot.MatchString(t) {
			t = strings.ReplaceAll(strings.Replace(t, ".", ":", 1), ".", "")
		} else if strings.Contains(t, ":") {
			t = strings.ReplaceAll(t, ".", "")
		}
		if t == "" {
			t = "_"
		}
		out[i] = t
	}
	return out
}

// moments finds every time in w.
func moments(w words, now time.Time) (out []moment) {
	t := timeTokens(w)
	for i := 0; i < len(t); i++ {
		rest := strings.Join(t[i:], " ")
		var m moment
		n := 0
		if g := inRE.FindStringSubmatch(rest); g != nil {
			long := readLength(g[1] + g[2])
			if long <= 0 {
				continue
			}
			n, m = len(strings.Fields(g[0])), moment{at: now.Add(long), length: true, clock: true}
		} else if g := clockRE.FindStringSubmatch(rest); g != nil {
			n = len(strings.Fields(g[0]))
			sure := g[2] != "" || g[3] != "" && i == 0 || g[7] != "" || strings.Contains(g[5], ":") || g[1] != "" && g[4] == "" && g[6] == "" && i+n == len(t)
			if !sure || i+n < len(t) && notHour[t[i+n]] {
				g = nil
				n = 0
			} else if m, sure = readClock(g, now); !sure {
				n = 0
			}
		}
		if n == 0 {
			g := dayRE.FindStringSubmatch(rest)
			if g == nil {
				continue
			}
			n = len(strings.Fields(g[0]))
			day := readDay(g[1])
			hour := 9
			if day.part != "" {
				hour = dayAt[day.part]
			}
			m = day.at(hour, 0, now)
			m.clock = false
		}
		m.from, m.to = i, i+n
		out = append(out, m)
		i += n - 1
	}
	return out
}

func readLength(s string) time.Duration {
	s = strings.NewReplacer("a couple of", "2", "the couple of", "2", "a couple", "2", "a few", "3", "secs", "seconds", "sec ", "second ", "hrs", "hours", "hr ", "hour ").Replace(s + " ")
	// "An hour and a half" and "2 and a half hours".
	if a, b, ok := strings.Cut(s, " and a half h"); ok {
		s = a + " h" + b + "and 30 minutes"
	}
	d, _, _ := duration(s)
	return d
}

type dayWords struct {
	part  string
	days  int
	plus  int // Days from today, or -1 if none was named.
	name  int // A weekday, or -1.
	next  bool
	today bool
}

func readDay(s string) dayWords {
	d := dayWords{plus: -1, name: -1}
	for _, p := range strings.Split(dayPart, "|") {
		if strings.Contains(s, p) {
			d.part = p
		}
	}
	for i, n := range strings.Split(dayName, "|") {
		if strings.Contains(s, n) {
			d.name = i
		}
	}
	every := strings.HasPrefix(s, "every") || strings.HasPrefix(s, "each") || strings.HasPrefix(s, "daily") || strings.HasSuffix(s, "s")
	switch {
	case s == "":
	case strings.Contains(s, "weekday"):
		d.days = 0b0111110
	case strings.Contains(s, "weekend"):
		d.days = 0b1000001
	case every && d.name >= 0:
		d.days = 1 << d.name
	case every:
		d.days = 0b1111111
	case strings.HasPrefix(s, "tomorrow"):
		d.plus = 1
	case d.name >= 0:
		d.next = strings.HasPrefix(s, "next")
	default: // Today, tonight, this evening.
		d.plus, d.today = 0, true
		if s == "tonight" {
			d.part = "night"
		}
	}
	return d
}

// at puts an exact hour, 0 to 24, on the day. now is only for what comes next.
func (d dayWords) at(hour, minute int, now time.Time) moment {
	on := func(plus int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+plus, hour, minute, 0, 0, now.Location())
	}
	switch {
	case d.days != 0:
		first := on(0)
		for i := 0; i < 8 && (d.days&(1<<first.Weekday()) == 0 || !first.After(now)); i++ {
			first = on(i)
		}
		return moment{at: first, days: d.days, clock: true}
	case d.name >= 0:
		plus := (d.name - int(now.Weekday()) + 7) % 7
		if plus == 0 && (d.next || !on(0).After(now)) {
			plus = 7
		}
		return moment{at: on(plus), clock: true}
	case d.plus >= 0:
		return moment{at: on(d.plus), past: !on(d.plus).After(now), clock: true}
	}
	at := on(0)
	if !at.After(now) {
		at = on(1)
	}
	return moment{at: at, clock: true}
}

// readClock works out an hour. Without "am" or "pm" it is the next one to come
// for today, and a time people are awake for another day.
func readClock(g []string, now time.Time) (moment, bool) {
	named := g[1]
	if named == "" {
		named = g[10]
	}
	day := readDay(named)
	part := day.part
	if g[8]+g[9] != "" {
		part = g[8] + g[9]
	}
	m := moment{}
	if g[3] != "" {
		hour := 12
		if g[3] == "midnight" {
			hour = 24
		}
		m = day.at(hour, 0, now)
		m.word, m.lead = true, g[2]
		return m, true
	}
	hour, minute, exact := 0, 0, false
	number := g[5]
	if h, mm, ok := strings.Cut(number, ":"); ok {
		hour, _ = strconv.Atoi(h)
		minute, _ = strconv.Atoi(mm)
		exact = len(h) == 2 && h[0] == '0'
	} else if n, err := strconv.Atoi(number); err == nil {
		if hour = n; len(number) > 2 {
			hour, minute = n/100, n%100
		}
		exact = len(number) == 4 && number[0] == '0'
	} else {
		hour = slices.Index(strings.Split(hourWord, "|"), number) + 1
	}
	if g[6] != "" {
		if len(number) > 2 && number[0] <= '9' {
			return m, false
		}
		for _, w := range strings.Fields(g[6]) {
			minute += numbers[w]
		}
	}
	switch strings.TrimPrefix(g[4], "a ") {
	case "half past":
		minute = 30
	case "quarter past":
		minute = 15
	case "quarter to":
		hour, minute = hour-1, 45
		if hour == 0 {
			hour = 12
		}
	}
	if hour > 24 || minute > 59 || hour == 24 && minute > 0 {
		return m, false
	}
	bare := g[7] == "" && !strings.Contains(number, ":") && part == "" && named == ""
	half := strings.ReplaceAll(g[7], " ", "")
	switch {
	case half != "" && (hour > 12 || hour == 0):
		half = "" // "13 pm".
		exact = true
	case half != "" || exact || hour > 12 || hour == 0:
	case part == "morning":
		half = "am"
	case part == "night" && (hour == 12 || hour < 5):
		half = "am" // Tonight at 1 is tomorrow.
		if day.today {
			day.plus = 1
		}
	case part != "":
		half = "pm"
	case named != "" && !day.today:
		half = "pm"
		if hour >= 7 && hour < 12 {
			half = "am"
		}
	}
	switch {
	case half == "am" && hour == 12:
		hour = 0
	case half == "pm" && hour < 12:
		hour += 12
	}
	if half != "" || exact || hour > 12 || hour == 0 {
		m = day.at(hour, minute, now)
	} else {
		found := false
		for _, h := range []int{hour % 12, hour%12 + 12, hour%12 + 24, hour%12 + 36} {
			at := time.Date(now.Year(), now.Month(), now.Day(), h, minute, 0, 0, now.Location())
			asleep := at.Hour() < 6 && now.Hour() >= 5 && now.Hour() < 20
			if !at.After(now) || asleep || day.today && h > 23 {
				continue
			}
			m, found = moment{at: at, clock: true}, true
			break
		}
		if !found {
			m = moment{at: now, past: true, clock: true}
		}
	}
	m.bare, m.lead = bare, g[2]
	return m, true
}

func nextDay(at, now time.Time, days int) time.Time {
	for i := 1; ; i++ {
		next := time.Date(at.Year(), at.Month(), at.Day()+i, at.Hour(), at.Minute(), at.Second(), 0, at.Location())
		if days&(1<<next.Weekday()) != 0 && next.After(now) {
			return next
		}
	}
}

func hourText(at time.Time) string {
	if at.Minute() == 0 {
		return at.Format("3 PM")
	}
	return at.Format("3:04 PM")
}

func sayWhen(at, now time.Time, days int) string {
	clock := "at " + hourText(at)
	switch days {
	case 0:
	case 0b1111111:
		return "every day " + clock
	case 0b0111110:
		return "every weekday " + clock
	case 0b1000001:
		return "every Saturday and Sunday " + clock
	default:
		return "every " + at.Weekday().String() + " " + clock
	}
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC) }
	switch n := int(day(at).Sub(day(now)).Hours() / 24); {
	case n == 0:
		return clock
	case n == 1:
		return "tomorrow " + clock
	case n > 1 && n < 7:
		return "on " + at.Weekday().String() + " " + clock
	}
	return "on " + at.Format("January 2") + " " + clock
}

/* ---------- Words ---------- */

var (
	remindRE   = regexp.MustCompile(`^(?:(?:set|make|create|add|give|i need|i want|start|schedule|put)(?: me)?(?: up)?(?: an?| another| the| my)? (reminder|alarm)|(remind) (?:me|us)|(?:dont|do not) let (?:me|us) (forget)|(wake) (?:me|us)(?: up)?|(alarm|reminder))(?: again)?(?: |$)`)
	remindLink = regexp.MustCompile(`^(to|that|about|of|for|saying|because|its time to)$`)
	notRemind  = set("what", "whats", "who", "whos", "how", "when", "where", "why", "which", "if", "whether", "after", "before", "once", "until")
	pointing   = set("this", "that", "it", "do this", "do that", "do it", "these", "those", "them", "him", "her", "this one", "that one")
	cancelRE   = regexp.MustCompile(`^(?:cancel|delete|remove|forget|clear|turn off|get rid of|stop) (?:(all)(?: of)? )?(?:the |my |our |that |this )?(.*?) ?(reminders?|alarms?|plans?)(?: (?:to|for|about|at|that) (.+))?$`)
	cancelIt   = set("cancel that", "cancel it", "undo that", "undo it", "cancel this", "forget it", "never mind", "nevermind", "never mind that", "delete that", "forget that", "dont", "actually never mind", "no cancel that", "no never mind")
	listRE     = regexp.MustCompile(`^(?:(?:show|tell|read|list|give)(?: me)? |what are |whats |what |do i have |do we have |are there |when is |whens )?(?:any |all )?(?:of )?(?:the |my |our )?(?:next |upcoming )?(?:reminders?|alarms?)(?: (?:do i|do we|have i) (?:have|got|set))?(?: set| coming up| today| tomorrow| for (?:today|tomorrow|me))?$`)
	snoozeRE   = regexp.MustCompile(`^(?:snooze(?: it| that)?|remind me again|remind me later|(?:five|ten|5|10) more minutes)(?: for)?(?: (.+))?$`)
	changeRE   = regexp.MustCompile(`^(?:(?:no|sorry|actually|wait|i meant|i mean|i said|make it|make that|change it to|change that to|move it to) )*(.+)$`)
	surely     = phrases("turn", "switch", "shut")
	maybeDo    = phrases("dim", "brighten", "set", "make", "stop", "pause", "resume", "mute", "unmute", "clear", "take", "open", "close", "launch", "start", "lower", "raise", "play", "put on", "lock", "unlock", "wipe", "skip", "change")
	inTheText  = []string{" how ", " recipe ", " recipes ", " i can ", " we can ", " that ", " will ", " takes ", " take ", " ready ", " happened ", " timer ", " timers ", " starting ", " starts ", " open "}
	youWords   = map[string]string{"my": "your", "me": "you", "i": "you", "im": "you're", "ive": "you've", "ill": "you'll", "id": "you'd", "mine": "yours", "myself": "yourself", "our": "your"}
)

// toYou turns "call my mom" into "call your mom".
func toYou(w words) string {
	out := make(words, len(w))
	for i, x := range w {
		out[i] = x
		you, ok := youWords[x.key]
		if !ok || x.raw == "ID" {
			if i > 0 && w[i-1].key == "i" && (x.key == "am" || x.key == "was") {
				out[i].raw = map[string]string{"am": "are", "was": "were"}[x.key]
			}
			continue
		}
		out[i].raw = you + strings.TrimLeft(x.raw, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ'’")
	}
	return strings.Trim(out.raw(), `.!?"“” `)
}

// planAsked reads a plain request for later. more means that Gemini should
// work it out. A plan without a time needs one.
func planAsked(text string, now time.Time) (x plan, when *moment, more, ok bool) {
	w := commandWords(untie(text))
	if len(w) == 0 {
		return
	}
	found := moments(w, now)
	without := func(m moment) words { return append(append(words{}, w[:m.from]...), w[m.to:]...) }
	rest := w
	if len(found) > 0 {
		rest = without(found[0])
	}
	rest = commandWords(rest.raw())
	keys := strings.Join(timeTokens(rest), " ")
	all := strings.Join(timeTokens(w), " ")
	hard := dateRE.MatchString(all) || len(found) == 0 && unread.MatchString(all) ||
		len(found) > 0 && found[0].from > 0 && slices.Contains([]string{"before", "after", "until", "till"}, w[found[0].from-1].key)

	if m := remindRE.FindStringSubmatch(keys); m != nil {
		x.Alarm = m[1] == "alarm" || m[4] != "" || m[5] == "alarm"
		n := len(strings.Fields(m[0]))
		body := rest[n:]
		if len(body) > 0 && notRemind[body[0].key] {
			return plan{}, nil, m[2] != "" && len(found) > 0, false // "Remind me what that was."
		}
		if len(body) > 0 && remindLink.MatchString(body[0].key) {
			if x.Link = body[0].key; x.Link != "that" && x.Link != "about" {
				x.Link = "to"
			}
			if body[0].key == "of" && len(found) == 0 {
				return plan{}, nil, false, false // "Remind me of her name."
			}
			body = body[1:]
		}
		if m[1] != "" && x.Link == "to" && len(body) > 0 && body[0].key == "the" {
			x.Link = "about" // "A reminder for the meeting."
		}
		if m[4] != "" && len(body) > 0 {
			body = nil // "Wake me up at 7 for work."
		}
		x.Text = short(toYou(body), 120)
		if len(body) > 0 && x.Link == "" {
			x.Link = "about"
		}
		if hard || len(found) > 1 || pointing[body.keys()] || oftenRE.MatchString(all) {
			return x, nil, true, true
		}
		if len(found) == 1 {
			return x, &found[0], false, true
		}
		return x, nil, false, true
	}

	// A request for later. "The weather at 10" can only be the time to show it
	// if that comes first or last.
	if hard || len(found) != 1 || !found[0].clock || len(rest) == 0 || found[0].lead == "for" || found[0].lead == "by" {
		return plan{}, nil, false, false
	}
	at := found[0]
	first := len(commandWords(w[:at.from].raw())) == 0
	if !first && at.to != len(w) || !canWait(rest, at, first) {
		return plan{}, nil, false, false
	}
	x.Do, x.Text = true, strings.Trim(rest.raw(), `.!? `)
	return x, &at, false, true
}

func canWait(rest words, at moment, first bool) bool {
	text := rest.raw()
	if rest.opens(never) > 0 && rest[0].key != "stop" || mentions(text, []string{" timer ", " timers "}) {
		return false
	}
	if !first { // "Turn on the lights. Play jazz at 7" is two requests.
		for _, x := range rest[:len(rest)-1] {
			if strings.ContainsAny(x.raw[len(x.raw)-1:], ".?!") && len(x.key) > 2 {
				return false
			}
		}
	}
	if rest.opens(sayWords) > 0 || rest.opens(phrases("give me")) > 0 {
		// "Tell me the weather at 10" is a question.
		return first || mentions(text, []string{" joke ", " jokes ", " the news ", " a story ", " fun fact ", " good night ", " goodnight ", " good morning "}) && !mentions(text, inTheText)
	}
	if isQuestion(rest) {
		return false
	}
	music, isMusic := musicAsked(text, playing{On: true, Title: "Music"}, true)
	_, isTV := tvAsked(text)
	switch {
	case isMusic && music.do == "later":
		return false
	case rest.opens(playWords) > 0:
		// "Play Meet Me at Midnight".
		return isTV || isMusic && (first || !at.word || anySong[music.want.Text] || slices.ContainsFunc(rest[1:], func(x word) bool { return musicWords[x.key] }))
	case rest.opens(showWords) > 0:
		return first || !mentions(text, inTheText)
	case rest.opens(phrases("put on")) > 0 && (isMusic || isTV):
		return true
	case rest.opens(putWords) > 0:
		_, _, onBoard := rest.cutBoard()
		return first || onBoard
	case rest.opens(surely) > 0:
		return first || !at.bare || !mentions(text, []string{" volume ", " brightness "})
	case rest.opens(maybeDo) > 0:
		known := isMusic || isTV || aboutDoors(rest) || decide(text).kind != routeAnswer || slices.ContainsFunc(rest, func(x word) bool { return lampWords[x.key] })
		number := !first && at.bare && (rest[0].key == "set" || rest[0].key == "make") // "Set the lights at 10."
		return known && !number
	}
	return false
}

/* ---------- Doing it ---------- */

func (x plan) confirm(now time.Time) string {
	when := sayWhen(x.At, now, x.Days)
	if gap := x.At.Sub(now); x.Days == 0 && gap < 55*time.Minute && gap > 0 {
		when = "in " + left(x.At)
	}
	switch {
	case x.Do:
		return "Okay, I'll " + toYou(split(lowerFirst(x.Text))) + " " + when + "."
	case x.Alarm && x.Text == "":
		return "The alarm will ring " + when + "."
	case x.Text == "":
		return "I'll remind you " + when + "."
	case x.Link == "to":
		return "I'll remind you " + when + " to " + lowerFirst(x.Text) + "."
	}
	return "I'll remind you " + when + " " + x.Link + " " + lowerFirst(x.Text) + "."
}

// lowerFirst keeps names and "TV" as they are.
func lowerFirst(s string) string {
	if w := split(s); len(w) > 0 && (w.opens(otherOrders) > 0 || w.opens(maybeDo) > 0 || w.opens(showWords) > 0 || w.opens(putWords) > 0) {
		return strings.ToLower(s[:1]) + s[1:]
	}
	return s
}

func (p *panel) schedule(x *exchange, one plan, when moment) (string, error) {
	now := time.Now()
	x.Note = "Reminder"
	p.plans.asking = nil
	if when.past {
		p.plans.asking = &one
		return asPast.Error(), nil
	}
	if when.at.Sub(now) > maxAhead {
		return "I can plan up to a year ahead.", nil
	}
	one.At, one.Days, one.After, one.Event = when.at.Round(0), when.days, "", ""
	if one.Do {
		w := split(one.Text)
		if err := p.doorLater(one.Text); err != nil {
			return "", err
		}
		// Voice can't start talking by itself yet, so the board has to do.
		if p.room == nil && p.board != nil && w.opens(phrases("tell", "read", "give")) > 0 {
			one.Text = "show " + w[1:].raw()
			w = split(one.Text)
		}
		if r := decide(one.Text); r.board && p.board == nil {
			return "", boardError{boardUnset}
		}
		if _, tv := tvAsked(one.Text); tv && p.tv == nil {
			return "The TV isn't connected yet.", nil
		} else if a, ok := musicAsked(one.Text, playing{}, true); ok && !tv && a.do != "video" && p.player == nil {
			return "I can't play music here yet.", nil
		}
	}
	one, err := p.plans.add(one)
	if err != nil {
		return "", err
	}
	p.hub.log("good", "Set a reminder or plan")
	return one.confirm(now), nil
}

// later handles everything about reminders and plans that fixed words can.
func (p *panel) later(ctx context.Context, x *exchange, text string) (said string, ok bool, err error) {
	now := time.Now()
	w := commandWords(untie(text))
	k := w.keys()
	near := p.lastNote() == "Reminder"
	asking := p.plans.asking
	if !near {
		asking = nil
	}
	done := func(said string) (string, bool, error) { x.Note = "Reminder"; return said, true, nil }

	if near && (cancelIt[split(untie(text)).keys()] || cancelIt[k]) {
		if asking != nil {
			p.plans.asking = nil
			return done("Okay.")
		}
		if last, ok := p.plans.newest(); ok {
			p.plans.remove(last.ID)
			p.hub.log("info", "Cancelled a reminder")
			return done("Okay, cancelled.")
		}
		return "", false, nil
	}
	if m := cancelRE.FindStringSubmatch(k); m != nil && !isQuestion(w) {
		return done(p.cancelPlans(m[1] != "" || strings.HasSuffix(m[3], "s") && m[2] == "" && m[4] == "", strings.TrimSpace(m[2]+" "+m[4]), m[3], w))
	}
	if listRE.MatchString(k) {
		return p.listPlans(ctx, x, w.opens(showWords) > 0, mentions(k, []string{" next "}))
	}
	if m := snoozeRE.FindStringSubmatch(k); m != nil {
		recent := p.plans.snapshot()
		slices.Reverse(recent)
		for _, one := range recent {
			if !one.Done || one.Do {
				continue
			}
			when := moment{at: now.Add(snoozeFor)}
			if d, _, ok := duration(k); ok && d >= time.Minute {
				when.at = now.Add(d)
			} else if found := moments(w, now); len(found) == 1 {
				when = found[0]
			}
			p.plans.remove(one.ID)
			one.Done, one.Say, one.Ring = false, "", 0
			said, err := p.schedule(x, one, when)
			return said, true, err
		}
	}
	// "At 5", after "When should I remind you?", or "no, 9:30 AM" after setting it.
	if near {
		last, set := p.plans.newest()
		body := w
		if m := changeRE.FindStringSubmatch(k); m != nil {
			body = w[len(w)-len(strings.Fields(m[1])):]
		}
		if half := body.keys(); set && asking == nil && (half == "am" || half == "pm" || half == "in the morning" || half == "in the evening" || half == "at night") {
			at := last.At
			if wantPM := half != "am" && half != "in the morning"; wantPM != (at.Hour() >= 12) {
				if at = at.Add(12 * time.Hour); at.Sub(now) > 24*time.Hour && at.Add(-24*time.Hour).After(now) && last.At.Day() == now.Day() {
					at = at.Add(-24 * time.Hour)
				}
			}
			p.plans.remove(last.ID)
			said, err := p.schedule(x, last, moment{at: at, days: last.Days})
			return said, true, err
		}
		bare := body
		if len(body) > 0 && body[0].key[:min(1, len(body[0].key))] >= "0" && len(moments(body, now)) == 0 {
			bare = append(split("at"), body...) // "9:30" or "nine".
		}
		if found := moments(bare, now); len(found) == 1 && found[0].from == 0 && found[0].to == len(bare) {
			when := found[0]
			switch {
			case asking != nil:
				said, err := p.schedule(x, *asking, when)
				return said, true, err
			case set:
				if !when.clock { // "Tomorrow" keeps the hour.
					when.at = time.Date(when.at.Year(), when.at.Month(), when.at.Day(), last.At.Hour(), last.At.Minute(), 0, 0, now.Location())
				}
				p.plans.remove(last.ID)
				said, err := p.schedule(x, last, when)
				return said, true, err
			}
		}
	}

	one, when, more, ok := planAsked(text, now)
	switch {
	case more && p.respond != nil:
		if oftenRE.MatchString(strings.Join(timeTokens(w), " ")) {
			return done("I can repeat a reminder every day or every week, but not more often yet.")
		}
		return "", false, nil // Gemini knows what "this" is.
	case more:
		return done("Tell me what to remind you of and one time, such as “remind me at 9:30 to call mom”.")
	case !ok:
		return "", false, nil
	case when == nil:
		p.plans.asking = &one
		if one.Alarm {
			return done("What time?")
		}
		return done("When should I remind you?")
	}
	said, err = p.schedule(x, one, *when)
	return said, true, err
}

func (p *panel) matching(what string, alarms bool) (out []plan) {
	w := split(what)
	found := moments(append(split("at"), w...), time.Now())
	for _, x := range p.plans.snapshot() {
		if x.Done || alarms && !x.Alarm {
			continue
		}
		same := what == ""
		if len(found) == 1 && found[0].clock && found[0].to == len(w)+1 {
			same = found[0].at.Minute() == x.At.Minute() && found[0].at.Hour()%12 == x.At.Hour()%12
		} else if !same {
			has := " " + split(x.Text+" "+x.When).keys() + " "
			same = !slices.ContainsFunc(split(toYou(w)), func(s word) bool {
				return s.key != "the" && s.key != "to" && !strings.Contains(has, " "+s.key+" ")
			})
		}
		if same {
			out = append(out, x)
		}
	}
	return out
}

func (p *panel) cancelPlans(all bool, what, kind string, w words) string {
	alarms := strings.HasPrefix(kind, "alarm")
	name := strings.TrimSuffix(kind, "s")
	found := p.matching(what, alarms)
	switch {
	case len(found) == 0 && what == "":
		return "No " + name + "s are set."
	case len(found) == 0:
		return "I don't have that " + name + "." + p.plans.describe()
	case len(found) > 1 && !all:
		if last, ok := p.plans.newest(); ok && p.lastNote() == "Reminder" && what == "" && mentions(w.raw(), []string{" that ", " this "}) {
			found = []plan{last}
			break
		}
		var names []string
		for _, x := range found[:min(len(found), 4)] {
			names = append(names, x.what()+" "+x.When)
		}
		return "Which one: " + strings.Join(names, ", or ") + "?"
	}
	for _, x := range found {
		p.plans.remove(x.ID)
	}
	p.hub.log("info", "Cancelled a reminder")
	if len(found) > 1 {
		return "Cancelled all " + strconv.Itoa(len(found)) + "."
	}
	return "Cancelled: " + found[0].what() + " " + found[0].When + "."
}

func (p *panel) listPlans(ctx context.Context, x *exchange, show, next bool) (string, bool, error) {
	x.Note = "Reminder"
	var said, rows []string
	for _, one := range p.plans.snapshot() {
		if one.Done || next && len(said) > 0 {
			continue
		}
		said = append(said, upperFirst(one.When)+": "+one.what()+".")
		at := strings.ReplaceAll(one.At.Format("3:04PM"), ":00", "")
		if one.After != "" {
			at = strings.ToUpper(strings.Fields(one.After)[0])
		}
		what, _ := fitBoard(one.what())
		row := at + " " + strings.Join(what, " ")
		rows = append(rows, strings.TrimSpace(row[:min(len(row), boardCols)]))
	}
	if len(said) == 0 {
		return "You have no reminders.", true, nil
	}
	if show && p.board != nil {
		lines := rows[:min(len(rows), boardRows)]
		if err := p.board.show(ctx, lines, boardSeconds); err != nil {
			return "", true, boardError{err}
		}
		x.Board, x.To = lines, "board"
	}
	if n := len(said); n > 5 {
		said = append(said[:5], fmt.Sprintf("And %d more.", n-5))
	}
	return strings.Join(said, " "), true, nil
}

func upperFirst(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

var planOrders = regexp.MustCompile(`REMIND:|LATER:`)

// planOrder does what Gemini asked for, one line at a time.
func (p *panel) planOrder(ctx context.Context, x *exchange, reply string) (string, error) {
	if w := commandWords(x.Question); isQuestion(w) && w.opens(phrases("tell me")) == 0 {
		said, err := p.consult(ctx, x, x.Question, "\n\n(They only asked a question, so answer it in words, without REMIND: or LATER:.)")
		if err == nil && orders(said) {
			said = "I'm not sure. Try asking another way."
		}
		return said, err
	}
	var said []string
	starts := planOrders.FindAllStringIndex(reply, -1)
	for i, at := range starts { // Its lines can arrive as one.
		end := len(reply)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		do := strings.HasPrefix(reply[at[0]:], "LATER:")
		what, _, _ := strings.Cut(strings.TrimSpace(reply[at[1]:end]), "\n")
		if len(said) == maxCommands {
			said = append(said, "I stopped after four.")
			break
		}
		what = strings.TrimSpace(what)
		if name, found := strings.CutPrefix(what, "CANCEL"); found {
			name = strings.Trim(name, " .:")
			said = append(said, p.cancelPlans(strings.EqualFold(name, "all"), strings.TrimPrefix(strings.ToLower(name), "all"), "reminder", nil))
			continue
		}
		parts := strings.Split(what, "|")
		at, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(parts[0]), time.Local)
		if err != nil || len(parts) < 2 {
			said = append(said, "When should that be?")
			continue
		}
		when := moment{at: at, past: !at.After(time.Now())}
		if len(parts) > 2 {
			when.days = readDay(strings.ToLower(strings.TrimSpace(parts[2]))).days
			if when.days != 0 && (when.past || when.days&(1<<at.Weekday()) == 0) {
				when.at, when.past = nextDay(at, time.Now(), when.days), false
			}
		}
		body := split(strings.TrimSpace(parts[1]))
		one := plan{Do: do, Text: short(toYou(body), 120), Link: "to"}
		if do {
			one.Text = short(body.raw(), 200)
		}
		if one.Text == "" || do && orders(one.Text) {
			said = append(said, "What should I do then?")
			continue
		}
		done, err := p.schedule(x, one, when)
		if err != nil {
			done = explain(err)
		}
		said = append(said, done)
	}
	if len(said) == 0 {
		return "When should that be?", nil
	}
	return strings.Join(said, " "), nil
}

/* ---------- When it's time ---------- */

// keepTime runs for as long as Core does.
func (p *panel) keepTime() {
	for range time.Tick(time.Second) {
		p.comeUp(time.Now())
	}
}

func (p *panel) comeUp(now time.Time) {
	p.notice()
	due, changed := p.plans.due(now)
	for _, x := range due {
		p.fire(x, now)
	}
	if changed {
		p.hub.wake()
	}
}

func (p *panel) fire(x plan, now time.Time) {
	late := now.Sub(x.At)
	if p.inMommyMode() && p.mommy != nil {
		x.Voice = mommy
	}
	if x.Do {
		if late > lateRequest {
			p.hub.log("bad", "Missed a planned request, because Core wasn't running")
			if x.Days == 0 {
				p.plans.finish(x, "I was off "+sayWhen(x.At, now, 0)+", so I didn't "+toYou(split(lowerFirst(x.Text)))+".", 0)
			}
			return
		}
		go p.carryOutPlan(x)
		return
	}
	if late > lateAlarm && (x.Alarm || x.Days != 0) {
		p.hub.log("bad", "Missed a reminder, because Core wasn't running")
		return
	}
	say, ring := "Reminder: "+x.Text+".", reminderRing
	switch {
	case x.Alarm:
		ring = alarmRing
		if say = "It's " + hourText(x.At) + "."; x.Text != "" {
			say += " " + upperFirst(x.Text) + "."
		}
	case x.Text == "":
		say = "This is your " + hourText(x.At) + " reminder."
	case x.Event != "" && x.Link == "":
		say = upperFirst(x.Text) + "." // "Tell me when the door opens."
	case late > lateRequest:
		say = "Reminder from " + strings.TrimPrefix(hourText(x.At), "at ") + ", when I was off: " + x.Text + "."
	}
	p.plans.finish(x, say, ring)
	p.hub.log("good", "A reminder came up")
	if p.board == nil || x.Text == "" {
		return
	}
	lines, cut := fitBoard("REMINDER: " + x.Text)
	if cut {
		lines, _ = fitBoard(x.Text)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if err := p.board.show(ctx, lines, boardSeconds); err != nil {
			p.hub.log("bad", "A reminder didn't reach the board")
		}
	}()
}

// carryOutPlan does a request as if it was asked just now.
func (p *panel) carryOutPlan(x plan) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	for p.take(ctx) != nil {
		if ctx.Err() != nil {
			p.plans.finish(x, "I was too busy to "+toYou(split(lowerFirst(x.Text)))+".", 0)
			p.hub.wake()
			return
		}
	}
	defer p.leave()
	if x.Back != nil {
		p.putThingsBack(ctx, x)
		return
	}
	e := exchange{Question: x.Text, Voice: x.Voice, planned: true, greet: x.Greet, who: x.Who}
	err := p.answer(ctx, &e, "planned")
	x.Voice = e.Voice
	switch {
	case err != nil:
		p.plans.finish(x, "I couldn't "+toYou(split(lowerFirst(x.Text)))+". "+explain(err), 0)
		p.hub.log("bad", "A planned request failed")
	case x.Greet || e.To != "board" && (split(x.Text).opens(sayWords) > 0 || split(x.Text).opens(phrases("give")) > 0):
		p.plans.finish(x, e.Answer, 0)
		p.hub.log("good", "Carried out a planned request")
	default: // Lights and the board speak for themselves.
		p.hub.log("good", "Carried out a planned request")
	}
	p.hub.wake()
}

func (p *panel) stopPlan(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		ID int `json:"id"`
	}
	if !receive(w, r, &body) {
		return
	}
	if _, ok := p.plans.remove(body.ID); ok {
		p.hub.log("info", "Removed a reminder")
	}
	send(w, http.StatusOK, map[string]any{"plans": p.plans.snapshot()})
}

// plansFile is where virtual mode keeps reminders, which otherwise starts empty.
func plansFile(dir string) string {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir + string(os.PathSeparator) + "reminders.json"
}
