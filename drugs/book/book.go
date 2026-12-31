package book

import (
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/drugs/door"
	"loadedmile/drugs/vial"
)

//go:embed schema.sql
var schema string

type Book struct {
	DB    *pgxpool.Pool
	Set   *Setup
	Now   func() time.Time
	Door  *door.Door // who gets in. Without one, everybody on this computer
	Quiet bool       // a trial on a copy of the data

	Crash func(where string) // the proof kills the program here

	charting charting
}

// Open connects and keeps every query inside this part's own schema.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL cannot be read")
	}
	c.ConnConfig.RuntimeParams["search_path"] = "drugs"
	return pgxpool.NewWithConfig(ctx, c)
}

func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(727006);"+schema)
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

// tx is one piece of work on one agency's log. They take turns, so what is read is still true when it is written.
type tx struct {
	pgx.Tx
	ctx context.Context
	b   *Book
	a   *Agency
	now time.Time
}

func (b *Book) do(ctx context.Context, agency string, f func(*tx) error) error {
	a := b.Set.agency(agency)
	if a == nil {
		return no(404, "no_agency", "There is no agency %q in the setup.", agency)
	}
	return pgx.BeginFunc(ctx, b.DB, func(p pgx.Tx) error {
		if _, err := p.Exec(ctx, `SELECT pg_advisory_xact_lock(727006, hashtext($1))`, agency); err != nil {
			return err
		}
		return f(&tx{p, ctx, b, a, b.Now()})
	})
}

func (t *tx) exec(sql string, a ...any) error { _, err := t.Exec(t.ctx, sql, a...); return err }

func (t *tx) day(at time.Time) string { return at.In(t.a.zone).Format(time.DateOnly) }

// Record is one thing that happened, as a person writes it down.
type Record struct {
	MessageID string    `json:"message_id"`
	AgencyID  string    `json:"agency_id"`
	Type      string    `json:"type"` // receive, move, count, give, waste, send, finding or void
	At        time.Time `json:"at"`
	By        string    `json:"by"`                // person_id
	Witness   string    `json:"witness,omitempty"` // person_id, or the name of somebody from outside, such as a nurse
	Place     string    `json:"place_id,omitempty"`
	To        string    `json:"to_place_id,omitempty"`
	HandedTo  string    `json:"handed_to,omitempty"` // move: person_id of who took it. Empty: the same person
	Vials     []Vial    `json:"vials,omitempty"`     // count: all that were found
	Outside   *Outside  `json:"outside,omitempty"`   // receive: from whom. send: to whom
	Trip      string    `json:"trip_id,omitempty"`
	Verbal    string    `json:"verbal_order_by,omitempty"` // give: empty means the standing order
	Reason    string    `json:"reason,omitempty"`          // waste, send, finding, void
	Manner    string    `json:"manner,omitempty"`          // waste, send: how it was destroyed
	Finding   string    `json:"finding,omitempty"`         // theft, loss or error
	DEATold   string    `json:"dea_told_on,omitempty"`     // finding: the day of the written notice
	Form106   string    `json:"form_106_on,omitempty"`     // finding: the day the form went in
	Of        string    `json:"of,omitempty"`              // void: the message_id of the record that is wrong
}

type Vial struct {
	VialID  string `json:"vial_id"` // the number on the label
	ItemID  string `json:"item_id,omitempty"`
	Lot     string `json:"lot,omitempty"`
	Expires string `json:"expires_on,omitempty"`
	Amount  string `json:"amount,omitempty"` // give, waste: in the item's unit
}

// Outside is a supplier, a hospital or whoever destroys drugs.
type Outside struct {
	Kind    string `json:"kind"` // supplier, hospital or destroyer
	Name    string `json:"name"`
	Address string `json:"address"`
	DEA     string `json:"dea_number"`
	Person  string `json:"person"` // send: name and title of who took it
	Invoice string `json:"invoice"`
}

