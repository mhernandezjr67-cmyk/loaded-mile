package desk_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/intake/care"
	"loadedmile/intake/desk"
	"loadedmile/intake/fake"
	"loadedmile/intake/score"
)

// clean gives an empty desk on the database named by INTAKE_TEST_DB. What is in its
// intake schema is lost.
func clean(t *testing.T) *desk.Desk {
	t.Helper()
	dsn := os.Getenv("INTAKE_TEST_DB")
	if dsn == "" {
		t.Skip("INTAKE_TEST_DB is not set, so the tests that need PostgreSQL did not run")
	}
	ctx := context.Background()
	d, err := desk.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, "DROP SCHEMA intake CASCADE"); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if d, err = desk.Open(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func TestTrial(t *testing.T) {
	r, err := score.Run(context.Background(), clean(t), 600, 11)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() {
		b, _ := json.MarshalIndent(r, "", " ")
		t.Fatalf("%s", b)
	}
}

type bench struct {
	t *testing.T
	d *desk.Desk
	a *fake.Agency
	x *fake.Trip
}

// one makes an agency with one clean emergency trip that is not here yet.
func one(t *testing.T) *bench {
	d := clean(t)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	d.Now = func() time.Time { return now }
	set := fake.Make(200, 5)
	b := &bench{t: t, d: d, a: set.Agencies[0]}
	for _, x := range set.Trips {
		if x.Agency == b.a && x.Mess == "" && x.Outcome == "carried" && x.Service == "2205001" {
			b.x = x
			break
		}
	}
	ctx := context.Background()
	if err := d.SaveAgency(ctx, desk.Settings{Agency: care.Agency{AgencyID: b.a.ID, Name: "One", State: "TX", StateNumbers: []string{b.a.Number}, TimeZone: b.a.Zone}}, "test"); err != nil {
		t.Fatal(err)
	}
	b.send(b.a.Lists())
	return b
}

func (b *bench) send(body []byte) *desk.Receipt {
	b.t.Helper()
	r, err := b.d.Receive(context.Background(), desk.Incoming{Channel: "upload", Sender: "test", Name: "x.xml", Agency: b.a.ID, Body: body})
	if err != nil {
		b.t.Fatal(err)
	}
	return r
}

func (b *bench) report(x *fake.Trip) *desk.Receipt {
	return b.send(fake.Write(b.a, []*fake.Trip{x}, nil))
}

func (b *bench) trip(id string) (*desk.TripPage, *care.Chart) {
	b.t.Helper()
	p, err := b.d.Trip(context.Background(), b.a.ID, id)
	if err != nil {
		b.t.Fatal(err)
	}
	c := &care.Chart{}
	if err := json.Unmarshal(p.Chart, c); err != nil {
		b.t.Fatal(err)
	}
	return p, c
}

func (b *bench) reply(id string, a desk.Reply) error {
	if a.Basis == "" {
		a.Basis = "called the station"
	}
	return b.d.Reply(context.Background(), b.a.ID, id, a, "R. Quill")
}

func (b *bench) feed() []string {
	l, err := b.d.Feed(context.Background(), b.a.ID, 0, 100)
	if err != nil {
		b.t.Fatal(err)
	}
	out := []string{}
	for _, x := range l {
		out = append(out, x.TripID+" "+x.Kind)
	}
	return out
}

func (b *bench) want(what string, got, want any) {
	b.t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		b.t.Errorf("%s: %v, should be %v", what, got, want)
	}
}

