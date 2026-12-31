package join

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
)

// This file stands behind core as its "house": eligibility, authorizations, the
// clearinghouse and the payers. Core keeps the trip moving. The claims,
// rulebook and payments parts do the work here. Core's own interface is used as
// it stands, over an address on this machine that only core knows.

// What core sends and expects. The names are core's.
type (
	corePayerAsk struct {
		Kind     string `json:"kind"`
		Name     string `json:"name"`
		PayerID  string `json:"office_ally_payer_id"`
		MemberID string `json:"member_id"`
		Group    string `json:"group_number,omitempty"`
	}
	eligibilityAsk struct {
		AgencyID      string        `json:"agency_id"`
		LastName      string        `json:"last_name"`
		FirstName     string        `json:"first_name"`
		BirthDate     string        `json:"birth_date"`
		DateOfService string        `json:"date_of_service"`
		Payer         *corePayerAsk `json:"payer"`
	}
	eligibilityAnswer struct {
		Active bool       `json:"active"`
		Payer  *coreFound `json:"payer"`
	}
	coreFound struct {
		Kind     string `json:"kind"`
		Name     string `json:"name"`
		PayerID  string `json:"office_ally_payer_id"`
		MemberID string `json:"member_id"`
		QMB      bool   `json:"qmb_only,omitempty"`
		Network  *bool  `json:"in_network,omitempty"`
		Texas    *bool  `json:"texas_regulated_plan,omitempty"`
		Added    string `json:"eligibility_added_date,omitempty"`
	}
	authAsk struct {
		RequestID     string       `json:"request_id"`
		AgencyID      string       `json:"agency_id"`
		TripID        string       `json:"trip_id"`
		Payer         corePayerAsk `json:"payer"`
		DateOfService string       `json:"date_of_service"`
		On            string       `json:"on"`
	}
	authAnswer struct {
		Decision string `json:"decision"`
		Number   string `json:"number"`
		Reason   string `json:"reason"`
	}
	coreLine struct {
		Code        string `json:"code"`
		Modifiers   string `json:"modifiers"`
		Quantity    string `json:"quantity"`
		ChargeCents int64  `json:"charge_cents"`
	}
	sendAsk struct {
		SendID      string       `json:"send_id"`
		Kind        string       `json:"kind"`
		AgencyID    string       `json:"agency_id"`
		ClaimID     string       `json:"claim_id"`
		TripID      string       `json:"trip_id"`
		Frequency   string       `json:"frequency"`
		Replaces    string       `json:"replaces"`
		Payer       corePayerAsk `json:"payer"`
		Lines       []coreLine   `json:"lines"`
		ChargeCents int64        `json:"charge_cents"`
		Letter      string       `json:"letter"`
	}
	sendAnswer struct {
		Status string `json:"status"` // accepted or rejected
		Ref    string `json:"ref"`
		Reason string `json:"reason"`
	}
	// Answer is a payer's decision in core's words: one total for each claim.
	Answer struct {
		MessageID    string `json:"message_id"`
		AgencyID     string `json:"agency_id"`
		ClaimID      string `json:"claim_id"`
		AnsweredOn   string `json:"answered_on"`
		Result       string `json:"result"`
		Paid         int64  `json:"paid_cents"`
		Adjustment   int64  `json:"adjustment_cents"`
		Deductible   int64  `json:"deductible_cents"`
		Coinsurance  int64  `json:"coinsurance_cents"`
		Copay        int64  `json:"copay_cents"`
		DenialReason string `json:"denial_reason"`
		DenialText   string `json:"denial_text"`
	}
)

func answerJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the caller asks again when an answer is lost
}