// clean checks that a record can be meant. What it says may still be wrong: that becomes a question, not a refusal,
// because a phone that waited hours for a signal cannot ask its owner any more.
func (t *tx) clean(r *Record) error {
	bad := func(format string, v ...any) error { return no(400, "bad_record", format, v...) }
	if r.MessageID == "" || len(r.MessageID) > 100 {
		return bad("message_id has 1 to 100 letters.")
	}
	if r.At.IsZero() || r.At.Year() < 2000 {
		return bad("at is missing. Write it like 2026-12-31T14:05:00-06:00.")
	}
	if r.At.After(t.now.Add(10 * time.Minute)) {
		return bad("at is in the future. Is the clock of this device right?")
	}
	if t.a.person(r.By) == nil {
		return bad("%q is not in this agency's list of people.", r.By)
	}
	for _, s := range []*string{&r.Witness, &r.Trip, &r.Verbal, &r.Reason, &r.Manner} {
		if *s = strings.TrimSpace(*s); len(*s) > 300 {
			return bad("A text is over 300 letters.")
		}
	}
	need := func(ok bool, format string, v ...any) error {
		if ok {
			return nil
		}
		return bad(format, v...)
	}
	place := t.a.place(r.Place)
	var errs []error
	if r.Type != "finding" && r.Type != "void" {
		errs = append(errs, need(place != nil, "place_id %q is not in the setup.", r.Place))
	}
	if r.Type != "count" && r.Type != "void" {
		errs = append(errs, need(len(r.Vials) > 0, "Name at least one container."))
	}
	if len(r.Vials) > 2000 {
		return bad("That is over 2,000 containers.")
	}
	seen := map[string]bool{}
	for i := range r.Vials {
		v := &r.Vials[i]
		v.VialID = strings.ToUpper(strings.TrimSpace(v.VialID))
		if !idText.MatchString(v.VialID) {
			return bad("%q cannot be the number of a container.", v.VialID)
		}
		if seen[v.VialID] {
			return bad("%s is there twice.", v.VialID)
		}
		seen[v.VialID] = true
		switch r.Type {
		case "receive":
			if t.a.item(v.ItemID) == nil {
				return bad("%s: there is no item %q in the setup.", v.VialID, v.ItemID)
			}
			if _, err := time.Parse(time.DateOnly, v.Expires); err != nil {
				return bad("%s: expires_on is a date like 2027-06-30.", v.VialID)
			}
			if len(v.Lot) > 60 {
				return bad("%s: the lot is over 60 letters.", v.VialID)
			}
		case "give", "waste":
			if n, err := vial.ReadAmount(v.Amount); err != nil || n == 0 {
				return bad("%s: the amount is a number above zero with up to three decimals.", v.VialID)
			}
		}
	}
	switch r.Type {
	case "receive", "send":
		o := r.Outside
		if o == nil {
			return bad("outside is missing: name, address and DEA number.")
		}
		errs = append(errs, need(o.Name != "" && o.Address != "" && len(o.Name+o.Address+o.Person+o.Invoice) < 600, "Whom it came from or went to needs a name and an address."),
			need(DEANumber(o.DEA), "%q cannot be a DEA number.", o.DEA), need(slices.Contains([]string{"supplier", "hospital", "destroyer"}, o.Kind), "kind is supplier, hospital or destroyer."))
		if r.Type == "send" {
			errs = append(errs, need(o.Person != "", "Who took it? The DEA's record asks for a name and a title."))
		}
	case "move":
		to := t.a.place(r.To)
		errs = append(errs, need(to != nil && r.To != r.Place, "to_place_id %q is not another place in the setup.", r.To), need(r.HandedTo == "" || t.a.person(r.HandedTo) != nil, "%q is not in this agency's list of people.", r.HandedTo))
	case "waste":
		errs = append(errs, need(r.Manner != "", "How was it wasted?"))
	case "finding":
		errs = append(errs, need(slices.Contains([]string{"theft", "loss", "error"}, r.Finding), "finding is theft, loss or error."), need(r.Reason != "", "Say what you found out."))
		for _, d := range []string{r.DEATold, r.Form106} {
			if _, err := time.Parse(time.DateOnly, d); d != "" && err != nil {
				return bad("%q is not a date.", d)
			}
		}
	case "void":
		errs = append(errs, need(r.Of != "" && r.Reason != "", "Name the record that is wrong, and say why."))
	case "count", "give":
	default:
		return bad("There is no record of the type %q.", r.Type)
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// Answer says what became of a record.
type Answer struct {
	MessageID string     `json:"message_id"`
	Again     bool       `json:"seen_before"`
	Questions []Question `json:"questions"` // what is open now about the containers it names or, after a count, misses
}

// Take writes a record into the log and tells the stories it touches again.
func (b *Book) Take(ctx context.Context, r Record) (*Answer, error) {
	out := &Answer{MessageID: r.MessageID}
	err := b.do(ctx, r.AgencyID, func(t *tx) error {
		if err := t.clean(&r); err != nil {
			return err
		}
		r.At = r.At.UTC().Truncate(time.Microsecond)
		raw, _ := json.Marshal(r)
		h := sha256.Sum256(raw)
		sum := hex.EncodeToString(h[:])
		var before string
		err := t.QueryRow(ctx, `SELECT sha256 FROM events WHERE agency_id=$1 AND message_id=$2`, r.AgencyID, r.MessageID).Scan(&before)
		if err == nil {
			if before != sum {
				return no(409, "other_record", "Another record came under the number %s before.", r.MessageID)
			}
			out.Again = true
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		ids := make([]string, len(r.Vials))
		for i, v := range r.Vials {
			ids[i] = v.VialID
		}
		if !out.Again {
			var seq int64
			if err := t.QueryRow(ctx, `INSERT INTO events (agency_id, message_id, type, at, received_at, person_id, witness, place_id, to_place_id, trip_id, body, sha256)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING seq`, r.AgencyID, r.MessageID, r.Type, r.At, t.now, r.By, r.Witness, r.Place, r.To, r.Trip, raw, sum).Scan(&seq); err != nil {
				return err
			}
			for _, v := range r.Vials {
				n, _ := vial.ReadAmount(v.Amount)
				if err := t.exec(`INSERT INTO event_vials (agency_id, vial_id, seq, amount) VALUES ($1,$2,$3,$4)`, r.AgencyID, v.VialID, seq, n); err != nil {
					return err
				}
			}
			b.crash("a record is written and its story not told")
			touched, trips, err := t.touches(r, seq)
			if err != nil {
				return err
			}
			if err := t.retell(touched); err != nil {
				return err
			}
			if err := t.rules(r); err != nil {
				return err
			}
			if r.Type == "receive" || r.Type == "void" { // now it is known what those containers held
				rows, err := t.Query(ctx, `SELECT DISTINCT e.trip_id FROM event_vials v JOIN events e USING (seq) WHERE v.agency_id=$1 AND v.vial_id=ANY($2) AND e.trip_id<>''`, r.AgencyID, touched)
				if err != nil {
					return err
				}
				if trips, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
					return err
				}
			}
			for _, trip := range trips {
				if err := t.compare(trip); err != nil {
					return err
				}
			}
		}
		// After a count, also what is open about those that should have been there.
		out.Questions, err = t.open(`AND vial_id<>'' AND (vial_id = ANY($2) OR $3 AND vial_id IN (SELECT vial_id FROM vials WHERE agency_id=$1 AND place_id=$4 AND status IN ('missing','stock','open')))`, ids, r.Type == "count", r.Place)
		return err
	})
	return out, err
}

// touches finds the containers and trips whose story a new record changes.
func (t *tx) touches(r Record, seq int64) (ids, trips []string, err error) {
	if r.Type == "void" {
		var old Record
		var oldSeq int64
		err := t.QueryRow(t.ctx, `SELECT seq, body FROM events WHERE agency_id=$1 AND message_id=$2`, t.a.AgencyID, r.Of).Scan(&oldSeq, &old)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, no(404, "not_found", "There is no record %q.", r.Of)
		}
		if err != nil {
			return nil, nil, err
		}
		if old.Type == "void" {
			return nil, nil, no(409, "already_void", "That record takes out another one. Write down what happened again instead.")
		}
		tag, err := t.Exec(t.ctx, `INSERT INTO voided (seq, by_seq) VALUES ($1,$2) ON CONFLICT DO NOTHING`, oldSeq, seq)
		if err != nil {
			return nil, nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, nil, no(409, "already_void", "That record was taken out before.")
		}
		if err := t.exec(`UPDATE questions SET closed_at=$3, closed_by=$4, note=$5 WHERE agency_id=$1 AND subject=$2 AND closed_at IS NULL`, t.a.AgencyID, "record:"+r.Of, t.now, t.a.name(r.By), "The record was taken out: "+r.Reason); err != nil {
			return nil, nil, err
		}
		r = old
	}
	for _, v := range r.Vials {
		ids = append(ids, v.VialID)
	}
	if r.Type == "count" { // also those that should have been there
		rows, err := t.Query(t.ctx, `SELECT vial_id FROM vials WHERE agency_id=$1 AND places @> ARRAY[$2] AND (ended_at IS NULL OR ended_at >= $3)`, t.a.AgencyID, r.Place, r.At)
		if err != nil {
			return nil, nil, err
		}
		more, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, nil, err
		}
		ids = append(ids, more...)
	}
	if r.Trip != "" {
		trips = append(trips, r.Trip)
	}
	slices.Sort(ids)
	return slices.Compact(ids), trips, nil
}

