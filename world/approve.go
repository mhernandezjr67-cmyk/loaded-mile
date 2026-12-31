package world

import (
	"fmt"
	"slices"
	"strings"
)

// Asked is one request to approve planned rides, as the payer has it on file.
type Asked struct {
	Payer                 *Payer
	Member, Last, First   string
	Birth, From, To, Code string
	Ways                  map[string]int // modifier letters, and rides
	TripRef               string
	File                  string // the payer's own number
	Said                  string // its first answer: A1, A2, A3, A4, A6, CT, NA
	Final                 string // what it decides in the end
	Number                string
	GoodFrom, GoodTo      string
	Again                 int // how often the same rides were asked for once more
	Shown                 bool
	Streets               []string // where the rides begin and end
}

// Approvals is where payers decide about planned rides (278 in, 278 out).
type Approvals struct {
	d     *Desk
	Files []*Asked
	Log   map[string]int
	// Knows gives the number and days a payer really gave for a trip. A request
	// about anything else is judged by chance.
	Knows func(tripRef string) *Auth
}

// Approvals opens the desk. It looks people up in the same files as d.
func (d *Desk) Approvals(knows func(string) *Auth) *Approvals {
	return &Approvals{d: d, Log: map[string]int{}, Knows: knows}
}

type rideAsk struct {
	inquiry
	version, purpose, from, to, code, ref, number string
	ways                                          map[string]int
	order                                         []string
	conditions, diagnoses, addresses              int
	reason                                        string
	streets                                       []string
}

func readAsk(raw string) (q rideAsk, err error) {
	segs, _, err := segments(raw)
	if err != nil {
		return q, err
	}
	raw = strings.TrimSpace(raw)
	q.sep = [4]string{raw[3:4], raw[104:105], raw[105:106], raw[82:83]}
	q.ways = map[string]int{}
	kind := ""
	for _, s := range segs {
		switch s[0] {
		case "ISA":
			q.sender, q.receiver, q.control = strings.TrimSpace(at(s, 6)), strings.TrimSpace(at(s, 8)), at(s, 13)
		case "GS":
			q.version = at(s, 8)
		case "ST":
			kind = at(s, 1)
		case "BHT":
			q.purpose, q.trace = at(s, 2), at(s, 3)
		case "NM1":
			switch at(s, 1) {
			case "X3":
				q.payerName, q.payer = at(s, 3), at(s, 9)
			case "1P":
				q.provider, q.npi = at(s, 3), at(s, 9)
			case "IL":
				q.last, q.first, q.member = at(s, 3), at(s, 4), at(s, 9)
			}
		case "N3":
			q.addresses++
			q.streets = append(q.streets, at(s, 1))
		case "TRN":
			q.inquiry.from = at(s, 3)
		case "DMG":
			q.birth = dash(at(s, 2))
		case "REF":
			switch at(s, 1) {
			case "EJ":
				q.ref = at(s, 2)
			case "NT", "BB":
				q.number = at(s, 2)
			}
		case "DTP":
			from, to, two := strings.Cut(at(s, 3), "-")
			if !two {
				to = from
			}
			q.from, q.to = dash(from), dash(to)
		case "HI":
			q.diagnoses = len(s) - 1
		case "CRC":
			q.conditions += len(s) - 3
		case "CR1":
			q.reason = at(s, 10)
		case "SV1":
			p := strings.Split(at(s, 1), q.sep[1])
			if len(p) < 3 {
				return q, fmt.Errorf("a ride has no letters for where it goes")
			}
			q.code, q.ways[p[2]] = p[1], number(at(s, 4))
			q.order = append(q.order, p[2])
		}
	}
	if kind != "278" {
		return q, fmt.Errorf("this is a %q, not a 278", kind)
	}
	if q.trace == "" || q.last == "" || q.payer == "" || q.from == "" {
		return q, fmt.Errorf("the request has no payer, patient, day or trace number")
	}
	return q, nil
}

// Answer takes a request for approval, or a question about an earlier one.
func (a *Approvals) Answer(raw string) (string, error) {
	q, err := readAsk(raw)
	if err != nil {
		return "", err
	}
	var p *Payer
	for _, x := range a.d.w.Payers {
		if x.ClearingID == q.payer {
			p = x
		}
	}
	again := strings.HasPrefix(q.version, "005010X215")
	purpose, tail := "11", "*18"
	if again {
		purpose, tail = "49", ""
	}
	out := []string{"BHT*0007*" + purpose + "*" + q.trace + "*20261231*0900" + tail, "HL*1**20*1"}
	seal := func(more ...string) (string, error) {
		return q.wrap("278", "HI", q.version, "2026-12-31", append(out, more...)), nil
	}
	if p == nil {
		return seal("NM1*X3*2*UNKNOWN*****PI*"+q.payer, "AAA*N**79*S")
	}
	out = append(out, "NM1*X3*2*"+upper(p.Name)+"*****PI*"+q.payer, "HL*2*1*21*1", "NM1*1P*2*"+q.provider+"*****XX*"+q.npi, "HL*3*2*22*1", "NM1*IL*1*"+q.last+"*"+q.first+"****MI*"+q.member)
	x, code := a.d.find(p, &inquiry{payer: q.payer, last: q.last, first: q.first, member: q.member, birth: q.birth, day: q.from})
	if code == "" && (x.from > q.from || x.to != "" && x.to < q.from) {
		code = "72" // not a member on that day
	}
	if code != "" {
		a.Log["refused with "+code]++
		return seal("AAA*N**" + code + "*C")
	}
	out = append(out, "DMG*D8*"+compact(q.birth))
	if again {
		return a.where(p, &q, seal)
	}
	a.Log["requests"]++
	if q.addresses != 2 || q.diagnoses == 0 || q.conditions == 0 {
		return seal("HL*4*3*EV*0", "TRN*2*"+q.trace+"*"+q.inquiry.from, "AAA*N**15*C") // something needed is missing
	}
	f := a.file(p, &q)
	return seal(a.show(f, &q, f.Said)...)
}

