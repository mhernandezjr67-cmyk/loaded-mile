package join

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"loadedmile/app/parts"
	"loadedmile/demo/payments"
)

// This file stands between core and patient billing. Core talks to the patients
// part directly in its own test setup; here each balance is first compared with
// the books, and every payment a patient makes is booked before core hears of it.

func (a *App) patientRoutes(m *http.ServeMux) {
	on := func(route string, f func(ctx context.Context, agency string, r *http.Request, body []byte) (any, error)) {
		m.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			agency := ""
			key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			for id, k := range a.houseKeys {
				if k == key {
					agency = id
				}
			}
			if agency == "" {
				answerJSON(w, 401, map[string]string{"error": "bad_key", "message": "This key is not valid."})
				return
			}
			var body json.RawMessage
			if r.Method == "POST" {
				if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil && r.ContentLength > 0 {
					answerJSON(w, 400, map[string]string{"error": "bad_json", "message": err.Error()})
					return
				}
			}
			out, err := f(r.Context(), agency, r, body)
			if no, ok := parts.IsRefused(err); ok {
				answerJSON(w, no.Status, map[string]string{"error": no.Code, "message": no.Text})
				return
			}
			if err != nil {
				answerJSON(w, 503, map[string]string{"error": "try_again", "message": err.Error()})
				return
			}
			answerJSON(w, 200, out)
		})
	}
	on("POST /v1/balances", func(ctx context.Context, agency string, _ *http.Request, body []byte) (any, error) {
		return a.billPatient(ctx, agency, body)
	})
	on("GET /v1/trips/{trip}", func(ctx context.Context, agency string, r *http.Request, _ []byte) (any, error) {
		early := false
		if err := a.In(ctx, agency, func(t *Tx) error {
			tr, err := t.trip(r.PathValue("trip"))
			early = err == nil && tr != nil && tr.Rec.Over.tooEarly(nil)
			return err
		}); err != nil || early {
			return map[string]string{"status": "open"}, err
		}
		raw, err := a.Patients.Status(ctx, agency, r.PathValue("trip"))
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		if m["status"] == "collections" { // core has no word for it and would ask forever
			m["status"] = "closed"
		}
		return m, nil
	})
	on("GET /v1/events", func(ctx context.Context, agency string, _ *http.Request, _ []byte) (any, error) {
		list := []json.RawMessage{}
		err := a.In(ctx, agency, func(t *Tx) error {
			raws, err := rowsOf[[]byte](t, "SELECT body FROM events WHERE agency_id=$1 AND NOT core_took_it ORDER BY seq LIMIT 200", agency)
			list = list[:0]
			for _, r := range raws {
				list = append(list, r)
			}
			return err
		})
		return map[string]any{"events": list}, err
	})
	on("POST /v1/events/{event}/ack", func(ctx context.Context, agency string, r *http.Request, _ []byte) (any, error) {
		return map[string]bool{"acked": true}, a.In(ctx, agency, func(t *Tx) error {
			return t.exec("UPDATE events SET core_took_it=true WHERE agency_id=$1 AND event_id=$2", agency, r.PathValue("event"))
		})
	})
}

// mayBill stops a bill for a refused claim when insurance could still be the one
// that owes it, or when the payer said the patient does not.
func (tr *Trip) mayBill(bill map[string]any) error {
	cv, _ := bill["coverage"].(map[string]any)
	if cv["claim_status"] != "denied" {
		return nil
	}
	no := func(code, text string, a ...any) error {
		return &parts.Refused{Status: 409, Code: code, Text: fmt.Sprintf(text, a...)}
	}
	if cv["denial_reason"] == "coverage_inactive" && len(tr.Rec.covers()) > 0 {
		return no("coverage_conflict", "The payer says the coverage was not active, and our newest search says it was. Settle that before the patient is billed.")
	}
	asked, err := rowsOf[string](tr.t, "SELECT DISTINCT payer_id FROM filings WHERE agency_id=$1 AND trip_id=$2", tr.t.Agency.AgencyID, tr.ID)
	if err != nil {
		return err
	}
	for _, id := range tr.Rec.Order {
		if !slices.Contains(asked, id) {
			return no("other_insurance", "%s also covers this patient and has not been billed.", tr.t.Agency.Payer(id).Name)
		}
		list, err := tr.answers(id)
		if err != nil {
			return err
		}
		for _, p := range standing(list) {
			for _, j := range p.Adjustments {
				if p.PaidCents == 0 && j.Group == "CO" && j.AmountCents == p.ChargeCents && p.ChargeCents > 0 {
					return no("not_the_patients", "%s refused this under code CO-%s, which means the patient does not owe it. Appeal it, correct it, or write it off.", tr.t.Agency.Payer(id).Name, j.Reason)
				}
			}
		}
	}
	return nil
}

