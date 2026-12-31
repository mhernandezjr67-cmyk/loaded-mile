package look

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"loadedmile/checkup/edi"
	"loadedmile/checkup/price"
)

// Sum counts rides and the money that could be valued.
type Sum struct {
	Rides    int   `json:"rides"`
	Cents    int64 `json:"cents"`
	Unvalued int   `json:"unvalued"` // rides without anything to go by, so their money is not in cents
}

func (s *Sum) add(f *Found) {
	s.Rides++
	s.Cents += f.Cents
	if !f.Valued {
		s.Unvalued++
	}
}

// KindRow is one kind of finding.
type KindRow struct {
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	All    Sum    `json:"all"`
	Can    Sum    `json:"can"`  // the last day has not passed
	Ask    Sum    `json:"ask"`  // the last day stands in a contract
	Late   Sum    `json:"late"` // nothing can be done
	NextOn string `json:"next_on,omitempty"`
}

// ReasonRow is one reason why payers refused.
type ReasonRow struct {
	Code string `json:"code"`
	Why  string `json:"why"`
	Do   string `json:"do"`
	Sum
}

// PayerRow is how one payer behaves.
type PayerRow struct {
	Payer      string `json:"payer"`
	Kind       string `json:"kind"`
	Rides      int    `json:"rides"`       // rides it answered first
	Refused    int    `json:"refused"`     // of these, refused at first
	Days       int    `json:"days"`        // from sending to its answer, for half of them; 0 when the claims are not there
	PaidCents  int64  `json:"paid_cents"`  // all it paid
	UsualCents int64  `json:"usual_cents"` // for an emergency with basic care, with the patient's share; 0 when there are too few
}

// Speed is how long rides waited before they were billed.
type Speed struct {
	Rides  int `json:"rides"`
	Median int `json:"median_days"`
	Slow   int `json:"slow_days"` // nine of ten went out within this
	Over30 int `json:"over_30_days"`
}

// Retry is what came of refused claims when somebody tried again.
type Retry struct {
	Refused int `json:"refused"` // old enough to judge
	Tried   int `json:"tried"`
	Won     int `json:"won"`
}

// Report is the result without any patient, claim or ride in it.
type Report struct {
	Agency    string         `json:"agency"`
	Today     string         `json:"today"`
	From      string         `json:"from"` // first and last ride
	To        string         `json:"to"`
	AnswersTo string         `json:"answers_to"` // the newest payment file
	Rides     int            `json:"rides"`
	States    map[string]int `json:"states"`
	PaidCents int64          `json:"paid_cents"` // from insurers
	Missed    Sum            `json:"missed"`     // was due and did not come
	Can       Sum            `json:"can"`
	Ask       Sum            `json:"ask"`
	Late      Sum            `json:"late"`
	Back      Sum            `json:"back"` // came twice
	LowPrice  Sum            `json:"low_price"`
	Shares    Sum            `json:"shares"` // what Medicare left, with no second insurer on the claim
	Kinds     []KindRow      `json:"kinds"`
	Reasons   []ReasonRow    `json:"reasons"`
	Payers    []PayerRow     `json:"payers"`
	Speed     *Speed         `json:"speed"`
	Retry     Retry          `json:"retry"`
	Notes     []string       `json:"notes"` // habits worth a talk
	Limits    []string       `json:"limits"`
	Files     int            `json:"files"`
	NotUsed   []NotUsed      `json:"files_not_used"`
	Repeated  int            `json:"repeated"`
	Warnings  []string       `json:"warnings"`
	ExtraRows []ExtraRow     `json:"kept_back"` // money kept back or added outside any claim
}

// NotUsed is a reason why files were left out.
type NotUsed struct {
	Why   string   `json:"why"`
	Count int      `json:"count"`
	Files []string `json:"files"` // the first five
}

