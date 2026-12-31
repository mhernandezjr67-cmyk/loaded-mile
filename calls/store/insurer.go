package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/calls/books"
	"loadedmile/calls/desk"
)

// Reach is how to get to a person at an insurer. Everybody here adds what they learned.
type Reach struct {
	Phone string `json:"phone"`
	Hours string `json:"hours"`
	Tips  string `json:"tips"`
	Most  int    `json:"most_claims"` // how many claims they talk about on one call, 0 for no limit
}

// Card is an insurer with what is known of it.
type Card struct {
	Key     string    `json:"payer_key"`
	Name    string    `json:"name"`
	Version int       `json:"version"`
	Reach   Reach     `json:"reach"`
	By      string    `json:"changed_by,omitempty"`
	At      time.Time `json:"changed_at"`
}

// Insurer is a line on the list: what a call would be about.
type Insurer struct {
	Card
	Claims  int      `json:"claims"`
	Cents   int64    `json:"cents"`
	Oldest  string   `json:"oldest_sent_on"`
	FileBy  string   `json:"file_by"` // the nearest last day to file
	Asked   int      `json:"asked"`   // claims they were asked about, and whose day has not come
	OnPhone []string `json:"on_the_phone,omitempty"`
	Hold    float64  `json:"hold_minutes"` // the average of the last 90 days
	Calls   int      `json:"calls"`
}

