package join

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/parts"
)

// This file is the clockwork. It never needs a person to start anything: it
// looks for work, does it, and looks again, day and night.

// crash kills the program on the spot, now and then, when a test asks for it.
// The spots are the worst moments: between an act and the note about it.
func (a *App) crash(where string) {
	often := 1.0
	if strings.Contains(where, "upload") {
		often = 25 // an agency sends one or two files a day, so this moment is rare
	}
	if a.Chaos > 0 && rand.Float64() < a.Chaos*often {
		slog.Warn("test: the program is killed here", "where", where)
		if p, err := os.FindProcess(os.Getpid()); err == nil {
			p.Kill() //nolint:errcheck // nothing runs after this
		}
		select {}
	}
}

// Run works until ctx ends. Two copies of the program may run at once: one
// works and the other stands by to take over.
func (a *App) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { a.Core.Run(ctx, a.Workers) })
	quiet, last, seen := 0, time.Time{}, time.Time{}
	var lock *pgx.Conn
	defer func() {
		if lock != nil {
			lock.Close(context.Background()) //nolint:errcheck // the server frees the lock either way
		}
	}()
	for ctx.Err() == nil {
		if lock == nil || lock.Ping(ctx) != nil {
			if lock != nil {
				lock.Close(ctx) //nolint:errcheck // it is already broken
			}
			var err error
			if lock, err = a.lead(ctx); err != nil || lock == nil {
				if err != nil && ctx.Err() == nil {
					slog.Warn("waiting for the database", "error", err)
				}
				pause(ctx, 500*time.Millisecond)
				continue
			}
		}
		now := a.Clock.Now()
		if !now.Equal(seen) {
			seen, quiet = now, 0
		}
		did, err := a.Pass(ctx)
		switch {
		case err != nil:
			quiet = 0
			if ctx.Err() == nil {
				slog.Warn("something did not work; trying again", "error", err)
			}
			pause(ctx, 300*time.Millisecond)
		case did > 0 || !now.Equal(a.Clock.Now()) && a.Stepped:
			quiet = 0
		default:
			if quiet++; quiet >= 2 && !now.Equal(last) {
				if _, err := a.DB.Exec(ctx, "INSERT INTO idle (one, clock, at) VALUES (true,$1,now()) ON CONFLICT (one) DO UPDATE SET clock=excluded.clock, at=now()", now); err == nil {
					last = now
				} else {
					quiet = 0
				}
			}
			pause(ctx, a.Rest)
		}
	}
	wg.Wait()
}

