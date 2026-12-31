package record

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"loadedmile/charting/chart"
	"loadedmile/charting/sample"
)

var agency = &Agency{AgencyID: "BAY", Name: "Bayline EMS", Units: []Unit{{"BAY-M4", "Medic 4", "2104"}},
	Crew: []Member{{"BAY-101", "Jude", "Okafor", "9925007", "900101"}, {"BAY-102", "Tilda", "Lindqvist", "9925005", "900102"}}}

// read gives the words on a PDF, as another program sees them. body leaves out the top and bottom lines of each page.
func read(t *testing.T, pdf []byte, body ...string) string {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not here (package poppler-utils)")
	}
	f := filepath.Join(t.TempDir(), "x.pdf")
	if err := os.WriteFile(f, pdf, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("pdftotext", append(append([]string{"-raw"}, body...), f, "-")...).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// bare drops spaces and line breaks, because long values run over several lines.
func bare(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func toChart(t *testing.T, s *chart.State) *Chart {
	t.Helper()
	raw, err := json.Marshal(s.Document())
	if err != nil {
		t.Fatal(err)
	}
	c, err := ReadChart(raw)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var words = strings.Fields("patient chest pressure Nuñez Łukasz Nguyễn denies O’Connor states “worse” when lying oxygen 15L/min → improved ≥94% café Größe Đặng αβ 38.2°C and/or nitro w/o relief")

func text(r *rand.Rand, n int) string {
	var out []string
	for range 1 + r.IntN(n) {
		out = append(out, words[r.IntN(len(words))]+fmt.Sprint(r.IntN(1000)))
	}
	return strings.Join(out, " ")
}

// filled is a chart with a value in every field the charting part has, through charting's own rules.
func filled(t *testing.T, r *rand.Rand) (*chart.State, []string) {
	day := time.Date(2026, 12, 28, 6, 0, 0, 0, time.FixedZone("", -6*3600))
	s := sample.New("BAY", fmt.Sprintf("261228-RND%03d", r.IntN(1000)), "BAY-101", day)
	var want []string
	set := func(path string, f *chart.Field) {
		var v any
		say := ""
		at := day.Add(time.Duration(r.IntN(1200)) * time.Minute)
		switch f.Type {
		case "text", "long":
			n := 3
			if f.Type == "long" {
				n = 400
			}
			x := text(r, n)
			switch f.Format {
			case "zip":
				x = "77062-1234"
			case "state":
				x = "TX"
			case "county":
				x = "48201"
			case "phone":
				x = "281-555-0142"
			}
			for f.MaxLen > 0 && len([]rune(x)) > f.MaxLen {
				x = strings.TrimSpace(string([]rune(x)[:f.MaxLen]))
			}
			v, say = x, x
		case "date":
			v, say = "2026-12-28", "2026-12-28"
		case "time":
			v, say = at.Format("2006-01-02T15:04:05-07:00"), at.Format("15:04")
		case "number":
			x := f.Min + float64(r.IntN(int(min(f.Max-f.Min, 90)))+1)
			v, say = x, number(x)
		case "code", "codes":
			list := chart.Lists[f.List]
			if len(list) == 0 {
				t.Fatalf("no codes for %s", path)
			}
			a := list[r.IntN(len(list))]
			v, say = a[0], a[1]
			if f.Type == "codes" {
				v = []any{a[0]}
			}
		case "unit":
			v, say = "BAY-M4", "Medic 4"
		case "crew":
			v, say = "BAY-102", "Tilda Lindqvist"
		case "strokes":
			v = "100,500 200,300 400,700;500,500 900,400"
		default:
			t.Fatalf("a new kind of field: %s", f.Type)
		}
		s.Set(path, v)
		if say != "" {
			want = append(want, say)
		}
	}
	for i := range chart.Sections {
		sec := &chart.Sections[i]
		n := 1
		if sec.Repeats {
			n = 1 + r.IntN(6)
		}
		for k := range n {
			for j := range sec.Fields {
				f := &sec.Fields[j]
				if f.Key == "removed" {
					continue
				}
				path := sec.Key + "/" + f.Key
				if sec.Repeats {
					path = fmt.Sprintf("%s/item%02d/%s", sec.Key, k, f.Key)
				}
				set(path, f)
			}
		}
	}
	why := text(r, 5)
	s.Close(why).Amend("Wrong line "+why, "patient/last_name", "Correctedname")
	return chart.Fold(sample.Records(s.Events), day.AddDate(0, 0, 2)), append(want, why, "Correctedname", "Wrong line")
}

// Every value of every field has to be on the paper.
func TestNothingIsLeftOut(t *testing.T) {
	for seed := range uint64(40) {
		s, want := filled(t, rand.New(rand.NewPCG(seed, 1)))
		c := toChart(t, s)
		p, err := RunReport(agency, c)
		if err != nil {
			t.Fatal(err)
		}
		got := bare(read(t, p.PDF, "-x", "0", "-y", "66", "-W", "612", "-H", "680"))
		for _, w := range want {
			if !strings.Contains(got, bare(w)) {
				if d := os.Getenv("SHOW"); d != "" {
					os.WriteFile(filepath.Join(d, "bad.pdf"), p.PDF, 0o600)
				}
				t.Fatalf("seed %d: not on the paper: %q", seed, w)
			}
		}
		if len(p.Doubts) > 0 {
			t.Fatal(p.Doubts)
		}
		again, _ := RunReport(agency, c)
		if string(again.PDF) != string(p.PDF) {
			t.Fatal("printed twice, and the bytes differ")
		}
	}
}

func TestSamples(t *testing.T) {
	for _, s := range sample.Charts() {
		c := toChart(t, chart.Fold(sample.Records(s.Events), time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)))
		for _, f := range []func(*Agency, *Chart) (*Printed, error){RunReport, SignatureForm, MileageRecord} {
			p, err := f(agency, c)
			if err != nil {
				t.Fatal(err)
			}
			if got := read(t, p.PDF); !strings.Contains(got, c.TripID) || !strings.Contains(got, "page 1 of") {
				t.Fatalf("%s %s: %s", c.TripID, p.Kind, got[:200])
			}
			if d := os.Getenv("SHOW"); d != "" {
				os.WriteFile(filepath.Join(d, c.TripID+"-"+p.Kind+".pdf"), p.PDF, 0o600)
			}
		}
	}
}

// A newer tablet may send things this program has never heard of.
func TestUnknownFactsAreShown(t *testing.T) {
	c, err := ReadChart([]byte(`{"agency_id":"BAY","trip_id":"T1","service_date":"2026-12-28","status":"finished","patient":{"first_name":"李","last_name":"Wei","new_thing":"seen-by-nurse"},"vitals":[{"item_id":"a","hr":80,"odd":7.5}],"drone":{"used":true},"signatures":[{"item_id":"s","strokes":"5000,1 2,2"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := RunReport(agency, c)
	if err != nil {
		t.Fatal(err)
	}
	got := read(t, p.PDF)
	for _, w := range []string{"seen-by-nurse", "7.5", "drone", "[U+674E]", "Nothing is drawn"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %s in %s", w, got)
		}
	}
	if len(p.Doubts) != 1 {
		t.Error(p.Doubts)
	}
}
