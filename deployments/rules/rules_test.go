package rules

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2026, 9, 20, 17, 0, 0, 0, time.UTC)

// A paramedic leaves on Tuesday, works around the clock but for eight hours at the hotel each
// night, and is back on Friday at noon. The numbers were worked out by hand.
func example() *Book {
	b := &Book{
		Settings: Settings{Name: "Sample EMS", Address: "1 Road", Contact: "Ana", OverAfter: 40, PeriodDays: 7, PeriodFirst: "2026-01-04", Backfill: "half", PolicyFile: "f"},
		Mission: Mission{Name: "Storm", SMA: "26-0001", From: "2026-08-25T06:00", Until: "2026-09-10T00:00",
			Units:  []Unit{{ID: "Medic 4", Kind: "micu", Make: "Ford", Model: "F-450"}},
			People: []Person{{ID: "P1", Name: "Ana Sample", Role: "paramedic", Pay: "hourly", HourlyCents: 2500, Fringe: 3000, FringeOver: 765, From: "2026-08-25T06:00", Until: "2026-08-28T12:00"}}},
		Diaries: map[string]*Diary{"P1": {}},
		Stubs:   []Stub{{ID: "s", Person: "P1", From: "2026-08-23", Until: "2026-09-05", File: "stub"}},
		Home:    []Home{{"P1", "2026-08-23", 12 * 60}, {"P1", "2026-08-24", 12 * 60}},
	}
	do(b, "P1",
		Did{Do: "start", At: "2026-08-25T06:00", Unit: "Medic 4"}, Did{Do: "stop", At: "2026-08-25T22:00"},
		Did{Do: "start", At: "2026-08-26T06:00", Unit: "Medic 4"}, Did{Do: "stop", At: "2026-08-26T22:00"},
		Did{Do: "start", At: "2026-08-27T06:00", Unit: "Medic 4"}, Did{Do: "stop", At: "2026-08-28T12:00"},
	)
	for _, d := range []string{"2026-08-25", "2026-08-26", "2026-08-27", "2026-08-28"} {
		do(b, "P1", Did{Do: "note", At: d + "T08:00", Text: "On standby"}, Did{Do: "check", Day: d, Unit: "Medic 4", OK: true})
		if d < "2026-08-27" {
			do(b, "P1", Did{Do: "sleep", Day: d, Text: "Sample Inn", Room: "214"})
		}
		sign(b, "P1", d)
	}
	return b
}

var ops int

func do(b *Book, who string, l ...Did) {
	for _, x := range l {
		ops++
		x.OpID = fmt.Sprint("op", ops)
		if _, err := b.Diaries[who].Do(x, &b.Mission, b.person(who), who, b.Now(noon)); err != nil {
			panic(fmt.Sprintf("%+v: %v", x, err))
		}
	}
}

func (b *Book) person(id string) *Person {
	for i := range b.Mission.People {
		if b.Mission.People[i].ID == id {
			return &b.Mission.People[i]
		}
	}
	return nil
}

func sign(b *Book, who, d string) {
	for _, t := range b.Days(b.person(who), noon) {
		if t.Day == d {
			do(b, who, Did{Do: "sign", Day: d, Of: t.Of})
		}
	}
}

func total(l []Line, tab string) (n int64, needs []string) {
	for _, x := range l {
		if x.Tab == tab {
			n += x.Cents
			needs = append(needs, x.Needs...)
		}
	}
	return
}