// House answers core.
func (a *App) House() http.Handler {
	m := http.NewServeMux()
	on := func(route string, f func(r *http.Request, body []byte) (any, error)) {
		m.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			var out any
			if err == nil {
				out, err = f(r, body)
			}
			if err != nil {
				if no, ok := parts.IsRefused(err); ok {
					answerJSON(w, no.Status, map[string]string{"error": no.Code, "message": no.Text})
					return
				}
				if r.Context().Err() == nil {
					slog.Warn("answering core", "route", route, "error", err)
				}
				answerJSON(w, 503, map[string]string{"error": "try_again", "message": err.Error()})
				return
			}
			answerJSON(w, 200, out)
		})
	}
	on("POST /eligibility", func(r *http.Request, body []byte) (any, error) {
		var q eligibilityAsk
		if err := json.Unmarshal(body, &q); err != nil {
			return nil, err
		}
		return a.eligibility(r.Context(), q)
	})
	on("POST /authorizations", func(r *http.Request, body []byte) (any, error) {
		var q authAsk
		if err := json.Unmarshal(body, &q); err != nil {
			return nil, err
		}
		return a.authorize(r.Context(), q)
	})
	on("POST /sends", func(r *http.Request, body []byte) (any, error) {
		var q sendAsk
		if err := json.Unmarshal(body, &q); err != nil {
			return nil, err
		}
		return a.takeSend(r.Context(), q)
	})
	on("GET /sends/{agency}/{send}", func(r *http.Request, _ []byte) (any, error) {
		return a.lookup(r.Context(), r.PathValue("agency"), r.PathValue("send"))
	})
	on("GET /answers/{agency}/{claim}", func(r *http.Request, _ []byte) (any, error) {
		ans, err := a.answerFor(r.Context(), r.PathValue("agency"), r.PathValue("claim"))
		return map[string]any{"answer": ans}, err
	})
	a.patientRoutes(m)
	return m
}

func (a *App) found(ag *parts.Agency, c *parts.Cover) *coreFound {
	p := ag.PayerByOA(c.OfficeAllyID)
	if p == nil {
		return nil
	}
	return &coreFound{Kind: p.Kind, Name: p.Name, PayerID: p.OfficeAllyID, MemberID: c.MemberID, QMB: c.QMB, Network: p.InNetwork, Texas: c.TexasPlan, Added: c.AddedOn}
}

