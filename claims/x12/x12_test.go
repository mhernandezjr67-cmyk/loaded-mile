package x12_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

var when = time.Date(2026, 12, 30, 14, 5, 0, 0, time.UTC)

func envelope() x12.Envelope {
	return x12.Envelope{Sender: x12.Sender{ID: "PRETENDBILL", Name: "Pretend Billing", ContactName: "Pat Example", ContactPhone: "(555) 555-0100"}, Control: 7, Time: when, Test: true}
}

func claims(t *testing.T) []*engine.Claim {
	t.Helper()
	out := []*engine.Claim{}
	for _, r := range sample.Batch().Check().Results {
		if r.Claim != nil {
			out = append(out, r.Claim)
		}
	}
	return out
}

func write(t *testing.T, cs ...*engine.Claim) string {
	t.Helper()
	o, err := x12.Write(envelope(), cs)
	if err != nil {
		t.Fatal(err)
	}
	// Set CLAIMS_DUMP_DIR to keep each file, to run through an outside validator.
	if d := os.Getenv("CLAIMS_DUMP_DIR"); d != "" {
		dumped++
		os.WriteFile(filepath.Join(d, fmt.Sprintf("%s_%02d.837", strings.ReplaceAll(t.Name(), "/", "_"), dumped)), o.Body, 0o600)
	}
	return string(o.Body)
}

var dumped int

// The whole file for one claim, segment by segment, so any change is noticed.
func TestWholeFile(t *testing.T) {
	c := claims(t)[0]
	got := strings.ReplaceAll(write(t, c), "~", "~\n")
	want := `ISA*00*          *00*          *ZZ*PRETENDBILL    *ZZ*330897513      *261230*1405*^*00501*000000007*0*T*:~
GS*HC*PRETENDBILL*OA*20261230*1405*7*X*005010X222A1~
ST*837*0001*005010X222A1~
BHT*0019*00*000000007-0001*20261230*1405*CH~
NM1*41*2*PRETEND BILLING*****46*PRETENDBILL~
PER*IC*PAT EXAMPLE*TE*5555550100~
NM1*40*2*OFFICE ALLY*****46*330897513~
HL*1**20*1~
NM1*85*2*BAYLINE EMS*****XX*9000000015~
N3*12 DOCK ST~
N4*HOUSTON*TX*770890001~
REF*EI*001234567~
HL*2*1*22*0~
SBR*P*18*******MB~
NM1*IL*1*PICKERING*DALE****MI*0F62HN3DA80~
N3*2716 JUNIPER PASS~
N4*HOUSTON*TX*77089~
DMG*D8*19440715*M~
NM1*PR*2*MEDICARE PART B*****PI*T0001~
CLM*` + c.ClaimID + `*1856.8***41:B:1*Y*A*Y*Y~
CR1****A*DH*9.4~
CRC*07*Y*04*06*09~
HI*ABK:M25551~
NM1*PW*2~
N3*2716 JUNIPER PASS~
N4*HOUSTON*TX*77089~
NM1*45*2*ST. BRENDAN MEDICAL CENTER~
N3*4100 HERON BAY LN~
N4*HOUSTON*TX*77030~
LX*1~
SV1*HC:A0427:RH*1650*UN*1***1**Y~
DTP*472*D8*20261221~
REF*6R*` + c.ClaimID + `-1~
LX*2~
SV1*HC:A0425:RH*206.8*UN*9.4***1**Y~
DTP*472*D8*20261221~
REF*6R*` + c.ClaimID + `-2~
SE*36*0001~
GE*1*7~
IEA*1*000000007~
`
	if got != want {
		g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
		for i := range w {
			if i >= len(g) || g[i] != w[i] {
				t.Fatalf("line %d\n got %s\nwant %s", i+1, g[min(i, len(g)-1)], w[i])
			}
		}
		t.Fatal("extra lines at the end")
	}
}

func contains(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w+"~") {
			t.Errorf("missing %s in\n%s", w, strings.ReplaceAll(body, "~", "~\n"))
		}
	}
}

func TestEveryOptionalPart(t *testing.T) {
	c := *claims(t)[0]
	c.Authorization, c.PCSNote = "TESTUTN0001", "PCS ON FILE 20261220"
	c.Accident = &engine.Accident{Kind: "auto", Date: "2026-12-20", State: "TX"}
	c.Diagnoses = []string{"M25551", "R55", "R42", "R11", "R10"}
	c.Ambulance.WeightLb, c.Ambulance.PatientsOnBoard = 180, 2
	c.Agency.Taxonomy, c.Patient.MiddleName = "341600000X", "Ray"
	c.Payer.GroupNumber = "GRP1"
	contains(t, write(t, &c), "REF*G1*TESTUTN0001", "NTE*CER*PCS ON FILE 20261220", "DTP*439*D8*20261220", "HI*ABK:M25551*ABF:R55*ABF:R42*ABF:R11*ABF:R10", "CR1*LB*180**A*DH*9.4",
		"QTY*PT*2", "PRV*BI*PXC*341600000X", "SBR*P*18*GRP1******MB", "SV1*HC:A0427:RH*1650*UN*1***1:2:3:4**Y")
	if !strings.Contains(write(t, &c), "*Y*A*Y*Y**AA:::TX~") {
		t.Error("the accident code is wrong")
	}

	// The patient is covered through someone else.
	c = *claims(t)[0]
	c.Payer.Relationship = "01"
	c.Payer.Subscriber = engine.ClaimPerson{LastName: "Pickering", FirstName: "Marjorie", BirthDate: "1946-01-02", Sex: "F", Address: c.Patient.Address}
	c.Patient.DeathDate = "2026-12-21"
	contains(t, write(t, &c), "HL*2*1*22*1", "SBR*P********MB", "NM1*IL*1*PICKERING*MARJORIE****MI*0F62HN3DA80", "HL*3*2*23*0", "PAT*01****D8*20261221", "NM1*QC*1*PICKERING*DALE")

	// An earlier payer has paid, with two adjustments in one group.
	c = *claims(t)[0]
	first := c.Payer
	first.Name, first.OfficeAllyID, first.MemberID, first.FilingCode, first.Position = "Job Plan", "T0009", "0JOB1", "CI", "P"
	first.Adjudication = &engine.Adjudication{Date: "2026-12-28", Lines: []engine.AdjudicatedLine{
		{HCPCS: "A0427", PaidCents: 100000, Adjustments: []engine.Adjustment{{Group: "CO", Reason: "45", AmountCents: 40000}, {Group: "CO", Reason: "97", AmountCents: 5000}, {Group: "PR", Reason: "2", AmountCents: 20000}}},
		{HCPCS: "A0425", PaidCents: 20680}}}
	c.OtherPayers = []engine.ClaimPayer{first}
	c.Payer.Position, c.Payer.InsuranceType = "S", "12"
	contains(t, write(t, &c), "SBR*S*18***12****MB", "SBR*P*18*******CI", "AMT*D*1206.8", "OI***Y***Y", "NM1*PR*2*JOB PLAN*****PI*T0009", "SVD*T0009*1000*HC:A0427:RH**1", "CAS*CO*45*400**97*50", "CAS*PR*2*200~DTP*573*D8*20261228~AMT*EAF*200", "SVD*T0009*206.8*HC:A0425:RH**9.4~DTP*573*D8*20261228~AMT*EAF*0")

	// Died before loading: no trip details, no mileage.
	c = *claims(t)[0]
	c.Lines = []engine.ClaimLine{{HCPCS: "A0429", Modifiers: []string{"QL"}, Units: 1000, ChargeCents: 115000}}
	c.TotalCents, c.Ambulance.Transported, c.Patient.DeathDate = 115000, false, "2026-12-21"
	body := write(t, &c)
	contains(t, body, "SV1*HC:A0429:QL*1150*UN*1***1**Y", "PAT*****D8*20261221")
	for _, no := range []string{"CR1*", "CRC*", "NM1*45*", "A0425"} {
		if strings.Contains(body, no) {
			t.Errorf("%s should not be there", no)
		}
	}
}

