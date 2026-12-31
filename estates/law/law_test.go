package law

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

var agency = &Settings{Name: "Bayline EMS", Address: "1 Dock St, Elmer, TX 77001", Phone: "281-555-0100", SmallCents: 15_000}

func debt(id, day string, cents int64) Debt {
	return Debt{TripID: id, Day: day, ChargeCents: 150_000, BalanceCents: cents, Insurance: "done"}
}

func dead(change func(*Estate)) *Matter {
	e := &Estate{DiedOn: "2026-03-10", Proof: "hospital", County: "Harris", State: "TX"}
	if change != nil {
		change(e)
	}
	return &Matter{Kind: "estate", PatientID: "P1", LastName: "Quintero", FirstName: "Inez", BeganOn: "2026-03-20", Estate: e}
}

func broke(change func(*Bankruptcy)) *Matter {
	b := &Bankruptcy{Chapter: 13, FiledOn: "2026-03-02", LearnedOn: "2026-03-10", CaseNumber: "26-30001"}
	if change != nil {
		change(b)
	}
	return &Matter{Kind: "bankruptcy", PatientID: "P1", LastName: "Quintero", FirstName: "Inez", BeganOn: "2026-03-10", Bankruptcy: b}
}

func codes(a Answer) string {
	var s []string
	for _, t := range a.Tasks {
		s = append(s, t.Code)
	}
	return strings.Join(s, " ")
}

func get(a Answer, code string) Task {
	for _, t := range a.Tasks {
		if t.Code == code {
			return t
		}
	}
	return Task{}
}