// file finds the rides on file, or opens a file and decides.
func (a *Approvals) file(p *Payer, q *rideAsk) *Asked {
	for _, f := range a.Files {
		if f.Payer == p && f.Member == q.member && f.Birth == q.birth && f.Code == q.code && slices.Equal(f.Streets, q.streets) && f.From <= q.to && q.from <= f.To && slices.ContainsFunc(q.order, func(w string) bool { return f.Ways[w] > 0 }) {
			f.Again++
			a.Log["asked twice for the same rides"]++
			return f
		}
	}
	d := Roll(a.d.w.Seed, "approval", p.PayerID, q.member, q.from, q.to)
	f := &Asked{Payer: p, Member: q.member, Last: q.last, First: q.first, Birth: q.birth, From: q.from, To: q.to, Code: q.code, Ways: q.ways, TripRef: q.ref, Streets: q.streets, File: "F" + d.digits(8), GoodFrom: q.from, GoodTo: q.to}
	given := a.Knows(q.ref)
	f.Number = "PA" + d.digits(9)
	if given != nil {
		f.Number, f.GoodFrom, f.GoodTo = given.Number, min(given.From, q.from), max(given.To, q.to)
	}
	rides := 0
	for _, n := range q.ways {
		rides += n
	}
	f.Final = "A1"
	n := d.N(100)
	if n < 60 && rides >= 6 { // plans like to trim a long series
		n = d.Between(20, 100)
	}
	switch {
	case !p.AuthNeeded:
		f.Said, f.Final = "NA", "NA"
	case n < 66:
		f.Said = "A1"
	case n < 84: // somebody has to read it first
		f.Said = "A4"
		if d.N(100) < 20 {
			f.Final = "A3"
		}
	case n < 90:
		f.Said, f.Final = "A3", "A3"
	case n < 95 && rides >= 6:
		f.Said, f.Final = "A6", "A6"
	case q.from < q.to:
		f.Said, f.Final = "short", "short" // approved, for the first half of the time only
	default:
		f.Said = "CT" // "call us", and on the phone it says yes
	}
	a.Log["first said "+f.Said]++
	a.Files = append(a.Files, f)
	return f
}

// show writes the decision about one file.
func (a *Approvals) show(f *Asked, q *rideAsk, said string) []string {
	f.Shown = f.Shown || said == f.Final
	n := 4
	out := []string{"HL*4*3*EV*1", "TRN*2*" + q.trace + "*" + q.inquiry.from, "UM*HS*I*56*41:B", "DTP*AAH*RD8*" + compact(f.From) + "-" + compact(f.To)}
	to, half := f.GoodTo, map[string]int{}
	for w, r := range f.Ways {
		half[w] = r
	}
	switch said {
	case "A1":
		out = append(out, "HCR*A1*"+f.Number)
	case "A3":
		out = append(out, "HCR*A3**0V") // not needed medically, in the payer's eyes
	case "A4", "NA":
		out = append(out, "HCR*"+said)
	case "CT":
		out = append(out, "HCR*CT", "MSG*CALL 512 555 0199")
	case "short":
		to = AddDays(f.From, max(1, DaysBetween(f.From, f.To)/2))
		out = append(out, "HCR*A1*"+f.Number)
	case "A6":
		out = append(out, "HCR*A6*"+f.Number)
		for w := range half {
			half[w] /= 2
		}
	}
	if said != "A4" && said != "CT" && said != "NA" && said != "A3" {
		out = append(out, "DTP*007*RD8*"+compact(f.GoodFrom)+"-"+compact(to))
	}
	out = append(out, "REF*NT*"+f.File)
	if said == "A3" || said == "NA" {
		return out
	}
	for _, w := range sorted(half) {
		n++
		out = append(out, fmt.Sprintf("HL*%d*4*SS*0", n), fmt.Sprintf("SV1*HC:%s:%s**UN*%d", f.Code, w, half[w]))
	}
	return out
}

// where says how a request stands now: decided, once it was being looked at.
func (a *Approvals) where(p *Payer, q *rideAsk, seal func(...string) (string, error)) (string, error) {
	a.Log["questions about a request"]++
	for _, f := range a.Files {
		if f.Payer == p && f.Member == q.member && f.Birth == q.birth && (f.File == q.number || q.number == "" && f.From == q.from && f.To == q.to) {
			said := f.Final
			if f.Said == "A4" && Roll(a.d.w.Seed, "still looking", f.File).N(100) < 15 {
				said = "A4"
			}
			q.code = f.Code
			return seal(a.show(f, q, said)...)
		}
	}
	return seal("HL*4*3*EV*0", "TRN*2*"+q.trace+"*"+q.inquiry.from, "AAA*Y**AA*C")
}

// File is what a plan has on file for a trip.
func (a *Approvals) File(tripRef string) *Asked {
	for _, f := range a.Files {
		if f.TripRef == tripRef {
			return f
		}
	}
	return nil
}
