package flow

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Task is one thing waiting for a person.
type Task struct {
	ID, TripID, Stage, Reason, Detail string
	Since                             time.Time
	TakenBy, TakenName                string
	Patient                           string
	ServiceDate                       time.Time
	ActBy                             *time.Time // after this day it is too late
	Soon                              bool       // that day is within 30 days, and has not passed
	Aside                             *time.Time // put aside until this day
	Note                              string     // the newest note on the trip, or how it starts
}

// soonDays is how close to its last day a trip moves to the top of the list. Once
// the day has passed it goes back to its place: what can still be saved comes first.
const soonDays = 30

const taskColumns = `k.task_id, k.trip_id, k.stage, k.reason, k.detail, k.opened_at, coalesce(k.taken_by,''), coalesce(u.name,''), t.patient_name, t.date_of_service, k.act_by, coalesce(k.act_by BETWEEN $2::date AND $3::date, false),
	CASE WHEN k.aside_until > $2::date THEN k.aside_until END,
	coalesce((SELECT CASE WHEN length(l.detail->>'words') > 240 THEN left(l.detail->>'words', 240) || '...' ELSE l.detail->>'words' END FROM audit_log l WHERE l.agency_id=k.agency_id AND l.trip_id=k.trip_id AND l.action='note.added' ORDER BY l.audit_id DESC LIMIT 1), '')
	FROM tasks k JOIN trips t USING (agency_id, trip_id) LEFT JOIN users u ON u.user_id = k.taken_by WHERE k.agency_id=$1 AND k.closed_at IS NULL`

const taskOrder = "CASE WHEN k.act_by BETWEEN $2::date AND $3::date THEN k.act_by END NULLS LAST, k.opened_at, k.task_id"

func (t *Tx) openTask(trip string) (*Task, error) {
	rows, err := t.Query(t.ctx, "SELECT "+taskColumns+" AND k.trip_id=$4", t.Agency.ID, t.Today, t.Today.AddDate(0, 0, soonDays), trip)
	if err != nil {
		return nil, err
	}
	k, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[Task])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &k, err
}

func (t *Tx) closeTask(k *Task, by, action, note string) error {
	return t.exec("UPDATE tasks SET closed_at=$2, closed_by=$3, action=$4, note=$5 WHERE task_id=$1", k.ID, t.Now, by, action, note)
}

// Role checks. Each role can do everything the one before it can, except that
// a reviewer works only on charts.
func (u User) CanWork(stage string) bool {
	return oneOf(u.Role, "biller", "manager") || u.Role == "reviewer" && oneOf(stage, Received, QA, Coding)
}

// Reasons says, for each reason a person is needed, what they can do about it.
var Reasons = map[string]struct {
	Title   string
	Actions []string
}{
	"check_outcome":        {"Check how the trip ended", []string{"level", "close"}},
	"possible_duplicate":   {"Possible duplicate trip", []string{"separate", "close_duplicate"}},
	"missing_facts":        {"The chart is missing facts", []string{"facts", "close"}},
	"miles_disagree":       {"Which miles count?", []string{"miles", "close"}},
	"missing_paper":        {"A paper never came", []string{"paper", "retry", "close"}},
	"authorization_denied": {"Authorization refused", []string{"authorization", "lacked", "close"}},
	"authorization_slow":   {"Authorization is slow", []string{"authorization", "lacked", "retry", "close"}},
	"payer_order":          {"Which insurance pays first?", []string{"first_payer", "close"}},
	"check_level":          {"Choose the level of service", []string{"level", "close"}},
	"no_price":             {"The agency has no price", []string{"retry", "close"}},
	"already_billed":       {"This payer already has a claim", []string{"to_patient", "close"}},
	"too_late_to_file":     {"Too late to file", []string{"file_anyway", "retry", "close"}},
	"claim_rejected":       {"The claim was refused", []string{"insurance", "resend", "close"}},
	"payer_silent":         {"The payer has not answered", []string{"wait", "enter_answer", "close"}},
	"forwarded_silent":     {"A forwarded claim was never answered", []string{"wait", "enter_answer", "bill_it", "close"}},
	"answer_unclear":       {"The payer's answer is unclear", []string{"enter_answer", "wait", "close"}},
	"denied":               {"The claim was denied", []string{"appeal", "correct", "to_patient", "close"}},
	"unexpected_answer":    {"An answer nobody expected", []string{"use_answer", "dismiss", "close"}},
	"chart_changed":        {"The chart changed after billing", []string{"correct", "dismiss", "close"}},
	"service_refused":      {"A service refused the request", []string{"retry", "insurance", "close"}},
	"kept_failing":         {"This step kept failing", []string{"retry", "close"}},
}