// retell tells the stories of these containers again and brings the questions about them up to date.
func (t *tx) retell(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := t.Query(t.ctx, `SELECT v.vial_id, v.amount, v.seq FROM event_vials v WHERE v.agency_id=$1 AND v.vial_id=ANY($2) AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=v.seq) ORDER BY v.seq`, t.a.AgencyID, ids)
	if err != nil {
		return err
	}
	type own struct {
		Vial   string
		Amount int64
		Seq    int64
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[own])
	if err != nil {
		return err
	}
	type whole struct { // each record is read once, however many containers it names
		Seq int64
		ID  string
		At  time.Time
		R   Record
	}
	records, facts := map[int64]*whole{}, map[int64]map[string]Vial{}
	var seqs []int64
	for _, o := range list {
		if records[o.Seq] == nil {
			records[o.Seq], seqs = &whole{}, append(seqs, o.Seq)
		}
	}
	rows, err = t.Query(t.ctx, `SELECT seq, message_id, at, CASE WHEN type='count' THEN body - 'vials' ELSE body END FROM events WHERE seq=ANY($1)`, seqs)
	if err != nil {
		return err
	}
	read, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByPos[whole])
	if err != nil {
		return err
	}
	for _, w := range read {
		records[w.Seq] = w
		if w.R.Type == "receive" {
			facts[w.Seq] = map[string]Vial{}
			for _, v := range w.R.Vials {
				facts[w.Seq][v.VialID] = v
			}
		}
	}
	slices.SortStableFunc(list, func(x, y own) int {
		return cmp.Or(records[x.Seq].At.Compare(records[y.Seq].At), cmp.Compare(x.Seq, y.Seq))
	})
	type tale struct {
		facts  Vial
		events []vial.Event
		places map[string]bool
		has    map[int64]bool
		from   time.Time
	}
	tales := map[string]*tale{}
	for _, id := range ids {
		tales[id] = &tale{places: map[string]bool{}, has: map[int64]bool{}}
	}
	all := map[string]bool{}
	for _, o := range list {
		x, w := tales[o.Vial], records[o.Seq]
		r := w.R
		e := vial.Event{Seq: o.Seq, ID: w.ID, Type: r.Type, At: w.At, By: t.a.name(r.By), Witness: t.a.name(r.Witness), Place: r.Place, To: r.To, Listed: true, Trip: r.Trip, Amount: o.Amount, Manner: r.Manner, Finding: r.Finding}
		if r.Type == "receive" && x.facts.ItemID == "" {
			x.facts = facts[o.Seq][o.Vial]
		}
		x.events, x.has[o.Seq] = append(x.events, e), true
		for _, p := range []string{r.Place, r.To} {
			if p != "" {
				x.places[p], all[p] = true, true
			}
		}
		if x.from.IsZero() {
			x.from = w.At
		}
	}
	var first time.Time
	for _, x := range tales {
		if !x.from.IsZero() && (first.IsZero() || x.from.Before(first)) {
			first = x.from
		}
	}
	rows, err = t.Query(t.ctx, `SELECT e.seq, e.message_id, e.at, e.person_id, e.place_id FROM events e WHERE agency_id=$1 AND type='count' AND place_id=ANY($2) AND at>=$3 AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=e.seq) ORDER BY at, seq`, t.a.AgencyID, slices.Collect(maps.Keys(all)), first)
	if err != nil {
		return err
	}
	type count struct {
		Seq       int64
		ID        string
		At        time.Time
		By, Place string
	}
	counts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[count])
	if err != nil {
		return err
	}
	var problems []Question
	write := &pgx.Batch{}
	for _, id := range ids {
		x := tales[id]
		item := t.a.item(x.facts.ItemID)
		f := vial.Facts{Expires: x.facts.Expires, Zone: t.a.zone}
		if item != nil {
			f.Holds, f.Unit = item.holds, item.Unit
		}
		for i := range x.events { // what depends on the drug
			if e := &x.events[i]; e.Type == "give" {
				e.Order, e.Barred = t.order(records[e.Seq].R, item), t.barred(records[e.Seq].R)
			}
		}
		for _, c := range counts {
			if x.places[c.Place] && !x.has[c.Seq] && !c.At.Before(x.from) {
				x.events = append(x.events, vial.Event{Seq: c.Seq, ID: c.ID, Type: "count", At: c.At, By: t.a.name(c.By), Place: c.Place})
			}
		}
		s := vial.Tell(f, x.events, t.now)
		places := slices.Sorted(maps.Keys(x.places))
		if places == nil {
			places = []string{}
		}
		write.Queue(`INSERT INTO vials (agency_id, vial_id, item_id, lot, expires_on, places, status, place_id, remaining, given, wasted, trip_id, seen_at, seen_by, missed_at, opened_at, ended_at)
			VALUES ($1,$2,$3,$4,nullif($5,'')::date,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) ON CONFLICT (agency_id, vial_id) DO UPDATE SET item_id=excluded.item_id, lot=excluded.lot, expires_on=excluded.expires_on, places=excluded.places,
			status=excluded.status, place_id=excluded.place_id, remaining=excluded.remaining, given=excluded.given, wasted=excluded.wasted, trip_id=excluded.trip_id, seen_at=excluded.seen_at, seen_by=excluded.seen_by, missed_at=excluded.missed_at, opened_at=excluded.opened_at, ended_at=excluded.ended_at`,
			t.a.AgencyID, id, x.facts.ItemID, x.facts.Lot, x.facts.Expires, places, s.Status, s.Place, s.Left, s.Given, s.Wasted, s.Trip, when(s.SeenAt), s.SeenBy, when(s.Missed), when(s.OpenedAt), when(s.EndedAt))
		what := id
		if item != nil {
			what = id + " (" + item.Name + " " + item.Form + ")"
		}
		for _, p := range s.Problems {
			text := p.Text
			for _, pl := range t.a.Places { // people know places by name
				if pl.Name != "" {
					text = strings.ReplaceAll(text, " "+pl.PlaceID+" ", " "+pl.Name+" ")
					text = strings.ReplaceAll(text, " "+pl.PlaceID+".", " "+pl.Name+".")
					text = strings.ReplaceAll(text, " "+pl.PlaceID+",", " "+pl.Name+",")
				}
			}
			q := Question{Kind: p.Code, Subject: id + "|" + p.Key, VialID: id, Text: what + ": " + text, HappenedAt: &p.At}
			if p.Code == "missing" {
				q.DueOn = workday(t.day(p.At))
				q.Text += fmt.Sprintf(" If it was stolen or the loss is significant, the DEA's field office wants to hear in writing by %s, and Form 106 by %s.", date(q.DueOn).Format("January 2, 2006"), date(t.day(p.At)).AddDate(0, 0, 45).Format("January 2, 2006"))
			}
			problems = append(problems, q)
		}
	}
	if err := t.SendBatch(t.ctx, write).Close(); err != nil {
		return err
	}
	return t.about(ids, problems)
}

