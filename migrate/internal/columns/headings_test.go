package columns

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"loadedmile/migrate/internal/table"
)

type head struct{ name, field, kind string }

func readHeadings(t *testing.T) (names, holds []string, heads [][]head) {
	b, err := os.ReadFile("testdata/headings.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l == "" || l[0] == '#' {
			continue
		}
		if l[0] == '[' {
			n, h, _ := strings.Cut(l[1:], "] ")
			names, holds, heads = append(names, n), append(holds, h), append(heads, nil)
			continue
		}
		p := strings.Split(l, "|")
		i := len(heads) - 1
		heads[i] = append(heads[i], head{strings.TrimSpace(p[0]), strings.TrimSpace(p[1]), strings.TrimSpace(p[2])})
	}
	return
}

func made(r *rand.Rand, kind string, i int) string {
	one := func(s ...string) string { return s[r.IntN(len(s))] }
	switch kind {
	case "id":
		return fmt.Sprint(20000 + i)
	case "id2":
		return fmt.Sprintf("26-%05d", i*3)
	case "id3":
		return fmt.Sprint(4000 + r.IntN(90))
	case "seq":
		return fmt.Sprint(1 + i%3)
	case "last":
		return one("Garrity", "Núñez", "Thibodeaux", "O'Hara", "Oakley")
	case "first":
		return one("Inez", "Otis", "Ruby", "Dale", "Pearl")
	case "initial":
		return one("A", "", "J", "T")
	case "initials":
		return one("JT", "MRO", "KAB")
	case "date":
		return fmt.Sprintf("%d/%d/2026", 1+r.IntN(12), 1+r.IntN(28))
	case "stamp":
		return fmt.Sprintf("%d/%d/2026 %d:%02d", 1+r.IntN(12), 1+r.IntN(28), r.IntN(24), r.IntN(60))
	case "fewdate":
		if i%20 > 0 {
			return ""
		}
		return fmt.Sprintf("%d/%d/2025", 1+r.IntN(12), 1+r.IntN(28))
	case "sex":
		return one("M", "F")
	case "ssn":
		return fmt.Sprintf("666-%02d-%04d", r.IntN(99), r.IntN(9999))
	case "street":
		return fmt.Sprintf("%d %s", r.IntN(9000)+10, one("Quail Ave", "Juniper Pass", "Fenner St"))
	case "apt":
		return one("", "", "Apt 4", "Unit B")
	case "city":
		return one("Houston", "Webster", "Baytown")
	case "state":
		return "TX"
	case "zip":
		return fmt.Sprint(77001 + r.IntN(90))
	case "phone":
		return fmt.Sprintf("281-555-%04d", r.IntN(9999))
	case "name":
		return one("Garrity, Inez", "Oakley, Otis", "Hebert, Ruby")
	case "text":
		return one("", "Chest pain", "Fall with hip pain", "Sample text here")
	case "long":
		return one("Called payer, in process.", "Left a message about the balance.", "Mailed again")
	case "order", "code":
		return one("1", "2")
	case "payer":
		return one("Sample Medicare", "Gulf Prairie Health Sample", "Meridian Sample")
	case "class":
		return one("Medicare", "Commercial", "Medicaid")
	case "member":
		return fmt.Sprintf("0AB%07d", r.IntN(9999999))
	case "rel":
		return one("Self", "Spouse", "Child")
	case "unit":
		return one("M-1", "M-2", "M-7")
	case "clock":
		return fmt.Sprintf("%02d:%02d", r.IntN(24), r.IntN(60))
	case "number":
		return fmt.Sprint(48000 + r.IntN(900))
	case "miles", "qty":
		return fmt.Sprintf("%d.%d", 1+r.IntN(20), r.IntN(10))
	case "level":
		return one("ALS", "BLS", "ALS2")
	case "place":
		return one("Lakeshore General Hospital", "Residence", "Ridgeline Skilled Nursing")
	case "ended":
		return one("Transported", "Refused")
	case "money":
		return fmt.Sprintf("%d.%02d", r.IntN(2000), r.IntN(100))
	case "stage":
		return one("Open", "Closed", "Denied")
	case "icd":
		return one("R07.9", "N18.6")
	case "days":
		return fmt.Sprint(r.IntN(200))
	case "hcpcs":
		return one("A0427", "A0425", "A0429")
	case "mod":
		return one("RH", "SH", "NH")
	case "entry":
		return one("Payment", "Adjustment", "Refund")
	case "who":
		return one("Insurance", "Patient")
	}
	panic(kind)
}

func TestHeadings(t *testing.T) {
	names, holds, heads := readHeadings(t)
	sure, asked, wrongAsked, wrongSure, kinds := 0, 0, 0, 0, 0
	for i, n := range names {
		r := rand.New(rand.NewPCG(1, uint64(i)))
		tb := &table.Table{ID: n + ".csv", File: n + ".csv", Source: table.CSV}
		for _, h := range heads[i] {
			tb.Columns = append(tb.Columns, h.name)
		}
		for j := range 300 {
			row := table.Row{At: j + 2}
			for _, h := range heads[i] {
				row.Cells = append(row.Cells, made(r, h.kind, j))
			}
			tb.Rows = append(tb.Rows, row)
		}
		m := Guess([]*table.Table{tb}, nil)
		if m.Holds == holds[i] {
			kinds++
		} else {
			t.Logf("%s: taken for %s, holds %s", n, m.Holds, holds[i])
		}
		for k, c := range m.Columns {
			w := heads[i][k].field
			switch {
			case c.Field == w && c.State != Check:
				sure++
			case c.Field == w:
				asked++
				t.Logf("%s: %q right (%q), asked", n, c.Name, w)
			case c.State == Check:
				wrongAsked++
				t.Logf("%s: %q taken for %q, is %q, asked", n, c.Name, c.Field, w)
			default:
				if c.Field != "" {
					t.Errorf("%s: %q was taken for %q without asking", n, c.Name, c.Field)
				}
				wrongSure++
				t.Logf("%s: %q taken for %q, is %q, NOT asked", n, c.Name, c.Field, w)
			}
		}
	}
	t.Logf("tables %d of %d; columns: %d right and sure, %d right but asked, %d wrong but asked, %d wrong and not asked", kinds, len(names), sure, asked, wrongAsked, wrongSure)
	if kinds < len(names) || sure < 80 || wrongSure > 0 {
		t.Error("the guesses got worse")
	}
}