func TestEstate(t *testing.T) {
	ds := []Debt{debt("T1", "2026-03-09", 40_000), debt("T2", "2024-06-01", 20_000)}
	look := func(m *Matter, today string, es ...Event) Answer {
		if err := m.Check(); err != nil {
			t.Fatal(err)
		}
		return Look(m, agency, ds, es, today)
	}
	a := look(dead(nil), "2026-03-21")
	if a.Stage != "look" || codes(a) != "look" || a.By != "2026-04-09" || a.Bills[0].May != "no" || a.Owed != 60_000 {
		t.Fatalf("after the death: %+v", a)
	}
	if a.Bills[0].Class != "last_illness" || a.Bills[1].Class != "other" {
		t.Errorf("classes: %+v", a.Bills)
	}
	// June 1, 2028, and twelve months for the death.
	if a.Limit != "2029-06-01" {
		t.Errorf("limit %s", a.Limit)
	}
	if a = look(dead(nil), "2026-04-10", Event{Kind: "looked", On: "2026-04-09"}); a.By != "2026-06-08" { // June 8 is a Monday, 90 days
		t.Errorf("second look by %s", a.By)
	}
	if a = look(dead(nil), "2030-03-20", Event{Kind: "looked", On: "2030-03-05"}); codes(a) != "close" {
		t.Errorf("after four years: %s", codes(a))
	}
	open := func(e *Estate) {
		e.Found, e.Administration, e.Representative, e.RepAddress = "open", "dependent", "Dale Quintero", "10 Quail Ave, Elmer, TX 77001"
	}
	seen := Event{Kind: "looked", On: "2026-04-09"}
	a = look(dead(open), "2026-04-10", seen)
	if a.Stage != "claim" || codes(a) != "claim" || a.By != "2026-05-08" || a.Tasks[0].Hard || a.Bills[0].May != "estate" { // the 30th day is a Saturday
		t.Fatalf("an estate is open: %+v", a)
	}
	noticed := func(e *Estate) { open(e); e.NoticeOn = "2026-04-06" }
	a = look(dead(noticed), "2026-07-20", seen)
	if a.LastClaim != "2026-08-04" || get(a, "claim").By != "2026-05-08" {
		t.Errorf("the notice came on April 6: %s, %+v", a.LastClaim, a.Tasks)
	}
	if a = look(dead(noticed), "2026-08-05", seen); codes(a) != "close" || !strings.Contains(a.Tasks[0].Text, "barred") {
		t.Errorf("on the 121st day: %+v", a.Tasks)
	}
	claimed := Event{Kind: "claim", On: "2026-05-01", Cents: 60_000, How: "representative"}
	if a = look(dead(noticed), "2026-08-05", seen, claimed); a.Stage != "rejected" || get(a, "lawyer").By != "2026-08-28" || !get(a, "lawyer").Hard {
		t.Errorf("a dependent administrator says nothing for 30 days: %+v", a)
	} // 30 days: May 31. 90 more: August 29, a Saturday
	if a = look(dead(noticed), "2026-05-31", seen, claimed); a.Stage != "wait" {
		t.Errorf("on the 30th day: %+v", a)
	}
	if a = look(dead(noticed), "2026-08-30", seen, claimed); codes(a) != "close" {
		t.Errorf("nobody sued: %+v", a.Tasks)
	}
	free := func(e *Estate) { open(e); e.Administration = "independent" }
	if a = look(dead(free), "2026-08-30", seen, claimed); a.Stage != "wait" || codes(a) != "chase" {
		t.Errorf("an independent executor may be silent: %+v", a)
	}
	if a = look(dead(free), "2029-01-10", seen, claimed); get(a, "lawyer").By != "2029-06-01" || !get(a, "lawyer").Hard {
		t.Errorf("the four years run on: %+v", a.Tasks)
	}
	allowed := Event{Kind: "allowed", On: "2026-05-20", Cents: 60_000}
	paid := Event{Kind: "paid", On: "2026-07-01", Cents: 45_001}
	a = look(dead(free), "2026-07-02", seen, claimed, allowed, paid)
	if a.Stage != "allowed" || a.Bills[0].Paid != 40_000 || a.Bills[1].Paid != 5_001 {
		t.Errorf("the last illness is paid first: %+v", a)
	}
	a = look(dead(free), "2027-01-02", seen, claimed, allowed, paid, Event{Kind: "close", On: "2027-01-01", Why: "paid"})
	if a.Stage != "closed" || a.WriteOff != 14_999 || a.Bills[1].May != "never" || len(a.Tasks) > 0 {
		t.Errorf("closed: %+v", a)
	}
	for f, want := range map[string]string{"small": "lawyer", "muniment": "lawyer", "closed": "lawyer"} {
		if a = look(dead(func(e *Estate) { e.Found = f }), "2026-04-10", seen); codes(a) != want || a.Bills[0].May != "no" {
			t.Errorf("%s: %+v", f, a)
		}
	}
	if a = look(dead(func(e *Estate) { e.State = "la" }), "2026-04-10"); codes(a) != "other_state" {
		t.Errorf("Louisiana: %+v", a)
	}
}

func TestOldDeathsAskOnce(t *testing.T) {
	m := dead(func(e *Estate) { e.DiedOn = "2024-01-10" })
	m.BeganOn = "2026-03-02"
	ds := []Debt{debt("T1", "2024-01-09", 40_000)}
	a := Look(m, agency, ds, nil, "2026-03-02")
	if codes(a) != "look" || a.By != "2026-03-09" {
		t.Fatalf("an old death: %+v", a.Tasks)
	}
	a = Look(m, agency, ds, []Event{{Kind: "looked", On: "2026-03-05"}}, "2026-03-05")
	if a.By != "2027-01-08" { // 1095 days, a Saturday
		t.Errorf("after the first look: %+v", a.Tasks)
	}
	little := []Debt{debt("T1", "2024-01-09", 9_000)}
	if a = Look(m, agency, little, []Event{{Kind: "looked", On: "2026-03-05"}}, "2026-03-05"); codes(a) != "close" {
		t.Errorf("little money: %+v", a.Tasks)
	}
}

