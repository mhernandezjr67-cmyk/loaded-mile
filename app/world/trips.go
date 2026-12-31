package world

import (
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"strings"
)

// Person is one made-up patient.
type Person struct {
	Last, First, Birth, Sex, Street, Zip, Phone string
	Basis                                       string
	QMB                                         bool
}

// Policy is one cover a person really has. Number can change; the payer keeps
// the old ones only to say no.
type Policy struct {
	OA, Number string
	Old        string // what the card still says
	Name       string // last name on the payer's file, when it differs
	LateUntil  string // the payer's front door does not know the member before this day
	Ended      bool   // the payer says yes when asked early, and later says the cover had ended
}

// Truth is what really happened on one trip, and what really happened to its
// money, as the outside world saw it. The program never sees this record.
type Truth struct {
	N               int
	Agency          string `json:"agency_id"`
	TripID          string `json:"trip_id"`
	Day             string `json:"day"`
	Kind            string `json:"kind"`
	Booked          bool   `json:"booked"`
	Cancelled       bool   `json:"cancelled,omitempty"`
	Person          Person `json:"-"`
	Covers          []Policy
	Hidden          *Policy // cover the patient finds only after a bill comes
	Added           string  // the day Texas Medicaid was given, when that was after the trip
	From, To        parts.Place
	Miles           int // tenths
	ALS             bool
	Emergency       bool
	Dx, Call        string
	Side            string // of an injury, when the crew wrote it down
	Leg             int
	Crew, Slot      int  // which ambulance, and which hour of the day
	Clash           int  // N of another trip charted with the same crew at the same time: the two may not both be billed
	NoMiles         bool // the crew forgot the miles
	Paper           string
	PCSDay, AuthNo  string
	Lacked          string // what the first hospital did not have
	SNF             bool
	Payer, Patient  string // what the payer and the patient will do
	Second          string // what a second payer will do
	Unnamed         bool   // Medicare does not say, when asked, that there is a supplement
	DepositTrouble  string
	cross           func(cents int64) // keeps this money back from the payer's next check
	Died            bool              // after the crew came and before anybody could be loaded
	ChartLate       int               // days until the crew hands in the chart
	CardWay         string            // what stops the first coverage check
	Said            bool              // the crew wrote the insurance down
	Holder          *Person           // whose policy it is, when the patient is on a parent's
	Signer          string            // who signed when the patient could not: a relative's code, or "crew"
	created, closed bool

	// What happened, in the outside world's own books.
	Taken       []Taken          `json:"claims_taken"` // every claim a payer's front door accepted
	Refused     int              `json:"claims_refused"`
	PayerPaid   map[string]int64 `json:"payer_paid_cents"`
	PatientPaid int64            `json:"patient_paid_cents"`
	Refunded    int64            `json:"refunded_to_payers_cents"`
	Stopped     int64            `json:"refund_checks_stopped_cents"` // the payer had helped itself, and the bank never paid our check
	Letters     int              `json:"statements_received"`
	Agreed      int64            `json:"agency_agreed_to_collections_cents"`

	decided  map[string]int // answers given so far, by payer
	changed  bool           // the first payer changed its answer after paying
	second   *answer        // the second payer's last answer
	share    map[string]int64
	appeals  int
	plan     int
	helped   bool
	disputed bool
	told     bool
	toldOn   string
	letter   post // the last one with a code to sign in
	each     int64
	Asked    map[string]int `json:"questions"`
}

// Taken is one claim a payer accepted for processing.
type Taken struct {
	OA        string `json:"payer"`
	ClaimID   string `json:"claim_id"`
	Frequency string `json:"frequency"`
	Cents     int64  `json:"charge_cents"`
	On        string `json:"on"`
}

