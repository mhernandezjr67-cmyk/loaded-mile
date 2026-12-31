package look_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/checkup/edi"
	"loadedmile/checkup/fake"
	"loadedmile/checkup/look"
)

func read(y *fake.Year, only string) *edi.Files {
	f := &edi.Files{}
	for _, n := range slices.Sorted(maps.Keys(y.Files)) {
		if strings.HasPrefix(n, only) {
			f.Add(n, y.Files[n])
		}
	}
	return f
}

// Every planted loss is found with its amount, and nothing else is.
func TestYear(t *testing.T) {
	last := time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)
	for seed := range uint64(6) {
		y := fake.Make(seed, 1500, last)
		f := read(y, "")
		if len(f.Refused)+len(f.Warnings)+f.Repeated > 0 {
			t.Fatalf("%d %v %d %v %d", len(f.Refused), f.Refused[:min(2, len(f.Refused))], len(f.Warnings), f.Warnings[:min(2, len(f.Warnings))], f.Repeated)
		}
		rides := look.Look(f, y.Last)
		if len(rides) != len(y.Truth) {
			t.Errorf("seed %d: %d rides, not %d", seed, len(rides), len(y.Truth))
		}
		wrong := map[string]int{}
		for _, r := range rides {
			no := r.Claims[0].No
			w := y.Truth[no]
			var k []string
			var cents int64
			for _, x := range r.Found {
				if x.Kind == "low_price" && w.Kind != "low_price" {
					continue // a low list may come on top of anything
				}
				k = append(k, x.Kind)
				cents = x.Cents
			}
			if got := strings.Join(k, " "); got != w.Kind || w.Cents > 0 && cents != w.Cents && !(cents-w.Cents <= 2 && w.Cents-cents <= 2) {
				if wrong[w.Story]++; wrong[w.Story] <= 2 {
					t.Errorf("seed %d, %s, %s: found %q %d, planted %q %d", seed, no, w.Story, got, cents, w.Kind, w.Cents)
				}
			}
		}
		if len(wrong) > 0 {
			t.Fatalf("seed %d: %v", seed, wrong)
		}
	}
}

// The sums of the report are those of the planted losses, and two copies of every file
// change nothing.
func TestReport(t *testing.T) {
	y := fake.Make(11, 4000, time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC))
	f := read(y, "")
	r := look.Tell(f, look.Look(f, y.Last), "Palo Duro EMS (made up)", y.Last)
	want := map[string]look.Sum{}
	for _, w := range y.Truth {
		s := want[w.Kind]
		s.Rides++
		s.Cents += max(0, w.Cents)
		if w.Cents < 0 {
			s.Unvalued++
		}
		want[w.Kind] = s
	}
	var missed int
	for _, k := range r.Kinds {
		w := want[k.Kind]
		if k.Kind == "low_price" {
			if k.All.Rides < w.Rides {
				t.Errorf("%s: %+v, planted %+v", k.Kind, k.All, w)
			}
			continue
		}
		if k.All.Rides != w.Rides || k.Can.Rides+k.Ask.Rides+k.Late.Rides != w.Rides {
			t.Errorf("%s: %+v, planted %+v", k.Kind, k.All, w)
		}
		if w.Unvalued == 0 && (k.All.Cents-w.Cents > 100 || w.Cents-k.All.Cents > 100) {
			t.Errorf("%s: %d cents, planted %d", k.Kind, k.All.Cents, w.Cents)
		}
		if strings.Contains("denied silent second partly underpaid no_miles", k.Kind) {
			missed += k.All.Rides
		}
	}
	if r.Missed.Rides != missed || r.Can.Rides+r.Ask.Rides+r.Late.Rides != missed || r.Can.Cents+r.Ask.Cents+r.Late.Cents != r.Missed.Cents {
		t.Errorf("%+v = %+v + %+v + %+v", r.Missed, r.Can, r.Ask, r.Late)
	}
	if len(r.Notes) != 1 || !strings.HasPrefix(r.Notes[0], "LONE OAK LIFE accepted the whole price") {
		t.Errorf("%q", r.Notes)
	}
	for _, p := range r.Payers {
		if k := map[string]string{"NOVITAS SOLUTIONS": "medicare", "TMHP": "medicaid"}[p.Payer]; k != "" && p.Kind != k {
			t.Errorf("%+v", p)
		}
	}
	if r.Speed == nil || r.Speed.Median < 2 || r.Speed.Median > 10 || r.Speed.Over30 == 0 || r.Retry.Tried <= r.Retry.Won || r.Retry.Won == 0 {
		t.Errorf("%+v %+v", r.Speed, r.Retry)
	}

	// Everything once more, in a zip as well, beside files of other kinds.
	for _, n := range slices.Sorted(maps.Keys(y.Files)) {
		f.Add("copy of "+n, y.Files[n])
	}
	f.Add("letter.pdf", []byte("%PDF-1.7 ..."))
	f.Add("empty", nil)
	two := look.Tell(f, look.Look(f, y.Last), "", y.Last)
	if two.PaidCents != r.PaidCents || two.Missed != r.Missed || two.Back != r.Back || two.Rides != r.Rides || two.Repeated == 0 || len(two.NotUsed) != 2 {
		t.Errorf("with copies: %+v %+v, %d repeated, %v", two.Missed, two.Back, two.Repeated, two.NotUsed)
	}
}

