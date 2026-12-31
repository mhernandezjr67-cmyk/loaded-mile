package chart_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"loadedmile/charting/chart"
	"loadedmile/charting/sample"
)

var now = time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

func ev(n int, device, kind string, changes ...chart.Change) chart.Event {
	return chart.Event{EventID: fmt.Sprintf("%08x-0000-4000-8000-000000000000", n), AgencyID: "BAY", TripID: "T-1", DeviceID: device, UserID: "BAY-101", Kind: kind, MadeAt: "2026-12-30T10:00:00-06:00", Changes: changes}
}
func set(path string, v any, replaces ...string) chart.Change {
	return chart.Change{Path: path, Value: v, Replaces: replaces}
}
func fold(events ...chart.Event) *chart.State { return chart.Fold(sample.Records(events), now) }

func TestLaterEntryReplacesTheOneItSaw(t *testing.T) {
	a := ev(1, "A", "edit", set("patient/last_name", "Smith"))
	b := ev(2, "B", "edit", set("patient/last_name", "Smyth", a.EventID))
	for _, s := range []*chart.State{fold(a, b), fold(b, a)} {
		if s.Str("patient/last_name") != "Smyth" || len(s.Conflicts) != 0 {
			t.Fatalf("got %q with %v", s.Str("patient/last_name"), s.Conflicts)
		}
	}
}

func TestTwoTabletsSameFieldKeepsBoth(t *testing.T) {
	a := ev(1, "A", "edit", set("mileage/odo_scene", 100.0))
	b := ev(2, "B", "edit", set("mileage/odo_scene", 200.0))
	s := fold(a, b)
	if len(s.Conflicts) != 1 || len(s.Conflicts[0].Heads) != 2 {
		t.Fatalf("both readings should be kept and shown: %+v", s.Conflicts)
	}
	if s.Needed[0].Paths[0] != "mileage/odo_scene" {
		t.Fatalf("closing should wait for the choice: %+v", s.Needed)
	}
	c := ev(3, "A", "edit", set("mileage/odo_scene", 200.0, a.EventID, b.EventID))
	if s = fold(a, b, c); len(s.Conflicts) != 0 || s.Values["mileage/odo_scene"] != 200.0 {
		t.Fatalf("choosing should settle it: %+v", s.Conflicts)
	}
	if s = fold(a, ev(4, "B", "edit", set("mileage/odo_scene", 100.0))); len(s.Conflicts) != 0 {
		t.Fatal("the same value twice is not a disagreement")
	}
}

func TestEditsGiveTheSameChartInAnyOrder(t *testing.T) {
	var all []chart.Event
	r := rand.New(rand.NewSource(7))
	paths := []string{"patient/last_name", "patient/first_name", "vitals/aaaa/hr", "vitals/bbbb/hr", "narrative/text", "vitals/aaaa/removed"}
	last := map[string]string{}
	for i := 1; i <= 120; i++ {
		p := paths[r.Intn(len(paths))]
		dev := string(rune('A' + r.Intn(3)))
		var v any = fmt.Sprint("v", r.Intn(4))
		if strings.HasSuffix(p, "/hr") {
			v = float64(r.Intn(4))
		}
		c := set(p, v)
		if id := last[dev+p]; id != "" {
			c.Replaces = []string{id}
		}
		e := ev(i, dev, "edit", c)
		last[dev+p] = e.EventID
		all = append(all, e)
	}
	strip := func(s *chart.State) string {
		m := map[string][]string{}
		for _, c := range s.Conflicts {
			for _, h := range c.Heads {
				m[c.Path] = append(m[c.Path], h.EventID)
			}
		}
		for p, v := range s.Versions {
			m["v "+p] = append([]string{}, v...)
		}
		for _, v := range m {
			sortStrings(v)
		}
		b, _ := json.Marshal([]any{m, s.Items, s.Removed})
		return string(b)
	}
	want := strip(fold(all...))
	for range 50 {
		r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		if got := strip(fold(all...)); got != want {
			t.Fatalf("order changed the chart\n%s\n%s", want, got)
		}
	}
}

func sortStrings(v []string) {
	for i := range v {
		for j := i + 1; j < len(v); j++ {
			if v[j] < v[i] {
				v[i], v[j] = v[j], v[i]
			}
		}
	}
}

