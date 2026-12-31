package main

import (
	"errors"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A language model guesses at arithmetic and says it with confidence. Core does
// the sum, and the model only decides which one is needed.

const (
	calcStyle = "Never do arithmetic or count days in your head, except for the simplest sums. Reply only with CALC: and one expression with + - * / and parentheses, " +
		"such as CALC: 67.50 * 1.18 / 3, or for the days from today until a date CALC: days(2027-03-01), or for someone's age CALC: years(1994-06-03). You will get the result to answer with. "
	calcDone = "\n\n(Worked out exactly: %s = %s. Answer their question in words with this result, rounded sensibly, and don't use CALC: again.)"
)

var (
	badSum  = errors.New("not a sum")
	yearsOf = regexp.MustCompile(`years\(\s*"?(\d{4})-(\d{1,2})-(\d{1,2})"?\s*\)`)
	daysTo  = regexp.MustCompile(`days\(\s*"?(\d{4})-(\d{1,2})-(\d{1,2})"?\s*\)`)
	sumLine = regexp.MustCompile(`CALC:\s*([^\n=]+)`)
)

// sumIn finds what the model wants worked out.
func sumIn(reply string) (string, bool) {
	m := sumLine.FindStringSubmatch(reply)
	if m == nil {
		return "", false
	}
	return strings.Trim(m[1], " .`"), true
}

// calculate works out + - * / exactly. Nothing else can be written in it.
func calculate(sum string, now time.Time) (string, error) {
	if len(sum) > 200 {
		return "", badSum
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	text := daysTo.ReplaceAllStringFunc(sum, func(s string) string {
		m := daysTo.FindStringSubmatch(s)
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		return "(" + strconv.Itoa(int(time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC).Sub(today).Hours()/24)) + ")"
	})
	text = yearsOf.ReplaceAllStringFunc(text, func(s string) string {
		m := yearsOf.FindStringSubmatch(s)
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		n := now.Year() - y
		if int(now.Month()) < mo || int(now.Month()) == mo && now.Day() < d {
			n-- // The birthday is still to come.
		}
		return "(" + strconv.Itoa(n) + ")"
	})
	text = strings.NewReplacer("×", "*", "÷", "/", "−", "-", ",", "", "$", "").Replace(text)
	tree, err := parser.ParseExpr(text)
	if err != nil {
		return "", badSum
	}
	v, err := work(tree)
	if err != nil {
		return "", err
	}
	r, ok := new(big.Rat).SetString(v.ExactString())
	if !ok {
		return "", badSum
	}
	if r.IsInt() {
		return r.Num().String(), nil
	}
	return strings.TrimRight(r.FloatString(6), "0"), nil
}

func work(e ast.Expr) (constant.Value, error) {
	switch e := e.(type) {
	case *ast.ParenExpr:
		return work(e.X)
	case *ast.BasicLit:
		if e.Kind == token.INT || e.Kind == token.FLOAT {
			if v := constant.MakeFromLiteral(strings.TrimLeft(e.Value[:len(e.Value)-1], "0")+e.Value[len(e.Value)-1:], token.FLOAT, 0); v.Kind() != constant.Unknown {
				return constant.ToFloat(v), nil
			}
		}
	case *ast.UnaryExpr:
		if v, err := work(e.X); err == nil && e.Op == token.SUB {
			return constant.UnaryOp(token.SUB, v, 0), nil
		}
	case *ast.BinaryExpr:
		a, err := work(e.X)
		if err != nil {
			return nil, err
		}
		b, err := work(e.Y)
		if err != nil || e.Op != token.ADD && e.Op != token.SUB && e.Op != token.MUL && e.Op != token.QUO || e.Op == token.QUO && constant.Sign(b) == 0 {
			return nil, badSum
		}
		return constant.BinaryOp(a, e.Op, b), nil
	}
	return nil, badSum
}
