package desk

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"loadedmile/accidents/internal/pays"
)

// AskAgain are the days after the first letter on which we write again.
var AskAgain = []int{0, 14, 30}

// StatusEvery is how many days pass before we ask a lawyer or an insurer how a claim stands.
const StatusEvery = 60

type tripRow struct {
	TripID, CaseID string
	Body           []byte
	Told           int
	ToldHash       []byte
}

type said struct {
	About, Field string
	Value        []byte
}

type caseRow struct{ CaseID, HappenedOn, AskedOn string }

// one trip of the patient, with everything known about it.
type ride struct {
	tripRow
	Trip
	hint     pays.Hint
	happened string
	key      string // the accident it belongs to
	date     string
	plan     *pays.Plan
}

func text(v []byte) string { var s string; _ = json.Unmarshal(v, &s); return s } // checked when it came in

// merge fills what is empty in a from b.
func merge(a *pays.Accident, b pays.Accident) {
	for _, x := range []struct {
		to   *string
		from string
	}{{&a.Happened, b.Happened}, {&a.Time, b.Time}, {&a.Kind, b.Kind}, {&a.Place, b.Place}, {&a.Role, b.Role}, {&a.AtWork, b.AtWork}, {&a.Employer, b.Employer}, {&a.Fault, b.Fault}, {&a.OtherName, b.OtherName}, {&a.Suit, b.Suit}, {&a.SettledOn, b.SettledOn}} {
		if *x.to == "" {
			*x.to = x.from
		}
	}
	for _, x := range []struct{ to, from *pays.Cover }{{&a.Comp, &b.Comp}, {&a.Auto, &b.Auto}, {&a.Liable, &b.Liable}, {&a.Attorney, &b.Attorney}} {
		if x.to.Has == "" {
			*x.to = *x.from
		}
	}
}

// lay puts one answer of a person over the facts.
func lay(a *pays.Accident, c *pays.Case, county *string, field string, v []byte) {
	cover := func(to *pays.Cover) { *to = pays.Cover{}; _ = json.Unmarshal(v, to) }
	switch field {
	case "time":
		a.Time = text(v)
	case "kind":
		a.Kind = text(v)
	case "place":
		a.Place = text(v)
	case "role":
		a.Role = text(v)
	case "at_work":
		a.AtWork = text(v)
	case "employer":
		a.Employer = text(v)
	case "fault":
		a.Fault = text(v)
	case "other_name":
		a.OtherName = text(v)
	case "suit":
		a.Suit = text(v)
	case "settled_on":
		a.SettledOn = text(v)
	case "comp":
		cover(&a.Comp)
	case "auto":
		cover(&a.Auto)
	case "liable":
		cover(&a.Liable)
	case "attorney":
		cover(&a.Attorney)
	case "choice":
		c.Choice = text(v)
	case "stop_waiting":
		c.Unanswered = text(v) == "yes"
	case "nobody_else":
		c.CalledOff = text(v) == "yes"
	case "county":
		*county = text(v)
	}
}

func caseID(agency, patient, key string) string {
	return "acc_" + hex.EncodeToString(hash([]byte(agency + "|" + patient + "|" + key))[:10])
}

var order = map[string]int{"person": 0, "choice": 1, "ask": 2, "comp": 3, "no_fault": 4, "liability": 5, "health": 6, "patient": 7, "done": 8, "none": 9}

