package desk

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/calls/books"
)

const today = "2026-12-31"

func somebody() *books.Person {
	return &books.Person{AgencyID: "BAY", Last: "Muñoz-Ortega", First: "José Luis", Born: "1968-11-30", Street: "803 E. Alder St.", City: "Pasadena", State: "TX", Zip: "77502-1234", Phones: []string{"7135550111"}, Members: []string{"GPH4471902"},
		Trips: []books.Trip{{TripID: "BAY-261201-00001", ClaimID: "LMABC", Day: "2026-12-01", Bill: &books.Bill{Code: "XU6LY2DM7C"}, Claims: []books.Sent{{FilingID: "LMF000001"}}}}}
}

func TestAnswersOfACaller(t *testing.T) {
	p := somebody()
	for _, x := range []struct {
		what, said string
		good       bool
	}{
		{"name", "jose munoz ortega", true}, {"name", "Muñoz-Ortega, José Luis", true}, {"name", "Mr. José L. Munoz Ortega Jr.", true}, {"name", "Jose Munos Ortega", true}, {"name", "Jose Ortega", false},
		{"name", "Luis Munoz Ortega", false}, {"name", "Maria Munoz Ortega", false}, {"name", "Munoz Ortega", false}, {"name", "", false},
		{"born", "11/30/1968", true}, {"born", "11-30-68", true}, {"born", "1968-11-30", true}, {"born", "11301968", true}, {"born", "November 30, 1968", true}, {"born", "nov 30 1968", true}, {"born", "11/3/1968", false}, {"born", "30/11/1968", false}, {"born", "", false},
		{"street", "803 East Alder Street", true}, {"street", "803 e alder", true}, {"street", "803 E Aldar St", true}, {"street", "80 E Alder", false}, {"street", "803 West Alder", false}, {"street", "803", false},
		{"zip", "77502", true}, {"zip", "77502-1234", true}, {"zip", "7750", false}, {"zip", "77503", false},
		{"phone", "(713) 555-0111", true}, {"phone", "1 713 555 0111", true}, {"phone", "0111", true}, {"phone", "111", false}, {"phone", "7135550112", false},
		{"member", "gph-447 1902", true}, {"member", "1902", true}, {"member", "902", false}, {"member", "GPH4471903", false},
		{"day", "12/1/2026", true}, {"day", "12/2/2026", false},
		{"number", "bay 261201 00001", true}, {"number", "xu6ly2dm7c", true}, {"number", "LMF000001", true}, {"number", "LMABC", false}, {"number", "00001", false},
		{"shoe", "42", false},
	} {
		if got := Hold(p, x.what, x.said, today); got != x.good {
			t.Errorf("%s %q: %v", x.what, x.said, got)
		}
	}
	if Hold(&books.Person{Last: "Cher"}, "name", "Cher", today) {
		t.Error("one word cannot prove a name")
	}
	if Hold(&books.Person{Members: []string{"0B34"}}, "member", "0B34", today) {
		t.Error("four signs are the end of a number, not a number")
	}
	if Hold(&books.Person{}, "born", "", today) || Hold(&books.Person{}, "zip", "", today) || Hold(&books.Person{Members: []string{""}}, "member", "", today) {
		t.Error("nothing matches nothing")
	}
}

