package desk

import (
	"context"
	"log/slog"
	"time"
)

// Worker does what the clock asks for: drafts when a billing period ends, and reminders.
type Worker struct {
	S     *Service
	Every time.Duration
}

// Stages of reminding, in days after the last day to pay. The last one is a question for a
// person: a lawyer, a phone call or a write-off is not for a program to choose.
var Stages = []int{7, 30, 60, 90}

// Tick does one round and returns how many agencies failed.
func (w *Worker) Tick(ctx context.Context) (failed int) {
	l, err := w.S.Agencies(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("reading the agencies", "error", err)
		}
		return 1
	}
	for _, a := range l {
		n, err := w.S.DraftDue(ctx, a.ID)
		if n > 0 {
			slog.Info("drafted invoices", "agency", a.ID, "periods", n)
		}
		if err == nil {
			err = w.S.Remind(ctx, a.ID)
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("daily work", "agency", a.ID, "error", err)
			failed++
		}
	}
	return failed
}

// Run ticks until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	for {
		w.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.Every):
		}
	}
}

// Remind writes a reminder for each late invoice that reached a new stage. Lines in dispute are left out.
func (s *Service) Remind(ctx context.Context, agency string) error {
	return s.In(ctx, agency, func(t *Tx) error {
		l, err := t.invoices("AND number IS NOT NULL AND due_on < $2 ORDER BY number FOR UPDATE", addDays(t.Today, -Stages[0]+1))
		if err != nil {
			return err
		}
		for i := range l {
			inv := &l[i]
			owed := inv.Open - inv.Disputed
			if owed <= 0 {
				continue
			}
			stage := 0
			for n, d := range Stages {
				if t.Today >= addDays(inv.DueOn, d) {
					stage = n + 1
				}
			}
			var last int
			if _, err := t.one("SELECT coalesce(max(stage),0) FROM notices WHERE agency_id=$1 AND invoice_id=$2", []any{agency, inv.ID}, &last); err != nil {
				return err
			}
			if stage <= last {
				continue
			}
			if err := t.exec("INSERT INTO notices VALUES ($1,$2,$3,$4,$5)", agency, inv.ID, stage, t.Today, owed); err != nil {
				return err
			}
			if stage == len(Stages) {
				continue // shown to a person
			}
			f, err := t.facility(inv.FacilityID)
			if err != nil {
				return err
			}
			x, err := t.interest(inv)
			if err != nil {
				return err
			}
			if err := t.tell("reminder-"+inv.ID+"-"+string(rune('0'+stage)), "reminder", map[string]any{"facility": f, "number": inv.Number, "stage": stage, "due_on": inv.DueOn, "open_cents": owed,
				"interest_so_far_cents": x.Earned - x.Booked, "disputed_cents": inv.Disputed, "remit_to": t.Agency.RemitTo, "phone": t.Agency.Phone}); err != nil {
				return err
			}
		}
		return nil
	})
}
