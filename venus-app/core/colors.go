package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The colors Home Assistant's own sentences know, apart from black and brown,
// which no light can make. The values are how an LED shows them.
var palette = []struct {
	name    string
	r, g, b int
}{
	{"red", 255, 0, 0}, {"orange", 255, 140, 0}, {"yellow", 255, 235, 0}, {"green", 0, 255, 0}, {"blue", 0, 0, 255},
	{"purple", 170, 0, 255}, {"purple", 255, 0, 255}, {"pink", 255, 150, 180}, {"turquoise", 64, 224, 208},
}

const (
	white      = "#FFFFFF"
	colorNames = "white, red, orange, yellow, green, blue, purple, pink or turquoise"
	// Added for lights that can change color. Home Assistant doesn't know "set
	// the living room lights to blue", but it knows the sentence below.
	colorStyle = " Lights marked “any color” can be " + colorNames + ". To change one, use DO: set the desk lamp to blue. " +
		"For every light in a room use one command, such as DO: set the lights in the living room to blue. " +
		"Use only those color names. For any other color use the nearest one, such as turquoise for teal, purple for lavender or white for warm white. " +
		"If they want more than one color, such as a team's or a flag's, share them out over the lights by name, one DO: per light, because a second color for the same light replaces the first. If they want a mood, choose a color and brightness that suit it. A color and a brightness need a DO: each, the color first. " +
		"No light can be black or brown, and you can't make lights flash, fade or change by themselves, so say that if they ask, without any DO:."
	noColorStyle = " None of the lights can change color. If they want a color, say so without any DO:."
)

// colorOf returns a color's value, or "" for a word that isn't one.
func colorOf(name string) string {
	if name == "white" {
		return white
	}
	for _, c := range palette {
		if c.name == name {
			return fmt.Sprintf("#%02X%02X%02X", c.r, c.g, c.b)
		}
	}
	return ""
}

func rgbOf(hex string) (r, g, b int, ok bool) {
	if !hexColor.MatchString(hex) {
		return
	}
	n, _ := strconv.ParseInt(hex[1:], 16, 32)
	return int(n >> 16), int(n >> 8 & 255), int(n & 255), true
}

// tint is the color a light shows, or "" if that is a kind of white.
func tint(hex string) string {
	r, g, b, ok := rgbOf(hex)
	if most := max(r, g, b); !ok || most-min(r, g, b) <= most/8 {
		return ""
	}
	return strings.ToUpper(hex)
}

// colorName is the nearest color with a name.
func colorName(hex string) string {
	r, g, b, ok := rgbOf(tint(hex))
	if !ok {
		return "white"
	}
	best, name := math.MaxInt, ""
	for _, c := range palette {
		if d := (r-c.r)*(r-c.r) + (g-c.g)*(g-c.g) + (b-c.b)*(b-c.b); d < best {
			best, name = d, c.name
		}
	}
	return name
}

// joinLight makes "Set the lamp to red" and "Set the lamp to 30%" one sentence,
// in either order.
func joinLight(before, next string) (string, bool) {
	i, j := strings.LastIndex(before, " to "), strings.LastIndex(next, " to ")
	if i < 0 || j < 0 || before[:i] != next[:j] {
		return "", false
	}
	color, level := before[i+4:], next[j+4:]
	if colorOf(color) == "" {
		color, level = level, color
	}
	if colorOf(color) == "" || level != fmt.Sprintf("%d%%", percentIn(level)) {
		return "", false
	}
	return before[:i] + " to " + color + " at " + level, true
}

// colorIn finds the one color a sentence names. Two colors are two commands,
// and "the blue light" is a light rather than a wish.
func colorIn(w words) string {
	found := ""
	for i, x := range w {
		if colorOf(x.key) == "" {
			continue
		}
		if found != "" || i+1 < len(w) && lampWords[w[i+1].key] {
			return ""
		}
		found = x.key
	}
	return found
}