func TestDates(t *testing.T) {
	for in, want := range map[string]string{"1/2/30": "1930-01-02", "1/2/26": "2026-01-02", "12/31/26": "2026-12-31", "1/1/27": "1927-01-01", "1/1/1899": "", "2/30/1950": "", "x": "", "5/6/2028": ""} {
		if got := Date(in, today); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestNear(t *testing.T) {
	for _, x := range []struct {
		a, b string
		want bool
	}{{"galindo", "galindo", true}, {"galindo", "gallindo", true}, {"galindo", "galndo", true}, {"galindo", "galimdo", true}, {"galindo", "gailndo", true}, {"galindo", "gallinda", false}, {"ana", "ann", false}, {"smith", "smyth", true}, {"smiht", "smith", true}, {"smith", "smithers", false}, {"smith", "mith", false}} {
		if near(x.a, x.b) != x.want || near(x.b, x.a) != x.want {
			t.Error(x)
		}
	}
}

func TestEnoughAnswers(t *testing.T) {
	f := func(s string) (out []Fact) {
		for _, w := range strings.Fields(s) {
			out = append(out, Fact{strings.TrimPrefix(w, "!"), w[0] != '!'})
		}
		return
	}
	for s, want := range map[string]bool{"": false, "name born": false, "name born zip": true, "name born zip phone": true, "name zip phone street": false, "born zip phone": false, "name name born": false, "name born zip !phone !day": true, "name born zip !phone !day !street": false, "name !born born !zip zip": true} {
		if Passed(f(s)) != want {
			t.Errorf("%q", s)
		}
	}
}

func TestWhoMayHearWhat(t *testing.T) {
	p := somebody()
	kid := *p
	kid.Born = "2010-01-01"
	adult := *p
	adult.Born = "2008-12-31" // eighteen today
	nearly := *p
	nearly.Born = "2009-01-01"
	noDay := *p
	noDay.Born = ""
	dead := *p
	dead.Died = true
	for _, x := range []struct {
		kind         string
		passed       bool
		proof        string
		p            *books.Person
		level, needs string
	}{
		{"patient", true, "", p, All, ""}, {"patient", false, "", p, Nothing, "check"}, {"patient", true, "", nil, Nothing, "check"}, {"patient", true, "", &dead, Nothing, ""},
		{"parent", true, "", &kid, All, ""}, {"parent", true, "", &nearly, All, ""}, {"parent", true, "", &adult, Nothing, "minor"}, {"parent", true, "", &noDay, Nothing, "minor"}, {"parent", false, "", &kid, Nothing, "check"},
		{"holder", true, "", p, Nothing, "paper"}, {"holder", true, " ", p, Nothing, "paper"}, {"holder", true, "In the file", p, All, ""}, {"holder", false, "In the file", p, Nothing, "check"},
		{"family", true, "", p, Nothing, "yes"}, {"family", true, "He said yes", p, Money, ""}, {"estate", true, "", &dead, Nothing, "paper"}, {"estate", true, "Court paper", &dead, Money, ""},
		{"insurer", true, "", p, Claims, ""}, {"insurer", false, "", p, Nothing, "check"}, {"provider", true, "", p, Claims, ""}, {"agency", true, "", p, All, ""},
		{"lawyer", true, "Everything", p, Nothing, ""}, {"officer", true, "Badge 7", p, Nothing, ""}, {"other", true, "x", p, Nothing, ""}, {"nobody", true, "x", p, Nothing, ""},
	} {
		m := Decide(x.kind, x.passed, x.proof, x.p, today)
		if m.Level != x.level || m.Needs != x.needs {
			t.Errorf("%s %v %q: %+v", x.kind, x.passed, x.proof, m)
		}
		if m.Level == Nothing && x.kind != "nobody" && m.Tell == "" {
			t.Errorf("%s: nobody is told what to do", x.kind)
		}
		if m.Level != Nothing && (m.Tell != "" || m.Rule == "") {
			t.Errorf("%s: %+v", x.kind, m)
		}
	}
	for _, k := range Kinds {
		if k.Rule == "" || k.Tell == "" || (k.Needs == "paper" || k.Needs == "yes") != (k.Asks != "" && k.Needs != "minor") {
			t.Errorf("%+v", k)
		}
	}
}

var bay = &books.Agency{AgencyID: "BAY", Name: "Bayline", Payers: []books.Payer{{ID: "MCR", Name: "Medicare"}, {ID: "SUP", Name: "Pelican"}}}

func ride() books.Trip {
	return books.Trip{TripID: "T1", Day: "2026-11-02", From: "Residence", To: "Mercy", Stage: "in_core", Lines: []books.Line{{Code: "A0429", Tenths: 10, Cents: 100000}, {Code: "A0425", Tenths: 47, Cents: 10340}, {Code: "X9", Tenths: 10, Cents: 1}},
		Money: books.Money{Charged: 110341, Open: 110341}, Claims: []books.Sent{}, Asks: []books.Ask{}}
}

func TestWhatIsSaid(t *testing.T) {
	p := somebody()
	tell := func(kind, level, lang string, f func(*books.Trip)) Told {
		x := ride()
		f(&x)
		return Tell(p, &x, bay, kind, level, lang, today)
	}
	has := func(what string, g Told, state string, words ...string) {
		t.Helper()
		all := g.Head + " " + strings.Join(g.Say, " ")
		if g.State != state {
			t.Errorf("%s: state %q, want %q", what, g.State, state)
		}
		for _, w := range words {
			if (w[0] == '!') == strings.Contains(all, strings.TrimPrefix(w, "!")) {
				t.Errorf("%s: %q in %s", what, w, all)
			}
		}
	}
	paid := func(x *books.Trip) {
		x.Claims = []books.Sent{{Payer: "Medicare", SentOn: "2026-11-03", Result: "paid", AnsweredOn: "2026-11-20"}}
		x.Moves = []books.Move{{Payer: "MCR", On: "2026-11-20", Cents: 40000, Coins: 10000}}
		x.Money = books.Money{Charged: 110341, Insurers: 40000, Contract: 60341, Open: 10000}
	}
	bill := func(x *books.Trip) {
		paid(x)
		x.Bill = &books.Bill{Status: "open", Open: 10000, Due: "2027-01-05", Sent: 1, Last: "2026-12-05", Code: "ABC"}
	}
	has("nothing sent", tell("patient", All, "en", func(*books.Trip) {}), "wait", "still preparing the claim for your insurance", "On November 2, 2026 an ambulance took you from home to Mercy.", "$1,103.41")
	has("waiting", tell("patient", All, "en", func(x *books.Trip) { x.Claims = []books.Sent{{Payer: "Medicare", SentOn: "2026-11-03"}} }), "wait", "waiting for Medicare")
	has("answered, no bill yet", tell("patient", All, "en", paid), "wait", "working out what is left")
	has("the second one", tell("patient", All, "en", func(x *books.Trip) {
		paid(x)
		x.Claims = append(x.Claims, books.Sent{Payer: "Pelican", SentOn: "2026-11-21"})
	}), "wait", "waiting for Pelican", "Medicare has answered")
	g := tell("patient", All, "en", bill)
	has("a bill", g, "pay", "You owe $100.00 for this ride. It is due on January 5, 2027.", "Medicare paid $400.00 on November 20, 2026.", "$100.00 is your share", "$603.41 came off", "!letters")
	if g.Owes != 10000 || g.Due != "2027-01-05" || !g.Code || len(g.Lines) != 3 || g.Lines[1].What != "4.7 miles with the patient on board" || g.Lines[2].What != "X9" || g.Rest != 0 {
		t.Errorf("%+v", g)
	}
	has("late", tell("patient", All, "en", func(x *books.Trip) { bill(x); x.Bill.Due = "2026-12-30"; x.Bill.Sent = 3 }), "pay", "It was due on December 30, 2026.", "We sent 3 letters about it, the last on December 5, 2026.")
	has("due today is not late", tell("patient", All, "en", func(x *books.Trip) { bill(x); x.Bill.Due = today }), "pay", "It is due on")
	g = tell("patient", All, "en", func(x *books.Trip) { bill(x); x.Money.Open, x.Money.Insurers = 15000, 35000 })
	has("some is still with the insurance", g, "pay", "You owe $100.00", "Another $50.00 is still between us and the insurance.")
	if g.Rest != 5000 {
		t.Error(g.Rest)
	}
	has("in parts", tell("patient", All, "en", func(x *books.Trip) { bill(x); x.Bill.PlanNext, x.Bill.PlanAmount = "2027-01-15", 2500 }), "plan", "The next part is $25.00, on January 15, 2027.")
	for _, r := range []string{"payer_pending", "insurance_added", "dispute", "help_request", "bankruptcy", "death", "needs_review", "bad_address", "card_photo", "something new"} {
		for _, lang := range []string{"en", "es"} {
			g := tell("patient", All, lang, func(x *books.Trip) { bill(x); x.Bill.Pauses = []books.Pause{{Reason: r}} })
			if g.State != "hold" || len(g.Say) == 0 || strings.Contains(g.Head, "$") {
				t.Error(r, lang, g.Head, g.Say)
			}
		}
	}
	has("paid", tell("patient", All, "en", func(x *books.Trip) {
		bill(x)
		x.Bill.Status, x.Money.Patient, x.Money.Open = "paid", 10000, 0
	}), "paid", "This bill is paid", "You have paid $100.00")
	has("nothing left", tell("patient", All, "en", func(x *books.Trip) { paid(x); x.Money.Contract, x.Money.Open = 70341, 0 }), "nothing", "You owe nothing")
	has("not billable", tell("patient", All, "en", func(x *books.Trip) { bill(x); x.Bill.Status = "not_billable" }), "nothing", "You owe nothing")
	has("collections", tell("patient", All, "en", func(x *books.Trip) {
		bill(x)
		x.Bill.Status, x.Bill.Open, x.Money.Collections, x.Money.Open = "collections", 0, 10000, 0
	}), "agency", "collection agency now, with $100.00 open")
	has("denied", tell("patient", All, "en", func(x *books.Trip) {
		x.Claims = []books.Sent{{Payer: "Medicare", SentOn: "2026-11-03", Result: "denied", AnsweredOn: "2026-11-20"}}
	}), "wait", "Medicare said no on November 20, 2026.")
	has("taken back, given back, forgiven, not covered", tell("patient", All, "en", func(x *books.Trip) {
		bill(x)
		x.Moves = append(x.Moves, books.Move{Payer: "MCR", On: "2026-12-01", Cents: -40000}, books.Move{Payer: "SUP", On: "2026-12-02", Cents: -500, GivenBack: true}, books.Move{Payer: "SUP", On: "2026-12-02", Cents: 700, NotCovered: 9900, Copay: 300, Deductible: 200})
		x.Money.WrittenOff = 1234
	}), "pay", "Medicare took back $400.00 on December 1, 2026.", "We gave $5.00 back to Pelican on December 2, 2026.", "$12.34 of the bill was forgiven.", "does not cover $99.00", "$3.00 is your copay", "$2.00 is your deductible")

	// The same twice is told once, a change of mind is told last.
	twice := func(second int64) Told {
		return tell("patient", All, "en", func(x *books.Trip) {
			bill(x)
			x.Moves = append(x.Moves, books.Move{Payer: "MCR", On: "2026-12-08", Cents: 40000, Coins: second}, books.Move{Payer: "MCR", On: "2026-12-09", Cents: -40000, GivenBack: true})
		})
	}
	if s := strings.Join(twice(10000).Say, " "); strings.Count(s, "is your share") != 1 || strings.Index(s, "is your share") > strings.Index(s, "December 8") {
		t.Error(s)
	}
	if s := strings.Join(twice(7000).Say, " "); strings.Contains(s, "$100.00 is your share") || !strings.Contains(s, "$70.00 is your share") {
		t.Error(s)
	}

	// Family hears the money, and neither the places nor the care. An insurer hears the claim, and nothing of the bill.
	g = tell("family", Money, "en", bill)
	has("family", g, "pay", "$100.00 is owed", "!Mercy", "!you", "the patient's share")
	if g.From+g.To != "" || g.Lines != nil || g.Claims != nil {
		t.Errorf("%+v", g)
	}
	g = tell("insurer", Claims, "en", func(x *books.Trip) { bill(x); x.Money.Patient = 5; x.Money.WrittenOff = 6 })
	has("insurer", g, "claim", "took the patient from home to Mercy", "!owe", "!share", "!came off")
	if g.Owes != 0 || g.Due != "" || g.Money != (books.Money{Charged: 110341, Insurers: 40000}) || len(g.Claims) != 1 || len(g.Lines) != 3 || g.Code {
		t.Errorf("%+v", g)
	}
	has("estate", tell("estate", Money, "en", bill), "pay", "Nobody in the family has to pay it from their own money")
	has("spanish", tell("patient", All, "es", bill), "pay", "Usted debe $100.00 por este viaje. Vence el 5 de enero de 2027.", "El 2 de noviembre de 2026 usted viajó en ambulancia de su casa a Mercy.", "Medicare pagó $400.00", "su parte del precio")
	g = tell("patient", All, "en", func(x *books.Trip) {
		x.Asks = []books.Ask{{Code: "insurance_unknown"}, {Code: "insurance_unknown"}, {Code: "claim_stopped"}}
	})
	if len(g.Ask) != 1 {
		t.Error(g.Ask)
	}
}

// Both languages have every sentence, with the same places to fill.
func TestTwoLanguages(t *testing.T) {
	marks := func(s string) (out []string) {
		for i := range len(s) {
			if s[i] == '%' {
				j := i + 1
				for j < len(s) && !strings.ContainsRune("sd", rune(s[j])) {
					j++
				}
				out = append(out, s[i:j+1])
			}
		}
		slices.Sort(out)
		return
	}
	pairs := map[string][2][2]string{"pay": {english.pay, spanish.pay}, "due": {english.due, spanish.due}, "late": {english.late, spanish.late}, "plan": {english.plan, spanish.plan}, "paid": {english.paid, spanish.paid}, "nothing": {english.nothing, spanish.nothing}, "agency": {english.agency, spanish.agency},
		"waitChart": {english.waitChart, spanish.waitChart}, "waitClaim": {english.waitClaim, spanish.waitClaim}, "settling": {english.settling, spanish.settling}, "second": {english.second, spanish.second}, "held": {english.held, spanish.held}, "ride": {english.ride, spanish.ride}, "charge": {english.charge, spanish.charge},
		"insurer": {english.insurer, spanish.insurer}, "back": {english.back, spanish.back}, "returned": {english.returned, spanish.returned}, "off": {english.off, spanish.off}, "deductible": {english.deductible, spanish.deductible}, "coins": {english.coins, spanish.coins}, "copay": {english.copay, spanish.copay},
		"notCovered": {english.notCovered, spanish.notCovered}, "rest": {english.rest, spanish.rest}, "forgiven": {english.forgiven, spanish.forgiven}, "already": {english.already, spanish.already}, "letters": {english.letters, spanish.letters}, "denied": {english.denied, spanish.denied}}
	for name, x := range pairs {
		want := marks(x[0][0])
		for _, l := range x {
			for _, s := range l {
				if s == "" || !slices.Equal(marks(s), want) {
					t.Errorf("%s: %q has %v, want %v", name, s, marks(s), want)
				}
			}
		}
	}
	for k := range english.holds {
		if spanish.holds[k][0] == "" || spanish.holds[k][1] == "" {
			t.Error(k)
		}
	}
	for k := range english.codes {
		if spanish.codes[k] == "" {
			t.Error(k)
		}
	}
	if len(english.months) != 12 || len(spanish.months) != 12 || len(english.holds) != len(spanish.holds) || len(english.codes) != len(spanish.codes) {
		t.Error("one language has more than the other")
	}
}

// Patient billing decides why a bill can rest. A reason that is new there needs its sentence here.
func TestEveryReasonToRest(t *testing.T) {
	b, err := os.ReadFile("../../patients/internal/bill/schema.sql")
	if err != nil {
		t.Skip("the patients folder is not here")
	}
	lists := regexp.MustCompile(`(?s)CHECK \(reason IN\s*\(([^)]*)\)`).FindAllStringSubmatch(string(b), -1)
	if len(lists) == 0 {
		t.Fatal("the reasons are written another way now")
	}
	for _, l := range lists {
		for _, r := range regexp.MustCompile(`'([a-z_]+)'`).FindAllStringSubmatch(l[1], -1) {
			if _, ok := english.holds[r[1]]; !ok {
				t.Errorf("a bill can rest because of %q, and nobody at the desk can say what that is", r[1])
			}
		}
	}
}

func refused(t *testing.T, what string, err error, code string) {
	t.Helper()
	r, _ := err.(Refusal)
	if r.Code != code {
		t.Errorf("%s: %v, want %q", what, err, code)
	}
}

func TestEndOfACall(t *testing.T) {
	c := Caller{Kind: "patient", Name: "Ana", Phone: "7135550111"}
	long := strings.Repeat("x", 4001)
	for _, x := range []struct {
		what string
		e    Ending
		out  bool
		code string
	}{
		{"good", Ending{Reasons: []string{"why"}, Outcome: "done"}, false, ""}, {"no outcome", Ending{Reasons: []string{"why"}}, false, "outcome"}, {"no reason", Ending{Outcome: "done"}, false, "reasons"}, {"odd reason", Ending{Reasons: []string{"x"}, Outcome: "done"}, false, "reasons"},
		{"machine, but they called", Ending{Outcome: "voicemail"}, false, "outcome"}, {"machine", Ending{Outcome: "voicemail"}, true, ""}, {"nobody", Ending{Outcome: "nobody"}, true, ""}, {"broke off", Ending{Outcome: "ended"}, false, ""},
		{"handed to nobody", Ending{Reasons: []string{"why"}, Outcome: "handed"}, false, "note"}, {"handed", Ending{Reasons: []string{"why"}, Outcome: "handed", Note: "To K. Pham"}, false, ""}, {"long", Ending{Note: long, Outcome: "done"}, false, "note"},
		{"back without a day", Ending{Reasons: []string{"why"}, Outcome: "back"}, false, "back"}, {"a day without back", Ending{Reasons: []string{"why"}, Outcome: "done", Back: &Back{On: today}}, false, "back"},
		{"back", Ending{Reasons: []string{"why"}, Outcome: "back", Back: &Back{On: today, Until: "15:30"}}, false, ""}, {"yesterday", Ending{Reasons: []string{"why"}, Outcome: "back", Back: &Back{On: "2026-12-30"}}, false, "on"}, {"far", Ending{Reasons: []string{"why"}, Outcome: "back", Back: &Back{On: "2027-04-01"}}, false, "on"},
		{"odd time", Ending{Reasons: []string{"why"}, Outcome: "back", Back: &Back{On: today, Until: "3pm"}}, false, "until"}, {"odd phone", Ending{Reasons: []string{"why"}, Outcome: "back", Back: &Back{On: today, Phone: "12"}}, false, "phone"},
	} {
		refused(t, x.what, x.e.Tidy(c, x.out, today), x.code)
		if x.what == "back" && (x.e.Back.Phone != "7135550111" || x.e.Back.Name != "Ana") {
			t.Error("the promise does not know whom to call:", x.e.Back)
		}
	}
	noPhone := Ending{Reasons: []string{"why"}, Outcome: "back", Back: &Back{On: today}}
	refused(t, "no number at all", noPhone.Tidy(Caller{Kind: "patient"}, false, today), "phone")

	for _, x := range []struct {
		c    Caller
		code string
	}{{Caller{Kind: "patient"}, ""}, {Caller{}, "kind"}, {Caller{Kind: "insurer"}, "firm"}, {Caller{Kind: "insurer", Firm: "GPH"}, "name"}, {Caller{Kind: "insurer", Firm: "GPH", Name: "Bo"}, ""}, {Caller{Kind: "patient", Phone: "555"}, "phone"}, {Caller{Kind: "patient", Phone: "+1 (713) 555-0111"}, ""}} {
		refused(t, fmt.Sprint(x.c), x.c.Tidy(), x.code)
	}
}

func TestLatePromise(t *testing.T) {
	z, _ := time.LoadLocation("America/Chicago")
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, z) }
	b, any := Back{On: today, Until: "15:30"}, Back{On: today}
	if b.Late(at(31, 15, 30)) || !b.Late(at(31, 15, 31)) || b.Late(at(30, 23, 0)) || any.Late(at(31, 16, 59)) || !any.Late(at(31, 17, 1)) {
		t.Error("a promise is late at the wrong time")
	}
	if s := LeaveWord("Ann", "Bayline", "7135550111"); strings.Contains(strings.ToLower(s), "bill") || !strings.Contains(s, "713-555-0111") {
		t.Error(s)
	}
}

