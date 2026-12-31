// Package fake makes up hospitals: what their systems send all day, about our patients and
// about everybody else, with the slips real registration desks make. It keeps the right
// answers beside it, so that the program can be judged.
package fake

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"loadedmile/hospital/match"
	"loadedmile/hospital/visit"
)

// Truth is the right answer for one trip.
type Truth struct {
	Visit  string // the number of the right visit, or empty when the hospital never sent it
	Payer  string // first insurance at the end
	Member string
	Stay   bool   // became an inpatient
	Case   string // what is odd about this one
}

// Line is one message on its way: when it leaves the hospital, and its text.
type Line struct {
	Hospital string
	At       time.Time
	Text     string
}

// Town is everything.
type Town struct {
	Hospitals []visit.Hospital
	Trips     []match.Trip
	Ready     []time.Time // when the chart of each trip is finished
	Truth     map[string]Truth
	Lines     []Line
	Patients  int // all the hospitals saw
}

var (
	lasts  = strings.Fields("Ravenel Thibodeaux Quillen Okonkwo Garza Benavides Trujillo Whitcomb Pemberton Castellanos Nguyen Ledbetter Stockard Villarreal Ashworth Cantu Broussard Delacroix Haverford Zamorano Killebrew Mayfield Guidry Escobedo Tran Overstreet Pickering Saldana Fontenot Hargrove Ibarra Lindqvist Montemayor Prudhomme Rutledge Sandoval Tillery Ybarra Alderete Bickham Crenshaw Dunleavy")
	women  = strings.Fields("Minerva Delphine Corazon Beatriz Eugenia Rosalind Philippa Marisol Henrietta Imogen Guadalupe Winifred Katherine Elizabeth Margaret Araceli Leonor Tabitha Yolanda Cordelia")
	men    = strings.Fields("Otis Barnaby Leopold Ernest Octavio Lionel Cornelius Rodrigo Thaddeus Ambrose Francisco William Robert Michael Augustine Desmond Ignacio Percival Reginald Santiago")
	street = strings.Fields("Oak Willow Heron Saltgrass Pecan Mesquite Bayou Magnolia Cypress Juniper Sycamore Laurel")
	kinds  = map[byte]string{'M': "0123456789", 'A': "ACDEFGHJKMNPQRTUVWXY"}
)

type person struct {
	last, first, middle, sex string
	dob                      time.Time
	street, city, zip, phone string
	mrn                      string
	cards                    [][4]string // plan code, name, number, group
	kind                     string
}

type maker struct {
	r    *rand.Rand
	t    *Town
	n    int // message numbers
	used map[int]bool
	zone *time.Location
}

// fresh is a number nobody else has. No hospital gives one number to two people.
func (m *maker) fresh(from, n int) int {
	for {
		if x := from + m.r.IntN(n); !m.used[x] {
			m.used[x] = true
			return x
		}
	}
}

func (m *maker) one(l []string) string { return l[m.r.IntN(len(l))] }
func (m *maker) in(p float64) bool     { return m.r.Float64() < p }

func (m *maker) mbi() string {
	b := []byte("1")
	for _, c := range "AXMAXMAAMM" {
		s := kinds['A']
		if c == 'M' || c == 'X' && m.in(.5) {
			s = kinds['M']
		}
		b = append(b, s[m.r.IntN(len(s))])
	}
	return string(b)
}

func (m *maker) person() *person {
	p := &person{last: m.one(lasts), sex: "F", first: m.one(women)}
	if m.in(.5) {
		p.sex, p.first = "M", m.one(men)
	}
	if m.in(.12) {
		p.last += "-" + m.one(lasts)
	}
	p.middle = string("ABCDEFGHJKLMNPRST"[m.r.IntN(17)])
	age := 20 + m.r.IntN(72)
	if m.in(.06) {
		age = m.r.IntN(17)
	}
	p.dob = time.Date(2026-age, time.Month(1+m.r.IntN(12)), 1+m.r.IntN(28), 0, 0, 0, 0, time.UTC)
	p.street, p.city, p.zip = fmt.Sprintf("%d %s St", 100+m.r.IntN(9800), m.one(street)), "Fennmoor", fmt.Sprintf("770%02d", m.r.IntN(99))
	p.phone = fmt.Sprintf("(713)555-%04d", m.r.IntN(10000))
	p.mrn = fmt.Sprintf("%07d", m.fresh(1000000, 8999999))
	num := func(pre string, n int) string { return pre + fmt.Sprint(m.r.IntN(9*pow(n-1))+pow(n-1)) }
	switch x := m.r.Float64(); {
	case age >= 65 && x < .5:
		p.kind = "medicare"
		p.cards = [][4]string{{"MCRB", "MEDICARE PART A AND B", m.mbi(), ""}}
		if m.in(.6) {
			p.cards = append(p.cards, [4]string{"SUPP", "PELICAN MEDICARE SUPPLEMENT", num("PS", 7), "G"})
		}
	case age >= 65:
		p.kind = "medicare_advantage"
		p.cards = [][4]string{{"MADV", "PELICAN MEDICARE ADVANTAGE HMO", num("PMA", 8), "H4455"}}
	case x < .3:
		p.kind = "texas_medicaid"
		p.cards = [][4]string{{"TXMCD", "TMHP TRADITIONAL MEDICAID", num("", 9), ""}}
	case x < .75:
		p.kind = "commercial"
		p.cards = [][4]string{{"GULF", "GULFSTAR HEALTH PPO", num("GSW", 9), num("", 6)}}
	default:
		p.kind = "none"
	}
	return p
}