// Form is what a person typed.
type Form map[string]string

func (f Form) miles() (int64, error) {
	n, ok := tenths(json.Number(strings.TrimSpace(f["miles"])))
	if !ok || n == 0 || n > 50000 {
		return 0, bad("need_miles", "Enter the miles with the patient on board, such as 9.4.")
	}
	return n, nil
}

func (f Form) words() (string, error) {
	w := strings.TrimSpace(f["words"])
	if w == "" || len(w) > 8000 {
		return "", bad("need_words", "Write a short reason. It goes in the record.")
	}
	return w, nil
}

var money = regexp.MustCompile(`^\$?\s*(\d{1,3}(?:,\d{3})+|\d{1,9})(?:\.(\d{1,2}))?$`)

// ParseCents reads an amount such as 25, 25.5 or $1,234.56. A comma only counts
// between groups of three, so 25,50 is refused and not read as 2550.
func ParseCents(s string) (int64, bool) {
	if s = strings.TrimSpace(s); s == "" {
		return 0, true
	}
	m := money.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", "")+(m[2] + "00")[:2], 10, 64)
	return n, err == nil
}

// Act carries out what a person decided about a waiting trip, and puts the
// trip back to work.
func (s *Service) Act(ctx context.Context, agencyID, trip string, who User, action string, f Form) error {
	defer s.rest.end(agencyID)
	return s.In(ctx, agencyID, func(t *Tx) error {
		tr, err := t.Trip(trip)
		if err != nil {
			return err
		}
		k, err := t.openTask(trip)
		if err != nil {
			return err
		}
		if k == nil {
			return conflict("nothing_waiting", "Someone already took care of this.")
		}
		if f["task"] != "" && f["task"] != k.ID {
			return conflict("task_changed", "This trip changed while you had it open. Look again.")
		}
		if !who.CanWork(k.Stage) {
			return forbidden("wrong_role", "Your role cannot do this.")
		}
		if !slices.Contains(Reasons[k.Reason].Actions, action) {
			return conflict("wrong_action", "That does not fit this trip.")
		}
		n, note, err := t.act(tr, k, who, action, f)
		if err != nil {
			return err
		}
		if err := t.closeTask(k, who.ID, action, note); err != nil {
			return err
		}
		if err := t.audit(trip, who.ID, "person."+action, map[string]any{"reason": k.Reason, "note": note}); err != nil {
			return err
		}
		return t.move(tr, n, who.ID)
	})
}

