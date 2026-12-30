package sample

import (
	"strings"

	"loadedmile/demo/payments"
)

func one(s string) []string { return []string{s} }

func (b *builder) simple(name string, r *ride, c clp, x ExpectClaim) {
	m := b.remit(r.agency, r.pay, c)
	b.deposit(r.agency, r.pay, m, 0)
	x.ClaimID, x.PayerPaidCents = r.claim, c.paid
	st := "balanced"
	if c.paid == 0 {
		st = "no_money_expected"
	}
	b.put(name, file(b.files+1, m), Expect{FileStatus: "posted", PaymentStatus: one(st), PostedCents: c.paid, Claims: []ExpectClaim{x}})
}

func (b *builder) good() {
	// Paid in full, then the patient's 20 percent.
	r := b.ride(*b.patient(), "COM", "A0427", "R", "H")
	b.simple("patient-share", r, r.clean(), ExpectClaim{StatementCents: r.share()})

	// Medicare first, supplement second. The patient waits.
	r = b.ride(*b.patient(), "MCR", "A0429", "R", "H", "SUP")
	b.simple("second-payer", r, r.clean(), ExpectClaim{NextPayer: "SUP"})

	// Medicare says it forwarded the claim, so we do not send it again.
	r = b.ride(*b.patient(), "MCR", "A0429", "S", "H", "SUP")
	c := r.clean()
	c.status = "19"
	b.simple("crossed-over", r, c, ExpectClaim{})

	// Both payers answer. Nothing is left.
	r = b.ride(*b.patient(), "MCR", "A0427", "R", "H", "SUP")
	b.simple("first-of-two", r, r.clean(), ExpectClaim{})
	b.want[len(b.want)-1].Claims = nil
	s := r.clean()
	s.status, s.payerNo, s.member, s.paid = "2", "SUP"+r.no(), b.claimOf(r).Coverages[1].MemberID, r.share()
	for i, a := range []amount{r.base, r.mile} {
		s.lines[i].paid, s.lines[i].adj = a.share, []cas{{"OA", "23", a.charge - a.share}}
	}
	q := *r
	q.pay = "SUP"
	b.simple("second-of-two", &q, s, ExpectClaim{})
	b.want[len(b.want)-1].Claims[0].PayerPaidCents = r.paid() + r.share()

	// A Qualified Medicare Beneficiary is never billed.
	r = b.ride(*b.patient("qmb"), "MCR", "A0429", "R", "H")
	b.simple("qmb", r, r.clean(), ExpectClaim{})

	// Medicaid pays in full, whatever it says about the patient.
	r = b.ride(*b.patient(), "MCD", "A0429", "R", "H")
	c = r.clean()
	c.lines[0].paid -= 300
	c.lines[0].adj = append(c.lines[0].adj, cas{"PR", "3", 300})
	c.paid -= 300
	b.simple("medicaid-copay", r, c, ExpectClaim{})

	// Dialysis round trip on one claim. The payer merges both legs into two lines.
	p := *b.patient()
	out, back := b.ride(p, "MCR", "A0428", "R", "J"), b.ride(p, "MCR", "A0428", "J", "R")
	b.join(out, back, true)
	m := out.clean()
	m.charge, m.paid = out.charge()+back.charge(), out.paid()+back.paid()
	m.lines = []svc{{code: "A0428", charge: out.base.charge + back.base.charge, paid: out.base.paid + back.base.paid, adj: sum(out.base, back.base)}, {code: "A0425", charge: out.mile.charge + back.mile.charge, paid: out.mile.paid + back.mile.paid, adj: sum(out.mile, back.mile)}}
	b.simple("round-trip-merged", out, m, ExpectClaim{StatementCents: out.share() + back.share()})
	// Mileage rounds by leg, so only the base is known to the penny for each trip.
	b.want[len(b.want)-1].Claims[0].TripPaid = map[string]int64{out.trip: out.base.paid, back.trip: back.base.paid}

	// Round trip billed as two claims and answered under one number.
	p = *b.patient()
	out, back = b.ride(p, "ADV", "A0428", "N", "H"), b.ride(p, "ADV", "A0428", "H", "N")
	b.join(out, back, false)
	m = out.clean()
	m.charge, m.paid = out.charge()+back.charge(), out.paid()+back.paid()
	m.lines = append(m.lines, back.clean().lines...)
	for i := range m.lines {
		m.lines[i].control = ""
	}
	b.simple("round-trip-two-claims", out, m, ExpectClaim{StatementCents: out.share()})
	w := &b.want[len(b.want)-1]
	w.Claims[0].PayerPaidCents = out.paid()
	w.Claims = append(w.Claims, ExpectClaim{ClaimID: back.claim, PayerPaidCents: back.paid(), StatementCents: back.share()})

	// Not necessary, and the records say otherwise.
	r = b.ride(*b.patient(), "MCR", "A0428", "H", "N")
	b.support(r, "medical_necessity", "Patient could not sit upright because of a stage 4 sacral wound")
	b.doc(r, payments.Document{Kind: "physician_certification", Signed: true, Facts: []string{"Bed-confined; any other transport is unsafe"}})
	b.simple("necessity-appeal", r, r.refuse("CO", "50", "N115"), ExpectClaim{Cause: "medical_necessity", Action: "appeal"})

	// Not necessary, and the records agree with the payer.
	r = b.ride(*b.patient(), "MCR", "A0428", "H", "R")
	b.doc(r, payments.Document{Kind: "run_report", Contradicts: one("medical_necessity"), Facts: []string{"Patient walked to the stretcher"}})
	b.simple("necessity-no-case", r, r.refuse("CO", "50"), ExpectClaim{Cause: "medical_necessity", Action: "write_off_review"})

	// The payer names the patient, but no notice was signed.
	r = b.ride(*b.patient(), "MCR", "A0428", "R", "H")
	b.simple("necessity-patient-named", r, r.refuse("PR", "50"), ExpectClaim{Cause: "medical_necessity", Action: "gather_records"})

	// An authorization on file never made it onto the claim. Answered for the claim as a whole.
	r = b.ride(*b.patient(), "ADV", "A0428", "H", "N")
	b.doc(r, payments.Document{Kind: "prior_authorization", PayerID: "ADV", Reference: "AUTH" + r.trip, From: r.date, To: r.date})
	c = r.refuse("CO", "197")
	c.adj, c.lines = []cas{{"CO", "197", c.charge}}, nil
	b.simple("authorization-found", r, c, ExpectClaim{Cause: "authorization", Action: "correct_claim"})

	// Late, with proof of the first filing, and late without it.
	r = b.ride(*b.patient(), "MCD", "A0429", "R", "H")
	b.doc(r, payments.Document{Kind: "filing_acceptance", PayerID: "MCD", Reference: "ACK" + r.trip, Date: day(r.date, 9)})
	b.simple("late-with-proof", r, r.refuse("CO", "29"), ExpectClaim{Cause: "timely_filing", Action: "appeal"})
	r = b.ride(*b.patient(), "COM", "A0429", "R", "H")
	b.simple("late-no-proof", r, r.refuse("PR", "29"), ExpectClaim{Cause: "timely_filing", Action: "write_off_review"})

	// Another plan was first.
	r = b.ride(*b.patient(), "MCR", "A0429", "R", "H")
	b.doc(r, payments.Document{Kind: "eligibility", PayerID: "ADV", MemberID: "ADV9" + r.trip, From: "2026-01-01", Primary: true})
	b.simple("wrong-payer", r, r.refuse("CO", "109"), ExpectClaim{Cause: "wrong_payer", Action: "correct_claim"})

	// Paid below contract by 25 dollars.
	r = b.ride(*b.patient(), "COM", "A0427", "S", "H")
	c = r.clean()
	c.lines[0].paid -= 2500
	c.lines[0].adj[0].cents += 2500
	c.paid -= 2500
	b.simple("underpaid", r, c, ExpectClaim{StatementCents: r.share(), ShortCents: 2500})

	// Billed ALS, paid as BLS.
	r = b.ride(*b.patient(), "ADV", "A0427", "R", "H")
	low := priceLine("ADV", charge["A0427"], medicare["A0429"])
	c = r.clean()
	c.lines[0] = svc{code: "A0429", mods: r.mods, orig: "A0427:" + r.mods, charge: low.charge, paid: low.paid, control: "1", adj: low.cas("2")}
	c.paid = low.paid + r.mile.paid
	b.simple("lower-level", r, c, ExpectClaim{StatementCents: low.share + r.mile.share, ShortCents: medicare["A0427"] - low.share - low.paid})

	// Paid, then taken back in a later file. The later deposit is short by a withheld amount, which includes interest.
	r = b.ride(*b.patient(), "MCR", "A0429", "R", "H")
	r2 := b.ride(*b.patient(), "MCR", "A0427", "R", "H")
	b.simple("paid-then-reversed", r, r.clean(), ExpectClaim{})
	b.want[len(b.want)-1].Claims = nil
	z := b.remit(r.agency, "MCR", undo(r.clean()), r2.clean())
	z.date = day(z.date, 1)
	z.plb = []plb{{"FB", "CARRIED", -r.paid()}, {"L6", "INTEREST", -137}}
	b.deposit(r.agency, "MCR", z, 0)
	b.put("takeback", file(b.files+1, z), Expect{FileStatus: "posted", PaymentStatus: one("balanced"), PostedCents: r2.paid() - r.paid(), Claims: []ExpectClaim{{ClaimID: r.claim, TakebackCents: r.paid()}, {ClaimID: r2.claim, PayerPaidCents: r2.paid(), StatementCents: r2.share()}}})

	// Money withheld with no reversal behind it.
	r = b.ride(*b.patient(), "COM", "A0427", "R", "H")
	z = b.remit(r.agency, "COM", r.clean())
	z.plb = []plb{{"WO", "OLDCLAIM77", 5025}}
	b.deposit(r.agency, "COM", z, 0)
	b.put("withheld", file(b.files+1, z), Expect{FileStatus: "posted", PaymentStatus: one("balanced"), PostedCents: r.paid(), Claims: []ExpectClaim{{ClaimID: r.claim, PayerPaidCents: r.paid(), StatementCents: r.share()}}})

	// The same claim paid in two different payments.
	r = b.ride(*b.patient(), "COM", "A0429", "S", "H")
	b.simple("paid-once", r, r.clean(), ExpectClaim{})
	b.want[len(b.want)-1].Claims = nil
	c = r.clean()
	c.payerNo += "B"
	b.simple("paid-twice", r, c, ExpectClaim{StatementCents: r.share(), RefundTo: "COM", RefundCents: r.paid()})
	b.want[len(b.want)-1].Claims[0].PayerPaidCents = 2 * r.paid()

	// The same file sent twice under two names.
	r = b.ride(*b.patient(), "ADV", "A0429", "R", "H")
	b.simple("sent-once", r, r.clean(), ExpectClaim{StatementCents: r.share()})
	same := b.in.PaymentFiles[len(b.in.PaymentFiles)-1].Content
	b.put("sent-again", same, Expect{FileStatus: "nothing_new", PaymentStatus: one("balanced")})

	// Two agencies' payments in one file.
	r = b.ride(*b.patient(), "MCR", "A0429", "R", "H")
	x := b.remit(r.agency, "MCR", r.clean())
	other := *r
	b.k++
	r2 = b.ride(*b.patient(), "MCR", "A0427", "R", "H")
	b.k--
	y := b.remit(r2.agency, "MCR", r2.clean())
	y.trace += "B"
	b.deposit(other.agency, "MCR", x, 0)
	b.deposit(r2.agency, "MCR", y, 0)
	b.put("two-payments", file(b.files+1, x, y), Expect{FileStatus: "posted", PaymentStatus: []string{"balanced", "balanced"}, PostedCents: r.paid() + r2.paid(), Claims: []ExpectClaim{{ClaimID: r.claim, PayerPaidCents: r.paid(), StatementCents: r.share()}, {ClaimID: r2.claim, PayerPaidCents: r2.paid(), StatementCents: r2.share()}}})

	// The payer sent a file and no money came.
	r = b.ride(*b.patient(), "COM", "A0429", "R", "H")
	z = b.remit(r.agency, "COM", r.clean())
	b.put("no-deposit", file(b.files+1, z), Expect{FileStatus: "posted", PaymentStatus: one("waiting_for_deposit"), PostedCents: r.paid(), Claims: []ExpectClaim{{ClaimID: r.claim, PayerPaidCents: r.paid()}}})
	// The bank is one cent short.
	r = b.ride(*b.patient(), "COM", "A0429", "R", "H")
	z = b.remit(r.agency, "COM", r.clean())
	b.deposit(r.agency, "COM", z, -1)
	b.put("one-cent-short", file(b.files+1, z), Expect{FileStatus: "posted", PaymentStatus: one("out_of_balance"), PostedCents: r.paid(), Claims: []ExpectClaim{{ClaimID: r.claim, PayerPaidCents: r.paid()}}})
}

