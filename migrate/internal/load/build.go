package load

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/table"
	"loadedmile/migrate/internal/value"
)

// Where a row went. Every row goes to exactly one of these.
const (
	BroughtIn = "brought_in" // it made a record, or added to one
	Matched   = "matched"    // it says the same as a record that is already there
	Repeated  = "repeated"   // the same row again, such as in two exports that overlap
	SetAside  = "set_aside"  // it could not be used; a person has to know
)

// Count is where the rows of one table went.
type Count struct {
	Table     string         `json:"table_id"`
	Holds     string         `json:"holds"`
	Rows      int            `json:"rows"`
	BroughtIn int            `json:"brought_in"`
	Matched   int            `json:"matched"`
	Repeated  int            `json:"repeated"`
	SetAside  int            `json:"set_aside"`
	NotRows   map[string]int `json:"not_records"` // blank, title, heading and total lines
}

// Elsewhere is money in rows that did not make a record of their own, by column.
type Elsewhere map[string]map[string]int64 // field: fate: cents as written

// Aside is what the old system counts and we could not bring in, so its totals
// can still be compared.
type Aside struct {
	Patients, Trips, Claims, OpenClaims         int
	Charge, Paid, Adjusted, WrittenOff, Balance int64
}

// Input is what Build needs.
type Input struct {
	AgencyID string // for rows that do not say; empty when there are several
	Today    string
	Tables   []*table.Table
	Mapping  func(*table.Table) *columns.Mapping
	Known    map[string]string          // ids given out before
	Unread   map[string]string          // files that could not be read, and why
	Same     func(a, b *Patient) string // a person's answer: "same", "different" or ""
	Right    func(a, b *Patient) string // RecordID of the one a person said is written right, or ""
}

// Result is everything that came out.
type Result struct {
	Records
	IDs       map[string]string
	Problems  []Problem
	Counts    []*Count
	Elsewhere Elsewhere
	Aside     Aside
	Pairs     []Pair
	Dates     [2]string // first and last trip
}

type builder struct {
	in    Input
	today string
	res   *Result
	seen  map[string]bool // problem ids
	count map[string]*Count

	patients map[string]*Patient
	order    []*Patient
	trips    map[string][]*Trip
	claims   map[string][]*Claim
	incident map[string][]*Trip
	byTrip   map[*Trip][]*Claim
	payNos   map[string]*Payment
	rowSeen  map[string]string // the exact row, to where it first was
	ledger   bool              // the old system's own payment list is here
	hasPaid  bool              // and it holds payments
	hasCuts  bool              // and adjustments or write-offs
	right    map[string]bool   // patient records a person said are written right
	common   map[string]int    // how many patient records carry a last or first name
	paySame  map[string]*Payment
	pays     map[*Claim][]*Payment
}

// Build reads every row into records.
func Build(in Input) *Result {
	b := &builder{in: in, today: in.Today, res: &Result{Elsewhere: Elsewhere{}}, seen: map[string]bool{}, count: map[string]*Count{}, patients: map[string]*Patient{}, trips: map[string][]*Trip{},
		claims: map[string][]*Claim{}, incident: map[string][]*Trip{}, byTrip: map[*Trip][]*Claim{}, payNos: map[string]*Payment{}, rowSeen: map[string]string{}, paySame: map[string]*Payment{}, pays: map[*Claim][]*Payment{}}
	var files []string
	for f := range in.Unread {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		b.add(Problem{Kind: "file_unreadable", Table: f, Text: in.Unread[f]}, f)
	}
	// The old system's own lists come first, standard files after them, so an 837
	// or a chart fills gaps and never overrules the office's own records.
	step := func(kind string, standard bool, do func(*reader)) {
		for _, t := range in.Tables {
			m := in.Mapping(t)
			if m == nil || m.Holds != kind || t.Fixed != standard || len(t.Columns) == 0 {
				continue
			}
			r := newReader(b, t, m)
			if kind == "payments" && !standard {
				b.ledger = true
			}
			for i := range t.Rows {
				b.oneRow(r, &t.Rows[i], do)
			}
		}
	}
	for _, t := range in.Tables {
		b.start(t)
	}
	step("patients", false, b.patient)
	step("trips", false, b.tripRow)
	step("trips", true, b.tripRow)
	step("claims", false, b.claimRow)
	step("claims", true, b.claimRow)
	step("insurance", false, b.insuranceRow)
	step("lines", false, b.lineRow)
	step("lines", true, b.lineRow)
	step("payments", false, b.paymentRow)
	step("payments", true, b.replyRow)
	step("balances", false, b.balanceRow)
	step("notes", false, b.noteRow)
	step("notes", true, b.noteRow)
	b.money()
	b.people()
	b.finish()
	return b.res
}

func (b *builder) start(t *table.Table) {
	m := b.in.Mapping(t)
	c := &Count{Table: t.ID, Rows: len(t.Rows), NotRows: map[string]int{}}
	if m != nil {
		c.Holds = m.Holds
	}
	for _, l := range t.Left {
		c.NotRows[l.Why]++
	}
	b.count[t.ID] = c
	b.res.Counts = append(b.res.Counts, c)
	for _, w := range t.Warnings {
		if strings.HasPrefix(w, "Cut off") || strings.HasPrefix(w, "Damaged") || strings.HasPrefix(w, "Payment ") {
			b.add(Problem{Kind: "file_damaged", Table: t.ID, Text: w}, t.ID+w)
		}
	}
	if len(t.Columns) == 0 {
		// A sheet with no headings: all its rows are set aside.
		c.SetAside = len(t.Rows)
		b.add(Problem{Kind: "no_headings", Table: t.ID, Text: fmt.Sprintf("This sheet has no row of headings, so its %d rows can not be used.", len(t.Rows)), Cells: firstCells(t)}, t.ID)
		return
	}
	if m != nil && m.Holds == columns.Nothing {
		c.NotRows["no_records_here"], c.Rows = len(t.Rows), 0
		return
	}
	if m != nil {
		b.printed(t, m)
		b.gaps(t, m)
	}
}

// gaps lists columns that are nearly always filled and are empty in a few rows.
func (b *builder) gaps(t *table.Table, m *columns.Mapping) {
	if t.Fixed {
		return
	}
	for i, c := range m.Columns {
		if c.Field == "" {
			continue
		}
		n, empty := 0, 0
		var at []string
		for _, r := range t.Rows {
			if r.Bad != "" {
				continue
			}
			n++
			if strings.TrimSpace(r.Cells[i]) == "" {
				if empty++; empty <= 10 {
					at = append(at, strconv.Itoa(r.At))
				}
			}
		}
		if n >= 50 && empty > 0 && (empty == 1 || empty*200 <= n) {
			more := ""
			if empty > len(at) {
				more = " and more"
			}
			b.add(Problem{Kind: "empty_here", Table: t.ID, Text: fmt.Sprintf("%s is empty in %d of %d rows: %s%s", c.Name, empty, n, strings.Join(at, ", "), more)}, t.ID+c.Name)
		}
	}
}

