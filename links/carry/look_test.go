package carry

import (
	"encoding/json"
	"strings"
	"testing"

	"loadedmile/links/books"
)

func trip() *books.Trip {
	return &books.Trip{ID: "BAY-1", Person: "p1", Stage: "in_core", Day: "2026-12-01", Steps: 4, Finished: true, Carried: true,
		Last: "Stroud", First: "Ada", Birth: "1950-03-04", Sex: "F", PickedUpAt: "2026-12-01T10:00:00-06:00", ArrivedAt: "2026-12-01T10:30:00-06:00",
		From: books.Place{Name: "Home", Type: "Private residence", Street: "1 Oak St", City: "Houston", State: "TX", ZIP: "77002"},
		To:   books.Place{Name: "St. Brendan Medical Center", Type: "Hospital", City: "Houston", State: "TX", ZIP: "770021234"},
		Home: books.Place{Street: "1 Oak St", City: "Houston", State: "TX", ZIP: "77002"}, Charge: 100000, Medicare: 50000,
		Payers:  []books.Payer{{ID: "MCR", Name: "Medicare Part B", Kind: "medicare", MemberID: "1EG4-TE5-MK73", State: "paid", Paid: 40000}},
		Account: &books.Account{Balance: 10000, Status: "open", BillTo: "patient"}}
}

func said(t *testing.T, veterans, estates, members, hospital string) *Said {
	t.Helper()
	s := &Said{}
	for _, x := range []struct {
		b    string
		into any
	}{{veterans, &s.Veterans}, {estates, &s.Estates}, {members, &s.Members}, {hospital, &s.Hospital}} {
		if x.b != "" {
			if err := json.Unmarshal([]byte(x.b), x.into); err != nil {
				t.Fatal(err)
			}
		}
	}
	return s
}

func kinds(l []Found) string {
	var k []string
	for _, f := range l {
		k = append(k, f.Kind)
	}
	return strings.Join(k, " ")
}

func TestLook(t *testing.T) {
	const tied = `"tied":true,"hospital_name":"St. Brendan","insurance_known":true,`
	with := func(do func(*books.Trip)) *books.Trip { x := trip(); do(x); return x }
	for _, c := range []struct {
		name                                 string
		t                                    *books.Trip
		veterans, estates, members, hospital string
		told                                 bool
		want                                 string
	}{
		{name: "nobody said anything", t: trip()},
		{name: "nobody asked about service yet", t: trip(), veterans: `{"stage":"unasked","may_bill":"yes"}`},
		{name: "veterans asks the patient itself", t: trip(), veterans: `{"stage":"find","may_bill":"wait","why":"x"}`},
		{name: "VA may pay", t: trip(), veterans: `{"stage":"open","may_bill":"wait","why":"VA has the claim."}`, want: "stop_bill"},
		{name: "VA may pay, and the bill stands still", t: with(func(x *books.Trip) { x.Account.Pauses = []books.Pause{{Reason: "insurance_added"}} }), veterans: `{"stage":"open","may_bill":"wait"}`},
		{name: "VA first while the other claim is open", t: with(func(x *books.Trip) { x.Payers[0].State = "open"; x.Account = nil }), veterans: `{"stage":"open","may_bill":"no","first":"va","first_why":"VA approved it"}`, want: "va_first"},
		{name: "VA first but the other has paid", t: with(func(x *books.Trip) { x.Account = nil }), veterans: `{"stage":"open","may_bill":"no","first":"va"}`},
		{name: "bankrupt", t: trip(), estates: `{"may_bill":"no","why":"The bankruptcy stops it."}`, want: "stop_bill"},
		{name: "the debt has ended", t: trip(), estates: `{"may_bill":"never","why":"Discharged.","write_off_cents":10000}`, want: "write_off"},
		{name: "the debt has ended and was written off", t: with(func(x *books.Trip) { x.Account.Balance = 0; x.Account.Status = "closed" }), estates: `{"may_bill":"never","write_off_cents":10000}`},
		{name: "a representative", t: trip(), estates: `{"may_bill":"estate","why":"Letters were given."}`, want: "tell_estate"},
		{name: "billing writes to the representative", t: with(func(x *books.Trip) { x.Account.BillTo = "estate" }), estates: `{"may_bill":"estate"}`},
		{name: "a membership", t: trip(), members: `{"outcome":"waive","waive_cents":9000,"why":"x"}`, want: "membership"},
		{name: "no member", t: trip(), members: `{"outcome":"bill","waive_cents":0}`},
		{name: "died there", t: trip(), estates: `{"may_bill":"no","why":"died"}`, hospital: `{` + tied + `"patient":{"died_at":"2026-12-03T10:00:00-06:00"}}`, told: true, want: "tell_death"},
		{name: "died there, and billing knows", t: with(func(x *books.Trip) { x.Account.Pauses = []books.Pause{{Reason: "death"}} }), hospital: `{` + tied + `"patient":{"died_at":"yes"}}`, told: true},
		{name: "the death was taken back", t: trip(), estates: `{"may_bill":"no","why":"died"}`, hospital: `{` + tied + `"patient":{"died_at":""}}`, told: true, want: "stop_bill not_dead"},
		{name: "the visit no longer fits", t: trip(), estates: `{"may_bill":"no","why":"died"}`, hospital: `{"tied":false}`, told: true, want: "stop_bill not_dead"},
		{name: "taken back and closed as a mistake", t: trip(), estates: `{"may_bill":"yes"}`, hospital: `{` + tied + `"patient":{"died_at":""}}`, told: true},
		{name: "the same card, written otherwise", t: trip(), hospital: `{` + tied + `"insurance":[{"payer_name":"MEDICARE","kind":"medicare","member_id":"1EG4TE5MK73"},{"kind":"self_pay"}]}`},
		{name: "another card", t: trip(), hospital: `{` + tied + `"insurance":[{"payer_name":"Aetna","kind":"commercial","member_id":"W1"}]}`, want: "insurance"},
		{name: "another card for a finished trip", t: with(func(x *books.Trip) { x.Stage = "closed"; x.Account = nil }), hospital: `{` + tied + `"insurance":[{"payer_name":"Aetna","kind":"commercial","member_id":"W1"}]}`},
		{name: "everything at once", t: trip(), veterans: `{"stage":"open","may_bill":"wait","why":"a"}`, estates: `{"may_bill":"no","why":"b"}`, members: `{"outcome":"waive","waive_cents":20000,"why":"c"}`, want: "stop_bill membership"},
	} {
		s := said(t, c.veterans, c.estates, c.members, c.hospital)
		s.Told = c.told
		l := Look(c.t, s)
		if got := kinds(l); got != c.want {
			t.Errorf("%s: %q, not %q", c.name, got, c.want)
		}
		for _, f := range l {
			if f.Title == "" || f.Text == "" || f.Do == "" || c.t.Account != nil && f.Cents > c.t.Account.Balance {
				t.Errorf("%s: %+v", c.name, f)
			}
		}
	}
}

