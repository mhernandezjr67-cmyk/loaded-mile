package columns

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"loadedmile/migrate/internal/table"
	"loadedmile/migrate/internal/value"
)

// What is known about one column.
const (
	Sure    = "sure"    // the heading and the values both fit one field
	Check   = "check"   // a guess a person has to confirm one by one
	Unused  = "unused"  // no field for it; the values are kept beside each record
	Private = "private" // Social Security, card or bank numbers: used for matching at most, never stored
	Blank   = "blank"   // the column is empty
)

// Column is one column and what we take it for.
type Column struct {
	Name  string      `json:"column"`
	Field string      `json:"field"` // "" when unused
	State string      `json:"state"`
	Sure  float64     `json:"sureness"`
	Why   string      `json:"why"`
	Order value.Order `json:"date_order,omitempty"`
	// Open says that date_order is only a guess: the dates can be read both ways, and
	// nobody has said which way is right.
	Open    bool     `json:"date_order_open,omitempty"`
	Samples []string `json:"samples"`
}

// Mapping is the whole answer for one layout. Files with the same headings share it.
type Mapping struct {
	Layout  string   `json:"layout_id"`
	Source  string   `json:"source"`
	Tables  []string `json:"tables"`
	Holds   string   `json:"holds"`
	Holding float64  `json:"holds_sureness"`
	Columns []Column `json:"columns"`
	// Words explains the values of columns that hold a word from a list.
	Words map[string]map[string]string `json:"words"`
	// CreditsNegative: this ledger writes payments and adjustments below zero.
	CreditsNegative bool     `json:"credits_negative"`
	CreditsWhy      string   `json:"credits_why,omitempty"`
	Status          string   `json:"status"` // waiting, approved, standard
	ApprovedBy      string   `json:"approved_by,omitempty"`
	ApprovedOn      string   `json:"approved_on,omitempty"`
	Ask             []string `json:"ask"` // what a person must settle before approving
	// NotKnown are the columns nobody has given a meaning, to look through when a fact is missing.
	NotKnown []string `json:"not_recognized,omitempty"`
	// Without are the facts a person said this file does not hold.
	Without []string `json:"without,omitempty"`

	agencies []Agency
}

// Agency is one ambulance service of the billing company.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
}

// Statuses of a mapping.
const (
	Waiting  = "waiting"
	Approved = "approved"
	Standard = "standard" // the file format itself defines the columns
)

// LayoutOf names a layout by its headings, so next month's file is recognized.
func LayoutOf(t *table.Table) string {
	h := sha256.New()
	fmt.Fprintln(h, t.Holds)
	for _, c := range t.Columns {
		fmt.Fprintln(h, strings.ToLower(strings.Join(strings.Fields(c), " ")))
	}
	return "L-" + hex.EncodeToString(h.Sum(nil))[:10]
}

type sample struct {
	vals  []string // filled values, spread over the rows
	rows  int
	full  int
	uniq  int
	ssn   float64
	card  float64
	words int
	money bool // looks like amounts
}

const looked = 1500

func look(ts []*table.Table, col int) sample {
	var s sample
	set, words := map[string]bool{}, map[string]bool{}
	ssn, card := 0, 0
	for _, t := range ts {
		s.rows += len(t.Rows)
	}
	step := max(1, s.rows/looked)
	n := 0
	for _, t := range ts {
		for _, r := range t.Rows {
			n++
			if r.Bad != "" || col >= len(r.Cells) {
				continue
			}
			v := strings.TrimSpace(r.Cells[col])
			if v == "" {
				continue
			}
			s.full++
			set[v] = true
			if len(words) <= maxWords {
				words[v] = true
			}
			if n%step == 0 {
				s.vals = append(s.vals, v)
				if ssnLike.MatchString(v) {
					ssn++
				}
				if d := value.Digits(v); len(d) >= 13 && len(d) <= 19 && len(d) >= len(v)-4 && luhn(d) {
					card++
				}
			}
		}
	}
	s.uniq, s.words = len(set), len(words)
	if len(s.vals) > 0 {
		s.money = moneyLike(s)
		s.ssn, s.card = float64(ssn)/float64(len(s.vals)), float64(card)/float64(len(s.vals))
	}
	return s
}

