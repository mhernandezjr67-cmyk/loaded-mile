package paper

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/sample"
)

const today = engine.Date("2026-12-30")

func office(t *testing.T) *Office {
	t.Helper()
	raw, err := os.ReadFile("office.example.json")
	if err != nil {
		t.Fatal(err)
	}
	o := &Office{}
	if err := json.Unmarshal(raw, o); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"T0003", "T0004"} {
		o.Payers[id] = Address{Name: "Pretend Health & Life, Inc.", Street: "300 Pretend Way", City: "Exampleton", State: "TX", Zip: "75001"}
	}
	return o
}

// claim is a copy of the sample claim for a trip, free to change.
func claim(t *testing.T, trip string) *engine.Claim {
	t.Helper()
	for _, r := range sample.Batch().Check().Results {
		if r.TripID == trip && r.Claim != nil {
			raw, _ := json.Marshal(r.Claim)
			c := &engine.Claim{}
			if err := json.Unmarshal(raw, c); err != nil {
				t.Fatal(err)
			}
			return c
		}
	}
	t.Fatalf("trip %s has no claim", trip)
	return nil
}

func ready(t *testing.T) (medicare, medicaid *engine.Claim) {
	for _, r := range sample.Batch().Check().Results {
		if r.Claim == nil {
			continue
		}
		if r.Claim.Payer.Kind == engine.Medicare && medicare == nil {
			medicare = claim(t, r.TripID)
		}
		if r.Claim.Payer.Kind == engine.TexasMedicaid {
			medicaid = claim(t, r.TripID)
		}
	}
	if medicare == nil {
		t.Fatal("the sample has no Medicare claim")
	}
	if medicaid == nil { // the sample's one is not ready, so make one of the other
		raw, _ := json.Marshal(medicare)
		medicaid = &engine.Claim{}
		json.Unmarshal(raw, medicaid)
		medicaid.Payer.Kind, medicaid.Payer.OfficeAllyID, medicaid.Payer.Name, medicaid.Payer.MemberID = engine.TexasMedicaid, "T0002", "Texas Medicaid", "123456789"
	}
	return
}

func boxes(p Page) map[string]string {
	m := map[string]string{}
	for _, b := range p.Boxes {
		m[b.Box] = strings.TrimSpace(b.Value)
	}
	return m
}

func fill(t *testing.T, c *engine.Claim) (*Form, map[string]string) {
	t.Helper()
	f := Fill(c, office(t), today)
	if len(f.Errors) > 0 || len(f.Pages) == 0 {
		t.Fatalf("not printed: %v", f.Errors)
	}
	return f, boxes(f.Pages[0])
}

func want(t *testing.T, got map[string]string, pairs ...string) {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if got[pairs[i]] != pairs[i+1] {
			t.Errorf("box %s is %q, want %q", pairs[i], got[pairs[i]], pairs[i+1])
		}
	}
}

func has(list []string, part string) bool { return strings.Contains(strings.Join(list, "\n"), part) }

func TestMedicareFirst(t *testing.T) {
	c, _ := ready(t)
	f, b := fill(t, c)
	want(t, b, "1 Medicare", "X", "1 Medicaid", "", "1a", c.Payer.MemberID, "11", "NONE", "4", "", "7", "", "11c", "", "11d NO", "", "22", "", "29", "", "23", digits(c.Ambulance.Origin.Address.Zip),
		"24.1 B", "41", "24.1 D", c.Lines[0].HCPCS, "24.1 modifier 1", c.Lines[0].Modifiers[0], "24.1 F", money(c.Lines[0].ChargeCents), "24.2 G", c.Lines[1].Units.String(), "28", money(c.TotalCents), "24.1 J", "",
		"26", c.ClaimID, "33a", c.Agency.NPI, "21 indicator", "0", "21A", c.Diagnoses[0], "31", "SIGNATURE ON FILE", "31 date", "12 30 26", "33 area code", "555", "33 phone", "5550100", "page", "",
		"32 street", f.words("", c.Ambulance.Origin.Address.Street, ""), "payer name", "MEDICARE PART B")
	if !has(f.ByHand, "lets off electronic claims") || !has(f.ByHand, "Do not mail") {
		t.Error(f.ByHand)
	}
}