func (t *Tx) act(tr *Trip, k *Task, who User, action string, f Form) (Next, string, error) {
	st, here := &tr.State, Next{} // stay at this stage and look again now
	fail := func(err error) (Next, string, error) { return Next{}, "", err }
	if k.Reason == "unexpected_answer" && action != "use_answer" {
		st.Second = nil // the first answer stands
	}
	switch action {
	case "retry":
		if tr.Stage == QA { // ask for the papers again
			st.AskedPapers, st.AskedOn = nil, ""
		}
		st.AuthAskedOn = ""
		return here, "", nil

	case "separate":
		return here, "separate trips", tr.fix("core_separate_trip", true)

	case "facts":
		c := &tr.Chart
		if v := f["emergency"]; v != "" {
			var call map[string]any
			json.Unmarshal(orEmpty(tr.Raw["call"]), &call)
			call["immediate_response"] = v == "yes"
			if err := tr.fix("call", call); err != nil {
				return fail(err)
			}
		}
		for _, p := range []struct {
			field, key string
			at         *Place
		}{{"from", "origin", &c.Origin}, {"to", "destination", &c.Destination}} {
			if v := f[p.field]; v != "" {
				if placeLetter[v] == "" {
					return fail(bad("bad_value", "Choose the kind of place."))
				}
				var place map[string]any
				json.Unmarshal(orEmpty(tr.Raw[p.key]), &place)
				place["kind"] = v
				if err := tr.fix(p.key, place); err != nil {
					return fail(err)
				}
			}
		}
		if v := strings.TrimSpace(f["words"]); v != "" {
			var m map[string]any
			json.Unmarshal(orEmpty(tr.Raw["necessity"]), &m)
			m["why_other_transport_unsafe"] = v
			if err := tr.fix("necessity", m); err != nil {
				return fail(err)
			}
		}
		if f["miles"] != "" {
			return t.setMiles(tr, f, Next{Stage: QA})
		}
		return Next{Stage: QA}, "facts added", nil

	case "miles":
		if tr.Stage == Coding { // the question was how far Medicare pays
			if err := tr.fix("core_nearest_ok", true); err != nil {
				return fail(err)
			}
		}
		return t.setMiles(tr, f, here)

	case "level":
		v := f["level"]
		if codeWords[v][0] == "" || v == "A0425" {
			return fail(bad("need_level", "Choose the level."))
		}
		if err := tr.fix("core_level", v); err != nil {
			return fail(err)
		}
		return here, v, tr.fix("core_outcome_ok", true)

	case "file_anyway":
		w, err := f.words()
		if err != nil {
			return fail(err)
		}
		return here, w, tr.fix("core_file_anyway", true)

	case "paper":
		w, err := f.words()
		if err != nil {
			return fail(err)
		}
		done := false
		for _, p := range []string{"signature", "pcs"} {
			if f[p] != "" {
				done = true
				if err := tr.fix("core_"+p+"_on_file", true); err != nil {
					return fail(err)
				}
			}
		}
		if !done {
			return fail(bad("need_paper", "Tick the paper you have."))
		}
		return here, w, nil

	case "lacked":
		if !tr.Chart.moveOnTexasPlan(tr.payer()) {
			return fail(bad("not_a_move", "This is only for a Texas Medicaid patient in a health plan who was moved from one hospital to another."))
		}
		w := strings.TrimSpace(f["lacked"])
		if w == "" || len(w) > 100 {
			return fail(bad("need_words", "Say which care the first hospital lacked, such as cardiac surgery."))
		}
		if err := tr.fix("service_first_hospital_lacked", w); err != nil {
			return fail(err)
		}
		return Next{Stage: InsuranceReview}, "the first hospital lacked " + w, nil

	case "authorization":
		num := strings.TrimSpace(f["number"])
		p := tr.payer()
		if num == "" || len(num) > 50 || p == nil {
			return fail(bad("need_number", "Enter the authorization number."))
		}
		return here, num, tr.fix("authorizations", append(slices.Clone(tr.Chart.Authorizations), Auth{Kind: p.Kind, Number: num, Decision: "approved"}))

	case "first_payer":
		i, err := strconv.Atoi(f["first"])
		list := slices.Clone(tr.Chart.Payers)
		if err != nil || i < 0 || i >= len(list) {
			return fail(bad("need_payer", "Choose which insurance pays first."))
		}
		first := list[i]
		list = append([]Payer{first}, slices.Delete(list, i, i+1)...)
		st.KnownPayers = len(list)
		return here, first.Name + " pays first", tr.fix("payers", list)

	case "insurance", "resend":
		if action == "insurance" {
			p := Payer{Kind: f["kind"], Name: strings.TrimSpace(f["name"]), MemberID: strings.TrimSpace(f["member"])}
			if !oneOf(p.Kind, payerKinds...) || p.Name == "" || p.MemberID == "" || len(p.Name) > 100 || len(p.MemberID) > 40 {
				return fail(bad("need_payer", "Enter the kind, name and member number."))
			}
			list := slices.Clone(tr.Chart.Payers)
			if st.Payer < len(list) {
				list[st.Payer] = p
			} else {
				list = append(list, p)
			}
			st.KnownPayers = len(list)
			if err := tr.fix("payers", list); err != nil {
				return fail(err)
			}
			return Next{Stage: InsuranceReview}, p.Name, nil
		}
		// The refused claim never counted, so a new one is safe.
		return Next{Stage: Coding}, "", nil

	case "wait":
		st.WaitUntil = t.Today.AddDate(0, 0, 14).Format(time.DateOnly)
		return Next{At: t.Now.Add(time.Minute)}, "waiting until " + st.WaitUntil, nil

	case "bill_it":
		// The next payer never got it. The forwarded claim never counted, so our own
		// is the first one that payer sees.
		if err := t.exec("UPDATE claims SET status='rejected' WHERE agency_id=$1 AND claim_id=$2 AND forwarded_from<>'' AND status='sent'", t.Agency.ID, st.ClaimID); err != nil {
			return fail(err)
		}
		st.Forwarded, st.ForwardedTo = "", ""
		return Next{Stage: Filing}, "", nil

	case "enter_answer":
		a := &ClaimAnswer{MessageID: "person", AgencyID: t.Agency.ID, ClaimID: st.ClaimID, AnsweredOn: t.Today.Format(time.DateOnly), Result: "paid", Forwarded: f["forwarded"] != ""}
		for _, x := range []struct {
			name string
			to   *int64
		}{{"paid", &a.Paid}, {"adjustment", &a.Adjustment}, {"deductible", &a.Deductible}, {"coinsurance", &a.Coinsurance}, {"copay", &a.Copay}} {
			v, ok := ParseCents(f[x.name])
			if !ok {
				return fail(bad("bad_amount", "Enter amounts such as 25.00."))
			}
			*x.to = v
		}
		n, err := t.applyAnswer(tr, a)
		if err == nil && n.Stuck != "" {
			err = bad("bad_amount", "%s", n.Detail)
		}
		return n, "paid " + Dollars(a.Paid), err

	case "appeal":
		w, err := f.words()
		if err != nil {
			return fail(err)
		}
		st.Appeals++
		st.LostSeen = 0
		st.AppealWords, st.AppealReady = w, true
		return Next{Stage: Transmission}, w, nil

	case "correct":
		w, err := f.words()
		if err != nil {
			return fail(err)
		}
		if err := t.canReplace(tr); err != nil {
			return fail(err)
		}
		if v := f["level"]; v != "" {
			if codeWords[v][0] == "" || v == "A0425" {
				return fail(bad("need_level", "Choose the level."))
			}
			if err := tr.fix("core_level", v); err != nil {
				return fail(err)
			}
		}
		st.Replaces = st.ClaimID
		if f["miles"] != "" {
			return t.setMiles(tr, f, Next{Stage: Coding})
		}
		return Next{Stage: Coding}, w, nil

	case "to_patient":
		w, err := f.words()
		if err != nil {
			return fail(err)
		}
		st.BalanceSent, st.Balance = false, nil
		return Next{Stage: Invoicing}, w, nil

	case "use_answer":
		n, err := t.useSecond(tr)
		return n, "", err

	case "dismiss":
		w, err := f.words()
		if err != nil {
			return fail(err)
		}
		if tr.Stage == Finished {
			return Next{Finish: tr.Outcome}, w, nil
		}
		// If the payer still has the old claim, bring this back after the answer.
		if c, err := t.claim(tr, st.ClaimID); k.Reason == "chart_changed" && err == nil && oneOf(c.Status, "ready", "sent", "appealed") {
			st.CheckChart = true
		}
		return here, w, nil

	case "close", "close_duplicate":
		w, err := f.words()
		if err != nil {
			return fail(err)
		}
		if action == "close_duplicate" {
			return Next{Finish: "duplicate"}, w, nil
		}
		// Closing gives up money, so it takes a manager.
		if who.Role != "manager" {
			return fail(forbidden("need_manager", "Only a manager can close a trip without billing it."))
		}
		return Next{Finish: "closed_by_manager"}, w, nil
	}
	return fail(bad("bad_value", "Unknown action."))
}

