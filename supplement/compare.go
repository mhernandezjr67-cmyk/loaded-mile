package supplement

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// Settlement is what the state sends back after its review: the same lines, by key.
type Settlement struct {
	MadeUp bool             `json:"made_up_data"`
	Lines  map[string]int64 `json:"lines"` // cents, by the keys of charges, costs and results
}

// Difference is one line the state changed.
type Difference struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Ours   int64  `json:"ours_cents"`
	Theirs int64  `json:"theirs_cents"`
	Effect int64  `json:"changes_net_cost_by_cents"`
	Slip   string `json:"looks_like_a_typing_slip"`
}

// Comparison is the answer to "may we sign this?".
type Comparison struct {
	Same        bool         `json:"same"`
	Words       string       `json:"words"`
	Differences []Difference `json:"differences"`
	Arithmetic  []string     `json:"arithmetic_that_does_not_add_up"`
	NotSent     []string     `json:"lines_the_state_did_not_send"`
	NetOurs     int64        `json:"net_cost_ours_cents"`
	NetTheirs   int64        `json:"net_cost_from_their_lines_cents"`
}

// ReadSettlement reads the state's numbers.
func ReadSettlement(r io.Reader) (*Settlement, error) {
	s := &Settlement{}
	if err := json.NewDecoder(r).Decode(s); err != nil {
		return nil, fmt.Errorf("the settlement is not valid JSON: %w", err)
	}
	if !s.MadeUp {
		return nil, errors.New(`the settlement must say "made_up_data": true. This version is for made-up data only`)
	}
	if len(s.Lines) == 0 {
		return nil, errors.New("the settlement has no lines")
	}
	return s, nil
}

func (r *Report) lines() []Amount {
	return append(append(append([]Amount{}, r.Charges...), r.Costs...), r.Results...)
}

// Compare checks a settlement against our own report before anyone signs it. An audit found
// a $37 million slip that the state, its second review and the agency's signer all missed.
func Compare(b *Book, s *Settlement) (*Comparison, error) {
	r, err := Make(b)
	if err != nil {
		return nil, err
	}
	out := &Comparison{Differences: []Difference{}, Arithmetic: []string{}, NotSent: []string{}}
	ours, label := map[string]int64{}, map[string]string{}
	for _, a := range r.lines() {
		ours[a.Key], label[a.Key] = a.Cents, a.Label
	}
	for k := range s.Lines {
		if _, ok := ours[k]; !ok {
			return nil, fmt.Errorf("the settlement has a line %q that this report does not have", k)
		}
	}
	direct := new(big.Rat)
	if b.Direct != nil {
		direct = rat(b.Direct.DirectMinutes, b.Direct.TotalMinutes)
	}
	// The net cost worked out again from single lines, never from anybody's totals.
	net := func(v map[string]int64) int64 {
		x := sums{direct: direct, charity: v["uninsured_charity"], paid: v["charity_payments"], billed: v["uninsured_charity"]}
		for _, g := range groups {
			x.billed += v[g]
		}
		for _, k := range costLines {
			x.allowable += v[k]
		}
		x.allowable = max(x.allowable, 0)
		_, n := x.cost()
		return cents(n)
	}
	theirs := map[string]int64{}
	for k, v := range ours {
		theirs[k] = v
		if w, ok := s.Lines[k]; ok {
			theirs[k] = w
		} else {
			out.NotSent = append(out.NotSent, k)
		}
	}
	sort.Strings(out.NotSent)
	out.NetOurs, out.NetTheirs = net(ours), net(theirs)
	for _, a := range r.lines() {
		v, ok := s.Lines[a.Key]
		if !ok || v == a.Cents {
			continue
		}
		one := map[string]int64{}
		for k, w := range ours {
			one[k] = w
		}
		one[a.Key] = v
		out.Differences = append(out.Differences, Difference{a.Key, a.Label, a.Cents, v, net(one) - out.NetOurs, slip(a.Cents, v)})
	}
	add := func(what string, sent bool, total, sum int64) {
		if sent && total != sum {
			out.Arithmetic = append(out.Arithmetic, fmt.Sprintf("%s: the total says %s and its lines add up to %s.", what, dollars(total), dollars(sum)))
		}
	}
	sum := theirs["uninsured_charity"]
	for _, g := range groups {
		sum += theirs[g]
	}
	_, sent := s.Lines["total_billed"]
	add("Total billed", sent, theirs["total_billed"], sum)
	sum = 0
	for _, k := range costLines {
		sum += theirs[k]
	}
	_, sent = s.Lines["total_allowable"]
	add("Total allowable costs", sent, theirs["total_allowable"], max(sum, 0))
	if v, ok := s.Lines["net_cost"]; ok && abs(v-out.NetTheirs) > 100 {
		out.Arithmetic = append(out.Arithmetic, fmt.Sprintf("Unpaid cost of free care: it says %s, and its own lines give %s.", dollars(v), dollars(out.NetTheirs)))
	}
	sort.SliceStable(out.Differences, func(i, j int) bool { return abs(out.Differences[i].Effect) > abs(out.Differences[j].Effect) })
	switch {
	case len(out.Differences)+len(out.Arithmetic) == 0 && len(out.NotSent) == 0:
		out.Same, out.Words = true, "Every line is the same as ours."
	case len(out.Differences)+len(out.Arithmetic) == 0:
		out.Words = fmt.Sprintf("Every line that was sent is the same. %s could not be compared.", count(len(out.NotSent), "line"))
	default:
		out.Words = fmt.Sprintf("Do not sign yet. %s changed, and the unpaid cost goes from %s to %s. Ask the state about each one.", count(len(out.Differences), "line"), dollars(out.NetOurs), dollars(out.NetTheirs))
	}
	return out, nil
}

