package book

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/events/deal"
	"loadedmile/events/door"
)

//go:embed schema.sql
var schema string

type Book struct {
	DB   *pgxpool.Pool
	Set  *Setup
	Now  func() time.Time
	Door *door.Door // who gets in. Without one, everybody on this computer

	Crash func() // a test kills the program right before it would save

	gone gone
}

// Open connects and keeps every query inside this part's own schema.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL cannot be read")
	}
	c.ConnConfig.RuntimeParams["search_path"] = "events"
	return pgxpool.NewWithConfig(ctx, c)
}

func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(727009);"+schema)
	return err
}

// No is an answer that says no. Code is stable and Text is for people.
type No struct {
	Status int
	Code   string
	Text   string
}

func (n *No) Error() string { return n.Text }

func no(status int, code, format string, a ...any) error {
	return &No{status, code, fmt.Sprintf(format, a...)}
}

func js(v any) []byte { raw, _ := json.Marshal(v); return raw }

// Order is what a person asks the program to do with an event.
type Order struct {
	MessageID string `json:"message_id"` // the caller's own number, so that pressing twice counts once
	AgencyID  string `json:"agency_id"`
	EventID   string `json:"event_id"` // empty for a new one
	By        string `json:"by"`
	Do        string `json:"do"` // ask, change, quote, agree, decline, hold, let_go, worked, cancel, invoice, credit or pay

	Facts     *deal.Facts     `json:"facts"`
	Agreed    *deal.Agreed    `json:"agreed"`
	Unit      string          `json:"unit"`
	Worked    *deal.Worked    `json:"worked"`
	Payment   *deal.Payment   `json:"payment"`
	Cancelled *deal.Cancelled `json:"cancelled"`
	Why       string          `json:"why"`
	Hold      *Holding        `json:"hold"`
}

// Holding names a vehicle and a crew in dispatch, and the dispatcher who gives them.
type Holding struct {
	Vehicle    string    `json:"vehicle_id"`
	Crew       []string  `json:"crew"`
	Dispatcher string    `json:"dispatcher"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
}

// Event is one event with what follows from it.
type Event struct {
	EventID  string     `json:"event_id"`
	AgencyID string     `json:"agency_id"`
	State    deal.State `json:"state"`
	Stage    string     `json:"stage"` // asked, quoted, agreed, over, billed, paid, cancelled or declined
	Owed     int64      `json:"owed_cents"`
	Offer    string     `json:"offer"` // the number of the quote that can be agreed now
	Firm     bool       `json:"firm"`
	Needs    int        `json:"guide_needs"` // ambulances, by the rule of the place
	Has      int        `json:"ambulances"`  // at the thinnest moment
	Todo     []Todo     `json:"todo"`
	History  []Done     `json:"history,omitempty"`
}

type Todo struct {
	Kind string `json:"kind"`
	Unit string `json:"unit,omitempty"`
	Text string `json:"text"`
	By   string `json:"by,omitempty"`
	Late bool   `json:"late"`
}

type Done struct {
	Act deal.Act  `json:"act"`
	By  string    `json:"by"`
	At  time.Time `json:"at"`
}

var needs = map[string]func(o *Order) bool{
	"ask": func(o *Order) bool { return o.Facts != nil }, "change": func(o *Order) bool { return o.Facts != nil }, "quote": nil, "agree": func(o *Order) bool { return o.Agreed != nil }, "decline": nil,
	"hold": func(o *Order) bool { return o.Hold != nil && o.Unit != "" }, "let_go": func(o *Order) bool { return o.Unit != "" }, "worked": func(o *Order) bool { return o.Worked != nil && o.Unit != "" },
	"cancel": func(o *Order) bool { return o.Cancelled != nil }, "invoice": nil, "credit": nil, "pay": func(o *Order) bool { return o.Payment != nil },
}

// Do carries one order out, whole or not at all.
func (b *Book) Do(ctx context.Context, o Order) (*Event, error) {
	a := b.Set.agency(o.AgencyID)
	o.By = strings.TrimSpace(o.By)
	need, known := needs[o.Do]
	switch {
	case a == nil:
		return nil, no(404, "not_found", "There is no such agency.")
	case !known:
		return nil, no(400, "bad_kind", "There is no order %q.", o.Do)
	case o.By == "" || o.MessageID == "" || need != nil && !need(&o):
		return nil, no(400, "missing", "Say who does this, give it a number (message_id), and send what belongs to %q.", o.Do)
	case o.Do == "ask" && o.EventID != "":
		return nil, no(400, "bad_value", "A new event gets its number here.")
	}
	id := o.EventID
	var undo func() // gives an ambulance back when the rest fails
	err := pgx.BeginFunc(ctx, b.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "events/"+o.AgencyID); err != nil {
			return err
		}
		var was string
		if err := tx.QueryRow(ctx, `SELECT event_id FROM acts WHERE agency_id=$1 AND message_id=$2`, o.AgencyID, o.MessageID).Scan(&was); err == nil {
			if id != "" && id != was {
				return no(409, "used", "This message_id was used for another event.")
			}
			id = was
			return nil // done already
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var s deal.State
		acts := 0
		if o.Do == "ask" {
			id = "EV-" + rand.Text()[:10]
		} else if err := tx.QueryRow(ctx, `SELECT state, acts FROM events WHERE event_id=$1 AND agency_id=$2`, id, o.AgencyID).Scan(&s, &acts); errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_found", "There is no such event.")
		} else if err != nil {
			return err
		}
		act, back, err := b.act(ctx, tx, a, &s, &o)
		undo = back
		if err != nil {
			return err
		}
		next, err := s.Do(*act)
		if err != nil {
			return err
		}
		if act.Paper != nil {
			pdf, err := printed(a, &next, act.Paper, b.Now())
			if err != nil {
				return err
			}

			if _, err := tx.Exec(ctx, `INSERT INTO papers (agency_id, number, event_id, pdf) VALUES ($1,$2,$3,$4)`, a.AgencyID, act.Paper.Number, id, pdf); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO events (event_id, agency_id, state, starts, acts) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (event_id) DO UPDATE SET state=excluded.state, starts=excluded.starts, acts=excluded.acts`, id, a.AgencyID, js(next), next.Facts.Start(), acts+1); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO acts (event_id, number, agency_id, message_id, act, by, at) VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, acts+1, a.AgencyID, o.MessageID, js(act), o.By, b.Now()); err != nil {
			return err
		}
		if b.Crash != nil {
			b.Crash()
		}
		return nil
	})
	if err != nil {
		if undo != nil {
			undo()
		}
		var n *deal.No
		if errors.As(err, &n) {
			status := 409
			if slices.Contains([]string{"missing", "bad_value", "bad_time", "bad_date", "bad_kind", "why"}, n.Code) {
				status = 400
			}
			return nil, no(status, n.Code, "%s", n.Text)
		}
		return nil, err
	}
	return b.Get(ctx, o.AgencyID, id)
}

