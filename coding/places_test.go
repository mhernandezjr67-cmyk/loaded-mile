package coding

import (
	"encoding/json"
	"strings"
	"testing"
)

type m = map[string]any

func ride(t *testing.T, a Agency, transport m, words string, more m) *Proposal {
	t.Helper()
	transport["contact"], transport["outcome"] = m{"code": "4227001", "label": "Patient Contact Made"}, m{"code": "4230001", "label": "Transport by This EMS Unit"}
	c := m{"agency_id": "A", "trip_id": "T", "service_date": "2027-01-05", "loaded_miles": 6.4, "loaded_miles_from": "odometer", "transport": transport, "narrative": m{"text": words}}
	for k, v := range more {
		c[k] = v
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Propose(b, a)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func asked(p *Proposal, about string) (out []string) {
	for _, q := range p.Questions {
		if q.About == about {
			out = append(out, q.Question)
		}
	}
	return out
}

func TestWhereARideBeganAndEnded(t *testing.T) {
	kind := func(code, label string) m { return m{"code": code, "label": label} }
	other, nursing, private := kind("Y92.538", "Other ambulatory care"), kind("Y92.12", "Nursing home"), kind("Y92.0", "Private residence")
	home, nursingTo, recurring, hospital, dialysis := kind("4221001", "Home"), kind("4221033", "Nursing Home"), kind("4221035", "Other Recurring Care Center"), kind("4221003", "Hospital-Emergency Department"), kind("4221025", "Dialysis Center")
	list := Agency{Places: []Place{{"Heron Lake Sample Rehab", "N"}, {"The Oaks' Sample Home", "E"}, {"Bayside Sample Kidney Unit", "G"}}}
	for _, c := range []struct {
		name          string
		a             Agency
		from          m
		fromName      string
		to            m
		toName, words string
		want, ask     string
	}{
		{"home from dialysis, by its name", Agency{}, other, "Sunrise Sample Dialysis", home, "", "", "JR", ""},
		{"home from dialysis, by the crew's words", Agency{}, other, "", home, "", "Pt transported from the dialysis center to home without incident.", "JR", ""},
		{"some other clinic: asked, and never the scene of an accident", Agency{}, other, "Sample Wound Center", home, "", "", "", `What kind of place is "Sample Wound Center"`},
		{"a nursing home nobody knows is asked about", list, nursing, "Marsh Sample Nursing", home, "", "", "", "skilled nursing facility"},
		{"one on the list is not", list, nursing, "HERON LAKE  sample rehab", hospital, "", "", "NH", ""},
		{"small differences in a name", list, private, "", nursingTo, "Oaks Sample Home", "", "RE", ""},
		{"a dialysis unit in a hospital", list, private, "", dialysis, "Bayside Sample Kidney Unit", "", "RG", ""},
		{"and the way home", list, other, "Bayside Sample Kidney Unit", home, "", "", "GR", ""},
		{"a choice with no letter", Agency{}, private, "", recurring, "Fresenius Sample", "", "RJ", ""},
		{"the list and the chart do not agree", Agency{Places: []Place{{"Sample House", "R"}}}, kind("Y92.23", "Hospital"), "Sample House", home, "", "", "HR", "Which is right?"},
		{"the scene stays the scene", list, kind("Y92.51", "Store"), "", hospital, "", "", "SH", ""},
	} {
		p := ride(t, c.a, m{"pickup_type": c.from, "pickup_name": c.fromName, "destination_type": c.to, "destination_name": c.toName}, c.words, nil)
		q := strings.Join(asked(p, "places"), " ")
		if p.Places.Modifier != c.want || p.Places.Settled != (c.ask == "") || (c.ask == "") != (q == "") || !strings.Contains(q, c.ask) {
			t.Errorf("%s: %q, settled %v, asked %q", c.name, p.Places.Modifier, p.Places.Settled, q)
		}
	}
}

func TestAListWithAWrongLetter(t *testing.T) {
	if _, err := Propose([]byte(`{"service_date":"2027-01-05"}`), Agency{Places: []Place{{"Heron", "SNF"}}}); err == nil || !strings.Contains(err.Error(), "Heron") {
		t.Fatal(err)
	}
}

// A blank certification level is no proof that nobody advanced was there.
func TestBlankCrewLevel(t *testing.T) {
	a := Agency{ALSCalls: []string{"2301021"}}
	call := func(levels ...any) *Proposal {
		crew := []m{}
		for i, l := range levels {
			x := m{"user_id": string(rune('A' + i))}
			if l != nil {
				x["level"] = m{"code": l, "label": "x"}
			}
			crew = append(crew, x)
		}
		return ride(t, a, m{}, "", m{"crew": crew, "exams": []m{{"id": "1"}}, "trip": m{"service_type": m{"code": "2205001", "label": "Emergency Response"}, "dispatch_reason": m{"code": "2301021", "label": "Chest pain"}}})
	}
	for _, c := range []struct {
		levels []any
		code   string
		sure   bool
	}{{[]any{"9925007", "9925005"}, "A0427", true}, {[]any{"9925005", "9925005"}, "A0429", true}, {[]any{"9925005", nil}, "A0429", false}, {[]any{"9925007", nil}, "A0427", true}, {nil, "A0429", false}} {
		p := call(c.levels...)
		if p.Level.HCPCS != c.code || p.Level.Settled != c.sure || (len(asked(p, "level")) == 0) != c.sure {
			t.Errorf("%v: %s settled %v, asked %v", c.levels, p.Level.HCPCS, p.Level.Settled, asked(p, "level"))
		}
	}
}
