package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"loadedmile/privacy/book"
)

// AddHold stops papers from being destroyed, from this moment.
func (s *Store) AddHold(ctx context.Context, h *book.Hold) error {
	a, err := s.Agency(ctx, h.AgencyID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(h.Why) == "" {
		return no("missing", "Say why, such as the name of the lawsuit.")
	}
	h.HoldID, h.From, h.EndedOn, h.EndedBy, h.EndedWhy = ID("H"), s.Today(a), "", "", ""
	if h.TripIDs == nil {
		h.TripIDs = []string{}
	}
	b, _ := json.Marshal(h)
	return s.in(ctx, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, h.AgencyID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO privacy.holds VALUES ($1,$2,$3)", h.AgencyID, h.HoldID, b); err != nil {
			return err
		}
		return s.did(ctx, tx, h.AgencyID, h.By, "Stopped papers from being destroyed: "+h.Why, h)
	})
}

// EndHold lets go of them.
func (s *Store) EndHold(ctx context.Context, agency, id, by, why string) error {
	a, err := s.Agency(ctx, agency)
	if err != nil {
		return err
	}
	if strings.TrimSpace(why) == "" {
		return no("missing", "Say why it is over.")
	}
	return s.in(ctx, func(tx pgx.Tx) error {
		list, err := docs[book.Hold](tx.Query(ctx, "SELECT doc FROM privacy.holds WHERE agency_id = $1 AND hold_id = $2 FOR UPDATE", agency, id))
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return None("hold")
		}
		h := list[0]
		if h.EndedOn != "" {
			return no("ended", "It ended on %s already.", h.EndedOn)
		}
		h.EndedOn, h.EndedBy, h.EndedWhy = s.Today(a), by, why
		b, _ := json.Marshal(h)
		if _, err := tx.Exec(ctx, "UPDATE privacy.holds SET doc = $3 WHERE agency_id = $1 AND hold_id = $2", agency, id, b); err != nil {
			return err
		}
		return s.did(ctx, tx, agency, by, "Let go of papers held for: "+h.Why, h)
	})
}

// Holds gives an agency's, the open ones first.
func (s *Store) Holds(ctx context.Context, agency string) ([]book.Hold, error) {
	return docs[book.Hold](s.DB.Query(ctx, "SELECT doc FROM privacy.holds WHERE agency_id = $1 ORDER BY doc ? 'ended_on', doc->>'from' DESC", agency))
}

// lock keeps a hold and a destruction from passing each other.
func lock(ctx context.Context, tx pgx.Tx, agency string) error {
	_, err := tx.Exec(ctx, "SELECT 1 FROM privacy.agencies WHERE agency_id = $1 FOR UPDATE", agency)
	return err
}

// KeptTrip is a trip with the answer for its papers.
type KeptTrip struct {
	Trip book.Trip `json:"trip"`
	book.Kept
}

// Keeping is where an agency's papers stand.
type Keeping struct {
	Today   string     `json:"today"`
	Trips   int        `json:"trips"`
	Gone    int        `json:"destroyed"`
	Unknown int        `json:"nobody_can_say"` // no rule set, or no birth date
	Held    int        `json:"over_and_held"`  // the day is past, and something holds them
	Ready   []KeptTrip `json:"ready"`          // may be destroyed, the first 500
	Count   int        `json:"ready_count"`
	Next    string     `json:"next_day"` // when the next ones are
}

// Keep works out which papers may go.
func (s *Store) Keep(ctx context.Context, agency string) (Keeping, error) {
	return s.keep(ctx, s.DB, agency, nil)
}

