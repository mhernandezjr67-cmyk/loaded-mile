package send_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
	"loadedmile/orders/scratch"
	"loadedmile/orders/send"
	"loadedmile/orders/world"
)

type bench struct {
	*testing.T
	ctx    context.Context
	s      *desk.Service
	now    time.Time
	there  atomic.Pointer[time.Time]
	play   *world.Dispatch
	d      *send.Dispatch
	office *desk.Office
	cedar  *desk.Person // a nurse
	clerk  *desk.Person // orders, may not sign
	maple  *desk.Person // at another facility
	dr     string
}

var chicago, _ = time.LoadLocation("America/Chicago")

func open(t *testing.T) *bench {
	b := &bench{T: t, ctx: t.Context(), now: time.Date(2026, 3, 2, 8, 0, 0, 0, chicago)}
	dsn := scratch.DB(t)
	if err := desk.Migrate(b.ctx, dsn); err != nil {
		t.Fatal(err)
	}
	var err error
	if b.s, err = desk.Open(b.ctx, dsn, func() time.Time { return b.now }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.s.DB.Close)
	b.s.Site = "https://orders.example"
	now := b.now
	b.there.Store(&now)
	b.play = world.NewDispatch(func() time.Time { return *b.there.Load() })
	b.play.Drive = true
	url, stop, err := b.play.Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	b.d = &send.Dispatch{S: b.s, URL: url}
	b.office = &desk.Office{ID: "u1", Name: "Billie Sample", Look: []string{"AG01"}, Work: []string{"AG01"}, Manage: []string{"AG01"}}
	for _, a := range []string{"AG01", "AG02"} {
		b.ok(b.s.PutAgency(b.ctx, desk.Agency{ID: a, Name: "Sample EMS " + a, Phone: "555-0100", Dispatcher: world.Dispatcher}))
	}
	b.round()
	b.cedar = b.person("AG01", "PLC-CEDAR", "Nora Sample", "nora@cedar.example", "RN", true)
	b.clerk = b.person("AG01", "", "Carl Sample", "carl@cedar.example", "", false)
	b.maple = b.person("AG01", "PLC-MAPLE", "Mia Sample", "mia@maple.example", "LPN", false)
	b.dr = b.physician()
	return b
}

