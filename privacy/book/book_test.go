package book

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"loadedmile/privacy/law"
)

func ask(kind string, change func(*Request)) *Request {
	r := &Request{AgencyID: "BAY", RequestID: "R1", Kind: kind, Patient: Patient{Name: "Pat Madeup", DOB: "1950-01-02"}, AskedBy: "patient", ReceivedOn: "2027-01-04", Written: true, Electronic: true, What: "Everything"}
	switch kind {
	case "send":
		r.To, r.Address, r.Signed = "Lawyer Lee (made up)", "1 Example Road", true
	case "reach":
		r.Address = "PO Box 1"
	case "limit":
		r.NotTold = "My brother"
	}
	if change != nil {
		change(r)
	}
	return r
}

func must(t *testing.T, r *Request, today string, events ...Event) {
	t.Helper()
	for _, e := range events {
		e.By = "Rae"
		if err := r.Take(e, "TX", today); err != nil {
			t.Fatalf("%s %s: %v", e.Type, e.On, err)
		}
	}
}

func refuse(t *testing.T, what, code string, err error) {
	t.Helper()
	if x, ok := err.(Refusal); !ok || x.Code != code {
		t.Errorf("%s: %v, want a refusal called %s", what, err, code)
	}
}

func TestACopy(t *testing.T) {
	r := ask("copy", nil)
	v := r.Look("TX", "2027-01-05")
	if v.State != "open" || v.Next != "2027-01-25" || len(v.Due) != 2 || v.Due[1].On != "2027-02-03" {
		t.Errorf("%+v", v)
	}
	must(t, r, "2027-02-03", Event{Type: "who", On: "2027-01-06", Text: "Called the number on file"})
	refuse(t, "beyond the longest day", "until", r.Take(Event{Type: "more_time", On: "2027-02-01", By: "Rae", Text: "In storage", Until: "2027-03-06"}, "TX", "2027-02-03"))
	refuse(t, "without a reason", "missing", r.Take(Event{Type: "more_time", On: "2027-02-01", By: "Rae", Until: "2027-03-05"}, "TX", "2027-02-03"))
	refuse(t, "told on the 31st day", "too_late", r.Take(Event{Type: "more_time", On: "2027-02-04", By: "Rae", Text: "In storage", Until: "2027-03-05"}, "TX", "2027-02-04"))
	must(t, r, "2027-02-03", Event{Type: "more_time", On: "2027-02-03", Text: "In storage", Until: "2027-03-05"})
	refuse(t, "a second time", "once", r.Take(Event{Type: "more_time", On: "2027-02-03", By: "Rae", Text: "Again", Until: "2027-03-04"}, "TX", "2027-02-03"))
	// The Texas day does not move.
	if v := r.Look("TX", "2027-02-03"); v.Due[0].State != "missed" || v.Due[0].Source != "access-texas" || v.Due[1].On != "2027-03-05" || !strings.HasPrefix(v.Do[0], "The day is over") {
		t.Errorf("%+v", v)
	}
	must(t, r, "2027-03-05", Event{Type: "granted", On: "2027-03-05"})
	if v := r.Look("TX", "2027-03-09"); v.State != "done" || v.Due[0].State != "late" || v.Due[1].State != "met" || v.Next != "" {
		t.Errorf("%+v", v)
	}
	refuse(t, "answered twice", "answered", r.Take(Event{Type: "withdrawn", On: "2027-03-06", By: "Rae"}, "TX", "2027-03-06"))
	refuse(t, "tomorrow", "on", ask("copy", nil).Take(Event{Type: "who", On: "2027-01-06", By: "Rae", Text: "x"}, "TX", "2027-01-05"))
	refuse(t, "before it came", "on", ask("copy", nil).Take(Event{Type: "who", On: "2027-01-03", By: "Rae", Text: "x"}, "TX", "2027-01-05"))
	refuse(t, "given to a stranger", "who", ask("copy", nil).Take(Event{Type: "granted", On: "2027-01-05", By: "Rae"}, "TX", "2027-01-05"))
}

