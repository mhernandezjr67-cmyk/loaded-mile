package join

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/demo/payments"
)

// This file is about money a payer sent without saying clearly whose it is. It is
// held with a question until a person who looked it up names the trip.

// placement is a person's word on whose money one answer is.
type placement struct {
	payments.Placement
	trip string
}

// whoseIsIt are the reasons a person can settle by naming the trip. The others
// need a corrected file or a call to the payer.
var whoseIsIt = []string{"no_claim", "several_claims", "different_patient", "no_patient", "payer_not_on_claim"}

// askHeld keeps one question open for each part of a payment that could not be
// used, and closes those that a later copy of the file or a person settled.
func (t *Tx) askHeld(p *payments.PaymentRecord) error {
	keep := []string{}
	for _, h := range p.Held {
		q := ask{Code: "payment_held", Subject: "payment:" + p.PaymentID + ":" + sum(h.ClaimRef, h.PayerClaimNo, h.Code, fmt.Sprint(h.Line)), Cents: h.AmountCents, Actions: []string{"done"}}
		body := map[string]any{"file": p.FileName, "trace": p.Trace, "payer_id": p.PayerID, "claim_ref": h.ClaimRef, "payer_claim_number": h.PayerClaimNo, "patient_name": h.PatientName, "service_date": h.ServiceDate}
		name := p.PayerID
		if x := t.Agency.Payer(p.PayerID); x != nil {
			name = x.Name
		}
		q.Why = fmt.Sprintf("%s paid %s and it could not be posted: %s. The file gives the patient as %s, the trip as %s and its own claim number as %s.", name, Dollars(h.AmountCents), h.Why, or(h.PatientName, "nobody"), or(h.ServiceDate, "no date"), or(h.PayerClaimNo, "none"))
		if slices.Contains(whoseIsIt, h.Code) {
			q.Actions = []string{"belongs_to", "done"}
			like, err := t.mayBe(p.PayerID, h)
			if err != nil {
				return err
			}
			if len(like) > 0 {
				q.Why += " It may be " + strings.Join(like, " or ") + "."
			}
			body["trip_ids"] = like
		}
		q.Body = body
		keep = append(keep, q.Subject)
		if err := t.ask("", q); err != nil {
			return err
		}
	}
	return t.exec(`UPDATE asks SET closed_at=$3, closed_by='the program', action='settled itself' WHERE agency_id=$1 AND trip_id='' AND code='payment_held' AND closed_at IS NULL AND subject LIKE $2 || '%' AND NOT subject = ANY($4)`,
		t.Agency.AgencyID, "payment:"+p.PaymentID+":", t.Now, keep)
}

func or(s, other string) string {
	if strings.TrimSpace(s) == "" {
		return other
	}
	return s
}

// mayBe names trips that fit what the file does say: billed to this payer, on
// that day or for someone of that name. It only helps a person look.
func (t *Tx) mayBe(payer string, h payments.HeldItem) ([]string, error) {
	last, _, _ := strings.Cut(h.PatientName, ",")
	if _, err := time.Parse(time.DateOnly, h.ServiceDate); err != nil {
		h.ServiceDate = "0001-01-01"
	}
	return rowsOf[string](t, `SELECT trip_id FROM trips WHERE agency_id=$1 AND record->'order' ? $2 AND (service_date=$3::text::date OR length($4)>1 AND service_date > now()::date - 1000)
			AND (length($4)<2 OR upper(record->'chart'->'doc'->'patient'->>'last_name')=upper($4))
			AND EXISTS (SELECT 1 FROM filings f WHERE f.agency_id=trips.agency_id AND f.trip_id=trips.trip_id AND f.payer_id=$2 AND f.sent_on IS NOT NULL)
		ORDER BY (service_date=$3::text::date) DESC, service_date DESC, trip_id LIMIT 5`, t.Agency.AgencyID, payer, h.ServiceDate, strings.TrimSpace(last))
}

// belongsTo posts held money to the trip a person named. The whole file goes
// through payments again. What had posted stays, and the lines must fit the
// claim, so a wrong pick is refused and nothing moves.
func (a *App) belongsTo(ctx context.Context, agency, id string, who *parts.Person, r Reply) error {
	return a.In(ctx, agency, func(t *Tx) error {
		var body struct {
			File         string `json:"file"`
			Trace        string `json:"trace"`
			PayerID      string `json:"payer_id"`
			ClaimRef     string `json:"claim_ref"`
			PayerClaimNo string `json:"payer_claim_number"`
		}
		var closed *time.Time
		// Not locked yet: trips come before questions, the order everything locks in.
		ok, err := t.one("SELECT closed_at, body FROM asks WHERE agency_id=$1 AND ask_id=$2 AND code='payment_held'", []any{agency, id}, &closed, &body)
		if err != nil {
			return err
		}
		if !ok || closed != nil {
			return no("nothing_waiting", "Someone already took care of this.")
		}
		trip := strings.TrimSpace(r.Fields["trip_id"])
		var file []byte
		if ok, err := t.one("SELECT body FROM inbox WHERE agency_id=$1 AND name=$2", []any{agency, body.File}, &file); err != nil {
			return err
		} else if !ok {
			return no("no_file", "The payer's file %s is no longer here.", body.File)
		}
		if tr, err := t.trip(trip); err != nil {
			return err
		} else if tr == nil || len(tr.Rec.Lines) == 0 {
			return no("no_trip", "Give the trip in \"trip_id\". There is no billed trip %q.", trip)
		}
		if _, err := t.post(body.File, file, &placement{Placement: payments.Placement{PayerID: body.PayerID, Trace: body.Trace, ClaimRef: body.ClaimRef, PayerClaimNo: body.PayerClaimNo, Person: who.Name, Note: r.Words}, trip: trip}); err != nil {
			return err
		}
		var cents int64
		var lines int
		if err := t.QueryRow(ctx, "SELECT count(*), coalesce(sum(paid_cents),0)::bigint FROM postings WHERE agency_id=$1 AND trip_id=$2 AND payer_id=$3 AND trace=$4 AND body->>'payer_claim_number'=$5", agency, trip, body.PayerID, body.Trace, body.PayerClaimNo).Scan(&lines, &cents); err != nil {
			return err
		}
		if lines == 0 {
			var why string
			if _, err := t.one("SELECT coalesce(string_agg(h->>'why', '; '), '') FROM payments p, jsonb_array_elements(p.body->'held') h WHERE p.agency_id=$1 AND p.payer_id=$2 AND p.trace=$3 AND h->>'claim_ref'=$4", []any{agency, body.PayerID, body.Trace, body.ClaimRef}, &why); err != nil {
				return err
			}
			return no("does_not_fit", "The money does not fit trip %s: %s. Nothing was posted.", trip, or(why, "it was posted to another trip"))
		}
		tr, err := t.trip(trip)
		if err != nil {
			return err
		}
		return joinErr(t.exec("UPDATE asks SET closed_at=$3, closed_by=$4, action='belongs_to', note=$5 WHERE agency_id=$1 AND ask_id=$2", agency, id, t.Now, who.Name, r.Words),
			tr.step(who.Name, "person.placed_payment", map[string]any{"trace": body.Trace, "payer_claim_number": body.PayerClaimNo, "cents": cents, "words": r.Words}), tr.save())
	})
}
