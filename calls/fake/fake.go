// Package fake is a made-up office: three agencies, their patients, and claims that insurers sit on. For a try, and for the tests.
package fake

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/calls/books"
	"loadedmile/calls/desk"
	"loadedmile/calls/store"
)

// Books are made-up books. Days count back from Day.
type Books struct {
	Day    time.Time
	People []books.Person
	Silent []books.Quiet
	Done   map[string]bool // claims that have an answer by now
}

var payers = []books.Payer{
	{ID: "MCR", Name: "Medicare Part B", Kind: "medicare", Number: "T0001", PayDays: 30, AppealDays: 120, FileIn: 365},
	{ID: "MCD", Name: "Texas Medicaid", Kind: "texas_medicaid", Number: "T0002", PayDays: 30, AppealDays: 120, FileIn: 95},
	{ID: "ADV", Name: "Live Oak Advantage", Kind: "medicare_advantage", Number: "T0003", PayDays: 30, AppealDays: 60, FileIn: 365},
	{ID: "GPH", Name: "Gulf Prairie Health", Kind: "commercial", Number: "T0004", PayDays: 45, AppealDays: 180, FileIn: 180},
	{ID: "UNI", Name: "Harbor Union Plan", Kind: "commercial", Number: "T0005", PayDays: 45, AppealDays: 180, FileIn: 90},
}

var agencies = []books.Agency{
	{AgencyID: "BAY", Name: "Bayline EMS (made up)", Phone: "555-010-0142", Zone: "America/Chicago", NPI: "9000000015", TaxID: "001234567", Address: "12 Dock St, Houston, TX 77089", Payers: payers},
	{AgencyID: "CFA", Name: "Cedar Fork Fire and EMS (made up)", Phone: "555-010-0177", Zone: "America/Chicago", NPI: "9000000023", TaxID: "001234575", Address: "4 Station Rd, Waller, TX 77484", Payers: payers},
	{AgencyID: "NLM", Name: "Northline Medical Transport (made up)", Phone: "555-010-0199", Zone: "America/Chicago", NPI: "9000000031", TaxID: "001234583", Address: "90 Loop W, Conroe, TX 77301", Payers: payers},
}

// Agencies are always the same three.
func (b *Books) Agencies() []books.Agency { return agencies }

func (b *Books) ago(n int) string { return b.Day.AddDate(0, 0, -n).Format(time.DateOnly) }

// Count counts an agency's trips.
func (b *Books) Count(_ context.Context, agency string) (n int, err error) {
	for _, p := range b.People {
		if p.AgencyID == agency {
			n += len(p.Trips)
		}
	}
	return
}

// Changed gives everybody, each time.
func (b *Books) Changed(_ context.Context, agency string, _ time.Time, f func([]books.Entry) error) (time.Time, error) {
	list := []books.Entry{}
	for _, p := range b.People {
		if p.AgencyID != agency {
			continue
		}
		for _, t := range p.Trips {
			e := books.Entry{AgencyID: agency, TripID: t.TripID, ClaimID: t.ClaimID, Person: p.Key, Last: p.Last, First: p.First, Born: p.Born, Day: t.Day, Phones: p.Phones, Numbers: slices.Clone(p.Members)}
			if t.Bill != nil && t.Bill.Code != "" {
				e.Numbers = append(e.Numbers, t.Bill.Code)
			}
			for _, c := range t.Claims {
				e.Numbers = append(e.Numbers, c.FilingID)
			}
			list = append(list, e)
		}
	}
	return time.Now(), f(list)
}

// Person finds somebody by their trips.
func (b *Books) Person(_ context.Context, agency string, trips []string) (*books.Person, error) {
	for _, p := range b.People {
		if p.AgencyID == agency && slices.ContainsFunc(p.Trips, func(t books.Trip) bool { return slices.Contains(trips, t.TripID) }) {
			return &p, nil
		}
	}
	return nil, books.ErrGone
}

// Quiet gives the silent claims.
func (b *Books) Quiet(_ context.Context, agency, _ string) (out []books.Quiet, err error) {
	for _, q := range b.Silent {
		if q.AgencyID == agency && !b.Done[q.FilingID] {
			out = append(out, q)
		}
	}
	return
}