// What a refused commercial claim is worth is an estimate. All together it has to come near.
func TestEstimate(t *testing.T) {
	y := fake.Make(5, 6000, time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC))
	f := read(y, "")
	var guess, real float64
	n := 0
	for _, r := range look.Look(f, y.Last) {
		for _, x := range r.Found {
			if x.Kind == "denied" && x.Payer == "BLUE MESA HEALTH OF TEXAS" {
				if !x.Valued {
					t.Fatalf("%+v", x)
				}
				guess += float64(x.Cents)
				for _, l := range r.Claims[0].Lines {
					real += float64(l.Charge) * .71 * .85
				}
				n++
			}
		}
	}
	if off := guess/real - 1; n < 50 || off > .05 || off < -.05 {
		t.Errorf("%d claims, %.1f percent off", n, off*100)
	}
}

// Payment files alone still tell most of it, and the report says what is missing.
func TestPaymentsOnly(t *testing.T) {
	y := fake.Make(3, 1500, time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC))
	f := read(y, "era-")
	rides := look.Look(f, y.Last)
	found := map[string]int{}
	for _, r := range rides {
		w := y.Truth[strings.TrimSuffix(r.Answers[0].No, "B")]
		for _, x := range r.Found {
			found[x.Kind]++
			if x.Kind != w.Kind {
				t.Errorf("%s: found %s, planted %s (%s)", r.Answers[0].No, x.Kind, w.Kind, w.Story)
			}
		}
	}
	if found["denied"] == 0 || found["twice"] == 0 || found["partly"] == 0 || found["silent"]+found["second"]+found["underpaid"] > 0 {
		t.Errorf("%v", found)
	}
	r := look.Tell(f, rides, "", y.Last)
	if len(r.Limits) == 0 || !strings.Contains(r.Limits[0], "no claim files") || r.Speed != nil {
		t.Errorf("%q", r.Limits)
	}
}

func TestList(t *testing.T) {
	y := fake.Make(2, 800, time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC))
	f := read(y, "")
	rides := look.Look(f, y.Last)
	var b strings.Builder
	if err := look.WriteList(&b, rides); err != nil {
		t.Fatal(err)
	}
	for _, r := range rides {
		if strings.Contains(strings.ToUpper(b.String()), strings.ToUpper(r.Claims[0].Last)) {
			t.Fatalf("the list names a patient: %s", r.Claims[0].Last)
		}
	}
	if n := strings.Count(b.String(), "\r\n"); n < 50 {
		t.Errorf("only %d lines", n)
	}
}

// Broken files are told apart and never stop the program.
func FuzzRead(f *testing.F) {
	y := fake.Make(1, 30, time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC))
	for _, b := range y.Files {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		x := &edi.Files{}
		x.Add("x", b)
		look.Tell(x, look.Look(x, "2026-09-30"), "", "2026-09-30")
	})
}

func one(s string) *edi.Files {
	f := &edi.Files{}
	f.Add("x", []byte("ISA*00*          *00*          *ZZ*NOVITAS        *ZZ*PALODURO       *260301*0800*^*00501*000000001*0*T*:~GS*HP*NOVITAS*PALODURO*20260301*0800*1*X*005010X221A1~"+s+"GE*1*1~IEA*1*000000001~"))
	return f
}

const paidOnce = "ST*835*0001~BPR*I*80*C*ACH************20260301~TRN*1*111*1~N1*PR*NOVITAS SOLUTIONS~LX*1~CLP*48210-1*1*200*80*20*MB*MC100001*41*1~NM1*QC*1*SAMPLE*ADA****MI*M1~SVC*HC:A0429:RH*200*80**1~DTM*472*20260201~CAS*CO*45*100~CAS*PR*2*20~"

// A payer that paid twice and kept the second payment back from a later one is even again. One
// that kept it back after paying once is not (world's careless year).
func TestKeptBack(t *testing.T) {
	again := strings.NewReplacer("*111*", "*222*", "MC100001", "MC100001R", "0001", "0002", "ST*835*0002~", "ST*835*0002~").Replace(paidOnce) + "SE*11*0002~"
	keep := "ST*835*0003~BPR*I*0*C*NON************20260401~TRN*1*333*1~N1*PR*NOVITAS SOLUTIONS~PLB*9000000015*20261231*WO:MC100001R 48210-1*80~SE*5*0003~"
	for _, x := range []struct{ name, s, want string }{
		{"once", paidOnce + "SE*11*0001~", ""},
		{"twice", paidOnce + "SE*11*0001~" + again, "twice 8000"},
		{"twice, and kept back since", paidOnce + "SE*11*0001~" + again + keep, ""},
		{"once, and kept back", paidOnce + "SE*11*0001~" + keep, "kept_back 8000"},
		{"cut off before the patient's share", paidOnce[:strings.Index(paidOnce, "CAS*PR")], ""},
	} {
		r := look.Look(one(x.s), "2026-05-01")
		got := ""
		for _, f := range r[0].Found {
			if f.Kind == "no_miles" {
				continue
			}
			got = strings.TrimSpace(fmt.Sprint(got, " ", f.Kind, " ", f.Cents))
		}
		if len(r) != 1 || got != x.want {
			t.Errorf("%s: %q, not %q", x.name, got, x.want)
		}
	}
}

