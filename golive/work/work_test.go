package work

import (
	"errors"
	"strings"
	"testing"
	"time"

	"loadedmile/golive/gather"
)

const today = "2027-01-10"

func yes(b bool) *bool { return &b }

func point(id, who string, must bool) Seen {
	return Seen{Point: gather.Point{ID: id, Part: "alpha", Text: "What about " + id + "?", Who: who, Must: must, Print: "p1"}}
}

func ev(seq int64, id, what, print string, n Note) Event {
	return Event{Seq: seq, At: time.Unix(seq, 0), By: "Tess", ID: id, What: what, Print: print, Note: n}
}

func TestStand(t *testing.T) {
	asked, answer, wrong := Note{Name: "Lee", On: "2027-01-02", AgainOn: "2027-01-10"}, Note{Name: "Lee", Text: "So.", Right: yes(true)}, Note{Name: "Lee", Text: "Not so.", Right: yes(false)}
	for _, c := range []struct {
		name   string
		seen   Seen
		events []Event
		state  string
		open   bool
		late   bool
	}{
		{"new", point("a", "lawyer", true), nil, "open", true, false},
		{"good to know", point("a", "know", false), nil, "know", false, false},
		{"asked, and it is time to ask again", point("a", "lawyer", true), []Event{ev(1, "a", "asked", "p1", asked)}, "asked", true, true},
		{"asked, tomorrow is early enough", point("a", "lawyer", true), []Event{ev(1, "a", "asked", "p1", Note{Name: "Lee", AgainOn: "2027-01-11"})}, "asked", true, false},
		{"settled", point("a", "lawyer", true), []Event{ev(1, "a", "asked", "p1", asked), ev(2, "a", "settled", "p1", answer)}, "settled", false, false},
		{"answered, and the program is wrong", point("a", "lawyer", true), []Event{ev(2, "a", "settled", "p1", wrong)}, "change", true, false},
		{"wrong, whatever the words say now", point("a", "lawyer", true), []Event{ev(2, "a", "settled", "p0", wrong)}, "change", true, false},
		{"changed after it", point("a", "lawyer", true), []Event{ev(2, "a", "settled", "p0", wrong), ev(3, "a", "fixed", "p1", Note{Text: "Done."})}, "settled", false, false},
		{"other words than on the day of the answer", point("a", "lawyer", true), []Event{ev(2, "a", "settled", "p0", answer)}, "changed", true, false},
		{"and the answer still holds", point("a", "lawyer", true), []Event{ev(2, "a", "settled", "p0", answer), ev(3, "a", "kept", "p1", Note{})}, "settled", false, false},
		{"accepted", point("a", "know", false), []Event{ev(2, "a", "accepted", "p1", Note{Text: "Fine."})}, "accepted", false, false},
		{"open again", point("a", "lawyer", true), []Event{ev(1, "a", "asked", "p1", asked), ev(2, "a", "settled", "p1", answer), ev(3, "a", "opened", "p1", Note{Text: "x"})}, "open", true, false},
		{"asked anew after an answer", point("a", "lawyer", true), []Event{ev(2, "a", "settled", "p1", answer), ev(3, "a", "asked", "p1", asked)}, "asked", true, true},
		{"moved to us", point("a", "know", false), []Event{ev(2, "a", "moved", "p1", Note{Who: "build", Must: yes(true)})}, "open", true, false},
		{"moved to what is good to know", point("a", "lawyer", true), []Event{ev(2, "a", "moved", "p1", Note{Who: "know", Must: yes(false)})}, "know", false, false},
		{"gone", Seen{Point: point("a", "lawyer", true).Point, Gone: true}, nil, "gone", false, false},
		{"a remark changes nothing", point("a", "lawyer", true), []Event{ev(2, "a", "noted", "p0", Note{Text: "x"})}, "open", true, false},
	} {
		v := Look([]Seen{c.seen}, c.events, today)
		it := v.Items[0]
		if it.State != c.state || it.Open != c.open || it.Late != c.late {
			t.Errorf("%s: %s, open %v, late %v", c.name, it.State, it.Open, it.Late)
		}
		if n := len(c.events); n > 0 && it.Last != c.events[n-1].Seq {
			t.Errorf("%s: the last is %d", c.name, it.Last)
		}
		if v.Ready != (it.State != "gone" && (!it.Open || !it.Must) || it.State == "gone") {
			t.Errorf("%s: ready %v", c.name, v.Ready)
		}
	}
	if Look(nil, nil, today).Ready {
		t.Error("an empty list is ready")
	}
}

