package edi

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"io"
	"math/rand/v2"
	"net/mail"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

var clock = time.Date(2026, 12, 31, 1, 30, 0, 0, time.FixedZone("CST", -6*3600))

func one(version, form string) *Attachment {
	return &Attachment{ID: "ATT-ABC123DEF456", Number: 41, At: clock,
		Payer:       Payer{PayerID: "47163", Name: "Made-up Health Plan", Version: version, Form: form, Sender: "BAYLINE01", Receiver: "MADEUP"},
		Provider:    Provider{Name: "Bayline EMS", NPI: "1234567893", Street: "100 Made Up Road", City: "Corpus Christi", State: "TX", ZIP: "78401-0001", Phone: "361-555-0100"},
		Patient:     Person{First: "Rosa", Middle: "Á.", Last: "O'Peña & Son", Born: "1941-02-03", Sex: "F", MemberID: "MBR001"},
		ClaimNumber: "LMB4SCIPNX43H5", From: "2026-12-28", To: "2026-12-28",
		Papers: []Paper{
			{Control: "LM1", Title: "Patient care report", Code: "67796-3", Name: "EMS patient care report", Date: "2026-12-28", PDF: []byte("%PDF-1.7 ~*~ one\x00\xff")},
			{Control: "LM2", Title: "Certification <by> a doctor & more", Code: "52017-1", Name: "Statement", Date: "2026-12-27", PDF: bytes.Repeat([]byte("%PDF two ~IEA*1*1~"), 500)}}}
}

// papers takes the PDFs out of a file the way a payer would.
func papers(t *testing.T, raw []byte) (out [][]byte) {
	t.Helper()
	files, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range files[0].Segments {
		var data []byte
		switch s[0] {
		case "BIN":
			m, err := mail.ReadMessage(strings.NewReader(s.At(2)))
			if err != nil {
				t.Fatal(err)
			}
			if m.Header.Get("Content-Transfer-Encoding") != "base64" {
				t.Fatal(m.Header)
			}
			if data, err = io.ReadAll(base64.NewDecoder(base64.StdEncoding, m.Body)); err != nil {
				t.Fatal(err)
			}
		case "BDS":
			if data, err = base64.StdEncoding.DecodeString(s.At(3)); err != nil {
				t.Fatal(err)
			}
		default:
			continue
		}
		if bytes.HasPrefix(data, []byte("<?xml")) {
			var doc struct {
				Title string `xml:"title"`
				Code  struct {
					Code string `xml:"code,attr"`
				} `xml:"code"`
				Text string `xml:"component>nonXMLBody>text"`
			}
			if err := xml.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			if data, err = base64.StdEncoding.DecodeString(doc.Text); err != nil || doc.Title == "" || doc.Code.Code == "" {
				t.Fatal(err, doc.Title, doc.Code)
			}
		}
		out = append(out, data)
	}
	return
}

func TestEveryPaperComesOutAsItWentIn(t *testing.T) {
	for _, version := range []string{"5010", "6020"} {
		for _, form := range []string{"pdf", "cda"} {
			a := one(version, form)
			raw, err := Write(a)
			if err != nil {
				t.Fatal(err)
			}
			got := papers(t, raw)
			if len(got) != 2 || !bytes.Equal(got[0], a.Papers[0].PDF) || !bytes.Equal(got[1], a.Papers[1].PDF) {
				t.Errorf("%s %s: the papers are not the same", version, form)
			}
			// A program that only looks for separators must find the same segments.
			if n := strings.Count(string(raw), "~"); n != len(strings.Split(string(raw), "~"))-1 || !strings.HasSuffix(string(raw), "IEA*1*000000041~") {
				t.Error("a paper holds a separator")
			}
			if dir := os.Getenv("EDI_OUT"); dir != "" { // for other programs to look at
				os.WriteFile(filepath.Join(dir, version+"-"+form+".edi"), raw, 0o600)
				doc, _ := Wrap(a, a.Papers[1])
				os.WriteFile(filepath.Join(dir, "document.xml"), doc, 0o600)
			}
		}
	}
}

