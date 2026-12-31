package x12_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/paper"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

// words are values the record's own fields use, so that a random one often fits.
var words = strings.Fields(`patient representative crew residence hospital scene physician_office urgent_care skilled_nursing dialysis_center transfer_point
	medicare medicare_advantage medicare_supplement texas_medicaid other_medicaid commercial auto_no_fault liability workers_comp va tricare
	transported no_transport died_before_loading died_after_loading refused_after_care stable_after_care attending_physician registered_nurse treating_facility
	physician approved denied plan texas_medicaid medicare_rsnat gm none pickup_twice professional institutional iv_push oxygen auto work other TX LA M F U 18 01 19
	nearest_facility specialized_care R07.9 S79.911A W19.XXXA A0382 A0398 A0422 A0424 A0420 bill_for_denial no_medicare_claim medicare_denial_is_final separate_trips
	PR CO OA 1 2 45 50 96 123456789 0K41RT7WE29 page_4 2026-12-01`)

func randomDate(r *rand.Rand) engine.Date { return engine.Date("2026-12-21").Add(r.IntN(420) - 390) }

// insure gives a trip one of many kinds of coverage, complete as it stands.
func insure(r *rand.Rand, t *engine.Trip) {
	on, days := true, 200
	yes := &on
	terms := func() *engine.Contract {
		no := false
		return &engine.Contract{Source: "page 4", FilingLimitDays: &days, AuthForNonEmergency: &no, PCSForNonEmergency: &no, PaysNoTransport: yes, LettersNoTransport: "none", SharedRide: "gm", SeparateLines: []string{"A0422"}}
	}
	all := map[string]engine.Payer{
		"plan":     {Kind: engine.OtherMedicaid, TexasPlan: yes, Name: "Gulf Star Health", OfficeAllyID: "T0011", MemberID: "512345678"},
		"state":    {Kind: engine.TexasMedicaid, Name: "Texas Medicaid", OfficeAllyID: "T0002", MemberID: "512345678"},
		"outside":  {Kind: engine.MedicareAdvantage, NoContract: yes, Name: "Mesquite Advantage", OfficeAllyID: "T0012", MemberID: "0MA5172048", FilingCode: "16"},
		"comp":     {Kind: engine.WorkersComp, TexasRegulated: yes, CoversThisInjury: yes, Name: "Lone Star Sample Mutual", OfficeAllyID: "T0013", MemberID: "000001234", ClaimNumber: "WC-1", Employer: &engine.Employer{Name: "Pretend Pipe", Address: t.Patient.Address}},
		"auto":     {Kind: engine.AutoNoFault, CoversThisInjury: yes, Name: "Pretend Auto", OfficeAllyID: "T0014", MemberID: "POL77", FilingCode: "AM", ClaimNumber: "AU-5", Contract: terms()},
		"job":      {Kind: engine.Commercial, Name: "Pretend Health", OfficeAllyID: "T0003", MemberID: "0RP5172", GroupNumber: "G1", Contract: terms(), Phone: "5555550144", Address: &engine.Address{Street: "1 Pretend Way", City: "Exampleton", State: "TX", Zip: "750010002"}},
		"veterans": {Kind: engine.VA, Name: "Veterans Affairs", OfficeAllyID: "T0015", MemberID: "0012345678V123456"},
		"tricare":  {Kind: engine.Tricare, Name: "TRICARE", OfficeAllyID: "T0016", MemberID: "000001234"},
		"":         t.Payers[0],
	}
	lists := []string{"", "", "state", "plan", "outside", "comp", "auto", "job", "veterans", "tricare", "job state", "auto state", " state", "job plan", "auto ", "comp ", "job "}
	list := lists[r.IntN(len(lists))]
	t.Payers = nil
	for _, name := range strings.Split(list, " ") {
		p := all[name]
		p.Active = yes
		t.Payers = append(t.Payers, p)
	}
	if strings.Contains(list, "comp") || strings.Contains(list, "auto") {
		t.Accident = &engine.Accident{Kind: map[bool]string{true: "work", false: "auto"}[strings.Contains(list, "comp")], Date: t.DateOfService, State: "TX"}
	}
	if r.IntN(6) == 0 {
		t.PatientPaidCents = int64(r.IntN(9000))
	}
	if r.IntN(6) == 0 {
		t.InpatientStay = &engine.InpatientStay{Admitted: t.DateOfService}
	}
	if len(t.Payers) == 1 {
		return
	}
	switch first := &t.Payers[0]; r.IntN(4) {
	case 0:
		first.PhoneDenial = &engine.PhoneDenial{On: t.DateOfService, SpokeWith: "Marla Dent", Reason: "policy ended"}
	case 1:
		first.BilledOn = t.DateOfService.Add(-120)
		if r.IntN(2) == 0 { // an old trip, and an insurer that never answered
			t.DateOfService = t.DateOfService.Add(-150)
			first.BilledOn = t.DateOfService
			t.Accident = &engine.Accident{Kind: map[bool]string{true: "work", false: "auto"}[first.Kind == engine.WorkersComp], Date: t.DateOfService, State: "TX"}
			if s := t.Signature; s != nil {
				signed := *s
				signed.SignedDate = t.DateOfService
				t.Signature = &signed
			}
		}
	case 2: // it has answered, line by line
		b := sample.Batch()
		alone := *t
		alone.Payers = t.Payers[:1]
		b.Trips = []engine.Trip{alone}
		parts, discount := [][]int64{{2, 1}, {1, 0}, {1, 1}, {5, 4}}[r.IntN(4)], r.IntN(2) == 0
		if c := b.Check().Results[0].Claim; c != nil {
			first.Adjudication = &engine.Adjudication{Date: b.AsOf}
			for _, l := range c.Lines {
				a := engine.AdjudicatedLine{HCPCS: l.HCPCS, PaidCents: l.ChargeCents / parts[0] * parts[1]}
				a.Adjustments = []engine.Adjustment{{Group: "PR", Reason: "2", AmountCents: l.ChargeCents - a.PaidCents}}
				if left := l.ChargeCents - a.PaidCents; discount && left > 1 {
					a.Adjustments = []engine.Adjustment{{Group: "CO", Reason: "45", AmountCents: left / 3}, {Group: "PR", Reason: "1", AmountCents: left - left/3}}
				}
				first.Adjudication.Lines = append(first.Adjudication.Lines, a)
			}
		}
	}
}