func TestARefusedCopyAndItsReview(t *testing.T) {
	r := ask("copy", nil)
	must(t, r, "2027-01-20", Event{Type: "who", On: "2027-01-05", Text: "Showed a license"})
	refuse(t, "for no reason on the list", "ground", r.Take(Event{Type: "refused", On: "2027-01-10", By: "Rae", Text: "They owe us money", Ground: "unpaid"}, "TX", "2027-01-20"))
	refuse(t, "without the professional", "missing", r.Take(Event{Type: "refused", On: "2027-01-10", By: "Rae", Text: "Risk", Ground: "danger"}, "TX", "2027-01-20"))
	must(t, r, "2027-01-20", Event{Type: "refused", On: "2027-01-10", Text: "Risk", Ground: "danger", Judge: "Dr. Ann One"}, Event{Type: "ask_review", On: "2027-01-12"})
	if v := r.Look("TX", "2027-01-20"); v.Next != "2027-01-22" || v.State != "refused" {
		t.Errorf("%+v", v)
	}
	refuse(t, "by the same person", "judge", r.Take(Event{Type: "reviewed", On: "2027-01-15", By: "Rae", Judge: "ONE, ANN"}, "TX", "2027-01-20"))
	must(t, r, "2027-01-20", Event{Type: "reviewed", On: "2027-01-15", Judge: "Dr. Bo Two", Text: "Give it"})
	if v := r.Look("TX", "2027-01-20"); v.Next != "" || !slices.Contains(v.Letter, "reviewed") {
		t.Errorf("%+v", v)
	}
	x := ask("copy", nil)
	must(t, x, "2027-01-20", Event{Type: "who", On: "2027-01-05", Text: "x"}, Event{Type: "refused", On: "2027-01-10", Text: "Made for the trial", Ground: "for_a_case"})
	refuse(t, "a reason nobody has to review", "review", x.Take(Event{Type: "ask_review", On: "2027-01-12", By: "Rae"}, "TX", "2027-01-20"))
	// Part given, part refused: both letters, and the review counts for that part.
	y := ask("copy", nil)
	must(t, y, "2027-01-20", Event{Type: "who", On: "2027-01-05", Text: "x"})
	refuse(t, "a part without a reason", "missing", y.Take(Event{Type: "granted", On: "2027-01-10", By: "Rae", Part: true}, "TX", "2027-01-20"))
	must(t, y, "2027-01-20", Event{Type: "granted", On: "2027-01-10", Part: true, Text: "One page names someone else", Ground: "other_person", Judge: "Dr. Ann One"}, Event{Type: "ask_review", On: "2027-01-12"})
	if v := y.Look("TX", "2027-01-20"); v.State != "part" || !slices.Contains(v.Letter, "refused") || !slices.Contains(v.Letter, "granted") {
		t.Errorf("%+v", v)
	}
}

func TestSendingACopyToSomeoneElse(t *testing.T) {
	r := ask("send", func(r *Request) { r.Signed = false })
	must(t, r, "2027-01-05", Event{Type: "who", On: "2027-01-05", Text: "x"})
	refuse(t, "unsigned", "signed", r.Take(Event{Type: "granted", On: "2027-01-05", By: "Rae"}, "TX", "2027-01-05"))
	if v := ask("send", func(r *Request) { r.ReceivedOn, r.Electronic = "2027-07-19", false }).Look("TX", "2027-07-19"); !strings.Contains(strings.Join(v.Do, " "), "authorization") {
		t.Errorf("a paper copy to someone else needs an authorization now: %v", v.Do)
	}
	if v := ask("send", func(r *Request) { r.ReceivedOn, r.Electronic = "2027-07-18", false }).Look("TX", "2027-07-19"); strings.Contains(strings.Join(v.Do, " "), "authorization") {
		t.Errorf("but not the day before: %v", v.Do)
	}
	refuse(t, "nowhere to send it", "to", ask("send", func(r *Request) { r.Address = " " }).Check("2027-01-05"))
}

