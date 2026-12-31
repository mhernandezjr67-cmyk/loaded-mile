package desk

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/costs/calc"
)

// Trip is one call an ambulance went to, as other parts send it.
type Trip struct {
	ID       string `json:"trip_id"`
	Version  int64  `json:"version"`
	Day      string `json:"service_date"`
	Pool     string `json:"pool"`
	Level    string `json:"level"` // empty when nobody was carried
	Minutes  int64  `json:"minutes"`
	Miles    int64  `json:"miles_tenths"`
	Empty    int64  `json:"empty_miles_tenths"`
	Payer    string `json:"payer"`
	Contract string `json:"contract"`
	Charge   int64  `json:"charge_cents"`
	Paid     int64  `json:"paid_cents"`
	Open     int64  `json:"open_cents"`
	Gone     bool   `json:"gone"` // it never was, or belongs somewhere else
}

// Duty is one time on duty of one ambulance with its crew.
type Duty struct {
	ID      string `json:"duty_id"`
	Version int64  `json:"version"`
	Day     string `json:"date"` // the day it began
	Pool    string `json:"pool"`
	Minutes int64  `json:"minutes"`
	Gone    bool   `json:"gone"`
}

// Line is one cost, or income that is not for a ride.
type Line struct {
	ID       string `json:"cost_id"`
	Version  int64  `json:"version"`
	Kind     string `json:"kind"`
	Pool     string `json:"pool"`
	Cents    int64  `json:"cents"`
	First    string `json:"month"`
	Months   int    `json:"months"`    // how many months it is for; 0 means one
	ShareBps *int   `json:"share_bps"` // the part that is for ambulances, when others use it too; left out means all
	Note     string `json:"note"`
	Gone     bool   `json:"gone"`

	Source    string     `json:"-"`
	Who       string     `json:"-"`
	At        time.Time  `json:"-"`
	UndoneBy  *string    `json:"-"`
	UndoneAt  *time.Time `json:"-"`
	UndoneWhy *string    `json:"-"`
}

// Share is the part for ambulances in hundredths of a percent.
func (l *Line) Share() int {
	if l.ShareBps == nil {
		return 10000
	}
	return *l.ShareBps
}

// Income says whether this is money that came in.
func (l *Line) Income() bool { _, ok := calc.IncomeOf(l.Kind); return ok }

const most = 1_000_000_000_00 // a billion dollars; more is a typing mistake

func goodDay(d string) bool {
	t, err := time.Parse(time.DateOnly, d)
	return err == nil && t.Year() >= 2000 && t.Year() < 2200
}

func goodMonth(m string) bool { return len(m) == 7 && goodDay(m+"-01") }

func checkTrip(t *Trip) string {
	switch {
	case !text(t.ID, 1, 100):
		return "trip_id must have 1 to 100 letters"
	case t.Version < 0:
		return "version must not be below 0"
	case !goodDay(t.Day):
		return "service_date must be written YYYY-MM-DD"
	case !text(t.Pool, 1, 60) || !text(t.Payer, 0, 100) || !text(t.Contract, 0, 100):
		return "pool must be there, and no name may be longer than 60 letters for pool and 100 for payer and contract"
	case t.Level != "" && !slices.Contains(calc.Levels, t.Level):
		return "level must be " + strings.Join(calc.Levels, ", ") + ", or empty when nobody was carried"
	case t.Minutes < 0 || t.Minutes > 10000 || t.Miles < 0 || t.Miles > 1_000_000 || t.Empty < 0 || t.Empty > 1_000_000:
		return "minutes must be 0 to 10000 and miles 0 to 1000000 tenths"
	case t.Charge < 0 || t.Charge > most || t.Paid < -most || t.Paid > most || t.Open < 0 || t.Open > most:
		return "charge_cents and open_cents must not be below 0, and no amount above a billion dollars"
	}
	return ""
}

func checkDuty(d *Duty) string {
	switch {
	case !text(d.ID, 1, 100):
		return "duty_id must have 1 to 100 letters"
	case d.Version < 0:
		return "version must not be below 0"
	case !goodDay(d.Day):
		return "date must be written YYYY-MM-DD"
	case !text(d.Pool, 1, 60):
		return "pool must have 1 to 60 letters"
	case d.Minutes < 0 || d.Minutes > 10000:
		return "minutes must be 0 to 10000"
	}
	return ""
}

func checkLine(l *Line) string {
	_, cost := calc.KindOf(l.Kind)
	switch {
	case !text(l.ID, 1, 100):
		return "cost_id must have 1 to 100 letters"
	case l.Version < 0:
		return "version must not be below 0"
	case !cost && !l.Income():
		return "kind is not one we know"
	case !text(l.Pool, 0, 60) || !text(l.Note, 0, 300):
		return "pool may have 60 letters and note 300"
	case l.Income() && l.Pool != "":
		return "income belongs to the whole agency, so it has no pool"
	case l.Cents < -most || l.Cents > most:
		return "cents must not be above a billion dollars"
	case !goodMonth(l.First):
		return "month must be written YYYY-MM"
	case l.Months < 0 || l.Months > 600:
		return "months must be 1 to 600"
	case l.ShareBps != nil && (*l.ShareBps < 0 || *l.ShareBps > 10000):
		return "share_bps must be 0 to 10000"
	}
	return ""
}

