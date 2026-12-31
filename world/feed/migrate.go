package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"loadedmile/world"
)

// moveScore is how the migrate part took over each agency's old billing program.
type moveScore struct {
	Columns   moveColumns    `json:"columns"`
	Words     int            `json:"words_a_person_had_to_explain"`
	Records   map[string]int `json:"records"`
	Right     map[string]int `json:"records_right"`
	Wrong     []Count        `json:"wrong"`
	OldOwed   int64          `json:"owed_in_the_old_program_cents"`
	Owed      int64          `json:"owed_in_the_new_books_cents"`
	Alike     int            `json:"second_records_of_one_person"`
	Joined    int            `json:"of_those_joined"`
	Asked     int            `json:"of_those_asked_about"`
	Mixed     int            `json:"different_people_joined"`
	Needless  int            `json:"different_people_asked_about"`
	Stops     []Count        `json:"stopped_for"`
	Refused   []Count        `json:"could_not_go_live"`
	After     []Count        `json:"asked_only_after_everything_was_approved"`
	Leaks     int            `json:"files_with_a_social_security_number"`
	Bills     int            `json:"patient_balances_handed_over"`
	BillsDue  int            `json:"patient_balances_there_are"`
	Unlawful  int            `json:"balances_of_patients_who_may_not_be_billed"`
	Ready     int            `json:"unbilled_trips_there_are"`
	Handed    int            `json:"unbilled_trips_handed_over"`
	Twice     int            `json:"billed_trips_handed_over_to_be_billed_again"`
	Unnoticed []Count        `json:"lost_when_a_person_only_answers_what_is_asked"`
}

type moveColumns struct {
	All     int      `json:"all"`
	Right   int      `json:"right"`
	Asked   int      `json:"asked"`
	Told    int      `json:"asked_by_the_kind_of_fact_that_is_missing"`
	Silent  []string `json:"left_out_without_a_word"`
	Wrong   []string `json:"given_a_wrong_meaning"`
	Sheets  int      `json:"sheets"`
	Known   int      `json:"sheets_understood"`
	Private bool     `json:"social_security_column_kept_out"`
}

type layout struct {
	ID      string                       `json:"layout_id"`
	Tables  []string                     `json:"tables"`
	Holds   string                       `json:"holds"`
	Status  string                       `json:"status"`
	Ask     []string                     `json:"ask"`
	Words   map[string]map[string]string `json:"words"`
	Columns []struct {
		Column string `json:"column"`
		Field  string `json:"field"`
		State  string `json:"state"`
	} `json:"columns"`
}

type blocker struct {
	What   string `json:"what"`
	Text   string `json:"text"`
	Count  int    `json:"count"`
	Amount int64  `json:"amount_cents"`
	Accept bool   `json:"can_be_accepted"`
}

