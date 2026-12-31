package join

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
)

// ---- bringing trips in ----

// pullBookings takes trips from dispatch: the last few days and today.
func (a *App) pullBookings(ctx context.Context, agency string) (did int, err error) {
	if a.Bookings == nil {
		return 0, nil
	}
	ag := a.agency(agency)
	now := a.Clock.Now().In(ag.Location())
	list, err := a.Bookings.Between(ctx, agency, now.AddDate(0, 0, -4).Format(time.DateOnly), now.Format(time.DateOnly))
	if err != nil {
		return 0, fmt.Errorf("dispatch: %w", err)
	}
	for _, b := range list {
		if b.Status != "completed" && b.Status != "cancelled" {
			continue // still on the road
		}
		err := a.In(ctx, agency, func(t *Tx) error {
			// The same booking comes again and again. Look before taking the lock.
			var had []byte
			if ok, err := t.one("SELECT record->'booking' FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{agency, b.TripID}, &had); err != nil {
				return err
			} else if ok && len(had) > 0 {
				var old parts.Booking
				if json.Unmarshal(had, &old) == nil && old.Same(&b) {
					return nil
				}
			}
			tr, err := t.tripOrNew(b.TripID, "dispatch")
			if err != nil {
				return err
			}
			did++
			if tr.Rec.Booking != nil && tr.Stage != WaitingForChart && tr.Stage != Preparing {
				tr.Rec.Booking = &b // our own claim number coming back, or news after billing started
				return tr.save()
			}
			tr.Rec.Booking = &b
			if err := tr.step("dispatch", "booking."+b.Status, map[string]any{"service_date": b.ServiceDate, "level": b.Level, "gaps": b.Gaps}); err != nil {
				return err
			}
			tr.ServiceDate = b.ServiceDate
			if b.Status == "cancelled" {
				return tr.close("cancelled", "the trip was cancelled: "+b.CancelReason)
			}
			tr.Rec.Changed = true
			if tr.Rec.Chart != nil {
				tr.Stage = Preparing
				tr.wake(t.Now)
			} else {
				tr.wake(t.Now.AddDate(0, 0, daysForChart))
			}
			return tr.save()
		})
		if err != nil {
			return did, err
		}
	}
	return did, nil
}

const daysForChart = 5

// pullCharts takes finished charts. The place we read up to is saved together
// with the charts, so a crash neither loses one nor takes one twice.
func (a *App) pullCharts(ctx context.Context, agency string) (did int, err error) {
	if a.Charts == nil {
		return 0, nil
	}
	var after int64
	if err := a.In(ctx, agency, func(t *Tx) error {
		v, err := t.cursor("charts")
		after, _ = strconv.ParseInt(v, 10, 64)
		return err
	}); err != nil {
		return 0, err
	}
	docs, next, err := a.Charts.After(ctx, agency, after)
	if err != nil {
		return 0, fmt.Errorf("charting: %w", err)
	}
	if next == after {
		return 0, nil
	}
	slices.SortFunc(docs, func(x, y parts.ChartDoc) int { return strings.Compare(x.TripID, y.TripID) })
	return len(docs) + 1, a.In(ctx, agency, func(t *Tx) error {
		for i := range docs {
			tr, err := t.tripOrNew(docs[i].TripID, "charting")
			if err != nil {
				return err
			}
			if tr.Rec.Chart != nil && tr.Rec.Chart.LastSeq >= docs[i].LastSeq {
				continue
			}
			what := "chart.finished"
			if tr.Rec.Chart != nil {
				what = "chart.changed"
			}
			tr.Rec.Chart, tr.Rec.Changed = &docs[i], true
			if err := tr.step("charting", what, map[string]any{"last_seq": docs[i].LastSeq}); err != nil {
				return err
			}
			if tr.Stage == WaitingForChart {
				tr.Stage = Preparing
			}
			tr.wake(t.Now)
			if err := tr.save(); err != nil {
				return err
			}
		}
		return t.setCursor("charts", strconv.FormatInt(next, 10))
	})
}

