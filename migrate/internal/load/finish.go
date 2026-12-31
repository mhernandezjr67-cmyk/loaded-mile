package load

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/value"
)

// money works out where each claim stands and checks it against what the old
// system said.
func (b *builder) money() {
	split := func(cs []*Claim) {
		cs = append([]*Claim(nil), cs...)
		sort.SliceStable(cs, func(i, j int) bool { return rank(cs[i]) < rank(cs[j]) })
		var groups [][]*Claim
	next:
		for _, c := range cs {
			for i, g := range groups {
				if same(g[0], c) {
					c.first = g[0]
					groups[i] = append(g, c)
					continue next
				}
			}
			groups = append(groups, []*Claim{c})
		}
		for _, g := range groups {
			b.settle(g)
		}
	}
	for _, t := range b.res.Trips {
		split(b.byTrip[t])
	}
	// Claims whose trip is missing still belong together when they name the same one.
	lost := map[string][]*Claim{}
	for _, c := range b.res.Claims {
		if c.trip == nil && c.tripNo != "" {
			lost[c.tripNo+"|"+c.patient] = append(lost[c.tripNo+"|"+c.patient], c)
		}
	}
	for _, c := range b.res.Claims {
		if c.trip != nil {
			continue
		}
		k := c.tripNo + "|" + c.patient
		if c.tripNo == "" {
			split([]*Claim{c})
		} else if cs := lost[k]; cs != nil {
			delete(lost, k)
			split(cs)
		}
	}
}

func rank(c *Claim) int {
	if c.Order == 0 {
		return 1
	}
	return c.Order
}

// same: the same bill sent on to the next payer. The old system lists the charge
// each time, and it must count once.
func same(first, x *Claim) bool {
	return first.Charge == x.Charge && first.Charge != 0 && (rank(first) != rank(x) || otherPayer(first, x))
}

func (b *builder) settle(g []*Claim) {
	c := g[0]
	var ps []*Payment
	for _, x := range g {
		ps = append(ps, b.pays[x]...)
	}
	ps = append(ps, b.opening(g, ps)...)
	b.totals(g, ps)
	for _, p := range ps {
		switch p.Kind {
		case "payment", "refund", "takeback":
			switch p.PaidBy {
			case "payer":
				c.PayerPaid += p.Amount
			case "patient":
				c.PatientPaid += p.Amount
			default:
				c.OtherPaid += p.Amount
			}
		case "adjustment":
			c.Adjusted += p.Amount
		case "write_off":
			c.WrittenOff += p.Amount
		}
	}
	c.Balance = c.Charge - c.PayerPaid - c.PatientPaid - c.OtherPaid - c.Adjusted - c.WrittenOff
	c.Open = c.Balance != 0

	// What the old system says is owed, from the claim list and the aging list.
	var says []int64
	var sum int64
	for _, x := range g {
		if n := owed(x.Old.Balance, x.Old.PayerBalance, x.Old.PatientBalance); n != nil {
			says = append(says, *n)
			sum += *n
		}
	}
	listed := len(says) > 0
	var aged *int64
	for _, x := range g {
		if len(x.Aging) > 0 {
			a := x.Aging[0]
			for _, y := range x.Aging {
				if y.AsOf > a.AsOf {
					a = y
				}
			}
			if n := owed(a.Total, a.Payer, a.Patient); n != nil {
				t := *n + deref(aged)
				aged = &t
			}
		}
	}
	match := func(n int64) bool {
		if n == sum {
			return true
		}
		for _, x := range says {
			if n == x {
				return true
			}
		}
		return false
	}
	switch {
	case listed && aged != nil && !match(*aged):
		b.problem("balance_differs", c.OldNumber, nil, c.OldNumber, fmt.Sprintf("claim %s: %s in the claim list, %s in the aging list", c.OldNumber, value.Money(says[0]), value.Money(*aged)), says[0]-*aged)
	case listed && aged == nil && b.aging() && sum != 0:
		b.problem("balance_differs", c.OldNumber, nil, c.OldNumber, fmt.Sprintf("claim %s: %s in the claim list, and it is not in the aging list", c.OldNumber, value.Money(says[0])), says[0])
	}
	if !listed && aged != nil {
		listed, says, sum = true, []int64{*aged}, *aged
	}
	c.AddsUp = "not_known"
	if listed {
		c.AddsUp = "yes"
		n := says[0]
		if c.Balance == sum {
			n = sum
		} else if match(c.Balance) {
			n = c.Balance
		}
		c.Owed = &n
		if !match(c.Balance) {
			c.AddsUp = "no"
			b.problem("does_not_add_up", c.OldNumber, nil, c.OldNumber, fmt.Sprintf("claim %s: %s less %s paid and %s adjusted leaves %s. The old system says %s", c.OldNumber, value.Money(c.Charge), value.Money(c.PayerPaid+c.PatientPaid+c.OtherPaid), value.Money(c.Adjusted+c.WrittenOff), value.Money(c.Balance), value.Money(says[0])), says[0]-c.Balance)
		}
	}
	for _, x := range g[1:] {
		x.Open, x.AddsUp = false, c.AddsUp
		if x.Status == "" {
			x.Status = "closed"
			if c.Open {
				x.Status = "open"
			}
		}
	}
	if c.Status == "" {
		c.Status = "closed"
		if c.Open {
			c.Status = "open"
		}
	}
	if c.Open && (c.Status == "closed" || c.Status == "paid" || c.Status == "void" || c.Status == "written_off") {
		b.problem("closed_but_owed", c.OldNumber, nil, c.OldNumber, fmt.Sprintf("claim %s is %s and %s is still owed", c.OldNumber, strings.ReplaceAll(c.Status, "_", " "), value.Money(c.Balance)), c.Balance)
	}
	if len(c.Lines) > 0 {
		var n int64
		for _, l := range c.Lines {
			n += l.Charge
		}
		if n != c.Charge {
			b.problem("lines_differ", c.OldNumber, nil, c.OldNumber, fmt.Sprintf("claim %s: its lines add up to %s and its charge is %s", c.OldNumber, value.Money(n), value.Money(c.Charge)), n-c.Charge)
		}
	}
}