func pow(n int) int {
	x := 1
	for range n {
		x *= 10
	}
	return x
}

// Make makes up a number of days with a number of trips, and about ten times as many
// other patients.
func Make(seed uint64, trips, others int, from time.Time, days int) *Town {
	zone, _ := time.LoadLocation("America/Chicago")
	m := &maker{used: map[int]bool{}, r: rand.New(rand.NewPCG(seed, 77)), zone: zone, t: &Town{Truth: map[string]Truth{}, Hospitals: []visit.Hospital{
		{HospitalID: "STB", Name: "St. Brendan Medical Center", Senders: []string{"EPIC|STB"}, Observation: []string{"OBV"}, Plans: map[string]visit.Plan{"MCRB": {Name: "Medicare Part B", Kind: "medicare"}}},
		{HospitalID: "HPH", Name: "Harbor Point Heart Hospital", Senders: []string{"HPH"}, VisitNumber: "PID-18", MemberID: "IN1-49"},
		{HospitalID: "LVG", Name: "Lavaca General", Senders: []string{"MEDITECH|LVG"}},
	}}}
	span := time.Duration(days) * 24 * time.Hour
	for range others {
		p := m.person()
		h := m.r.IntN(3)
		m.stay(h, p, from.Add(time.Duration(m.r.Int64N(int64(span)))), "", "")
	}
	for i := range trips {
		m.trip(i, from.Add(time.Duration(m.r.Int64N(int64(span)))))
	}
	return m.t
}