// billPatient checks core's balance against the books and passes it on.
func (a *App) billPatient(ctx context.Context, agency string, body []byte) (json.RawMessage, error) {
	var b map[string]any
	if err := json.Unmarshal(body, &b); err != nil {
		return nil, err
	}
	trip, _ := b["trip_id"].(string)
	amounts, _ := b["amounts"].(map[string]any)
	cents := func(k string) int64 { v, _ := amounts[k].(float64); return int64(v) }
	early := false // core sends another balance when the second insurer has answered
	err := a.In(ctx, agency, func(t *Tx) error {
		tr, err := t.trip(trip)
		if err != nil {
			return err
		}
		if tr == nil {
			return &parts.Refused{Status: 404, Code: "not_found", Text: "No such trip."}
		}
		if early = tr.Rec.Over.tooEarly(b["refile_event_id"]); early {
			return joinErr(tr.step("the program", "patient.bill_waits", map[string]any{"for": tr.Rec.Over.Name}), tr.save())
		}
		if id, _ := b["refile_event_id"].(string); strings.HasPrefix(id, "over-") { // our own news, and patient billing never heard of it
			delete(b, "refile_event_id")
		}
		if len(tr.Rec.Lines) == 0 { // nobody was billed first, so this bill is the charge
			f, err := tr.facts()
			if err != nil {
				return err
			}
			c, why := t.probe(f)
			if c == nil {
				return &parts.Refused{Status: 409, Code: "not_coded", Text: why}
			}
			if err := tr.charge(c); err != nil {
				return err
			}
		}
		if cents("charge_cents") != tr.charged() {
			return &parts.Refused{Status: 409, Code: "charge_differs", Text: fmt.Sprintf("Core bills %s and the books say %s.", Dollars(cents("charge_cents")), Dollars(tr.charged()))}
		}
		in, err := t.payInput([]*Trip{tr})
		if err != nil {
			return err
		}
		out, err := payments.Run(in)
		if err != nil {
			return err
		}
		if cv, ok := b["coverage"].(map[string]any); ok && cv["claim_status"] == "paid" && cents("insurance_paid_cents") == 0 && out.Claims[0].OpenDeniedCents > 0 {
			// Core was told "all of it is left" so it would ask the next payer. That
			// one refused too, so the bill says what happened: refused, not paid.
			cv["claim_status"], cv["denial_reason"] = "denied", "not_covered"
			amounts["coinsurance_cents"], amounts["copay_cents"], amounts["deductible_cents"] = 0, 0, 0
		}
		if err := tr.mayBill(b); err != nil {
			return err
		}
		// Payments and patients each have rules on what a patient owes. Both must
		// agree on the amount. Whether it may be billed is the patients part's call.
		owes := patientShare(b, &out.Claims[0])
		if got := cents("patient_responsibility_cents"); got != owes {
			return &parts.Refused{Status: 409, Code: "balance_differs", Text: fmt.Sprintf("Core bills the patient %s and the books say %s.", Dollars(got), Dollars(owes))}
		}
		b["first_billed_on"] = t.Today
		for _, c := range in.Claims[0].Coverages {
			if c.SubmittedOn != "" && c.SubmittedOn < b["first_billed_on"].(string) {
				b["first_billed_on"] = c.SubmittedOn
			}
		}
		if cv, ok := b["coverage"].(map[string]any); ok {
			for _, c := range tr.Rec.covers() {
				if c.QMB {
					cv["qmb"] = true
				}
			}
		}
		tr.Rec.Bill = mustJSON(b)
		if err := tr.step("core", "patient.billed", map[string]any{"cents": owes, "message_id": b["message_id"]}); err != nil {
			return err
		}
		return tr.save()
	})
	if err != nil || early {
		return mustJSON(map[string]string{"status": "open"}), err
	}
	// The first date must not move when core sends the same message again on a later day.
	if err := a.In(ctx, agency, func(t *Tx) error {
		name := "bill:" + fmt.Sprint(b["message_id"])
		had, err := t.cursor(name)
		if err != nil {
			return err
		}
		if had == "" {
			return t.setCursor(name, string(mustJSON(b)))
		}
		return json.Unmarshal([]byte(had), &b)
	}); err != nil {
		return nil, err
	}
	a.crash("before billing the patient")
	return a.Patients.Bill(ctx, agency, mustJSON(b))
}

