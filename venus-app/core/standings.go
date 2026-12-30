package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// League tables come from ESPN's feed, because search results mix old and new
// records. It is free, needs no key and is unofficial, so Core searches instead
// when it fails.

const tableURL = "https://site.api.espn.com/apis/v2/sports/"

var leagues = map[string]string{"NBA": "basketball/nba", "WNBA": "basketball/wnba", "NFL": "football/nfl", "MLB": "baseball/mlb", "NHL": "hockey/nhl"}

type team struct {
	name, place, nick, short string
	record, behind           string
	seed                     int
	pct                      float64
}

type conference struct {
	name, short string
	teams       []team
}

type table struct {
	league, season string // season is empty while it is being played.
	groups         []conference
}

func (l *live) standings(ctx context.Context, league string) *table {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.tableURL+leagues[league]+"/standings", nil)
	if err != nil {
		return nil
	}
	res, err := l.client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var reply struct {
		Season   struct{ DisplayName string }
		Children []struct {
			Name      string
			Standings struct {
				SeasonDisplayName string
				Entries           []struct {
					Team struct {
						DisplayName, Location, Name, Abbreviation string
					}
					Stats []struct {
						Name, DisplayValue string
						Value              float64
					}
				}
			}
		}
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&reply) != nil {
		return nil
	}
	t := &table{league: league}
	for _, c := range reply.Children {
		g := conference{name: c.Name, short: strings.TrimSuffix(c.Name, "ern Conference")}
		switch c.Name {
		case "American Football Conference":
			g.name, g.short = "AFC", "AFC"
		case "National Football Conference":
			g.name, g.short = "NFC", "NFC"
		case "American League":
			g.short = "AL"
		case "National League":
			g.short = "NL"
		case "Eastern Conference", "Western Conference":
			g.name = g.short
		}
		for _, e := range c.Standings.Entries {
			x := team{name: e.Team.DisplayName, place: e.Team.Location, nick: e.Team.Name, short: e.Team.Abbreviation}
			for _, s := range e.Stats {
				switch s.Name {
				case "overall":
					x.record, _, _ = strings.Cut(s.DisplayValue, ",")
				case "gamesBehind":
					x.behind = s.DisplayValue
				case "winPercent":
					x.pct = s.Value
				case "playoffSeed":
					x.seed = int(s.Value)
				}
			}
			if x.name != "" && x.record != "" && x.seed > 0 {
				g.teams = append(g.teams, x)
			}
		}
		if len(g.teams) == 0 {
			return nil
		}
		sort.SliceStable(g.teams, func(i, j int) bool { return g.teams[i].seed < g.teams[j].seed })
		if league == "NFL" || league == "MLB" { // Division winners are seeded above teams with better records.
			sort.SliceStable(g.teams, func(i, j int) bool { return g.teams[i].pct > g.teams[j].pct })
		}
		if s := c.Standings.SeasonDisplayName; s != reply.Season.DisplayName {
			t.season = s
		}
		t.groups = append(t.groups, g)
	}
	if len(t.groups) == 0 {
		return nil
	}
	return t
}

// named finds the teams a question is about.
func (t *table) named(question string) (out []string, rows []string) {
	k := " " + split(question).keys() + " "
	places := map[string]int{}
	for _, g := range t.groups {
		for _, x := range g.teams {
			places[x.place]++
		}
	}
	has := func(name string) bool { return mentionsName(k, name) }
	for _, g := range t.groups {
		for _, x := range g.teams {
			if !has(x.nick) && !(places[x.place] == 1 && has(x.place)) {
				continue
			}
			verb := "are"
			if t.season != "" {
				verb = "finished"
			}
			s := fmt.Sprintf("the %s %s %s in the %s at %s", x.name, verb, place(t, x), g.name, x.record)
			if x.behind != "" && x.behind != "-" && t.league != "NFL" && t.league != "NHL" {
				s += ", " + x.behind + " games back"
			}
			out = append(out, s)
			rows = append(rows, fmt.Sprintf("%s %s %s", x.short, x.record, strings.ToUpper(ordinal(x.seed))))
		}
	}
	return out, rows
}

func mentionsName(keys, name string) bool {
	n := split(name).keys()
	return n != "" && (strings.Contains(keys, " "+n+" ") || strings.Contains(keys, " "+n+"s ")) // "Boston's"
}

// asked keeps only the conference a question names.
func (t *table) asked(question string) []conference {
	k := " " + split(question).keys() + " "
	var out []conference
	for _, g := range t.groups {
		if mentionsName(k, g.name) || mentionsName(k, g.short) || mentionsName(k, g.short+"ern") {
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		return t.groups
	}
	return out
}

// say answers with the teams asked about, or the top of each table.
func (t *table) say(question string) (spoken, board string) {
	out, rows := t.named(question)
	if len(out) == 0 || len(out) > boardRows {
		out, rows = nil, []string{t.league + " LEADERS"}
		for _, g := range t.asked(question) {
			top := g.teams[:min(5, len(g.teams))]
			var rest []string
			for _, x := range top[1:] {
				rest = append(rest, fmt.Sprintf("%s at %s", x.nick, x.record))
			}
			verb := "lead"
			if t.season != "" {
				verb = "finished first"
			}
			s := fmt.Sprintf("in the %s, the %s %s at %s", g.name, top[0].name, verb, top[0].record)
			if len(rest) > 0 {
				s += ", followed by the " + listed(rest)
			}
			out = append(out, s)
			row := strings.ToUpper(g.short)
			for _, x := range top {
				if len(row)+1+len(x.short) <= boardCols {
					row += " " + x.short
				}
			}
			rows = append(rows, row)
		}
	}
	if t.season != "" {
		out[0] = "last season, " + out[0]
	}
	for i, s := range out {
		out[i] = strings.ToUpper(s[:1]) + s[1:] + "."
	}
	return strings.Join(out, " "), strings.Join(rows, "\n")
}

func place(t *table, x team) string {
	if t.league == "NFL" || t.league == "MLB" {
		return "the number " + fmt.Sprint(x.seed) + " seed"
	}
	return ordinal(x.seed)
}

func ordinal(n int) string {
	end := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			end = "st"
		case 2:
			end = "nd"
		case 3:
			end = "rd"
		}
	}
	return fmt.Sprint(n) + end
}
