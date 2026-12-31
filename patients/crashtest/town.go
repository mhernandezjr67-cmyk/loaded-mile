package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/patients/internal/bill"
)

// kind is one way a bill can go, and how it must end.
type kind struct {
	name   string
	weight int
	ends   string // the account's last status
	bills  bool   // may this person get a bill at all?
	set    func(*bill.Balance)
	step   func(*town, *person, seen)
}

// person is one patient. plan is what this person does; step counts how far.
type person struct {
	agency, trip string
	kind         *kind
	first        bill.Balance
	code, birth  string
	step         int
	once         string
	event        string    // the refile event we answered
	paid         int64     // what we know was taken
	group        []*person // the same patient's other trips and this one
	each         []int64   // what a payment of all bills in doubt takes from each
	ended        bool
}

// seen is an account as the tables show it.
type seen struct {
	status, code    string
	balance         int64
	sent, cycle     int
	pauses, waiting []string
	plan            bool
	planDue         int64 // what is due now on the plan
	next            *time.Time
}

type town struct {
	s              *bill.Service
	asker, decider bill.Staff
	people         map[string]*person
	order          []*person
	count          map[string]int             // trips so far at each agency
	last           map[string]map[string]seen // every account in this round
	houses         map[string][]*person       // the last patient with many trips
}

// household is how many trips one patient has, for every third six at an agency.
const household = 6

var allAtOnce = &kind{"pays all their bills at once", 0, "paid", true, nil, func(t *town, p *person, _ seen) {
	if p != p.group[0] {
		return // the first one pays for all
	}
	if p.once == "" {
		p.each = nil
		for _, m := range p.group {
			a, here := t.last[p.agency][m.trip]
			if !here || a.sent == 0 || a.balance <= 0 || len(a.pauses) > 0 {
				return
			}
			p.each = append(p.each, a.balance)
		}
		p.once = fmt.Sprintf("all-%d-%d", p.step, rand.IntN(1e9))
	}
	total := int64(0)
	for _, c := range p.each {
		total += c
	}
	v := url.Values{"total": {money(total)}, "card": {bill.TestCardOK}, "once": {p.once}}
	done, sure := p.form("payall", v)
	if done && rand.IntN(2) == 0 {
		p.form("payall", v) // a double tap
	}
	if sure {
		p.once = ""
		if done {
			for i, m := range p.group {
				m.paid += p.each[i]
			}
			p.step++
		}
	}
}}

func money(c int64) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }

// pay makes one payment. The same form is sent again until we know.
func (p *person) pay(cents int64) {
	if p.once == "" {
		p.once = fmt.Sprintf("once-%d-%d", p.step, cents)
	}
	v := url.Values{"amount": {money(cents)}, "card": {bill.TestCardOK}, "once": {p.once}}
	done, sure := p.form("pay", v)
	if done && rand.IntN(4) == 0 {
		p.form("pay", v) // a double tap
	}
	if sure {
		p.once = ""
		if done {
			p.paid += cents
			p.step++
		}
	}
}

func (p *person) fill(page string, v url.Values) {
	// A refusal means an earlier try got through: the bill is on hold already.
	if _, sure := p.form(page, v); sure {
		p.step++
	}
}

func payAll(_ *town, p *person, a seen) {
	if a.sent > 0 && a.balance > 0 && len(a.pauses) == 0 {
		p.payNow(a.balance)
	}
}

// payNow keeps the amount of a payment that is still in doubt.
func (p *person) payNow(cents int64) {
	if p.once != "" {
		cents, _ = strconv.ParseInt(p.once[strings.LastIndex(p.once, "-")+1:], 10, 64)
	}
	p.pay(cents)
}

func (t *town) decide(p *person, kind string, yes bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	items, err := t.s.Work(ctx, p.agency)
	if err != nil {
		return
	}
	for _, i := range items {
		if i.TripID == p.trip && i.Kind == "approval:"+kind {
			if err := t.s.Decide(ctx, p.agency, i.ID, t.decider, yes, "Made-up decision"); err == nil {
				p.step++
			}
		}
	}
}