func firstCells(t *table.Table) string {
	if len(t.Rows) == 0 {
		return ""
	}
	return strings.Join(t.Rows[0].Cells, " | ")
}

var countLine = regexp.MustCompile(`(?i)(?:record count|records|row count|count)\D{0,12}(\d[\d,]*)`)

// printed checks the totals a report prints about itself.
func (b *builder) printed(t *table.Table, m *columns.Mapping) {
	for _, l := range t.Left {
		if l.Why != "total" {
			continue
		}
		if g := countLine.FindStringSubmatch(l.Text); g != nil {
			if n, err := strconv.Atoi(strings.ReplaceAll(g[1], ",", "")); err == nil && n != len(t.Rows) {
				b.add(Problem{Kind: "total_wrong", Table: t.ID, Row: l.At, Text: fmt.Sprintf("The file says it has %d records. It has %d.", n, len(t.Rows))}, fmt.Sprint(t.ID, l.At, "n"))
			}
			continue
		}
		for i, c := range m.Columns {
			f := columns.ByName(c.Field)
			if f == nil || f.Type != "money" || i >= len(l.Cells) || strings.TrimSpace(l.Cells[i]) == "" {
				continue
			}
			says, err := value.Cents(l.Cells[i])
			if err != nil {
				continue
			}
			var all, since int64
			last := 0
			for _, o := range t.Left {
				if o.Why == "total" && o.At < l.At {
					last = o.At
				}
			}
			for _, r := range t.Rows {
				if r.At > l.At || i >= len(r.Cells) {
					continue
				}
				n, _ := value.Cents(r.Cells[i])
				all += n
				if r.At > last {
					since += n
				}
			}
			if says != all && says != since {
				b.add(Problem{Kind: "total_wrong", Table: t.ID, Row: l.At, Amount: says - all, Text: fmt.Sprintf("%s: the file says %s and its rows add up to %s.", c.Name, value.Money(says), value.Money(all))}, fmt.Sprint(t.ID, l.At, i))
			}
		}
	}
}

func (b *builder) add(p Problem, key string) {
	p.ID = p.Kind + "-" + Hash(p.Kind+"|"+key)
	if b.seen[p.ID] {
		return
	}
	b.seen[p.ID] = true
	b.res.Problems = append(b.res.Problems, p)
}

func (b *builder) problem(kind, key string, r *reader, record, text string, cents int64) {
	p := Problem{Kind: kind, Record: record, Text: text, Amount: cents}
	if r != nil {
		p.Table, p.Row = r.t.ID, r.row.At
	}
	b.add(p, key)
}

func (b *builder) oneRow(r *reader, row *table.Row, do func(*reader)) {
	if why, note := r.set(row); why != "" {
		b.aside(r, why, note)
		return
	}
	do(r)
	if row.Odd != "" {
		b.problem("row_odd", r.from(), r, r.label(), row.Odd, 0)
	}
	for i, c := range r.m.Columns {
		if c.Field == "" && i < len(row.Cells) && excelError(row.Cells[i]) {
			b.problem("value_unreadable", r.from()+c.Name, r, r.label(), fmt.Sprintf("%s is %q", c.Name, row.Cells[i]), 0)
		}
	}
	for _, f := range r.bad {
		c := r.t.Columns[r.at[f]]
		b.problem("value_unreadable", r.from()+f, r, r.label(), fmt.Sprintf("%s is %q", c, r.row.Cells[r.at[f]]), 0)
	}
}

// label is the number a person would look this row up by.
func (r *reader) label() string {
	for _, f := range []string{"claim.no", "trip.no", "patient.no", "payment.no"} {
		if s := r.id(f); s != "" {
			return s
		}
	}
	return ""
}

func (b *builder) in1(r *reader) { b.count[r.t.ID].BroughtIn++ }

// elsewhere counts a row that made no record of its own, with its money.
func (b *builder) elsewhere(r *reader, fate string) int64 {
	c := b.count[r.t.ID]
	switch fate {
	case Matched:
		c.Matched++
	case Repeated:
		c.Repeated++
	default:
		c.SetAside++
	}
	return b.moneyElsewhere(r, fate)
}

func (b *builder) moneyElsewhere(r *reader, fate string) int64 {
	var top int64
	for f, i := range r.at {
		if columns.ByName(f).Type != "money" || i >= len(r.row.Cells) {
			continue
		}
		n, err := value.Cents(r.row.Cells[i])
		if err != nil || n == 0 {
			continue
		}
		if b.res.Elsewhere[f] == nil {
			b.res.Elsewhere[f] = map[string]int64{}
		}
		b.res.Elsewhere[f][fate] += n
		if f == "claim.charge" || f == "payment.amount" || f == "line.charge" || f == "balance.total" {
			top = n
		}
	}
	return top
}

func (b *builder) aside(r *reader, why, text string) {
	n := b.elsewhere(r, SetAside)
	b.missed(r)
	cells := make([]string, 0, len(r.row.Cells))
	for i, c := range r.row.Cells {
		if i < len(r.m.Columns) && r.m.Columns[i].State == columns.Private && strings.TrimSpace(c) != "" {
			c = "hidden"
		}
		cells = append(cells, c)
	}
	b.add(Problem{Kind: why, Table: r.t.ID, Row: r.row.At, Record: r.label(), Text: text, Amount: n, Cells: strings.Join(cells, " | ")}, r.from()+strings.Join(r.row.Cells, "|"))
}

// missed adds a row that was set aside to what the old system will count.
func (b *builder) missed(r *reader) {
	if r.t.Fixed {
		return // not one of the old system's own lists
	}
	a := &b.res.Aside
	get := func(f string) int64 {
		i, ok := r.at[f]
		if !ok || i >= len(r.row.Cells) {
			return 0
		}
		n, _ := value.Cents(r.row.Cells[i])
		return n
	}
	switch r.m.Holds {
	case "patients":
		a.Patients++
	case "trips", "claims":
		if r.m.Holds == "trips" {
			a.Trips++
		}
		if r.has("claim.charge") || r.has("claim.balance") || r.m.Holds == "claims" {
			a.Claims++
			a.Charge += get("claim.charge")
			bal := get("claim.balance")
			if !r.has("claim.balance") {
				bal = get("claim.payer_balance") + get("claim.patient_balance")
			}
			a.Balance += bal
			if bal != 0 {
				a.OpenClaims++
			}
		}
	case "payments":
		sign := int64(1)
		if r.m.CreditsNegative {
			sign = -1
		}
		n := get("payment.amount") * sign
		k := "payment"
		if i, ok := r.at["payment.kind"]; ok && i < len(r.row.Cells) {
			k = r.m.Words["payment.kind"][strings.TrimSpace(r.row.Cells[i])]
		}
		switch k {
		case "payment":
			a.Paid += n
		case "refund", "takeback":
			a.Paid -= abs(n)
		case "adjustment":
			a.Adjusted += n
		case "write_off":
			a.WrittenOff += n
		}
		a.Adjusted += get("payment.adjusted") * sign
		a.WrittenOff += get("payment.write_off") * sign
	}
}