func TestByHand(t *testing.T) {
	b := example()
	l := b.Lines(noon)
	// 24 hours at home, 16 on Tuesday: 40. Wednesday 16, Thursday 18 and Friday 12 are overtime.
	// Regular: 16 x $25 = $400, benefits 30% = $120. Overtime: 46 x $37.50 = $1,725, 7.65% = $131.96.
	if n, needs := total(l, "labor"); n != 40000+12000+172500+(4590+5164+3443) || len(needs) > 0 {
		t.Errorf("labor %d %q", n, needs)
	}
	// 62 hours of an MICU at $57.92, and four days of meals at $68.
	if n, needs := total(l, "equipment"); n != 62*5792 || len(needs) > 0 {
		t.Errorf("equipment %d %q", n, needs)
	}
	if n, needs := total(l, "meals"); n != 4*6800 || len(needs) > 0 {
		t.Errorf("meals %d %q", n, needs)
	}
	v := b.Look(nil, noon)
	if v.Stage != "home" || v.Due != "2026-10-27" || v.Waiting != 0 || v.Ready != Sum(l) || len(v.Parts) != 1 {
		t.Errorf("%+v", v)
	}
	p := b.person("P1")
	p.Pay, p.SalaryCents = "salary", 5200000 // $25 an hour
	if n, _ := total(b.Lines(noon), "labor"); n != 52000 {
		t.Errorf("salary %d", n) // nothing for hours beyond 40, as the agency pays none
	}
	b.Settings.ExemptOver = true
	if n, _ := total(b.Lines(noon), "labor"); n != 52000+115000+(3060+3443+2295) {
		t.Errorf("salary with more hours %d", n)
	}
	p.Pay = "volunteer" // the first 40 hours from the day of the call: Tuesday 16, Wednesday 16, Thursday 8
	if n, _ := total(b.Lines(noon), "labor"); n != 40*2439+(10*2439*3)/2+(12*2439*3)/2 {
		t.Errorf("volunteer %d", n)
	}
	p.Pay, p.Role = "clinician", "nurse_practitioner"
	if n, _ := total(b.Lines(noon), "labor"); n != 62*10000 {
		t.Errorf("clinician %d", n)
	}
}

// A fire department counts overtime over 28 days, and the state's rules follow the agency's.
func TestLongPeriod(t *testing.T) {
	b := example()
	b.Settings.PeriodDays, b.Settings.OverAfter = 28, 212
	for _, l := range b.Lines(noon) {
		if l.Tab == "labor" && l.Over != 0 {
			t.Errorf("%+v", l)
		}
	}
	b.Home = append(b.Home, Home{"P1", "2026-08-18", 24 * 60}, Home{"P1", "2026-08-20", 24 * 60}) // the period began on August 16
	n := 0
	for _, l := range b.Lines(noon) {
		n += l.Over
	}
	if want := (24+48+62-212)*60 + 0; n != max(0, want) {
		t.Errorf("%d", n)
	}
	b.Settings.OverAfter = 100 // 72 at home, so 28 of the 62 hours are left
	n = 0
	for _, l := range b.Lines(noon) {
		n += l.Over
	}
	if n != 34*60 {
		t.Errorf("%d", n)
	}
}

// Hours after the way home never make overtime of the mission's hours.
func TestHomeAfter(t *testing.T) {
	b := example()
	b.Home = []Home{{"P1", "2026-08-29", 24 * 60}}
	if n := func() (n int) {
		for _, l := range b.Lines(noon) {
			n += l.Over
		}
		return
	}(); n != 22*60 {
		t.Errorf("%d", n)
	}
}

func TestTwoOnOneVehicle(t *testing.T) {
	b := example()
	b.Mission.People = append(b.Mission.People, Person{ID: "P2", Name: "Bo Sample", Role: "emt", Pay: "volunteer", From: "2026-08-25T06:00", Until: "2026-08-28T12:00"})
	b.Diaries["P2"] = &Diary{}
	do(b, "P2", Did{Do: "start", At: "2026-08-25T06:00", Unit: "Medic 4"}, Did{Do: "stop", At: "2026-08-25T23:00"})
	n, needs := total(b.Lines(noon), "equipment")
	if n != 63*5792 || !slices.Contains(needs, "Bo Sample: the day's log is not signed") {
		t.Errorf("%d %q", n, needs)
	}
}