var costLines = append(append([]string{"staff"}, costKinds...), "depreciation", "indirect_rate", "reductions")

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// slip says when one number looks like the other with a digit lost, added, swapped or a
// decimal point moved. A small real change at the same time is allowed for, as in the audit.
func slip(a, b int64) string {
	x, y := strconv.FormatInt(abs(a)/100, 10), strconv.FormatInt(abs(b)/100, 10)
	if len(x) < 4 || len(y) < 3 || x == y {
		return ""
	}
	near := func(p, q string) bool { // the same length, and within half of one percent
		if len(p) != len(q) {
			return false
		}
		v, _ := strconv.ParseInt(p, 10, 64)
		w, _ := strconv.ParseInt(q, 10, 64)
		return abs(v-w)*200 <= w
	}
	without := func(long, short string) int {
		for i := range long {
			if s := long[:i] + long[i+1:]; near(s, short) && s[0] != '0' {
				return i
			}
		}
		return -1
	}
	switch len(x) - len(y) {
	case 1:
		if i := without(x, y); i >= 0 {
			return fmt.Sprintf("A digit seems to be missing: %s became %s.", dollars(a), dollars(b))
		}
	case -1:
		if i := without(y, x); i >= 0 {
			return fmt.Sprintf("A digit seems to be added: %s became %s.", dollars(a), dollars(b))
		}
	case 0:
		for i := 0; i+1 < len(x); i++ {
			if s := x[:i] + x[i+1:i+2] + x[i:i+1] + x[i+2:]; s == y {
				return fmt.Sprintf("Two digits seem to be swapped: %s became %s.", dollars(a), dollars(b))
			}
		}
	case 2:
		if near(x[:len(y)], y) {
			return fmt.Sprintf("The decimal point seems to have moved: %s became %s.", dollars(a), dollars(b))
		}
	case -2:
		if near(y[:len(x)], x) {
			return fmt.Sprintf("The decimal point seems to have moved: %s became %s.", dollars(a), dollars(b))
		}
	}
	return ""
}

// DetailHeader has the columns the state's instructions list for the charity care detail.
var DetailHeader = []string{"Claim type", "Patient identifier", "Run number", "Date of service", "Procedure code", "Charge description", "Primary insurance", "Secondary insurance", "Total charges", "Charity charges", "Total payments", "Write-off date"}

// WriteDetail writes one row for each charge of each charity care trip. Every column adds up to the report's line.
func WriteDetail(w io.Writer, b *Book, r *Report) error {
	out := csv.NewWriter(w)
	if err := out.Write(DetailHeader); err != nil {
		return err
	}
	trips := map[string]*Trip{}
	for i := range b.Trips {
		trips[b.Trips[i].TripID] = &b.Trips[i]
	}
	plain := func(c int64) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }
	safe := func(s string) string { // a spreadsheet must not run a cell as a formula
		if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
			return "'" + s
		}
		return s
	}
	for _, c := range r.Charity {
		t := trips[c.TripID]
		free, paid := spread(c.CharityCents, t.Lines), spread(c.PaidCents, t.Lines)
		for i, l := range t.Lines {
			row := []string{"Ambulance", t.PatientRef, t.RunNumber, t.ServiceDate, l.Code, l.Description, t.PrimaryPlan, t.SecondPlan, plain(l.ChargeCents), plain(free[i]), plain(paid[i]), t.Charity.WrittenOffOn}
			for j := range row {
				row[j] = safe(row[j])
			}
			if err := out.Write(row); err != nil {
				return err
			}
		}
	}
	out.Flush()
	return out.Error()
}

// spread divides an amount over the charges by size, to the cent.
func spread(total int64, l []Line) []int64 {
	out, all := make([]int64, len(l)), int64(0)
	for _, x := range l {
		all += x.ChargeCents
	}
	left := total
	for i, x := range l {
		if all > 0 {
			out[i] = new(big.Int).Div(new(big.Int).Mul(big.NewInt(total), big.NewInt(x.ChargeCents)), big.NewInt(all)).Int64()
		}
		left -= out[i]
	}
	for i := 0; left > 0 && len(l) > 0; i = (i + 1) % len(l) {
		out[i]++
		left--
	}
	return out
}
