package door

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/access/pass"
)

// Line is one line of the log. The database fills in the number and the fingerprints.
type Line struct {
	Seq       int64     `json:"seq"`
	At        time.Time `json:"at"`
	UserID    string    `json:"user_id"`
	SessionID string    `json:"session_id"`
	AgencyID  string    `json:"agency_id"`
	TripID    string    `json:"trip_id"`
	Part      string    `json:"part"`
	Action    string    `json:"action"`
	What      string    `json:"what"`
	Trips     []string  `json:"trips"` // every trip a list showed, as agency_id/trip_id
	Emergency string    `json:"emergency"`
	Address   string    `json:"address"`
}

const addLine = `INSERT INTO log (at, user_id, session_id, agency_id, trip_id, part, action, what, trips, emergency, address) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`

func (l *Line) args(now time.Time) []any {
	trips := make([]string, 0, len(l.Trips))
	for _, t := range l.Trips {
		trips = append(trips, short(t, 140)) // no line breaks: they part one trip from the next in the fingerprint
	}
	return []any{now, short(l.UserID, 64), l.SessionID, short(l.AgencyID, 64), short(l.TripID, 64), short(l.Part, 40), short(l.Action, 40), short(l.What, 500), trips, l.Emergency, short(l.Address, 64)}
}

// logIn writes a line in the same transaction as what it tells about, so neither
// can be there without the other.
func logIn(ctx context.Context, tx pgx.Tx, now time.Time, l Line) error {
	_, err := tx.Exec(ctx, addLine, l.args(now)...)
	return err
}

type waiting struct {
	line Line
	done chan error
}

// Write returns once the line is safely on disk. Lines that arrive together are
// saved together, so a busy office does not wait in line for the disk.
func (d *Door) Write(ctx context.Context, l Line) error {
	w := &waiting{l, make(chan error, 1)}
	select {
	case d.lines <- w:
	case <-d.stop:
		return errors.New("the log is closing")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-w.done:
		return err
	case <-ctx.Done(): // it may still be written, which is the safe side
		return ctx.Err()
	}
}

func (d *Door) write() {
	defer close(d.done)
	for {
		var batch []*waiting
		select {
		case w := <-d.lines:
			batch = append(batch, w)
		case <-d.stop:
			select {
			case w := <-d.lines:
				batch = append(batch, w)
			default:
				return
			}
		}
	more:
		for len(batch) < 200 {
			select {
			case w := <-d.lines:
				batch = append(batch, w)
			default:
				break more
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
			b := &pgx.Batch{}
			for _, w := range batch {
				b.Queue(addLine, w.line.args(d.Now())...)
			}
			return tx.SendBatch(ctx, b).Close()
		})
		cancel()
		for _, w := range batch {
			w.done <- err
		}
	}
}

func field(b *bytes.Buffer, s string) {
	b.WriteString(strconv.Itoa(len(s)))
	b.WriteByte(':')
	b.WriteString(s)
}

// fingerprint works out the same thing as the database, from the outside.
func (l *Line) fingerprint(before []byte) []byte {
	var b bytes.Buffer
	b.Write(before)
	for _, s := range []string{strconv.FormatInt(l.Seq, 10), strconv.FormatInt(l.At.UnixMicro(), 10), l.UserID, l.SessionID, l.AgencyID, l.TripID, l.Part, l.Action, l.What, strings.Join(l.Trips, "\n"), l.Emergency, l.Address} {
		field(&b, s)
	}
	h := sha256.Sum256(b.Bytes())
	return h[:]
}

var firstHash = func() []byte { h := sha256.Sum256([]byte("loaded mile access log")); return h[:] }()

// Seal says where the log ended at a moment, signed. Copies outside the database
// catch someone who rewrites the whole log, or cuts off its end.
type Seal struct {
	Seq       int64     `json:"seq"`
	Hash      string    `json:"hash"`
	At        time.Time `json:"at"`
	KeyID     string    `json:"key_id"`
	Signature []byte    `json:"signature"`
}

func (s *Seal) text() []byte {
	return fmt.Appendf(nil, "loaded-mile-seal-1 %d %s %d %s", s.Seq, s.Hash, s.At.UnixMicro(), s.KeyID)
}

func (s *Seal) good(keys pass.Keys) bool {
	k, ok := keys[s.KeyID]
	return ok && ed25519.Verify(k, s.text(), s.Signature)
}