// order is the doctor who ordered a dose, or empty.
func (t *tx) order(r Record, item *Item) string {
	if r.Verbal != "" {
		return r.Verbal
	}
	if item == nil {
		return "unknown until the container is known"
	}
	return t.a.ordered(item.RxNorm, item.ItemID, t.day(r.At))
}

func (t *tx) barred(r Record) string {
	p := t.a.person(r.By)
	switch {
	case p == nil:
		return r.By + " gave a dose and is not in this agency's list of people."
	case !p.Gives:
		return p.Name + " (" + p.Title + ") gave a dose and may not give controlled drugs."
	case p.Until != "" && p.Until < t.day(r.At):
		return p.Name + " gave a dose after the last day here, " + p.Until + "."
	}
	return ""
}

func when(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func date(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }

// workday is the next day that is not a Saturday or a Sunday. Holidays are not known here, so it can be a day early.
func workday(s string) string {
	d := date(s).AddDate(0, 0, 1)
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, 1)
	}
	return d.Format(time.DateOnly)
}

// Question is something a person must look at.
type Question struct {
	QuestionID int64      `json:"question_id"`
	Kind       string     `json:"kind"`
	Subject    string     `json:"subject"`
	VialID     string     `json:"vial_id"`
	Text       string     `json:"text"`
	HappenedAt *time.Time `json:"happened_at"`
	DueOn      string     `json:"due_on"`
	OpenedAt   time.Time  `json:"opened_at"`
}