func TestMedicareSecond(t *testing.T) {
	c, _ := ready(t)
	x := c.Payer
	x.Kind, x.Name, x.MemberID, x.GroupNumber, x.Relationship = engine.Commercial, "Pretend Health", "ABC-1", "G77", "01"
	x.Subscriber.FirstName, x.Subscriber.BirthDate, x.Subscriber.Sex = "Robin", "1950-02-03", "F"
	x.Adjudication = &engine.Adjudication{Lines: []engine.AdjudicatedLine{{PaidCents: 5000}}}
	c.OtherPayers = []engine.ClaimPayer{x}
	f, b := fill(t, c)
	want(t, b, "11", "G77", "11c", "PRETEND HEALTH", "6 Spouse", "X", "6 Self", "", "11a month", "02", "11a day", "03", "11a year", "1950", "11a F", "X", "4", f.name(x.Subscriber), "29", "")
	if !has(f.ByHand, "Attach the payment statement or denial from Pretend Health.") {
		t.Error(f.ByHand)
	}
}

func TestMedicareWithAnAuthorization(t *testing.T) {
	c, _ := ready(t)
	c.Authorization = "AUTH1"
	if f := Fill(c, office(t), today); !has(f.Errors, "one box for both") || len(f.Pages) != 0 {
		t.Error(f.Errors, len(f.Pages))
	}
}

func TestTexasMedicaid(t *testing.T) {
	_, c := ready(t)
	c.Authorization, c.Agency.Taxonomy = "PAN 12-3", "3416L0300X"
	x := c.Payer
	x.Kind, x.Name, x.Adjudication = engine.Medicare, "Medicare Part B", &engine.Adjudication{Lines: []engine.AdjudicatedLine{{PaidCents: 5001}, {PaidCents: 1000}}}
	c.OtherPayers = []engine.ClaimPayer{x}
	c.Note = "FIRST HOSPITAL LACKED NEUROSURGERY AND A BURN UNIT"
	c.Accident = &engine.Accident{Kind: "auto", State: "TX", Date: "2026-11-05"}
	c.AssignmentCode = "A"
	f, b := fill(t, c)
	want(t, b, "1 Medicaid", "X", "11", "MEDICARE PART B", "23", "PAN123", "29", "60 01", "10b YES", "X", "10b NO", "", "10b state", "TX", "10a NO", "X", "14 month", "11", "14 year", "26", "14 qualifier", "431",
		"24.1 I", "ZZ", "24.1 J", "3416L0300X", "24.1 J NPI", c.Agency.NPI, "33b", "ZZ3416L0300X", "27 YES", "X", "payer second line", "SUITE 5", "payer city", "EXAMPLETON TX 750010002",
		"19 first line", "NTEADDFIRST HOSPITAL", "19", "LACKED NEUROSURGERY AND A BURN UNIT", "32 street", f.words("", c.Ambulance.Destination.Address.Street, ""))
	if !has(f.ByHand, "Attach the payment statement or denial from Medicare Part B.") {
		t.Error(f.ByHand)
	}
	if !strings.Contains(strings.Join(f.ByHand, " "), "Box 32a") {
		t.Error(f.ByHand)
	}
	c.Ambulance.Destination.Kind, c.Ambulance.Destination.NPI = "hospital", c.Agency.NPI
	f, b = fill(t, c)
	want(t, b, "32a", c.Agency.NPI)
	if strings.Contains(strings.Join(f.ByHand, " "), "Box 32a") {
		t.Error(f.ByHand)
	}
	c.Note = "NOTE"
	c.OtherPayers[0].Adjudication.Date = "2026-12-10"
	_, b = fill(t, c)
	want(t, b, "19 first line", "", "19", "NTEADDNOTE", "24.1 B", "9", "11", "MEDICARE PART B 12102026")
	c.Note = strings.Repeat("LONG ", 20)
	if f := Fill(c, office(t), today); !has(f.Errors, "box 19") {
		t.Error(f.Errors)
	}
}