func (b *builder) aging() bool {
	for _, t := range b.in.Tables {
		if m := b.in.Mapping(t); m != nil && m.Holds == "balances" {
			for _, c := range m.Columns {
				if c.Field == "claim.no" || c.Field == "trip.no" {
					return true
				}
			}
		}
	}
	return false
}

func owed(total, payer, patient *int64) *int64 {
	if total != nil {
		return total
	}
	if payer == nil && patient == nil {
		return nil
	}
	n := deref(payer) + deref(patient)
	return &n
}

func deref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// sumOf adds up the payments and the reductions in some entries.
func sumOf(ps []*Payment) (paid, cut int64) {
	for _, p := range ps {
		switch p.Kind {
		case "payment", "refund", "takeback":
			paid += p.Amount
		case "adjustment", "write_off":
			cut += p.Amount
		}
	}
	return paid, cut
}

// totals compares the old system's paid and adjusted totals with the entries.
func (b *builder) totals(g []*Claim, ps []*Payment) {
	c := g[0]
	paid, cut := sumOf(ps)
	compare := func(what, did, went string, mine int64, of func(*OldTotals) *int64) {
		var one *int64
		var all int64
		for _, x := range g {
			if n := of(&x.Old); n != nil {
				if one == nil {
					one = n
				}
				all += abs(*n)
			}
		}
		if one == nil || abs(*one) == abs(mine) || all == abs(mine) {
			return
		}
		b.problem("paid_differs", what+c.OldNumber, nil, c.OldNumber, fmt.Sprintf("claim %s: the old system says %s was %s, its %s add up to %s", c.OldNumber, value.Money(abs(*one)), did, went, value.Money(mine)), abs(*one)-mine)
	}
	compare("paid", "paid", "payments", paid, func(o *OldTotals) *int64 { return owed(o.Paid, o.PayerPaid, o.PatientPaid) })
	compare("cut", "adjusted or written off", "entries", cut, func(o *OldTotals) *int64 {
		if o.Adjusted == nil {
			return o.WrittenOff
		}
		n := abs(*o.Adjusted) + abs(deref(o.WrittenOff))
		return &n
	})
}