var ssnLike = regexp.MustCompile(`^\d{3}-\d{2}-\d{4}$`)

func luhn(d string) bool {
	sum := 0
	for i := 0; i < len(d); i++ {
		n := int(d[len(d)-1-i] - '0')
		if i%2 == 1 {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
	}
	return sum%10 == 0
}

var (
	codeLike   = regexp.MustCompile(`^([A-Z]\d{4}|\d{5}|[A-Z]\d{4}[ :-].*)$`)
	emailLike  = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	idLike     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._/#:-]*$`)
	memberLike = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 -]{3,24}$`)
)

// fit is the share of values that have the right shape for a type.
func fit(typ, field string, s sample) float64 {
	if len(s.vals) == 0 {
		return 1
	}
	order, _, _ := value.Order2(s.vals)
	ok := 0
	for _, v := range s.vals {
		good := false
		switch typ {
		case "date":
			_, _, err := value.Date(v, order, "2099-12-30")
			good = err == nil && (!value.IsDigits(v) || len(v) == 8)
		case "clock":
			_, err := value.Clock(v)
			if err != nil {
				_, c, e2 := value.Date(v, order, "2099-12-30")
				good = e2 == nil && c != ""
			} else {
				good = true
			}
		case "money":
			_, err := value.Cents(v)
			good = err == nil
		case "miles":
			_, err := value.Tenths(v)
			good = err == nil
		case "state":
			_, err := value.State(v)
			good = err == nil
		case "zip":
			_, err := value.Zip(v)
			good = err == nil
		case "sex":
			_, err := value.Sex(v)
			good = err == nil
		case "phone":
			n := len(value.Digits(v))
			good = n >= 7 && n <= 15 && !strings.ContainsAny(v, "/")
		case "email":
			good = emailLike.MatchString(v)
		case "code":
			good = codeLike.MatchString(strings.ToUpper(v))
		case "id":
			good = len(v) <= 64 && (idLike.MatchString(v) || strings.HasPrefix(v, "="))
			if _, _, err := value.Date(v, order, "2099-12-30"); err == nil && strings.ContainsAny(v, "/") {
				good = false
			}
		case "member":
			good = memberLike.MatchString(v)
		case "name":
			good = letters(v)*10 >= len([]rune(v))*7
		case "fullname":
			good = letters(v)*10 >= len([]rune(v))*7 && len(strings.Fields(v)) > 1
		case "payer":
			good = letters(v)*2 >= len([]rune(v))
		case "order":
			_, good = Order(v)
		case "word":
			good = s.words <= maxWords && letters(v) > 0 || s.words <= 12
		default:
			good = true
		}
		if good {
			ok++
		}
	}
	return float64(ok) / float64(len(s.vals))
}

// moneyLike: amounts with cents or a dollar sign, not just numbers.
func moneyLike(s sample) bool {
	n := 0
	for _, v := range s.vals {
		if _, err := value.Cents(v); err == nil && (strings.Contains(v, "$") || len(v) > 3 && strings.IndexByte(v, '.') == len(strings.TrimRight(v, ")- "))-3) {
			n++
		}
	}
	return len(s.vals) > 0 && n*10 >= len(s.vals)*8
}

func letters(v string) int {
	n := 0
	for _, r := range v {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == ' ' || r == '\'' || r == '-' || r > 127 {
			n++
		}
	}
	return n
}

type heading struct {
	words []string
	only  string // kinds, or "" for all
	doubt bool   // may mean something else there
}

var headings = func() map[string][]heading {
	m := map[string][]heading{}
	for _, f := range Fields {
		for _, w := range f.words {
			only, doubt := "", strings.HasPrefix(w, "?")
			if doubt || strings.HasPrefix(w, "@") {
				only, w, _ = strings.Cut(w[1:], ":")
			}
			for _, h := range strings.Split(w, "|") {
				m[f.Name] = append(m[f.Name], heading{strings.Fields(h), only, doubt})
			}
		}
	}
	return m
}()

// meets says how well a heading matches a field, from 0 to 1.
func meets(h []string, field, kind string) float64 {
	best := 0.0
	for _, x := range headings[field] {
		if x.only != "" && !contains(strings.Split(x.only, ","), kind) {
			continue
		}
		common := 0
		for _, w := range x.words {
			if contains(h, w) {
				common++
			}
		}
		if common == 0 {
			continue
		}
		s := 0.0
		switch {
		case common == len(x.words) && common == len(h):
			s = 1
			if x.only != "" {
				s = 0.97
			}
			if x.doubt {
				s = 0.75
			}
		case common == len(x.words):
			s = 0.55 + 0.35*float64(common)/float64(len(h))
			for _, w := range h {
				if strong[w] && !contains(x.words, w) {
					s -= 0.45
				}
			}
			if x.only != "" {
				s -= 0.15
			}
		case common == len(h) && x.only == "":
			s = 0.5 * float64(common) / float64(len(x.words))
		}
		best = max(best, s)
	}
	return best
}

func contains(s []string, w string) bool {
	for _, x := range s {
		if x == w {
			return true
		}
	}
	return false
}

// Allowed says which fields a table of each kind can feed.
func Allowed(kind, field string) bool {
	head, _, _ := strings.Cut(field, ".")
	if field == "agency" {
		return kind != "notes" && kind != "insurance"
	}
	switch kind {
	case "patients":
		return head == "patient" || strings.HasPrefix(head, "insurance")
	case "insurance":
		return head == "insurance" || contains([]string{"patient.no", "patient.last_name", "patient.first_name", "patient.full_name", "patient.birth_date", "trip.no", "claim.no"}, field)
	case "trips":
		return head == "patient" || head == "trip" || strings.HasPrefix(head, "insurance") || head == "claim" && field != "claim.order"
	case "claims":
		return head == "patient" || head == "claim" || strings.HasPrefix(head, "insurance") || contains([]string{"trip.no", "trip.date", "trip.level", "trip.miles", "trip.incident_no"}, field)
	case "lines":
		return head == "line" || contains([]string{"claim.no", "trip.no", "patient.no", "trip.date"}, field)
	case "payments":
		return head == "payment" || contains([]string{"claim.no", "trip.no", "patient.no", "trip.date", "patient.last_name", "patient.first_name", "patient.full_name", "claim.payer_claim_no"}, field)
	case "balances":
		return head == "balance" || contains([]string{"claim.no", "trip.no", "patient.no", "patient.last_name", "patient.first_name", "patient.full_name", "patient.birth_date", "trip.date", "patient.phone"}, field)
	case "notes":
		return head == "note" || contains([]string{"claim.no", "trip.no", "patient.no"}, field)
	}
	return false
}

// needs lists what each kind can not do without. Any one group is enough, and in
// a group every item is needed; "a|b" is either.
var needs = map[string][]string{
	"patients":  {"patient.last_name|patient.full_name", "patient.birth_date|patient.no"},
	"insurance": {"patient.no|trip.no|claim.no|patient.last_name|patient.full_name", "insurance.payer_name|insurance.member_id"},
	"trips":     {"trip.no", "trip.date"},
	"claims":    {"claim.no|trip.no", "claim.charge|claim.balance"},
	"lines":     {"claim.no|trip.no", "line.code", "line.charge"},
	"payments":  {"claim.no|trip.no|payment.no|patient.no", "payment.amount"},
	"balances":  {"claim.no|trip.no|patient.no|patient.last_name|patient.full_name", "balance.total|balance.payer|balance.patient"},
	"notes":     {"note.text", "claim.no|trip.no|patient.no"},
}

// matters lists what each kind can do without, at a price a person should know: a trip
// without its ending may be a call that carried nobody, and then it would be billed.
var matters = map[string][]string{
	"patients":  {"patient.first_name|patient.full_name", "patient.birth_date"},
	"insurance": {"insurance.payer_name", "insurance.member_id"},
	"trips":     {"trip.status"},
	"payments":  {"payment.date", "payment.kind", "payment.from|payment.payer_name"},
	"notes":     {"note.date", "note.author"},
}

// Missing lists what a table of this kind still needs.
func Missing(kind string, cols []Column) []string { return lacking(needs[kind], cols) }

// Lacks lists what a table of this kind should have, and a person may say it has not.
func Lacks(kind string, cols []Column) []string { return lacking(matters[kind], cols) }

func lacking(list []string, cols []Column) []string {
	have := map[string]bool{}
	for _, c := range cols {
		have[c.Field] = true
	}
	var out []string
	for _, n := range list {
		ok := false
		var names []string
		for _, f := range strings.Split(n, "|") {
			ok = ok || have[f]
			names = append(names, byName[f].Label)
		}
		if !ok {
			out = append(out, strings.Join(names, " or "))
		}
	}
	return out
}

var hints = map[string]string{
	"patients": "patient patients demographics clients customers", "insurance": "insurance payer payers coverage coverages policies policy eligibility",
	"trips": "trip trips transports transport incidents runs run calls", "claims": "claim claims invoices invoice bills billing billed openclaims",
	"lines": "charge charges lines line items lineitems services procedures", "payments": "payment payments receipts ledger transactions transaction remits posting postings cash credits",
	"balances": "aging balance balances ar receivables receivable outstanding", "notes": "note notes comment comments memos memo log",
}

func hinted(kind string, ts []*table.Table) bool {
	for _, t := range ts {
		n := t.Sheet
		if n == "" {
			n = t.File
			if i := strings.LastIndexByte(n, '/'); i >= 0 {
				n = n[i+1:]
			}
			if i := strings.LastIndexByte(n, '.'); i > 0 {
				n = n[:i]
			}
		}
		for _, w := range Reduce(n) {
			if contains(strings.Fields(hints[kind]), w) {
				return true
			}
		}
	}
	return false
}

// Guess proposes a mapping for tables that share one layout.
func Guess(ts []*table.Table, agencies []Agency) *Mapping {
	t := ts[0]
	m := &Mapping{Layout: LayoutOf(t), Source: t.Source, Words: map[string]map[string]string{}, Status: Waiting, Ask: []string{}, agencies: agencies}
	for _, x := range ts {
		m.Tables = append(m.Tables, x.ID)
	}
	if t.Fixed {
		m.Holds, m.Holding, m.Status = t.Holds, 1, Standard
		for i, c := range t.Columns {
			f := ""
			st := Unused
			if byName[c] != nil {
				f, st = c, Sure
			}
			s := look(ts, i)
			if s.full == 0 {
				st = Blank
			}
			m.Columns = append(m.Columns, Column{Name: c, Field: f, State: st, Sure: 1, Why: "The file format defines it.", Samples: samples(s, false)})
		}
		m.settle(ts, nil)
		return m
	}
	hs, ss := study(ts)
	var best []Column
	bestKind, top, second := "", -1.0, -1.0
	for _, k := range Kinds {
		cols, score := assign(k, t.Columns, hs, ss)
		if len(Missing(k, cols)) > 0 {
			score -= 3
		}
		if hinted(k, ts) {
			score += 1.2
		}
		// One row for each trip, claim or patient shows in its number.
		for i, c := range cols {
			one := ss[i].full > 20 && ss[i].uniq*100 >= ss[i].full*97
			many := ss[i].full > 20 && ss[i].uniq*100 < ss[i].full*85
			switch {
			case k == "patients" && c.Field == "patient.no", k == "trips" && c.Field == "trip.no", k == "claims" && c.Field == "claim.no":
				if one {
					score += 0.8
				} else if many {
					score -= 1
				}
			case k == "payments" && c.Field == "payment.amount" && c.Sure > 0.9:
				score += 0.5
			}
		}
		if score > top {
			second, top, best, bestKind = top, score, cols, k
		} else if score > second {
			second = score
		}
	}
	m.Holds, m.Columns = bestKind, best
	m.Holding = min(1, max(0, 0.5+(top-second)))
	if len(Missing(bestKind, best)) > 0 {
		m.Holding = min(m.Holding, 0.3)
	}
	m.settle(ts, nil)
	return m
}

func study(ts []*table.Table) ([][]string, []sample) {
	ss := make([]sample, len(ts[0].Columns))
	hs := make([][]string, len(ts[0].Columns))
	for i, c := range ts[0].Columns {
		ss[i], hs[i] = look(ts, i), Reduce(c)
	}
	return hs, ss
}

// GuessAs works the columns out again after a person says what the table holds.
func GuessAs(ts []*table.Table, holds string, agencies []Agency) *Mapping {
	m := Guess(ts, agencies)
	hs, ss := study(ts)
	m.Holds, m.Holding, m.Words = holds, 1, map[string]map[string]string{}
	m.Columns, _ = assign(holds, ts[0].Columns, hs, ss)
	m.settle(ts, nil)
	return m
}

func samples(s sample, private bool) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range s.vals {
		if len(out) == 3 {
			break
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		if private {
			v = "hidden"
			if len(out) > 0 {
				break
			}
		}
		if r := []rune(v); len(r) > 40 {
			v = string(r[:40]) + "..."
		}
		out = append(out, v)
	}
	return out
}

var privateWords = []string{"ssn", "social", "soc", "card", "routing", "bank", "cvv", "password", "pin", "license"}

func private(h []string, s sample) string {
	for _, w := range h {
		if contains(privateWords, w) && !(w == "card" && (contains(h, "payer") || contains(h, "member"))) && !(w == "bank" && contains(h, "name")) {
			return "The heading says it holds a Social Security, card, bank or license number."
		}
	}
	if s.ssn > 0.6 {
		return "Its values look like Social Security numbers."
	}
	if s.card > 0.7 && s.full > 5 {
		return "Its values look like payment card numbers."
	}
	return ""
}

func assign(kind string, names []string, hs [][]string, ss []sample) ([]Column, float64) {
	type pair struct {
		col   int
		field string
		s     float64
		head  float64
		fit   float64
	}
	var ps []pair
	near := make([]bool, len(names))
	fits := map[string]float64{}
	cols := make([]Column, len(names))
	done := make([]bool, len(names))
	for i, n := range names {
		cols[i] = Column{Name: n, State: Unused, Why: "No place for it in our records. Its values are kept beside each record.", Samples: samples(ss[i], false)}
		if why := private(hs[i], ss[i]); why != "" {
			cols[i].State, cols[i].Why, cols[i].Samples = Private, why, samples(ss[i], true)
			done[i] = true
			continue
		}
		if ss[i].full == 0 {
			cols[i].State, cols[i].Why = Blank, "The column is empty."
		}
		for _, f := range Fields {
			if !Allowed(kind, f.Name) {
				continue
			}
			h := meets(hs[i], f.Name, kind)
			near[i] = near[i] || h >= 0.3
			if h < 0.35 {
				continue
			}
			key := fmt.Sprint(f.Type, i)
			v, ok := fits[key]
			if !ok {
				v = fit(f.Type, f.Name, ss[i])
				fits[key] = v
			}
			if v < 0.6 {
				continue
			}
			ps = append(ps, pair{i, f.Name, h * (0.4 + 0.6*v), h, v})
		}
	}
	sort.SliceStable(ps, func(a, b int) bool { return ps[a].s > ps[b].s })
	taken := map[string]float64{}
	total, filled := 0.0, 0
	for i := range names {
		if ss[i].full > 0 {
			filled++
		}
	}
	runner := map[int]float64{}
	for _, p := range ps {
		if done[p.col] {
			if cols[p.col].Field != "" && cols[p.col].Field != p.field && p.s > runner[p.col] {
				runner[p.col] = p.s
			}
			continue
		}
		if _, ok := taken[p.field]; ok {
			continue
		}
		done[p.col] = true
		taken[p.field] = p.s
		c := &cols[p.col]
		c.Field, c.Sure = p.field, float64(int(p.s*100))/100
		if ss[p.col].full > 0 {
			total += p.s
		}
		if c.State != Blank {
			c.State = Check
		}
		c.Why = fmt.Sprintf("The heading %s and %.0f%% of its values fit.", map[bool]string{true: "matches", false: "partly matches"}[p.head >= 0.9], p.fit*100)
	}
	for i := range cols {
		// Money with no place, or a heading that nearly fits something, is worth a
		// question. A person may still say to leave it out.
		if cols[i].State == Unused && ss[i].full > 0 {
			if ss[i].money {
				cols[i].State, cols[i].Why = Check, "It holds amounts, and nothing says which."
			} else if near[i] {
				cols[i].State, cols[i].Why = Check, "The heading is close to one we know. Its values would be kept beside each record."
			}
		}
		if cols[i].State == Check && cols[i].Sure >= 0.9 && runner[i] < cols[i].Sure-0.02 {
			cols[i].State = Sure
		} else if cols[i].State == Check && runner[i] >= cols[i].Sure-0.02 {
			cols[i].Why += " Another meaning fits as well."
		}
	}
	return cols, 4 * total / float64(max(filled, 1)) * (0.4 + 0.6*min(1, total/4))
}

// settle fills in what depends on the values: date order, words and signs, and
// lists what a person must answer. old carries answers given before.
func (m *Mapping) settle(ts []*table.Table, old *Mapping) {
	ask := []string{}
	if m.Status != Standard && m.Holding < 0.65 {
		ask = append(ask, fmt.Sprintf("holds: is this really a table of %s?", m.Holds))
	}
	for _, x := range Missing(m.Holds, m.Columns) {
		ask = append(ask, "missing: "+x)
	}
	m.NotKnown = nil
	for _, c := range m.Columns {
		if c.Field == "" && c.State != Private && c.State != Blank {
			m.NotKnown = append(m.NotKnown, c.Name)
		}
	}
	if m.Status != Standard {
		for _, x := range Lacks(m.Holds, m.Columns) {
			if !contains(m.Without, x) {
				ask = append(ask, "missing: "+x)
			}
		}
	}
	kind := -1
	amount := -1
	for i := range m.Columns {
		c := &m.Columns[i]
		f := byName[c.Field]
		if c.State == Check {
			ask = append(ask, "column: "+c.Name)
		}
		if f == nil || c.State == Blank {
			continue
		}
		var all []string
		if f.Type == "word" || f.Type == "date" {
			for _, t := range ts {
				for _, r := range t.Rows {
					if r.Bad == "" && i < len(r.Cells) {
						all = append(all, r.Cells[i])
					}
				}
			}
		}
		switch f.Type {
		case "date":
			if old != nil && c.Order != "" {
				if o, sure, mixed := value.Order2(all); !mixed && (!sure || o == c.Order) {
					c.Open = false // the approved answer still holds, whatever a fresh look would guess
					break
				}
			}
			o, sure, mixed := value.Order2(all)
			c.Order, c.Open = o, false
			if m.Status == Standard {
				break
			}
			c.Open = mixed || !sure
			if mixed {
				ask = append(ask, "dates: "+c.Name+" holds both month-first and day-first dates")
			} else if !sure {
				ask = append(ask, "dates: "+c.Name+" could be month-first or day-first")
			}
		case "word":
			var was map[string]string
			if old != nil {
				was = old.Words[c.Field]
			}
			w := Words(c.Field, all, was)
			if c.Field == "agency" {
				for k, v := range w {
					for _, a := range m.agencies {
						if v == "" && (plainWord(k) == plainWord(a.AgencyID) || plainWord(k) == plainWord(a.Name)) {
							w[k] = a.AgencyID
						}
					}
				}
			}
			m.Words[c.Field] = w
			for _, u := range Unknown(w) {
				ask = append(ask, fmt.Sprintf("word: %s %q", c.Field, u))
			}
		}
		if c.Field == "payment.kind" {
			kind = i
		}
		if c.Field == "payment.amount" {
			amount = i
		}
	}
	if m.Holds == "payments" && amount >= 0 && m.Status != Standard {
		neg, pos := 0, 0
		for _, t := range ts {
			for _, r := range t.Rows {
				if r.Bad != "" || amount >= len(r.Cells) {
					continue
				}
				if kind >= 0 && kind < len(r.Cells) {
					if k := m.Words["payment.kind"][strings.TrimSpace(r.Cells[kind])]; k != "payment" && k != "adjustment" && k != "write_off" {
						continue
					}
				}
				if n, err := value.Cents(r.Cells[amount]); err == nil && n < 0 {
					neg++
				} else if err == nil && n > 0 {
					pos++
				}
			}
		}
		is := neg > pos
		if old == nil {
			m.CreditsNegative = is
		}
		m.CreditsWhy = fmt.Sprintf("%d payments and adjustments are below zero and %d are above.", neg, pos)
		if small := min(neg, pos); small*5 > neg+pos || old != nil && old.CreditsNegative != is {
			ask = append(ask, "sign: does this ledger write payments below zero?")
		}
	}
	m.Ask = ask
}