// Answered says which claims have an answer by now.
func (b *Books) Answered(_ context.Context, _ string, filings []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, f := range filings {
		if b.Done[f] {
			out[f] = true
		}
	}
	return out, nil
}

var places = []string{"Mercy Pointe Hospital", "Lakeshore General Hospital", "St. Brendan Medical Center", "Willow Bend Skilled Nursing"}

// New makes the office, as it stands on a day.
func New(day time.Time) *Books {
	b := &Books{Day: day, Done: map[string]bool{}}
	n := 0
	trip := func(agency string, ago int, emergency bool) books.Trip {
		n++
		miles := int64(34 + n*13%180)
		base, code := int64(115000), "A0429"
		if emergency && n%3 == 0 {
			base, code = 165000, "A0427"
		} else if !emergency {
			base, code = 87500, "A0428"
		}
		t := books.Trip{TripID: fmt.Sprintf("%s-%s-%05d", agency, strings.ReplaceAll(b.ago(ago)[2:], "-", ""), n), ClaimID: fmt.Sprintf("LMPHONE%05d", n), Day: b.ago(ago), From: "Residence", To: places[n%3], Emergency: emergency, Stage: "in_core", Claims: []books.Sent{}, Asks: []books.Ask{},
			Lines: []books.Line{{Code: code, Tenths: 10, Cents: base}, {Code: "A0425", Tenths: miles, Cents: miles * 220}}}
		if !emergency {
			t.From, t.To = places[n%3], places[3]
		}
		t.Money.Charged = base + miles*220
		t.Money.Open = t.Money.Charged
		return t
	}
	send := func(t *books.Trip, payer int, ago int) *books.Sent {
		p := payers[payer]
		t.Claims = append(t.Claims, books.Sent{FilingID: fmt.Sprintf("LMF%s%02d", t.ClaimID[7:], len(t.Claims)+1), PayerID: p.ID, Payer: p.Name, PayerKey: p.Key(), Status: "accepted", SentOn: b.ago(ago), AcceptedOn: b.ago(ago - 1)})
		return &t.Claims[len(t.Claims)-1]
	}
	// pay books what an insurer paid. share is what it leaves to the patient.
	pay := func(t *books.Trip, payer, sent, on int, paid, share int64, how string) {
		c := send(t, payer, sent)
		c.Result, c.AnsweredOn, c.Status = "paid", b.ago(on), "answered"
		m := books.Move{Payer: payers[payer].ID, On: b.ago(on), Cents: paid, Check: "30000" + t.ClaimID[7:], Number: "3900" + t.ClaimID[7:]}
		switch how {
		case "deductible":
			m.Deductible = share
		case "copay":
			m.Copay = share
		default:
			m.Coins = share
		}
		t.Moves = append(t.Moves, m)
		t.Money.Insurers += paid
		t.Money.Contract = t.Money.Open - paid - share
		t.Money.Open = share
	}
	bill := func(t *books.Trip, first, due, sent int) *books.Bill {
		t.Bill = &books.Bill{Status: "open", To: "patient", Open: t.Money.Open, First: b.ago(first), Last: b.ago(first - 30*(sent-1)), Due: b.ago(due), Sent: sent, Pauses: []books.Pause{}, Waiting: []books.Wait{}, Code: "XU6L" + t.ClaimID[7:]}
		return t.Bill
	}
	add := func(agency, first, last, born, street, city, zip, phone, member, lang string, trips ...books.Trip) *books.Person {
		b.People = append(b.People, books.Person{AgencyID: agency, Key: strings.ToLower("p-" + agency + "-" + last + "-" + first), First: first, Last: last, Born: born, Street: street, City: city, State: "TX", Zip: zip, Phones: []string{phone}, Members: []string{member}, Language: lang, Trips: trips})
		return &b.People[len(b.People)-1]
	}

	owes := trip("BAY", 60, true)
	pay(&owes, 0, 58, 40, 44120, 11030, "")
	bill(&owes, 35, 5, 1)
	fresh := trip("BAY", 12, false)
	send(&fresh, 0, 10)
	add("BAY", "Beatrice", "Galindo", "1951-04-09", "12 Heron Bay Ln", "Houston", "77089", "2815550142", "0X11YZ2AB34", "en", fresh, owes)

	parts := trip("BAY", 150, true)
	pay(&parts, 3, 148, 100, 60000, 48000, "deductible")
	x := bill(&parts, 95, -9, 2)
	x.PlanMonths, x.PlanNext, x.PlanAmount, x.Open = 12, b.ago(-9), 4000, 40000
	parts.Money.Patient, parts.Money.Open, x.Paid = 8000, 40000, 8000
	add("BAY", "José Luis", "Muñoz-Ortega", "1968-11-30", "803 E. Alder St.", "Pasadena", "77502", "7135550111", "GPH4471902", "es", parts)

	dispute := trip("BAY", 80, true)
	pay(&dispute, 2, 78, 55, 39000, 15000, "copay")
	bill(&dispute, 50, 20, 2).Pauses = []books.Pause{{Reason: "dispute", Since: b.ago(6)}}
	add("BAY", "Walter", "Pruitt Jr.", "1944-02-17", "77 Sandpiper Ct", "La Porte", "77571", "2815550163", "T376140675", "en", dispute)

	card := trip("BAY", 25, true)
	card.Asks = []books.Ask{{Code: "insurance_unknown", Why: "The chart names no insurance, and a search found none.", Since: b.ago(22)}}
	add("BAY", "Dana", "Whitlock", "1990-08-02", "5 Mill Rd Apt 4", "Houston", "77034", "8325550120", "", "en", card)

	child := trip("BAY", 45, true)
	pay(&child, 1, 43, 20, 31200, 0, "")
	child.Money.Contract, child.Money.Open, child.Stage = child.Money.Charged-31200, 0, "closed"
	add("BAY", "Mia", "Renteria", b.Day.AddDate(-9, 2, 0).Format(time.DateOnly), "210 Cypress Way", "Houston", "77075", "8325550188", "5241180337", "es", child)

	died := trip("CFA", 120, true)
	pay(&died, 0, 118, 95, 51200, 12800, "")
	bill(&died, 90, 60, 2).Pauses = []books.Pause{{Reason: "death", Since: b.ago(30)}}
	p := add("CFA", "Harold", "Lindqvist", "1938-01-25", "9 Farm Road 2920", "Waller", "77484", "9365550104", "1EG4TE5MK73", "en", died)
	p.Died, p.Estate = true, "Karin Lindqvist"

	gone := trip("CFA", 400, true)
	pay(&gone, 4, 398, 350, 50000, 42000, "deductible")
	x = bill(&gone, 340, 250, 4)
	x.Status, x.Open = "collections", 0
	gone.Money.Collections, gone.Money.Open = 42000, 0
	add("CFA", "Rosa", "Amador", "1979-06-21", "1400 Main St", "Hempstead", "77445", "9795550133", "HUP0099127", "en", gone)

	second := trip("CFA", 50, true)
	pay(&second, 0, 48, 25, 47000, 11750, "")
	send(&second, 3, 22)
	paid := trip("CFA", 200, false)
	pay(&paid, 0, 198, 175, 30000, 7500, "")
	bill(&paid, 170, 140, 1)
	paid.Bill.Status, paid.Bill.Open, paid.Bill.Paid = "paid", 0, 7500
	paid.Money.Patient, paid.Money.Open, paid.Stage = 7500, 0, "closed"
	add("CFA", "Quinn", "O'Rourke", "1949-12-05", "31 Pecan Grove", "Prairie View", "77446", "9365550171", "2AB3CD4EF56", "en", second, paid)

	twin := trip("NLM", 33, false)
	send(&twin, 2, 31)
	add("NLM", "Beatrice", "Galindo", "1951-04-19", "660 Oak Hollow", "Conroe", "77301", "9365550142", "T990012345", "en", twin)

	first := []string{"Avery", "Blair", "Casey", "Drew", "Emery", "Finley", "Greer", "Harper", "Indira", "Jules", "Kendall", "Logan"}
	last := []string{"Mockridge", "Samplesen", "Trialsen", "Fictman", "Pretendo", "Madeupa", "Inventado", "Testerly"}
	for i := range 30 {
		a := agencies[i%3]
		who := i % len(payers)
		t := trip(a.AgencyID, 52+i*3, i%2 == 0)
		c := send(&t, who, 50+i*3)
		q := books.Quiet{AgencyID: a.AgencyID, FilingID: c.FilingID, TripID: t.TripID, ClaimID: t.ClaimID, Payer: payers[who], First: first[i%len(first)], Last: last[i%len(last)], Born: fmt.Sprintf("19%02d-%02d-%02d", 40+i, i%12+1, i%27+1), Member: fmt.Sprintf("M%09d", 100200300+i*7919), Day: t.Day, From: t.From, To: t.To,
			Cents: t.Money.Charged, SentOn: c.SentOn, AcceptedOn: c.AcceptedOn, Accepted: "The reply says it was accepted for processing (A2:20:PR).", Status: "accepted", Lines: t.Lines, Diagnoses: []string{"R55"}, FileBy: b.ago(52 + i*3 - payers[who].FileIn), Why: "They have this claim and have not answered it."}
		if i%7 == 3 {
			q.AcceptedOn, q.Accepted, q.Status, q.Why = "", "", "sent", "Nobody has said that this claim arrived."
			t.Claims[0].AcceptedOn = ""
		}
		if i%5 == 2 {
			q.Approval = fmt.Sprintf("AUTH%07d", 41+i)
		}
		b.Silent = append(b.Silent, q)
		add(a.AgencyID, q.First, q.Last, q.Born, fmt.Sprintf("%d Example Bend", 100+i), "Houston", "77058", fmt.Sprintf("281555%04d", 200+i), q.Member, "en", t)
	}
	return b
}

