package desk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/workspace/records"
	"loadedmile/workspace/sample"
)

const n = 20_000

func open(t testing.TB, path string) *Desk {
	t.Helper()
	d, err := Open(sample.Book{N: n}, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func first(t testing.TB, d *Desk, f Filter) Row {
	t.Helper()
	l := d.List(f, "msalinas", 0, 1)
	if len(l.Rows) == 0 {
		t.Fatalf("nothing in %+v", f)
	}
	return l.Rows[0]
}

func do(t testing.TB, d *Desk, who string, a Ask) *Result {
	t.Helper()
	r, err := d.Do(who, a)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func one(r Row) []Pick { return []Pick{{r.ItemID, r.State.Version}} }

func why(t *testing.T, err error, conflict bool, words string) {
	t.Helper()
	var no *Refused
	if !errors.As(err, &no) || no.Conflict != conflict || !strings.Contains(no.Why, words) {
		t.Fatalf("want a refusal with %q (conflict %v), got %v", words, conflict, err)
	}
}

func TestAnswerUndoAndTheJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "j.jsonl")
	d := open(t, path)
	before := d.List(Filter{}, "msalinas", 0, 500)
	r := first(t, d, Filter{Kind: "miles"})
	res := do(t, d, "msalinas", Ask{Kind: "answer", Items: one(r), AnswerID: "odometer", RequestID: "x"})
	if again := do(t, d, "msalinas", Ask{Kind: "answer", Items: one(r), AnswerID: "odometer", RequestID: "x"}); again.ChangeID != res.ChangeID {
		t.Fatal("the same request changed things twice")
	}
	_, err := d.Do("dreyes", Ask{Kind: "answer", Items: one(r), AnswerID: "charted"})
	why(t, err, true, "M. Salinas already answered this")
	if got := d.List(Filter{}, "msalinas", 0, 1).Total.Items; got != before.Total.Items-1 {
		t.Fatal("the inbox did not get shorter")
	}
	p, _ := d.Trip(r.AgencyID, r.TripID)
	if p.StatusNow.Status != "answered" || len(p.Done) != 1 || p.Done[0].UserID != "msalinas" {
		t.Fatalf("%+v %+v", p.StatusNow, p.Done)
	}
	do(t, d, "msalinas", Ask{Kind: "note", AgencyID: r.AgencyID, TripID: r.TripID, Text: "Called the crew"})

	// Half a line is what a power cut leaves.
	d.Close()
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"change_id":"change-3","ki`)
	f.Close()
	d = open(t, path)
	if p, _ := d.Trip(r.AgencyID, r.TripID); p.StatusNow.Status != "answered" || len(p.Notes) != 1 {
		t.Fatal("a restart forgot something")
	}
	u, err := d.Undo(nil, "msalinas", "", "") // the note
	if err != nil || !strings.Contains(u.Says, "note") {
		t.Fatal(u, err)
	}
	if _, err = d.Undo(nil, "msalinas", "", ""); err != nil { // the answer
		t.Fatal(err)
	}
	_, err = d.Undo(nil, "msalinas", "", "")
	why(t, err, true, "nothing to undo")
	d.Close()
	d = open(t, path)
	after := d.List(Filter{}, "msalinas", 0, 500)
	if after.Total != before.Total || !slices.EqualFunc(after.Rows, before.Rows, func(a, b Row) bool { return a.ItemID == b.ItemID && a.State.OwnerID == b.State.OwnerID }) {
		t.Fatal("undo did not put the inbox back as it was")
	}
	if p, _ := d.Trip(r.AgencyID, r.TripID); len(p.Notes) != 0 || len(p.Done) != 4 || !p.Done[0].Undone {
		t.Fatalf("the history must keep what was undone: %+v", p.Done)
	}
}

func TestTwoPeopleAtOnce(t *testing.T) {
	d := open(t, "")
	r := first(t, d, Filter{Kind: "level"})
	do(t, d, "dreyes", Ask{Kind: "assign", Items: one(r), OwnerID: map[bool]string{true: "kpham", false: "dreyes"}[r.State.OwnerID == "dreyes"]})
	_, err := d.Do("msalinas", Ask{Kind: "answer", Items: one(r), AnswerID: "bls"})
	why(t, err, true, "D. Reyes changed this while it was on your screen")

	// Undo never takes away what somebody else did afterwards.
	a := do(t, d, "msalinas", Ask{Kind: "park", Items: []Pick{{r.ItemID, 0}}, Until: "2027-01-09"})
	do(t, d, "dreyes", Ask{Kind: "unpark", Items: []Pick{{r.ItemID, 0}}})
	_, err = d.Undo(nil, "msalinas", a.ChangeID, "")
	why(t, err, true, "D. Reyes changed it after that")

	x := first(t, d, Filter{Kind: "far"})
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 40 {
		wg.Go(func() {
			if _, err := d.Do("kpham", Ask{Kind: "answer", Items: one(x), AnswerID: "needed-far"}); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			}
			d.List(Filter{}, "kpham", 0, 50)
		})
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d answers were taken for one item", won)
	}
}

