package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/accidents/internal/pays"
	"loadedmile/accidents/internal/scratch"
)

type bench struct {
	*testing.T
	ctx              context.Context
	s                *Service
	mu               sync.Mutex
	now              time.Time
	one, two, biller *Who
	n                int
}

func (b *bench) at(s string) {
	b.Helper()
	loc, _ := time.LoadLocation("America/Chicago")
	n, err := time.ParseInLocation("2006-01-02 15:04", s+" 09:00", loc)
	b.ok(err)
	b.mu.Lock()
	b.now = n
	b.mu.Unlock()
}

func (b *bench) ok(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func (b *bench) no(err error, code string) {
	b.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Code != code {
		b.Fatalf("got %v, wanted the refusal %q", err, code)
	}
}

func start(t *testing.T) *bench {
	b := &bench{T: t, ctx: context.Background()}
	dsn := scratch.DB(t)
	for range 2 {
		b.ok(Migrate(b.ctx, dsn))
	}
	b.at("2026-03-12")
	var err error
	b.s, err = Open(b.ctx, dsn, func() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.now })
	b.ok(err)
	t.Cleanup(b.s.DB.Close)
	for _, id := range []string{"AAA", "BBB", "FRM"} {
		b.ok(b.s.AddAgency(b.ctx, Agency{ID: id, Name: id + " EMS", Address: "1 Station Rd, Tyler, TX 75701", LienOnForm: id == "FRM"}))
	}
	all := map[string][]string{"*": {Look, Work, Approve}}
	b.one, b.two = &Who{"u1", "One", all}, &Who{"u2", "Two", all}
	b.biller = &Who{"u3", "Bill", map[string][]string{"AAA": {Look, Work}}}
	return b
}

func (b *bench) take(agency string, trips ...Trip) *Taken {
	b.Helper()
	b.n++
	r, err := b.s.Take(b.ctx, &Feed{MessageID: fmt.Sprintf("m%d", b.n), AgencyID: agency, Trips: trips})
	b.ok(err)
	return r
}

// crash is a trip after a car crash that somebody else caused.
func crash(id, patient, health string) Trip {
	return Trip{TripID: id, Version: 1, PatientID: patient, Patient: "Pat " + patient, Address: "5 Elm St, Tyler, TX 75701", BirthDate: "1980-05-05",
		Clues:    pays.Clues{Codes: []string{"S06.0X1A", "V43.52XA"}, Call: "traffic_accident"},
		Accident: pays.Accident{AtWork: "no", Auto: pays.Cover{Has: "no"}, Fault: "other", OtherName: "Dana Driver", Liable: pays.Cover{Has: "yes", Name: "Other Auto", Claim: "C-1", Address: "PO Box 1, Austin, TX"}},
		Bill:     pays.Trip{ServiceDate: "2026-03-10", ServiceTime: "14:00", State: "TX", County: "Smith", ChargeCents: 180000, OpenCents: 180000, Health: pays.Health{Kind: health, Name: "Own"}}}
}

func (b *bench) cas(agency, trip string) *CaseView {
	b.Helper()
	cid, err := b.s.CaseOf(b.ctx, b.one, agency, trip)
	b.ok(err)
	v, err := b.s.Case(b.ctx, b.one, agency, cid)
	b.ok(err)
	return v
}

func (b *bench) events(agency, typ string) []map[string]any {
	b.Helper()
	l, err := b.s.Events(b.ctx, agency, 1000)
	b.ok(err)
	out := []map[string]any{}
	for _, e := range l {
		if e.Type == typ {
			m := map[string]any{}
			b.ok(json.Unmarshal(e.Body, &m))
			m["event_id"] = e.EventID
			out = append(out, m)
		}
	}
	return out
}

func say(field string, v any) Answer {
	return Answer{Field: field, Value: mustJSON(v), Why: "They told us by phone"}
}

