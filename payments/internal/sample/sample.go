package sample

import (
	"fmt"
	"strings"
	"time"

	"loadedmile/demo/payments"
)

const AsOf = "2026-12-30"

// Expect is the known answer for one file and the claims in it.
type Expect struct {
	Scenario      string        `json:"scenario"`
	FileName      string        `json:"file_name"`
	Broken        bool          `json:"broken"`
	FileStatus    string        `json:"file_status"`
	PaymentStatus []string      `json:"payment_status"` // one for each payment in the file
	PostedCents   int64         `json:"posted_cents"`   // money this file is responsible for
	HeldCents     int64         `json:"held_cents"`
	Claims        []ExpectClaim `json:"claims"`
}

// ExpectClaim is what should be true of a claim after every file is posted.
type ExpectClaim struct {
	ClaimID        string           `json:"claim_id"`
	PayerPaidCents int64            `json:"payer_paid_cents"`
	StatementCents int64            `json:"statement_cents"` // 0: the patient must not be billed
	NextPayer      string           `json:"next_payer,omitempty"`
	Cause          string           `json:"cause,omitempty"`
	Action         string           `json:"action,omitempty"`
	ShortCents     int64            `json:"short_cents,omitempty"`
	RefundTo       string           `json:"refund_to,omitempty"`
	RefundCents    int64            `json:"refund_cents,omitempty"`
	TakebackCents  int64            `json:"takeback_cents,omitempty"`
	TripPaid       map[string]int64 `json:"trip_paid_cents,omitempty"`
}

var charge = map[string]int64{"A0428": 87500, "A0429": 115000, "A0426": 110000, "A0427": 165000, "A0433": 195000, "A0434": 230000}
var medicare = map[string]int64{"A0428": 28883, "A0426": 34659, "A0429": 46213, "A0427": 54877, "A0433": 79428, "A0434": 93869, "A0425": 933}
var medicaid = map[string]int64{"A0425": 778, "A0426": 27364, "A0427": 43326, "A0428": 22803, "A0429": 36485, "A0433": 62708, "A0434": 74110}

type payer struct{ name, id string }

var payers = map[string]payer{
	"MCR": {"SAMPLE MEDICARE PART B", "1900000001"}, "ADV": {"GULFSTAR ADVANTAGE", "1900000002"}, "MCD": {"SAMPLE STATE MEDICAID", "1900000003"},
	"COM": {"MERIDIAN HEALTH PLAN", "1900000004"}, "SUP": {"CORAL SUPPLEMENT PLAN", "1900000005"},
}
var npi = map[string]string{"BAY": "1999999901", "CFA": "1999999902", "NLM": "1999999903"}
var agencies = []string{"BAY", "CFA", "NLM"}
var lasts = strings.Fields("ALDERMAN BRIGHTWELL CASTELLOW DUNMORE EASTERLING FAIRBANK GOODWATER HOLLOWAY IRONS JESSUP KETTLE LARKSPUR MARLOWE NETTLES OAKHURST PEMBERLY QUILLEN RAVENEL STOCKARD TILLERY")
var firsts = strings.Fields("ADA BRAM CORA DELL ENID FORD GWEN HAL INEZ JUDE KIT LENA MILO NELL OTIS PEARL")

// amount is one priced line: what the payer allows and how it splits.
type amount struct{ charge, allowed, share, seq, paid int64 }

func (a amount) cas(shareReason string) []cas {
	out := []cas{{"CO", "45", a.charge - a.allowed}}
	if a.seq > 0 {
		out = append(out, cas{"CO", "253", a.seq})
	}
	if a.share > 0 {
		out = append(out, cas{"PR", shareReason, a.share})
	}
	return out
}

func half(n, d int64) int64 { return (2*n + d) / (2 * d) } // rounds half up

func priceLine(pay string, charge, allowed int64) amount {
	a := amount{charge: charge, allowed: min(allowed, charge)}
	switch pay {
	case "MCR":
		a.share = half(a.allowed, 5)
		a.seq = half((a.allowed-a.share)*2, 100)
	case "ADV", "COM":
		a.share = half(a.allowed, 5)
	}
	a.paid = a.allowed - a.share - a.seq
	return a
}

type ride struct {
	claim, trip, patient, agency, pay string
	last, first, member, date         string
	code, mods                        string
	miles                             int64 // tenths
	base, mile                        amount
	t                                 *payments.Trip
}

func (r *ride) paid() int64   { return r.base.paid + r.mile.paid }
func (r *ride) share() int64  { return r.base.share + r.mile.share }
func (r *ride) charge() int64 { return r.base.charge + r.mile.charge }

type builder struct {
	in    payments.Input
	want  []Expect
	n     int // rides made
	files int
	k     int // which copy of the scenario
	opts  []func()
}

