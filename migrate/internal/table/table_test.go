package table

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func text(t testing.TB, s string) *Table {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	ts, err := ReadFile(p, "f.csv")
	if err != nil {
		t.Fatal(err)
	}
	return ts[0]
}

func TestMessyCSV(t *testing.T) {
	x := text(t, "Trip list\r\nPrinted 12/30/2026\r\n\r\nRun #,Name,Amount\r\n1,\"Doe, Ann\",\"1,200.00\"\r\n2,\"said \"\"hi\"\"\r\nand left\",5\r\n\r\nRun #,Name,Amount\r\n3,Only two\r\n4,\"5'10\" tall\",7\r\nTotal,,\"1,212.00\"\r\nRecord count: 4\r\n")
	if !reflect.DeepEqual(x.Columns, []string{"Run #", "Name", "Amount"}) || x.HeaderAt != 4 {
		t.Fatal(x.Columns, x.HeaderAt)
	}
	want := [][]string{{"1", "Doe, Ann", "1,200.00"}, {"2", "said \"hi\"\r\nand left", "5"}, {"3", "Only two", ""}, {"4", `5'10" tall`, "7"}}
	for i, r := range x.Rows {
		if !reflect.DeepEqual(r.Cells, want[i]) {
			t.Errorf("row %d: %q", i, r.Cells)
		}
	}
	if len(x.Rows) != 4 || x.Rows[2].Bad != "wrong_width" || x.Rows[2].At != 10 || x.Rows[3].Odd == "" {
		t.Errorf("%+v", x.Rows)
	}
	why := map[string]int{}
	for _, l := range x.Left {
		why[l.Why]++
	}
	if !reflect.DeepEqual(why, map[string]int{"title": 2, "heading": 2, "blank": 2, "total": 2}) {
		t.Error(why)
	}
}

// One stray quotation mark must not swallow the rows after it.
func TestStrayQuote(t *testing.T) {
	var b strings.Builder
	b.WriteString("a no,b name,c amount\n")
	for i := range 50 {
		if i == 10 {
			b.WriteString("10,\"oops,5\n")
			continue
		}
		b.WriteString("7,\"x, y\",5\n")
	}
	x := text(t, b.String())
	bad := 0
	for _, r := range x.Rows {
		if r.Bad != "" {
			bad++
		}
	}
	if len(x.Rows) != 50 || bad != 1 {
		t.Fatalf("%d rows, %d bad", len(x.Rows), bad)
	}
}

func TestSeparatorsAndLetters(t *testing.T) {
	for _, sep := range []string{"\t", "|", ";"} {
		x := text(t, strings.ReplaceAll("no~last name~zip\n1~Smith, A~77001\n2~Doe, B~77002\n", "~", sep))
		if len(x.Columns) != 3 || x.Rows[1].Cells[1] != "Doe, B" {
			t.Errorf("%q: %q", sep, x.Columns)
		}
	}
	x := text(t, "no,last name\n1,N\xfa\xf1ez\n2,Pe\xf1a\n")
	if x.Rows[0].Cells[1] != "Núñez" || len(x.Warnings) != 1 {
		t.Error(x.Rows[0].Cells, x.Warnings)
	}
	x = text(t, "\xff\xfen\x00o\x00,\x00a\x00b\x00\n\x001\x00,\x00\xf1\x00\n\x00")
	if x.Rows[0].Cells[1] != "ñ" {
		t.Error(x.Rows[0].Cells)
	}
}

func TestCutOffFile(t *testing.T) {
	x := text(t, "no,name,amount\n1,a,5\n2,b,6\n3,c")
	if x.Rows[2].Bad != "cut_off" {
		t.Errorf("%+v", x.Rows[2])
	}
}