func orEmpty(j json.RawMessage) json.RawMessage {
	if len(j) == 0 || string(j) == "null" {
		return json.RawMessage("{}")
	}
	return j
}

func (t *Tx) setMiles(tr *Trip, f Form, n Next) (Next, string, error) {
	m, err := f.miles()
	if err != nil {
		return Next{}, "", err
	}
	if err := tr.fix("mileage", map[string]any{"charted_miles": json.Number(miles(m))}); err != nil {
		return Next{}, "", err
	}
	return n, miles(m) + " miles", tr.fix("core_miles_ok", true)
}

// canReplace allows a corrected claim only after the payer has answered the
// first one, so two can never be open together.
func (t *Tx) canReplace(tr *Trip) error {
	c, err := t.claim(tr, tr.State.ClaimID)
	if err != nil {
		return err
	}
	if !oneOf(c.Status, "paid", "denied") {
		return conflict("still_open", "The payer has not answered claim %s yet. Keep it, and correct it after the answer.", c.ID)
	}
	if c.Payer.Kind == Medicare {
		// Medicare does not take replacement claims; the fix is an appeal or a
		// reopening with the contractor. Medicare Claims Processing Manual, ch. 34.
		return conflict("medicare_no_replacement", "Medicare does not take a corrected claim after an answer. Appeal it, or ask Medicare to reopen it.")
	}
	return nil
}