// lead takes the one lock that says who works. The database frees it the moment
// this program dies.
func (a *App) lead(ctx context.Context) (*pgx.Conn, error) {
	c, err := pgx.Connect(ctx, a.dsn)
	if err != nil {
		return nil, err
	}
	var ok bool
	if err := c.QueryRow(ctx, "SELECT pg_try_advisory_lock(7203121)").Scan(&ok); err != nil || !ok {
		c.Close(ctx) //nolint:errcheck // we did not get the lock
		return nil, err
	}
	return c, nil
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// Pass does everything that can be done right now and says how much it did.
func (a *App) Pass(ctx context.Context) (int, error) {
	var did atomic.Int64
	var mu sync.Mutex
	var errs []error
	note := func(n int, err error) {
		did.Add(int64(n))
		if err != nil && !errors.Is(err, parts.ErrNotConnected) {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}
	}
	note(a.collect(ctx))
	note(a.statements(ctx))
	note(a.mailList(ctx))
	var wg sync.WaitGroup
	for i := range a.Setup.Agencies {
		id := a.Setup.Agencies[i].AgencyID
		wg.Go(func() {
			for _, job := range []struct {
				name string
				do   func(context.Context, string) (int, error)
			}{{"bookings", a.pullBookings}, {"charts", a.pullCharts}, {"papers", a.pullPapers}, {"notices", a.pullNotices}, {"replies", a.readInbox}, {"bank", a.pullBank}, {"patients", a.pullPatients},
				{"core", a.pullCore}, {"trips", a.stepDue}, {"messages", a.deliver}, {"claims", a.file}, {"upload", a.upload}, {"duties", a.duties}, {"brief", a.brief}} {
				if ctx.Err() != nil {
					return
				}
				n, err := job.do(ctx, id)
				if err != nil && !errors.Is(err, parts.ErrNotConnected) {
					err = fmt.Errorf("%s, %s: %w", id, job.name, err)
				}
				note(n, err)
			}
			n, err := a.Core.Due(ctx, id)
			note(n, err)
		})
	}
	wg.Wait()
	return int(did.Load()), errors.Join(errs...)
}

// statements lets the patients part do what is due: letters, reminders, plans.
func (a *App) statements(ctx context.Context) (int, error) {
	now := a.Clock.Now()
	if now.Sub(a.lastLetters) < time.Hour && now.After(a.lastLetters) || now.Equal(a.lastLetters) {
		return 0, nil
	}
	n, err := a.Patients.RunOnce(ctx)
	if err == nil {
		a.lastLetters = now
	}
	return n, err
}

func (a *App) pullBank(ctx context.Context, agency string) (did int, err error) {
	var after int64
	var checked string
	if err := a.In(ctx, agency, func(t *Tx) error {
		v, err := t.cursor("bank")
		if err != nil {
			return err
		}
		after, _ = strconv.ParseInt(v, 10, 64)
		checked, err = t.cursor("bank_checked")
		return err
	}); err != nil {
		return 0, err
	}
	list, err := a.Bank.After(ctx, agency, after)
	if err != nil {
		return 0, err
	}
	for _, d := range list {
		if err := a.In(ctx, agency, func(t *Tx) error {
			return joinErr(t.takeDeposit(d), t.setCursor("bank", strconv.FormatInt(d.Seq, 10)))
		}); err != nil {
			return did, err
		}
		did++
	}
	return did, a.In(ctx, agency, func(t *Tx) error {
		if checked == t.Today && did == 0 {
			return nil
		}
		return joinErr(t.matchBank(), t.setCursor("bank_checked", t.Today))
	})
}

// stepDue works every trip that is due, a few at a time.
func (a *App) stepDue(ctx context.Context, agency string) (did int, err error) {
	var ids []string
	if err := a.In(ctx, agency, func(t *Tx) (err error) {
		ids, err = rowsOf[string](t, "SELECT trip_id FROM trips WHERE agency_id=$1 AND wake_at <= $2 ORDER BY wake_at, trip_id LIMIT 400", agency, t.Now)
		return err
	}); err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	next := make(chan string)
	for range 3 {
		wg.Go(func() {
			for id := range next {
				err := a.stepTrip(ctx, agency, id)
				if err = a.patience(ctx, agency, id, err); err != nil {
					mu.Lock()
					errs = append(errs, fmt.Errorf("trip %s: %w", id, err))
					mu.Unlock()
				}
			}
		})
	}
	for _, id := range ids {
		if ctx.Err() == nil {
			next <- id
		}
	}
	close(next)
	wg.Wait()
	return len(ids), errors.Join(errs[:min(len(errs), 3)]...)
}

// stepTrip moves one trip as far as it can go. When the next step needs an
// answer from outside, it lets go of the trip, asks, saves the answer and goes on.
func (a *App) stepTrip(ctx context.Context, agency, id string) error {
	q, err := a.coverQuestion(ctx, agency, id)
	if err != nil {
		return err
	}
	for range 6 {
		if q != nil {
			var got *parts.Coverage
			rulings, err := a.rulings(ctx, agency, id)
			if err == nil {
				got, err = a.Cover.Check(ctx, *q)
			}
			if err != nil {
				if no, ok := parts.IsRefused(err); ok {
					problems := parts.CoverProblems(no)
					q := ask{Code: "coverage_refused", Subject: "coverage", Why: no.Text, Actions: []string{"new_card", "done"}, Body: map[string]any{"problems": problems}}
					if len(problems) > 0 {
						q.Actions = []string{"new_card", "no_such_insurance", "done"}
					}
					return a.In(ctx, agency, func(t *Tx) error {
						tr, err := t.trip(id)
						if err != nil {
							return err
						}
						tr.Wake, tr.Rec.Rulings = nil, nil
						tr.wake(t.Now.AddDate(0, 0, 1))
						return joinErr(t.ask(id, q), tr.save())
					})
				}
				return err
			}
			if err := a.In(ctx, agency, func(t *Tx) error {
				tr, err := t.trip(id)
				if err != nil {
					return err
				}
				tr.Rec.Coverage, tr.Rec.AskCover = got, false
				tr.Rec.Rulings = tr.Rec.Rulings[min(rulings, len(tr.Rec.Rulings)):]
				return joinErr(t.closeAsk(id, "coverage_refused"), tr.step("the program", "coverage.checked", map[string]any{"found": len(got.Covers)}), tr.save())
			}); err != nil {
				return err
			}
		}
		q = nil
		done := false
		err := a.In(ctx, agency, func(t *Tx) error {
			tr, err := t.trip(id)
			if err != nil || tr == nil {
				return err
			}
			q, done, err = tr.work()
			return err
		})
		a.crash("after working a trip")
		if err != nil || done {
			return err
		}
	}
	return fmt.Errorf("it went in circles")
}

// rulings hands coverage what people found out, before it is asked again. A crash
// in between only tells it twice.
func (a *App) rulings(ctx context.Context, agency, id string) (int, error) {
	var list []parts.Ruling
	if err := a.In(ctx, agency, func(t *Tx) error {
		tr, err := t.trip(id)
		if err == nil && tr != nil {
			list = tr.Rec.Rulings
		}
		return err
	}); err != nil {
		return 0, err
	}
	for _, r := range list {
		if err := a.Cover.Rule(ctx, r); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// work does what one trip needs now. A question means: ask this first, then
// come back.
func (tr *Trip) work() (*parts.CoverageQuestion, bool, error) {
	t := tr.t
	tr.Wake = nil
	if tr.Stage == Closed {
		return nil, true, tr.save()
	}
	if tr.Rec.Chart == nil {
		tr.wake(t.Now.AddDate(0, 0, daysForChart))
		if lately, err := t.answeredLately(tr.ID, "no_chart", daysForChart); err != nil || lately {
			return nil, true, joinErr(err, tr.save()) // the crew has been asked; give them time
		}
		return nil, true, joinErr(t.ask(tr.ID, ask{Code: "no_chart", Subject: "chart", Why: "The trip was completed and no finished chart has come.", Actions: []string{"asked_the_crew"}}), tr.save())
	}
	if tr.Rec.AskCover { // we died before the answer was saved
		x, err := tr.facts()
		if err != nil {
			return nil, false, err
		}
		q := tr.question(x)
		tr.wake(t.Now)
		return &q, false, tr.save()
	}
	if err := joinErr(tr.waitForPlan(), tr.settleOver()); err != nil {
		return nil, false, err
	}
	if tr.Rec.Changed && (tr.Stage == Preparing || tr.Stage == InCore) {
		if err := tr.prepare(); err != nil {
			return nil, false, err
		}
	}
	refused, err := t.filings("trip_id=$2 AND status='refused' AND joined=''", tr.ID)
	if err != nil {
		return nil, false, err
	}
	for _, f := range refused {
		mark := fmt.Sprintf("refused:%s:%d", f.ID, len(f.Rec.Attempts))
		if !slices.Contains(tr.Rec.Rechecked, mark) { // the payer refused the claim, so ask again what it has on file
			tr.Rec.Rechecked = append(tr.Rec.Rechecked, mark)
			x, err := tr.facts()
			if err != nil {
				return nil, false, err
			}
			q := tr.question(x)
			tr.Rec.AskCover = true
			tr.wake(t.Now)
			return &q, false, tr.save()
		}
		if err := tr.refile(f); err != nil {
			return nil, false, err
		}
	}
	q, err := tr.account()
	if err != nil || q != nil {
		return q, false, err
	}
	if tr.Stage == Closed {
		return nil, true, nil
	}
	if err := tr.silent(); err != nil {
		return nil, false, err
	}
	return nil, true, tr.save()
}

// silent looks for claims a payer took long ago and never answered.
func (tr *Trip) silent() error {
	t := tr.t
	// Core asks about a payer that took a claim and never decided it. This is
	// about a claim nobody ever said they had.
	list, err := t.filings("trip_id=$2 AND status IN ('sent','received','at_payer') AND answer IS NULL AND joined=''", tr.ID)
	if err != nil {
		return err
	}
	need := []ask{}
	for _, f := range list {
		p := t.Agency.Payer(f.Payer)
		if f.SentOn == "" {
			continue
		}
		due := addDays(f.SentOn, 12)
		if t.Today < due {
			tr.wake(at(due).Add(18 * time.Hour))
			continue
		}
		var asked int
		if err := t.QueryRow(t.ctx, "SELECT count(*) FROM asks WHERE agency_id=$1 AND trip_id=$2 AND code='no_receipt' AND closed_at IS NOT NULL AND closed_by <> 'the program' AND closed_at > $3", t.Agency.AgencyID, tr.ID, t.Now.AddDate(0, 0, -25)).Scan(&asked); err != nil {
			return err
		}
		tr.wake(t.Now.AddDate(0, 0, 10))
		if asked == 0 {
			said, wait, err := tr.payerFirst(f)
			if err != nil {
				return err
			}
			if wait {
				continue
			}
			need = append(need, ask{Code: "no_receipt", Subject: f.ID, Why: "The claim to " + p.Name + " left on " + f.SentOn + " and nobody has said it arrived." + said, Actions: []string{"asked_the_payer"}, Body: map[string]any{"claim_id": f.ID, "office_ally_payer_id": p.OfficeAllyID}})
		}
	}
	// Core also knows nothing of a claim we sent a later payer again ourselves.
	if list, err = t.filings("trip_id=$2 AND status='accepted' AND answer IS NULL AND core_claim=filing_id AND joined=''", tr.ID); err != nil {
		return err
	}
	for _, f := range list {
		p := t.Agency.Payer(f.Payer)
		if f.SentOn == "" || f.ID != tr.againID(f.Payer, f.Attempt) {
			continue
		}
		due := addDays(f.SentOn, p.PayDays+15)
		var last string
		if err := t.QueryRow(t.ctx, "SELECT coalesce(max(closed_at)::date::text,'') FROM asks WHERE agency_id=$1 AND trip_id=$2 AND code='no_answer' AND closed_by <> 'the program'", t.Agency.AgencyID, tr.ID).Scan(&last); err != nil {
			return err
		}
		if last != "" {
			due = max(due, addDays(last, 25))
		}
		if t.Today < due {
			tr.wake(at(due).Add(18 * time.Hour))
			continue
		}
		tr.wake(t.Now.AddDate(0, 0, 10))
		said, wait, err := tr.payerFirst(f)
		if err != nil {
			return err
		}
		if wait {
			continue
		}
		why := p.Name + " got the claim on " + f.SentOn + ", after a late answer of the payer before it, and has not said anything since."
		if f.Attempt > 1 {
			why = p.Name + " got the claim again on " + f.SentOn + ", because an earlier payer changed its answer, and has not said anything since."
		}
		need = append(need, ask{Code: "no_answer", Subject: f.ID, Why: why + said,
			Actions: []string{"asked_the_payer", "stop_waiting"}, Body: map[string]any{"claim_id": f.ID, "office_ally_payer_id": p.OfficeAllyID, "payer_id": f.Payer}})
	}
	return tr.asks("silent", need)
}

// payerFirst holds a question back while the payer itself is asked, or says that it
// is working on the claim. Otherwise it gives what the payer said.
func (tr *Trip) payerFirst(f *filing) (said string, wait bool, err error) {
	t := tr.t
	if _, ok := t.a.Cover.(parts.ClaimStatuses); !ok {
		return "", false, nil
	}
	s := tr.Rec.Stands[f.ID]
	switch {
	case s.quiet(t.Today):
		tr.wake(at(s.LookAgain).Add(18 * time.Hour))
		return "", true, nil
	case s.due(t.Today):
		q, id, err := tr.statusQuestion()
		if err != nil || q == nil || id != f.ID {
			return "", false, err // nobody can be asked about this one
		}
		tr.Rec.AskStand = true
		tr.wake(t.Now.Add(time.Hour))
		return "", true, nil
	case s.Why != "":
		return " Asked on " + s.Day + ": " + s.Why + ".", false, nil
	}
	return "", false, nil
}

// deliver hands saved messages to whoever they are for. A crash after the
// delivery and before the note sends the message again, and the receiver knows it.
func (a *App) deliver(ctx context.Context, agency string) (did int, err error) {
	type message struct {
		id, kind, trip string
		body           []byte
	}
	var list []message
	if err := a.In(ctx, agency, func(t *Tx) error {
		list = nil
		rows, err := t.Query(ctx, "SELECT message_id, kind, trip_id, body FROM outbox WHERE agency_id=$1 AND done_at IS NULL AND next_at <= $2 ORDER BY seq LIMIT 300", agency, t.Now)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m message
			if err := rows.Scan(&m.id, &m.kind, &m.trip, &m.body); err != nil {
				return err
			}
			list = append(list, m)
		}
		return rows.Err()
	}); err != nil {
		return 0, err
	}
	for _, m := range list {
		err := a.hand(ctx, agency, m.kind, m.trip, m.body)
		if errors.Is(err, parts.ErrNotConnected) {
			return did, err
		}
		a.crash("after handing over a message")
		no, refused := parts.IsRefused(err)
		if e := a.In(ctx, agency, func(t *Tx) error {
			switch {
			case err == nil:
				return t.exec("UPDATE outbox SET done_at=$3 WHERE agency_id=$1 AND message_id=$2", agency, m.id, t.Now)
			case refused && m.kind == "compliance_sent":
				return joinErr(t.exec("UPDATE outbox SET done_at=$3, error=$4 WHERE agency_id=$1 AND message_id=$2", agency, m.id, t.Now, no.Text), t.gateShut(m.trip, m.body, no.Text))
			case refused:
				return joinErr(t.exec("UPDATE outbox SET done_at=$3, error=$4 WHERE agency_id=$1 AND message_id=$2", agency, m.id, t.Now, no.Text),
					t.ask(m.trip, ask{Code: "message_refused", Subject: "message:" + m.id, Why: "A " + m.kind + " message was refused: " + no.Text}))
			}
			return t.exec("UPDATE outbox SET tries=tries+1, error=$3, next_at = CASE WHEN tries < 20 THEN next_at ELSE $4 END WHERE agency_id=$1 AND message_id=$2", agency, m.id, err.Error(), t.Now.Add(time.Hour))
		}); e != nil {
			return did, e
		}
		if err != nil && !refused {
			return did, fmt.Errorf("%s: %w", m.kind, err)
		}
		did++
	}
	return did, nil
}

// patience tries a trip that fails a few times, then sets it aside for an hour
// and tells a person, so that one bad trip never holds up the others.
func (a *App) patience(ctx context.Context, agency, id string, err error) error {
	k := agency + "/" + id
	if err == nil {
		a.failing.Delete(k)
		return nil
	}
	if ctx.Err() != nil || WorthWaiting(err) {
		return err
	}
	n, _ := a.failing.LoadOrStore(k, new(atomic.Int32))
	if n.(*atomic.Int32).Add(1) < 6 {
		return err
	}
	slog.Error("a trip is set aside", "trip", k, "error", err)
	return a.In(ctx, agency, func(t *Tx) error {
		return joinErr(t.exec("UPDATE trips SET wake_at=$3 WHERE agency_id=$1 AND trip_id=$2", agency, id, t.Now.Add(time.Hour)),
			t.ask(id, ask{Code: "kept_failing", Subject: "work", Why: "This trip keeps failing: " + err.Error(), Actions: []string{"try_again"}}))
	})
}