// The same made-up workbook saved by LibreOffice in both formats. Another program
// wrote these files, so they check the readers and not only each other.
func TestOldAndNewExcel(t *testing.T) {
	a, err := ReadFile("testdata/libreoffice.xlsx", "w")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ReadFile("testdata/libreoffice.xls", "w")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 6 || !reflect.DeepEqual(a, b) {
		t.Fatalf("%d and %d sheets, or their cells differ", len(a), len(b))
	}
	calls := a[2]
	if calls.Sheet != "Calls" || len(calls.Rows) != 120 || calls.Rows[0].Cells[2] != "2024-12-30" || !strings.Contains(calls.Rows[0].Cells[4], ".") {
		t.Errorf("%s %d %q", calls.Sheet, len(calls.Rows), calls.Rows[0].Cells)
	}
	if len(a[5].Warnings) != 1 {
		t.Error("the hidden sheet is not marked")
	}
}

const pay = "ISA*00*          *00*          *ZZ*A              *ZZ*B              *261201*1200*^*00501*000000001*0*T*:~GS*HP*A*B*20261201*1200*1*X*005010X221A1~ST*835*0001~BPR*I*90*C*ACH************20261130~TRN*1*E77*19~N1*PR*SAMPLE PLAN~LX*1~CLP*C1*1*200*100*20**ICN1~CAS*CO*45*80~CAS*PR*2*20~NM1*QC*1*DOE*ANN~DTM*232*20261101~PLB*99*20261231*WO:X*10~SE*12*0001~GE*1*1~IEA*1*000000001~"

func Test835(t *testing.T) {
	x := text(t, pay)
	if len(x.Rows) != 2 || len(x.Warnings) != 0 {
		t.Fatalf("%+v %v", x.Rows, x.Warnings)
	}
	get := func(r int, c string) string {
		for i, n := range x.Columns {
			if n == c {
				return x.Rows[r].Cells[i]
			}
		}
		t.Fatal(c)
		return ""
	}
	if get(0, "payment.amount") != "100" || get(0, "payment.adjusted") != "80.00" || get(0, "Patient share") != "20.00" || get(1, "payment.amount") != "-10.00" || get(0, "payment.date") != "2026-11-30" {
		t.Errorf("%+v", x.Rows)
	}
	for what, s := range map[string]string{"no end": pay[:len(pay)-60], "a line gone": strings.Replace(pay, "LX*1~", "", 1), "wrong total": strings.Replace(pay, "BPR*I*90", "BPR*I*95", 1)} {
		if y := text(t, s); len(y.Warnings) == 0 {
			t.Errorf("%s was not noticed", what)
		}
	}
}

func TestRefusedFiles(t *testing.T) {
	for what, s := range map[string]string{"": "empty", "%PDF-1.7": "PDF", "<html><table>": "web page", "<a/>": "not a NEMSIS", "\x00\x01\x02\x03": "not text", "PK\x03\x04zzz": "damaged", "\xd0\xcf\x11\xe0zz": "damaged", "just words": "headings"} {
		p := filepath.Join(t.TempDir(), "f")
		os.WriteFile(p, []byte(what), 0o644)
		if _, err := ReadFile(p, "f"); !errors.Is(err, ErrFile) || !strings.Contains(err.Error(), s) {
			t.Errorf("%q: %v", what, err)
		}
	}
}

// Whatever is in a file, reading it never crashes, and every row keeps as many
// cells as there are headings unless it is marked bad.
func FuzzReadFile(f *testing.F) {
	f.Add([]byte("a no,b\n1,\"x\ny\"\n2,3"))
	f.Add([]byte(pay))
	f.Add([]byte(`<EMSDataSet><PatientCareReport UUID="1"><eResponse.04>1</eResponse.04><eTimes.03>2026-01-02T03:04:05</eTimes.03></PatientCareReport></EMSDataSet>`))
	for _, n := range []string{"testdata/libreoffice.xls", "testdata/libreoffice.xlsx"} {
		b, err := os.ReadFile(n)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		p := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		ts, err := ReadFile(p, "f")
		if err != nil && !errors.Is(err, ErrFile) {
			t.Fatal(err)
		}
		for _, x := range ts {
			for _, r := range x.Rows {
				if r.Bad == "" && len(r.Cells) != len(x.Columns) {
					t.Fatalf("%d cells under %d headings", len(r.Cells), len(x.Columns))
				}
			}
		}
	})
}
