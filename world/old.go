package world

import (
	"fmt"
	"sort"
	"strings"
)

// OldBooks is what one agency's former billing program hands over when it is
// asked for "everything": seven reports, each with a title above and a total
// below, headings of its own, and its own words for things.
type OldBooks struct {
	Files  map[string]string
	Totals M // the program's own totals

	Holds   map[string]string            // what each report holds
	Columns map[string]map[string]string // what each heading means; empty when nothing here has a place for it
	Words   map[string]map[string]string // what its own words mean

	Claims map[string]*OldClaim // by invoice
	People map[string]string    // customer number to the real person
	Alike  map[string]bool      // pairs "low|high" of customer numbers that are one person
	Proven map[string]bool      // those of them with the same name, birth date and member number
	Trips  map[string]*Trip     // by call number
	Secret []string             // Social Security numbers, which must not be kept
}

// OldClaim is one invoice as it really stands.
type OldClaim struct {
	Trip                                             *Trip
	Charge, Payers, Patient, Adjusted, Written, Owed int64
	Entries                                          int
	Customer, Status                                 string
}

// us writes a date the way American programs do.
func us(day string) string {
	if day == "" {
		return ""
	}
	return fmt.Sprintf("%d/%d/%s", number(day[5:7]), number(day[8:10]), day[2:4])
}

// money writes an amount with commas, and one below zero in brackets.
func bracketed(cents int64) string {
	n := max(cents, -cents)
	s := fmt.Sprint(n / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	s = fmt.Sprintf("%s.%02d", s, n%100)
	if cents < 0 {
		return "(" + s + ")"
	}
	return s
}

type report struct {
	title string
	heads []string
	rows  [][]string
	foot  []string
}

func (r *report) add(v ...string) { r.rows = append(r.rows, v) }

func (r *report) csv(agency, asOf string) string {
	var b strings.Builder
	line := func(v []string) {
		for i, x := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			if strings.ContainsAny(x, "\",\n") {
				x = `"` + strings.ReplaceAll(x, `"`, `""`) + `"`
			}
			b.WriteString(x)
		}
		b.WriteString("\r\n")
	}
	line([]string{agency + " - " + r.title})
	line([]string{"Run " + us(asOf) + " 7:42 AM"})
	line(nil)
	line(r.heads)
	for _, x := range r.rows {
		line(x)
	}
	if r.foot != nil {
		line(r.foot)
	}
	return b.String()
}