func TestSignature(t *testing.T) {
	b := example()
	d, p := b.Diaries["P1"], b.person("P1")
	try := func(x Did) error {
		ops++
		x.OpID = fmt.Sprint("op", ops)
		_, err := d.Do(x, &b.Mission, p, "P1", b.Now(noon))
		return err
	}
	if err := try(Did{Do: "note", At: "2026-08-26T09:00", Text: "later"}); err == nil {
		t.Error("a signed day took another line")
	}
	// A time put right after the signature: the signature does not count any more.
	if err := try(Did{Do: "fix", ID: d.Spans[1].ID, From: "2026-08-26T06:00", To: "2026-08-26T21:00", Unit: "Medic 4"}); err != nil {
		t.Fatal(err)
	}
	_, needs := total(b.Lines(noon), "labor")
	if len(needs) != 1 || needs[0] != "The day's log was changed after it was signed" {
		t.Errorf("%q", needs)
	}
	for _, x := range []Did{
		{Do: "start", At: "2026-08-26T10:00"}, {Do: "fix", From: "2026-08-26T20:00", To: "2026-08-26T23:00"}, {Do: "stop", At: "2026-08-28T13:00"},
		{Do: "start", At: "2026-09-21T10:00"}, {Do: "note", At: "2026-08-26", Text: "x"}, {Do: "check", Day: "2026-08-29", Unit: "Medic 9", OK: true},
		{Do: "check", Day: "2026-08-29", Unit: "Medic 4"}, {Do: "sign", Day: "2026-09-21", Of: "x"}, {Do: "fly"}, {Do: "note", At: "2026-08-29T10:00", Text: "\x00"},
	} {
		if try(x) == nil {
			t.Errorf("took %+v", x)
		}
	}
	n := len(d.Spans)
	if try(Did{Do: "start", At: "2026-08-29T10:00"}) != nil || try(Did{Do: "stop", At: "2026-08-29T10:00"}) != nil || len(d.Spans) != n {
		t.Errorf("a start by mistake left %+v", d.Spans)
	}
	if done, err := d.Do(Did{OpID: d.Seen[0], Do: "start", At: "2026-08-25T06:00"}, &b.Mission, p, "P1", b.Now(noon)); done || err != nil {
		t.Errorf("the same tap twice: %v %v", done, err)
	}
}