func notUsed(l []edi.Refused) []NotUsed {
	out := []NotUsed{}
	at := map[string]int{}
	for _, x := range l {
		i, ok := at[x.Why]
		if !ok {
			i = len(out)
			at[x.Why] = i
			out = append(out, NotUsed{Why: x.Why})
		}
		out[i].Count++
		if len(out[i].Files) < 5 {
			out[i].Files = append(out[i].Files, x.File)
		}
	}
	return out
}

// ExtraRow is money outside claims, by payer.
type ExtraRow struct {
	Payer string `json:"payer"`
	Count int    `json:"count"`
	Cents int64  `json:"cents"`
}

// missed are the kinds that were due to the agency.
var missed = []string{"denied", "silent", "second", "partly", "underpaid", "kept_back", "no_miles"}

func pick(v []int, of100 int) int {
	slices.Sort(v)
	return v[min(len(v)-1, len(v)*of100/100)]
}

// Tell sums the rides up.
func Tell(f *edi.Files, rides []*Ride, agency, today string) *Report {
	r := &Report{Agency: agency, Today: today, Rides: len(rides), States: map[string]int{}, Files: f.Read, NotUsed: notUsed(f.Refused), Repeated: f.Repeated, Warnings: append([]string{}, f.Warnings...), Notes: []string{}, Limits: []string{}, Kinds: []KindRow{}, Reasons: []ReasonRow{}, Payers: []PayerRow{}, ExtraRows: []ExtraRow{}}
	kinds := map[string]*KindRow{}
	reasons := map[string]*ReasonRow{}
	payers := map[string]*PayerRow{}
	days := map[string][]int{}
	usual := map[string][]int64{}
	whole, tenths := 0, 0
	full, partial := map[string]int{}, map[string]int{}
	var speed []int
	payer := func(a *edi.Answer) *PayerRow {
		p := payers[a.Payer]
		if p == nil {
			p = &PayerRow{Payer: a.Payer}
			payers[a.Payer] = p
		}
		p.Kind = cmp.Or(p.Kind, a.Kind)
		return p
	}
	for _, a := range f.Answers {
		r.AnswersTo = max(r.AnswersTo, a.On)
	}
	for _, x := range rides {
		if x.Day != "" {
			r.To = max(r.To, x.Day)
			if r.From == "" || x.Day < r.From {
				r.From = x.Day
			}
		}
		r.States[x.State]++
		if x.share > 0 {
			r.Shares.Rides++
			r.Shares.Cents += x.share
		}
		for i := range x.Found {
			t := &x.Found[i]
			k := kinds[t.Kind]
			if k == nil {
				k = &KindRow{Kind: t.Kind, Title: Kinds[t.Kind]}
				kinds[t.Kind] = k
			}
			k.All.add(t)
			at, all := &k.Late, &r.Late
			switch t.Time {
			case "yes":
				at, all = &k.Can, &r.Can
				if t.Until != "" && (k.NextOn == "" || t.Until < k.NextOn) {
					k.NextOn = t.Until
				}
			case "ask":
				at, all = &k.Ask, &r.Ask
			}
			at.add(t)
			switch {
			case slices.Contains(missed, t.Kind):
				r.Missed.add(t)
				all.add(t)
			case t.Kind == "twice":
				r.Back.add(t)
			case t.Kind == "low_price":
				r.LowPrice.add(t)
			}
			if t.Kind == "denied" || t.Kind == "partly" {
				q := reasons[t.Code]
				if q == nil {
					n := reason(t.Code)
					q = &ReasonRow{Code: t.Code, Why: n.Why, Do: n.Do}
					reasons[t.Code] = q
				}
				q.add(t)
			}
		}
		for _, a := range x.Answers {
			r.PaidCents += a.Paid
			payer(a).PaidCents += a.Paid
		}
		if len(x.Answers) > 0 {
			a := x.Answers[0]
			p := payer(a)
			p.Rides++
			if !yes(a) {
				p.Refused++
				if plus(a.On, 0, 90) <= r.AnswersTo {
					r.Retry.Refused++
					again := len(x.Answers) > 1
					for _, c := range x.Claims {
						again = again || c.Sent > a.On
					}
					if again {
						r.Retry.Tried++
						if slices.ContainsFunc(x.Answers, yes) {
							r.Retry.Won++
						}
					}
				}
			} else if b, ok := base(paidLines(a)); ok {
				n, _ := left(a)
				if b.Code == "A0429" {
					usual[a.Payer] = append(usual[a.Payer], a.Paid+n)
				}
				if a.Kind != "medicare" && a.Kind != "medicaid" {
					for i := range a.Lines {
						if l := &a.Lines[i]; price.Ground(l.Code) && l.Charge > 0 {
							if allowed(l) >= l.Charge {
								full[a.Payer]++
							} else {
								partial[a.Payer]++
							}
						}
					}
				}
			}
			if len(x.Claims) > 0 {
				if d := between(x.Claims[0].Sent, a.On); d >= 0 && a.On != "" && x.Claims[0].Sent != "" {
					days[a.Payer] = append(days[a.Payer], d)
				}
			}
		}
		if len(x.Claims) > 0 {
			c := x.Claims[0]
			if d := between(c.Day, c.Sent); d >= 0 && c.Day != "" && c.Sent != "" && c.Freq != "7" && c.Freq != "8" {
				speed = append(speed, d)
			}
			if c.Kind == "medicare" {
				for _, l := range c.Lines {
					if l.Code == "A0425" && l.Units < 100_000 {
						if l.Units%1000 == 0 {
							whole++
						} else {
							tenths++
						}
					}
				}
			}
		}
	}
	for _, k := range Order {
		if x := kinds[k]; x != nil {
			r.Kinds = append(r.Kinds, *x)
		}
	}
	for _, c := range slices.Sorted(maps.Keys(reasons)) {
		r.Reasons = append(r.Reasons, *reasons[c])
	}
	slices.SortStableFunc(r.Reasons, func(a, b ReasonRow) int { return cmp.Or(cmp.Compare(b.Cents, a.Cents), cmp.Compare(b.Rides, a.Rides)) })
	for _, n := range slices.Sorted(maps.Keys(payers)) {
		p := payers[n]
		if v := days[n]; len(v) >= enough {
			p.Days = pick(v, 50)
		}
		if v := usual[n]; len(v) >= enough {
			p.UsualCents = median(v)
		}
		r.Payers = append(r.Payers, *p)
		if a, b := full[n], partial[n]; a >= enough && a*5 >= (a+b)*4 {
			r.Notes = append(r.Notes, fmt.Sprintf("%s accepted the whole price for %d of %d rides. A payer that never cuts a price may be ready to pay more. Look at the price list and the contract.", n, a, a+b))
		}
	}
	slices.SortStableFunc(r.Payers, func(a, b PayerRow) int { return cmp.Compare(b.PaidCents, a.PaidCents) })
	if len(speed) >= enough {
		s := &Speed{Rides: len(speed), Median: pick(speed, 50), Slow: pick(speed, 90)}
		for _, d := range speed {
			if d > 30 {
				s.Over30++
			}
		}
		r.Speed = s
	}
	if whole >= 30 && tenths*20 < whole {
		r.Notes = append(r.Notes, fmt.Sprintf("Miles are billed to Medicare as whole numbers on %d of %d claims. Under 100 miles it wants them to the next tenth (Medicare Claims Processing Manual, chapter 15, 30.1.2). Whole numbers can be too few miles, or too many.", whole, whole+tenths))
	}
	extra := map[string]*ExtraRow{}
	for _, e := range f.Extras {
		if e.Reason == "L6" { // interest
			continue
		}
		x := extra[e.Payer]
		if x == nil {
			x = &ExtraRow{Payer: e.Payer}
			extra[e.Payer] = x
		}
		x.Count++
		x.Cents += e.Cents
	}
	for _, n := range slices.Sorted(maps.Keys(extra)) {
		r.ExtraRows = append(r.ExtraRows, *extra[n])
	}
	r.limits(f)
	return r
}

