// Package match says which visit at a hospital belongs to an ambulance trip.
//
// A wrong tie sends a stranger's insurance to a payer, so it ties by itself only when the
// name, the birth date and the time all speak for one visit and for no other.
package match

import (
	"slices"
	"strings"
	"time"

	"loadedmile/hospital/visit"
)

// Trip is what we know about a ride.
type Trip struct {
	AgencyID   string  `json:"agency_id"`
	TripID     string  `json:"trip_id"`
	Version    int64   `json:"version"`
	HospitalID string  `json:"hospital_id"`
	Way        string  `json:"way"` // to or from the hospital
	Date       string  `json:"service_date"`
	At         string  `json:"at"` // when the crew arrived with the patient, or left with them
	Patient    Patient `json:"patient"`
	// The hospital's own numbers, when the crew wrote them down.
	PatientNumber string `json:"patient_number,omitempty"`
	VisitNumber   string `json:"visit_number,omitempty"`
	Cancelled     bool   `json:"cancelled,omitempty"`
}

// Patient is the patient as the crew wrote it.
type Patient struct {
	Last    string         `json:"last_name"`
	First   string         `json:"first_name"`
	DOB     string         `json:"birth_date"`
	Sex     string         `json:"sex"`
	Phone   string         `json:"phone,omitempty"`
	Address *visit.Address `json:"address,omitempty"`
	Members []string       `json:"member_ids,omitempty"`
}

// Levels.
const (
	Sure  = "sure"
	Maybe = "maybe"
	No    = "no"
)

// Fit is how well one visit fits.
type Fit struct {
	Visit   *visit.Visit `json:"visit"`
	Level   string       `json:"level"`
	Agrees  []string     `json:"agrees"`
	Differs []string     `json:"differs"`
	apart   time.Duration
	exact   bool // name and birth date are the same to the letter
}

var nick = func() map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(`WILLIAM BILL WILL BILLY WILLIE LIAM;ROBERT BOB BOBBY ROB ROBBIE;RICHARD DICK RICK RICKY RICH;JAMES JIM JIMMY JAMIE;JOHN JACK JOHNNY;MARGARET PEGGY MAGGIE MEG MARGE;ELIZABETH LIZ BETH BETTY LIZZIE ELIZA LISA;KATHERINE KATHY KATE KATIE CATHERINE CATHY KATHRYN;PATRICIA PAT PATTY TRISH;JENNIFER JENNY JEN;THOMAS TOM TOMMY;CHARLES CHUCK CHARLIE;MICHAEL MIKE MICKEY MICHEAL;JOSEPH JOE JOEY;EDWARD ED EDDIE TED;THEODORE THEO TEDDY;ANTHONY TONY;DANIEL DAN DANNY;DAVID DAVE;STEVEN STEVE STEPHEN;SUSAN SUE SUZIE;BARBARA BARB;DEBORAH DEBBIE DEBRA DEB;REBECCA BECKY;SAMUEL SAM SAMMY;BENJAMIN BEN;KENNETH KEN KENNY;RONALD RON RONNIE;DONALD DON DONNIE;GERALD JERRY GERRY;LAWRENCE LARRY;FRANCISCO PANCHO PACO;JOSE PEPE;GUADALUPE LUPE LUPITA;JESUS CHUY;ALEJANDRO ALEX;ALEXANDER ALEC;MATTHEW MATT;TIMOTHY TIM;GREGORY GREG;ANDREW ANDY DREW;NICHOLAS NICK;CHRISTOPHER CHRIS;CHRISTINA CHRISTY TINA;VICTORIA VICKY;DOROTHY DOT DOTTIE;VIRGINIA GINNY;FRANCES FRAN;EUGENE GENE;HAROLD HAL;HENRY HANK;LEONARD LEN LENNY;RAYMOND RAY;WALTER WALT;FREDERICK FRED FREDDY;ARTHUR ART;ALBERT AL BERT`, ";") {
		f := strings.Fields(l)
		for _, n := range f {
			if _, ok := m[n]; !ok {
				m[n] = f[0]
			}
		}
	}
	return m
}()

// away counts how many letters differ, and stops at 3.
func away(a, b string) int {
	if a == b {
		return 0
	}
	x, y := []rune(a), []rune(b)
	if len(x)-len(y) > 2 || len(y)-len(x) > 2 {
		return 3
	}
	prev, cur, before := make([]int, len(y)+1), make([]int, len(y)+1), make([]int, len(y)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(x); i++ {
		cur[0] = i
		for j := 1; j <= len(y); j++ {
			c := 1
			if x[i-1] == y[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				cur[j] = min(cur[j], before[j-2]+1)
			}
		}
		before, prev, cur = prev, cur, before
	}
	return min(prev[len(y)], 3)
}

const (
	other = iota
	close
	same
)

func last(a, b string) int {
	x, y := visit.LastKey(a), visit.LastKey(b)
	switch {
	case x == "" || y == "":
		return other
	case x == y:
		return same
	}
	// One of two last names: "Garcia" and "Garcia Lopez", "Smith-Jones" and "Jones".
	parts := func(s string) (out []string) {
		for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '-' }) {
			if k := visit.Fold(p); len(k) > 2 {
				out = append(out, k)
			}
		}
		return
	}
	p, q := parts(a), parts(b)
	if len(p)+len(q) > 2 {
		for _, k := range p {
			if slices.Contains(q, k) {
				return same
			}
		}
	}
	if n := away(x, y); n == 1 && min(len(x), len(y)) > 3 || n == 2 && min(len(x), len(y)) > 7 {
		return close
	}
	return other
}