// pullPapers takes what the mailroom read and filed as clear.
func (a *App) pullPapers(ctx context.Context, agency string) (did int, err error) {
	if a.Mail == nil {
		return 0, nil
	}
	list, err := a.Mail.New(ctx, agency)
	if err != nil {
		return 0, fmt.Errorf("mailroom: %w", err)
	}
	for _, p := range list {
		if err := a.In(ctx, agency, func(t *Tx) error { return t.takePaper(p) }); err != nil {
			return did, err
		}
		a.Mail.Took(agency, p.DocID)
		did++
	}
	return did, nil
}

func (t *Tx) takePaper(p parts.Paper) error {
	tag, err := t.Exec(t.ctx, `INSERT INTO papers (agency_id, doc_id, trip_id, kind, body, at) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`,
		t.Agency.AgencyID, p.DocID, p.Match.TripID, p.Kind, mustJSON(p), t.Now)
	if err != nil || tag.RowsAffected() == 0 {
		return err // filed before
	}
	tr, err := t.trip(p.Match.TripID)
	if err != nil {
		return err
	}
	if tr == nil || p.Match.Status != "trip" {
		return t.ask("", ask{Code: "paper_without_trip", Subject: p.DocID, Why: "The mailroom read a " + strings.ReplaceAll(p.Kind, "_", " ") + " and we have no trip " + p.Match.TripID + "."})
	}
	if err := tr.step("mailroom", "paper."+p.Kind, map[string]any{"doc_id": p.DocID}); err != nil {
		return err
	}
	// The mailroom reads names, dates and whether someone signed. It cannot say
	// who the signer is, or what a form it has no name for stands for. Billing
	// rests on both, so a person who has looked at the page says it. Somebody in
	// the mailroom who did look, and said who signed, need not be asked again.
	signed := p.Signature != nil && p.Signature.Present == "yes"
	if action := formAction(&p); action != "" && p.Signature.How == "person" && p.Reviewed != nil && p.Reviewed.By != "" {
		if err := tr.confirmPaper(p.DocID, action, nil, p.Reviewed.By); err == nil {
			tr.wake(t.Now)
			return tr.save()
		} else if _, ok := parts.IsRefused(err); !ok {
			return err
		}
	}
	q := ask{Code: "paper_to_read", Subject: "paper:" + p.DocID, Why: "A " + strings.ReplaceAll(p.Kind, "_", " ") + " came in the mail for this trip.", Body: map[string]any{"doc_id": p.DocID}}
	switch {
	case p.Kind == "pcs" && signed:
		q.Code, q.Actions = "paper_to_confirm", []string{"attending_physician_signed", "allowed_staff_signed", "not_usable"}
		q.Why = "A physician certification came, signed by " + signerName(p.Fact("signer_name")) + ". Who is that, and does the page say other transport was unsafe?"
	case p.Kind == "signature_form" && signed:
		q.Code, q.Actions = "paper_to_confirm", []string{"patient_signature_form", "someone_signed_for_patient", "not_usable"}
		q.Why = "A signature form came. "
		switch p.Signature.Who {
		case "patient":
			q.Why += "It looks as if the patient signed it. Is that so?"
		case "representative":
			q.Why += "It looks as if " + or(signerName(p.Fact("signer_name")), "somebody") + " signed for the patient"
			if rel := p.Fact("signer_relationship"); rel != "" {
				q.Why += " (" + rel + ")"
			}
			q.Why += ". Who is that, and why could the patient not sign?"
		case "crew":
			q.Why += "It looks as if only the crew signed it. That is not enough by itself. Did the patient or somebody for them sign?"
		default:
			q.Why += "Who signed it?"
		}
	case p.Kind == "other" && signed:
		q.Code, q.Actions = "paper_to_confirm", []string{"patient_signature_form", "not_usable"}
		q.Why = "A signed paper came that the mailroom has no name for. Is it the patient's signature form?"
	}
	return joinErr(tr.save(), t.ask(tr.ID, q))
}

var staffWhoMaySign = []string{"physician_assistant", "nurse_practitioner", "clinical_nurse_specialist", "registered_nurse", "licensed_practical_nurse", "social_worker", "case_manager", "discharge_planner"}

// The people 42 CFR 424.36(b) lets sign for a patient who cannot, in the claims rules' words.
var relationsWhoMaySign = []string{"legal_guardian", "benefits_payee", "arranges_care", "care_agency"}

