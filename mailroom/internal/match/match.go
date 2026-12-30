package match

import (
	"sort"
	"strings"

	"loadedmile/mailroom/internal/read"
)

// Clues are what a document says about whose it is.
type Clues struct {
	ClaimID, PayerClaim, TripID, Member, Auth string
	Name, DOB, Service, Origin, Dest          string
	From, To                                  string // dates an approval covers
	AgencyID                                  string // whose mailbox it came to, when known
	NamedAgency                               string // agency named on the page
	Payer                                     string
	Card                                      bool // an insurance card, which rarely says more than a name and a number
}

// Result is who the document is about. Status is trip, patient (the patient is
// certain and no single trip is meant), unsure or none.
type Result struct {
	Status  string
	Trip    *Trip
	Trips   []*Trip  // for an approval, every trip it covers
	Agreed  []string // facts that match the trip list
	Differs []string // facts that do not
	Close   []*Trip  // other trips that fit nearly as well
}

type scored struct {
	t                *Trip
	n                float64
	agreed, differs  []string
	number, who, day bool
}

const (
	no = iota
	closeTo
	same
)

// Same is SameName's answer when two names are the same.
const Same = same

// sameID compares two numbers, allowing for letters and digits that scans mix
// up. One other wrong character makes them close, never the same.
func sameID(a, b string) int {
	x, y := read.Canon(a), read.Canon(b)
	if x == "" || y == "" {
		return no
	}
	if x == y {
		return same
	}
	if len(x) == len(y) && len(x) >= 7 {
		d := 0
		for i := range x {
			if x[i] != y[i] {
				d++
			}
		}
		if d == 1 {
			return closeTo
		}
	}
	return no
}