func TestNamesAreMadeSafe(t *testing.T) {
	c := *claims(t)[0]
	c.Patient.LastName, c.Payer.Subscriber.LastName = "Muñoz  Peña", "Muñoz  Peña"
	contains(t, write(t, &c), "NM1*IL*1*MUNOZ PENA*DALE****MI*0F62HN3DA80")
	for _, bad := range []string{"Pick~ering", "Pick*ering", "Pick:ering", "Pick^ering", "李", "", strings.Repeat("A", 61)} {
		c.Payer.Subscriber.LastName = bad
		if _, err := x12.Write(envelope(), []*engine.Claim{&c}); err == nil {
			t.Errorf("accepted the last name %q", bad)
		}
	}
}

func TestWriterRefusals(t *testing.T) {
	c := claims(t)[0]
	for name, f := range map[string]func(*x12.Envelope, *engine.Claim){
		"control 0": func(e *x12.Envelope, _ *engine.Claim) { e.Control = 0 }, "control too big": func(e *x12.Envelope, _ *engine.Claim) { e.Control = 1_000_000_000 },
		"sender": func(e *x12.Envelope, _ *engine.Claim) { e.Sender.ID = "a*b" }, "phone": func(e *x12.Envelope, _ *engine.Claim) { e.Sender.ContactPhone = "12" },
		"test claim in a real file": func(e *x12.Envelope, _ *engine.Claim) { e.Test = false }, "total wrong": func(_ *x12.Envelope, c *engine.Claim) { c.TotalCents++ },
		"agency ZIP": func(_ *x12.Envelope, c *engine.Claim) { c.Agency.Address.Zip = "77089" }, "no diagnosis": func(_ *x12.Envelope, c *engine.Claim) { c.Diagnoses = nil },
	} {
		e, copy := envelope(), *c
		f(&e, &copy)
		if _, err := x12.Write(e, []*engine.Claim{&copy}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := x12.Write(envelope(), nil); err == nil {
		t.Error("an empty file was accepted")
	}
	if _, err := x12.Write(envelope(), []*engine.Claim{c, c}); err == nil {
		t.Error("the same claim twice was accepted")
	}
}

func TestDamagedFilesAreRefused(t *testing.T) {
	good := write(t, claims(t)...)
	if _, err := x12.Parse([]byte(good)); err != nil {
		t.Fatal(err)
	}
	if _, err := x12.Parse([]byte("\ufeff" + strings.ReplaceAll(good, "~", "~\r\n"))); err != nil {
		t.Error("line breaks should be fine:", err)
	}
	for n := 0; n < len(good)-1; n += 7 { // cut anywhere
		if _, err := x12.Parse([]byte(good[:n])); err == nil {
			t.Fatalf("a file cut at %d of %d was accepted", n, len(good))
		}
	}
	for _, seg := range []string{"SE*", "GE*", "GS*", "ST*837*0002", "HL*1", "IEA*"} { // drop one segment
		i := strings.Index(good, "~"+seg)
		j := i + 1 + strings.Index(good[i+1:], "~")
		if _, err := x12.Parse([]byte(good[:i] + good[j:])); err == nil {
			t.Errorf("a file without %s was accepted", seg)
		}
	}
	for _, s := range []string{good + good, good + "ST*1~", strings.Replace(good, "ISA*00", "ISA|00", 1)} {
		if _, err := x12.Parse([]byte(s)); err == nil {
			t.Error("a strange file was accepted")
		}
	}
}

const isa = "ISA*00*          *00*          *ZZ*330897513      *ZZ*PRETENDBILL    *261230*1500*^*00501*000000001*0*T*:~"

func wrap(kind, version string, segs string) []byte {
	n := strings.Count(segs, "~") + 2
	return []byte(isa + "GS*" + kind + "*OA*PRETENDBILL*20261230*1500*1*X*" + version + "~ST*" + map[string]string{"FA": "999", "HN": "277"}[kind] + "*0001*" + version + "~" + segs + "SE*" + itoa(n) + "*0001~GE*1*1~IEA*1*000000001~")
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + itoa(n%10)
}

func read(t *testing.T, name string, body []byte) *x12.Reply {
	t.Helper()
	r, err := x12.Read(name, body)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func Test999(t *testing.T) {
	r := read(t, "7_PRETENDBILL_OATEST_837P_000000007.837_999.999", wrap("FA", "005010X231A1",
		"AK1*HC*7*005010X222A1~AK2*837*0001~IK5*A~AK2*837*0002~IK3*N4*17*2010BA*8~IK4*3*116*4*7~IK4*1*19*1~IK5*R*5~AK2*837*0003~IK5*E~AK2*837*0004~AK9*P*4*4*2~"))
	want := []string{x12.Received, x12.Rejected, x12.Received, x12.Unclear}
	for i, w := range want {
		if o := r.Outcomes[i]; o.Status != w || o.GroupControl != "7" {
			t.Errorf("set %d: %+v", i+1, o)
		}
	}
	if e := r.Outcomes[1].Errors; len(e) != 2 || e[0].Loop != "2010BA" || e[0].Element != "3" || e[0].Value != "7" || e[1].Element != "1" {
		t.Errorf("%+v", e)
	}
	if r.Kind != "999" || r.FileID != "7" {
		t.Errorf("%+v", r)
	}
	for _, c := range []struct{ segs, want string }{
		{"AK1*HC*7~AK9*R*1*1*0~", x12.Rejected}, {"AK1*HC*7~AK9*A*1*1*1~", x12.Received}, {"AK1*HC*7~AK9*Q*1*1*1~", x12.Unclear},
		{"AK1*HC*7~AK2*837*0001~IK5*A~AK9*R*1*1*0~", x12.Unclear}, {"AK1*HC*7~AK2*837*0001~IK5*Z~AK9*A*1*1*1~", x12.Unclear},
	} {
		if o := read(t, "x", wrap("FA", "005010X231A1", c.segs)).Outcomes[0]; o.Status != c.want {
			t.Errorf("%s gave %s", c.segs, o.Status)
		}
	}
}

func TestTA1(t *testing.T) {
	for code, want := range map[string]string{"A": x12.Received, "E": x12.Received, "R": x12.Rejected, "?": x12.Unclear} {
		r := read(t, "x", []byte(isa+"TA1*000000007*261230*1405*"+code+"*025~IEA*0*000000001~"))
		if o := r.Outcomes[0]; r.Kind != "TA1" || o.Status != want || o.InterchangeControl != "000000007" || o.Codes[0].Code != "025" {
			t.Errorf("%s: %+v", code, o)
		}
	}
}

func Test277CA(t *testing.T) {
	head := "BHT*0085*08*1*20261230*1500*TH~HL*1**20*1~NM1*PR*2*PRETEND*****46*P~HL*2*1*21*1~NM1*41*2*X*****46*P~TRN*2*000000007-0001~"
	pt := func(rest string) []byte {
		return wrap("HN", "005010X214", head+"STC*A1:19:PR*20261230*WQ*1~HL*3*2*19*1~NM1*85*2*X*****XX*9~HL*4*3*PT~NM1*QC*1*A*B~TRN*2*LMABC~"+rest)
	}
	for _, c := range []struct{ name, rest, want string }{
		{"accepted", "STC*A2:20:PR*20261230*WQ*1~REF*1K*P123~", x12.Accepted}, {"received", "STC*A1:19:PR*20261230*WQ*1~", x12.Received},
		{"missing", "STC*A6:164:IL*20261230*U*1~", x12.Rejected}, {"invalid", "STC*A7:500:PW*20261230*U*1~", x12.Rejected}, {"returned", "STC*A3:54*20261230*U*1~", x12.Rejected}, {"related", "STC*A8:400*20261230*U*1~", x12.Rejected},
		{"not found", "STC*A4:35*20261230*U*1~", x12.Unclear}, {"split", "STC*A5:0*20261230*WQ*1~", x12.Unclear}, {"unknown category", "STC*Z9:1*20261230*WQ*1~", x12.Unclear},
		{"category and action argue", "STC*A7:500*20261230*WQ*1~", x12.Unclear}, {"action refuses, category accepts", "STC*A2:20*20261230*U*1~", x12.Unclear},
		{"no status", "REF*1K*P~", x12.Unclear}, {"claim accepted but a line refused", "STC*A2:20*20261230*WQ*1~SVC*HC:A0427*1~STC*A7:453*20261230*U~", x12.Unclear},
	} {
		o := read(t, "x", pt(c.rest)).Outcomes[0]
		if o.Status != c.want || o.ClaimID != "LMABC" || o.BatchRef != "000000007-0001" || o.Message == "" {
			t.Errorf("%s: %+v", c.name, o)
		}
	}
	o := read(t, "x", pt("STC*A7:164:IL*20261230*U*1******A7:158:IL*A7:21~")).Outcomes[0]
	if len(o.Codes) != 3 || o.Codes[1].Code != "158" || o.Codes[1].Entity != "IL" || !strings.Contains(o.Message, "birth date") {
		t.Errorf("%+v", o)
	}
	r := read(t, "x", wrap("HN", "005010X214", head+"STC*A3:24*20261230*U*1~"))
	if len(r.Outcomes) != 1 || r.Outcomes[0].Status != x12.Rejected || r.Outcomes[0].BatchRef != "000000007-0001" || r.From != x12.FromPayer {
		t.Errorf("batch refusal: %+v", r)
	}
	r = read(t, "x", wrap("HN", "005010X214", head+"STC*A1:19:PR*20261230*WQ*1~HL*3*2*19*0~NM1*85*2*X*****XX*9~TRN*1*0~STC*A8:562:85*20261230*U*1~"))
	if len(r.Outcomes) != 1 || r.Outcomes[0].Status != x12.Rejected {
		t.Errorf("agency refusal: %+v", r)
	}
	if _, err := x12.Read("x", wrap("HN", "005010X212", head)); err == nil {
		t.Error("a claim status answer (276/277) was taken for a 277CA")
	}
}

func row(fields ...any) string {
	line := []rune(strings.Repeat(" ", 260))
	for i := 0; i < len(fields); i += 2 {
		copy(line[fields[i].(int)-1:], []rune(fields[i+1].(string)))
	}
	return strings.TrimRight(string(line), " ")
}

func TestOfficeAllyTextReports(t *testing.T) {
	claim := func(n, id, errs string) string {
		return row(1, n, 8, "5000000001", 38, "PICKERING,DALE", 122, id, 137, "900000001", 147, "T0001", 154, errs)
	}
	body := "File Summary\r\nTotal rejected claims: 1\r\n" + claim("1", "LMBEFORE", "") + "\r\nERROR CLAIM DETAIL\r\n" + claim("1", "LMBAD", "12,34") + "\r\nACCEPTED CLAIM DETAIL\r\n" + claim("2", "LMGOOD", "") + "\r\nPENDING CLAIM DETAIL\r\n" + claim("3", "LMWAIT", "") + "\r\nOTHER CLAIM DETAIL\r\n" + claim("4", "LMODD", "")
	r := read(t, "FS_HCFA_700000001_IN_C.txt", []byte(body))
	want := map[string]string{"LMBEFORE": x12.Unclear, "LMBAD": x12.Rejected, "LMGOOD": x12.Accepted, "LMWAIT": x12.Received, "LMODD": x12.Unclear}
	if len(r.Outcomes) != len(want) || r.FileID != "700000001" || r.From != x12.FromClearinghouse {
		t.Fatalf("%+v", r)
	}
	for _, o := range r.Outcomes {
		if want[o.ClaimID] != o.Status {
			t.Errorf("%+v", o)
		}
	}
	if !strings.Contains(r.Outcomes[1].Message, "12,34") {
		t.Error("the error text was lost")
	}
	line := func(id, st, msg string) string {
		return row(5, "700000001", 15, "5000000001", 27, id, 42, "PICKERING,DALE", 62, "1856.8", 123, "REF1", 143, st, 153, msg)
	}
	r = read(t, "700000001_EDI_STATUS_20261230.txt", []byte(strings.Join([]string{"header", line("LMA", "ACCEPTED", "ok"), line("LMB", "REJECTED", "bad member"), line("LMC", "PENDED", "")}, "\n")))
	if len(r.Outcomes) != 3 || r.Outcomes[0].Status != x12.Accepted || r.Outcomes[1].Status != x12.Rejected || r.Outcomes[1].Message != "bad member" || r.Outcomes[2].Status != x12.Unclear || r.From != x12.FromPayer {
		t.Errorf("%+v", r.Outcomes)
	}
}

func TestOtherFiles(t *testing.T) {
	if r := read(t, "notes.txt", []byte("hello")); r.Kind != "unknown" {
		t.Error(r.Kind)
	}
	if _, err := x12.Read("7_x.837_999.999", []byte(isa+"GS*FA")); err == nil {
		t.Error("a cut 999 was accepted")
	}
}

func FuzzRead(f *testing.F) {
	f.Add("FS_HCFA_1_IN_C.txt", []byte("ERROR CLAIM DETAIL\n1"))
	f.Add("1_EDI_STATUS_20261230.txt", []byte(strings.Repeat("1", 300)))
	f.Add("x", wrap("HN", "005010X214", "HL*1**PT~STC*A7~TRN*2~STC~"))
	f.Add("x", wrap("FA", "005010X231A1", "IK5*A~IK4~AK2~IK4~IK3~IK4~IK4~AK9~"))
	f.Add("x", []byte(isa+"TA1~IEA*0*000000001~"))
	f.Fuzz(func(t *testing.T, name string, body []byte) {
		if r, err := x12.Read(name, body); err == nil && r == nil {
			t.Error("no reply and no error")
		}
	})
}

// The licensed guide is not here, but CMS's own list is public. This compares the
// checker's idea of the allowed values with the list when a copy is nearby.
func TestAgainstCMSList(t *testing.T) {
	path := os.Getenv("CMS_837P_EDITS")
	if path == "" {
		t.Skip("set CMS_837P_EDITS to a text copy of CMS Transmittal 1947 to run this")
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`2310E.NM101 must be "PW"`, `2310F.NM101 must be "45"`, `2300.CR105 must be "DH"`, `2300.CRC01 must be "07"`, `2300.CLM05-3 must be "1"`, `2000B.SBR09 must be "MB"`, `2400.QTY01 must be "PT"`} {
		if !strings.Contains(string(raw), s) {
			t.Errorf("CMS's list no longer says %s", s)
		}
	}
}

// The note the engine really makes for a Texas Medicaid transfer must fit a claim file.
func TestTransferNoteAsTheEngineWritesIt(t *testing.T) {
	b := sample.Batch()
	yes, no := true, false
	for _, trip := range b.Trips {
		if trip.TripID != "2005" {
			continue
		}
		trip.Origin.Kind, trip.Destination.Kind, trip.ServiceLacked = "hospital", "hospital", "cardiac catheterization"
		trip.Call = engine.Call{EmergencyLine: &no, Scheduled: &yes, Repetitive: &no}
		trip.Authorizations = []engine.Authorization{{Kind: "texas_medicaid", Number: "TESTPAN1", Decision: "approved", ValidFrom: "2026-01-01", ValidTo: "2027-12-31", RequestedBy: "facility"}}
		b.Trips = []engine.Trip{trip}
		r := b.Check().Results[0]
		if r.Claim == nil {
			t.Fatalf("%+v", r.Holds)
		}
		contains(t, write(t, r.Claim), "NTE*ADD*1ST HOSP LACKED CARDIAC CATHETERIZATION")
		return
	}
	t.Fatal("no trip 2005")
}

func TestReplacementsAndNotes(t *testing.T) {
	c := *claims(t)[0]
	c.Payer.Kind, c.Payer.FilingCode, c.Authorization = engine.Commercial, "CI", "A1"
	c.Frequency, c.OriginalNumber = "7", "ICN 7"
	contains(t, write(t, &c), "REF*G1*A1~REF*F8*ICN 7")
	for name, spoil := range map[string]func(*engine.Claim){
		"no payer number": func(c *engine.Claim) { c.OriginalNumber = "" }, "frequency 8": func(c *engine.Claim) { c.Frequency = "8" },
		"medicare": func(c *engine.Claim) { c.Payer.Kind = engine.Medicare }, "two notes": func(c *engine.Claim) { c.Note, c.PCSNote = "A", "B" },
	} {
		x := c
		spoil(&x)
		if _, err := x12.Write(envelope(), []*engine.Claim{&x}); err == nil {
			t.Errorf("%s was written", name)
		}
	}
}

// day is a morning ride and the ride home on one Texas Medicaid claim.
func day(t *testing.T) *engine.Claim {
	t.Helper()
	b := sample.Batch()
	yes, no := true, false
	for _, out := range b.Trips {
		if out.TripID != "2005" {
			continue
		}
		out.Origin.Kind, out.Destination.Kind, out.ServiceLacked, out.PickupTime = "hospital", "hospital", "mri", "08:00"
		out.Call = engine.Call{EmergencyLine: &no, Scheduled: &yes, Repetitive: &no}
		out.Authorizations = []engine.Authorization{{Kind: "texas_medicaid", Number: "PAN1", Decision: "approved", ValidFrom: "2026-01-01", ValidTo: "2027-12-31", RequestedBy: "facility"}}
		back := out
		back.TripID, back.PickupTime, back.PatientsOnBoard = "2005R", "11:00", 1
		back.Origin, back.Destination = out.Destination, out.Origin
		back.Destination.Kind, back.TransportReason, back.ServiceLacked = "skilled_nursing", "nearest_facility", ""
		back.Authorizations = []engine.Authorization{out.Authorizations[0]}
		back.Authorizations[0].Number = "PAN2"
		back.Diagnoses = append([]string{"Z99.89"}, out.Diagnoses...)
		b.Trips, b.JoinTexasDays = []engine.Trip{back, out}, true
		r := b.Check().Results
		if r[1].Claim == nil || len(r[1].Claim.Trips) != 2 {
			t.Fatalf("%+v %+v", r[0].Holds, r[1].Holds)
		}
		return r[1].Claim
	}
	t.Fatal("no trip 2005")
	return nil
}

func TestSeveralTripsOnOneClaim(t *testing.T) {
	c := day(t)
	body := write(t, c)
	contains(t, body, "REF*G1*PAN1", "NTE*ADD*1ST HOSP LACKED MRI", "LX*4", "REF*G1*PAN2", "REF*6R*"+c.ClaimID+"-3")
	lines := strings.Split(body[strings.Index(body, "LX*1~"):], "LX*")[1:]
	if len(lines) != 4 {
		t.Fatalf("%d lines", len(lines))
	}
	for i, l := range lines {
		second := i >= 2
		if strings.Contains(l, "CR1*") || strings.Contains(l, "CRC*") { // the ride home was as long, for the same reason
			t.Errorf("line %d says again what the claim says: %s", i+1, l)
		}
		if strings.Contains(l, "NM1*PW*2~") != second || strings.Contains(l, "NM1*45*2*") != second || strings.Contains(l, "REF*G1*PAN2~") != second {
			t.Errorf("line %d: %s", i+1, l)
		}
	}
	if !strings.Contains(lines[0], "**1~") && !strings.Contains(lines[0], "***1") || !strings.Contains(lines[2], ":HN*") {
		t.Errorf("%s\n%s", lines[0], lines[2])
	}
	f, err := x12.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if bad := x12.CheckSet(f, f.Transactions()[0]); len(bad) > 0 {
		t.Errorf("%+v", bad)
	}
	// A ride home that was longer, from the same door to another one, says just that.
	longer := *c
	longer.Trips = append([]engine.ClaimTrip(nil), c.Trips...)
	longer.Trips[1].Ambulance.Miles = 10100
	longer.Trips[1].Ambulance.Origin = c.Ambulance.Origin
	body = write(t, &longer)
	last := body[strings.Index(body, "LX*4~"):]
	if !strings.Contains(last, "CR1****") || !strings.Contains(last, "*DH*10.1~") || strings.Contains(last, "CRC*") || strings.Contains(last, "NM1*PW*") || !strings.Contains(last, "NM1*45*2*") {
		t.Error(last)
	}
	broken := *c
	broken.Lines = append([]engine.ClaimLine(nil), c.Lines...)
	broken.Lines[1].TripID = "nobody"
	if _, err := x12.Write(envelope(), []*engine.Claim{&broken}); err == nil {
		t.Error("a line of no trip was written")
	}
}

// Veterans Affairs and TRICARE keep their own filing codes, and VA's approval number.
func TestVAAndTricareFiles(t *testing.T) {
	for kind, code := range map[string]string{engine.VA: "VA", engine.Tricare: "CH"} {
		c := *claims(t)[0]
		c.Payer.Kind, c.Payer.FilingCode, c.Payer.Name, c.Payer.MemberID, c.Authorization = kind, code, "Pretend "+code, "0012345678V123456", "VA0001234567"
		got := write(t, &c)
		for _, s := range []string{"*" + code + "~", "REF*G1*VA0001234567~", "*MI*0012345678V123456~"} {
			if !strings.Contains(got, s) {
				t.Errorf("%s: no %s in the file", kind, s)
			}
		}
	}
}

// Care without a transport: one line, no letters, no ride and no drop-off.
func TestNoTransportFile(t *testing.T) {
	c := *claims(t)[0]
	c.Payer.Kind, c.Payer.FilingCode, c.Payer.Name = engine.Tricare, "CH", "Pretend CH"
	c.Lines, c.TotalCents = []engine.ClaimLine{{HCPCS: "A0998", Units: 1000, ChargeCents: 35000}}, 35000
	c.Ambulance.Transported, c.PCSNote, c.Note = false, "", ""
	got := write(t, &c)
	if !strings.Contains(got, "SV1*HC:A0998*350*UN*1***1") || strings.Contains(got, "CR1*") || strings.Contains(got, "NM1*45*") || !strings.Contains(got, "NM1*PW*2~") {
		t.Error(strings.ReplaceAll(got, "~", "~\n"))
	}
}

// Texas Medicaid's guide puts the insurer that went first in fixed positions.
func TestInsurerBeforeTexasMedicaid(t *testing.T) {
	c := *claims(t)[0]
	first := c.Payer
	first.Kind, first.Name, first.FilingCode, first.Phone, first.Address = engine.Commercial, "Pretend Health", "CI", "555-555-0144", &engine.Address{Street: "1234 Pretend Insurance Plaza", City: "Exampleton", State: "TX", Zip: "75001-0002"}
	first.Position = "P"
	first.Adjudication = &engine.Adjudication{Date: "2026-12-10"}
	for _, l := range c.Lines {
		first.Adjudication.Lines = append(first.Adjudication.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, PaidCents: l.ChargeCents})
	}
	c.Payer.Kind, c.Payer.Name, c.Payer.FilingCode, c.Payer.MemberID, c.Payer.Position, c.Payer.InsuranceType = engine.TexasMedicaid, "Texas Medicaid", "MC", "123456789", "S", ""
	c.PCSNote, c.OtherPayers = "", []engine.ClaimPayer{first}
	got := write(t, &c)
	contains(t, got, "PWK*EB*EL***AC*A5Q155555501441234 PRETEND INSUR", "PWK*EB*EL***AC*A5R1EXAMPLETON          TX750010002", "PWK*EB*EL***AC*B8Z120261210", "DTP*573*D8*20261210")
	c.OtherPayers[0].Phone = ""
	if got = write(t, &c); strings.Contains(got, "A5Q") || strings.Contains(got, "A5R") || !strings.Contains(got, "B8Z1") {
		t.Error("an insurer without a phone number")
	}
	c.OtherPayers[0].Kind = engine.MedicareAdvantage
	if got = write(t, &c); strings.Contains(got, "PWK*") {
		t.Error("a Medicare plan is not other insurance")
	}
}

// hospitalClaims are the sample's Medicare trips as a hospital would bill them.
func hospitalClaims(t *testing.T) []*engine.Claim {
	t.Helper()
	yes := true
	b := sample.Batch()
	b.Agencies[0].InstitutionBased = &yes
	b.Agencies[0].Institution = &engine.Institution{Name: "Gulf Example Hospital District", NPI: "9000000023", TaxID: "00-7654321", Taxonomy: "282NR1301X", Address: engine.Address{Street: "1 Pretend Hospital Dr", City: "Exampleton", State: "TX", Zip: "77001-0001"},
		BillType: "85", Arrangement: "own", VisitUrgent: "1", VisitPlanned: "3", PointOfOrigin: "1", PatientStatus: "01"}
	out := []*engine.Claim{}
	for i := range b.Trips {
		b.Trips[i].Attending = &engine.Attending{LastName: "Moreau", FirstName: "Elise", NPI: "9000000031"}
	}
	for _, r := range b.Check().Results {
		if r.Claim != nil && r.Claim.Institutional != nil {
			out = append(out, r.Claim)
		}
	}
	if len(out) < 2 {
		t.Fatalf("%d hospital claims in the sample", len(out))
	}
	return out
}

func TestHospitalFile(t *testing.T) {
	list := hospitalClaims(t)
	urgent := list[0]
	if urgent.Institutional.Attending != nil {
		t.Fatal("the first trip of the sample should be an emergency")
	}
	later := *urgent // the same as a planned trip
	part := *urgent.Institutional
	part.VisitType, part.Attending = "3", &engine.Attending{LastName: "Moreau", FirstName: "Elise", NPI: "9000000031"}
	later.Institutional, later.Lines = &part, append([]engine.ClaimLine(nil), urgent.Lines...)
	later.Lines[0].HCPCS = "A0428"
	planned := &later
	got := write(t, urgent)
	zip := urgent.Ambulance.Origin.Address.Zip[:5]
	contains(t, got, "GS*HC*PRETENDBILL*OA*20261230*1405*7*X*005010X223A2", "ST*837*0001*005010X223A2", "NM1*85*2*GULF EXAMPLE HOSPITAL DISTRICT*****XX*9000000023", "CL1*1*1*01", "HI*BE:A0:::"+zip, "LX*2")
	for _, s := range []string{"***85:A:1**A*Y*Y~", "SV2*0540*HC:" + urgent.Lines[0].HCPCS + ":" + urgent.Lines[0].Modifiers[0] + ":QN*", "*******MA~", "DTP*434*RD8*"} {
		if !strings.Contains(got, s) {
			t.Errorf("no %s", s)
		}
	}
	for _, s := range []string{"SV1*", "CR1*", "NM1*PW", "NM1*71", "41:B:"} {
		if strings.Contains(got, s) {
			t.Errorf("%s does not belong on a hospital's claim", s)
		}
	}
	contains(t, write(t, planned), "NM1*71*1*MOREAU*ELISE****XX*9000000031")
	past := *urgent // the miles past the nearest hospital are not for Medicare to pay
	past.Lines = append(append([]engine.ClaimLine(nil), urgent.Lines...), engine.ClaimLine{HCPCS: "A0888", Modifiers: append(append([]string(nil), urgent.Lines[0].Modifiers...), "GY"), Units: 4000, ChargeCents: 6000})
	past.TotalCents += 6000
	contains(t, write(t, &past), "SV2*0540*HC:A0888:"+urgent.Lines[0].Modifiers[0]+":QN:GY*60*UN*4**60")

	refusal := *urgent // only to have Medicare say no
	r := *urgent.Institutional
	r.Conditions = []string{engine.NoPayment}
	refusal.Institutional = &r
	if s := write(t, &refusal); !strings.Contains(s, "***85:A:0**A*") || !strings.Contains(s, "HI*BG:21~") || strings.Count(s, "**"+engine.Dollars(urgent.Lines[0].ChargeCents)+"~") != 1 {
		t.Error(s)
	}
	fixed := *urgent
	r.Conditions = []string{"D1"}
	fixed.Institutional, fixed.Frequency, fixed.OriginalNumber = &r, "7", "DCN 5"
	contains(t, write(t, &fixed), "REF*F8*DCN 5", "HI*BG:D1")

	two := *urgent
	two.Ambulance.PatientsOnBoard = 2
	h := *urgent.Institutional
	h.PatientStatus = "20"
	two.Institutional, two.Patient.DeathDate = &h, two.DateOfService
	two.Accident = &engine.Accident{Kind: "auto", State: "TX", Date: two.DateOfService}
	contains(t, write(t, &two), "HI*BE:A0:::"+zip+"*BE:32:::2", "HI*BH:05:D8:"+two.DateOfService.Compact()+"*BH:55:D8:"+two.DateOfService.Compact(), "CL1*1*1*20")

	env := envelope()
	if _, err := x12.Write(env, []*engine.Claim{urgent, claims(t)[1]}); err == nil || !strings.Contains(err.Error(), "file of its own") {
		t.Errorf("two kinds in one file: %v", err)
	}
	bad := *planned
	h = *planned.Institutional
	h.Attending = nil
	bad.Institutional = &h
	if _, err := x12.Write(env, []*engine.Claim{&bad}); err == nil {
		t.Error("a planned trip without its physician")
	}
}

// Texas Medicaid wants the hospital's NPI. Each trip on the claim names its own.
func TestHospitalNPIForTexasMedicaid(t *testing.T) {
	c := day(t)
	npi := c.Agency.NPI
	give := func(p *engine.Place) {
		p.Kind, p.NPI = "hospital", npi
		p.Address.Zip = "77034-1234"
	}
	give(&c.Ambulance.Destination)
	give(&c.Trips[0].Ambulance.Destination)
	give(&c.Trips[1].Ambulance.Destination)
	body := write(t, c)
	if n := strings.Count(body, "NM1*77*2*"); n != 1 || strings.Index(body, "NM1*77*2*") > strings.Index(body, "NM1*PW*2~") {
		t.Errorf("%d in %s", n, strings.ReplaceAll(body, "~", "~\n"))
	}
	f, err := x12.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if bad := x12.CheckSet(f, f.Transactions()[0]); len(bad) > 0 {
		t.Errorf("%+v", bad)
	}
	c.Payer.Kind = engine.Medicare
	if strings.Contains(write(t, c), "NM1*77*") {
		t.Error("Medicare got it too")
	}
}

// Hurt at work: the employer holds the policy, and the insurer's number for the
// accident goes with the patient.
func TestWorkAccidentFile(t *testing.T) {
	c := *claims(t)[0]
	at := c.Patient.Address
	c.Payer.Kind, c.Payer.FilingCode, c.Payer.Name, c.Payer.InsuranceType = engine.WorkersComp, "WC", "Lone Star Sample Mutual", ""
	c.Payer.MemberID, c.Payer.Employer, c.Payer.ClaimNumber = "000001234", &engine.Employer{Name: "Pretend Pipe & Supply", Address: at}, "WC-26-0099"
	c.Accident = &engine.Accident{Kind: "work", Date: c.DateOfService}
	clean := func(body string) {
		t.Helper()
		f, err := x12.Parse([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if bad := x12.CheckSet(f, f.Transactions()[0]); len(bad) > 0 {
			t.Errorf("%+v\n%s", bad, strings.ReplaceAll(body, "", "~\n"))
		}
	}
	got := write(t, &c)
	contains(t, got, "HL*2*1*22*1", "SBR*P********WC", "NM1*IL*2*PRETEND PIPE & SUPPLY*****MI*000001234", "PAT*20", "REF*Y4*WC-26-0099", "*EM", "DTP*439*D8*20261221")
	clean(got)
	c.Payer.ClaimNumber, c.Payer.MemberID = "", ""
	got = write(t, &c)
	contains(t, got, "REF*Y4*UNKNOWN")
	if strings.Contains(got, "*MI*~") || strings.Contains(got, "*MI") {
		t.Error("an empty member ID was written")
	}
	clean(got)
	// A car crash: the patient's own policy.
	c.Payer.Kind, c.Payer.FilingCode, c.Payer.Employer, c.Payer.MemberID, c.Payer.ClaimNumber = engine.AutoNoFault, "AM", nil, "POL77", "AU-5"
	c.Accident = &engine.Accident{Kind: "auto", State: "TX", Date: c.DateOfService}
	got = write(t, &c)
	contains(t, got, "HL*2*1*22*0", "REF*Y4*AU-5", "*AA:::TX")
	clean(got)
}

// A denial by phone, in the places Texas Medicaid's guide gives it.
func TestPhoneDenialForTexasMedicaid(t *testing.T) {
	c := *claims(t)[0]
	first := c.Payer
	first.Kind, first.Name, first.FilingCode, first.InsuranceType, first.Phone = engine.Commercial, "Pretend Health", "CI", "", "(555) 555-0123"
	first.Address = &engine.Address{Street: "300 Pretend Way", City: "Exampleton", State: "TX", Zip: "750010002"}
	first.PhoneDenial = &engine.PhoneDenial{On: "2026-12-29", SpokeWith: "Marla Dent-Okonkwo-Fitzgerald", Reason: "coverage ended 5/31"}
	c.Payer.Kind, c.Payer.FilingCode, c.Payer.Position, c.Payer.InsuranceType, c.OtherPayers = engine.TexasMedicaid, "MC", "S", "", []engine.ClaimPayer{first}
	got := write(t, &c)
	contains(t, got, "PWK*EB*EL***AC*A5Q15555550123300 PRETEND WAY", "PWK*EB*EL***AC*V5X1 5555550123 MARLA DENT-OKONKWO-FITZGE 20261229", "PWK*EB*EL***AC*V5Y1COVERAGE ENDED 5/31", "PWK*EB*EL***AC*B8Z120261229")
	if strings.Contains(got, "SVD*") || strings.Contains(got, "AMT*D*") {
		t.Error("a payment that never was")
	}
	f, err := x12.Parse([]byte(got))
	if err != nil {
		t.Fatal(err)
	}
	if bad := x12.CheckSet(f, f.Transactions()[0]); len(bad) > 0 {
		t.Errorf("%+v", bad)
	}
}

// An accident's insurer kept silent for 120 days, so Medicare pays on condition.
func TestMedicareOnCondition(t *testing.T) {
	c := *claims(t)[0]
	first := c.Payer
	c.Payer.Position, c.Payer.InsuranceType = "S", "15"
	first.Position, first.Kind, first.Name, first.OfficeAllyID, first.FilingCode, first.BilledOn = "P", engine.WorkersComp, "Pretend Comp", "TEST13", "WC", "2026-08-20"
	first.Address = &engine.Address{Street: "9 Plan Way", City: "Exampleton", State: "TX", Zip: "77001"}
	c.OtherPayers = []engine.ClaimPayer{first}
	contains(t, write(t, &c), "HI*BG:02", "CAS*OA*192*"+engine.Dollars(c.TotalCents), "AMT*D*0", "N3*9 PLAN WAY", "DTP*573*D8*20261218")
	c.OtherPayers[0].Kind = engine.AutoNoFault
	if s := write(t, &c); strings.Contains(s, "BG:02") {
		t.Error("the job has nothing to do with a crash")
	}
	c.OtherPayers[0].BilledOn = ""
	if s := write(t, &c); strings.Contains(s, "AMT*D*") {
		t.Error("nobody said that the insurer was billed")
	}
}

// A hospital's claim to Medicare after a job's plan: the example of First Coast, a
// Medicare contractor. Charges 450, contract 350, deductible 50, paid 300.
func TestHospitalAfterAnotherInsurer(t *testing.T) {
	c := *hospitalClaims(t)[0]
	c.Lines = append([]engine.ClaimLine(nil), c.Lines[:2]...)
	c.Lines[0].ChargeCents, c.Lines[1].ChargeCents, c.TotalCents = 40000, 5000, 45000
	h := *c.Institutional
	h.Occurrences = []engine.CodeDate{{Code: "33", Date: "2026-05-01"}}
	h.Values = []engine.CodeAmount{{Code: "13", AmountCents: 30000}, {Code: "44", AmountCents: 35000}}
	h.Conditions = []string{"06"}
	c.Institutional = &h
	plan := c.Payer
	c.Payer.Position = "S"
	plan.Position, plan.Kind, plan.Name, plan.OfficeAllyID, plan.FilingCode = "P", engine.Commercial, "Meridian Health Plan", "TEST01", "CI"
	plan.Address = &engine.Address{Street: "9 Plan Way", City: "Exampleton", State: "TX", Zip: "77001"}
	plan.Adjudication = &engine.Adjudication{Date: "2026-12-10", Lines: []engine.AdjudicatedLine{
		{HCPCS: c.Lines[0].HCPCS, PaidCents: 27000, Adjustments: []engine.Adjustment{{Group: "CO", Reason: "45", AmountCents: 8000}, {Group: "PR", Reason: "1", AmountCents: 5000}}},
		{HCPCS: c.Lines[1].HCPCS, PaidCents: 3000, Adjustments: []engine.Adjustment{{Group: "CO", Reason: "45", AmountCents: 2000}}}}}
	c.OtherPayers = []engine.ClaimPayer{plan}
	contains(t, write(t, &c), "HI*BH:33:D8:20260501", "HI*BE:A0:::"+c.Ambulance.Origin.Address.Zip[:5]+"*BE:13:::300*BE:44:::350", "HI*BG:06", "CAS*CO*45*100", "CAS*PR*1*50", "AMT*D*300", "N3*9 PLAN WAY", "DTP*573*D8*20261210")
	if s := write(t, &c); strings.Contains(s, "SVD*") {
		t.Error("the answer belongs on the claim, not on its lines")
	}
	plan.Adjudication.Lines[1].PaidCents = 2000
	if _, err := x12.Write(envelope(), []*engine.Claim{&c}); err == nil {
		t.Error("an answer that does not add up went out")
	}
}

// Every line of an emergency says so, and a planned ride says nothing.
func TestEmergencyOnEveryLine(t *testing.T) {
	for _, c := range claims(t) {
		if c.Institutional != nil {
			continue
		}
		body, urgent := write(t, c), c.Lines[0].HCPCS == "A0427" || c.Lines[0].HCPCS == "A0429"
		if n := strings.Count(body, "**Y~DTP*472"); urgent != c.Ambulance.Emergency || urgent && n != len(c.Lines) || !urgent && n != 0 {
			t.Errorf("%s: %d of %d lines", c.Lines[0].HCPCS, n, len(c.Lines))
		}
	}
}

func TestPaidAndAdmitted(t *testing.T) {
	c := *claims(t)[0]
	c.PatientPaid, c.AdmittedOn, c.Authorization = 12550, c.DateOfService, "A1"
	contains(t, write(t, &c), "DTP*435*D8*"+c.DateOfService.Compact()+"~AMT*F5*125.5~REF*G1*A1")
}

// The guide wants the policy holder's address and birth date only when the holder is
// the patient.
func TestHolderWhoIsNotThePatient(t *testing.T) {
	defer func(was bool) { x12.HolderDetails = was }(x12.HolderDetails)
	x12.HolderDetails = false
	c := *claims(t)[0]
	own := write(t, &c)
	c.Payer.Relationship = "19"
	c.Payer.Subscriber = engine.ClaimPerson{LastName: "Pickering", FirstName: "Marjorie", BirthDate: "1946-01-02", Sex: "F", Address: c.Patient.Address}
	body := write(t, &c)
	if !strings.Contains(own, "MI*0F62HN3DA80~N3*") || !strings.Contains(own, "~DMG*") {
		t.Error(own)
	}
	if !strings.Contains(body, "MI*0F62HN3DA80~NM1*PR*") || !strings.Contains(body, "NM1*QC*1*PICKERING*DALE~N3*") || strings.Contains(body, "19460102") || strings.Count(body, "DMG*") != 1 {
		t.Error(body)
	}
}
