package world

import (
	"fmt"
	"sort"
	"strings"
)

// policy is one policy as its payer's member file shows it.
type policy struct {
	p        *Payer
	member   string
	holder   person
	patient  *Patient
	from, to string // to is empty while it goes on
	added    string // the day the payer entered it, when that was later
}

// Desk is where payers answer "who is covered?" (270 in, 271 out).
type Desk struct {
	w        *World
	byNumber map[string][]*policy // payer|number
	byName   map[string][]*policy // payer|last|first|birth of the patient
	of       map[*Patient][]*policy
	died     map[*Patient]string
	Today    string // when set, nobody hears of a policy before the payer entered it
	Log      map[string]int
}

// ContractNumber is a Medicare Advantage plan's number with Medicare.
func (p *Payer) ContractNumber() string {
	return map[string]string{"MESQUITE-MA": "H9901", "PECANGROVE-MA": "H9902"}[p.PayerID]
}

func upper(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// Bare is a name or number without marks, as payers compare them.
func bare(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

// MedicareNumber is a patient's own Medicare number, which someone in a
// Medicare Advantage plan has too. It is empty for people without Medicare.
func (w *World) MedicareNumber(p *Patient) string {
	if p.Basis == "" || p.number != "" {
		return p.number
	}
	for _, c := range p.Covers {
		if c.Payer.Kind == "medicare" {
			return c.Member
		}
	}
	return mbi(Roll(w.Seed, "medicare number", p.PatientID))
}

// Members opens the payers' member files.
func (w *World) Members() *Desk {
	d := &Desk{w: w, byNumber: map[string][]*policy{}, byName: map[string][]*policy{}, of: map[*Patient][]*policy{}, died: map[*Patient]string{}, Log: map[string]int{}}
	add := func(x *policy) {
		d.of[x.patient] = append(d.of[x.patient], x)
		id := x.p.PayerID + "|"
		d.byNumber[id+bare(x.member)] = append(d.byNumber[id+bare(x.member)], x)
		k := id + bare(x.patient.Last) + "|" + bare(x.patient.First) + "|" + x.patient.Birth
		d.byName[k] = append(d.byName[k], x)
	}
	start := fmt.Sprintf("%d-01-01", w.Year)
	seen, late := map[*Patient]bool{}, map[*Patient]bool{}
	for _, t := range w.Trips {
		p := t.Patient
		if t.DiedBeforeLoading || t.DiedAfterLoading {
			d.died[p] = t.Date
		}
		if !seen[p] {
			seen[p] = true
			start := max(start, p.since)
			r := Roll(w.Seed, "policy", p.PatientID)
			own := person{p.Last, p.First, p.Birth, p.Sex}
			if p.Basis != "" {
				since := fmt.Sprintf("%d-%02d-01", w.Year-r.Between(1, 9), r.Between(1, 12))
				if p.Basis == "age" { // the month of the 65th birthday
					y, m := 0, 0
					fmt.Sscanf(p.Birth, "%d-%d", &y, &m)
					since = fmt.Sprintf("%d-%02d-01", y+65, m)
				}
				add(&policy{w.payer["MEDICARE"], w.MedicareNumber(p), own, p, max(since, p.since), p.until, ""})
			}
			for _, c := range p.Covers {
				switch c.Payer.Kind {
				case "medicare":
				case "commercial":
					h := own
					if p.Guardian != "" {
						h = person{p.Last, p.Guardian, p.GuardianBirth, "F"}
					}
					add(&policy{c.Payer, c.Member, h, p, start, p.until, ""})
				case "medicaid_plan": // the state knows the person too, and says who runs it
					from := fmt.Sprintf("%d-%02d-01", w.Year-1, r.Between(1, 12))
					add(&policy{c.Payer, c.Member, own, p, from, "", ""})
					add(&policy{w.payer["TXMEDICAID"], c.Member, own, p, from, "", ""})
				case "texas_medicaid":
					add(&policy{c.Payer, c.Member, own, p, fmt.Sprintf("%d-%02d-01", w.Year-1, r.Between(1, 12)), "", ""})
				default:
					add(&policy{c.Payer, c.Member, own, p, start, p.until, ""})
				}
			}
		}
		if l := p.Late; l != nil && t.Date >= l.From && !late[p] {
			late[p] = true
			add(&policy{p: w.payer["TXMEDICAID"], member: l.Member, holder: person{p.Last, p.First, p.Birth, p.Sex}, patient: p, from: l.From, added: l.Added})
		}
		if t.Has("old_coverage") { // the card in the wallet is from a plan that ended before the trip
			h := t.holder()
			ended := AddDays(t.Date, -Roll(w.Seed, "ended", t.TripID).Between(3, 200))
			if p.since != "" { // it ended with the old year
				ended = AddDays(p.since, -1)
			}
			add(&policy{w.Lapsed(t), "0Z" + t.Covers[0].Member[2:], h, p, fmt.Sprintf("%d-01-01", w.Year-2), ended, ""})
		}
	}
	return d
}

type inquiry struct {
	sep                                          [4]string // element, component, segment, repeat
	sender, receiver, control                    string
	payer, payerName, provider, npi, trace, from string
	last, first, member, birth, day              string
	types                                        []string
}

func readInquiry(raw string) (q inquiry, err error) {
	segs, _, err := segments(raw)
	if err != nil {
		return q, err
	}
	raw = strings.TrimSpace(raw)
	q.sep = [4]string{raw[3:4], raw[104:105], raw[105:106], raw[82:83]}
	kind := ""
	for _, s := range segs {
		switch s[0] {
		case "ISA":
			q.sender, q.receiver, q.control = strings.TrimSpace(at(s, 6)), strings.TrimSpace(at(s, 8)), at(s, 13)
		case "ST":
			kind = at(s, 1)
		case "NM1":
			switch at(s, 1) {
			case "PR":
				q.payerName, q.payer = at(s, 3), at(s, 9)
			case "1P":
				q.provider, q.npi = at(s, 3), at(s, 9)
			case "IL":
				q.last, q.first, q.member = at(s, 3), at(s, 4), at(s, 9)
			case "03":
				q.last, q.first = at(s, 3), at(s, 4)
			}
		case "TRN":
			q.trace, q.from = at(s, 2), at(s, 3)
		case "DMG":
			q.birth = dash(at(s, 2))
		case "DTP":
			if at(s, 1) == "291" {
				q.day = dash(at(s, 3))
			}
		case "EQ":
			q.types = append(q.types, strings.Split(at(s, 1), q.sep[3])...)
		}
	}
	if kind != "270" {
		return q, fmt.Errorf("this is a %q, not a 270", kind)
	}
	if q.trace == "" || q.last == "" || q.payer == "" {
		return q, fmt.Errorf("the question has no payer, patient or trace number")
	}
	return q, nil
}

// Answer answers one 270 with a 271, from the payer's own files.
func (d *Desk) Answer(raw string) (string, error) {
	q, err := readInquiry(raw)
	if err != nil {
		return "", err
	}
	var p *Payer
	for _, x := range d.w.Payers {
		if x.ClearingID == q.payer {
			p = x
		}
	}
	d.Log["questions"]++
	add := []string{"BHT*0022*11*" + q.trace + "*" + compact(q.day) + "*0900", "HL*1**20*1"}
	if p == nil {
		return q.seal(append(add, "NM1*PR*2*UNKNOWN*****PI*"+q.payer, "AAA*N**79*S")), nil
	}
	add = append(add, "NM1*PR*2*"+upper(p.Name)+"*****PI*"+q.payer, "PER*IC*SAMPLE HELP DESK*TE*5125550100", "HL*2*1*21*1", "NM1*1P*2*"+q.provider+"*****XX*"+q.npi)
	x, code := d.find(p, &q)
	refuse := func(code string) (string, error) {
		d.Log["refused with "+code]++
		s := "NM1*IL*1*" + q.last + "*" + q.first
		if q.member != "" {
			s += "****MI*" + q.member
		}
		return q.seal(append(add, "HL*3*2*22*0", "TRN*2*"+q.trace+"*"+q.from, s, "AAA*N**"+code+"*C")), nil
	}
	if code != "" {
		return refuse(code)
	}
	d.Log["found"]++
	child := x.holder.First != x.patient.First || x.holder.Birth != x.patient.Birth
	who := func(role string, h person, member string) {
		mid := ""
		if h.First == x.patient.First {
			mid = x.patient.Middle
		}
		s := "NM1*" + role + "*1*" + upper(h.Last) + "*" + upper(h.First) + "*" + mid
		if member != "" {
			s += "***MI*" + member
		}
		town := x.patient.Town
		add = append(add, strings.TrimRight(s, "*"), "N3*"+upper(x.patient.Street), "N4*"+upper(town.City())+"*TX*"+town.Zip()+x.patient.Zip4, "DMG*D8*"+compact(h.Birth)+"*"+h.Sex)
	}
	if child {
		add = append(add, "HL*3*2*22*1")
		who("IL", x.holder, x.member)
		add = append(add, "HL*4*3*23*0", "TRN*2*"+q.trace+"*"+q.from)
		who("03", person{x.patient.Last, x.patient.First, x.patient.Birth, x.patient.Sex}, "")
		add = append(add, "INS*N*19")
	} else {
		add = append(add, "HL*3*2*22*0", "TRN*2*"+q.trace+"*"+q.from)
		who("IL", x.holder, x.member)
	}
	if died := d.died[x.patient]; died != "" && died < q.day {
		add = append(add, "DTP*442*D8*"+compact(died))
	}
	add = append(add, d.benefits(x, q.day)...)
	return q.seal(add), nil
}

// find looks a person up the way payers do. Medicare never searches by name.
func (d *Desk) find(p *Payer, q *inquiry) (*policy, string) {
	in := func(x *policy) bool { return x.from <= q.day && (x.to == "" || q.day <= x.to) }
	known := func(list []*policy) (out []*policy) {
		for _, x := range list {
			if x.added == "" || x.added <= d.Today {
				out = append(out, x)
			}
		}
		return
	}
	best := func(list []*policy) *policy {
		if len(list) == 0 {
			return nil
		}
		for _, x := range list {
			if in(x) {
				return x
			}
		}
		return list[len(list)-1]
	}
	if q.member == "" {
		if p.Kind == "medicare" {
			return nil, "72"
		}
		list := known(d.byName[p.PayerID+"|"+bare(q.last)+"|"+bare(q.first)+"|"+q.birth])
		people := map[*Patient]bool{}
		for _, x := range list {
			people[x.patient] = true
		}
		switch len(people) {
		case 0:
			return nil, "75"
		case 1:
			return best(list), ""
		}
		return nil, "68" // two people with one name and birth date
	}
	list := known(d.byNumber[p.PayerID+"|"+bare(q.member)])
	if len(list) == 0 {
		return nil, "72"
	}
	code, fit := "73", []*policy{}
	for _, x := range list {
		for _, h := range []person{x.holder, {x.patient.Last, x.patient.First, x.patient.Birth, x.patient.Sex}} {
			if bare(h.Last) != bare(q.last) || q.first != "" && bare(h.First) != bare(q.first) {
				continue
			}
			if q.birth != "" && h.Birth != q.birth {
				code = "71"
				continue
			}
			fit = append(fit, x)
			break
		}
	}
	if len(fit) == 0 {
		return nil, code
	}
	return best(fit), ""
}

// benefits says what the policy is worth on a day.
func (d *Desk) benefits(x *policy, day string) (out []string) {
	when := "DTP*291*D8*" + compact(x.from)
	if x.to != "" && x.p.Kind != "medicare" { // Medicare goes on; only what stands beside it changed

		when = "DTP*291*RD8*" + compact(x.from) + "-" + compact(x.to)
	}
	add := func(s ...string) { out = append(out, s...) }
	named := func(name string) { add("LS*2120", "NM1*PRP*2*"+upper(name), "LE*2120") }
	year := day[:4]
	switch x.p.Kind {
	case "medicare":
		if day < x.from {
			add("EB*6**30")
			return
		}
		why := map[string]string{"age": "0 - Beneficiary insured due to age OASI", "disability": "1 - Beneficiary insured due to disability", "esrd": "2 - Beneficiary insured due to End Stage Renal Disease ESRD"}[x.patient.Basis]
		for _, part := range []string{"MA", "MB"} {
			add("EB*1**30*"+part, when)
			if why != "" {
				add("MSG*" + why)
			}
		}
		add("EB*C**30*MB**23*"+fmt.Sprint(feesOn(day).deductible/100), "DTP*291*RD8*"+year+"0101-"+year+"1231", "EB*A**30*MB**27**.2", "DTP*291*RD8*"+year+"0101-"+year+"1231")
		if x.patient.QMB {
			add("EB*R***QM*TX QMB Plan", "DTP*290*D8*"+year+"0101")
		}
		for _, c := range x.patient.Covers {
			switch {
			case c.Payer.Kind == "medicare_advantage":
				add("EB*U**30*HN", "REF*18*"+c.Payer.ContractNumber(), "REF*N6*001*"+upper(c.Payer.Name), "DTP*290*D8*"+year+"0101", "MSG*MA Bill Option Code- C")
				named(c.Payer.Name)
			case c.Payer.Kind == "commercial" && c.Job:
				add("EB*R**30*12", "REF*IG*"+c.Group, "DTP*290*D8*"+year+"0101")
				named(c.Payer.Name)
			}
		}
	case "texas_medicaid":
		if x.patient.QMBOnly {
			add("EB*1**30*QM", when)
		} else {
			add("EB*1**30^59*MC*TEXAS MEDICAID", when)
			for _, c := range x.patient.Covers {
				if c.Payer.Kind == "medicaid_plan" {
					named(c.Payer.Name)
				}
			}
			if x.patient.QMB {
				add("EB*1**30*QM", when)
			}
		}
	default:
		if x.to != "" && x.to < day {
			add("EB*6**30", "DTP*347*D8*"+compact(x.to)) // ended on
			return
		}
		kind := map[string]string{"medicare_advantage": "HN", "commercial": "C1", "medicare_supplement": "SP", "medicaid_plan": "MC"}[x.p.Kind]
		add("EB*1*IND*30*"+kind+"*"+upper(x.p.Name), when, "EB*C*IND*30***23*500")
	}
	return
}

// seal puts the envelope around a 271, dated the day that was asked about.
func (q *inquiry) seal(body []string) string {
	return q.wrap("271", "HB", "005010X279A1", q.day, body)
}

// wrap puts the envelope around an answer, in the separators the question used.
func (q *inquiry) wrap(kind, group, version, day string, body []string) string {
	day = compact(day)
	if len(day) != 8 {
		day = "20260101"
	}
	out := []string{fmt.Sprintf("ISA*00*          *00*          *ZZ*%-15s*ZZ*%-15s*%s*0900*^*00501*%s*0*T*:", q.receiver, q.sender, day[2:], q.control), "GS*" + group + "*" + q.receiver + "*" + q.sender + "*" + day + "*0900*1*X*" + version, "ST*" + kind + "*0001*" + version}
	out = append(append(out, body...), fmt.Sprintf("SE*%d*0001", len(body)+2), "GE*1*1", "IEA*1*"+q.control)
	marks := strings.NewReplacer("*", q.sep[0], ":", q.sep[1], "^", q.sep[3], "\x00", q.sep[2])
	return marks.Replace(strings.Join(out, "\x00") + "\x00")
}

// Card is what the crew wrote down from the patient's cards and own words, with
// the mistakes the trip was given.
type Card struct{ Last, First, Birth, Sex, PayerName, Member string }

// CardFor is the card as the crew copied it.
func (w *World) CardFor(t *Trip) Card {
	p := t.Patient
	c := Card{Last: p.Last, First: p.First, Birth: p.Birth, Sex: p.Sex}
	if len(t.Shown()) == 0 || t.Has("coverage_unknown") {
		return c
	}
	c.PayerName, c.Member = t.Shown()[0].Payer.Name, t.Shown()[0].Member
	if len(p.Covers) > 0 && t.Covers[0].Payer != p.Covers[0].Payer { // an injury: they still show their health card
		c.PayerName, c.Member = p.Covers[0].Payer.Name, p.Covers[0].Member
		return c
	}
	for _, k := range []string{"member_id_typo", "two_details_wrong", "unchecked_typo"} {
		if t.Has(k) {
			c.Member = t.flawAt[k].Note
		}
	}
	if t.Has("two_details_wrong") {
		c.Birth = AddDays(p.Birth, 1)
	}
	if p.Guardian == "" { // a parent's details are not on the child's chart
		if t.Has("name_typo") {
			c.Last = t.flawAt["name_typo"].Note
		}
		if t.Has("birth_date_typo") {
			c.Birth = t.flawAt["birth_date_typo"].Note
		}
	}
	if t.Has("old_coverage") {
		c.PayerName, c.Member = w.Lapsed(t).Name, "0Z"+t.Covers[0].Member[2:]
	}
	return c
}

// TrueCard is the same card, read right.
func (w *World) TrueCard(t *Trip) Card {
	p := t.Patient
	c := Card{Last: p.Last, First: p.First, Birth: p.Birth, Sex: p.Sex}
	if len(p.Covers) > 0 {
		c.PayerName, c.Member = p.Covers[0].Payer.Name, p.Covers[0].Member
	}
	return c
}

// Policies lists every policy the patient has that day, and whether asking
// payers can show it. A supplement is not on Medicare's list, and insurance that
// pays for one injury answers no such questions.
func (d *Desk) Policies(t *Trip) (out []Held) {
	seen := map[*Payer]bool{} // someone in a health plan that runs Medicaid is billed to the plan, not to the state
	covers := t.Covers
	if t.Added != "" && d.Today < t.Added {
		covers = t.Shown()
	}
	for _, c := range append(append([]Cover{}, covers...), t.Patient.Covers...) {
		if !seen[c.Payer] {
			seen[c.Payer] = true
			out = append(out, Held{c.Payer, c.Member, c.Payer.Kind != "medicare_supplement" && c.Payer.Kind != "auto_no_fault" && c.Payer.Kind != "workers_comp"})
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Payer.PayerID < out[b].Payer.PayerID })
	return
}

// Held is one policy someone really has.
type Held struct {
	Payer    *Payer
	Member   string
	Findable bool
}
