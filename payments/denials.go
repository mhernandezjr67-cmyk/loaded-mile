package payments

import (
	"fmt"
	"strings"
)

type denialWork struct {
	Denial
	off   int64 // written off with a person's approval
	lines []*lineState
	parts []part
	cov   int // which coverage denied it
	no    string
}

// denials sorts what is denied by cause and picks one next step for each.
// It returns the amount still open.
func (e *engine) denials(s *claimState) (list []*denialWork, open int64) {
	at := map[string]*denialWork{}
	for _, l := range s.lines {
		for _, p := range l.denied {
			f := l.active[p.cov]
			why := cause(p.adj)
			k := fmt.Sprint(p.cov, why)
			d := at[k]
			if d == nil {
				d = &denialWork{cov: p.cov, no: f.payerNo, Denial: Denial{AgencyID: s.c.AgencyID, ClaimID: s.c.ClaimID, PayerID: s.c.Coverages[p.cov].PayerID, Cause: why, Date: f.date}}
				d.DenialID = id("den", s.c.ClaimID, d.PayerID, why, f.id)
				at[k] = d
				list = append(list, d)
			}
			d.AmountCents += p.amount
			d.Date = max(d.Date, f.date)
			d.TripIDs, d.LineIDs = addOnce(d.TripIDs, l.l.TripID), addOnce(d.LineIDs, l.l.LineID)
			d.Codes = addOnce(d.Codes, p.adj.Group+"-"+p.adj.Reason)
			for _, r := range f.remarks {
				d.Remarks = addOnce(d.Remarks, r)
			}
			d.BillFirst = f.first
			d.lines, d.parts = append(d.lines, l), append(d.parts, p)
		}
	}
	for _, d := range list {
		if a := e.action(d.DenialID, "write_off"); a != nil && a.Status == "approved" {
			d.off = min(d.AmountCents, a.AmountCents)
			d.AmountCents -= d.off
		}
		if d.AmountCents == 0 {
			continue
		}
		open += d.AmountCents
		e.decide(s, d)
		if d.BillFirst != "" && d.Action != "correct_claim" {
			d.Why = strings.TrimSuffix(d.Why, ".") + "; the payer says to bill " + d.BillFirst + " first"
		}
		e.out.Denials = append(e.out.Denials, d.Denial)
		if d.Action == "write_off_review" {
			e.propose(Proposal{Type: "write_off", AgencyID: d.AgencyID, ClaimID: d.ClaimID, AmountCents: d.AmountCents, Subject: d.DenialID, Why: d.Why})
		}
	}
	return
}

func (e *engine) docs(d *denialWork, kind string, ok func(*Trip, Document) bool) (out []Evidence, all bool) {
	all = true
	for _, tid := range d.TripIDs {
		t, found := e.trip[tid], false
		for _, x := range t.Documents {
			if x.Kind == kind && (ok == nil || ok(t, x)) {
				out = append(out, Evidence{x.DocumentID, tid, x.Kind, x.Date, append([]string{}, x.Facts...)})
				found = true
			}
		}
		all = all && found
	}
	return
}

// authorization says whether the plan wants an authorization for a planned trip:
// "yes", "no", or nothing when no paper and no contract says. A "no" comes with
// the proof.
func (e *engine) authorization(d *denialWork) (needed string, proof []Evidence) {
	for _, tid := range d.TripIDs {
		t, paper := e.trip[tid], false
		for _, x := range t.Documents {
			if x.Kind == "authorization_not_needed" && x.PayerID == d.PayerID && within(t.ServiceDate, x.From, x.To) {
				proof = append(proof, Evidence{x.DocumentID, tid, x.Kind, x.Date, append([]string{}, x.Facts...)})
				paper = true
			}
		}
		if paper {
			continue
		}
		k := e.contract(e.payer[d.PayerID], d.AgencyID, t.ServiceDate)
		if k == nil || k.Authorization == nil {
			return "", nil
		}
		if *k.Authorization {
			return "yes", nil
		}
		proof = append(proof, Evidence{k.ContractID, tid, "contract", k.From, []string{"the contract asks for no authorization for a trip that is not an emergency"}})
	}
	return "no", proof
}