// opening carries over the old system's paid and adjusted totals where it gave no
// single entries. They are marked, so nobody takes them for real payments. When
// the old payment list is here and a claim has nothing in it, nothing is carried
// over: that is a gap a person has to see.
func (b *builder) opening(g []*Claim, ps []*Payment) []*Payment {
	var out []*Payment
	seen := map[string]bool{}
	paid, cut := sumOf(ps)
	for _, c := range g {
		mk := func(kind, by string, n int64) {
			k := fmt.Sprint(kind, by, n)
			if n == 0 || seen[k] {
				return
			}
			seen[k] = true
			p := &Payment{AgencyID: c.AgencyID, Kind: kind, PaidBy: by, Amount: n, Written: n, Column: "opening", Reason: "Total carried over. The old system gave no single entries for it.", From: []string{c.From[0]}, claim: c, trip: c.trip, patient: c.patient,
				key: "opening|" + c.OldNumber + "|" + fmt.Sprint(c.Order) + "|" + kind + "|" + by}
			b.res.Payments = append(b.res.Payments, p)
			out = append(out, p)
		}
		o := c.Old
		if !b.ledger || !b.hasPaid {
			switch {
			case paid != 0: // some came from 835 files; only the rest is carried over
				if n := owed(o.Paid, o.PayerPaid, o.PatientPaid); n != nil && len(out) == 0 {
					mk("payment", "", abs(*n)-paid)
				}
			case o.PayerPaid != nil || o.PatientPaid != nil:
				mk("payment", "payer", abs(deref(o.PayerPaid)))
				mk("payment", "patient", abs(deref(o.PatientPaid)))
				if o.Paid != nil {
					mk("payment", "other", abs(*o.Paid)-abs(deref(o.PayerPaid))-abs(deref(o.PatientPaid)))
				}
			default:
				mk("payment", "", abs(deref(o.Paid)))
			}
		}
		if !b.ledger || !b.hasCuts {
			a, w := abs(deref(o.Adjusted)), abs(deref(o.WrittenOff))
			if cut != 0 {
				if a+w != 0 && !seen["rest"] {
					seen["rest"] = true
					mk("adjustment", "", a+w-cut)
				}
			} else {
				mk("adjustment", "", a)
				mk("write_off", "", w)
			}
		}
	}
	return out
}

// kinds fills in what kind of payer an insurance is, from the old system's own
// other records: first the same patient's list, then the payer's name when every
// record in the company that names it says the same kind.
func (b *builder) kinds() {
	said := map[string]map[string]bool{}
	each := func(f func(*Insurance)) {
		for _, p := range b.res.Patients {
			for i := range p.Insurance {
				f(&p.Insurance[i])
			}
		}
		for _, t := range b.res.Trips {
			for i := range t.Insurance {
				f(&t.Insurance[i])
			}
		}
		for _, c := range b.res.Claims {
			for i := range c.Insurance {
				f(&c.Insurance[i])
			}
		}
	}
	each(func(x *Insurance) {
		if x.PayerKind == "" && columns.Meaning("insurance.payer_kind", x.PayerName) == "self_pay" {
			x.PayerKind = "self_pay"
		}
		if x.PayerKind != "" && x.PayerName != "" {
			k := value.Key(x.PayerName)
			if said[k] == nil {
				said[k] = map[string]bool{}
			}
			said[k][x.PayerKind] = true
		}
	})
	fillFrom := func(xs []Insurance, p *Patient) {
		if p == nil {
			return
		}
		for i := range xs {
			for _, y := range p.Insurance {
				if value.Key(xs[i].PayerName) == value.Key(y.PayerName) && (xs[i].MemberID == "" || value.Key(xs[i].MemberID) == value.Key(y.MemberID)) {
					fill(&xs[i].PayerKind, y.PayerKind)
					fill(&xs[i].PayerNo, y.PayerNo)
					fill(&xs[i].MemberID, y.MemberID)
					fill(&xs[i].GroupNo, y.GroupNo)
					break
				}
			}
		}
	}
	for _, t := range b.res.Trips {
		fillFrom(t.Insurance, b.patients[t.patient])
	}
	for _, c := range b.res.Claims {
		fillFrom(c.Insurance, b.patients[c.patient])
	}
	each(func(x *Insurance) {
		if ks := said[value.Key(x.PayerName)]; x.PayerKind == "" && len(ks) == 1 {
			for k := range ks {
				x.PayerKind = k
			}
		}
	})
}

