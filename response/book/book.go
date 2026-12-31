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

	"loadedmile/response/door"
	"loadedmile/response/rule"
)

//go:embed schema.sql
var schema string

type Book struct {
	DB   *pgxpool.Pool
	Set  *Setup
	Now  func() time.Time
	Door *door.Door // who gets in. Without one, everybody on this computer

	Crash func(where string) // the proof kills the program here

	link link
}

// Open connects and keeps every query inside this part's own schema.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL cannot be read")
	}
	c.ConnConfig.RuntimeParams["search_path"] = "response"
	return pgxpool.NewWithConfig(ctx, c)
}

func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(727008);"+schema)
	return err
}

func (b *Book) crash(where string) {
	if b.Crash != nil {
		b.Crash(where)
	}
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

// locked runs f with this contract to itself.
func (b *Book) locked(ctx context.Context, agency, contract string, f func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, b.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "response/"+agency+"/"+contract); err != nil {
			return err
		}
		if err := f(tx); err != nil {
			return err
		}
		b.crash("before commit")
		return nil
	})
}

// Taken is what became of a file.
type Taken struct {
	Calls   int       `json:"calls"`
	New     int       `json:"new"`
	Changed int       `json:"changed"`
	Same    int       `json:"same"`
	Refused []Refused `json:"refused"`
}

// TakeFile keeps the calls of a spreadsheet. The same file twice changes nothing.
func (b *Book) TakeFile(ctx context.Context, agency, contract, by, name string, raw []byte) (*Taken, error) {
	_, c, err := b.Set.contract(agency, contract)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(by) == "" {
		return nil, no(400, "missing", "Say who adds the file.")
	}
	list, refused, err := ReadFile(raw, c)
	if err != nil {
		return nil, err
	}
	out, err := b.Put(ctx, agency, contract, list, name, by)
	if err == nil && refused != nil {
		out.Refused = refused
	}
	return out, err
}