// keep looks at all trips, or only at some.
func (s *Store) keep(ctx context.Context, q querier, agency string, only []string) (Keeping, error) {
	out := Keeping{Ready: []KeptTrip{}}
	agencies, err := docs[book.Agency](q.Query(ctx, "SELECT doc FROM privacy.agencies WHERE agency_id = $1", agency))
	if err != nil {
		return out, err
	}
	if len(agencies) == 0 {
		return out, None("agency")
	}
	a := agencies[0]
	out.Today = s.Today(a)
	holds, err := docs[book.Hold](q.Query(ctx, "SELECT doc FROM privacy.holds WHERE agency_id = $1", agency))
	if err != nil {
		return out, err
	}
	reqs, err := requests(ctx, q, agency, "")
	if err != nil {
		return out, err
	}
	byDay := map[string][]*book.Request{}
	for _, r := range reqs {
		if r.Look(a.State, out.Today).State == "open" {
			byDay[r.Patient.DOB] = append(byDay[r.Patient.DOB], r)
		}
	}
	breaches, err := breaches(ctx, q, "")
	if err != nil {
		return out, err
	}
	breaches = slices.DeleteFunc(breaches, func(b *book.Breach) bool { return b.Closed() != "" })
	trips, err := docs[book.Trip](q.Query(ctx, "SELECT doc FROM privacy.trips WHERE agency_id = $1 AND ($2::text[] IS NULL OR trip_id = ANY($2)) ORDER BY service_date, trip_id", agency, only))
	if err != nil {
		return out, err
	}
	for _, t := range trips {
		out.Trips++
		if t.Gone != "" {
			out.Gone++
			continue
		}
		k := book.Until(t, &a.Keeping, holds, byDay[t.Patient.DOB], breaches, a.State, out.Today)
		switch {
		case k.Until == "":
			out.Unknown++
		case k.Until > out.Today:
			if out.Next == "" || k.Until < out.Next {
				out.Next = k.Until
			}
		case len(k.Held) > 0:
			out.Held++
		default:
			if out.Count++; len(out.Ready) < 500 || only != nil {
				out.Ready = append(out.Ready, KeptTrip{t, k})
			}
		}
	}
	return out, nil
}

// KeptTrip answers for one trip.
func (s *Store) KeptTrip(ctx context.Context, agency, id string) (KeptTrip, error) {
	t, err := s.Trip(ctx, agency, id)
	if err != nil {
		return KeptTrip{}, err
	}
	a, err := s.Agency(ctx, agency)
	if err != nil {
		return KeptTrip{}, err
	}
	holds, err := s.Holds(ctx, agency)
	if err != nil {
		return KeptTrip{}, err
	}
	reqs, err := s.Requests(ctx, agency, t.Patient.DOB)
	if err != nil {
		return KeptTrip{}, err
	}
	br, err := s.Breaches(ctx)
	if err != nil {
		return KeptTrip{}, err
	}
	return KeptTrip{t, book.Until(t, &a.Keeping, holds, reqs, br, a.State, s.Today(a))}, nil
}

// AddBatch puts papers whose time is over into one lot, for a second person to approve.
func (s *Store) AddBatch(ctx context.Context, agency, by string, trips []string) (*book.Batch, error) {
	if len(trips) == 0 || len(trips) > 5000 {
		return nil, no("trip_ids", "Choose from 1 to 5000 trips.")
	}
	trips = slices.Compact(slices.Sorted(slices.Values(trips)))
	var b *book.Batch
	err := s.in(ctx, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, agency); err != nil {
			return err
		}
		k, err := s.keep(ctx, tx, agency, trips)
		if err != nil {
			return err
		}
		if len(k.Ready) != len(trips) {
			return no("not_ready", "Only %d of these %d may be destroyed. Load the page again.", len(k.Ready), len(trips))
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM privacy.batches WHERE agency_id = $1 AND doc->>'done_on' = '' AND doc->>'stopped_on' = '' AND doc->'trip_ids' ?| $2", agency, trips).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return no("in_a_lot", "Some of these are in another lot that is not finished.")
		}
		b = &book.Batch{AgencyID: agency, BatchID: ID("D"), MadeOn: k.Today, MadeBy: by, TripIDs: trips, Kept: []string{}}
		doc, _ := json.Marshal(b)
		if _, err := tx.Exec(ctx, "INSERT INTO privacy.batches VALUES ($1,$2,$3)", agency, b.BatchID, doc); err != nil {
			return err
		}
		return s.did(ctx, tx, agency, by, "Made the lot "+b.BatchID, map[string]int{"trips": len(trips)})
	})
	return b, err
}

// Batches gives an agency's lots, the newest first.
func (s *Store) Batches(ctx context.Context, agency string) ([]*book.Batch, error) {
	return docs[*book.Batch](s.DB.Query(ctx, "SELECT doc FROM privacy.batches WHERE agency_id = $1 ORDER BY doc->>'made_on' DESC, batch_id", agency))
}

