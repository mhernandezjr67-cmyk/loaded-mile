package need

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const why = "Left hip broken last week, cannot bear weight at all"

// every set of answers there is, with up to two needs
func every(f func(Answers)) {
	sets := [][]string{{}}
	for i, a := range Needs {
		sets = append(sets, []string{a.Key})
		for _, b := range Needs[i+1:] {
			sets = append(sets, []string{a.Key, b.Key})
		}
	}
	yn := []string{"yes", "no", "unsure"}
	for _, s := range yn {
		for _, u := range yn {
			for _, w := range yn {
				for _, n := range sets {
					for _, in := range []bool{false, true} {
						f(Answers{Sit: s, Up: u, Walk: w, Needs: n, Why: why, Lives: "here", Inpatient: in})
					}
				}
			}
		}
	}
}

// What must hold for every answer, whatever the code does to get there.
func TestAdviceForEveryAnswer(t *testing.T) {
	seen := map[string]int{}
	every(func(a Answers) {
		for _, to := range []string{"hospital", "nursing_home", "dialysis", "clinic", "home", "scene"} {
			d := Advise(&a, to)
			name := fmt.Sprintf("%+v to %s: %+v", a, to, d)
			seen[d.Vehicle+" "+d.Medicare]++
			unsure := a.Sit == "unsure" || a.Up == "unsure" || a.Walk == "unsure"
			level := "BLS"
			for _, n := range a.Needs {
				switch n {
				case "vent", "drip":
					level = "CCT"
				case "monitor", "iv":
					if level == "BLS" {
						level = "ALS"
					}
				}
			}
			switch {
			case unsure && d.Vehicle != Ask:
				t.Fatal("an unsure answer has to be settled first:", name)
			case d.Vehicle == Ask && len(d.Unclear) == 0, d.Vehicle != Ask && len(d.Unclear) > 0:
				t.Fatal("a question has to be said, and only then:", name)
			case d.Vehicle == Van && (a.Sit != "yes" || len(a.Needs) > 0 || d.Medicare != "no" || d.Level != "WC"):
				t.Fatal("a van is only for who can sit and needs nothing:", name)
			case d.Vehicle == Ambulance && d.Level != level:
				t.Fatal("the wrong level of care:", name)
			case d.Vehicle == Ambulance && a.Sit == "yes" && len(a.Needs) == 0:
				t.Fatal("an ambulance for somebody who can sit and needs nothing:", name)
			case d.Medicare == "likely" && (to == "clinic" || to == "scene" || a.Inpatient || !a.Confined() && len(a.Needs) == 0):
				t.Fatal("Medicare does not pay for this:", name)
			case (d.Medicare == "no" || d.Medicare == "doubtful") && d.Vehicle != Ask && len(d.Say) == 0:
				t.Fatal("somebody else pays, and nobody says so:", name)
			}
		}
	})
	for _, k := range []string{"ambulance likely", "ambulance doubtful", "ambulance no", "van no", "ask doubtful"} {
		if seen[k] == 0 {
			t.Error("never seen:", k, seen)
		}
	}
	if d := Advise(&Answers{Emergency: true}, "hospital"); d.Vehicle != Call {
		t.Error("an emergency is a call:", d)
	}
}

// The page may not lead anybody to an answer. So nothing people read before they answer names what follows.
func TestQuestionsDoNotCoach(t *testing.T) {
	for _, n := range Needs {
		for _, w := range []string{"medicare", "ambulance", "covered", "pay", "necess", "qualif", "confined"} {
			if strings.Contains(strings.ToLower(n.Words), w) {
				t.Errorf("%q tells what an answer leads to", n.Words)
			}
		}
	}
	for _, l := range (&Answers{Sit: "x", Up: "", Walk: "?", Lives: "", Weight: -1, Needs: []string{"cake"}, Why: "per facility"}).Check() {
		if strings.Contains(strings.ToLower(l), "ambulance") || strings.Contains(l, "confined") {
			t.Errorf("%q coaches", l)
		}
	}
}

