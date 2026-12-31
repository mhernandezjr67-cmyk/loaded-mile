package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Next is what a stage decided. Exactly one of Stage, Stuck and Finish is set,
// or none of them to stay here and look again at At.
type Next struct {
	Stage  string
	At     time.Time // zero means now
	Stuck  string    // reason a person is needed
	Detail string
	Finish string // how the trip ended
	Note   string // for the audit log
}

func goTo(stage, note string) Next          { return Next{Stage: stage, Note: note} }
func stuck(reason, f string, a ...any) Next { return Next{Stuck: reason, Detail: fmt.Sprintf(f, a...)} }
func waitUntil(t time.Time) Next            { return Next{At: t} }

// Call is a talk with an outside service. The trip is leased, not locked,
// while Do runs. Record keeps a fact that must be saved even if the trip moved
// on meanwhile. Then decides what is next; err is what Do returned.
type Call struct {
	Service string
	Do      func(context.Context) error
	Record  func(*Tx, error) error
	Then    func(*Tx, *Trip, error) (Next, error)
}

// The service each stage may need. A stage is skipped while its service is down.
var serviceOf = map[string]string{Authorization: "authorizations", InsuranceReview: "eligibility", Transmission: "clearinghouse",
	AwaitingPayment: "payer answers", Invoicing: "patient billing"}

// plan looks at a trip and says what to do. It may change the trip; the caller saves it.
func (t *Tx) plan(tr *Trip) (Next, *Call, error) {
	if s := tr.State.Second; s != nil {
		c, err := t.claim(tr, s.ClaimID)
		if err != nil {
			return Next{}, nil, err
		}
		return stuck("unexpected_answer", "%s", c.changed(s)), nil, nil
	}
	switch tr.Stage {
	case Received:
		n, err := t.received(tr)
		return n, nil, err
	case QA:
		n, err := t.qa(tr)
		return n, nil, err
	case Authorization:
		return t.authorization(tr)
	case InsuranceReview:
		return t.insuranceReview(tr)
	case Coding:
		n, err := t.coding(tr)
		return n, nil, err
	case Filing:
		n, err := t.filing(tr)
		return n, nil, err
	case Transmission:
		return t.transmission(tr)
	case AwaitingPayment:
		return t.awaitingPayment(tr)
	case Appeal:
		n, err := t.appeal(tr)
		return n, nil, err
	case Invoicing:
		return t.invoicing(tr)
	}
	return Next{}, nil, fmt.Errorf("no such stage %q", tr.Stage)
}

// ---- received ----