// limits says what these files can not show.
func (r *Report) limits(f *edi.Files) {
	say := func(s string, a ...any) { r.Limits = append(r.Limits, fmt.Sprintf(s, a...)) }
	if len(f.Claims) == 0 {
		say("There are no claim files (837), only payment files (835). Claims that were never answered, rides that were billed late, second insurers and Medicare's own price can not be judged.")
	}
	if len(f.Answers) == 0 {
		say("There are no payment files (835), so nothing can be said about money.")
		return
	}
	// A month in which a payer that answers all the time said nothing: a file may be missing.
	seen := map[string]map[string]bool{}
	for _, a := range f.Answers {
		if len(a.On) == 10 {
			if seen[a.Payer] == nil {
				seen[a.Payer] = map[string]bool{}
			}
			seen[a.Payer][a.On[:7]] = true
		}
	}
	for _, p := range slices.Sorted(maps.Keys(seen)) {
		m := slices.Sorted(maps.Keys(seen[p]))
		first, _ := time.Parse("2006-01", m[0])
		last, _ := time.Parse("2006-01", m[len(m)-1])
		var gone []string
		all := 0
		for t := first; !t.After(last); t = t.AddDate(0, 1, 0) {
			all++
			if x := t.Format("2006-01"); !seen[p][x] {
				gone = append(gone, t.Format("January 2006"))
			}
		}
		if len(gone) > 0 && len(m) >= 4 && len(gone)*3 <= all {
			say("%s has no payment file for %s. If one is missing, some of what is listed as unanswered or refused may have been paid.", p, strings.Join(gone, ", "))
		}
	}
	say("What patients paid is not in these files.")
	say("Payments on paper are not in these files.")
	if r.Missed.Unvalued > 0 {
		say("%d rides could not be valued, because the files hold fewer than %d paid rides of the same kind. They are counted, and their money is not in the sums.", r.Missed.Unvalued, enough)
	}
}