func minutes(clock string) int {
	t, err := time.Parse("15:04", clock)
	if err != nil {
		return -1
	}
	return t.Hour()*60 + t.Minute()
}

// finish gives out ids, ties the records together and looks for impossible facts.
func (b *builder) finish() {
	b.kinds()
	ids := NewIDs(b.in.Known)
	who := map[*Patient]string{}
	for _, p := range b.res.Patients {
		keys := []string{p.key}
		for _, j := range p.Joined {
			keys = append(keys, j.Record.key)
		}
		id := ""
		for _, k := range keys {
			if x, ok := ids.Known["patient:"+k]; ok && id == "" {
				id = x
			}
		}
		if id == "" {
			want := "P-" + Hash(p.key)
			if len(p.OldNumbers) > 0 {
				want = p.OldNumbers[0]
			}
			id = ids.Give("patient", p.key, want)
		}
		p.PatientID = id
		who[p] = id
		for i := range p.Joined {
			j := &p.Joined[i]
			want := "P-" + Hash(j.Record.key)
			if len(j.Record.OldNumbers) > 0 {
				want = j.Record.OldNumbers[0]
			}
			j.PatientID = ids.Give("patient", j.Record.key, want)
			j.Record.PatientID = j.PatientID
		}
		if p.BirthDate == "" {
			b.problem("no_birth_date", p.key, nil, strings.Join(p.OldNumbers, ", "), p.LastName+", "+p.FirstName, 0)
		} else if p.BirthDate > b.today || p.DeathDate != "" && p.DeathDate < p.BirthDate {
			b.problem("dates_impossible", "p"+p.key, nil, strings.Join(p.OldNumbers, ", "), fmt.Sprintf("%s, %s: born %s, died %s", p.LastName, p.FirstName, p.BirthDate, p.DeathDate), 0)
		}
	}
	id := func(key string) string {
		if p := b.patients[key]; p != nil {
			return who[p]
		}
		return ""
	}
	// Each id is kept under the number alone and under number and person, so a
	// number shared by two people never swaps between them.
	give := func(kind, no, more, want string, shared bool) string {
		if x, ok := ids.Known[kind+":"+no+"|"+more]; ok {
			return x
		}
		var x string
		if y, ok := ids.Known[kind+":"+no]; ok && !shared {
			x = y
		} else {
			x = ids.Give(kind, no+"|"+more, want)
		}
		ids.Known[kind+":"+no+"|"+more] = x
		if _, ok := ids.Known[kind+":"+no]; !ok {
			ids.Known[kind+":"+no] = x
		}
		return x
	}
	rode := map[*Patient]map[string]bool{}
	ride := func(key, agency string) {
		if p := b.patients[key]; p != nil && agency != "" {
			if rode[p] == nil {
				rode[p] = map[string]bool{}
			}
			rode[p][agency] = true
		}
	}
	first, last := "", ""
	for _, t := range b.res.Trips {
		t.TripID = give("trip", t.OldNumber, t.patient, t.OldNumber, len(b.trips[t.OldNumber]) > 1)
		t.PatientID = id(t.patient)
		if n, ok := strings.CutPrefix(t.patient, "no:"); ok {
			t.OldPatient = n
		}
		if t.AgencyID == "" {
			for _, c := range b.byTrip[t] {
				fill(&t.AgencyID, c.AgencyID)
			}
		}
		if t.AgencyID == "" {
			b.problem("no_agency", "t"+t.OldNumber, nil, t.OldNumber, "trip "+t.OldNumber+" does not say which agency ran it", 0)
		}
		ride(t.patient, t.AgencyID)
		if t.Date != "" {
			if first == "" || t.Date < first {
				first = t.Date
			}
			last = max(last, t.Date)
		}
		why := ""
		p := b.patients[t.patient]
		switch {
		case t.Date > b.today:
			why = "in the future"
		case p != nil && p.BirthDate != "" && t.Date != "" && t.Date < p.BirthDate:
			why = "before the patient was born (" + p.BirthDate + ")"
		case p != nil && p.DeathDate != "" && t.Date > p.DeathDate:
			why = "after the patient died (" + p.DeathDate + ")"
		case t.Date != "" && t.Date < "1990-01-01":
			why = "very long ago"
		}
		if a, z := minutes(t.PickupTime), minutes(t.DropTime); why == "" && a >= 0 && z >= 0 && (z-a+1440)%1440 > 12*60 {
			b.problem("dates_impossible", "clock"+t.OldNumber, nil, t.OldNumber, "trip "+t.OldNumber+" arrives at "+t.DropTime+" and leaves at "+t.PickupTime, 0)
		}
		if why != "" {
			b.problem("dates_impossible", "t"+t.OldNumber, nil, t.OldNumber, "trip "+t.OldNumber+" on "+t.Date+" is "+why, 0)
		}
	}
	b.res.Dates = [2]string{first, last}
	for _, c := range b.res.Claims {
		payer := ""
		if len(c.Insurance) > 0 {
			payer = value.Key(c.Insurance[0].PayerName)
		}
		want := c.OldNumber
		shared := len(b.claims[c.OldNumber]) > 1
		if shared && c.Order > 1 {
			want = fmt.Sprintf("%s-%d", c.OldNumber, c.Order)
		}
		c.ClaimID = give("claim", c.OldNumber, fmt.Sprint(c.Order, payer), want, shared)
		c.PatientID = id(c.patient)
		if c.trip != nil {
			c.TripID = c.trip.TripID
			if c.trip.AgencyID != "" {
				c.AgencyID = c.trip.AgencyID
			}
		} else if c.AgencyID == "" {
			b.problem("no_agency", "c"+c.OldNumber, nil, c.OldNumber, "claim "+c.OldNumber+" does not say whose it is", c.Charge)
		}
		ride(c.patient, c.AgencyID)
	}
	for _, p := range b.res.Patients {
		if len(rode[p]) == 0 && p.agency != "" {
			p.AgencyIDs = []string{p.agency}
		}
		for a := range rode[p] {
			p.AgencyIDs = append(p.AgencyIDs, a)
		}
		sort.Strings(p.AgencyIDs)
	}
	for _, c := range b.res.Claims {
		if c.first != nil {
			c.CopyOf = c.first.ClaimID
		}
	}
	times := map[string]int{}
	next := func(key string) string {
		times[key]++
		if n := times[key]; n > 1 {
			return fmt.Sprint(key, "|", n)
		}
		return key
	}
	many := map[string]int{}
	for _, p := range b.res.Payments {
		many[p.OldNumber]++
	}
	for _, p := range b.res.Payments {
		key := next(p.key)
		want := p.OldNumber
		if want == "" || many[want] > 1 {
			want = strings.Trim(want+"-", "-")
			if want == "" {
				want = "PM"
			}
			want += "-" + Hash(key)
		}
		p.PaymentID = ids.Give("payment", Hash(key)+Hash(key+"x"), want)
		if p.claim != nil {
			p.ClaimID, p.PatientID, p.AgencyID = p.claim.ClaimID, p.claim.PatientID, p.claim.AgencyID
			if p.claim.trip != nil {
				p.trip = p.claim.trip
			}
		} else {
			p.PatientID = id(p.patient)
		}
		if p.trip != nil {
			p.TripID, p.AgencyID = p.trip.TripID, p.trip.AgencyID
			if p.PatientID == "" {
				p.PatientID = p.trip.PatientID
			}
		}
	}
	for _, n := range b.res.Notes {
		key := next("note|" + n.key)
		n.NoteID = ids.Give("note", Hash(key)+Hash(key+"x"), "N-"+Hash(key))
		n.PatientID = id(n.patient)
		if n.claim != nil {
			n.ClaimID, n.PatientID, n.AgencyID = n.claim.ClaimID, n.claim.PatientID, n.claim.AgencyID
		}
		if n.trip != nil {
			n.TripID, n.AgencyID = n.trip.TripID, n.trip.AgencyID
			if n.PatientID == "" {
				n.PatientID = n.trip.PatientID
			}
		}
	}
	b.res.IDs = ids.Known
	if b.res.Problems == nil {
		b.res.Problems = []Problem{}
	}
	sort.SliceStable(b.res.Problems, func(i, j int) bool {
		return kindAt[b.res.Problems[i].Kind] < kindAt[b.res.Problems[j].Kind]
	})
}