func TestWhatInsurersSay(t *testing.T) {
	for _, x := range []struct {
		what  string
		s     Said
		code  string
		again string
		work  bool
	}{
		{"working", Said{Result: "working", On: "2027-01-10"}, "", "2027-01-13", false}, {"working, no day", Said{Result: "working"}, "", "2027-01-14", false}, {"working since yesterday", Said{Result: "working", On: "2026-12-30"}, "on", "", false}, {"working for a year", Said{Result: "working", On: "2027-12-30"}, "on", "", false},
		{"paid", Said{Result: "paid", On: "2026-12-20", Check: "EFT 1", Cents: 5}, "", "2027-01-07", true}, {"paid today", Said{Result: "paid", On: today, Check: "1"}, "", "2027-01-07", true}, {"paid tomorrow", Said{Result: "paid", On: "2027-01-01", Check: "1"}, "on", "", false}, {"paid without a day", Said{Result: "paid", Check: "1"}, "on", "", false}, {"paid without a check", Said{Result: "paid", On: today}, "check", "", false}, {"paid less than nothing", Said{Result: "paid", On: today, Check: "1", Cents: -1}, "cents", "", false},
		{"no", Said{Result: "denied", On: "2026-12-20", Text: "Late"}, "", "2027-01-30", true}, {"no, without why", Said{Result: "denied", On: "2026-12-20"}, "text", "", false}, {"no, without a day", Said{Result: "denied", Text: "x"}, "on", "", false},
		{"missing", Said{Result: "missing"}, "", "2027-01-30", true}, {"needs", Said{Result: "needs", Text: "The chart"}, "", "2027-01-30", true}, {"needs nothing", Said{Result: "needs"}, "text", "", false}, {"other", Said{Result: "other", Text: "x"}, "", "2027-01-30", false}, {"nothing", Said{}, "result", "", false}, {"odd day", Said{Result: "missing", On: "soon"}, "on", "", false}, {"long", Said{Result: "other", Text: strings.Repeat("x", 1001)}, "text", "", false},
	} {
		s := x.s
		err := s.Tidy(today)
		refused(t, x.what, err, x.code)
		if err == nil && (s.Again(today) != x.again || (s.Work() != "") != x.work) {
			t.Errorf("%s: again %s, work %q", x.what, s.Again(today), s.Work())
		}
	}
	d := Said{Result: "denied", On: today, Text: "x", Check: "1", Cents: 5}
	if d.Tidy(today); d.Check != "" || d.Cents != 0 {
		t.Error("a refusal keeps no money:", d)
	}
	for _, x := range []struct {
		t    Talk
		code string
	}{{Talk{}, "rep"}, {Talk{Rep: "Bo"}, "reference"}, {Talk{Rep: "Bo", None: true}, ""}, {Talk{Rep: "Bo", Ref: "1", Hold: 601}, "hold"}, {Talk{Rep: "Bo", Ref: "1"}, ""}} {
		refused(t, fmt.Sprint(x.t), x.t.Tidy(), x.code)
	}
	at := time.Date(2026, 12, 31, 10, 2, 0, 0, time.UTC)
	for _, x := range []struct {
		s    Said
		t    Talk
		want string
	}{
		{Said{FilingID: "C1", Result: "working", On: "2027-01-10"}, Talk{Rep: "Dana", Ref: "77"}, "On December 31, 2026 at 10:02 AM, Dana of Gulf (800-555-0104) told Ann by phone that claim C1 is still being worked on, with an answer expected by January 10, 2027. Reference number of the call: 77."},
		{Said{FilingID: "C1", Result: "paid", On: "2026-12-20", Cents: 123456, Check: "EFT 9", Number: "G-1"}, Talk{Rep: "Dana", None: true}, "On December 31, 2026 at 10:02 AM, Dana of Gulf (800-555-0104) told Ann by phone that claim C1 was paid on December 20, 2026 with $1,234.56, check or transfer EFT 9. Their claim number is G-1. They gave no reference number."},
		{Said{FilingID: "C1", Result: "denied", On: "2026-12-20", Text: "Not covered."}, Talk{Rep: "Dana", Ref: "77"}, "On December 31, 2026 at 10:02 AM, Dana of Gulf (800-555-0104) told Ann by phone that claim C1 was denied on December 20, 2026: Not covered. Reference number of the call: 77."},
		{Said{FilingID: "C1", Result: "missing"}, Talk{Rep: "Dana", Ref: "77"}, "On December 31, 2026 at 10:02 AM, Dana of Gulf (800-555-0104) told Ann by phone that claim C1 is not on file. Reference number of the call: 77."},
		{Said{FilingID: "C1", Result: "needs", Text: "The chart"}, Talk{Rep: "Dana", Ref: "77"}, "On December 31, 2026 at 10:02 AM, Dana of Gulf (800-555-0104) told Ann by phone that claim C1 needs this: The chart. Reference number of the call: 77."},
		{Said{FilingID: "C1", Result: "other", Text: "Ask again"}, Talk{Rep: "Dana", Ref: "77"}, "On December 31, 2026 at 10:02 AM, Dana of Gulf (800-555-0104) told Ann by phone that claim C1 stands like this: Ask again. Reference number of the call: 77."},
	} {
		if got := Sentence(at, "Ann", "Gulf", "8005550104", x.t, x.s); got != x.want {
			t.Errorf("got  %s\nwant %s", got, x.want)
		}
	}
	n := ByPhone(today, Talk{Rep: "Maximiliana Featherstonehaugh"}, Said{Result: "denied", Text: "The service  is not covered by this plan"})
	if n == nil || len(n.Spoke) > 25 || len(n.Reason) > 30 || n.On != today || ByPhone(today, Talk{}, Said{Result: "paid"}) != nil {
		t.Error(n)
	}
}