func TestInsuranceWithASecond(t *testing.T) {
	c, _ := ready(t)
	y := c.Payer
	c.Payer.Kind, c.Payer.OfficeAllyID, c.Payer.Name, c.Payer.GroupNumber = engine.Commercial, "T0003", "Pretend Health", "GRP-9"
	y.Kind, y.Name, y.MemberID, y.GroupNumber = engine.Commercial, "Other Plan", "ZZ 1", ""
	c.OtherPayers = []engine.ClaimPayer{y}
	c.Frequency, c.OriginalNumber = "7", "icn123"
	f, b := fill(t, c)
	want(t, b, "1 Group Health Plan", "X", "11", "GRP9", "11c", "PRETEND HEALTH", "11d YES", "X", "11d NO", "", "9", f.name(y.Subscriber), "9a", "ZZ1", "9d", "OTHER PLAN", "22", "7", "22 original number", "ICN123", "payer name", "PRETEND HEALTH & LIFE INC")
	if has(f.ByHand, "Attach") {
		t.Error("nobody has answered yet:", f.ByHand)
	}
	c.Payer.GroupNumber, c.OtherPayers = "", nil
	_, b = fill(t, c)
	want(t, b, "1 Other", "X", "11d NO", "X", "9", "")
	c.Payer.Kind = engine.Tricare
	_, b = fill(t, c)
	want(t, b, "1 TRICARE", "X", "1 Other", "")
	c.Payer.Kind = engine.WorkersComp
	f, b = fill(t, c)
	want(t, b, "4", "", "7", "")
	if !has(f.ByHand, "employer") {
		t.Error(f.ByHand)
	}
	c.Payer.MemberID, c.Payer.ClaimNumber = "", "WC-26-0099"
	c.Payer.Employer = &engine.Employer{Name: "Pretend Pipe & Supply", Address: c.Patient.Address}
	f, b = fill(t, c)
	want(t, b, "1a", "", "4", "PRETEND PIPE & SUPPLY", "6 Other", "X", "6 Self", "", "7 state", c.Patient.Address.State, "11", "WC260099", "11b qualifier", "Y4", "11b", "WC260099")
	if has(f.ByHand, "employer") {
		t.Error(f.ByHand)
	}
}

func TestSeveralSheets(t *testing.T) {
	_, c := ready(t)
	one := c.Lines[0]
	c.Lines = nil
	for range 13 {
		c.Lines = append(c.Lines, one)
	}
	c.TotalCents = 13 * one.ChargeCents
	f, _ := fill(t, c)
	if len(f.Pages) != 3 {
		t.Fatalf("%d sheets", len(f.Pages))
	}
	for i, p := range f.Pages {
		b := boxes(p)
		total := "CONTINUE"
		if i == 2 {
			total = money(c.TotalCents)
		}
		want(t, b, "28", total, "page", "PAGE 0"+string(rune('1'+i))+" OF 03", "21A", c.Diagnoses[0], "26", c.ClaimID)
	}
	if b := boxes(f.Pages[2]); b["24.1 D"] == "" || b["24.2 D"] != "" {
		t.Error("the thirteenth line should stand alone on the third sheet")
	}
}

func TestTripsOnOneForm(t *testing.T) {
	_, c := ready(t)
	c.Diagnoses = []string{"N186", "Z992", "R5381"}
	for i := range c.Lines {
		c.Lines[i].TripID = "A"
	}
	back := c.Lines[0]
	back.TripID = "B"
	c.Lines = append(c.Lines, back)
	c.Trips = []engine.ClaimTrip{{TripID: "A", Ambulance: c.Ambulance, Diagnoses: []int{1, 2}}, {TripID: "B", Ambulance: c.Ambulance, Diagnoses: []int{3, 1}, Note: "SECOND"}}
	c.Note = "FIRST"
	_, b := fill(t, c)
	want(t, b, "24.1 E", "AB", "24.3 E", "CA", "19", "NTEADDFIRST   NTEADDSECOND")
	c.Trips[1].Authorization = "OTHER"
	if f := Fill(c, office(t), today); !has(f.Errors, "different authorizations") {
		t.Error(f.Errors)
	}
	c.Trips[1].Authorization = ""
	c.Payer.Kind, c.Payer.OfficeAllyID = engine.Medicare, "T0001"
	c.Trips[1].Ambulance.Origin.Address.Zip = "79901"
	if f := Fill(c, office(t), today); !has(f.Errors, "different ZIP codes") {
		t.Error(f.Errors)
	}
}