// again says whether this very row was seen before.
func (b *builder) again(r *reader, kind string) bool {
	k := kind + "\x00" + r.m.Layout + "\x00" + strings.Join(r.row.Cells, "\x00")
	if _, ok := b.rowSeen[k]; ok {
		b.elsewhere(r, Repeated)
		return true
	}
	b.rowSeen[k] = r.from()
	return false
}

func fill(to *string, v string) (differs bool) {
	if v == "" {
		return false
	}
	if *to == "" {
		*to = v
		return false
	}
	return value.Key(*to) != value.Key(v)
}

func join(to *map[string]string, x map[string]string) {
	for k, v := range x {
		if *to == nil {
			*to = map[string]string{}
		}
		if o, ok := (*to)[k]; ok && o != v {
			for i := 2; ; i++ {
				n := fmt.Sprintf("%s (%d)", k, i)
				if o, ok := (*to)[n]; !ok || o == v {
					k = n
					break
				}
			}
		}
		(*to)[k] = v
	}
}

func addInsurance(to []Insurance, xs []Insurance) []Insurance {
next:
	for _, x := range xs {
		for i, o := range to {
			sameID := value.Key(o.MemberID) == value.Key(x.MemberID)
			sameName := value.Key(o.PayerName) == value.Key(x.PayerName) || o.PayerNo != "" && o.PayerNo == x.PayerNo
			if sameID && x.MemberID != "" || sameName && (o.MemberID == "" || x.MemberID == "" || sameID) {
				fill(&to[i].PayerName, x.PayerName)
				fill(&to[i].PayerNo, x.PayerNo)
				fill(&to[i].PayerKind, x.PayerKind)
				fill(&to[i].MemberID, x.MemberID)
				fill(&to[i].GroupNo, x.GroupNo)
				if to[i].Order == 0 {
					to[i].Order = x.Order
				}
				continue next
			}
		}
		to = append(to, x)
	}
	return to
}

// meet adds what a row says about a person to the record we have, or makes one.
func (b *builder) meet(r *reader, list bool) *Patient {
	p, ok := r.person()
	if !ok {
		return nil
	}
	have := b.patients[p.key]
	if have == nil {
		if p.LastName == "" && p.FirstName == "" && !list {
			return nil // only a number, and nobody in the files has it
		}
		have = p
		have.AgencyIDs, have.Joined, have.Aging = []string{}, []Joined{}, []Aging{}
		have.agency = r.agency()
		have.Insurance = []Insurance{}
		b.patients[p.key] = have
		b.order = append(b.order, have)
		if !list {
			have.From = []string{r.from()}
		}
		return have
	}
	who := r.id("patient.no")
	if p.LastName != "" && (value.Key(have.LastName) != value.Key(p.LastName) || value.Key(have.FirstName) != value.Key(p.FirstName)) && have.LastName != "" {
		b.problem("name_differs", p.key+value.Key(p.LastName+p.FirstName), r, who, fmt.Sprintf("%s, %s here and %s, %s in the patient list", p.LastName, p.FirstName, have.LastName, have.FirstName), 0)
	}
	diff := func(what string, to *string, v string) {
		if fill(to, v) {
			b.problem("facts_differ", p.key+what+value.Key(v), r, who, fmt.Sprintf("%s: %q was kept, %q is the other", what, *to, v), 0)
		}
	}
	fill(&have.LastName, p.LastName)
	fill(&have.FirstName, p.FirstName)
	if len(p.MiddleName) > len(have.MiddleName) && strings.HasPrefix(value.Key(p.MiddleName), value.Key(have.MiddleName)) {
		have.MiddleName = p.MiddleName
	}
	fill(&have.Suffix, p.Suffix)
	diff("birth date", &have.BirthDate, p.BirthDate)
	diff("date of death", &have.DeathDate, p.DeathDate)
	diff("sex", &have.Sex, p.Sex)
	fill(&have.Email, p.Email)
	fill(&have.Phone, p.Phone)
	if have.Address.Street == "" {
		have.Address = p.Address
	} else if list {
		diff("address", &have.Address.Street, p.Address.Street)
	}
	if have.ssn == "" {
		have.ssn = p.ssn
	} else if p.ssn != "" && p.ssn != have.ssn {
		b.problem("facts_differ", p.key+"ssn", r, who, "two Social Security numbers", 0)
	}
	return have
}

func (b *builder) patient(r *reader) {
	if b.again(r, "patients") {
		return
	}
	p, ok := r.person()
	if !ok {
		b.aside(r, "no_number", "no patient number and no name")
		return
	}
	if have := b.patients[p.key]; have != nil && have.LastName != "" && p.LastName != "" {
		// The same number for somebody else is not a small difference.
		if value.Key(have.LastName) != value.Key(p.LastName) && have.BirthDate != p.BirthDate {
			b.aside(r, "same_number_other_facts", fmt.Sprintf("patient %s is already %s, %s", r.id("patient.no"), have.LastName, have.FirstName))
			return
		}
	}
	have := b.meet(r, true)
	have.Insurance = addInsurance(have.Insurance, r.insurance())
	have.From = append(have.From, r.from())
	join(&have.Extra, r.extra)
	b.in1(r)
}

func (b *builder) insuranceRow(r *reader) {
	if b.again(r, "insurance") {
		return
	}
	xs := r.insurance()
	if len(xs) == 0 {
		b.aside(r, "no_number", "no insurance name or member number")
		return
	}
	p := b.meet(r, false)
	if p == nil {
		if ts := b.trips[r.id("trip.no")]; r.id("trip.no") != "" && len(ts) > 0 {
			p = b.patients[ts[0].patient]
		} else if cs := b.claims[r.id("claim.no")]; r.id("claim.no") != "" && len(cs) > 0 {
			p = b.patients[cs[0].patient]
		}
	}
	if p == nil {
		b.aside(r, "no_number", "its patient "+r.id("patient.no")+" is not in the files")
		return
	}
	p.Insurance = addInsurance(p.Insurance, xs)
	p.From = append(p.From, r.from())
	join(&p.Extra, r.extra)
	b.in1(r)
}