// formAction is what a signature form says about its signer, as a person would answer it.
func formAction(p *parts.Paper) string {
	if p.Kind != "signature_form" || p.Signature == nil || p.Signature.Present != "yes" {
		return ""
	}
	return map[string]string{"patient": "patient_signature_form", "representative": "someone_signed_for_patient"}[p.Signature.Who]
}

// confirmPaper takes a paper into the trip in the words of the person who read it.
func (tr *Trip) confirmPaper(docID, action string, fields map[string]string, who string) error {
	t := tr.t
	var raw []byte
	if ok, err := t.one("SELECT body FROM papers WHERE agency_id=$1 AND doc_id=$2", []any{t.Agency.AgencyID, docID}, &raw); err != nil || !ok {
		return joinErr(err, no("nothing_waiting", "There is no paper %s.", docID))
	}
	var p parts.Paper
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	k := Paper{DocID: docID, Kind: "pcs", Date: p.Source.ReceivedOn, Facts: map[string]string{"signer_name": signerName(p.Fact("signer_name")), "signed_on": p.Signature.SignedOn, "read_by": who}}
	if k.Facts["signed_on"] == "" {
		k.Facts["signed_on"] = p.Fact("signature_date")
	}
	switch action {
	case "attending_physician_signed":
		k.Facts["signer_role"] = "attending_physician"
	case "allowed_staff_signed":
		if k.Facts["signer_role"] = fields["role"]; !slices.Contains(staffWhoMaySign, fields["role"]) {
			return no("need_role", "Say in \"role\" who signed: %s. Use this only when the page or the file shows that the physician could not sign and that the signer knew the patient.", strings.Join(staffWhoMaySign, ", "))
		}
	case "patient_signature_form":
		k.Kind = "signature"
		if k.Facts["signer_name"] == "" || p.Kind == "signature_form" {
			k.Facts["signer_name"] = signerName(p.Fact("patient_name"))
		}
	case "someone_signed_for_patient":
		k.Kind = "signature"
		said := or(strings.TrimSpace(fields["relationship"]), p.Fact("signer_relationship"))
		rel := said
		if !slices.Contains(relationsWhoMaySign, rel) {
			rel = parts.Relation(said)
		}
		why, name := or(strings.TrimSpace(fields["why"]), p.Fact("why_patient_could_not_sign")), or(strings.TrimSpace(fields["signer_name"]), k.Facts["signer_name"])
		if rel == "" || why == "" || name == "" {
			return no("need_signer", "Say in \"fields\" who signed (\"signer_name\"), what they are to the patient (\"relationship\": %s, or a word like daughter), and why the patient could not sign (\"why\").", strings.Join(relationsWhoMaySign, ", "))
		}
		k.Facts["signer_name"], k.Facts["relationship"], k.Facts["why"] = name, rel, why
	}
	tr.Rec.Papers, tr.Rec.Changed = append(tr.Rec.Papers, k), true
	return nil
}

// signerName turns the mailroom's "Last, First Middle" around.
func signerName(s string) string {
	last, first, ok := strings.Cut(s, ",")
	if !ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(first) + " " + strings.TrimSpace(last)
}

func joinErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// ---- getting a trip ready for core ----

// Holds that core works on by itself: it asks for the paper or the authorization.
var coreChases = []string{"pcs", "signature", "authorization"}