// What stands in the file, segment by segment, as the companion guides describe it.
func TestTheSegments(t *testing.T) {
	short := func(raw []byte) string {
		var b strings.Builder
		f, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range f[0].Segments {
			if s[0] == "BIN" || s[0] == "BDS" {
				s = s[:len(s)-1]
			}
			b.WriteString(strings.Join(s, "*") + "\n")
		}
		return b.String()
	}
	a := one("5010", "pdf")
	raw, err := Write(a)
	if err != nil {
		t.Fatal(err)
	}
	want := `ISA*00*          *00*          *ZZ*BAYLINE01      *ZZ*MADEUP         *261231*0130*^*00501*000000041*1*T*:
GS*PI*BAYLINE01*MADEUP*20261231*0130*41*X*005010X210
ST*275*0001*005010X210
BGN*02*ATT-ABC123DEF456*20261231
NM1*PR*2*MADE-UP HEALTH PLAN*****PI*47163
NM1*41*2*BAYLINE EMS*****46*BAYLINE01
NM1*1P*2*BAYLINE EMS*****XX*1234567893
NX1*1P
N3*100 MADE UP ROAD
N4*CORPUS CHRISTI*TX*784010001
NM1*QC*1*O'PENA & SON*ROSA*A.***MI*MBR001
REF*EJ*LMB4SCIPNX43H5
DTP*472*D8*20261228
LX*1
TRN*1*LM1
DTP*368*D8*20261231
CAT*AE*MB
EFI*05
BIN*177
LX*2
TRN*1*LM2
DTP*368*D8*20261231
CAT*AE*MB
EFI*05
BIN*12467
SE*24*0001
GE*1*41
IEA*1*000000041
`
	if got := short(raw); got != want {
		t.Errorf("got\n%s", got)
	}

	a = one("6020", "cda")
	a.From = "2026-12-27"
	a.Ask = &Ask{PayerClaim: "PC-9", AskedOn: "2026-12-20", Contact: "Records desk"}
	a.Papers = a.Papers[:1]
	a.Papers[0].Control = ""
	a.Papers[0].Asked = &Want{Category: "R4", Code: "67796-3", List: "LOI"}
	if raw, err = Write(a); err != nil {
		t.Fatal(err)
	}
	got := short(raw)
	for _, s := range []string{"*00602*", "ST*275*0001*006020X314\nBGN*11*ATT-ABC123DEF456*20261231\nNM1*PR*2*MADE-UP HEALTH PLAN*****PI*47163\nPER*IC*RECORDS DESK\n", "\nREF*X1*LMB4SCIPNX43H5\nDTP*472*RD8*20261227-20261228\nLX*1\nTRN*2*PC-9\nSTC*R4:67796-3::LOI*20261220\nDTP*368*D8*20261231\nCAT*AE*HL\nOOI*1*47*ATTACHMENT\nBDS*B64*"} {
		if !strings.Contains(got, s) {
			t.Errorf("no %q in\n%s", s, got)
		}
	}
}

func TestWhatIsNotWritten(t *testing.T) {
	for what, change := range map[string]func(a *Attachment){
		"there is no paper":     func(a *Attachment) { a.Papers = nil },
		"NPI":                   func(a *Attachment) { a.Provider.NPI = "" },
		"street is empty":       func(a *Attachment) { a.Provider.Street = "" },
		"member number is":      func(a *Attachment) { a.Patient.MemberID = "" },
		"claim number is empty": func(a *Attachment) { a.ClaimNumber = "" },
		"claim number has":      func(a *Attachment) { a.ClaimNumber = "A*B" },
		"last name has":         func(a *Attachment) { a.Patient.Last = "李" },
		"day of service":        func(a *Attachment) { a.From = "" },
		"two papers have":       func(a *Attachment) { a.Papers[1].Control = "LM1" },
		"control number of":     func(a *Attachment) { a.Papers[1].Control = "" },
		"takes 1 MB":            func(a *Attachment) { a.Payer.MaxMB = 1; a.Papers[0].PDF = make([]byte, 800<<10) },
		"version is":            func(a *Attachment) { a.Payer.Version = "7030" },
		"form is":               func(a *Attachment) { a.Payer.Form = "tif" },
		"_id is empty":          func(a *Attachment) { a.Payer.Sender = "" },
		"at most 15":            func(a *Attachment) { a.Payer.Receiver = "1234567890123456" },
		"number does not fit":   func(a *Attachment) { a.Number = 0 },
	} {
		a := one("6020", "pdf")
		change(a)
		if raw, err := Write(a); err == nil || raw != nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v", what, err)
		}
	}
	a := one("6020", "cda")
	a.Papers[0].Code = ""
	if _, err := Write(a); err == nil {
		t.Error("an HL7 document without a code")
	}
}

