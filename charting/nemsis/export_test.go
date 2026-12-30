package nemsis

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image/png"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/charting/chart"
	"loadedmile/charting/sample"
	"loadedmile/charting/setup"
)

var now = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)

func files(t *testing.T) (*setup.File, string) {
	f, err := setup.Read(sample.Setup)
	if err != nil {
		t.Fatal(err)
	}
	return f, t.TempDir()
}

// Exports every sample and checks it with the official files when they are here.
func TestSamplesPassTheOfficialCheck(t *testing.T) {
	f, dir := files(t)
	var paths []string
	for _, s := range sample.Charts() {
		out, err := Export(chart.Fold(sample.Records(s.Events), now), f.Agency(s.Agency))
		if err != nil {
			t.Fatalf("%s: %v", s.Trip, err)
		}
		d := xml.NewDecoder(bytes.NewReader(out))
		for {
			if _, err := d.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s is not XML: %v", s.Trip, err)
			}
		}
		p := filepath.Join(dir, s.Trip+".xml")
		os.WriteFile(p, out, 0o600)
		paths = append(paths, p)
	}
	if _, err := os.Stat("../tools/nemsis-files/XSDs"); err != nil {
		if os.Getenv("NEMSIS_REQUIRED") != "" {
			t.Fatal("the official NEMSIS files are not here; run tools/fetch_nemsis.sh")
		}
		t.Skip("NOT CHECKED against the official files; run tools/fetch_nemsis.sh")
	}
	out, err := exec.Command("python3", append([]string{"-I", "../tools/check_nemsis.py"}, paths...)...).CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
}

func TestExportRefusesAnUnfinishedOrDisputedChart(t *testing.T) {
	f, _ := files(t)
	s := sample.Charts()[0]
	open := chart.Fold(sample.Records(s.Events[:5]), now)
	if _, err := Export(open, f.Agency("BAY")); err == nil {
		t.Fatal("an open chart was exported")
	}
	s.Events = append(s.Events, s.Events[len(s.Events)-1])
	last := &s.Events[len(s.Events)-1]
	last.EventID = "11111111-1111-4111-8111-111111111111"
	last.Changes = []chart.Change{{Path: "mileage/odo_end", Value: 48221.0}}
	if _, err := Export(chart.Fold(sample.Records(s.Events), now), f.Agency("BAY")); err == nil {
		t.Fatal("a chart with two different corrections was exported")
	}
}

func TestExportKeepsAwkwardText(t *testing.T) {
	f, _ := files(t)
	s := sample.Charts()[0]
	words := "BP <90 & \"falling\"\nline two > one 'quoted' é 日本"
	s.Amend("Test", "narrative/text", words)
	out, err := Export(chart.Fold(sample.Records(s.Events), now), f.Agency("BAY"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Text string `xml:"Header>PatientCareReport>eNarrative>eNarrative.01"`
	}
	if err := xml.Unmarshal(out, &doc); err != nil || doc.Text != words {
		t.Fatalf("%v %q", err, doc.Text)
	}
	if bytes.Contains(out, []byte("ePayment.50>")) {
		t.Fatal("the level of service must be left to billing")
	}
}

func TestPicture(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(Picture("80,600 140,320;900,900")))
	if err != nil || img.Bounds().Dx() != 480 {
		t.Fatal(err)
	}
	if Picture("") != nil {
		t.Fatal("nothing drawn should give no picture")
	}
	if strings.Contains(string(Picture("5000,5000")), "panic") {
		t.Fatal()
	}
}