// Nothing is ever cut to fit, and nothing the form cannot carry is dropped.
func TestWhatDoesNotFit(t *testing.T) {
	for name, change := range map[string]func(*engine.Claim, *Office){
		"Box 2 ":              func(c *engine.Claim, _ *Office) { c.Patient.LastName = strings.Repeat("LONG", 8) },
		"Box 1a ":             func(c *engine.Claim, _ *Office) { c.Payer.MemberID = strings.Repeat("1", 30) },
		"Box 24.1 ":           func(c *engine.Claim, _ *Office) { c.Lines[0].ChargeCents = 100000000 },
		"cannot carry":        func(c *engine.Claim, _ *Office) { c.Patient.LastName = "Łuk" },
		"no full mailing":     func(_ *engine.Claim, o *Office) { delete(o.Payers, "T0001") },
		"more than four":      func(c *engine.Claim, _ *Office) { c.Lines[0].Modifiers = []string{"RH", "GM", "QM", "GA", "GY"} },
		"has no lines":        func(c *engine.Claim, _ *Office) { c.Lines = nil },
		"replacement":         func(c *engine.Claim, _ *Office) { c.Frequency = "7" },
		"Box 14 needs a date": func(c *engine.Claim, _ *Office) { c.Accident = &engine.Accident{Kind: "other"} },
	} {
		c, _ := ready(t)
		o := office(t)
		change(c, o)
		if f := Fill(c, o, today); !has(f.Errors, name) || len(f.Pages) != 0 {
			t.Errorf("%s: %v, %d sheets", name, f.Errors, len(f.Pages))
		}
	}
	c, _ := ready(t)
	c.Patient.LastName, c.Patient.FirstName, c.Patient.MiddleName = "Peña-O'Neil Jr.", "José", "Luis"
	_, b := fill(t, c)
	want(t, b, "2", "PENA-O'NEIL JR, JOSE, L")
}

func TestWhatPeopleMustAdd(t *testing.T) {
	c, _ := ready(t)
	c.ReleaseCode = "I"
	o := office(t)
	o.Agencies = nil
	f := Fill(c, o, today)
	if b := boxes(f.Pages[0]); b["31"] != "" || b["12"] != "" {
		t.Error("signed for somebody", b["31"], b["12"])
	}
	for _, s := range []string{"Box 12", "Box 31", "Box 33"} {
		if !has(f.ByHand, s) {
			t.Errorf("%s is not asked for: %v", s, f.ByHand)
		}
	}
}

