// Package pull reads the joined program's own books (the app folder) and hands
// them to ours as ordinary messages. It only reads there. Everything it sends has
// a fixed name, so reading the same thing twice changes nothing.
package pull

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"loadedmile/clients/internal/books"
)

// Setup is the part of the app's setup.json we need.
type Setup struct {
	Agencies []struct {
		AgencyID string `json:"agency_id"`
		Timezone string `json:"timezone"`
		Billing  struct {
			Name string `json:"name"`
		} `json:"billing"`
		Payers []struct {
			PayerID string `json:"payer_id"`
			Name    string `json:"name"`
			Kind    string `json:"kind"`
		} `json:"payers"`
	} `json:"agencies"`
}

// ReadSetup reads the app's setup file.
func ReadSetup(path string) (*Setup, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := &Setup{}
	return s, json.Unmarshal(b, s)
}

// The app's words for a payer, in ours.
var kinds = map[string]string{"medicare": "medicare", "medicare_advantage": "medicare_advantage", "texas_medicaid": "medicaid", "other_medicaid": "medicaid", "medicaid": "medicaid",
	"commercial": "commercial", "auto": "auto", "workers_comp": "workers_comp"}

type payer struct{ name, kind string }

// Result says what one agency's reading brought.
type Result struct {
	Trips, Runs, Entries, Requests, Late int
}

// size is how many trips or entries go in one message.
const size = 500

// Agency reads one agency. money is every event the app ever booked on a trip.
func Agency(ctx context.Context, src *pgx.Conn, s *books.Service, set *Setup, agency string) (*Result, error) {
	list := map[string]payer{}
	for _, a := range set.Agencies {
		if a.AgencyID == agency {
			for _, p := range a.Payers {
				k := kinds[p.Kind]
				if k == "" {
					k = "other"
				}
				list[p.PayerID] = payer{p.Name, k}
			}
		}
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("the setup file lists no payers for %s", agency)
	}
	out := &Result{}
	give := func(f *books.Feed) error {
		f.AgencyID = agency
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		h := sha256.Sum256(b)
		f.MessageID = "pull-" + hex.EncodeToString(h[:16])
		t, err := s.Take(ctx, f)
		if err == nil {
			out.Trips, out.Runs, out.Entries, out.Requests, out.Late = out.Trips+t.Trips, out.Runs+t.Runs, out.Entries+t.Entries, out.Requests+t.Requests, out.Late+t.Late
		}
		return err
	}
	// One read-only snapshot, so trips and money belong together.
	tx, err := src.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // it only read
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
		return nil, err
	}
	first, err := trips(ctx, tx, agency, list, give)
	if err != nil {
		return nil, err
	}
	known, err := s.EntryCents(ctx, agency)
	if err != nil {
		return nil, err
	}
	if err := money(ctx, tx, agency, list, first, known, give); err != nil {
		return nil, err
	}
	return out, papers(ctx, tx, s, agency, give)
}

type tripRow struct {
	id, stage, outcome, date string
	steps                    int64
	order                    []string
	booking, chart           []byte
	charged, asks            bool
}

// trips sends every trip, and returns the first payer of each.
func trips(ctx context.Context, tx pgx.Tx, agency string, list map[string]payer, give func(*books.Feed) error) (map[string]payer, error) {
	rows, err := tx.Query(ctx, `SELECT t.trip_id, t.stage, t.outcome, coalesce(t.service_date::text,''), t.steps,
		coalesce((SELECT array_agg(x) FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(t.record->'order')='array' THEN t.record->'order' ELSE '[]' END) x), '{}'),
		coalesce(t.record->'booking','null'), coalesce(jsonb_build_object('patient', t.record#>'{chart,doc,patient}', 'trip', t.record#>'{chart,doc,trip}', 'transport', t.record#>'{chart,doc,transport}', 'times', t.record#>'{chart,doc,times}'),'null'),
		EXISTS (SELECT 1 FROM app.entries e WHERE e.agency_id=t.agency_id AND e.trip_id=t.trip_id AND e.account='charges'),
		EXISTS (SELECT 1 FROM app.asks a WHERE a.agency_id=t.agency_id AND a.trip_id=t.trip_id AND a.closed_at IS NULL)
		FROM app.trips t WHERE t.agency_id=$1 ORDER BY t.trip_id`, agency)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (t tripRow, err error) {
		err = r.Scan(&t.id, &t.stage, &t.outcome, &t.date, &t.steps, &t.order, &t.booking, &t.chart, &t.charged, &t.asks)
		return
	})
	if err != nil {
		return nil, err
	}
	first := map[string]payer{}
	f := &books.Feed{}
	for i, x := range all {
		t, run := x.read(list)
		if len(x.order) > 0 {
			if p, ok := list[x.order[0]]; ok {
				first[x.id] = p
			}
		}
		if _, ok := first[x.id]; !ok {
			first[x.id] = payer{"Patient", "patient"}
		}
		f.Trips = append(f.Trips, t)
		if run != nil {
			f.Runs = append(f.Runs, *run)
		}
		if len(f.Trips) == size || i == len(all)-1 {
			if err := give(f); err != nil {
				return nil, err
			}
			f = &books.Feed{}
		}
	}
	return first, nil
}

