package desk

import (
	"context"
	"slices"
	"strings"

	"loadedmile/accidents/internal/pays"
)

// Words for people.
var StateWords = map[string]string{"ask": "Waiting for an answer", "comp": "Workers' compensation", "no_fault": "The car's own insurance", "liability": "Claim against the other side", "choice": "Choose who to bill",
	"health": "The patient's own coverage", "patient": "The patient", "person": "Needs a person", "done": "Finished", "none": "Nobody else has to pay"}

// Line is one accident in a list.
type Line struct {
	CaseID, Patient, On, Kind, State, Say string
	Open                                  int64
	Trip                                  string
}

type lineRow struct {
	CaseID, HappenedOn, State string
	Facts                     []byte
	Open                      int64
	TripID, Patient, TState   string
	Plan                      []byte
}

// Lines lists accidents. where is SQL of this package, never of a caller.
func (t *Tx) lines(where string, args ...any) ([]Line, error) {
	rows, err := rowsOf[lineRow](t, `SELECT c.case_id, c.happened_on, c.state, c.facts, c.open_cents, x.trip_id, x.patient, x.state, x.plan
		FROM (SELECT * FROM cases c WHERE agency_id=$1 AND EXISTS (SELECT 1 FROM trips y WHERE y.agency_id=c.agency_id AND y.case_id=c.case_id) `+where+`) c
		JOIN trips x ON x.agency_id=c.agency_id AND x.case_id=c.case_id ORDER BY c.happened_on DESC, c.case_id, x.service_date, x.trip_id`, append([]any{t.Agency.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	out := []Line{}
	for _, r := range rows {
		n := len(out) - 1
		if n < 0 || out[n].CaseID != r.CaseID {
			a := pays.Accident{}
			if err := unjson(r.Facts, &a); err != nil {
				return nil, err
			}
			out = append(out, Line{CaseID: r.CaseID, Patient: r.Patient, On: a.Date, Kind: a.Kind, State: r.State, Open: r.Open, Trip: r.TripID})
			n++
		}
		if r.TState == r.State && out[n].Say == "" {
			p := pays.Plan{}
			if err := unjson(r.Plan, &p); err != nil {
				return nil, err
			}
			out[n].Say = p.Say
		}
	}
	return out, nil
}

// LienLine is a lien that waits for somebody.
type LienLine struct {
	Lien
	Patient, On, By, Why string
}

// Soon is a day that comes near.
type Soon struct {
	Line
	What, By string
	Late     bool
}

// OfferLine is an offer that waits.
type OfferLine struct {
	Offer
	Patient string
}

// Home is what there is to do at one agency.
type Home struct {
	Counts                               map[string]int
	Open                                 map[string]int64
	Choose, Person, Call                 []Line
	Sign, Send, Tell, End, EndSent, Halt []LienLine
	Offers                               []OfferLine
	Agreed                               []OfferLine
	Late, Soon                           []Soon
	Standing                             int
	Todo                                 int
}

// Home reads the list of work.
func (s *Service) Home(ctx context.Context, w *Who, agency string) (*Home, error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	h := &Home{Counts: map[string]int{}, Open: map[string]int64{}}
	return h, s.In(ctx, agency, func(t *Tx) error {
		type count struct {
			State string
			N     int
			Open  int64
		}
		l, err := rowsOf[count](t, "SELECT state, count(*)::int, sum(open_cents)::bigint FROM cases c WHERE agency_id=$1 AND EXISTS (SELECT 1 FROM trips y WHERE y.agency_id=c.agency_id AND y.case_id=c.case_id) GROUP BY 1", agency)
		if err != nil {
			return err
		}
		for _, x := range l {
			h.Counts[x.State], h.Open[x.State] = x.N, x.Open
		}
		if h.Choose, err = t.lines("AND state='choice'"); err != nil {
			return err
		}
		if h.Person, err = t.lines("AND state='person'"); err != nil {
			return err
		}
		if h.Call, err = t.lines("AND state='ask' AND asked_on <= $2::date", pays.AddDays(t.Today, -AskAgain[len(AskAgain)-1])); err != nil {
			return err
		}
		type lienRow struct {
			LienID string
			On     string
			Now    []byte
		}
		rows, err := rowsOf[lienRow](t, "SELECT l.lien_id, c.happened_on, c.lien FROM liens l JOIN cases c USING (agency_id, case_id) WHERE l.agency_id=$1 AND l.ended_on IS NULL AND l.dropped_at IS NULL ORDER BY l.made_at, l.lien_id", agency)
		if err != nil {
			return err
		}
		liens, err := rowsOf[Lien](t, "SELECT "+lienColumns+" FROM liens WHERE agency_id=$1 AND ended_on IS NULL AND dropped_at IS NULL ORDER BY made_at, lien_id", agency)
		if err != nil {
			return err
		}
		for i, x := range liens {
			var n Notice
			now := LienNow{}
			if err := unjson(x.Notice, &n); err != nil {
				return err
			}
			if err := unjson(rows[i].Now, &now); err != nil {
				return err
			}
			v := LienLine{Lien: x, Patient: n.Patient, On: n.AccidentDate, Why: now.EndWhy}
			switch {
			case x.SignedOn == "":
				h.Sign = append(h.Sign, v)
			case x.FiledOn == "" && now.EndWhy != "":
				h.Halt = append(h.Halt, v)
			case x.FiledOn == "":
				h.Send = append(h.Send, v)
			default:
				h.Standing++
				if x.EndSignedOn != "" {
					v.Why = x.EndWhy
					h.EndSent = append(h.EndSent, v)
				} else if now.EndWhy != "" {
					h.End = append(h.End, v)
				} else if x.PatientTold == "" {
					v.By = x.PatientBy()
					h.Tell = append(h.Tell, v)
				}
			}
		}
		offers, err := rowsOf[Offer](t, "SELECT "+offerColumns+" FROM offers WHERE agency_id=$1 AND refused_at IS NULL AND paid_on IS NULL ORDER BY made_at", agency)
		if err != nil {
			return err
		}
		for _, o := range offers {
			x := OfferLine{Offer: o}
			if _, err := t.one("SELECT patient FROM trips WHERE agency_id=$1 AND case_id=$2 ORDER BY service_date LIMIT 1", []any{agency, o.CaseID}, &x.Patient); err != nil {
				return err
			}
			if o.State == "waiting" {
				h.Offers = append(h.Offers, x)
			} else {
				h.Agreed = append(h.Agreed, x)
			}
		}
		type planRow struct {
			CaseID, Patient, On, State string
			Plan                       []byte
			Open                       int64
		}
		plans, err := rowsOf[planRow](t, "SELECT x.case_id, x.patient, c.happened_on, x.state, x.plan, c.open_cents FROM trips x JOIN cases c USING (agency_id, case_id) WHERE x.agency_id=$1 AND x.state NOT IN ('done','none') ORDER BY x.service_date, x.trip_id", agency)
		if err != nil {
			return err
		}
		for _, x := range plans {
			p := pays.Plan{}
			if err := unjson(x.Plan, &p); err != nil {
				return err
			}
			for _, d := range p.Clock {
				v := Soon{Line: Line{CaseID: x.CaseID, Patient: x.Patient, On: x.On, State: x.State, Open: x.Open}, What: d.What, By: d.By, Late: d.By < t.Today}
				switch {
				case v.Late && (x.State == "comp" || x.State == "no_fault"):
					h.Late = append(h.Late, v)
				case !v.Late && d.By <= pays.AddDays(t.Today, 30) && !strings.Contains(d.What, "has to pay"):
					h.Soon = append(h.Soon, v)
				}
			}
		}
		byDay := func(a, b Soon) int { return strings.Compare(a.By, b.By) }
		slices.SortStableFunc(h.Late, byDay)
		slices.SortStableFunc(h.Soon, byDay)
		h.Todo = len(h.Choose) + len(h.Person) + len(h.Call) + len(h.Sign) + len(h.Send) + len(h.Tell) + len(h.End) + len(h.EndSent) + len(h.Halt) + len(h.Offers) + len(h.Late)
		return nil
	})
}

// Cases lists the accidents of an agency. state is one of the states, "open" or "all".
func (s *Service) Cases(ctx context.Context, w *Who, agency, state, q string) (out []Line, err error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		q = strings.TrimSpace(q)
		if len(q) > 100 {
			q = q[:100]
		}
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.ToValidUTF8(q, "")) + "%"
		out, err = t.lines(`AND ($2='all' OR $2='open' AND state NOT IN ('done','none') OR state=$2) AND ($3='%%' OR EXISTS (SELECT 1 FROM trips z WHERE z.agency_id=c.agency_id AND z.case_id=c.case_id AND (z.patient ILIKE $3 OR z.trip_id ILIKE $3)))
			ORDER BY happened_on DESC, case_id LIMIT 300`, state, like)
		return
	})
	return
}