// scramble changes n leaves of a value to something of the same type.
func scramble(r *rand.Rand, v reflect.Value, chance float64) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			if r.Float64() < chance {
				v.Set(reflect.New(v.Type().Elem()))
				scramble(r, v.Elem(), 0.7)
			}
			return
		}
		if r.Float64() < chance/3 {
			v.SetZero()
			return
		}
		scramble(r, v.Elem(), chance)
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				scramble(r, v.Field(i), chance)
			}
		}
	case reflect.Slice:
		if r.Float64() < chance && v.Len() < 4 {
			e := reflect.New(v.Type().Elem()).Elem()
			scramble(r, e, 0.7)
			v.Set(reflect.Append(v, e))
		}
		for i := range v.Len() {
			scramble(r, v.Index(i), chance)
		}
	case reflect.Map: // prices
	default:
		if r.Float64() >= chance {
			return
		}
		switch {
		case v.Type() == reflect.TypeFor[engine.Date]():
			v.Set(reflect.ValueOf(randomDate(r)))
		case v.Kind() == reflect.String:
			v.SetString(words[r.IntN(len(words))])
		case v.Kind() == reflect.Bool:
			v.SetBool(r.IntN(3) > 0)
		case v.CanInt():
			v.SetInt([]int64{0, 1, 2, 3, 30, 75, 1000, 9300, 115000}[r.IntN(9)])
		}
	}
}

// office knows where every payer in these tests gets its mail.
var office = func() *paper.Office {
	o := &paper.Office{Payers: map[string]paper.Address{}, Agencies: map[string]paper.Signer{"BAY": {Phone: "555-555-0100", SignatureOnFile: true}}}
	for _, l := range [][]engine.Trip{sample.Batch().Trips} {
		for _, t := range l {
			for _, p := range t.Payers {
				o.Payers[p.OfficeAllyID] = paper.Address{Name: "PRETEND PAYER", Street: "PO BOX 1", City: "AUSTIN", State: "TX", Zip: "787010001"}
			}
		}
	}
	for n := range 30 {
		o.Payers[fmt.Sprintf("T%04d", n)] = paper.Address{Name: "PRETEND PAYER", Street: "PO BOX 1", City: "AUSTIN", State: "TX", Zip: "787010001"}
	}
	return o
}()