func day(s string, n int) string {
	d, _ := time.Parse("2006-01-02", s)
	return d.AddDate(0, 0, n).Format("2006-01-02")
}

func (b *builder) patient(protect ...string) *payments.Patient {
	n := len(b.in.Patients)
	p := payments.Patient{PatientID: fmt.Sprintf("P%04d", n+1), LastName: lasts[n%len(lasts)], FirstName: firsts[(n/3)%len(firsts)], BirthDate: fmt.Sprintf("%d-%02d-%02d", 1938+n%20, 1+n%12, 1+n%28), CoverageCheckedOn: AsOf}
	for _, x := range protect {
		p.Protections = append(p.Protections, payments.Protection{Kind: x, From: "2026-01-01"})
	}
	b.in.Patients = append(b.in.Patients, p)
	return &b.in.Patients[n]
}

// ride makes a trip and its claim. from and to are modifier letters.
func (b *builder) ride(p payments.Patient, pay, code, from, to string, second ...string) *ride {
	b.n++
	n := b.n
	r := &ride{claim: fmt.Sprintf("LM%05d", n), trip: fmt.Sprintf("T%05d", n), patient: p.PatientID, agency: agencies[b.k%3], pay: pay, last: p.LastName, first: p.FirstName,
		member: fmt.Sprintf("%s%06dA", pay, 1000+n), date: day("2026-10-20", b.k*3), code: code, mods: from + to, miles: int64(31 + (n*37)%190)}
	rate := func(c string) int64 {
		switch pay {
		case "MCD":
			return medicaid[c]
		case "COM":
			return 0
		}
		return medicare[c]
	}
	mc := half(2200*r.miles, 10)
	ba, ma := rate(code), half(rate("A0425")*r.miles, 10)
	if pay == "COM" {
		ba, ma = half(charge[code]*62, 100), half(mc*62, 100)
	}
	if code == "A0428" && strings.ContainsAny(from+to, "GJ") && pay == "MCR" {
		ba, ma = half(ba*77, 100), half(ma*77, 100)
	}
	r.base, r.mile = priceLine(pay, charge[code], ba), priceLine(pay, mc, ma)
	em := code == "A0427" || code == "A0429" || code == "A0433"
	doc := func(kind string) payments.Document {
		return payments.Document{DocumentID: fmt.Sprintf("D%05d-%s", n, kind), Kind: kind, Date: r.date}
	}
	run := doc("run_report")
	run.LevelCode, run.Facts = code, []string{"Patient moved by stretcher and monitored on the way"}
	b.in.Trips = append(b.in.Trips, payments.Trip{TripID: r.trip, AgencyID: r.agency, PatientID: p.PatientID, ServiceDate: r.date, OriginType: from, DestinationType: to, PickupZip: "77034", LoadedMilesTenth: r.miles, Emergency: em, Documents: []payments.Document{run}})
	r.t = &b.in.Trips[len(b.in.Trips)-1]
	c := payments.Claim{ClaimID: r.claim, AgencyID: r.agency, PatientID: p.PatientID, PickupZip: "77034", Coverages: []payments.Coverage{{PayerID: pay, MemberID: r.member, SubmittedOn: day(r.date, 2)}},
		Lines: []payments.ClaimLine{{LineID: "1", TripID: r.trip, Code: code, Modifiers: []string{r.mods}, UnitsTenths: 10, UnitChargeCents: charge[code], ChargeCents: charge[code]}, {LineID: "2", TripID: r.trip, Code: "A0425", Modifiers: []string{r.mods}, UnitsTenths: r.miles, UnitChargeCents: 2200, ChargeCents: mc}}}
	for _, s := range second {
		c.Coverages = append(c.Coverages, payments.Coverage{PayerID: s, MemberID: fmt.Sprintf("%s%06dB", s, 1000+n)})
	}
	b.in.Claims = append(b.in.Claims, c)
	return r
}

func (b *builder) claimOf(r *ride) *payments.Claim {
	for i := range b.in.Claims {
		if b.in.Claims[i].ClaimID == r.claim {
			return &b.in.Claims[i]
		}
	}
	return nil
}

func (b *builder) doc(r *ride, d payments.Document) {
	for i := range b.in.Trips {
		if t := &b.in.Trips[i]; t.TripID == r.trip {
			d.DocumentID = fmt.Sprintf("D%s-%s-%d", r.trip[1:], d.Kind, len(t.Documents))
			if d.Date == "" {
				d.Date = r.date
			}
			t.Documents = append(t.Documents, d)
		}
	}
}

func (r *ride) no() string { return "ICN" + r.claim[2:] + "001" }