// settle works out everything about one patient again: which trips belong to which accident,
// who pays for each, the letters, the lien and the offers. The caller holds the patient's lock.
// Doing it twice changes nothing.
func (t *Tx) settle(patient string) error {
	id := t.Agency.ID
	rows, err := rowsOf[tripRow](t, "SELECT trip_id, coalesce(case_id,''), body, told, coalesce(told_hash,'') FROM trips WHERE agency_id=$1 AND patient_id=$2 ORDER BY service_date, trip_id", id, patient)
	if err != nil {
		return err
	}
	old, err := rowsOf[caseRow](t, "SELECT case_id, happened_on, coalesce(asked_on::text,'') FROM cases WHERE agency_id=$1 AND patient_id=$2 ORDER BY case_id", id, patient)
	if err != nil {
		return err
	}
	cases := map[string]*caseRow{}
	about := []string{}
	for i := range old {
		cases[old[i].CaseID] = &old[i]
		about = append(about, old[i].CaseID)
	}
	rides := make([]*ride, len(rows))
	for i, x := range rows {
		rides[i] = &ride{tripRow: x}
		if err := json.Unmarshal(x.Body, &rides[i].Trip); err != nil {
			return err
		}
		about = append(about, x.TripID, "trip:"+x.TripID)
	}
	answers, err := rowsOf[said](t, "SELECT about, field, value FROM answers WHERE agency_id=$1 AND about = ANY($2)", id, about)
	if err != nil {
		return err
	}
	told := map[string]map[string][]byte{}
	for _, x := range answers {
		if told[x.About] == nil {
			told[x.About] = map[string][]byte{}
		}
		told[x.About][x.Field] = x.Value
	}

	// Which accident does each trip belong to?
	members := map[string][]*ride{}
	moved := map[string]map[string]bool{} // from an accident to others
	for _, r := range rides {
		say := told["trip:"+r.tripRow.TripID]
		r.hint = pays.Screen(r.Clues)
		or := func(l ...string) string {
			for _, s := range l {
				if s != "" {
					return s
				}
			}
			return ""
		}
		r.happened = or(text(say["happened"]), r.Accident.Happened, r.hint.Happened)
		if r.hint.Private && text(say["happened"]) == "" {
			r.happened = "no"
		}
		r.date = or(text(say["date"]), r.Accident.Date)
		if r.date == "" && !r.hint.Later {
			r.date = r.Trip.Bill.ServiceDate
		}
		now := ""
		if r.happened != "no" {
			r.key = or(r.date, "trip:"+r.tripRow.TripID)
			now = caseID(id, patient, r.key)
			if cases[now] == nil {
				if err := t.exec("INSERT INTO cases (agency_id, case_id, patient_id, happened_on, made_at) VALUES ($1,$2,$3,$4,$5)", id, now, patient, r.key, t.Now); err != nil {
					return err
				}
				cases[now] = &caseRow{CaseID: now, HappenedOn: r.key}
			}
			members[now] = append(members[now], r)
		}
		if now != r.CaseID {
			if r.CaseID != "" {
				if moved[r.CaseID] == nil {
					moved[r.CaseID] = map[string]bool{}
				}
				moved[r.CaseID][now] = true
			}
			if err := t.exec("UPDATE trips SET case_id=nullif($3,'') WHERE agency_id=$1 AND trip_id=$2", id, r.tripRow.TripID, now); err != nil {
				return err
			}
		}
	}
	// When an accident got another date, what people said about it goes along.
	for _, from := range sorted(moved) {
		if len(members[from]) > 0 || len(moved[from]) != 1 || cases[from] == nil {
			continue
		}
		for to := range moved[from] {
			if to == "" {
				continue
			}
			if err := t.exec("INSERT INTO answers SELECT agency_id, $3, field, value, why, by_whom, at FROM answers WHERE agency_id=$1 AND about=$2 ON CONFLICT DO NOTHING", id, from, to); err != nil {
				return err
			}
			if err := t.exec("DELETE FROM answers WHERE agency_id=$1 AND about=$2", id, from); err != nil {
				return err
			}
			if told[to] == nil {
				told[to] = map[string][]byte{}
			}
			for f, v := range told[from] {
				if told[to][f] == nil {
					told[to][f] = v
				}
			}
			if a := cases[from].AskedOn; a != "" && (cases[to].AskedOn == "" || a < cases[to].AskedOn) {
				cases[to].AskedOn = a
			}
		}
	}

	for _, r := range rides {
		if r.happened == "no" {
			r.plan = pays.Decide(&pays.Accident{Happened: "no", Private: r.hint.Private}, &r.Trip.Bill, &pays.Case{}, t.Today)
			if err := t.keep(r, "", ""); err != nil {
				return err
			}
		}
	}
	for _, cid := range sorted(cases) {
		if err := t.settleCase(cases[cid], members[cid], told[cid]); err != nil {
			return err
		}
	}
	return nil
}

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (t *Tx) settleCase(c *caseRow, rides []*ride, told map[string][]byte) error {
	id := t.Agency.ID
	a, pc, county := &pays.Accident{}, &pays.Case{AskedOn: c.AskedOn}, ""
	for _, r := range rides {
		merge(a, r.Accident)
	}
	for _, r := range rides {
		merge(a, r.hint.Accident) // the codes fill what nobody wrote down
	}
	a.Private, a.Happened, a.Date = false, "", ""
	for _, r := range rides {
		if r.happened == "yes" {
			a.Happened = "yes"
		}
		a.Date = r.date
		if b := r.BirthDate; b != "" && pc.Turns18On == "" {
			pc.Turns18On = pays.AddMonths(b, 18*12)
		}
	}
	for _, f := range sorted(told) {
		lay(a, pc, &county, f, told[f])
	}
	lien, err := t.liveLien(c.CaseID)
	if err != nil {
		return err
	}
	if lien != nil {
		pc.LienFiledOn = lien.FiledOn
	}
	bills := []*pays.Trip{}
	for _, r := range rides {
		if r.Trip.Bill.County == "" {
			r.Trip.Bill.County = county
		}
		bills = append(bills, &r.Trip.Bill)
	}
	decide := func() (asks bool) {
		for _, r := range rides {
			r.plan = pays.Decide(a, &r.Trip.Bill, pc, t.Today)
			asks = asks || r.plan.State == "ask"
		}
		return
	}
	if decide() && pc.AskedOn == "" {
		pc.AskedOn = t.Today
		decide()
	}
	// An answer can raise a question no letter has asked. It gets letters and waiting time of its own.
	// There are only so many questions, so this ends.
	if pc.AskedOn != "" && pc.AskedOn != t.Today && len(rides) > 0 {
		fresh, err := t.neverAsked(c.CaseID, a, rides)
		if err != nil {
			return err
		}
		if was := pc.AskedOn; fresh {
			if pc.AskedOn = t.Today; !decide() {
				pc.AskedOn = was
				decide()
			}
		}
	}
	// Once nothing is open any more, the next question gets letters and waiting time of its own.
	if !slices.ContainsFunc(rides, func(r *ride) bool {
		return slices.ContainsFunc(r.plan.Questions, func(q pays.Question) bool { return !slices.Contains(notForPatients, q.Field) })
	}) {
		pc.AskedOn = ""
	}
	c.AskedOn = pc.AskedOn
	state, open := "none", int64(0)
	if len(rides) > 0 {
		state = rides[0].plan.State
	}
	for _, r := range rides {
		if order[r.plan.State] < order[state] {
			state = r.plan.State
		}
		if r.plan.State != "none" {
			open += r.Trip.Bill.OpenCents
		}
	}
	v := pays.Lien(a, bills, pc, t.Today)
	if len(rides) == 0 {
		v.Why = []string{"The trip belongs to another accident now, or was none."}
	}
	end, err := t.syncLien(c, lien, &v, a, rides, open)
	if err != nil {
		return err
	}
	if err := t.exec(`UPDATE cases SET facts=$3, lien=$4, state=$5, asked_on=nullif($6,'')::date, open_cents=$7 WHERE agency_id=$1 AND case_id=$2
		AND (facts, lien, state, coalesce(asked_on::text,''), open_cents) IS DISTINCT FROM ($3::jsonb, $4::jsonb, $5, $6, $7)`,
		id, c.CaseID, mustJSON(a), mustJSON(LienNow{v, end}), state, c.AskedOn, open); err != nil {
		return err
	}
	for _, r := range rides {
		if err := t.keep(r, c.CaseID, v.County); err != nil {
			return err
		}
	}
	if err := t.askPatient(c, a, rides); err != nil {
		return err
	}
	if err := t.askStatus(c, a, rides); err != nil {
		return err
	}
	return t.settleOffer(c, rides)
}