var (
	firsts = []string{"Avery", "Blair", "Casey", "Devon", "Emery", "Finley", "Harper", "Indigo", "Jules", "Kendall", "Lane", "Marlow", "Nico", "Oakley", "Perry", "Quinn", "Reese", "Sage", "Tatum", "Vale", "Wren", "Arden", "Briar", "Cleo", "Dorian", "Ellis", "Frances", "Greer", "Hollis", "Ira"}
	lasts  = []string{"Testwood", "Samplin", "Mockridge", "Fakenham", "Demoray", "Placeholt", "Pretenda", "Trialsen", "Exampleton", "Fixturio", "Stubbs", "Dummond", "Madeup", "Notreal", "Inventado", "Fictor", "Shammond", "Fauxley", "Ersatzky", "Mocker"}
	homes  = []string{"77089", "77062", "77036", "77004", "77058", "77060", "77002", "77320"} // the last is rural, where Medicare pays more for the first 17 miles
	number = "ACDEFGHJKMNPQRTUVWXY"
)

func pick[T any](r *rand.Rand, list []T) T { return list[r.IntN(len(list))] }

func (w *World) person(r *rand.Rand, n int, old bool) Person {
	born := 1940 + r.IntN(20)
	if !old {
		born = 1962 + r.IntN(42)
	}
	p := Person{Last: pick(r, lasts) + string(rune('a'+n%26)), First: pick(r, firsts), Birth: fmt.Sprintf("%d-%02d-%02d", born, 1+r.IntN(12), 1+r.IntN(28)), Sex: pick(r, []string{"F", "M"}),
		Street: fmt.Sprintf("%d Example Bend", 100+n), Zip: pick(r, homes), Phone: fmt.Sprintf("281-555-01%02d", n%100)}
	if old {
		p.Basis = "age"
	}
	return p
}

// medicareNumber follows the public pattern and starts with 0, which no real one does.
func medicareNumber(r *rand.Rand) string {
	l := func() byte { return number[r.IntN(len(number))] }
	d := func() byte { return byte('0' + r.IntN(10)) }
	return string([]byte{'0', l(), d(), d(), l(), d(), d(), l(), l(), d(), d()})
}

func policy(r *rand.Rand, oa string) Policy {
	if oa == oaMedicare {
		return Policy{OA: oa, Number: medicareNumber(r)}
	}
	n := r.IntN(100000000)
	if oa == oaMedicaid { // nine digits, and the first is 1 to 7
		if n%3 == 0 { // the same kind of number, and a health plan that takes the claim
			oa = oaStar
		}
		return Policy{OA: oa, Number: fmt.Sprintf("%d%08d", 1+n%7, n)}
	}
	return Policy{OA: oa, Number: fmt.Sprintf("T%s%08d", oa[4:], n)}
}

// covers draws who covers a patient. The shares are choices, not statistics.
func covers(r *rand.Rand) (list []Policy, old bool) {
	switch x := r.IntN(100); {
	case x < 26:
		return []Policy{policy(r, oaMedicare)}, true
	case x < 43:
		return []Policy{policy(r, oaMedicare), policy(r, oaSupplement)}, true
	case x < 50:
		second := policy(r, oaMedicaid)
		second.OA = oaMedicaid
		return []Policy{policy(r, oaMedicare), second}, true
	case x < 61:
		return []Policy{policy(r, oaAdvantage)}, true
	case x < 71:
		return []Policy{policy(r, oaMedicaid)}, false
	case x < 81:
		return []Policy{policy(r, oaCommercial)}, false
	case x < 90:
		return []Policy{policy(r, oaUnion)}, false
	}
	return nil, false
}

// weighted draws one name. Weights are out of 1,000 and the rest is "".
func weighted(r *rand.Rand, list []choice) string {
	x := r.IntN(1000)
	for _, c := range list {
		if x -= c.w; x < 0 {
			return c.name
		}
	}
	return ""
}

type choice struct {
	name string
	w    int
}

var payerWays = []choice{{"necessity", 30}, {"necessity_upheld", 15}, {"new_number", 20}, {"door_number", 25}, {"door_name", 10}, {"door_late", 4}, {"no_auth", 15}, {"records", 10}, {"not_covered", 6}, {"silent", 8},
	{"short", 15}, {"takeback", 10}, {"taken_back", 5}, {"twice", 6}, {"interest", 15}, {"resent", 15}, {"ended", 5}, {"lost_number", 12}, {"own_number", 8}, {"helps_itself", 10}, {"keeps_wrongly", 8}, {"crossed", 8}, {"very_late", 8}}