// WriteList writes the list the agency itself can work from: claim numbers and days, no names.
func WriteList(w io.Writer, rides []*Ride) error {
	c := csv.NewWriter(w)
	c.UseCRLF = true
	rows := [][]string{{"what", "claim_number", "ride_on", "payer", "payer_reason", "worth", "last_day", "still_possible", "do"}}
	type row struct {
		f   Found
		day string
	}
	var l []row
	for _, r := range rides {
		for _, f := range r.Found {
			if f.Repair && f.Time != "no" {
				l = append(l, row{f, r.Day})
			}
		}
	}
	slices.SortStableFunc(l, func(a, b row) int {
		return cmp.Or(cmp.Compare(cmp.Or(a.f.Until, "9"), cmp.Or(b.f.Until, "9")), cmp.Compare(b.f.Cents, a.f.Cents), cmp.Compare(a.f.No, b.f.No))
	})
	for _, x := range l {
		why := ""
		if x.f.Code != "" {
			why = x.f.Code + ": " + reason(x.f.Code).Why
		}
		worth := ""
		if x.f.Valued {
			worth = fmt.Sprintf("%d.%02d", x.f.Cents/100, x.f.Cents%100)
		}
		rows = append(rows, []string{Kinds[x.f.Kind], x.f.No, x.day, x.f.Payer, why, worth, x.f.Until, map[string]string{"yes": "yes", "ask": "look in the contract"}[x.f.Time], x.f.Do})
	}
	for _, r := range rows {
		for i, s := range r {
			if s != "" && strings.ContainsAny(s[:1], "=+-@\t\r") { // a spreadsheet would run it
				r[i] = "'" + s
			}
		}
		if err := c.Write(r); err != nil {
			return err
		}
	}
	c.Flush()
	return c.Error()
}