func (e *engine) contradicted(d *denialWork) string {
	for _, tid := range d.TripIDs {
		for _, x := range e.trip[tid].Documents {
			if has(x.Contradicts, d.Cause) {
				return fmt.Sprintf("document %s supports the payer: %s", x.DocumentID, strings.Join(x.Facts, "; "))
			}
		}
	}
	return ""
}

func (e *engine) decide(s *claimState, d *denialWork) {
	p := e.payer[d.PayerID]
	set := func(action, why string) { d.Action, d.Why = action, why }
	if a := e.appealAction(d.DenialID); a != nil && a.Status == "rejected" {
		set("write_off_review", fmt.Sprintf("%s decided not to appeal", a.Person))
		return
	}
	if e.correct(s, d) {
		return
	}
	if p.AppealDays > 0 {
		d.RespondBy = addDays(d.Date, p.AppealDays)
	}
	supports := func(_ *Trip, x Document) bool { return has(x.Supports, d.Cause) }
	var ev []Evidence
	var missing []string
	need := func(kind, what string, ok func(*Trip, Document) bool) {
		got, all := e.docs(d, kind, ok)
		ev = append(ev, got...)
		if !all {
			missing = append(missing, what)
		}
	}
	emergency := true
	for _, t := range d.TripIDs {
		emergency = emergency && e.trip[t].Emergency
	}
	if d.Cause != "unrecognized" {
		if why := e.contradicted(d); why != "" {
			set("write_off_review", why)
			return
		}
	}
	argument := ""
	switch d.Cause {
	case "medical_necessity":
		need("run_report", "a run report that shows why an ambulance was needed", supports)
		if emergency {
			need("dispatch_record", "the dispatch record", nil)
		} else {
			need("physician_certification", "a signed physician certification", func(_ *Trip, x Document) bool { return x.Signed })
		}
		argument = "The records made on the day of the trip show why the patient needed an ambulance."
	case "authorization":
		if emergency {
			need("run_report", "the run report", nil)
			need("dispatch_record", "the dispatch record showing the emergency call", nil)
			argument = "This was an emergency call. There was no time to ask for authorization before the trip."
		} else {
			cur := ""
			if d.cov < len(s.c.Coverages) {
				cur = s.c.Coverages[d.cov].Authorization
			}
			need("prior_authorization", "an authorization that covers the trip date", func(t *Trip, x Document) bool {
				return x.PayerID == d.PayerID && x.Reference != "" && x.Reference == cur && within(t.ServiceDate, x.From, x.To)
			})
			argument = "The trip was authorized in advance, and the authorization number was on the claim."
			if len(missing) > 0 {
				needed, papers := e.authorization(d)
				switch needed {
				case "yes":
					set("write_off_review", fmt.Sprintf("%s wants an authorization ahead of a planned trip, and no record shows one", p.Name))
					return
				case "":
					set("person_review", fmt.Sprintf("no record shows an authorization, and nothing on file says whether %s wants one for this trip. Find out before giving up the money", p.Name))
					return
				}
				ev, missing = append(ev, papers...), nil
				argument = "This trip needed no authorization ahead of time, so the claim cannot be denied for the lack of one."
			}
		}
	case "timely_filing":
		need("filing_acceptance", "proof the payer accepted the claim in time", func(t *Trip, x Document) bool {
			return x.PayerID == d.PayerID && x.Reference != "" && daysBetween(t.ServiceDate, x.Date) >= 0 && daysBetween(t.ServiceDate, x.Date) <= p.FilingDays
		})
		if len(missing) > 0 {
			set("write_off_review", fmt.Sprintf("no record shows %s accepted the claim within its %d days", p.Name, p.FilingDays))
			return
		}
		argument = fmt.Sprintf("The claim was first accepted within the %d-day filing limit.", p.FilingDays)
	case "duplicate":
		if !e.distinctTrips(d) {
			set("person_review", "the payer calls this a duplicate and no earlier payment or second trip explains it")
			return
		}
		need("run_report", "a run report for each trip", nil)
		argument = "These were separate trips on the same day. Each has its own run report."
	case "level_of_service":
		need("run_report", "a run report that supports the level billed", func(_ *Trip, x Document) bool {
			for _, l := range d.lines {
				if x.LevelCode == l.l.Code {
					return true
				}
			}
			return false
		})
		argument = "The run report supports the level of service billed."
	case "closest_facility":
		need("run_report", "a run report that shows why the nearer facility could not take the patient", supports)
		argument = "The nearer facility could not give the care the patient needed."
	case "records_requested":
		var have []string
		for _, t := range d.TripIDs {
			for _, x := range e.trip[t].Documents {
				have = append(have, x.DocumentID)
			}
		}
		set("gather_records", "the payer asked for records. On file: "+strings.Join(have, ", "))
		return
	case "bundled":
		set("bill_facility", "the payer says a hospital or nursing facility owes for this trip; confirm the inpatient dates, then bill the facility")
		return
	case "missing_information", "coding", "eligibility", "other_payer_first", "wrong_payer":
		set("person_review", "nothing on file shows what to correct")
		return
	case "not_covered":
		set("person_review", "the payer calls this not covered; decide whether to appeal it, or write it off")
		return
	default:
		set("person_review", fmt.Sprintf("%s needs a person to read it", strings.Join(d.Codes, ", ")))
		return
	}
	if d.RespondBy != "" && d.RespondBy < e.in.AsOf {
		x := e.appealAction(d.DenialID)
		if x == nil || x.Status != "approved" {
			set("write_off_review", "the last day to appeal was "+d.RespondBy)
			return
		}
		// The appeal is out. Its answer may be on the way, or its money in the bank.
		if u := e.unreadSince(d.AgencyID, d.PayerID, x.DecidedOn); u != nil {
			set("person_review", fmt.Sprintf("an appeal was approved on %s, and %s from this payer is in the bank with no payment file (%s); get that file before giving anything up", x.DecidedOn, dollars(u.cents), u.reference))
			return
		}
		if days := e.in.Policy.DisputeWaitDays; e.in.AsOf >= addDays(x.DecidedOn, days) {
			set("write_off_review", fmt.Sprintf("the appeal approved on %s has had no answer in %d days, and the last day to appeal was %s; call %s first", x.DecidedOn, daysBetween(x.DecidedOn, e.in.AsOf), d.RespondBy, p.Name))
			return
		}
	}
	a := Appeal{AgencyID: d.AgencyID, ClaimID: d.ClaimID, PayerID: d.PayerID, Subject: d.DenialID, Cause: d.Cause, AmountCents: d.AmountCents, Evidence: ev, MissingEvidence: missing, SendBy: d.RespondBy}
	if len(missing) > 0 {
		set("gather_records", "an appeal still needs "+strings.Join(missing, " and "))
	} else {
		set("appeal", argument)
	}
	e.appeal(s, a, d.no, fmt.Sprintf("your denial dated %s (%s)", d.Date, strings.Join(append(append([]string{}, d.Codes...), d.Remarks...), ", ")), argument)
}