func TestRemovedOnOneTabletChangedOnAnother(t *testing.T) {
	a := ev(1, "A", "edit", set("vitals/aaaa/hr", 80.0))
	rm := ev(2, "A", "edit", set("vitals/aaaa/removed", "Wrong patient", a.EventID))
	if s := fold(a, rm); len(s.Items["vitals"]) != 0 || len(s.Removed) != 1 || len(s.Conflicts) != 0 {
		t.Fatalf("plain removal: %+v", s)
	}
	b := ev(3, "B", "edit", set("vitals/aaaa/sbp", 120.0))
	s := fold(a, rm, b)
	if len(s.Conflicts) != 1 || s.Conflicts[0].Kind != "removed_and_changed" || len(s.Items["vitals"]) != 1 {
		t.Fatalf("a removal must not hide an entry it never saw: %+v", s.Conflicts)
	}
	again := ev(4, "A", "edit", set("vitals/aaaa/removed", "Wrong patient", rm.EventID, a.EventID, b.EventID))
	if s = fold(a, rm, b, again); len(s.Conflicts) != 0 || len(s.Items["vitals"]) != 0 {
		t.Fatalf("removing again after seeing it settles it: %+v", s.Conflicts)
	}
	keep := ev(5, "A", "edit", set("vitals/aaaa/removed", nil, rm.EventID))
	if s = fold(a, rm, b, keep); len(s.Conflicts) != 0 || len(s.Items["vitals"]) != 1 {
		t.Fatalf("keeping it settles it: %+v", s.Conflicts)
	}
}

func TestLockedChartDoesNotChangeByItself(t *testing.T) {
	a := ev(1, "A", "edit", set("patient/last_name", "Smith"))
	cl := ev(2, "A", "close")
	cl.Includes = []string{a.EventID}
	late := ev(3, "B", "edit", set("patient/last_name", "Jones"), set("vitals/bbbb/hr", 90.0))
	for _, s := range []*chart.State{fold(a, cl, late), fold(a, late, cl)} {
		if s.Status != "finished" || s.Str("patient/last_name") != "Smith" || len(s.Items["vitals"]) != 0 {
			t.Fatalf("the locked chart changed: %+v", s.Values)
		}
		if len(s.Late) != 1 || s.Late[0].Decision != "waiting" || len(s.Late[0].Changes) != 2 {
			t.Fatalf("the late entry must be kept and shown: %+v", s.Late)
		}
	}
	ok := ev(4, "A", "amend", set("vitals/bbbb/hr", 90.0))
	ok.Reason, ok.Settles = "Partner's vital signs", []string{late.EventID}
	s := fold(a, cl, late, ok)
	if s.Late[0].Decision != "accepted" || s.Values["vitals/bbbb/hr"] != 90.0 || s.Str("patient/last_name") != "Smith" {
		t.Fatalf("accepting should add only what was accepted: %+v", s.Late)
	}
	no := ev(5, "A", "amend")
	no.Reason, no.Settles = "Another patient", []string{late.EventID}
	if s = fold(a, cl, late, no); s.Late[0].Decision != "left_out" || len(s.Late[0].Changes) != 2 {
		t.Fatalf("leaving it out must still keep it: %+v", s.Late)
	}
	second := ev(6, "B", "close")
	second.Includes = []string{a.EventID, late.EventID}
	if s = fold(a, cl, late, second); s.Closing.EventID != cl.EventID || s.Str("patient/last_name") != "Smith" {
		t.Fatal("the first closing to arrive is the one that counts")
	}
	short := ev(7, "A", "close")
	short.Includes = []string{a.EventID, late.EventID}
	if s = fold(a, short); len(s.Missing) != 1 || !reflect.DeepEqual(s.Review(), []string{"entries_not_received"}) {
		t.Fatalf("an entry that never arrived must be reported: %+v", s.Missing)
	}
}

func TestAmendmentShowsWhoWhenWhyAndBothValues(t *testing.T) {
	a := ev(1, "A", "edit", set("mileage/odo_end", 10.0))
	cl := ev(2, "A", "close")
	cl.Includes = []string{a.EventID}
	am := ev(3, "A", "amend", set("mileage/odo_end", 11.0, a.EventID))
	am.Reason = "Misread"
	s := fold(a, cl, am)
	x := s.Amendments[0]
	if x.UserID != "BAY-101" || x.MadeAt == "" || x.Reason != "Misread" || x.Changes[0].From != 10.0 || x.Changes[0].To != 11.0 || s.Values["mileage/odo_end"] != 11.0 {
		t.Fatalf("%+v", x)
	}
	am2 := ev(4, "B", "amend", set("mileage/odo_end", 12.0, a.EventID))
	am2.Reason = "Also misread"
	if s = fold(a, cl, am, am2); len(s.Conflicts) != 1 || s.Review()[0] != "conflicts" {
		t.Fatalf("two amendments that disagree must be shown: %+v", s.Conflicts)
	}
}