func (t *Tx) received(tr *Trip) (Next, error) {
	c := &tr.Chart
	switch c.Outcome {
	case "transported":
	case "no_transport":
		return Next{Finish: "nobody_transported"}, nil
	default:
		finish, ask := c.died()
		if finish {
			return Next{Finish: "nobody_transported"}, nil
		}
		if ask != "" {
			return stuck("check_outcome", "%s", ask), nil
		}
	}
	if !c.SeparateTrip {
		// Two trips for one person on one day are the same trip when the pickup
		// time matches, or when a time is missing and the route is the same.
		var other string
		rows, err := t.Query(t.ctx, `SELECT trip_id, coalesce(chart->>'pickup_time',''), coalesce(chart->'origin'->>'kind',''), coalesce(chart->'destination'->>'kind','')
			FROM trips WHERE agency_id=$1 AND person_key=$2 AND date_of_service=$3 AND trip_id<>$4 AND outcome NOT IN ('nobody_transported','duplicate')
			AND seq < (SELECT seq FROM trips WHERE agency_id=$1 AND trip_id=$4) ORDER BY seq DESC`,
			t.Agency.ID, tr.PersonKey, tr.ServiceDate, tr.ID)
		if err != nil {
			return Next{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, at, from, to string
			if err := rows.Scan(&id, &at, &from, &to); err != nil {
				return Next{}, err
			}
			if at != "" && at == c.PickupTime || (at == "" || c.PickupTime == "") && from == c.Origin.Kind && to == c.Destination.Kind {
				other = id
			}
		}
		if err := rows.Err(); err != nil {
			return Next{}, err
		}
		if other != "" {
			return stuck("possible_duplicate", "This looks like the same trip as %s: same patient, day and pickup.", other), nil
		}
	}
	return goTo(QA, ""), nil
}

// ---- QA ----

// daysForPapers is how long we chase a missing paper before asking a person.
const daysForPapers = 7

func (t *Tx) qa(tr *Trip) (Next, error) {
	c := &tr.Chart
	var missing []string
	need := func(ok bool, what string) {
		if !ok {
			missing = append(missing, what)
		}
	}
	need(c.Origin.Kind != "", "where the patient was picked up")
	need(c.Call.ImmediateResponse != nil, "whether it was an emergency response")
	n, why := int64(0), ""
	if c.neverLoaded() { // nobody was taken anywhere
		n = 1
	} else {
		need(c.Destination.Kind != "", "where the patient was taken")
		need(strings.TrimSpace(c.Necessity.Reason) != "", "why the patient needed an ambulance")
		n, why = c.miles()
	}
	if n == 0 && strings.HasPrefix(why, "There are no") {
		missing = append(missing, "miles")
	}
	if len(missing) > 0 {
		return stuck("missing_facts", "The chart does not say: %s.", strings.Join(missing, "; ")), nil
	}
	if n == 0 {
		return stuck("miles_disagree", "%s", why), nil
	}
	// Papers are chased by machine first.
	var papers, whys []string
	for _, p := range [][2]string{{"signature", c.unsigned(t.Today)}, {"physician_certification", c.uncertified(t.Today)}} {
		if p[1] != "" {
			papers, whys = append(papers, p[0]), append(whys, words(p[0])+" ("+p[1]+")")
		}
	}
	if len(papers) == 0 {
		return goTo(Authorization, ""), nil
	}
	st := &tr.State
	for i, p := range papers {
		if !slices.Contains(st.AskedPapers, p) {
			st.AskedPapers = append(st.AskedPapers, p)
			if st.AskedOn == "" {
				st.AskedOn = t.Today.Format(time.DateOnly)
			}
			if err := t.emit(tr.ID, "document.needed", map[string]any{"document": p, "why": whys[i], "patient": tr.Name, "date_of_service": c.DateOfService}); err != nil {
				return Next{}, err
			}
		}
	}
	asked, _ := time.Parse(time.DateOnly, st.AskedOn)
	if days(asked, t.Today) >= daysForPapers {
		return stuck("missing_paper", "Asked on %s and still need: %s.", st.AskedOn, strings.Join(whys, "; ")), nil
	}
	return waitUntil(t.Now.Add(24 * time.Hour)), nil
}

func days(from, to time.Time) int { return int(to.Sub(from).Hours()/24 + 0.5) }

// ---- authorization ----

func needsAuth(c *Chart, p *Payer) bool {
	if isTrue(c.Call.ImmediateResponse) {
		return false
	}
	if by := p.terms().AuthNonEmerg; by != nil {
		return *by
	}
	// The State counts a move to another hospital as an emergency when the first one
	// lacked the care, and a Medicaid plan may not ask for approval then (1 TAC
	// 353.4(c)(2)(C)).
	if c.moveOnTexasPlan(p) && strings.TrimSpace(c.Lacked) != "" {
		return false
	}
	switch p.Kind {
	case Medicare:
		return isTrue(c.Call.Repetitive)
	case TexasMedicaid, OtherMedicaid, Advantage, Commercial:
		return true
	}
	return false
}

func hasAuth(c *Chart, p *Payer) bool {
	return slices.ContainsFunc(c.Authorizations, func(a Auth) bool {
		return authFor(a.Kind, p) && a.Number != "" && oneOf(a.Decision, "approved", "affirmed") &&
			(a.ValidFrom == "" || a.ValidFrom <= c.DateOfService) && (a.ValidTo == "" || a.ValidTo >= c.DateOfService)
	})
}

// A plan may not ask for approval of such a move (1 TAC 353.4(c)(2)(C)).
const noneNeeded = " None is needed if the first hospital lacked the care. If so, say which."

func (t *Tx) authorization(tr *Trip) (Next, *Call, error) {
	c, p := &tr.Chart, tr.payer()
	// With several payers, the right order comes first. Insurance review sends
	// the trip back here if the first one needs an authorization.
	if p == nil || len(c.Payers) > 1 && tr.State.KnownPayers == 0 || tr.State.ClaimID != "" || !needsAuth(c, p) || hasAuth(c, p) {
		return goTo(InsuranceReview, ""), nil, nil
	}
	ask := AuthAsk{RequestID: t.Agency.ID + "/" + tr.ID + "/" + p.key(), AgencyID: t.Agency.ID, TripID: tr.ID, Payer: *p,
		DateOfService: c.DateOfService, On: t.Today.Format(time.DateOnly)}
	var got AuthAnswer
	return Next{}, &Call{Service: serviceOf[Authorization],
		Do: func(ctx context.Context) (err error) { got, err = t.svc.Out.Authorize(ctx, ask); return },
		Then: func(t *Tx, tr *Trip, _ error) (Next, error) {
			switch got.Decision {
			case "approved":
				list := append(slices.Clone(tr.Chart.Authorizations), Auth{Kind: ask.Payer.Kind, Number: got.Number, Decision: "approved"})
				if err := tr.fix("authorizations", list); err != nil {
					return Next{}, err
				}
				return goTo(InsuranceReview, "authorization "+got.Number), nil
			case "denied":
				why := fmt.Sprintf("%s refused to authorize the trip: %s", ask.Payer.Name, got.Reason)
				if tr.Chart.moveOnTexasPlan(&ask.Payer) {
					why = strings.TrimRight(why, ". ") + "." + noneNeeded
				}
				return stuck("authorization_denied", "%s", why), nil
			}
			// The wait starts when the payer has really been reached, so days when
			// nobody could be reached do not count against it.
			if tr.State.AuthAskedOn == "" {
				tr.State.AuthAskedOn = ask.On
			}
			asked, _ := time.Parse(time.DateOnly, tr.State.AuthAskedOn)
			if days(asked, t.Today) >= 14 {
				why := ask.Payer.Name + " has not answered since " + tr.State.AuthAskedOn + "."
				if tr.Chart.moveOnTexasPlan(&ask.Payer) {
					why += noneNeeded
				}
				return stuck("authorization_slow", "%s", why), nil
			}
			return waitUntil(t.Now.Add(24 * time.Hour)), nil
		}}, nil
}

// ---- insurance review ----

func (t *Tx) insuranceReview(tr *Trip) (Next, *Call, error) {
	c, st := &tr.Chart, &tr.State
	if len(c.Payers) > 1 && st.KnownPayers == 0 {
		list, ask := c.inOrder()
		if ask != "" {
			return stuck("payer_order", "%s", ask), nil, nil
		}
		if err := tr.fix("payers", list); err != nil {
			return Next{}, nil, err
		}
		st.KnownPayers = len(list)
	}
	if c.SelfPay {
		return goTo(Coding, "no coverage found"), nil, nil
	}
	p := tr.payer()
	if o := c.paidAlready(st.Payer); o != nil {
		st.Payer++
		name, _ := p.cover()
		if name == "" {
			name = p.Name
		}
		return Next{Note: fmt.Sprintf("%s %s is left out: it is %s, and %s %s was active already", p.Name, p.MemberID, name, o.Name, o.MemberID)}, nil, nil
	}
	if p != nil && slices.Contains(st.Checked, p.key()) {
		if st.ClaimID == "" && needsAuth(c, p) && !hasAuth(c, p) {
			return goTo(Authorization, ""), nil, nil
		}
		return goTo(Coding, "billing "+p.Name), nil, nil
	}
	if p == nil && st.Searched {
		if err := tr.fix("core_self_pay", true); err != nil {
			return Next{}, nil, err
		}
		return goTo(Coding, "no coverage found"), nil, nil
	}
	ask := EligibilityAsk{AgencyID: t.Agency.ID, LastName: c.Patient.LastName, FirstName: c.Patient.FirstName,
		BirthDate: c.Patient.BirthDate, DateOfService: c.DateOfService, Payer: p}
	if p != nil {
		ask.Payer = ptr(*p)
	}
	var got EligibilityAnswer
	return Next{}, &Call{Service: serviceOf[InsuranceReview],
		Do: func(ctx context.Context) (err error) { got, err = t.svc.Out.Eligibility(ctx, ask); return },
		Then: func(t *Tx, tr *Trip, _ error) (Next, error) {
			st, list := &tr.State, slices.Clone(tr.Chart.Payers)
			if ask.Payer == nil { // a search
				st.Searched = true
				if !got.Active || got.Payer == nil {
					return Next{Note: "searched for coverage and found none"}, nil
				}
				if slices.ContainsFunc(list, func(p Payer) bool { return p.key() == got.Payer.key() }) {
					return Next{Note: "the search found only coverage we already tried"}, nil
				}
				st.Payer = len(list)
				list = append(list, *got.Payer)
				st.Checked = append(st.Checked, got.Payer.key())
				st.KnownPayers = len(list)
				return Next{Note: "found coverage: " + got.Payer.Name}, tr.fix("payers", list)
			}
			if !got.Active {
				st.Payer++
				st.KnownPayers = len(list)
				return Next{Note: ask.Payer.Name + " was not active that day"}, nil
			}
			note := ask.Payer.Name + " was active"
			if got.Payer != nil {
				if got.Payer.MemberID != "" && got.Payer.MemberID != ask.Payer.MemberID {
					note += "; member number corrected"
					list[st.Payer].MemberID = got.Payer.MemberID
				}
				list[st.Payer].QMB = list[st.Payer].QMB || got.Payer.QMB
				if got.Payer.AddedDate != "" {
					list[st.Payer].AddedDate = got.Payer.AddedDate
				}
			}
			list[st.Payer].Active = ptr(true)
			st.Checked = append(st.Checked, list[st.Payer].key())
			return Next{Note: note}, tr.fix("payers", list)
		}}, nil
}

// ---- coding ----

// One letter per kind of place, from the Medicare claims manual.
var placeLetter = map[string]string{"diagnostic_site": "D", "custodial_facility": "E", "hospital_dialysis": "G", "hospital": "H",
	"transfer_point": "I", "dialysis_center": "J", "skilled_nursing": "N", "physician_office": "P", "residence": "R", "scene": "S", "physician_stop": "X"}

var codeWords = map[string][2]string{
	"A0425": {"Miles with the patient on board", "Millas con el paciente a bordo"},
	"A0426": {"Advanced life support, not an emergency", "Soporte vital avanzado, no emergencia"},
	"A0427": {"Advanced life support, emergency", "Soporte vital avanzado, emergencia"},
	"A0428": {"Basic life support, not an emergency", "Soporte vital básico, no emergencia"},
	"A0429": {"Basic life support, emergency", "Soporte vital básico, emergencia"},
	"A0433": {"Advanced life support, level 2", "Soporte vital avanzado, nivel 2"},
	"A0434": {"Specialty care transport", "Transporte de cuidado especializado"},
}

// CodeName says what a code means.
func CodeName(code string) string { return codeWords[code][0] }

// coding works out the claim lines. The level and miles follow the rules in
// coder.go; the claims folder holds the full set.
func (t *Tx) coding(tr *Trip) (Next, error) {
	c := &tr.Chart
	// Coverage found since QA can need a certification that nobody asked for.
	if p := tr.payer(); p != nil && c.uncertified(t.Today) != "" {
		return goTo(QA, p.Name+" needs a physician certification"), nil
	}
	if c.neverLoaded() {
		return t.codeNeverLoaded(tr)
	}
	level := c.Level
	if level == "" {
		var ask string
		if level, ask = t.Agency.levelOf(c); ask != "" {
			return stuck("check_level", "%s", ask), nil
		}
	}
	if why := c.tooFar(tr.payer()); why != "" {
		all, err := t.claims(tr.ID)
		if err != nil {
			return Next{}, err
		}
		// Texas Medicaid's claim must show the miles that an earlier payer answered.
		if tr.payer().Kind != TexasMedicaid || !slices.ContainsFunc(all, func(k Claim) bool { return k.Status == "paid" }) {
			return stuck("miles_disagree", "%s", why), nil
		}
	}
	from, to := placeLetter[c.Origin.Kind], placeLetter[c.Destination.Kind]
	if from == "" || to == "" {
		return stuck("missing_facts", "The chart has a kind of place we do not know: %s, %s.", c.Origin.Kind, c.Destination.Kind), nil
	}
	n, why := c.miles()
	if n == 0 {
		return stuck("missing_facts", "%s", why), nil
	}
	// Medicare takes whole miles from 100 up. The next payer's claim must show
	// the same miles as the one Medicare answered.
	whole := tr.payer() != nil && tr.payer().Kind == Medicare
	all, err := t.claims(tr.ID)
	if err != nil {
		return Next{}, err
	}
	// Payers that have decided. The next one compares its claim with their answers.
	all = slices.DeleteFunc(all, func(k Claim) bool {
		return !oneOf(k.Status, "paid", "denied") || k.DenialReason == "coverage_inactive" || tr.payer() == nil || k.PayerKey == tr.payer().key()
	})
	if !whole {
		whole = slices.ContainsFunc(all, func(k Claim) bool { return k.Payer.Kind == Medicare })
	}
	charted := n
	if whole && n >= 1000 {
		n = (n + 9) / 10 * 10
	}
	base, perMile := t.Agency.Prices[level], t.Agency.Prices["A0425"]
	if base <= 0 || perMile <= 0 {
		return stuck("no_price", "The agency has no price for %s or A0425.", level), nil
	}
	line := func(code, qty string, cents int64) Line {
		return Line{Code: code, Modifiers: from + to, Description: codeWords[code][0], Spanish: codeWords[code][1], Quantity: qty, ChargeCents: cents}
	}
	lines := []Line{line(level, "1", base), line("A0425", miles(n), (n*perMile+5)/10)}
	for _, k := range all { // the same ride costs the same, however each payer counts miles and whatever has changed since
		for _, l := range k.Lines {
			for i := range lines {
				if l.Code == lines[i].Code && (l.Quantity == lines[i].Quantity || l.Code == "A0425" && l.Quantity == miles(charted)) {
					lines[i].ChargeCents = l.ChargeCents
				}
			}
		}
	}
	tr.State.Lines = lines
	return coded(c, fmt.Sprintf("%s, %s miles", level, miles(n))), nil
}

func coded(c *Chart, note string) Next {
	if c.SelfPay {
		return goTo(Invoicing, note)
	}
	return goTo(Filing, note)
}

// codeNeverLoaded bills a patient who was pronounced dead before loading: the
// basic level, no miles, and QL in place of the two places (Medicare Claims
// Processing Manual, chapter 15, sections 30.2.1 and 30.2.4).
func (t *Tx) codeNeverLoaded(tr *Trip) (Next, error) {
	c := &tr.Chart
	if _, ask := c.died(); ask != "" { // another payer has turned up since
		return stuck("check_outcome", "%s", ask), nil
	}
	level := "A0428"
	if isTrue(c.Call.ImmediateResponse) {
		level = "A0429"
	}
	if c.Level != "" {
		level = c.Level
	}
	base := t.Agency.Prices[level]
	if base <= 0 {
		return stuck("no_price", "The agency has no price for %s.", level), nil
	}
	tr.State.Lines = []Line{{Code: level, Modifiers: "QL", Description: codeWords[level][0], Spanish: codeWords[level][1], Quantity: "1", ChargeCents: base}}
	return coded(c, level+", died before loading, no miles"), nil
}

func total(lines []Line) (sum int64) {
	for _, l := range lines {
		sum += l.ChargeCents
	}
	return
}

// ---- filing ----

// FileBy is the last day to file a claim, and where that comes from.
//
//   - Medicare: one calendar year after the trip (42 CFR 424.44).
//   - Texas Medicaid: 95 days after the trip, after the first payer's answer, or
//     after the day Medicaid was added, but then no more than 365 days after the
//     trip (1 TAC 354.1003).
//   - Anyone else: what the agency's contract with the plan says, counted from the
//     trip or from the first payer's answer.
//   - No contract on file: a year for Medicare Advantage. 95 days for commercial
//     plans in Texas (Insurance Code 843.337, 1301.102), workers' compensation in
//     Texas (Labor Code 408.027) and everyone else, so a person looks in time. Some
//     plans allow more, and a person can choose to file anyway.
func FileBy(p *Payer, service time.Time, firstAnswer *time.Time) (last time.Time, why string) {
	if p.Kind == Medicare {
		return service.AddDate(1, 0, 0), "a year after the trip"
	}
	from, since := service, "the trip"
	if firstAnswer != nil && p.Kind != WorkersComp {
		from, since = *firstAnswer, "the first payer's answer"
	}
	if d, ok := day(p.AddedDate); ok && (p.Kind == TexasMedicaid || p.isTexasPlan()) && firstAnswer == nil && d.After(from) {
		last, why = d.AddDate(0, 0, 95), "95 days after Medicaid was added"
		if most := service.AddDate(0, 0, 365); last.After(most) {
			last, why = most, "365 days after the trip"
		}
		return
	}
	if n := p.terms().FilingLimitDays; n != nil && *n > 0 {
		return from.AddDate(0, 0, *n), fmt.Sprintf("%d days after %s, by the contract", *n, since)
	}
	if p.Kind == Advantage {
		return service.AddDate(1, 0, 0), "a year after the trip"
	}
	return from.AddDate(0, 0, 95), "95 days after " + since
}

// appealDays is how long Medicare takes appeals after its answer (42 CFR 405.942).
const appealDays = 120

// actBy is the day after which waiting costs the claim, for a trip that is about
// to wait for a person. Nil when nothing runs out, or when we do not know.
func (t *Tx) actBy(tr *Trip, reason string) (*time.Time, error) {
	all, err := t.claims(tr.ID)
	if err != nil {
		return nil, err
	}
	var answered *time.Time
	for _, c := range all {
		if reason == "denied" && c.ID == tr.State.ClaimID && c.Payer.Kind == Medicare && c.AnsweredOn != nil {
			return ptr(c.AnsweredOn.AddDate(0, 0, appealDays)), nil
		}
		if reason == "denied" && c.ID == tr.State.ClaimID {
			return tr.appealBy(&c), nil
		}
		if c.Status == "paid" {
			answered = c.AnsweredOn
		}
	}
	filed := slices.ContainsFunc(all, func(c Claim) bool { return c.ID == tr.State.ClaimID && c.Status != "rejected" && c.SentOn != nil })
	if p := tr.payer(); p != nil && !filed && tr.Stage != Finished && tr.Stage != Invoicing {
		last, _ := FileBy(p, tr.ServiceDate, answered)
		return &last, nil
	}
	return nil, nil
}

func (t *Tx) filing(tr *Trip) (Next, error) {
	st, p := &tr.State, tr.payer()
	if p == nil {
		return goTo(InsuranceReview, ""), nil
	}
	all, err := t.claims(tr.ID)
	if err != nil {
		return Next{}, err
	}
	var answered *time.Time
	for _, c := range all {
		if c.Status == "paid" {
			answered = c.AnsweredOn
		}
		// A last look, however the payers came to be in this order.
		same := c.Payer.sameCover(p) && !oneOf(c.Status, "rejected", "replaced") && c.DenialReason != "coverage_inactive"
		if (c.PayerKey == p.key() && c.Status != "rejected" || same) && st.Replaces == "" {
			return stuck("already_billed", "%s already has claim %s for this trip.", p.Name, c.ID), nil
		}
		if st.Replaces != "" && c.Replaces == st.Replaces && c.Status != "rejected" {
			return stuck("already_billed", "Claim %s was already corrected by %s.", st.Replaces, c.ID), nil
		}
	}
	if st.Forwarded != "" && st.ForwardedTo == p.key() && st.Replaces == "" {
		return t.fileForwarded(tr, p)
	}
	st.Forwarded, st.ForwardedTo = "", "" // it went to a payer that was not active, or a person bills this one
	if last, why := FileBy(p, tr.ServiceDate, answered); t.Today.After(last) && st.Replaces == "" && !tr.Chart.FileAnyway {
		return stuck("too_late_to_file", "%s took claims for this trip until %s, %s.", p.Name, last.Format(time.DateOnly), why), nil
	}
	payer, _ := json.Marshal(p)
	lines, _ := json.Marshal(st.Lines)
	id, freq := "LM"+randomLetters(12), "1"
	if st.Replaces != "" {
		freq = "7"
		if err := t.exec("UPDATE claims SET status='replaced' WHERE agency_id=$1 AND claim_id=$2", t.Agency.ID, st.Replaces); err != nil {
			return Next{}, err
		}
	}
	if err := t.exec(`INSERT INTO claims (agency_id, claim_id, trip_id, payer_key, payer, frequency, replaces, lines, charge_cents, status, created_on)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'ready',$10)`, t.Agency.ID, id, tr.ID, p.key(), payer, freq, st.Replaces, lines, total(st.Lines), t.Today); err != nil {
		return Next{}, err
	}
	st.ClaimID, st.Appeals, st.AppealReady, st.AppealWords, st.WaitUntil, st.LostSeen = id, 0, false, "", "", 0
	return goTo(Transmission, "claim "+id+" for "+Dollars(total(st.Lines))+" to "+p.Name), nil
}

// ---- transmission ----

// maxLost is how often the clearinghouse may lose one claim before a person is asked.
const maxLost = 5

// noLine marks a try that could not even connect.
const noLine = "could not connect"

func (t *Tx) transmission(tr *Trip) (Next, *Call, error) {
	st := &tr.State
	c, err := t.claim(tr, st.ClaimID)
	if err != nil {
		return Next{}, nil, err
	}
	kind, number := "claim", 1
	if st.AppealReady {
		kind, number = "appeal", st.Appeals
	}
	// The saved record of the last try decides everything here.
	var id, state, note string
	var age float64
	var lost int
	if err := t.QueryRow(t.ctx, `SELECT coalesce((array_agg(send_id ORDER BY started_at DESC))[1],''), coalesce((array_agg(state ORDER BY started_at DESC))[1],''),
		coalesce((array_agg(note ORDER BY started_at DESC))[1],''), coalesce(extract(epoch FROM clock_timestamp()-max(started_at)),0)::float8, count(*) FILTER (WHERE state='not_received' AND note <> $5)
		FROM sends WHERE agency_id=$1 AND claim_id=$2 AND kind=$3 AND number=$4`, t.Agency.ID, c.ID, kind, number, noLine).Scan(&id, &state, &note, &age, &lost); err != nil {
		return Next{}, nil, err
	}
	switch state {
	case "accepted":
		if kind == "appeal" {
			st.AppealReady, st.AppealWords = false, ""
		}
		st.WaitUntil = ""
		return Next{Stage: AwaitingPayment, At: t.Now.AddDate(0, 0, 7), Note: kind + " accepted"}, nil, nil
	case "rejected":
		if kind == "appeal" {
			st.AppealReady = false
			return stuck("denied", "The appeal was turned away: %s", note), nil, nil
		}
		return stuck("claim_rejected", "The clearinghouse refused the claim: %s", note), nil, nil
	case "sending":
		// We do not know whether it arrived. Ask. Never just send again.
		settle := t.svc.Tune.Send + t.svc.Tune.Margin
		if left := settle.Seconds() - age; left > 0 {
			return waitUntil(t.svc.soon(time.Duration(left*float64(time.Second)) + 50*time.Millisecond)), nil, nil
		}
		return t.lookup(id)
	}
	// Tries that never left this machine say nothing about the claim. Tries before a
	// person said "try again" have been looked at already.
	if lost-st.LostSeen >= maxLost {
		st.LostSeen = lost
		return stuck("kept_failing", "The clearinghouse lost this %s %d times.", kind, maxLost), nil, nil
	}
	// Save first, then send.
	id = NewID("snd")
	if err := t.exec(`INSERT INTO sends (agency_id, send_id, claim_id, kind, number, state) VALUES ($1,$2,$3,$4,$5,'sending')`,
		t.Agency.ID, id, c.ID, kind, number); err != nil {
		return Next{}, nil, err
	}
	pt := tr.Chart.Patient
	ask := SendAsk{SendID: id, Kind: kind, AgencyID: t.Agency.ID, AgencyNPI: t.Agency.NPI, ClaimID: c.ID, TripID: tr.ID, Frequency: c.Frequency, Replaces: c.Replaces,
		Payer: c.Payer, LastName: pt.LastName, FirstName: pt.FirstName, BirthDate: pt.BirthDate, DateOfService: tr.Chart.DateOfService, Lines: c.Lines, ChargeCents: c.Charge, On: t.Today.Format(time.DateOnly)}
	if kind == "appeal" {
		ask.Letter = st.AppealWords
	}
	var got SendAnswer
	return Next{}, &Call{Service: serviceOf[Transmission],
		Do: func(ctx context.Context) (err error) { got, err = t.svc.Out.Send(ctx, ask); return },
		Record: func(t *Tx, err error) error {
			var no NotSent
			var refused *Refused
			switch {
			case err == nil:
				return t.sendEnded(id, got)
			case errors.As(err, &refused):
				return t.sendEnded(id, SendAnswer{Status: "rejected", Reason: refused.Text})
			case errors.As(err, &no):
				return t.exec("UPDATE sends SET state='not_received', ended_at=clock_timestamp(), note=$3 WHERE agency_id=$1 AND send_id=$2 AND state='sending'", t.Agency.ID, id, noLine)
			}
			return nil // unknown: the row stays "sending" and the next look asks
		},
		Then: func(t *Tx, tr *Trip, err error) (Next, error) {
			var no NotSent
			var refused *Refused
			if errors.As(err, &no) {
				return Next{}, err
			}
			if errors.As(err, &refused) {
				return Next{}, nil // saved as rejected; the next look says so
			}
			return Next{Note: map[bool]string{true: "no clear answer; will ask whether it arrived"}[err != nil]}, nil
		}}, nil
}

// sendEnded saves what became of a send, on the send and on its claim.
func (t *Tx) sendEnded(id string, a SendAnswer) error {
	var claim, kind string
	err := t.QueryRow(t.ctx, `UPDATE sends SET state=$3, ref=$4, note=$5, ended_at=clock_timestamp()
		WHERE agency_id=$1 AND send_id=$2 AND state='sending' RETURNING claim_id, kind`, t.Agency.ID, id, a.Status, a.Ref, a.Reason).Scan(&claim, &kind)
	if err != nil {
		if isNoRows(err) {
			return nil // already saved by someone else
		}
		return err
	}
	status := map[string]string{"claim accepted": "sent", "claim rejected": "rejected", "appeal accepted": "appealed"}[kind+" "+a.Status]
	if status == "" {
		return nil
	}
	return t.exec(`UPDATE claims SET status=$3, payer_ref=CASE WHEN $4='' THEN payer_ref ELSE $4 END,
		sent_on=CASE WHEN $3='rejected' THEN sent_on ELSE $5::date END
		WHERE agency_id=$1 AND claim_id=$2 AND status IN ('ready','denied')`, t.Agency.ID, claim, status, a.Ref, t.Today)
}

func (t *Tx) lookup(id string) (Next, *Call, error) {
	agency := t.Agency.ID
	var got LookupAnswer
	return Next{}, &Call{Service: serviceOf[Transmission],
		Do: func(ctx context.Context) (err error) { got, err = t.svc.Out.Lookup(ctx, agency, id); return },
		Record: func(t *Tx, err error) error {
			if err != nil {
				return nil
			}
			if got.Found {
				return t.sendEnded(id, got.SendAnswer)
			}
			// Not there. Believe it only if the clearinghouse has caught up well
			// past the last moment our send could have arrived.
			tag, err := t.Exec(t.ctx, `UPDATE sends SET state='not_received', ended_at=clock_timestamp(), note='the clearinghouse never got it'
				WHERE agency_id=$1 AND send_id=$2 AND state='sending' AND started_at + $3 * interval '1 second' <= $4`,
				agency, id, (t.svc.Tune.Send + t.svc.Tune.Margin).Seconds(), got.CompleteThrough)
			_ = tag
			return err
		},
		Then: func(t *Tx, tr *Trip, err error) (Next, error) {
			if err != nil {
				return Next{}, err
			}
			if got.Found {
				return Next{Note: "asked, and it had arrived"}, nil
			}
			return Next{At: t.svc.soon(time.Second), Note: "asked, and it had not arrived"}, nil
		}}, nil
}

// ---- awaiting payment ----

const daysUntilSilent = 45

func (t *Tx) awaitingPayment(tr *Trip) (Next, *Call, error) {
	st := &tr.State
	c, err := t.claim(tr, st.ClaimID)
	if err != nil {
		return Next{}, nil, err
	}
	if c.SentOn == nil {
		return Next{}, nil, fmt.Errorf("claim %s is waiting for payment but was never sent", c.ID)
	}
	if oneOf(c.Status, "paid", "denied") {
		n, err := t.afterAnswer(tr, c)
		return n, nil, err
	}
	agency, on := t.Agency.ID, t.Today.Format(time.DateOnly)
	var got *ClaimAnswer
	return Next{}, &Call{Service: serviceOf[AwaitingPayment],
		Do: func(ctx context.Context) (err error) {
			id, by := c.askFor()
			got, err = t.svc.Out.Answer(ctx, agency, id, by, on)
			if got != nil {
				got.ClaimID = c.ID
			}
			return
		},
		Then: func(t *Tx, tr *Trip, _ error) (Next, error) {
			if got != nil {
				return t.applyAnswer(tr, got)
			}
			c, err := t.claim(tr, tr.State.ClaimID)
			if err != nil {
				return Next{}, err
			}
			if c.ForwardedFrom != "" && days(*c.SentOn, t.Today) >= daysUntilForwarded && tr.State.WaitUntil <= on {
				return stuck("forwarded_silent", "On %s the first payer said it passed this claim on to %s, and %s has not answered. Call %s. Bill it yourself only if it never got the claim.",
					c.SentOn.Format(time.DateOnly), c.Payer.Name, c.Payer.Name, c.Payer.Name), nil
			}
			if days(*c.SentOn, t.Today) >= daysUntilSilent && tr.State.WaitUntil <= on {
				return stuck("payer_silent", "%s has not answered since %s. Call them.", c.Payer.Name, c.SentOn.Format(time.DateOnly)), nil
			}
			return waitUntil(t.Now.AddDate(0, 0, 3)), nil
		}}, nil
}

func (a *ClaimAnswer) check() error {
	if !oneOf(a.Result, "paid", "denied") {
		return bad("bad_value", "result must be paid or denied.")
	}
	if a.Result == "denied" && !oneOf(a.DenialReason, "not_covered", "not_medically_necessary", "provider_error", "coverage_inactive", "other") {
		return bad("bad_value", "denial_reason must be not_covered, not_medically_necessary, provider_error, coverage_inactive or other.")
	}
	for _, v := range []int64{a.Paid, a.Adjustment, a.Deductible, a.Coinsurance, a.Copay} {
		if v < 0 {
			return bad("bad_amount", "Amounts are whole cents, zero or more.")
		}
	}
	if _, err := time.Parse(time.DateOnly, a.AnsweredOn); err != nil {
		return bad("bad_date", "answered_on must be a date written YYYY-MM-DD.")
	}
	return nil
}

// applyAnswer saves a payer's decision on the claim being worked.
func (t *Tx) applyAnswer(tr *Trip, a *ClaimAnswer) (Next, error) {
	if err := a.check(); err != nil {
		return stuck("answer_unclear", "The payer's answer cannot be used: %s", err), nil
	}
	c, err := t.claim(tr, a.ClaimID)
	if err != nil {
		return Next{}, err
	}
	if sum := a.Paid + a.Adjustment + a.Deductible + a.Coinsurance + a.Copay; a.Result == "paid" && sum != c.Charge {
		return stuck("answer_unclear", "The payer's amounts add up to %s, but the claim is %s.", Dollars(sum), Dollars(c.Charge)), nil
	}
	if a.Result == "denied" && a.Paid != 0 {
		return stuck("answer_unclear", "The payer denied the claim but also paid %s.", Dollars(a.Paid)), nil
	}
	on, _ := time.Parse(time.DateOnly, a.AnsweredOn)
	if err := t.exec(`UPDATE claims SET status=$3, answered_on=$4, paid_cents=$5, adjustment_cents=$6, deductible_cents=$7, coinsurance_cents=$8, copay_cents=$9,
		denial_reason=$10, denial_text=$11, forwarded=$12 WHERE agency_id=$1 AND claim_id=$2`, t.Agency.ID, c.ID, a.Result, on, a.Paid, a.Adjustment, a.Deductible, a.Coinsurance, a.Copay, a.DenialReason, a.DenialText, a.Forwarded); err != nil {
		return Next{}, err
	}
	if err := t.audit(tr.ID, "worker", "claim."+a.Result, map[string]any{"claim_id": c.ID, "paid_cents": a.Paid, "denial_reason": a.DenialReason}); err != nil {
		return Next{}, err
	}
	if err := t.emit(tr.ID, "claim.answered", map[string]any{"claim_id": c.ID, "result": a.Result, "paid_cents": a.Paid, "denial_reason": a.DenialReason}); err != nil {
		return Next{}, err
	}
	if c, err = t.claim(tr, c.ID); err != nil {
		return Next{}, err
	}
	return t.afterAnswer(tr, c)
}

// afterAnswer says where a claim goes once its payer has decided.
func (t *Tx) afterAnswer(tr *Trip, c *Claim) (Next, error) {
	if tr.State.CheckChart {
		tr.State.CheckChart = false
		return stuck("chart_changed", "The chart changed while claim %s was out, and the payer has now answered it. Send a corrected claim or keep this one.", c.ID), nil
	}
	if c.Status == "denied" {
		return goTo(Appeal, "denied: "+c.DenialText), nil
	}
	if c.Deductible+c.Coinsurance+c.Copay > 0 && tr.State.Payer+1 < len(tr.Chart.Payers) {
		tr.State.Payer++
		if note := "paid; the next payer is " + tr.payer().Name; !c.Forwarded {
			return goTo(InsuranceReview, note), nil
		} else {
			tr.State.Forwarded, tr.State.ForwardedTo = c.ID, tr.payer().key()
			return goTo(InsuranceReview, note+", and it has the claim already"), nil
		}
	}
	return goTo(Invoicing, "paid "+Dollars(c.Paid)), nil
}

// ---- appeal ----

func (t *Tx) appeal(tr *Trip) (Next, error) {
	st := &tr.State
	if st.AppealReady {
		return goTo(Transmission, ""), nil
	}
	c, err := t.claim(tr, st.ClaimID)
	if err != nil {
		return Next{}, err
	}
	if c.DenialReason == "coverage_inactive" { // no argument to have: find who does cover it
		list := slices.Clone(tr.Chart.Payers)
		if st.Payer < len(list) {
			list[st.Payer].Active = ptr(false)
			if err := tr.fix("payers", list); err != nil {
				return Next{}, err
			}
		}
		st.Payer++
		return goTo(InsuranceReview, "that coverage was not active; looking for another"), nil
	}
	by := "Check the payer's letter for the last day to appeal."
	if c.Payer.Kind == Medicare && c.AnsweredOn != nil {
		by = "Medicare takes appeals until " + c.AnsweredOn.AddDate(0, 0, appealDays).Format(time.DateOnly) + "."
	} else if last := tr.appealBy(c); last != nil {
		by = "By the contract, appeals are taken until " + last.Format(time.DateOnly) + "."
	}
	return stuck("denied", "%s denied %s: %s (%s). %s", c.Payer.Name, Dollars(c.Charge), c.DenialText, words(c.DenialReason), by), nil
}