func TestWhichInsurer(t *testing.T) {
	for _, x := range []struct {
		said, name string
		want       bool
	}{{"Medicare", "Medicare Part B", true}, {"medicaid of texas", "Texas Medicaid", true}, {"Gulf Prairie", "Gulf Prairie Health", true}, {"Golf Prairie", "Gulf Prairie Health", true}, {"Harbor Union", "Gulf Prairie Health", false}, {"Sunny Health Plan", "Gulf Prairie Health", false},
		{"Live Oak", "Live Oak Advantage", true}, {"Medicare Advantage", "Live Oak Advantage", false}, {"National Health Plan", "National Health Plan", true}, {"National Health", "National Health Plan", false}, {"", "Medicare Part B", false}, {"", "Health Plan", false}} {
		if SameFirm(x.said, x.name) != x.want {
			t.Error(x)
		}
	}
	r := ride()
	r.Order = []string{"MCR", "SUP", "GONE"}
	if mine, _ := Billed("Pelican", &r, bay); !mine {
		t.Error("the next one in line may hear of it")
	}
	if mine, others := Billed("Harbor", &r, bay); mine || !slices.Equal(others, []string{"Medicare", "Pelican"}) {
		t.Error(mine, others)
	}
}

func TestOrder(t *testing.T) {
	list := []books.Quiet{{FilingID: "old", Cents: 5, SentOn: "2026-01-01"}, {FilingID: "rich", Cents: 900, SentOn: "2026-10-01"}, {FilingID: "soon", Cents: 1, FileBy: "2027-02-14"}, {FilingID: "later", Cents: 5, SentOn: "2026-02-01", FileBy: "2027-02-15"}}
	Order(list, today)
	got := ""
	for _, q := range list {
		got += q.FilingID + " "
	}
	if got != "soon rich old later " {
		t.Error(got)
	}
	if Dollars(-123456789) != "-$1,234,567.89" || Dollars(5) != "$0.05" || Dollars(100000) != "$1,000.00" {
		t.Error("money is written wrong")
	}
}