// Take puts a person's name on a task, or takes it off, so two people do not
// work on the same thing.
func (s *Service) Take(ctx context.Context, agencyID, trip string, who User, take bool) error {
	return s.In(ctx, agencyID, func(t *Tx) error {
		if _, err := t.Trip(trip); err != nil {
			return err
		}
		k, err := t.openTask(trip)
		if err != nil {
			return err
		}
		if k == nil {
			return conflict("nothing_waiting", "Someone already took care of this.")
		}
		if !who.CanWork(k.Stage) {
			return forbidden("wrong_role", "Your role cannot do this.")
		}
		var by *string
		if take {
			if k.TakenBy != "" && k.TakenBy != who.ID && who.Role != "manager" {
				return conflict("taken", "%s is working on this.", k.TakenName)
			}
			by = &who.ID
		} else if k.TakenBy != who.ID && who.Role != "manager" {
			return forbidden("not_yours", "This is not yours to give back.")
		}
		if err := t.exec("UPDATE tasks SET taken_by=$2 WHERE task_id=$1", k.ID, by); err != nil {
			return err
		}
		return t.audit(trip, who.ID, map[bool]string{true: "task.taken", false: "task.given_back"}[take], map[string]any{"task_id": k.ID})
	})
}

// ---- What people look at ----

// StageCount is one line of the work page.
type StageCount struct {
	Stage           string
	Moving, Waiting int
	Oldest          *time.Time
}

// Board is the work page.
type Board struct {
	Stages       []StageCount
	Down         []string // services that are not answering
	Moving, Need int
	Done         int
	Soon         int // waiting for a person, and out of time within 30 days
	Aside        int // put aside until a later day; not counted in the rest
}

func (s *Service) Board(ctx context.Context, agencyID string) (b Board, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		b = Board{}
		var got []StageCount
		if err := collect(t, &got, `SELECT t.stage, count(*) FILTER (WHERE t.status='moving')::int, count(*) FILTER (WHERE t.status='needs_person' AND NOT `+asideNow+`)::int,
			min(k.opened_at) FILTER (WHERE NOT `+asideNow+`)
			FROM trips t LEFT JOIN tasks k ON k.agency_id=t.agency_id AND k.trip_id=t.trip_id AND k.closed_at IS NULL
			WHERE t.agency_id=$1 GROUP BY t.stage`, agencyID, t.Today); err != nil {
			return err
		}
		for _, stage := range Stages {
			row := StageCount{Stage: stage}
			if i := slices.IndexFunc(got, func(c StageCount) bool { return c.Stage == stage }); i >= 0 {
				row = got[i]
			}
			b.Stages = append(b.Stages, row)
			b.Moving, b.Need = b.Moving+row.Moving, b.Need+row.Waiting
		}
		if err := t.QueryRow(ctx, "SELECT count(*) FROM trips WHERE agency_id=$1 AND status='finished'", agencyID).Scan(&b.Done); err != nil {
			return err
		}
		if err := t.QueryRow(ctx, "SELECT count(*) FILTER (WHERE NOT "+asideNow+" AND act_by BETWEEN $2::date AND $3::date), count(*) FILTER (WHERE "+asideNow+") FROM tasks k WHERE agency_id=$1 AND closed_at IS NULL",
			agencyID, t.Today, t.Today.AddDate(0, 0, soonDays)).Scan(&b.Soon, &b.Aside); err != nil {
			return err
		}
		rows, err := t.Query(ctx, "SELECT name FROM services WHERE down_since IS NOT NULL ORDER BY name")
		if err != nil {
			return err
		}
		b.Down, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return
}

// Queue lists all waiting work, also what was put aside, in the order of Waiting.
// stage and mine may be empty.
func (s *Service) Queue(ctx context.Context, agencyID, stage, mine string, limit int) (out []Task, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		return collect(t, &out, "SELECT "+taskColumns+" AND ($4='' OR k.stage=$4) AND ($5='' OR k.taken_by=$5) ORDER BY "+taskOrder+" LIMIT $6", agencyID, t.Today, t.Today.AddDate(0, 0, soonDays), stage, mine, limit)
	})
	return
}