func TestCount(t *testing.T) {
	seen := []Seen{point("a", "lawyer", true), point("b", "lawyer", false), point("c", "lawyer", true), point("d", "know", false), point("e", "payers", true), point("f", "payers", true)}
	seen = append(seen, Seen{Point: point("g", "lawyer", true).Point, Gone: true})
	v := Look(seen, []Event{
		ev(1, "a", "asked", "p1", Note{Name: "Lee"}), ev(2, "c", "asked", "p1", Note{Name: "Lee", AgainOn: "2027-01-05"}), ev(3, "a", "settled", "p1", Note{Right: yes(true)}), ev(3, "e", "accepted", "p1", Note{Text: "x"}),
		ev(4, "role:lawyer", "reach", "", Note{Name: "Lee"}), ev(5, "role:lawyer", "reach", "", Note{Name: "Kim"}),
	}, today)
	if v.All != (Count{Must: 4, MustOpen: 2, Later: 1, Asked: 1, Settled: 1, Accepted: 1, Late: 1, Know: 1}) {
		t.Errorf("%+v", v.All)
	}
	if v.Roles["lawyer"] != (Count{Must: 2, MustOpen: 1, Later: 1, Asked: 1, Settled: 1, Late: 1}) || v.Parts["alpha"] != v.All {
		t.Errorf("%+v", v.Roles)
	}
	if v.Reach["lawyer"].Name != "Kim" {
		t.Error("the last name counts")
	}
}

func TestTodo(t *testing.T) {
	seen := []Seen{point("a", "lawyer", true), point("b", "coder", true), point("c", "coder", true), point("d", "medicaid", true), point("e", "build", true), point("f", "payers", false), point("g", "payers", true), point("h", "medicaid", true)}
	v := Look(seen, []Event{
		ev(1, "a", "asked", "p1", Note{AgainOn: "2027-01-05"}), ev(2, "d", "settled", "p1", Note{Right: yes(false)}), ev(3, "g", "asked", "p1", Note{AgainOn: "2027-01-10"}), ev(4, "h", "settled", "p0", Note{Right: yes(true)}),
	}, today)
	got := []string{}
	for _, d := range v.Todo().To {
		got = append(got, d.Text+map[bool]string{true: " LATE"}[d.Late])
	}
	want := []string{
		"Ask again: Health care lawyer, about 1 question. LATE", "Ask again: Each health plan, about 1 question.", "Ask: Certified ambulance coder, 2 questions.",
		"Change the program: 1 answer from Texas Medicaid.", "Read again: 1 answer of Texas Medicaid. The program describes itself in other words now.", "Still to be built: 1 point.",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s", strings.Join(got, "\n"))
	}
}