// wrongOnPaper compares a filled form with its claim: the charges add up, every line
// is there, and nothing is printed on top of something else.
func wrongOnPaper(c *engine.Claim, f *paper.Form) string {
	if len(f.Errors) > 0 {
		return ""
	}
	if c.Institutional != nil {
		return wrongOnSheet(c, f)
	}
	cents := func(s string) int64 {
		n, err := strconv.ParseInt(strings.ReplaceAll(strings.TrimSpace(s), " ", ""), 10, 64)
		if err != nil {
			return -1 << 40
		}
		return n
	}
	sum, lines, total, got := int64(0), 0, int64(-1), int64(0)
	for _, p := range f.Pages {
		taken := map[int]string{}
		for _, b := range p.Boxes {
			for k := range len(b.Value) {
				at := b.Line*1000 + b.Col + k
				if other := taken[at]; other != "" {
					return fmt.Sprintf("box %s (%q) is printed over box %s", b.Box, b.Value, other)
				}
				if b.Value[k] != ' ' {
					taken[at] = b.Box
				}
			}
			switch {
			case strings.HasPrefix(b.Box, "24.") && strings.HasSuffix(b.Box, " F"):
				sum += cents(b.Value)
				lines++
			case b.Box == "29":
				got = cents(b.Value)
			case b.Box == "28" && b.Value != "CONTINUE":
				total = cents(b.Value)
			}
		}
	}
	if sum != c.TotalCents || total != c.TotalCents || lines != len(c.Lines) {
		return fmt.Sprintf("%d lines for %d, total %d, claim %d with %d lines", lines, sum, total, c.TotalCents, len(c.Lines))
	}
	paid := c.PatientPaid
	for _, o := range c.OtherPayers {
		if o.Adjudication != nil && c.Payer.Kind != engine.Medicare {
			for _, l := range o.Adjudication.Lines {
				paid += l.PaidCents
			}
		}
	}
	if got != paid {
		return fmt.Sprintf("box 29 says %d and %d was paid", got, paid)
	}
	return ""
}

// wrongOnSheet compares what a person is told to put on the UB-04 with the electronic
// claim: the same codes, dates, amounts and numbers.
func wrongOnSheet(c *engine.Claim, f *paper.Form) string {
	out, err := x12.Write(envelope(), []*engine.Claim{c})
	if err != nil {
		return "" // reported elsewhere
	}
	in := map[string][]string{} // by box, without the line
	all := map[string]bool{}
	for _, b := range f.Boxes {
		n := strings.TrimRight(strings.FieldsFunc(b.Box, func(r rune) bool { return r == ',' || r == ' ' })[0], "abcdABC")
		if all[b.Box] {
			return "box " + b.Box + " is there twice"
		}
		all[b.Box] = true
		if strings.HasSuffix(b.Box, " code") || strings.HasSuffix(b.Box, " date") || strings.HasSuffix(b.Box, " amount") {
			n = map[bool]string{true: "31", false: "39"}[n < "35"] + b.Box[strings.LastIndex(b.Box, " "):]
		}
		in[n] = append(in[n], b.Value)
	}
	short := func(d string) string { return d[4:8] + d[2:4] }
	dollars := func(s string) string {
		whole, part, _ := strings.Cut(s, ".")
		return whole + "." + (part + "00")[:2]
	}
	want := map[string][]string{}
	add := func(box, v string) {
		if v != "" {
			want[box] = append(want[box], v)
		}
	}
	main := true // still about the claim itself, and not about another payer
	for _, seg := range strings.Split(strings.ReplaceAll(string(out.Body), "\n", ""), "~") {
		e := append(strings.Split(seg, "*"), make([]string, 12)...)
		switch e[0] {
		case "CLM":
			add("3", e[1])
			p := strings.Split(e[5], ":")
			add("4", "0"+p[0]+p[2])
			add("47", dollars(e[2]))
		case "CL1":
			add("14", e[1])
			add("15", e[2])
			add("17", e[3])
		case "HI":
			for _, x := range e[1:] {
				switch p := append(strings.Split(x, ":"), "", "", "", "", ""); p[0] {
				case "ABK", "ABF":
					add("67", p[1])
				case "BG":
					add("18", p[1])
				case "BH":
					add("31 code", p[1])
					add("31 date", short(p[3]))
				case "BE":
					add("39 code", p[1])
					if p[1] == "A0" || p[1] == "32" {
						add("39 amount", p[4])
					} else {
						add("39 amount", dollars(p[4]))
					}
				}
			}
		case "SBR":
			main = len(want["4"]) == 0
		case "NM1":
			switch {
			case e[1] == "71":
				add("76", e[9])
				add("76", e[3])
				add("76", e[4])
			case e[1] == "85":
				add("56", e[9])
			case e[1] == "IL" && main:
				add("60", e[9])
			}
		case "REF":
			switch {
			case e[1] == "G1" && main:
				add("63", e[2])
			case e[1] == "F8" && main:
				add("64", e[2])
			}
		case "SV2":
			add("42", e[1])
			add("44", strings.ReplaceAll(strings.TrimPrefix(e[2], "HC:"), ":", ""))
			add("47", dollars(e[3]))
			add("46", e[5])
			if e[7] != "" {
				add("48", dollars(e[7]))
			}
		}
	}
	add("42", "0001")
	if n := len(want["48"]); n > 0 {
		add("48", in["48"][len(in["48"])-1]) // the total, which the file does not have
	}
	for i := 19; i <= 28; i++ {
		in["18"] = append(in["18"], in[strconv.Itoa(i)]...)
	}
	for _, x := range f.Boxes { // the letters after 67 name the place
		if strings.HasPrefix(x.Box, "67") && x.Box != "67" && len(x.Box) != 3 {
			return x.Box
		}
	}
	for box, v := range want {
		got := slices.Clone(in[box])
		if box == "67" {
			got = nil
			for _, x := range f.Boxes {
				if strings.HasPrefix(x.Box, "67") {
					got = append(got, x.Value)
				}
			}
		}
		if box == "60" { // the other payers' numbers are there as well
			if !slices.Contains(got, strings.NewReplacer(" ", "", "_", "").Replace(v[0])) {
				return fmt.Sprintf("box 60 has %q, and the file %q", got, v)
			}
			continue
		}
		slices.Sort(got)
		slices.Sort(v)
		if !slices.Equal(got, v) {
			return fmt.Sprintf("box %s has %q, and the file %q", box, got, v)
		}
	}
	for _, box := range []string{"18", "31 code", "39 code", "48", "63", "64", "76"} {
		if len(in[box]) != len(want[box]) {
			return fmt.Sprintf("box %s has %q, and the file %q", box, in[box], want[box])
		}
	}
	return ""
}