// Claim is what the desk reads to an insurer, and what it needs at hand.
type Claim struct {
	AgencyID  string   `json:"agency_id"`
	FilingID  string   `json:"claim_id"`
	TripID    string   `json:"trip_id"`
	Patient   string   `json:"patient"`
	Born      string   `json:"born"`
	Member    string   `json:"member_id"`
	Day       string   `json:"service_date"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Cents     int64    `json:"cents"`
	SentOn    string   `json:"sent_on"`
	Accepted  string   `json:"accepted_on"`
	Proof     string   `json:"proof"` // their own words that they have it
	Replaces  string   `json:"replaces"`
	Approval  string   `json:"approval"`
	Codes     []string `json:"codes"`
	Diagnoses []string `json:"diagnoses"`
	FileBy    string   `json:"file_by"`
	Why       string   `json:"why"`
	Soon      bool     `json:"soon"`
	Last      *Heard   `json:"last"` // what they said before
	key       string
}

// Heard is an earlier answer about a claim.
type Heard struct {
	Seq      int64     `json:"seq"`
	CallID   string    `json:"call_id"`
	AgencyID string    `json:"agency_id"`
	FilingID string    `json:"claim_id"`
	TripID   string    `json:"trip_id"`
	Key      string    `json:"payer_key"`
	Said     desk.Said `json:"said"`
	Again    string    `json:"again_on"`
	Work     string    `json:"work"`
	At       time.Time `json:"at"`
	By       string    `json:"by"`
	Done     bool      `json:"done"`
}

const heard = "DISTINCT ON (agency_id, filing_id) seq, call_id, agency_id, filing_id, trip_id, payer_key, doc, again_on, work, at, by, done_at IS NOT NULL"

func (s *Store) latest(ctx context.Context, scope []string) (map[string]*Heard, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+heard+" FROM calls.said WHERE agency_id = ANY($1) ORDER BY agency_id, filing_id, seq DESC", scope)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByPos[Heard])
	out := map[string]*Heard{}
	for _, h := range list {
		out[h.AgencyID+"|"+h.FilingID] = h
	}
	return out, err
}

// silent reads the claims without an answer. The books are asked at most once a minute for each agency.
func (s *Store) silent(ctx context.Context, agency string) ([]books.Quiet, error) {
	s.mu.Lock()
	h, ok := s.quiet[agency]
	s.mu.Unlock()
	if ok && h.day == s.Today() && s.Now().Sub(h.at) < time.Minute && !s.Now().Before(h.at) {
		return h.list, nil
	}
	list, err := s.Books.Quiet(ctx, agency, s.Today())
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.quiet[agency] = held{list, s.Now(), s.Today()}
	s.mu.Unlock()
	return list, nil
}

// due splits the silent claims into those to ask about now, and those that were asked and may still wait.
func (s *Store) due(ctx context.Context, scope []string) (now, later []Claim, err error) {
	said, err := s.latest(ctx, scope)
	if err != nil {
		return nil, nil, err
	}
	today := s.Today()
	soon := s.Now().In(s.Zone).AddDate(0, 0, 45).Format(time.DateOnly)
	var all []books.Quiet
	for _, id := range scope {
		list, err := s.silent(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		all = append(all, list...)
	}
	desk.Order(all, today)
	for _, q := range all {
		c := Claim{AgencyID: q.AgencyID, FilingID: q.FilingID, TripID: q.TripID, Patient: q.First + " " + q.Last, Born: q.Born, Member: q.Member, Day: q.Day, From: q.From, To: q.To, Cents: q.Cents, SentOn: q.SentOn, Accepted: q.AcceptedOn,
			Proof: q.Accepted, Replaces: q.Replaces, Approval: q.Approval, Codes: []string{}, Diagnoses: some(q.Diagnoses), FileBy: q.FileBy, Why: q.Why, Soon: q.FileBy != "" && q.FileBy <= soon, Last: said[q.AgencyID+"|"+q.FilingID], key: q.Payer.Key()}
		for _, l := range q.Lines {
			c.Codes = append(c.Codes, l.Code)
		}
		if h := c.Last; h != nil && (h.Again > today || h.Work != "" && !h.Done) {
			later = append(later, c)
		} else {
			now = append(now, c)
		}
	}
	return now, later, nil
}

// cards gives every insurer in the setup with what is known of it.
func (s *Store) cards(ctx context.Context, scope []string) (map[string]*Card, error) {
	out := map[string]*Card{}
	for _, a := range s.Books.Agencies() {
		if !slices.Contains(scope, a.AgencyID) {
			continue
		}
		for _, p := range a.Payers {
			if out[p.Key()] == nil {
				out[p.Key()] = &Card{Key: p.Key(), Name: p.Name}
			}
		}
	}
	rows, err := s.DB.Query(ctx, "SELECT DISTINCT ON (payer_key) payer_key, version, at, by, doc FROM calls.insurers ORDER BY payer_key, version DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Card
		if err := rows.Scan(&c.Key, &c.Version, &c.At, &c.By, &c.Reach); err != nil {
			return nil, err
		}
		if x := out[c.Key]; x != nil {
			c.Name = x.Name
			*x = c
		}
	}
	return out, rows.Err()
}

// Insurers lists who should be phoned, the ones with the most to win first.
func (s *Store) Insurers(ctx context.Context, scope []string) ([]Insurer, error) {
	cards, err := s.cards(ctx, scope)
	if err != nil {
		return nil, err
	}
	now, later, err := s.due(ctx, scope)
	if err != nil {
		return nil, err
	}
	by := map[string]*Insurer{}
	for k, c := range cards {
		by[k] = &Insurer{Card: *c}
	}
	for _, c := range now {
		if x := by[c.key]; x != nil {
			x.Claims++
			x.Cents += c.Cents
			if x.Oldest == "" || c.SentOn < x.Oldest {
				x.Oldest = c.SentOn
			}
			if c.FileBy != "" && (x.FileBy == "" || c.FileBy < x.FileBy) {
				x.FileBy = c.FileBy
			}
		}
	}
	for _, c := range later {
		if x := by[c.key]; x != nil {
			x.Asked++
		}
	}
	rows, err := s.DB.Query(ctx, `SELECT payer_key, coalesce(array_agg(by) FILTER (WHERE ended_at IS NULL AND started_at > $1::timestamptz - interval '3 hours'), '{}'), coalesce(avg((talk->>'hold_minutes')::numeric) FILTER (WHERE ended_at IS NOT NULL), 0)::float8, count(*) FILTER (WHERE ended_at IS NOT NULL)
		FROM calls.calls WHERE payer_key <> '' AND started_at > $1::timestamptz - interval '90 days' GROUP BY 1`, s.Now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var on []string
		var hold float64
		var n int
		if err := rows.Scan(&key, &on, &hold, &n); err != nil {
			return nil, err
		}
		if x := by[key]; x != nil {
			x.OnPhone, x.Hold, x.Calls = on, hold, n
		}
	}
	out := []Insurer{}
	for _, x := range by {
		out = append(out, *x)
	}
	slices.SortFunc(out, func(a, b Insurer) int {
		return cmp.Or(cmp.Compare(b.Cents, a.Cents), cmp.Compare(b.Asked, a.Asked), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Key, b.Key))
	})
	return out, rows.Err()
}

// Us is what an insurer asks for first: who we are.
type Us struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
	NPI      string `json:"npi"`
	TaxID    string `json:"tax_id"`
	Address  string `json:"address"`
	Phone    string `json:"phone"`
}

// Sheet is everything for one call to an insurer.
type Sheet struct {
	Card
	Us    []Us    `json:"us"`
	Now   []Claim `json:"claims"`
	Later []Claim `json:"asked"`
	Calls []Call  `json:"calls"` // the last ones
}

// Sheet collects it.
func (s *Store) Sheet(ctx context.Context, scope []string, key string) (*Sheet, error) {
	cards, err := s.cards(ctx, scope)
	if err != nil {
		return nil, err
	}
	card := cards[key]
	if card == nil {
		return nil, no(404, "not_found", "There is no such insurer.")
	}
	out := &Sheet{Card: *card, Us: []Us{}, Now: []Claim{}, Later: []Claim{}}
	now, later, err := s.due(ctx, scope)
	if err != nil {
		return nil, err
	}
	here := map[string]bool{}
	for _, c := range now {
		if c.key == key {
			out.Now = append(out.Now, c)
			here[c.AgencyID] = true
		}
	}
	for _, c := range later {
		if c.key == key {
			out.Later = append(out.Later, c)
			here[c.AgencyID] = true
		}
	}
	for _, a := range s.Books.Agencies() {
		if here[a.AgencyID] {
			out.Us = append(out.Us, Us{a.AgencyID, a.Name, a.NPI, a.TaxID, a.Address, a.Phone})
		}
	}
	rows, err := s.DB.Query(ctx, "SELECT "+columns+" FROM calls.calls WHERE payer_key = $1 ORDER BY started_at DESC LIMIT 10", key)
	if err != nil {
		return nil, err
	}
	out.Calls, err = pgx.CollectRows(rows, scan)
	return out, err
}

// SaveReach keeps what somebody learned about reaching an insurer. version is the one they saw.
func (s *Store) SaveReach(ctx context.Context, scope []string, key, by string, version int, r Reach) error {
	by, err := name(by)
	if err != nil {
		return err
	}
	r.Hours, r.Tips = strings.TrimSpace(r.Hours), strings.TrimSpace(r.Tips)
	if r.Phone != "" {
		if r.Phone = books.Digits(r.Phone); len(r.Phone) != 10 {
			return no(400, "phone", "A phone number has ten digits.")
		}
	}
	if len(r.Hours) > 300 || len(r.Tips) > 2000 || r.Most < 0 || r.Most > 100 {
		return no(400, "reach", "Something here is too long, or the number of claims cannot be right.")
	}
	cards, err := s.cards(ctx, scope)
	if err != nil {
		return err
	}
	if cards[key] == nil {
		return no(404, "not_found", "There is no such insurer.")
	}
	tag, err := s.DB.Exec(ctx, "INSERT INTO calls.insurers SELECT $1, $2 + 1, $3, $4, $5 WHERE coalesce((SELECT max(version) FROM calls.insurers WHERE payer_key = $1), 0) = $2 ON CONFLICT DO NOTHING", key, version, s.Now(), by, r)
	if err == nil && tag.RowsAffected() == 0 {
		return no(409, "changed", "Somebody else has changed this meanwhile. Load the page again and look.")
	}
	return err
}

// Say writes down what an insurer said about one claim, during a call.
func (s *Store) Say(ctx context.Context, scope []string, id string, x desk.Said) error {
	if err := x.Tidy(s.Today()); err != nil {
		return err
	}
	if !slices.Contains(scope, x.AgencyID) {
		return no(403, "not_allowed", "You do not work for this agency.")
	}
	// The claim has to be one of theirs, so that a slip cannot write about another.
	list, err := s.silent(ctx, x.AgencyID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(q books.Quiet) bool { return q.FilingID == x.FilingID })
	if i < 0 {
		return no(409, "answered", "This claim has an answer in the books by now, or it is not waiting for one.")
	}
	x.TripID = list[i].TripID
	return s.change(ctx, id, func(tx pgx.Tx, c *Call) error {
		if c.Payer == "" {
			return no(409, "person", "This call is not to an insurer.")
		}
		if c.Payer != list[i].Payer.Key() {
			return no(409, "insurer", "This claim is with another insurer.")
		}
		_, err := tx.Exec(ctx, "INSERT INTO calls.said (call_id, agency_id, filing_id, trip_id, payer_key, doc, again_on, work, at, by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)", id, x.AgencyID, x.FilingID, x.TripID, c.Payer, x, x.Again(s.Today()), x.Work(), s.Now(), c.By)
		return err
	})
}

// Finish ends a call to an insurer. Somebody spoke with us, or nobody did.
func (s *Store) Finish(ctx context.Context, id string, reached bool, t desk.Talk, note string) (*Call, error) {
	if note = strings.TrimSpace(note); len([]rune(note)) > 4000 {
		return nil, no(400, "note", "This note is too long.")
	}
	err := s.change(ctx, id, func(tx pgx.Tx, c *Call) error {
		if c.Payer == "" {
			return no(409, "person", "This call is not to an insurer.")
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM calls.said WHERE call_id = $1", id).Scan(&n); err != nil {
			return err
		}
		outcome := "done"
		if !reached {
			if n > 0 {
				return no(409, "said", "There are answers from this call, so somebody spoke with you. Write who.")
			}
			outcome = "nobody"
			if t.Hold < 0 || t.Hold > 600 {
				return no(400, "hold", "The minutes on hold cannot be right.")
			}
			t = desk.Talk{Hold: t.Hold}
		} else if err := t.Tidy(); err != nil {
			return err
		}
		c.Caller.Name = t.Rep
		_, err := tx.Exec(ctx, "UPDATE calls.calls SET talk = $2, note = $3, outcome = $4, caller = $5, reasons = '{claim}', ended_at = $6 WHERE call_id = $1", id, t, note, outcome, c.Caller, s.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Call(ctx, id)
}

// Learned is an answer that gives somebody something to do.
type Learned struct {
	Heard
	Payer    string       `json:"payer"`
	Sentence string       `json:"sentence"`
	Denial   *desk.Denial `json:"phone_denial,omitempty"`
}

func (s *Store) learned(ctx context.Context, scope []string, where string, args ...any) ([]Learned, error) {
	cards, err := s.cards(ctx, scope)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT s.seq, s.call_id, s.agency_id, s.filing_id, s.trip_id, s.payer_key, s.doc, s.again_on, s.work, s.at, s.by, s.done_at IS NOT NULL, c.talk FROM calls.said s JOIN calls.calls c USING (call_id)
		WHERE s.agency_id = ANY($1) AND c.ended_at IS NOT NULL AND `+where, append([]any{scope}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Learned{}
	for rows.Next() {
		var l Learned
		var t desk.Talk
		if err := rows.Scan(&l.Seq, &l.CallID, &l.AgencyID, &l.FilingID, &l.TripID, &l.Key, &l.Said, &l.Again, &l.Work, &l.At, &l.By, &l.Done, &t); err != nil {
			return nil, err
		}
		phone := ""
		l.Payer = l.Key
		if c := cards[l.Key]; c != nil {
			l.Payer, phone = c.Name, c.Reach.Phone
		}
		at := l.At.In(s.Zone)
		l.Sentence = desk.Sentence(at, l.By, l.Payer, phone, t, l.Said)
		l.Denial = desk.ByPhone(at.Format(time.DateOnly), t, l.Said)
		out = append(out, l)
	}
	return out, rows.Err()
}

// Todo lists answers whose work is open. What the books have an answer for by now is taken off by itself.
func (s *Store) Todo(ctx context.Context, scope []string) ([]Learned, error) {
	list, err := s.learned(ctx, scope, "s.work <> '' AND s.done_at IS NULL AND NOT EXISTS (SELECT 1 FROM calls.said n WHERE n.agency_id = s.agency_id AND n.filing_id = s.filing_id AND n.seq > s.seq) ORDER BY s.at")
	if err != nil {
		return nil, err
	}
	by := map[string][]string{}
	for _, l := range list {
		by[l.AgencyID] = append(by[l.AgencyID], l.FilingID)
	}
	gone := map[string]bool{}
	for id, claims := range by {
		m, err := s.Books.Answered(ctx, id, claims)
		if err != nil {
			return nil, err
		}
		for c := range m {
			gone[id+"|"+c] = true
		}
	}
	out := []Learned{}
	for _, l := range list {
		if !gone[l.AgencyID+"|"+l.FilingID] {
			out = append(out, l)
			continue
		}
		if err := s.DoneWork(ctx, scope, l.Seq, "the books", "The answer of the insurer has come in."); err != nil && !errors.As(err, new(desk.Refusal)) {
			return nil, err
		}
	}
	return out, nil
}

// DoneWork says that the work after an answer is done.
func (s *Store) DoneWork(ctx context.Context, scope []string, seq int64, by, note string) error {
	by, err := name(by)
	if err != nil {
		return err
	}
	if note = strings.TrimSpace(note); len([]rune(note)) > 1000 {
		return no(400, "note", "This note is too long.")
	}
	tag, err := s.DB.Exec(ctx, "UPDATE calls.said SET done_at = $3, done_by = $4, done_note = $5 WHERE seq = $1 AND agency_id = ANY($2) AND done_at IS NULL", seq, scope, s.Now(), by, note)
	if err == nil && tag.RowsAffected() == 0 {
		return no(409, "done", "This is done already.")
	}
	return err
}

// Answers gives other programs what insurers said, oldest first, after a number.
func (s *Store) Answers(ctx context.Context, agency string, after int64) ([]Learned, error) {
	return s.learned(ctx, []string{agency}, "s.seq > $2 ORDER BY s.seq LIMIT 500", after)
}

// Number is a count with its name.
type Number struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

// Numbers are what the calls of some days say about the work.
type Numbers struct {
	Days      int      `json:"days"`
	In        int      `json:"calls_in"`
	Out       int      `json:"calls_out"`
	Minutes   float64  `json:"minutes"`
	Reasons   []Number `json:"reasons"`
	Kinds     []Number `json:"kinds"`
	Hours     []Number `json:"hours"`
	Kept      int      `json:"promises_kept"`
	Broken    int      `json:"promises_late"`
	Open      int      `json:"promises_open"`
	Unmatched int      `json:"not_matched"` // calls where the caller did not pass
	Answers   int      `json:"claims_answered"`
	HoldTotal int      `json:"hold_minutes"`
}

// Numbers counts calls of the last days.
func (s *Store) Numbers(ctx context.Context, scope []string, days int) (*Numbers, error) {
	if days < 1 || days > 366 {
		return nil, no(400, "days", "Choose 1 to 366 days.")
	}
	n := &Numbers{Days: days, Reasons: []Number{}, Kinds: []Number{}, Hours: []Number{}}
	since := s.Now().AddDate(0, 0, -days)
	const mine = " FROM calls.calls c WHERE (agency_id = '' OR agency_id = ANY($1)) AND started_at >= $2 AND ended_at IS NOT NULL"
	err := pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE NOT out), count(*) FILTER (WHERE out), coalesce(avg(least(extract(epoch FROM ended_at - started_at) / 60, 180)) FILTER (WHERE payer_key = ''), 0)::float8,
			count(*) FILTER (WHERE payer_key = '' AND told = 'nothing' AND facts::text LIKE '%"good": false%'), coalesce(sum((talk->>'hold_minutes')::int), 0)::int`+mine, scope, since).Scan(&n.In, &n.Out, &n.Minutes, &n.Unmatched, &n.HoldTotal); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM calls.said WHERE agency_id = ANY($1) AND at >= $2", scope, since).Scan(&n.Answers); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FILTER (WHERE in_time), count(*) FILTER (WHERE NOT in_time), count(*) FILTER (WHERE done_at IS NULL) FROM calls.backs WHERE (agency_id = '' OR agency_id = ANY($1)) AND (done_at >= $2 OR done_at IS NULL)", scope, since).Scan(&n.Kept, &n.Broken, &n.Open); err != nil {
			return err
		}
		for _, q := range []struct {
			to  *[]Number
			sql string
		}{{&n.Reasons, "SELECT r, count(*)::int FROM (SELECT unnest(reasons) AS r" + mine + " AND payer_key = '') x GROUP BY 1 ORDER BY 2 DESC, 1"},
			{&n.Kinds, "SELECT caller->>'kind', count(*)::int" + mine + " AND payer_key = '' GROUP BY 1 ORDER BY 2 DESC, 1"}} {
			rows, err := tx.Query(ctx, q.sql, scope, since)
			if err != nil {
				return err
			}
			if *q.to, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Number]); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, "SELECT to_char(started_at AT TIME ZONE $3, 'HH24'), count(*)::int"+mine+" AND NOT out GROUP BY 1 ORDER BY 1", scope, since, s.Zone.String())
		if err != nil {
			return err
		}
		n.Hours, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Number])
		return err
	})
	return n, err
}