func TestVeteran(t *testing.T) {
	x := trip()
	m := Veteran(x, "2026-12-31")
	if m["veteran"] != "" || m["from"].(J)["kind"] != "home" || m["to"].(J)["kind"] != "hospital" || m["to"].(J)["zip"] != "77002-1234" || len(m["payers"].([]J)) != 1 {
		t.Errorf("%v", m)
	}
	x.PayerSaid = "Department of Veterans Affairs"
	x.Dead = true
	x.Payers = append(x.Payers, books.Payer{Name: "VA Community Care", Kind: "va"})
	if m = Veteran(x, "2026-12-31"); m["veteran"] != "yes" || m["died_on"] != x.Day || len(m["payers"].([]J)) != 1 {
		t.Errorf("%v", m)
	}
	x.Day = "2024-12-30"
	if Veteran(x, "2026-12-31") != nil {
		t.Error("a trip of more than two years ago was sent")
	}
	x.Day, x.Carried = "2026-12-01", false
	if Veteran(x, "2026-12-31") != nil {
		t.Error("a trip without a patient was sent")
	}
}

func TestHospital(t *testing.T) {
	x, hs := trip(), Hospitals{key("ST. BRENDAN  MEDICAL CENTER"): "STB"}
	m := Hospital(x, hs, "BAY", "2026-12-31")
	if m["way"] != "to" || m["at"] != x.ArrivedAt || m["hospital_id"] != "STB" || m["agency_id"] != "BAY" {
		t.Errorf("%v", m)
	}
	x.From, x.To = x.To, x.From
	if m = Hospital(x, hs, "BAY", "2026-12-31"); m["way"] != "from" || m["at"] != x.PickedUpAt {
		t.Errorf("%v", m)
	}
	if Hospital(x, hs, "BAY", "2027-04-01") != nil || Hospital(x, Hospitals{}, "BAY", "2026-12-31") != nil {
		t.Error("an old trip or an unknown hospital was sent")
	}
}

func TestMattersAndDebts(t *testing.T) {
	x := trip()
	if l := Matters([]*books.Trip{x}); len(l) != 0 {
		t.Errorf("%v", l)
	}
	x.Account.Pauses = []books.Pause{
		{Reason: "bankruptcy", OpenedOn: "2026-12-10", Detail: "2026-12-05 Chapter 13, case 26-30123, Southern District"},
		{Reason: "death", OpenedOn: "2026-12-20", Detail: "2026-12-18 the daughter called"},
	}
	y := trip()
	y.ID, y.Account.Pauses = "BAY-2", x.Account.Pauses // the same news on every bill of the person
	l := Matters([]*books.Trip{x, y})
	if len(l) != 2 {
		t.Fatalf("%v", l)
	}
	if b := l[0]["bankruptcy"].(J); b["chapter"] != 13 || b["case_number"] != "26-30123" || b["filed_on"] != "2026-12-05" || b["learned_on"] != "2026-12-10" {
		t.Errorf("%v", b)
	}
	if e := l[1]["estate"].(J); e["died_on"] != "2026-12-18" || e["state"] != "TX" {
		t.Errorf("%v", e)
	}
	y.Account, y.Stage = nil, "closed"
	z := trip()
	z.ID, z.Account = "BAY-3", nil // its insurer has not answered
	d := Debts([]*books.Trip{x, y, z})
	if len(d) != 2 || d[0]["balance_cents"] != int64(10000) || d[0]["insurance"] != "done" || d[1]["trip_id"] != "BAY-3" || d[1]["insurance"] != "open" {
		t.Errorf("%v", d)
	}
}

func TestMember(t *testing.T) {
	x := trip()
	x.NotCovered = 1200
	m := Member(x)
	if m["coinsurance_cents"] != int64(8800) || m["not_covered_cents"] != int64(1200) || m["payer"] != "medicare" || m["insurance_decided"] != true || m["medically_necessary"] != "yes" || m["patient_name"] != "Stroud, Ada" {
		t.Errorf("%v", m)
	}
	x.Account.Status = "paid"
	if Member(x) != nil {
		t.Error("a paid bill was asked about")
	}
}