// act turns an order into an act, with the numbers and prices of this moment.
func (b *Book) act(ctx context.Context, tx pgx.Tx, a *Agency, s *deal.State, o *Order) (*deal.Act, func(), error) {
	act := &deal.Act{Kind: o.Do, Unit: o.Unit, Why: strings.TrimSpace(o.Why), Agreed: o.Agreed, Worked: o.Worked, Payment: o.Payment, Cancelled: o.Cancelled}
	now := b.Now()
	today := now.In(a.zone).Format(time.DateOnly)
	in := func(days int) string { return now.In(a.zone).AddDate(0, 0, days).Format(time.DateOnly) }
	number := func(kind, mark string) (string, error) {
		var n int
		year := now.In(a.zone).Year()
		err := tx.QueryRow(ctx, `INSERT INTO numbers (agency_id, kind, year, last) VALUES ($1,$2,$3,1) ON CONFLICT (agency_id, kind, year) DO UPDATE SET last = numbers.last+1 RETURNING last`, a.AgencyID, kind, year).Scan(&n)
		return fmt.Sprintf("%s-%d-%04d", mark, year, n), err
	}
	switch o.Do {
	case "ask", "change":
		if err := o.Facts.Check(a.Prices); err != nil {
			return nil, nil, err
		}
		if o.Facts.Guide != "" && a.guide(o.Facts.Guide) == nil {
			return nil, nil, no(400, "bad_value", "The setup has no rule of %q.", o.Facts.Guide)
		}
		act.Facts = o.Facts
	case "quote":
		if err := s.Facts.Check(a.Prices); err != nil { // the price list may have changed since
			return nil, nil, err
		}
		n, err := number("quote", "Q")
		if err != nil {
			return nil, nil, err
		}
		act.Paper = deal.Quote(&s.Facts, s.Version, a.Prices, a.Terms, n, today, in(a.Terms.Valid))
	case "agree":
		if o.Agreed.On > today {
			return nil, nil, no(400, "bad_date", "That day has not come yet.")
		}
	case "invoice":
		days := a.Terms.PayDays
		if q := s.Quoted(); q != nil {
			days = q.Terms.PayDays
		}
		n, err := number("invoice", "INV")
		if err != nil {
			return nil, nil, err
		}
		if act.Paper, err = s.Invoice(n, today, in(days), act.Why); err != nil {
			return nil, nil, err
		}
	case "credit":
		old := s.Billed()
		if old == nil {
			return nil, nil, no(409, "not_found", "There is no invoice to credit.")
		}
		if act.Why == "" {
			return nil, nil, no(400, "missing", "Say why the invoice is credited. The host will read it.")
		}
		n, err := number("credit", "CR")
		if err != nil {
			return nil, nil, err
		}
		act.Paper = &deal.Paper{Number: n, Kind: "credit", Of: old.Number, Version: old.Version, On: today, Lines: old.Lines, Cents: old.Cents, Note: act.Why}
	case "worked":
		if o.Worked.Released.After(now) {
			return nil, nil, no(400, "bad_time", "That moment has not come yet.")
		}
		if o.Worked.Away == nil {
			o.Worked.Away = []deal.Away{}
		}
	case "pay":
		if o.Payment.On > today {
			return nil, nil, no(400, "bad_date", "That day has not come yet.")
		}
	case "cancel":
		if o.Cancelled.At.After(now) {
			return nil, nil, no(400, "bad_time", "That moment has not come yet.")
		}
	case "hold":
		if !slices.Contains(s.Facts.Units(), o.Unit) {
			return nil, nil, no(404, "not_found", "This event has no %s.", o.Unit)
		}
		if _, held := s.Holds[o.Unit]; held {
			return nil, nil, no(409, "already_there", "%s has an ambulance already.", o.Unit)
		}
		if !s.Firm() {
			return nil, nil, no(409, "not_agreed", "Hold an ambulance after the host has agreed, or it stands idle for nothing.")
		}
		h, undo, err := b.hold(ctx, a, s, o)
		act.Hold = h
		return act, undo, err
	case "let_go":
		h, held := s.Holds[o.Unit]
		if !held {
			return nil, nil, no(404, "not_found", "%s has no ambulance.", o.Unit)
		}
		if err := b.letGo(ctx, a, h.ShiftID, o.Hold, or(act.Why, "The event does not need it")); err != nil {
			return nil, nil, err
		}
	}
	return act, nil, nil
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Get reads one event with its history.
func (b *Book) Get(ctx context.Context, agency, id string) (*Event, error) {
	list, err := b.list(ctx, agency, id, true)
	if err != nil {
		return nil, err
	}
	if len(list) != 1 {
		return nil, no(404, "not_found", "There is no such event.")
	}
	e := list[0]
	rows, err := b.DB.Query(ctx, `SELECT act, by, at FROM acts WHERE event_id=$1 ORDER BY number`, id)
	if err != nil {
		return nil, err
	}
	e.History, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Done])
	return &e, err
}