func TestACorrection(t *testing.T) {
	r := ask("correct", nil)
	if v := r.Look("TX", "2027-01-05"); v.Next != "2027-03-05" {
		t.Error(v.Next)
	}
	must(t, r, "2027-02-01", Event{Type: "who", On: "2027-01-05", Text: "x"}, Event{Type: "refused", On: "2027-01-20", Text: "The chart is right", Ground: "right"})
	p := Ask{AgencyID: "BAY", TripID: "T1", Patient: r.Patient, To: "plan", Purpose: "payment"}
	if a := May(p, []*Request{r}, "TX", "2027-02-01"); a.Go != "yes" || len(a.Along) != 0 {
		t.Errorf("they did not say anything yet: %+v", a)
	}
	refuse(t, "an answer to nothing", "no_disagreement", r.Take(Event{Type: "answer_back", On: "2027-01-22", By: "Rae", Text: "No"}, "TX", "2027-02-01"))
	must(t, r, "2027-02-01", Event{Type: "disagrees", On: "2027-01-25", Text: "I could walk"}, Event{Type: "answer_back", On: "2027-01-28", Text: "Two crews wrote otherwise"})
	if v := r.Look("TX", "2027-02-01"); !v.Force || !strings.Contains(strings.Join(v.Do, ""), "copy of what we answered") {
		t.Errorf("%+v", v)
	}
	if a := May(p, []*Request{r}, "TX", "2027-02-01"); a.Go != "yes" || !slices.Equal(a.Along, []string{"R1"}) {
		t.Errorf("the disagreement has to go along: %+v", a)
	}
	g := ask("correct", nil)
	must(t, g, "2027-02-01", Event{Type: "who", On: "2027-01-05", Text: "x"}, Event{Type: "granted", On: "2027-01-20"})
	if v := g.Look("TX", "2027-02-01"); len(v.Do) != 1 {
		t.Errorf("%+v", v.Do)
	}
	must(t, g, "2027-02-01", Event{Type: "told", On: "2027-01-22", To: "Gulf Plan (made up)"})
	refuse(t, "a correction that was made", "not_refused", g.Take(Event{Type: "disagrees", On: "2027-01-25", By: "Rae", Text: "x"}, "TX", "2027-02-01"))
}

func TestLimits(t *testing.T) {
	paid := ask("limit", func(r *Request) {
		r.Plan, r.PaidAll, r.NotTold, r.TripIDs = "Gulf Plan (made up)", true, "", []string{"T1"}
	})
	must(t, paid, "2027-02-01", Event{Type: "who", On: "2027-01-05", Text: "x"})
	refuse(t, "one that must be agreed to", "must_agree", paid.Take(Event{Type: "refused", On: "2027-01-10", By: "Rae", Text: "No"}, "TX", "2027-02-01"))
	q := func(to, purpose, trip string, urgent bool) string {
		return May(Ask{AgencyID: "BAY", TripID: trip, Patient: Patient{Name: "MADEUP, PAT", DOB: "1950-01-02"}, To: to, Purpose: purpose, Urgent: urgent}, []*Request{paid}, "TX", "2027-02-01").Go
	}
	if g := q("plan", "payment", "T1", false); g != "ask" {
		t.Errorf("before the answer: %s", g)
	}
	must(t, paid, "2027-02-01", Event{Type: "granted", On: "2027-01-10"})
	if a, b, c, d := q("plan", "payment", "T1", false), q("plan", "payment", "T2", false), q("plan", "other", "T1", false), q("provider", "treatment", "T1", false); a != "no" || b != "yes" || c != "ask" || d != "yes" {
		t.Error(a, b, c, d)
	}
	for name, want := range map[string]string{"": "no", "gulf plan  (Made-Up)": "no", "Harbor Union": "ask"} {
		if a := May(Ask{TripID: "T1", Patient: Patient{Name: "Pat Madeup", DOB: "1950-01-02"}, To: "plan", Name: name, Purpose: "payment"}, []*Request{paid}, "TX", "2027-02-01"); a.Go != want {
			t.Errorf("the plan %q: %+v", name, a)
		}
	}
	refuse(t, "ended by us", "must_agree", paid.Take(Event{Type: "ended", On: "2027-01-20", By: "Rae", Text: "We changed our mind"}, "TX", "2027-02-01"))
	must(t, paid, "2027-02-01", Event{Type: "ended", On: "2027-01-20", To: "patient", Text: "Their letter of January 19"})
	if g := q("plan", "payment", "T1", false); g != "yes" {
		t.Errorf("after the patient ended it: %s", g)
	}
	brother := ask("limit", nil)
	must(t, brother, "2027-02-01", Event{Type: "who", On: "2027-01-05", Text: "x"}, Event{Type: "granted", On: "2027-01-10"})
	for urgent, want := range map[bool]string{false: "ask", true: "yes"} {
		if a := May(Ask{Patient: brother.Patient, To: "provider", Purpose: "treatment", Urgent: urgent}, []*Request{brother}, "TX", "2027-02-01"); a.Go != want || len(a.Why) != 1 {
			t.Errorf("emergency %v: %+v", urgent, a)
		}
	}
	// "No" is never softened by a later "ask".
	if a := May(Ask{Patient: brother.Patient, To: "plan", Purpose: "payment"}, []*Request{func() *Request { r := *paid; r.Events, r.TripIDs = r.Events[:2], nil; return &r }(), brother}, "TX", "2027-02-01"); a.Go != "no" {
		t.Errorf("%+v", a)
	}
}