func sum(a, b amount) []cas {
	t := amount{a.charge + b.charge, a.allowed + b.allowed, a.share + b.share, a.seq + b.seq, a.paid + b.paid}
	return t.cas("2")
}

func (b *builder) support(r *ride, cause, fact string) {
	b.doc(r, payments.Document{Kind: "run_report", LevelCode: r.code, Supports: one(cause), Facts: one(fact)})
}

// join makes two rides the legs of one round trip, on one claim or two.
func (b *builder) join(out, back *ride, oneClaim bool) {
	for i := range b.in.Trips {
		if t := &b.in.Trips[i]; t.TripID == out.trip || t.TripID == back.trip {
			t.RoundTripID = "RT" + out.trip
		}
	}
	if oneClaim {
		a, c := b.claimOf(out), b.claimOf(back)
		for i, l := range c.Lines {
			l.LineID = []string{"3", "4"}[i]
			a.Lines = append(a.Lines, l)
		}
		for i := range b.in.Claims {
			if b.in.Claims[i].ClaimID == back.claim {
				b.in.Claims = append(b.in.Claims[:i], b.in.Claims[i+1:]...)
				break
			}
		}
	}
}

// broken files. Good lines in them must still post.
func (b *builder) broken() {
	pair := func() (*ride, *ride, remit) {
		r1, r2 := b.ride(*b.patient(), "COM", "A0429", "R", "H"), b.ride(*b.patient(), "COM", "A0427", "S", "H")
		return r1, r2, b.remit(r1.agency, "COM", r1.clean(), r2.clean())
	}
	// ok is what a claim looks like when it posted and the payment is confirmed.
	ok := func(r *ride) ExpectClaim {
		return ExpectClaim{ClaimID: r.claim, PayerPaidCents: r.paid(), StatementCents: r.share()}
	}
	put := func(name, content, status string, pay []string, posted, held int64, claims ...ExpectClaim) {
		b.put(name, content, Expect{Broken: true, FileStatus: status, PaymentStatus: pay, PostedCents: posted, HeldCents: held, Claims: claims})
	}
	dead := func(r *ride) ExpectClaim { return ExpectClaim{ClaimID: r.claim} }
	const kept = "balanced_with_held_money"

	// One line with an unreadable reduction. Its neighbour and the next claim post.
	r1, r2, m := pair()
	b.deposit(r1.agency, "COM", m, 0)
	s := strings.Replace(file(b.files+1, m), "CAS*CO*45*"+usd(r1.mile.charge-r1.mile.allowed), "CAS*CO*45*1O.5O", 1)
	put("bad-line", s, "partly_posted", one(kept), r1.base.paid+r2.paid(), r1.mile.paid, ExpectClaim{ClaimID: r1.claim, PayerPaidCents: r1.base.paid}, ok(r2))

	// A line whose own numbers do not add up by one cent.
	r1, r2, m = pair()
	m.claims[0].lines[0].adj[0].cents++
	b.deposit(r1.agency, "COM", m, 0)
	put("line-off-a-cent", file(b.files+1, m), "partly_posted", one(kept), r1.mile.paid+r2.paid(), r1.base.paid, ExpectClaim{ClaimID: r1.claim, PayerPaidCents: r1.mile.paid}, ok(r2))

	// A claim number we do not have.
	r1, r2, m = pair()
	m.claims[0].id, m.claims[0].member, m.claims[0].last = "UNKNOWN9", "NOBODY1", "NOBODY"
	b.deposit(r1.agency, "COM", m, 0)
	put("unknown-claim", file(b.files+1, m), "partly_posted", one(kept), r2.paid(), r1.paid(), dead(r1), ok(r2))

	// The payer lost our number, and everything else agrees.
	r1, r2, m = pair()
	m.claims[0].id = "0"
	b.deposit(r1.agency, "COM", m, 0)
	put("number-lost", file(b.files+1, m), "posted", one("balanced"), r1.paid()+r2.paid(), 0, ok(r1), ok(r2))

	// Our claim number on another person's payment.
	r1, r2, m = pair()
	m.claims[0].member, m.claims[0].last = "OTHER123", "SOMEBODYELSE"
	b.deposit(r1.agency, "COM", m, 0)
	put("other-person", file(b.files+1, m), "partly_posted", one(kept), r2.paid(), r1.paid(), dead(r1), ok(r2))

	// Another agency's claim.
	r1, r2, m = pair()
	b.k++
	r3 := b.ride(*b.patient(), "COM", "A0429", "R", "H")
	b.k--
	m.claims = append(m.claims, r3.clean())
	b.deposit(r1.agency, "COM", m, 0)
	put("other-agency", file(b.files+1, m), "partly_posted", one(kept), r1.paid()+r2.paid(), r3.paid(), ok(r1), ok(r2), dead(r3))

	// Cut off in the middle of the second claim.
	r1, r2, m = pair()
	b.deposit(r1.agency, "COM", m, 0)
	s = file(b.files+1, m)
	s = s[:strings.Index(s, "SVC*HC:A0427")+20]
	put("cut-off", s, "partly_posted", one(kept), r1.paid(), r2.paid(), ok(r1), dead(r2))

	// Cut off, then sent again whole. Only the missing lines post the second time.
	r1, r2, m = pair()
	b.deposit(r1.agency, "COM", m, 0)
	whole := file(b.files+1, m)
	put("cut-off-first-try", whole[:strings.Index(whole, "SVC*HC:A0427")+20], "partly_posted", nil, r1.paid(), 0)
	b.put("whole-second-try", whole, Expect{FileStatus: "posted", PaymentStatus: one("balanced"), PostedCents: r2.paid(), Claims: []ExpectClaim{ok(r1), ok(r2)}})

	// The payment total is not the sum of its claims.
	r1, r2, m = pair()
	n := r1.paid() + r2.paid() + 1000
	m.pay = &n
	b.deposit(r1.agency, "COM", m, 0)
	x1, x2 := ok(r1), ok(r2)
	x1.StatementCents, x2.StatementCents = 0, 0
	put("total-wrong", file(b.files+1, m), "posted", one("out_of_balance"), r1.paid()+r2.paid(), 0, x1, x2)

	// Segment count wrong, contents fine.
	r1, r2, m = pair()
	b.deposit(r1.agency, "COM", m, 0)
	s = file(b.files+1, m)
	i := strings.Index(s, "SE*")
	s = s[:i] + "SE*7*0001" + s[i+strings.Index(s[i:], "~"):]
	put("count-wrong", s, "partly_posted", one("balanced"), r1.paid()+r2.paid(), 0, ok(r1), ok(r2))

	// Files with nothing safe to post.
	r1, _, m = pair()
	s = file(b.files+1, m)
	kill := func(name, content string) { put(name, content, "rejected", nil, 0, 0, dead(r1)) }
	switch b.k % 7 {
	case 0:
		kill("empty", "")
	case 1:
		kill("not-edi", "Payment advice\nTotal: $500.00\n")
	case 2:
		kill("no-envelope", s[strings.Index(s, "ST*"):])
	case 3:
		kill("envelope-cut", s[:70])
	case 4:
		kill("binary", "\x00\x01\xff\xfe\x00ISA")
	case 5:
		kill("only-envelope", s[:strings.Index(s, "ST*")])
	case 6:
		kill("wrong-separators", strings.ReplaceAll(s, "*", "A"))
	}
	r1, _, m = pair()
	s = file(b.files+1, m)
	kill("claim-file-not-payment", strings.Replace(s, "ST*835", "ST*837", 1))
	r1, _, m = pair()
	m.raw = map[string]string{"BPR": "BPR*I*12,34*C*ACH************20261201"}
	kill("amount-unreadable", file(b.files+1, m))
	r1, _, m = pair()
	m.raw = map[string]string{"TRN": "REF*EV*NOTRACE"}
	kill("no-trace", file(b.files+1, m))
	r1, _, m = pair()
	m.payerID = "1777777777"
	kill("unknown-payer", file(b.files+1, m))
	r1, _, m = pair()
	m.payeeNPI = "1888888888"
	kill("unknown-agency", file(b.files+1, m))

	// A damaged claim header. What follows it must not land on the claim before.
	r1, r2, m = pair()
	b.deposit(r1.agency, "COM", m, 0)
	s = file(b.files+1, m)
	s = strings.Replace(s, "CLP*"+r2.claim, "C#P*"+r2.claim, 1)
	x1 = ok(r1)
	x1.StatementCents = 0
	put("claim-header-damaged", s, "partly_posted", one("out_of_balance"), r1.paid(), 0, x1, dead(r2))
}