func (m *maker) trip(i int, at time.Time) {
	h := m.r.IntN(3)
	hos := m.t.Hospitals[h]
	id := fmt.Sprintf("BAY-26-%05d", 10000+i)
	p := m.person()
	at = at.Truncate(time.Minute)
	t := match.Trip{AgencyID: "BAY", TripID: id, Version: 1, HospitalID: hos.HospitalID, Way: "to", Date: at.In(m.zone).Format(visit.Day), At: at.In(m.zone).Format(time.RFC3339),
		Patient: match.Patient{Last: p.last, First: p.first, DOB: p.dob.Format(visit.Day), Sex: p.sex, Phone: p.phone, Address: &visit.Address{Street: p.street, City: p.city, State: "TX", ZIP: p.zip}}}
	if len(p.cards) > 0 && m.in(.4) {
		t.Patient.Members = []string{p.cards[0][2]}
	}
	if m.in(.25) {
		t.Patient.Phone = ""
	}
	if m.in(.15) {
		t.Patient.Address = nil
	}
	tr := Truth{Case: "plain"}
	how := ""
	switch x := m.r.Float64(); {
	case x < .05:
		tr.Case, how = "no name at first", "trauma"
	case x < .08:
		tr.Case = "the hospital never sent it"
	case x < .11:
		tr.Case = "the crew misspelled the first name"
		t.Patient.First = m.slip(p.first)
	case x < .14:
		tr.Case = "the crew misspelled the last name"
		t.Patient.Last = m.slip(p.last)
	case x < .17:
		tr.Case = "the crew has the birth date wrong"
		d := p.dob.AddDate(0, 0, 1)
		if m.in(.5) && p.dob.Day() <= 12 {
			d = time.Date(p.dob.Year(), time.Month(p.dob.Day()), int(p.dob.Month()), 0, 0, 0, 0, time.UTC)
		}
		t.Patient.DOB = d.Format(visit.Day)
	case x < .19:
		tr.Case = "a twin came the same hour"
		q := *p
		q.first = m.one(men)
		if p.sex == "F" {
			q.first = m.one(women)
		}
		if q.first == p.first {
			q.first = "Morgan"
		}
		q.mrn, q.cards = fmt.Sprintf("%07d", m.fresh(1000000, 8999999)), nil
		m.stay(h, &q, at.Add(time.Duration(m.r.IntN(30))*time.Minute), "", "")
	case x < .22:
		tr.Case = "back again the same evening"
		m.stay(h, p, at.Add(9*time.Hour), "", "short")
	case x < .25:
		tr.Case = "a namesake with another birthday"
		q := m.person()
		q.last, q.first, q.sex = p.last, p.first, p.sex
		m.stay(h, q, at.Add(time.Duration(m.r.IntN(60))*time.Minute), "", "")
	case x < .28:
		tr.Case = "the crew has no birth date"
		t.Patient.DOB = ""
	case x < .30:
		tr.Case = "the crew does not know who it is"
		t.Patient = match.Patient{Last: "Unknown", First: "Patient", Sex: p.sex}
		how = "trauma"
	case x < .32:
		tr.Case, how = "registered twice, one taken back", "cancelled"
	case x < .36:
		tr.Case = "picked up when leaving"
		t.Way = "from"
	}
	reg := at.Add(time.Duration(m.r.IntN(25)-5) * time.Minute)
	if t.Way == "from" {
		reg = at.Add(-time.Duration(20+m.r.IntN(70)) * time.Hour)
		how = "leaves " + at.Add(-time.Duration(m.r.IntN(50))*time.Minute).UTC().Format(time.RFC3339)
	}
	if tr.Case != "the hospital never sent it" {
		tr.Visit, tr.Stay = m.stay(h, p, reg, id, how)
	}
	tr.Payer = p.kind
	if len(p.cards) > 0 {
		tr.Member = p.cards[0][2]
	}
	if m.in(.1) && tr.Visit != "" {
		t.VisitNumber = tr.Visit
	}
	m.t.Trips = append(m.t.Trips, t)
	// Most charts are done within hours, some the next day.
	m.t.Ready = append(m.t.Ready, at.Add(time.Duration(20+m.r.IntN(200))*time.Minute+time.Duration(m.r.IntN(100)/90)*30*time.Hour))
	m.t.Truth[id] = tr
}

func (m *maker) slip(s string) string {
	b := []byte(s)
	i := 1 + m.r.IntN(len(b)-1)
	switch m.r.IntN(3) {
	case 0:
		b[i] = byte('a' + m.r.IntN(26))
	case 1:
		b = append(b[:i], b[i+1:]...)
	default:
		b[i-1], b[i] = b[i], b[i-1]
	}
	return strings.Title(strings.ToLower(string(b))) //nolint:staticcheck // made-up names are plain ASCII
}