func TestLienLife(t *testing.T) {
	b := start(t)
	x := crash("t1", "p1", "none")
	x.Address = ""
	b.take("AAA", x)
	v := b.cas("AAA", "t1")
	if v.State != "liability" || len(v.Liens) != 1 || !v.Now.View.Allowed || v.Now.View.Cents != 100000 {
		t.Fatalf("%+.900v", v)
	}
	lien := v.Liens[0].ID
	b.no(b.s.SignLien(b.ctx, b.one, "AAA", lien), "notice_incomplete")
	x.Address, x.Version = "5 Elm St, Tyler, TX 75701", 2
	b.take("AAA", x)
	b.no(b.s.SignLien(b.ctx, b.biller, "AAA", lien), "not_allowed")
	b.no(b.s.SignLien(b.ctx, b.biller, "BBB", lien), "not_found")
	b.no(b.s.SignLien(b.ctx, b.one, "BBB", lien), "not_found")
	b.no(b.s.RecordLien(b.ctx, b.biller, "AAA", lien, "2026-03-12", "I-1", "2026-03-12"), "not_signed")
	b.ok(b.s.SignLien(b.ctx, b.one, "AAA", lien))
	b.no(b.s.SignLien(b.ctx, b.two, "AAA", lien), "signed_already")
	// The signed words stay, whatever the feed says later.
	x.Patient, x.Version = "Changed Name", 3
	b.take("AAA", x)
	b.at("2026-03-20")
	b.no(b.s.RecordLien(b.ctx, b.biller, "AAA", lien, "2026-03-11", "I-1", "2026-03-20"), "bad_record")
	b.no(b.s.RecordLien(b.ctx, b.biller, "AAA", lien, "2026-03-18", "I-1", "2026-03-21"), "bad_record")
	b.ok(b.s.RecordLien(b.ctx, b.biller, "AAA", lien, "2026-03-18", "2026-00123", "2026-03-20"))
	p, err := b.s.LienPaper(b.ctx, b.one, "AAA", lien)
	b.ok(err)
	if p.Notice.Patient != "Pat p1" || p.Notice.Liable != "Dana Driver" || p.PatientBy() != "2026-03-27" {
		t.Fatalf("%+.900v by %s", p, p.PatientBy())
	}
	h, err := b.s.Home(b.ctx, b.one, "AAA")
	b.ok(err)
	if len(h.Tell) != 1 || h.Tell[0].By != "2026-03-27" || h.Standing != 1 {
		t.Fatalf("%+.900v", h.Tell)
	}
	l := b.events("AAA", "letter")
	if len(l) != 1 || l[0]["kind"] != "lien_patient" || l[0]["body"].(map[string]any)["mail_by"] != "2026-03-27" {
		t.Fatalf("%v", l)
	}
	if _, err := b.s.Take(b.ctx, &Feed{MessageID: "mail1", AgencyID: "AAA", Mailed: []Mail{{LetterID: l[0]["letter_id"].(string), On: "2026-03-23"}}}); err != nil {
		t.Fatal(err)
	}
	if v = b.cas("AAA", "t1"); v.Liens[0].PatientTold != "2026-03-23" {
		t.Fatalf("%+.900v", v.Liens[0])
	}
	b.no(b.s.DropLien(b.ctx, b.biller, "AAA", lien, "We changed our mind"), "lien_filed")
	b.no(b.s.EndLien(b.ctx, b.one, "AAA", lien, ""), "no_reason")
	// The other side pays in full, so the lien has to end.
	x.Bill.Bills = []pays.Bill{{Kind: "liability", Status: "paid", On: "2026-03-15", Answered: "2026-04-10", PaidCents: 180000}}
	x.Bill.OpenCents, x.Version = 0, 4
	b.at("2026-04-10")
	b.take("AAA", x)
	h, err = b.s.Home(b.ctx, b.one, "AAA")
	b.ok(err)
	if len(h.End) != 1 || h.End[0].Why != "Nothing is owed any more." {
		t.Fatalf("%+.900v", h.End)
	}
	b.no(b.s.LienEnded(b.ctx, b.biller, "AAA", lien, "2026-04-10"), "bad_date")
	b.ok(b.s.EndLien(b.ctx, b.two, "AAA", lien, ""))
	b.at("2026-04-14")
	b.ok(b.s.LienEnded(b.ctx, b.biller, "AAA", lien, "2026-04-13"))
	b.no(b.s.EndLien(b.ctx, b.two, "AAA", lien, ""), "lien_closed")
	if v = b.cas("AAA", "t1"); v.State != "done" || v.Liens[0].EndedOn != "2026-04-13" || len(v.Liens) != 1 {
		t.Fatalf("%+.900v", v)
	}
	// Nobody can rewrite it, not even with SQL.
	for _, q := range []string{"UPDATE liens SET notice='{}'", "UPDATE liens SET ended_on=NULL", "DELETE FROM letters", "UPDATE log SET who='x'"} {
		if err := b.s.In(b.ctx, "AAA", func(t *Tx) error { return t.exec(q) }); err == nil {
			t.Errorf("%s went through", q)
		}
	}
}