// ask277 writes a payer's file. The end counts are made here, so a test only gives the middle.
func ask277(guide string, middle ...string) []byte {
	body := append([]string{"ST*277*0001*" + guide, "BHT*0085*48*REQ77*20261220*1200*RQ"}, middle...)
	body = append(body, "SE*"+strconv.Itoa(len(body)+1)+"*0001")
	return wrap("HN", guide, body...)
}

func wrap(kind, guide string, body ...string) []byte {
	return []byte("ISA*00*          *00*          *ZZ*MADEUP         *ZZ*BAYLINE01      *261220*1200*^*00602*000000009*0*T*:~\nGS*" + kind + "*MADEUP*BAYLINE01*20261220*1200*9*X*" + guide + "~\n" + strings.Join(body, "~\n") + "~\nGE*1*9~\nIEA*1*000000009~\n")
}

func TestReadingWhatAPayerAsksFor(t *testing.T) {
	raw := ask277("006020X313",
		"HL*1**20*1", "NM1*PR*2*MADE-UP HEALTH PLAN*****PI*47163", "PER*IC*RECORDS DESK*TE*8005550100*FX*8005550101",
		"HL*2*1*21*1", "NM1*41*2*BAYLINE EMS*****46*BAYLINE01",
		"HL*3*2*19*1", "NM1*1P*2*BAYLINE EMS*****XX*1234567893", "TRN*1*NOT-A-CLAIM",
		"HL*4*3*PT", "NM1*QC*1*PENA*ROSA****MI*MBR001",
		"TRN*1*PC-9", "STC*R4:67796-3::LOI*20261220********R4:18789-8::LOI**PLEASE HURRY", "STC*R4:99999-9::LOI*20261220", "REF*EJ*LMB4SCIPNX43H5", "REF*CTN*CASE5", "DTP*472*RD8*20261227-20261228", "DTP*106*D8*20270119",
		"PER*IC*CLAIMS ROOM*TE*8005550199", "N3*PO BOX 1", "N4*AUSTIN*TX*78701",
		"SVC*HC:A0428*300", "STC*R4:52017-1::LOI*20261220", "REF*FJ*L1", "DTP*472*D8*20261228",
		"TRN*1*PC-10", "STC*R4:11503-0::LOI*20261220", "XYZ*1",
		"HL*5*3*PT", "NM1*QC*1*DOE*JOHN****MI*MBR002", "TRN*1*PC-11", "STC*R4:18682-5::LOI*20261221",
		"HL*6*2*19*1", "NM1*1P*2*OTHER EMS*****XX*1987654321", "TRN*1*NOT-A-CLAIM-EITHER")
	got, err := ReadAsks(raw)
	if err != nil || len(got) != 3 {
		t.Fatal(err, len(got))
	}
	want := Ask{PayerID: "47163", PayerName: "MADE-UP HEALTH PLAN", NPI: "1234567893", First: "ROSA", Last: "PENA", MemberID: "MBR001", PayerClaim: "PC-9", ClaimNumber: "LMB4SCIPNX43H5", Case: "CASE5",
		From: "2026-12-27", To: "2026-12-28", AskedOn: "2026-12-20", Due: "2027-01-19", Contact: "CLAIMS ROOM", Reach: "telephone 8005550199", Address: "PO BOX 1, AUSTIN TX 78701", Batch: "REQ77",
		Wants: []Want{
			{Category: "R4", Code: "67796-3", List: "LOI", More: []string{"18789-8"}, Name: "EMS patient care report", Words: "PLEASE HURRY", Kinds: []string{"run_report"}},
			{Category: "R4", Code: "99999-9", List: "LOI", Kinds: []string{}},
			{Category: "R4", Code: "52017-1", List: "LOI", Line: "L1", Name: "Ambulance transport, physician certification for transport statement", Kinds: []string{"physician_certification"}}}}
	if !reflect.DeepEqual(got[0], want) {
		t.Errorf("got  %+v\nwant %+v", got[0], want)
	}
	if x := got[1]; x.PayerClaim != "PC-10" || x.Last != "PENA" || x.Due != "" || x.ClaimNumber != "" || x.Contact != "RECORDS DESK" || len(x.Wants) != 1 || !reflect.DeepEqual(x.Other, []string{"XYZ 1"}) {
		t.Errorf("%+v", x)
	}
	if x := got[2]; x.PayerClaim != "PC-11" || x.Last != "DOE" || x.MemberID != "MBR002" {
		t.Errorf("%+v", x)
	}
	// The next claim begins fresh, also after a claim with lines. A code of another list is not a LOINC code.
	list, err := ReadAsks(ask277("006020X313", "NM1*PR*2*PLAN*****PI*1", "NM1*QC*1*A*B****MI*M1", "TRN*1*P1", "SVC*HC:A0428*1", "REF*FJ*L1", "STC*R4:18682-5::LOI", "TRN*1*P2", "STC*R4:18682-5::ZZ"))
	if err != nil || len(list) != 2 || list[0].Wants[0].Line != "L1" || list[1].Wants[0].Line != "" || list[1].Wants[0].Name != "" {
		t.Errorf("%v %+v", err, list)
	}
	// Two files behind each other are both read.
	if got, err := ReadAsks(append(raw, raw...)); err != nil || len(got) != 6 {
		t.Error(err, len(got))
	}
	for _, other := range [][]byte{ask277("005010X214", "HL*1**20*1"), ask277("005010X212", "HL*1**20*1"), wrap("HP", "005010X221A1", "ST*835*0001", "SE*2*0001")} {
		if _, err := ReadAsks(other); err != ErrOther {
			t.Error(err)
		}
	}
}