// unreadSince finds money of a payer that reached the bank after a day, and that
// no payment file explains.
func (e *engine) unreadSince(agency, payer, day string) *unread {
	for i := range e.unread {
		if u := &e.unread[i]; u.agency == agency && u.payer == payer && u.date >= day {
			return u
		}
	}
	return nil
}

func (e *engine) appealAction(subject string) *Action { return e.action(subject, "appeal") }

// distinctTrips: the same patient had another trip that day, and no payment on
// file covers the denied one.
func (e *engine) distinctTrips(d *denialWork) bool {
	for _, tid := range d.TripIDs {
		t, twin := e.trip[tid], false
		for i := range e.in.Trips {
			o := &e.in.Trips[i]
			twin = twin || o.TripID != tid && o.PatientID == t.PatientID && o.AgencyID == t.AgencyID && o.ServiceDate == t.ServiceDate
		}
		if !twin {
			return false
		}
		for _, l := range d.lines {
			for _, p := range e.st.Postings {
				if p.TripID == tid && p.ClaimID != d.ClaimID && p.PaidCents > 0 && p.PaidCode == l.l.Code && !e.reversed[p.AnswerID] {
					return false // the same trip was paid under another claim number
				}
			}
		}
	}
	return true
}

// appeal stores a draft. The letter is written only when the evidence is
// complete, and it quotes the records and nothing else.
func (e *engine) appeal(s *claimState, a Appeal, payerNo, about, argument string) {
	a.AppealID, a.Status = id("apl", a.Subject), "needs_evidence"
	if a.Evidence == nil {
		a.Evidence = []Evidence{}
	}
	if a.MissingEvidence == nil {
		a.MissingEvidence = []string{}
	}
	if len(a.MissingEvidence) == 0 {
		a.Status = "waiting_for_approval"
		p, pt, ag := e.payer[a.PayerID], e.patient[a.claim(e).PatientID], e.agency[a.AgencyID]
		var b strings.Builder
		_, v := a.claim(e).coverage(a.PayerID)
		fmt.Fprintf(&b, "%s Appeals\n\nFrom: %s\nOur claim: %s\nYour claim number: %s\nPatient: %s %s, member %s\n", p.Name, ag.Name, a.ClaimID, payerNo, pt.FirstName, pt.LastName, v.MemberID)
		for _, l := range s.lines {
			t := e.trip[l.l.TripID]
			fmt.Fprintf(&b, "Service: %s, %s %s (%s), from %s to %s, %s\n", t.ServiceDate, l.l.Code, strings.Join(l.l.Modifiers, " "), levelWords[l.l.Code], placeWords[t.OriginType], placeWords[t.DestinationType], dollars(l.l.ChargeCents))
		}
		fmt.Fprintf(&b, "\nWe ask you to review %s. The amount in question is %s.\n\n%s\n\nFrom the records enclosed:\n", about, dollars(a.AmountCents), argument)
		for _, x := range a.Evidence {
			fmt.Fprintf(&b, "- %s of %s (%s)", strings.ToUpper(x.Kind[:1])+strings.ReplaceAll(x.Kind[1:], "_", " "), x.Date, x.DocumentID)
			if len(x.Facts) > 0 {
				fmt.Fprintf(&b, ": \"%s\"", strings.Join(x.Facts, "\"; \""))
			}
			b.WriteString("\n")
		}
		b.WriteString("\nPlease correct the payment.\n\n______________________\nName and signature of the person approving this appeal\n")
		a.Letter = b.String()
		a.ApprovalID = e.propose(Proposal{Type: "appeal", AgencyID: a.AgencyID, ClaimID: a.ClaimID, AmountCents: a.AmountCents, Subject: a.Subject, Why: argument}, a.Letter)
		if x := e.appealAction(a.Subject); x != nil && x.Status == "approved" && x.ApprovalID == a.ApprovalID {
			a.Status = "approved_to_send"
		}
	}
	e.out.Appeals = append(e.out.Appeals, a)
}