func TestWords(t *testing.T) {
	f := &Form{}
	for in, want := range map[string]string{"12 1/2 N. Main St.,Apt.#5": "12 1/2 N MAIN ST APT 5", "2.5 mi; $1,200": "2.5 MI 1200", "St.Mary's": "ST MARYS", "U.S. Hwy-90": "US HWY 90", "A/B (old)": "A B OLD", "  ": ""} {
		if got := f.words("", in, ""); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

// No two boxes may touch, and all must be on the sheet.
func TestBoxesDoNotOverlap(t *testing.T) {
	taken := map[[2]int]string{}
	for name, s := range spots {
		for i := range s.width {
			at := [2]int{s.line + down, s.col + i}
			if at[0] < 1 || at[0] > rows || at[1] < 1 || at[1] > cols {
				t.Errorf("%s is off the sheet", name)
			}
			if o := taken[at]; o != "" {
				t.Errorf("%s and %s overlap", name, o)
			}
			taken[at] = name
		}
	}
	for _, p := range strings.Split(strings.TrimRight(Aligner().Text(), "\n"), "\n") {
		if len(p) > cols {
			t.Error("a line is too long")
		}
	}
}

// A reader that knows nothing of this code must find each value where it belongs.
func TestPDF(t *testing.T) {
	c, _ := ready(t)
	f, _ := fill(t, c)
	body := PDF(f.Pages, Offset{Right: 10, Down: 20})
	if !bytes.HasPrefix(body, []byte("%PDF-1.4")) || !bytes.Contains(body, []byte("/PrintScaling /None")) {
		t.Error("not the PDF we want")
	}
	for _, m := range regexp.MustCompile(`(?m)^(\d{10}) 00000 n`).FindAllSubmatch(body, -1) { // every object is where the table says
		n := 0
		for _, d := range m[1] {
			n = n*10 + int(d-'0')
		}
		if !regexp.MustCompile(`^\d+ 0 obj`).Match(body[n:]) {
			t.Errorf("no object at %d", n)
		}
	}
	tool, err := exec.LookPath("pdftotext")
	if err != nil {
		t.Skip("pdftotext is not installed")
	}
	name := filepath.Join(t.TempDir(), "f.pdf")
	os.WriteFile(name, PDF(f.Pages, Offset{}), 0o600)
	out, err := exec.Command(tool, "-bbox", name, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	// Box 1a starts 0.3 + 4.9 inches in, on print line 11.
	m := regexp.MustCompile(`xMin="374\.4\d*" yMin="(\d+)[.\d]*" xMax="[\d.]+" yMax="(\d+)[.\d]*">` + c.Payer.MemberID).FindSubmatch(out)
	if m == nil {
		t.Fatalf("box 1a is not where it belongs:\n%s", out)
	}
}

// World's bug 67: a long name, and a city that leaves no room for nine digits.
func TestLongNames(t *testing.T) {
	c, _ := ready(t)
	c.Agency.Name = "Cedar Bayou Sample Fire and EMS"
	o := office(t)
	if f := Fill(c, o, today); !has(f.Errors, "name_on_form") {
		t.Error(f.Errors)
	}
	s := o.Agencies[c.AgencyID]
	s.NameOnForm = "Cedar Bayou Sample Fire & EMS"
	o.Agencies[c.AgencyID] = s
	c.Ambulance.Origin.Address.City, c.Ambulance.Origin.Address.Zip = "Fredericksburg", "78624-1234"
	f := Fill(c, o, today)
	if len(f.Errors) > 0 {
		t.Fatal(f.Errors)
	}
	got := map[string]string{}
	for _, b := range f.Pages[0].Boxes {
		got[b.Box] = b.Value
	}
	if got["33 name"] != "CEDAR BAYOU SAMPLE FIRE & EMS" || got["32 city"] != "FREDERICKSBURG TX 78624" {
		t.Errorf("%q %q", got["33 name"], got["32 city"])
	}
	s.NameOnForm += " of the County"
	o.Agencies[c.AgencyID] = s
	if f := Fill(c, o, today); !has(f.Errors, "box 33 has room for 29") {
		t.Error(f.Errors)
	}
}

// Box 24C marks an emergency for the payers that read it.
func TestEmergencyMark(t *testing.T) {
	c, _ := ready(t)
	for _, x := range []struct {
		kind   string
		urgent bool
		want   string
	}{{engine.Commercial, true, "Y"}, {engine.Commercial, false, ""}, {engine.OtherMedicaid, true, "Y"}, {engine.Medicare, true, ""}, {engine.TexasMedicaid, true, ""}} {
		c.Payer.Kind, c.Ambulance.Emergency = x.kind, x.urgent
		_, b := fill(t, c)
		want(t, b, "24.1 C", x.want, "24.2 C", x.want, "24.3 C", "")
	}
}

func TestAccidentAndStay(t *testing.T) {
	c, _ := ready(t)
	c.Accident, c.AdmittedOn = &engine.Accident{Kind: "other", Date: "2026-12-20"}, "2026-12-21"
	c.Payer.Kind = engine.Commercial
	_, b := fill(t, c)
	want(t, b, "10c YES", "X", "14 day", "20", "14 qualifier", "431", "15 month", "12", "15 day", "20", "15 year", "26", "15 qualifier", "439", "18 month", "12", "18 day", "21", "18 year", "26")
	c.Payer.Kind = engine.Medicare
	_, b = fill(t, c)
	want(t, b, "14 day", "20", "15 day", "", "15 qualifier", "", "18 day", "")
}
