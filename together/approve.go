package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/parts"
	"loadedmile/app/world"
)

// scheduler is the person at the approvals part. The made-up season books a ride
// and drives it in one breath, so it stands in between: once dispatch has a
// booking, it asks the plan, and then the crew may go.
type scheduler struct {
	to    *httputil.ReverseProxy
	at    string // approvals
	w     *world.World
	front *front
	today func() string

	mu     sync.Mutex
	asked  map[string]*question // by trip
	tried  map[int]bool         // by the world's own number of a trip
	Seen   map[string]int       `json:"answers"`
	Booked int                  `json:"booked_with_a_plan_that_must_approve"`
}

type question struct {
	ID     string  `json:"request_id"`
	Status string  `json:"status"`
	Why    string  `json:"why"`
	On     string  `json:"asked_on"`
	Number string  `json:"number"`
	InBook bool    `json:"in_dispatch"`
	Rides  waiting `json:"series"`
	truth  *world.Truth
}

type waiting struct {
	Key     string   `json:"series_id"`
	Agency  string   `json:"agency_id"`
	Name    string   `json:"patient_name"`
	Payer   string   `json:"payer_id"`
	Trips   []string `json:"trip_ids"`
	From    string   `json:"from_date"`
	Closed  string   `json:"closed"`
	Missing []string `json:"missing"`
}

type desktop struct {
	Series []waiting         `json:"series"`
	Asks   []*question       `json:"requests"`
	Away   map[string]string `json:"dispatch_trouble"`
}

func newScheduler(dispatch, at string, f *front, today func() string) (*scheduler, error) {
	u, err := url.Parse(dispatch)
	if err != nil {
		return nil, err
	}
	s := &scheduler{to: httputil.NewSingleHostReverseProxy(u), at: at, w: f.w, front: f, today: today, asked: map[string]*question{}, tried: map[int]bool{}, Seen: map[string]int{}}
	s.to.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(502) }
	return s, nil
}

func (s *scheduler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/trips") {
		p := *s.to
		p.ModifyResponse = func(resp *http.Response) error {
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			resp.Body.Close()
			resp.Body = io.NopCloser(bytes.NewReader(raw))
			if resp.StatusCode < 500 { // booked now, or by a try whose answer was lost
				var last error
				err := again(r.Context(), func() error { last = s.desk(); return last })
				if err != nil {
					fmt.Println("the approval desk cannot go on:", last)
				}
				return err
			}
			return nil
		}
		p.ServeHTTP(w, r)
		return
	}
	s.to.ServeHTTP(w, r)
}

// desk looks at the list and asks about every ride that can be asked about.
func (s *scheduler) desk() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var d desktop
	if err := post(s.at+"/v1/look", nil, &d); err != nil {
		return err
	}
	for _, why := range d.Away {
		return errors.New(why)
	}
	for _, q := range d.Asks {
		if old := s.asked[q.Rides.Trips[0]]; old != nil && old.ID == q.ID {
			old.Status, old.Number, old.InBook = q.Status, q.Number, q.InBook
		} else if old == nil || q.ID > old.ID {
			q.truth = s.truth(&q.Rides)
			s.asked[q.Rides.Trips[0]] = q
			s.Seen[q.Status]++
		}
	}
	for i := range d.Series {
		x := &d.Series[i]
		t := s.truth(x)
		if t == nil {
			return fmt.Errorf("approvals lists a ride nobody booked: %+v", x)
		}
		if x.Closed != "" || s.tried[t.N] {
			continue
		}
		if t.PCSDay > t.Day { // the doctor signs later, and without the paper no plan is asked
			s.tried[t.N] = true
			s.Seen["no paper yet"]++
			continue
		}
		c := t.Covers[0]
		in := map[string]any{"by": "D. Clerk",
			"patient": map[string]any{"last_name": t.Person.Last, "first_name": t.Person.First, "birth_date": t.Person.Birth, "sex": t.Person.Sex, "member_id": c.Number, "diagnoses": []string{t.Dx}, "reason": "Cannot sit up or walk after the hospital stay", "moved_by_stretcher": true, "bed_confined": true,
				"certification": map[string]any{"document_id": "PCS-" + x.Trips[0], "signer_name": "Lola Oyelaran", "signed_on": t.PCSDay, "certifies_necessity": true}},
			"places": []any{end(t.From), end(t.To)}}
		var now struct {
			Series waiting `json:"series"`
		}
		if err := request("PUT", s.at+"/v1/series/"+x.Key, in, &now); err != nil {
			return err
		}
		if len(now.Series.Missing) > 0 {
			return fmt.Errorf("approvals still misses %s for %s", strings.Join(now.Series.Missing, ", "), x.Trips[0])
		}
		q := &question{}
		if err := post(s.at+"/v1/series/"+x.Key+"/ask", map[string]string{"by": "D. Clerk"}, q); err != nil {
			return err // the next look finds the question, if it went out
		}
		q.truth, s.tried[t.N], s.asked[x.Trips[0]] = t, true, q
		s.Seen[q.Status]++
	}
	return nil
}

// book makes two thirds of the planned rides that a plan has to approve go through
// dispatch. The made-up season leaves all of them to the crews.
func (s *scheduler) book() (n int) {
	for _, t := range s.w.Trips {
		if t.TripID != "" || t.Booked || t.Emergency || t.ALS || t.AuthNo == "" || t.Clash != 0 || len(t.Covers) == 0 || t.N%3 == 0 {
			continue
		}
		if p := s.front.payer(t.Agency, t.Covers[0].OA); p != nil && !public(p.OfficeAllyID) && p.AuthNonEmergency != nil && *p.AuthNonEmergency {
			t.Booked = true
			n++
		}
	}
	return n
}