type code struct {
	Label string `json:"label"`
}

// read turns the app's record of a trip into the few facts an agency may see.
func (x *tripRow) read(list map[string]payer) (books.Trip, *books.Run) {
	var b struct {
		PatientName  *string `json:"patient_name"`
		PayerName    *string `json:"payer_name"`
		OriginName   string  `json:"origin_name"`
		DestName     string  `json:"destination_name"`
		Reason       string  `json:"reason"`
		Status       string  `json:"status"`
		ServiceDate  string  `json:"service_date"`
		CancelReason string  `json:"cancel_reason"`
	}
	var c struct {
		Patient struct {
			Last  *string `json:"last_name"`
			First *string `json:"first_name"`
		} `json:"patient"`
		Trip struct {
			Unit   *string `json:"unit"`
			Number *string `json:"run_number"`
			Reason *code   `json:"dispatch_reason"`
		} `json:"trip"`
		Times struct {
			Dispatched *string `json:"dispatched"`
		} `json:"times"`
	}
	// The record is ours to read, not to judge: a missing piece stays empty.
	json.Unmarshal(x.booking, &b) //nolint:errcheck // stays empty
	json.Unmarshal(x.chart, &c)   //nolint:errcheck // stays empty
	at := func(p *string) string {
		if p == nil {
			return ""
		}
		return line(*p)
	}
	t := books.Trip{TripID: x.id, Version: 2*x.steps + 1, ServiceDate: x.date, Unit: at(c.Trip.Unit), From: line(b.OriginName), To: line(b.DestName)}
	if x.asks {
		t.Version++ // an open question changes the words without a step
	}
	if t.ServiceDate == "" {
		t.ServiceDate = b.ServiceDate
	}
	if c.Patient.Last != nil {
		t.Patient = strings.TrimSuffix(line(*c.Patient.Last+", "+at(c.Patient.First)), ", ")
	} else {
		t.Patient = at(b.PatientName)
	}
	t.Payer = at(b.PayerName)
	if len(x.order) > 0 {
		if p, ok := list[x.order[0]]; ok {
			t.Payer, t.PayerKind = p.name, p.kind
		}
	}
	words := strings.ReplaceAll(x.outcome, "_", " ")
	switch {
	case x.stage == "waiting_for_chart":
		t.Status = "waiting_for_chart"
	case x.stage == "closed" && !x.charged:
		t.Status, t.Reason = "not_billed", line(first1(map[string]string{"nobody_transported": "Nobody was transported", "cancelled": "Cancelled"}[x.outcome], "Closed without a bill: "+words))
	case x.stage == "closed":
		t.Status, t.Reason = "closed", map[string]string{"paid": "Paid", "paid_in_part": "Paid in part, the rest written off or in collections", "written_off": "Written off"}[x.outcome]
	case x.charged:
		t.Status = "sent"
	default:
		t.Status = "checking"
	}
	if t.ServiceDate == "" {
		return t, nil
	}
	r := &books.Run{RunID: x.id, Version: t.Version, ServiceDate: t.ServiceDate, Unit: t.Unit, Call: line(b.Reason), Outcome: "transported", TripID: x.id}
	if n := at(c.Trip.Number); n != "" && c.Trip.Reason != nil {
		r.Call = line(c.Trip.Reason.Label)
	}
	if d := at(c.Times.Dispatched); len(d) >= 16 {
		r.Time = d[11:16]
	}
	if x.outcome == "cancelled" {
		r.Outcome = "cancelled"
	}
	return t, r
}

func first1(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func line(s string) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "\x00", "")), " ")
	for len(s) > 200 {
		s = s[:len(s)-1]
	}
	return strings.ToValidUTF8(s, "")
}