func TestCheck(t *testing.T) {
	long := strings.Repeat("x", 4001)
	for _, c := range []struct {
		what string
		n    Note
		code string
	}{
		{"asked", Note{Name: " Lee ", Proof: "gone"}, ""}, {"asked", Note{}, "name"}, {"asked", Note{Name: "Lee", On: "2027-01-11"}, "date"}, {"asked", Note{Name: "Lee", On: "1/2/27"}, "date"},
		{"asked", Note{Name: "Lee", AgainOn: "2027-01-09"}, "date"}, {"asked", Note{Name: "Lee", AgainOn: today}, ""},
		{"settled", Note{Name: "Lee", Text: "So.", Proof: "Mail", Right: yes(false)}, ""}, {"settled", Note{Text: "So.", Proof: "Mail", Right: yes(true)}, "name"}, {"settled", Note{Name: "Lee", Proof: "Mail", Right: yes(true)}, "text"},
		{"settled", Note{Name: "Lee", Text: "So.", Proof: " ", Right: yes(true)}, "proof"}, {"settled", Note{Name: "Lee", Text: "So.", Proof: "Mail"}, "right"}, {"settled", Note{Name: "Lee", Text: "So.", Proof: "Mail", Right: yes(true), On: "2027-02-01"}, "date"},
		{"fixed", Note{}, "text"}, {"fixed", Note{Text: "x", On: "2028-01-01"}, "date"}, {"fixed", Note{Text: "x"}, ""},
		{"accepted", Note{}, "text"}, {"opened", Note{}, "text"}, {"noted", Note{}, "text"}, {"accepted", Note{Text: "x"}, ""},
		{"moved", Note{Who: "nobody", Must: yes(true)}, "who"}, {"moved", Note{Who: "lawyer"}, "must"}, {"moved", Note{Who: "lawyer", Must: yes(false)}, ""},
		{"kept", Note{}, ""}, {"reach", Note{}, "not_found"}, {"noted", Note{Text: long}, "too_long"},
	} {
		n := c.n
		err := n.Check(c.what, today)
		var r Refusal
		errors.As(err, &r)
		if r.Code != c.code || (err == nil) != (c.code == "") {
			t.Errorf("%s %+v: %v", c.what, c.n, err)
		}
	}
	n := Note{Name: " Lee ", Proof: "x", Right: yes(true)}
	if err := n.Check("asked", today); err != nil || n != (Note{Name: "Lee", On: today}) {
		t.Errorf("%+v", n)
	}
}

func TestMay(t *testing.T) {
	for _, c := range []struct {
		state, what string
		ok          bool
	}{{"gone", "settled", false}, {"gone", "noted", true}, {"open", "kept", false}, {"changed", "kept", true}, {"open", "opened", false}, {"asked", "opened", false}, {"settled", "opened", true}, {"accepted", "opened", true}, {"change", "opened", true}, {"know", "accepted", true}} {
		if err := (Item{State: c.state}).May(c.what); (err == nil) != c.ok {
			t.Errorf("%s when %s: %v", c.what, c.state, err)
		}
	}
}

func TestSheet(t *testing.T) {
	a, b, c, d, e := point("a", "lawyer", true), point("b", "lawyer", true), point("c", "lawyer", false), point("d", "lawyer", true), point("e", "lawyer", true)
	c.Text = strings.Repeat("a word or so ", 30)
	b.Part, a.Until, e.Part = "us", "It **waits**.", "beta"
	v := Look([]Seen{a, b, c, d, e}, []Event{ev(1, "d", "settled", "p1", Note{Right: yes(false)})}, today)
	parts := map[string]gather.About{"alpha": {Title: "Alpha", Text: strings.Repeat("word ", 30)}, "beta": {Title: "Beta"}}
	if g := v.Sheet("lawyer", false, parts); len(g) != 3 || len(g[0].Points) != 1 || g[1].About.Title != "Our own questions" {
		t.Errorf("%+v", g)
	}
	g := v.Sheet("lawyer", true, parts)
	if len(g[0].Points) != 2 {
		t.Errorf("%+v", g)
	}
	s := Text(*gather.RoleOf("lawyer"), Event{Note: Note{Name: "Lee"}}, g, today)
	for _, want := range []string{"For Lee\n", "are 4 points", "\nALPHA\nword", "\n1. What about a?\n   Until we know: It waits.\n   Our number: a\n   Answer:\n", "\n2. a word or", "\n3. What about b?", "\nBETA\n\n4. "} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
	for _, l := range strings.Split(s, "\n") {
		if len(l) > 78 {
			t.Errorf("%d letters: %s", len(l), l)
		}
	}
}