var patientWays = []choice{{"second", 120}, {"third", 100}, {"plan", 80}, {"never", 120}, {"help", 50}, {"dispute", 25}, {"declined_first", 40}, {"part", 50}}

// makeTrips draws the whole season in advance, so the same seed gives the same season.
func (w *World) makeTrips(n int, from time.Time, days int) {
	r := rand.New(rand.NewPCG(w.Seed, 835))
	type rider struct {
		agency string
		who    Person
		covers []Policy
		home   parts.Place
		center parts.Place
	}
	riders := []rider{}
	place := func(g *parts.Agency, kind string) parts.Place {
		list := []parts.Place{}
		for _, p := range g.Places {
			if p.Kind == kind {
				list = append(list, p)
			}
		}
		return pick(r, list)
	}
	busy := map[string]map[int]bool{} // each ambulance takes one trip an hour
	seat := func(t *Truth) {
		if n := len(w.Trips); n > 0 && r.IntN(150) == 0 {
			if o := w.Trips[n-1]; o.Agency == t.Agency && o.Day == t.Day && o.Clash == 0 && o.carried() && t.carried() && len(o.Covers) > 0 && len(t.Covers) > 0 {
				t.Slot, t.Crew, t.Clash, o.Clash = o.Slot, o.Crew, o.N, len(w.Trips)+1
				return
			}
		}
		k := t.Agency + t.Day
		if busy[k] == nil {
			busy[k] = map[int]bool{}
		}
		from := 0
		if t.Leg == 1 {
			from = w.Trips[len(w.Trips)-1].Slot + 4 // the ride home, after four hours of dialysis
		}
		for slot := from; slot < 15; slot++ {
			for crew := range crewsEach {
				if !busy[k][slot*100+crew] && (t.Leg == 0 || slot >= from) && (t.Kind != "dialysis" || t.Leg == 1 || slot < 9) {
					busy[k][slot*100+crew], t.Slot, t.Crew = true, slot, crew
					return
				}
			}
		}
		panic("the made-up day is too full")
	}
	add := func(t *Truth) {
		seat(t)
		t.N = len(w.Trips) + 1
		t.PayerPaid, t.decided, t.share, t.Asked = map[string]int64{}, map[string]int{}, map[string]int64{}, map[string]int{}
		if len(t.Covers) > 0 {
			t.Payer = weighted(r, payerWays)
			// Not every way fits every trip.
			switch {
			case t.Payer == "no_auth" && (t.Emergency || t.Covers[0].OA != oaCommercial && t.Covers[0].OA != oaAdvantage), t.Payer == "short" && t.Covers[0].OA == oaMedicaid,
				(t.Payer == "door_number" || t.Payer == "door_name" || t.Payer == "door_late" || t.Payer == "ended" || t.Payer == "new_number") && t.Kind == "dialysis":
				t.Payer = ""
			}
			p := &t.Covers[0]
			switch t.Payer {
			case "door_number", "new_number":
				p.Old = p.Number
				p.Number = policy(r, p.OA).Number
			case "door_name":
				p.Name = t.Person.Last + "-Hale"
			case "door_late":
				p.LateUntil = at(t.Day).AddDate(0, 0, 14).Format(time.DateOnly)
			case "taken_back":
				t.Covers = t.Covers[:1]
			case "ended":
				p.Ended = true
				t.Covers = t.Covers[:1]
			}
		}
		if len(t.Covers) > 1 {
			t.Second = weighted(r, []choice{{"itself", 600}, {"itself_deny", 50}, {"itself_silent", 25}, {"silent", 25}, {"deny", 10}})
			t.Unnamed = t.Covers[1].OA == oaSupplement && t.N%3 > 0 && strings.HasPrefix(t.Second, "itself") // the others show the card
		}
		if t.Kind != "refusal" && t.Paper == "" { // these follow the trip's number, so they change nothing else that is drawn
			relatives := []string{"4514051", "4514021", "4514005", "4514047", "4514045", "4514003", "4514027", "4514017", "4514041", "4514019"}
			switch t.N % 9 {
			case 4:
				t.Signer = relatives[t.N/9%len(relatives)]
			case 7:
				if t.N%2 == 0 {
					t.Signer = "crew"
				}
			}
		}
		if len(t.Covers) == 1 && t.Covers[0].OA == oaCommercial && t.N%2 == 0 && t.Payer != "door_name" {
			t.Holder = &Person{Last: t.Person.Last, First: "Parent", Birth: at("1941-07-04").AddDate(0, 0, t.N).Format(time.DateOnly), // no two alike, or the payer takes one for the other
				Sex: "F", Street: t.Person.Street, Zip: t.Person.Zip}
		}
		if len(t.Covers) > 0 && t.Payer == "" {
			t.CardWay = map[int]string{5: "no_number", 17: "never_had"}[t.N%23]
		}
		t.Patient = weighted(r, patientWays)
		t.DepositTrouble = weighted(r, []choice{{"late", 10}, {"wrong", 3}, {"two_lines", 3}, {"returned", 3}})
		w.Trips = append(w.Trips, t)
	}
	perDay := (n + days - 1) / days
	back := 0 // rides home from dialysis on Texas Medicaid
	for d := 0; d < days; d++ {
		day := from.AddDate(0, 0, d)
		date := day.Format(time.DateOnly)
		made := 0
		// Standing rides: three round trips a week for each dialysis patient.
		// In a small season they would crowd out every other kind of trip.
		if len(riders) < min(3+d/9, 1+perDay/4) {
			g := &w.Set.Agencies[r.IntN(len(w.Set.Agencies))]
			c := []Policy{policy(r, pick(r, []string{oaMedicare, oaMedicaid, oaUnion, oaMedicaid}))}
			who := w.person(r, 50000+len(riders), c[0].OA == oaMedicare)
			riders = append(riders, rider{g.AgencyID, who, c, place(g, "skilled_nursing"), place(g, "dialysis_center")})
		}
		for i, x := range riders {
			if (int(day.Weekday())+i)%2 == 0 || day.Weekday() == time.Sunday {
				continue
			}
			first := from
			signed := at(date).AddDate(0, 0, -(d % 45))
			if signed.Before(first) {
				signed = at(date)
			}
			for leg := range 2 {
				if len(w.Trips) >= n {
					return
				}
				t := &Truth{Agency: x.agency, Day: date, Kind: "dialysis", Person: x.who, Covers: append([]Policy{}, x.covers...), From: x.home, To: x.center, Miles: 40 + 10*(i%9), Dx: "N18.6", Call: "2301071", Leg: leg, Said: true,
					PCSDay: signed.Format(time.DateOnly), AuthNo: fmt.Sprintf("UTN%010d", 1000+i), Booked: r.IntN(3) == 0}
				if leg == 1 {
					t.From, t.To = x.center, x.home
					if x.covers[0].OA == oaMedicaid {
						if back++; back%6 == 3 {
							t.ChartLate = 25 // the first ride of the day has been billed by then
						}
					}
				}
				add(t)
				made++
			}
		}
		for made < perDay && len(w.Trips) < n {
			g := &w.Set.Agencies[r.IntN(len(w.Set.Agencies))]
			c, old := covers(r)
			who := w.person(r, len(w.Trips), old)
			t := &Truth{Agency: g.AgencyID, Day: date, Person: who, Covers: c, Miles: 21 + r.IntN(240), Said: r.IntN(12) > 0}
			home := parts.Place{Kind: "residence", Name: "Residence", Address: engine.Address{Street: who.Street, City: "Houston", State: "TX", Zip: who.Zip}}
			medicaidOnly := len(c) > 0 && (c[0].OA == oaMedicaid || c[0].OA == oaStar)
			if medicaidOnly {
				t.Miles = t.Miles/10*10 + 10 // Texas Medicaid pays whole miles only
			}
			switch x := r.IntN(100); {
			case x < 4:
				t.Kind, t.Emergency, t.From, t.Dx, t.Call = "refusal", true, home, "S99.91", "2301033"
			case x < 82 || medicaidOnly:
				t.Kind, t.Emergency, t.From, t.To = "emergency", true, home, place(g, "hospital")
				t.ALS = r.IntN(100) < 55
				t.Dx, t.Call = pick(r, []string{"R42", "R53.1", "R55"}), "2301033"
				if t.ALS {
					t.Dx, t.Call = pick(r, []string{"I20.9", "R07.9", "I63.9"}), pick(r, []string{"2301021", "2301067", "2301013"})
				}
				if k := len(w.Trips) % 11; t.Kind == "emergency" && k < 3 { // what crews really choose, and no payer takes
					t.Dx = []string{"S79.91", "J96.9", "T07"}[k]
					t.Side = []string{"left", "right", ""}[len(w.Trips)/11%3]
				}
				if len(w.Trips)%12 == 7 && len(c) == 1 && (c[0].OA == oaMedicare || c[0].OA == oaMedicaid) {
					t.Died, t.Dx, t.Side = true, "I46.9", ""
				}
				if medicaidOnly && len(w.Trips)%5 == 2 { // moved to another hospital, because the first one lacked the care
					from := t.To
					for t.To = place(g, "hospital"); t.To.PlaceID == from.PlaceID; {
						t.To = place(g, "hospital")
					}
					t.Kind, t.Emergency, t.ALS, t.Died, t.Side, t.From, t.PCSDay = "discharge", false, false, false, "", from, date
					t.Lacked, t.Dx, t.Call = "heart surgery", "I20.9", "2301071"
					if c[0].OA == oaMedicaid { // the state itself approves every planned ride; its health plans may not ask
						t.AuthNo = fmt.Sprintf("AUTH%07d", len(w.Trips))
					}
				}
			default:
				t.Kind, t.From, t.To, t.SNF = "discharge", place(g, "hospital"), place(g, "skilled_nursing"), false
				t.Dx, t.Call, t.Booked, t.PCSDay, t.AuthNo = "Z74.01", "2301071", r.IntN(2) == 0, date, fmt.Sprintf("AUTH%07d", len(w.Trips))
				t.Cancelled = t.Booked && r.IntN(12) == 0
			}
			if t.Kind != "refusal" {
				t.NoMiles = r.IntN(250) == 0
				t.Paper = weighted(r, []choice{{"signature_late", 25}, {"signature_very_late", 3}, {"pcs_late", 150}})
				if t.Paper == "pcs_late" && (t.Kind != "discharge" || len(c) == 0 || c[0].OA != oaMedicare) {
					t.Paper = ""
				}
				if len(c) > 0 && c[0].OA == oaMedicare && r.IntN(12) == 0 {
					t.Person.QMB = true
				}
				if len(c) == 0 && r.IntN(5) == 0 {
					h := policy(r, oaUnion)
					t.Hidden = &h
				} else if len(c) == 0 && len(w.Trips)%3 == 1 && t.Kind == "emergency" { // the state takes them on months later
					h := policy(r, oaMedicaid)
					t.Hidden, t.Added = &h, day.AddDate(0, 0, 60+r.IntN(150)).Format(time.DateOnly)
					t.Miles = t.Miles/10*10 + 10
				}
			}
			add(t)
			made++
		}
	}
}

func at(day string) time.Time { d, _ := time.Parse(time.DateOnly, day); return d }

func (t *Truth) lead() string { return crewID(t.Agency, 2*t.Crew) }
func (t *Truth) mate() string { return crewID(t.Agency, 2*t.Crew+1) }

// carried says whether this is a one-way ride with a patient on board.
func (t *Truth) carried() bool {
	return !t.Cancelled && (t.Kind == "emergency" || t.Kind == "discharge")
}

// OwedSecond names the second payer when it surely had to pay as well.
func (t *Truth) OwedSecond() string {
	if len(t.Covers) < 2 || t.Second == "deny" || t.Second == "silent" || t.Second == "itself_silent" {
		return ""
	}
	return t.Covers[1].OA
}

// Owed says whether a payer surely had to pay for this trip in the end: somebody
// was carried, the insurance is real, and the payer had no lasting objection.
func (t *Truth) Owed() bool {
	switch t.Payer {
	case "necessity_upheld", "not_covered", "ended", "taken_back", "keeps_wrongly", "records":
		return false
	}
	return (len(t.Covers) > 0 || t.Added != "") && t.Clash == 0 && (t.carried() || t.Kind == "dialysis")
}