func TestCheck(t *testing.T) {
	a := Answers{Sit: "no", Up: "no", Walk: "no", Why: why, Lives: "here"}
	if l := a.Check(); len(l) > 0 {
		t.Error(l)
	}
	for _, w := range []string{"", "dialysis", "dialysis dialysis dialysis dialysis dialysis dialysis", "per facility request", "... !!! ..."} {
		b := a
		if b.Why = w; len(b.Check()) != 1 {
			t.Errorf("%q is no description: %v", w, b.Check())
		}
	}
	bad := Answers{Sit: "maybe", Needs: []string{"cake"}, Weight: 1501}
	if l := bad.Check(); len(l) != 7 {
		t.Error(len(l), l)
	}
	a.Why = "Дуже слабка після операції на серці"
	if l := a.Check(); len(l) > 0 {
		t.Error("other alphabets count too:", l)
	}
}

// repeating again, straight from the words of the rule
func slowRepeating(days []string) bool {
	n := map[int]bool{}
	for _, d := range days {
		t, _ := time.Parse(time.DateOnly, d)
		n[int(t.Unix()/86400)] = true
	}
	for a := range n {
		in := 0
		for x := a; x < a+10; x++ {
			if n[x] {
				in++
			}
		}
		if in >= 3 {
			return true
		}
		week := func(w int) bool {
			for x := a + 7*w; x < a+7*w+7; x++ {
				if n[x] {
					return true
				}
			}
			return false
		}
		if week(0) && week(1) && week(2) {
			return true
		}
	}
	return false
}