func TestReceipts(t *testing.T) {
	good := Receipt{ID: "R1", Kind: "lodging", Vendor: "Sample Inn", Place: "Victoria", Day: "2026-08-25", Until: "2026-08-27", Cents: 24000, Itemized: true, Paid: true, People: []string{"P1"}, Room: "214", NightCents: 10500, File: "r"}
	for _, x := range []struct {
		name string
		with func(r *Receipt)
		want string // what is missing
		pays int64
	}{
		{"right", func(*Receipt) {}, "", 24000},
		{"dear", func(r *Receipt) { r.NightCents = 14000 }, "more than $110.00", 24000},
		{"dear, with a reason", func(r *Receipt) { r.NightCents, r.Why = 14000, "Nothing else was open" }, "", 24000},
		{"another room", func(r *Receipt) { r.Room = "9" }, "names room 214", 24000},
		{"a night too many", func(r *Receipt) { r.Until = "2026-08-29" }, "does not name the room", 24000},
		{"not paid", func(r *Receipt) { r.Paid = false }, "paid in full", 24000},
		{"group", func(r *Receipt) { r.Group = true }, "allowed in the assignment", 24000},
		{"cigarettes", func(r *Receipt) {
			*r = Receipt{ID: "R", Kind: "materials", Vendor: "Shop", Place: "Victoria", Day: "2026-08-26", Cents: 3000, Items: "Water, Cigarettes", Itemized: true, Paid: true, File: "r"}
		}, "Tobacco is never paid", 3000},
		{"without them", func(r *Receipt) {
			*r = Receipt{ID: "R", Kind: "materials", Vendor: "Shop", Place: "Victoria", Day: "2026-08-26", Cents: 3000, LessCents: 900, Items: "Water, Cigarettes", Itemized: true, Paid: true, File: "r"}
		}, "", 2100},
		{"fuel for our own", func(r *Receipt) {
			*r = Receipt{ID: "R", Kind: "fuel", Vendor: "Pump", Place: "Victoria", Day: "2026-08-26", Cents: 9000, Unit: "Medic 4", Itemized: true, Paid: true, File: "r"}
		}, "already holds it", 9000},
		{"laundry too early", func(r *Receipt) {
			*r = Receipt{ID: "R", Kind: "laundry", Vendor: "Wash", Place: "Victoria", Day: "2026-08-26", Cents: 900, Itemized: true, Paid: true, File: "r"}
		}, "more than 5 days", 900},
		{"repair", func(r *Receipt) {
			*r = Receipt{ID: "R", Kind: "repair", Vendor: "Shop", Place: "Victoria", Day: "2026-09-05", Cents: 480000, Deduct: 100000, Insurer: "told", Response: true, Why: "Water over the road", Unit: "Medic 4", Itemized: true, Paid: true, File: "r"}
		}, "", 100000},
		{"wear", func(r *Receipt) {
			*r = Receipt{ID: "R", Kind: "repair", Vendor: "Shop", Place: "Victoria", Day: "2026-09-05", Cents: 48000, Insurer: "none", Why: "Old brakes", Unit: "Medic 4", Itemized: true, Paid: true, File: "r"}
		}, "mission itself caused", 48000},
	} {
		b := example()
		r := good
		x.with(&r)
		b.Receipts = []Receipt{r}
		var l Line
		for _, y := range b.Lines(noon) {
			if strings.HasPrefix(y.Key, "receipt/") {
				l = y
			}
		}
		if got := strings.Join(l.Needs, "; "); (x.want == "") != (got == "") || !strings.Contains(got, x.want) || l.Cents != x.pays {
			t.Errorf("%s: %q %d", x.name, got, l.Cents)
		}
	}
}

func TestDrives(t *testing.T) {
	b := example()
	b.Drives = []Drive{{ID: "D1", Person: "P1", Day: "2026-08-25", From: "A", To: "B", Miles: 1236, Map: "https://maps"}}
	if n, needs := total(b.Lines(noon), "drives"); n != 9394 || len(needs) > 0 { // 123.6 x 76 cents = $93.936
		t.Errorf("%d %q", n, needs)
	}
	if r, ok := on(mileRates, "2026-06-30", milesEnds); r != 725 || !ok {
		t.Error(r)
	}
	if _, ok := on(mileRates, "2027-01-01", milesEnds); ok {
		t.Error("a rate nobody has published")
	}
}

func TestBackfill(t *testing.T) {
	b := example()
	b.Backfill = []Backfill{{ID: "B1", For: "P1", Name: "Cy Sample", Day: "2026-08-27", Minutes: 1440, Over: 480, HourlyCents: 3000, Sheet: true, File: "x"}}
	if n, needs := total(b.Lines(noon), "backfill"); n != 12000 || len(needs) > 0 { // 8 x $15
		t.Errorf("%d %q", n, needs)
	}
	b.Settings.Backfill = "whole"
	if n, _ := total(b.Lines(noon), "backfill"); n != 36000 { // 8 x $45
		t.Errorf("%d", n)
	}
}

func TestOutside(t *testing.T) {
	b := example()
	b.Mission.From = "2026-08-25T10:00" // called four hours before there was an assignment
	l := b.Lines(noon)
	if l[0].Min != 12*60 || len(l[0].Notes) != 1 || !strings.Contains(l[0].Notes[0], "4 h 00 min outside") {
		t.Errorf("%+v", l[0])
	}
}