func TestLastDayInCourt(t *testing.T) {
	for _, x := range []struct {
		what   string
		change func(*Bankruptcy)
		gov    bool
		want   string
	}{
		{"chapter 13", nil, false, "2026-05-11"},
		{"chapter 7", func(b *Bankruptcy) { b.Chapter = 7 }, false, "2026-05-11"},
		{"others forced it", func(b *Bankruptcy) { b.Chapter, b.Involuntary = 7, true }, false, "2026-05-31"},
		{"an agency of a county", nil, true, "2026-08-29"},
		{"7 became 13", func(b *Bankruptcy) { b.ConvertedOn = "2026-06-01" }, false, "2026-08-10"},
		{"the notice prints another day", func(b *Bankruptcy) { b.BarOn = "2026-09-09" }, false, "2026-09-09"},
		{"chapter 11", func(b *Bankruptcy) { b.Chapter = 11 }, false, ""},
		{"money was found later", func(b *Bankruptcy) { b.Chapter, b.Assets = 7, "yes" }, false, ""},
	} {
		if got, _ := broke(x.change).Bankruptcy.LastClaim(x.gov); got != x.want {
			t.Errorf("%s: %s, want %s", x.what, got, x.want)
		}
	}
}

func TestBankruptcy(t *testing.T) {
	ds := []Debt{debt("OLD", "2026-01-10", 40_000), debt("NEW", "2026-04-10", 20_000)}
	look := func(m *Matter, today string, es ...Event) Answer {
		if err := m.Check(); err != nil {
			t.Fatal(err)
		}
		return Look(m, agency, ds, es, today)
	}
	a := look(broke(nil), "2026-04-12")
	if a.Stage != "claim" || a.Owed != 40_000 || a.Bills[0].May != "no" || a.Bills[1].May != "ask" || a.By != "2026-05-11" || !a.Tasks[0].Hard {
		t.Fatalf("chapter 13: %+v", a)
	}
	seven := func(b *Bankruptcy) { b.Chapter = 7 }
	if a = look(broke(seven), "2026-04-12"); a.Bills[1].May != "yes" || codes(a) != "find_out claim" {
		t.Errorf("chapter 7: %+v", a)
	}
	none := func(b *Bankruptcy) { b.Chapter, b.Assets = 7, "none" }
	if a = look(broke(none), "2026-04-12"); a.Stage != "nothing" || len(a.Tasks) > 0 || a.Bills[0].May != "no" {
		t.Errorf("nothing to share out: %+v", a)
	}
	if a = look(broke(none), "2026-08-25"); codes(a) != "look_case" {
		t.Errorf("half a year later: %+v", a)
	}
	// Only the day is known: older debts rest, newer ones wait for a lawyer or the facts.
	little := func(b *Bankruptcy) { b.Chapter, b.CaseNumber = 0, "" }
	if a = look(broke(little), "2026-03-12"); a.Bills[0].May != "no" || a.Bills[1].May != "ask" || codes(a) != "find_out claim" {
		t.Errorf("nobody knows the chapter: %+v", a)
	}
	// From 13 to 7: what came in between counts as old.
	turned := func(b *Bankruptcy) { b.Chapter, b.ConvertedOn = 7, "2026-05-01" }
	if a = look(broke(turned), "2026-05-02"); a.Bills[1].May != "no" || a.Owed != 60_000 {
		t.Errorf("turned into chapter 7: %+v", a.Bills)
	}
	done := func(b *Bankruptcy) { none(b); b.DischargedOn = "2026-06-20" }
	if a = look(broke(done), "2026-06-21"); a.Bills[0].May != "never" || a.Bills[1].May != "yes" || codes(a) != "close" {
		t.Errorf("discharged: %+v", a)
	}
	a = look(broke(done), "2026-06-22", Event{Kind: "close", On: "2026-06-22", Why: "discharged"})
	if a.WriteOff != 40_000 || a.Bills[1].May != "yes" {
		t.Errorf("closed after a discharge: %+v", a)
	}
	gone := func(b *Bankruptcy) { b.DismissedOn = "2026-06-20" }
	if a = look(broke(gone), "2026-06-21"); a.Bills[0].May != "yes" {
		t.Errorf("dismissed: %+v", a)
	}
	if a = look(broke(gone), "2026-06-22", Event{Kind: "close", On: "2026-06-22", Why: "dismissed"}); a.WriteOff != 0 || a.Bills[0].May != "yes" {
		t.Errorf("closed after a dismissal: %+v", a)
	}
	if a = look(broke(func(b *Bankruptcy) { b.LearnedOn = "2026-05-20" }), "2026-05-21"); codes(a) != "lawyer" {
		t.Errorf("heard too late: %+v", a.Tasks)
	}
	if a = look(broke(nil), "2026-05-12"); codes(a) != "" || a.Stage != "nothing" || a.Bills[0].May != "no" {
		t.Errorf("our own fault: %+v", a.Tasks)
	}
	// A bankruptcy filed in the morning and a trip that night: the careful side.
	if !broke(nil).Bankruptcy.before("2026-03-02") {
		t.Error("the day of the filing")
	}
}