func TestRepeating(t *testing.T) {
	d := func(l ...int) (out []string) {
		for _, x := range l {
			out = append(out, time.Date(2026, 3, 1+x, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
		}
		return out
	}
	for _, x := range []struct {
		days []int
		want bool
	}{{nil, false}, {[]int{0, 1}, false}, {[]int{0, 1, 9}, true}, {[]int{0, 1, 10}, false}, {[]int{0, 7, 14}, true}, {[]int{0, 13, 20}, true}, {[]int{0, 7, 21}, false}, {[]int{0, 14, 28}, false}, {[]int{40, 0, 47, 54}, true}} {
		if got := Repeating(d(x.days...)); got != x.want {
			t.Errorf("%v: %v", x.days, got)
		}
	}
	// every pattern in 18 days
	yes := 0
	for bits := range 1 << 18 {
		var l []int
		for i := range 18 {
			if bits>>i&1 == 1 {
				l = append(l, i)
			}
		}
		if len(l) > 5 { // it is always true then, and slow to try
			continue
		}
		days := d(l...)
		got, want := Repeating(days), slowRepeating(days)
		if got != want {
			t.Fatalf("days %v: %v, by the words of the rule %v", l, got, want)
		}
		if got {
			yes++
		}
	}
	if yes == 0 {
		t.Error("nothing repeated")
	}
}

func TestPaper(t *testing.T) {
	for _, x := range []struct {
		level, lives     string
		in, again        bool
		needed, dr, soon bool
	}{
		{"WC", "here", false, true, false, false, false}, {"BLS", "here", false, false, true, false, false}, {"BLS", "home", false, false, false, false, false}, {"BLS", "home", true, false, true, false, false},
		{"BLS", "home", false, true, true, true, true}, {"CCT", "elsewhere", false, true, true, true, true},
	} {
		p := PaperFor(x.level, x.lives, x.in, x.again)
		if p.Needed != x.needed || p.Physician != x.dr || p.Before != x.soon || p.Why == "" {
			t.Errorf("%+v: %+v", x, p)
		}
	}
}

func TestMaySign(t *testing.T) {
	now := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	one, many := PaperFor("BLS", "here", false, false), PaperFor("BLS", "here", false, true)
	full := Signer{Name: "Nora Sample", Credential: "RN", Employer: "facility", FirstHand: true, WhyNot: "In surgery today", Physician: "Dr. Sample"}
	none, done := time.Time{}, now.Add(-time.Hour)
	for _, c := range Credentials {
		s := full
		s.Credential = c.Key
		if w := MaySign(one, s, now, now, done); w != "" {
			t.Errorf("%s may sign: %s", c.Key, w)
		}
		if w := MaySign(many, s, now, now, none); (w == "") != Physician(c.Key) {
			t.Errorf("%s on rides that repeat: %q", c.Key, w)
		}
	}
	for name, change := range map[string]func(*Signer){"an EMT": func(s *Signer) { s.Credential = "EMT" }, "nobody": func(s *Signer) { s.Credential = "" }, "the ambulance": func(s *Signer) { s.Employer = "ambulance" }, "hearsay": func(s *Signer) { s.FirstHand = false }, "no reason": func(s *Signer) { s.WhyNot = "busy" }, "no physician": func(s *Signer) { s.Physician = " . " }} {
		s := full
		if change(&s); MaySign(one, s, now, now, none) == "" {
			t.Error("signed by", name)
		}
	}
	dr := Signer{Name: "Dr. Sample", Credential: "MD"}
	if MaySign(many, dr, now, now, done) == "" {
		t.Error("too late for rides that repeat")
	}
	if MaySign(Paper{}, dr, now, now, none) == "" {
		t.Error("signed what needs no signature")
	}
}

func TestLate(t *testing.T) {
	done := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	rn, md := Signer{Credential: "RN"}, Signer{Credential: "MD"}
	for _, x := range []struct {
		s    Signer
		wait time.Duration
		want string
	}{{rn, -time.Hour, ""}, {rn, 48 * time.Hour, ""}, {rn, 48*time.Hour + time.Second, "other than the physician"}, {md, 49 * time.Hour, "A person has to look"}, {md, 21 * 24 * time.Hour, "A person has to look"}, {rn, 21*24*time.Hour + time.Second, "21 days"}} {
		if l := Lateness(x.s, done.Add(x.wait), done); x.want == "" && l.Say != "" || !strings.Contains(l.Say, x.want) {
			t.Errorf("%s after %s: %q", x.s.Credential, x.wait, l.Say)
		}
	}
	if l := Lateness(rn, done, time.Time{}); l.Say != "" {
		t.Error("late before the ride:", l)
	}
	if g := Good(Paper{Physician: true}, "2026-01-15", "2026-01-20"); g != "2026-03-16" {
		t.Error("60 days:", g)
	}
	if g := Good(Paper{}, "2026-01-15", "2026-01-20"); g != "2026-01-20" {
		t.Error(g)
	}
}

// A certification says each answer, the way it was given, and nothing more.
func TestText(t *testing.T) {
	f := Facts{Patient: "Ada Sample", Born: "1940-02-03", From: "Cedar Grove", To: "Riverside Dialysis and back", When: "on March 2, 2026", By: "Nora Sample", ByRole: "Registered nurse", Facility: "Cedar Grove", Answered: "2026-03-01"}
	every(func(a Answers) {
		if a.Sit == "unsure" || a.Up == "unsure" || a.Walk == "unsure" {
			return
		}
		x := Text(&a, &f, Paper{Needed: true})
		for q, v := range map[string]string{"get out of bed without help": a.Up, "walk": a.Walk, "sit in a wheelchair the whole way": a.Sit} {
			yes, no := strings.Contains(x, "The patient can "+q+".\n"), strings.Contains(x, "The patient cannot "+q+".\n")
			if yes != (v == "yes") || no != (v == "no") {
				t.Fatalf("%s is %s, but it says\n%s", q, v, x)
			}
		}
		for _, n := range Needs {
			if strings.Contains(x, "  - "+n.Words+"\n") != slices.Contains(a.Needs, n.Key) {
				t.Fatalf("%v, but it says\n%s", a.Needs, x)
			}
		}
		if strings.Contains(strings.ToLower(x), "confined") {
			t.Fatal("nobody said confined to bed")
		}
	})
	a := Answers{Sit: "no", Up: "no", Walk: "no", Why: "  Broken hip,\n  cannot   sit "}
	x := Text(&a, &f, Paper{Physician: true})
	for _, w := range []string{"Ada Sample, born February 3, 1940", "\"Broken hip, cannot sit\"", "attending physician", "60 days", "On March 1, 2026, Nora Sample (Registered nurse) at Cedar Grove answered"} {
		if !strings.Contains(x, w) {
			t.Errorf("%q is missing in\n%s", w, x)
		}
	}
	if Oath(Signer{Credential: "MD"}) != "" || !strings.Contains(Oath(Signer{Credential: "RN", Employer: "physician", Physician: "Dr. X", WhyNot: "On leave"}), "I work for the attending physician") {
		t.Error("the oath")
	}
	b := a
	b.Why = "broken HIP, cannot sit"
	if !Same(&a, &b) {
		t.Error("spaces and capitals change nothing")
	}
	if b.Needs = []string{"iv"}; Same(&a, &b) {
		t.Error("a new need changes the patient")
	}
}