// question asks who covers the patient, with what the crew wrote down.
func (tr *Trip) question(f *Facts) parts.CoverageQuestion {
	p := &f.Patient
	q := parts.CoverageQuestion{AgencyID: tr.t.Agency.AgencyID, TripID: tr.ID, LastName: p.LastName, FirstName: p.FirstName, BirthDate: string(p.BirthDate), Sex: p.Sex, ServiceDate: string(f.DateOfService)}
	if c, err := parts.TranslateChart(tr.t.Agency, tr.ID, tr.Rec.Chart.Doc); err == nil {
		q.PayerName, q.MemberID = c.PayerName, c.MemberID
	}
	if b := tr.Rec.Booking; b != nil && q.MemberID == "" {
		q.MemberID = b.MemberID
		if b.PayerName != nil {
			q.PayerName = *b.PayerName
		}
	}
	if b := tr.Rec.Booking; b != nil && b.PayerName != nil && b.MemberID != "" && clean(b.MemberID) != clean(q.MemberID) {
		q.OtherCards = append(q.OtherCards, parts.Card{PayerName: *b.PayerName, MemberID: b.MemberID}) // whoever booked the ride read another card
	}
	for i, c := range append(slices.Clone(tr.Rec.Cards), tr.Rec.Card) {
		if c == nil {
			continue
		}
		switch {
		case c.PayerName+c.MemberID == "": // the card was right and the name was not
		case q.MemberID != "" && (c.Another || i > 0 && c.PayerName != ""): // one insurance's card never takes the place of another's
			q.OtherCards = append(q.OtherCards, c.Card) // with the name on it: she married, and only one payer knows
			q.BirthDate = or(c.BirthDate, q.BirthDate)
			continue
		default:
			q.PayerName, q.MemberID = or(c.PayerName, q.PayerName), c.MemberID
		}
		q.LastName, q.FirstName, q.BirthDate = or(c.LastName, q.LastName), or(c.FirstName, q.FirstName), or(c.BirthDate, q.BirthDate)
	}
	return q
}

// newCard is what a person read off a card, or heard from the patient, after
// coverage could not settle who pays.
type newCard struct {
	parts.Card
	Another   bool   `json:"another,omitempty"` // a second card, beside the one on the chart
	BirthDate string `json:"birth_date,omitempty"`
}

// takeCard is a person's answer to a coverage question: another card, or word
// that there is no such insurance.
func (tr *Trip) takeCard(who string, r Reply, problems []parts.CoverProblem) error {
	f := map[string]string{}
	for k, v := range r.Fields {
		f[k] = strings.TrimSpace(v)
	}
	if tr.Stage == Preparing {
		tr.Rec.Coverage, tr.Rec.Changed = nil, true // the trip may have been looked at already
	} else {
		tr.Rec.AskCover = true
	}
	if r.Action == "new_card" {
		if d := f["birth_date"]; d != "" {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				return no("bad_date", "Write the birth date like 1950-01-31.")
			}
		}
		if f["member_id"]+f["payer_name"]+f["last_name"]+f["first_name"]+f["birth_date"] == "" {
			return no("need_card", "Give what the card says in \"fields\": payer_name and member_id, and the name or birth_date when the chart has them wrong.")
		}
		if old := tr.Rec.Card; old != nil {
			tr.Rec.Cards = append(tr.Rec.Cards, old)
		}
		tr.Rec.Cards = slices.DeleteFunc(tr.Rec.Cards, func(c *newCard) bool { return c.PayerName == "" || strings.EqualFold(c.PayerName, f["payer_name"]) })
		tr.Rec.Card = &newCard{Card: parts.Card{PayerName: f["payer_name"], MemberID: f["member_id"], LastName: f["last_name"], FirstName: f["first_name"]}, Another: f["another"] == "yes", BirthDate: f["birth_date"]}
		return nil
	}
	id := f["problem_id"]
	if id == "" && len(problems) == 1 {
		id = problems[0].ProblemID
	}
	if !slices.ContainsFunc(problems, func(p parts.CoverProblem) bool { return p.ProblemID == id && id != "" }) {
		return no("which_problem", "Say in \"fields\" which problem_id you mean. There are %d.", len(problems))
	}
	if len(strings.Fields(r.Words)) < 3 {
		return no("need_words", "Say in \"words\" how you know. Coverage keeps the reason.")
	}
	if slices.ContainsFunc(problems, func(p parts.CoverProblem) bool { return p.ProblemID == id && p.Code == "insurance_not_asked" }) {
		tr.Rec.Asked = append(tr.Rec.Asked, "insurance") // the same question as our own, and it has its answer
	}
	tr.Rec.Rulings = append(tr.Rec.Rulings, parts.Ruling{AgencyID: tr.t.Agency.AgencyID, ProblemID: id, Person: who, Date: tr.t.Today, Reason: r.Words})
	return nil
}