// Count says what a batch did.
type Count struct {
	Taken int `json:"taken"`
	Old   int `json:"old"` // the same or something newer was there already
}

func (s *Service) batch(ctx context.Context, agency, name string, n int, check func(int) string, put func(*pgx.Batch, *Tx, int)) (*Count, error) {
	if n == 0 || n > 1000 {
		return nil, bad("bad_batch", "Send 1 to 1,000 %s at a time.", name)
	}
	for i := range n {
		if why := check(i); why != "" {
			return nil, bad("bad_"+strings.TrimSuffix(name, "s"), "%s[%d]: %s.", name, i, why)
		}
	}
	c := &Count{}
	err := s.In(ctx, agency, func(t *Tx) error {
		*c = Count{}
		b := &pgx.Batch{}
		for i := range n {
			put(b, t, i)
		}
		r := t.SendBatch(ctx, b)
		for range n {
			tag, err := r.Exec()
			if err != nil {
				r.Close() //nolint:errcheck // the first error counts
				return err
			}
			if tag.RowsAffected() == 1 {
				c.Taken++
			} else {
				c.Old++
			}
		}
		return r.Close()
	})
	return c, err
}

// TakeTrips keeps the newest version of each trip. The same thing twice changes nothing.
func (s *Service) TakeTrips(ctx context.Context, agency string, l []Trip) (*Count, error) {
	return s.batch(ctx, agency, "trips", len(l), func(i int) string { return checkTrip(&l[i]) }, func(b *pgx.Batch, t *Tx, i int) {
		x := &l[i]
		b.Queue(`INSERT INTO trips (agency_id, trip_id, version, day, pool, level, minutes, miles, empty_miles, payer, contract, charge_cents, paid_cents, open_cents, gone)
			VALUES ($1,$2,$3,$4::date,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) ON CONFLICT (agency_id, trip_id) DO UPDATE SET version=excluded.version, day=excluded.day, pool=excluded.pool, level=excluded.level,
			minutes=excluded.minutes, miles=excluded.miles, empty_miles=excluded.empty_miles, payer=excluded.payer, contract=excluded.contract, charge_cents=excluded.charge_cents, paid_cents=excluded.paid_cents,
			open_cents=excluded.open_cents, gone=excluded.gone WHERE trips.version < excluded.version`,
			t.Agency.ID, x.ID, x.Version, x.Day, strings.TrimSpace(x.Pool), x.Level, x.Minutes, x.Miles, x.Empty, strings.TrimSpace(x.Payer), strings.TrimSpace(x.Contract), x.Charge, x.Paid, x.Open, x.Gone)
	})
}

// TakeDuties keeps the newest version of each duty.
func (s *Service) TakeDuties(ctx context.Context, agency string, l []Duty) (*Count, error) {
	return s.batch(ctx, agency, "duties", len(l), func(i int) string { return checkDuty(&l[i]) }, func(b *pgx.Batch, t *Tx, i int) {
		x := &l[i]
		b.Queue(`INSERT INTO duties (agency_id, duty_id, version, day, pool, minutes, gone) VALUES ($1,$2,$3,$4::date,$5,$6,$7) ON CONFLICT (agency_id, duty_id) DO UPDATE SET version=excluded.version, day=excluded.day,
			pool=excluded.pool, minutes=excluded.minutes, gone=excluded.gone WHERE duties.version < excluded.version`, t.Agency.ID, x.ID, x.Version, x.Day, strings.TrimSpace(x.Pool), x.Minutes, x.Gone)
	})
}

const lineInsert = `INSERT INTO lines (agency_id, line_id, version, kind, pool, cents, first_month, months, share_bps, note, source, who, at, undone_by, undone_at, undone_why)
	VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`

