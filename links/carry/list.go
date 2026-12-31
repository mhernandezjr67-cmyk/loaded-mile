package carry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Problem is something the asker can put right.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

// Item is one line of the list.
type Item struct {
	TripID string `json:"trip_id"`
	Found
	OpenedAt string `json:"opened_at"`
	AsideBy  string `json:"aside_by,omitempty"`
	AsideWhy string `json:"aside_why,omitempty"`
	AsideAt  string `json:"aside_at,omitempty"`
}

// Refusal is a message a part did not take.
type Refusal struct {
	Part  string `json:"part"`
	About string `json:"about"`
	Why   string `json:"why"`
	At    string `json:"at"`
}

// Board is how one agency stands.
type Board struct {
	Parts        []State           `json:"parts"`
	Carried      map[string]int64  `json:"carried"` // messages each part has taken
	Round        *Round            `json:"round"`   // nil until the first look
	Trips        int64             `json:"trips"`
	Open         map[string]int64  `json:"open"`
	Total        int64             `json:"total"`
	Aside        int64             `json:"aside"`
	Kinds        map[string]string `json:"kinds"`
	Refused      []Refusal         `json:"refused"` // the newest 100
	RefusedTotal int64             `json:"refused_total"`
}

func stamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Board counts.
func (c *Carrier) Board(ctx context.Context, agency string) (*Board, error) {
	b := &Board{Carried: map[string]int64{}, Open: map[string]int64{}, Kinds: Kinds, Refused: []Refusal{}}
	for _, n := range Order {
		s := State{Name: n}
		if p := c.Parts[n]; p != nil {
			s = p.State()
		}
		b.Parts = append(b.Parts, s)
	}
	if r, ok := c.Rounds()[agency]; ok {
		b.Round = &r
	}
	count := func(into map[string]int64, sql string) error {
		rows, err := c.DB.Query(ctx, sql, agency)
		if err != nil {
			return err
		}
		var k string
		var n int64
		_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error { into[k] = n; return nil })
		return err
	}
	if err := errors.Join(
		count(b.Carried, "SELECT part, count(*) FROM links.sent WHERE agency_id = $1 GROUP BY 1"),
		count(b.Open, "SELECT kind, count(*) FROM links.found WHERE agency_id = $1 AND closed_at IS NULL AND aside_at IS NULL GROUP BY 1"),
		c.DB.QueryRow(ctx, "SELECT (SELECT count(*) FROM links.seen WHERE agency_id = $1), (SELECT count(*) FROM links.found WHERE agency_id = $1 AND closed_at IS NULL AND aside_at IS NOT NULL), (SELECT count(*) FROM links.refused WHERE agency_id = $1)", agency).Scan(&b.Trips, &b.Aside, &b.RefusedTotal),
	); err != nil {
		return nil, err
	}
	for _, n := range b.Open {
		b.Total += n
	}
	rows, err := c.DB.Query(ctx, "SELECT part, about, why, at FROM links.refused WHERE agency_id = $1 ORDER BY at DESC, part, about LIMIT 100", agency)
	if err != nil {
		return nil, err
	}
	var r Refusal
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&r.Part, &r.About, &r.Why, &at}, func() error {
		r.At = stamp(&at)
		b.Refused = append(b.Refused, r)
		return nil
	})
	return b, err
}

var weight = []string{"stop_bill", "tell_death", "not_dead", "write_off", "membership", "va_first", "insurance", "tell_estate"}

const itemColumns = "trip_id, body, opened_at, aside_by, aside_why, aside_at"

func items(rows pgx.Rows, err error) ([]Item, error) {
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (i Item, err error) {
		var b []byte
		var opened, aside *time.Time
		var by, why *string
		if err = r.Scan(&i.TripID, &b, &opened, &by, &why, &aside); err != nil {
			return i, err
		}
		i.OpenedAt, i.AsideAt = stamp(opened), stamp(aside)
		if by != nil {
			i.AsideBy = *by
		}
		if why != nil {
			i.AsideWhy = *why
		}
		return i, json.Unmarshal(b, &i.Found)
	})
	return slices.Clip(append([]Item{}, l...)), err
}