// eligibility answers from the coverage search we already made. Insurance we
// have not heard of, such as a card the patient found later, is looked up now.
func (a *App) eligibility(ctx context.Context, q eligibilityAsk) (*eligibilityAnswer, error) {
	ag := a.agency(q.AgencyID)
	if ag == nil {
		return nil, fmt.Errorf("no agency %q", q.AgencyID)
	}
	person := personKey(&engine.Patient{LastName: q.LastName, FirstName: q.FirstName, BirthDate: engine.Date(q.BirthDate)})
	type hit struct {
		trip   string
		covers []parts.Cover
	}
	var hits []hit
	if err := a.In(ctx, q.AgencyID, func(t *Tx) error {
		hits = nil
		ids, err := rowsOf[string](t, "SELECT trip_id FROM trips WHERE agency_id=$1 AND service_date=$3 AND (person=$2 OR record->>'core_knows'=$2) ORDER BY trip_id", q.AgencyID, person, q.DateOfService)
		if err != nil {
			return err
		}
		for _, id := range ids {
			tr, err := t.trip(id)
			if err != nil {
				return err
			}
			hits = append(hits, hit{id, tr.Rec.covers()})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	same := func(c *parts.Cover) bool {
		p := ag.PayerByOA(c.OfficeAllyID)
		return p != nil && q.Payer != nil && (p.OfficeAllyID == q.Payer.PayerID || q.Payer.PayerID == "" && strings.EqualFold(clean(c.MemberID), clean(q.Payer.MemberID)))
	}
	for _, h := range hits {
		for i := range h.covers {
			if q.Payer == nil || same(&h.covers[i]) {
				return &eligibilityAnswer{true, a.found(ag, &h.covers[i])}, nil
			}
		}
	}
	if q.Payer == nil {
		return &eligibilityAnswer{}, nil // we searched before the trip came here, and there was none
	}
	got, err := a.Cover.Check(ctx, parts.CoverageQuestion{AgencyID: q.AgencyID, LastName: q.LastName, FirstName: q.FirstName, BirthDate: q.BirthDate,
		ServiceDate: q.DateOfService, PayerName: q.Payer.Name, MemberID: q.Payer.MemberID})
	if err != nil {
		return nil, err
	}
	for i := range got.Covers {
		c := &got.Covers[i]
		if !strings.EqualFold(clean(c.MemberID), clean(q.Payer.MemberID)) || ag.PayerByOA(c.OfficeAllyID) == nil {
			continue
		}
		for _, h := range hits {
			if err := a.In(ctx, q.AgencyID, func(t *Tx) error {
				tr, err := t.trip(h.trip)
				if err != nil {
					return err
				}
				tr.Rec.Added = append(tr.Rec.Added, *c)
				if tr.Rec.Coverage != nil {
					tr.Rec.Coverage.CheckedOn = got.CheckedOn
				}
				f, err := tr.facts()
				if err != nil {
					return err
				}
				if why, _, plans, err := tr.look(f); err != nil {
					return err
				} else if why == "" && len(plans) == 0 { // core has it already, so a later correction need not start it over
					if tr.Rec.GivenKey, err = tr.coreKey(f); err != nil {
						return err
					}
				}
				tr.Rec.Money = true
				if err := tr.step("the program", "coverage.added", map[string]any{"payer": ag.PayerByOA(c.OfficeAllyID).Name}); err != nil {
					return err
				}
				return tr.save()
			}); err != nil {
				return nil, err
			}
		}
		return &eligibilityAnswer{true, a.found(ag, c)}, nil
	}
	return &eligibilityAnswer{}, nil
}

func clean(s string) string { return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s)) }

// authorize tells core what the payer has on file. Core asks for every plan;
// a plan whose contract needs none gets a plain yes with no number to file.
func (a *App) authorize(ctx context.Context, q authAsk) (*authAnswer, error) {
	ag := a.agency(q.AgencyID)
	if ag == nil {
		return nil, fmt.Errorf("no agency %q", q.AgencyID)
	}
	p := ag.PayerByOA(q.Payer.PayerID)
	if p == nil { // core has only a name when the patient typed it in
		if err := a.In(ctx, q.AgencyID, func(t *Tx) error {
			tr, err := t.trip(q.TripID)
			if err != nil || tr == nil {
				return err
			}
			for _, c := range tr.Rec.covers() {
				if clean(c.MemberID) == clean(q.Payer.MemberID) {
					p = ag.PayerByOA(c.OfficeAllyID)
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if p == nil {
		return &authAnswer{Decision: "denied", Reason: "the payer is not on the agency's list"}, nil
	}
	if p.AuthNonEmergency != nil && !*p.AuthNonEmergency {
		return &authAnswer{Decision: "approved", Number: "NOT-NEEDED"}, nil
	}
	var question *parts.CoverageQuestion
	if err := a.In(ctx, q.AgencyID, func(t *Tx) error {
		tr, err := t.trip(q.TripID)
		if err != nil || tr == nil {
			return err
		}
		f, err := tr.facts()
		if err != nil {
			return err
		}
		x := tr.question(f)
		question = &x
		return nil
	}); err != nil {
		return nil, err
	}
	if question == nil {
		return nil, fmt.Errorf("no trip %q", q.TripID)
	}
	got, err := a.Cover.Check(ctx, *question)
	if err != nil {
		return nil, err
	}
	for _, c := range got.Covers {
		if c.OfficeAllyID != p.OfficeAllyID || c.Authorization == nil {
			continue
		}
		if z := c.Authorization; z.Decision != "approved" {
			return &authAnswer{Decision: z.Decision, Reason: "the payer's record says " + z.Decision}, nil
		}
		return &authAnswer{Decision: "approved", Number: c.Authorization.Number}, a.In(ctx, q.AgencyID, func(t *Tx) error {
			tr, err := t.trip(q.TripID)
			if err != nil {
				return err
			}
			tr.Rec.Coverage = got
			if err := tr.step("the program", "authorization.found", map[string]any{"payer": p.Name}); err != nil {
				return err
			}
			return tr.save()
		})
	}
	return &authAnswer{Decision: "pending"}, nil
}

// lookup answers "did my send arrive?". A send is saved in the same step as the
// work it starts, so if it is not here it never was.
func (a *App) lookup(ctx context.Context, agency, id string) (any, error) {
	out := struct {
		Found bool `json:"found"`
		sendAnswer
		CompleteThrough time.Time `json:"complete_through"`
	}{CompleteThrough: time.Now()}
	err := a.In(ctx, agency, func(t *Tx) error {
		var raw []byte
		ok, err := t.one("SELECT answer FROM sends WHERE agency_id=$1 AND send_id=$2", []any{agency, id}, &raw)
		if err != nil || !ok {
			return err
		}
		out.Found = true
		return json.Unmarshal(raw, &out.sendAnswer)
	})
	return out, err
}

// takeSend takes a claim or an appeal from core, once.
func (a *App) takeSend(ctx context.Context, q sendAsk) (out *sendAnswer, err error) {
	who := ""
	if q.Kind == "appeal" {
		if who, err = a.Core.WhoDid(ctx, q.AgencyID, q.TripID, "appeal"); err != nil {
			return nil, err
		}
	}
	err = a.In(ctx, q.AgencyID, func(t *Tx) error {
		out = &sendAnswer{}
		if err := t.exec("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", q.AgencyID+"/s/"+q.SendID); err != nil {
			return err
		}
		var raw []byte
		if ok, err := t.one("SELECT answer FROM sends WHERE agency_id=$1 AND send_id=$2", []any{q.AgencyID, q.SendID}, &raw); err != nil {
			return err
		} else if ok {
			return json.Unmarshal(raw, out)
		}
		tr, err := t.trip(q.TripID)
		if err != nil {
			return err
		}
		if tr == nil {
			return fmt.Errorf("core sent a claim for trip %q, which we do not have", q.TripID)
		}
		if q.Kind == "appeal" {
			out, err = tr.takeAppeal(q, who)
		} else {
			out, err = tr.takeClaim(q)
		}
		if err != nil {
			return err
		}
		if err := tr.step("core", q.Kind+"."+out.Status, map[string]any{"claim_id": q.ClaimID, "payer": q.Payer.Name, "reason": out.Reason}); err != nil {
			return err
		}
		if err := tr.save(); err != nil {
			return err
		}
		return t.exec("INSERT INTO sends (agency_id, send_id, claim_id, kind, answer, at) VALUES ($1,$2,$3,$4,$5,$6)", q.AgencyID, q.SendID, q.ClaimID, q.Kind, mustJSON(out), t.Now)
	})
	return out, err
}

func refused(why string, a ...any) *sendAnswer {
	return &sendAnswer{Status: "rejected", Reason: fmt.Sprintf(why, a...)}
}

// takeClaim checks core's claim against the full claims rules and the rulebook
// and puts it in line for the next file. All three must reach the same code,
// miles and price.
func (tr *Trip) takeClaim(q sendAsk) (*sendAnswer, error) {
	t, a := tr.t, tr.t.Agency
	p := a.PayerByOA(q.Payer.PayerID)
	if p == nil {
		for _, c := range tr.Rec.covers() { // core has only a name when the patient typed it in
			if clean(c.MemberID) == clean(q.Payer.MemberID) {
				p = a.PayerByOA(c.OfficeAllyID)
			}
		}
	}
	if p == nil {
		return refused("%s is not on the agency's payer list.", q.Payer.Name), nil
	}
	cover := slices.Index(tr.Rec.Order, p.PayerID)
	if cover < 0 && slices.ContainsFunc(tr.Rec.covers(), func(c parts.Cover) bool { return a.PayerByOA(c.OfficeAllyID) == p }) {
		// The patient found this insurance later, and the claims rules want a fact that
		// nobody needed for a bill to the patient.
		f, err := tr.facts()
		if err != nil {
			return nil, err
		}
		why, _, plans, err := tr.look(f)
		if err != nil {
			return nil, err
		}
		if why == "" && !slices.ContainsFunc(plans, func(q ask) bool { return q.Code != "plan_term" }) {
			tr.plans = plans
			if err := tr.askLaterPlan(); err != nil {
				return nil, err
			}
		}
		if why = stillMissing(why, plans); why != "" {
			return refused("The claims rules hold it: %s", why), nil
		}
		cover = slices.Index(tr.Rec.Order, p.PayerID)
	}
	if cover < 0 {
		return refused("Our coverage search does not show %s for this trip.", p.Name), nil
	}
	var live string
	if ok, err := t.one(`SELECT filing_id FROM filings WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3 AND status IN ('queued','in_file','sent','received','at_payer','accepted','refused','needs_person','crossed_over')`,
		[]any{a.AgencyID, tr.ID, p.PayerID}, &live); err != nil {
		return nil, err
	} else if ok {
		return refused("Claim %s for this trip is still open with %s. Sending another could bill twice.", live, p.Name), nil
	}
	c, res, err := tr.claimNow(cover)
	if err != nil {
		return nil, err
	}
	if c == nil {
		if err := tr.askLaterPlan(); err != nil {
			return nil, err
		}
		return refused("The claims rules hold it: %s", res), nil
	}
	if why := differs(q, c); why != "" {
		return refused("Core and the claims rules disagree: %s.", why), nil
	}
	if tr.Rec.Rates == nil {
		tr.Rec.Rates = map[string]map[string]int64{}
	}
	f, err := tr.facts()
	if err != nil {
		return nil, err
	}
	o, err := t.a.Rules.Look(a, &f.Trip, c)
	if err != nil {
		return nil, err
	}
	if why := o.Disagrees(c); why != "" && cover == 0 {
		return refused("Two rule checks disagree: %s.", why), nil
	}
	if len(o.Rates) > 0 {
		tr.Rec.Rates[p.PayerID] = o.Rates
		if tr.Rec.Fees == nil {
			tr.Rec.Fees = map[string]map[string]parts.Fee{}
		}
		tr.Rec.Fees[p.PayerID] = o.Fees
	}
	var before string
	if _, err := t.one("SELECT filing_id FROM filings WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3 ORDER BY attempt DESC LIMIT 1", []any{a.AgencyID, tr.ID, p.PayerID}, &before); err != nil {
		return nil, err
	}
	why, err := tr.guard(f, c, q.ClaimID, before)
	if err != nil {
		return nil, err
	}
	if why != "" {
		return refused("Compliance stopped it: %s", why), nil
	}
	if err := tr.charge(c); err != nil {
		return nil, err
	}
	status, attempt, frequency, payerNo := "queued", 1, "1", ""
	if err := t.QueryRow(t.ctx, "SELECT count(*)+1 FROM filings WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3", a.AgencyID, tr.ID, p.PayerID).Scan(&attempt); err != nil {
		return nil, err
	}
	if q.Frequency == "7" && p.AcceptsReplacement {
		if payerNo, err = tr.payerNumber(p.PayerID); err != nil {
			return nil, err
		}
		if payerNo != "" {
			frequency = "7"
		}
	}
	if cover > 0 {
		over, err := tr.crossedOver(tr.Rec.Order[cover-1])
		if err != nil {
			return nil, err
		}
		if over {
			status = "crossed_over" // the first payer passed the claim on itself; a second copy would bill twice
		}
	}
	if err := tr.addFiling(q.ClaimID, q.ClaimID, p.PayerID, cover, attempt, frequency, payerNo, status, c); err != nil {
		return nil, err
	}
	if err := t.send("dispatch_claim", "dispatch-"+tr.ID, tr.ID, map[string]string{"claim_id": tr.Claim}); err != nil {
		return nil, err
	}
	if o := tr.Rec.Over; o != nil && cover > 0 {
		o.Back = true
	}
	tr.Rec.Money = true
	tr.wake(t.Now)
	return &sendAnswer{Status: "accepted", Ref: tr.Claim}, nil
}

func (tr *Trip) addFiling(id, coreClaim, payer string, cover, attempt int, frequency, payerNo, status string, c *engine.Claim) error {
	t, agency := tr.t, tr.t.Agency.AgencyID
	var heard int
	if err := t.QueryRow(t.ctx, "SELECT count(DISTINCT body->>'answer_id') FROM postings WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3", agency, tr.ID, payer).Scan(&heard); err != nil {
		return err
	}
	var sent any
	if status == "crossed_over" {
		sent = t.Today
		if attempt == 1 {
			heard = 0 // the payer may already have answered the copy it got from the first payer
		}
	}
	if err := t.route("claim", id); err != nil {
		return err
	}
	if err := t.exec(`INSERT INTO filings (agency_id, filing_id, trip_id, core_claim, payer_id, cover, attempt, frequency, replaces_payer_no, status, engine_id, charge_cents, queued_at, heard, sent_on)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, agency, id, tr.ID, coreClaim, payer, cover, attempt, frequency, payerNo, status, c.ClaimID, c.TotalCents, t.Now, heard, sent); err != nil {
		return err
	}
	if why := tr.onPaper[c.ClaimID]; why != "" && status == "queued" {
		list, err := t.filings("filing_id=$2", id)
		if err != nil {
			return err
		}
		return tr.toMail(list[0], c, why)
	}
	return nil
}

// claimNow runs the full claims rules for one payer in the billing order.
func (tr *Trip) claimNow(cover int) (*engine.Claim, string, error) {
	t := tr.t
	f, err := tr.facts()
	if err != nil {
		return nil, "", err
	}
	if err := tr.adjudicate(&f.Trip, cover); err != nil {
		return nil, "", err
	}
	if f.PatientPaidCents, err = tr.patientPaid(); err != nil { // box 29; core need not hear of it
		return nil, "", err
	}
	skip := []string{tr.ID}
	if cover < len(tr.Rec.Order) {
		if skip, err = tr.apartFrom(tr.Rec.Order[cover]); err != nil {
			return nil, "", err
		}
	}
	past, err := t.history([]string{tr.Person}, skip)
	if err != nil {
		return nil, "", err
	}
	b := t.batch([]engine.Trip{f.Trip}, past)
	res := b.Check().Results[0]
	if res.Claim == nil && res.PaperOnly && len(res.Holds) > 0 {
		why := res.Holds[0].Reason
		b.OnPaper = true
		if res = b.Check().Results[0]; res.Claim != nil {
			if tr.onPaper == nil {
				tr.onPaper = map[string]string{}
			}
			tr.onPaper[res.Claim.ClaimID] = why
		}
	}
	tr.plans = nil
	if res.Claim == nil {
		why := []string{}
		for _, h := range res.Holds {
			why = append(why, h.Reason)
			if q := planAsk(h); q != nil {
				tr.plans = append(tr.plans, *q)
			}
		}
		if len(tr.plans) < len(res.Holds) { // something about the trip itself is missing too
			tr.plans = nil
		}
		return nil, strings.Join(why, " "), nil
	}
	return res.Claim, "", nil
}

// differs compares core's claim with the claims part's claim. Core writes miles
// as text in tenths, the claims part in thousandths, so both become numbers.
func differs(q sendAsk, c *engine.Claim) string {
	if q.ChargeCents != c.TotalCents || len(q.Lines) != len(c.Lines) {
		return fmt.Sprintf("core charges %s and the claims rules %s", Dollars(q.ChargeCents), Dollars(c.TotalCents))
	}
	for i, l := range q.Lines {
		x := c.Lines[i]
		n, err := engine.ParseQuantity(l.Quantity)
		if err != nil || l.Code != x.HCPCS || n != x.Units || l.ChargeCents != x.ChargeCents {
			return fmt.Sprintf("line %d is %s x %s for %s in core and %s x %s for %s in the claims rules", i+1, l.Code, l.Quantity, Dollars(l.ChargeCents), x.HCPCS, x.Units, Dollars(x.ChargeCents))
		}
	}
	return ""
}

// sentClaim is what compliance hears once a claim is saved and on its way.
type sentClaim struct {
	Today string        `json:"today"`
	Claim *engine.Claim `json:"claim"`
}

// guard shows one claim to the compliance part under the number the payer will
// see. An empty answer lets it go. replaces names the claim it corrects.
func (tr *Trip) guard(f *Facts, c *engine.Claim, id, replaces string) (string, error) {
	t, x := tr.t, *c
	x.ClaimID = id
	near, err := tr.neighbours(f)
	if err != nil {
		return "", err
	}
	var apart *parts.Apart
	if s := tr.Rec.Separate; s != nil {
		apart = &parts.Apart{Trips: s.Trips, By: s.By, Words: s.Words}
	}
	payer, drops := c.Payer.OfficeAllyID, ""
	if last := tr.Rec.Tried[payer]; last != id {
		drops = last // core gives each try a number of its own
	}
	if tr.Rec.Tried == nil {
		tr.Rec.Tried = map[string]string{}
	}
	tr.Rec.Tried[payer] = id
	stayed := ""
	if replaces == "" { // the same number again, for a claim that was cleared and then never left
		var here bool
		if err := t.QueryRow(t.ctx, "SELECT EXISTS (SELECT 1 FROM filings WHERE agency_id=$1 AND filing_id=$2 AND sent_on IS NULL)", t.Agency.AgencyID, id).Scan(&here); err != nil {
			return "", err
		}
		if here {
			stayed = "It was cleared, and the claims rules or a person stopped it before a file was made."
		}
	}
	v, err := t.a.Guard.Review(&parts.GuardAsk{Agency: t.Agency, Stayed: stayed, Trip: &f.Trip, Claim: &x, Drops: drops, Narrative: f.Words, SignatureImage: f.Image, Replaces: replaces, Near: near, Late: f.Late, Apart: apart, Today: t.Today})
	if err != nil {
		return "", err
	}
	ask := slices.DeleteFunc(slices.Clone(v.Ask), func(s string) bool {
		return slices.Contains(tr.Rec.Released, s) || slices.Contains(v.Own, s)
	})
	if len(v.Stop)+len(ask) > 0 {
		tr.Rec.Held = ask
		if err := tr.step("compliance", "claim.held", map[string]any{"claim_id": id, "stop": v.Stop, "ask": ask}); err != nil {
			return "", err
		}
		why := strings.Join(v.Stop, " ")
		if len(ask) > 0 {
			why += " A person must decide: " + strings.Join(ask, " ")
			proof, err := tr.corrects(replaces)
			if err != nil {
				return "", err
			}
			if proof != "" {
				why += " Our records say: " + proof
			}
		}
		return strings.TrimSpace(why), nil
	}
	tr.Rec.Held = nil
	if len(v.Ask) > 0 { // a person let these points go; compliance keeps their name
		by, words := tr.Rec.LetGoBy, tr.Rec.LetGoWords
		if by == "" { // nothing but the corrections of one person, who answers for them
			by, words = v.OwnBy, v.OwnWords
		}
		if err := t.a.Guard.Release(t.Agency.AgencyID, id, by, t.Today, words); err != nil {
			return "", err
		}
	}
	delete(tr.Rec.Tried, payer)
	n := fmt.Sprintf("sent-%s-%d", id, tr.steps)
	return "", t.send("compliance_sent", n, tr.ID, sentClaim{t.Today, &x})
}

// gateShut keeps a claim here when compliance refuses it at the last gate:
// something it learned after the first check, such as another trip with the same
// crew at the same time, speaks against it.
func (t *Tx) gateShut(trip string, body []byte, why string) error {
	var m sentClaim
	if err := json.Unmarshal(body, &m); err != nil {
		return err
	}
	tr, err := t.trip(trip)
	if err != nil || tr == nil {
		return err
	}
	list, err := t.filings("filing_id=$2 AND status IN ('queued','in_file')", m.Claim.ClaimID)
	if err != nil {
		return err
	}
	if point, ok := strings.CutPrefix(why, "Waiting for a person. "); ok && !slices.Contains(tr.Rec.Held, point) {
		tr.Rec.Held = append(tr.Rec.Held, point) // so that one answer is enough
	}
	for _, f := range list {
		// A file with other people's claims in it goes on: only a corrected claim, alone in its file, can be here.
		if err := t.exec(`UPDATE files SET status='stuck', note='held by compliance', changed_at=$3 WHERE agency_id=$1 AND status='ready' AND $2 = ANY(claims)
			AND claims <@ (SELECT array_agg(filing_id) FROM filings WHERE agency_id=$1 AND $4 IN (filing_id, joined))`, t.Agency.AgencyID, f.ID, t.Now, f.known()); err != nil {
			return err
		}
		if f.Joined != "" { // one ride of a day stops the claim they share
			lead, err := t.filings("filing_id=$2", f.Joined)
			if err != nil || len(lead) == 0 {
				return joinErr(err, fmt.Errorf("claim %s rides on %s, which is gone", f.ID, f.Joined))
			}
			lead[0].Status = "needs_person"
			o, err := t.trip(lead[0].Trip)
			if err != nil {
				return err
			}
			if err := joinErr(t.saveFiling(lead[0]), o.filingAsk(lead[0], "Compliance stopped trip "+tr.ID+", which is on this claim, at the last gate. "+why), o.save()); err != nil {
				return err
			}
			f.Status = "needs_person"
			if err := joinErr(t.saveFiling(f), tr.step("compliance", "claim.held", map[string]any{"claim_id": f.ID, "stop": []string{why}})); err != nil {
				return err
			}
			continue
		}
		f.Status = "needs_person"
		if err := joinErr(t.saveFiling(f), t.follow(f, map[string]*Trip{tr.ID: tr}), tr.step("compliance", "claim.held", map[string]any{"claim_id": f.ID, "stop": []string{why}}), tr.filingAsk(f, "Compliance stopped it at the last gate. "+why)); err != nil {
			return err
		}
	}
	return tr.save()
}

// corrects helps a person with compliance's question about a corrected claim:
// could the payer pay both? It says what our records know about the first one.
func (tr *Trip) corrects(id string) (string, error) {
	if id == "" {
		return "", nil
	}
	list, err := tr.t.filings("filing_id=$2", id)
	if err != nil || len(list) == 0 {
		return "", err
	}
	f := list[0]
	said, err := tr.answers(f.Payer)
	if err != nil {
		return "", err
	}
	var paid int64
	for _, a := range said {
		for _, p := range a {
			paid += p.PaidCents
		}
	}
	switch {
	case len(said) == 0 && slices.Contains([]string{"refused", "needs_person", "given_up", "queued"}, f.Status):
		return "The payer never took claim " + id + ".", nil
	case len(said) > 0 && paid == 0:
		return "The payer decided claim " + id + " and paid nothing.", nil
	}
	return "", nil
}

// neighbours finds other trips that overlap this one, for the compliance check.
func (tr *Trip) neighbours(f *Facts) ([]parts.Neighbour, error) {
	t := tr.t
	ids, err := rowsOf[string](t, `SELECT trip_id FROM trips WHERE agency_id=$1 AND person=$2 AND service_date=$3 AND trip_id<>$4 AND record->'chart' IS NOT NULL ORDER BY trip_id`,
		t.Agency.AgencyID, tr.Person, tr.ServiceDate, tr.ID)
	if err != nil {
		return nil, err
	}
	out := []parts.Neighbour{}
	for _, id := range ids {
		var raw []byte
		if ok, err := t.one("SELECT record->'chart' FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{t.Agency.AgencyID, id}, &raw); err != nil || !ok {
			return nil, err
		}
		var d parts.ChartDoc
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		o, err := parts.TranslateChart(t.Agency, id, d.Doc)
		if err != nil || o.Trip.PickupTime == "" || o.NoRide != "" {
			continue
		}
		if o.Trip.PickupTime < f.DropoffTime && f.PickupTime < o.Trip.DropoffTime {
			out = append(out, parts.Neighbour{TripID: id, Date: tr.ServiceDate, From: o.Trip.PickupTime, To: o.Trip.DropoffTime, SamePatient: true})
		}
	}
	return out, nil
}

// answerFor gives core the payer's decision once payments and the bank are done with it.
func (a *App) answerFor(ctx context.Context, agency, claim string) (out *Answer, err error) {
	err = a.In(ctx, agency, func(t *Tx) error {
		out = nil
		var raw []byte
		ok, err := t.one("SELECT answer FROM filings WHERE agency_id=$1 AND core_claim=$2 ORDER BY attempt DESC LIMIT 1", []any{agency, claim}, &raw)
		if err != nil || !ok || len(raw) == 0 {
			return err
		}
		return json.Unmarshal(raw, &out)
	})
	return
}