// truth finds the ride of the made-up season behind a line of the list.
func (s *scheduler) truth(x *waiting) *world.Truth {
	for _, t := range s.w.Trips {
		if t.Booked && t.Agency == x.Agency && t.Day == x.From && t.Person.First+" "+t.Person.Last == x.Name && (t.TripID == "" || slices.Contains(x.Trips, t.TripID)) {
			return t
		}
	}
	return nil
}

// has says that approvals has already put this ride to this plan.
func (s *scheduler) has(trip, payer string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.asked[trip]
	return q != nil && q.Rides.Payer == payer && !slices.Contains([]string{"denied", "not_sent"}, q.Status)
}

// settle is the same person, days later: the plan's letter came, or the plan said
// on the phone whether it ever got the question.
func (s *scheduler) settle(p *payers, did map[string]int) (n int, err error) {
	if err := s.desk(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	today := s.today()
	for trip, q := range s.asked {
		if !(q.Status == "pending" && today >= later(q.On[:10], 4) || q.Status == "unsure") {
			continue
		}
		in := map[string]string{"by": "D. Clerk", "decision": "approved", "number": q.truth.AuthNo, "valid_from": q.truth.Day, "valid_to": q.truth.Day, "reason": "The plan's letter"}
		p.mu.Lock()
		got := p.approved[q.truth.N]
		p.mu.Unlock()
		if q.Status == "unsure" && !got {
			in = map[string]string{"by": "D. Clerk", "decision": "never_arrived", "reason": "They have nothing on file"}
		}
		was := q.Status
		if err := post(s.at+"/v1/requests/"+q.ID+"/decision", in, q); err != nil {
			return n, fmt.Errorf("trip %s: the plan's decision: %w", trip, err)
		}
		n++
		did["approvals: "+was+", then "+strings.ReplaceAll(q.Status, "_", " ")]++
	}
	return n, nil
}

func (r *Run) startApprovals(ctx context.Context, at string) error {
	bin, err := r.build(ctx, "approvals", "approvals", ".")
	if err != nil {
		return err
	}
	conf := map[string]any{"test": true, "dispatch_url": r.World.At.Dispatch, "coverage_url": r.Coverage, "app_setup": filepath.Join(r.Dir, "setup.json"), "every": "20s"}
	if err := write(filepath.Join(r.Dir, "approvals.json"), conf); err != nil {
		return err
	}
	r.start("approvals", []string{"LM_TEST=1", "APPROVALS_CLOCK_FILE=" + r.Clock}, bin, "serve", "-addr", at, "-data", filepath.Join(r.Dir, "approvals"), "-config", filepath.Join(r.Dir, "approvals.json"))
	if err := r.healthy(ctx, "approvals", "http://"+at+"/healthz"); err != nil {
		return err
	}
	if r.Schedule, err = newScheduler(r.World.At.Dispatch, "http://"+at, r.Front, func() string { return r.time().Format(time.DateOnly) }); err != nil {
		return err
	}
	r.Front.schedule, r.Dispatch = r.Schedule, r.World.At.Dispatch
	r.Schedule.Booked = r.Schedule.book()
	r.World.At.Dispatch, err = r.listen(r.Schedule)
	return err
}

// approvalsAgree holds what the plans, approvals and dispatch know about each ride
// against each other.
func (r *Run) approvalsAgree(ctx context.Context) (out reader, err error) {
	out.name = "Every approval a plan gave before a ride is in dispatch, once, and the plan was asked once"
	if err := again(ctx, r.Schedule.desk); err != nil {
		return out, err
	}
	c, err := pgx.Connect(ctx, r.DSN["app"])
	if err != nil {
		return out, err
	}
	defer c.Close(ctx)
	rows, err := c.Query(ctx, "SELECT auth_number, count(*) FROM dispatch.authorizations GROUP BY 1")
	if err != nil {
		return out, err
	}
	have := map[string]int{}
	for rows.Next() {
		var no string
		var n int
		if err := rows.Scan(&no, &n); err != nil {
			return out, err
		}
		have[no] = n
	}
	if rows.Err() != nil {
		return out, rows.Err()
	}
	yes := 0
	for trip, q := range r.Schedule.asked {
		switch {
		case q.Status == "approved" && (q.Number != q.truth.AuthNo || !q.InBook || have[q.Number] != 1):
			out.wrong = append(out.wrong, fmt.Sprintf("%s: the plan gave %s, approvals has %q, and dispatch has it %d times", trip, q.truth.AuthNo, q.Number, have[q.Number]))
		case slices.Contains([]string{"asking", "pending", "unsure", "needs_person"}, q.Status):
			out.wrong = append(out.wrong, fmt.Sprintf("%s: nobody finished the question (%s, %s)", trip, q.Status, q.Why))
		}
		if q.Status == "approved" {
			yes++
			delete(have, q.Number)
		}
	}
	for no := range have {
		out.wrong = append(out.wrong, "dispatch has the number "+no+", and no plan gave it")
	}
	for _, t := range r.World.Trips {
		p := (*parts.Payer)(nil)
		if t.Booked && len(t.Covers) > 0 {
			p = r.Front.payer(t.Agency, t.Covers[0].OA)
		}
		if p != nil && !public(p.OfficeAllyID) && p.AuthNonEmergency != nil && *p.AuthNonEmergency && !r.Schedule.tried[t.N] && r.Schedule.asked[t.TripID] == nil {
			out.wrong = append(out.wrong, t.TripID+": booked, and approvals never listed it")
		}
	}
	out.good = fmt.Sprintf("%d rides asked about, %d approved", len(r.Schedule.asked), yes)
	return out, nil
}