func TestCorrectionAfterBilling(t *testing.T) {
	b := one(t)
	id := b.report(b.x).Reports[0].TripID
	b.want("first", b.feed(), []string{id + " new"})
	b.want("again", b.report(b.x).Code, "repeated")

	fixed := *b.x
	fixed.Miles += 10
	b.want("corrected", b.report(&fixed).Reports[0].Result, "corrected")
	p, _ := b.trip(id)
	b.want("status", p.Status, desk.Changed)
	b.want("differences", len(p.Differences), 1)
	b.want("nothing went out by itself", len(b.feed()), 1)

	// Billing's own door still shows what billing has.
	doc, err := b.d.AsChartingTrip(context.Background(), b.a.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	b.want("charting's shape", string(js(doc["loaded_miles"])), fmt.Sprintf("%g", float64(b.x.Miles)/10))

	if err := b.reply(id, desk.Reply{Action: "send_change"}); err != nil {
		t.Fatal(err)
	}
	b.want("sent on", b.feed(), []string{id + " new", id + " changed"})
	p, _ = b.trip(id)
	b.want("status after", p.Status, desk.Released)

	// A change nobody wants stays away, until the report changes once more.
	fixed.Miles += 10
	b.report(&fixed)
	if err := b.reply(id, desk.Reply{Action: "refuse_change"}); err != nil {
		t.Fatal(err)
	}
	p, _ = b.trip(id)
	b.want("refused", p.Status, desk.Released)
	fixed.Miles += 10
	b.report(&fixed)
	p, _ = b.trip(id)
	b.want("another change", p.Status, desk.Changed)
	if err := b.reply(id, desk.Reply{Action: "set_aside"}); err != nil {
		t.Fatal(err)
	}
	b.want("taken back", b.feed(), []string{id + " new", id + " changed", id + " withdrawn"})
	if err := b.reply(id, desk.Reply{Action: "bring_back"}); err != nil {
		t.Fatal(err)
	}
	b.want("brought back", b.feed()[3], id+" new")
}

func js(v any) []byte { b, _ := json.Marshal(v); return b }

func TestAnswers(t *testing.T) {
	b := one(t)
	x := *b.x
	x.Birth = "2027-05-05"
	id := b.report(&x).Reports[0].TripID
	p, c := b.trip(id)
	b.want("waits", p.Status, desk.Waiting)
	b.want("question", c.Questions[0].Code, "birth_date")
	set := func(field, value string) error {
		return b.reply(id, desk.Reply{Action: "set", Code: "birth_date", Field: field, Value: json.RawMessage(value)})
	}
	for _, bad := range [][2]string{{"patient.birth_date", `"1950-13-01"`}, {"patient.birth_date", `12`}, {"trip_id", `"x"`}, {"payers", `[]`}, {"patient.nothing", `"x"`}, {"outcome", `"flown"`}, {"origin.kind", `"castle"`}} {
		if err := set(bad[0], bad[1]); err == nil {
			t.Errorf("%s = %s was taken", bad[0], bad[1])
		}
	}
	if err := b.d.Reply(context.Background(), b.a.ID, id, desk.Reply{Action: "keep", Code: "birth_date", Basis: "  "}, "R. Quill"); err == nil {
		t.Error("an answer without a basis was taken")
	}
	if err := set("patient.birth_date", `"1950-05-05"`); err != nil {
		t.Fatal(err)
	}
	p, c = b.trip(id)
	b.want("handed on", p.Status, desk.Released)
	b.want("birth date", c.Trip.Patient.BirthDate, "1950-05-05")
	s := c.Sources["patient.birth_date"]
	b.want("who said so", s[len(s)-1].Title, "Set by R. Quill")

	// The answer lives on when another fact is corrected.
	x.Member += "7"
	b.report(&x)
	_, c = b.trip(id)
	b.want("still there", c.Trip.Patient.BirthDate, "1950-05-05")
	// When the report corrects the same fact to something else, a person decides.
	x.Birth = "1951-06-06"
	b.report(&x)
	p, c = b.trip(id)
	b.want("asks again", c.Questions[0].Code, "report_disagrees")
	b.want("does not go out", p.Status, desk.Changed)
	if err := b.reply(id, desk.Reply{Action: "send_change"}); err == nil {
		t.Error("a change went out with an open question")
	}
	if err := b.reply(id, desk.Reply{Action: "set", Code: "report_disagrees", Field: "patient.birth_date", Value: json.RawMessage(`"1951-06-06"`)}); err != nil {
		t.Fatal(err)
	}
	_, c = b.trip(id)
	b.want("settled", len(c.Questions), 0)
	b.want("new date", c.Trip.Patient.BirthDate, "1951-06-06")
}

func TestOneAnswerAboutAPlaceSettlesEveryTrip(t *testing.T) {
	b := one(t)
	ids := []string{}
	for i := range 3 {
		x := *b.x
		x.Number, x.UUID, x.Run = fmt.Sprintf("P-%d", i), fmt.Sprintf("00000000-0000-4000-8000-00000000000%d", i), fmt.Sprintf("P%d", i)
		x.To = &b.a.Places[5]
		ids = append(ids, b.report(&x).Reports[0].TripID)
	}
	b.want("none went on", len(b.feed()), 0)
	_, c := b.trip(ids[0])
	place := care.Place{Name: c.Trip.Destination.Name, Kind: "custodial_facility", Address: c.Trip.Destination.Address}
	if err := b.reply(ids[0], desk.Reply{Action: "keep", Code: "place_kind"}); err == nil {
		t.Error("an unknown building was left unknown")
	}
	if err := b.reply(ids[0], desk.Reply{Action: "set", Code: "place_kind", Place: &place}); err != nil {
		t.Fatal(err)
	}
	b.want("all went on", len(b.feed()), 3)
	// The agency's next list still says "nursing home". What the person said stays.
	b.send(b.a.Lists())
	s, err := b.d.Settings(context.Background(), b.a.ID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Places, func(p care.Place) bool { return p.Name == place.Name })
	b.want("kind", s.Places[i].Kind, "custodial_facility")
}

// A product that makes a new UUID for every export and corrects the name in between
// must not turn one trip into two claims.
func TestNewUUIDAndNewName(t *testing.T) {
	b := one(t)
	id := b.report(b.x).Reports[0].TripID
	x := *b.x
	x.UUID, x.Last = "00000000-0000-4000-8000-000000000001", "Corrected"
	r := b.report(&x)
	other := r.Reports[0].TripID
	b.want("kept apart", id != other, true)
	b.want("held", r.Reports[0].Status, desk.Waiting)
	b.want("billed once", b.feed(), []string{id + " new"})
	_, c := b.trip(other)
	b.want("question", c.Questions[0].Code, "number_used_twice")
	if err := b.reply(other, desk.Reply{Action: "set_aside"}); err != nil {
		t.Fatal(err)
	}
	p, _ := b.trip(id)
	b.want("the first one stands", p.Status, desk.Released)
}

// A trip that went on without the other rider's report is not called back when the
// same report comes again.
func TestWaitingForTheOtherReportEnds(t *testing.T) {
	b := one(t)
	x := *b.x
	x.Riders = 2
	r := b.report(&x)
	id := r.Reports[0].TripID
	b.want("waits first", r.Reports[0].Status, desk.Waiting)
	now := b.d.Now()
	b.d.Now = func() time.Time { return now.Add(25 * time.Hour) }
	if _, _, err := b.d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.want("then goes on", b.feed(), []string{id + " new"})
	x.UUID = "00000000-0000-4000-8000-000000000009" // a new number for the same content
	b.want("again", b.report(&x).Code, "repeated")
	x.Words += " Spelling."
	b.report(&x)
	p, _ := b.trip(id)
	b.want("still with billing", p.Status, desk.Released)
}

func TestPrivateNumbersAreNotKept(t *testing.T) {
	b := one(t)
	r := b.report(b.x)
	f, err := b.d.File(context.Background(), b.a.ID, r.FileID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(f), "000112222") {
		t.Error("the Social Security number was kept in the file")
	}
	var n int
	if err := b.d.DB.QueryRow(context.Background(), "SELECT count(*) FROM intake.trip WHERE chart::text LIKE '%000112222%'").Scan(&n); err != nil || n != 0 {
		t.Errorf("the Social Security number is in %d trips, %v", n, err)
	}
	for _, table := range []string{"log", "report", "feed"} {
		if _, err := b.d.DB.Exec(context.Background(), "DELETE FROM intake."+table); err == nil {
			t.Errorf("a line of %s could be deleted", table)
		}
	}
}

func TestRunsAlwaysAddUp(t *testing.T) {
	b := one(t)
	ctx := context.Background()
	b.report(b.x)
	day := b.x.Sent.Format(time.DateOnly)
	runs := []desk.Run{{Number: b.x.Run, Unit: "whatever", Date: day, SentAt: b.x.Sent.Format(time.RFC3339)}, {Number: "GONE", Date: "2026-12-29"}, {Number: "SOON", Date: "2026-12-31", SentAt: "2026-12-31T04:00"}, {Number: "OFF", Date: "2026-12-01", Cancelled: true}}
	for range 2 {
		if _, err := b.d.SaveRuns(ctx, b.a.ID, runs, "dispatch"); err != nil {
			t.Fatal(err)
		}
	}
	s, err := b.d.Summary(ctx, b.a.ID)
	if err != nil {
		t.Fatal(err)
	}
	b.want("runs", s.Runs, map[string]int{"reported": 1, "late": 1, "not_yet_due": 1, "cancelled": 1, "excused": 0})
	if _, _, err := b.d.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	m, err := b.d.Messages(ctx, b.a.ID)
	if err != nil || len(m) != 1 || !strings.Contains(string(m[0].Body), "GONE") {
		t.Errorf("the daily note: %v %v", m, err)
	}
	late, err := b.d.Runs(ctx, b.a.ID, "late", 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.d.Excuse(ctx, b.a.ID, late[0].Key, "a training run", "R. Quill"); err != nil {
		t.Fatal(err)
	}
	if s, err = b.d.Summary(ctx, b.a.ID); err != nil {
		t.Fatal(err)
	}
	b.want("excused", s.Runs["excused"], 1)
	b.want("late", s.Runs["late"], 0)
}

func TestDropFolder(t *testing.T) {
	b := one(t)
	dir := t.TempDir()
	in := dir + "/" + b.a.ID
	if err := os.MkdirAll(in, 0o755); err != nil {
		t.Fatal(err)
	}
	old := b.d.Now().Add(-time.Hour)
	put := func(name string, body []byte, at time.Time) {
		if err := os.WriteFile(in+"/"+name, body, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(in+"/"+name, at, at); err != nil {
			t.Fatal(err)
		}
	}
	good := fake.Write(b.a, []*fake.Trip{b.x}, nil)
	put("good.xml", good, old)
	put("half.xml", good[:len(good)/2], old)
	put("arriving.xml", good, b.d.Now().Add(-5*time.Second))
	if err := b.d.Collect(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	names := func(d string) string {
		l, _ := os.ReadDir(in + "/" + d)
		out := []string{}
		for _, e := range l {
			if !e.IsDir() && !strings.HasSuffix(e.Name(), ".json") {
				out = append(out, e.Name()[strings.LastIndex(e.Name(), "-")+1:])
			}
		}
		return strings.Join(out, " ")
	}
	b.want("done", names("done"), "good.xml")
	b.want("problems", names("problems"), "half.xml")
	b.want("left alone", names("."), "arriving.xml")
	b.want("trip", len(b.feed()), 1)
}
