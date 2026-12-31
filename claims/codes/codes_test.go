package codes

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestDiagnosis(t *testing.T) {
	const day = "2026-12-21"
	for code, want := range map[string]string{"R079": "", "S79911A": "", "I21": "heading", "S7991": "heading", "Z9999": "not on", "R0790": "not on"} {
		a := Diagnosis(code, day)
		if !a.Known || a.Valid != (want == "") || !strings.Contains(a.Why, want) || (want == "heading") != (len(a.Under) > 0) {
			t.Errorf("%s: %+v", code, a)
		}
	}
	if a := Diagnosis("S79911", day); strings.Join(a.Under, " ") != "S79911A S79911D S79911S" {
		t.Errorf("%+v", a)
	}
	for _, d := range []string{"2023-09-30", "2027-10-01", "", "soon"} {
		if Diagnosis("R079", d).Known {
			t.Errorf("knows about %q", d)
		}
	}
	ended := 0
	for code, x := range diagnoses().rows {
		if last := x[len(x)-1]; last.to != "" && last.exact {
			ended++
			if a := Diagnosis(code, last.to); !a.Valid {
				t.Errorf("%s on its last day %s: %+v", code, last.to, a)
			}
			if last.to < diagnosesUpTo {
				if a := Diagnosis(code, "2027-09-30"); a.Valid || !strings.Contains(a.Why, last.to) {
					t.Errorf("%s after its last day: %+v", code, a)
				}
			}
		}
	}
	if n := len(diagnoses().order); n < 95000 || ended == 0 {
		t.Errorf("%d codes, %d ended", n, ended)
	}
}

func TestZIP(t *testing.T) {
	if a := ZIP("77089-0001", "2026-12-21"); !a.Valid || a.State != "TX" {
		t.Errorf("%+v", a)
	}
	if a := ZIP("00000", "2026-12-21"); !a.Known || a.Valid {
		t.Errorf("%+v", a)
	}
	if ZIP("77", "2026-12-21").Known || ZIP("77089", "2031-01-01").Known {
		t.Error("knows too much")
	}
}

// When coding brings out new lists, copy them: cp ../coding/codes/data/{icd10cm,zip}.tsv.gz codes/
func TestCopiesAreNew(t *testing.T) {
	for name, mine := range map[string][]byte{"icd10cm.tsv.gz": icdFile, "zip.tsv.gz": zipFile} {
		theirs, err := os.ReadFile("../../coding/codes/data/" + name)
		if err != nil {
			t.Skip("the coding part is not here")
		}
		if !bytes.Equal(mine, theirs) {
			t.Errorf("%s is older than coding's. Copy it, and look at the last days in codes.go", name)
		}
	}
	if src, err := os.ReadFile("../../coding/codes/codes.go"); err == nil && (!bytes.Contains(src, []byte(diagnosesUpTo)) || !bytes.Contains(src, []byte(zipsUpTo))) {
		t.Error("coding's lists reach to another day than ours")
	}
}

func BenchmarkLoad(b *testing.B) {
	b.ReportAllocs()
	for range b.N {
		load(icdFile, func(x *span, f []string) { x.exact = f[0] == "1" })
	}
}