func (b *bench) ok(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func (b *bench) no(err error, code string) {
	b.Helper()
	var p *desk.Problem
	if !errors.As(err, &p) || p.Code != code {
		b.Fatalf("got %v, want %s", err, code)
	}
}

// try makes one round. Dispatch has its own copy of the time, because it can still be busy with a request nobody waits for.
func (b *bench) try() error {
	now := b.now
	b.there.Store(&now)
	return b.d.Round(b.ctx)
}

func (b *bench) round() { b.Helper(); b.ok(b.try()) }

// person makes a login at a place. An empty place is the facility of the one before.
func (b *bench) person(agency, place, name, email, credential string, leads bool) *desk.Person {
	b.Helper()
	f := ""
	if place == "" {
		f = b.cedar.Facility
	} else {
		id, err := b.s.AddFacility(b.ctx, &desk.Office{ID: "x", Name: "Setup", Look: []string{"*"}, Manage: []string{"*"}}, agency, place, "555-0101")
		b.ok(err)
		f = id
	}
	l, err := b.s.AddPerson(b.ctx, &desk.Office{ID: "x", Name: "Setup", Look: []string{"*"}, Manage: []string{"*"}}, nil, desk.Person{Agency: agency, Facility: f, Name: name, Email: email, Credential: credential, Leads: leads})
	b.ok(err)
	token, err := b.s.SignIn(b.ctx, email, l.Password, desk.Code(l.Secret, b.now))
	b.ok(err)
	p, err := b.s.Who(b.ctx, token)
	b.ok(err)
	if p == nil || p.Name != name {
		b.Fatal("signed in as", p)
	}
	return p
}

func (b *bench) physician() string {
	b.Helper()
	id, err := b.s.AddPhysician(b.ctx, b.cedar, desk.Physician{Name: "Dana Sample", Credential: "MD", NPI: "1234567893", Email: "Dana@Clinic.example"})
	b.ok(err)
	return id
}

func (b *bench) at(day int, clock string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", fmt.Sprintf("2026-03-%02d %s", day, clock), chicago)
	if err != nil {
		b.Fatal(err)
	}
	return t
}

var bed = need.Answers{Sit: "no", Up: "no", Walk: "no", Needs: []string{}, Why: "Stroke in January, cannot hold herself upright", Lives: "here"}

func (b *bench) input(name string, day int) desk.Input {
	back, seen := b.at(day, "13:30"), b.at(day, "10:00")
	return desk.Input{Name: name, Born: "1940-02-03", Payer: "PAY-MCR", Member: "1EG4TE5MK73", Destination: "PLC-RIVER", Pickup: b.at(day, "09:00"), Appointment: &seen, Return: &back, Reason: "Dialysis", Answers: bed}
}

func (b *bench) order(p *desk.Person, in desk.Input) string {
	b.Helper()
	id, err := b.s.Save(b.ctx, p, "", 0, in)
	b.ok(err)
	b.ok(b.s.Order(b.ctx, p, id, 1))
	return id
}

func (b *bench) one(id string) *desk.Full {
	b.Helper()
	f, err := b.s.OfficeOne(b.ctx, b.office, "AG01", id)
	b.ok(err)
	return f
}

func (b *bench) mail(kind string) (out []map[string]any) {
	b.Helper()
	l, err := b.s.Events(b.ctx, 1000)
	b.ok(err)
	for _, e := range l {
		if strings.HasPrefix(e.ID, kind) {
			out = append(out, e.Body)
		}
	}
	return out
}

func (b *bench) link(statement string) string {
	b.Helper()
	l := b.mail("mail-" + statement)
	m := regexp.MustCompile(`/sign/(\S+)`).FindStringSubmatch(fmt.Sprint(l[len(l)-1]["text"]))
	if m == nil {
		b.Fatal("no link in", l)
	}
	return m[1]
}

func nurse() need.Signer {
	return need.Signer{Employer: "facility", FirstHand: true, WhyNot: "In surgery until tomorrow", Physician: "Dana Sample"}
}

func TestOneRide(t *testing.T) {
	b := open(t)
	id := b.order(b.clerk, b.input("Ada Sample", 4))
	b.round()
	f := b.one(id)
	if f.Order.State != "booked" || len(f.Rides) != 2 || f.Rides[1].Leg != "return" || !f.Rides[1].Pickup.Equal(b.at(4, "13:30")) {
		t.Fatalf("%+v %+v", f.Order, f.Rides)
	}
	l := b.play.Rides("AG01")
	if len(l) != 2 || l[0].Level != "BLS" || l[0].From != "PLC-CEDAR" || l[0].To != "PLC-RIVER" || !strings.HasPrefix(l[0].Caller, "Online order 1001, Carl Sample") || !strings.Contains(l[0].Why, "Stroke in January") {
		t.Errorf("%+v", l[0])
	}
	// The clerk has no letters behind the name, so may not sign. The words name the clerk, who answered.
	c := f.Cert
	if c == nil || c.State() != "open" || c.Physician || !strings.Contains(c.Words, "Carl Sample (staff) at Cedar Grove Care Center answered") {
		t.Fatalf("%+v", c)
	}
	g := desk.Signing{Typed: "Carl Sample", Hash: c.Hash, Agree: true, Signer: nurse()}
	b.no(b.s.Sign(b.ctx, b.clerk, c.ID, g), "may_not")
	b.no(b.s.Sign(b.ctx, b.maple, c.ID, g), "not_found")
	g.Typed = "N. Sample"
	b.no(b.s.Sign(b.ctx, b.cedar, c.ID, g), "not_your_name")
	g.Typed, g.Agree = " nora  sample ", false
	b.no(b.s.Sign(b.ctx, b.cedar, c.ID, g), "not_agreed")
	g.Agree, g.Hash = true, "x"
	b.no(b.s.Sign(b.ctx, b.cedar, c.ID, g), "changed")
	g.Hash = c.Hash
	b.ok(b.s.Sign(b.ctx, b.cedar, c.ID, g))
	b.ok(b.s.Sign(b.ctx, b.cedar, c.ID, g)) // pressed twice
	b.no(b.s.Refuse(b.ctx, b.cedar, c.ID, "That is not right"), "not_open")
	b.round()
	b.round()
	p := b.play.Certifications("AG01")
	if len(p) != 1 || p[0].Signer != "Nora Sample" || p[0].Role != "RN" || p[0].Signed != "2026-03-02" || p[0].Expires != "2026-03-04" || p[0].Repeat {
		t.Errorf("%+v", p)
	}
	if e := b.mail("signed-"); len(e) != 1 || len(e[0]["trip_ids"].([]any)) != 2 {
		t.Errorf("%v", e)
	}
	// Nobody can change what was signed, not even with the database open.
	if err := b.s.In(b.ctx, "AG01", func(x *desk.Tx) error {
		_, err := x.Exec(b.ctx, "UPDATE statements SET signer=jsonb_set(signer, '{name}', '\"Somebody\"')")
		return err
	}); err == nil {
		t.Error("a signature was changed")
	}
	b.now = b.at(4, "09:20")
	b.round()
	if f = b.one(id); f.Rides[0].Status != "transporting" {
		t.Error(f.Rides[0])
	}
	b.no(b.s.Cancel(b.ctx, b.cedar, id, "Too late"), "too_late")
	b.now = b.at(4, "18:00")
	b.round()
	if f = b.one(id); f.Order.State != "done" || !f.Done {
		t.Error(f.Order.State, f.Rides)
	}
}

func TestRideThatRepeats(t *testing.T) {
	b := open(t)
	in := b.input("Ada Sample", 4)
	in.Weekdays, in.Until = []int{1, 3, 5}, "2026-04-24"
	id := b.order(b.cedar, in)
	b.round()
	f := b.one(id)
	if !f.Cert.Physician || !strings.Contains(f.Cert.Words, "every Monday, Wednesday and Friday") {
		t.Fatalf("%+v", f.Cert)
	}
	g := desk.Signing{Typed: "Nora Sample", Hash: f.Cert.Hash, Agree: true, Signer: nurse()}
	b.no(b.s.Sign(b.ctx, b.cedar, f.Cert.ID, g), "may_not")
	b.ok(b.s.AskPhysician(b.ctx, b.cedar, f.Cert.ID, b.dr))
	first := b.link(f.Cert.ID)
	b.ok(b.s.AskPhysician(b.ctx, b.cedar, f.Cert.ID, b.dr))
	second := b.link(f.Cert.ID)
	_, err := b.s.Linked(b.ctx, first)
	b.no(err, "link") // only the newest link opens
	for _, m := range b.mail("mail-") {
		if strings.Contains(fmt.Sprint(m), "Ada") {
			t.Error("a mail names the patient:", m)
		}
	}
	// The physician signs only on the second day of the series.
	b.now = b.at(6, "07:00")
	l, err := b.s.Linked(b.ctx, second)
	b.ok(err)
	if l.Name != "Dana Sample" || l.Statement.ID != f.Cert.ID {
		t.Errorf("%+v", l)
	}
	b.ok(b.s.SignLinked(b.ctx, second, desk.Signing{Typed: "Dana Sample", Hash: l.Statement.Hash, Agree: true}))
	b.no(b.s.SignLinked(b.ctx, second, desk.Signing{Typed: "Dana Sample", Hash: l.Statement.Hash, Agree: true}), "used")
	b.round()
	f = b.one(id)
	if f.Cert.State() != "signed" || *f.Cert.Good != "2026-05-05" || !slices.Equal(f.Uncovered, []string{"2026-03-04"}) {
		t.Errorf("%v %v uncovered %v", f.Cert.State(), *f.Cert.Good, f.Uncovered)
	}
	if p := b.play.Certifications("AG01"); len(p) != 1 || !p[0].Repeat || p[0].Expires != "2026-05-05" {
		t.Errorf("%+v", p)
	}
	// All days of eight weeks come, and only those.
	for ; b.now.Before(b.at(1, "09:00").AddDate(0, 2, 0)); b.now = b.now.Add(12 * time.Hour) {
		b.round()
	}
	f = b.one(id)
	if f.Order.State != "done" || len(f.Rides) != 2*len(f.Order.Days()) || len(f.Order.Days()) != 23 {
		t.Errorf("%s, %d rides on %d days", f.Order.State, len(f.Rides), len(f.Order.Days()))
	}
	var days []string
	for _, r := range f.Rides {
		if r.Leg == "out" {
			days = append(days, r.Day)
		}
		if h := r.Pickup.Format("15:04"); r.Leg == "out" && h != "09:00" || r.Leg == "return" && h != "13:30" { // the clocks change on March 8
			t.Error(r)
		}
	}
	if !slices.Equal(days, f.Order.Days()) {
		t.Error(days)
	}
	// The next series needs the physician again only when the 60 days are over, or the patient changed.
	b.now = b.at(25, "09:00").AddDate(0, 1, 0)
	next := b.input("Ada Sample", 27)
	shift := func(x *time.Time) *time.Time { y := x.AddDate(0, 1, 0); return &y }
	next.Pickup, next.Appointment, next.Return = *shift(&next.Pickup), shift(next.Appointment), shift(next.Return)
	next.Weekdays, next.Until = []int{1, 3, 5}, "2026-05-04"
	again := b.one(b.order(b.cedar, next))
	if again.Cert.ID != f.Cert.ID {
		t.Errorf("a new certification though the old one still covers it: %+v", again.Order.Paper)
	}
	next.Pickup, next.Appointment, next.Return = next.Pickup.AddDate(0, 0, 1), shift2(next.Appointment), shift2(next.Return)
	next.Weekdays, next.Until = []int{2}, "2026-05-05"
	next.Answers.Needs = []string{"iv"}
	if x := b.one(b.order(b.cedar, next)); x.Cert.ID == f.Cert.ID || !x.Cert.Physician {
		t.Error("the patient changed, and the old certification still counts")
	}
}

func shift2(x *time.Time) *time.Time { y := x.AddDate(0, 0, 1); return &y }

// The third ride within ten days makes all of them rides that repeat.
func TestThirdRide(t *testing.T) {
	b := open(t)
	one, two := b.order(b.cedar, b.input("Ada Sample", 10)), b.order(b.cedar, b.input("ada  sample", 12))
	b.order(b.maple, b.input("Ada Sample", 11)) // the other facility's patient of the same name is somebody else here
	old := b.one(one).Cert
	b.ok(b.s.Sign(b.ctx, b.cedar, old.ID, desk.Signing{Typed: "Nora Sample", Hash: old.Hash, Agree: true, Signer: nurse()}))
	third := b.order(b.cedar, b.input("Ada Sample", 14))
	for _, id := range []string{one, two, third} {
		f := b.one(id)
		if !f.Order.Paper.Physician || !f.Cert.Physician || f.Cert.State() != "open" {
			t.Errorf("order %d: %+v %s", f.Order.Number, f.Order.Paper, f.Cert.State())
		}
	}
	b.round()
	if n := len(b.play.Patients("AG01")); n != 2 {
		t.Errorf("dispatch knows %d patients", n)
	}
	h, err := b.s.Home(b.ctx, b.cedar)
	b.ok(err)
	if len(h.ToSign) != 3 || len(h.Coming) != 3 {
		t.Error(len(h.ToSign), len(h.Coming))
	}
}

func TestMissingSignature(t *testing.T) {
	b := open(t)
	id := b.order(b.cedar, b.input("Ada Sample", 4))
	for b.now = b.at(3, "10:00"); b.now.Before(b.at(30, "12:00")); b.now = b.now.Add(6 * time.Hour) {
		b.round()
	}
	f := b.one(id)
	var how []string
	for _, x := range f.Tries {
		how = append(how, x.At.Format("02")+" "+x.How)
	}
	if want := []string{"03 email", "05 email", "06 email", "09 email", "13 email", "19 email"}; !slices.Equal(how, want) {
		t.Errorf("asked %v, want %v", how, want)
	}
	if l := b.mail("letter-"); len(l) != 1 {
		t.Error("letters:", l)
	}
	m := b.mail("missing-")
	if len(m) != 1 || m[0]["certified_mail"] != false || len(m[0]["trip_ids"].([]any)) != 2 {
		t.Fatalf("%v", m)
	}
	board, err := b.s.Board(b.ctx, b.office, "AG01")
	b.ok(err)
	if len(board.Missing) != 1 || len(board.Letters) != 1 || board.Facilities[0].Driven != 1 || board.Facilities[0].Signed != 0 {
		t.Errorf("%+v", board)
	}
	b.no(b.s.AddTry(b.ctx, b.office, "AG01", f.Cert.ID, "pigeon", "Dana", "Flew away"), "bad_try")
	b.ok(b.s.AddTry(b.ctx, b.office, "AG01", f.Cert.ID, "certified_mail", "Dana Sample", "Receipt 7019 0000"))
	// The paper comes after all, dated within the 48 hours, and later than the paper allows.
	s := nurse()
	s.Name, s.Credential = "Nora Sample", "RN"
	b.no(b.s.PaperCame(b.ctx, b.office, "AG01", f.Cert.ID, s, "2026-03-01"), "bad_date")
	b.no(b.s.PaperCame(b.ctx, b.office, "AG01", f.Cert.ID, s, "2026-03-31"), "bad_date")
	b.ok(b.s.PaperCame(b.ctx, b.office, "AG01", f.Cert.ID, s, "2026-03-05"))
	if f = b.one(id); f.Cert.Late != "" || f.Cert.How != "paper" {
		t.Errorf("%+v", f.Cert)
	}
}

// When this program was off for two weeks, it does not send five mails at once, and the letter is not forgotten.
func TestAwayForWeeks(t *testing.T) {
	b := open(t)
	id := b.order(b.cedar, b.input("Ada Sample", 4))
	b.round()
	b.now = b.at(20, "12:00")
	b.round()
	b.round()
	if n := len(b.mail("mail-")); n != 1 || len(b.one(id).Tries) != 5 || len(b.mail("letter-")) != 1 {
		t.Error(n, "mails,", len(b.one(id).Tries), "tries,", len(b.mail("letter-")), "letters")
	}
}

// A signature that had to come before the rides is not asked for afterwards.
func TestTooLateForPhysician(t *testing.T) {
	b := open(t)
	in := b.input("Ada Sample", 4)
	in.Weekdays, in.Until = []int{3, 4, 5}, "2026-03-06"
	id := b.order(b.cedar, in)
	for ; b.now.Before(b.at(12, "12:00")); b.now = b.now.Add(6 * time.Hour) {
		b.round()
	}
	f := b.one(id)
	if m := b.mail("missing-"); len(m) != 1 || m[0]["had_to_be_before"] != true {
		t.Error(m)
	}
	dr := need.Signer{Name: "Dana Sample", Credential: "MD"}
	b.no(b.s.PaperCame(b.ctx, b.office, "AG01", f.Cert.ID, dr, "2026-03-09"), "may_not")
	b.ok(b.s.PaperCame(b.ctx, b.office, "AG01", f.Cert.ID, dr, "2026-03-05")) // signed in the middle
	if f = b.one(id); !slices.Equal(f.Uncovered, []string{"2026-03-04"}) {
		t.Error(f.Uncovered)
	}
}

func TestCancel(t *testing.T) {
	b := open(t)
	early := b.order(b.cedar, b.input("Ada Sample", 4))
	b.ok(b.s.Cancel(b.ctx, b.cedar, early, "Moved"))
	b.round()
	if f := b.one(early); f.Order.State != "cancelled" || f.Cert.State() != "void" || len(b.play.Rides("AG01")) != 0 {
		t.Error(f.Order.State, f.Cert.State(), len(b.play.Rides("AG01")))
	}
	late := b.order(b.cedar, b.input("Ada Sample", 4))
	b.round()
	b.ok(b.s.Cancel(b.ctx, b.cedar, late, "Moved"))
	b.ok(b.s.Cancel(b.ctx, b.cedar, late, "Moved"))
	b.round()
	in := b.input("Bo Sample", 4)
	in.Weekdays, in.Until = []int{3, 5}, "2026-03-27"
	series := b.order(b.cedar, in)
	b.round()
	b.now = b.at(5, "08:00") // one day was driven
	b.round()
	b.ok(b.s.Cancel(b.ctx, b.cedar, series, "In hospital"))
	b.round()
	for _, id := range []string{late, series} {
		if f := b.one(id); f.Order.State != "cancelled" {
			t.Error(f.Order.State, f.Order.Trouble)
		}
	}
	driven := 0
	for _, r := range b.play.Rides("AG01") {
		if r.Status == "completed" {
			driven++
		} else if r.Status != "cancelled" {
			t.Errorf("still booked: %+v", r)
		}
	}
	if driven != 2 {
		t.Error("driven:", driven)
	}
	if len(b.mail("lost-")) > 0 {
		t.Error("told a facility that dispatch cancelled what the facility cancelled itself")
	}
	if c := b.one(series).Cert; c.State() != "open" { // the ride that was driven still wants its signature
		t.Error(c.State())
	}
}

func TestDispatchSaysNo(t *testing.T) {
	b := open(t)
	b.order(b.cedar, b.input("Ada Sample", 4))
	b.round()
	in := b.input("Ada Sample", 4)
	in.Destination = "PLC-NORTH"
	twice := b.order(b.cedar, in)
	b.round()
	f := b.one(twice)
	if f.Order.State != "refused" || !strings.Contains(f.Order.Trouble, "already has trip") || f.Cert.State() != "void" {
		t.Error(f.Order.State, f.Order.Trouble, f.Cert.State())
	}
	if m := b.mail("refused-"); len(m) != 1 || m[0]["to"] != "nora@cedar.example" || !strings.Contains(fmt.Sprint(m[0]["text"]), "Call 555-0100") {
		t.Error(m)
	}
	// Dispatch cancels a ride by itself. The facility gets to know.
	b.play.Cancel(b.play.Rides("AG01")[0].ID)
	b.round()
	if m := b.mail("lost-"); len(m) != 2 {
		t.Error(m)
	}
	b.round()
	if m := b.mail("lost-"); len(m) != 2 {
		t.Error("told twice:", m)
	}
	h, err := b.s.Home(b.ctx, b.cedar)
	b.ok(err)
	if len(h.ToSign) != 0 {
		t.Error("asks for a signature for a ride nobody drives")
	}
}

func TestDispatchAway(t *testing.T) {
	b := open(t)
	var shut atomic.Bool
	shut.Store(true)
	b.play.Shut = func(a string) bool { return shut.Load() && a == "AG01" }
	id, other := b.order(b.cedar, b.input("Ada Sample", 4)), b.order(b.cedar, b.input("Ada Sample", 6))
	b.person("AG02", "PLC-CEDAR", "Olga Sample", "olga@cedar.example", "RN", false)
	for range 12 {
		if b.try() == nil {
			t.Fatal("nobody noticed")
		}
		b.now = b.now.Add(10 * time.Minute)
	}
	if a, _ := b.s.Agency(b.ctx, "AG02"); a.Trouble != "" {
		t.Error("the trouble of one agency reached another:", a.Trouble)
	}
	if m := b.mail("stuck-"); len(m) != 1 && len(m) != 2 {
		t.Error(m)
	}
	shut.Store(false)
	b.now = b.now.Add(10 * time.Minute)
	b.round()
	b.round()
	for _, id := range []string{id, other} {
		if f := b.one(id); f.Order.State != "booked" || f.Order.Trouble != "" {
			t.Error(f.Order.State, f.Order.Trouble)
		}
	}
	shut.Store(true)
	gone := b.order(b.cedar, b.input("Cy Sample", 5))
	b.now = b.at(5, "10:15")
	b.try() //nolint:errcheck // it is shut
	shut.Store(false)
	b.now = b.at(5, "10:30")
	b.round()
	if f := b.one(gone); f.Order.State != "refused" || !strings.Contains(f.Order.Trouble, "was over") {
		t.Error(f.Order.State, f.Order.Trouble)
	}
}

// Answers get lost, again and again. Every order is booked once.
func TestLostAnswers(t *testing.T) {
	b := open(t)
	b.play.Dice = rand.New(rand.NewPCG(12, 7))
	b.play.Rough(35, 0)
	var ids []string
	for i := range 24 {
		in := b.input(fmt.Sprintf("Patient %c Sample", 'A'+i/3), 5+i%3*2)
		if i%3 == 0 {
			in.Weekdays, in.Until = []int{4}, "2026-03-12"
			in.Pickup = in.Pickup.Add(-3 * time.Hour)
		}
		ids = append(ids, b.order(b.cedar, in))
	}
	for range 200 {
		b.try() //nolint:errcheck // that is the point
		b.now = b.now.Add(7 * time.Minute)
	}
	b.play.Rough(0, 0)
	b.now = b.now.Add(15 * time.Minute)
	b.round()
	if lost, calls := b.play.Count(); lost < 10 {
		t.Errorf("only %d of %d answers were lost", lost, calls)
	}
	for _, id := range ids {
		if f := b.one(id); f.Order.State != "booked" || len(f.Rides) != 2*len(f.Order.Days()) {
			t.Errorf("order %d %s %s: %d rides on %d days", f.Order.Number, f.Order.State, f.Order.Trouble, len(f.Rides), len(f.Order.Days()))
		}
	}
	if n, p := len(b.play.Rides("AG01")), len(b.play.Patients("AG01")); n != 8*(4+2+2) || p != 8 {
		t.Errorf("%d rides for %d patients", n, p)
	}
}

// An order that is cancelled while dispatch books it is not driven.
func TestCancelWhileBooking(t *testing.T) {
	b := open(t)
	id := b.order(b.cedar, b.input("Ada Sample", 4))
	b.play.Rough(0, 1)
	if b.try() == nil {
		t.Fatal("nobody noticed")
	}
	if len(b.play.Rides("AG01")) != 2 || b.one(id).Order.State != "placed" {
		t.Fatal("the answer was not lost")
	}
	b.ok(b.s.Cancel(b.ctx, b.cedar, id, "Moved"))
	b.now = b.now.Add(time.Minute)
	b.round()
	if b.one(id).Order.State != "cancelled" || b.play.Rides("AG01")[0].Status != "cancelled" {
		t.Error(b.one(id).Order.State, b.play.Rides("AG01")[0].Status)
	}
}

func TestDraft(t *testing.T) {
	b := open(t)
	in := b.input("Ada Sample", 4)
	in.Once, in.Answers = "one-form", need.Answers{Sit: "yes", Up: "yes", Walk: "yes", Needs: []string{}, Why: "A little weak after the flu, needs a hand", Lives: "here"}
	id, err := b.s.Save(b.ctx, b.cedar, "", 0, in)
	b.ok(err)
	if twice, err := b.s.Save(b.ctx, b.cedar, "", 0, in); err != nil || twice != id {
		t.Error("the same form twice:", twice, err)
	}
	if other, err := b.s.Save(b.ctx, b.maple, "", 0, in); err != nil || other == id {
		t.Error("another facility with the same number:", other, err)
	}
	f := b.one(id)
	if f.Order.Advice.Vehicle != need.Van || f.Order.Paper.Needed {
		t.Errorf("%+v", f.Order.Advice)
	}
	in.Answers = bed
	_, err = b.s.Save(b.ctx, b.cedar, id, 7, in)
	b.no(err, "changed")
	_, err = b.s.Save(b.ctx, b.maple, id, 1, in)
	b.no(err, "not_found")
	_, err = b.s.Save(b.ctx, b.cedar, id, 1, in)
	b.ok(err)
	b.no(b.s.Order(b.ctx, b.cedar, id, 1), "changed")
	b.ok(b.s.Order(b.ctx, b.cedar, id, 2))
	board, err := b.s.Board(b.ctx, b.office, "AG01")
	b.ok(err)
	if len(board.Switched) != 1 || len(b.one(id).Versions) != 2 {
		t.Error("nobody sees that the answers were switched:", len(board.Switched))
	}
	_, err = b.s.Save(b.ctx, b.cedar, id, 2, in)
	b.no(err, "ordered")
	for name, x := range map[string]struct {
		code   string
		change func(*desk.Input)
	}{
		"soon": {"too_soon", func(i *desk.Input) { i.Pickup = b.now.Add(59 * time.Minute) }}, "far": {"too_far", func(i *desk.Input) { i.Pickup = b.now.AddDate(0, 4, 0) }},
		"no name": {"no_patient", func(i *desk.Input) { i.Name = " " }}, "born tomorrow": {"no_birth_date", func(i *desk.Input) { i.Born = "2026-03-03" }}, "here to here": {"no_place", func(i *desk.Input) { i.Destination = "PLC-CEDAR" }},
		"to the base": {"no_place", func(i *desk.Input) { i.Destination = "PLC-BASE" }}, "payer": {"no_payer", func(i *desk.Input) { i.Payer = "PAY-X" }}, "back too early": {"bad_return", func(i *desk.Input) { x := b.at(4, "09:30"); i.Return = &x }},
		"no end": {"bad_until", func(i *desk.Input) { i.Weekdays = []int{3} }}, "nine weeks": {"bad_until", func(i *desk.Input) { i.Weekdays, i.Until = []int{3}, "2026-04-30" }}, "other day": {"bad_days", func(i *desk.Input) { i.Weekdays, i.Until = []int{1}, "2026-04-20" }},
		"somebody else's patient": {"not_found", func(i *desk.Input) { i.PatientID = "PAT-NOBODY" }}, "nothing said": {"more_answers", func(i *desk.Input) { i.Answers.Why = "Dialysis" }}, "a zero byte": {"no_reason", func(i *desk.Input) { i.Reason = "Dia\x00lysis" }},
	} {
		y := b.input("Eve Sample", 4)
		x.change(&y)
		_, err := b.s.Save(b.ctx, b.cedar, "", 0, y)
		var p *desk.Problem
		if !errors.As(err, &p) || p.Code != x.code {
			t.Errorf("%s: %v, want %s", name, err, x.code)
		}
	}
	y := b.input("Eve Sample", 4)
	y.Answers.Emergency = true
	e, err := b.s.Save(b.ctx, b.cedar, "", 0, y)
	b.ok(err)
	b.no(b.s.Order(b.ctx, b.cedar, e, 1), "call")
	y.Answers = bed
	y.Answers.Walk = "unsure"
	e, err = b.s.Save(b.ctx, b.cedar, "", 0, y)
	b.ok(err)
	b.no(b.s.Order(b.ctx, b.cedar, e, 1), "unclear")
	b.ok(b.s.SetFacility(b.ctx, b.office, "AG01", b.cedar.Facility, false))
	_, err = b.s.Save(b.ctx, b.cedar, "", 0, b.input("Eve Sample", 4))
	b.no(err, "closed")
}

func TestPhysicianSaysNo(t *testing.T) {
	b := open(t)
	id := b.order(b.cedar, b.input("Ada Sample", 4))
	b.round()
	c := b.one(id).Cert
	b.ok(b.s.AskPhysician(b.ctx, b.cedar, c.ID, b.dr))
	k := b.link(c.ID)
	b.no(b.s.RefuseLinked(b.ctx, k, "no"), "no_reason")
	b.ok(b.s.RefuseLinked(b.ctx, k, "She sits in a wheelchair well"))
	b.no(b.s.SignLinked(b.ctx, k, desk.Signing{Typed: "Dana Sample", Hash: c.Hash, Agree: true}), "used")
	board, err := b.s.Board(b.ctx, b.office, "AG01")
	b.ok(err)
	if len(board.Refused) != 1 || b.one(id).Cert.RefusedBy != "Dana Sample" {
		t.Error("the office does not see it")
	}
	b.now = b.at(6, "12:00")
	b.round()
	if len(b.one(id).Tries) != 1 {
		t.Error("asked again though somebody said it is not right")
	}
	// A link ends after a week, and is not kept in words once the mail went out.
	next := b.one(b.order(b.cedar, b.input("Ada Sample", 20))).Cert.ID
	k = b.link(next)
	l, err := b.s.Events(b.ctx, 1000)
	b.ok(err)
	for _, e := range l {
		b.ok(b.s.Ack(b.ctx, e.Agency, e.ID))
	}
	var left int
	b.ok(b.s.DB.QueryRow(b.ctx, "SELECT count(*) FROM outbox WHERE body::text LIKE '%/sign/%'").Scan(&left))
	if left != 0 {
		t.Error(left, "links can still be read in the outbox")
	}
	b.now = b.now.Add(7*24*time.Hour + time.Second)
	_, err = b.s.Linked(b.ctx, k)
	b.no(err, "link")
	for range 3 {
		b.ok(b.s.AskPhysician(b.ctx, b.cedar, next, b.dr))
	}
	b.no(b.s.AskPhysician(b.ctx, b.cedar, next, b.dr), "too_many")
	b.no(b.s.AskPhysician(b.ctx, b.maple, next, b.dr), "not_found")
}

func TestSignIn(t *testing.T) {
	b := open(t)
	l, err := b.s.AddPerson(b.ctx, nil, b.cedar, desk.Person{Agency: "AG02", Facility: "elsewhere", Name: "Lou Sample", Email: " Lou@Cedar.Example "})
	b.ok(err)
	if _, err := b.s.AddPerson(b.ctx, nil, b.clerk, desk.Person{Name: "X Sample", Email: "x@x.example"}); !errors.Is(err, desk.ErrNotAllowed) {
		t.Error("somebody who does not lead made a login:", err)
	}
	_, err = b.s.AddPerson(b.ctx, b.office, nil, desk.Person{Agency: "AG01", Facility: b.maple.Facility, Name: "Lou Sample", Email: "lou@cedar.example"})
	b.no(err, "person_exists")
	code := desk.Code(l.Secret, b.now)
	for range 5 {
		_, err = b.s.SignIn(b.ctx, "lou@cedar.example", "wrong", code)
		b.no(err, "sign_in")
	}
	_, err = b.s.SignIn(b.ctx, "lou@cedar.example", l.Password, code)
	b.no(err, "locked")
	b.now = b.now.Add(16 * time.Minute)
	code = desk.Code(l.Secret, b.now)
	token, err := b.s.SignIn(b.ctx, "LOU@cedar.example", l.Password, code)
	b.ok(err)
	_, err = b.s.SignIn(b.ctx, "lou@cedar.example", l.Password, code)
	b.no(err, "sign_in") // a code works once
	p, _ := b.s.Who(b.ctx, token)
	if p == nil || p.Agency != "AG01" || p.Facility != b.cedar.Facility {
		t.Fatalf("a lead made a login somewhere else: %+v", p)
	}
	b.no(b.s.RemovePerson(b.ctx, nil, b.cedar, "", b.maple.ID), "not_found")
	b.no(b.s.RemovePerson(b.ctx, nil, b.cedar, "", b.cedar.ID), "yourself")
	b.ok(b.s.RemovePerson(b.ctx, nil, b.cedar, "", p.ID))
	if p, _ := b.s.Who(b.ctx, token); p != nil {
		t.Error("still signed in after the login was shut")
	}
	_, err = b.s.SignIn(b.ctx, "lou@cedar.example", l.Password, desk.Code(l.Secret, b.now.Add(time.Minute)))
	b.no(err, "sign_in")
}

// Nobody sees anything of another agency or facility.
func TestApart(t *testing.T) {
	b := open(t)
	id := b.order(b.cedar, b.input("Ada Sample", 4))
	_, err := b.s.One(b.ctx, b.maple, id)
	b.no(err, "not_found")
	b.no(b.s.Order(b.ctx, b.maple, id, 1), "not_found")
	b.no(b.s.Cancel(b.ctx, b.maple, id, "Mine now"), "not_found")
	c, err := b.s.Choices(b.ctx, b.maple)
	b.ok(err)
	if len(c.Patients) != 0 {
		t.Error("the other facility's patients:", c.Patients)
	}
	for _, o := range []*desk.Office{nil, {ID: "x"}, {ID: "x", Look: []string{"AG02"}, Work: []string{"AG02"}, Manage: []string{"AG02"}}} {
		if _, err := b.s.Board(b.ctx, o, "AG01"); !errors.Is(err, desk.ErrNotFound) {
			t.Error(o, err)
		}
		if _, err := b.s.OfficeOne(b.ctx, o, "AG01", id); !errors.Is(err, desk.ErrNotFound) {
			t.Error(o, err)
		}
	}
	reader := &desk.Office{ID: "r", Look: []string{"*"}}
	if err := b.s.AddTry(b.ctx, reader, "AG01", b.one(id).Cert.ID, "phone", "Dana", "No answer"); !errors.Is(err, desk.ErrNotAllowed) {
		t.Error(err)
	}
	if _, err := b.s.AddFacility(b.ctx, reader, "AG01", "PLC-MERCY", ""); !errors.Is(err, desk.ErrNotAllowed) {
		t.Error(err)
	}
	b.ok(b.s.In(b.ctx, "AG02", func(x *desk.Tx) error {
		for _, table := range []string{"orders", "patients", "facilities", "statements", "answers", "rides", "tries", "physicians", "log"} {
			var n int
			if err := x.QueryRow(b.ctx, "SELECT count(*) FROM "+table+" WHERE agency_id='AG01'").Scan(&n); err != nil || n != 0 {
				t.Errorf("AG02 sees %d rows of %s: %v", n, table, err)
			}
		}
		return nil
	}))
	for _, table := range []string{"log", "answers", "tries"} {
		if err := b.s.In(b.ctx, "AG01", func(x *desk.Tx) error { _, err := x.Exec(b.ctx, "DELETE FROM "+table); return err }); err == nil {
			t.Error(table, "can be emptied")
		}
	}
	x, _ := json.Marshal(b.one(id).Agency)
	if !strings.Contains(string(x), `"agency_id":"AG01"`) {
		t.Error(string(x))
	}
}