// byRecord are the questions that only another record can answer. The rest a person may close with a note.
var byRecord = []string{"missing", "left_over", "never_received", "too_much"}

func (t *tx) open(more string, args ...any) ([]Question, error) {
	rows, err := t.Query(t.ctx, `SELECT question_id, kind, subject, vial_id, text, happened_at, coalesce(due_on::text,''), opened_at FROM questions WHERE closed_at IS NULL AND agency_id=$1 `+more+` ORDER BY due_on NULLS LAST, opened_at, question_id`, append([]any{t.a.AgencyID}, args...)...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Question])
	if out == nil {
		out = []Question{}
	}
	return out, err
}

// about brings the questions about some containers up to date. One that a person has closed stays closed.
func (t *tx) about(ids []string, now []Question) error {
	open, err := t.open(`AND vial_id=ANY($2)`, ids)
	if err != nil {
		return err
	}
	left := map[string]Question{}
	for _, q := range open {
		left[q.Subject] = q
	}
	for _, q := range now {
		if was, ok := left[q.Subject]; ok {
			delete(left, q.Subject)
			if was.Text != q.Text {
				if err := t.exec(`UPDATE questions SET text=$2 WHERE question_id=$1`, was.QuestionID, q.Text); err != nil {
					return err
				}
			}
			continue
		}
		if err := t.ask(q); err != nil {
			return err
		}
	}
	for _, q := range left {
		if err := t.exec(`UPDATE questions SET closed_at=$2, closed_by='the program', note='A later record explains it.' WHERE question_id=$1`, q.QuestionID, t.now); err != nil {
			return err
		}
	}
	return nil
}