func (a *Appeal) claim(e *engine) *Claim { return e.claim[a.ClaimID] }

// appealShort drafts the dispute of an underpayment from the contract. It
// reports false when it is too late to dispute it.
func (e *engine) appealShort(s *claimState, cov int, u Underpayment) bool {
	p := e.payer[u.PayerID]
	var date, no string
	ev := []Evidence{{DocumentID: u.ContractID, Kind: "contract", Date: "", Facts: []string{fmt.Sprintf("the contract gives a payment of %s for these services", dollars(u.ExpectedPaidCents))}}}
	var missing []string
	for _, l := range s.lines {
		a := l.active[cov]
		if a == nil {
			continue
		}
		date, no = max(date, a.date), a.payerNo
		if a.code == l.l.Code {
			continue
		}
		found := false
		for _, x := range e.trip[l.l.TripID].Documents {
			if x.Kind == "run_report" && x.LevelCode == l.l.Code {
				ev = append(ev, Evidence{x.DocumentID, l.l.TripID, x.Kind, x.Date, append([]string{}, x.Facts...)})
				found = true
			}
		}
		if !found {
			missing = append(missing, "a run report that supports "+l.l.Code)
		}
	}
	day := ""
	for _, l := range s.lines {
		day = e.trip[l.l.TripID].ServiceDate
	}
	if k := e.contract(p, u.AgencyID, day); k != nil {
		ev[0].Date = k.From
	}
	a := Appeal{AgencyID: u.AgencyID, ClaimID: u.ClaimID, PayerID: u.PayerID, Subject: u.UnderpaymentID, Cause: "underpayment", AmountCents: u.ShortCents, Evidence: ev, MissingEvidence: missing}
	if p.AppealDays > 0 {
		a.SendBy = addDays(date, p.AppealDays)
		if a.SendBy < e.in.AsOf {
			e.flag(Exception{Code: "underpayment_too_late", AgencyID: u.AgencyID, ClaimID: u.ClaimID, AmountCents: u.ShortCents, Why: "the last day to dispute this payment was " + a.SendBy})
			return false
		}
	}
	e.appeal(s, a, no, "your payment dated "+date, fmt.Sprintf("You paid %s. Contract %s gives %s, which leaves %s unpaid.", dollars(u.PaidCents), u.ContractID, dollars(u.ExpectedPaidCents), dollars(u.ShortCents)))
	return true
}

