package books

import (
	"bytes"
	"context"
	"encoding/hex"
	"path/filepath"
	"strings"
	"unicode"
)

// Paper is a request with what the agency sent for it.
type Paper struct {
	RequestID string `json:"request_id"`
	TripID    string `json:"trip_id"`
	RunID     string `json:"run_id"`
	Kind      string `json:"kind"`
	Why       string `json:"why"`
	AskedOn   string `json:"asked_on"`
	DueOn     string `json:"due_on"`
	Status    string `json:"status"`
	Note      string `json:"note"`
	Patient   string `json:"patient"`
	Files     int    `json:"files"`
	Late      bool   `json:"late"`
}

const paperSQL = `SELECT q.request_id, q.trip_id, q.run_id, q.kind, q.why, q.asked_on::text, q.due_on::text, q.status, q.note, coalesce(t.patient,''),
	(SELECT count(*) FROM files f WHERE f.agency_id=q.agency_id AND f.request_id=q.request_id)::int, q.status='open' AND q.due_on < $2::date
	FROM requests q LEFT JOIN trips t ON t.agency_id=q.agency_id AND t.trip_id=q.trip_id WHERE q.agency_id=$1 `

// Papers lists an agency's requests: what waits for the reader first, then the oldest deadline.
func (s *Service) Papers(ctx context.Context, v *Viewer, agency string) (out []Paper, err error) {
	if err = v.can(agency, "see"); err != nil {
		return
	}
	first := "sent"
	if v.Side == "agency" {
		first = "open"
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = rowsOf[Paper](t, paperSQL+`ORDER BY CASE WHEN q.status=$3 THEN 0 WHEN q.status IN ('open','sent') THEN 1 ELSE 2 END, q.due_on, q.request_id LIMIT 1000`, agency, t.Today, first)
		return
	})
	return
}

