package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"loadedmile/facilities/internal/owes"
)

// Line is one line of a charge.
type Line struct {
	What  string `json:"what"`
	How   string `json:"how"`
	Cents int64  `json:"amount_cents"`
}

type tripRow struct {
	TripID, ServiceDate, Patient, Level string
	Miles                               int64
	Facts                               []byte
	State                               string
	Verdict                             []byte
}

// released is a person's word, given with a credit, that a facility never owed for a trip.
type released struct {
	FacilityID string `json:"facility_id"`
	Why        string `json:"why"`
	By         string `json:"by"`
}

type said struct {
	decision *decision
	released *released
}

// overlay lays what people answered over what the feed says.
func overlay(f *owes.Facts, field string, value []byte) error {
	switch field {
	case "purpose":
		return json.Unmarshal(value, &f.Purpose)
	case "back_by_midnight":
		return json.Unmarshal(value, &f.BackByMidnight)
	case "medically_necessary":
		return json.Unmarshal(value, &f.MedicallyNecessary)
	case "severely_disabled":
		return json.Unmarshal(value, &f.SeverelyDisabled)
	case "requested_by":
		return json.Unmarshal(value, &f.RequestedBy)
	case "stays":
		f.Stays = nil
		return json.Unmarshal(value, &f.Stays)
	case "agreement":
		f.Agreement = nil
		return json.Unmarshal(value, &f.Agreement)
	case "documents": // papers people found are added to those of the feed
		var d []owes.Document
		err := json.Unmarshal(value, &d)
		f.Documents = append(f.Documents, d...)
		return err
	}
	return fmt.Errorf("unknown answer %q", field)
}

type decision struct {
	Who        string `json:"who"`
	FacilityID string `json:"facility_id"`
	Why        string `json:"why"`
	By         string `json:"by"`
}