func first(a, b string) int {
	x, y := visit.Fold(a), visit.Fold(b)
	if x == "" || y == "" {
		return other
	}
	// The first of several given names, and the short forms of one.
	w := func(s string) string {
		if f := strings.Fields(s); len(f) > 0 {
			return visit.Fold(f[0])
		}
		return ""
	}
	p, q := w(a), w(b)
	switch {
	case x == y, p == q && len(p) > 1:
		return same
	case nick[p] != "" && nick[p] == nick[q]:
		return same
	case min(len(x), len(y)) >= 4 && (strings.HasPrefix(x, y) || strings.HasPrefix(y, x)):
		return same
	case min(len(p), len(q)) == 1 && p[0] == q[0]:
		return close
	case away(p, q) == 1 && min(len(p), len(q)) > 3 || away(p, q) == 2 && min(len(p), len(q)) > 7:
		return close
	}
	return other
}

func birth(a, b string) int {
	if a == "" || b == "" || len(a) != 10 || len(b) != 10 {
		return other
	}
	if a == b {
		return same
	}
	n := 0
	for i := range 10 {
		if a[i] != b[i] {
			n++
		}
	}
	if n == 1 || a[:4] == b[:4] && a[5:7] == b[8:] && a[8:] == b[5:7] {
		return close
	}
	return other
}

func house(a *visit.Address) string {
	if a == nil {
		return ""
	}
	n := strings.TrimSpace(a.Street)
	i := 0
	for i < len(n) && n[i] >= '0' && n[i] <= '9' {
		i++
	}
	if i == 0 || len(a.ZIP) < 5 {
		return ""
	}
	return n[:i] + "/" + a.ZIP[:5]
}

func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

func moment(s string, zone *time.Location) (t time.Time, clock bool) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	t, _ = time.ParseInLocation(visit.Day, s, zone)
	return t, false
}

const hour = time.Hour

// clock says whether the times fit, and how far apart they are.
func clock(t *Trip, v *visit.Visit, zone *time.Location) (fits bool, apart time.Duration) {
	at, exact := moment(t.At, zone)
	if at.IsZero() {
		at, exact = moment(t.Date, zone)
	}
	in, inExact := moment(v.Admit, zone)
	if in.IsZero() {
		in, inExact = v.First, true
	}
	out, outExact := moment(v.Discharge, zone)
	if at.IsZero() || in.IsZero() {
		return false, 0
	}
	day := func(x time.Time) time.Time {
		y, m, d := x.In(zone).Date()
		return time.Date(y, m, d, 12, 0, 0, 0, zone)
	}
	if t.Way == "from" {
		// The patient was there when the crew came. Some hospitals close a visit before the
		// patient is out of the door.
		if !exact || !inExact || !out.IsZero() && !outExact {
			if day(in).After(day(at)) || !out.IsZero() && day(out).Before(day(at)) {
				return false, 0
			}
			if out.IsZero() {
				return true, 0
			}
			return true, day(out).Sub(day(at)).Abs()
		}
		if in.After(at) || !out.IsZero() && out.Before(at.Add(-12*hour)) {
			return false, 0
		}
		if out.IsZero() {
			return true, 0
		}
		return true, out.Sub(at).Abs()
	}
	if !exact || !inExact {
		d := day(in).Sub(day(at)).Abs()
		if d <= 25*hour {
			return true, d
		}
	} else if d := in.Sub(at); d > -3*hour && d < 12*hour {
		return true, d.Abs()
	}
	// Brought back in the middle of a stay, such as after a test somewhere else.
	if in.Before(at) && (!out.IsZero() && out.After(at) || out.IsZero() && at.Sub(in) < 60*24*hour) {
		return true, 48 * hour
	}
	return false, 0
}

