package world

import (
	"fmt"
	"strings"
)

// Agency is one made-up ambulance company.
type Agency struct {
	AgencyID, Name, NPI, TaxID string
	Street                     string
	Town                       town
	Prices                     map[string]int64
	Crew                       []*Crew
	Units                      []string
	Hospitals, Nursing, Units2 []*Place // Units2 holds the dialysis units
	Towns                      []town
	Patients                   []*Patient
	share                      int    // of all trips, in thousandths
	mix                        [4]int // 911, transfers, discharges, dialysis, in hundredths
	care                       int    // how careless the paperwork is; 100 is ordinary
}

// Crew is one made-up crew member.
type Crew struct{ UserID, First, Last, Level string } // emt, aemt, paramedic

func (c *Crew) name() string { return c.First + " " + c.Last }

// Place is where a trip starts or ends.
type Place struct {
	Kind, Name, Street string // kinds: hospital, skilled_nursing, dialysis_center, residence, scene, physician_office
	Town               town
	Zip4               string
}

var letterOf = map[string]string{"hospital": "H", "skilled_nursing": "N", "dialysis_center": "J", "residence": "R", "scene": "S", "physician_office": "P"}

// Letter is the place's modifier letter.
func (p *Place) Letter() string { return letterOf[p.Kind] }

// Cover is one policy a patient truly has.
type Cover struct {
	Payer  *Payer
	Member string
	Group  string
	Job    bool // from a current job at a large employer
}

// Patient is one made-up person.
type Patient struct {
	PatientID, Last, First, Middle, Birth, Sex string
	Street                                     string
	Town                                       town
	Zip4                                       string
	WeightLb                                   int
	Home                                       *Place // a nursing facility, or nil for a private home
	Basis                                      string // why they have Medicare: age, disability, esrd
	ESRD                                       bool
	QMB, Medicaid                              bool // QMB: Medicaid only fills in Medicare's shares
	QMBOnly                                    bool
	Covers                                     []Cover
	Guardian                                   string // first name of the parent who holds the policy of a child
	GuardianBirth                              string
	Doctor                                     string
	dialysis                                   *dialysis
	Late                                       *LateMedicaid // someone without insurance whom the state takes on afterwards
	asked                                      bool
	number                                     string // the Medicare number, for someone whose plan changed
	since, until                               string // the days this insurance is good for, when it changed at New Year
}

// LateMedicaid is Texas Medicaid that somebody applied for after the trip. The
// state says yes weeks later, and the yes counts from the first of the month.
type LateMedicaid struct{ From, Applied, Added, Member string }

// reachBack is the first day that an application of one day can cover: three
// months before its own month, and two from January 1, 2027 (Public Law 119-21,
// section 71112).
func reachBack(applied string) string {
	months := 3
	if applied >= "2027-01-01" {
		months = 2
	}
	d := asTime(applied[:8] + "01")
	return d.AddDate(0, -months, 0).Format("2006-01-02")
}

type dialysis struct {
	center     *Place
	days       [3]int // weekdays
	from, to   string
	minute     int
	pcs        []string    // the day each certification was signed
	auths      [][3]string // number, from, to
	chairHours int
}