// LienNow is what the law allows, and why a lien that stands has to end.
type LienNow struct {
	View   pays.LienView `json:"view"`
	EndWhy string        `json:"end_why"`
}

// keep stores the decision about a trip and tells the other parts when it changed.
func (t *Tx) keep(r *ride, cid, _ string) error {
	p := r.plan
	sum := hash(mustJSON([]any{p.State, p.Next, p.Hold, p.Tell, cid}))
	if err := t.exec("UPDATE trips SET plan=$3, state=$4, decided_on=$5 WHERE agency_id=$1 AND trip_id=$2 AND (plan IS DISTINCT FROM $3::jsonb OR decided_on<>$5::date)", t.Agency.ID, r.tripRow.TripID, mustJSON(p), p.State, t.Today); err != nil {
		return err
	}
	if bytes.Equal(sum, r.ToldHash) {
		return nil
	}
	n := r.Told + 1
	if err := t.exec("UPDATE trips SET told=$3, told_hash=$4 WHERE agency_id=$1 AND trip_id=$2", t.Agency.ID, r.tripRow.TripID, n, sum); err != nil {
		return err
	}
	return t.tell(fmt.Sprintf("pays-%s-%d", r.tripRow.TripID, n), "who_pays", map[string]any{"trip_id": r.tripRow.TripID, "number": n, "case_id": cid, "state": p.State, "say": p.Say, "next": p.Next, "hold": p.Hold, "tell_medicaid": p.Tell})
}

// letter writes one letter once.
func (t *Tx) letter(lid, cid, kind string, stage int, name, address string, body map[string]any) error {
	tag, err := t.Exec(t.ctx, "INSERT INTO letters VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING", t.Agency.ID, lid, cid, kind, stage, name, address, mustJSON(body), t.Today)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return t.tell(lid, "letter", map[string]any{"letter_id": lid, "case_id": cid, "kind": first(strings.Fields(kind)), "stage": stage, "to_name": name, "to_address": address, "from_name": t.Agency.Name, "from_address": t.Agency.Address, "from_phone": t.Agency.Phone, "body": body})
}