var kinds = []*kind{
	{"pays the first bill", 20, "paid", true, nil, payAll},
	{"pays in two parts", 12, "paid", true, nil, func(t *town, p *person, a seen) {
		if a.sent > p.step && a.balance > 0 {
			if p.step == 0 {
				p.payNow(a.balance / 2)
			} else {
				p.payNow(a.balance)
			}
		}
	}},
	{"pays by plan", 12, "paid", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && a.sent > 0:
			p.fill("plan", url.Values{"months": {"3"}})
		case p.step > 0 && a.plan && a.planDue > 0 || p.once != "":
			p.payNow(a.planDue)
		}
	}},
	{"stops paying the plan", 8, "collections", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && a.sent > 0:
			p.fill("plan", url.Values{"months": {"4"}})
		case p.step == 1 && (a.planDue > 0 || p.once != ""):
			p.payNow(a.planDue)
		case slices.Contains(a.waiting, "collections"):
			t.decide(p, "collections", true)
		}
	}},
	{"never answers", 10, "collections", true, nil, func(t *town, p *person, a seen) {
		if slices.Contains(a.waiting, "collections") {
			t.decide(p, "collections", true)
		}
	}},
	{"never answers, and the approver says no at first", 6, "collections", true, nil, func(t *town, p *person, a seen) {
		if slices.Contains(a.waiting, "collections") {
			t.decide(p, "collections", p.step > 0)
		}
	}},
	{"adds insurance that pays it all", 10, "not_billable", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && a.sent > 0:
			p.fill("insurance", url.Values{"kind": {"commercial"}, "payer": {"Example Health Plan"}, "member": {"TEST-" + p.trip}, "who": {"self"}})
		case p.step == 1 && p.event != "":
			b := p.first
			b.MessageID, b.RefileEventID, b.AsOf = "refiled-"+p.trip, p.event, t.today()
			b.Coverage.Type, b.Coverage.PayerName, b.Coverage.ClaimStatus = "commercial", "Example Health Plan", "paid"
			b.Amounts.InsurancePaid, b.Amounts.PatientResponsibility = b.Amounts.Charge, 0
			t.balance(p, b)
		}
	}},
	{"adds insurance that is no good", 6, "paid", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && a.sent > 0:
			p.fill("insurance", url.Values{"kind": {"commercial"}, "payer": {"Example Health Plan"}, "member": {"TEST-" + p.trip}, "who": {"self"}})
		case p.step == 1 && slices.Contains(a.pauses, "insurance_added"):
			if try(func(c context.Context) error {
				return t.s.Answer(c, p.agency, p.trip, t.asker, "insurance", "They have no record of you")
			}) {
				p.step++
			}
		case p.step > 1:
			payAll(t, p, a)
		}
	}},
	{"asks for help and gets all of it", 8, "closed", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && a.sent > 0:
			p.fill("help", url.Values{"people": {"4"}, "income": {"12000"}, "story": {"Made-up story"}})
		case p.step == 1 && slices.Contains(a.pauses, "help_request"):
			if try(func(c context.Context) error {
				return t.s.AskWriteOff(c, p.agency, p.trip, t.asker, "help", a.balance, "Income under the limit")
			}) {
				p.step++
			}
		case p.step == 2 && slices.Contains(a.waiting, "write_off"):
			t.decide(p, "write_off", true)
		}
	}},
	{"disputes, is answered, then pays", 8, "paid", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && a.sent > 0:
			p.fill("dispute", url.Values{"reason": {"wrong_amount"}, "more": {"Made-up reason"}})
		case p.step == 1 && slices.Contains(a.pauses, "dispute"):
			if try(func(c context.Context) error {
				return t.s.Answer(c, p.agency, p.trip, t.asker, "dispute", "We checked, and the bill is right")
			}) {
				p.step++
			}
		case p.step > 1:
			payAll(t, p, a)
		}
	}},
	{"has Medicaid", 10, "not_billable", false, func(b *bill.Balance) {
		b.Coverage.Type, b.Coverage.PayerName, b.Coverage.ClaimStatus = "medicaid", "Texas Medicaid", "paid"
	}, func(*town, *person, seen) {}},
	{"the payer answers late", 8, "paid", true, func(b *bill.Balance) {
		b.Coverage.Type, b.Coverage.PayerName, b.Coverage.ClaimStatus = "commercial", "Example Health Plan", "pending"
	}, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && slices.Contains(a.pauses, "payer_pending") && rand.IntN(20) == 0:
			b := p.first
			b.MessageID, b.AsOf = "answered-"+p.trip, t.today()
			b.Coverage.ClaimStatus, b.Coverage.DenialReason = "denied", "coverage_inactive"
			t.balance(p, b)
		case p.step > 0:
			payAll(t, p, a)
		}
	}},
	{"dies, and there is no estate", 5, "closed", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && a.sent > 0:
			if try(func(c context.Context) error {
				return t.s.TakeNotice(c, p.agency, t.asker.ID, bill.Notice{TripID: p.trip, Type: "death", Date: t.today(), Detail: "Made-up"})
			}) {
				p.step++
			}
		case p.step == 1 && slices.Contains(a.pauses, "death"):
			if try(func(c context.Context) error {
				return t.s.AskWriteOff(c, p.agency, p.trip, t.asker, "death", a.balance, "No estate was opened")
			}) {
				p.step++
			}
		case p.step == 2 && slices.Contains(a.waiting, "write_off"):
			t.decide(p, "write_off", true)
		}
	}},
	{"goes bankrupt, and the case is dismissed", 4, "paid", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0 && a.sent > 0:
			p.fill("tell", url.Values{"what": {"bankruptcy"}, "date": {t.today()}, "more": {"Case 00-00000"}})
		case p.step == 1 && slices.Contains(a.pauses, "bankruptcy"):
			if try(func(c context.Context) error {
				return t.s.Dismissed(c, p.agency, p.trip, t.asker, "Case 00-00000 was dismissed")
			}) {
				p.step++
			}
		case p.step > 1:
			payAll(t, p, a)
		}
	}},
	{"pays, then the insurance pays too", 6, "paid", true, nil, func(t *town, p *person, a seen) {
		switch {
		case p.step == 0:
			payAll(t, p, a)
		case p.step == 1 && a.status == "paid":
			b := p.first
			b.MessageID, b.AsOf = "late-"+p.trip, t.today()
			b.Coverage.Type, b.Coverage.PayerName, b.Coverage.ClaimStatus = "commercial", "Example Health Plan", "paid"
			b.Amounts.InsurancePaid, b.Amounts.Coinsurance = b.Amounts.Charge-10000, 10000
			b.Amounts.PatientResponsibility = 10000
			t.balance(p, b)
		case p.step == 2 && slices.Contains(a.waiting, "refund"):
			t.decide(p, "refund", true)
		}
	}},
}