// money sends every booked event of every trip. What an event did to the amount
// owed decides its sign, so our balance is the app's balance.
func money(ctx context.Context, tx pgx.Tx, agency string, list map[string]payer, first map[string]payer, known map[string]int64, give func(*books.Feed) error) error {
	// What a booking means is read from its accounts, not from its name, so a new name in the app cannot stop us.
	// owed is what the whole booking did to the trip's balance: our lines must come to the same.
	rows, err := tx.Query(ctx, `SELECT x.txn_id::text, x.once_key, x.kind, x.date::text, x.memo, e.trip_id, e.account, e.cents,
		coalesce(sum(e.cents) FILTER (WHERE e.account='owed') OVER (PARTITION BY x.txn_id), 0)::bigint
		FROM app.txns x JOIN app.entries e USING (agency_id, txn_id) WHERE x.agency_id=$1 ORDER BY x.txn_id, e.account`, agency)
	if err != nil {
		return err
	}
	type entry struct {
		txn, key, kind, date, memo, trip, account string
		cents, owed                               int64
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e entry, err error) {
		err = r.Scan(&e.txn, &e.key, &e.kind, &e.date, &e.memo, &e.trip, &e.account, &e.cents, &e.owed)
		return
	})
	if err != nil {
		return err
	}
	f := &books.Feed{}
	flush := func() error {
		if len(f.Entries) == 0 {
			return nil
		}
		err := give(f)
		f = &books.Feed{}
		return err
	}
	did := map[string]int64{} // what our lines of one booking do to the balance
	for i, e := range all {
		last := i == len(all)-1 || all[i+1].txn != e.txn
		h := sha256.Sum256([]byte(e.key))
		p := first[e.trip]
		id, _, _ := strings.Cut(e.memo, " ")
		o := books.Entry{EntryID: "app:" + hex.EncodeToString(h[:12]) + ":" + e.account, TripID: e.trip, Date: e.date, Payer: p.name, PayerKind: p.kind, Cents: e.cents}
		skip := false
		switch {
		case e.account == "owed":
			skip = true
		case e.trip == "" && e.account == "payer_adjustments":
			o.Kind, o.Cents, o.PayerKind, o.Payer = "payer_adjustment", -e.cents, "other", ""
		case e.trip == "" && (e.account == "bank" || e.account == "payer_cash_due"):
			skip = true // money moving to the bank, which the trips have counted already
		case e.trip == "":
			return fmt.Errorf("agency %s: the app booked %q on %q without a trip, which this program does not know", agency, e.kind, e.account)
		case e.account == "charges":
			o.Kind, o.Cents = "charge", -e.cents
		case e.account == "payer_cash_due", e.account == "bank":
			o.Kind = "payer_payment" // or, below zero, money that went back to a payer
			if named, ok := list[id]; ok {
				o.Payer, o.PayerKind = named.name, named.kind
			}
		case e.account == "card_payments":
			o.Kind, o.Payer, o.PayerKind = "patient_payment", "Patient", "patient"
		case e.account == "contractual", e.account == "written_off", e.account == "collections":
			o.Kind = e.account
		default:
			return fmt.Errorf("agency %s: the app booked %q on %q, which this program does not know", agency, e.kind, e.account)
		}
		if !skip && e.trip != "" {
			if o.Kind == "charge" {
				did[e.txn] += o.Cents
			} else {
				did[e.txn] -= o.Cents
			}
		}
		if last && did[e.txn] != e.owed {
			return fmt.Errorf("agency %s: the app's booking %q changed what is owed by %d cents, and we read %d", agency, e.kind, e.owed, did[e.txn])
		}
		if skip {
			continue
		}
		// An entry is sent once. Later the trip's first payer may change, and that must not rewrite the past.
		if was, sent := known[o.EntryID]; sent {
			if was != o.Cents {
				return fmt.Errorf("agency %s: the app changed the amount of %s from %d to %d cents", agency, e.key, was, o.Cents)
			}
			continue
		}
		f.Entries = append(f.Entries, o)
		if len(f.Entries) == size {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// papers turns the letters in which the app asks an agency for a paper into requests.
func papers(ctx context.Context, tx pgx.Tx, s *books.Service, agency string, give func(*books.Feed) error) error {
	rows, err := tx.Query(ctx, `SELECT o.message_id, o.trip_id, o.body->>'text', o.made_at::date::text, (o.made_at::date + 7)::text, t.stage
		FROM app.outbox o JOIN app.trips t USING (agency_id, trip_id) WHERE o.agency_id=$1 AND o.kind='letter' AND o.body->>'kind'='paper_request' ORDER BY o.seq`, agency)
	if err != nil {
		return err
	}
	have, err := s.RequestStates(ctx, agency)
	if err != nil {
		return err
	}
	type want struct{ trip, kind string }
	latest := map[want]string{} // the request we go by for one paper of one trip
	f := &books.Feed{}
	for rows.Next() {
		var id, trip, what, on, due, stage string
		if err := rows.Scan(&id, &trip, &what, &on, &due, &stage); err != nil {
			return err
		}
		q := books.Request{RequestID: id, TripID: trip, Kind: "other", Why: "Billing cannot finish this claim without it.", AskedOn: on, DueOn: due, Status: "open"}
		switch {
		case strings.Contains(what, "signature"):
			q.Kind, q.Why = "signature", "Nobody signed for the patient, so the claim cannot go out."
		case strings.Contains(what, "certif"), strings.Contains(what, "pcs"):
			q.Kind, q.Why = "pcs", "A planned trip needs a signed physician certification."
		}
		if stage != "preparing" && stage != "in_core" {
			q.Status = "cancelled" // the trip went on without it
		}
		// The app writes again when nothing comes. That is the same paper, asked for once here,
		// unless we had accepted one before the new letter: then something was wrong with it.
		k := want{trip, q.Kind + what}
		if was, ok := latest[k]; ok {
			if x := have[was]; x.Status != "accepted" || q.AskedOn <= x.AcceptedOn {
				if have[id].Status == "" {
					continue
				}
				q.Status = "cancelled" // taken in before we knew better
				f.Requests = append(f.Requests, q)
				continue
			}
		}
		latest[k] = id
		f.Requests = append(f.Requests, q)
	}
	if rows.Err() != nil || len(f.Requests) == 0 {
		return rows.Err()
	}
	return give(f)
}