// Look compares one trip with one visit.
func Look(t *Trip, v *visit.Visit, zone *time.Location) Fit {
	f := Fit{Visit: v, Level: No, Agrees: []string{}, Differs: []string{}}
	p, q := &t.Patient, &v.Person
	if v.Status == "cancelled" || v.HospitalID != t.HospitalID {
		return f
	}
	fits, apart := clock(t, v, zone)
	f.apart = apart
	own := false // the hospital's own number, written down by the crew
	if x := plain(t.VisitNumber); x != "" && x == plain(v.Number) {
		own = true
		f.Agrees = append(f.Agrees, "the visit number")
	} else if x := plain(t.PatientNumber); x != "" && x == plain(v.MRN) {
		own = true
		f.Agrees = append(f.Agrees, "the hospital's patient number")
	}
	if !fits {
		if own {
			f.Differs = append(f.Differs, "the time")
		}
		return f
	}
	unnamed := q.Unnamed()
	l, g := last(p.Last, q.Last), first(p.First, q.First)
	if l == other || g == other { // the two names in each other's place
		if a, b := last(p.Last, q.First), first(p.First, q.Last); a == same && b == same {
			l, g = close, same
		}
	}
	b := birth(p.DOB, q.DOB)
	say := func(n int, what string, known bool) {
		if n == same {
			f.Agrees = append(f.Agrees, what)
		} else if known {
			f.Differs = append(f.Differs, what)
		}
	}
	if unnamed {
		f.Differs = append(f.Differs, "the hospital had no name yet")
	} else {
		say(l, "last name", true)
		say(g, "first name", true)
	}
	say(b, "birth date", p.DOB != "" && q.DOB != "")
	sexes := p.Sex != "" && q.Sex != "" && (p.Sex == "M" || p.Sex == "F")
	if sexes {
		say(map[bool]int{true: same}[p.Sex == q.Sex], "sex", true)
	}
	wrongSex := sexes && p.Sex != q.Sex
	home, member := false, false
	if x := plain(p.Phone); len(x) >= 10 && x[len(x)-10:] == plain(q.Phone) {
		home = true
		f.Agrees = append(f.Agrees, "phone")
	}
	if x := house(p.Address); x != "" && x == house(q.Address) {
		home = true
		f.Agrees = append(f.Agrees, "address")
	}
	for _, c := range v.Cards {
		for _, m := range p.Members {
			if x := plain(m); len(x) > 4 && x == plain(c.Member) && !member {
				member = true
				f.Agrees = append(f.Agrees, "insurance number")
			}
		}
	}
	f.exact = l == same && g == same && b == same && visit.Fold(p.First) == visit.Fold(q.First)
	if (&visit.Person{Last: p.Last, First: p.First}).Unnamed() {
		// Neither side knew the name. The hour and the hospital are all there is to go by.
		f.Agrees, f.Differs = []string{}, []string{"nobody knew the name when they came"}
		if own {
			f.Agrees = append(f.Agrees, "the hospital's number")
		}
		if own || v.Nameless && !wrongSex && apart <= 45*time.Minute {
			f.Level = Maybe
		}
		return f
	}
	missing := p.DOB == "" || q.DOB == ""
	switch {
	case unnamed:
		if own && b != other {
			f.Level = Maybe
		}
	case l == same && g == same && b == same && !wrongSex,
		own && l >= close && g >= close && (b >= close || missing) && !wrongSex,
		own && b == same && (l == same || g == same) && !wrongSex,
		l >= close && g >= close && b == same && l+g > close+close && (member || home) && !wrongSex && apart <= 90*time.Minute,
		l == same && g == same && (b == close || missing) && member && !wrongSex:
		f.Level = Sure
	case own,
		l >= close && g >= close && (b >= close || missing),
		b == same && (g == same || l == same) && (home || member || apart <= 2*hour):
		f.Level = Maybe
	}
	return f
}

// Choose looks at all visits. It gives the one that is sure, or else those a person should
// look at, the best first.
func Choose(t *Trip, vs []*visit.Visit, zone *time.Location) (*Fit, []Fit) {
	var sure, maybe []Fit
	for _, v := range vs {
		switch f := Look(t, v, zone); f.Level {
		case Sure:
			sure = append(sure, f)
		case Maybe:
			maybe = append(maybe, f)
		}
	}
	// Twins, and a father and son: a name to the letter wins over one that is only close.
	if n := slices.IndexFunc(sure, func(f Fit) bool { return f.exact }); n >= 0 && len(sure) > 1 {
		who := sure[n].Visit.MRN
		alone := who != ""
		for _, f := range sure {
			alone = alone && (!f.exact || f.Visit.MRN == who)
		}
		if alone {
			sure = slices.DeleteFunc(sure, func(f Fit) bool { return !f.exact })
		}
	}
	near := func(a, b Fit) int {
		if n := len(b.Agrees) - len(a.Agrees); n != 0 && a.Level == Maybe {
			return n
		}
		if a.apart != b.apart {
			return int(max(-1, min(1, a.apart-b.apart)))
		}
		return strings.Compare(a.Visit.Number, b.Visit.Number)
	}
	slices.SortFunc(sure, near)
	slices.SortFunc(maybe, near)
	if len(sure) == 1 || len(sure) > 1 && sure[0].apart <= 90*time.Minute && sure[1].apart >= sure[0].apart+3*hour {
		return &sure[0], nil
	}
	// The same patient twice on one day: the visit number the crew wrote settles it.
	for i, f := range sure {
		if t.VisitNumber != "" && plain(t.VisitNumber) == plain(f.Visit.Number) {
			return &sure[i], nil
		}
	}
	return nil, append(sure, maybe...)
}