func (b *builder) tripRow(r *reader) {
	if b.again(r, "trips") {
		return
	}
	no := r.id("trip.no")
	if no == "" {
		b.aside(r, "no_number", "no trip number")
		return
	}
	// A chart for a trip we have speaks about that trip's patient. It must not make
	// a second record for them.
	if r.t.Fixed {
		if len(b.trips[no]) == 0 {
			if x := r.id("trip.incident_no"); x != "" && len(b.trips[x]) == 1 {
				no = x
			} else if ts := b.incident[x]; x != "" && len(ts) == 1 {
				no = ts[0].OldNumber
			}
		}
	}
	var p *Patient
	if ts := b.trips[no]; r.t.Fixed && len(ts) == 1 && b.patients[ts[0].patient] != nil {
		p = b.patients[ts[0].patient]
		if q, ok := r.person(); ok && q.LastName != "" {
			if value.Key(q.LastName) != value.Key(p.LastName) || value.Key(q.FirstName) != value.Key(p.FirstName) || q.BirthDate != "" && p.BirthDate != "" && q.BirthDate != p.BirthDate {
				b.problem("name_differs", "chart"+no, r, no, fmt.Sprintf("the chart names %s, %s born %s and the old system %s, %s born %s", q.LastName, q.FirstName, q.BirthDate, p.LastName, p.FirstName, p.BirthDate), 0)
			} else {
				fill(&p.BirthDate, q.BirthDate)
				fill(&p.Sex, q.Sex)
			}
		}
	} else {
		p = b.meet(r, false)
	}
	key := ""
	if p != nil {
		key = p.key
		p.Insurance = addInsurance(p.Insurance, r.insurance())
	} else if x := r.id("patient.no"); x != "" {
		key = "no:" + x
	}
	t := &Trip{AgencyID: r.agency(), OldNumber: no, Date: r.date("trip.date"), PickupTime: r.clock("trip.pickup_time"), DropTime: r.clock("trip.dropoff_time"), Status: r.word("trip.status"), Level: r.str("trip.level"),
		Miles: r.tenths("trip.miles"), Reason: r.str("trip.reason"), Incident: r.id("trip.incident_no"), Origin: Place{r.name("trip.origin_name"), r.address("trip.origin_")}, Dest: Place{r.name("trip.dest_name"), r.address("trip.dest_")},
		Insurance: r.insurance(), patient: key}
	if t.Insurance == nil {
		t.Insurance = []Insurance{}
	}
	if r.t.Fixed {
		t.Status = r.str("trip.status")
	}
	have := b.trips[no]
	var same *Trip
	for _, h := range have {
		if h.Date != "" && t.Date != "" && h.Date != t.Date && !dayApart(h.Date, t.Date) {
			b.aside(r, "same_number_other_facts", fmt.Sprintf("trip %s is already on %s, this row says %s", no, h.Date, t.Date))
			return
		}
		if h.patient == key || key == "" || h.patient == "" || r.t.Fixed && b.samePerson(h.patient, key) || h.Date == t.Date && !r.has("patient.no") && b.samePerson(h.patient, key) {
			same = h
		}
	}
	if same != nil {
		what := func(n string, to *string, v string) {
			if fill(to, v) {
				b.problem("facts_differ", "trip"+no+n+value.Key(v), r, no, fmt.Sprintf("%s: %q was kept, %q is the other", n, *to, v), 0)
			}
		}
		fill(&same.Date, t.Date)
		if same.patient == "" {
			same.patient = key
		}
		fill(&same.PickupTime, t.PickupTime)
		fill(&same.DropTime, t.DropTime)
		what("how it ended", &same.Status, t.Status)
		fill(&same.Level, t.Level)
		fill(&same.Reason, t.Reason)
		fill(&same.Incident, t.Incident)
		if same.Miles == 0 {
			same.Miles = t.Miles
		} else if d := same.Miles - t.Miles; t.Miles != 0 && (d > 1 || d < -1) {
			b.problem("facts_differ", fmt.Sprint("trip", no, "miles", t.Miles), r, no, fmt.Sprintf("miles: %.1f was kept, %.1f is the other", float64(same.Miles)/10, float64(t.Miles)/10), 0)
		}
		for _, x := range [][2]*Place{{&same.Origin, &t.Origin}, {&same.Dest, &t.Dest}} {
			fill(&x[0].Name, x[1].Name)
			if x[0].Address.Street == "" {
				x[0].Address = x[1].Address
			}
		}
		same.Insurance = addInsurance(same.Insurance, t.Insurance)
		same.From = append(same.From, r.from())
		join(&same.Extra, r.extra)
		t = same
	} else {
		if len(have) > 0 {
			b.problem("trip_number_shared", "shared"+no, r, no, fmt.Sprintf("trip %s has %d patients", no, len(have)+1), 0)
		}
		t.From, t.Extra = []string{r.from()}, r.extra
		b.trips[no] = append(b.trips[no], t)
		b.res.Trips = append(b.res.Trips, t)
		if t.Incident != "" {
			b.incident[t.Incident] = append(b.incident[t.Incident], t)
		}
	}
	b.in1(r)
	if p == nil && key == "" || p == nil && b.patients[key] == nil {
		b.problem("no_patient", "trip"+no, r, no, "trip "+no+" on "+t.Date+": patient "+strings.TrimPrefix(key, "no:")+" is not in the files", 0)
	}
	// A flat export carries the claim in the same row.
	if r.has("claim.charge") || r.has("claim.balance") || r.has("claim.no") {
		if c := b.readClaim(r, true); c != nil {
			c.trip, c.tripNo = t, no
			if c.patient == "" {
				c.patient = key
			}
			if c.OldNumber == "" {
				c.OldNumber = no
			}
			b.placeClaim(r, c, true)
		}
	}
}

func dayApart(a, c string) bool {
	x, e1 := time.Parse("2006-01-02", a)
	y, e2 := time.Parse("2006-01-02", c)
	d := x.Sub(y).Hours()
	return e1 == nil && e2 == nil && d >= -24 && d <= 24
}

// samePerson compares two patient keys by name and birth date.
func (b *builder) samePerson(x, y string) bool {
	p, q := b.patients[x], b.patients[y]
	return p != nil && q != nil && value.Key(p.LastName) == value.Key(q.LastName) && value.Key(p.FirstName) == value.Key(q.FirstName) && (p.BirthDate == q.BirthDate || p.BirthDate == "" || q.BirthDate == "")
}