// Whatever comes, the parts add up to what was paid, and no debt gets more than it is.
func TestShares(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		var ds []Debt
		var sum int64
		for i := range 1 + r.IntN(6) {
			d := debt(fmt.Sprint("T", i), Add("2026-03-10", -r.IntN(200)), r.Int64N(90_000))
			ds = append(ds, d)
			sum += d.BalanceCents
		}
		came := r.Int64N(sum + 1000)
		es := []Event{{Kind: "claim", On: "2026-04-10", Cents: max(1, sum)}, {Kind: "paid", On: "2026-05-01", Cents: max(1, came)}}
		a := Look(dead(func(e *Estate) { e.Found = "open" }), agency, ds, es, "2026-05-02")
		var got, ill int64
		full := true
		for i, b := range a.Bills {
			got += b.Paid
			if b.Paid < 0 || b.Paid > ds[i].BalanceCents {
				t.Fatalf("%d of %d", b.Paid, ds[i].BalanceCents)
			}
			if b.Class == "last_illness" {
				full = full && b.Paid == ds[i].BalanceCents
			} else {
				ill += b.Paid
			}
		}
		if got != min(max(1, came), sum) || ill > 0 && !full {
			t.Fatalf("%d came, %d shared: %+v", came, got, a.Bills)
		}
	}
}