// Found is one search result.
type Found struct {
	TripID, Patient, Stage, Status, Outcome string
	ServiceDate                             time.Time
}

// Find looks for trips by trip number, claim number or the start of the
// patient's name: "john", "john smith", "smith" or "smith, john".
func (s *Service) Find(ctx context.Context, agencyID, q string) (out []Found, err error) {
	q = strings.TrimSpace(q)
	name := strings.ToLower(q)
	if last, first, ok := strings.Cut(name, ","); ok {
		name = strings.TrimSpace(last) + "|" + strings.TrimSpace(first)
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		// Everything that starts with name sorts between name and name + the last
		// character there is.
		return collect(t, &out, `WITH hits AS (
				SELECT trip_id FROM trips WHERE agency_id=$1 AND trip_id=$2
				UNION SELECT trip_id FROM claims WHERE agency_id=$1 AND claim_id=upper($2)
				UNION SELECT trip_id FROM trips WHERE agency_id=$1 AND person_key ~>=~ $3 AND person_key ~<~ $4
				UNION SELECT trip_id FROM trips WHERE agency_id=$1 AND name_key ~>=~ $3 AND name_key ~<~ $4)
			SELECT trip_id, patient_name, stage, status, outcome, date_of_service FROM hits JOIN trips USING (trip_id)
			WHERE agency_id=$1 ORDER BY date_of_service DESC, trip_id LIMIT 100`, agencyID, q, name, name+"\U0010FFFF")
	})
	return
}

// Entry is one line of the audit log.
type Entry struct {
	At             time.Time
	TripID         string
	Who, Name      string
	Action, Detail string
}

const auditColumns = `SELECT l.at AT TIME ZONE $2, l.trip_id, l.who, coalesce(u.name,''), l.action, l.detail::text FROM audit_log l LEFT JOIN users u ON u.user_id=l.who WHERE l.agency_id=$1`

// Audit reads the log, newest first. who may be empty.
func (s *Service) Audit(ctx context.Context, agencyID, who string, limit int) (out []Entry, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		if who == "" {
			return collect(t, &out, auditColumns+" ORDER BY l.audit_id DESC LIMIT $3", agencyID, t.Agency.Timezone, limit)
		}
		return collect(t, &out, auditColumns+" AND l.who=$4 ORDER BY l.audit_id DESC LIMIT $3", agencyID, t.Agency.Timezone, limit, who)
	})
	return
}

// Detail is everything on file for one trip.
type Detail struct {
	Trip   *Trip
	Task   *Task
	Claims []Claim
	Log    []Entry
	Miles  string
	Notes  []Entry  // newest first
	Move   bool     // moved between hospitals on a Texas Medicaid plan: no approval if the first lacked the care
	Added  []string // insurance the patient added, waiting for this trip to be free
}

func (s *Service) Detail(ctx context.Context, agencyID, trip string) (d Detail, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		var err error
		if d.Trip, err = t.Trip(trip); err != nil {
			return err
		}
		if d.Task, err = t.openTask(trip); err != nil {
			return err
		}
		if d.Claims, err = t.claims(trip); err != nil {
			return err
		}
		if n, _ := d.Trip.Chart.miles(); n > 0 {
			d.Miles = miles(n)
		}
		d.Move = d.Trip.Chart.moveOnTexasPlan(d.Trip.payer())
		rows, err := t.Query(ctx, "SELECT coalesce(body->'insurance'->>'payer_name','') FROM held_events WHERE agency_id=$1 AND trip_id=$2 AND done_at IS NULL AND body->>'type'='claim.refile_requested' ORDER BY seq", agencyID, trip)
		if err != nil {
			return err
		}
		if d.Added, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if err := collect(t, &d.Notes, auditColumns+" AND l.trip_id=$3 AND l.action='note.added' ORDER BY l.audit_id DESC LIMIT 100", agencyID, t.Agency.Timezone, trip); err != nil {
			return err
		}
		return collect(t, &d.Log, auditColumns+" AND l.trip_id=$3 ORDER BY l.audit_id DESC LIMIT 200", agencyID, t.Agency.Timezone, trip)
	})
	return
}