// readClaim reads the claim in a row. A flat trip row with no claim number and no
// amounts was never billed, and returns nil.
func (b *builder) readClaim(r *reader, flat bool) *Claim {
	c := &Claim{AgencyID: r.agency(), OldNumber: r.id("claim.no"), Status: r.word("claim.status"), BilledOn: r.date("claim.billed_on"), PayerClaimNo: r.id("claim.payer_claim_no"), Authorization: r.str("claim.auth_no"), Diagnoses: []string{}, Lines: []Line{}, Replies: []Reply{}, Aging: []Aging{}}
	c.Old = OldTotals{r.money("claim.charge"), r.money("claim.paid"), r.money("claim.payer_paid"), r.money("claim.patient_paid"), r.money("claim.adjusted"), r.money("claim.written_off"), r.money("claim.balance"), r.money("claim.payer_balance"), r.money("claim.patient_balance")}
	if flat && c.OldNumber == "" && (c.Old.Charge == nil || *c.Old.Charge == 0) && (c.Old.Balance == nil || *c.Old.Balance == 0) && (c.Old.Paid == nil || *c.Old.Paid == 0) && c.BilledOn == "" {
		return nil
	}
	if c.Old.Charge != nil {
		c.Charge = *c.Old.Charge
	}
	if s := r.str("claim.order"); s != "" {
		n, ok := columns.Order(s)
		if c.Order = n; !ok {
			r.miss("claim.order")
		}
	}
	if c.Order == 0 && !flat {
		c.Order, _ = columns.Order(r.str("insurance.order")) // the claim list says it of its payer
	}
	if s := r.str("claim.diagnoses"); s != "" {
		c.Diagnoses = strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' || r == ';' || r == '|' })
		for _, d := range c.Diagnoses {
			if !icd.MatchString(strings.ToUpper(d)) {
				r.miss("claim.diagnoses")
				c.Diagnoses = []string{}
				break
			}
		}
	}
	c.Insurance = r.insurance()
	if c.Insurance == nil {
		c.Insurance = []Insurance{}
	}
	return c
}

func (b *builder) claimRow(r *reader) {
	if b.again(r, "claims") {
		return
	}
	c := b.readClaim(r, false)
	c.tripNo = r.id("trip.no")
	if c.OldNumber == "" {
		c.OldNumber = c.tripNo
	}
	if c.OldNumber == "" {
		b.aside(r, "no_number", "no claim number and no trip number")
		return
	}
	if r.t.Fixed {
		b.standardClaim(r, c)
		return
	}
	p := b.meet(r, false)
	if p != nil {
		c.patient = p.key
		if r.str("insurance.member_id") != "" {
			p.Insurance = addInsurance(p.Insurance, c.Insurance)
		}
	} else if x := r.id("patient.no"); x != "" {
		c.patient = "no:" + x
	}
	if c.tripNo != "" {
		ts := b.trips[c.tripNo]
		for _, t := range ts {
			if len(ts) == 1 || t.patient == c.patient || b.samePerson(t.patient, c.patient) {
				c.trip = t
			}
		}
	}
	if c.trip == nil {
		c.trip = b.tripFromClaim(r, c)
	}
	if c.trip == nil {
		if ts := b.trips[c.OldNumber]; len(ts) == 1 && c.tripNo == "" {
			c.trip = ts[0]
		} else {
			b.problem("claim_without_trip", "claim"+c.OldNumber+c.tripNo, r, c.OldNumber, strings.TrimSpace("claim "+c.OldNumber+" names trip "+c.tripNo), c.Charge)
		}
	}
	if c.trip != nil && c.trip.patient != "" && c.patient != c.trip.patient {
		if c.patient != "" && !b.samePerson(c.patient, c.trip.patient) && r.has("patient.no") {
			b.problem("patient_differs", "claim"+c.OldNumber, r, c.OldNumber, fmt.Sprintf("claim %s names patient %s, and its trip %s has patient %s", c.OldNumber, r.id("patient.no"), c.trip.OldNumber, strings.TrimPrefix(c.trip.patient, "no:")), c.Charge)
		}
		if b.patients[c.patient] == nil {
			c.patient = c.trip.patient
		}
	}
	if c.trip == nil && b.patients[c.patient] == nil {
		b.problem("no_patient", "claim"+c.OldNumber, r, c.OldNumber, "claim "+c.OldNumber+" has no patient in the files", c.Charge)
	}
	b.placeClaim(r, c, false)
}

// tripFromClaim makes the trip when there is no trip list and the claim gives a day.
func (b *builder) tripFromClaim(r *reader, c *Claim) *Trip {
	if len(b.res.Trips) > 0 && c.tripNo != "" && !r.t.Fixed && b.listed() {
		return nil // there is a trip list, and this one is not on it
	}
	d := r.date("trip.date")
	if d == "" {
		return nil
	}
	no := c.tripNo
	if no == "" {
		no = c.OldNumber
	}
	for _, t := range b.trips[no] {
		if t.Date == d && (t.patient == c.patient || b.samePerson(t.patient, c.patient)) {
			return t
		}
	}
	t := &Trip{AgencyID: r.agency(), OldNumber: no, Date: d, Level: r.str("trip.level"), Miles: r.tenths("trip.miles"), Incident: r.id("trip.incident_no"), Insurance: []Insurance{},
		Origin: Place{r.name("trip.origin_name"), r.address("trip.origin_")}, Dest: Place{r.name("trip.dest_name"), r.address("trip.dest_")}, patient: c.patient, From: []string{r.from()}}
	b.trips[no] = append(b.trips[no], t)
	b.res.Trips = append(b.res.Trips, t)
	return t
}

func (b *builder) listed() bool {
	for _, t := range b.in.Tables {
		if m := b.in.Mapping(t); m != nil && m.Holds == "trips" && !t.Fixed {
			return true
		}
	}
	return false
}