// coverQuestion says whether a full coverage search is needed first. Searching
// is a talk with the outside, so it happens between two transactions.
func (a *App) coverQuestion(ctx context.Context, agency, trip string) (q *parts.CoverageQuestion, err error) {
	err = a.In(ctx, agency, func(t *Tx) error {
		q = nil
		tr, err := t.trip(trip)
		if err != nil || tr == nil || tr.Stage != Preparing || tr.Rec.Chart == nil || tr.Rec.Coverage != nil {
			return err
		}
		f, err := tr.facts()
		if err != nil {
			return err
		}
		if parts.Rode(f.Outcome) && f.Patient.LastName != "" && f.Patient.BirthDate != "" {
			x := tr.question(f)
			q = &x
		}
		return nil
	})
	return
}

// prepare turns a finished chart into a trip core can run with, or asks a person
// for the one fact that stands in the way.
func (tr *Trip) prepare() error {
	t, r := tr.t, &tr.Rec
	f, err := tr.facts()
	if err != nil {
		return err
	}
	need := []ask{}
	fix := []string{"fix", "close"}
	if len(f.Review) > 0 {
		need = append(need, ask{Code: "chart_needs_review", Subject: "chart", Why: "Charting says this chart must be looked at first: " + strings.ReplaceAll(strings.Join(f.Review, ", "), "_", " ") + ".", Actions: []string{"accept", "close"}})
		if slices.Contains(r.Asked, "chart accepted") {
			need = need[:0]
		}
	}
	for _, id := range f.Unknown {
		need = append(need, ask{Code: "unknown_payer", Subject: id, Why: "Payer " + id + " covers the patient but is not on the agency's payer list.", Actions: []string{"close"}})
	}
	if !parts.Rode(f.Outcome) {
		if t.Agency.BillsNoTransport && f.NoRide != "" {
			need = append(need, ask{Code: "no_transport", Subject: "outcome", Why: "Nobody was carried, and this agency bills some of those: " + f.NoRide + ".", Actions: []string{"close"}})
		}
	} else if len(need) == 0 {
		why, twins, plans, err := tr.look(f)
		if err != nil {
			return err
		}
		if need, err = tr.askPlans(plans); err != nil {
			return err
		}
		if twins {
			fix = []string{"separate_trips", "fix", "close"}
		}
		if len(f.Payers) == 0 && why == "" && !f.PaysAlone && !slices.Contains(r.Asked, "insurance") {
			named := "The chart names no insurance, and a search found none."
			if f.Card != "" {
				named = "The chart names " + f.Card + ", and the search found no insurance in force that day."
			}
			need = append(need, ask{Code: "insurance_unknown", Subject: "insurance", Why: named + " Before the patient gets a bill for all of it, ask the hospital for its face sheet, or ask the patient. Give the card you find, or answer done if there is none.", Actions: []string{"new_card", "done"}})
		}
		if why != "" {
			need = append(need, ask{Code: "missing_facts", Subject: "facts", Why: why, Actions: fix})
		}
	}
	if err := tr.asks("prepare", need); err != nil {
		return err
	}
	if len(need) == 0 && len(r.WaitsFor) > 0 {
		r.Changed = false
		return tr.step("the program", "waits_for_plan", map[string]any{"for": r.WaitsFor})
	}
	if len(need) > 0 {
		r.Changed = false
		return tr.step("the program", "needs_person", map[string]any{"why": need[0].Why})
	}
	body, err := tr.forCore(f)
	if err != nil {
		return err
	}
	r.Changed = false
	mark := sum(string(body))
	if mark == r.GivenSum {
		return nil // nothing core would see differently
	}
	r.Given++
	r.GivenSum, r.CoreKnows = mark, tr.Person
	if parts.Rode(f.Outcome) {
		if r.GivenKey, err = tr.coreKey(f); err != nil {
			return err
		}
	}
	id := fmt.Sprintf("join-%s-%d", tr.ID, r.Given)
	if len(id) > 64 {
		id = fmt.Sprintf("join-%s-%d", sum(tr.ID), r.Given)
	}
	if err := t.send("core_trip", id, tr.ID, map[string]any{"message_id": id, "trip": json.RawMessage(body)}); err != nil {
		return err
	}
	if tr.Stage == Preparing {
		tr.Stage = InCore
	}
	return tr.step("the program", "handed_to_core", map[string]any{"version": r.Given, "payers": r.Order})
}