// ask opens a question, unless it is open or a person has closed it before.
func (t *tx) ask(q Question) error {
	return t.exec(`INSERT INTO questions (agency_id, kind, subject, vial_id, text, happened_at, due_on, opened_at) SELECT $1,$2,$3,$4,$5,$6,nullif($7,'')::date,$8
		WHERE NOT EXISTS (SELECT 1 FROM questions WHERE agency_id=$1 AND kind=$2 AND subject=$3 AND (closed_at IS NULL OR closed_by<>'the program'))`, t.a.AgencyID, q.Kind, q.Subject, q.VialID, q.Text, q.HappenedAt, q.DueOn, t.now)
}

func (t *tx) settle(kind, subject, note string) error {
	return t.exec(`UPDATE questions SET closed_at=$4, closed_by='the program', note=$5 WHERE agency_id=$1 AND kind=$2 AND subject=$3 AND closed_at IS NULL`, t.a.AgencyID, kind, subject, t.now, note)
}

// rules looks at what one record says by itself.
func (t *tx) rules(r Record) error {
	ask := func(kind, format string, v ...any) error {
		return t.ask(Question{Kind: kind, Subject: "record:" + r.MessageID, Text: fmt.Sprintf(format, v...), HappenedAt: &r.At})
	}
	to := t.a.place(cmp.Or(r.To, r.Place))
	if r.Type == "receive" || r.Type == "move" {
		if s := t.a.station(to); s != nil && r.Type == "move" && t.a.station(t.a.place(r.Place)) != s || s != nil && r.Type == "receive" {
			first := ""
			if s.DEATold != "" {
				first = date(s.DEATold).AddDate(0, 0, 30).Format(time.DateOnly)
			}
			if first == "" || t.day(r.At) < first {
				why := "nobody wrote down that the DEA was told about it"
				if first != "" {
					why = "the DEA was told about it on " + s.DEATold + ", so the first day is " + first
				}
				if err := ask("station_too_early", "Drugs came to %s on %s, and %s. A station has to wait 30 days after the notice (21 CFR 1301.20(b)).", s.Name, t.day(r.At), why); err != nil {
					return err
				}
			}
			between := r.Type == "move" && t.a.station(t.a.place(r.Place)) != nil
			if (r.Type == "receive" && r.Outside.Kind == "hospital" || between) && t.now.Sub(r.At) > 72*time.Hour {
				if err := ask("told_late", "Drugs came to %s on %s, and the registered place heard of it only on %s. It has to hear within 72 hours (21 CFR 1304.27(c)).", to.Name, t.day(r.At), t.day(t.now)); err != nil {
					return err
				}
			}
		}
		if to.Suspended {
			return ask("closed_place", "Drugs came to %s on %s, and that place is closed.", to.Name, t.day(r.At))
		}
	}
	return nil
}

