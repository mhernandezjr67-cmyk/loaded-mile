package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

// Access is the shared sign-in part. Tablets must work with no network, so
// crews keep a PIN here; this asks access whether the person may still chart,
// and hands on the record of whose charts they opened.
type Access struct {
	URL, Key string
	HTTP     *http.Client
}

func (a *Access) call(ctx context.Context, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	r, err := http.NewRequestWithContext(ctx, "POST", a.URL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+a.Key)
	res, err := a.HTTP.Do(r)
	if err != nil {
		return fmt.Errorf("access cannot be reached: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("access answered with status %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}

// standing is what access last said about someone. Ended is when they were removed.
type standing struct {
	may   bool
	ended time.Time
	asked time.Time
}

const askAgain = time.Minute

var noAnswer = problem{503, "no_answer", "The sign-in server does not answer. Try again in a minute."}

// standing asks access about someone, at most once a minute. If access does
// not answer, its last answer stands, because a crew with a patient aboard
// cannot wait for it. Someone it never let in stays out.
func (s *Server) standing(ctx context.Context, p *Person) (standing, error) {
	if s.Access == nil {
		return standing{may: true}, nil
	}
	now := s.Store.Now()
	s.mu.Lock()
	was, known := s.stand[p.UserID]
	s.mu.Unlock()
	if known && now.Sub(was.asked) < askAgain && !now.Before(was.asked) {
		return was, nil
	}
	want := "dispatch.step"
	if p.Role == "billing" {
		want = "bills.look"
	}
	var out struct {
		Allowed bool       `json:"allowed"`
		EndedAt *time.Time `json:"ended_at"`
	}
	err := s.Access.call(ctx, "/v1/may", map[string]string{"user_id": p.UserID, "permission": want, "agency_id": p.AgencyIDs[0]}, &out)
	if err != nil {
		last, ok, e := s.Store.lastStanding(p.UserID)
		if e != nil {
			return last, e
		}
		if !ok {
			log.Print(err)
			return last, noAnswer
		}
		return last, nil
	}
	got := standing{may: out.Allowed, asked: now}
	if out.EndedAt != nil {
		got.ended = *out.EndedAt
	}
	if p.Role == "billing" && got.ended.IsZero() {
		got.may = true // other programs read charts with these, and access does not know them
	}
	if !known || was.may != got.may || !was.ended.Equal(got.ended) {
		if err := s.Store.keepStanding(p.UserID, got); err != nil {
			return got, err
		}
	}
	s.mu.Lock()
	s.stand[p.UserID] = got
	s.mu.Unlock()
	return got, nil
}

func (s *Store) keepStanding(user string, g standing) error {
	ended := ""
	if !g.ended.IsZero() {
		ended = g.ended.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.Exec(`INSERT INTO standing VALUES (?,?,?) ON CONFLICT (user_id) DO UPDATE SET may=excluded.may, ended_at=excluded.ended_at`, user, g.may, ended)
	return err
}

// lastStanding is the last answer about someone. A person who was signed in
// before this server first asked access counts as let in.
func (s *Store) lastStanding(user string) (g standing, known bool, err error) {
	var ended string
	err = s.db.QueryRow(`SELECT may, ended_at FROM standing WHERE user_id=?`, user).Scan(&g.may, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRow(`SELECT count(*) > 0 FROM sessions WHERE user_id=? AND expires_at>?`, user, s.Now().UTC().Format(time.RFC3339)).Scan(&g.may)
		return g, g.may, err
	}
	if err == nil && ended != "" {
		g.ended, err = time.Parse(time.RFC3339Nano, ended)
	}
	return g, true, err
}

var looks = map[string]string{
	"tablet": "Opened the chart on a tablet", "chart": "Read the chart", "history": "Read the chart and its changes",
	"nemsis": "Took the chart's NEMSIS file", "nemsis_check": "Checked the chart's NEMSIS file",
}

// TellAccess hands on the looks access has not heard of yet, oldest first.
func (s *Server) TellAccess(ctx context.Context) error {
	if s.Access == nil {
		return nil
	}
	for range 500 {
		var id int64
		var at, user, agency, trip, what string
		err := s.Store.db.QueryRowContext(ctx, `SELECT id, at, user_id, agency_id, trip_id, what FROM reads WHERE id > coalesce((SELECT last_read FROM told), 0) ORDER BY id LIMIT 1`).Scan(&id, &at, &user, &agency, &trip, &what)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if w := looks[what]; w != "" {
			what = w
		}
		if t, err := time.Parse(time.RFC3339, at); err == nil && s.Store.Now().Sub(t) > 5*time.Minute {
			what += ", at " + t.UTC().Format("2006-01-02 15:04") + " UTC" // access writes down when it was told
		}
		var out struct{ Written bool }
		if err := s.Access.call(ctx, "/v1/seen", map[string]any{"user_id": user, "agency_id": agency, "trip_ids": []string{trip}, "changed": false, "what": what}, &out); err != nil {
			return err
		}
		if _, err := s.Store.db.ExecContext(ctx, `INSERT INTO told VALUES (1,?) ON CONFLICT (one) DO UPDATE SET last_read=excluded.last_read`, id); err != nil {
			return err
		}
	}
	return nil
}