// Fills every field with random allowed values and checks the files' structure,
// so an unusual but legal chart cannot produce a file that a state would reject.
func TestAnyAllowedChartHasOfficialStructure(t *testing.T) {
	if _, err := os.Stat("../tools/nemsis-files/XSDs"); err != nil {
		t.Skip("NOT CHECKED against the official files; run tools/fetch_nemsis.sh")
	}
	f, dir := files(t)
	r := rand.New(rand.NewSource(42))
	var paths []string
	for n := range 60 {
		s := sample.New("BAY", fmt.Sprintf("RANDOM-%02d", n), "BAY-101", time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
		fill := 0.3 + 0.7*r.Float64()
		for _, sec := range chart.Sections {
			items := []string{""}
			if sec.Repeats {
				items = []string{"aaaa1/", "aaaa2/", "aaaa3/"}[:r.Intn(4)]
			}
			for _, it := range items {
				for _, fd := range sec.Fields {
					if fd.Key == "removed" || r.Float64() > fill {
						continue
					}
					p := sec.Key + "/" + it + fd.Key
					v := random(r, fd)
					if err := chart.CheckValue(p, v); err != nil {
						t.Fatalf("%v: %v", v, err)
					}
					s.Set(p, v)
				}
			}
		}
		s.Set("trip/unit", "BAY-M4", "trip/service_type", pick(r, "eResponse.05"), "trip/dispatch_reason", pick(r, "eDispatch.01"), "trip/response_mode", pick(r, "eResponse.23"), "transport/contact", pick(r, "eDisposition.27"),
			"times/dispatched", "2026-12-20T08:00:00Z", "times/available", "2026-12-20T10:00:00-06:00", "signatures/aaaa9/signer", "4512003", "signatures/aaaa9/strokes", "1,1 5,5")
		s.Close("Not known")
		st := chart.Fold(sample.Records(s.Events), now)
		out, err := Export(st, f.Agency("BAY"))
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, s.Trip+".xml")
		os.WriteFile(p, out, 0o600)
		paths = append(paths, p)
	}
	out, err := exec.Command("python3", append([]string{"-I", "../tools/check_nemsis.py", "--json"}, paths...)...).Output()
	var reports []struct {
		File      string
		Structure []struct{ Message string } `json:"structure_errors"`
		Rules     []struct{ Message string } `json:"rule_errors"`
	}
	if jerr := json.Unmarshal(out, &reports); jerr != nil || len(reports) != 60 {
		t.Fatalf("the check did not run: %v %v", err, jerr)
	}
	seen := map[string]bool{}
	for _, x := range reports {
		for _, m := range append(x.Structure, x.Rules...) {
			if !seen[m.Message] {
				seen[m.Message] = true
				t.Errorf("%s: %s", x.File, m.Message)
			}
		}
	}
}

func pick(r *rand.Rand, list string) string {
	rows := chart.Lists[list]
	return rows[r.Intn(len(rows))][0]
}

func random(r *rand.Rand, f chart.Field) any {
	switch f.Type {
	case "code":
		return pick(r, f.List)
	case "codes":
		return []any{pick(r, f.List)}
	case "number":
		p := math.Pow10(f.Decimals)
		n := math.Round((f.Min+r.Float64()*(f.Max-f.Min))*p) / p
		return []float64{f.Min, f.Max, n}[r.Intn(3)]
	case "date":
		from := 1950
		if f.Key == "birth_date" {
			from = 1890
		}
		return fmt.Sprintf("%d-%02d-%02d", from+r.Intn(2027-from), 1+r.Intn(12), 1+r.Intn(28))
	case "time":
		return fmt.Sprintf("2026-12-20T%02d:%02d:00%s", r.Intn(24), r.Intn(60), []string{"Z", "-06:00", "+05:30"}[r.Intn(3)])
	case "unit":
		return "BAY-M2"
	case "crew":
		return []string{"BAY-101", "BAY-102", "X1"}[r.Intn(3)]
	case "strokes":
		return "0,0 1000,1000;500,500"
	}
	switch f.Format {
	case "zip":
		return []string{"77030", "77030-1234"}[r.Intn(2)]
	case "state":
		return []string{"TX", "LA", "ZZ"}[r.Intn(3)]
	case "county":
		return "48201"
	case "phone":
		return "281-555-0142"
	}
	return []string{"x", "ab", strings.Repeat("é", f.MaxLen), "a & b < c > \"d\"\te"[:min(f.MaxLen, 14)]}[r.Intn(4)]
}
