package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Program is another part that this one talks to, with that part's key.
type Program struct {
	Name, URL, Key string
	KeyName        string // the setting that holds the key, for the message when it is wrong
	HTTP           *http.Client
}

func (p *Program) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	r, err := http.NewRequestWithContext(ctx, method, p.URL+path, body)
	if err != nil {
		return err
	}
	if p.Key != "" {
		r.SetBasicAuth("crew", p.Key)
	}
	res, err := p.HTTP.Do(r)
	if err != nil {
		return fmt.Errorf("%s cannot be reached: %w", p.Name, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("%s cannot be reached: %w", p.Name, err)
	}
	switch {
	case res.StatusCode == 401:
		return fmt.Errorf("%s does not let this program in; %s must be the same in both", p.Name, p.KeyName)
	case res.StatusCode >= 500:
		return fmt.Errorf("%s has a problem: status %d", p.Name, res.StatusCode)
	case res.StatusCode >= 400:
		var e struct{ Code, Error string }
		if json.Unmarshal(b, &e) != nil || e.Code == "" {
			return fmt.Errorf("%s gave an answer that makes no sense: status %d", p.Name, res.StatusCode)
		}
		return &Refused{res.StatusCode, e.Code, e.Error}
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = b
		return nil
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// ---------- reports from the road ----------

// Care is where to go and whom to call after a needle stick. Phones keep it.
type Care struct {
	Clinic  string `json:"clinic"`
	Officer string `json:"officer"`
	Phone   string `json:"officer_phone"`
}

// What a phone can report, and which part looks into it.
var (
	toSafety    = []string{"injury", "sharps", "splash", "airborne", "illness", "near"}
	toIncidents = []string{"complaint", "patient", "device", "vehicle", "abuse", "property", "other", "praise"}
)

type reportBody struct {
	Part     string    `json:"part"` // safety or incidents
	Kind     string    `json:"kind"`
	Happened string    `json:"happened"`
	Where    string    `json:"where"`
	When     time.Time `json:"happened_at"`
	StaffID  string    `json:"staff_id"` // safety: to whom it happened, the reporter or somebody on the same shift
	Blood    bool      `json:"blood"`    // sharps: another person's blood was on it, or may have been
	Victim   string    `json:"victim"`   // abuse: child or adult
	Injured  bool      `json:"injured"`  // vehicle: it hurt or killed somebody
	Damaged  bool      `json:"damaged"`  // vehicle: damage, or a patient aboard
	Unnamed  bool      `json:"unnamed"`  // incidents: without the reporter's name
	ShiftID  string    `json:"shift_id"`
	TripID   string    `json:"trip_id"`
}

func (s *Server) reportsTo() []string {
	out := []string{}
	if s.Safety != nil {
		out = append(out, "safety")
	}
	if s.Incidents != nil {
		out = append(out, "incidents")
	}
	return out
}

// report keeps what somebody reported, in the words that the other part understands.
func (s *Server) report(ctx context.Context, tx pgx.Tx, v *view, p *Person, a *Action) error {
	b, err := read[reportBody](a.Body)
	if err != nil {
		return err
	}
	if !slices.Contains(s.reportsTo(), b.Part) {
		return no("nobody takes such reports here")
	}
	if b.Happened, b.Where = clip(b.Happened, 2000), clip(b.Where, 200); b.Happened == "" {
		return no("say in a few words what happened")
	}
	if b.When.IsZero() || b.When.After(a.At) {
		b.When = a.At
	}
	u := v.unit(b.ShiftID)
	if u != nil && !u.has(p.StaffID) {
		u = nil
	}
	facts, form := map[string]any{"kind": b.Kind, "at": b.When, "known_at": a.At}, map[string]any{"happened": b.Happened, "where": b.Where}
	out := map[string]any{"report_id": a.ActionID, "staff_id": p.StaffID, "facts": facts, "form": form}
	switch b.Part {
	case "safety":
		if !slices.Contains(toSafety, b.Kind) {
			return no("the report is not of a kind that is known")
		}
		if b.StaffID != "" && b.StaffID != p.StaffID {
			if u == nil || !u.has(b.StaffID) {
				return no("you can report for yourself and for your partner")
			}
			out["staff_id"] = b.StaffID
			form["notes"] = "Reported by " + p.Name + "."
		}
		facts["blood"] = b.Kind == "sharps" && b.Blood
		if b.Kind == "near" {
			facts["care"] = "none"
		}
		form["trip_id"] = b.TripID
	default:
		if !slices.Contains(toIncidents, b.Kind) || b.Kind == "abuse" && b.Victim != "child" && b.Victim != "adult" {
			return no("the report is not of a kind that is known")
		}
		out["unnamed"] = b.Unnamed
		if b.Unnamed { // nothing in the two parts leads from one to the other
			out["report_id"] = rand.Text()
		}
		switch b.Kind {
		case "abuse":
			facts["victim"], facts["suspected_at"] = b.Victim, b.When
		case "vehicle":
			facts["injured"], facts["damaged"] = b.Injured, b.Damaged
		case "complaint":
			facts["wants_answer"] = true
		}
		if !b.Unnamed { // the vehicle, the trip and the crew would tell who it was
			form["trip_id"] = b.TripID
			if u != nil {
				ids := []string{}
				for _, m := range u.Crew {
					ids = append(ids, m.StaffID)
				}
				form["vehicle_id"], form["staff_ids"] = u.VehicleID, ids
			}
			if b.Kind != "complaint" && b.Kind != "praise" {
				form["from"] = map[string]string{"role": "staff"}
			}
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO crew.reports (action_id, agency_id, staff_id, part, at, body) VALUES ($1,$2,$3,$4,$5,$6)`, a.ActionID, p.AgencyID, p.StaffID, b.Part, a.At, out)
	return err
}

// relayReports hands reports on. What the other part has is emptied here.
func (s *Server) relayReports(ctx context.Context, agency string) error {
	type one struct {
		id, staff, part string
		at              time.Time
		body            json.RawMessage
	}
	rows, err := s.DB.Query(ctx, `SELECT action_id::text, staff_id, part, at, body FROM crew.reports WHERE agency_id=$1 AND state='taken' ORDER BY at LIMIT 100`, agency)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x one, err error) {
		return x, r.Scan(&x.id, &x.staff, &x.part, &x.at, &x.body)
	})
	if err != nil {
		return err
	}
	var errs []error
	away := map[string]bool{}
	for _, x := range list {
		part := map[string]*Program{"safety": s.Safety, "incidents": s.Incidents}[x.part]
		if part == nil || away[x.part] {
			continue
		}
		state, detail := "sent", ""
		if err := part.call(ctx, "POST", "/api/v1/reports?agency_id="+url.QueryEscape(agency), x.body, nil); err != nil {
			r := refused(err)
			if r == nil {
				away[x.part] = true
				errs = append(errs, err)
				continue // it stays in line
			}
			if r.Status == 404 && s.Now().Sub(x.at) < 24*time.Hour {
				continue // a new agency or a new person; the other part hears of them soon
			}
			state, detail = "refused", strings.TrimSuffix(r.Message, ".")
		}
		if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if state == "refused" { // the desk hears that something is wrong, and not what was reported
				if err := s.item(ctx, tx, Item{AgencyID: agency, Kind: "not_accepted", Key: x.id, StaffID: x.staff, Message: fmt.Sprintf("A report by %s did not arrive in %s. Ask them to report it there.", s.name(agency, x.staff), x.part), Detail: map[string]any{"why": detail}}); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, `UPDATE crew.reports SET state=$2, detail=$3, body='{}' WHERE action_id::text=$1`, x.id, state, detail)
			return err
		}); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

// refreshCare asks every ten minutes where to go after a needle stick.
func (s *Server) refreshCare(ctx context.Context, agency string) error {
	if s.Safety == nil {
		return nil
	}
	now := s.Now()
	s.mu.Lock()
	v := s.agency(agency)
	asked := v.careAt
	s.mu.Unlock()
	if !asked.IsZero() && now.Sub(asked) < 10*time.Minute && !now.Before(asked) {
		return nil
	}
	var c Care
	if err := s.Safety.call(ctx, "GET", "/api/v1/care?agency_id="+url.QueryEscape(agency), nil, &c); err != nil {
		if refused(err) != nil { // it does not know this agency yet
			return nil
		}
		return err
	}
	s.mu.Lock()
	v.Care, v.careAt = c, now
	s.mu.Unlock()
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO crew.seen VALUES ($1,'care',$2,$3) ON CONFLICT (agency_id, what) DO UPDATE SET body=excluded.body, at=excluded.at`, agency, b, now)
	return err
}