// look runs the claims rules once before core starts. It returns what only a
// person can supply. What core chases itself is not a reason to stop. twins says
// that the trip looks like another one of that day, and a person must compare them.
func (tr *Trip) look(f *Facts) (why string, twins bool, plans []ask, err error) {
	t, r := tr.t, &tr.Rec
	r.SelfPay = len(f.Payers) == 0
	if !r.SelfPay && f.Inexact != "" {
		return f.Inexact, false, nil, nil
	}
	if !r.SelfPay {
		skip := []string{tr.ID}
		if len(f.Payers) == 1 && f.Payers[0].Kind == engine.TexasMedicaid {
			var err error
			if skip, err = tr.apartFrom(t.Agency.PayerByOA(f.Payers[0].OfficeAllyID).PayerID); err != nil {
				return "", false, nil, err
			}
		}
		past, err := t.history([]string{tr.Person}, skip)
		if err != nil {
			return "", false, nil, err
		}
		x := f.Trip
		if x.Signature == nil { // core asks for it; do not let it hide other gaps
			x.Signature = signedToday(x.DateOfService)
		}
		res := t.batch([]engine.Trip{x}, past).Check().Results[0]
		list := []string{}
		for _, h := range res.Holds {
			if q := planAsk(h); q != nil {
				plans = append(plans, *q)
			} else if q := tr.lackedAsk(f, h); q != nil {
				plans = append(plans, *q)
			} else if q := tr.addedAsk(h); q != nil {
				plans = append(plans, *q)
			} else if !slices.Contains(coreChases, h.Rule) {
				list = append(list, h.Reason)
				twins = twins || h.Ask != nil && h.Ask.What == engine.SeparateTrips
			}
		}
		if len(list) > 0 || len(plans) > 0 {
			return strings.Join(list, " "), twins, plans, nil
		}
	}
	c, why := t.probe(f)
	if c == nil {
		if f.Inexact != "" { // a code was charted, only not a full one
			why = f.Inexact
		}
		return why, false, nil, nil
	}
	r.Emerg = yes(f.Call.EmergencyLine) && yes(f.Call.ImmediateResponse)
	r.Order = r.Order[:0]
	if !r.SelfPay {
		for _, p := range append([]engine.ClaimPayer{c.Payer}, c.OtherPayers...) {
			r.Order = append(r.Order, t.Agency.PayerByOA(p.OfficeAllyID).PayerID)
		}
	}
	return "", false, nil, nil
}

func signedToday(day engine.Date) *engine.Signature {
	return &engine.Signature{Kind: "patient", SignedDate: day, AuthorizesBilling: ptr(true), AssignsBenefits: ptr(true), ReleasesInformation: ptr(true)}
}

// probe asks the claims rules how the trip would be coded if every paper were
// on file. Papers do not change the code, the miles or the price.
func (t *Tx) probe(f *Facts) (*engine.Claim, string) {
	x := f.Trip
	day := x.DateOfService
	x.PCS = &engine.PCS{SignerName: "probe", SignerRole: "attending_physician", SignerEmployer: "attending_physician", KnowsPatient: ptr(true), SignedDate: day, ObtainedDate: day, CertifiesNecessity: ptr(true)}
	x.Signature = signedToday(day)
	x.Authorizations = nil
	for _, k := range []string{"medicare_rsnat", "texas_medicaid", "plan"} {
		x.Authorizations = append(x.Authorizations, engine.Authorization{Kind: k, Number: "PROBE", Decision: "approved", ValidFrom: day, ValidTo: day, RequestedBy: "facility"})
	}
	if len(x.Payers) == 0 { // nobody to bill, yet the bill still needs a code and miles
		x.Payers = []engine.Payer{{Kind: engine.Commercial, Name: "PROBE", OfficeAllyID: "PROBE", MemberID: "PROBE", Active: ptr(true), Contract: &engine.Contract{Source: "probe",
			FilingLimitDays: ptr(3650), AuthForNonEmergency: ptr(false), PCSForNonEmergency: ptr(false)}}}
	}
	res := t.batch([]engine.Trip{x}, nil).Check().Results[0]
	if res.Claim == nil {
		why := "The claims rules cannot code this trip."
		if len(res.Holds) > 0 {
			why = res.Holds[0].Reason
		}
		return nil, why
	}
	return res.Claim, ""
}