func TestReadingAnswers(t *testing.T) {
	set := func(kind, guide string, body ...string) []byte {
		body = append([]string{"ST*" + kind + "*0001*" + guide}, body...)
		return wrap("FA", guide, append(body, "SE*"+strconv.Itoa(len(body)+1)+"*0001")...)
	}
	x231 := "005010X231A1"
	for _, x := range []struct {
		raw   []byte
		state string
		n     int64
		words string
	}{
		{set("999", x231, "AK1*PI*41*006020X314", "AK2*275*0001*006020X314", "IK5*A", "AK9*A*1*1*1"), "arrived", 41, "does not say that the papers were tied"},
		{set("999", x231, "AK1*PI*41*006020X314", "AK2*275*0001*006020X314", "IK3*BDS*17*2100*8", "IK4*3**10", "IK5*R*5", "AK9*R*1*1*0"), "refused", 41, "BDS"},
		{set("999", x231, "AK1*PI*41", "AK2*275*0001", "IK5*R", "AK2*275*0002", "IK5*A", "AK9*P*2*2*1"), "refused", 41, "refused"},
		{set("999", x231, "AK1*PI*41", "AK2*275*0001", "IK5*E", "AK2*275*0002", "IK5*A", "AK9*A*2*2*2"), "look", 41, "remarks"},
		{set("999", x231, "AK1*PI*41", "AK2*275*0001", "IK5*E", "AK2*275*0002", "IK5*R", "AK9*A*2*2*2"), "refused", 41, "refused"},
		{set("999", x231, "AK1*PI*41", "AK2*275*0001", "IK5*E", "AK9*E*1*1*1"), "look", 41, "remarks"},
		{set("999", x231, "AK1*PI*41", "AK2*275*0001", "IK5*R", "AK9*A*1*1*1"), "refused", 41, "refused"},
		{set("999", x231, "AK1*PI*41"), "look", 41, "remarks"},
		{set("824", "006020X257", "BGN*11*X*20261231***ATT-ABC123DEF456", "OTI*TR*TN*PC-9", "TED*024*NO CLAIM FOUND"), "refused", 0, "NO CLAIM FOUND"},
		{set("824", "006020X257", "BGN*11*X*20261231", "OTI*TA*TN*PC-9*****41"), "arrived", 41, "took the papers"},
		{set("824", "006020X257", "BGN*11*X*20261231", "OTI*TP*TN*PC-9"), "look", 0, "code TP"},
		{[]byte("ISA*00*          *00*          *ZZ*MADEUP         *ZZ*BAYLINE01      *261220*1200*^*00602*000000009*0*T*:~TA1*000000041*261231*0130*R*022~IEA*0*000000009~"), "refused", 41, "022"},
		{[]byte("ISA*00*          *00*          *ZZ*MADEUP         *ZZ*BAYLINE01      *261220*1200*^*00602*000000009*0*T*:~TA1*000000041*261231*0130*E*022~IEA*0*000000009~"), "look", 41, "022"},
	} {
		got, err := ReadReplies(x.raw)
		if err != nil || len(got) != 1 || got[0].State != x.state || got[0].Number != x.n || !strings.Contains(got[0].Words, x.words) {
			t.Errorf("%s: %v %+v", x.words, err, got)
		}
	}
	if _, err := ReadReplies(set("999", x231, "AK1*HC*41", "AK9*A*1*1*1")); err == nil {
		t.Error("an answer to a claim file was taken for ours")
	}
	if _, err := ReadReplies(ask277("006020X313", "HL*1**20*1")); err == nil {
		t.Error("a request was taken for an answer")
	}
}