var firstNames = strings.Fields("Adela Alonzo Amos Anita Arlo Bertha Bianca Boyd Calvin Camila Cecil Celia Clovis Cora Darnell Delia Dewey Dolores Earl Edith Elias Eloise Ernesto Estelle Ezra Fern Floyd Frida Gilbert Gloria Grover Hazel Hector Homer Ida Ignacio Inez Irving Jacinta Jasper Josefina Judson Lavinia Leandro Lottie Luther Mabel Marcellus Marisela Milton Mirna Nadine Nestor Odell Opal Orville Paloma Percy Queenie Ramiro Reba Rodolfo Rosalba Roscoe Selma Silas Socorro Sylvester Thelma Tomasa Ulises Velma Vernon Wanda Wendell Winona Yolanda Zeke")
var lastNames = strings.Fields("Abernethy Alcorta Applewhite Ardoin Bancroft Barrientos Beasley Birdwell Blanchette Bocanegra Brightwater Buchanan Cadena Callaway Cantrell Carmody Cavazos Chilton Clapsaddle Coldiron Cottonwood Crabtree Culpepper Dauphine Delgadillo Dillworth Drinkwater Dubose Eastwick Elizondo Escamilla Fairbairn Featherston Fontenot Frizzell Gallardo Garrity Gillespie Goodnight Granado Greathouse Guidry Hackworth Halverson Hathorne Hinojosa Holloman Huckabay Ibanez Ironwood Jamison Jaramillo Kettleman Kincannon Kuykendall Lafitte Langtry Leatherwood Lockridge Longoria Lovelady Maldonado Mayfield McElhaney Melendrez Middlebrook Montemayor Mooneyham Nettles Northcutt O'Bannon O'Dell Olivarez Ormsby Pennywell Pettigrew Quintero Rainwater Redfern Resendez Ridgeway Rutherglen Saldivar Satterwhite Shackelford Singletary Smallwood Stallworth Tarkington Thibault Threadgill Tidwell Truesdale Underwood-Diaz Urrutia Vandiver Villasenor Waddell Weatherby Whitlock Winterbourne Yancey Ybarra Zapata")
var streets = strings.Fields("Alder Bluestem Buckthorn Cardinal Cenizo Cypress Dogwood Esperanza Fossil Goldenrod Hackberry Huisache Indigo Juniper Kingfisher Larkspur Loblolly Mesquite Mulberry Nightjar Ocotillo Pecan Primrose Quail Retama Sagebrush Sandhill Tamarack Tupelo Verbena Wisteria Yaupon")
var doctors = []string{"Dr. Anselm Corbett", "Dr. Beatriz Holguin", "Dr. Cornelius Tate", "Dr. Delphine Marsh", "Dr. Everett Lindgren", "Dr. Fausta Requena", "Dr. Garland Whitby", "Dr. Honora Stiles"}