// The clocks go back on November 1: a night on duty has 25 hours.
func TestClocks(t *testing.T) {
	z := zone("America/Chicago")
	by, _ := pieces([]Span{{From: "2026-10-31T12:00", To: "2026-11-02T12:00"}}, "", "", noon, z)
	if a, b, c := joined(by["2026-10-31"]), joined(by["2026-11-01"]), joined(by["2026-11-02"]); a != 720 || b != 1500 || c != 720 {
		t.Error(a, b, c)
	}
}

func TestPacket(t *testing.T) {
	b := example()
	lines := b.Lines(noon)
	r := Ready(lines, "2026-08-25", "2026-08-28")
	p := Packet{Number: 1, SentOn: "2026-09-01", From: "2026-08-25", Until: "2026-08-28", Lines: r, Cents: Sum(r)}
	if len(Left(lines, []Packet{p}, 0)) != 0 || len(Left(lines, []Packet{p}, 1)) != len(lines) {
		t.Error("the same line could be sent twice")
	}
	tell := func(what, on string, cents int64, text string) error {
		return p.Tell(News{On: on, What: what, Cents: cents, Text: text}, "2027-03-01")
	}
	for i, x := range []struct {
		what, on, text string
		cents          int64
		ok             bool
	}{
		{"paid", "2026-09-02", "", 1, false}, {"returned", "2026-08-30", "x", 0, false}, {"returned", "2026-09-20", "", 0, false}, {"returned", "2026-09-20", "The map is missing", 0, true},
		{"returned", "2026-09-21", "x", 0, false}, {"sent_again", "2026-09-25", "", 0, true}, {"returned", "2026-10-01", "x", 0, true}, {"sent_again", "2026-10-02", "", 0, true},
		{"returned", "2026-10-10", "x", 0, true}, {"sent_again", "2026-10-12", "", 0, true}, {"returned", "2026-10-15", "x", 0, false},
		{"approved", "2026-10-20", "", p.Cents + 1, false}, {"approved", "2026-10-20", "", p.Cents - 5000, false}, {"approved", "2026-10-20", "One night of the hotel", p.Cents - 5000, true},
		{"paid", "2026-11-20", "", p.Cents, false}, {"paid", "2026-11-20", "", 100, true}, {"paid", "2026-11-25", "", p.Cents - 5100, true}, {"paid", "2026-11-26", "", 1, false},
	} {
		if err := tell(x.what, x.on, x.cents, x.text); (err == nil) != x.ok {
			t.Errorf("%d %s: %v", i, x.what, err)
		}
	}
	if s := p.Stand(); s.Stage != "paid" || s.Round != 3 || s.Paid != p.Cents-5000 {
		t.Errorf("%+v", s)
	}
	v := b.Look([]Packet{p}, noon)
	if v.Stage != "done" || v.Ready != 0 || len(v.Parts) != 0 {
		t.Errorf("%s %d %v", v.Stage, v.Ready, v.Parts)
	}
}

func TestLongDeployment(t *testing.T) {
	b := example()
	b.Mission.Until = "2026-12-01T00:00"
	b.person("P1").Until = "2026-09-18T12:00"
	v := b.Look(nil, noon)
	if len(v.Parts) != 3 || v.Parts[1] != (Part{"2026-08-25", "2026-09-14", "part", v.Parts[1].Cents}) || v.Parts[2].Until != "2026-09-18" {
		t.Errorf("%+v", v.Parts)
	}
	if v.Todo[0].Kind != "days" || !v.Todo[0].Late || !strings.Contains(v.Todo[0].What, "21 days") {
		t.Errorf("%+v", v.Todo)
	}
}

func TestRest(t *testing.T) {
	a, _ := Rest(&Person{From: "2026-08-25T06:00", Until: "2026-08-28T12:00"})
	b, _ := Rest(&Person{From: "2026-08-25T06:00", Until: "2026-09-07T12:00"})
	if a != "2026-08-29T12:00" || b != "2026-09-09T12:00" {
		t.Error(a, b)
	}
}