// A file that lost a byte, or whose numbers do not fit, is never read as if it were whole.
func TestDamagedFiles(t *testing.T) {
	raw, err := Write(one("6020", "pdf"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		if _, err := Parse(raw[:i]); err == nil {
			t.Fatalf("cut off at %d and still read", i)
		}
	}
	ask := ask277("006020X313", "HL*1**20*1", "NM1*PR*2*PLAN*****PI*1", "HL*4*3*PT", "NM1*QC*1*PENA*ROSA****MI*MBR001", "TRN*1*PC-9", "STC*R4:67796-3::LOI*20261220")
	for i := range bytes.TrimSpace(ask) {
		if _, err := ReadAsks(ask[:i]); err == nil {
			t.Fatalf("cut off at %d and still read", i)
		}
	}
	for _, x := range [][2]string{{"SE*9", "SE*8"}, {"GE*1*9", "GE*2*9"}, {"GE*1*9", "GE*1*8"}, {"IEA*1", "IEA*2"}, {"IEA*1*000000009", "IEA*1*000000008"}, {"ST*277*0001", "ST*277*0002"}, {"SE*9*0001~\n", ""}} {
		bad := bytes.Replace(ask, []byte(x[0]), []byte(x[1]), 1)
		if bytes.Equal(bad, ask) {
			t.Fatalf("nothing changed: %v", x)
		}
		if _, err := ReadAsks(bad); err == nil {
			t.Errorf("%v was read", x)
		}
	}
	for _, wrong := range []int{-4, -1, 1, 4} { // a paper that is not as long as the file says
		f, _ := Parse(raw)
		for _, s := range f[0].Segments {
			if s[0] == "BDS" {
				n, _ := strconv.Atoi(s[2])
				if _, err := Parse(bytes.Replace(raw, []byte("BDS*B64*"+s[2]+"*"), []byte("BDS*B64*"+strconv.Itoa(n+wrong)+"*"), 1)); err == nil {
					t.Errorf("a length that is %d off was read", wrong)
				}
			}
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 200000 { // nothing may make it fall over
		bad := bytes.Clone(ask)
		if r.IntN(2) == 0 {
			bad = bytes.Clone(raw[:900])
		}
		for range 1 + r.IntN(4) {
			bad[r.IntN(len(bad))] = "~*:^\n0123BIDSAEG\x00\xff"[r.IntN(18)]
		}
		Parse(bad)
		ReadAsks(bad)
		ReadReplies(bad)
	}
}