// corePayer is a payer in the form core reads. Core takes qmb_only to mean "a
// Qualified Medicare Beneficiary", while claims means "has nothing but that".
type corePayer struct {
	engine.Payer
	QMB bool `json:"qmb_only"`
}

// forCore writes the trip the way core reads it. Core has a plain coder of its
// own, so the care section is written so that it reaches the same code, miles
// and price as the full claims rules.
func (tr *Trip) forCore(f *Facts) ([]byte, error) {
	t, a := tr.t, tr.t.Agency
	var m map[string]any
	if err := json.Unmarshal(mustJSON(f.Trip), &m); err != nil {
		return nil, err
	}
	if !parts.Rode(f.Outcome) {
		return json.Marshal(m)
	}
	patient := m["patient"].(map[string]any)
	patient["language"], patient["phone"], patient["text_consent"] = "en", f.Phone, false
	c, why := t.probe(f)
	if c == nil {
		return nil, fmt.Errorf("trip %s: %s", tr.ID, why)
	}
	care := map[string]any{"procedures": []any{}, "medications": []any{}}
	switch c.Lines[0].HCPCS {
	case "A0428", "A0429":
	case "A0426", "A0427":
		care["procedures"] = []any{map[string]string{"name": a.Billing.ALSProcedures[0]}}
	default:
		// Core cannot reach A0433 or A0434 alone. Three doses make it ask a person.
		care["medications"] = []any{map[string]any{"name": "care that supports " + c.Lines[0].HCPCS, "administrations": 3}}
	}
	m["care"] = care
	call, _ := m["call"].(map[string]any)
	call["immediate_response"] = yes(f.Call.EmergencyLine) && yes(f.Call.ImmediateResponse)
	m["mileage"] = map[string]any{"charted_miles": json.Number(c.Ambulance.Miles.String())}
	if f.Outcome == engine.DiedBeforeLoading && len(c.Lines) > 1 {
		// Texas Medicaid pays the miles to the pickup, and core bills miles only when
		// somebody was carried. It never tells anyone where to: the claims part writes the claim.
		m["outcome"] = engine.DiedAfterLoading
		to := f.Origin
		to.Kind, to.Name = "hospital", "Nobody was carried. The patient died at the pickup."
		m["destination"] = to
	}
	list := []corePayer{}
	for _, id := range tr.Rec.Order {
		for _, p := range f.Payers {
			if q := a.PayerByOA(p.OfficeAllyID); q != nil && q.PayerID == id {
				x := corePayer{Payer: p}
				x.Eligibility, x.GroupPlan = nil, nil
				for _, cv := range tr.Rec.covers() {
					x.QMB = x.QMB || cv.OfficeAllyID == p.OfficeAllyID && cv.QMB
				}
				list = append(list, x)
			}
		}
	}
	m["payers"] = list
	if len(list) > 1 {
		m["payer_order_proof"] = "coverage search and the claims rules"
	}
	auths := []map[string]string{}
	for _, z := range f.Authorizations {
		kind := map[string]string{"medicare_rsnat": engine.Medicare, "texas_medicaid": engine.TexasMedicaid}[z.Kind]
		if kind == "" && len(list) > 0 {
			kind = list[0].Kind
		}
		auths = append(auths, map[string]string{"kind": kind, "number": z.Number, "decision": z.Decision, "valid_from": string(z.ValidFrom), "valid_to": string(z.ValidTo)})
	}
	m["authorizations"] = auths
	delete(m, "draft")
	return json.Marshal(m)
}

// ---- what core tells us ----

type coreEvent struct {
	EventID  string `json:"event_id"`
	Type     string `json:"type"`
	TripID   string `json:"trip_id"`
	Document string `json:"document"`
	Outcome  string `json:"outcome"`
}

var eventID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

// once saves an event the first time it is seen.
func (t *Tx) event(id, source, typ, trip string, body []byte, forCore bool) (fresh bool, err error) {
	if !eventID.MatchString(id) {
		return false, fmt.Errorf("%s sent an event with no usable event_id", source)
	}
	tag, err := t.Exec(t.ctx, `INSERT INTO events (agency_id, event_id, source, type, trip_id, body, at, core_took_it) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`,
		t.Agency.AgencyID, id, source, typ, trip, body, t.Now, !forCore)
	return err == nil && tag.RowsAffected() == 1, err
}

