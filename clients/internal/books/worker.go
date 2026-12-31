package books

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Worker closes months and hands accepted papers to the mailroom.
type Worker struct {
	S       *Service
	MailDir string // the mailroom's input folder; empty leaves papers in the event list
	Every   time.Duration
}

// Tick does everything that is due now. One agency's trouble does not stop the others.
func (w *Worker) Tick(ctx context.Context) (failed int) {
	list, err := w.S.Agencies(ctx)
	if err != nil {
		slog.Error("agencies", "error", err)
		return 1
	}
	for _, a := range list {
		if n, err := w.S.CloseDue(ctx, a.ID); err != nil {
			slog.Error("closing a month", "agency", a.ID, "error", err)
			failed++
		} else if n > 0 {
			slog.Info("closed", "agency", a.ID, "months", n)
		}
		if err := w.papers(ctx, a.ID); err != nil {
			slog.Error("papers to the mailroom", "agency", a.ID, "error", err)
			failed++
		}
	}
	return failed
}

// papers writes accepted files where the mailroom looks. The names are fixed, so
// doing it again after a crash writes the same files again.
func (w *Worker) papers(ctx context.Context, agency string) error {
	if w.MailDir == "" {
		return nil
	}
	list, err := w.S.Events(ctx, agency, 200)
	if err != nil {
		return err
	}
	for _, e := range list {
		if e.Type != "paper.accepted" {
			continue
		}
		var b struct {
			Files []struct {
				ID   string `json:"file_id"`
				Name string `json:"name"`
			} `json:"files"`
		}
		if err := json.Unmarshal(e.Body, &b); err != nil {
			return err
		}
		for _, f := range b.Files {
			var body []byte
			var on string
			if err := w.S.In(ctx, agency, func(t *Tx) error {
				_, err := t.one("SELECT body, (sent_at AT TIME ZONE $3)::date::text FROM files WHERE agency_id=$1 AND file_id=$2", []any{agency, f.ID, t.Agency.Timezone}, &body, &on)
				return err
			}); err != nil {
				return err
			}
			to := filepath.Join(w.MailDir, f.ID+filepath.Ext(f.Name))
			// The note goes first, so the mailroom never sees a file without knowing whose it is.
			if err := writeWhole(to+".meta.json", mustJSON(map[string]string{"channel": "pdf", "received_on": on, "agency_id": agency})); err != nil {
				return err
			}
			if err := writeWhole(to, body); err != nil {
				return err
			}
		}
		if err := w.S.Ack(ctx, agency, e.EventID); err != nil {
			return err
		}
	}
	return nil
}

func writeWhole(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".part-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // gone already when all went well
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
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
