package nemsis_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/state/nemsis"
	"loadedmile/state/official"
)

const files = "../tools/nemsis-files"

func checker(t *testing.T) *official.Checker {
	t.Helper()
	c := official.Find("../tools")
	if c == nil {
		if os.Getenv("NEMSIS_REQUIRED") != "" {
			t.Fatal("the official files are not here; run tools/fetch_nemsis.sh")
		}
		t.Skip("the official files are not here; run tools/fetch_nemsis.sh")
	}
	t.Cleanup(c.Close)
	return c
}

func read(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func glob(t *testing.T, parts ...string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(append([]string{files}, parts...)...))
	if err != nil || len(m) == 0 {
		t.Fatalf("no files at %v", parts)
	}
	return m
}

func TestDictionaryIsWhole(t *testing.T) {
	d := nemsis.D()
	var count func(*nemsis.Def) int
	count = func(n *nemsis.Def) int {
		if n.Kids == nil {
			return 1
		}
		c := 0
		for _, k := range n.Kids {
			c += count(k)
		}
		return c
	}
	if a, s := count(d.Agency), count(d.Setup); a != 157 || s != 47 {
		t.Fatalf("%d agency fields and %d state fields", a, s)
	}
	if len(d.Counties) < 3200 || len(d.States) < 56 || d.Counties["48439"] != "Tarrant County" {
		t.Fatal("places are missing")
	}
	if c := d.FindCities("fort worth", "48", 3); len(c) == 0 || c[0].Name != "Fort Worth" {
		t.Fatalf("Fort Worth: %+v", c)
	}
}

type found map[string]int

func ours(p []nemsis.Problem) (errs, warns found) {
	errs, warns = found{}, found{}
	for _, x := range p {
		if x.Level == "error" {
			errs[x.Rule]++
		} else {
			warns[x.Rule]++
		}
	}
	return errs, warns
}

func theirs(r *official.Report) (errs, warns found) {
	errs, warns = found{}, found{}
	for _, f := range r.Errors {
		errs[f.RuleID]++
	}
	for _, f := range r.Warnings {
		warns[f.RuleID]++
	}
	return errs, warns
}