// correct builds a corrected claim when a record on file shows what was wrong.
// Every change names its record. Nothing is changed on a hunch, and a level of
// service changes only to what the run report supports.
func (e *engine) correct(s *claimState, d *denialWork) bool {
	switch d.Cause {
	case "missing_information", "eligibility", "other_payer_first", "wrong_payer", "authorization", "coding", "level_of_service":
	default:
		return false
	}
	c := *s.c
	c.Coverages = append([]Coverage{}, s.c.Coverages...)
	c.Lines = append([]ClaimLine{}, s.c.Lines...)
	payer := d.PayerID
	var ch []Change
	touch := map[string]bool{}
	for _, t := range d.TripIDs {
		touch[t] = true
	}
	who := d.Cause == "eligibility" || d.Cause == "missing_information"
	first := d.Cause == "eligibility" || d.Cause == "other_payer_first" || d.Cause == "wrong_payer"
	auth := d.Cause == "authorization" || d.Cause == "missing_information"
	code := d.Cause == "coding" || d.Cause == "missing_information"
	level := d.Cause == "coding" || d.Cause == "level_of_service"
	conflict := false
	for _, tid := range d.TripIDs {
		t := e.trip[tid]
		for _, x := range t.Documents {
			if x.Kind == "eligibility" && x.PayerID != "" && within(t.ServiceDate, x.From, x.To) && x.From != "" && !x.NoCoverageFound && e.payer[x.PayerID] != nil {
				i, v := c.coverage(x.PayerID)
				if who && i == d.cov && x.MemberID != "" && alnum(x.MemberID) != alnum(v.MemberID) {
					ch = append(ch, Change{"member_id", "", v.MemberID, x.MemberID, tid, x.DocumentID})
					v.MemberID = x.MemberID
				}
				if first && d.cov == 0 && x.Primary && x.PayerID != c.Coverages[0].PayerID && x.MemberID != "" {
					if payer != d.PayerID && payer != x.PayerID {
						conflict = true
						continue
					}
					ch = append(ch, Change{"first_payer", "", c.Coverages[0].PayerID, x.PayerID, tid, x.DocumentID})
					rest := []Coverage{{PayerID: x.PayerID, MemberID: x.MemberID}}
					for _, o := range c.Coverages {
						// The payer that says it is not theirs drops off. One that only wants to go second stays.
						if o.PayerID != x.PayerID && !(o.PayerID == d.PayerID && d.Cause != "other_payer_first") {
							o.SubmittedOn = ""
							rest = append(rest, o)
						}
					}
					c.Coverages, payer = rest, x.PayerID
				}
			}
			if auth && x.Kind == "prior_authorization" && x.PayerID == payer && x.Reference != "" && within(t.ServiceDate, x.From, x.To) && x.From != "" {
				if _, v := c.coverage(payer); v != nil && v.Authorization != x.Reference {
					ch = append(ch, Change{"authorization", "", v.Authorization, x.Reference, tid, x.DocumentID})
					v.Authorization = x.Reference
				}
			}
		}
		if code && t.PickupZip != "" && c.PickupZip != t.PickupZip && len(d.TripIDs) == 1 {
			ch = append(ch, Change{"pickup_zip", "", c.PickupZip, t.PickupZip, tid, ""})
			c.PickupZip = t.PickupZip
		}
	}
	for i := range c.Lines {
		l := &c.Lines[i]
		if !touch[l.TripID] {
			continue
		}
		t := e.trip[l.TripID]
		died := has(l.Modifiers, "QL")
		if want := t.OriginType + t.DestinationType; code && !died && len(want) == 2 && place(l.Modifiers) != want {
			mods := []string{want}
			for _, m := range l.Modifiers {
				if m != place(l.Modifiers) {
					mods = append(mods, m)
				}
			}
			ch = append(ch, Change{"modifiers", l.LineID, strings.Join(l.Modifiers, " "), strings.Join(mods, " "), t.TripID, ""})
			l.Modifiers = mods
		}
		split := false // mileage past the nearest facility is billed on its own line
		for _, o := range c.Lines {
			split = split || o.TripID == l.TripID && o.Code == "A0888"
		}
		if code && l.Code == "A0425" && !split && t.LoadedMilesTenth > 0 && l.UnitsTenths != t.LoadedMilesTenth && l.UnitChargeCents > 0 {
			ch = append(ch, Change{"miles_tenths", l.LineID, fmt.Sprint(l.UnitsTenths), fmt.Sprint(t.LoadedMilesTenth), t.TripID, ""})
			l.UnitsTenths, l.ChargeCents = t.LoadedMilesTenth, tenths(l.UnitChargeCents, t.LoadedMilesTenth)
		}
		if level && l.Code != "A0425" && l.Code != "A0888" {
			for _, x := range t.Documents {
				price := e.agency[c.AgencyID].ChargesCents[x.LevelCode]
				if x.Kind == "run_report" && x.LevelCode != "" && x.LevelCode != l.Code && price > 0 {
					ch = append(ch, Change{"level_code", l.LineID, l.Code, x.LevelCode, t.TripID, x.DocumentID})
					l.Code, l.UnitChargeCents, l.ChargeCents = x.LevelCode, price, tenths(price, l.UnitsTenths)
				}
			}
		}
	}
	if len(ch) == 0 || conflict {
		return false
	}
	p := e.payer[payer]
	cc := CorrectedClaim{DenialID: d.DenialID, AgencyID: c.AgencyID, ClaimID: c.ClaimID, PayerID: payer, Submission: "new_claim", Changes: ch, Status: "prepared"}
	c.FrequencyCode, c.OriginalPayerNo = "1", ""
	service := e.trip[d.TripIDs[0]].ServiceDate
	switch {
	case payer == d.PayerID && p.AcceptsReplacement:
		cc.Submission, c.FrequencyCode, c.OriginalPayerNo = "replacement", "7", d.no
		if p.CorrectionDays > 0 {
			cc.SendBy = addDays(d.Date, p.CorrectionDays)
		}
	case p.FilingDays > 0:
		cc.SendBy = addDays(service, p.FilingDays)
	}
	d.RespondBy = cc.SendBy
	if cc.SendBy != "" && cc.SendBy < e.in.AsOf {
		d.Action, d.Why = "write_off_review", "the records support a correction, but the last day to send it was "+cc.SendBy
		return true
	}
	cc.Claim = c
	cc.CorrectedClaimID = id("cor", d.DenialID, fmt.Sprint(ch))
	cc.PreparedOn = e.prepared(cc.CorrectedClaimID)
	var fields []string
	for _, x := range ch {
		fields = addOnce(fields, x.Field)
	}
	d.Action, d.Why = "correct_claim", "records on file correct: "+strings.Join(fields, ", ")
	e.out.CorrectedClaims = append(e.out.CorrectedClaims, cc)
	return true
}
