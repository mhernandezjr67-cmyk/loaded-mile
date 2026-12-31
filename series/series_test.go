package series

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

const today = "2026-12-30"

func sample(t testing.TB) Case {
	t.Helper()
	b, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	q, err := Read(b)
	if err != nil {
		t.Fatal(err)
	}
	return q.Cases[0]
}

func look(t testing.TB, c Case, on string) *Result {
	t.Helper()
	r, err := Look(c, on)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// trips makes round trips on the days named, done until today.
func trips(days ...string) (list []Ride) {
	for i, d := range days {
		status := "done"
		if d > today {
			status = "planned"
		}
		list = append(list,
			Ride{TripID: fmt.Sprintf("A%d", i), ServiceDate: d, PickupTime: "06:00", From: "HOME", To: "DIAL", HCPCS: "A0428", Scheduled: true, Status: status},
			Ride{TripID: fmt.Sprintf("B%d", i), ServiceDate: d, PickupTime: "11:00", From: "DIAL", To: "HOME", HCPCS: "A0428", Scheduled: true, Status: status})
	}
	return list
}

func TestRepeating(t *testing.T) {
	oneWay := func(days ...string) (list []Ride) {
		for i, x := range trips(days...) {
			if i%2 == 0 {
				list = append(list, x)
			}
		}
		return list
	}
	for _, c := range []struct {
		name  string
		rides []Ride
		since string
	}{
		{"three in ten days", trips("2026-12-01", "2026-12-05", "2026-12-10"), "2026-12-01"},
		{"three in eleven days", trips("2026-12-01", "2026-12-05", "2026-12-11"), ""},
		{"one a week for three weeks", trips("2026-12-01", "2026-12-08", "2026-12-15"), "2026-12-01"},
		{"a week left out", trips("2026-12-01", "2026-12-08", "2026-12-22"), ""},
		{"two in one week, none in the next", trips("2026-12-01", "2026-12-04", "2026-12-15"), ""},
		{"two trips", trips("2026-12-01", "2026-12-02"), ""},
		{"only one way", oneWay("2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04"), ""},
		{"an older trip does not belong", trips("2026-10-01", "2026-12-01", "2026-12-03", "2026-12-05"), "2026-12-01"},
		{"three on one day", append(trips("2026-12-01", "2026-12-01"), trips("2026-12-01")[0], trips("2026-12-01")[1]), "2026-12-01"},
	} {
		for i := range c.rides {
			c.rides[i].TripID = fmt.Sprint(i)
		}
		x := sample(t)
		x.Requests, x.Rides = nil, c.rides
		if r := look(t, x, today); r.Since != c.since || r.Repeating != (c.since != "") {
			t.Errorf("%s: %q %s", c.name, r.Since, r.Why)
		}
	}
	for name, change := range map[string]func(*Ride){
		"cancelled":     func(r *Ride) { r.Status = "cancelled" },
		"emergency":     func(r *Ride) { r.HCPCS = "A0429" },
		"not scheduled": func(r *Ride) { r.Scheduled = false },
	} {
		x := sample(t)
		x.Rides = trips("2026-12-01", "2026-12-05", "2026-12-10")
		change(&x.Rides[5])
		if look(t, x, today).Repeating {
			t.Errorf("%s rides count", name)
		}
	}
}

func billing(r *Result) string {
	var s []string
	for _, x := range r.Rides {
		s = append(s, x.Billing+strings.TrimPrefix(":"+x.Number, ":"))
	}
	return strings.Join(s, " ")
}

func approval(id, from, to string, n int) Request {
	return Request{RequestID: id, HCPCS: "A0428", StartDate: from, Rides: n, SentDate: "2026-12-01", Decision: "affirmed", DecidedOn: "2026-12-05", Number: "UTN" + strings.Repeat("0", 10) + id, From: from, To: to, RidesGiven: n}
}

func TestBilling(t *testing.T) {
	base := sample(t)
	base.Rides = trips("2026-12-14", "2026-12-16", "2026-12-18", "2026-12-21", "2026-12-23")
	const free = "free free free free free free "
	const one, two = "approvedUTN00000000001", "approvedUTN00000000002"
	for _, c := range []struct {
		name   string
		change func(*Case)
		want   string
	}{
		{"nothing asked", func(c *Case) { c.Requests = nil }, free + "wait wait wait wait"},
		{"asked, no answer", nil, free + "wait wait wait wait"},
		{"approved", func(c *Case) { c.Requests = []Request{approval("1", "2026-12-21", "2027-02-18", 80)} }, free + one + " " + one + " " + one + " " + one},
		{"approved for three rides", func(c *Case) { c.Requests = []Request{approval("1", "2026-12-21", "2027-02-18", 3)} }, free + one + " " + one + " " + one + " wait"},
		{"approved until the 21st", func(c *Case) { c.Requests = []Request{approval("1", "2026-12-01", "2026-12-21", 80)} }, free + one + " " + one + " wait wait"},
		{"approved from the 23rd", func(c *Case) { c.Requests = []Request{approval("1", "2026-12-23", "2027-02-18", 80)} }, free + "wait wait " + one + " " + one},
		{"approved for another level", func(c *Case) {
			c.Requests = []Request{approval("1", "2026-12-21", "2027-02-18", 80)}
			c.Requests[0].HCPCS = "A0426"
		}, free + "wait wait wait wait"},
		{"the older approval first", func(c *Case) {
			c.Requests = []Request{approval("2", "2026-12-21", "2027-02-18", 80), approval("1", "2026-12-01", "2026-12-31", 2)}
		}, free + one + " " + one + " " + two + " " + two},
		{"the one that ends first, though it began later", func(c *Case) {
			c.Requests = []Request{approval("2", "2026-12-01", "2027-02-18", 80), approval("1", "2026-12-21", "2026-12-31", 2)}
		}, free + one + " " + one + " " + two + " " + two},
		{"a ride from long before", func(c *Case) {
			x := trips("2026-10-28")
			x[0].TripID, x[1].TripID = "X", "Y"
			c.Rides = append(c.Rides, x...)
			c.Certifications = append(c.Certifications, Certification{DocumentID: "OLD", SignedDate: "2026-10-01", SignerRole: "attending_physician"})
		}, "not_repeating not_repeating " + free + "wait wait wait wait"},
		{"cancelled approval", func(c *Case) {
			c.Requests = []Request{approval("1", "2026-12-21", "2027-02-18", 80)}
			c.Requests[0].Decision = "cancelled"
		}, free + "wait wait wait wait"},
		{"another company drove first", func(c *Case) {
			for i := range 6 {
				c.Rides[i].OtherSupplier = true
			}
		}, "wait wait wait wait"},
		{"another company drove once", func(c *Case) { c.Rides[0].OtherSupplier, c.Rides[1].OtherSupplier = true, true }, "free free free free wait wait wait wait"},
		{"signed after the ride", func(c *Case) { c.Certifications[0].SignedDate = "2026-12-15" }, "no_certification no_certification free free free free wait wait wait wait"},
		{"signed 60 days before", func(c *Case) { c.Certifications[0].SignedDate = "2026-10-24" }, free + "wait wait wait wait"},
		{"signed 61 days before the last", func(c *Case) { c.Certifications[0].SignedDate = "2026-10-23" }, free + "wait wait no_certification no_certification"},
		{"signed by a nurse", func(c *Case) { c.Certifications[0].SignerRole = "registered_nurse" }, strings.TrimSpace(strings.Repeat("no_certification ", 10))},
		{"belongs to a hospital", func(c *Case) { c.Agency.InstitutionBased = true }, strings.TrimSpace(strings.Repeat("no_number ", 10))},
		{"under fraud review", func(c *Case) { c.Agency.FraudReview = true }, strings.TrimSpace(strings.Repeat("no_number ", 10))},
		{"Medicare Advantage", func(c *Case) { c.Patient.MedicareAdvantage = true }, ""},
	} {
		x := base
		x.Rides = append([]Ride{}, base.Rides...)
		x.Certifications = append([]Certification{}, base.Certifications...)
		if c.change != nil {
			c.change(&x)
		}
		if got := billing(look(t, x, today)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	// A ride that cannot be billed gives its place in the approval back.
	x := base
	x.Requests = []Request{approval("1", "2026-12-21", "2027-02-18", 80)}
	x.Certifications = []Certification{{DocumentID: "PCS", SignedDate: "2026-12-22", SignerRole: "attending_physician"}}
	if a := look(t, x, today).Approvals[0]; a.Used != 2 || a.Left != 78 {
		t.Errorf("%+v", a)
	}
}

func jobs(r *Result) string {
	var s []string
	for _, w := range r.Work {
		s = append(s, w.What+" "+w.DueDate+map[bool]string{true: " late", false: ""}[w.Late])
	}
	return strings.Join(s, ", ")
}

func TestWork(t *testing.T) {
	c := sample(t) // three times a week until 2027-01-29, asked on 2026-12-16
	if got := jobs(look(t, c, today)); got != "chase_decision 2026-12-24 late" {
		t.Error(got)
	}
	c.Requests[0].SentDate = "2026-12-22"
	if got := jobs(look(t, c, today)); got != "chase_decision 2026-12-30" {
		t.Error(got)
	}
	c.Requests[0].SentDate = "2026-12-16"
	// The statement of December 11 is good until February 9.
	for i, d := range []string{"2027-02-08", "2027-02-10", "2027-02-12"} {
		x := trips(d)
		x[0].TripID, x[1].TripID = fmt.Sprint("X", i), fmt.Sprint("Y", i)
		c.Rides = append(c.Rides, x...)
	}
	if got := jobs(look(t, c, today)); got != "chase_decision 2026-12-24 late, certification 2027-01-27" {
		t.Error(got)
	}
	c.Certifications = append(c.Certifications, c.Certifications[0])
	c.Certifications[1].DocumentID, c.Certifications[1].SignedDate = "PCS-2", "2026-12-30"
	if got := jobs(look(t, c, today)); got != "chase_decision 2026-12-24 late" {
		t.Error(got)
	}
	// Approved until January 15: the next request is for the 18th, ten days ahead.
	c.Requests = []Request{approval("1", "2026-12-21", "2027-01-15", 80)}
	r := look(t, c, today)
	if got := jobs(r); got != "send_request 2027-01-08" || r.NewRequest.StartDate != "2027-01-18" || r.NewRequest.Rides != 18 || !r.NewRequest.Ready || r.NewRequest.Kind != "initial" {
		t.Errorf("%s %+v", got, r.NewRequest)
	}
	// The patient stops riding with us, and the approval blocks the next company.
	c = sample(t)
	c.Rides = trips("2026-12-14", "2026-12-16", "2026-12-18", "2026-12-21")
	c.Requests = []Request{approval("1", "2026-12-21", "2027-02-18", 80)}
	if got := jobs(look(t, c, today)); got != "cancel_approval 2026-12-30" {
		t.Error(got)
	}
}

func TestSmallPrint(t *testing.T) {
	// An approval that is over blocks nobody.
	c := sample(t)
	c.Rides = trips("2026-12-14", "2026-12-16", "2026-12-18")
	c.Requests = []Request{approval("1", "2026-11-01", "2026-12-29", 80)}
	if got := jobs(look(t, c, today)); got != "" {
		t.Error(got)
	}
	// Back after a month: is it still the same treatment?
	for last, ask := range map[string]bool{"2027-01-17": false, "2027-01-18": true} {
		c.Rides = trips("2026-12-14", "2026-12-16", "2026-12-18", last)
		r := look(t, c, today)
		if strings.Contains(r.Rides[6].Say, "same course of treatment") != ask || strings.Contains(r.Rides[7].Say, "same course of treatment") {
			t.Errorf("%s: %q", last, r.Rides[6].Say)
		}
	}
	// One earlier approval is not enough for 180 days.
	c = sample(t)
	c.Requests = []Request{approval("1", "2026-06-01", "2026-07-30", 80)}
	d := look(t, c, today).NewRequest
	if strings.Contains(strings.Join(d.Notes, ""), "approved twice") {
		t.Errorf("%q", d.Notes)
	}
	// A record cannot come from the future, and a ride after 60 days belongs to the next request.
	c.Records = append(c.Records, Record{DocumentID: "DOC-9", Date: "2027-01-05", FromClinician: true})
	x := trips("2027-02-18", "2027-02-19")
	for i := range x {
		x[i].TripID = fmt.Sprint("X", i)
	}
	c.Rides = append(c.Rides, x...)
	if d = look(t, c, today).NewRequest; d.Rides != 36+2 || len(d.Attach) != 2 {
		t.Errorf("%d rides, %q", d.Rides, d.Attach)
	}
}

func TestDraft(t *testing.T) {
	c := sample(t)
	c.Requests = nil
	d := look(t, c, today).NewRequest
	if d == nil || !d.Ready || d.StartDate != "2026-12-21" || d.EndDate != "2027-02-18" || d.Rides != 36 || d.SendTo.Fax != "833-200-9268" || !reflect.DeepEqual(d.Route, []string{"HOME-9 to DIAL-2", "DIAL-2 to HOME-9"}) || !reflect.DeepEqual(d.Attach, []string{"PCS-1", "DOC-7"}) {
		t.Errorf("%+v", d)
	}
	for want, change := range map[string]func(*Case){
		"Medicare number":        func(c *Case) { c.Patient.MedicareNumber = "" },
		"agency's NPI":           func(c *Case) { c.Agency.NPI = "1" },
		"garaged":                func(c *Case) { c.Agency.GaragedState = "" },
		"signed no more than 60": func(c *Case) { c.Certifications[0].SignerRole = "registered_nurse"; c.Rides[6].Status = "planned" },
		"credentials":            func(c *Case) { c.Certifications[0].Credentials = "" },
		"physician's NPI":        func(c *Case) { c.Certifications[0].SignerNPI = "" },
		"medical records":        func(c *Case) { c.Records[0].FromClinician = false },
	} {
		c := sample(t)
		c.Requests = nil
		change(&c)
		if d := look(t, c, today).NewRequest; d == nil || d.Ready || !strings.Contains(strings.Join(d.Missing, "; "), want) {
			t.Errorf("%s: %+v", want, d)
		}
	}
	for want, change := range map[string]func(*Case){
		"send everything again": func(c *Case) {
			c.Requests[0].Decision, c.Requests[0].Number, c.Requests[0].Reason = "non_affirmed", "UTN00000000009", "The statement was not signed"
		},
		"sent back unread":       func(c *Case) { c.Requests[0].Decision, c.Requests[0].Reason = "rejected", "No start date" },
		"dates overlap it":       func(c *Case) { c.Requests = []Request{approval("1", "2026-12-21", "2027-02-18", 4)} },
		"another ambulance comp": func(c *Case) { c.Requests = nil; c.Rides[0].OtherSupplier = true },
		"approved twice": func(c *Case) {
			c.Requests = []Request{approval("1", "2026-06-01", "2026-07-30", 80), approval("2", "2026-08-01", "2026-09-29", 80)}
		},
		"good for rides until 202": func(c *Case) { c.Requests = nil },
		"exactly 60 days old":      func(c *Case) { c.Requests = nil; c.Certifications[0].SignedDate = "2026-10-22" },
	} {
		c := sample(t)
		change(&c)
		d := look(t, c, today).NewRequest
		if d == nil || !strings.Contains(strings.ToLower(strings.Join(d.Notes, "; ")), strings.ToLower(want)) {
			t.Errorf("%s: %+v", want, d)
			continue
		}
		if kind := map[bool]string{true: "resubmission", false: "initial"}[want == "send everything again"]; d.Kind != kind || (d.PriorNumber != "") != (kind == "resubmission") {
			t.Errorf("%s: %s %s", want, d.Kind, d.PriorNumber)
		}
	}
	// Two round trips a day is more than one request can hold.
	c = sample(t)
	c.Requests, c.Rides = nil, nil
	for i := range 50 {
		x := trips(plus("2026-12-31", i))
		x[0].TripID, x[1].TripID = fmt.Sprint("X", i), fmt.Sprint("Y", i)
		c.Rides = append(c.Rides, x...)
	}
	if d := look(t, c, today).NewRequest; d.Rides != 80 || !strings.Contains(strings.Join(d.Notes, ""), "More than 80") {
		t.Errorf("%+v", d)
	}
	c.Patient.Railroad = true
	if d := look(t, c, today).NewRequest; d.SendTo.Name != "Railroad Medicare" {
		t.Errorf("%+v", d.SendTo)
	}
}

func TestOffices(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range offices {
		for _, s := range strings.Fields(o.states) {
			if seen[s] {
				t.Errorf("%s is there twice", s)
			}
			seen[s] = true
			if got, ok := officeFor(s, false); !ok || got != o.Office {
				t.Errorf("%s: %+v", s, got)
			}
		}
	}
	if len(seen) != 56 { // 50 states, DC, AS, GU, MP, PR, VI
		t.Errorf("%d states and areas", len(seen))
	}
	for _, s := range []string{"", "T", "X T", "XX", "tx"} {
		if _, ok := officeFor(s, false); ok {
			t.Errorf("%q has an office", s)
		}
	}
}

// Whatever happened, these always hold.
func TestAlways(t *testing.T) {
	for i := range 5000 {
		rng := rand.New(rand.NewPCG(7, uint64(i)))
		c := sample(t)
		c.Rides, c.Requests, c.Certifications = nil, nil, nil
		for d := 0; d < 120; d++ {
			if day := plus("2026-10-15", d); rng.IntN(3) == 0 {
				x := trips(day)
				x[0].TripID, x[1].TripID = fmt.Sprint("X", d), fmt.Sprint("Y", d)
				x[rng.IntN(2)].HCPCS = []string{"A0428", "A0428", "A0426"}[rng.IntN(3)]
				if rng.IntN(6) == 0 {
					x[1].Status = "cancelled"
				}
				if rng.IntN(9) == 0 {
					x[0].OtherSupplier, x[1].OtherSupplier = true, true
				}
				c.Rides = append(c.Rides, x...)
			}
		}
		rng.Shuffle(len(c.Rides), func(i, j int) { c.Rides[i], c.Rides[j] = c.Rides[j], c.Rides[i] })
		for k := range rng.IntN(4) {
			c.Certifications = append(c.Certifications, Certification{DocumentID: fmt.Sprint(k), SignedDate: plus("2026-10-01", rng.IntN(100)), SignerRole: []string{"attending_physician", "registered_nurse"}[rng.IntN(2)]})
		}
		for k := range rng.IntN(5) {
			from := plus("2026-10-15", rng.IntN(90))
			q := approval(fmt.Sprint(k), from, plus(from, rng.IntN(60)), 1+rng.IntN(20))
			q.HCPCS = codes[rng.IntN(2)]
			if rng.IntN(3) == 0 {
				q.Decision = answers[rng.IntN(5)]
			}
			c.Requests = append(c.Requests, q)
		}
		r := look(t, c, today)
		by, used, free := map[string]Ride{}, map[string]int{}, 0
		for _, x := range c.Rides {
			by[x.TripID] = x
		}
		seen := map[string]bool{}
		for _, o := range r.Rides {
			x := by[o.TripID]
			if x.Status == "cancelled" || x.OtherSupplier || seen[o.TripID] {
				t.Fatalf("case %d: ride %s should not be here", i, o.TripID)
			}
			seen[o.TripID] = true
			if (o.Number != "") != (o.Billing == "approved") {
				t.Fatalf("case %d: %+v", i, o)
			}
			if o.Billing == "free" {
				free++
			}
			if x.Status == "done" && o.Certification == "" && o.Billing != "no_certification" && o.Billing != "not_repeating" {
				t.Fatalf("case %d: billed without a statement: %+v", i, o)
			}
			if o.Number != "" {
				used[o.Number]++
				ok := false
				for _, q := range c.Requests {
					ok = ok || q.Number == o.Number && q.Decision == "affirmed" && q.HCPCS == x.HCPCS && q.From <= x.ServiceDate && x.ServiceDate <= q.To
				}
				if !ok {
					t.Fatalf("case %d: %s is not good for %+v", i, o.Number, x)
				}
			}
		}
		if free > 6 {
			t.Fatalf("case %d: %d free rides", i, free)
		}
		for _, a := range r.Approvals {
			if used[a.Number] != a.Used+a.Booked || a.Left < 0 || a.Used+a.Booked+a.Left != a.Given {
				t.Fatalf("case %d: %+v, seen %d", i, a, used[a.Number])
			}
		}
		if d := r.NewRequest; d != nil && (d.Rides < 1 || d.Rides > 80) {
			t.Fatalf("case %d: %+v", i, d)
		}
	}
}

func TestMistakes(t *testing.T) {
	for want, change := range map[string]func(*Case){
		"must be filled in":  func(c *Case) { c.Patient.PatientID = "" },
		"used twice":         func(c *Case) { c.Rides[1].TripID = c.Rides[0].TripID },
		"service_date":       func(c *Case) { c.Rides[0].ServiceDate = "12/14/2026" },
		"from or to":         func(c *Case) { c.Rides[0].To = "" },
		"status must be":     func(c *Case) { c.Rides[0].Status = "" },
		"still to come":      func(c *Case) { c.Rides[len(c.Rides)-1].Status = "done" },
		"signed_date":        func(c *Case) { c.Certifications[0].SignedDate = "" },
		"record DOC-7":       func(c *Case) { c.Records[0].Date = "" },
		"hcpcs must be":      func(c *Case) { c.Requests[0].HCPCS = "A0429" },
		"decision must be":   func(c *Case) { c.Requests[0].Decision = "yes" },
		"as the letter says": func(c *Case) { c.Requests[0].Decision, c.Requests[0].Number = "affirmed", "UTN00000000001" },
		"14 letters":         func(c *Case) { c.Requests[0].Decision, c.Requests[0].Number = "non_affirmed", "77" },
	} {
		c := sample(t)
		change(&c)
		if _, err := Look(c, today); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestHTTP(t *testing.T) {
	srv := httptest.NewServer(Handler(func() time.Time { return time.Date(2026, 12, 31, 5, 0, 0, 0, time.UTC) }))
	defer srv.Close()
	call := func(kind, body string, want int) (out Answer) {
		t.Helper()
		p, err := http.Post(srv.URL+"/v1/series", kind, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer p.Body.Close()
		if p.StatusCode != want {
			t.Errorf("%d, want %d", p.StatusCode, want)
		}
		json.NewDecoder(p.Body).Decode(&out)
		return out
	}
	bad := sample(t)
	bad.Patient.PatientID, bad.Rides[0].Status = "P2", "x"
	b, _ := json.Marshal(Batch{Cases: []Case{sample(t), bad, sample(t)}})
	out := call("application/json", string(b), 200)
	if out.AsOf != today || len(out.Results) != 1 || len(out.NotJudged) != 2 || len(out.Work) != 1 || out.Work[0].PatientID != "P1" {
		t.Errorf("%+v", out)
	}
	call("text/plain", string(b), 415)
	call("application/json", `{"cases":[]}`, 422)
	call("application/json", `{"case":[]}`, 400)
	call("application/json", string(b)+"[]", 400)
}

// Every field and word must be in the README, and its samples must be real.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	var walk func(reflect.Type)
	walk = func(x reflect.Type) {
		for x.Kind() == reflect.Pointer || x.Kind() == reflect.Slice {
			x = x.Elem()
		}
		if x.Kind() != reflect.Struct {
			return
		}
		for i := range x.NumField() {
			n, _, _ := strings.Cut(x.Field(i).Tag.Get("json"), ",")
			if n != "" && !strings.Contains(doc, "`"+n+"`") && !strings.Contains(doc, `"`+n+`"`) {
				t.Errorf("%s.%s is not in the README", x.Name(), n)
			}
			walk(x.Field(i).Type)
		}
	}
	walk(reflect.TypeOf(Batch{}))
	walk(reflect.TypeOf(Answer{}))
	src, _ := os.ReadFile("series.go")
	words := append(append([]string{}, answers[1:]...), statuses...)
	for _, m := range regexp.MustCompile(`(?:r\.work\(|Billing: |Billing, o\.Say = |Billing = |o\.Say = |Kind: |return )"([a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		words = append(words, m[1])
	}
	if len(words) < 18 {
		t.Errorf("found only %d words: %v", len(words), words)
	}
	for _, w := range words {
		if !strings.Contains(doc, "`"+w+"`") {
			t.Errorf("%s is not in the README", w)
		}
	}
	for i, m := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(doc, -1) {
		if !json.Valid([]byte(m[1])) {
			t.Errorf("JSON sample %d is broken", i+1)
		}
	}
}

// A web page that points its own name at this computer gets nothing.
func TestOnlyThisComputer(t *testing.T) {
	h := Handler(time.Now)
	for _, c := range []struct {
		host, origin string
		want         int
	}{{"127.0.0.1:9", "", 200}, {"localhost", "", 200}, {"[::1]:9", "", 200}, {"evil.example:9", "", 403}, {"127.0.0.1.evil.example", "", 403}, {"10.0.0.5:9", "", 403}, {"", "", 403}, {"127.0.0.1:9", "http://evil.example", 403}} {
		q := httptest.NewRequest("GET", "/healthz", nil)
		q.Host = c.host
		if c.origin != "" {
			q.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		if w.Code != c.want {
			t.Errorf("%q from %q: %d, want %d", c.host, c.origin, w.Code, c.want)
		}
	}
}