// An office that does every task on the last day the program names, and never before,
// loses no claim. The courts here count days on their own.
func TestAlwaysOnTheLastDay(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	days := func(a, b string) int {
		x, _ := time.Parse(Day, a)
		y, _ := time.Parse(Day, b)
		return int(y.Sub(x).Hours()) / 24
	}
	filed, silent := 0, 0
	for i := range 3000 {
		died := Add("2025-01-01", r.IntN(400))
		opened, notice := Add(died, 20+r.IntN(500)), ""
		if r.IntN(2) == 0 {
			notice = Add(opened, r.IntN(120))
		}
		dependent := r.IntN(3) == 0
		m := dead(func(e *Estate) { e.DiedOn = died })
		m.BeganOn = Add(died, r.IntN(60))
		ds := []Debt{debt("T1", Add(died, -r.IntN(500)), 50_000)}
		if i%3 == 0 { // a bankruptcy
			m = broke(func(b *Bankruptcy) {
				b.Chapter, b.FiledOn = []int{7, 13, 12}[r.IntN(3)], died
				b.LearnedOn = Add(died, r.IntN(45))
			})
			m.BeganOn = m.Bankruptcy.LearnedOn
			ds[0].Day = Add(died, -1-r.IntN(500))
		}
		var es []Event
		for today := m.BeganOn; today < Add(died, 1700); today = Add(today, 1) {
			if e := m.Estate; e != nil && notice != "" && today == notice {
				e.Found, e.NoticeOn, e.Representative, e.RepAddress = "open", notice, "R", "A"
				if dependent {
					e.Administration = "dependent"
				} else {
					e.Administration = "independent"
				}
				es = append(es, Event{Kind: "looked", On: today})
			}
			a := Look(m, agency, ds, es, today)
			if len(a.Tasks) == 0 || a.Tasks[0].By > today {
				continue
			}
			k := a.Tasks[0]
			if k.By < today && k.Code != "close" {
				t.Fatalf("%s: a new task was late from its first day: %+v %+v", today, k, m)
			}
			switch k.Code {
			case "look":
				es = append(es, Event{Kind: "looked", On: today})
				if today >= opened {
					e := m.Estate
					e.Found, e.Administration, e.Representative, e.RepAddress = "open", "independent", "R", "A"
					if dependent {
						e.Administration = "dependent"
					}
				}
				continue
			case "find_out":
				m.Bankruptcy.Assets = "yes"
				m.Bankruptcy.BarOn = Add(m.Bankruptcy.FiledOn, 70)
				continue
			case "claim":
				filed++
				if m.Estate != nil && m.Estate.NoticeOn != "" && days(m.Estate.NoticeOn, today) >= 121 {
					t.Fatalf("barred: notice %s, claim %s", m.Estate.NoticeOn, today)
				}
				if m.Bankruptcy != nil && days(m.Bankruptcy.FiledOn, today) > 70 {
					t.Fatalf("late in court: %s, claim %s", m.Bankruptcy.FiledOn, today)
				}
				if m.Estate != nil && dependent { // the administrator stays silent; the lawyer sues on the last day
					es = append(es, Event{Kind: "claim", On: today, Cents: 50_000})
					for d := today; ; d = Add(d, 1) {
						b := Look(m, agency, ds, es, d)
						if len(b.Tasks) > 0 && b.Tasks[0].By <= d {
							if b.Tasks[0].Code != "lawyer" || days(today, d) > 120 {
								t.Fatalf("claim %s, on %s: %+v", today, d, b.Tasks)
							}
							silent++
							break
						}
					}
				}
			case "close":
				if r := m.Estate; r != nil && days(died, today) < 1400 {
					t.Fatalf("given up %d days after the death: %+v", days(died, today), a)
				}
			}
			break
		}
	}
	if filed < 2500 || silent < 300 {
		t.Errorf("only %d claims were filed, %d met silence", filed, silent)
	}
}

func TestPapers(t *testing.T) {
	ds := []Debt{debt("T1", "2026-03-09", 40_000), debt("T2", "2024-06-01", 20_000), debt("T3", "2026-03-20", 5_000)}
	m := dead(func(e *Estate) { e.Found, e.Representative = "open", "Dale Quintero" })
	a := Look(m, agency, ds, nil, "2026-04-10")
	s := ClaimEstate(m, agency, ds, a.Bills)
	for _, w := range []string{"We claim $650.00", "class 1, up to $15,000):\n  Trip T1", "legal offsets, payments and\ncredits known to me have been allowed", "diligent inquiry", "[ADDRESS]"} {
		if !strings.Contains(s, w) {
			t.Errorf("the claim lacks %q:\n%s", w, s)
		}
	}
	c := ClaimCourt(broke(nil), agency, ds)
	if !strings.Contains(c, "Amount: $200.00") && !strings.Contains(c, "T2, 2024-06-01: $200.00") || strings.Contains(c, "T3") || strings.Contains(c, "T1,") {
		t.Errorf("only debts older than the case: %s", c)
	}
	w := WhoSpeaks(m, agency)
	for _, bad := range []string{"$", "ambulance", " owe", "debt", "claim"} {
		if strings.Contains(strings.ToLower(w), bad) {
			t.Errorf("the letter to the family says %q", bad)
		}
	}
}