const sealSQL = "SELECT seq, encode(hash, 'hex'), at, key_id, signature FROM seals "

func scanSeal(r pgx.CollectableRow) (s Seal, err error) {
	err = r.Scan(&s.Seq, &s.Hash, &s.At, &s.KeyID, &s.Signature)
	return
}

// ErrTampered means the log is not what was written.
type ErrTampered struct{ What string }

func (e *ErrTampered) Error() string { return "the log was changed: " + e.What }

// Seal checks every line since the last seal, then signs where the log ends now.
func (d *Door) Seal(ctx context.Context) (*Seal, error) {
	var made *Seal
	err := pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7203142), set_config('access.see', '*', true)"); err != nil {
			return err
		}
		rows, _ := tx.Query(ctx, sealSQL+"ORDER BY seq DESC LIMIT 1")
		last, err := pgx.CollectOneRow(rows, scanSeal)
		if errors.Is(err, pgx.ErrNoRows) {
			last = Seal{Hash: hex.EncodeToString(firstHash)}
		} else if err != nil {
			return err
		}
		c := checker{seq: last.Seq, hash: must(hex.DecodeString(last.Hash))}
		if err := c.run(ctx, tx, nil); err != nil {
			return err
		}
		if c.seq == last.Seq {
			return nil
		}
		s := &Seal{Seq: c.seq, Hash: hex.EncodeToString(c.hash), At: d.Now().UTC().Truncate(time.Microsecond), KeyID: d.Keys.ID}
		s.Signature = ed25519.Sign(d.Keys.Sign, s.text())
		if _, err := tx.Exec(ctx, "INSERT INTO seals VALUES ($1,$2,$3,$4,$5)", s.Seq, c.hash, s.At, s.KeyID, s.Signature); err != nil {
			return err
		}
		made = s
		return nil
	})
	if err != nil || made == nil {
		return nil, err
	}
	b, _ := json.Marshal(made)
	f, err := os.OpenFile(d.seals, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return made, err
	}
	_, err = f.Write(append(b, '\n'))
	return made, errors.Join(err, f.Sync(), f.Close())
}

func must[T any](v T, _ error) T { return v }

type checker struct {
	seq  int64
	hash []byte
}

// run follows the log line by line from where it stands. at sees each line.
func (c *checker) run(ctx context.Context, tx pgx.Tx, at func(seq int64, hash []byte) error) error {
	rows, err := tx.Query(ctx, "SELECT seq, at, user_id, session_id, agency_id, trip_id, part, action, what, trips, emergency, address, before, hash FROM log WHERE seq > $1 ORDER BY seq", c.seq)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var l Line
		var before, hash []byte
		if err := rows.Scan(&l.Seq, &l.At, &l.UserID, &l.SessionID, &l.AgencyID, &l.TripID, &l.Part, &l.Action, &l.What, &l.Trips, &l.Emergency, &l.Address, &before, &hash); err != nil {
			return err
		}
		switch {
		case l.Seq != c.seq+1:
			return &ErrTampered{fmt.Sprintf("line %d is missing", c.seq+1)}
		case !bytes.Equal(before, c.hash):
			return &ErrTampered{fmt.Sprintf("line %d does not follow the line before it", l.Seq)}
		case !bytes.Equal(l.fingerprint(before), hash):
			return &ErrTampered{fmt.Sprintf("line %d does not say what it said when it was written", l.Seq)}
		}
		c.seq, c.hash = l.Seq, hash
		if at != nil {
			if err := at(l.Seq, hash); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// Verified is what a full check found.
type Verified struct {
	Lines int64     `json:"lines"`
	Seals int       `json:"seals"` // seals that were checked against the lines
	Until time.Time `json:"until"` // the last seal: a line after it could still be taken away unseen
}

// Verify checks the whole log against its fingerprints, the seals in the database,
// and the seals in files kept elsewhere.
func (d *Door) Verify(ctx context.Context, keys pass.Keys, files ...string) (*Verified, error) {
	out := &Verified{}
	err := pgx.BeginTxFunc(ctx, d.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('access.see', '*', true)"); err != nil {
			return err
		}
		rows, _ := tx.Query(ctx, sealSQL+"ORDER BY seq")
		seals, err := pgx.CollectRows(rows, scanSeal)
		if err != nil {
			return err
		}
		for _, f := range files {
			more, err := readSeals(f)
			if err != nil {
				return err
			}
			seals = append(seals, more...)
		}
		want := map[int64]string{}
		var top int64
		for _, s := range seals {
			if !s.good(keys) {
				return &ErrTampered{fmt.Sprintf("the seal at line %d has a signature that is not ours", s.Seq)}
			}
			if h, ok := want[s.Seq]; ok && h != s.Hash {
				return &ErrTampered{fmt.Sprintf("two seals disagree about line %d", s.Seq)}
			}
			want[s.Seq] = s.Hash
			top = max(top, s.Seq)
			if s.At.After(out.Until) {
				out.Until = s.At
			}
		}
		c := checker{hash: firstHash}
		if err := c.run(ctx, tx, func(seq int64, hash []byte) error {
			if h, ok := want[seq]; ok {
				if h != hex.EncodeToString(hash) {
					return &ErrTampered{fmt.Sprintf("the log up to line %d was written again after it was sealed", seq)}
				}
				out.Seals++
			}
			return nil
		}); err != nil {
			return err
		}
		out.Lines = c.seq
		if top > c.seq {
			return &ErrTampered{fmt.Sprintf("lines %d to %d were cut off the end", c.seq+1, top)}
		}
		var end int64
		var hash []byte
		if err := tx.QueryRow(ctx, "SELECT seq, hash FROM log_end").Scan(&end, &hash); err != nil {
			return err
		}
		if end != c.seq || !bytes.Equal(hash, c.hash) {
			return &ErrTampered{fmt.Sprintf("the database wrote %d lines and %d are left", end, c.seq)}
		}
		return nil
	})
	return out, err
}