func TestLienOnForm(t *testing.T) {
	b := start(t)
	x := crash("t1", "p1", "none")
	x.SignedForm = true
	b.take("FRM", x)
	id := b.cas("FRM", "t1").Liens[0].ID
	b.ok(b.s.SignLien(b.ctx, b.one, "FRM", id))
	b.ok(b.s.RecordLien(b.ctx, b.one, "FRM", id, "2026-03-12", "77", "2026-03-12"))
	if l := b.cas("FRM", "t1").Liens[0]; l.ToldHow != "signed form" || len(b.events("FRM", "letter")) != 0 {
		t.Fatalf("%+.900v", l)
	}
}

func TestMedicareChoice(t *testing.T) {
	b := start(t)
	x := crash("t1", "p1", "medicare")
	b.take("AAA", x)
	id := b.cas("AAA", "t1").Liens[0].ID
	b.ok(b.s.SignLien(b.ctx, b.one, "AAA", id))
	b.ok(b.s.RecordLien(b.ctx, b.one, "AAA", id, "2026-03-12", "77", "2026-03-12"))
	b.no(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t1", say("choice", "medicare")), "not_yet")
	b.at("2026-07-08")
	if n := b.today("AAA"); n != 1 {
		t.Fatalf("looked at %d", n)
	}
	if v := b.cas("AAA", "t1"); v.State != "liability" {
		t.Fatal(v.State)
	}
	b.at("2026-07-09")
	b.today("AAA")
	if b.today("AAA") != 0 {
		t.Fatal("looked twice on one day")
	}
	if v := b.cas("AAA", "t1"); v.State != "choice" {
		t.Fatal(v.State)
	}
	b.ok(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t1", say("choice", "medicare")))
	v := b.cas("AAA", "t1")
	if v.State != "health" || len(v.Trips[0].Plan.Next) != 0 || v.Now.EndWhy == "" {
		t.Fatalf("Medicare is billed while the lien stands: %+v", v.Trips[0].Plan)
	}
	b.ok(b.s.EndLien(b.ctx, b.one, "AAA", id, ""))
	b.ok(b.s.LienEnded(b.ctx, b.one, "AAA", id, "2026-07-09"))
	if v = b.cas("AAA", "t1"); len(v.Trips[0].Plan.Next) != 1 || v.Trips[0].Plan.Next[0].Kind != "health" || len(v.Liens) != 1 {
		t.Fatalf("%+.900v %+v", v.Trips[0].Plan, v.Liens)
	}
	last := b.events("AAA", "who_pays")
	if e := last[len(last)-1]; e["state"] != "health" || len(e["next"].([]any)) != 1 {
		t.Fatalf("%v", e)
	}
}

func (b *bench) today(agency string) int {
	b.Helper()
	n, failed, err := b.s.Today(b.ctx, agency)
	b.ok(err)
	if failed > 0 {
		b.Fatal(failed, "failed")
	}
	return n
}

func TestLetters(t *testing.T) {
	b := start(t)
	x := crash("t1", "p1", "none")
	x.Accident = pays.Accident{}
	b.take("AAA", x)
	v := b.cas("AAA", "t1")
	if v.State != "ask" || v.AskedOn != "2026-03-12" || v.WaitUntil != "2026-04-26" {
		t.Fatalf("%+.900v", v)
	}
	days := map[string]int{"2026-03-12": 1, "2026-03-25": 1, "2026-03-26": 2, "2026-04-10": 2, "2026-04-11": 3, "2026-04-26": 3}
	for _, d := range []string{"2026-03-12", "2026-03-25", "2026-03-26", "2026-04-10", "2026-04-11", "2026-04-26"} {
		b.at(d)
		b.today("AAA")
		if l := b.events("AAA", "letter"); len(l) != days[d] {
			t.Fatalf("%s: %d letters", d, len(l))
		}
	}
	raw := string(mustJSON(b.events("AAA", "letter")))
	for _, s := range []string{"S06", "V43", "head", "injur"} { // what is wrong with the patient is nobody's business
		if strings.Contains(raw, s) {
			t.Errorf("a letter says %q: %s", s, raw)
		}
	}
	b.at("2026-04-27")
	b.today("AAA")
	if v = b.cas("AAA", "t1"); v.State == "ask" {
		t.Fatal("waits without end")
	}
	// A lawyer gets the letters once there is one, and is asked how it stands every 60 days.
	b.ok(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t1", say("at_work", "no"), say("auto", pays.Cover{Has: "no"}), say("fault", "other"), say("attorney", pays.Cover{Has: "yes", Name: "L. Stone", Address: "9 Court Sq, Tyler, TX"})))
	x.Version, x.Bill.Bills = 2, []pays.Bill{{Kind: "liability", Status: "sent", On: "2026-04-28"}}
	b.at("2026-04-28")
	b.take("AAA", x)
	b.at("2026-06-27")
	b.today("AAA")
	l := b.events("AAA", "letter")
	if n := l[len(l)-1]; n["kind"] != "status" || n["to_name"] != "L. Stone" || len(l) != 4 {
		t.Fatalf("%v", n)
	}
	// A new question in August gets its own letters and its own 45 days.
	b.at("2026-08-10")
	b.ok(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t1", say("at_work", "yes")))
	if v = b.cas("AAA", "t1"); v.State != "ask" || v.AskedOn != "2026-08-10" || v.WaitUntil != "2026-09-24" || len(b.events("AAA", "letter")) != 5 {
		t.Fatalf("%s since %s until %s, %d letters", v.State, v.AskedOn, v.WaitUntil, len(b.events("AAA", "letter")))
	}
	// No letter about something the patient did, not even with an old address.
	y := crash("t2", "p2", "none")
	y.Clues, y.Accident = pays.Clues{Codes: []string{"T39.1X2A"}, Call: "injury"}, pays.Accident{}
	b.take("AAA", y)
	if cid, err := b.s.CaseOf(b.ctx, b.one, "AAA", "t2"); err != nil || cid != "" || len(b.events("AAA", "letter")) != 5 {
		t.Fatal("wrote about something private")
	}
}

// Each answer raises a question no letter has asked, and each gets a letter and 45 days.
func TestBitByBit(t *testing.T) {
	b := start(t)
	x := crash("t1", "p1", "none")
	x.Clues, x.Accident = pays.Clues{Codes: []string{"S82.201A"}, Call: "injury"}, pays.Accident{}
	b.take("AAA", x)
	for i, step := range []struct {
		day   string
		say   Answer
		state string
	}{{"2026-04-20", say("happened", "yes"), "ask"}, {"2026-05-30", say("kind", "vehicle"), "ask"}, {"2026-06-10", say("at_work", "no"), "ask"}, {"2026-06-20", say("auto", pays.Cover{Has: "yes", Name: "Own Auto"}), "no_fault"}} {
		b.at(step.day)
		b.today("AAA")
		n := len(b.events("AAA", "letter"))
		b.ok(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t1", step.say))
		v := b.cas("AAA", "t1")
		if v.State != step.state || i < 2 && (v.AskedOn != step.day || len(b.events("AAA", "letter")) != n+1) {
			t.Fatalf("after %s: %s, asked on %s, %d letters before and %d after", step.say.Field, v.State, v.AskedOn, n, len(b.events("AAA", "letter")))
		}
	}
}

func TestMovingADate(t *testing.T) {
	b := start(t)
	x, y := crash("t1", "p1", "none"), crash("t2", "p1", "none")
	y.Clues = pays.Clues{Codes: []string{"S06.0X1D", "V43.52XD"}}
	y.Bill.ServiceDate, y.Accident = "2026-03-12", pays.Accident{}
	b.take("AAA", y) // the later ride comes first
	v := b.cas("AAA", "t2")
	if v.State != "ask" || v.Questions[0].Field != "date" && len(v.Questions) == 0 {
		t.Fatalf("%+.900v", v.Questions)
	}
	b.ok(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t2", say("role", "driver")))
	b.take("AAA", x)
	if v = b.cas("AAA", "t1"); len(v.Trips) != 1 || len(v.Same) != 1 {
		t.Fatalf("%+.900v", v)
	}
	b.no(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t2", say("date", "2026-03-13")), "bad_answer")
	b.ok(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t2", say("date", "2026-03-10")))
	v = b.cas("AAA", "t1")
	if len(v.Trips) != 2 || v.Now.View.Cents != 100000 || len(v.Said) != 2 || len(v.Same) != 0 || v.Trips[1].Plan.State != "liability" {
		t.Fatalf("the two rides did not come together: %+v", v)
	}
	// It was no accident after all.
	b.ok(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t2", say("happened", "no")))
	if v = b.cas("AAA", "t1"); len(v.Trips) != 1 {
		t.Fatal(len(v.Trips))
	}
	b.no(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t2", say("fault", "self")), "no_accident")
	b.ok(b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t2", say("fault", "self"), say("happened", "yes")))
	if v = b.cas("AAA", "t1"); v.Facts.Fault != "self" || v.Liens[0].Dropped == "" {
		t.Fatalf("%+.900v %+v", v.Facts, v.Liens)
	}
}

func TestOffers(t *testing.T) {
	b := start(t)
	x, y := crash("t1", "p1", "none"), crash("t2", "p1", "none")
	x.Bill.ChargeCents, x.Bill.OpenCents = 100001, 100001
	y.Bill.ChargeCents, y.Bill.OpenCents = 50000, 50000
	b.take("AAA", x, y)
	cid := b.cas("AAA", "t1").CaseID
	b.no(second(b.s.Propose(b.ctx, b.biller, "AAA", cid, "Other Auto", 150002, "forgive", "They offered it")), "too_much")
	b.no(second(b.s.Propose(b.ctx, b.biller, "AAA", cid, "Other Auto", 0, "forgive", "They offered it")), "bad_offer")
	oid, err := b.s.Propose(b.ctx, b.one, "AAA", cid, "Other Auto", 90000, "forgive", "The policy limit is used up")
	b.ok(err)
	b.no(second(b.s.Propose(b.ctx, b.biller, "AAA", cid, "Other Auto", 1000, "forgive", "They offered it")), "offer_open")
	b.no(b.s.DecideOffer(b.ctx, b.one, "AAA", oid, true), "same_person")
	b.no(b.s.DecideOffer(b.ctx, b.biller, "AAA", oid, true), "not_allowed")
	if err := b.s.In(b.ctx, "AAA", func(t *Tx) error {
		return t.exec("UPDATE offers SET approved_by=made_by, approved_at=now()")
	}); err == nil {
		t.Error("the database lets one person approve taking less")
	}
	b.ok(b.s.DecideOffer(b.ctx, b.two, "AAA", oid, true))
	b.no(b.s.DecideOffer(b.ctx, b.two, "AAA", oid, false), "offer_decided")
	e := b.events("AAA", "settlement")[0]["trips"].([]any)
	if e[0].(map[string]any)["amount_cents"].(float64)+e[1].(map[string]any)["amount_cents"].(float64) != 90000 {
		t.Fatalf("%v", e)
	}
	// The money comes in two parts.
	x.Version, x.Bill.OpenCents, x.Bill.Bills = 2, 40000, []pays.Bill{{Kind: "liability", Status: "paid", On: "2026-03-13", PaidCents: 60001}}
	b.take("AAA", x)
	if len(b.events("AAA", "write_off")) != 0 {
		t.Fatal("let go of the rest before all the money came")
	}
	y.Version, y.Bill.OpenCents, y.Bill.Bills = 2, 20001, []pays.Bill{{Kind: "liability", Status: "paid", On: "2026-03-13", PaidCents: 29999}}
	b.take("AAA", y)
	w := b.events("AAA", "write_off")
	if len(w) != 1 || fmt.Sprint(w[0]["trips"]) != "[map[amount_cents:40000 trip_id:t1] map[amount_cents:20001 trip_id:t2]]" {
		t.Fatalf("%v", w)
	}
	// Full payment needs nobody else, and a Medicare patient never owes the rest.
	b.take("AAA", crash("t3", "p3", "medicare"))
	cid = b.cas("AAA", "t3").CaseID
	b.no(second(b.s.Propose(b.ctx, b.biller, "AAA", cid, "Other Auto", 1000, "patient", "They offered it")), "patient_protected")
	oid, err = b.s.Propose(b.ctx, b.biller, "AAA", cid, "Other Auto", 180000, "forgive", "They pay all of it")
	b.ok(err)
	if o := b.cas("AAA", "t3").Offers[0]; o.State != "approved" || o.ID != oid {
		t.Fatalf("%+.900v", o)
	}
}

func second(_ string, err error) error { return err }

func TestShare(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		var open []part
		var all int64
		for i := range 1 + r.IntN(5) {
			c := 1 + r.Int64N(200000)
			open, all = append(open, part{fmt.Sprint(i), c}), all+c
		}
		cents := 1 + r.Int64N(all)
		var sum int64
		for i, x := range share(cents, open) {
			sum += x.Cents
			if x.Cents < 0 || x.Cents > open[i].Cents {
				t.Fatalf("%d of %v: %v", cents, open, x)
			}
		}
		if sum != cents {
			t.Fatalf("%d of %v came to %d", cents, open, sum)
		}
	}
}

func TestFeed(t *testing.T) {
	b := start(t)
	x := crash("t1", "p1", "none")
	f := &Feed{MessageID: "one", AgencyID: "AAA", Trips: []Trip{x}}
	r, err := b.s.Take(b.ctx, f)
	b.ok(err)
	again, err := b.s.Take(b.ctx, f)
	b.ok(err)
	if fmt.Sprint(r) != fmt.Sprint(again) || r.Trips != 1 || r.States["liability"] != 1 {
		t.Fatalf("%+.900v %+v", r, again)
	}
	x.Version = 2
	b.no(second2(b.s.Take(b.ctx, &Feed{MessageID: "one", AgencyID: "AAA", Trips: []Trip{x}})), "message_changed")
	x.Bill.Health.Kind = "commercial"
	x.Bill.Health.Assigned = true
	b.take("AAA", x)
	x.Version, x.Bill.Health.Kind = 1, "none"
	b.take("AAA", x) // an old version changes nothing
	if v := b.cas("AAA", "t1"); v.State != "health" || v.Liens[0].Dropped == "" {
		t.Fatalf("%+.900v", v)
	}
	// The trip was filed under the wrong patient.
	x.Version, x.PatientID = 3, "p9"
	b.take("AAA", x)
	if v := b.cas("AAA", "t1"); len(v.Trips) != 1 || v.State != "liability" {
		t.Fatalf("%+.900v", v)
	}
	l, err := b.s.Cases(b.ctx, b.one, "AAA", "all", "")
	b.ok(err)
	if len(l) != 1 {
		t.Fatalf("%+.900v", l)
	}
	good, bad2 := crash("t5", "p5", "none"), crash("t6", "p6", "nothing")
	b.no(second2(b.s.Take(b.ctx, &Feed{MessageID: "x", AgencyID: "AAA", Trips: []Trip{good, bad2}})), "bad_bill")
	if _, err := b.s.CaseOf(b.ctx, b.one, "AAA", "t5"); !errors.Is(err, ErrNotFound) {
		t.Fatal("half a message was kept")
	}
	if l, err := b.s.Cases(b.ctx, b.one, "BBB", "all", ""); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
}

func second2(_ *Taken, err error) error { return err }

// The result does not depend on the order in which trips arrive, or on how many messages they come in.
func TestAnyOrder(t *testing.T) {
	b := start(t)
	r := rand.New(rand.NewPCG(3, 4))
	for round := range 60 {
		var trips []Trip
		healths := []string{"none", "medicare", "medicaid", "commercial"}
		for i := range 2 + r.IntN(4) {
			x := crash(fmt.Sprintf("r%d-t%d", round, i), fmt.Sprintf("r%d-p%d", round, r.IntN(2)), healths[r.IntN(4)])
			x.Bill.ServiceDate = []string{"2026-03-08", "2026-03-10", "2026-03-11"}[r.IntN(3)]
			x.Accident.Date = []string{"", "2026-03-08"}[r.IntN(2)]
			switch r.IntN(5) {
			case 0:
				x.Accident = pays.Accident{}
			case 1:
				x.Clues.Codes = []string{"S06.0X1D", "V43.52XD"}
			case 2:
				x.Clues, x.Accident = pays.Clues{Codes: []string{"I10"}}, pays.Accident{}
			case 3:
				x.Accident.Fault = "nobody"
			}
			trips = append(trips, x)
		}
		dump := func(agency string) string {
			var out []byte
			b.ok(b.s.In(b.ctx, agency, func(t *Tx) error {
				_, err := t.one(`SELECT coalesce(jsonb_agg(jsonb_build_array(x.trip_id, x.plan, x.state, c.happened_on, c.facts, c.lien, c.state, c.open_cents, l.notice, l.dropped_at IS NULL) ORDER BY x.trip_id, l.notice)::text,'')
					FROM trips x LEFT JOIN cases c USING (agency_id, case_id) LEFT JOIN liens l ON l.agency_id=c.agency_id AND l.case_id=c.case_id AND l.dropped_at IS NULL WHERE x.agency_id=$1 AND x.trip_id LIKE $2`, []any{agency, fmt.Sprintf("r%d-%%", round)}, &out)
				return err
			}))
			return strings.ReplaceAll(string(out), agency, "")
		}
		b.take("AAA", trips...)
		r.Shuffle(len(trips), func(i, j int) { trips[i], trips[j] = trips[j], trips[i] })
		for len(trips) > 0 {
			n := 1 + r.IntN(len(trips))
			b.take("BBB", trips[:n]...)
			trips = trips[n:]
		}
		if x, y := dump("AAA"), dump("BBB"); x != y {
			i := 0
			for i < min(len(x), len(y)) && x[i] == y[i] {
				i++
			}
			t.Fatalf("round %d\n%.300s\n%.300s", round, x[max(0, i-100):], y[max(0, i-100):])
		}
	}
}

// Many people and messages work on one patient at once, and nothing is lost, doubled or stuck.
func TestAtOnce(t *testing.T) {
	b := start(t)
	var wg sync.WaitGroup
	errs := make(chan error, 400)
	for i := range 40 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := b.s.Take(b.ctx, &Feed{MessageID: fmt.Sprintf("c%d", i/2), AgencyID: "AAA", Trips: []Trip{crash(fmt.Sprintf("t%d", i/2), "p1", "none"), crash(fmt.Sprintf("u%d", i/2), "p2", "none")}})
			errs <- err
		}()
		go func() {
			defer wg.Done()
			err := b.s.AnswerTrip(b.ctx, b.biller, "AAA", fmt.Sprintf("t%d", i/2), say("county", "Gregg"))
			if errors.Is(err, ErrNotFound) {
				err = nil // before the trip came
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		b.ok(err)
	}
	v := b.cas("AAA", "t0")
	if len(v.Trips) != 20 || len(v.Liens) != 1 || v.Now.View.Cents != 100000 {
		t.Fatalf("%d trips, %d liens", len(v.Trips), len(v.Liens))
	}
	// Working it out again changes nothing and tells nobody anything.
	n := len(b.events("AAA", "who_pays"))
	b.ok(b.s.In(b.ctx, "AAA", func(t *Tx) error { return t.settle("p1") }))
	if m := len(b.events("AAA", "who_pays")); m != n {
		t.Fatalf("%d events became %d", n, m)
	}
}

// Every table hides the other agencies' rows from the program's own role.
func TestRowsApart(t *testing.T) {
	b := start(t)
	b.take("AAA", crash("t1", "p1", "none"))
	b.ok(b.s.AnswerTrip(b.ctx, b.one, "AAA", "t1", say("role", "driver")))
	b.ok(b.s.In(b.ctx, "BBB", func(t *Tx) error {
		tables, err := rowsOf[struct{ T string }](t, "SELECT table_name::text FROM information_schema.columns WHERE table_schema='accidents' AND column_name='agency_id' AND table_name NOT IN ('agencies','api_keys')")
		if err != nil || len(tables) < 9 {
			return fmt.Errorf("%d tables: %w", len(tables), err)
		}
		for _, x := range tables {
			var n int
			if _, err := t.one("SELECT count(*)::int FROM "+x.T, nil, &n); err != nil {
				return err
			}
			if n != 0 {
				b.Errorf("%s shows %d rows of another agency", x.T, n)
			}
		}
		return nil
	}))
	if err := b.s.In(b.ctx, "BBB", func(t *Tx) error {
		return t.exec("INSERT INTO outbox (agency_id, event_id, type, body, at) VALUES ('AAA','x','x','{}',now())")
	}); err == nil {
		t.Error("BBB can write into AAA")
	}
}