func letters(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

func off(a, b string) int { // letters that differ, up to 2
	if a == b {
		return 0
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return 2
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if a[i:] == b[i+1:] || len(a) == len(b) && a[i+1:] == b[i+1:] {
		return 1
	}
	return 2
}

// SameName compares "Last, First Middle" names. A missing middle name is no
// difference; two different middle initials are.
func SameName(a, b string) int {
	al, af, _ := strings.Cut(a, ",")
	bl, bf, _ := strings.Cut(b, ",")
	x, y := strings.Fields(af), strings.Fields(bf)
	if len(x) == 0 || len(y) == 0 {
		return no
	}
	d := off(letters(al), letters(bl)) + off(letters(x[0]), letters(y[0]))
	if len(x) > 1 && len(y) > 1 && letters(x[1]) != "" && letters(y[1]) != "" && letters(x[1])[0] != letters(y[1])[0] {
		d++
	}
	switch d {
	case 0:
		return same
	case 1:
		return closeTo
	}
	return no
}

func placeLike(a, b string) bool {
	x, y := letters(a), letters(b)
	if len(x) < 6 || len(y) < 6 {
		return x == y
	}
	return strings.HasPrefix(x, y[:min(len(y), 9)]) || strings.HasPrefix(y, x[:min(len(x), 9)])
}

func weigh(t *Trip, c Clues) scored {
	s := scored{t: t}
	id := func(name, got, want string, full float64) {
		if got == "" || want == "" {
			return
		}
		switch sameID(got, want) {
		case same:
			s.n += full
			s.number = true
			s.agreed = append(s.agreed, name)
		case closeTo:
			s.n += full / 4
		default:
			s.n -= 2
			s.differs = append(s.differs, name)
		}
	}
	id("claim_id", c.ClaimID, t.ClaimID, 6)
	id("trip_id", c.TripID, t.TripID, 6)
	id("payer_claim_number", c.PayerClaim, t.PayerClaimNumber, 5)
	id("member_id", c.Member, t.MemberID, 3.5)
	id("auth_number", c.Auth, t.AuthNumber, 3.5)
	if c.Name != "" {
		switch SameName(c.Name, t.Patient.Name) {
		case same:
			s.n += 3
			s.who = true
			s.agreed = append(s.agreed, "patient_name")
		case closeTo:
			s.n += 1.5
			s.who = s.number // one wrong letter is let through only when a number agrees
			s.differs = append(s.differs, "patient_name_spelling")
		default:
			s.n -= 5
			s.differs = append(s.differs, "patient_name")
		}
	}
	day := func(name, got, want string) bool {
		if got == "" || want == "" {
			return false
		}
		if got == want {
			s.n += 3
			s.agreed = append(s.agreed, name)
			return true
		}
		s.n -= 4
		s.differs = append(s.differs, name)
		return false
	}
	if day("patient_dob", c.DOB, t.Patient.DOB) {
		s.who = s.who || s.number
	}
	s.day = day("service_date", c.Service, t.ServiceDate)
	if c.From != "" && c.To != "" {
		if t.ServiceDate >= c.From && t.ServiceDate <= c.To {
			s.n += 2
			s.day = true
			s.agreed = append(s.agreed, "approved_dates")
		} else {
			s.n -= 2
		}
	}
	for _, p := range [][3]string{{"origin", c.Origin, t.Origin}, {"destination", c.Dest, t.Destination}} {
		if p[1] == "" || p[2] == "" {
			continue
		}
		if placeLike(p[1], p[2]) {
			s.n += 1.2
			s.agreed = append(s.agreed, p[0])
		} else {
			s.n--
			s.differs = append(s.differs, p[0])
		}
	}
	for _, a := range []string{c.AgencyID, c.NamedAgency} {
		if a != "" && a != t.AgencyID {
			s.n -= 6
			s.differs = append(s.differs, "agency")
		} else if a != "" {
			s.n += 0.5
		}
	}
	if c.Payer != "" && t.Payer != "" && letters(c.Payer) == letters(t.Payer) {
		s.n += 0.5
		// A check often names no patient. Our own claim or trip number, with the
		// payer and the agency both agreeing, is enough.
		if c.Name == "" && c.NamedAgency == t.AgencyID && (has(s.agreed, "claim_id") || has(s.agreed, "trip_id")) {
			s.who = true
			s.agreed = append(s.agreed, "payer_name")
		}
	}
	return s
}

func has(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Find ties the clues to the trip list. A match needs two things that agree
// on their own, one of them saying who the patient is, and nothing else in the
// list that fits about as well.
func (b *Book) Find(c Clues) Result {
	var all []scored
	for i := range b.Trips {
		if s := weigh(&b.Trips[i], c); s.n > 2 || c.Card && s.n > 1 {
			all = append(all, s)
		}
	}
	if len(all) == 0 {
		return Result{Status: "none"}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].n > all[j].n })
	top := all[0]
	r := Result{Trip: top.t, Agreed: top.agreed, Differs: top.differs}
	person := func(t *Trip) bool { return t.AgencyID == top.t.AgencyID && t.Patient == top.t.Patient }
	otherPerson := false
	for _, s := range all[1:] {
		if s.n > top.n-2 {
			if !person(s.t) {
				otherPerson = true
			}
			r.Close = append(r.Close, s.t)
		}
	}
	if c.Card && top.who && !otherPerson && len(top.differs) == 1 && top.differs[0] == "member_id" && letters(c.Payer) == letters(top.t.Payer) {
		// Right name, right payer, new number: say whose it seems to be, and let
		// a person confirm.
		r.Status, r.Trips = "patient", []*Trip{top.t}
		return r
	}
	strong := top.n >= 5.5 && len(top.agreed) >= 2 && top.who
	if !strong || otherPerson {
		r.Status = "unsure"
		if top.n < 3.5 && !top.number {
			r.Status = "none"
			r.Trip = nil
		}
		return r
	}
	if c.From != "" && c.To != "" {
		for i := range b.Trips {
			if t := &b.Trips[i]; person(t) && t.ServiceDate >= c.From && t.ServiceDate <= c.To {
				r.Trips = append(r.Trips, t)
			}
		}
		if len(r.Trips) > 1 {
			r.Status = "patient"
			return r
		}
	}
	if len(r.Close) == 0 {
		// Without a trip number or a date, one patient with one trip is enough;
		// one with several is not.
		n := 0
		for i := range b.Trips {
			if person(&b.Trips[i]) {
				n++
			}
		}
		if n == 1 || top.day || c.ClaimID != "" && sameID(c.ClaimID, top.t.ClaimID) == same || c.TripID != "" && sameID(c.TripID, top.t.TripID) == same {
			r.Status = "trip"
			return r
		}
	}
	r.Status = "patient"
	for _, t := range r.Close {
		r.Trips = append(r.Trips, t)
	}
	r.Trips = append([]*Trip{top.t}, r.Trips...)
	return r
}

// Known is what the reader may recognize without a label.
func (b *Book) Known() read.Known {
	k := read.Known{IDs: map[string]string{}, Names: map[string]string{}}
	seen := map[string]bool{}
	for _, t := range b.Trips {
		if t.Payer != "" && !seen[t.Payer] {
			seen[t.Payer] = true
			k.Payers = append(k.Payers, t.Payer)
		}
		if l, f, ok := strings.Cut(t.Patient.Name, ", "); ok {
			fs := strings.Fields(f)
			key := letters(fs[0]) + " " + letters(l)
			if o := k.Names[key]; o == "" || o == t.Patient.Name {
				k.Names[key] = t.Patient.Name
			}
		}
		for name, v := range map[string]string{"claim_id": t.ClaimID, "trip_id": t.TripID, "payer_claim_number": t.PayerClaimNumber, "auth_number": t.AuthNumber, "member_id": t.MemberID} {
			if len(v) >= 6 {
				k.IDs[read.Canon(v)] = name
			}
		}
	}
	return k
}

// Named finds an agency named on a page.
func (b *Book) Named(text string) string {
	t := letters(text)
	hit := ""
	for _, a := range b.Agencies {
		if n := letters(a.Name); len(n) > 5 && strings.Contains(t, n) {
			if hit != "" {
				return ""
			}
			hit = a.AgencyID
		}
	}
	return hit
}