// Demo writes some made-up calls into an empty database.
func Demo(ctx context.Context, s *store.Store) error {
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM calls.calls").Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("this database has calls in it already")
	}
	b := s.Books.(*Books)
	if err := s.Refresh(ctx); err != nil {
		return err
	}
	real := s.Now
	defer func() { s.Now = real }()
	day := func(ago, hour, minute int) {
		d := real().In(s.Zone).AddDate(0, 0, -ago)
		at := time.Date(d.Year(), d.Month(), d.Day(), hour, minute, 0, 0, s.Zone)
		s.Now = func() time.Time { return at }
	}
	soon := func(days int) string { return real().In(s.Zone).AddDate(0, 0, days).Format(time.DateOnly) }
	type step struct {
		ago, hour int
		by        string
		who       string
		caller    desk.Caller
		said      map[string]string
		proof     string
		end       desk.Ending
	}
	born := func(who string) string {
		for _, p := range b.People {
			if p.Key == who {
				return p.Born
			}
		}
		return ""
	}
	good := func(who string) map[string]string {
		for _, p := range b.People {
			if p.Key == who {
				return map[string]string{"name": p.First + " " + p.Last, "born": born(who), "zip": p.Zip}
			}
		}
		return nil
	}
	for i, x := range []step{
		{12, 9, "D. Reyes", "p-bay-galindo-beatrice", desk.Caller{Kind: "patient", Name: "Beatrice Galindo", Phone: "2815550142"}, nil, "", desk.Ending{Reasons: []string{"why"}, Note: "Did not know that Medicare leaves a part to her. Explained it. She pays when her check comes.", Outcome: "done"}},
		{6, 11, "D. Reyes", "p-bay-pruitt jr.-walter", desk.Caller{Kind: "patient", Name: "Walter Pruitt", Phone: "2815550163"}, nil, "", desk.Ending{Reasons: []string{"amount"}, Note: "Says that he was not on a ventilator, and the letter says ALS. Dispute entered on the bill.", Outcome: "handed"}},
		{5, 14, "K. Pham", "p-bay-galindo-beatrice", desk.Caller{Kind: "family", Name: "Ana Galindo", Relation: "daughter", Phone: "2815550190"}, nil, "Mrs. Galindo was on the line and said yes", desk.Ending{Reasons: []string{"plan"}, Note: "Wants to help her mother pay in parts.", Outcome: "back", Back: &desk.Back{On: soon(0), Until: "15:00", About: "Payment in parts, after asking the owner"}}},
		{4, 10, "K. Pham", "", desk.Caller{Kind: "lawyer", Name: "P. Marsh", Firm: "Marsh and Dell", Phone: "7135550150"}, nil, "", desk.Ending{Reasons: []string{"records"}, Note: "Asked about a patient by name. Told that we cannot say whether we know anybody. They send a signed permission.", Outcome: "they"}},
		{3, 16, "D. Reyes", "p-cfa-amador-rosa", desk.Caller{Kind: "patient", Name: "Rosa Amador", Phone: "9795550133"}, map[string]string{"name": "Rosa Amador", "born": "6/12/1979", "zip": "77445"}, "", desk.Ending{Reasons: []string{"paid"}, Note: "The birth date did not match. Offered to mail a copy to the address we have.", Outcome: "back", Back: &desk.Back{On: soon(-1), About: "Asked for a manager"}}},
		{2, 9, "K. Pham", "p-cfa-lindqvist-harold", desk.Caller{Kind: "estate", Name: "Karin Lindqvist", Phone: "9365550105"}, nil, "", desk.Ending{Reasons: []string{"died"}, Note: "Sends the court paper by mail this week.", Outcome: "they"}},
		{1, 13, "D. Reyes", "p-bay-muñoz-ortega-josé luis", desk.Caller{Kind: "patient", Name: "José Luis Muñoz", Phone: "7135550111"}, nil, "", desk.Ending{Reasons: []string{"plan", "address"}, Note: "New phone number from January on.", Outcome: "back", Back: &desk.Back{On: soon(3), About: "Take the new number"}}},
	} {
		day(x.ago, x.hour, 5+i*3)
		c, err := s.Start(ctx, x.by, false, x.caller, "", "")
		if err != nil {
			return fmt.Errorf("call %d: %w", i, err)
		}
		if x.who != "" {
			said := x.said
			if said == nil {
				said = good(x.who)
			}
			if _, _, err := s.Check(ctx, c.CallID, strings.ToUpper(x.who[2:5]), x.who, said, x.proof); err != nil {
				return fmt.Errorf("call %d: %w", i, err)
			}
		}
		day(x.ago, x.hour, 9+i*4)
		if x.end.Back != nil && x.end.Back.On < s.Today() {
			x.end.Back.On = s.Today()
		}
		if _, err := s.End(ctx, c.CallID, x.end); err != nil {
			return fmt.Errorf("call %d: %w", i, err)
		}
	}
	scope := []string{"BAY", "CFA", "NLM"}
	day(20, 8, 0)
	for key, r := range map[string]store.Reach{
		"T0001": {Phone: "8005550101", Hours: "Weekdays 8 AM to 4 PM", Tips: "The machine wants the NPI, the last five digits of the tax ID and the Medicare number before it lets you through.", Most: 3},
		"T0004": {Phone: "8005550104", Hours: "Weekdays 7 AM to 6 PM", Tips: "Say \"provider\", then 2, then 1. They answer fastest before 8.", Most: 5},
	} {
		if err := s.SaveReach(ctx, scope, key, "D. Reyes", 0, r); err != nil {
			return err
		}
	}
	day(2, 10, 0)
	c, err := s.Start(ctx, "K. Pham", true, desk.Caller{}, "T0004", "")
	if err != nil {
		return err
	}
	mine := []books.Quiet{}
	for _, q := range b.Silent {
		if q.Payer.Key() == "T0004" {
			mine = append(mine, q)
		}
	}
	for i, x := range []desk.Said{{Result: "working", On: soon(12)}, {Result: "paid", On: soon(-20), Cents: 61244, Check: "EFT 8841207", Number: "GPH-77120"}, {Result: "denied", On: soon(-9), Text: "No approval for the ride on file", Number: "GPH-77188"}} {
		x.AgencyID, x.FilingID = mine[i].AgencyID, mine[i].FilingID
		if err := s.Say(ctx, scope, c.CallID, x); err != nil {
			return err
		}
	}
	day(2, 10, 38)
	_, err = s.Finish(ctx, c.CallID, true, desk.Talk{Rep: "Dana R.", Ref: "77-20418", Hold: 21}, "")
	return err
}
