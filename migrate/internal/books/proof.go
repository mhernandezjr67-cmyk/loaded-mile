package books

import (
	"fmt"
	"sort"
	"strings"

	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/load"
	"loadedmile/migrate/internal/table"
	"loadedmile/migrate/internal/value"
)

// Totals are what the old system's own reports say. Every number is optional;
// an empty one is not checked.
type Totals struct {
	AsOf       string `json:"as_of"`
	Patients   *int64 `json:"patients,omitempty"`
	Trips      *int64 `json:"trips,omitempty"`
	Claims     *int64 `json:"claims,omitempty"`
	Insurance  *int64 `json:"insurance,omitempty"` // rows in the list of insurances
	Payments   *int64 `json:"payment_entries,omitempty"`
	Notes      *int64 `json:"notes,omitempty"`
	OpenClaims *int64 `json:"open_claims,omitempty"`
	Charge     *int64 `json:"charge_cents,omitempty"`
	Paid       *int64 `json:"paid_cents,omitempty"`
	Adjusted   *int64 `json:"adjusted_cents,omitempty"`
	WrittenOff *int64 `json:"written_off_cents,omitempty"`
	Reduced    *int64 `json:"adjusted_and_written_off_cents,omitempty"` // for systems that keep one number for both
	Balance    *int64 `json:"balance_cents,omitempty"`
}

// Proof shows that nothing was lost.
type Proof struct {
	OK        bool          `json:"ok"`
	Rows      []*load.Count `json:"rows"`
	Money     []MoneyLine   `json:"money"`
	OldSystem []OldLine     `json:"old_system"`
	Checks    []CheckLine   `json:"checks"`
	Agencies  []Sum         `json:"agencies"`
}

// MoneyLine follows one kind of amount from the files into the books.
type MoneyLine struct {
	Field      string `json:"field"`
	Label      string `json:"label"`
	InFiles    int64  `json:"in_files_cents"`
	InBooks    int64  `json:"in_books_cents"`
	Matched    int64  `json:"matched_cents"`
	Repeated   int64  `json:"repeated_cents"`
	SetAside   int64  `json:"set_aside_cents"`
	Difference int64  `json:"difference_cents"`
	OK         bool   `json:"ok"`
}

// OldLine compares one total with the old system's own report.
type OldLine struct {
	What       string `json:"what"`
	Money      bool   `json:"money"`
	Old        int64  `json:"old_system"`
	Ours       int64  `json:"brought_in"`
	SetAside   int64  `json:"set_aside"`
	Difference int64  `json:"difference"`
	OK         bool   `json:"ok"`
}

// CheckLine is one yes-or-no check.
type CheckLine struct {
	What string `json:"what"`
	OK   bool   `json:"ok"`
	Why  string `json:"why"`
}

// Sum is one agency's totals in the books.
type Sum struct {
	AgencyID   string `json:"agency_id"`
	Trips      int    `json:"trips"`
	Claims     int    `json:"claims"`
	OpenClaims int    `json:"open_claims"`
	Charge     int64  `json:"charge_cents"`
	Paid       int64  `json:"paid_cents"`
	Adjusted   int64  `json:"adjusted_cents"`
	WrittenOff int64  `json:"written_off_cents"`
	Balance    int64  `json:"balance_cents"`
	OldBalance int64  `json:"old_balance_cents"`
}