// same compares this program's own checks with the official ones on one file.
func same(t *testing.T, c *official.Checker, name string, b []byte) (structureBad, rulesBad bool) {
	t.Helper()
	r, err := c.Check(context.Background(), b, false)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	n, err := nemsis.Read(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	p := nemsis.Structure(n)
	// The official program's XML library lets letters that are not base64 pass in a
	// picture. The schema language does not, and a state's program may not either.
	p = slices.DeleteFunc(p, func(p nemsis.Problem) bool { return p.Message == "It is not base64." })
	if (len(p) > 0) != (len(r.Structure) > 0) {
		t.Errorf("%s: structure: we say %v, they say %v", name, p, r.Structure)
		return
	}
	if len(p) > 0 {
		return true, false
	}
	if n.Name != "DEMDataSet" {
		return
	}
	oe, ow := ours(nemsis.Rules(n, time.Now()))
	te, tw := theirs(r)
	if !reflect.DeepEqual(oe, te) || !reflect.DeepEqual(ow, tw) {
		t.Errorf("%s: rules: we say %v %v, they say %v %v", name, oe, ow, te, tw)
	}
	return false, len(te)+len(tw) > 0
}

func TestAgreesWithOfficialFiles(t *testing.T) {
	c := checker(t)
	all := slices.Concat(
		glob(t, "SampleData/DEM/xml/*.xml"), glob(t, "SampleData/EMS/xml/*.xml"), glob(t, "SampleData/State/xml/*.xml"),
		glob(t, "SampleData/Schematron/DEM/xml/*.xml"), glob(t, "SampleData/Schematron/EMS/xml/*.xml"),
		glob(t, "Compliance/Pre-Testing/xml/*/*.xml"))
	ids := found{}
	for _, f := range all {
		b := read(t, f)
		same(t, c, filepath.Base(f), b)
		if n, err := nemsis.Read(bytes.NewReader(b)); err == nil {
			for _, p := range nemsis.Rules(n, time.Now()) {
				ids[p.Rule]++
			}
		}
	}
	for i := 1; i <= 17; i++ {
		if id := fmt.Sprintf("nemSch_d%03d", i); ids[id] == 0 {
			t.Errorf("no official file set off %s, so it was never compared", id)
		}
	}
	t.Logf("%d official files compared", len(all))
}

// A file read into a record and written again has to say exactly the same.
func TestRecordRoundTrip(t *testing.T) {
	c := checker(t)
	n := 0
	for _, f := range slices.Concat(glob(t, "SampleData/DEM/xml/*.xml"), glob(t, "Compliance/Pre-Testing/xml/full/*DEM*.xml"), glob(t, "Compliance/Pre-Testing/xml/national/*DEM*.xml")) {
		top, err := nemsis.Read(bytes.NewReader(read(t, f)))
		if err != nil {
			t.Fatal(err)
		}
		for i, rep := range top.All("DemographicReport") {
			rec := nemsis.ToRecord(top, rep)
			j, err := json.Marshal(rec)
			if err != nil {
				t.Fatal(err)
			}
			var back nemsis.Record
			if err := json.Unmarshal(j, &back); err != nil {
				t.Fatal(err)
			}
			nemsis.Mark(back)
			again, p := nemsis.Build(back, time.Now())
			if len(p) > 0 {
				t.Errorf("%s %d: %v", f, i, p)
			}
			want := []string{}
			flat(rep, "", &want)
			if cc := top.One("dCustomConfiguration"); cc != nil {
				flat(cc, "", &want)
			}
			got := []string{}
			flat(again.One("DemographicReport"), "", &got)
			if cc := again.One("dCustomConfiguration"); cc != nil {
				flat(cc, "", &got)
			}
			if !slices.Equal(got, want) {
				for k := range want {
					if k >= len(got) || got[k] != want[k] {
						t.Errorf("%s %d: wanted %q, got %q", f, i, want[k], got[min(k, len(got)-1)])
						break
					}
				}
			}
			var out bytes.Buffer
			if err := nemsis.Write(&out, again, true); err != nil {
				t.Fatal(err)
			}
			if s, _ := same(t, c, f+" written again", out.Bytes()); s {
				t.Errorf("%s: what we wrote has a bad structure", f)
			}
			n++
		}
	}
	t.Logf("%d records", n)
}

func flat(n *nemsis.Node, path string, out *[]string) {
	if n.Name == "dRecord" {
		return
	}
	path += "/" + n.Name
	a := []string{}
	for _, x := range n.Attrs {
		if x.Name != "timeStamp" {
			a = append(a, x.Name+"="+x.Value)
		}
	}
	slices.Sort(a)
	*out = append(*out, fmt.Sprintf("%s %v %v %q", path, a, n.Nil, strings.TrimSpace(n.Text)))
	for _, k := range n.Kids {
		flat(k, path, out)
	}
}

// Thousands of broken files: our own check has to say the same as the official one.
func TestAgreesOnBrokenFiles(t *testing.T) {
	c := checker(t)
	rounds := 1500
	if testing.Short() {
		rounds = 150
	}
	seed := uint64(time.Now().UnixNano())
	if s := os.Getenv("SEED"); s != "" {
		fmt.Sscan(s, &seed) //nolint:errcheck // a wrong seed is seen at once
	}
	t.Logf("SEED=%d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	from := slices.Concat(glob(t, "SampleData/DEM/xml/*.xml"), glob(t, "SampleData/Schematron/DEM/xml/*Base.xml"),
		glob(t, "Compliance/Pre-Testing/xml/full/*.xml"), glob(t, "SampleData/State/xml/*.xml"))
	structure, rules := 0, 0
	for i := range rounds {
		f := from[r.IntN(len(from))]
		n, err := nemsis.Read(bytes.NewReader(read(t, f)))
		if err != nil {
			t.Fatal(err)
		}
		did := []string{}
		for range 1 + r.IntN(2) {
			did = append(did, spoil(r, n))
		}
		var b bytes.Buffer
		if err := nemsis.Write(&b, n, true); err != nil {
			t.Fatal(err)
		}
		s, w := same(t, c, fmt.Sprintf("%d %s %v", i, filepath.Base(f), did), b.Bytes())
		if s {
			structure++
		}
		if w {
			rules++
		}
		if t.Failed() {
			break
		}
	}
	t.Logf("%d files: %d with a bad structure, %d with rule messages", rounds, structure, rules)
	if structure < rounds/4 || rules < rounds/20 {
		t.Error("too few of the broken files were broken")
	}
}

var odd = []string{"", " ", "x", "0", "-1", "1", "00", "48", "48439", "9912001", "7701003", "2026-02-30", "2026-12-30", "1899-12-31", "2050-01-01", "2050-01-02", "3.14", "1234567.8", "0.05", "1e5", "+5",
	"817-555-0142", "+44 20 7946 0958", "a@b", "@", "76102", "76102-1234", "12345678901", "9999999999", strings.Repeat("y", 101), strings.Repeat("é", 50), "32.7,-97.3", "95,200", "E1234567", "true",
	"2026-12-30T10:00:00-06:00", "2026-12-30T10:00:00Z", "2060-01-01T00:00:00-06:00", "14SPA5571829871", " 48 ", "400000001", "80", "81"}

func spoil(r *rand.Rand, top *nemsis.Node) string {
	var all, leaves, ups []*nemsis.Node
	top.Walk(func(n *nemsis.Node) {
		all = append(all, n)
		if len(n.Kids) == 0 {
			leaves = append(leaves, n)
		} else {
			ups = append(ups, n)
		}
	})
	if len(ups) == 0 {
		return "nothing"
	}
	leaf, up := leaves[r.IntN(len(leaves))], ups[r.IntN(len(ups))]
	switch r.IntN(12) {
	case 0, 1:
		leaf.Text = odd[r.IntN(len(odd))]
		return leaf.Name + " becomes " + leaf.Text
	case 2:
		leaf.Text = leaves[r.IntN(len(leaves))].Text
		return leaf.Name + " takes another's value " + leaf.Text
	case 3:
		i := r.IntN(len(up.Kids))
		k := up.Kids[i]
		up.Kids = slices.Delete(slices.Clone(up.Kids), i, i+1)
		return "without " + k.Name
	case 4:
		k := up.Kids[r.IntN(len(up.Kids))]
		up.Kids = append(slices.Clone(up.Kids), k)
		return k.Name + " again at the end"
	case 5:
		i := r.IntN(len(up.Kids))
		up.Kids = slices.Insert(slices.Clone(up.Kids), i, up.Kids[i])
		return up.Kids[i].Name + " twice"
	case 6:
		i, j := r.IntN(len(up.Kids)), r.IntN(len(up.Kids))
		up.Kids = slices.Clone(up.Kids)
		up.Kids[i], up.Kids[j] = up.Kids[j], up.Kids[i]
		return up.Kids[i].Name + " and " + up.Kids[j].Name + " changed places"
	case 7:
		leaf.Nil = !leaf.Nil
		return fmt.Sprint(leaf.Name, " nil ", leaf.Nil)
	case 8:
		leaf.Nil, leaf.Text = true, ""
		leaf.Set("NV", []string{"7701001", "7701003", "7701005", "8801023", ""}[r.IntN(5)])
		return leaf.Name + " NV " + leaf.Attr("NV")
	case 9:
		n := all[r.IntN(len(all))]
		if len(n.Attrs) == 0 {
			n.Set([]string{"UUID", "CorrelationID", "CodeType", "PN", "other"}[r.IntN(5)], "9924003")
			return n.Name + " gets an attribute"
		}
		i := r.IntN(len(n.Attrs))
		n.Attrs = slices.Clone(n.Attrs)
		if r.IntN(2) == 0 {
			n.Attrs[i].Value = odd[r.IntN(len(odd))]
			return n.Name + " " + n.Attrs[i].Name + " becomes " + n.Attrs[i].Value
		}
		name := n.Attrs[i].Name
		n.Attrs = slices.Delete(n.Attrs, i, i+1)
		return n.Name + " loses " + name
	case 10:
		up.Kids = slices.Insert(slices.Clone(up.Kids), r.IntN(len(up.Kids)+1), leaf)
		return leaf.Name + " put in " + up.Name
	default:
		leaf.Name += "x"
		return "renamed " + leaf.Name
	}
}

func TestReadRefuses(t *testing.T) {
	for _, s := range []string{"", "words", "<a>", "<a></b>", "<a/><b/>", "<!DOCTYPE a [<!ENTITY x SYSTEM 'file:///etc/passwd'>]><a>&x;</a>", "<a>&x;</a>", `<?xml version="1.0" encoding="latin1"?><a/>`, strings.Repeat("<a>", 60) + strings.Repeat("</a>", 60)} {
		if n, err := nemsis.Read(strings.NewReader(s)); err == nil {
			t.Errorf("%.40q was read as %+v", s, n)
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte("<DEMDataSet xmlns='http://www.nemsis.org'><DemographicReport/></DEMDataSet>"))
	f.Fuzz(func(t *testing.T, b []byte) {
		n, err := nemsis.Read(bytes.NewReader(b))
		if err != nil {
			return
		}
		nemsis.Structure(n)
		nemsis.Rules(n, time.Now())
		for _, r := range n.All("DemographicReport") {
			rec := nemsis.ToRecord(n, r)
			nemsis.Mark(rec)
			nemsis.Build(rec, time.Now())
		}
	})
}

// Data that comes back without UUIDs keeps the ones it had.
func TestKeepUUIDs(t *testing.T) {
	b := read(t, "../sample/bay.json")
	load := func() nemsis.Record {
		var r nemsis.Record
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	before, after := load(), load()
	nemsis.Mark(before)
	v := after["dVehicle"].(map[string]any)
	l := v["dVehicle.VehicleGroup"].([]any)
	slices.Reverse(l) // moved, one changed, one gone, one new
	l[1].(map[string]any)["dVehicle.10"] = "2026"
	v["dVehicle.VehicleGroup"] = append(l[:3:3], map[string]any{"dVehicle.01": "2199"})
	nemsis.Keep(before, after)
	nemsis.Mark(after)
	got := nemsis.Changes(before, after)
	want := []string{"vehicle 2107 Medic 7, Vehicle Model Year: 2026, was 2021", "added vehicle 2199", "removed vehicle 2102 Medic 2"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}