// List gives the events of an agency, the next one first. Without all, only those that still need something.
func (b *Book) List(ctx context.Context, agency string, all bool) ([]Event, error) {
	if b.Set.agency(agency) == nil {
		return nil, no(404, "not_found", "There is no such agency.")
	}
	return b.list(ctx, agency, "", all)
}

func (b *Book) list(ctx context.Context, agency, id string, all bool) ([]Event, error) {
	a := b.Set.agency(agency)
	if a == nil {
		return nil, no(404, "not_found", "There is no such agency.")
	}
	rows, err := b.DB.Query(ctx, `SELECT event_id, agency_id, state FROM events WHERE agency_id=$1 AND ($2='' OR event_id=$2) ORDER BY starts, event_id`, agency, id)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e Event, err error) {
		return e, r.Scan(&e.EventID, &e.AgencyID, &e.State)
	})
	if err != nil {
		return nil, err
	}
	out := []Event{}
	for _, e := range list {
		b.follow(a, &e)
		if done := e.Stage == "paid" || e.Stage == "declined" || e.Stage == "cancelled"; all || !done || len(e.Todo) > 0 {
			out = append(out, e)
		}
	}
	return out, nil
}

// follow works out what stage an event is in, and what a person has to do about it.
func (b *Book) follow(a *Agency, e *Event) {
	s, now := &e.State, b.Now()
	today := now.In(a.zone).Format(time.DateOnly)
	e.Todo = []Todo{}
	add := func(kind, unit, by, f string, v ...any) {
		e.Todo = append(e.Todo, Todo{kind, unit, fmt.Sprintf(f, v...), by, by != "" && by < today})
	}
	day := func(t time.Time, back int) string { return t.In(a.zone).AddDate(0, 0, -back).Format(time.DateOnly) }
	e.Owed, e.Firm, e.Has = s.Owed(), s.Firm(), s.Facts.Least(a.Prices)
	if q := s.Quoted(); q != nil {
		e.Has = s.Facts.Least(q.Prices)
	}
	if g := a.guide(s.Facts.Guide); g != nil {
		e.Needs = g.Needs(s.Facts.People)
	}
	if q := s.Offer(); q != nil && !e.Firm {
		e.Offer = q.Number
	}
	start, over := s.Facts.Start(), !now.Before(s.Facts.End())
	billed := s.Billed()
	last := day(start, a.Terms.Notice)
	owes := s.Cancelled != nil && charged(s) // a late cancellation that still has to be billed
	switch {
	case billed != nil && e.Owed <= 0:
		e.Stage = "paid"
	case billed != nil:
		e.Stage = "billed"
		if billed.Until < today {
			add("overdue", "", billed.Until, "%s of invoice %s is not paid.", dollars(e.Owed), billed.Number)
		}
	case s.Declined != "":
		e.Stage = "declined"
	case s.Cancelled != nil:
		if e.Stage = "cancelled"; owes {
			add("bill", "", "", "It was cancelled too late to be free. Make the invoice, or credit it if you want to let it go.")
		}
	case !e.Firm && s.Agreed != nil:
		e.Stage = "asked"
		if e.Offer != "" {
			e.Stage = "quoted"
		}
		add("agree", "", last, "The request changed after it was agreed. The host has to agree to a new quote.")
	case !e.Firm && e.Offer == "":
		e.Stage = "asked"
		add("quote", "", last, "The host waits for a price.")
	case !e.Firm:
		e.Stage = "quoted"
		add("agree", "", last, "The host has not agreed yet.")
	case over:
		e.Stage = "over"
		if m := s.Missing(); len(m) > 0 {
			add("hours", "", day(s.Facts.End(), -1), "Write down when %s came and went.", strings.Join(m, ", "))
		} else {
			add("bill", "", day(s.Facts.End(), -3), "Everything is there for the invoice.")
		}
	default:
		e.Stage = "agreed"
	}
	if q := s.Quoted(); q != nil && billed == nil && s.Cancelled == nil && s.Paid() < q.Deposit {
		add("deposit", "", last, "%s of the deposit has not come.", dollars(q.Deposit-s.Paid()))
	}
	if e.Owed < 0 && (billed != nil || s.Declined != "" || s.Cancelled != nil && !owes) {
		add("give_back", "", "", "The host paid %s too much. Give it back.", dollars(-e.Owed))
	}
	live := s.Cancelled == nil && s.Declined == "" && billed == nil && !over
	if live && e.Needs > e.Has {
		add("too_few", "", last, "The rule of %s asks for %d ambulances for %d people. At the thinnest moment it has %d.", s.Facts.Guide, e.Needs, s.Facts.People, e.Has)
	}
	prices := a.Prices
	if q := s.Quoted(); q != nil {
		prices = q.Prices
	}
	for _, u := range s.Facts.Units() {
		h, held := s.Holds[u]
		p := s.Facts.Post(u)
		k := deal.PriceOf(prices, p.PriceID)
		switch {
		case held && !live && !over:
			add("let_go", u, "", "%s still holds %s in dispatch. Give it back.", u, h.Vehicle)
		case held && live && b.gone.has(h.ShiftID):
			add("gone", u, day(p.Start, 0), "%s was dropped in dispatch. %s has no ambulance.", h.Vehicle, u)
		case held && live && (h.Start.After(p.Start) || h.End.Before(p.End)):
			add("times", u, day(p.Start, 0), "%s is held for other hours than %s needs now.", h.Vehicle, u)
		case !held && live && e.Firm && k != nil && k.Ambulance && b.Set.Dispatch != "":
			add("hold", u, day(p.Start, 3), "No ambulance is held for %s.", u)
		}
	}
	slices.SortStableFunc(e.Todo, func(x, y Todo) int {
		if (x.By == "") != (y.By == "") {
			if x.By == "" {
				return 1
			}
			return -1
		}
		return strings.Compare(x.By, y.By)
	})
}

// charged says whether a cancelled event still has something to pay.
func charged(s *deal.State) bool {
	if s.Billed() != nil {
		return false
	}
	for _, p := range s.Papers { // it was billed once and a person credited it, so it was let go
		if p.Kind == "credit" {
			return false
		}
	}
	_, err := s.Invoice("", "", "", "")
	return err == nil
}

// Rebuild makes every event again out of its acts, and says which ones differ.
func (b *Book) Rebuild(ctx context.Context) (differ []string, err error) {
	rows, err := b.DB.Query(ctx, `SELECT e.event_id, e.state, (SELECT jsonb_agg(act ORDER BY number) FROM acts x WHERE x.event_id=e.event_id) FROM events e ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	var id string
	var is deal.State
	var acts []deal.Act
	_, err = pgx.ForEachRow(rows, []any{&id, &is, &acts}, func() error {
		var s deal.State
		for _, x := range acts {
			if s, err = s.Do(x); err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
		}
		var again deal.State
		json.Unmarshal(js(s), &again)
		if string(js(again)) != string(js(is)) {
			differ = append(differ, id)
		}
		is, acts = deal.State{}, nil
		return nil
	})
	return
}
