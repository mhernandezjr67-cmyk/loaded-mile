package coding

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

type sampleCase struct {
	id, service, impression string
	main, also, never, asks []string
	text                    string
}

func cases(t *testing.T, file string) (out []sampleCase) {
	raw, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	split := func(s, by string) (l []string) {
		for _, x := range strings.Split(s, by) {
			if x = strings.TrimSpace(x); x != "" {
				l = append(l, x)
			}
		}
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "= ") {
			f := strings.Split(line[2:]+"||||||", "|")
			for i := range f {
				f[i] = strings.TrimSpace(f[i])
			}
			out = append(out, sampleCase{id: f[0], service: f[1], impression: f[2], main: split(f[3], "/"), also: split(f[4], ","), never: split(f[5], ","), asks: split(f[6], ",")})
		} else if len(out) > 0 && !strings.HasPrefix(line, "#") {
			c := &out[len(out)-1]
			c.text = strings.TrimSpace(c.text + "\n" + line)
		}
	}
	return
}

// asChart wraps a case in the rest of a chart that has nothing wrong with it.
func (c sampleCase) asChart() []byte {
	service := map[string]string{"emergency": "2205001", "scheduled": "2205007", "transfer": "2205005"}[c.service]
	d := map[string]any{"agency_id": "AGY-TEST", "trip_id": c.id, "service_date": "2027-01-05", "loaded_miles": 6.4, "loaded_miles_from": "odometer",
		"trip":      map[string]any{"service_type": coded{service, c.service}},
		"narrative": map[string]any{"text": c.text},
		"transport": map[string]any{"outcome": coded{"4230001", "Transported"}, "pickup_type": coded{"Y92.89", "Other"}, "destination_type": coded{"4221003", "Hospital"}}}
	if c.impression != "" {
		d["situation"] = map[string]any{"impression": coded{c.impression, "as chosen"}}
	}
	b, _ := json.Marshal(d)
	return b
}

type score struct{ cases, mainRight, mainWrong, asked, missedAlso, also, forbidden, never, needlessAsk, missedAsk int }

func grade(t *testing.T, file string, show bool) score {
	var s score
	for _, c := range cases(t, file) {
		p, err := Propose(c.asChart(), Agency{})
		if err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
		s.cases++
		var got []string
		for _, d := range p.Diagnoses {
			got = append(got, d.Code)
			for _, e := range d.Evidence {
				if e.From != nil && e.Where == "narrative/text" && c.text[*e.From:*e.To] != e.Words {
					t.Errorf("%s: %q is not at %d", c.id, e.Words, *e.From)
				}
			}
			if len(d.Evidence) == 0 {
				t.Errorf("%s: %s has no evidence", c.id, d.Code)
			}
		}
		main := slices.Clone(got)
		for _, d := range p.AlsoTrue {
			got = append(got, d.Code)
		}
		asked := slices.ContainsFunc(p.Questions, func(q Question) bool { return q.About == "diagnosis" })
		say := func(f string, a ...any) {
			if show {
				t.Logf("%s: %s   got %v", c.id, fmt.Sprintf(f, a...), got)
			}
		}
		switch {
		case len(c.main) == 0 && len(p.Diagnoses) == 0:
			s.mainRight++
		case len(p.Diagnoses) > 0 && slices.Contains(c.main, p.Diagnoses[0].Code):
			s.mainRight++
		case len(p.Diagnoses) == 0:
			s.asked++
			say("no main code, wanted %v", c.main)
		default:
			s.mainWrong++
			say("main is %s, wanted %v", p.Diagnoses[0].Code, c.main)
		}
		for _, x := range c.also {
			s.also++
			if !slices.Contains(got, x) {
				s.missedAlso++
				say("%s is missing", x)
			}
		}
		for _, x := range c.never {
			s.never++
			if slices.Contains(main, x) {
				s.forbidden++
				say("%s should not be there", x)
			}
		}
		if want := slices.Contains(c.asks, "diagnosis"); want && !asked {
			s.missedAsk++
			say("should ask a person")
		} else if !want && asked {
			s.needlessAsk++
			for _, q := range p.Questions {
				if q.About == "diagnosis" {
					say("asks without need: %s", q.Question)
				}
			}
		}
	}
	t.Logf("%s: %+v", file, s)
	return s
}

func TestTuned(t *testing.T)  { grade(t, "tune.txt", true) }
func TestBlind(t *testing.T)  { grade(t, "blind.txt", true) }
func TestLast(t *testing.T)   { grade(t, "last.txt", true) }
func TestFourth(t *testing.T) { grade(t, "fourth.txt", true) }