// clean is the payer's normal answer to a ride.
func (r *ride) clean() clp {
	return clp{id: r.claim, status: "1", payerNo: r.no(), charge: r.charge(), paid: r.paid(), last: r.last, first: r.first, member: r.member, date: r.date,
		lines: []svc{{code: r.code, mods: r.mods, charge: r.base.charge, paid: r.base.paid, control: "1", adj: r.base.cas("2")}, {code: "A0425", mods: r.mods, charge: r.mile.charge, paid: r.mile.paid, control: "2", adj: r.mile.cas("2")}}}
}

// refuse is a full denial with one group and reason.
func (r *ride) refuse(group, reason string, remarks ...string) clp {
	c := r.clean()
	c.status, c.paid = "4", 0
	for i := range c.lines {
		c.lines[i].paid, c.lines[i].adj, c.lines[i].remarks = 0, []cas{{group, reason, c.lines[i].charge}}, remarks
	}
	return c
}

// undo is the reversal of an answer.
func undo(c clp) clp {
	c.status, c.charge, c.paid = "22", -c.charge, -c.paid
	lines := append([]svc{}, c.lines...)
	for i := range lines {
		l := &lines[i]
		l.charge, l.paid = -l.charge, -l.paid
		adj := append([]cas{}, l.adj...)
		for k := range adj {
			adj[k].cents = -adj[k].cents
		}
		l.adj = adj
	}
	c.lines = lines
	return c
}

func (b *builder) remit(agency, pay string, claims ...clp) remit {
	return remit{payerName: payers[pay].name, payerID: payers[pay].id, payeeNPI: npi[agency], date: day("2026-11-20", b.k*2), trace: fmt.Sprintf("TR%06d", b.files+1), claims: claims}
}

func (b *builder) deposit(agency, pay string, r remit, extra int64) {
	if r.total() > 0 {
		b.in.Deposits = append(b.in.Deposits, payments.Deposit{DepositID: fmt.Sprintf("DEP%04d", len(b.in.Deposits)+1), AgencyID: agency, PayerID: pay, Date: day(r.date, 1), AmountCents: r.total() + extra, Trace: r.trace})
	}
}

func (b *builder) put(name, content string, x Expect) string {
	b.files++
	x.Scenario, x.FileName = name, fmt.Sprintf("%03d-%s.835", b.files, name)
	b.in.PaymentFiles = append(b.in.PaymentFiles, payments.PaymentFile{FileName: x.FileName, Content: content})
	b.want = append(b.want, x)
	return x.FileName
}

func Build() (payments.Input, []Expect) {
	b := &builder{in: payments.Input{AsOf: AsOf, Approvers: []payments.Approver{
		{Person: "D. Biller", May: []string{"appeal", "refund", "write_off"}},
		{Person: "R. Clerk", May: []string{"appeal"}},
	}}}
	b.in.Trips = make([]payments.Trip, 0, 4000)
	b.in.Claims = make([]payments.Claim, 0, 4000)
	for _, a := range agencies {
		b.in.Agencies = append(b.in.Agencies, payments.Agency{AgencyID: a, Name: map[string]string{"BAY": "Bayline EMS (sample)", "CFA": "Coastal Field Ambulance (sample)", "NLM": "Northline Medical Transport (sample)"}[a], PayeeIDs: []string{npi[a]}, ChargesCents: charge})
	}
	from := "2026-01-01"
	add := func(id, name, kind string, pay, appeal, filing, fix int, replace bool, k payments.Contract) {
		k.ContractID, k.From = "K-"+id+"-2026", from
		b.in.Payers = append(b.in.Payers, payments.Payer{PayerID: id, Name: name, Kind: kind, RemitIDs: []string{payers[id].id}, PayDays: pay, AppealDays: appeal, FilingDays: filing, CorrectionDays: fix, TakebackDisputeDays: 30, AcceptsReplacement: replace, Contracts: []payments.Contract{k}})
	}
	add("MCR", "Sample Medicare Part B", "medicare", 30, 120, 365, 365, false, payments.Contract{Method: "fee_schedule", RatesCents: medicare, CoinsuranceBps: 2000, SequestrationBps: 200, DialysisCutBps: 2300})
	add("ADV", "Gulfstar Advantage", "medicare_advantage", 45, 65, 180, 180, true, payments.Contract{Method: "fee_schedule", RatesCents: medicare, CoinsuranceBps: 2000})
	add("MCD", "Sample State Medicaid", "medicaid", 45, 120, 95, 120, true, payments.Contract{Method: "fee_schedule", RatesCents: medicaid})
	add("COM", "Meridian Health Plan", "commercial", 45, 180, 180, 180, true, payments.Contract{Method: "percent_of_charge", PercentBps: 6200, CoinsuranceBps: 2000})
	add("SUP", "Coral Supplement Plan", "supplement", 45, 180, 365, 180, true, payments.Contract{Method: "patient_share", PercentBps: 10000})
	for k := 0; k < 7; k++ {
		b.k = k
		b.good()
		b.broken()
	}
	return b.in, b.want
}