func TestNewRequests(t *testing.T) {
	for what, c := range map[string]struct {
		code string
		r    *Request
	}{
		"tomorrow":                {"received_on", ask("copy", func(r *Request) { r.ReceivedOn = "2027-01-06" })},
		"no birth date":           {"dob", ask("copy", func(r *Request) { r.Patient.DOB = "" })},
		"born after it came":      {"dob", ask("copy", func(r *Request) { r.Patient.DOB = "2027-01-05" })},
		"from the dead":           {"asked_by", ask("copy", func(r *Request) { r.Patient.Died = "2026-12-01" })},
		"by nobody":               {"missing", ask("copy", func(r *Request) { r.AskedBy = "parent" })},
		"a kind there is not":     {"kind", ask("gift", nil)},
		"a correction of nothing": {"missing", ask("correct", func(r *Request) { r.What = " " })},
		"a limit on nobody":       {"limit", ask("limit", func(r *Request) { r.NotTold = "" })},
		"a book":                  {"too_long", ask("copy", func(r *Request) { r.What = strings.Repeat("x", 4001) })},
	} {
		refuse(t, what, c.code, c.r.Check("2027-01-05"))
	}
	for k := range Kinds {
		if err := ask(k, nil).Check("2027-01-05"); err != nil {
			t.Error(k, err)
		}
	}
	ana := Patient{Name: "Maria Ana Lopez", DOB: "1950-01-02"}
	for name, same := range map[string]bool{"Lopez, Maria A": true, "Maria Lopez": true, "Maria Eva Lopez": false, "Maria E. Lopez": false, "": false} {
		if ana.Same(Patient{Name: name, DOB: "1950-01-02"}) != same {
			t.Error("twins:", name)
		}
	}
	if (Patient{Name: "Kim Do"}).Same(Patient{Name: "Kim Do"}) {
		t.Error("without a birth date nobody is the same")
	}
	if (Patient{Name: "Kim Do", DOB: "1950-01-02"}).Same(Patient{Name: "Kim Le", DOB: "1950-01-02"}) {
		t.Error("Do is a name")
	}
	a := Patient{Name: "Doe-Smith, Jane A.", DOB: "1950-01-02"}
	for name, same := range map[string]bool{"jane smith": true, "JANE DOE SMITH": true, "Jane Smithe": false, "June Smith": false} {
		if a.Same(Patient{Name: name, DOB: "1950-01-02"}) != same || a.Same(Patient{Name: name, DOB: "1950-01-03"}) || a.Same(Patient{Name: name}) {
			t.Error(name)
		}
	}
}

