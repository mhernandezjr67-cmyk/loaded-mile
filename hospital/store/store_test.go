package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/hospital/fake"
	"loadedmile/hospital/fhir"
	"loadedmile/hospital/hl7"
	"loadedmile/hospital/match"
	"loadedmile/hospital/visit"
)

var now = time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)

func stb(t *testing.T) (*Store, context.Context, *visit.Hospital) {
	s, ctx := db(t)
	s.Now = func() time.Time { return now }
	h := &visit.Hospital{HospitalID: "STB", Name: "St. Brendan", Senders: []string{"stb"}}
	if err := s.SaveHospital(ctx, h, 0, "test"); err != nil {
		t.Fatal(err)
	}
	return s, ctx, h
}

var control int

func msg(event, at, mrn, name, born, visitNo, class string, more ...string) string {
	control++
	return strings.Join(append([]string{fmt.Sprintf(`MSH|^~\&|EPIC|STB|LM|BAY|%s||ADT^%s|C%05d|P|2.5.1`, at, event, control), "EVN|" + event + "|" + at,
		"PID|1||" + mrn + "^^^STB^MR||" + name + "||" + born + "|F", "PV1|1|" + class + "|||||||||||||||||" + visitNo}, more...), "\r")
}

func send(t *testing.T, s *Store, ctx context.Context, h *visit.Hospital, text string) Took {
	t.Helper()
	m, err := hl7.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	k, err := s.Message(ctx, h, m)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func ride(version int64, change func(*match.Trip)) []match.Trip {
	t := match.Trip{AgencyID: "BAY", TripID: "T1", Version: version, HospitalID: "STB", Way: "to", Date: "2026-12-20", At: "2026-12-20T14:20:00-06:00", Patient: match.Patient{Last: "Ravenel", First: "Minerva", DOB: "1943-06-19", Sex: "F"}}
	if change != nil {
		change(&t)
	}
	return []match.Trip{t}
}

func look(t *testing.T, s *Store, ctx context.Context) *Item {
	t.Helper()
	it, err := s.Trip(ctx, "BAY", "T1")
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func TestNewsAndMerge(t *testing.T) {
	s, ctx, h := stb(t)
	const ins = "IN1|1|M||Medicare||||||||||||Ravenel^Minerva|SEL|||||||||||||||||||1EG4TE5MK73"
	// The hospital is first, then the trip; and what comes later is news.
	first := msg("A04", "20261220142800", "778812", "Ravenel^Minerva", "19430619", "V100", "E")
	if k := send(t, s, ctx, h, first); k.What != "kept" || k.Trips != 0 {
		t.Fatal(k)
	}
	if p, err := s.Trips(ctx, ride(1, nil), "app"); err != nil || p[0].State != "tied" {
		t.Fatal(p, err)
	}
	if k := send(t, s, ctx, h, first); k.What != "again" {
		t.Fatal("the same message twice", k)
	}
	if k := send(t, s, ctx, h, msg("A08", "20261220150000", "778812", "Ravenel^Minerva", "19430619", "V100", "E", ins)); k.Trips != 1 {
		t.Fatal(k)
	}
	if k := send(t, s, ctx, h, msg("A08", "20261220151000", "778812", "Ravenel^Minerva", "19430619", "V100", "E", ins)); k.Trips != 0 {
		t.Fatal("nothing new is no news", k)
	}
	send(t, s, ctx, h, strings.Join(strings.Split(msg("A40", "20261220160000", "550001", "Ravenel^Minerva", "19430619", "", ""), "\r")[:3], "\r")+"\rMRG|778812^^^STB^MR")
	if k := send(t, s, ctx, h, msg("A06", "20261220170000", "550001", "Ravenel^Minerva", "19430619", "V100", "I")); k.Trips != 1 {
		t.Fatal("after the merge", k)
	}
	it := look(t, s, ctx)
	a := it.Answer
	if a.PatientNumber != "550001" || a.Version != 4 || a.ForCoverage.Member != "1EG4TE5MK73" || a.ForCoverage.Payer != "Medicare" || len(a.ForFacilities) != 1 || a.ForFacilities[0].From != "2026-12-20" {
		b, _ := json.Marshal(a)
		t.Fatal(string(b))
	}
	news, err := s.News(ctx, "", 0, 100)
	if err != nil || len(news) != 4 || news[3].Seq != 4 || news[3].Answer.Version != 4 {
		t.Fatal(len(news), err)
	}
	if n, _ := s.News(ctx, "OTHER", 0, 100); len(n) != 0 {
		t.Fatal("news for another agency")
	}
	// The admission was somebody else's: the crew had written the wrong patient.
	if p, err := s.Trips(ctx, ride(2, func(t *match.Trip) { t.Patient.First, t.Patient.DOB = "Marisol", "1971-02-03" }), "app"); err != nil || p[0].State != "waiting" {
		t.Fatal(p, err)
	}
	if a := look(t, s, ctx).Answer; a.Tied || a.Why == "" || a.Patient != nil || len(a.Insurance) != 0 || a.Version != 5 {
		t.Fatalf("%+v", a)
	}
	if p, err := s.Trips(ctx, ride(1, nil), "app"); err != nil || p[0].State != "old" {
		t.Fatal("an old version", p, err)
	}
	var prob Problem
	if _, err := s.Trips(ctx, ride(2, nil), "app"); !errors.As(err, &prob) || prob.Code != "same_version" {
		t.Fatal(err)
	}
	if p, err := s.Trips(ctx, ride(3, func(t *match.Trip) { t.Cancelled = true }), "app"); err != nil || p[0].State != "cancelled" {
		t.Fatal(p, err)
	}
}

func TestAPersonDecides(t *testing.T) {
	s, ctx, h := stb(t)
	send(t, s, ctx, h, msg("A04", "20261220142800", "1", "Ravenel^Minerva", "19430618", "V1", "E"))
	send(t, s, ctx, h, msg("A04", "20261220143300", "2", "Ravenell^Minnie", "19430619", "V2", "E"))
	send(t, s, ctx, h, msg("A04", "20261220143300", "3", "Quill^Otis", "19501112", "V3", "E"))
	if p, err := s.Trips(ctx, ride(1, nil), "app"); err != nil || p[0].State != "asking" {
		t.Fatal(p, err)
	}
	it := look(t, s, ctx)
	if len(it.Candidates) == 0 || len(it.Candidates) > 2 {
		t.Fatalf("%+v", it.Candidates)
	}
	one := it.Candidates[0].Key
	it, err := s.Decide(ctx, "BAY", "T1", one, false, "Ana")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range it.Candidates {
		if c.Key == one {
			t.Fatal("asked again after a no")
		}
	}
	if it, err = s.Decide(ctx, "BAY", "T1", one, true, "Ana"); err != nil || it.State != "tied" || it.Answer.By != "person" {
		t.Fatalf("%v %+v", err, it)
	}
	// A person's word outlives a new version of the trip, and a new number at the hospital.
	if p, err := s.Trips(ctx, ride(2, func(t *match.Trip) { t.Patient.Phone = "713-555-0100" }), "app"); err != nil || p[0].State != "tied" {
		t.Fatal(p, err)
	}
	old := it.Answer.VisitNumber
	m := msg("A42", "20261220190000", it.Answer.PatientNumber, "Ravenel^Minerva", "19430618", "V9", "E", "MRG|||||"+old)
	send(t, s, ctx, h, m)
	if a := look(t, s, ctx).Answer; !a.Tied || a.VisitNumber != "V9" || a.By != "person" {
		t.Fatalf("%+v", a)
	}
	if it, err = s.Decide(ctx, "BAY", "T1", "", false, "Ana"); err != nil || it.State != "asking" || it.Answer.Tied {
		t.Fatalf("taken back: %v %+v", err, it)
	}
	if _, err = s.Decide(ctx, "BAY", "T1", "00", true, "Ana"); err == nil {
		t.Fatal("a visit that is not there")
	}
	if len(it.Log) < 5 || it.Log[0].By != "Ana" && it.Log[1].By != "Ana" {
		t.Fatalf("%+v", it.Log)
	}
	// Nothing about anybody stands open in the database.
	var n int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM hospital.event WHERE encode(body, 'escape') ~* 'quill|ravenel|1950' `).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestManyAtOnce(t *testing.T) {
	s, ctx, h := stb(t)
	var texts []string
	var trips []match.Trip
	for i := range 30 {
		name, born := fmt.Sprintf("Ravenel%c%c^Minerva", 'a'+i%6, 'a'+i/6), fmt.Sprintf("19430%d%02d", 1+i%9, 1+i%28)
		mrn, v := fmt.Sprint(1000+i), fmt.Sprintf("V%d", i)
		texts = append(texts, msg("A04", "20261220142800", mrn, name, born, v, "E"), msg("A06", "20261220152800", mrn, name, born, v, "I"), msg("A03", "20261221102800", mrn, name, born, v, "I"))
		r := ride(1, func(t *match.Trip) {
			t.TripID, t.Patient.Last, t.Patient.DOB = fmt.Sprintf("T%d", i), fmt.Sprintf("Ravenel%c%c", 'a'+i%6, 'a'+i/6), born[:4]+"-"+born[4:6]+"-"+born[6:]
		})
		trips = append(trips, r...)
	}
	var wg sync.WaitGroup
	for k := range 6 {
		wg.Go(func() {
			for i := range texts {
				m, _ := hl7.Parse([]byte(texts[(i*7+k*13)%len(texts)]))
				if _, err := s.Message(ctx, h, m); err != nil {
					t.Error(err)
				}
			}
		})
		wg.Go(func() {
			for i := range trips {
				if _, err := s.Trips(ctx, trips[(i*7+k)%len(trips):][:1], "app"); err != nil {
					t.Error(err)
				}
			}
		})
	}
	var seen []int64
	stop := make(chan bool)
	wait := make(chan bool)
	go func() { // a reader that follows the news misses nothing
		defer close(wait)
		var at int64
		for last := false; ; {
			l, err := s.News(ctx, "", at, 10)
			if err != nil {
				t.Error(err)
				return
			}
			for _, n := range l {
				seen = append(seen, n.Seq)
				at = n.Seq
			}
			if len(l) == 0 {
				if last {
					return
				}
				select {
				case <-stop:
					last = true
				case <-time.After(time.Millisecond):
				}
			}
		}
	}()
	wg.Wait()
	close(stop)
	<-wait
	for i, n := range seen {
		if n != int64(i+1) {
			t.Fatalf("news %d is missing", i+1)
		}
	}
	l, n, err := s.List(ctx, "BAY", "tied", "", 500)
	if err != nil || n != 30 {
		t.Fatal(n, err)
	}
	for _, it := range l {
		if it.Answer.Status != "left" || len(it.Answer.ForFacilities) != 1 {
			t.Errorf("%s: %+v", it.Trip.TripID, it.Answer)
		}
	}
}

func TestQuestions(t *testing.T) {
	s, ctx, _ := stb(t)
	k, err := fhir.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	srv := fake.NewServer("lm", k.JWKS())
	defer srv.Close()
	srv.Add(`{"resourceType":"Patient","id":"p1","name":[{"family":"Ravenel","given":["Minerva"]}],"birthDate":"1943-06-19","gender":"female"}`,
		`{"resourceType":"Encounter","id":"e1","status":"in-progress","subject":{"reference":"Patient/p1"},"class":{"code":"EMER"},"period":{"start":"2026-12-20T14:28:00-06:00"}}`)
	h := &visit.Hospital{HospitalID: "HPH", Name: "Harbor Point", FHIR: &visit.FHIR{URL: srv.URL + "/r4/", ClientID: "lm"}}
	if err := s.SaveHospital(ctx, h, 0, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Trips(ctx, ride(1, func(t *match.Trip) { t.HospitalID = "HPH" }), "app"); err != nil {
		t.Fatal(err)
	}
	c, rest := fhir.New(k), map[string]time.Time{}
	srv.Busy = 1
	if n, err := s.Question(ctx, c, rest); err != nil || n != 0 || !rest["HPH"].Equal(now.Add(2*time.Minute)) {
		t.Fatal(n, err, rest)
	}
	s.Now = func() time.Time { return now.Add(3 * time.Minute) }
	if n, err := s.Question(ctx, c, rest); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if it := look(t, s, ctx); it.State != "tied" || it.Answer.Status != "here" || it.Answer.InsuranceKnown {
		n, _, _ := s.Lines(ctx)
		t.Fatalf("%s %+v %+v", it.State, it.Answer, n)
	}
	if n, _ := s.Question(ctx, c, rest); n != 0 {
		t.Fatal("asked again at once")
	}
	srv.Add(`{"resourceType":"Coverage","id":"c1","status":"active","beneficiary":{"reference":"Patient/p1"},"subscriberId":"1EG4-TE5-MK73","payor":[{"display":"Medicare"}]}`)
	s.Now = func() time.Time { return now.Add(13 * time.Hour) }
	c.Now = s.Now
	if n, err := s.Question(ctx, c, rest); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if a := look(t, s, ctx).Answer; a.ForCoverage.Member != "1EG4TE5MK73" || a.Version != 2 {
		t.Fatalf("%+v", a)
	}
}

func TestKeyAndTheLines(t *testing.T) {
	s, ctx, h := stb(t)
	other, _ := NewSeal([]byte(strings.Repeat("k", 32)))
	if _, err := Open(ctx, s.DB.Config().ConnString(), other); err == nil || !strings.Contains(err.Error(), "key") {
		t.Fatal(err)
	}
	send(t, s, ctx, h, msg("A20", "20261221100000", "1", "A^B", "", "V1", "E"))
	if k := send(t, s, ctx, h, "MSH|^~\\&|EPIC|STB|||20261221||ADT^A08|9|P|2.5\rPV1|1|E"); k.What != "bad" {
		t.Fatal(k)
	}
	if err := s.Stranger(ctx, "WHO|KNOWS"); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return now.Add(20 * time.Hour) }
	l, strange, err := s.Lines(ctx)
	if err != nil || len(l) != 1 || len(strange) != 1 || strange[0] != "WHO|KNOWS" {
		t.Fatal(l, strange, err)
	}
	if p := strings.Join(l[0].Problems, " "); !strings.Contains(p, "20 hours") || !strings.Contains(p, "PID") {
		t.Fatal(p)
	}
	for _, x := range []*visit.Hospital{{HospitalID: "X"}, {HospitalID: "X", Name: "X", Zone: "Mars"}, {HospitalID: "X", Name: "X", MemberID: "IN1-3"}, {HospitalID: "X", Name: "X", Senders: []string{"STB"}},
		{HospitalID: "X", Name: "X", Plans: map[string]visit.Plan{"A": {Name: "A", Kind: "gold"}}}, {HospitalID: "X", Name: "X", FHIR: &visit.FHIR{URL: "http://fhir.example.com/r4", ClientID: "x"}}} {
		if err := s.SaveHospital(ctx, x, 0, "test"); err == nil {
			t.Errorf("%+v was saved", x)
		}
	}
}
