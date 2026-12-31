package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestCalculate(t *testing.T) {
	now := time.Date(2026, 12, 30, 23, 30, 0, 0, time.FixedZone("EST", -5*3600))
	for sum, want := range map[string]string{
		"4837 * 2919": "14119203", "67.50 * 1.18 / 3": "26.55", "10 / 4": "2.5", "(1 + 2) * -3": "-9", "1,200 × 2": "2400", "7 / 3": "2.333333",
		"days(2027-03-01)": "61", "days(2026-12-31) + 1": "2", "years(1994-06-03)": "32", "years(2000-12-31)": "25", "years(2000-12-30)": "26", "010 + 1": "11", "0.5 + 0": "0.5", "0 * 5": "0",
		"1 / 0": "", "2 ** 3": "", "os.Exit(1)": "", "5 % 2": "", "": "", `"a" + "b"`: "", "1 << 40": "",
	} {
		got, err := calculate(sum, now)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%q = %q, %v, want %q", sum, got, err, want)
		}
	}
}

func TestCoreDoesTheSum(t *testing.T) {
	asked := []string{}
	p := newPanel(panelConfig{lookups: newLive("", ""), respond: func(_ context.Context, m []message) (string, error) {
		asked = append(asked, m[len(m)-1].Parts[0].Text)
		if len(asked) == 1 {
			return "CALC: 4837 * 2919", nil
		}
		return "It's 14,119,203.", nil
	}})
	x := exchange{Question: "What is 4837 times 2919?"}
	if err := p.carryOut(context.Background(), &x); err != nil || x.Answer != "It's 14,119,203." || len(asked) != 2 || !strings.Contains(asked[1], "= 14119203.") {
		t.Errorf("answer = %q, %v, asked %q", x.Answer, err, asked)
	}
}