// TripView is one trip with what was decided.
type TripView struct {
	TripID string
	Trip   Trip
	Plan   pays.Plan
	Hint   pays.Hint
}

// Said is one answer of a person.
type Said struct{ Field, Value, Why, By, On string }

// Sent is one letter.
type Sent struct {
	ID, Kind string
	Stage    int
	To, On   string
}

// Did is one line of the log.
type Did struct{ At, Who, What string }

// CaseView is everything about one accident.
type CaseView struct {
	CaseID, State, AskedOn string
	Facts                  pays.Accident
	Now                    LienNow
	Open                   int64
	Trips                  []TripView
	Questions              []pays.Question
	Liens                  []Lien
	Offers                 []Offer
	Letters                []Sent
	Said                   []Said
	Log                    []Did
	WaitUntil              string
	Same                   []Line // other accidents of the same patient
}

// Case reads one accident, and writes down who looked.
func (s *Service) Case(ctx context.Context, w *Who, agency, cid string) (*CaseView, error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	v := &CaseView{CaseID: cid}
	return v, s.In(ctx, agency, func(t *Tx) error {
		var facts, lien []byte
		var patient string
		ok, err := t.one("SELECT patient_id, state, coalesce(asked_on::text,''), facts, lien, open_cents FROM cases WHERE agency_id=$1 AND case_id=$2", []any{agency, cid}, &patient, &v.State, &v.AskedOn, &facts, &lien, &v.Open)
		if err != nil || !ok {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		if err := unjson(facts, &v.Facts); err != nil {
			return err
		}
		if err := unjson(lien, &v.Now); err != nil {
			return err
		}
		type row struct {
			ID         string
			Body, Plan []byte
		}
		rows, err := rowsOf[row](t, "SELECT trip_id, body, plan FROM trips WHERE agency_id=$1 AND case_id=$2 ORDER BY service_date, trip_id", agency, cid)
		if err != nil {
			return err
		}
		about := []string{cid}
		for _, r := range rows {
			x := TripView{TripID: r.ID}
			if err := unjson(r.Body, &x.Trip); err != nil {
				return err
			}
			if err := unjson(r.Plan, &x.Plan); err != nil {
				return err
			}
			x.Hint = pays.Screen(x.Trip.Clues)
			v.Trips = append(v.Trips, x)
			for _, q := range x.Plan.Questions {
				if !slices.Contains(v.Questions, q) {
					v.Questions = append(v.Questions, q)
				}
			}
			if x.Plan.State == "ask" {
				v.WaitUntil = pays.WaitUntil(&x.Trip.Bill, v.AskedOn, t.Today)
			}
			about = append(about, "trip:"+r.ID)
		}
		for _, f := range v.Now.View.Ask {
			q := pays.Question{Field: f, Text: pays.Texts[f]}
			if !slices.Contains(v.Questions, q) {
				v.Questions = append(v.Questions, q)
			}
		}
		if v.Liens, err = rowsOf[Lien](t, "SELECT "+lienColumns+" FROM liens WHERE agency_id=$1 AND case_id=$2 ORDER BY made_at DESC, lien_id", agency, cid); err != nil {
			return err
		}
		if v.Offers, err = rowsOf[Offer](t, "SELECT "+offerColumns+" FROM offers WHERE agency_id=$1 AND case_id=$2 ORDER BY offers.made_at DESC", agency, cid); err != nil {
			return err
		}
		if v.Letters, err = rowsOf[Sent](t, "SELECT letter_id, kind, stage, to_name, on_date::text FROM letters WHERE agency_id=$1 AND case_id=$2 ORDER BY on_date DESC, letter_id", agency, cid); err != nil {
			return err
		}
		if v.Said, err = rowsOf[Said](t, "SELECT field, value::text, why, by_whom, (at AT TIME ZONE $3)::date::text FROM answers WHERE agency_id=$1 AND about = ANY($2) ORDER BY at DESC, field", agency, about, t.Agency.Timezone); err != nil {
			return err
		}
		for _, l := range v.Liens {
			about = append(about, l.ID)
		}
		if v.Log, err = rowsOf[Did](t, "SELECT to_char(at AT TIME ZONE $3,'Mon FMDD, YYYY HH24:MI'), who, what FROM log WHERE agency_id=$1 AND about = ANY($2) AND what<>'opened an accident' ORDER BY seq DESC LIMIT 100", agency, about, t.Agency.Timezone); err != nil {
			return err
		}
		if v.Same, err = t.lines("AND patient_id=$2 AND case_id<>$3", patient, cid); err != nil {
			return err
		}
		return t.log(w.Name, "opened an accident", cid, nil)
	})
}

// CaseOf finds the accident of a trip. It is empty when the trip has none.
func (s *Service) CaseOf(ctx context.Context, w *Who, agency, trip string) (cid string, err error) {
	if err := w.can(agency, Look); err != nil {
		return "", err
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		ok, err := t.one("SELECT coalesce(case_id,'') FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{agency, trip}, &cid)
		if err == nil && !ok {
			err = ErrNotFound
		}
		return err
	})
	return
}

// Paper is a lien with what goes on its papers.
type Paper struct {
	Lien
	Notice Notice
	Agency *Agency
	Told   bool // on the form the patient signed
}

// LienPaper reads a lien for printing.
func (s *Service) LienPaper(ctx context.Context, w *Who, agency, lid string) (*Paper, error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	p := &Paper{}
	return p, s.In(ctx, agency, func(t *Tx) error {
		l, err := rowsOf[Lien](t, "SELECT "+lienColumns+" FROM liens WHERE agency_id=$1 AND lien_id=$2", agency, lid)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		p.Lien, p.Agency, p.Told = l[0], t.Agency, l[0].ToldHow == "signed form"
		return unjson(l[0].Notice, &p.Notice)
	})
}

// LogLine is one line of who did what.
type LogLine struct{ At, Who, What, About string }

// Log reads the newest lines. Only people who approve may see it.
func (s *Service) Log(ctx context.Context, w *Who, agency string) (out []LogLine, err error) {
	if err := w.can(agency, Approve); err != nil {
		return nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = rowsOf[LogLine](t, "SELECT to_char(at AT TIME ZONE $2,'Mon FMDD, YYYY HH24:MI'), who, what, about FROM log WHERE agency_id=$1 ORDER BY seq DESC LIMIT 300", agency, t.Agency.Timezone)
		return
	})
	return
}

// OneAgency is a line of the page over all agencies.
type OneAgency struct {
	Agency *Agency
	Home   *Home
}

// All lists the agencies this person may look at, the one with the most to do first.
func (s *Service) All(ctx context.Context, w *Who) ([]OneAgency, error) {
	l, err := s.Agencies(ctx)
	if err != nil {
		return nil, err
	}
	out := []OneAgency{}
	for _, a := range l {
		if !w.Can(a.ID, Look) {
			continue
		}
		h, err := s.Home(ctx, w, a.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, OneAgency{a, h})
	}
	slices.SortStableFunc(out, func(a, b OneAgency) int { return b.Home.Todo - a.Home.Todo })
	return out, nil
}
