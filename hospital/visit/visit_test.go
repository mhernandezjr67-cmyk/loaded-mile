package visit

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"loadedmile/hospital/hl7"
)

var stb = &Hospital{HospitalID: "STB", Name: "St. Brendan", Senders: []string{"STB"}, Plans: map[string]Plan{"MCRB": {"Medicare Part B", "medicare"}}}

// msg writes a message: time, event, and the rest as segments.
func msg(n int, at, event string, segs ...string) string {
	return strings.Join(append([]string{fmt.Sprintf(`MSH|^~\&|EPIC|STB|LM|BAY|%s||ADT^%s|C%04d|P|2.5.1`, at, event, n), "EVN|" + event + "|" + at}, segs...), "\r")
}

func ev(t *testing.T, h *Hospital, s string) *Event {
	t.Helper()
	m, err := hl7.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	e, err := From(m, h)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func pid(mrn, name string) string {
	return "PID|1||" + mrn + "^^^STB^MR~123-45-6789^^^SSA^SS||" + name + "||19430619|F||2106-3|12 Oak St^Apt 3^Houston^TX^77002^^H||(713)555-0142^PRN^PH|||W|BAP|A900|123-45-6789"
}

func pv1(class, visit, admit, left, code string) string {
	f := make([]string, 46)
	f[0], f[1], f[2], f[19], f[36], f[44], f[45] = "PV1", "1", class, visit, code, admit, left
	return strings.TrimRight(strings.Join(f, "|"), "|")
}

func in1(n int, plan, name, group, holder, rel, policy string) string {
	f := make([]string, 50)
	f[0], f[1], f[2], f[4], f[8], f[16], f[17], f[36] = "IN1", fmt.Sprint(n), plan, name, group, holder, rel, policy
	return strings.TrimRight(strings.Join(f, "|"), "|")
}

func story() []string {
	return []string{
		msg(1, "20261220143000", "A04", pid("778812", "TRAUMA^ZULU"), pv1("E", "V100", "20261220142800", "", "")),
		msg(2, "20261220150000", "A08", pid("778812", "Ravenel^Minerva^J"), pv1("E", "V100", "20261220142800", "", ""), in1(1, "SELF", "Self Pay", "", "", "", "")),
		msg(3, "20261220170000", "A40", pid("550001", "Ravenel^Minerva^J"), "MRG|778812^^^STB^MR"),
		msg(4, "20261220190000", "A06", pid("550001", "Ravenel^Minerva^J"), pv1("I", "V100", "20261220142800", "", ""), in1(2, "", "Mutual of Omaha Medicare Supplement", "G7", "", "SEL", "88-7731"), in1(1, "MCRB", "MCR", "", "", "SEL", "1EG4-TE5-MK73")),
		msg(5, "20261222110000", "A03", pid("550001", "Ravenel^Minerva^J"), pv1("I", "V100", "20261220142800", "20261222104500", "03")),
		msg(6, "20261223090000", "A31", pid("550001", "Ravenel^Minerva^J")+"\rPV1|1|N"),
	}
}

func TestStory(t *testing.T) {
	var es []*Event
	for _, s := range story() {
		es = append(es, ev(t, stb, s))
	}
	vs := All("STB", stb.Place(), es)
	if len(vs) != 1 {
		b, _ := json.MarshalIndent(vs, "", " ")
		t.Fatal(string(b))
	}
	v := vs[0]
	if v.MRN != "550001" || v.Number != "V100" || v.Person.Last != "Ravenel" || v.Status != "left" || v.LeftTo != "nursing home" || v.Discharge != "2026-12-22T10:45:00-06:00" {
		t.Fatalf("%+v", v)
	}
	if len(v.Spells) != 2 || v.Spells[0].Kind != "emergency" || v.Spells[0].To != "2026-12-20T19:00:00-06:00" || v.Spells[1].Kind != "inpatient" || v.Spells[1].To != v.Discharge {
		t.Fatalf("%+v", v.Spells)
	}
	if len(v.Cards) != 2 || v.Cards[0].Kind != "medicare" || v.Cards[0].Member != "1EG4TE5MK73" || v.Cards[1].Kind != "medicare_supplement" || v.Cards[1].Group != "G7" {
		t.Fatalf("%+v", v.Cards)
	}
	if v.Person.Phone != "713-555-0142" || v.Person.Address.Street != "12 Oak St, Apt 3" {
		t.Fatalf("%+v", v.Person)
	}
	// Nothing that has no business here may be kept.
	b, _ := json.Marshal(es)
	for _, no := range []string{"123-45-6789", "2106-3", "BAP"} {
		if strings.Contains(string(b), no) {
			t.Error("kept", no)
		}
	}
	// In any order, and with copies, the answer is the same.
	want, _ := json.Marshal(v)
	for i := range 500 {
		mixed := append([]*Event{}, es...)
		mixed = append(mixed, es[i%len(es)])
		rand.Shuffle(len(mixed), func(a, b int) { mixed[a], mixed[b] = mixed[b], mixed[a] })
		got, _ := json.Marshal(One("STB", stb.Place(), "V100", mixed))
		if string(got) != string(want) {
			t.Fatalf("another order gives\n%s\nnot\n%s", got, want)
		}
	}
}

func TestMistakesTakenBack(t *testing.T) {
	p := pid("1", "Doe^Ana")
	fold := func(l ...string) *Visit {
		var es []*Event
		for _, s := range l {
			es = append(es, ev(t, stb, s))
		}
		return One("STB", stb.Place(), "V1", es)
	}
	er := msg(1, "20260701100000", "A04", p, pv1("E", "V1", "20260701100000", "", ""))
	in := msg(2, "20260701120000", "A06", p, pv1("I", "V1", "20260701100000", "", ""))
	if v := fold(er, in, msg(3, "20260701130000", "A11", p, pv1("I", "V1", "", "", ""))); v.Status != "here" || len(v.Spells) != 1 || v.Spells[0].Kind != "emergency" || v.Spells[0].To != "" {
		t.Fatalf("%+v", v)
	}
	if v := fold(er, msg(3, "20260701130000", "A11", p, pv1("E", "V1", "", "", ""))); v.Status != "cancelled" {
		t.Fatalf("%+v", v)
	}
	out := msg(4, "20260703130000", "A03", p, pv1("I", "V1", "", "20260703125500", "20"))
	if v := fold(er, in, out); v.Person.Died != "2026-07-03T12:55:00-05:00" {
		t.Fatalf("%+v", v.Person)
	}
	if v := fold(er, in, out, msg(5, "20260703140000", "A13", p, pv1("I", "V1", "", "", ""))); v.Status != "here" || v.Discharge != "" || v.Person.Died != "" || v.Spells[1].To != "" {
		t.Fatalf("%+v", v)
	}
	// Changed from inpatient to observation after the patient had gone.
	if v := fold(er, in, msg(4, "20260703130000", "A03", p, pv1("I", "V1", "", "20260703125500", "01")), msg(6, "20260705100000", "A08", p, pv1("OBS", "V1", "", "20260703125500", "01"))); len(v.Spells) != 2 || v.Spells[1].Kind != "observation" || v.Spells[1].To != v.Discharge {
		t.Fatalf("%+v", v.Spells)
	}
	if v := fold(er, msg(7, "20260701110000", "A08", strings.Replace(p, "(713)555-0142^PRN^PH", `""`, 1), pv1("E", "V1", "", "", ""))); v.Person.Phone != "" {
		t.Fatal(v.Person.Phone)
	}
}

func TestNotUsed(t *testing.T) {
	for s, want := range map[string]Skip{
		msg(1, "20260701100000", "A20", pid("1", "A^B")):                                         NotAboutVisits,
		strings.Replace(msg(1, "20260701100000", "A08", pid("1", "A^B")), "|P|2.5", "|T|2.5", 1): OnlyATest,
		msg(1, "20260701100000", "A08", pid("1", "ZZTEST^Ann")):                                  TestPatient,
	} {
		m, _ := hl7.Parse([]byte(s))
		_, err := From(m, stb)
		var k Skip
		if !errors.As(err, &k) || k != want {
			t.Errorf("%v, want %v", err, want)
		}
	}
	for _, s := range []string{msg(1, "", "A08", pid("1", "A^B")), msg(1, "20260701", "A08"), msg(1, "20260701", "A08", "PID|1||||A^B")} {
		m, _ := hl7.Parse([]byte(s))
		_, err := From(m, stb)
		var b Bad
		if !errors.As(err, &b) {
			t.Errorf("%v", err)
		}
	}
}

func TestGuess(t *testing.T) {
	for _, x := range [][3]string{
		{"Medicare Part B", "", "medicare"}, {"MEDICARE A AND B", "", "medicare"}, {"AETNA MEDICARE ADVANTAGE", "", "medicare_advantage"}, {"Humana Gold Plus Medicare HMO", "", "medicare_advantage"}, {"UHC MEDICARE COMPLETE", "", "medicare_advantage"},
		{"BCBS TX MEDICARE SUPPLEMENT PLAN G", "", "medicare_supplement"}, {"TMHP", "", "texas_medicaid"}, {"SUPERIOR STAR PLUS", "", "texas_medicaid"}, {"MEDICAID", "512345678", "texas_medicaid"}, {"LOUISIANA MEDICAID", "", "other_medicaid"},
		{"BLUE CROSS BLUE SHIELD OF TEXAS", "", "commercial"}, {"SELF PAY", "", "none"}, {"Texas Mutual", "", "workers_comp"}, {"MVA PENDING", "", "liability"}, {"STATE FARM AUTO PIP", "", "auto_no_fault"}, {"VA OPTUM CCN", "", "va"},
		{"", "1EG4TE5MK73", "medicare"}, {"", "", "unknown"}, {"SCOTT AND WHITE HEALTH PLAN", "", "commercial"}, {"STAR INSURANCE CO", "", "commercial"},
	} {
		if g := Guess(x[0], x[1]); g != x[2] {
			t.Errorf("%s: %s, want %s", x[0], g, x[2])
		}
	}
	e := ev(t, stb, msg(1, "20260701100000", "A08", pid("1", "Lopez^Eva"), pv1("E", "V1", "", "", ""), in1(1, "X", "AETNA", "", "Lopez^Raul", "SPO", "PENDING"), in1(2, "Y", "TMHP", "", "Lopez^Eva", "SEL", "512345678")))
	if c := e.Cards[0]; c.Member != "" || len(c.Notes) != 1 || c.Holder != "Lopez, Raul" || c.Relation != "spouse" {
		t.Fatalf("%+v", c)
	}
	if c := e.Cards[1]; c.Holder != "" || c.Kind != "texas_medicaid" {
		t.Fatalf("%+v", c)
	}
}

func TestUnnamed(t *testing.T) {
	for _, x := range []struct {
		l, f string
		want bool
	}{{"Doe", "John", true}, {"Doe", "Marcus", false}, {"TRAUMA", "ZULU", true}, {"Smith", "BABY BOY", true}, {"Unknown", "Male", true}, {"Garcia", "Ana", false}, {"", "", true}, {"Edwards", "Edna", false}} {
		if g := (&Person{Last: x.l, First: x.f}).Unnamed(); g != x.want {
			t.Errorf("%s %s: %v", x.l, x.f, g)
		}
	}
}
