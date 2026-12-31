// Package fake makes up an ambulance billing company and exports it the messy way
// an old system would, with an answer key on the side. Nobody and nothing in it is
// real: the insurance numbers start with 0, the Social Security numbers with 666
// and the phone numbers use 555, none of which are ever given out.
package fake

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

type person struct {
	n                       int // the real person
	last, first, mid, suf   string
	birth, death            string
	sex, ssn, phone         string
	street, city, zip, mail string
	ins                     []cover
}

type cover struct{ name, no, kind, member, group string }

// record is a person as the old system has them. A person can have two.
type record struct {
	person
	no string
}

type trip struct {
	no, incident, date, up, down string
	rec                          int
	agency                       string
	level, code                  string
	miles                        int64
	from, to                     place
	why, status                  string
}

type place struct{ kind, name, street, city, zip string }

type claim struct {
	no       string
	trip     int
	order    int
	cover    cover
	charge   int64
	base     int64
	billed   string
	status   string
	balance  int64 // what the old system shows
	patient  int64 // of that, owed by the patient
	real     int64 // what the entries say
	icn      string
	diag     string
	copyOf   int // index of the first claim, or -1
	entries  []int
	paid     int64
	adjusted int64
	off      int64
}

type entry struct {
	no      string
	claim   int
	kind    string // payment adjustment write_off refund takeback
	by      string
	payer   string
	date    string
	amount  int64 // our sign
	check   string
	why     string
	lostFor string // a claim number that is in no file
}

type note struct {
	claim           int
	date, who, text string
}

type company struct {
	r        *rand.Rand
	today    time.Time
	recs     []record
	trips    []trip
	claims   []claim
	entries  []entry
	notes    []note
	agencies [][2]string
	tie      string // how the exports are written: a, b or c

	certain, ask, never [][2]string // pairs of old patient numbers
}

var lasts = strings.Fields("Abernathy Alvarado Applewhite Arceneaux Ballard Barrientos Beaumont Bellweather Benavides Blackwood Boudreaux Bramlett Broussard Cavazos Chamberlain Cisneros Coldwater Cormier Crenshaw Cuellar Dalrymple Delacroix Dominguez Dunaway Eastwood Echols Escamilla Fairchild Farnsworth Fontenot Galindo Garrity Gillespie Goodnight Guidry Hargrove Hathaway Hebert Hinojosa Holloman Huckaby Ibarra Ingersoll Jaramillo Jernigan Kowalczyk Kingsbury Landry Langtry Ledbetter Leblanc Longoria Lovelady Mayfield McAllister Mercado Middleton Montemayor Mouton Narváez Nightingale Núñez Oakley Ochoa Olivarez Outlaw Pemberton Peña Pickering Prudhomme Quintanilla Rainwater Redfern Ridgeway Robichaux Rutherford Salinas Satterfield Shackelford Sepúlveda Singletary Stallworth Sunderland Tamayo Templeton Thibodeaux Treviño Underwood Valdez Vanderpool Villarreal Wainwright Weatherby Westbrook Whitaker Yarbrough Zamarripa Zavala O'Dell O'Hara Fitz-Hugh")
var women = strings.Fields("Ada Adela Alma Amparo Bernice Beatriz Carmen Celia Clara Consuelo Cora Delia Dolores Edith Elena Elvira Esther Eunice Fannie Flora Geneva Gloria Graciela Hattie Hazel Ida Imogene Inez Irma Josefina Juanita Laverne Leona Lorraine Lucille Mabel Marisol Maxine Mildred Myrtle Nadine Nelda Odessa Olive Opal Pearl Ramona Rosalinda Ruby Sylvia Thelma Velma Viola Wilma Yolanda Zelda")
var men = strings.Fields("Abel Alton Amos Anselmo Arturo Barney Bertram Calvin Cecil Clifton Conrad Dale Delbert Domingo Earl Edmundo Elbert Emmett Ernesto Felix Floyd Garland Gilberto Grady Harlan Hector Homer Horacio Ignacio Irving Jasper Julius Kermit Lamar Lester Lonnie Lorenzo Marvin Milton Mortimer Nestor Norbert Orville Oswaldo Otis Percy Quentin Ramiro Refugio Roscoe Rufus Silas Tomás Ulysses Vernon Virgil Wendell Wilfredo Woodrow Zeke")
var roads = strings.Fields("Juniper Bluebonnet Heron Cypress Live-Oak Pecan Mockingbird Quail Mesquite Sabine Dogwood Kestrel Fenner Harbor Tidewater Magnolia Sagebrush Yaupon Caddo Lantana")
var kinds = strings.Fields("St Ave Ln Dr Blvd Ct Rd Pass")
var cities = [][2]string{{"Houston", "77034"}, {"Pasadena", "77502"}, {"Baytown", "77520"}, {"League City", "77573"}, {"Pearland", "77581"}, {"Texas City", "77590"}, {"La Porte", "77571"}, {"Friendswood", "77546"}}