func (a *App) pullCore(ctx context.Context, agency string) (did int, err error) {
	if last, ok := a.nudged.Load(agency); !ok || a.Clock.Now().Sub(last.(time.Time)) >= time.Hour {
		n, err := a.nudge(ctx, agency)
		if err != nil {
			return n, err
		}
		if did += n; n == 0 { // otherwise look once more
			a.nudged.Store(agency, a.Clock.Now())
		}
	}
	list, err := a.Core.Events(ctx, agency)
	if err != nil {
		return 0, fmt.Errorf("core: %w", err)
	}
	for _, raw := range list {
		var e coreEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			return did, err
		}
		closer := ""
		if e.Type == "trip.finished" && e.Outcome == "closed_by_manager" {
			if closer, err = a.Core.WhoDid(ctx, agency, e.TripID, "close"); err != nil {
				return did, err
			}
		}
		if err := a.In(ctx, agency, func(t *Tx) error {
			fresh, err := t.event(e.EventID, "core", e.Type, e.TripID, raw, false)
			if err != nil || !fresh {
				return err
			}
			tr, err := t.trip(e.TripID)
			if err != nil || tr == nil {
				return err
			}
			switch e.Type {
			case "document.needed":
				{ // each time core asks is a new request
					if err := t.send("letter", "paper-"+tr.ID+"-"+e.EventID, tr.ID, parts.Letter{LetterID: "paper-" + agency + "-" + e.EventID, Kind: "paper_request",
						AgencyID: agency, NPI: t.Agency.Billing.NPI, ClaimNumber: tr.ID, Text: e.Document}); err != nil {
						return err
					}
				}
			case "trip.finished":
				tr.Rec.CoreOutcome, tr.Rec.ClosedBy, tr.Rec.Money = e.Outcome, closer, true
				if tr.Stage != Closed {
					tr.Stage = Settling
				}
				tr.wake(t.Now)
			}
			if err := tr.step("core", e.Type, map[string]any{"document": e.Document, "outcome": e.Outcome}); err != nil {
				return err
			}
			return tr.save()
		}); err != nil {
			return did, err
		}
		a.crash("before telling core we have it")
		if err := a.Core.Ack(ctx, agency, e.EventID); err != nil {
			return did, err
		}
		did++
	}
	return did, nil
}

// nudge gives core the answers it stopped waiting for: once core has asked a
// person about a silent payer, it no longer looks for the answer itself. Only the
// claim core waits for counts: when the second payer is the silent one, the first
// payer's answer is old news, and telling it again and again would never end.
func (a *App) nudge(ctx context.Context, agency string) (did int, err error) {
	tasks, err := a.Core.Tasks(ctx, agency, 100000)
	if err != nil {
		return 0, err
	}
	silent := []string{}
	for _, k := range tasks {
		if k.Reason != "payer_silent" {
			continue
		}
		var raw []byte
		filing := ""
		if err := a.In(ctx, agency, func(t *Tx) error {
			_, err := t.one(`SELECT filing_id, CASE WHEN status IN ('accepted','crossed_over','answered') THEN answer END FROM filings
				WHERE agency_id=$1 AND trip_id=$2 AND status NOT IN ('replaced','given_up') ORDER BY cover DESC, attempt DESC LIMIT 1`, []any{agency, k.TripID}, &filing, &raw)
			return err
		}); err != nil {
			return did, err
		}
		if len(raw) == 0 {
			silent = append(silent, k.TripID)
			continue
		}
		key := agency + "|" + filing
		if at, ok := a.told.Load(key); ok && a.Clock.Now().Sub(at.(time.Time)) < 24*time.Hour {
			continue // core has it and still asks, so a person has to look
		}
		if err := a.Core.Tell(ctx, agency, raw); err != nil {
			return did, fmt.Errorf("core: %w", err)
		}
		a.told.Store(key, a.Clock.Now())
		did++
	}
	n, err := a.askStands(ctx, agency, silent)
	if err != nil {
		return did + n, err
	}
	again, err := a.sendAgain(ctx, agency, tasks)
	return did + n + again, err
}