// Old makes the former program's reports for one agency's year.
func (w *World) Old(agency string) *OldBooks {
	a, asOf := w.Agency(agency), fmt.Sprintf("%d-12-31", w.Year)
	o := &OldBooks{Files: map[string]string{}, Claims: map[string]*OldClaim{}, People: map[string]string{}, Alike: map[string]bool{}, Proven: map[string]bool{}, Trips: map[string]*Trip{},
		Holds: map[string]string{"Customers.csv": "patients", "Cust_Carriers.csv": "insurance", "Calls.csv": "trips", "Invoices.csv": "claims", "Invoice_Items.csv": "lines", "Receipts_Adj.csv": "payments", "Cust_Comments.csv": "notes"},
		Columns: map[string]map[string]string{
			"Customers.csv":     {"Cust ID": "patient.no", "Cust Last": "patient.last_name", "Cust First": "patient.first_name", "M.I.": "patient.middle_name", "D.O.B.": "patient.birth_date", "Gender": "patient.sex", "Soc Sec": "", "Street Addr": "patient.street", "City": "patient.city", "ST": "patient.state", "Postal Code": "patient.zip", "Home Ph": "patient.phone", "Expired On": "patient.death_date", "Added": ""},
			"Cust_Carriers.csv": {"Cust ID": "patient.no", "Rank": "insurance.order", "Carrier Name": "insurance.payer_name", "Carrier Class": "insurance.payer_kind", "Subscriber ID": "insurance.member_id", "Grp #": "insurance.group_no", "Verified": ""},
			"Calls.csv":         {"Call No": "trip.no", "Cust ID": "patient.no", "Call Date": "trip.date", "Tone Out": "", "PU Location": "trip.origin_name", "PU Address": "trip.origin_street", "PU City": "trip.origin_city", "PU Postal": "trip.origin_zip", "Drop Location": "trip.dest_name", "Drop Address": "trip.dest_street", "Ldd Mi": "trip.miles", "LOS": "trip.level", "Result": "trip.status"},
			"Invoices.csv":      {"Inv No": "claim.no", "Call No": "trip.no", "Cust ID": "patient.no", "Bill Carrier": "insurance.payer_name", "Inv Date": "claim.billed_on", "Inv Amt": "claim.charge", "Inv Status": "claim.status", "Open Amt": "claim.balance"},
			"Invoice_Items.csv": {"Inv No": "claim.no", "Itm": "line.no", "HCPC": "line.code", "Mods": "line.modifiers", "Qty": "line.units", "Ext Price": "line.charge"},
			"Receipts_Adj.csv":  {"Rcpt No": "payment.no", "Inv No": "claim.no", "Posted": "payment.date", "Trans": "payment.kind", "From Whom": "payment.from", "Carrier Name": "payment.payer_name", "Check / EFT": "payment.check_no", "Amount": "payment.amount", "Remark": "payment.reason"},
			"Cust_Comments.csv": {"Cust ID": "patient.no", "Inv No": "claim.no", "When": "note.date", "Who": "note.author", "Comment": "note.text"},
		},
		Words: map[string]map[string]string{
			"payment.kind":         {"INS RCPT": "payment", "PVT RCPT": "payment", "DISALLOW": "adjustment", "UNCOLL": "write_off", "RFND": "refund", "RESP XFER": "no_money"},
			"payment.from":         {"CARRIER": "payer", "CUSTOMER": "patient", "OFFICE": "other"},
			"claim.status":         {"INS": "open", "PVT": "patient_owes", "ZERO": "closed", "UNCOLL": "written_off"},
			"trip.status":          {"HAULED": "transported", "DRY RUN": "no_transport", "SCRUBBED": "cancelled"},
			"insurance.payer_kind": {"M": "medicare", "MC-HMO": "medicare_advantage", "X": "medicaid", "GRP": "commercial", "GAP": "supplement", "CAR": "auto", "IND": "workers_comp"},
		}}
	cust := &report{title: "Customer Listing", heads: strings.Split("Cust ID|Cust Last|Cust First|M.I.|D.O.B.|Gender|Soc Sec|Street Addr|City|ST|Postal Code|Home Ph|Expired On|Added", "|")}
	carr := &report{title: "Customer Carriers", heads: strings.Split("Cust ID|Rank|Carrier Name|Carrier Class|Subscriber ID|Grp #|Verified", "|")}
	calls := &report{title: "Call Log", heads: strings.Split("Call No|Cust ID|Call Date|Tone Out|PU Location|PU Address|PU City|PU Postal|Drop Location|Drop Address|Ldd Mi|LOS|Result", "|")}
	invs := &report{title: "Invoice Register", heads: strings.Split("Inv No|Call No|Cust ID|Bill Carrier|Inv Date|Inv Amt|Inv Status|Open Amt", "|")}
	items := &report{title: "Invoice Items", heads: strings.Split("Inv No|Itm|HCPC|Mods|Qty|Ext Price", "|")}
	cash := &report{title: "Receipts and Adjustments", heads: strings.Split("Rcpt No|Inv No|Posted|Trans|From Whom|Carrier Name|Check / EFT|Amount|Remark", "|")}
	talk := &report{title: "Customer Comments", heads: strings.Split("Cust ID|Inv No|When|Who|Comment", "|")}
	class := map[string]string{"medicare": "M", "medicare_advantage": "MC-HMO", "texas_medicaid": "X", "medicaid_plan": "X", "commercial": "GRP", "medicare_supplement": "GAP", "auto_no_fault": "CAR", "workers_comp": "IND"}

	people := map[*Patient][]string{} // each person's customer numbers
	next, insured := 20417, 0
	died := map[*Patient]string{}
	for _, t := range w.Of(agency) {
		if t.DiedBeforeLoading || t.DiedAfterLoading {
			died[t.Patient] = t.Date
		}
	}
	enter := func(real string, last, first, middle, birth string, p *Patient, covers []Cover, ssn string) string {
		next += 3
		id := fmt.Sprint(next)
		o.People[id] = real
		d := Roll(w.Seed, "customer", id)
		cust.add(id, strings.ToUpper(last), strings.ToUpper(first), middle, us4(birth), p.Sex, ssn, strings.ToUpper(p.Street), strings.ToUpper(p.Town.city), "TX", p.Town.zip, "713-555-0"+d.digits(3), us(died[p]), us(AddDays(asOf, -d.Between(200, 2200))))
		for i, c := range covers {
			insured++
			group := c.Group
			carr.add(id, fmt.Sprint(i+1), strings.ToUpper(c.Payer.Name), class[c.Payer.Kind], c.Member, group, us(AddDays(asOf, -d.Between(5, 300))))
		}
		return id
	}
	pair := func(x, y string, proven bool) {
		o.Alike[min(x, y)+"|"+max(x, y)] = true
		if proven {
			o.Proven[min(x, y)+"|"+max(x, y)] = true
		}
	}
	for _, t := range w.Of(agency) {
		p := t.Patient
		if len(people[p]) > 0 || t.CopyOf != nil {
			continue
		}
		d := Roll(w.Seed, "old customer", p.PatientID)
		ssn := ""
		if d.Chance(6000) {
			ssn = fmt.Sprintf("9%s-%s-%s", d.digits(2), d.digits(2), d.digits(4)) // numbers that start with 9 are never given out
			o.Secret = append(o.Secret, ssn, strings.ReplaceAll(ssn, "-", ""))
		}
		id := enter(p.PatientID, p.Last, p.First, p.Middle, p.Birth, p, p.Covers, ssn)
		people[p] = []string{id}
		switch x := d.N(1000); {
		case x < 15 && len(p.Covers) > 0: // typed in again, all the same
			again := enter(p.PatientID, p.Last, p.First, p.Middle, p.Birth, p, p.Covers, "")
			people[p] = append(people[p], again)
			pair(id, again, true)
		case x < 25 && len(p.Covers) > 0: // typed in again, with two letters swapped
			if wrong := swapLetters(p.Last); wrong != p.Last {
				again := enter(p.PatientID, wrong, p.First, "", p.Birth, p, p.Covers, "")
				people[p] = append(people[p], again)
				pair(id, again, false)
			}
		case x < 32: // typed in again without any insurance
			again := enter(p.PatientID, p.Last, p.First, "", p.Birth, p, nil, "")
			people[p] = append(people[p], again)
			pair(id, again, false)
		case x < 44 && p.Guardian != "": // a twin, on the same family plan
			enter(p.PatientID+" twin", p.Last, map[bool]string{true: "Maribel", false: "Dolores"}[p.First != "Maribel"], p.Middle, p.Birth, p, p.Covers, "")
		case x < 56: // a parent or child of the same name in the same house
			birth := fmt.Sprintf("%d%s", number(p.Birth[:4])-24, p.Birth[4:])
			enter(p.PatientID+" parent", p.Last, p.First, p.Middle, birth, p, nil, "")
		}
	}

	var sums OldClaim
	inv, rcpt, open := 88100, 500200, 0
	seen := 0
	for _, t := range w.Of(agency) {
		if t.CopyOf != nil {
			continue
		}
		seen++
		ids := people[t.Patient]
		id := ids[seen%len(ids)]
		call := t.TripID
		o.Trips[call] = t
		result := "HAULED"
		dest, daddr, mi := "", "", ""
		if t.Kind == Refusal {
			result = "DRY RUN"
		} else if t.Kind == Cancelled {
			result = "SCRUBBED"
		} else {
			dest, daddr, mi = strings.ToUpper(t.Dest.Name), strings.ToUpper(t.Dest.Street), fmt.Sprintf("%d.%d", t.Miles/10, t.Miles%10)
			if t.DiedBeforeLoading {
				result, mi = "DRY RUN", ""
			}
		}
		level := map[string]string{"A0428": "BLS", "A0429": "BLS-E", "A0426": "ALS", "A0427": "ALS-E", "A0433": "ALS2", "A0434": "SCT"}[t.Code]
		calls.add(call, id, us(t.Date), clock(t.Minute), strings.ToUpper(t.Origin.Name), strings.ToUpper(t.Origin.Street), strings.ToUpper(t.Origin.Town.city), t.Origin.Town.zip, dest, daddr, mi, level, result)
		if !t.transported() || !t.Key.Payable || AddDays(t.ChartDone, 2) > asOf {
			continue
		}
		d := Roll(w.Seed, "old invoice", t.TripID)
		inv++
		no := fmt.Sprintf("INV%06d", inv)
		c := &OldClaim{Trip: t}
		o.Claims[no] = c
		for i, l := range t.Billed() {
			c.Charge += l.Charge
			items.add(no, fmt.Sprint(i+1), l.Code, strings.Join(l.Mods, " "), fmt.Sprintf("%d.%d", l.Tenths/10, l.Tenths%10), bracketed(l.Charge))
		}
		post := func(day, kind, from, payer, check string, cents int64, remark string) {
			rcpt++
			c.Entries++
			cash.add(fmt.Sprint(rcpt), no, us(day), kind, from, strings.ToUpper(payer), check, bracketed(cents), remark)
		}
		day, status, carrier := AddDays(t.ChartDone, 2), "INS", "SELF"
		billed := day
		if len(t.Covers) == 0 {
			status = "PVT"
		}
		var before int64
		for i, x := range w.Answers(t) {
			pay := t.Covers[i].Payer
			carrier = strings.ToUpper(pay.Name)
			day = AddDays(day, d.Between(18, 45))
			if day > asOf {
				status = "INS"
				break
			}
			share := x.Deductible + x.Coinsurance + x.Copay
			check := "EFT" + d.digits(8)
			if x.Paid > 0 {
				c.Payers += x.Paid
				post(day, "INS RCPT", "CARRIER", pay.Name, check, x.Paid, "")
			}
			if i == 0 || before-x.Paid-share > 0 {
				off := c.Charge - c.Payers - c.Adjusted - share
				if off > 0 {
					c.Adjusted += off
					post(day, "DISALLOW", "CARRIER", pay.Name, check, off, "CO45 OVER ALLOWABLE")
				}
			}
			before = share
			if share > 0 {
				post(day, "RESP XFER", "OFFICE", "", "", share, "MOVED TO NEXT PARTY") // shows an amount, and no money moves
			}
			status = "PVT"
			if d.Chance(60) && x.Paid > 2000 { // paid twice and sent back
				post(min(AddDays(day, 5), asOf), "INS RCPT", "CARRIER", pay.Name, "EFT"+d.digits(8), x.Paid, "DUP PMT")
				post(min(AddDays(day, 19), asOf), "RFND", "CARRIER", pay.Name, "CK"+d.digits(5), -x.Paid, "DUP PMT RETURNED")
			}
		}
		left := func() int64 { return c.Charge - c.Payers - c.Patient - c.Adjusted - c.Written }
		if status == "PVT" && left() > 0 {
			switch late := AddDays(day, d.Between(20, 100)); {
			case t.Key.Protected && day <= asOf: // the law forbids sending a bill
				n := left()
				c.Adjusted += n
				post(day, "DISALLOW", "OFFICE", "", "", n, "MEDICAID - DO NOT BILL")
			case t.pays && late <= asOf:
				n := left()
				if n > 20000 && d.Chance(3000) { // in two parts
					c.Patient += n / 2
					post(late, "PVT RCPT", "CUSTOMER", "", "CC", n/2, "PLAN 1 OF 2")
					n -= n / 2
				}
				c.Patient += n
				post(late, "PVT RCPT", "CUSTOMER", "", "CC", n, "")
			case AddDays(day, 180) <= asOf:
				n := left()
				c.Written += n
				post(AddDays(day, 180), "UNCOLL", "OFFICE", "", "", n, "NO RESPONSE TO 4 STMTS")
				status = "UNCOLL"
			}
		}
		c.Owed, c.Customer = left(), id
		if c.Owed == 0 && status != "UNCOLL" {
			status = "ZERO"
		}
		c.Status = status
		if c.Owed != 0 {
			open++
		}
		invs.add(no, call, id, carrier, us(billed), bracketed(c.Charge), status, bracketed(c.Owed))
		sums.Charge, sums.Payers, sums.Patient, sums.Adjusted, sums.Written, sums.Owed = sums.Charge+c.Charge, sums.Payers+c.Payers, sums.Patient+c.Patient, sums.Adjusted+c.Adjusted, sums.Written+c.Written, sums.Owed+c.Owed
		if d.Chance(900) {
			said := min(AddDays(billed, d.Between(1, 60)), asOf)
			talk.add(id, no, us(said), pick(d, []string{"JPR", "DOT", "MEG"}), pick(d, []string{"Called carrier, claim in process", "Cust says moved, new addr on file", "Daughter called about bill, sent copy", "Left msg, no answer"}))
		}
	}
	sort.SliceStable(cash.rows, func(i, j int) bool { return cash.rows[i][1] < cash.rows[j][1] })
	invs.foot = []string{"Totals", "", "", "", "", bracketed(sums.Charge), "", bracketed(sums.Owed)}
	for name, r := range map[string]*report{"Customers.csv": cust, "Cust_Carriers.csv": carr, "Calls.csv": calls, "Invoices.csv": invs, "Invoice_Items.csv": items, "Receipts_Adj.csv": cash, "Cust_Comments.csv": talk} {
		o.Files[name] = r.csv(strings.ToUpper(a.Name), asOf)
	}
	o.Totals = M{"as_of": asOf, "patients": len(cust.rows), "insurance": insured, "trips": len(calls.rows), "claims": len(invs.rows), "open_claims": open, "payment_entries": len(cash.rows), "notes": len(talk.rows),
		"charge_cents": sums.Charge, "paid_cents": sums.Payers + sums.Patient, "adjusted_cents": sums.Adjusted, "written_off_cents": sums.Written, "balance_cents": sums.Owed}
	return o
}

// us4 is a date with four digits for the year, as birth dates are written.
func us4(day string) string {
	return fmt.Sprintf("%d/%d/%s", number(day[5:7]), number(day[8:10]), day[:4])
}