// facts reads a trip with everything people said about it.
func (t *Tx) facts(id string, lock bool) (*tripRow, *owes.Facts, *said, error) {
	sql := "SELECT trip_id, service_date::text, patient, level, miles_tenths::bigint, facts, state, verdict FROM trips WHERE agency_id=$1 AND trip_id=$2"
	if lock {
		sql += " FOR UPDATE"
	}
	rows, err := rowsOf[tripRow](t, sql, t.Agency.ID, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(rows) == 0 {
		return nil, nil, nil, ErrNotFound
	}
	f, r := &owes.Facts{}, &rows[0]
	if err := json.Unmarshal(r.Facts, f); err != nil {
		return nil, nil, nil, err
	}
	list, err := rowsOf[struct {
		Field string
		Value []byte
	}](t, "SELECT field, value FROM answers WHERE agency_id=$1 AND trip_id=$2 ORDER BY field", t.Agency.ID, id)
	if err != nil {
		return nil, nil, nil, err
	}
	d := &said{}
	for _, a := range list {
		switch a.Field {
		case "decision":
			err = json.Unmarshal(a.Value, &d.decision)
		case "released":
			err = json.Unmarshal(a.Value, &d.released)
		default:
			err = overlay(f, a.Field, a.Value)
		}
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return r, f, d, nil
}

// verdict decides a trip. A person's decision holds only where the rules leave it to a person.
func verdict(f *owes.Facts, p *said) *owes.Verdict {
	v := owes.Decide(f)
	if d := p.decision; v.Who == owes.Person && d != nil {
		v.Who, v.FacilityID, v.Questions = d.Who, d.FacilityID, []owes.Question{}
		v.Say = strings.TrimSuffix(v.Say, ".") + ". " + d.By + " decided: " + d.Why
		v.PayBack = d.Who == owes.Facility && f.Payer.PaidCents > 0
	}
	if r := p.released; r != nil && v.Who == owes.Facility && v.FacilityID == r.FacilityID {
		return &owes.Verdict{Who: owes.Insurer, Rule: "released", Say: "The bill to the facility was taken back. " + r.By + " wrote: " + r.Why, Laws: []owes.Law{}, Questions: []owes.Question{}, Proof: []string{}}
	}
	return v
}

type liveCharge struct {
	ID, FacilityID, InvoiceID string
	Lines                     []byte
	Cents                     int64
	Numbered                  bool
}

// settle decides one trip again and makes its charge agree. The trip's row must exist.
func (t *Tx) settle(id string) (state string, err error) {
	r, f, d, err := t.facts(id, true)
	if err != nil {
		return "", err
	}
	v := verdict(f, d)
	live, err := rowsOf[liveCharge](t, `SELECT c.charge_id, c.facility_id, coalesce(c.invoice_id,''), c.lines,
		c.cents - (SELECT coalesce(sum(k.cents),0) FROM credits k WHERE k.agency_id=c.agency_id AND k.charge_id=c.charge_id AND k.number IS NOT NULL)::bigint, i.number IS NOT NULL FROM charges c
		LEFT JOIN invoices i ON i.agency_id=c.agency_id AND i.invoice_id=c.invoice_id
		WHERE c.agency_id=$1 AND c.trip_id=$2 AND c.kind='trip' AND c.void_at IS NULL AND NOT c.released`, t.Agency.ID, id)
	if err != nil {
		return "", err
	}
	var lines []Line
	var contract string
	switch {
	case v.Who == owes.Insurer:
		state = "insurer"
	case v.Who == owes.Person:
		state = "question"
	case !v.HasProof(f.Documents):
		state = "proof"
	case v.PayBack:
		state = "pay_back"
	default:
		var known bool
		if known, err = t.one("SELECT true FROM facilities WHERE agency_id=$1 AND facility_id=$2", []any{t.Agency.ID, v.FacilityID}, &known); err != nil {
			return "", err
		}
		if known {
			if lines, contract, err = t.price(v, f, r); err != nil {
				return "", err
			}
		}
		if state = "ready"; lines == nil {
			state = "price"
		}
	}
	var cents int64
	for _, l := range lines {
		cents += l.Cents
	}
	if len(live) > 0 {
		c := live[0]
		same := state == "ready" && c.FacilityID == v.FacilityID && c.Cents == cents
		switch {
		case c.Numbered && same:
			state = "billed"
		case c.Numbered:
			state = "changed" // the facility has the bill already: a person credits it or lets it stand
		case same && string(mustJSON(lines)) == string(compactJSON(c.Lines)):
			// nothing to do
		default:
			if err := t.exec("UPDATE charges SET invoice_id=NULL, void_at=$3 WHERE agency_id=$1 AND charge_id=$2", t.Agency.ID, c.ID, t.Now); err != nil {
				return "", err
			}
			live = nil
		}
	}
	if state == "ready" && len(live) == 0 {
		c := newID("chg")
		enclose := ""
		if v.SendCopy != "" {
			for _, x := range f.Documents {
				if x.Kind == v.SendCopy {
					enclose = x.DocumentID
				}
			}
		}
		if err := t.exec(`INSERT INTO charges (agency_id, charge_id, facility_id, trip_id, kind, service_date, patient, lines, cents, why, laws, contract_id, enclose, made_at)
			VALUES ($1,$2,$3,$4,'trip',$5,$6,$7,$8,$9,$10,$11,$12,$13)`, t.Agency.ID, c, v.FacilityID, id, r.ServiceDate, r.Patient, mustJSON(lines), cents, v.Say, mustJSON(v.Laws), contract, enclose, t.Now); err != nil {
			return "", err
		}
	}
	if err := t.exec("UPDATE trips SET verdict=$3, state=$4, facility_id=$5, since=CASE WHEN state=$4 THEN since ELSE $6 END WHERE agency_id=$1 AND trip_id=$2", t.Agency.ID, id, mustJSON(v), state, v.FacilityID, t.Today); err != nil {
		return "", err
	}
	// The part that files claims must hear when a facility owes, and when it does not after all.
	var was owes.Verdict
	json.Unmarshal(r.Verdict, &was) //nolint:errcheck // our own words, or empty for a new trip
	if v.Who == owes.Facility && (was.Who != v.Who || was.FacilityID != v.FacilityID || was.PayBack != v.PayBack) {
		return state, t.tell(newID("evt"), "facility.owes", map[string]any{"trip_id": id, "facility_id": v.FacilityID, "rule": v.Rule, "why": v.Say, "laws": v.Laws, "do_not_bill_patient": true, "pay_back_cents": f.Payer.PaidCents})
	}
	if was.Who == owes.Facility && v.Who == owes.Insurer {
		return state, t.tell(newID("evt"), "trip.back_to_insurance", map[string]any{"trip_id": id, "why": v.Say, "bill_by": owes.BillInsurerBy(f)})
	}
	return state, nil
}

func compactJSON(b []byte) []byte {
	var l []Line
	json.Unmarshal(b, &l) //nolint:errcheck // our own words
	return mustJSON(l)
}

// price works out what a facility owes for a trip. nil means nobody has set a price.
func (t *Tx) price(v *owes.Verdict, f *owes.Facts, r *tripRow) ([]Line, string, error) {
	c, err := t.contractFor(v.FacilityID, r.ServiceDate)
	if err != nil {
		return nil, "", err
	}
	if c == nil && v.FullCharge && f.Payer.BillCents > 0 {
		return []Line{{Levels[r.Level], "The amount of the refused bill, which is enclosed", f.Payer.BillCents}}, "", nil
	}
	if c == nil {
		if c, err = t.contractFor("", r.ServiceDate); err != nil || c == nil {
			return nil, "", err
		}
	}
	base, ok := c.Terms.LevelCents[r.Level]
	if !ok {
		return nil, "", nil
	}
	from := "Our contract"
	if c.FacilityID == "" {
		from = "Our price list"
	}
	lines := []Line{{Levels[r.Level], from, base}}
	if m := (r.Miles*c.Terms.MileCents + 5) / 10; m > 0 {
		lines = append(lines, Line{"Miles with the patient", fmt.Sprintf("%d.%d miles at %s", r.Miles/10, r.Miles%10, Dollars(c.Terms.MileCents)), m})
	}
	return lines, c.ID, nil
}

// Answer is what a person says about a trip: one fact, or a decision where the rules leave it open.
type Answer struct {
	Field string          `json:"field"`
	Value json.RawMessage `json:"value"`
	Why   string          `json:"why"`
}

// AnswerTrip writes an answer down and decides the trip again.
func (s *Service) AnswerTrip(ctx context.Context, w *Who, agency, trip string, a Answer) (state string, err error) {
	if err := w.can(agency, Work); err != nil {
		return "", err
	}
	a.Why = strings.TrimSpace(a.Why)
	if len(a.Why) < 5 || len(a.Why) > 500 {
		return "", bad("reason_missing", "Say how you know, such as who told you and when.")
	}
	return state, s.In(ctx, agency, func(t *Tx) error {
		_, f, _, err := t.facts(trip, true)
		if err != nil {
			return err
		}
		v := owes.Decide(f)
		if a.Field == "decision" {
			d := &decision{}
			if json.Unmarshal(a.Value, d) != nil || d.Who != owes.Facility && d.Who != owes.Insurer || (d.Who == owes.Facility) != (d.FacilityID != "") {
				return bad("bad_answer", "Decide that insurance pays, or name the facility that does.")
			}
			if v.Who != owes.Person || !slices.ContainsFunc(v.Questions, func(q owes.Question) bool { return q.Field == "" }) {
				return clash("not_open", "The rules already answer this one, or need a fact and not a decision.")
			}
			d.Why, d.By = a.Why, w.Name
			a.Value = mustJSON(d)
		} else {
			if a.Field == "documents" { // keep the papers people added before
				var old []byte
				if _, err := t.one("SELECT value FROM answers WHERE agency_id=$1 AND trip_id=$2 AND field='documents'", []any{agency, trip}, &old); err != nil {
					return err
				}
				var before, more []owes.Document
				json.Unmarshal(old, &before) //nolint:errcheck // our own words, or nothing yet
				if json.Unmarshal(a.Value, &more) != nil || len(more) == 0 {
					return bad("bad_answer", "Name the paper.")
				}
				a.Value = mustJSON(append(before, more...))
			}
			g := *f
			if err := overlay(&g, a.Field, a.Value); err != nil {
				return bad("bad_answer", "That answer does not fit the question.")
			}
			if why := checkFacts(&g); why != "" {
				return bad("bad_answer", "That answer does not fit: %s.", why)
			}
		}
		if err := t.exec(`INSERT INTO answers VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (agency_id, trip_id, field) DO UPDATE SET value=excluded.value, why=excluded.why, by_whom=excluded.by_whom, at=excluded.at`,
			agency, trip, a.Field, []byte(a.Value), a.Why, w.Name, t.Now); err != nil {
			return err
		}
		if err := t.log(w.Name, "trip.answered", trip, a); err != nil {
			return err
		}
		state, err = t.settle(trip)
		return err
	})
}
