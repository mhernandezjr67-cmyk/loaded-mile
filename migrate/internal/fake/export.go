package fake

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Key is what a perfect move would bring in. The program being scored never sees it.
type Key struct {
	Style    string                `json:"style"`
	Patients map[string]KeyPatient `json:"patients"`
	Trips    map[string]KeyTrip    `json:"trips"`
	Claims   map[string]KeyClaim   `json:"claims"`
	Payments []KeyPayment          `json:"payments"`
	Notes    int                   `json:"notes"`

	Certain [][2]string `json:"same_person_provable"`
	Ask     [][2]string `json:"same_person_unproven"`
	Never   [][2]string `json:"different_people"`

	Problems map[string]int               `json:"problems"` // how many of each kind were planted
	Columns  map[string]map[string]string `json:"columns"`  // table: heading: field
	Holds    map[string]string            `json:"holds"`
	Words    map[string]map[string]string `json:"words"`
	Fix      *Fix                         `json:"fix,omitempty"`
}

// Fix is what the person in the old office does about the one amount nobody can
// read: correct it there and export again.
type Fix struct {
	File string `json:"file"`
	Bad  string `json:"bad"`
	Good string `json:"good"`
}

// KeyPatient, KeyTrip, KeyClaim and KeyPayment hold the true values.
type KeyPatient struct {
	Person    int    `json:"person"`
	Last      string `json:"last_name"`
	First     string `json:"first_name"`
	BirthDate string `json:"birth_date"`
}
type KeyTrip struct {
	Patient string `json:"patient"`
	Date    string `json:"date"`
	Miles   int64  `json:"miles_tenths"`
	Agency  string `json:"agency_id"`
}
type KeyClaim struct {
	Trip       string `json:"trip"`
	Charge     int64  `json:"charge_cents"`
	Paid       int64  `json:"paid_cents"`
	Adjusted   int64  `json:"adjusted_cents"`
	WrittenOff int64  `json:"written_off_cents"`
	Balance    int64  `json:"balance_cents"`
	Old        int64  `json:"old_balance_cents"`
	Copy       bool   `json:"copy"`
}
type KeyPayment struct {
	Claim  string `json:"claim"`
	Kind   string `json:"kind"`
	Amount int64  `json:"amount_cents"`
}

type sheet struct {
	name  string
	holds string
	cols  []string // heading=field
	types string   // one letter for each column: t text, m money, d date, n number
	rows  [][]string
}

func (s *sheet) heads() (h []string) {
	for _, c := range s.cols {
		a, _, _ := strings.Cut(c, "=")
		h = append(h, a)
	}
	return h
}

