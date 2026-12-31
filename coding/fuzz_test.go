package coding

import (
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Whatever a crew types, the reader does not fall over, and every find points
// at exactly the words it names.
func TestAnyText(t *testing.T) {
	var bits []string
	for _, f := range []string{"tune.txt", "blind.txt", "last.txt", "fourth.txt"} {
		raw, err := os.ReadFile("testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		bits = append(bits, strings.Fields(string(raw))...)
	}
	r := rand.New(rand.NewPCG(3, 4))
	odd := []string{"\n", "\n\n", "...", "’s", "é", "\x00", "\xff", ";", "(-)", "?", ":", "C:", "H:", "\t", "🚑", strings.Repeat("no ", 40), "10.5", ""}
	for range 600 {
		var b strings.Builder
		for range r.IntN(80) {
			if r.IntN(6) == 0 {
				b.WriteString(odd[r.IntN(len(odd))])
			} else {
				b.WriteString(bits[r.IntN(len(bits))])
			}
			if r.IntN(12) > 0 {
				b.WriteByte(' ')
			}
		}
		s := b.String()
		for _, m := range Read(s) {
			if m.From < 0 || m.To > len(s) || m.From >= m.To || s[m.From:m.To] != m.Words {
				t.Fatalf("%q: %+v", s, m)
			}
			if utf8.ValidString(s) && !utf8.ValidString(m.Words) {
				t.Fatalf("%q cuts a letter in half", m.Words)
			}
		}
		c := sampleCase{id: "x", service: "emergency", text: strings.ToValidUTF8(s, "?")}
		p, err := Propose(c.asChart(), Agency{})
		if err != nil {
			t.Fatal(err)
		}
		main := 0
		for _, d := range p.Diagnoses {
			if d.Main {
				main++
			}
			if d.Title == "" || len(d.Evidence) == 0 || d.Why == "" {
				t.Fatalf("%q: %+v", s, d)
			}
		}
		if len(p.Diagnoses) > 0 && main != 1 || len(p.Diagnoses) > 12 || p.Ready && len(p.Questions) > 0 {
			t.Fatalf("%q: %d main codes among %d", s, main, len(p.Diagnoses))
		}
	}
}

func TestLongNarrative(t *testing.T) {
	c := sampleCase{id: "x", service: "emergency", text: strings.Repeat("Pt c/o chest pain and SOB, denies N/V. L hip pain after a fall, possible fx. ", 128)} // 10,000 letters, the most a chart holds
	began := time.Now()
	if _, err := Propose(c.asChart(), Agency{}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the longest narrative a chart can hold took %s", took)
	} else {
		t.Log(took)
	}
}

func BenchmarkPropose(b *testing.B) {
	c := sampleCase{id: "x", service: "emergency", text: "M4 dispatched emergency to a private residence for a 67 y/o male with chest pain. U/A pt found sitting on couch, A&Ox4, skin pale and diaphoretic. Pt c/o substernal chest pressure 7/10 radiating to L arm x 45 min, with SOB. Denies N/V, dizziness, or syncope. Hx: HTN, DM2. 12 lead shows NSR. ASA 324 mg given PO."}
	raw := c.asChart()
	for b.Loop() {
		Propose(raw, Agency{})
	}
}