// Two emergencies of one patient on one day are two rides. A claim that went out again with a
// new number and other miles is one.
func TestSameDay(t *testing.T) {
	c := func(no, day, code, miles string) *edi.Claim {
		return &edi.Claim{No: no, Sent: day, Order: 1, Payer: "X", Kind: "commercial", Member: "M1", Last: "SAMPLE", First: "ADA", Birth: "1950-01-01", Day: "2026-02-01", Lines: []edi.Line{{Code: code, Mods: []string{"RH"}, Units: 1000, Charge: 50000}, {Code: "A0425", Mods: []string{"RH"}, Units: edi.Thousandths(miles), Charge: 1000}}}
	}
	no := &edi.Answer{No: "1", On: "2026-03-01", Payer: "X", Last: "SAMPLE", First: "ADA", Day: "2026-02-01", Cuts: []edi.Cut{{Group: "CO", Code: "16", Cents: 51000}}}
	if n := len(look.Rides(&edi.Files{Claims: []*edi.Claim{c("1", "2026-02-10", "A0429", "7.5"), c("2", "2026-02-10", "A0429", "4.7"), c("3", "2026-02-10", "A0427", "7.5")}, Answers: []*edi.Answer{no}})); n != 3 {
		t.Errorf("three rides became %d", n)
	}
	if n := len(look.Rides(&edi.Files{Claims: []*edi.Claim{c("1", "2026-02-10", "A0429", "7.5"), c("9", "2026-03-10", "A0429", "4.7")}, Answers: []*edi.Answer{no}})); n != 1 {
		t.Errorf("a corrected claim became %d rides", n)
	}
}

// An insurer that paid second for another ride is only expected again for the same person, and
// not when it is the one that has just paid first (world/BUGS.md 99).
func TestSecondInsurer(t *testing.T) {
	f := &edi.Files{}
	ride := func(no, day, birth, first, second string) {
		c := func(payer string, order int, sent string) *edi.Claim {
			return &edi.Claim{No: no, Sent: sent, Order: order, Payer: payer, Kind: "commercial", Last: "SAMPLE", First: "ADA", Birth: birth, Day: day, Lines: []edi.Line{{Code: "A0429", Mods: []string{"RH"}, Units: 1000, Charge: 50000}}}
		}
		a := func(payer, on string, status string, paid, share int64) *edi.Answer {
			cut := []edi.Cut{{Group: "PR", Code: "2", Cents: share}}
			return &edi.Answer{No: no, On: on, Payer: payer, Kind: "commercial", Status: status, Charge: 50000, Paid: paid, Share: share, Last: "SAMPLE", First: "ADA", Day: day,
				Lines: []edi.Paid{{Line: edi.Line{Code: "A0429", Mods: []string{"RH"}, Units: 1000, Charge: 50000}, Paid: paid, Allowed: paid + share, Cuts: cut}}}
		}
		f.Claims = append(f.Claims, c(first, 1, plusDays(day, 5)))
		f.Answers = append(f.Answers, a(first, plusDays(day, 20), "1", 40000, 10000))
		if second != "" {
			f.Claims = append(f.Claims, c(second, 2, plusDays(day, 25)))
			f.Answers = append(f.Answers, a(second, plusDays(day, 40), "2", 10000, 0))
		}
	}
	for i := range 6 { // so that the names in claims and in payment files are known to be the same
		ride(fmt.Sprint("a", i), plusDays("2026-01-01", i), "1949-01-01", "CAR INSURER", "HEALTH PLAN")
		ride(fmt.Sprint("b", i), plusDays("2026-01-11", i), "1930-05-05", "HEALTH PLAN", "")
	}
	ride("same person", "2026-02-01", "1949-01-01", "OTHER PLAN", "")
	ride("the plan itself", "2026-02-03", "1949-01-01", "HEALTH PLAN", "")
	ride("namesake", "2026-02-05", "1954-01-01", "OTHER PLAN", "")
	ride("much later", "2026-06-01", "1977-07-07", "OTHER PLAN", "") // the files go on for a while
	got := ""
	for _, r := range look.Look(f, "2026-08-01") {
		for _, x := range r.Found {
			if x.Kind == "second" {
				got += x.No + " → " + x.Payer + "; "
			}
		}
	}
	if got != "same person → HEALTH PLAN; " {
		t.Errorf("%q", got)
	}
}

func plusDays(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}