// try does one thing staff do, and says whether it is settled. A refusal means an
// earlier try got through.
func try(f func(context.Context) error) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var pr *bill.Problem
	err := f(ctx)
	return err == nil || errors.As(err, &pr)
}

func (t *town) today() string {
	l, _ := time.LoadLocation("America/Chicago")
	return t.s.Now().In(l).Format(time.DateOnly)
}

func (t *town) balance(p *person, b bill.Balance) {
	status, out, ok := api(p.agency, "POST", "/v1/balances", b)
	if ok && status == 200 {
		p.step++
	} else if ok {
		fmt.Printf("%s: a balance was refused: %d %s\n", p.trip, status, out)
		p.step = -1000
	}
}

func (t *town) add(agency string, i int) {
	k := kinds[i%len(kinds)]
	if i >= 3*len(kinds) {
		sum := 0
		for _, x := range kinds {
			sum += x.weight
		}
		n := rand.IntN(sum)
		for _, k = range kinds {
			if n -= k.weight; n < 0 {
				break
			}
		}
	}
	n := t.count[agency]
	t.count[agency]++
	many := n/household%3 == 0
	if many && n/household%6 == 0 {
		k = allAtOnce
	}
	for many && (strings.HasPrefix(k.name, "dies") || strings.HasPrefix(k.name, "goes bankrupt")) { // these stop the person's other bills too
		k = kinds[rand.IntN(len(kinds))]
	}
	p := &person{agency: agency, trip: fmt.Sprintf("T-%05d", i), kind: k, birth: "1968-03-14", step: 0}
	b := &p.first
	b.MessageID, b.AgencyID, b.TripID, b.ClaimID = "first-"+p.trip, agency, p.trip, "C-"+p.trip
	b.AsOf, b.DateOfService, b.ServiceState, b.Transport, b.Emergency = "2026-01-05", "2025-12-20", "TX", "ground", true
	b.Patient.FirstName, b.Patient.LastName, b.Patient.DateOfBirth = "Pat", "Example"+p.trip, p.birth
	b.Patient.Language = []string{"en", "es"}[i%2]
	b.Patient.Email, b.Patient.EmailConsent, b.Patient.Phone, b.Patient.TextConsent = "pat@example.com", i%3 == 0, fmt.Sprintf("(555) 01%d-%04d", i/10000, i%10000), i%4 == 0
	b.Patient.Address = bill.Address{Line1: "1 Example St", City: "Pecan", State: "TX", Zip: "75000"}
	b.Coverage.Type, b.Coverage.ClaimStatus = "none", "none"
	b.Amounts.Charge = 60000 + int64(rand.IntN(90000))
	b.Amounts.PatientResponsibility = b.Amounts.Charge
	b.Lines = []bill.Line{{Code: "A0429", Description: "Basic life support, emergency", Quantity: "1", ChargeCents: b.Amounts.Charge}}
	p.group = []*person{p}
	if many {
		b.Patient.LastName = fmt.Sprintf("Example%d", n/household)
		b.Patient.Language, b.Patient.EmailConsent = []string{"en", "es"}[n/household%2], true
		if n%household > 0 {
			p.group = append(t.houses[agency], p)
			for _, m := range p.group {
				m.group = p.group
			}
		}
		t.houses[agency] = p.group
	}
	if k.set != nil {
		k.set(b)
	}
	t.people[agency+"/"+p.trip] = p
	t.order = append(t.order, p)
}