// Whatever a record says, the engine does not fall over, a held trip says why, and
// a claim it calls ready can be written, adds up and passes our own reader.
func TestRandomRecords(t *testing.T) {
	rounds := 30000
	if testing.Short() {
		rounds = 3000
	}
	raw, _ := json.Marshal(sample.Batch())
	ready, whole, kinds := 0, 0, map[string]int{}
	for i := range rounds {
		r := rand.New(rand.NewPCG(uint64(i), 7))
		b := &engine.Batch{}
		if err := json.Unmarshal(raw, b); err != nil {
			t.Fatal(err)
		}
		trip := b.Trips[r.IntN(len(b.Trips))]
		for code, cents := range map[string]int64{"A0382": 4500, "A0398": 9000, "A0422": 6000, "A0424": 12000, "A0420": 5000, "A0998": 35000, "A0888": 1500} {
			b.Agencies[0].PricesCents[code] = cents
		}
		insure(r, &trip)
		if r.IntN(5) == 0 && trip.Mileage.Charted != nil {
			no, near := false, *trip.Mileage.Charted/2
			trip.NearestAppropriate, trip.TransportReason = &no, "near_family"
			trip.NearestFacility = &engine.NearerPlace{Name: "Pretend General", LoadedMiles: near, AnsweredBy: "Pat", Basis: "map", AnsweredOn: b.AsOf}
		}
		chance := []float64{0.004, 0.01, 0.03, 0.1}[i%4]
		scramble(r, reflect.ValueOf(&b.Agencies[0]).Elem(), chance/4)
		scramble(r, reflect.ValueOf(&trip).Elem(), chance)
		trip.AgencyID = b.Agencies[0].AgencyID
		b.Trips, b.OnPaper, b.JoinTexasDays, b.WantEmergencyCodes = []engine.Trip{trip}, r.IntN(4) == 0, r.IntN(2) == 0, r.IntN(2) == 0
		b.TestData = true
		for range max(0, r.IntN(6)-3) { // the ride home, and perhaps one more
			back := trip
			back.TripID, back.PickupTime, back.DropoffTime = fmt.Sprintf("%s-%d", trip.TripID, len(b.Trips)), "13:05", "13:40"
			back.Origin, back.Destination = trip.Destination, trip.Origin
			back.TransportReason = "nearest_facility"
			back.Payers = slices.Clone(trip.Payers)
			scramble(r, reflect.ValueOf(&back).Elem(), chance/4)
			back.AgencyID = trip.AgencyID
			b.Trips = append(b.Trips, back)
		}
		if r.IntN(12) == 0 {
			yes, a := true, &b.Agencies[0]
			a.InstitutionBased, a.Institution = &yes, &engine.Institution{Name: "St. Brendan Medical Center", NPI: a.NPI, TaxID: "00-7654321", Address: a.Address, BillType: "13", Arrangement: "own", VisitUrgent: "1", VisitPlanned: "3", PointOfOrigin: "1", PatientStatus: "01"}
			for k := range b.Trips {
				if p := b.Trips[k].Payers; len(p) > 0 && p[0].Contract != nil {
					terms := *p[0].Contract
					terms.ClaimForm = engine.Institutional
					p[0].Contract = &terms
				}
				b.Trips[k].Attending = &engine.Attending{LastName: "Reyes", FirstName: "Ana", NPI: a.NPI}
			}
		}
		var rep *engine.Report
		record := func() string { out, _ := json.Marshal(b); return string(out) }
		// Records come from a file, where no two trips share a thing in memory. A
		// scrambled date cannot be read back, and such a record stays as it is.
		if read := (&engine.Batch{}); json.Unmarshal([]byte(record()), read) == nil {
			b = read
			whole++
		}
		func() {
			defer func() {
				if e := recover(); e != nil {
					t.Fatalf("round %d: %v\n%s", i, e, record())
				}
			}()
			before := record()
			rep = b.Check()
			if record() != before {
				t.Errorf("round %d: checking changed the record\n%s", i, before)
			}
			for _, x := range rep.Results {
				if x.Claim != nil {
					was, _ := json.Marshal(x.Claim)
					f := paper.Fill(x.Claim, office, b.AsOf)
					if now, _ := json.Marshal(x.Claim); string(now) != string(was) {
						t.Errorf("round %d: printing changed the claim\n%s", i, was)
					}
					if why := wrongOnPaper(x.Claim, f); why != "" {
						t.Errorf("round %d, on paper: %s\n%s", i, why, record())
					}
					if len(f.Boxes) > 0 {
						kinds["UB-04"]++
					}
					if len(f.Errors) == 0 {
						kinds["printed"]++
					} else if os.Getenv("PAPER_ERRORS") != "" {
						t.Log(f.Errors)
					}
				}
			}
		}()
		fail := func(why string, more ...any) {
			t.Errorf("round %d: %s\n%s", i, fmt.Sprintf(why, more...), record())
		}
		for _, x := range rep.Results {
			switch x.Status {
			case engine.Held:
				if len(x.Holds) == 0 || x.Claim != nil {
					fail("held without a reason, or with a claim: %+v", x.Holds)
				}
			case engine.NotBillable:
				if len(x.Notes) == 0 || x.Claim != nil {
					fail("closed without a reason, or with a claim")
				}
			case engine.Ready:
				c := x.Claim
				if c == nil {
					if x.BilledWith == "" || !b.JoinTexasDays {
						fail("ready without a claim")
					}
					continue
				}
				ready++
				kinds[c.Payer.Kind]++
				if c.Institutional != nil {
					kinds["837I"]++
					if len(c.Institutional.Values) > 0 {
						kinds["837I after another"]++
					}
				}
				if len(c.OtherPayers) > 0 && c.OnCondition(&c.OtherPayers[0]) != "" {
					kinds["on condition"]++
				}
				if len(c.Trips) > 1 {
					kinds["whole day"]++
				}
				sum := int64(0)
				for _, l := range c.Lines {
					sum += l.ChargeCents
					if len(l.Modifiers) > 4 || l.Units <= 0 || l.ChargeCents < 0 {
						fail("line %+v", l)
					}
				}
				if sum != c.TotalCents || sum <= 0 {
					fail("lines %d, total %d", sum, c.TotalCents)
				}
				body, err := x12.Write(envelope(), []*engine.Claim{c})
				if err != nil {
					if !b.OnPaper { // the paper's longer note may not go in a file
						fail("ready and cannot be written: %v", err)
					}
					continue
				}
				f, err := x12.Parse(body.Body)
				if err != nil {
					t.Fatal(err)
				}
				if bad := x12.CheckSet(f, f.Transactions()[0]); len(bad) > 0 {
					fail("ready and would be refused: %+v", bad)
				}
			}
		}
		if t.Failed() && i > 0 {
			return
		}
	}
	if ready < rounds/50 || len(kinds) < 11 || kinds["837I"] == 0 || kinds["whole day"] == 0 {
		t.Errorf("only %d of %d were ready: %v", ready, rounds, kinds)
	}
	t.Logf("%d of %d ready, %d read back: %v", ready, rounds, whole, kinds)
}
