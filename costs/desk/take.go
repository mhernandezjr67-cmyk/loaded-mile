package desk

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// What comes from another part's books has no version of its own. These keep what is new or different and
// leave the rest alone, so the same news twice changes nothing and a page never says that something changed when nothing did.

// SyncTrips takes trips as they are now.
func (s *Service) SyncTrips(ctx context.Context, agency string, l []Trip) (int, error) {
	return keep(ctx, s, agency, l, `SELECT trip_id, version, day::text, pool, level, minutes, miles, empty_miles, payer, contract, charge_cents, paid_cents, open_cents, gone FROM trips WHERE agency_id=$1 AND trip_id = ANY($2)`,
		func(r pgx.CollectableRow) (t Trip, err error) {
			err = r.Scan(&t.ID, &t.Version, &t.Day, &t.Pool, &t.Level, &t.Minutes, &t.Miles, &t.Empty, &t.Payer, &t.Contract, &t.Charge, &t.Paid, &t.Open, &t.Gone)
			return t, err
		}, func(t *Trip) (string, *int64, bool) { return t.ID, &t.Version, t.Gone }, func(a, b Trip) bool { a.Version, b.Version = 0, 0; return a == b }, s.TakeTrips)
}

// SyncDuties takes hours on duty as they are now.
func (s *Service) SyncDuties(ctx context.Context, agency string, l []Duty) (int, error) {
	return keep(ctx, s, agency, l, `SELECT duty_id, version, day::text, pool, minutes, gone FROM duties WHERE agency_id=$1 AND duty_id = ANY($2)`,
		func(r pgx.CollectableRow) (d Duty, err error) {
			err = r.Scan(&d.ID, &d.Version, &d.Day, &d.Pool, &d.Minutes, &d.Gone)
			return d, err
		}, func(d *Duty) (string, *int64, bool) { return d.ID, &d.Version, d.Gone }, func(a, b Duty) bool { a.Version, b.Version = 0, 0; return a == b }, s.TakeDuties)
}

// SyncLines takes costs as they are now.
func (s *Service) SyncLines(ctx context.Context, agency, source string, l []Line) (int, error) {
	return keep(ctx, s, agency, l, `SELECT line_id, version, kind, cents, first_month, note, coalesce(undone_by, '') = source FROM lines WHERE agency_id=$1 AND line_id = ANY($2)`,
		func(r pgx.CollectableRow) (x Line, err error) {
			err = r.Scan(&x.ID, &x.Version, &x.Kind, &x.Cents, &x.First, &x.Note, &x.Gone)
			return x, err
		}, func(x *Line) (string, *int64, bool) { return x.ID, &x.Version, x.Gone },
		func(a, b Line) bool {
			return a.Kind == b.Kind && a.Cents == b.Cents && a.First == b.First && a.Note == b.Note && a.Gone == b.Gone
		},
		func(ctx context.Context, agency string, l []Line) (*Count, error) {
			return s.TakeLines(ctx, agency, source, l)
		})
}

func keep[T any](ctx context.Context, s *Service, agency string, l []T, sql string, scan func(pgx.CollectableRow) (T, error), key func(*T) (string, *int64, bool), same func(a, b T) bool, take func(context.Context, string, []T) (*Count, error)) (n int, err error) {
	for len(l) > 0 {
		part := l[:min(1000, len(l))]
		l = l[len(part):]
		ids := make([]string, len(part))
		for i := range part {
			ids[i], _, _ = key(&part[i])
		}
		was := map[string]T{}
		if err := s.In(ctx, agency, func(t *Tx) error {
			rows, err := t.Query(ctx, sql, agency, ids)
			if err != nil {
				return err
			}
			have, err := pgx.CollectRows(rows, scan)
			for i := range have {
				id, _, _ := key(&have[i])
				was[id] = have[i]
			}
			return err
		}); err != nil {
			return n, err
		}
		var news []T
		for _, x := range part {
			id, version, gone := key(&x)
			old, there := was[id]
			if !there && gone || there && same(old, x) {
				continue // it never was here, or nothing is different
			}
			*version = 1
			if there {
				_, v, _ := key(&old)
				*version = *v + 1
			}
			news = append(news, x)
		}
		if len(news) == 0 {
			continue
		}
		c, err := take(ctx, agency, news)
		if err != nil {
			return n, err
		}
		n += c.Taken
	}
	return n, nil
}

// Source is another part this one reads, and how that goes.
type Source struct {
	Name    string
	At      time.Time // the last time it worked
	Until   string    // the day up to which there is something, when the part says so
	Trouble string
}

// Heard notes how reading a part went.
func (s *Service) Heard(ctx context.Context, agency, name, until, trouble string) error {
	return s.In(ctx, agency, func(t *Tx) error {
		if trouble != "" {
			return t.exec("INSERT INTO sources (agency_id, name, trouble) VALUES ($1,$2,$3) ON CONFLICT (agency_id, name) DO UPDATE SET trouble=excluded.trouble", agency, name, cut(trouble, 300))
		}
		return t.exec("INSERT INTO sources (agency_id, name, at, until) VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, name) DO UPDATE SET at=excluded.at, until=excluded.until, trouble=''", agency, name, t.Now, until)
	})
}

// Sources lists them.
func (s *Service) Sources(ctx context.Context, agency string) (out []Source, err error) {
	err = s.In(ctx, agency, func(t *Tx) error {
		rows, err := t.Query(ctx, "SELECT name, coalesce(at, 'epoch'), until, trouble FROM sources WHERE agency_id=$1 ORDER BY name", agency)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Source])
		for i := range out {
			out[i].At = out[i].At.In(t.Now.Location())
		}
		return err
	})
	return out, err
}