// Put keeps what a source says. A time that was known stays when a later file leaves it empty.
func (b *Book) Put(ctx context.Context, agency, contract string, list []Facts, source, by string) (*Taken, error) {
	out := &Taken{Calls: len(list), Refused: []Refused{}}
	return out, b.locked(ctx, agency, contract, func(tx pgx.Tx) error {
		ids := make([]string, len(list))
		for i := range list {
			ids[i] = list[i].CallID
		}
		old, err := last(ctx, tx, agency, contract, ids)
		if err != nil {
			return err
		}
		batch := &pgx.Batch{}
		var changed []string
		now := b.Now()
		for _, f := range list {
			was, known := old[f.CallID]
			if known {
				f = over(was, f)
				if string(js(f)) == string(js(was)) {
					out.Same++
					continue
				}
				out.Changed++
			} else {
				out.New++
			}
			old[f.CallID] = f
			batch.Queue(`INSERT INTO versions (agency_id, contract_id, call_id, facts, source, by, at) VALUES ($1,$2,$3,$4,$5,$6,$7)`, agency, contract, f.CallID, js(f), source, by, now)
			changed = append(changed, f.CallID)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		return b.again(ctx, tx, agency, contract, changed)
	})
}

func last(ctx context.Context, tx pgx.Tx, agency, contract string, ids []string) (map[string]Facts, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (call_id) facts FROM versions WHERE agency_id=$1 AND contract_id=$2 AND call_id = ANY($3) ORDER BY call_id, seq DESC`, agency, contract, ids)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[Facts])
	out := map[string]Facts{}
	for _, f := range list {
		out[f.CallID] = f
	}
	return out, err
}

// over lays what a source says now over what was known.
func over(was, now Facts) Facts {
	a, n := was.times(), now.times()
	moved := false
	for i := range a {
		if *n[i] != nil && (*a[i] == nil || !(*a[i]).Equal(**n[i])) {
			*a[i], moved = *n[i], true
		}
	}
	if moved || now.Short != nil {
		was.Short = now.Short
	}
	for to, s := range map[*string]string{&was.Category: now.Category, &was.Zone: now.Zone, &was.Unit: now.Unit} {
		if s != "" {
			*to = s
		}
	}
	if len(now.Changes) > 0 {
		was.Changes = now.Changes
	}
	return was
}

type fix struct {
	CallID, Field, Value string
}

// again makes calls as they stand out of the rows that are only added.
func (b *Book) again(ctx context.Context, tx pgx.Tx, agency, contract string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	facts, err := last(ctx, tx, agency, contract, ids)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (call_id, field) call_id, field, value FROM fixes WHERE agency_id=$1 AND contract_id=$2 AND call_id = ANY($3) ORDER BY call_id, field, seq DESC`, agency, contract, ids)
	if err != nil {
		return err
	}
	fixes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[fix])
	if err != nil {
		return err
	}
	type grant struct {
		CallID string
		Pause  int
	}
	// The newest exemption that the city granted, by its last word on each.
	rows, err = tx.Query(ctx, `SELECT DISTINCT ON (e.call_id) e.call_id, e.pause FROM exemptions e JOIN LATERAL (SELECT granted FROM answers a WHERE a.exemption_id=e.exemption_id ORDER BY seq DESC LIMIT 1) a ON a.granted
		WHERE agency_id=$1 AND contract_id=$2 AND call_id = ANY($3) ORDER BY e.call_id, e.pause=0 DESC, e.asked_at DESC`, agency, contract, ids)
	if err != nil {
		return err
	}
	grants, err := pgx.CollectRows(rows, pgx.RowToStructByPos[grant])
	if err != nil {
		return err
	}
	of := map[string][]fix{}
	for _, f := range fixes {
		of[f.CallID] = append(of[f.CallID], f)
	}
	granted := map[string]*grant{}
	for i := range grants {
		granted[grants[i].CallID] = &grants[i]
	}
	batch := &pgx.Batch{}
	for id, f := range facts {
		doubt := ""
		if f.Short != nil {
			doubt = "Its times stand in the hour that comes twice when the clocks go back."
		}
		mine := of[id]
		slices.SortFunc(mine, func(x, y fix) int { return strings.Compare(y.Field, x.Field) }) // which reading comes first, then single times
		for _, x := range mine {
			switch x.Field {
			case "times":
				if doubt = ""; x.Value == "short" && f.Short != nil {
					for i, to := range f.times() {
						*to = f.Short[i]
					}
				}
			case "category":
				f.Category, f.Changes = x.Value, nil // a person says what it was from the beginning
			case "zone":
				f.Zone = x.Value
			default:
				i := slices.Index([]string{"received", "complete", "dispatched", "arrived", "cancelled"}, x.Field)
				if *f.times()[i] = nil; x.Value != "" {
					t, err := time.Parse(time.RFC3339, x.Value)
					if err != nil {
						return err
					}
					*f.times()[i] = &t
				}
			}
		}
		var first *time.Time
		for _, t := range f.times() {
			if *t != nil && (first == nil || (*t).Before(*first)) {
				first = *t
			}
		}
		if first == nil {
			return no(400, "no_time", "Call %s would be left without any time.", id)
		}
		out, pause := false, 0
		if g := granted[id]; g != nil {
			out, pause = g.Pause == 0, g.Pause
		}
		if f.Changes == nil {
			f.Changes = []rule.Change{}
		}
		batch.Queue(`INSERT INTO calls (agency_id, contract_id, call_id, received, complete, dispatched, arrived, cancelled, category, changes, zone, unit, doubt, leave_out, pause, fixed, first_time)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) ON CONFLICT (agency_id, contract_id, call_id) DO UPDATE SET received=excluded.received, complete=excluded.complete, dispatched=excluded.dispatched,
			arrived=excluded.arrived, cancelled=excluded.cancelled, category=excluded.category, changes=excluded.changes, zone=excluded.zone, unit=excluded.unit, doubt=excluded.doubt, leave_out=excluded.leave_out, pause=excluded.pause, fixed=excluded.fixed, first_time=excluded.first_time`,
			agency, contract, id, f.Received, f.Complete, f.Dispatched, f.Arrived, f.Cancelled, f.Category, js(f.Changes), f.Zone, f.Unit, doubt, out, pause, len(mine) > 0, first)
	}
	return tx.SendBatch(ctx, batch).Close()
}

// Stand is a call as it stands, with what the city allowed.
type Stand struct {
	rule.Call
	Grant rule.Grant
	Fixed bool
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// stand reads every call that began before a moment.
func stand(ctx context.Context, q querier, agency, contract string, before time.Time, only string) ([]Stand, error) {
	rows, err := q.Query(ctx, `SELECT call_id, received, complete, dispatched, arrived, cancelled, category, changes, zone, unit, doubt, leave_out, pause, fixed FROM calls
		WHERE agency_id=$1 AND contract_id=$2 AND first_time < $3 AND ($4='' OR call_id=$4)`, agency, contract, before, only)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (s Stand, err error) {
		var t [5]*time.Time
		err = r.Scan(&s.CallID, &t[0], &t[1], &t[2], &t[3], &t[4], &s.Category, &s.Changes, &s.Zone, &s.Unit, &s.Doubt, &s.Grant.LeaveOut, &s.Grant.Pause, &s.Fixed)
		for i, to := range []*time.Time{&s.Received, &s.Complete, &s.Dispatched, &s.Arrived, &s.Cancelled} {
			if t[i] != nil {
				*to = *t[i]
			}
		}
		return s, err
	})
}