// Step is what is done with a lot.
type Step struct {
	Do    string `json:"do"` // approve, done or stop
	How   string `json:"how"`
	Proof string `json:"proof"`
}

// MoveBatch approves a lot, marks it destroyed, or stops it. Before the first two it
// looks again: papers that something holds by now are taken out of the lot.
func (s *Store) MoveBatch(ctx context.Context, agency, id, by string, x Step) (*book.Batch, error) {
	var b *book.Batch
	err := s.in(ctx, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, agency); err != nil {
			return err
		}
		list, err := docs[*book.Batch](tx.Query(ctx, "SELECT doc FROM privacy.batches WHERE agency_id = $1 AND batch_id = $2", agency, id))
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return None("lot")
		}
		b = list[0]
		k, err := s.keep(ctx, tx, agency, b.TripIDs)
		if err != nil {
			return err
		}
		if st := b.State(); x.Do != "stop" && (st == "waiting" || st == "approved") {
			ready := map[string]bool{}
			for _, t := range k.Ready {
				ready[t.Trip.TripID] = true
			}
			left := []string{}
			for _, t := range b.TripIDs {
				if ready[t] {
					left = append(left, t)
				} else {
					b.Kept = append(b.Kept, t)
				}
			}
			if x.Do == "done" && len(left) < len(b.TripIDs) {
				return no("held", "%s may not be destroyed any more. Stop this lot, and make a new one without it.", strings.Join(b.Kept, ", "))
			}
			b.TripIDs = left
		}
		what := ""
		switch x.Do {
		case "approve":
			if len(b.TripIDs) == 0 {
				return no("empty", "Nothing in this lot may be destroyed any more. Stop it.")
			}
			if err := b.Approve(by, k.Today); err != nil {
				return err
			}
			what = "Approved the lot "
		case "done":
			if b.State() != "approved" {
				return no("not_approved", "A second person has to approve it first.")
			}
			if strings.TrimSpace(x.How) == "" || strings.TrimSpace(x.Proof) == "" {
				return no("missing", "Say how it was done and by whom, and the number of the certificate.")
			}
			b.DoneOn, b.DoneBy, b.How, b.Proof = k.Today, by, x.How, x.Proof
			if _, err := tx.Exec(ctx, "UPDATE privacy.trips SET gone = true, doc = doc || jsonb_build_object('destroyed_on', $3::text, 'batch_id', $4::text) WHERE agency_id = $1 AND trip_id = ANY($2)", agency, b.TripIDs, k.Today, id); err != nil {
				return err
			}
			what = "Wrote down that the papers were destroyed: lot "
		case "stop":
			if st := b.State(); st == "done" || st == "stopped" {
				return no("state", "It is %s already.", st)
			}
			b.Stopped, what = k.Today, "Stopped the lot "
		default:
			return no("do", "do has to be approve, done or stop.")
		}
		doc, _ := json.Marshal(b)
		if _, err := tx.Exec(ctx, "UPDATE privacy.batches SET doc = $3 WHERE agency_id = $1 AND batch_id = $2", agency, id, doc); err != nil {
			return err
		}
		return s.did(ctx, tx, agency, by, what+id, map[string]any{"trips": len(b.TripIDs), "kept": b.Kept})
	})
	return b, err
}

/* ---- breaches ---- */

const breachSQL = `SELECT b.doc || jsonb_build_object('events', coalesce((SELECT jsonb_agg(e.doc ORDER BY e.seq) FROM privacy.breach_events e WHERE e.breach_id = b.breach_id), '[]')) FROM privacy.breaches b `

func breaches(ctx context.Context, q querier, id string) ([]*book.Breach, error) {
	return docs[*book.Breach](q.Query(ctx, breachSQL+"WHERE $1 = '' OR b.breach_id = $1 ORDER BY b.doc->>'found_on' DESC, b.breach_id", id))
}

// Breaches gives all of them, the newest first.
func (s *Store) Breaches(ctx context.Context) ([]*book.Breach, error) { return breaches(ctx, s.DB, "") }