func npi(d *Dice) string { // starts with 9, which no real number does
	b := []byte("9" + d.digits(8))
	sum := 24
	for i, c := range b {
		n := int(c - '0')
		if i%2 == 0 {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
	}
	return string(b) + fmt.Sprint((10-sum%10)%10)
}

// mbi makes a Medicare number in the right pattern that starts with 0, which no real one does.
func mbi(d *Dice) string {
	const a, m = "ACDEFGHJKMNPQRTUVWXY", "0123456789ACDEFGHJKMNPQRTUVWXY"
	l := func(s string) string { return string(s[d.N(len(s))]) }
	return "0" + l(a) + l(m) + d.digits(1) + l(a) + l(m) + d.digits(1) + l(a) + l(a) + d.digits(2)
}

type agencySpec struct {
	id, name   string
	share      int
	mix        [4]int
	care       int
	markup     int64 // charges as a percent of Medicare's fee
	crews      int
	towns      []town
	hospitals  []string
	nursing    []string
	kidney     []string
	street     string
	residents  int // percent of patients who live in a nursing facility
	perPatient int // trips per patient, in tenths
}

var (
	houston   = town{"Houston", "77002", "0441218", "urban"}
	houston2  = town{"Houston", "77030", "0441218", "urban"}
	baytown   = town{"Baytown", "77520", "0441218", "urban"}
	webster   = town{"Webster", "77598", "0441218", "urban"}
	alvin     = town{"Alvin", "77511", "0441209", "urban"}
	liverpool = town{"Liverpool", "77577", "0441209", "urban"}
	dallas    = town{"Dallas", "75201", "0441211", "urban"}
	dallas2   = town{"Dallas", "75230", "0441211", "urban"}
	irving    = town{"Irving", "75060", "0441211", "urban"}
	palestine = town{"Palestine", "75801", "0441299", "rural"}
	athens    = town{"Athens", "75751", "0441299", "rural"}
	fredrick  = town{"Fredericksburg", "78624", "0441299", "super_rural"}
	harper    = town{"Harper", "78631", "0441299", "super_rural"}
	llano     = town{"Llano", "78643", "0441299", "super_rural"}
)

var agencySpecs = []agencySpec{
	{"HBR", "Harborline Sample EMS", 260, [4]int{70, 9, 13, 8}, 90, 195, 60, []town{houston, houston2, baytown, webster}, []string{"Bayou Vista General Sample", "Saint Alban Sample Medical Center", "Pelican Point Sample Hospital"}, []string{"Willow Slough Sample Care Center", "Driftwood Sample Nursing", "Heron Lake Sample Rehab"}, []string{"Tidepool Sample Kidney Center"}, "410 Sample Wharf Rd", 14, 21},
	{"GLD", "Goldenrod Sample Transport", 200, [4]int{8, 27, 29, 36}, 125, 210, 40, []town{houston2, houston, webster}, []string{"Bayou Vista General Sample", "Magnolia Heart Sample Hospital", "Saint Alban Sample Medical Center"}, []string{"Heron Lake Sample Rehab", "Cypress Knee Sample Nursing", "Lantana Sample Care Center", "Egret Bend Sample Nursing"}, []string{"Tidepool Sample Kidney Center", "Marshlight Sample Dialysis"}, "77 Sample Depot St", 46, 26},
	{"PRR", "Prairie Star Sample Ambulance", 240, [4]int{58, 14, 18, 10}, 100, 180, 56, []town{dallas, dallas2, irving}, []string{"Trinity Fork Sample Hospital", "White Rock Sample Medical Center", "Cedar Elm Sample General"}, []string{"Bluebird Sample Nursing", "Limestone Sample Care Center", "Post Oak Sample Rehab"}, []string{"Riverbirch Sample Kidney Center"}, "1200 Sample Star Ave", 18, 22},
	{"CDR", "Cedar Bayou Sample Fire and EMS", 130, [4]int{84, 4, 9, 3}, 80, 160, 30, []town{alvin, liverpool}, []string{"Rice Belt Sample Hospital", "Chocolate Bayou Sample Medical Center"}, []string{"Coastal Prairie Sample Nursing"}, []string{"Mustang Slough Sample Dialysis"}, "9 Sample Station Ln", 11, 19},
	{"BRC", "Brazos Crossing Sample EMS", 110, [4]int{66, 13, 14, 7}, 115, 170, 26, []town{palestine, athens}, []string{"Piney Ridge Sample Hospital", "Red Clay Sample Regional"}, []string{"Dogwood Trace Sample Nursing", "Sweetgum Sample Care Center"}, []string{"Pine Hollow Sample Dialysis"}, "315 Sample Crossing Rd", 20, 22},
	{"LNC", "Llano Creek Sample EMS", 60, [4]int{72, 14, 11, 3}, 140, 150, 18, []town{llano, fredrick, harper}, []string{"Granite Shoals Sample Hospital", "Enchanted Sample Regional"}, []string{"Live Oak Sample Nursing"}, []string{"Spring Creek Sample Dialysis"}, "2 Sample Ranch Rd", 16, 20},
}

func street(d *Dice) string {
	return fmt.Sprintf("%d %s %s", d.Between(101, 9989), pick(d, streets), pick(d, []string{"St", "Ave", "Ln", "Dr", "Trl"}))
}

func (w *World) makeAgency(s agencySpec) *Agency {
	d := Roll(w.Seed, "agency", s.id)
	a := &Agency{AgencyID: s.id, Name: s.name, NPI: npi(d), TaxID: "00-" + d.digits(7), Street: s.street, Town: s.towns[0], Towns: s.towns, share: s.share, mix: s.mix, care: s.care, Prices: map[string]int64{"A0425": 1500 + 100*int64(d.N(9))}}
	for code, fee := range medicareFees[2026].base[a.Town.key()] {
		a.Prices[code] = (fee*s.markup/100 + 250) / 500 * 500 // whole five dollars
	}
	place := func(kind, name string, i int) *Place {
		x := Roll(w.Seed, "place", name)
		return &Place{kind, name, street(x), s.towns[i%len(s.towns)], x.digits(4)}
	}
	for i, n := range s.hospitals {
		a.Hospitals = append(a.Hospitals, place("hospital", n, i))
	}
	for i, n := range s.nursing {
		a.Nursing = append(a.Nursing, place("skilled_nursing", n, i))
	}
	for i, n := range s.kidney {
		a.Units2 = append(a.Units2, place("dialysis_center", n, i))
	}
	for i := 0; i < s.crews; i++ {
		level := "paramedic"
		if i%2 == 1 {
			level = "emt"
			if i%14 == 1 {
				level = "aemt"
			}
		}
		c := &Crew{fmt.Sprintf("%s-%03d", s.id, 101+i), pick(d, firstNames), pick(d, lastNames), level}
		same := 0
		for _, x := range a.Crew {
			if x.name() == c.name() || strings.HasPrefix(x.First, c.First+" ") && x.Last == c.Last {
				same++
			}
		}
		if same > 0 { // charts tell two people of one name apart by a middle letter
			c.First += " " + string(rune('A'+same)) + "."
		}
		a.Crew = append(a.Crew, c)
	}
	for i := 0; i < s.crews/4; i++ {
		a.Units = append(a.Units, fmt.Sprintf("%s-M%02d", s.id, i+1))
	}
	return a
}

// person makes patient number i of an agency. kidney says why: a standing dialysis rider.
func (w *World) person(a *Agency, i int, kidney bool, residents int) *Patient {
	d := Roll(w.Seed, "patient", a.AgencyID, fmt.Sprint(i), fmt.Sprint(kidney))
	p := &Patient{PatientID: fmt.Sprintf("%s-P%05d", a.AgencyID, i), Last: pick(d, lastNames), First: pick(d, firstNames), Middle: string(rune('A' + d.N(26))), Sex: pick(d, []string{"F", "F", "M", "M"}),
		Town: pick(d, a.Towns), Zip4: d.digits(4), Street: street(d), WeightLb: d.Between(105, 290), Doctor: pick(d, doctors)}
	age := 0
	switch d.weigh(5, 12, 25, 40, 18) {
	case 0:
		age = d.Between(1, 17)
	case 1:
		age = d.Between(18, 34)
	case 2:
		age = d.Between(35, 64)
	case 3:
		age = d.Between(66, 84)
	default:
		age = d.Between(85, 99)
	}
	if kidney {
		age = d.Between(44, 88)
	}
	if age < 14 {
		p.WeightLb = 16 + age*7
	}
	p.Birth = fmt.Sprintf("%d-%02d-%02d", w.Year-1-age, d.Between(1, 12), d.Between(1, 28))
	if age >= 60 && d.N(100) < residents*3/2 || kidney && d.N(100) < 55 {
		p.Home = pick(d, a.Nursing)
	}
	add := func(id, member string, job bool) {
		c := Cover{Payer: w.payer[id], Member: member, Job: job}
		if c.Payer.Kind == "commercial" {
			c.Group = "G" + d.digits(5)
		}
		p.Covers = append(p.Covers, c)
	}
	plan := func() (string, string) {
		return pick(d, []string{"LONEPRAIRIE", "GULFMERIDIAN", "CAPROCK"}), "0" + string(rune('A'+d.N(26))) + d.digits(8)
	}
	medicaidID := "0" + d.digits(8)
	medicare := func() {
		p.Basis = "age"
		if kidney {
			p.Basis = "esrd"
		} else if age < 65 {
			p.Basis = "disability"
		}
		if !kidney && d.N(100) < 37 || kidney && d.N(100) < 25 {
			add(pick(d, []string{"MESQUITE-MA", "PECANGROVE-MA"}), "0M"+d.digits(9), false)
			if d.N(100) < 24 {
				p.QMB, p.Medicaid = true, true
				add("TXMEDICAID", medicaidID, false)
			}
			return
		}
		switch x := d.N(100); {
		case x < 4 && age < 72 && !kidney: // still working
			id, m := plan()
			add(id, m, true)
			add("MEDICARE", mbi(d), false)
		case x < 28:
			add("MEDICARE", mbi(d), false)
			p.QMB, p.Medicaid = true, true
			add("TXMEDICAID", medicaidID, false)
		case x < 66:
			add("MEDICARE", mbi(d), false)
			add("SILVERMESA", "0S"+d.digits(8), false)
		default:
			add("MEDICARE", mbi(d), false)
		}
	}
	switch {
	case kidney && d.N(100) < 88, !kidney && age >= 65 && d.N(100) < 94, !kidney && age < 65 && age >= 18 && d.N(100) < 9:
		medicare()
	case kidney || age < 65 && d.N(100) < 32:
		p.Medicaid = true
		id := "TXMEDICAID"
		if Roll(w.Seed, "medicaid plan", p.PatientID).Chance(8000) {
			id = "BAYSTAR"
		}
		add(id, medicaidID, false)
	case d.N(100) < 66:
		id, m := plan()
		add(id, m, true)
	}
	if age < 18 {
		p.Guardian = pick(d, firstNames)
		p.GuardianBirth = fmt.Sprintf("%d-%02d-%02d", w.Year-age-d.Between(22, 38), d.Between(1, 12), d.Between(1, 28))
	}
	if p.QMB && d.N(100) < 40 { // Medicaid pays Medicare's shares and nothing else
		p.QMBOnly, p.Medicaid = true, false
	}
	p.ESRD = kidney
	return p
}

// adult is who a bill goes to when the patient is a child.
func (p *Patient) adult() string {
	if p.Guardian == "" {
		return ""
	}
	return p.Guardian + " " + p.Last
}

func (p *Patient) home() *Place {
	if p.Home != nil {
		return p.Home
	}
	return &Place{"residence", "Residence", p.Street, p.Town, p.Zip4}
}