func TestTheListOfWhoGotIt(t *testing.T) {
	r := ask("list", nil)
	s := func(on, to, basis string) Sent {
		return Sent{On: on, To: to, Basis: basis, What: "Run report", Why: "They asked", Patient: r.Patient}
	}
	all := []Sent{s("2027-01-04", "Sheriff", "police"), s("2021-01-04", "County health", "public_health"), s("2021-01-03", "Too old", "police"), s("2027-01-05", "Too new", "police"), s("2026-05-01", "Gulf Plan", "care_pay_run"),
		s("2025-02-01", "Judge", "court"), s("2025-03-01", "Judge", "court"), s("2025-04-01", "Judge", "court"), s("2026-01-01", "Wrong fax", "mistake")}
	l := MakeList(r, slices.Clone(all), nil, nil, "2027-01-10")
	got := []string{}
	for _, x := range l.Lines {
		got = append(got, fmt.Sprintf("%s %s %d %s", x.On, x.To, x.Times, x.LastOn))
	}
	if want := "2021-01-04 County health 1 |2025-02-01 Judge 3 2025-04-01|2026-01-01 Wrong fax 1 |2027-01-04 Sheriff 1 "; strings.Join(got, "|") != want || !l.Free || l.From != "2021-01-04" {
		t.Errorf("%s\n%s", strings.Join(got, "|"), want)
	}
	p := Pause{Patient: r.Patient, To: "SHERIFF", Official: "Sgt. Example", From: "2027-01-01", By: "Rae"}
	if err := p.Check("2027-01-10"); err != nil || p.Until != "2027-01-31" {
		t.Error(err, p.Until)
	}
	if l := MakeList(r, slices.Clone(all), []Pause{p}, nil, "2027-01-31"); len(l.Lines) != 3 || len(l.Staff) != 1 {
		t.Errorf("%+v", l)
	}
	if l := MakeList(r, slices.Clone(all), []Pause{p}, nil, "2027-02-01"); len(l.Lines) != 4 {
		t.Error("the pause is over")
	}
	long := Pause{Patient: r.Patient, To: "x", Official: "y", From: "2027-01-01", Until: "2027-03-01"}
	refuse(t, "by word for two months", "until", long.Check("2027-01-10"))
	if long.Written = true; long.Check("2027-01-10") != nil {
		t.Error("in writing it holds as long as they say")
	}
	for before, free := range map[string]bool{"2026-01-04": true, "2026-01-05": false, "2027-01-04": false} {
		if MakeList(r, nil, nil, []string{before}, "2027-01-10").Free != free {
			t.Errorf("a list on %s: free has to be %v", before, free)
		}
	}
	r.Since = "2026-01-01"
	if l := MakeList(r, slices.Clone(all), nil, nil, "2027-01-10"); len(l.Lines) != 2 {
		t.Errorf("a shorter time: %+v", l.Lines)
	}
}

// The list is worked out a second way, from random lines, one at a time.
func TestTheListAgainstASecondCount(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		r := ask("list", nil)
		all, want := []Sent{}, 0
		for i := range rnd.IntN(60) {
			b := law.Bases[rnd.IntN(len(law.Bases))]
			s := Sent{Seq: int64(i), On: law.Add("2020-06-01", rnd.IntN(2600)), To: string(rune('A' + rnd.IntN(3))), What: "x", Why: "y", Basis: b.ID}
			all = append(all, s)
			if b.Shown && s.On >= "2021-01-04" && s.On <= "2027-01-04" {
				want++
			}
		}
		got := 0
		for _, x := range MakeList(r, all, nil, nil, "2027-01-04").Lines {
			got += x.Times
			if x.Times > 1 != (x.LastOn != "") || x.LastOn != "" && x.LastOn < x.On {
				t.Fatalf("%+v", x)
			}
		}
		if got != want {
			t.Fatalf("%d lines, want %d", got, want)
		}
	}
}