var payers = []cover{
	{"Medicare Part B Sample", "T0001", "medicare", "", ""}, {"Texas Medicaid Sample", "T0002", "medicaid", "", ""}, {"Mesquite Advantage Sample", "T0003", "medicare_advantage", "", ""},
	{"Gulf Prairie Health Sample", "T0004", "commercial", "", ""}, {"Meridian Health Plan Sample", "T0005", "commercial", "", ""}, {"Lone Pine Auto Sample", "T0006", "auto", "", ""}, {"Harbor Work Injury Sample", "T0007", "workers_comp", "", ""},
}

var hospitals = []place{{"H", "St. Brendan Medical Center", "4100 Heron Bay Ln", "Houston", "77030"}, {"H", "Lakeshore General Hospital", "900 Cutwater Dr", "Webster", "77598"}, {"H", "Bayou Vista General", "7203 Quail Ave", "Houston", "77002"}}
var homes = []place{{"N", "Ridgeline Skilled Nursing", "720 Juniper Pass", "Houston", "77060"}, {"N", "Harbor Oaks Care Center", "15 Lantana Ct", "Baytown", "77520"}}
var dialysis = []place{{"J", "Clearwater Dialysis", "88 Kestrel Way", "Houston", "77037"}, {"J", "Tidewater Kidney Center", "2200 Tidewater Blvd", "Pasadena", "77504"}}

func (c *company) pick(s []string) string { return s[c.r.IntN(len(s))] }
func (c *company) chance(p float64) bool  { return c.r.Float64() < p }
func (c *company) digits(n int) string {
	var b strings.Builder
	for range n {
		b.WriteByte(byte('0' + c.r.IntN(10)))
	}
	return b.String()
}

func (c *company) member(kind string) string {
	const l = "ACDEFGHJKMNPQRTUVWXY"
	x := func() string { return string(l[c.r.IntN(len(l))]) }
	switch kind {
	case "medicare": // the real ones never start with 0
		return "0" + x() + c.digits(2) + x() + x() + c.digits(1) + x() + x() + c.digits(2)
	case "medicaid":
		return "0" + c.digits(8)
	}
	return "0" + x() + x() + c.digits(7)
}

func (c *company) person(n int) person {
	p := person{n: n, last: c.pick(lasts), sex: "F"}
	if c.chance(0.47) {
		p.sex = "M"
		p.first = c.pick(men)
	} else {
		p.first = c.pick(women)
	}
	if c.chance(0.6) {
		p.mid = string(rune('A' + c.r.IntN(26)))
	}
	age := 45 + c.r.IntN(50)
	if c.chance(0.15) {
		age = 1 + c.r.IntN(44)
	}
	p.birth = c.today.AddDate(-age, 0, -c.r.IntN(365)).Format("2006-01-02")
	p.ssn = "666-" + c.digits(2) + "-" + c.digits(4)
	p.phone = "281555" + c.digits(4)
	if c.chance(0.4) {
		p.phone = "713555" + c.digits(4)
	}
	ct := cities[c.r.IntN(len(cities))]
	p.street, p.city, p.zip = fmt.Sprintf("%d %s %s", 10+c.r.IntN(9800), c.pick(roads), c.pick(kinds)), ct[0], ct[1]
	if c.chance(0.2) {
		p.mail = strings.ToLower(strings.Map(func(r rune) rune {
			if r > 127 || r == '\'' || r == '-' {
				return -1
			}
			return r
		}, p.first+"."+p.last)) + "@example.com"
	}
	add := func(i int) {
		x := payers[i]
		x.member = c.member(x.kind)
		if x.kind == "commercial" {
			x.group = "G" + c.digits(5)
		}
		p.ins = append(p.ins, x)
	}
	switch f := c.r.Float64(); {
	case age >= 65 && f < 0.6:
		add(0)
		if c.chance(0.3) {
			add(1)
		} else if c.chance(0.4) {
			add(3)
		}
	case age >= 65:
		add(2)
	case f < 0.35:
		add(1)
	case f < 0.8:
		add(3 + c.r.IntN(2))
	case f < 0.86:
		add(5)
	case f < 0.9:
		add(6)
	}
	return p
}

