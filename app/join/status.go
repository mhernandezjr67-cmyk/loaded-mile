package join

import (
	"context"
	"encoding/json"
	"log/slog"

	"loadedmile/app/parts"
)

// stand is what a payer last said about one claim, and when we asked.
type stand struct {
	parts.ClaimStatus
	Day string `json:"day"` // the agency's date when we asked
}

const (
	asksAtOnce    = 40 // questions to payers in one round of work
	daysToAskOver = 14 // when the payer gave no day to look again
)

// due says whether the payer should be asked now. A nil stand was never asked.
func (s *stand) due(today string) bool {
	if s == nil {
		return true
	}
	again := s.LookAgain
	if again == "" {
		again = addDays(s.Day, daysToAskOver)
	}
	return today >= again
}

// quiet says that the payer has the claim and nobody has to do anything yet.
func (s *stand) quiet(today string) bool {
	return s != nil && s.Next == "wait" && !s.Slow && today < s.LookAgain
}

// askStands asks silent payers what became of a claim, by the coverage part's
// question 276, before a person has to phone. It posts nothing and sends no claim
// again: money counts only when the payment file and the bank have it.
func (a *App) askStands(ctx context.Context, agency string, trips []string) (did int, err error) {
	ask, ok := a.Cover.(parts.ClaimStatuses)
	if !ok {
		return 0, nil
	}
	if err := a.In(ctx, agency, func(t *Tx) error { // the app's own questions, beside core's
		more, err := rowsOf[string](t, "SELECT trip_id FROM trips WHERE agency_id=$1 AND record ? 'ask_stand'", agency)
		trips = append(trips, more...)
		return err
	}); err != nil {
		return 0, err
	}
	for _, id := range trips {
		if did >= asksAtOnce || ctx.Err() != nil {
			break
		}
		var q *parts.StatusQuestion
		filing := ""
		if err := a.In(ctx, agency, func(t *Tx) (err error) {
			q = nil
			tr, err := t.trip(id)
			if err != nil || tr == nil {
				return err
			}
			if q, filing, err = tr.statusQuestion(); err != nil || q != nil || !tr.Rec.AskStand {
				return err
			}
			tr.Rec.AskStand = false // there is nothing to ask any more
			tr.wake(t.Now)
			return tr.save()
		}); err != nil {
			return did, err
		}
		if q == nil {
			continue
		}
		got, err := ask.Status(ctx, *q)
		if err != nil {
			no, refused := parts.IsRefused(err)
			if !refused {
				slog.Warn("a payer could not be asked about a claim; trying again later", "trip", id, "error", err)
				continue
			}
			got = &parts.ClaimStatus{Status: "cannot_ask", Next: "person"} // nobody can answer this here, and saying so helps no one
			if no.Code == "bad_question" {
				slog.Warn("coverage does not take the question about a claim", "trip", id, "why", no.Text)
			}
		}
		if err := a.In(ctx, agency, func(t *Tx) error {
			tr, err := t.trip(id)
			if err != nil || tr == nil {
				return err
			}
			if tr.Rec.Stands == nil {
				tr.Rec.Stands = map[string]*stand{}
			}
			tr.Rec.Stands[filing], tr.Rec.AskStand = &stand{*got, t.Today}, false
			tr.wake(t.Now)
			if got.Status != "cannot_ask" {
				if err := tr.step("the payer", "claim.status", map[string]any{"claim_id": filing, "status": got.Status, "why": got.Why}); err != nil {
					return err
				}
			}
			return tr.save()
		}); err != nil {
			return did, err
		}
		did++
	}
	return did, nil
}

// statusQuestion is the question about the claim a trip waits for. Nil when it
// was asked lately, or when no payer has it.
func (tr *Trip) statusQuestion() (*parts.StatusQuestion, string, error) {
	t := tr.t
	if tr.Rec.LetterOn != "" && t.Today < addDays(tr.Rec.LetterOn, daysForAppeal) {
		return nil, "", nil // it has answered, and we wrote back
	}
	f, err := tr.waitedFor()
	if err != nil || f == nil || !tr.Rec.Stands[f.ID].due(t.Today) {
		return nil, "", err
	}
	x, err := tr.facts()
	if err != nil {
		return nil, "", err
	}
	p := t.Agency.Payer(f.Payer)
	number, err := t.knownAs(tr.ID, f.Payer)
	if err != nil || p == nil {
		return nil, "", err
	}
	q := &parts.StatusQuestion{AgencyID: t.Agency.AgencyID, TripID: tr.ID, ClaimID: number, PayerID: p.PayerID, LastName: x.Patient.LastName, FirstName: x.Patient.FirstName,
		BirthDate: string(x.Patient.BirthDate), Sex: x.Patient.Sex, ServiceDate: string(x.DateOfService)}
	for _, y := range x.Payers {
		if y.OfficeAllyID != p.OfficeAllyID {
			continue
		}
		q.MemberID = y.MemberID
		if s := y.Subscriber; s != nil { // the payer keeps the claim under the policy holder
			q.LastName, q.FirstName, q.BirthDate, q.Sex = s.LastName, s.FirstName, string(s.BirthDate), s.Sex
		}
	}
	// A claim with several rides, or one that the first payer passed on, is known by its own dates and total.
	if err := t.QueryRow(t.ctx, `SELECT coalesce(sum(charge_cents),0)::bigint FROM filings WHERE agency_id=$1 AND $2 IN (filing_id, joined)`, t.Agency.AgencyID, number).Scan(&q.ChargeCents); err != nil {
		return nil, "", err
	}
	if err := t.QueryRow(t.ctx, `SELECT coalesce(sent_on::text,''), coalesce(accepted_on::text,'') FROM filings WHERE agency_id=$1 AND filing_id=$2`, t.Agency.AgencyID, number).Scan(&q.SentOn, &q.AcceptedOn); err != nil {
		return nil, "", err
	}
	if q.SentOn == "" || q.MemberID == "" || q.ChargeCents <= 0 {
		return nil, "", nil
	}
	return q, f.ID, nil
}

// waitedFor is the claim that core waits for: the newest one that still counts,
// when a payer has it and has not decided.
func (tr *Trip) waitedFor() (*filing, error) {
	list, err := tr.t.filings("trip_id=$2 AND status NOT IN ('replaced','given_up')", tr.ID)
	if err != nil {
		return nil, err
	}
	var f *filing
	for _, x := range list {
		if f == nil || x.Cover > f.Cover || x.Cover == f.Cover && x.Attempt > f.Attempt {
			f = x
		}
	}
	if f == nil || len(f.Answer) > 0 {
		return nil, nil
	}
	switch f.Status {
	case "sent", "received", "at_payer", "accepted", "crossed_over":
		return f, nil
	}
	return nil, nil
}

// stands gives the newest word of the payer for each trip in core's care.
func (t *Tx) stands() (map[string]*stand, error) {
	rows, err := t.Query(t.ctx, `SELECT DISTINCT ON (f.trip_id) f.trip_id, t.record->'stands'->f.filing_id FROM filings f JOIN trips t USING (agency_id, trip_id)
		WHERE f.agency_id=$1 AND t.stage='in_core' AND t.record ? 'stands' AND f.status NOT IN ('replaced','given_up') ORDER BY f.trip_id, f.cover DESC, f.attempt DESC`, t.Agency.AgencyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*stand{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var s *stand
		if len(raw) > 0 && json.Unmarshal(raw, &s) == nil && s != nil {
			out[id] = s
		}
	}
	return out, rows.Err()
}