// Fix is a person's correction of one thing about a call.
type Fix struct {
	MessageID  string `json:"message_id"` // the caller's own number, so that pressing twice corrects once
	AgencyID   string `json:"agency_id"`
	ContractID string `json:"contract_id"`
	CallID     string `json:"call_id"`
	Field      string `json:"field"`
	Value      string `json:"value"`
	Proof      string `json:"proof"`
	By         string `json:"by"`
}

func (b *Book) Correct(ctx context.Context, x Fix) error {
	_, c, err := b.Set.contract(x.AgencyID, x.ContractID)
	if err != nil {
		return err
	}
	x.By, x.Proof, x.Value = strings.TrimSpace(x.By), strings.TrimSpace(x.Proof), strings.TrimSpace(x.Value)
	if x.By == "" || x.Proof == "" || x.MessageID == "" {
		return no(400, "missing", "Say who corrects this and what proves it, such as the vehicle's position record.")
	}
	switch x.Field {
	case "received", "complete", "dispatched", "arrived", "cancelled":
		if x.Value != "" {
			t, err := readTime(x.Value, c.Zone())
			if err != nil {
				return no(400, "bad_time", "%s", sentence(err.Error()))
			}
			if len(t) > 1 {
				return no(400, "bad_time", "This hour comes twice on that day. Write the time with its distance from UTC, such as %s or %s.", t[0].Format(time.RFC3339), t[1].Format(time.RFC3339))
			}
			if t[0].After(b.Now()) {
				return no(400, "bad_time", "That moment has not come yet.")
			}
			x.Value = t[0].Format(time.RFC3339)
		}
	case "category":
		if !slices.ContainsFunc(c.Categories, func(k rule.Category) bool { return k.Code == x.Value }) {
			return no(400, "bad_value", "The contract has no category %q.", x.Value)
		}
	case "zone":
		if !slices.ContainsFunc(c.Zones, func(k rule.Zone) bool { return k.ZoneID == x.Value }) {
			return no(400, "bad_value", "The contract has no zone %q.", x.Value)
		}
	case "times":
		if x.Value != "long" && x.Value != "short" {
			return no(400, "bad_value", "Say long or short.")
		}
	default:
		return no(400, "bad_field", "field is received, complete, dispatched, arrived, cancelled, category, zone or times.")
	}
	return b.locked(ctx, x.AgencyID, x.ContractID, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM fixes WHERE agency_id=$1 AND message_id=$2`, x.AgencyID, x.MessageID).Scan(&n); err != nil || n > 0 {
			return err
		}
		list, err := stand(ctx, tx, x.AgencyID, x.ContractID, forever, x.CallID)
		if err != nil {
			return err
		}
		if len(list) != 1 {
			return no(404, "not_found", "There is no such call.")
		}
		s := list[0]
		was := map[string]string{"category": s.Category, "zone": s.Zone, "times": s.Doubt, "received": iso(s.Received), "complete": iso(s.Complete), "dispatched": iso(s.Dispatched), "arrived": iso(s.Arrived), "cancelled": iso(s.Cancelled)}[x.Field]
		if _, err := tx.Exec(ctx, `INSERT INTO fixes (message_id, agency_id, contract_id, call_id, field, was, value, proof, by, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, x.MessageID, x.AgencyID, x.ContractID, x.CallID, x.Field, was, x.Value, x.Proof, x.By, b.Now()); err != nil {
			return err
		}
		return b.again(ctx, tx, x.AgencyID, x.ContractID, []string{x.CallID})
	})
}

var forever = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