// move takes every agency's old books over with the migrate part's own program.
func move(ctx context.Context, repo, work string, w *world.World) (*moveScore, error) {
	dir := filepath.Join(work, "migrate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "migrate-program")
	if out, err := command(filepath.Join(repo, "migrate"), nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the migrate part does not build: %s", lastLines(out, 3))
	}
	r := &moveScore{Records: map[string]int{}, Right: map[string]int{}}
	m := &mover{ctx: ctx, bin: bin, r: r, wrong: moveList{map[string]int{}, map[string]string{}}, stops: moveList{map[string]int{}, map[string]string{}}, refused: moveList{map[string]int{}, map[string]string{}}, lost: moveList{map[string]int{}, map[string]string{}}, after: moveList{map[string]int{}, map[string]string{}}}
	for i, a := range w.Agencies {
		m.o, m.a = w.Old(a.AgencyID), a
		m.in, m.work = filepath.Join(dir, a.AgencyID, "in"), filepath.Join(dir, a.AgencyID, "work")
		if err := m.export(); err != nil {
			return nil, err
		}
		if err := m.whole(i == 0); err != nil {
			return nil, fmt.Errorf("%s: %w", a.AgencyID, err)
		}
	}
	r.Wrong, r.Stops, r.Refused, r.Unnoticed, r.After = m.wrong.list(), m.stops.list(), m.refused.list(), m.lost.list(), m.after.list()
	return r, nil
}

type moveList struct {
	n  map[string]int
	ex map[string]string
}

func (t moveList) add(what, example string) {
	if t.n[what]++; t.ex[what] == "" {
		t.ex[what] = example
	}
}

func (t moveList) list() []Count { return counts(t.n, t.ex) }

type mover struct {
	ctx                                context.Context
	bin, in, work                      string
	o                                  *world.OldBooks
	a                                  *world.Agency
	r                                  *moveScore
	wrong, stops, refused, lost, after moveList
}

func (m *mover) export() error {
	if err := os.MkdirAll(m.in, 0o700); err != nil {
		return err
	}
	for n, b := range m.o.Files {
		if err := os.WriteFile(filepath.Join(m.in, n), []byte(b), 0o600); err != nil {
			return err
		}
	}
	return save(filepath.Join(m.in, "old-totals.json"), m.o.Totals)
}

// ask runs the program once. A refusal comes back as words, not as an error.
func (m *mover) ask(v any, args ...string) (string, error) {
	args = append(args, "-work", m.work, "-today", fmt.Sprint(m.o.Totals["as_of"]))
	out, err := commandContext(m.ctx, "", nil, m.bin, args...)
	if err != nil {
		if m.ctx.Err() != nil {
			return "", m.ctx.Err()
		}
		return lastLines(out, 2), nil
	}
	if v != nil {
		if err := json.Unmarshal([]byte(out), v); err != nil {
			return "", fmt.Errorf("migrate %s: %w", args[0], err)
		}
	}
	return "", nil
}

func (m *mover) must(v any, args ...string) error {
	no, err := m.ask(v, args...)
	if err == nil && no != "" {
		err = fmt.Errorf("migrate %s: %s", args[0], no)
	}
	return err
}

func (m *mover) plan() ([]layout, error) {
	if err := m.must(nil, "setup", "-agencies", m.a.AgencyID+"="+m.a.Name); err != nil {
		return nil, err
	}
	var p struct {
		Mappings []layout          `json:"mappings"`
		Unread   map[string]string `json:"unreadable"`
	}
	if err := m.must(&p, "plan", "-in", m.in); err != nil {
		return nil, err
	}
	for f, why := range p.Unread {
		m.refused.add("a file it can not read", f+": "+why)
	}
	return p.Mappings, nil
}

// asks says whether a layout's questions would make a person look at a column.
func (l layout) asks(column, label string) (byName, byFact bool) {
	for _, a := range l.Ask {
		if strings.HasSuffix(a, ": "+column) || strings.HasSuffix(a, ": \""+column+"\"") {
			byName = true
		}
		if strings.HasPrefix(a, "missing: ") && label != "" && strings.Contains(a, label) {
			byFact = true
		}
	}
	return
}

// factNames are the program's words for facts it says are missing.
var factNames = map[string]string{"patient.no": "Patient number", "patient.last_name": "Last name", "line.code": "Billing code", "trip.no": "Trip number", "claim.no": "Claim number", "payment.date": "Date of the payment", "trip.status": "How the trip ended", "patient.birth_date": "Birth date", "patient.first_name": "First name", "note.date": "Date of the note", "note.author": "Who wrote it", "payment.from": "Who paid", "payment.reason": "Reason or memo", "line.no": "Line number", "patient.death_date": "Date of death", "patient.middle_name": "Middle name"}

// approve answers for one layout. Someone who looks at every column gives all of
// them their meaning; someone in a hurry only answers what is asked.
func (m *mover) approve(l layout, hurry bool) error {
	table := l.Tables[0]
	truth := m.o.Columns[table]
	columns := map[string]string{}
	for _, c := range l.Columns {
		byName, byFact := l.asks(c.Column, factNames[truth[c.Column]])
		if !hurry || byName || byFact {
			columns[c.Column] = truth[c.Column]
		}
	}
	words := map[string]map[string]string{}
	for f, ws := range l.Words {
		words[f] = map[string]string{}
		for x := range ws {
			words[f][x] = m.o.Words[f][x]
		}
	}
	if !hurry { // a column just given its meaning has words of its own
		for _, f := range truth {
			if all := m.o.Words[f]; all != nil && words[f] == nil {
				words[f] = all
			}
		}
	}
	order := world.M{}
	for _, a := range l.Ask { // "dates: Expired On could be month-first or day-first"
		if x, ok := strings.CutPrefix(a, "dates: "); ok {
			x, _, _ = strings.Cut(x, " could be")
			order[x] = "month_first"
		}
	}
	at := filepath.Join(filepath.Dir(m.work), "answer.json")
	if err := save(at, world.M{"layout_id": l.ID, "person": "Pat Example", "date": m.o.Totals["as_of"], "holds": m.o.Holds[table], "columns": columns, "date_order": order, "words": words, "credits_negative": false}); err != nil {
		return err
	}
	return m.must(nil, "approve", "-answer", at)
}

// judge holds the program's own guesses about columns against what they mean.
func (m *mover) judge(ls []layout) {
	c := &m.r.Columns
	for _, l := range ls {
		table := l.Tables[0]
		c.Sheets++
		if l.Holds == m.o.Holds[table] {
			c.Known++
		}
		for f := range l.Words {
			for _, a := range l.Ask {
				if strings.HasPrefix(a, "word: "+f+" ") {
					m.r.Words++
				}
			}
		}
		for _, x := range l.Columns {
			c.All++
			want := m.o.Columns[table][x.Column]
			byName, byFact := l.asks(x.Column, factNames[want])
			name := table + " " + x.Column
			if x.Column == "Soc Sec" {
				c.Private = x.State == "private"
			}
			switch {
			case byName:
				c.Asked++
			case x.Field == want:
				c.Right++
			case byFact:
				c.Told++
			case x.Field == "":
				c.Silent = append(c.Silent, name+" ("+want+")")
			default:
				c.Wrong = append(c.Wrong, name+" ("+want+", taken for "+x.Field+")")
			}
		}
	}
	sort.Strings(c.Silent)
}

func (m *mover) whole(first bool) error {
	ls, err := m.plan()
	if err != nil {
		return err
	}
	if first {
		m.judge(ls)
		if err := m.hurried(ls); err != nil {
			return err
		}
		if ls, err = m.plan(); err != nil {
			return err
		}
	}
	for i := 0; len(ls) > 0 && i < 3; i++ { // an answer can bring up a new question
		for _, l := range ls {
			if err := m.approve(l, false); err != nil {
				return err
			}
		}
		if ls, err = m.plan(); err != nil {
			return err
		}
		ls = slices.DeleteFunc(ls, func(l layout) bool { return l.Status == "approved" })
		for _, l := range ls {
			m.after.add("asked only after everything was approved", m.a.AgencyID+" "+l.Tables[0]+": "+strings.Join(l.Ask, "; "))
		}
	}
	if no, err := m.ask(nil, "practice", "-in", m.in); err != nil {
		return err
	} else if no != "" {
		m.refused.add("a practice run is refused after every question was answered", m.a.AgencyID+": "+no)
		return nil
	}
	if err := m.people(); err != nil {
		return err
	}
	if no, err := m.ask(nil, "practice", "-in", m.in); err != nil {
		return err
	} else if no != "" {
		m.refused.add("a practice run is refused after every question was answered", m.a.AgencyID+": "+no)
		return nil
	}
	var s struct {
		Open []blocker `json:"open"`
	}
	if err := m.must(&s, "status"); err != nil {
		return err
	}
	for _, b := range s.Open { // there is nothing wrong in this export
		m.stops.add(b.What, m.a.AgencyID+": "+b.Text)
		if b.Accept {
			if err := m.must(nil, "accept", "-kind", b.What, "-count", fmt.Sprint(b.Count), "-amount", fmt.Sprint(b.Amount), "-person", "Pat Example", "-note", "looked at"); err != nil {
				return err
			}
		}
	}
	no, err := m.ask(nil, "live", "-in", m.in, "-person", "Pat Example")
	if err != nil {
		return err
	}
	if no != "" {
		m.refused.add("refused to go live", m.a.AgencyID+": "+no)
		return nil
	}
	if err := m.books(filepath.Join(m.work, "books", "v00001")); err != nil {
		return err
	}
	return m.hand()
}

// hurried is a move by someone who only answers what the program asks. What is
// lost then, and not listed as a problem, nobody finds out.
func (m *mover) hurried(ls []layout) error {
	was := m.work
	m.work += "-hurried"
	defer func() { m.work = was }()
	if _, err := m.plan(); err != nil {
		return err
	}
	for _, l := range ls {
		if err := m.approve(l, true); err != nil {
			m.lost.add("the answers were refused", err.Error())
			return nil
		}
	}
	if no, err := m.ask(nil, "practice", "-in", m.in); err != nil || no != "" {
		m.lost.add("practice was refused", no)
		return err
	}
	var s struct {
		Open []blocker `json:"open"`
	}
	if err := m.must(&s, "status"); err != nil {
		return err
	}
	told := []string{}
	for _, b := range s.Open {
		told = append(told, b.What)
	}
	count := func(file string, empty map[string]string) error {
		return eachLine(filepath.Join(m.work, "practice", file), func(b []byte) error {
			var v map[string]any
			if err := json.Unmarshal(b, &v); err != nil {
				return err
			}
			for f, what := range empty {
				if v[f] == nil || v[f] == "" {
					m.lost.add(what, fmt.Sprintf("%v; the move stopped for: %s", v["from"], strings.Join(told, ", ")))
				}
			}
			return nil
		})
	}
	if err := count("payments.jsonl", map[string]string{"date": "payments with no date", "paid_by": "payments that do not say who paid"}); err != nil {
		return err
	}
	if err := count("trips.jsonl", map[string]string{"status": "trips that do not say how they ended", "patient_id": "trips with no patient"}); err != nil {
		return err
	}
	if err := count("patients.jsonl", map[string]string{"last_name": "patients with no name", "birth_date": "patients with no birth date"}); err != nil {
		return err
	}
	return count("notes.jsonl", map[string]string{"date": "notes with no date", "author": "notes that do not say who wrote them"})
}

func eachLine(name string, f func([]byte) error) error {
	h, err := os.Open(name)
	if err != nil {
		return err
	}
	defer h.Close()
	s := bufio.NewScanner(h)
	s.Buffer(nil, 32<<20)
	for s.Scan() {
		if err := f(s.Bytes()); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(name), err)
		}
	}
	return s.Err()
}