// patientShare is what the books leave to the patient. Core also offers the
// patient a charge no payer covered. To payments that is still a denial.
func patientShare(bill map[string]any, a *payments.ClaimAccount) int64 {
	n := a.OpenPatientCents + a.PatientPaidCents - a.PatientCreditCents
	if cv, _ := bill["coverage"].(map[string]any); cv != nil && cv["claim_status"] == "denied" {
		n += a.OpenDeniedCents + a.OpenPayerCents // a claim we gave up never got an answer
	}
	return n
}

type patientEvent struct {
	EventID string `json:"event_id"`
	Type    string `json:"type"`
	TripID  string `json:"trip_id"`
	Date    string `json:"date"`
	Cents   int64  `json:"amount_cents"`
	Reason  string `json:"reason"`
}

var forCore = []string{"claim.refile_requested", "claim.refile_cancelled"}

// pullPatients books what patients did. Each event is saved with its entries,
// then acknowledged. A crash in between brings the event back, and it is known.
func (a *App) pullPatients(ctx context.Context, agency string) (did int, err error) {
	list, err := a.Patients.Events(ctx, agency)
	if err != nil {
		return 0, fmt.Errorf("patients: %w", err)
	}
	for _, raw := range list {
		var e patientEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			return did, err
		}
		if err := a.In(ctx, agency, func(t *Tx) error {
			fresh, err := t.event(e.EventID, "patients", e.Type, e.TripID, raw, slices.Contains(forCore, e.Type))
			if err != nil || !fresh {
				return err
			}
			tr, err := t.trip(e.TripID)
			if err != nil || tr == nil {
				return err
			}
			key := "patient:" + e.EventID
			switch e.Type {
			case "payment.posted":
				_, err = t.book(key, tr.ID, "patient_payment", e.Date, "", entry{"card_payments", e.Cents}, entry{"owed", -e.Cents})
			case "refund.posted":
				_, err = t.book(key, tr.ID, "patient_refund", e.Date, "", entry{"card_payments", -e.Cents}, entry{"owed", e.Cents})
			case "write_off.posted":
				_, err = t.book(key, tr.ID, "write_off_patient", e.Date, "", entry{"written_off", e.Cents}, entry{"owed", -e.Cents})
			case "collections.placed":
				_, err = t.book(key, tr.ID, "collections", e.Date, "", entry{"collections", e.Cents}, entry{"owed", -e.Cents})
			case "collections.recall":
				var now map[string]int64
				if now, err = tr.balances(); err == nil {
					_, err = t.book(key, tr.ID, "collections_recalled", e.Date, "", entry{"collections", -now["collections"]}, entry{"owed", now["collections"]})
				}
			}
			if err != nil {
				return err
			}
			if err := tr.step("the patient", e.Type, map[string]any{"cents": e.Cents, "why": e.Reason}); err != nil {
				return err
			}
			if e.Cents != 0 || e.Type == "collections.recall" {
				tr.Rec.Money = true
				tr.wake(t.Now)
				if tr.Stage == Closed {
					tr.Stage, tr.Outcome = Settling, ""
					if err := tr.step("the program", "reopened", map[string]any{"why": "patient billing had more news"}); err != nil {
						return err
					}
				}
			}
			return tr.save()
		}); err != nil {
			return did, err
		}
		a.crash("before telling patients we have it")
		if err := a.Patients.Ack(ctx, agency, e.EventID); err != nil {
			return did, err
		}
		did++
	}
	return did, nil
}