// TakeLines keeps the newest version of each cost another part sends. What a person took back stays taken back.
func (s *Service) TakeLines(ctx context.Context, agency, source string, l []Line) (*Count, error) {
	return s.batch(ctx, agency, "costs", len(l), func(i int) string {
		if why := checkLine(&l[i]); why != "" {
			return why
		}
		if strings.HasPrefix(l[i].ID, "hand-") {
			return "cost_id may not start with hand-, which is for people"
		}
		return ""
	}, func(b *pgx.Batch, t *Tx, i int) {
		x := &l[i]
		var by, why *string
		var at *time.Time
		if x.Gone {
			by, why, at = &source, new("It is gone where it came from"), &t.Now
		}
		b.Queue(lineInsert+` ON CONFLICT (agency_id, line_id) DO UPDATE SET version=excluded.version, kind=excluded.kind, pool=excluded.pool, cents=excluded.cents, first_month=excluded.first_month, months=excluded.months,
			share_bps=excluded.share_bps, note=excluded.note, source=excluded.source, at=excluded.at, undone_by=excluded.undone_by, undone_at=excluded.undone_at, undone_why=excluded.undone_why
			WHERE lines.version < excluded.version AND (lines.undone_by IS NULL OR lines.undone_by = lines.source)`,
			t.Agency.ID, x.ID, x.Version, x.Kind, strings.TrimSpace(x.Pool), x.Cents, x.First, max(1, x.Months), x.Share(), strings.TrimSpace(x.Note), source, source, t.Now, by, at, why)
	})
}

var onceForm = regexp.MustCompile(`^[A-Z2-7]{16}$`)

// Once is a number for one form, so that sending it twice writes one cost.
func Once() string { return newID("") }

// AddLines writes down costs a person typed or put in a file. All or none. The same once again changes nothing.
func (s *Service) AddLines(ctx context.Context, w *Who, agency, source, once string, l []Line) error {
	if err := w.must(agency); err != nil {
		return err
	}
	if len(l) == 0 {
		return bad("empty", "There is no cost in it.")
	}
	if !onceForm.MatchString(once) {
		once = Once()
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		var there bool
		if err := t.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM lines WHERE agency_id=$1 AND line_id=$2)", agency, "hand-"+once+"-1").Scan(&there); err != nil || there {
			return err
		}
		for i := range l {
			x := &l[i]
			x.ID, x.Version = fmt.Sprintf("hand-%s-%d", once, i+1), 1
			if why := checkLine(x); why != "" {
				return bad("bad_cost", "Cost %d: %s.", i+1, why)
			}
			if err := t.exec(lineInsert, t.Agency.ID, x.ID, 1, x.Kind, strings.TrimSpace(x.Pool), x.Cents, x.First, max(1, x.Months), x.Share(), strings.TrimSpace(x.Note), source, w.Name, t.Now, nil, nil, nil); err != nil {
				return err
			}
		}
		what := "Wrote down a cost"
		if len(l) > 1 {
			what = fmt.Sprintf("Took in %d costs from a file", len(l))
		}
		return t.log(w.Name, what, l[0].First+", "+Words(l[0].Kind)+", "+Dollars(l[0].Cents))
	})
}

// Undo takes a cost back. It stays in the list, crossed out.
func (s *Service) Undo(ctx context.Context, w *Who, agency, id, why string) error {
	if !text(why, 3, 300) && w.Can(agency) {
		return bad("no_reason", "Say why it is taken back.")
	}
	return s.turn(ctx, w, agency, id, func(t *Tx, undone bool) (string, error) {
		if undone {
			return "", clash("undone", "It was taken back already.")
		}
		return "Took a cost back: " + strings.TrimSpace(why), t.exec("UPDATE lines SET undone_by=$3, undone_at=$4, undone_why=$5 WHERE agency_id=$1 AND line_id=$2", agency, id, w.Name, t.Now, strings.TrimSpace(why))
	})
}

// Restore counts a cost again that was taken back by mistake.
func (s *Service) Restore(ctx context.Context, w *Who, agency, id string) error {
	return s.turn(ctx, w, agency, id, func(t *Tx, undone bool) (string, error) {
		if !undone {
			return "", clash("not_undone", "This cost is not taken back.")
		}
		return "Counted a cost again", t.exec("UPDATE lines SET undone_by=NULL, undone_at=NULL, undone_why=NULL WHERE agency_id=$1 AND line_id=$2", agency, id)
	})
}

func (s *Service) turn(ctx context.Context, w *Who, agency, id string, do func(t *Tx, undone bool) (string, error)) error {
	if err := w.must(agency); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		var kind, month string
		var cents int64
		var undone bool
		err := t.QueryRow(ctx, "SELECT kind, first_month, cents, undone_by IS NOT NULL FROM lines WHERE agency_id=$1 AND line_id=$2 FOR UPDATE", agency, id).Scan(&kind, &month, &cents, &undone)
		if err == pgx.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		what, err := do(t, undone)
		if err != nil {
			return err
		}
		return t.log(w.Name, what, month+", "+Words(kind)+", "+Dollars(cents))
	})
}

// Words says a kind of cost or income plainly.
func Words(kind string) string {
	if k, ok := calc.KindOf(kind); ok {
		return k.Words
	}
	if k, ok := calc.IncomeOf(kind); ok {
		return k.Words
	}
	return kind
}

// Dollars writes cents the way people read them.
func Dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	n := fmt.Sprint(c / 100)
	for i := len(n) - 3; i > 0; i -= 3 {
		n = n[:i] + "," + n[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, n, c%100)
}