func (t *Tx) lastLetter(cid, kind string) (n int, err error) {
	_, err = t.one("SELECT coalesce(max(stage),0) FROM letters WHERE agency_id=$1 AND case_id=$2 AND kind=$3", []any{t.Agency.ID, cid, kind}, &n)
	return
}

// inLetter lists what a letter asks: every open question the patient can answer, and what we
// would have to ask next if the answer is yes.
func inLetter(a *pays.Accident, rides []*ride, askingOnly bool) (fields []string) {
	add := func(f string) {
		if !slices.Contains(fields, f) && !slices.Contains(notForPatients, f) {
			fields = append(fields, f)
		}
	}
	for _, r := range rides {
		if askingOnly && r.plan.State != "ask" || r.plan.State == "done" || r.plan.State == "none" {
			continue
		}
		for _, q := range r.plan.Questions {
			add(q.Field)
			if q.Field == "at_work" && a.Comp.Has == "" {
				add("comp")
			}
			if q.Field == "fault" && a.Liable.Has == "" {
				add("liable")
			}
		}
	}
	return
}

// neverAsked says whether something is open that no letter to this patient has asked.
func (t *Tx) neverAsked(cid string, a *pays.Accident, rides []*ride) (bool, error) {
	asked, err := rowsOf[struct{ F string }](t, "SELECT DISTINCT q->>'field' FROM letters l, jsonb_array_elements(l.body->'questions') q WHERE l.agency_id=$1 AND l.case_id=$2 AND l.kind LIKE 'questions %'", t.Agency.ID, cid)
	if err != nil || len(asked) == 0 {
		return false, err
	}
	for _, f := range inLetter(a, rides, false) {
		if !slices.Contains(asked, struct{ F string }{f}) {
			return true, nil
		}
	}
	return false, nil
}

// notForPatients are questions only the billing office can answer.
var notForPatients = []string{"choice", "county", "suit"}

// askPatient writes to the patient, or to the patient's lawyer, up to three times.
func (t *Tx) askPatient(c *caseRow, a *pays.Accident, rides []*ride) error {
	fields := inLetter(a, rides, true)
	var days []string
	name, address := "", ""
	for _, r := range rides {
		name, address = r.Patient, r.Address // the newest trip has the newest address
		if r.plan.State != "ask" {
			continue
		}
		days = append(days, r.Trip.Bill.ServiceDate)
	}
	if a.Attorney.Has == "yes" && a.Attorney.Address != "" {
		name, address = a.Attorney.Name, a.Attorney.Address
	}
	if len(fields) == 0 || address == "" {
		return nil
	}
	stage := 0
	for i, d := range AskAgain {
		if t.Today >= pays.AddDays(c.AskedOn, d) {
			stage = i + 1
		}
	}
	kind := "questions " + c.AskedOn
	last, err := t.lastLetter(c.CaseID, kind)
	if err != nil || stage <= last {
		return err
	}
	q := []pays.Question{}
	for _, f := range fields {
		q = append(q, pays.Question{Field: f, Text: pays.Texts[f]})
	}
	return t.letter(fmt.Sprintf("ask-%s-%s-%d", c.CaseID, strings.ReplaceAll(c.AskedOn, "-", ""), stage), c.CaseID, kind, stage, name, address, map[string]any{"trip_dates": days, "questions": q, "answer_by": pays.AddDays(c.AskedOn, pays.Patience)})
}

// askStatus asks a lawyer or an insurer every 60 days how the claim stands.
func (t *Tx) askStatus(c *caseRow, a *pays.Accident, rides []*ride) error {
	since := ""
	var open int64
	for _, r := range rides {
		if r.plan.State != "liability" {
			continue
		}
		for _, b := range r.Trip.Bill.Bills {
			if b.Kind == "liability" && b.Status == "sent" && (since == "" || b.On < since) {
				since = b.On
			}
		}
		open += r.Trip.Bill.OpenCents
	}
	to := a.Liable
	if a.Attorney.Has == "yes" {
		to = a.Attorney
	}
	if since == "" || to.Address == "" || t.Today < since {
		return nil
	}
	stage := daysBetween(since, t.Today) / StatusEvery
	last, err := t.lastLetter(c.CaseID, "status")
	if err != nil || stage <= last {
		return err
	}
	return t.letter(fmt.Sprintf("status-%s-%d", c.CaseID, stage), c.CaseID, "status", stage, to.Name, to.Address,
		map[string]any{"patient": rides[0].Patient, "accident_date": a.Date, "claim_number": to.Claim, "open_cents": open})
}

func daysBetween(a, b string) int {
	n := 0
	for x := a; x < b && n < 20000; n++ { // short spans only
		x = pays.AddDays(x, 1)
	}
	return n
}

func first(l []string) string { return l[0] }

func join(l []string) string { return strings.Join(l, " ") }