func TestBulk(t *testing.T) {
	d := open(t, "")
	f := Filter{Kind: "credit"}
	all := d.List(f, "msalinas", 0, 500)
	_, err := d.Do("msalinas", Ask{Kind: "answer", AnswerID: "refund", Match: &Match{Filter: f, Expect: all.Total.Items + 1}})
	why(t, err, true, "The list changed")
	res := do(t, d, "msalinas", Ask{Kind: "answer", AnswerID: "refund", Match: &Match{Filter: f, Except: []string{all.Rows[0].ItemID}, Expect: all.Total.Items - 1}})
	if len(res.Changed) != all.Total.Items-1 || d.List(f, "msalinas", 0, 1).Total.Items != 1 {
		t.Fatal("the wrong number changed")
	}
	if u, err := d.Undo(nil, "msalinas", "", ""); err != nil || len(u.Changed) != all.Total.Items-1 {
		t.Fatal("one undo has to take the whole thing back", err)
	}
	births := d.List(Filter{Kind: "birth"}, "msalinas", 0, 500)
	_, err = d.Do("msalinas", Ask{Kind: "answer", AnswerID: "fix-birth", Typed: "1950-01-01", Match: &Match{Filter: Filter{Kind: "birth"}, Expect: births.Total.Items}})
	if births.Total.Items > 1 {
		why(t, err, false, "one at a time")
	}
	mixed := []Pick{{all.Rows[0].ItemID, 0}, {all.Rows[0].ItemID, 0}, {"nope", 0}}
	if r := do(t, d, "msalinas", Ask{Kind: "park", Until: "2027-01-08", Items: mixed}); len(r.Changed) != 1 || len(r.Skipped) != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestDaysAndTypedAnswers(t *testing.T) {
	d := open(t, "")
	r := first(t, d, Filter{Kind: "birth"})
	for typed, want := range map[string]string{"": "Type the birth date", "tomorrow": "not a date", "2099-01-01": "not a date"} {
		_, err := d.Do("msalinas", Ask{Kind: "answer", Items: one(r), AnswerID: "fix-birth", Typed: typed})
		why(t, err, false, want)
	}
	res := do(t, d, "msalinas", Ask{Kind: "answer", Items: one(r), AnswerID: "fix-birth", Typed: "1950-02-03"})
	if s := res.Changed[0].State; s.Typed != "1950-02-03" || s.Says != "Corrected the birth date: 1950-02-03" {
		t.Fatalf("%+v", s)
	}

	// Parking never sleeps through a deadline.
	due := first(t, d, Filter{Queue: "denials", Sort: "due"})
	p := do(t, d, "msalinas", Ask{Kind: "park", Items: one(due), Until: "2027-12-01"})
	if got, want := p.Changed[0].State.Until, addDays(due.Due, -3); got != want {
		t.Fatalf("parked until %s, want %s", got, want)
	}
	for _, bad := range []string{"", "2026-12-30", "soon", "2030-01-01"} {
		if _, err := d.Do("msalinas", Ask{Kind: "park", Items: one(first(t, d, Filter{})), Until: bad}); err == nil {
			t.Fatalf("parked until %q", bad)
		}
	}

	// What waits comes back by itself on its day.
	w := first(t, d, Filter{Kind: "no-answer"})
	do(t, d, "msalinas", Ask{Kind: "answer", Items: one(w), AnswerID: "called"})
	in := func() bool {
		return slices.ContainsFunc(d.List(Filter{Kind: "no-answer"}, "msalinas", 0, 500).Rows, func(r Row) bool { return r.ItemID == w.ItemID })
	}
	if in() {
		t.Fatal("still in the inbox")
	}
	d.about.AsOf = "2027-01-06"
	if !in() {
		t.Fatal("it did not come back after a week")
	}
}

func TestSecondLook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j")
	d := open(t, path)
	a, err := d.Activity(nil, "coded", "", "", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	x := a.Rows[0]
	ask := Ask{Kind: "flag", AgencyID: x.AgencyID, TripID: x.TripID, RecordID: x.RecordID, Text: "The miles look high."}
	r := do(t, d, "kpham", ask)
	_, err = d.Do("kpham", ask)
	why(t, err, true, "already marked")
	id := r.Changed[0].ItemID
	it, err := d.Item(id)
	if err != nil || it.Queue != "odd" || !strings.Contains(it.Item.Why, "The miles look high.") || len(it.Proof) != len(it.Item.Proof) {
		t.Fatalf("%+v %v", it, err)
	}
	if err := d.Reload(); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d = open(t, path)
	if _, err := d.Item(id); err != nil {
		t.Fatal("a restart lost the second look")
	}
	if _, err := d.Undo(nil, "kpham", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Item(id); err != ErrNoItem {
		t.Fatal("undo left it there")
	}
	do(t, d, "kpham", ask)
	if _, err := d.Item(id); err != nil {
		t.Fatal(err)
	}
}

func TestDecisionsLeaveAfterTheHold(t *testing.T) {
	d := open(t, "")
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	d.Now = func() time.Time { return now }
	l := d.List(Filter{Kind: "miles"}, "msalinas", 0, 3).Rows
	for _, r := range l {
		do(t, d, "msalinas", Ask{Kind: "answer", Items: one(r), AnswerID: "odometer"})
	}
	if _, err := d.Undo(nil, "msalinas", "change-2", ""); err != nil {
		t.Fatal(err)
	}
	if n, _ := d.Collect(); n != 0 || len(d.Decisions(0, 10)) != 0 {
		t.Fatal("an answer left before the hold was over")
	}
	now = now.Add(Hold + time.Second)
	if n, _ := d.Collect(); n != 3 {
		t.Fatal(n)
	}
	got := d.Decisions(0, 10)
	if len(got) != 2 || got[0].Seq != 1 || got[1].Seq != 3 || got[0].AnswerID != "odometer" || got[0].ClaimID != l[0].ClaimID {
		t.Fatalf("%+v", got)
	}
	if len(d.Decisions(1, 10)) != 1 {
		t.Fatal("reading on from a number does not work")
	}
	_, err := d.Undo(nil, "msalinas", "change-1", "")
	why(t, err, true, "too late")
}

func TestSearch(t *testing.T) {
	d := open(t, "")
	r := first(t, d, Filter{})
	find := func(q string) Hits { return d.Search(nil, q, "", "", 0, 5) }
	for _, q := range []string{r.TripID, r.ClaimID, strings.ToLower(r.ClaimID)} {
		if h := find(q); h.Total < 1 || h.Rows[0].TripID != r.TripID {
			t.Fatalf("%q did not find the trip first", q)
		}
	}
	p, _ := d.Trip(r.AgencyID, r.TripID)
	b := strings.Split(p.BirthDate, "-")
	for _, q := range []string{p.PatientName, p.BirthDate, strings.ReplaceAll(p.MemberID, "-", ""), b[1] + "/" + b[2] + "/" + b[0] + " " + strings.Split(p.PatientName, ",")[0]} {
		if h := d.Search(nil, q, p.AgencyID, "", 0, 500); !slices.ContainsFunc(h.Rows, func(x Hit) bool { return x.TripID == p.TripID }) {
			t.Errorf("%q did not find the trip", q)
		}
	}
	if find("").Total != n || find("zzzz").Total != 0 {
		t.Fatal("wrong totals")
	}
}

// Every line the ask box says links to something real, on every kind of trip.
func TestAskOnlySaysWhatIsSaved(t *testing.T) {
	d := open(t, "")
	qs := []string{"what is the deadline", "why was this denied?", "what was mailed to the patient", "what does he owe", "what did they pay", "how many miles", "is it signed", "what does the pcs say", "is there an authorization", "why a0427?", "when was it sent", "who covers her", "what is her birth date", "who was the crew", "blood pressure", "where did they go", "any notes", "what did the software do", "why is it stuck", "what happened"}
	if len(qs) != len(tripAsks) {
		t.Fatalf("%d questions for %d answers", len(qs), len(tripAsks))
	}
	rows := d.List(Filter{State: "all"}, "msalinas", 0, 500).Rows
	do(t, d, "msalinas", Ask{Kind: "answer", Items: one(rows[0]), AnswerID: d.items[rows[0].ItemID].Answers[0].AnswerID})
	do(t, d, "msalinas", Ask{Kind: "note", AgencyID: rows[1].AgencyID, TripID: rows[1].TripID, Text: "hello"})
	trips := [][2]string{}
	for _, r := range rows {
		trips = append(trips, [2]string{r.AgencyID, r.TripID})
	}
	for _, h := range d.Search(nil, "", "", "", 0, 300).Rows {
		trips = append(trips, [2]string{h.AgencyID, h.TripID})
	}
	for _, k := range trips {
		p, _ := d.Trip(k[0], k[1])
		notes := map[string]bool{}
		for _, x := range p.Notes {
			notes[x.ChangeID] = true
		}
		for i, q := range qs {
			r, err := d.Ask(Question{Text: q, AgencyID: k[0], TripID: k[1]}, "msalinas")
			if err != nil || !r.Answered || len(r.Lines) == 0 {
				t.Fatalf("%s %q: %+v %v", k, q, r, err)
			}
			if r.Understood != tripAsks[i].name {
				t.Fatalf("%q was read as %q, not %q", q, r.Understood, tripAsks[i].name)
			}
			for _, l := range r.Lines {
				if len(l.Links) == 0 || strings.Contains(l.Text, "%!") {
					t.Fatalf("%s %q: %+v", k, q, l)
				}
				for _, x := range l.Links {
					_, text, ok := p.Text(x.RecordID)
					if !ok && !notes[x.RecordID] || !strings.Contains(text, x.Quote) {
						t.Fatalf("%s %q links to %q with %q", k, q, x.RecordID, x.Quote)
					}
				}
			}
		}
	}
}

func TestAskCountsOrSaysNo(t *testing.T) {
	d := open(t, "")
	ask := func(q string) *Reply {
		t.Helper()
		r, err := d.Ask(Question{Text: q}, "msalinas")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for q, f := range map[string]Filter{
		"How many denials are waiting?":           {Queue: "denials"},
		"how much money is waiting at Bayline":    {AgencyID: "BAY"},
		"how many items are assigned to Pham?":    {Owner: "kpham"},
		"how many items are unassigned":           {Owner: "none"},
		"how many refunds from Medicare are open": {Queue: "money", Payer: "Medicare Part B"},
		"how many items are due this week":        {Due: "2027-01-06"},
		"how many are parked":                     {State: "parked"},
	} {
		r := ask(q)
		want := d.List(f, "msalinas", 0, 1).Total
		if !r.Answered || !strings.HasPrefix(r.Lines[0].Text, count(want.Items, "item")) || !strings.Contains(r.Lines[0].Text, records.Money(want.AmountCents)) {
			t.Errorf("%q: %+v, want %+v", q, r, want)
			continue
		}
		if got := d.List(*r.Lines[0].Links[0].Filter, "msalinas", 0, 1).Total; got != want {
			t.Errorf("%q links to a list of %v, not %v", q, got, want)
		}
	}
	for _, q := range []string{"how many denials did we win last month", "how many items are due Friday", "how many items for Aetna", "how many trips to the moon", "hello", "what is the capital of France"} {
		if r := ask(q); r.Answered {
			t.Errorf("%q was answered: %+v", q, r)
		}
	}
	for _, q := range []string{"which agency has the most denials", "what is the oldest denial", "what did the software do today", "how many trips are with the payer", "how many trips are closed at Gullwing"} {
		if r := ask(q); !r.Answered {
			t.Errorf("%q was not answered", q)
		}
	}
	if r := ask("why was Okonkwo denied"); r.Which == nil || r.Which.Total < 2 || r.Answered {
		t.Errorf("many people have that name, so it has to ask which: %+v", r)
	}
	x := first(t, d, Filter{Queue: "denials"})
	if r := ask("why was trip " + x.TripID + " denied?"); r.Trip == nil || r.Trip.TripID != x.TripID || !r.Answered {
		t.Errorf("%+v", r)
	}
	if r := ask("tell me about hopes for trip " + x.TripID); r.Answered {
		t.Errorf("%+v", r)
	}
}

func TestFileBook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.jsonl")
	f, _ := os.Create(path)
	if err := records.Write(f, sample.Book{N: 3000}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	b, err := records.OpenBook(path)
	if err != nil {
		t.Fatal(err)
	}
	d, err := Open(b, "")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := Open(sample.Book{N: 3000}, "")
	x, y := d.List(Filter{}, "msalinas", 0, 500), s.List(Filter{}, "msalinas", 0, 500)
	if fmt.Sprint(x) != fmt.Sprint(y) {
		t.Fatal("the file and the sample do not match")
	}
	r := first(t, d, Filter{})
	do(t, d, "msalinas", Ask{Kind: "park", Items: one(r), Until: "2027-01-05"})

	// A broken file never replaces a good one.
	os.WriteFile(path+"2", []byte("{\"as_of\":\"2026-12-31\"}\nnot json\n"), 0o600)
	os.Rename(path+"2", path)
	os.Chtimes(path, time.Now(), time.Now().Add(time.Hour))
	if _, err := b.Refresh(); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatal(err)
	}
	if b.About().AsOf != sample.AsOf {
		t.Fatal("the broken file was taken")
	}
}

func BenchmarkList(b *testing.B) {
	d, _ := Open(sample.Book{N: 100_000}, "")
	b.Run("inbox", func(b *testing.B) {
		for b.Loop() {
			d.List(Filter{}, "msalinas", 0, 100)
		}
	})
	b.Run("search", func(b *testing.B) {
		for b.Loop() {
			d.Search(nil, "okonkwo pearl", "", "", 0, 50)
		}
	})
	b.Run("ask", func(b *testing.B) {
		for b.Loop() {
			d.Ask(Question{Text: "why was Okonkwo denied"}, "msalinas")
		}
	})
}