// Close settles a question that no record can answer.
func (b *Book) Close(ctx context.Context, agency string, id int64, by, note string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(note) == "" {
		return no(400, "missing", "Say who settles this, and how.")
	}
	return b.do(ctx, agency, func(t *tx) error {
		var kind string
		err := t.QueryRow(ctx, `SELECT kind FROM questions WHERE question_id=$1 AND agency_id=$2 AND closed_at IS NULL`, id, agency).Scan(&kind)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_found", "There is no such open question.")
		}
		if err != nil {
			return err
		}
		if slices.Contains(byRecord, kind) {
			return no(409, "needs_a_record", "A note is not enough here. Write down what happened: a count that finds it, a dose, a waste, a finding, or the record that is wrong.")
		}
		return t.exec(`UPDATE questions SET closed_at=$2, closed_by=$3, note=$4 WHERE question_id=$1`, id, t.now, by, note)
	})
}

// Work does what time alone brings: open vials, counts that are late, dates that end, charts.
func (b *Book) Work(ctx context.Context) error {
	var errs []error
	for _, a := range b.Set.Agencies {
		errs = append(errs, b.readCharts(ctx, &a), b.do(ctx, a.AgencyID, (*tx).daily))
	}
	return errors.Join(errs...)
}

func (b *Book) Run(ctx context.Context, every time.Duration) {
	for {
		if err := b.Work(ctx); err != nil && ctx.Err() == nil {
			slog.Error("work", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

func (t *tx) daily() error {
	rows, err := t.Query(t.ctx, `SELECT vial_id FROM vials WHERE agency_id=$1 AND status='open' AND opened_at < $2::timestamptz - interval '12 hours'`, t.a.AgencyID, t.now)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if err := t.retell(ids); err != nil {
		return err
	}

	// Places whose drugs nobody has counted for too long, and drugs whose day has come.
	type lying struct {
		Place         string
		N, Soon, Past int
		Counted       *time.Time
		Since         time.Time
	}
	today := t.day(t.now)
	rows, err = t.Query(t.ctx, `SELECT place_id, count(*), count(*) FILTER (WHERE expires_on BETWEEN $2::date AND $2::date+30), count(*) FILTER (WHERE expires_on < $2::date),
		(SELECT max(at) FROM events e WHERE e.agency_id=$1 AND e.type='count' AND e.place_id=v.place_id AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=e.seq)), min(seen_at) FROM vials v WHERE agency_id=$1 AND status IN ('stock','open') GROUP BY place_id`, t.a.AgencyID, today)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[lying])
	if err != nil {
		return err
	}
	keep := map[string]string{}
	for _, l := range list {
		name := t.a.placeName(l.Place)
		last := l.Since
		if l.Counted != nil && l.Counted.After(last) {
			last = *l.Counted
		}
		if t.now.Sub(last) > time.Duration(t.a.CountEvery)*time.Hour {
			keep["not_counted|"+l.Place] = fmt.Sprintf("Nobody has counted %s since %s. It holds %d containers.", name, last.In(t.a.zone).Format("January 2 at 3:04 PM"), l.N)
		}
		if l.Past > 0 {
			keep["expired|"+l.Place] = fmt.Sprintf("%s holds %d expired containers. Take them out.", name, l.Past)
		}
		if l.Soon > 0 {
			keep["expires_soon|"+l.Place] = fmt.Sprintf("%d containers in %s expire within 30 days.", l.Soon, name)
		}
	}
	// Papers.
	for _, p := range t.a.Places {
		if p.Kind != "registered" || p.Suspended {
			continue
		}
		switch soon := date(today).AddDate(0, 0, 60).Format(time.DateOnly); {
		case p.DEAUntil == "":
			keep["registration|"+p.PlaceID] = fmt.Sprintf("Enter the last day of the DEA registration of %s in the setup.", p.Name)
		case p.DEAUntil < today:
			keep["registration|"+p.PlaceID] = fmt.Sprintf("The DEA registration of %s ended on %s. No controlled drugs may be received.", p.Name, p.DEAUntil)
		case p.DEAUntil <= soon:
			keep["registration|"+p.PlaceID] = fmt.Sprintf("The DEA registration of %s ends on %s. Renew it.", p.Name, p.DEAUntil)
		}
	}
	var last string
	var began *time.Time
	if err := t.QueryRow(t.ctx, `SELECT coalesce((SELECT max(date)::text FROM inventories WHERE agency_id=$1),''), (SELECT min(at) FROM events WHERE agency_id=$1 AND type='receive')`, t.a.AgencyID).Scan(&last, &began); err != nil {
		return err
	}
	if last == "" && began != nil {
		keep["inventory|"] = "There is no first inventory yet. The DEA wants one from the day the agency starts with controlled drugs, and then one at least every two years (21 CFR 1304.11)."
	} else if last != "" {
		if due := date(last).AddDate(2, 0, 0).Format(time.DateOnly); due <= date(today).AddDate(0, 0, 30).Format(time.DateOnly) {
			keep["inventory|"] = fmt.Sprintf("The last inventory was on %s. The next one is due by %s (21 CFR 1304.11).", last, due)
		}
	}
	open, err := t.open(`AND kind IN ('not_counted','expired','expires_soon','registration','inventory')`)
	if err != nil {
		return err
	}
	for _, q := range open {
		text, still := keep[q.Kind+"|"+q.Subject]
		switch {
		case !still:
			if err := t.settle(q.Kind, q.Subject, "It is done."); err != nil {
				return err
			}
		case text != q.Text:
			if err := t.exec(`UPDATE questions SET text=$2 WHERE question_id=$1`, q.QuestionID, text); err != nil {
				return err
			}
		}
		delete(keep, q.Kind+"|"+q.Subject)
	}
	for _, k := range slices.Sorted(maps.Keys(keep)) {
		kind, subject, _ := strings.Cut(k, "|")
		// These come back when they are still true: a person cannot close them for good.
		if err := t.exec(`INSERT INTO questions (agency_id, kind, subject, text, opened_at) VALUES ($1,$2,$3,$4,$5)`, t.a.AgencyID, kind, subject, keep[k], t.now); err != nil {
			return err
		}
	}
	return t.unchecked()
}