// placeClaim files a claim, or joins it to the one already there.
func (b *builder) placeClaim(r *reader, c *Claim, flat bool) {
	for _, h := range b.claims[c.OldNumber] {
		if h.trip != c.trip && c.trip != nil && h.trip != nil {
			if !flat {
				b.aside(r, "same_number_other_facts", fmt.Sprintf("claim %s is already used for trip %s", c.OldNumber, h.trip.OldNumber))
				return
			}
			continue
		}
		if c.Order != 0 && h.Order != 0 && c.Order != h.Order || otherPayer(h, c) {
			continue // the same number sent to the next payer
		}
		if c.Old.Charge != nil && h.Old.Charge != nil && *c.Old.Charge != *h.Old.Charge || c.Old.Balance != nil && h.Old.Balance != nil && *c.Old.Balance != *h.Old.Balance {
			if flat {
				b.unflat(r)
			} else {
				b.aside(r, "same_number_other_facts", fmt.Sprintf("claim %s is already here with a charge of %s and a balance of %s", c.OldNumber, show(h.Old.Charge), show(h.Old.Balance)))
			}
			return
		}
		// The same bill said again with something more, such as from two lists.
		fill(&h.Status, c.Status)
		fill(&h.BilledOn, c.BilledOn)
		fill(&h.PayerClaimNo, c.PayerClaimNo)
		fill(&h.Authorization, c.Authorization)
		h.Insurance = addInsurance(h.Insurance, c.Insurance)
		if len(h.Diagnoses) == 0 {
			h.Diagnoses = c.Diagnoses
		}
		h.From = append(h.From, r.from())
		join(&h.Extra, r.extra)
		if flat {
			b.moneyElsewhere(r, Matched) // the trip was used, its claim was here already
			return
		}
		b.elsewhere(r, Matched)
		return
	}
	c.From = []string{r.from()}
	if !flat {
		c.Extra = r.extra
		b.in1(r)
	}
	b.claims[c.OldNumber] = append(b.claims[c.OldNumber], c)
	b.res.Claims = append(b.res.Claims, c)
	if c.trip != nil {
		b.byTrip[c.trip] = append(b.byTrip[c.trip], c)
	}
}

// unflat takes back a trip row whose claim part contradicts an earlier row.
func (b *builder) unflat(r *reader) {
	b.count[r.t.ID].BroughtIn--
	b.aside(r, "same_number_other_facts", "this row and an earlier one give the same claim different amounts")
}

func otherPayer(a, c *Claim) bool {
	if len(a.Insurance) == 0 || len(c.Insurance) == 0 {
		return false
	}
	x, y := a.Insurance[0], c.Insurance[0]
	return x.PayerName != "" && y.PayerName != "" && value.Key(x.PayerName) != value.Key(y.PayerName) && (value.Key(x.MemberID) != value.Key(y.MemberID) || x.MemberID == "")
}

func show(c *int64) string {
	if c == nil {
		return "nothing"
	}
	return value.Money(*c)
}

// standardClaim takes a claim from an 837. It fills gaps in the office's record,
// or stands on its own when there is none.
func (b *builder) standardClaim(r *reader, c *Claim) {
	xs := r.insurance()
	for _, h := range b.claims[c.OldNumber] {
		if c.Old.Charge != nil && h.Old.Charge != nil && *c.Old.Charge != *h.Old.Charge {
			if h.From[0] != "" && strings.Contains(h.From[0], "#claims:") {
				continue
			}
			b.problem("facts_differ", "837"+c.OldNumber+fmt.Sprint(c.Charge), r, c.OldNumber, fmt.Sprintf("charge: %s was kept, the 837 says %s", value.Money(h.Charge), value.Money(c.Charge)), c.Charge-h.Charge)
		}
		if p := b.patients[h.patient]; p != nil {
			if q, ok := r.person(); ok {
				if value.Key(q.LastName) != value.Key(p.LastName) && value.Key(q.FirstName) != value.Key(p.FirstName) {
					b.problem("name_differs", "837"+c.OldNumber, r, c.OldNumber, fmt.Sprintf("the 837 names %s, %s and the old system %s, %s", q.LastName, q.FirstName, p.LastName, p.FirstName), 0)
				} else {
					fill(&p.BirthDate, q.BirthDate)
					fill(&p.Sex, q.Sex)
					if p.Address.Street == "" {
						p.Address = q.Address
					}
					p.Insurance = addInsurance(p.Insurance, xs)
				}
			}
		}
		h.Insurance = addInsurance(h.Insurance, xs)
		fill(&h.BilledOn, c.BilledOn)
		fill(&h.PayerClaimNo, c.PayerClaimNo)
		fill(&h.Authorization, c.Authorization)
		if len(h.Diagnoses) == 0 {
			h.Diagnoses = c.Diagnoses
		}
		if h.trip != nil {
			if d := r.date("trip.date"); d != "" && h.trip.Date != "" && d != h.trip.Date {
				b.problem("facts_differ", "837date"+c.OldNumber, r, c.OldNumber, fmt.Sprintf("date of the trip: %s was kept, the 837 says %s", h.trip.Date, d), 0)
			}
			if h.trip.Miles == 0 {
				h.trip.Miles = r.tenths("trip.miles")
			}
			o, d := Place{r.name("trip.origin_name"), r.address("trip.origin_")}, Place{r.name("trip.dest_name"), r.address("trip.dest_")}
			for _, x := range [][2]*Place{{&h.trip.Origin, &o}, {&h.trip.Dest, &d}} {
				fill(&x[0].Name, x[1].Name)
				if x[0].Address.Street == "" {
					x[0].Address = x[1].Address
				}
			}
		}
		h.From = append(h.From, r.from())
		b.elsewhere(r, Matched)
		return
	}
	if p := b.meet(r, false); p != nil {
		p.Insurance = addInsurance(p.Insurance, xs)
		c.patient = p.key
	}
	c.trip = b.tripFromClaim(r, c)
	if c.trip == nil {
		b.problem("claim_without_trip", "claim"+c.OldNumber, r, c.OldNumber, "claim "+c.OldNumber+" gives no date for its trip", c.Charge)
	}
	c.Status = "open"
	b.placeClaim(r, c, false)
}

// find returns the claim a row belongs to, and the trip.
func (b *builder) find(r *reader) (*Claim, *Trip, string) {
	who := ""
	if no := r.id("patient.no"); no != "" {
		who = "no:" + no
	}
	payer := value.Key(r.name("payment.payer_name"))
	pick := func(cs []*Claim) *Claim {
		if len(cs) == 0 {
			return nil
		}
		best, top := cs[0], -1
		for _, c := range cs {
			s := 0
			if who != "" && c.patient == who {
				s += 4
			}
			for _, x := range c.Insurance {
				if payer != "" && value.Key(x.PayerName) == payer {
					s += 2
				}
			}
			if c.CopyOf == "" && c.Order <= 1 {
				s++
			}
			if s > top {
				best, top = c, s
			}
		}
		return best
	}
	if no := r.id("claim.no"); no != "" {
		if c := pick(b.claims[no]); c != nil {
			return c, c.trip, c.patient
		}
	}
	if no := r.id("trip.no"); no != "" {
		ts := b.trips[no]
		for _, t := range ts {
			if len(ts) == 1 || t.patient == who {
				return pick(b.byTrip[t]), t, t.patient
			}
		}
		if len(ts) > 0 && who == "" {
			// Two people share the number and the row does not say who.
			return nil, nil, ""
		}
	}
	return nil, nil, who
}