// make builds the true company: the people, what happened and where the money went.
func newCompany(trips int, seed int64, today string, tie string) *company {
	t, _ := time.Parse("2006-01-02", today)
	c := &company{r: rand.New(rand.NewPCG(uint64(seed), 77)), today: t, tie: tie, agencies: [][2]string{{"BAY", "Bayline EMS"}}}
	if tie == "c" {
		c.agencies = append(c.agencies, [2]string{"CFA", "Coastal First Ambulance"})
	}
	n := max(20, trips*36/100)
	num := 10000
	next := func() string { num += 1 + c.r.IntN(4); return fmt.Sprint(num) }
	for i := range n {
		p := c.person(i)
		if c.chance(0.02) {
			p.birth = ""
		}
		if c.chance(0.03) && p.birth != "" {
			p.suf = "JR"
		}
		if c.chance(0.02) {
			p.death = c.today.AddDate(0, 0, -c.r.IntN(3)).Format("2006-01-02")
		}
		r := record{p, next()}
		c.recs = append(c.recs, r)
		if p.birth == "" {
			continue
		}
		q := r
		q.no = next()
		switch f := c.r.Float64(); {
		case f < 0.03 && len(p.ins) > 0: // the same person entered twice, provable
			q.street, q.phone = fmt.Sprintf("%d %s %s", 10+c.r.IntN(9800), c.pick(roads), c.pick(kinds)), "832555"+c.digits(4)
			q.last, q.first = strings.ToUpper(q.last), strings.ToUpper(q.first)
			c.certain = append(c.certain, [2]string{r.no, q.no})
		case f < 0.04: // the same person, with a slip in the birth date or no number to prove it
			if c.chance(0.5) && q.birth[8:] <= "12" && q.birth[5:7] != q.birth[8:] {
				q.birth = q.birth[:5] + q.birth[8:] + "-" + q.birth[5:7]
				q.ssn = ""
			} else {
				q.ssn, q.ins = "", nil
			}
			c.ask = append(c.ask, [2]string{r.no, q.no})
		case f < 0.045: // twins at one address
			q.n = -1 - i
			for q.first == r.first {
				if p.sex == "M" {
					q.first = c.pick(men)
				} else {
					q.first = c.pick(women)
				}
			}
			q.ssn, q.mid = "666-"+c.digits(2)+"-"+c.digits(4), ""
			if len(q.ins) > 0 {
				q.ins = append([]cover(nil), q.ins...)
				if q.ins[0].kind != "commercial" {
					q.ins[0].member = c.member(q.ins[0].kind)
				}
			}
			c.never = append(c.never, [2]string{r.no, q.no})
		case f < 0.05 && p.suf == "": // a father and son with one name
			q.n = -1 - i
			q.suf = "JR"
			q.birth = fmt.Sprint(mustInt(q.birth[:4])+24) + q.birth[4:]
			if q.birth[5:] == "02-29" {
				q.birth = q.birth[:5] + "02-28"
			}
			if q.birth > c.today.Format("2006-01-02") {
				continue
			}
			q.ssn = "666-" + c.digits(2) + "-" + c.digits(4)
			q.ins = append([]cover(nil), q.ins...)
			for k := range q.ins {
				if q.ins[k].kind != "commercial" {
					q.ins[k].member = c.member(q.ins[k].kind)
				}
			}
			c.never = append(c.never, [2]string{r.no, q.no})
		default:
			continue
		}
		c.recs = append(c.recs, q)
	}
	regular := map[int]bool{}
	for i := range c.recs {
		if c.chance(0.01) {
			regular[i] = true
		}
	}
	var regs []int
	for i := range c.recs {
		if regular[i] {
			regs = append(regs, i)
		}
	}
	start := c.today.AddDate(-2, 0, 0)
	pay, claimNo := 500000, 70000
	for i := range trips {
		day := start.AddDate(0, 0, i*729/max(1, trips))
		k := c.r.IntN(len(c.recs))
		if i < len(c.recs) {
			k = i // everybody rides at least once
		}
		x := trip{no: fmt.Sprintf("%s-%06d", day.Format("06"), i+1), incident: "I" + c.digits(7), rec: k, agency: c.agencies[c.r.IntN(len(c.agencies))][0], status: "transported"}
		if len(regs) > 0 && i >= len(c.recs) && c.chance(0.35) {
			x.rec = regs[c.r.IntN(len(regs))]
			x.why, x.code, x.level = "Dialysis, bed confined", "A0428", "BLS"
			x.to = dialysis[c.r.IntN(2)]
		} else {
			x.to = hospitals[c.r.IntN(3)]
			switch c.r.IntN(5) {
			case 0, 1:
				x.why, x.code, x.level = "Chest pain", "A0427", "ALS"
			case 2:
				x.why, x.code, x.level = "Fall, hip pain, unable to stand", "A0429", "BLS-E"
			default:
				x.why, x.code, x.level = "Hospital discharge, bed confined", "A0428", "BLS"
			}
		}
		p := c.recs[x.rec].person
		x.from = place{"R", "Residence", p.street, p.city, p.zip}
		if c.chance(0.25) {
			x.from = homes[c.r.IntN(2)]
		}
		if p.birth != "" && day.Format("2006-01-02") < p.birth {
			day = c.today
		}
		x.date = day.Format("2006-01-02")
		h, m := c.r.IntN(23), c.r.IntN(60)
		x.up, x.down = fmt.Sprintf("%02d:%02d", h, m), fmt.Sprintf("%02d:%02d", h+(m+18)/60, (m+18)%60)
		x.miles = int64(8 + c.r.IntN(290))
		if c.chance(0.04) {
			x.status, x.miles, x.to = []string{"refused", "cancelled"}[c.r.IntN(2)], 0, place{}
		}
		c.trips = append(c.trips, x)
		if x.status != "transported" {
			continue
		}
		age := int(c.today.Sub(day).Hours() / 24)
		if age < 6 && c.chance(0.7) {
			continue // not billed yet
		}
		claimNo++
		cl := claim{no: fmt.Sprintf("C%d", claimNo), trip: len(c.trips) - 1, order: 1, copyOf: -1, billed: later(day, 2+c.r.IntN(6), c.today), icn: "26" + c.digits(11), diag: []string{"R07.9", "M25.551", "N18.6", "Z74.01"}[c.r.IntN(4)]}
		cl.base = map[string]int64{"A0427": 165000, "A0429": 115000, "A0428": 90000}[x.code]
		cl.charge = cl.base + (x.miles*2200+5)/10
		if len(p.ins) > 0 {
			cl.cover = p.ins[0]
		} else {
			cl.cover = cover{name: "Self Pay", kind: "self_pay"}
		}
		at := len(c.claims)
		c.claims = append(c.claims, cl)
		put := func(claimAt int, kind, by, payer, date string, amount int64, check, why string) {
			pay += 1 + c.r.IntN(3)
			c.entries = append(c.entries, entry{no: fmt.Sprint(pay), claim: claimAt, kind: kind, by: by, payer: payer, date: date, amount: amount, check: check, why: why})
			c.claims[claimAt].entries = append(c.claims[claimAt].entries, len(c.entries)-1)
			e := &c.claims[at]
			switch kind {
			case "adjustment":
				e.adjusted += amount
			case "write_off":
				e.off += amount
			default:
				e.paid += amount
			}
		}
		left := func() int64 { e := c.claims[at]; return e.charge - e.paid - e.adjusted - e.off }
		status := "open"
		on := func(d int) string { return later(day, d, c.today) }
		switch f := c.r.Float64(); {
		case cl.cover.kind == "self_pay":
			status = "patient_owes"
			if c.chance(0.3) {
				put(at, "payment", "patient", "", on(40), min(left(), int64(2500+c.r.IntN(30000))), "CC"+c.digits(6), "")
			}
			if age > 300 && c.chance(0.7) {
				put(at, "write_off", "", "", on(260), left(), "", "Bad debt")
				status = "written_off"
			}
		case age < 25 || f < 0.05:
		case f < 0.09:
			status = "denied"
		default:
			allowed := cl.charge * int64(35+c.r.IntN(30)) / 100
			share := allowed / 5
			if cl.cover.kind == "medicaid" || cl.cover.kind == "auto" || cl.cover.kind == "workers_comp" {
				share = 0
			}
			check := "E" + c.digits(8)
			d := 20 + c.r.IntN(30)
			put(at, "payment", "payer", cl.cover.name, on(d), allowed-share, check, "")
			put(at, "adjustment", "", cl.cover.name, on(d), cl.charge-allowed, check, "Contractual")
			if c.chance(0.02) {
				put(at, "takeback", "payer", cl.cover.name, on(d+60), -(allowed - share), "E"+c.digits(8), "Paid in error")
				put(at, "payment", "payer", cl.cover.name, on(d+75), allowed-share, "E"+c.digits(8), "")
			}
			status = "closed"
			if share > 0 && len(p.ins) > 1 {
				claimNo++
				second := claim{no: fmt.Sprintf("C%d", claimNo), trip: cl.trip, order: 2, cover: p.ins[1], charge: cl.charge, base: cl.base, billed: on(d + 5), copyOf: at, diag: cl.diag, icn: "26" + c.digits(11)}
				c.claims = append(c.claims, second)
				if age > d+40 {
					if p.ins[1].kind == "medicaid" {
						put(len(c.claims)-1, "adjustment", "", second.cover.name, on(d+35), share, "E"+c.digits(8), "Contractual")
					} else {
						put(len(c.claims)-1, "payment", "payer", second.cover.name, on(d+35), share, "E"+c.digits(8), "")
					}
				} else {
					status = "open"
				}
			} else if share > 0 {
				status = "patient_owes"
				switch g := c.r.Float64(); {
				case g < 0.5:
					put(at, "payment", "patient", "", on(d+45), share, "CC"+c.digits(6), "")
					status = "closed"
					if c.chance(0.03) {
						put(at, "payment", "patient", "", on(d+50), 5000, "CC"+c.digits(6), "")
						put(at, "refund", "patient", "", on(d+70), -5000, "R"+c.digits(5), "Paid too much")
					}
				case g < 0.7:
					put(at, "payment", "patient", "", on(d+45), share/3, "", "Payment plan")
				case g < 0.85 && age > 250:
					put(at, "write_off", "", "", on(240), share, "", "Bad debt")
					status = "written_off"
				}
			}
		}
		e := &c.claims[at]
		e.real = left()
		e.balance = e.real
		if e.real == 0 && status != "written_off" {
			status = "closed"
		}
		if status == "patient_owes" {
			e.patient = e.balance
		}
		e.status = status
		for j := at + 1; j < len(c.claims); j++ {
			c.claims[j].status, c.claims[j].balance, c.claims[j].real, c.claims[j].patient = status, e.balance, e.real, e.patient
		}
		if c.chance(0.25) {
			c.notes = append(c.notes, note{at, on(30), c.pick([]string{"JT", "MRO", "K. Abbott"}), c.pick2([]string{"Called payer, claim in process.", "Left message for patient about balance.\nWill call back Tuesday.", `Patient's son says "never got the bill", mailed again; check address.`, "Faxed records, 12 pages.", "Pt asked for payment plan, $50/month."})})
		}
	}
	return c
}

func (c *company) pick2(s []string) string { return s[c.r.IntN(len(s))] }

func later(d time.Time, n int, today time.Time) string {
	x := d.AddDate(0, 0, n)
	if x.After(today) {
		x = today
	}
	return x.Format("2006-01-02")
}

func mustInt(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}
