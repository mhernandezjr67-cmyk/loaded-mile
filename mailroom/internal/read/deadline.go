package read

import (
	"image"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Deadline is a date by which something must be answered.
type Deadline struct {
	Date    string
	How     string // stated, or counted from another date
	From    string // letter_date or received_on, when counted
	Days    int
	Working bool
	For     string // reply, or call
	Quote   *Fact  // the words it came from
	Count   *Fact  // the number of days, when counted
	Problem string // letter_date_missing, start_unclear
}

var (
	dueBy = regexp.MustCompile(`(?i)(?:\b(?:by|before|than|until)|\b(?:due|deadline|last day|date to|respond|reply)\b[^.]{0,50}?(?:\bis|\bon|:))\s+(?:close of business\s+)?(?:on\s+)?(?:\w+day,?\s+)?(` + DateText + `)`)
	days  = `(?:([a-z][a-z\- ]{2,24}?)\s*)?\(?\s*(\d{1,3})?\s*\)?[.,]?\s*`
	// "within thirty (30) calendar days from the date of this letter"
	within = regexp.MustCompile(`(?i)\b(?:within|in|have|allows?|has|no later than|not later than|no more than)\s+(?:the next\s+)?` + days + `(calendar|business|working)?\s*days?\b\s*(of|from|after|following|to)?\s*([^.;]{0,60})`)

	dueCue  = regexp.MustCompile(`(?i)last day|\bask\b|\bget\b|hear (?:from|back)|hand over|\bwrite|\bcontact|\bmust\b|\bbring|complete|object|\bact\b|comply|needed|respon|reply|receiv|return|submit|send|sent\b|file|filed|due\b|deadline|produce|confirm|provide|postmark|appeal|request|dispute|reconsider|answer|furnish|forward|mail`)
	notOurs = regexp.MustCompile(`(?i)\bwe (?:will|shall|answer|must (?:decide|answer|reply))|\bwill be (?:paid|processed|mailed|decided)|\bour (?:decision|answer|reply)|you will (?:receive|hear)|date of (?:service|birth)|valid|services? (?:rendered|provided)`)
	forCall = regexp.MustCompile(`(?i)peer[- ]to[- ]peer|telephone|phone call|\bcall\b`)
	appeal  = regexp.MustCompile(`(?i)second look|another review|appeal|reconsider|redetermin|dispute|grievance`)
)

// firmLimit is a limit whatever the rest of the sentence says.
var firmLimit = regexp.MustCompile(`(?i)(?:no later than|not later than|on or before)\s*$`)

type sentence struct{ a, b int }

var abbrev = regexp.MustCompile(`(?i)\b(?:no|dr|st|mr|mrs|ms|jan|feb|mar|apr|jun|jul|aug|sep|sept|oct|nov|dec|inc|attn|ref|acct|[a-z])$`)

func sentences(t string) []sentence {
	var out []sentence
	a := 0
	for i := 0; i < len(t); i++ {
		end := false
		switch t[i] {
		case '.', '?', '!':
			end = i+1 == len(t) || (t[i+1] == ' ' || t[i+1] == '\n') && !abbrev.MatchString(t[a:i])
		}
		if end {
			out = append(out, sentence{a, i + 1})
			a = i + 1
		}
	}
	if a < len(t) {
		out = append(out, sentence{a, len(t)})
	}
	return out
}

// SetDeadline works out the reply date from what the paper says. It never
// falls back on a usual or legal limit: when the paper gives none, a person
// is told so.
func (s *Sheet) SetDeadline(received string) {
	if s.Kind != Denial && s.Kind != Records && s.Kind != Legal {
		return
	}
	var all []*Deadline
	letter := ""
	if f := s.Get("letter_date"); f != nil {
		letter = f.Str()
	}
	for _, p := range s.Pages {
		flat := strings.ReplaceAll(p.Text, "\n", " ")
		for _, z := range sentences(flat) {
			t := flat[z.a:z.b]
			for _, m := range dueBy.FindAllStringSubmatchIndex(t, -1) {
				lead := t[max(0, m[2]-90):m[2]]
				if !dueCue.MatchString(lead) && !firmLimit.MatchString(lead) || notOurs.MatchString(lead) {
					continue
				}
				if v, ok := ParseDate(t[m[2]:m[3]]); ok && v > letter {
					d := &Deadline{Date: v, How: "stated", For: use(t), Quote: p.fact("reply_by", "date", valueAt{p.span(z.a+m[2], z.a+m[3]), v})}
					all = append(all, d)
				}
			}
			for _, m := range within.FindAllStringSubmatchIndex(t, -1) {
				if notOurs.MatchString(t[max(0, m[0]-60):m[0]]) || !dueCue.MatchString(t) {
					continue
				}
				n := 0
				if m[4] >= 0 {
					n, _ = strconv.Atoi(t[m[4]:m[5]])
				}
				if m[2] >= 0 {
					w, ok := WordsToNumber(strings.Fields(t[m[2]:m[3]]))
					switch {
					case ok && n == 0:
						n = int(w)
					case ok && int(w) != n: // the words and the figure disagree
						n = min(n, int(w))
					}
				}
				if n < 1 || n > 400 {
					continue
				}
				d := &Deadline{How: "counted", Days: n, For: use(t)}
				if m[6] >= 0 {
					u := strings.ToLower(t[m[6]:m[7]])
					d.Working = u != "calendar"
				}
				after := strings.ToLower(t[m[10]:m[11]])
				base := ""
				switch {
				case strings.Contains(after, "recei"):
					d.From, base = "received_on", received
				case strings.Contains(after, "date") || strings.Contains(after, "this") || strings.Contains(after, "letter") || strings.Contains(after, "notice"):
					d.From, base = "letter_date", letter
				default:
					d.From, base, d.Problem = "letter_date", letter, "start_unclear"
				}
				if base == "" {
					d.Problem = "letter_date_missing"
				} else {
					d.Date = addDays(base, n, d.Working)
				}
				if m[4] >= 0 {
					d.Count = p.fact("days", "days", valueAt{p.span(z.a+m[4], z.a+m[5]), t[m[4]:m[5]]})
					// Take in "within" and "days" when they share the line: a lone
					// number is too little to read well.
					d.Count.Box = p.sameLine(p.span(z.a+m[0], z.a+m[10]), d.Count.Box)
				}
				d.Quote = p.fact("reply_by", "text", valueAt{p.span(z.a+m[0], z.a+m[1]), d.Date})
				all = append(all, d)
			}
		}
	}
	if f := s.Get("due_date"); f != nil {
		dup := false
		for _, d := range all {
			dup = dup || d.Date == f.Str() && d.How == "stated"
		}
		if !dup {
			q := *f
			q.Name = "reply_by"
			all = append(all, &Deadline{Date: f.Str(), How: "stated", For: "reply", Quote: &q})
		}
		delete(s.Facts, "due_date")
	}
	// An appeal date outranks others on a denial. After that the earliest wins.
	better := func(a, b *Deadline) bool {
		if (a.For == "call") != (b.For == "call") {
			return b.For == "call"
		}
		if s.Kind == Denial && (a.For == "appeal") != (b.For == "appeal") {
			return a.For == "appeal"
		}
		if (a.Date == "") != (b.Date == "") {
			return b.Date == ""
		}
		return a.Date < b.Date
	}
	for _, d := range all {
		if s.Deadline == nil || better(d, s.Deadline) {
			s.Deadline = d
		}
	}
	for _, d := range all {
		if d != s.Deadline {
			s.Others = append(s.Others, d)
		}
	}
}

func (p *Page) sameLine(ws []int, b image.Rectangle) image.Rectangle {
	for _, w := range ws {
		if q := p.W[w].Box; q.Min.Y < b.Max.Y-b.Dy()/3 && q.Max.Y > b.Min.Y+b.Dy()/3 {
			b = b.Union(q)
		}
	}
	return b
}

func use(t string) string {
	switch {
	case forCall.MatchString(t) && !strings.Contains(strings.ToLower(t), "written"):
		return "call"
	case appeal.MatchString(t):
		return "appeal"
	}
	return "reply"
}

func addDays(from string, n int, working bool) string {
	t, err := time.Parse(Day, from)
	if err != nil {
		return ""
	}
	if !working {
		return t.AddDate(0, 0, n).Format(Day)
	}
	for n > 0 {
		t = t.AddDate(0, 0, 1)
		if t.Weekday() != time.Saturday && t.Weekday() != time.Sunday && !holiday(t) {
			n--
		}
	}
	return t.Format(Day)
}

// holiday covers the United States federal holidays.
func holiday(t time.Time) bool {
	fixed := func(m time.Month, d int) bool {
		h := time.Date(t.Year(), m, d, 0, 0, 0, 0, time.UTC)
		switch h.Weekday() {
		case time.Saturday:
			h = h.AddDate(0, 0, -1)
		case time.Sunday:
			h = h.AddDate(0, 0, 1)
		}
		return h.Equal(t)
	}
	nth := func(m time.Month, wd time.Weekday, n int) bool {
		return t.Month() == m && t.Weekday() == wd && (t.Day()-1)/7+1 == n
	}
	return fixed(time.January, 1) || fixed(time.June, 19) || fixed(time.July, 4) || fixed(time.November, 11) || fixed(time.December, 25) ||
		t.Month() == time.December && t.Day() == 31 && t.Weekday() == time.Friday || // New Year's Day on a Saturday
		nth(time.January, time.Monday, 3) || nth(time.February, time.Monday, 3) || nth(time.September, time.Monday, 1) ||
		nth(time.October, time.Monday, 2) || nth(time.November, time.Thursday, 4) ||
		t.Month() == time.May && t.Weekday() == time.Monday && t.Day() > 24
}