func (b *builder) lineRow(r *reader) {
	if b.again(r, "lines") {
		return
	}
	c, _, _ := b.find(r)
	if c == nil {
		b.aside(r, "charge_without_claim", strings.TrimSpace("claim "+r.id("claim.no")+" "+r.id("trip.no")+" is not in the files"))
		return
	}
	l := Line{LineNo: r.id("line.no"), Code: strings.ToUpper(r.str("line.code")), Modifiers: mods(r.str("line.modifiers")), Units: r.tenths("line.units"), From: r.from()}
	if m := codeOnly.FindString(l.Code); m != "" {
		l.Code = m
	} else if l.Code != "" {
		r.miss("line.code") // the old text stays with the claim
		join(&c.Extra, map[string]string{"code on line " + r.from(): l.Code})
		l.Code = ""
	}
	if n := r.money("line.charge"); n != nil {
		l.Charge = *n
	}
	for _, h := range c.Lines {
		if h.Code == l.Code && h.Charge == l.Charge && (r.t.Fixed || h.LineNo != "" && h.LineNo == l.LineNo) && !strings.HasPrefix(h.From, r.t.ID+":") {
			b.elsewhere(r, Matched)
			return
		}
	}
	c.Lines = append(c.Lines, l)
	b.in1(r)
}

// ICD-10, or the older ICD-9 that long-gone trips carry.
var icd = regexp.MustCompile(`^([A-Z]\d[0-9A-Z](\.?[0-9A-Z]{1,4})?|[EV]?\d{3}(\.?\d{1,2})?)$`)

var codeOnly = regexp.MustCompile(`^[A-Z]\d{4}|^\d{5}`)

func mods(s string) []string {
	out := []string{}
	for _, m := range strings.FieldsFunc(strings.ToUpper(s), func(r rune) bool { return r == ' ' || r == ',' || r == ':' || r == '/' || r == ';' || r == '-' }) {
		for len(m) > 2 && len(m)%2 == 0 {
			out = append(out, m[:2])
			m = m[2:]
		}
		out = append(out, m)
	}
	return out
}