// Prove adds everything up again. The left side comes straight from the text in
// the files, the right side from the books as read back from the disk. Nothing is
// taken from the step in between except where rows without a record went.
func Prove(tables []*table.Table, mapping func(*table.Table) *columns.Mapping, res *load.Result, d *Data, old *Totals) *Proof {
	p := &Proof{Rows: res.Counts, OK: true, OldSystem: []OldLine{}, Money: []MoneyLine{}, Checks: []CheckLine{}, Agencies: []Sum{}}
	check := func(what string, ok bool, why string, a ...any) {
		if ok {
			why, a = "", nil
		}
		p.Checks = append(p.Checks, CheckLine{what, ok, fmt.Sprintf(why, a...)})
		p.OK = p.OK && ok
	}

	lost := []string{}
	for _, c := range p.Rows {
		if c.Rows != c.BroughtIn+c.Matched+c.Repeated+c.SetAside {
			lost = append(lost, fmt.Sprintf("%s has %d rows and %d are accounted for", c.Table, c.Rows, c.BroughtIn+c.Matched+c.Repeated+c.SetAside))
		}
	}
	check("Every row of every file is accounted for", len(lost) == 0, "%s", strings.Join(lost, "; "))

	in := map[string]int64{}
	for _, t := range tables {
		m := mapping(t)
		if m == nil {
			continue
		}
		for i, c := range m.Columns {
			f := columns.ByName(c.Field)
			if f == nil || f.Type != "money" {
				continue
			}
			var n int64
			for _, r := range t.Rows {
				if i < len(r.Cells) {
					if v, err := value.Cents(r.Cells[i]); err == nil {
						n += v
					}
				}
			}
			in[c.Field] += n
		}
	}
	got := map[string]int64{}
	add := func(f string, n *int64) {
		if n != nil {
			got[f] += *n
		}
	}
	for _, c := range d.Claims {
		o := c.Old
		add("claim.charge", o.Charge)
		add("claim.paid", o.Paid)
		add("claim.payer_paid", o.PayerPaid)
		add("claim.patient_paid", o.PatientPaid)
		add("claim.adjusted", o.Adjusted)
		add("claim.written_off", o.WrittenOff)
		add("claim.balance", o.Balance)
		add("claim.payer_balance", o.PayerBalance)
		add("claim.patient_balance", o.PatientBalance)
		for _, l := range c.Lines {
			if !l.Ledger {
				got["line.charge"] += l.Charge
			}
		}
		for _, a := range c.Aging {
			add("balance.total", a.Total)
			add("balance.payer", a.Payer)
			add("balance.patient", a.Patient)
		}
	}
	for _, x := range d.Patients {
		for _, a := range x.Aging {
			add("balance.total", a.Total)
			add("balance.payer", a.Payer)
			add("balance.patient", a.Patient)
		}
	}
	for _, x := range d.Payments {
		if x.Column != "opening" {
			got[x.Column] += x.Written
		}
	}
	var fields []string
	for _, f := range columns.Fields {
		if _, ok := in[f.Name]; ok {
			fields = append(fields, f.Name)
		}
	}
	for _, f := range fields {
		e := res.Elsewhere[f]
		l := MoneyLine{Field: f, Label: columns.ByName(f).Label, InFiles: in[f], InBooks: got[f], Matched: e[load.Matched], Repeated: e[load.Repeated], SetAside: e[load.SetAside]}
		l.Difference = l.InFiles - l.InBooks - l.Matched - l.Repeated - l.SetAside
		l.OK = l.Difference == 0
		p.OK = p.OK && l.OK
		p.Money = append(p.Money, l)
	}

	// The links and the sums inside the books.
	people, trips, claims := map[string]bool{}, map[string]*load.Trip{}, map[string]*load.Claim{}
	twice := 0
	for _, x := range d.Patients {
		if people[x.PatientID] || x.PatientID == "" {
			twice++
		}
		people[x.PatientID] = true
	}
	for _, x := range d.Trips {
		if trips[x.TripID] != nil || x.TripID == "" {
			twice++
		}
		trips[x.TripID] = x
	}
	for _, x := range d.Claims {
		if claims[x.ClaimID] != nil || x.ClaimID == "" {
			twice++
		}
		claims[x.ClaimID] = x
	}
	pays := map[string]bool{}
	for _, x := range d.Payments {
		if pays[x.PaymentID] || x.PaymentID == "" {
			twice++
		}
		pays[x.PaymentID] = true
	}
	check("Every id is used once", twice == 0, "%d ids are empty or used twice", twice)
	loose, wrong := 0, 0
	type sums struct{ paid, adjusted, off int64 }
	by := map[string]*sums{}
	for _, x := range d.Trips {
		if x.PatientID != "" && !people[x.PatientID] {
			loose++
		}
	}
	for _, x := range d.Claims {
		if x.TripID != "" && trips[x.TripID] == nil || x.PatientID != "" && !people[x.PatientID] || x.CopyOf != "" && claims[x.CopyOf] == nil {
			loose++
		}
		by[x.ClaimID] = &sums{}
	}
	for _, x := range d.Payments {
		if x.ClaimID == "" {
			continue
		}
		c := claims[x.ClaimID]
		if c == nil {
			loose++
			continue
		}
		to := c.ClaimID
		if c.CopyOf != "" {
			to = c.CopyOf
		}
		s := by[to]
		switch {
		case s == nil:
			loose++
		case x.Kind == "payment" || x.Kind == "refund" || x.Kind == "takeback":
			s.paid += x.Amount
		case x.Kind == "adjustment":
			s.adjusted += x.Amount
		case x.Kind == "write_off":
			s.off += x.Amount
		}
	}
	for _, x := range d.Notes {
		if x.ClaimID != "" && claims[x.ClaimID] == nil || x.TripID != "" && trips[x.TripID] == nil {
			loose++
		}
	}
	check("Every link between records leads somewhere", loose == 0, "%d links lead nowhere", loose)

	agency := map[string]*Sum{}
	at := func(id string) *Sum {
		if agency[id] == nil {
			agency[id] = &Sum{AgencyID: id}
		}
		return agency[id]
	}
	for _, x := range d.Trips {
		at(x.AgencyID).Trips++
	}
	all := Sum{}
	listed := int64(0) // charges with every copy counted, as some reports do
	for _, x := range d.Claims {
		listed += x.Charge
		if x.CopyOf != "" {
			continue
		}
		s := by[x.ClaimID]
		if x.PayerPaid+x.PatientPaid+x.OtherPaid != s.paid || x.Adjusted != s.adjusted || x.WrittenOff != s.off || x.Balance != x.Charge-s.paid-s.adjusted-s.off {
			wrong++
		}
		a := at(x.AgencyID)
		a.Claims++
		a.Charge += x.Charge
		a.Paid += s.paid
		a.Adjusted += s.adjusted
		a.WrittenOff += s.off
		a.Balance += x.Balance
		o := x.Balance
		if x.Owed != nil {
			o = *x.Owed
		}
		a.OldBalance += o
		if o != 0 {
			a.OpenClaims++
		}
	}
	check("Every claim's money is the sum of its entries", wrong == 0, "%d claims do not", wrong)
	var no int64
	bad := 0
	for _, x := range res.Problems {
		if x.Kind == "does_not_add_up" {
			no += x.Amount
			bad++
		}
	}
	for _, a := range agency {
		all.Trips += a.Trips
		all.Claims += a.Claims
		all.OpenClaims += a.OpenClaims
		all.Charge += a.Charge
		all.Paid += a.Paid
		all.Adjusted += a.Adjusted
		all.WrittenOff += a.WrittenOff
		all.Balance += a.Balance
		all.OldBalance += a.OldBalance
		p.Agencies = append(p.Agencies, *a)
	}
	sort.Slice(p.Agencies, func(i, j int) bool { return p.Agencies[i].AgencyID < p.Agencies[j].AgencyID })
	check("What is owed differs from the old system only by the claims listed as not adding up", all.OldBalance-all.Balance == no, "%s is not explained", value.Money(all.OldBalance-all.Balance-no))

	if old != nil {
		var loosePaid, looseCut, looseOff int64
		for _, x := range d.Payments {
			if x.ClaimID != "" {
				continue
			}
			switch x.Kind {
			case "payment", "refund", "takeback":
				loosePaid += x.Amount
			case "adjustment":
				looseCut += x.Amount
			case "write_off":
				looseOff += x.Amount
			}
		}
		people, copies := 0, 0
		for _, x := range d.Patients {
			people += 1 + len(x.Joined)
		}
		for _, x := range d.Claims {
			if x.CopyOf != "" {
				copies++
			}
		}
		line := func(what string, money bool, want *int64, ours, aside int64, also ...int64) {
			if want == nil {
				return
			}
			l := OldLine{What: what, Money: money, Old: *want, Ours: ours, SetAside: aside, Difference: *want - ours - aside}
			for _, x := range also {
				if l.Difference != 0 && *want == x+aside {
					l.Ours, l.Difference = x, 0
				}
			}
			l.OK = l.Difference == 0
			p.OK = p.OK && l.OK
			p.OldSystem = append(p.OldSystem, l)
		}
		a := res.Aside
		line("Patients", false, old.Patients, int64(people), int64(a.Patients))
		line("Trips", false, old.Trips, int64(len(d.Trips)), int64(a.Trips))
		line("Claims", false, old.Claims, int64(len(d.Claims)), int64(a.Claims), int64(all.Claims))
		rows := func(kind string) (in, aside int64) {
			for _, t := range tables {
				m := mapping(t)
				if m == nil || m.Holds != kind || t.Fixed {
					continue
				}
				for _, c := range p.Rows {
					if c.Table == t.ID {
						in += int64(c.BroughtIn + c.Matched)
						aside += int64(c.SetAside)
					}
				}
			}
			return in, aside
		}
		for _, x := range []struct {
			what, kind string
			want       *int64
		}{{"Insurances", "insurance", old.Insurance}, {"Payment entries", "payments", old.Payments}, {"Notes", "notes", old.Notes}} {
			in, aside := rows(x.kind)
			line(x.what, false, x.want, in, aside)
		}
		line("Open claims", false, old.OpenClaims, int64(all.OpenClaims), int64(a.OpenClaims))
		line("Charges", true, old.Charge, all.Charge, a.Charge, listed)
		line("Payments", true, old.Paid, all.Paid+loosePaid, a.Paid)
		line("Adjustments", true, old.Adjusted, all.Adjusted+looseCut, a.Adjusted)
		line("Write-offs", true, old.WrittenOff, all.WrittenOff+looseOff, a.WrittenOff)
		line("Adjustments and write-offs", true, old.Reduced, all.Adjusted+looseCut+all.WrittenOff+looseOff, a.Adjusted+a.WrittenOff)
		line("Still owed", true, old.Balance, all.OldBalance, a.Balance)
	}
	return p
}