// stay writes everything the hospital sends about one visit.
func (m *maker) stay(h int, p *person, at time.Time, _, how string) (number string, inpatient bool) {
	m.t.Patients++
	hos := m.t.Hospitals[h]
	number = fmt.Sprintf("%s%08d", []string{"3", "H", "LG"}[h], m.fresh(10000000, 89999999))
	stamp := func(t time.Time) string {
		if h == 0 {
			return t.In(m.zone).Format("20060102150405-0700")
		}
		return t.In(m.zone).Format("200601021504")
	}
	who, mrn := p.last+"^"+p.first+"^"+p.middle, p.mrn
	if how == "trauma" {
		who, mrn = m.one([]string{"TRAUMA^ZULU", "DOE^JOHN", "UNKNOWN^PATIENT"}), "9"+p.mrn
	}
	class := "E"
	born := p.dob.Format("20060102")
	if how == "trauma" {
		born = ""
	}
	var out time.Time
	code := ""
	send := func(t time.Time, event string, cards bool, extra ...string) {
		m.n++
		sep := "\r"
		ver, app := "2.5.1", "EPIC"
		if h == 1 {
			app = "MILL"
		}
		if h == 2 {
			sep, ver, app = "\r\n", "2.3", "MEDITECH"
		}
		sent := t.Add(time.Duration(5+m.r.IntN(50)) * time.Second)
		seg := []string{fmt.Sprintf(`MSH|^~\&|%s|%s|LOADEDMILE|BAY|%s||ADT^%s|%s%d|P|%s`, app, hos.HospitalID, sent.In(m.zone).Format("20060102150405"), event, hos.HospitalID, m.n, ver),
			"EVN|" + event + "|" + stamp(t)}
		id := mrn + "^^^" + hos.HospitalID + "^MR"
		acct := ""
		if h == 1 {
			acct = number + "^^^HPH^FIN"
		}
		if h == 2 {
			id = mrn
		}
		pid := make([]string, 31)
		pid[0], pid[1], pid[3], pid[5], pid[7], pid[8], pid[18] = "PID", "1", id, strings.ToUpper(who), born, p.sex, acct
		pid[19] = fmt.Sprintf("%03d-%02d-%04d", 100+m.r.IntN(800), 1+m.r.IntN(98), 1+m.r.IntN(9998))
		if who[0] == p.last[0] && how != "trauma" || event != "A04" && born != "" {
			pid[11], pid[13] = strings.ToUpper(p.street)+"^^"+strings.ToUpper(p.city)+"^TX^"+p.zip+"^^H", p.phone+"^PRN^PH"
		}
		seg = append(seg, strings.TrimRight(strings.Join(pid, "|"), "|"))
		seg = append(seg, extra...)
		if event != "A40" {
			pv := make([]string, 46)
			pv[0], pv[1], pv[2], pv[44] = "PV1", "1", class, stamp(at)
			if h != 1 {
				pv[19] = number
			}
			if !out.IsZero() {
				pv[36], pv[45] = code, stamp(out)
			}
			seg = append(seg, strings.TrimRight(strings.Join(pv, "|"), "|"))
		}
		if cards {
			if len(p.cards) == 0 {
				seg = append(seg, "IN1|1|SELF||SELF PAY")
			}
			for i, c := range p.cards {
				in := make([]string, 50)
				in[0], in[1], in[2], in[4], in[8], in[17] = "IN1", fmt.Sprint(i+1), c[0], c[1], c[3], "SEL"
				in[16] = strings.ToUpper(p.last + "^" + p.first)
				if h == 1 {
					in[49] = c[2]
				} else {
					in[36] = c[2]
				}
				seg = append(seg, strings.TrimRight(strings.Join(in, "|"), "|"))
			}
		}
		text := strings.Join(seg, sep) + sep
		leave := sent
		if m.in(.03) { // stuck on the way, so that a later one passes it
			leave = leave.Add(time.Duration(m.r.IntN(90)) * time.Minute)
		}
		m.t.Lines = append(m.t.Lines, Line{hos.HospitalID, leave, text})
		if m.in(.02) { // sent again
			m.t.Lines = append(m.t.Lines, Line{hos.HospitalID, leave.Add(time.Minute), text})
		}
	}
	t := at
	if how == "cancelled" {
		was := number
		number = was + "9"
		send(t.Add(-4*time.Minute), "A04", false)
		send(t.Add(-3*time.Minute), "A11", false)
		number = was
	}
	send(t, "A04", false)
	if how == "trauma" {
		t = t.Add(time.Duration(30+m.r.IntN(300)) * time.Minute)
		who, born = p.last+"^"+p.first+"^"+p.middle, p.dob.Format("20060102")
		send(t, "A08", false)
		old := mrn
		mrn = p.mrn
		send(t.Add(20*time.Minute), "A40", false, "MRG|"+old+"^^^"+hos.HospitalID+"^MR")
	}
	t = t.Add(time.Duration(10+m.r.IntN(90)) * time.Minute)
	send(t, "A08", m.in(.7))
	leaves := t.Add(time.Duration(60+m.r.IntN(400)) * time.Minute)
	if s, ok := strings.CutPrefix(how, "leaves "); ok {
		leaves, _ = time.Parse(time.RFC3339, s)
		inpatient = true
	} else if how != "short" {
		inpatient = m.in(.35)
	}
	if inpatient {
		class = "I"
		t = t.Add(time.Duration(30+m.r.IntN(60)) * time.Minute)
		send(t, []string{"A01", "A06"}[m.r.IntN(2)], true)
		if !strings.HasPrefix(how, "leaves ") {
			leaves = t.Add(time.Duration(20+m.r.IntN(100)) * time.Hour)
		}
		for x := t.Add(6 * time.Hour); x.Before(leaves); x = x.Add(time.Duration(8+m.r.IntN(20)) * time.Hour) {
			send(x, []string{"A02", "A08", "A20"}[m.r.IntN(3)], m.in(.5))
		}
	}
	out, code = leaves, m.one([]string{"01", "01", "01", "03", "06", "02"})
	send(leaves.Add(5*time.Minute), "A03", false)
	send(leaves.Add(time.Duration(8+m.r.IntN(40))*time.Hour), "A08", true) // the billing office has looked
	return number, inpatient
}