func (b *builder) paymentRow(r *reader) {
	no := r.id("payment.no")
	kind := "payment"
	if r.has("payment.kind") {
		if kind = r.word("payment.kind"); kind == "" {
			kind = "no_money"
			if r.str("payment.kind") == "" {
				kind = "payment"
			}
		}
	}
	c, t, who := b.find(r)
	if no != "" {
		if h := b.payNos[no]; h != nil {
			if b.again(r, "payments") {
				return
			}
			// One receipt can pay several claims, so a number may come back with
			// another claim or another kind of entry.
			if h.claim == c && h.trip == t && h.Kind == kind && !r.has("payment.adjusted") {
				b.aside(r, "same_number_other_facts", fmt.Sprintf("payment %s is already here with %s on %s", no, value.Money(h.Amount), h.Date))
				return
			}
		}
	}
	sign := int64(1)
	if r.m.CreditsNegative {
		sign = -1
	}
	written := int64(0)
	if n := r.money("payment.amount"); n != nil {
		written = *n
	}
	b.rowSeen["payments\x00"+r.m.Layout+"\x00"+strings.Join(r.row.Cells, "\x00")] = r.from()
	switch kind {
	case "charge":
		if c == nil && t != nil {
			// A ledger is the only place this system keeps its charges.
			c = &Claim{AgencyID: r.agency(), OldNumber: r.id("claim.no"), Insurance: []Insurance{}, Diagnoses: []string{}, Lines: []Line{}, Replies: []Reply{}, Aging: []Aging{}, trip: t, patient: t.patient, From: []string{r.from()}}
			if c.OldNumber == "" {
				c.OldNumber = t.OldNumber
			}
			zero := int64(0)
			c.Old.Charge = &zero
			b.claims[c.OldNumber] = append(b.claims[c.OldNumber], c)
			b.byTrip[t] = append(b.byTrip[t], c)
			b.res.Claims = append(b.res.Claims, c)
			c.Extra = map[string]string{"charges": "from the ledger"}
		}
		if c == nil {
			b.aside(r, "charge_without_claim", strings.TrimSpace("claim "+r.id("claim.no")+" "+r.id("trip.no")+" is not in the files"))
			return
		}
		if c.Extra["charges"] == "from the ledger" {
			c.Charge += abs(written)
		} else {
			c.Lines = append(c.Lines, Line{LineNo: no, Code: codeOnly.FindString(strings.ToUpper(r.str("payment.reason"))), Modifiers: []string{}, Units: 10, Charge: abs(written), From: r.from(), Ledger: true})
		}
		b.elsewhere(r, Matched)
		return
	}
	mk := func(kind, column string, written int64) *Payment {
		amt := written * sign
		if kind == "refund" || kind == "takeback" {
			amt = -abs(written) // whichever way it was written, money went back
		}
		p := &Payment{AgencyID: r.agency(), OldNumber: no, Kind: kind, PaidBy: r.word("payment.from"), PayerName: r.name("payment.payer_name"), Date: r.date("payment.date"), Amount: amt, Written: written, Column: column,
			CheckNo: r.id("payment.check_no"), Reason: r.str("payment.reason"), From: []string{r.from()}, Extra: r.extra, claim: c, trip: t, patient: who,
			key: column + "|" + no + "|" + strings.Join(r.row.Cells, "|")}
		if p.PaidBy == "" && kind != "adjustment" && kind != "write_off" {
			p.PaidBy = paidBy(r.str("payment.kind"), p.PayerName, c)
		}
		b.res.Payments = append(b.res.Payments, p)
		b.hasPaid = b.hasPaid || kind == "payment"
		b.hasCuts = b.hasCuts || kind == "adjustment" || kind == "write_off"
		if c != nil {
			b.pays[c] = append(b.pays[c], p)
		}
		return p
	}
	main := mk(kind, "payment.amount", written)
	if no != "" {
		if b.payNos[no] == nil {
			b.payNos[no] = main
		}
	} else if written != 0 {
		k := strings.Join(r.row.Cells, "\x00") + r.m.Layout
		if h := b.paySame[k]; h != nil {
			b.problem("maybe_paid_twice", r.from(), r, r.label(), fmt.Sprintf("%s on %s, also at %s", value.Money(main.Amount), main.Date, h.From[0]), main.Amount)
		} else {
			b.paySame[k] = main
		}
	}
	for _, x := range [][2]string{{"adjustment", "payment.adjusted"}, {"write_off", "payment.write_off"}} {
		if n := r.money(x[1]); n != nil && *n != 0 {
			mk(x[0], x[1], *n)
		}
	}
	b.in1(r)
	if c == nil && main.Amount != 0 {
		b.problem("payment_without_claim", r.from(), r, r.label(), fmt.Sprintf("%s of %s on %s", kind, value.Money(main.Amount), main.Date), main.Amount)
	}
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// paidBy reads who paid from the words around it, when the row has no column for it.
func paidBy(kind, payer string, c *Claim) string {
	k := " " + strings.ToLower(kind) + " "
	switch {
	case strings.Contains(k, "patient") || strings.Contains(k, " pt ") || strings.Contains(k, "private pay") || strings.Contains(k, "copay"):
		return "patient"
	case strings.Contains(k, "insurance") || strings.Contains(k, " ins ") || strings.Contains(k, "payer"):
		return "payer"
	}
	if payer != "" {
		if columns.Meaning("payment.from", payer) == "patient" {
			return "patient"
		}
		return "payer"
	}
	return ""
}

// replyRow takes one answer from an 835. When the old system's own ledger is
// here, the 835 only confirms it. Money the ledger lacks is set aside.
func (b *builder) replyRow(r *reader) {
	if b.again(r, "835") {
		return
	}
	c, t, who := b.find(r)
	amount, cut := int64(0), int64(0)
	if n := r.money("payment.amount"); n != nil {
		amount = *n
	}
	if n := r.money("payment.adjusted"); n != nil {
		cut = *n
	}
	kind, no, check, date := r.str("payment.kind"), r.id("payment.no"), r.id("payment.check_no"), r.date("payment.date")
	if h := b.payNos["835:"+no]; h != nil {
		if h.Written == amount && h.claim == c {
			b.elsewhere(r, Repeated)
		} else {
			b.aside(r, "same_number_other_facts", "payment "+check+" was sent twice with different contents")
		}
		return
	}
	if d := r.date("trip.date"); c != nil && c.trip != nil && d != "" && c.trip.Date != "" && !dayApart(d, c.trip.Date) {
		b.problem("facts_differ", "835date"+c.OldNumber, r, c.OldNumber, fmt.Sprintf("date of the trip: %s was kept, the 835 says %s", c.trip.Date, d), 0)
	}
	mark := &Payment{Written: amount, claim: c}
	b.payNos["835:"+no] = mark
	if c != nil && kind == "payment" {
		share, _ := value.Cents(r.extra["Patient share"])
		c.Replies = append(c.Replies, Reply{Date: date, Payer: r.name("payment.payer_name"), Status: r.extra["Payer status"], Paid: amount, Share: share, Reasons: r.extra["Adjustment codes"], From: r.from()})
		fill(&c.PayerClaimNo, r.id("claim.payer_claim_no"))
	}
	if b.ledger {
		if amount == 0 && c != nil {
			b.elsewhere(r, Matched)
			return
		}
		if c != nil {
			for _, p := range b.pays[c] {
				if !p.confirmed && p.Amount == amount && p.Kind != "adjustment" && p.Kind != "write_off" && (check != "" && value.Key(p.CheckNo) == value.Key(check) || p.CheckNo == "" && near(p.Date, date, 45)) {
					p.confirmed = true
					fill(&p.CheckNo, check)
					fill(&p.PayerName, r.name("payment.payer_name"))
					p.From = append(p.From, r.from())
					b.elsewhere(r, Matched)
					return
				}
			}
		}
		if amount == 0 {
			b.elsewhere(r, Matched)
			return
		}
		b.aside(r, "not_in_old_ledger", fmt.Sprintf("%s for claim %s, payment %s on %s", value.Money(amount), r.id("claim.no"), check, date))
		return
	}
	mk := func(kind, column string, n int64) {
		p := &Payment{AgencyID: r.agency(), OldNumber: no, Kind: kind, PaidBy: "payer", PayerName: r.name("payment.payer_name"), Date: date, Amount: n, Written: n, Column: column, CheckNo: check, Reason: r.extra["Not paid, reason"], From: []string{r.from()}, claim: c, trip: t, patient: who, key: "835|" + column + "|" + no}
		if kind == "provider_adjustment" {
			p.Reason = r.extra["Provider adjustment"]
		}
		if n < 0 && kind == "payment" {
			p.Kind = "takeback"
		}
		b.res.Payments = append(b.res.Payments, p)
		if c != nil {
			b.pays[c] = append(b.pays[c], p)
		}
	}
	mk(kind, "payment.amount", amount)
	if cut != 0 {
		mk("adjustment", "payment.adjusted", cut)
	}
	b.in1(r)
	if c == nil && amount != 0 {
		b.problem("payment_without_claim", r.from(), r, r.id("claim.no"), fmt.Sprintf("%s of %s, payment %s on %s", strings.ReplaceAll(kind, "_", " "), value.Money(amount), check, date), amount)
	}
}

func near(a, c string, days int) bool {
	x, e1 := time.Parse("2006-01-02", a)
	y, e2 := time.Parse("2006-01-02", c)
	d := x.Sub(y).Hours() / 24
	return e1 == nil && e2 == nil && d >= -float64(days) && d <= float64(days)
}

func (b *builder) balanceRow(r *reader) {
	if b.again(r, "balances") {
		return
	}
	a := Aging{AsOf: r.date("balance.as_of"), Total: r.money("balance.total"), Payer: r.money("balance.payer"), Patient: r.money("balance.patient"), From: r.from()}
	c, t, _ := b.find(r)
	if c == nil && t == nil && r.id("claim.no") == "" && r.id("trip.no") == "" {
		if p := b.meet(r, false); p != nil {
			p.Aging = append(p.Aging, a)
			join(&p.Extra, r.extra)
			b.in1(r)
			return
		}
	}
	if c == nil {
		b.aside(r, "charge_without_claim", strings.TrimSpace("a balance for claim "+r.id("claim.no")+" "+r.id("trip.no")+", which is not in the files"))
		return
	}
	for _, o := range c.Aging {
		if o.AsOf == a.AsOf {
			b.aside(r, "same_number_other_facts", "claim "+c.OldNumber+" is already in the aging list for this day")
			return
		}
	}
	c.Aging = append(c.Aging, a)
	join(&c.Extra, r.extra)
	b.in1(r)
}

func (b *builder) noteRow(r *reader) {
	if b.again(r, "notes") {
		return
	}
	text := strings.TrimSpace(r.raw("note.text"))
	if text == "" {
		b.aside(r, "no_number", "the note is empty")
		return
	}
	c, t, who := b.find(r)
	n := &Note{AgencyID: r.agency(), Date: r.date("note.date"), Author: r.str("note.author"), Text: text, From: []string{r.from()}, Extra: r.extra, claim: c, trip: t, patient: who, key: strings.Join(r.row.Cells, "|")}
	if c == nil && t == nil && b.patients[who] == nil {
		b.problem("note_without_record", r.from(), r, r.label(), "a note from "+n.Date, 0)
	}
	b.res.Notes = append(b.res.Notes, n)
	b.in1(r)
}