func iso(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func sentence(s string) string { return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "." }

// Plea is what the agency asks the city to forgive.
type Plea struct {
	MessageID  string `json:"message_id"`
	AgencyID   string `json:"agency_id"`
	ContractID string `json:"contract_id"`
	CallID     string `json:"call_id"`
	Cause      string `json:"cause"`
	Words      string `json:"words"`
	Pause      string `json:"pause"` // such as 4:00. Empty: leave the call out
	By         string `json:"by"`
}

// Ask writes down that an exemption was asked for. Nothing changes until the city answers.
func (b *Book) Ask(ctx context.Context, x Plea) (string, error) {
	_, c, err := b.Set.contract(x.AgencyID, x.ContractID)
	if err != nil {
		return "", err
	}
	x.By, x.Words = strings.TrimSpace(x.By), strings.TrimSpace(x.Words)
	if x.By == "" || x.Words == "" || x.MessageID == "" {
		return "", no(400, "missing", "Say who asks, and tell the city what happened.")
	}
	if !slices.Contains(c.Exempt.Causes, x.Cause) {
		return "", no(400, "bad_cause", "The contract knows these causes: %s.", strings.Join(c.Exempt.Causes, "; "))
	}
	pause := 0
	if x.Pause != "" {
		if pause, err = rule.ReadLength(x.Pause); err != nil || pause == 0 {
			return "", no(400, "bad_value", "Write how long the clock stood still like 4:00.")
		}
	}
	id := "EX-" + rand.Text()[:12]
	return id, b.locked(ctx, x.AgencyID, x.ContractID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT exemption_id FROM exemptions WHERE agency_id=$1 AND message_id=$2`, x.AgencyID, x.MessageID).Scan(&id)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		list, err := stand(ctx, tx, x.AgencyID, x.ContractID, forever, x.CallID)
		if err != nil {
			return err
		}
		if len(list) != 1 {
			return no(404, "not_found", "There is no such call.")
		}
		var open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM exemptions e WHERE agency_id=$1 AND contract_id=$2 AND call_id=$3 AND NOT EXISTS (SELECT 1 FROM answers a WHERE a.exemption_id=e.exemption_id)`, x.AgencyID, x.ContractID, x.CallID).Scan(&open); err != nil {
			return err
		}
		if open > 0 {
			return no(409, "already_asked", "The city was asked about this call and has not answered yet.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO exemptions (exemption_id, message_id, agency_id, contract_id, call_id, cause, words, pause, asked_by, asked_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			id, x.MessageID, x.AgencyID, x.ContractID, x.CallID, x.Cause, x.Words, pause, x.By, b.Now())
		return err
	})
}

// Word is the city's answer, as a person here writes it down.
type Word struct {
	AgencyID   string `json:"agency_id"`
	ContractID string `json:"contract_id"`
	Granted    bool   `json:"granted"`
	Who        string `json:"who"` // the person at the city
	On         string `json:"on"`
	Words      string `json:"words"`
	By         string `json:"by"`
}

func (b *Book) Answer(ctx context.Context, id string, x Word) error {
	_, c, err := b.Set.contract(x.AgencyID, x.ContractID)
	if err != nil {
		return err
	}
	x.By, x.Who = strings.TrimSpace(x.By), strings.TrimSpace(x.Who)
	if x.By == "" || x.Who == "" {
		return no(400, "missing", "Say who at the city decided this, and who writes it down.")
	}
	if _, err := time.Parse(time.DateOnly, x.On); err != nil || x.On > b.Now().In(c.Zone()).Format(time.DateOnly) {
		return no(400, "bad_date", "Give the day of the answer as YYYY-MM-DD, not later than today.")
	}
	return b.locked(ctx, x.AgencyID, x.ContractID, func(tx pgx.Tx) error {
		var call string
		var was *bool
		err := tx.QueryRow(ctx, `SELECT call_id, (SELECT granted FROM answers a WHERE a.exemption_id=e.exemption_id ORDER BY seq DESC LIMIT 1) FROM exemptions e WHERE exemption_id=$1 AND agency_id=$2 AND contract_id=$3`, id, x.AgencyID, x.ContractID).Scan(&call, &was)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_found", "There is no such request.")
		} else if err != nil {
			return err
		}
		if was != nil && *was == x.Granted {
			return nil // said already
		}
		if _, err := tx.Exec(ctx, `INSERT INTO answers (exemption_id, granted, who, on_day, words, by, at) VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, x.Granted, x.Who, x.On, x.Words, x.By, b.Now()); err != nil {
			return err
		}
		return b.again(ctx, tx, x.AgencyID, x.ContractID, []string{call})
	})
}

// Rebuild makes every call of a contract again out of the rows that are only added.
func (b *Book) Rebuild(ctx context.Context, agency, contract string) error {
	return b.locked(ctx, agency, contract, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT call_id FROM versions WHERE agency_id=$1 AND contract_id=$2`, agency, contract)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		return b.again(ctx, tx, agency, contract, ids)
	})
}