// FileInfo is one uploaded file without its bytes.
type FileInfo struct {
	FileID string `json:"file_id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Note   string `json:"note"`
	SentBy string `json:"sent_by"`
	SentAt string `json:"sent_at"`
	Bytes  int    `json:"bytes"`
}

// PaperPage is one request and its files.
func (s *Service) PaperPage(ctx context.Context, v *Viewer, agency, id string) (p *Paper, files []FileInfo, err error) {
	if err = v.can(agency, "see"); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		l, err := rowsOf[Paper](t, paperSQL+"AND q.request_id=$3", agency, t.Today, id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		p = &l[0]
		files, err = rowsOf[FileInfo](t, "SELECT file_id, name, type, note, sent_by, to_char(sent_at,'YYYY-MM-DD'), length(body) FROM files WHERE agency_id=$1 AND request_id=$2 ORDER BY sent_at, file_id", agency, id)
		return err
	})
	return
}

// AskPaper asks an agency for a paper.
func (s *Service) AskPaper(ctx context.Context, v *Viewer, agency string, r Request) error {
	if err := v.can(agency, "work"); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		r.RequestID, r.AskedOn, r.Status = newID("req"), t.Today, "open"
		if r.DueOn == "" {
			r.DueOn = addDays(t.Today, 5)
		}
		if err := (&Feed{MessageID: "x", AgencyID: agency, Requests: []Request{r}}).check(); err != nil {
			return err
		}
		var known bool
		if _, err := t.one("SELECT EXISTS (SELECT 1 FROM trips WHERE agency_id=$1 AND trip_id=$2) OR EXISTS (SELECT 1 FROM runs WHERE agency_id=$1 AND run_id=$3)", []any{agency, r.TripID, r.RunID}, &known); err != nil {
			return err
		}
		if !known {
			return ErrNotFound
		}
		var open bool
		if _, err := t.one("SELECT EXISTS (SELECT 1 FROM requests WHERE agency_id=$1 AND trip_id=$2 AND run_id=$3 AND kind=$4 AND status IN ('open','sent'))", []any{agency, r.TripID, r.RunID, r.Kind}, &open); err != nil {
			return err
		}
		if open {
			return clash("already_asked", "We already asked for that and are waiting.")
		}
		if err := t.exec("INSERT INTO requests (agency_id, request_id, trip_id, run_id, kind, why, asked_on, due_on, status) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'open')",
			agency, r.RequestID, r.TripID, r.RunID, r.Kind, r.Why, r.AskedOn, r.DueOn); err != nil {
			return err
		}
		return t.log(v.Name, "paper.asked", r.RequestID, map[string]string{"kind": r.Kind, "trip_id": r.TripID, "run_id": r.RunID})
	})
}

// MaxFile is the largest file an agency can send.
const MaxFile = 20 << 20

// fileType goes by what the file holds, never by its name.
func fileType(b []byte) (string, string) {
	for _, x := range []struct{ start, typ, ext string }{{"%PDF-", "application/pdf", ".pdf"}, {"\xff\xd8\xff", "image/jpeg", ".jpg"},
		{"\x89PNG\r\n\x1a\n", "image/png", ".png"}, {"II*\x00", "image/tiff", ".tif"}, {"MM\x00*", "image/tiff", ".tif"}} {
		if bytes.HasPrefix(b, []byte(x.start)) {
			return x.typ, x.ext
		}
	}
	return "", ""
}

func cleanName(n, ext string) string {
	n = n[strings.LastIndexAny(n, `/\`)+1:]
	n = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" ._-", r) {
			return r
		}
		return '_'
	}, strings.TrimSuffix(n, filepath.Ext(n)))
	if n = strings.Trim(n, " ."); n == "" {
		n = "paper"
	}
	if r := []rune(n); len(r) > 80 {
		n = string(r[:80])
	}
	return n + ext
}

// SendPaper keeps a file an agency sent for one request.
func (s *Service) SendPaper(ctx context.Context, v *Viewer, agency, request, name, note string, body []byte) error {
	if err := v.can(agency, "answer"); err != nil {
		return err
	}
	typ, ext := fileType(body)
	switch {
	case len(body) == 0:
		return bad("no_file", "Choose a file to send.")
	case len(body) > MaxFile:
		return bad("too_big", "That file is over 20 MB. Scan it in black and white, or send it in parts.")
	case typ == "":
		return bad("bad_type", "Send a PDF or a picture (JPEG, PNG or TIFF).")
	case len(note) > 400:
		return bad("too_long", "Keep the note under 400 letters.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		status := ""
		ok, err := t.one("SELECT status FROM requests WHERE agency_id=$1 AND request_id=$2 FOR UPDATE", []any{agency, request}, &status)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if !oneOf(status, "open", "sent") {
			return clash("not_waiting", "We no longer need this paper.")
		}
		var n int
		if _, err := t.one("SELECT count(*) FROM files WHERE agency_id=$1 AND request_id=$2", []any{agency, request}, &n); err != nil {
			return err
		}
		if n >= 10 {
			return clash("too_many", "This request already has 10 files. Call us.")
		}
		id := newID("fil")
		// The same file sent twice is one file.
		if err := t.exec(`INSERT INTO files (agency_id, file_id, request_id, name, type, sha256, body, note, sent_by, sent_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (agency_id, request_id, sha256) DO NOTHING`, agency, id, request, cleanName(name, ext), typ, hex.EncodeToString(hash(body)), body, note, v.Name, t.Now); err != nil {
			return err
		}
		if err := t.exec("UPDATE requests SET status='sent', note='' WHERE agency_id=$1 AND request_id=$2", agency, request); err != nil {
			return err
		}
		return t.log(v.Name, "paper.sent", request, nil)
	})
}

// OpenFile returns the bytes of one file, and writes down who opened it.
func (s *Service) OpenFile(ctx context.Context, v *Viewer, agency, id string) (f FileInfo, body []byte, err error) {
	if err = v.can(agency, "see"); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		ok, err := t.one("SELECT file_id, name, type, body FROM files WHERE agency_id=$1 AND file_id=$2", []any{agency, id}, &f.FileID, &f.Name, &f.Type, &body)
		if err == nil && !ok {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return t.log(v.Name, "file.opened", id, nil)
	})
	return
}

// DecidePaper accepts what an agency sent, or sends it back with a reason.
func (s *Service) DecidePaper(ctx context.Context, v *Viewer, agency, id string, accept bool, note string) error {
	if err := v.can(agency, "work"); err != nil {
		return err
	}
	if !accept && (len(note) < 5 || len(note) > 300) {
		return bad("reason_missing", "Say what is wrong with it, so they know what to send.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		var status, trip, run, kind string
		ok, err := t.one("SELECT status, trip_id, run_id, kind FROM requests WHERE agency_id=$1 AND request_id=$2 FOR UPDATE", []any{agency, id}, &status, &trip, &run, &kind)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if status != "sent" {
			return clash("nothing_to_decide", "There is no new file to look at here.")
		}
		if !accept {
			if err := t.exec("UPDATE requests SET status='open', note=$3, due_on=greatest(due_on, $4::date) WHERE agency_id=$1 AND request_id=$2", agency, id, note, addDays(t.Today, 3)); err != nil {
				return err
			}
			return t.log(v.Name, "paper.sent_back", id, map[string]string{"why": note})
		}
		if err := t.exec("UPDATE requests SET status='accepted', note='' WHERE agency_id=$1 AND request_id=$2", agency, id); err != nil {
			return err
		}
		files, err := rowsOf[struct {
			ID   string `json:"file_id"`
			Name string `json:"name"`
			Type string `json:"type"`
			Sum  string `json:"sha256"`
		}](t, "SELECT file_id, name, type, sha256 FROM files WHERE agency_id=$1 AND request_id=$2 ORDER BY sent_at", agency, id)
		if err != nil {
			return err
		}
		if err := t.tell("paper-"+id, "paper.accepted", map[string]any{"request_id": id, "trip_id": trip, "run_id": run, "kind": kind, "accepted_by": v.Name, "files": files}); err != nil {
			return err
		}
		return t.log(v.Name, "paper.accepted", id, nil)
	})
}

// CancelPaper stops asking.
func (s *Service) CancelPaper(ctx context.Context, v *Viewer, agency, id string) error {
	if err := v.can(agency, "work"); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		tag, err := t.Exec(ctx, "UPDATE requests SET status='cancelled', note='No longer needed' WHERE agency_id=$1 AND request_id=$2 AND status IN ('open','sent')", agency, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return t.log(v.Name, "paper.cancelled", id, nil)
	})
}

// RequestState is where a request stands, and the day its paper was accepted.
type RequestState struct{ Status, AcceptedOn string }

// RequestStates lists every request of an agency.
func (s *Service) RequestStates(ctx context.Context, agency string) (map[string]RequestState, error) {
	out := map[string]RequestState{}
	return out, s.In(ctx, agency, func(t *Tx) error {
		l, err := rowsOf[struct{ ID, Status, On string }](t, `SELECT q.request_id, q.status, coalesce((SELECT max((l.at AT TIME ZONE $2)::date)::text FROM log l
			WHERE l.agency_id=q.agency_id AND l.about=q.request_id AND l.what='paper.accepted'),'') FROM requests q WHERE q.agency_id=$1`, agency, t.Agency.Timezone)
		for _, x := range l {
			out[x.ID] = RequestState{x.Status, x.On}
		}
		return err
	})
}