func dollars(c int64) string {
	s := ""
	if c < 0 {
		s, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", s, c/100, c%100)
}

func commas(c int64) string {
	s := dollars(c)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	i := strings.IndexByte(s, '.')
	for j := i - 3; j > 0; j -= 3 {
		s = s[:j] + "," + s[j:]
	}
	if neg {
		return "(" + s + ")"
	}
	return s
}

func us(d string) string { // 2026-03-04 to 3/4/2026
	if d == "" {
		return ""
	}
	t, _ := time.Parse("2006-01-02", d)
	return t.Format("1/2/2006")
}

func (c *company) key(style string) *Key {
	k := &Key{Style: style, Patients: map[string]KeyPatient{}, Trips: map[string]KeyTrip{}, Claims: map[string]KeyClaim{}, Certain: c.certain, Ask: c.ask, Never: c.never, Problems: map[string]int{}, Columns: map[string]map[string]string{}, Holds: map[string]string{}, Words: map[string]map[string]string{}}
	for _, r := range c.recs {
		k.Patients[r.no] = KeyPatient{r.n, r.last, r.first, r.birth}
	}
	for _, t := range c.trips {
		k.Trips[t.no] = KeyTrip{c.recs[t.rec].no, t.date, t.miles, t.agency}
	}
	for _, x := range c.claims {
		k.Claims[x.no] = KeyClaim{c.trips[x.trip].no, x.charge, x.paid, x.adjusted, x.off, x.real, x.balance, x.copyOf >= 0}
	}
	for _, e := range c.entries {
		no := e.lostFor
		if no == "" {
			no = c.claims[e.claim].no
		} else {
			no = ""
		}
		k.Payments = append(k.Payments, KeyPayment{no, e.kind, e.amount})
	}
	k.Notes = len(c.notes)
	return k
}

func (k *Key) learn(s *sheet) {
	m := map[string]string{}
	for _, c := range s.cols {
		a, b, _ := strings.Cut(c, "=")
		m[a] = b
	}
	k.Columns[s.name], k.Holds[s.name] = m, s.holds
}

func n64(n int) *int64 { x := int64(n); return &x }

// spoil makes some claims not add up in the old system itself, and adds payments
// for claims that are in no file.
func (c *company) spoil(k map[string]int, orphans bool) {
	bad := max(2, len(c.claims)/800)
	for n := 0; n < bad; {
		i := c.r.IntN(len(c.claims))
		x := &c.claims[i]
		if x.copyOf >= 0 || x.balance != x.real || x.balance <= 0 || c.next(i) {
			continue
		}
		off := []int64{1, -1, 5000, 12345}[n%4]
		x.balance += off
		if x.balance == 0 {
			x.balance++
		}
		if x.patient != 0 {
			x.patient = x.balance
		}
		n++
		k["does_not_add_up"]++
	}
	if orphans {
		for i := range max(3, len(c.entries)/2500) {
			c.entries = append(c.entries, entry{no: fmt.Sprint(990000 + i), claim: -1, lostFor: fmt.Sprintf("C%d", 990000+i), kind: "payment", by: "payer", payer: payers[0].name, date: c.today.AddDate(0, 0, -30-i).Format("2006-01-02"), amount: int64(10000 + c.r.IntN(50000)), check: "E" + c.digits(8)})
			k["payment_without_claim"]++
		}
	}
}

func (c *company) next(i int) bool { return i+1 < len(c.claims) && c.claims[i+1].copyOf == i }

func (c *company) totals(withPatients bool) map[string]any {
	var charge, paid, adj, off, bal int64
	open := 0
	for _, x := range c.claims {
		if x.copyOf >= 0 {
			continue
		}
		charge += x.charge
		bal += x.balance
		if x.balance != 0 {
			open++
		}
	}
	for _, e := range c.entries {
		switch e.kind {
		case "adjustment":
			adj += e.amount
		case "write_off":
			off += e.amount
		default:
			paid += e.amount
		}
	}
	m := map[string]any{"as_of": c.today.Format("2006-01-02"), "trips": len(c.trips), "open_claims": open, "charge_cents": charge, "paid_cents": paid, "adjusted_cents": adj, "written_off_cents": off, "balance_cents": bal}
	if withPatients {
		m["patients"], m["claims"] = len(c.recs), len(c.claims)
	}
	return m
}

// Make writes one made-up export and its answer key.
func Make(dir string, trips int, seed int64, style, today string) error {
	if trips < 100 {
		return fmt.Errorf("at least 100 trips are needed")
	}
	in := filepath.Join(dir, "export")
	if ds, err := os.ReadDir(in); err == nil && len(ds) > 0 {
		return fmt.Errorf("%s is not empty", in)
	}
	if err := os.MkdirAll(in, 0o755); err != nil {
		return err
	}
	c := newCompany(trips, seed, today, style)
	var k *Key
	var tot map[string]any
	var err error
	switch style {
	case "a":
		k, tot, err = c.files(in)
	case "b":
		k, tot, err = c.workbook(in)
	case "c":
		k, tot, err = c.flat(in)
	default:
		return fmt.Errorf("style must be a, b or c")
	}
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(tot, "", "  ")
	if err := os.WriteFile(filepath.Join(in, "old-totals.json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	b, _ = json.Marshal(k)
	return os.WriteFile(filepath.Join(dir, "truth.json"), b, 0o644)
}

func q(s string, sep byte) string {
	if strings.ContainsAny(s, "\"\r\n") || strings.IndexByte(s, sep) >= 0 {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

func line(cells []string, sep byte) string {
	x := make([]string, len(cells))
	for i, c := range cells {
		x[i] = q(c, sep)
	}
	return strings.Join(x, string(sep)) + "\r\n"
}

func text(s *sheet, sep byte) string {
	var b strings.Builder
	b.WriteString(line(s.heads(), sep))
	for _, r := range s.rows {
		b.WriteString(line(r, sep))
	}
	return b.String()
}

// windows1252 is the older encoding many exports still use.
func windows1252(s string) []byte {
	var b bytes.Buffer
	for _, r := range s {
		if r < 256 {
			b.WriteByte(byte(r))
		} else {
			b.WriteByte('?')
		}
	}
	return b.Bytes()
}

// files is the first style: many CSV files, one for each kind of record, with
// report titles, page headings, totals, overlaps and a few broken rows. A part of
// the claims also comes as 837, a part of the payments as 835, and a part of the
// trips as NEMSIS.
func (c *company) files(in string) (*Key, map[string]any, error) {
	plant := map[string]int{}
	c.spoil(plant, true)
	k := c.key("a")
	k.Problems = plant
	tot := c.totals(true)
	put := func(n string, b []byte) error { return os.WriteFile(filepath.Join(in, n), b, 0o644) }
	today := us(c.today.Format("2006-01-02"))

	pt := &sheet{name: "patients.csv", holds: "patients", cols: strings.Split("Pt No=patient.no|Last Name=patient.last_name|First Name=patient.first_name|MI=patient.middle_name|Suffix=patient.suffix|DOB=patient.birth_date|DOD=patient.death_date|Sex=patient.sex|SSN=|Home Phone=patient.phone|E-mail=patient.email|Address 1=patient.street|City=patient.city|St=patient.state|Zip=patient.zip|Created By=", "|")}
	ins := &sheet{name: "insurance.csv", holds: "insurance", cols: strings.Split("Pt No=patient.no|Priority=insurance.order|Insurance Company=insurance.payer_name|Payer ID=insurance.payer_no|Plan Type=insurance.payer_kind|Policy #=insurance.member_id|Group #=insurance.group_no", "|")}
	kind := map[string]string{"medicare": "MCR", "medicaid": "MCD", "medicare_advantage": "MCR ADV", "commercial": "COMM", "auto": "AUTO", "workers_comp": "W/C", "self_pay": "SELF PAY"}
	k.Words["insurance.payer_kind"] = map[string]string{"MCR": "medicare", "MCD": "medicaid", "MCR ADV": "medicare_advantage", "COMM": "commercial", "AUTO": "auto", "W/C": "workers_comp"}
	for _, r := range c.recs {
		ph := fmt.Sprintf("(%s) %s-%s", r.phone[:3], r.phone[3:6], r.phone[6:])
		dob := us(r.birth)
		if dob == "" && c.chance(0.5) {
			dob = "1/1/1900"
		}
		pt.rows = append(pt.rows, []string{r.no, r.last, r.first, r.mid, r.suf, dob, us(r.death), r.sex, r.ssn, ph, r.mail, r.street, r.city, "TX", r.zip, "ADMIN"})
		for i, x := range r.ins {
			ins.rows = append(ins.rows, []string{r.no, []string{"Primary", "Secondary"}[i], x.name, x.no, kind[x.kind], x.member, x.group})
		}
	}
	k.learn(pt)
	k.learn(ins)
	s := "Patient List\r\nPrinted " + today + "\r\n\r\n" + text(pt, ',') + "\r\nRecord count: " + fmt.Sprint(len(pt.rows)) + "\r\n"
	if err := put(pt.name, windows1252(s)); err != nil {
		return nil, nil, err
	}
	if err := put(ins.name, []byte(text(ins, ','))); err != nil {
		return nil, nil, err
	}

	// Trips, one file for each half year, each starting with a few rows of the last.
	tcols := strings.Split("Run #=trip.no|CAD #=trip.incident_no|DOS=trip.date|Pt No=patient.no|Pickup Time=trip.pickup_time|Dropoff Time=trip.dropoff_time|Level of Service=trip.level|Loaded Miles=trip.miles|Reason=trip.reason|Pickup Location=trip.origin_name|Pickup Address=trip.origin_street|Pickup City=trip.origin_city|Pickup State=trip.origin_state|Pickup Zip=trip.origin_zip|Destination=trip.dest_name|Dest Address=trip.dest_street|Dest City=trip.dest_city|Dest State=trip.dest_state|Dest Zip=trip.dest_zip|Disposition=trip.status|Vehicle=", "|")
	k.Words["trip.status"] = map[string]string{"Transported": "transported", "Patient Refusal": "no_transport", "Cancelled": "cancelled"}
	st := map[string]string{"transported": "Transported", "refused": "Patient Refusal", "cancelled": "Cancelled"}
	half := map[string][][]string{}
	var halves []string
	for i, t := range c.trips {
		h := t.date[:4] + "-H" + map[bool]string{true: "1", false: "2"}[t.date[5:7] <= "06"]
		if half[h] == nil {
			halves = append(halves, h)
		}
		tx := func(p place) string {
			if p.name == "" {
				return ""
			}
			return "TX"
		}
		half[h] = append(half[h], []string{t.no, t.incident, us(t.date), c.recs[t.rec].no, t.up, t.down, t.level, fmt.Sprintf("%.1f", float64(t.miles)/10), t.why, t.from.name, t.from.street, t.from.city, tx(t.from), t.from.zip, t.to.name, t.to.street, t.to.city, tx(t.to), t.to.zip, st[t.status], fmt.Sprintf("M-%d", 1+i%7)})
	}
	sort.Strings(halves)
	broken := 0
	for n, h := range halves {
		x := &sheet{name: "trips-" + h + ".csv", holds: "trips", cols: tcols}
		if n > 0 {
			last := half[halves[n-1]]
			x.rows = append(x.rows, last[max(0, len(last)-15):]...)
		}
		x.rows = append(x.rows, half[h]...)
		k.learn(x)
		var b strings.Builder
		b.WriteString(line(x.heads(), ','))
		for i, r := range x.rows {
			if i > 0 && i%500 == 0 { // the heading again on every page
				b.WriteString(line(x.heads(), ','))
			}
			if i == 40 && len(x.rows) > 60 && n > 0 {
				// A row whose end is missing.
				b.WriteString(line(r[:9], ','))
				broken++
				k.lose(r[0])
				continue
			}
			b.WriteString(line(r, ','))
		}
		if err := put(x.name, []byte(b.String())); err != nil {
			return nil, nil, err
		}
	}
	k.Problems["row_broken"] += broken

	cl := &sheet{name: "claims.csv", holds: "claims", cols: strings.Split("Claim #=claim.no|Run #=trip.no|Pt No=patient.no|Seq=claim.order|Payer=insurance.payer_name|Bill Date=claim.billed_on|Total Charges=claim.charge|Balance=claim.balance|Status=claim.status|Dx=claim.diagnoses|ICN=claim.payer_claim_no", "|")}
	ch := &sheet{name: "charges.csv", holds: "lines", cols: strings.Split("Claim #=claim.no|Line=line.no|HCPCS=line.code|Mods=line.modifiers|Units=line.units|Charge=line.charge", "|")}
	ag := &sheet{name: "aging.csv", holds: "balances", cols: strings.Split("As Of=balance.as_of|Claim #=claim.no|Patient=patient.full_name|Insurance Balance=balance.payer|Patient Balance=balance.patient|Total Due=balance.total", "|")}
	words := map[string]string{"open": "Billed", "closed": "Closed", "denied": "Denied", "patient_owes": "Self Pay", "written_off": "Bad Debt"}
	k.Words["claim.status"] = map[string]string{"Billed": "open", "Closed": "closed", "Denied": "denied", "Self Pay": "patient_owes", "Bad Debt": "written_off"}
	var owedAll, owedPt int64
	for _, x := range c.claims {
		t := c.trips[x.trip]
		r := c.recs[t.rec]
		cl.rows = append(cl.rows, []string{x.no, t.no, r.no, fmt.Sprint(x.order), x.cover.name, us(x.billed), commas(x.charge), commas(x.balance), words[x.status], x.diag, x.icn})
		if x.copyOf >= 0 {
			continue
		}
		mod := t.from.kind + t.to.kind
		ch.rows = append(ch.rows, []string{x.no, "1", t.code, mod, "1", dollars(x.base)}, []string{x.no, "2", "A0425", mod, fmt.Sprintf("%.1f", float64(t.miles)/10), dollars(x.charge - x.base)})
		if x.balance != 0 {
			ag.rows = append(ag.rows, []string{today, x.no, strings.TrimSpace(r.last + ", " + r.first), commas(x.balance - x.patient), commas(x.patient), commas(x.balance)})
			owedAll += x.balance
			owedPt += x.patient
		}
	}
	for _, x := range []*sheet{cl, ch, ag} {
		k.learn(x)
	}
	if err := put(cl.name, []byte(text(cl, ','))); err != nil {
		return nil, nil, err
	}
	if err := put(ch.name, []byte(text(ch, ','))); err != nil {
		return nil, nil, err
	}
	if err := put(ag.name, []byte("\xEF\xBB\xBFAccounts Receivable Aging\r\n"+text(ag, ',')+line([]string{"Grand Total", "", "", commas(owedAll - owedPt), commas(owedPt), commas(owedAll)}, ','))); err != nil {
		return nil, nil, err
	}

	// The ledger writes everything that lowers a balance below zero.
	lcols := strings.Split("Trans #=payment.no|Claim #=claim.no|Trans Date=payment.date|Trans Type=payment.kind|Source=payment.from|Payer=payment.payer_name|Amount=payment.amount|Check/EFT #=payment.check_no|Memo=payment.reason", "|")
	typ := map[string]string{"payment": "PMT", "adjustment": "CONTR ADJ", "write_off": "W/O", "refund": "RFD", "takeback": "RECOUP"}
	k.Words["payment.kind"] = map[string]string{"PMT": "payment", "CONTR ADJ": "adjustment", "W/O": "write_off", "RFD": "refund", "RECOUP": "takeback"}
	k.Words["payment.from"] = map[string]string{"INS": "payer", "PT": "patient"}
	src := map[string]string{"payer": "INS", "patient": "PT"}
	es := append([]entry(nil), c.entries...)
	sort.SliceStable(es, func(i, j int) bool { return es[i].date < es[j].date })
	unread := ""
	year := map[string]*sheet{}
	var years []string
	for _, e := range es {
		y := e.date[:4]
		if year[y] == nil {
			year[y] = &sheet{name: "ledger-" + y + ".csv", holds: "payments", cols: lcols}
			years = append(years, y)
		}
		no := e.lostFor
		if no == "" {
			no = c.claims[e.claim].no
		}
		year[y].rows = append(year[y].rows, []string{e.no, no, us(e.date), typ[e.kind], src[e.by], e.payer, commas(-e.amount), e.check, e.why})
	}
	for n, y := range years {
		x := year[y]
		if n > 0 {
			last := year[years[n-1]].rows
			x.rows = append(append([][]string(nil), last[max(0, len(last)-25):]...), x.rows...)
		}
		k.learn(x)
		b := text(x, ',')
		if n == len(years)-1 && len(x.rows) > 60 {
			// An amount typed with a letter O. Fix it by hand or lose it: it has to
			// be noticed.
			r := append([]string(nil), x.rows[50]...)
			e := c.byNo(r[0])
			unread = e.no
			good := line(x.rows[50], ',')
			r[6] = strings.Replace(r[6], "0", "O", 1)
			if !strings.Contains(r[6], "O") {
				r[6] += "O"
			}
			b = strings.Replace(b, good, line(r, ','), 1)
			k.Fix = &Fix{x.name, line(r, ','), good}
			k.unpay(c, e)
			k.Problems["money_unreadable"]++
		}
		if err := put(x.name, []byte(b)); err != nil {
			return nil, nil, err
		}
	}
	nt := &sheet{name: "notes.csv", holds: "notes", cols: strings.Split("Note ID=note.no|Claim #=claim.no|Date=note.date|By=note.author|Note=note.text", "|")}
	for i, x := range c.notes {
		nt.rows = append(nt.rows, []string{fmt.Sprint(i + 1), c.claims[x.claim].no, us(x.date), x.who, x.text})
	}
	k.learn(nt)
	tot["insurance"], tot["payment_entries"], tot["notes"] = len(ins.rows), len(c.entries), len(nt.rows)
	if err := put(nt.name, []byte(text(nt, ','))); err != nil {
		return nil, nil, err
	}
	if err := put("claims-sample.837", []byte(c.x837(min(400, len(c.claims))))); err != nil {
		return nil, nil, err
	}
	x835, told := c.x835(min(300, len(c.claims)))
	if err := put("payments-sample.835", []byte(x835)); err != nil {
		return nil, nil, err
	}
	if told[unread] {
		// The 835 still shows the payment whose amount the old list garbled.
		k.Problems["not_in_old_ledger"]++
	}
	k.Problems["not_in_old_ledger"]++ // one payment in the 835 that nobody posted
	return k, tot, put("charts-sample.xml", []byte(c.nemsis(min(200, len(c.trips)/10))))
}

func (c *company) byNo(no string) entry {
	for _, e := range c.entries {
		if e.no == no {
			return e
		}
	}
	panic("no entry " + no)
}

// lose takes a trip out of the key because its only row is broken.
func (k *Key) lose(trip string) {
	delete(k.Trips, trip)
	for _, x := range k.Claims {
		if x.Trip == trip {
			k.Problems["claim_without_trip"]++
		}
	}
	for n, x := range k.Claims {
		if x.Trip == trip {
			x.Trip = ""
			k.Claims[n] = x
		}
	}
}

// unpay takes a payment out of the key because its row can not be read. The claim
// then rightly shows up as not adding up.
func (k *Key) unpay(c *company, e entry) {
	no := e.lostFor
	if no == "" {
		x := c.claims[e.claim]
		no = x.no
		at := e.claim
		if x.copyOf >= 0 {
			at = x.copyOf
		}
		f := c.claims[at]
		y := k.Claims[f.no]
		if y.Balance == y.Old {
			k.Problems["does_not_add_up"]++
		}
		y.Balance += e.amount
		switch e.kind {
		case "adjustment":
			y.Adjusted -= e.amount
		case "write_off":
			y.WrittenOff -= e.amount
		default:
			y.Paid -= e.amount
		}
		k.Claims[f.no] = y
	} else {
		no = ""
		k.Problems["payment_without_claim"]--
	}
	for i, p := range k.Payments {
		if p == (KeyPayment{no, e.kind, e.amount}) {
			k.Payments = append(k.Payments[:i], k.Payments[i+1:]...)
			return
		}
	}
	panic("payment not in the key")
}

// workbook is the second style: one Excel file with a sheet for each kind, short
// headings, real dates and numbers, a cover page and a hidden sheet of codes.
func (c *company) workbook(in string) (*Key, map[string]any, error) {
	plant := map[string]int{}
	c.spoil(plant, false)
	k := c.key("b")
	k.Problems = plant
	tot := c.totals(true)
	pt := &sheet{name: "PtMaster", holds: "patients", types: "ttttdttttttttttt", cols: strings.Split("PATIENT_ID=patient.no|LNAME=patient.last_name|FNAME=patient.first_name|MNAME=patient.middle_name|BDATE=patient.birth_date|GENDER=patient.sex|PH1=patient.phone|ADDR1=patient.street|CTY=patient.city|ST=patient.state|ZIPCODE=patient.zip|PRI_INS_NAME=insurance.payer_name|PRI_POLICY=insurance.member_id|PRI_GRP=insurance.group_no|SEC_INS_NAME=insurance2.payer_name|SEC_POLICY=insurance2.member_id", "|")}
	for _, r := range c.recs {
		x := []cover{{}, {}}
		copy(x, r.ins)
		last := r.last
		if r.suf != "" {
			last += " " + r.suf
		}
		pt.rows = append(pt.rows, []string{r.no, strings.ToUpper(last), strings.ToUpper(r.first), r.mid, r.birth, r.sex, r.phone, r.street, r.city, "TX", r.zip, x[0].name, x[0].member, x[0].group, x[1].name, x[1].member})
	}
	ca := &sheet{name: "Calls", holds: "trips", types: "ttdtnttttttttttt", cols: strings.Split("CALL_NBR=trip.no|PATIENT_ID=patient.no|SVC_DT=trip.date|LOS=trip.level|LDD_MILES=trip.miles|FROM_FAC=trip.origin_name|FROM_ADDR=trip.origin_street|FROM_CTY=trip.origin_city|FROM_ST=trip.origin_state|FROM_ZIP=trip.origin_zip|TO_FAC=trip.dest_name|TO_ADDR=trip.dest_street|TO_CTY=trip.dest_city|TO_ST=trip.dest_state|TO_ZIP=trip.dest_zip|CALL_STAT=trip.status", "|")}
	st := map[string]string{"transported": "TRANSPORT", "refused": "REFUSAL", "cancelled": "CANCEL"}
	k.Words["trip.status"] = map[string]string{"TRANSPORT": "transported", "REFUSAL": "no_transport", "CANCEL": "cancelled"}
	for _, t := range c.trips {
		tx := "TX"
		if t.to.name == "" {
			tx = ""
		}
		ca.rows = append(ca.rows, []string{t.no, c.recs[t.rec].no, t.date, t.level, fmt.Sprintf("%.1f", float64(t.miles)/10), t.from.name, t.from.street, t.from.city, "TX", t.from.zip, t.to.name, t.to.street, t.to.city, tx, t.to.zip, st[t.status]})
	}
	iv := &sheet{name: "Invoices", holds: "claims", types: "tttttdmmmmt", cols: strings.Split("INV_NBR=claim.no|CALL_NBR=trip.no|INV_SEQ=claim.order|PAYOR=insurance.payer_name|PAYOR_CLASS=insurance.payer_kind|INV_DT=claim.billed_on|INV_AMT=claim.charge|AMT_PAID=claim.paid|ADJ_AMT=claim.adjusted|BAL_DUE=claim.balance|INV_STATUS=claim.status", "|")}
	kind := map[string]string{"medicare": "Medicare", "medicaid": "Medicaid", "medicare_advantage": "Medicare HMO", "commercial": "Commercial", "auto": "Auto", "workers_comp": "Work Comp", "self_pay": "Private Pay"}
	k.Words["insurance.payer_kind"] = map[string]string{"Medicare": "medicare", "Medicaid": "medicaid", "Medicare HMO": "medicare_advantage", "Commercial": "commercial", "Auto": "auto", "Work Comp": "workers_comp", "Private Pay": "self_pay"}
	words := map[string]string{"open": "OPEN", "closed": "PIF", "denied": "DENIED", "patient_owes": "PT BAL", "written_off": "BD"}
	k.Words["claim.status"] = map[string]string{"OPEN": "open", "PIF": "paid", "DENIED": "denied", "PT BAL": "patient_owes", "BD": "written_off"}
	for _, x := range c.claims {
		f := x
		if x.copyOf >= 0 {
			f = c.claims[x.copyOf]
		}
		iv.rows = append(iv.rows, []string{x.no, c.trips[x.trip].no, fmt.Sprint(x.order), x.cover.name, kind[x.cover.kind], x.billed, dollars(x.charge), dollars(f.paid), dollars(f.adjusted + f.off), dollars(x.balance), words[x.status]})
	}
	rc := &sheet{name: "Receipts", holds: "payments", types: "ttdtmtt", cols: strings.Split("RCPT_NBR=payment.no|INV_NBR=claim.no|POST_DT=payment.date|TYPE=payment.kind|AMT=payment.amount|PAYOR=payment.payer_name|REF_NBR=payment.check_no", "|")}
	typ := func(e entry) string {
		switch e.kind {
		case "payment":
			if e.by == "patient" {
				return "PT PMT"
			}
			return "INS PMT"
		case "adjustment":
			return "ALLOWANCE"
		case "write_off":
			return "BAD DEBT"
		case "refund":
			return "PT REFUND"
		}
		return "TAKE BACK"
	}
	k.Words["payment.kind"] = map[string]string{"PT PMT": "payment", "INS PMT": "payment", "ALLOWANCE": "adjustment", "BAD DEBT": "write_off", "PT REFUND": "refund", "TAKE BACK": "takeback"}
	for _, e := range c.entries {
		// This system shows refunds as positive amounts. The type says which way.
		n := e.amount
		if n < 0 {
			n = -n
		}
		rc.rows = append(rc.rows, []string{e.no, c.claims[e.claim].no, e.date, typ(e), dollars(n), e.payer, e.check})
	}
	k.Notes = 0
	for _, s := range []*sheet{pt, ca, iv, rc} {
		k.learn(s)
	}
	codes := &sheet{name: "Lookups", holds: "", types: "tt", cols: []string{"CODE=", "MEANING="}, rows: [][]string{{"PIF", "Paid in full"}, {"BD", "Bad debt"}}}
	k.learn(codes)
	k.Problems["no_headings"]++
	return k, tot, writeExcel(filepath.Join(in, "export.xlsx"), []*sheet{pt, ca, iv, rc}, codes)
}

// flat is the third style: one row for each trip with everything in it, no patient
// numbers, two agencies, day-first dates, and a list of receipts without numbers.
func (c *company) flat(in string) (*Key, map[string]any, error) {
	plant := map[string]int{}
	c.spoil(plant, false)
	k := c.key("c")
	k.Problems = plant
	k.Notes = 0
	tot := c.totals(false)
	// One claim for each trip, known by the trip's number. The next payer's copy is
	// not shown, and its money is in the same totals.
	first := map[int]claim{}
	old := k.Claims
	k.Claims = map[string]KeyClaim{}
	for _, x := range c.claims {
		if x.copyOf < 0 {
			first[x.trip] = x
			k.Claims[c.trips[x.trip].no] = old[x.no]
		}
	}
	tot["claims"] = len(k.Claims)
	k.Payments = nil
	dmy := func(d string) string {
		if d == "" {
			return ""
		}
		t, _ := time.Parse("2006-01-02", d)
		return t.Format("02/01/2006")
	}
	fl := &sheet{name: "all_trips.txt", holds: "trips", cols: strings.Split("Service Name=agency|Trip Number=trip.no|Date of Service=trip.date|Patient Name=patient.full_name|Date of Birth=patient.birth_date|Gender=patient.sex|Telephone=patient.phone|Home Address=patient.street|City=patient.city|State=patient.state|Postal Code=patient.zip|Primary Payer=insurance.payer_name|Primary Member ID=insurance.member_id|Secondary Payer=insurance2.payer_name|Secondary Member ID=insurance2.member_id|From=trip.origin_name|To=trip.dest_name|Mileage=trip.miles|Level=trip.level|Gross Charges=claim.charge|Insurance Payments=claim.payer_paid|Patient Payments=claim.patient_paid|Contractual Allowance=claim.adjusted|Write-offs=claim.written_off|Amount Due=claim.balance|Bill Status=claim.status|First Billed=claim.billed_on", "|")}
	k.Words["agency"] = map[string]string{}
	for _, a := range c.agencies {
		k.Words["agency"][a[1]] = a[0]
	}
	words := map[string]string{"open": "In process", "closed": "Complete", "denied": "Denied", "patient_owes": "Patient balance", "written_off": "Written off", "": "Not billed"}
	k.Words["claim.status"] = map[string]string{"In process": "open", "Complete": "closed", "Denied": "denied", "Patient balance": "patient_owes", "Written off": "written_off", "Not billed": "not_billed"}
	names := map[string]string{}
	for _, a := range c.agencies {
		names[a[0]] = a[1]
	}
	for i, t := range c.trips {
		r := c.recs[t.rec]
		x := []cover{{}, {}}
		copy(x, r.ins)
		full := strings.TrimSpace(r.last+" "+r.suf) + ", " + strings.TrimSpace(r.first+" "+r.mid)
		row := []string{names[t.agency], t.no, dmy(t.date), full, dmy(r.birth), map[string]string{"F": "Female", "M": "Male"}[r.sex], r.phone, r.street, r.city, "Texas", r.zip, x[0].name, x[0].member, x[1].name, x[1].member, t.from.name, t.to.name, fmt.Sprintf("%.1f", float64(t.miles)/10), t.level}
		if cl, ok := first[i]; ok {
			var ins, pat int64
			for _, e := range c.entries {
				_ = e
			}
			ins, pat = c.who(cl)
			row = append(row, "$"+commas(cl.charge), "$"+commas(ins), "$"+commas(pat), "$"+commas(cl.adjusted), "$"+commas(cl.off), "$"+commas(cl.balance), words[cl.status], dmy(cl.billed))
		} else {
			row = append(row, "", "", "", "", "", "", words[""], "")
		}
		fl.rows = append(fl.rows, row)
	}
	k.learn(fl)
	rc := &sheet{name: "receipts.txt", holds: "payments", cols: strings.Split("Trip Number=trip.no|Receipt Date=payment.date|Received From=payment.from|Amount Received=payment.amount|Reference=payment.check_no", "|")}
	k.Words["payment.from"] = map[string]string{"Insurance": "payer", "Patient": "patient"}
	for _, e := range c.entries {
		if e.kind == "adjustment" || e.kind == "write_off" {
			continue
		}
		trip := c.trips[c.claims[e.claim].trip].no
		rc.rows = append(rc.rows, []string{trip, dmy(e.date), map[string]string{"payer": "Insurance", "patient": "Patient"}[e.by], "$" + commas(e.amount), e.check})
		k.Payments = append(k.Payments, KeyPayment{trip, "payment", e.amount})
	}
	k.learn(rc)
	for no, x := range k.Claims { // totals carried over
		if x.Adjusted != 0 {
			k.Payments = append(k.Payments, KeyPayment{no, "adjustment", x.Adjusted})
		}
		if x.WrittenOff != 0 {
			k.Payments = append(k.Payments, KeyPayment{no, "write_off", x.WrittenOff})
		}
	}
	// The key knows people by the trips they took, since there are no numbers.
	k.Patients = map[string]KeyPatient{}
	for _, t := range c.trips {
		r := c.recs[t.rec]
		k.Patients[t.no] = KeyPatient{r.n, r.last, r.first, r.birth}
	}
	k.Certain, k.Ask, k.Never = nil, nil, nil
	if err := os.WriteFile(filepath.Join(in, fl.name), []byte(text(fl, '\t')), 0o644); err != nil {
		return nil, nil, err
	}
	return k, tot, os.WriteFile(filepath.Join(in, rc.name), []byte(text(rc, '\t')), 0o644)
}

// who splits what was paid on a trip between insurance and patient.
func (c *company) who(cl claim) (ins, pat int64) {
	add := func(es []int) {
		for _, i := range es {
			switch e := c.entries[i]; {
			case e.kind == "adjustment" || e.kind == "write_off":
			case e.by == "patient":
				pat += e.amount
			default:
				ins += e.amount
			}
		}
	}
	add(cl.entries)
	for i := range c.claims {
		if c.claims[i].trip == cl.trip && c.claims[i].copyOf >= 0 {
			add(c.claims[i].entries)
		}
		if c.claims[i].trip > cl.trip {
			break
		}
	}
	return ins, pat
}

func esc(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func colName(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('A'+(i-1)%26)) + s
	}
	return s
}

func writeExcel(path string, sheets []*sheet, hidden *sheet) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	z := zip.NewWriter(f)
	w := func(n, s string) {
		x, _ := z.Create(n)
		x.Write([]byte(s))
	}
	const head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	const ns = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`
	w("_rels/.rels", head+`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	var wb, rel strings.Builder
	shared := map[string]int{}
	var list []string
	str := func(s string) int {
		if i, ok := shared[s]; ok {
			return i
		}
		shared[s] = len(list)
		list = append(list, s)
		return len(list) - 1
	}
	all := append([]*sheet{{name: "Read me"}}, sheets...)
	all = append(all, hidden)
	for i, s := range all {
		st := ""
		if s == hidden {
			st = ` state="hidden"`
		}
		fmt.Fprintf(&wb, `<sheet name="%s" sheetId="%d"%s r:id="rId%d"/>`, esc(s.name), i+1, st, i+1)
		fmt.Fprintf(&rel, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
		x, _ := z.Create(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1))
		var b strings.Builder
		b.WriteString(head + `<worksheet ` + ns + `><sheetData>`)
		if s.name == "Read me" {
			fmt.Fprintf(&b, `<row r="2"><c r="B2" t="s"><v>%d</v></c></row>`, str("Data export. Do not change."))
		} else {
			b.WriteString(`<row r="1">`)
			for j, h := range s.heads() {
				fmt.Fprintf(&b, `<c r="%s1" t="s"><v>%d</v></c>`, colName(j), str(h))
			}
			b.WriteString(`</row>`)
			for r, row := range s.rows {
				fmt.Fprintf(&b, `<row r="%d">`, r+2)
				for j, v := range row {
					if v == "" {
						continue
					}
					ref := fmt.Sprintf("%s%d", colName(j), r+2)
					switch s.types[j] {
					case 'm', 'n':
						fmt.Fprintf(&b, `<c r="%s" s="2"><v>%s</v></c>`, ref, v)
					case 'd':
						t, _ := time.Parse("2006-01-02", v)
						fmt.Fprintf(&b, `<c r="%s" s="1"><v>%d</v></c>`, ref, int(t.Sub(time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)).Hours()/24))
					default:
						fmt.Fprintf(&b, `<c r="%s" t="s"><v>%d</v></c>`, ref, str(v))
					}
				}
				b.WriteString(`</row>`)
			}
		}
		b.WriteString(`</sheetData></worksheet>`)
		x.Write([]byte(b.String()))
	}
	n := len(all)
	types := `<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/><Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>`
	for i := range all {
		types += fmt.Sprintf(`<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i+1)
	}
	w("[Content_Types].xml", head+`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`+types+`</Types>`)
	fmt.Fprintf(&rel, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/><Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, n+1, n+2)
	w("xl/workbook.xml", head+`<workbook `+ns+` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`+wb.String()+`</sheets></workbook>`)
	w("xl/_rels/workbook.xml.rels", head+`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+rel.String()+`</Relationships>`)
	w("xl/styles.xml", head+`<styleSheet `+ns+`><numFmts count="1"><numFmt numFmtId="164" formatCode="#,##0.00"/></numFmts><fonts count="1"><font/></fonts><fills count="1"><fill><patternFill patternType="none"/></fill></fills><borders count="1"><border><left/><right/><top/><bottom/></border></borders><cellStyleXfs count="1"><xf/></cellStyleXfs><cellXfs count="3"><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/></cellXfs></styleSheet>`)
	var ss strings.Builder
	fmt.Fprintf(&ss, `%s<sst %s count="%d" uniqueCount="%d">`, head, ns, len(list), len(list))
	for _, s := range list {
		ss.WriteString(`<si><t xml:space="preserve">` + esc(s) + `</t></si>`)
	}
	ss.WriteString(`</sst>`)
	w("xl/sharedStrings.xml", ss.String())
	return z.Close()
}
