// Package paper writes the report as one page that can be printed, saved and sent. It holds
// no patient and no claim.
package paper

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"

	"loadedmile/checkup/edi"
	"loadedmile/checkup/look"
)

//go:embed report.html
var page string

func dollars(c int64) string { return edi.Dollars(c) }

// round is for sentences, where cents only get in the way.
func round(c int64) string {
	s := edi.Dollars((c + 50) / 100 * 100)
	return strings.TrimSuffix(s, ".00")
}

func day(s string) string {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return "not known"
	}
	return t.Format("January 2, 2006")
}

func num(n int) string {
	s := edi.Dollars(int64(n) * 100)
	return strings.TrimSuffix(strings.TrimPrefix(s, "$"), ".00")
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return num(n) + " " + what + "s"
}

func percent(a, b int) string {
	if b == 0 {
		return ""
	}
	return fmt.Sprintf("%.0f%%", float64(a)*100/float64(b))
}

var tmpl = template.Must(template.New("report").Funcs(template.FuncMap{
	"dollars": dollars, "round": round, "day": day, "num": num, "count": count, "percent": percent,
	"share": func(part, all int64) float64 {
		if all <= 0 {
			return 0
		}
		return float64(part) * 100 / float64(all)
	},
	"worth": func(s look.Sum) string {
		switch {
		case s.Rides == 0:
			return ""
		case s.Unvalued == s.Rides:
			return "not known"
		}
		return dollars(s.Cents)
	},
	"first": func(n int, l []look.ReasonRow) []look.ReasonRow { return l[:min(n, len(l))] },
	"sub":   func(a, b int) int { return a - b },
}).Parse(page))

// Write writes the report.
func Write(w io.Writer, r *look.Report) error { return tmpl.Execute(w, r) }