// round looks at every account once and lets each person who has not finished do
// their next thing.
func (t *town) round(ctx context.Context, agencies []string) (left int, err error) {
	type job struct {
		p *person
		a seen
		n bool // not there yet: send the first balance
	}
	jobs := make(chan job)
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			for j := range jobs {
				if j.n {
					api(j.p.agency, "POST", "/v1/balances", j.p.first) // sent until it shows up
					continue
				}
				j.p.kind.step(t, j.p, j.a)
			}
		})
	}
	defer func() { close(jobs); wg.Wait() }()
	for _, agency := range agencies {
		t.events(agency)
		got := map[string]seen{}
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := t.s.In(c, agency, func(x *bill.Tx) error {
			clear(got)
			rows, err := x.Query(c, `SELECT a.trip_id, a.status, a.statements_sent, a.cycle, a.next_statement_on, b.code,
				(SELECT coalesce(sum(amount_cents),0)::bigint FROM ledger l WHERE l.agency_id=a.agency_id AND l.trip_id=a.trip_id),
				ARRAY(SELECT reason FROM pauses p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND closed_on IS NULL),
				ARRAY(SELECT kind FROM approvals p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.status='waiting'),
				EXISTS(SELECT 1 FROM plans p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.status='active'),
				(SELECT coalesce(sum(i.amount_cents-i.paid_cents),0)::bigint FROM plans p JOIN installments i USING (plan_id) WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.status='active' AND i.due_on <= $2::date)
				FROM accounts a JOIN bill_codes b USING (agency_id, trip_id) WHERE a.agency_id=$1`, agency, x.Today)
			if err != nil {
				return err
			}
			var id string
			var a seen
			_, err = pgx.ForEachRow(rows, []any{&id, &a.status, &a.sent, &a.cycle, &a.next, &a.code, &a.balance, &a.pauses, &a.waiting, &a.plan, &a.planDue}, func() error {
				a.pauses, a.waiting = slices.Clone(a.pauses), slices.Clone(a.waiting)
				got[id] = a
				return nil
			})
			return err
		})
		cancel()
		if err != nil {
			return 0, err
		}
		t.last[agency] = got
		for _, p := range t.order {
			if p.agency != agency || p.ended {
				continue
			}
			a, here := got[p.trip]
			if !here {
				left++
				jobs <- job{p: p, n: true}
				continue
			}
			p.code = a.code
			// Done when it stands where it must end and nobody has anything left to do.
			if a.status == p.kind.ends && p.once == "" && len(a.pauses) == 0 && len(a.waiting) == 0 && (p.kind.name != "pays, then the insurance pays too" || p.step == 3) {
				p.ended = true
				continue
			}
			left++
			jobs <- job{p: p, a: a}
		}
	}
	return left, nil
}

// events does what the core folder does: it hears that insurance was added.
func (t *town) events(agency string) {
	status, out, ok := api(agency, "GET", "/v1/events?limit=500", nil)
	if !ok || status != 200 {
		return
	}
	var in struct {
		Events []struct {
			ID   string `json:"event_id"`
			Type string `json:"type"`
			Trip string `json:"trip_id"`
		} `json:"events"`
	}
	if json.Unmarshal(out, &in) != nil {
		return
	}
	for _, e := range in.Events {
		if p := t.people[agency+"/"+e.Trip]; p != nil && e.Type == "claim.refile_requested" {
			p.event = e.ID // a newer one takes over
		}
		api(agency, "POST", "/v1/events/"+e.ID+"/ack", nil)
	}
}