// List gives what waits for a person, the weightiest first, or what was set aside.
func (c *Carrier) List(ctx context.Context, agency, kind string, aside bool, limit int) ([]Item, int64, error) {
	if _, ok := Kinds[kind]; !ok && kind != "" {
		return nil, 0, Problem{400, "bad_kind", "There is no kind " + kind + "."}
	}
	const where = " FROM links.found WHERE agency_id = $1 AND closed_at IS NULL AND ($2 = '' OR kind = $2) AND (aside_at IS NOT NULL) = $3"
	var n int64
	if err := c.DB.QueryRow(ctx, "SELECT count(*)"+where, agency, kind, aside).Scan(&n); err != nil {
		return nil, 0, err
	}
	l, err := items(c.DB.Query(ctx, "SELECT "+itemColumns+where+" ORDER BY array_position($4::text[], kind), COALESCE((body->>'cents')::bigint, 0) DESC, opened_at, trip_id LIMIT $5", agency, kind, aside, weight, limit))
	return l, n, err
}

// Trip is what is known of one trip: what waits, and what each part said last.
type Trip struct {
	TripID string                     `json:"trip_id"`
	Found  []Item                     `json:"found"`
	Said   map[string]json.RawMessage `json:"said"`
	Sent   map[string]string          `json:"sent"`    // when a part last took this trip
	No     []Refusal                  `json:"refused"` // what a part did not take of it
}

// One gives one trip.
func (c *Carrier) One(ctx context.Context, agency, trip string) (*Trip, error) {
	t := &Trip{TripID: trip, Said: map[string]json.RawMessage{}, Sent: map[string]string{}, No: []Refusal{}}
	var known bool
	if err := c.DB.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM links.seen WHERE agency_id = $1 AND trip_id = $2)", agency, trip).Scan(&known); err != nil {
		return nil, err
	}
	if !known {
		return nil, Problem{404, "no_trip", "This trip has not been carried."}
	}
	var err error
	if t.Found, err = items(c.DB.Query(ctx, "SELECT "+itemColumns+" FROM links.found WHERE agency_id = $1 AND trip_id = $2 AND closed_at IS NULL ORDER BY array_position($3::text[], kind)", agency, trip, weight)); err != nil {
		return nil, err
	}
	var part, why string
	var b []byte
	var at time.Time
	rows, err := c.DB.Query(ctx, "SELECT part, body FROM links.said WHERE agency_id = $1 AND trip_id = $2", agency, trip)
	if err != nil {
		return nil, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&part, &b}, func() error { t.Said[part] = slices.Clone(b); return nil }); err != nil {
		return nil, err
	}
	if rows, err = c.DB.Query(ctx, "SELECT part, at FROM links.sent WHERE agency_id = $1 AND about = $2", agency, trip); err != nil {
		return nil, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&part, &at}, func() error { t.Sent[part] = stamp(&at); return nil }); err != nil {
		return nil, err
	}
	if rows, err = c.DB.Query(ctx, "SELECT part, why, at FROM links.refused WHERE agency_id = $1 AND about = $2 ORDER BY part", agency, trip); err != nil {
		return nil, err
	}
	_, err = pgx.ForEachRow(rows, []any{&part, &why, &at}, func() error { t.No = append(t.No, Refusal{part, trip, why, stamp(&at)}); return nil })
	return t, err
}

// Aside takes a line off the list with a reason. It comes back when what it says changes.
func (c *Carrier) Aside(ctx context.Context, agency, trip, kind, why, by string) error {
	why = strings.TrimSpace(why)
	if why == "" || len(why) > 500 {
		return Problem{400, "why", "Say why, in at most 500 letters."}
	}
	return c.change(ctx, "UPDATE links.found SET aside_by = $4, aside_why = $5, aside_at = $6 WHERE agency_id = $1 AND trip_id = $2 AND kind = $3 AND closed_at IS NULL", agency, trip, kind, cmp.Or(by, "somebody"), why, c.Now())
}

// Back puts a line on the list again.
func (c *Carrier) Back(ctx context.Context, agency, trip, kind string) error {
	return c.change(ctx, "UPDATE links.found SET aside_by = NULL, aside_why = NULL, aside_at = NULL WHERE agency_id = $1 AND trip_id = $2 AND kind = $3 AND closed_at IS NULL", agency, trip, kind)
}

func (c *Carrier) change(ctx context.Context, sql string, args ...any) error {
	t, err := c.DB.Exec(ctx, sql, args...)
	if err == nil && t.RowsAffected() == 0 {
		return Problem{404, "not_there", "This is not on the list any more."}
	}
	return err
}