func TestValidate(t *testing.T) {
	good := ev(1, "A", "edit", set("patient/last_name", "Smith"))
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := map[string]chart.Event{
		"no reason":       ev(2, "A", "amend", set("patient/last_name", "x")),
		"unknown field":   ev(2, "A", "edit", set("patient/ssn", "x")),
		"unknown code":    ev(2, "A", "edit", set("patient/sex", "x")),
		"text as number":  ev(2, "A", "edit", set("vitals/aaaa/hr", "80")),
		"too many places": ev(2, "A", "edit", set("mileage/odo_end", 10.25)),
		"out of range":    ev(2, "A", "edit", set("vitals/aaaa/spo2", 101.0)),
		"bad date":        ev(2, "A", "edit", set("patient/birth_date", "12/30/1950")),
		"time, no zone":   ev(2, "A", "edit", set("times/at_scene", "2026-12-30T10:00")),
		"twice":           ev(2, "A", "edit", set("patient/last_name", "x"), set("patient/last_name", "y")),
		"close + change":  ev(2, "A", "close", set("patient/last_name", "x")),
		"bad item":        ev(2, "A", "edit", set("vitals/A B/hr", 80.0)),
		"control char":    ev(2, "A", "edit", set("narrative/text", "a\x01b")),
		"empty text":      ev(2, "A", "edit", set("narrative/text", "  ")),
	}
	for name, e := range bad {
		if e.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, n := range []float64{0.1, 48213.4, 999999.9, 0.3, 123456.7} {
		if err := chart.CheckValue("mileage/odo_end", n); err != nil {
			t.Errorf("%v: %v", n, err)
		}
	}
}

func TestLoadedMiles(t *testing.T) {
	s := fold(ev(1, "A", "edit", set("mileage/odo_scene", 48213.4), set("mileage/odo_destination", 48219.8)))
	if *s.Miles != 6.4 || s.MilesFrom != "odometer" {
		t.Fatalf("%v %s", *s.Miles, s.MilesFrom)
	}
	if s = fold(ev(1, "A", "edit", set("mileage/odo_scene", 9.0), set("mileage/odo_destination", 5.0), set("mileage/trip_meter", 4.0))); s.Miles != nil {
		t.Fatal("readings that go backwards must not become a mileage")
	}
	if s = fold(ev(1, "A", "edit", set("mileage/trip_meter", 4.2))); *s.Miles != 4.2 || s.MilesFrom != "trip_meter" {
		t.Fatal("trip meter should be used when the odometer is blank")
	}
}

// ids lists the questions a set of changes raises on top of a clean sample.
func ask(t *testing.T, n int, pairs ...any) string {
	t.Helper()
	s := sample.Charts()[n]
	var keep []chart.Event
	for _, e := range s.Events {
		if e.Kind == "edit" {
			keep = append(keep, e)
		}
	}
	s.Events = keep
	s.Set(pairs...)
	var out []string
	for _, q := range chart.Fold(sample.Records(s.Events), now).Questions {
		out = append(out, q.ID+" "+q.Text)
	}
	return strings.Join(out, "\n")
}

func TestMissingAndConflictingFacts(t *testing.T) {
	if got := ask(t, 0, "trip/run_number", "26-104417"); got != "" {
		t.Fatalf("a complete chart should raise nothing:\n%s", got)
	}
	for _, c := range []struct {
		chart int
		want  string
		set   []any
	}{
		{0, "missing:patient/birth_date", []any{"patient/birth_date", nil}},
		{0, "missing:mileage/odo_destination", []any{"mileage/odo_destination", nil}},
		{0, "missing:mileage/odo_scene", []any{"mileage/odo_destination", nil, "mileage/odo_scene", nil}},
		{0, "conflict:mileage/odo_destination", []any{"mileage/odo_destination", 48000.0}},
		{0, "conflict:mileage/trip_meter", []any{"mileage/trip_meter", 9.0}},
		{0, "conflict:mileage:speed", []any{"mileage/odo_destination", 48300.0, "mileage/odo_end", 48300.0}},
		{0, "conflict:times/at_patient<times/at_scene", []any{"times/at_patient", "2026-12-28T14:05:00-06:00"}},
		{0, "missing:times/left_scene", []any{"times/left_scene", nil}},
		{0, "conflict:trip/service_date", []any{"trip/service_date", "2026-12-27"}},
		{0, "conflict:vitals/bbbb01/time", []any{"vitals/bbbb01/time", "2026-12-28T13:00:00-06:00"}},
		{0, "conflict:vitals/bbbb01/sbp", []any{"vitals/bbbb01/dbp", 190.0}},
		{0, "conflict:vitals/bbbb01/avpu", []any{"vitals/bbbb01/avpu", "3326007"}},
		{0, "missing:medications/eeee01/dose", []any{"medications/eeee01/dose", nil, "medications/eeee01/route", nil}},
		{0, "missing:medications/eeee01/by", []any{"medications/eeee01/by", nil}},
		{0, "conflict:medications/eeee01/medication", []any{"situation/allergies", "Aspirin"}},
		{0, "conflict:narrative:oxygen", []any{"narrative/text", "Patient was put on oxygen."}},
		{0, "conflict:transport/outcome", []any{"transport/outcome", "4230009"}},
		{0, "conflict:transport/destination_address", []any{"transport/destination_address", "118 fenner  st", "transport/destination_zip", "77062"}},
		{0, "conflict:signatures/ffff01/status", []any{"signatures/ffff01/status", "4515023"}},
		{0, "missing:signatures", []any{"signatures/ffff01/removed", "Test"}},
		{0, "missing:signatures:received", []any{"signatures/ffff02/removed", "Test"}},
		{0, "missing:coverage/member_id", []any{"coverage/member_id", nil}},
		{1, "missing:transport/pcs", []any{"transport/pcs", nil}},
		{1, "missing:transport/pcs_date", []any{"transport/pcs_date", nil}},
		{1, "missing:transport/transfer_reason", []any{"transport/transfer_reason", nil}},
		{1, "missing:exams", []any{"exams/cccc01/could_sit", nil, "exams/cccc01/could_stand", nil, "exams/cccc01/could_walk", nil}},
		{1, "conflict:narrative:walk", []any{"narrative/text", "Patient walked to the stretcher."}},
		{4, "missing:signatures:for_patient", []any{"signatures/ffff02/removed", "Test"}},
		{4, "missing:signatures/ffff02/others_able", []any{"signatures/ffff02/signer", "4512001"}},
		{1, "missing:transport/pcs_physician_could_sign", []any{"transport/pcs_signer_type", "2605009"}},
		{2, "missing:signatures:refusal", []any{"signatures/ffff01/reasons", []string{"4513001"}}},
	} {
		if got := ask(t, c.chart, c.set...); !strings.Contains("\n"+got, "\n"+c.want+" ") {
			t.Errorf("%v should raise %s, got:\n%s", c.set, c.want, got)
		}
	}
	// Nobody asks for a second signature when a crew member signed for the patient, or when the patient died.
	for _, set := range [][]any{
		{"signatures/ffff02/signer", "4512001", "signatures/ffff02/others_able", "9923001"},
		{"signatures/ffff02/removed", "Test", "signatures/ffff01/status", "4515003"},
	} {
		if got := ask(t, 4, set...); strings.Contains(got, "sign") {
			t.Errorf("%v should not raise a signature question, got:\n%s", set, got)
		}
	}
	for _, words := range []string{"Patient denied using oxygen at home.", "No oxygen given.", "He was non-ambulatory.", "Could not be intubated."} {
		if got := ask(t, 1, "narrative/text", words); got != "" {
			t.Errorf("%q should raise nothing, got:\n%s", words, got)
		}
	}
}

// The wording must never coach. This reads every question in the source as
// well as every question the samples can raise.
func TestQuestionsStayNeutral(t *testing.T) {
	src, err := os.ReadFile("ask.go")
	if err != nil {
		t.Fatal(err)
	}
	banned := regexp.MustCompile(`(?i)\b(bill(ed|ing|able)?|paid|pay(ment|er|ers)?|reimburs\w*|claim|deni(al|ed)|medicare|medicaid|cover(ed)?|medical(ly)? necess\w*|qualif\w*|necessary|should|must|need to|make sure|be sure|add|include|document|write|state that|mention that|consider|recommend\w*|suggest\w*|ideally|better|stronger|e\.g\.|for example|such as)\b`)
	n := 0
	for _, m := range regexp.MustCompile(`"([^"\\]*(?:\\.[^"\\]*)*\?)"`).FindAllStringSubmatch(string(src), -1) {
		q := strings.ReplaceAll(m[1], `\"`, `"`)
		if !strings.Contains(q, " ") {
			continue
		}
		n++
		if w := banned.FindString(q); w != "" {
			t.Errorf("%q uses %q", q, w)
		}
	}
	if n < 60 {
		t.Fatalf("only found %d questions to read", n)
	}
	s := chart.Fold(sample.Records([]chart.Event{ev(1, "A", "edit", set("transport/contact", "4227001"), set("transport/outcome", "4230001"), set("trip/service_type", "2205005"), set("signatures/aaaa/strokes", "1,1 2,2"), set("medications/aaaa/dose", 1.0), set("treatments/aaaa/attempts", 1.0), set("vitals/aaaa/hr", 1.0))}), now)
	for _, q := range append(s.Questions, s.Needed...) {
		if !strings.HasSuffix(q.Text, "?") {
			t.Errorf("not a question: %q", q.Text)
		}
		if w := banned.FindString(q.Text); w != "" {
			t.Errorf("%q uses %q", q.Text, w)
		}
		if len(q.Paths) == 0 {
			t.Errorf("%q points nowhere", q.Text)
		}
	}
	if len(s.Questions) < 25 {
		t.Errorf("expected a nearly empty chart to raise more than %d questions", len(s.Questions))
	}
}