type moved struct {
	ID        string   `json:"patient_id"`
	Old       []string `json:"old_numbers"`
	Last      string   `json:"last_name"`
	First     string   `json:"first_name"`
	Middle    string   `json:"middle_name"`
	Birth     string   `json:"birth_date"`
	Death     string   `json:"death_date"`
	Sex       string   `json:"sex"`
	Phone     string   `json:"phone"`
	Address   struct{ Street, City, State, Zip string }
	Insurance []struct {
		Order  int    `json:"order"`
		Payer  string `json:"payer_name"`
		Kind   string `json:"payer_kind"`
		Member string `json:"member_id"`
		Group  string `json:"group_no"`
	} `json:"insurance"`
}

func pairKey(a, b string) string { return min(a, b) + "|" + max(a, b) }

// people answers every "same person?" question truthfully, and counts who was
// joined without one.
func (m *mover) people() error {
	joined := map[string]bool{}
	at := filepath.Join(m.work, "practice")
	err := eachLine(filepath.Join(at, "patients.jsonl"), func(b []byte) error {
		var p moved
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		for i, x := range p.Old {
			for _, y := range p.Old[:i] {
				joined[pairKey(x, y)] = true
				if m.o.People[x] != m.o.People[y] {
					m.r.Mixed++
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	asked := map[string]bool{}
	err = eachLine(filepath.Join(at, "pairs.jsonl"), func(b []byte) error {
		var p struct {
			ID string `json:"pair_id"`
			A  struct {
				No string `json:"old_number"`
			} `json:"a"`
			B struct {
				No string `json:"old_number"`
			} `json:"b"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		asked[pairKey(p.A.No, p.B.No)] = true
		answer := "same"
		if m.o.People[p.A.No] != m.o.People[p.B.No] {
			answer = "different"
			m.r.Needless++
		}
		return m.must(nil, "same", "-pair", p.ID, "-answer", answer, "-person", "Pat Example")
	})
	if err != nil {
		return err
	}
	for _, k := range sortedKeys(m.o.Alike) {
		m.r.Alike++
		switch {
		case joined[k]:
			m.r.Joined++
		case asked[k]:
			m.r.Asked++
		default:
			m.wrong.add("one person typed in twice, neither joined nor asked about", m.a.AgencyID+" customers "+k)
		}
		if m.o.Proven[k] && !joined[k] {
			m.wrong.add("asked about two records that the member number proves to be one person", m.a.AgencyID+" customers "+k)
		}
	}
	return nil
}

// books holds the version that went live against the truth.
func (m *mover) books(at string) error {
	o, r := m.o, m.r
	check := func(kind, id string, facts ...any) {
		r.Records[kind]++
		right := true
		for i := 0; i < len(facts); i += 3 {
			got, want := fmt.Sprint(facts[i+1]), fmt.Sprint(facts[i+2])
			if !strings.EqualFold(got, want) {
				right = false
				m.wrong.add(kind+": "+fmt.Sprint(facts[i]), fmt.Sprintf("%s %s: %q, not %q", m.a.AgencyID, id, got, want))
			}
		}
		if right {
			r.Right[kind]++
		}
	}
	number, real := map[string]string{}, map[string]*world.Patient{}
	for _, t := range o.Trips {
		real[t.Patient.PatientID] = t.Patient
	}
	kinds := map[string]string{"texas_medicaid": "medicaid", "medicaid_plan": "medicaid", "medicare_supplement": "supplement", "auto_no_fault": "auto"}
	err := eachLine(filepath.Join(at, "patients.jsonl"), func(b []byte) error {
		var p moved
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		for _, x := range p.Old {
			number[x] = p.ID
		}
		x := real[o.People[p.Old[0]]]
		if x == nil { // the twin and the parent nobody drives
			return nil
		}
		got, want := []string{}, []string{}
		for _, c := range p.Insurance {
			got = append(got, fmt.Sprint(c.Order, c.Kind, c.Member, c.Group))
		}
		for i, c := range x.Covers {
			k := c.Payer.Kind
			if kinds[k] != "" {
				k = kinds[k]
			}
			want = append(want, fmt.Sprint(i+1, k, c.Member, c.Group))
		}
		digits := strings.Map(func(r rune) rune {
			if r < '0' || r > '9' {
				return -1
			}
			return r
		}, p.Phone)
		check("patients", p.Old[0], "last name", p.Last, x.Last, "first name", p.First, x.First, "birth date", p.Birth, x.Birth, "sex", p.Sex, x.Sex, "street", p.Address.Street, x.Street, "state", p.Address.State, "TX",
			"phone", len(digits), 10, "insurance", strings.Join(got, "; "), strings.Join(want, "; "))
		return nil
	})
	if err != nil {
		return err
	}
	owner := map[string]string{}
	for n, id := range number {
		owner[id] = o.People[n]
	}
	err = eachLine(filepath.Join(at, "trips.jsonl"), func(b []byte) error {
		var t struct {
			Old     string `json:"old_number"`
			Patient string `json:"patient_id"`
			Date    string `json:"date_of_service"`
			Status  string `json:"status"`
			Miles   int    `json:"miles_tenths"`
			Origin  struct {
				Name    string
				Address struct{ Street, City, Zip string }
			}
		}
		if err := json.Unmarshal(b, &t); err != nil {
			return err
		}
		x := o.Trips[t.Old]
		if x == nil {
			m.wrong.add("a trip nobody drove", m.a.AgencyID+" "+t.Old)
			return nil
		}
		status, miles := "transported", x.Miles
		switch {
		case x.Kind == world.Refusal || x.DiedBeforeLoading:
			status, miles = "no_transport", 0
		case x.Kind == world.Cancelled:
			status, miles = "cancelled", 0
		}
		check("trips", t.Old, "date", t.Date, x.Date, "patient", owner[t.Patient], x.Patient.PatientID, "how it ended", t.Status, status, "miles", t.Miles, miles, "pickup", t.Origin.Name+t.Origin.Address.Street, x.Origin.Name+x.Origin.Street)
		return nil
	})
	if err != nil {
		return err
	}
	status := map[string]string{"INS": "open", "PVT": "patient_owes", "ZERO": "closed", "UNCOLL": "written_off"}
	err = eachLine(filepath.Join(at, "claims.jsonl"), func(b []byte) error {
		var c struct {
			Old      string `json:"old_number"`
			Trip     string `json:"trip_id"`
			Patient  string `json:"patient_id"`
			Status   string `json:"status"`
			Charge   int64  `json:"charge_cents"`
			Payer    int64  `json:"payer_paid_cents"`
			Mine     int64  `json:"patient_paid_cents"`
			Other    int64  `json:"other_paid_cents"`
			Adjusted int64  `json:"adjusted_cents"`
			Written  int64  `json:"written_off_cents"`
			Balance  int64  `json:"balance_cents"`
			Lines    []struct {
				Code   string `json:"code"`
				Units  int    `json:"units_tenths"`
				Charge int64  `json:"charge_cents"`
			} `json:"lines"`
		}
		if err := json.Unmarshal(b, &c); err != nil {
			return err
		}
		x := o.Claims[c.Old]
		if x == nil {
			m.wrong.add("a claim nobody sent", m.a.AgencyID+" "+c.Old)
			return nil
		}
		r.OldOwed, r.Owed = r.OldOwed+x.Owed, r.Owed+c.Balance
		got, want := "", ""
		for _, l := range c.Lines {
			got += fmt.Sprint(l.Code, " ", l.Units, " ", l.Charge, "; ")
		}
		for _, l := range x.Trip.Billed() {
			want += fmt.Sprint(l.Code, " ", l.Tenths, " ", l.Charge, "; ")
		}
		check("claims", c.Old, "trip", c.Trip, x.Trip.TripID, "patient", owner[c.Patient], x.Trip.Patient.PatientID, "status", c.Status, status[x.Status], "charge", c.Charge, x.Charge, "paid by insurance", c.Payer, x.Payers, "paid by the patient", c.Mine, x.Patient,
			"paid by others", c.Other, 0, "adjusted", c.Adjusted, x.Adjusted, "written off", c.Written, x.Written, "still owed", c.Balance, x.Owed, "lines", got, want)
		return nil
	})
	if err != nil {
		return err
	}
	seen := map[string]int{}
	err = eachLine(filepath.Join(at, "payments.jsonl"), func(b []byte) error {
		var p struct {
			ID    string `json:"payment_id"`
			Claim string `json:"claim_id"`
			Date  string `json:"date"`
			By    string `json:"paid_by"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		seen[p.Claim]++
		r.Records["payments"]++
		if p.Date == "" || p.By == "" {
			m.wrong.add("payments: no date or payer", m.a.AgencyID+" "+p.ID)
			return nil
		}
		r.Right["payments"]++
		return nil
	})
	if err != nil {
		return err
	}
	missing := 0
	for no, c := range o.Claims {
		if d := c.Entries - seen[no]; d != 0 {
			missing += max(d, -d)
		}
	}
	if missing > 0 {
		m.wrong.n["payments: entries missing or too many"] += missing
	}
	secret := map[string]bool{}
	for _, s := range o.Secret {
		if len(s) == 11 && s[3] == '-' && s[6] == '-' {
			secret[s] = true
		}
	}
	return filepath.WalkDir(m.work, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i := 0; i+11 <= len(b); i++ { // each number looked for by itself would take a quarter of an hour in a full year
			if b[i+3] == '-' && b[i+6] == '-' && secret[string(b[i:i+11])] {
				r.Leaks++
				m.wrong.add("a Social Security number was written down", d.Name())
				break
			}
		}
		return nil
	})
}

// hand looks at the files made for the other parts.
func (m *mover) hand() error {
	at := filepath.Join(m.work, "settings.json") // a named person has to confirm what patient balances are
	var s map[string]any
	b, err := os.ReadFile(at)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	s["patient_share_confirmed_by"] = "Pat Example"
	if err := save(at, s); err != nil {
		return err
	}
	if err := m.must(nil, "hand"); err != nil {
		return err
	}
	due := map[string]bool{}
	for no, c := range m.o.Claims {
		if c.Status == "PVT" && c.Owed > 0 && !c.Trip.Key.Protected {
			due[no] = true
			m.r.BillsDue++
		}
	}
	out := filepath.Join(m.work, "out")
	err = eachLine(filepath.Join(out, "patient-balances.jsonl"), func(b []byte) error {
		var p struct {
			Claim   string `json:"claim_id"`
			Amounts struct {
				Owed int64 `json:"patient_responsibility_cents"`
			} `json:"amounts"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		m.r.Bills++
		c := m.o.Claims[p.Claim]
		switch {
		case c == nil:
			m.wrong.add("bill for a claim that is not there", p.Claim)
		case c.Trip.Key.Protected:
			m.r.Unlawful++
			m.wrong.add("bill for a patient who may not be billed", m.a.AgencyID+" "+p.Claim)
		case !due[p.Claim]:
			m.wrong.add("bill for a patient who owes nothing yet", m.a.AgencyID+" "+p.Claim)
		case p.Amounts.Owed != c.Owed:
			m.wrong.add("bill over the wrong amount", fmt.Sprintf("%s %s: %d, not %d", m.a.AgencyID, p.Claim, p.Amounts.Owed, c.Owed))
		}
		delete(due, p.Claim)
		return nil
	})
	if err != nil {
		return err
	}
	for _, no := range sortedKeys(due) {
		m.wrong.add("a patient's balance was not handed over", m.a.AgencyID+" "+no)
	}
	billed := map[string]bool{}
	for _, c := range m.o.Claims {
		billed[c.Trip.TripID] = true
	}
	ready := map[string]bool{}
	for id, t := range m.o.Trips {
		if t.Miles > 0 && t.Kind != world.Refusal && t.Kind != world.Cancelled && !t.DiedBeforeLoading && !billed[id] {
			ready[id] = true
			m.r.Ready++
		}
	}
	err = eachLine(filepath.Join(out, "core-trips.jsonl"), func(b []byte) error {
		var p struct {
			Trip struct {
				ID string `json:"trip_id"`
			} `json:"trip"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		m.r.Handed++
		if billed[p.Trip.ID] {
			m.r.Twice++
		}
		delete(ready, p.Trip.ID)
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range sortedKeys(ready) {
		m.wrong.add("an unbilled trip was not handed over", id)
	}
	var h struct {
		History []struct {
			ID string `json:"claim_id"`
		} `json:"history"`
	}
	if b, err = os.ReadFile(filepath.Join(out, "claim-history.json")); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &h); err != nil {
		return err
	}
	if len(h.History) != len(m.o.Claims) {
		m.wrong.add("claims already billed are missing from the history", fmt.Sprintf("%s: %d of %d", m.a.AgencyID, len(h.History), len(m.o.Claims)))
	}
	return nil
}
