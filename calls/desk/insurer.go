package desk

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/calls/books"
)

// Results are what an insurer can say about a claim.
var Results = []Choice{
	{"working", "They have it and are still working on it"}, {"paid", "They paid it"}, {"denied", "They said no"}, {"missing", "They do not have it"}, {"needs", "They want something from us"}, {"other", "Something else"},
}

// Said is what an insurer told us about one claim.
type Said struct {
	AgencyID string `json:"agency_id"`
	FilingID string `json:"claim_id"`
	TripID   string `json:"trip_id"`
	Result   string `json:"result"`
	On       string `json:"on"`     // working: when they expect to answer. paid: when. denied: when
	Cents    int64  `json:"cents"`  // paid
	Check    string `json:"check"`  // paid: the check or transfer number
	Number   string `json:"number"` // the insurer's own claim number
	Text     string `json:"text"`   // the reason, or what they want
}

// Tidy checks an answer. One without its proof is worth nothing later.
func (s *Said) Tidy(today string) error {
	s.Check, s.Number, s.Text = short(s.Check), short(s.Number), strings.TrimSpace(s.Text)
	if !has(Results, s.Result) {
		return no("result", "Choose what they said.")
	}
	var on time.Time
	if s.On != "" {
		var err error
		if on, err = time.Parse(time.DateOnly, s.On); err != nil {
			return no("on", "Write the day like 2026-12-30.")
		}
	}
	now, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return err
	}
	past := s.On != "" && !on.After(now)
	switch s.Result {
	case "working":
		if s.On != "" && (on.Before(now) || on.After(now.AddDate(0, 6, 0))) {
			return no("on", "Ask by when they expect to finish. That day lies ahead, within six months.")
		}
	case "paid":
		switch {
		case !past:
			return no("on", "Ask on which day they paid.")
		case s.Check == "":
			return no("check", "Ask for the number of the check or the transfer. Without it nobody can find the money.")
		case s.Cents < 0 || s.Cents > 100_000_00:
			return no("cents", "That amount cannot be right.")
		}
	case "denied":
		switch {
		case !past:
			return no("on", "Ask on which day they said no. The time to appeal runs from it.")
		case s.Text == "":
			return no("text", "Ask why, and write down their words.")
		}
	case "needs", "other":
		if s.Text == "" {
			return no("text", "Write down what they said.")
		}
	}
	if s.Result != "paid" {
		s.Cents, s.Check = 0, ""
	}
	if len([]rune(s.Text)) > 1000 {
		return no("text", "This is too long. Write their words in short.")
	}
	return nil
}

// Again is the day to look at the claim again when nothing has come in.
func (s *Said) Again(today string) string {
	now, _ := time.Parse(time.DateOnly, today)
	switch s.Result {
	case "working":
		if on, err := time.Parse(time.DateOnly, s.On); err == nil {
			return on.AddDate(0, 0, 3).Format(time.DateOnly)
		}
		return now.AddDate(0, 0, 14).Format(time.DateOnly)
	case "paid": // the payment file should be here by then
		return now.AddDate(0, 0, 7).Format(time.DateOnly)
	}
	return now.AddDate(0, 0, 30).Format(time.DateOnly)
}

// Work says whether the answer gives somebody here something to do now, and what.
func (s *Said) Work() string {
	switch s.Result {
	case "paid":
		return "Find this payment. It is not in the books yet."
	case "denied":
		return "Read the refusal, and appeal it or accept it."
	case "missing":
		return "Send the claim again, with the proof that it was accepted before."
	case "needs":
		return "Send what they want."
	}
	return ""
}

// Talk is a call to an insurer.
type Talk struct {
	Rep  string `json:"rep"`       // who spoke
	Ref  string `json:"reference"` // the number of the call
	None bool   `json:"no_reference"`
	Hold int    `json:"hold_minutes"`
}

// Tidy checks who said it. A payer asks for exactly this when we refer to a call.
func (t *Talk) Tidy() error {
	t.Rep, t.Ref = short(t.Rep), short(t.Ref)
	switch {
	case t.Rep == "":
		return no("rep", "Write who you spoke with. Ask them to spell it.")
	case t.Ref == "" && !t.None:
		return no("reference", "Ask for the reference number of this call, or tick that they gave none.")
	case t.Hold < 0 || t.Hold > 600:
		return no("hold", "The minutes on hold cannot be right.")
	}
	return nil
}

// Sentence is the proof in one line, ready for a letter or a note on the trip.
func Sentence(at time.Time, by, payer, phone string, t Talk, s Said) string {
	var b strings.Builder
	fmt.Fprintf(&b, "On %s, %s of %s", at.Format("January 2, 2006 at 3:04 PM"), t.Rep, payer)
	if len(phone) == 10 {
		fmt.Fprintf(&b, " (%s-%s-%s)", phone[:3], phone[3:6], phone[6:])
	}
	day := func(s string) string {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			return s
		}
		return d.Format("January 2, 2006")
	}
	b.WriteString(" told " + by + " by phone that claim " + s.FilingID + " ")
	switch s.Result {
	case "working":
		b.WriteString("is still being worked on")
		if s.On != "" {
			b.WriteString(", with an answer expected by " + day(s.On))
		}
	case "paid":
		b.WriteString("was paid on " + day(s.On))
		if s.Cents > 0 {
			b.WriteString(" with " + Dollars(s.Cents))
		}
		b.WriteString(", check or transfer " + s.Check)
	case "denied":
		b.WriteString("was denied on " + day(s.On) + ": " + strings.TrimRight(s.Text, "."))
	case "missing":
		b.WriteString("is not on file")
	default:
		b.WriteString("needs this: " + strings.TrimRight(s.Text, "."))
		if s.Result == "other" {
			return strings.Replace(b.String(), "needs this:", "stands like this:", 1) + "." + tail(t, s)
		}
	}
	return b.String() + "." + tail(t, s)
}

func tail(t Talk, s Said) string {
	out := ""
	if s.Number != "" {
		out += " Their claim number is " + s.Number + "."
	}
	if t.Ref != "" {
		return out + " Reference number of the call: " + t.Ref + "."
	}
	return out + " They gave no reference number."
}

// Denial is the answer in the words of the claims part, which can bill Texas Medicaid after a no by phone.
type Denial struct {
	On     string `json:"on"`
	Spoke  string `json:"spoke_with"`
	Reason string `json:"reason"`
}

// ByPhone gives the no for claims. Only 25 and 30 letters go on the claim.
func ByPhone(on string, t Talk, s Said) *Denial {
	if s.Result != "denied" {
		return nil
	}
	cut := func(x string, n int) string {
		r := []rune(strings.Join(strings.Fields(x), " "))
		return strings.TrimSpace(string(r[:min(n, len(r))]))
	}
	return &Denial{on, cut(t.Rep, 25), cut(s.Text, 30)}
}

// Order puts first what cannot wait: a last day to file that is near, then the most money, then the oldest.
func Order(list []books.Quiet, today string) {
	soon := today
	if t, err := time.Parse(time.DateOnly, today); err == nil {
		soon = t.AddDate(0, 0, 45).Format(time.DateOnly)
	}
	near := func(q books.Quiet) int {
		if q.FileBy != "" && q.FileBy <= soon {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(list, func(a, b books.Quiet) int {
		return cmp.Or(cmp.Compare(near(a), near(b)), cmp.Compare(b.Cents, a.Cents), cmp.Compare(a.SentOn, b.SentOn), cmp.Compare(a.FilingID, b.FilingID))
	})
}
