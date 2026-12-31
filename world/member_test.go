package world

import (
	"fmt"
	"strings"
	"testing"
)

func ask270(payer, last, first, member, birth, day string) string {
	id := ""
	if member != "" {
		id = "****MI*" + member
	}
	return strings.Join([]string{fmt.Sprintf("ISA*00*          *00*          *ZZ*%-15s*ZZ*%-15s*260101*0900*|*00501*000000001*0*T*:", "US", "PAYERS"), "GS*HS*US*PAYERS*20260101*0900*1*X*005010X279A1", "ST*270*0001*005010X279A1",
		"BHT*0022*13*T1*20260101*0900", "HL*1**20*1", "NM1*PR*2*P*****PI*" + payer, "HL*2*1*21*1", "NM1*1P*2*A*****XX*1999999919", "HL*3*2*22*0", "TRN*1*T1*9199999991",
		"NM1*IL*1*" + last + "*" + first + id, "DMG*D8*" + compact(birth), "DTP*291*D8*" + compact(day), "EQ*30", "SE*13*0001", "GE*1*1", "IEA*1*000000001"}, "~") + "~"
}

// Every policy can be found by its number, and the answer adds up.
func TestDeskFindsEveryPolicy(t *testing.T) {
	w := Make(3, 4000)
	d := w.Members()
	seen, asked := map[*Patient]bool{}, 0
	for _, x := range w.Trips {
		p := x.Patient
		if seen[p] {
			continue
		}
		seen[p] = true
		for _, c := range p.Covers {
			raw, err := d.Answer(ask270(c.Payer.ClearingID, upper(p.Last), upper(p.First), c.Member, p.Birth, x.Date))
			if err != nil {
				t.Fatal(err)
			}
			asked++
			segs := strings.Split(strings.TrimSuffix(raw, "~"), "~")
			if !strings.Contains(raw, "~EB*1*") || strings.Contains(raw, "~AAA*") {
				t.Fatalf("%s at %s: not covered: %s", x.TripID, c.Payer.PayerID, raw)
			}
			from, to := 0, 0
			for i, s := range segs {
				if strings.HasPrefix(s, "ST*") {
					from = i
				}
				if strings.HasPrefix(s, "SE*") {
					to = i
				}
			}
			if want := fmt.Sprintf("SE*%d*0001", to-from+1); segs[to] != want {
				t.Fatalf("%s, and it should be %s", segs[to], want)
			}
			if p.Guardian != "" && c.Payer.Kind == "commercial" && !strings.Contains(raw, "~NM1*03*1*") {
				t.Errorf("%s: a child on a parent's plan is shown as the policy holder", x.TripID)
			}
			if _, code := d.find(c.Payer, &inquiry{last: "NOBODY", first: "NO", member: c.Member, birth: p.Birth, day: x.Date}); code != "73" {
				t.Errorf("a wrong last name gives %q", code)
			}
		}
		if n := w.MedicareNumber(p); (n != "") != (p.Basis != "") {
			t.Errorf("%s: Medicare number %q, reason %q", p.PatientID, n, p.Basis)
		}
	}
	if asked < 1000 {
		t.Fatalf("only %d questions", asked)
	}
}

func TestDeskNeverGuesses(t *testing.T) {
	w := Make(3, 500)
	d := w.Members()
	for name, x := range map[string]struct{ payer, member, want string }{
		"Medicare is asked by name":   {"WMCTX", "", "AAA*N**72*C"},
		"a number nobody has":         {"WTXMD", "099999999", "AAA*N**72*C"},
		"a name nobody has":           {"WTXMD", "", "AAA*N**75*C"},
		"a payer that does not exist": {"NOPE", "", "AAA*N**79*S"},
	} {
		raw, err := d.Answer(ask270(x.payer, "NOBODY", "ATALL", x.member, "1950-01-01", "2026-05-05"))
		if err != nil || !strings.Contains(raw, "~"+x.want+"~") {
			t.Errorf("%s: %v %s", name, err, raw)
		}
	}
	if _, err := d.Answer("hello"); err == nil {
		t.Error("nonsense was answered")
	}
}