// Breach gives one.
func (s *Store) Breach(ctx context.Context, id string) (*book.Breach, error) {
	list, err := breaches(ctx, s.DB, id)
	if err == nil && (len(list) == 0 || id == "") {
		return nil, None("breach")
	}
	if err != nil {
		return nil, err
	}
	return list[0], nil
}

// company is the day it is at the billing company, whose breaches these are.
func (s *Store) company() string { return s.Now().Format("2006-01-02") }

// Company is today for things that belong to no single agency.
func (s *Store) Company() string { return s.company() }

// AddBreach takes a new one.
func (s *Store) AddBreach(ctx context.Context, by string, b *book.Breach) error {
	if b.People == nil {
		b.People = []book.Person{}
	}
	if err := b.Check(s.company()); err != nil {
		return err
	}
	b.BreachID, b.Events = ID("B"), nil
	doc, _ := json.Marshal(b)
	return s.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO privacy.breaches VALUES ($1, $2::jsonb - 'events')", b.BreachID, doc); err != nil {
			return err
		}
		return s.did(ctx, tx, "", by, "Wrote down the breach "+b.BreachID, map[string]string{"title": b.Title})
	})
}

// change runs f on a breach while nobody else can touch it.
func (s *Store) change(ctx context.Context, id string, f func(tx pgx.Tx, b *book.Breach) error) (*book.Breach, error) {
	var b *book.Breach
	err := s.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT 1 FROM privacy.breaches WHERE breach_id = $1 FOR UPDATE", id); err != nil {
			return err
		}
		list, err := breaches(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(list) == 0 || id == "" {
			return None("breach")
		}
		b = list[0]
		return f(tx, b)
	})
	return b, err
}

// EditBreach changes its words and adds people. Nobody can be taken out.
func (s *Store) EditBreach(ctx context.Context, id, by string, words map[string]string, more []book.Person) (*book.Breach, error) {
	return s.change(ctx, id, func(tx pgx.Tx, b *book.Breach) error {
		if b.Closed() != "" {
			return no("closed", "It is closed. Open it again first, and say why.")
		}
		for k, v := range words {
			at, ok := map[string]*string{"what_happened": &b.What, "what_they_can_do": &b.Steps, "what_we_do": &b.Doing, "contact": &b.Contact}[k]
			if !ok {
				return no("words", "%q cannot be changed here.", k)
			}
			*at = v
		}
		b.People = append(b.People, more...)
		if err := b.Check(s.company()); err != nil {
			return err
		}
		doc, _ := json.Marshal(b)
		if _, err := tx.Exec(ctx, "UPDATE privacy.breaches SET doc = $2::jsonb - 'events' WHERE breach_id = $1", id, doc); err != nil {
			return err
		}
		return s.did(ctx, tx, "", by, "Changed the breach "+id, map[string]any{"words": words, "people_added": len(more)})
	})
}

// BreachHappened adds an event.
func (s *Store) BreachHappened(ctx context.Context, id string, e book.BreachEvent) (*book.Breach, error) {
	ags, err := s.Agencies(ctx)
	if err != nil {
		return nil, err
	}
	return s.change(ctx, id, func(tx pgx.Tx, b *book.Breach) error {
		if err := b.Take(e, ags, s.company()); err != nil {
			return err
		}
		e := b.Events[len(b.Events)-1]
		doc, _ := json.Marshal(e)
		_, err := tx.Exec(ctx, "INSERT INTO privacy.breach_events VALUES ($1,$2,$3,$4)", id, e.Seq, s.Now(), doc)
		return err
	})
}

// After says how far a part was read, and Read keeps it.
func (s *Store) After(ctx context.Context, agency, source string) (n int64, err error) {
	err = s.DB.QueryRow(ctx, "SELECT coalesce(max(after), 0) FROM privacy.pulled WHERE agency_id = $1 AND source = $2", agency, source).Scan(&n)
	return
}

func (s *Store) Read(ctx context.Context, agency, source string, after int64) error {
	_, err := s.DB.Exec(ctx, "INSERT INTO privacy.pulled VALUES ($1,$2,$3) ON CONFLICT (agency_id, source) DO UPDATE SET after = greatest(privacy.pulled.after, $3)", agency, source, after)
	return err
}