func readSeals(file string) ([]Seal, error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Seal
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		var s Seal
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return nil, fmt.Errorf("%s, line %d: %w", file, n, err)
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

// SealFile is where the copies are kept.
func (d *Door) SealFile() string { return d.seals }

// Find chooses lines of the log.
type Find struct {
	UserID, AgencyID, TripID, Action string
	From, To                         string // dates
	Before                           int64  // only lines before this one, for the next page
	Limit                            int
}

// Lines reads the log, newest first, for someone whose job includes it. With a
// trip it also gives every list that showed that trip. Reading the log is itself
// written down.
func (d *Door) Lines(ctx context.Context, who *Who, f Find) ([]Line, error) {
	for _, day := range []string{f.From, f.To} {
		if _, err := time.Parse("2006-01-02", day); day != "" && err != nil {
			return nil, bad("bad_date", "Write dates as YYYY-MM-DD.")
		}
	}
	if f.TripID != "" && f.AgencyID == "" {
		return nil, bad("agency", "Choose the agency of that trip too.")
	}
	if f.Limit < 1 || f.Limit > 1000 {
		f.Limit = 100
	}
	if f.Before <= 0 {
		f.Before = 1 << 62
		say := "Read the log"
		if f.UserID != "" {
			say += " of " + f.UserID
		}
		if err := d.Write(ctx, Line{UserID: who.UserID, SessionID: who.SessionID, AgencyID: f.AgencyID, Part: "access", Action: "read_log", What: say + map[bool]string{true: ", trip " + f.TripID}[f.TripID != ""], Address: who.Address}); err != nil {
			return nil, err
		}
	}
	var out []Line
	err := d.see(ctx, who, func(tx pgx.Tx) error {
		rows, _ := tx.Query(ctx, `SELECT seq, at, user_id, session_id, agency_id, trip_id, part, action, what, CASE WHEN $4 = '' THEN trips ELSE '{}' END, emergency, address FROM log
			WHERE seq < $1 AND ($2 = '' OR user_id = $2) AND ($5 = '' OR action = $5)
			AND ($6 = '' OR at >= $6::date) AND ($7 = '' OR at < $7::date + 1)
			AND CASE WHEN $4 <> '' THEN (agency_id = $3 AND trip_id = $4 AND action <> 'read_log' OR trips @> ARRAY[$3 || '/' || $4]) ELSE ($3 = '' OR agency_id = $3) END
			ORDER BY seq DESC LIMIT $8`, f.Before, f.UserID, f.AgencyID, f.TripID, f.Action, f.From, f.To, f.Limit)
		var err error
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Line])
		return err
	})
	return out, err
}