func TestHowLongPapersAreKept(t *testing.T) {
	k := &Keeping{Years: 10, Age: 21, Lawyer: "Lee Example", StateLaw: "x", SetBy: "Rae", SetOn: "2026-12-01"}
	trip := Trip{AgencyID: "BAY", TripID: "T1", Patient: Patient{Name: "Pat Madeup", DOB: "1950-01-02"}, Service: "2020-02-29", Medicare: true, Closed: true}
	at := func(tr Trip, k *Keeping) Kept { return Until(tr, k, nil, nil, nil, "TX", "2027-01-05") }
	if got := at(trip, k); got.Until != "2030-03-01" {
		t.Error(got)
	}
	if got := at(trip, nil); got.Until != "" || len(got.Why) != 1 {
		t.Error("without a rule nothing may be destroyed:", got)
	}
	trip.Money = "2025-06-30"
	if got := at(trip, k); got.Until != "2031-06-30" {
		t.Error("6 years after the last payment is later:", got)
	}
	running := trip
	if running.Closed = false; at(running, k).Until != "" {
		t.Error("money may still move, so nobody can say")
	}
	child := trip
	child.Patient.DOB, child.Money = "2010-05-05", ""
	if got := at(child, k); got.Until != "2041-05-05" {
		t.Error("a child, until 21 and ten years more:", got)
	}
	child.Patient.DOB = "2002-02-28" // turned 18 the day before
	if got := at(child, k); got.Until != "2030-03-01" {
		t.Error("grown up on the day of the trip:", got)
	}
	child.Service = "2020-02-28" // their 18th birthday
	if got := at(child, k); got.Until != "2030-02-28" {
		t.Error("18 on the day itself:", got)
	}
	child.Patient.DOB = ""
	if got := at(child, k); got.Until != "" {
		t.Error("no birth date, no day:", got)
	}
	open := ask("copy", nil)
	b := &Breach{BreachID: "B1", FoundOn: "2027-01-01", People: []Person{{AgencyID: "BAY", TripIDs: []string{"T1"}}}}
	got := Until(trip, k, []Hold{{HoldID: "H1", AgencyID: "BAY", Why: "Lawsuit"}, {HoldID: "H2", AgencyID: "BAY", Why: "Over", EndedOn: "2026-01-01"}, {HoldID: "H3", AgencyID: "CDR", Why: "Other"}, {HoldID: "H4", AgencyID: "BAY", TripIDs: []string{"T9"}, Why: "Other trip"}}, []*Request{open}, []*Breach{b}, "TX", "2027-01-05")
	if len(got.Held) != 3 {
		t.Errorf("a lawsuit, a request and a breach hold it: %v", got.Held)
	}
	for _, bad := range []Keeping{{Years: 6, Age: 21, Lawyer: "x", StateLaw: "x"}, {Years: 10, Age: 17, Lawyer: "x", StateLaw: "x"}, {Years: 10, Age: 21, StateLaw: "x"}, {Years: 10, Age: 21, Lawyer: "x"}} {
		if bad.Check() == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
	lot := &Batch{MadeBy: "Rae Real"}
	refuse(t, "one person alone", "same_person", lot.Approve(" rae real", "2027-01-05"))
	if lot.Approve("Kim Other", "2027-01-05") != nil || lot.State() != "approved" {
		t.Error(lot)
	}
	refuse(t, "twice", "state", lot.Approve("Kim Other", "2027-01-05"))
}

func breach(n int, state string) *Breach {
	b := &Breach{BreachID: "B1", Title: "Laptop", What: "A laptop was stolen", FoundOn: "2027-01-10", Computer: true, Steps: "Watch your statements", Doing: "New locks", Contact: "555-010-0100"}
	for i := range n {
		b.People = append(b.People, Person{AgencyID: "BAY", Patient: Patient{Name: fmt.Sprint("P", i)}, State: state, Address: "1 Example Road", What: []string{"name"}})
	}
	return b
}

func TestBreaches(t *testing.T) {
	ags := map[string]Agency{"BAY": {AgencyID: "BAY", Name: "Bayline", TellDays: 5, WeTell: true}, "CDR": {AgencyID: "CDR", Name: "Cedar"}}
	on := func(b *Breach, today, what string) string {
		for _, d := range b.Look(ags, today).Due {
			if strings.Contains(d.What, what) {
				return d.On
			}
		}
		return ""
	}
	yes := BreachEvent{Type: "decided", On: "2027-01-12", By: "Rae", Result: "breach"}
	b := breach(249, "TX")
	if err := b.Take(yes, ags, "2027-01-12"); err != nil {
		t.Fatal(err)
	}
	if on(b, "2027-01-12", "Tell Bayline") != "2027-01-15" || on(b, "2027-01-12", "Write to the 249 people") != "2027-03-11" || on(b, "2027-01-12", "Secretary") != "2028-02-29" || on(b, "2027-01-12", "attorney general") != "" || on(b, "2027-01-12", "media") != "" {
		t.Errorf("%+v", b.Look(ags, "2027-01-12").Due)
	}
	for n, want := range map[int][3]string{250: {"2027-02-11", "2028-02-29", ""}, 499: {"2027-02-11", "2028-02-29", ""}, 500: {"2027-02-11", "2027-03-11", ""}, 501: {"2027-02-11", "2027-03-11", "2027-03-11"}} {
		b := breach(n, "TX")
		b.Take(yes, ags, "2027-01-12") //nolint:errcheck // the same as above
		if got := [3]string{on(b, "2027-01-12", "attorney general"), on(b, "2027-01-12", "Secretary"), on(b, "2027-01-12", "media")}; got != want {
			t.Errorf("%d people: %v, want %v", n, got, want)
		}
	}
	paper := breach(300, "TX")
	paper.Computer = false
	paper.Take(yes, ags, "2027-01-12") //nolint:errcheck // the same as above
	if on(paper, "2027-01-12", "attorney general") != "" {
		t.Error("the Texas law is about computerized records")
	}
	if big := breach(10_001, "OK"); on(big, "2027-01-12", "credit") != "" {
		t.Error("no Texans, no Texas law")
	}
	// Counted for each agency by itself, never together.
	two := breach(300, "TX")
	for i := range two.People[:150] {
		two.People[i].AgencyID = "CDR"
	}
	if on(two, "2027-01-12", "Tell Cedar") != "2027-03-11" || on(two, "2027-01-12", "Write to the 150 people of Cedar") != "" {
		t.Error("Cedar writes to its own")
	}
	// Police by word: 30 days, and nobody outside is told meanwhile.
	w := breach(3, "TX")
	w.Take(yes, ags, "2027-01-12") //nolint:errcheck // the same as above
	if err := w.Take(BreachEvent{Type: "wait", On: "2027-03-01", By: "Rae", Text: "Sgt. Example"}, ags, "2027-03-01"); err != nil || on(w, "2027-03-01", "Write to") != "2027-03-31" {
		t.Error(err, on(w, "2027-03-01", "Write to"))
	}
	refuse(t, "telling meanwhile", "wait", w.Take(BreachEvent{Type: "told", Who: "people", Agency: "BAY", On: "2027-03-05", By: "Rae", Text: "Mailing 1"}, ags, "2027-03-05"))
	refuse(t, "two months by word", "until", w.Take(BreachEvent{Type: "wait", On: "2027-03-01", Until: "2027-05-01", By: "Rae", Text: "Sgt. Example"}, ags, "2027-03-05"))

	refuse(t, "closed with work left", "open", b.Take(BreachEvent{Type: "closed", On: "2027-01-12", By: "Rae"}, ags, "2027-01-12"))
	b.Steps = ""
	refuse(t, "a letter without its parts", "letter", b.Take(BreachEvent{Type: "told", Who: "people", Agency: "BAY", On: "2027-01-12", By: "Rae", Text: "Mailing 1"}, ags, "2027-01-12"))
	b.Steps = "Watch your statements"
	refuse(t, "without proof", "missing", b.Take(BreachEvent{Type: "told", Who: "people", Agency: "BAY", On: "2027-01-12", By: "Rae"}, ags, "2027-01-12"))
	for _, who := range []string{"agency", "people", "hhs"} {
		if err := b.Take(BreachEvent{Type: "told", Who: who, Agency: "BAY", On: "2027-01-12", By: "Rae", Text: "Proof 1"}, ags, "2027-01-12"); err != nil {
			t.Fatal(err)
		}
	}
	refuse(t, "taking it back after the letters", "told", b.Take(BreachEvent{Type: "decided", Result: "exception", Except: "unread", Text: "Came back", On: "2027-01-12", By: "Rae"}, ags, "2027-01-12"))
	if err := b.Take(BreachEvent{Type: "closed", On: "2027-01-12", By: "Rae"}, ags, "2027-01-12"); err != nil || b.Look(ags, "2027-01-13").State != "closed" {
		t.Error(err)
	}
	refuse(t, "after it was closed", "closed", b.Take(yes, ags, "2027-01-12"))

	low := breach(1, "TX")
	refuse(t, "a low chance in one word", "factors", low.Take(BreachEvent{Type: "decided", Result: "low_chance", On: "2027-01-12", By: "Rae", Factors: map[string]string{"what": "Names only, no numbers", "who": "ok"}}, ags, "2027-01-12"))
	four := map[string]string{"what": "Names only, no numbers", "who": "Another clinic's nurse", "seen": "Opened, one page", "undone": "Shredded, she signed for it"}
	if err := low.Take(BreachEvent{Type: "decided", Result: "low_chance", On: "2027-01-12", By: "Rae", Factors: four}, ags, "2027-01-12"); err != nil {
		t.Fatal(err)
	}
	if v := low.Look(ags, "2027-06-01"); v.State != "no_breach" || v.Next != "" {
		t.Errorf("%+v", v)
	}
	refuse(t, "telling the government about nothing", "not_decided", low.Take(BreachEvent{Type: "told", Who: "hhs", Agency: "BAY", On: "2027-01-12", By: "Rae", Text: "x"}, ags, "2027-01-12"))
	// Undecided, the clock runs all the same.
	if v := breach(1, "TX").Look(ags, "2027-03-12"); v.Next != "2027-01-15" || !slices.ContainsFunc(v.Due, func(d Due) bool { return d.Source == "breach-people" && d.State == "missed" }) {
		t.Errorf("%+v", v.Due)
	}
	lost := breach(12, "TX")
	for i := range lost.People {
		lost.People[i].Address = ""
	}
	lost.People[0].Patient.Died = "2026-01-01"
	lost.Take(yes, ags, "2027-01-12") //nolint:errcheck // the same as above
	if v := lost.Look(ags, "2027-01-12"); !strings.Contains(strings.Join(v.Do, ""), "11 people cannot be reached") || !strings.Contains(strings.Join(v.Do, ""), "90 days") {
		t.Errorf("%+v", v.Do)
	}
}

// Whatever is typed in, in any order, nothing breaks: no answer twice, no more time
// twice, no day before the request, and the last day never moves past the longest one.
func TestAnyOrderOfEvents(t *testing.T) {
	rnd := rand.New(rand.NewPCG(3, 4))
	types, kinds := []string{"nonsense"}, []string{}
	for k := range Types {
		types = append(types, k)
	}
	for k := range Kinds {
		kinds = append(kinds, k)
	}
	slices.Sort(types)
	slices.Sort(kinds)
	taken := 0
	for range 20_000 {
		r := ask(kinds[rnd.IntN(len(kinds))], func(r *Request) { r.ReceivedOn = law.Add("2027-01-01", rnd.IntN(400)); r.PaidAll = rnd.IntN(2) == 0 })
		today := law.Add(r.ReceivedOn, rnd.IntN(120))
		for range 8 {
			e := Event{Type: types[rnd.IntN(len(types))], On: law.Add(r.ReceivedOn, rnd.IntN(125)-2), By: "Rae", Text: "x", Until: law.Add(r.ReceivedOn, rnd.IntN(100)), Ground: []string{"danger", "right", ""}[rnd.IntN(3)], Judge: []string{"A One", "B Two"}[rnd.IntN(2)], Part: rnd.IntN(3) == 0, To: []string{"", "patient"}[rnd.IntN(2)]}
			if r.Take(e, "TX", today) == nil {
				taken++
			}
		}
		answers, more := 0, 0
		for i, e := range r.Events {
			if e.Seq != i+1 || e.On < r.ReceivedOn || e.On > today {
				t.Fatalf("%+v", e)
			}
			switch e.Type {
			case "granted", "refused", "withdrawn":
				answers++
			case "more_time":
				more++
			}
		}
		if answers > 1 || more > 1 {
			t.Fatalf("%d answers, %d times more time: %+v", answers, more, r.Events)
		}
		v := r.Look("TX", today)
		if (v.State == "open") != (answers == 0) || v.State != "open" && v.Closed == "" {
			t.Fatalf("%+v", v)
		}
		for _, d := range v.Due {
			if law.Between(r.ReceivedOn, d.On) > 125 {
				t.Fatalf("%+v", d)
			}
		}
	}
	if taken < 20_000 {
		t.Errorf("only %d events were taken, so this tries too little", taken)
	}
}
