package engine

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// A measure turns one month of trips into numbers: 1 or 0 for a share, or a count
// or distance for an average. Each number names the claim behind it.
type measure struct {
	id, words string
	share     bool
	sources   []string
	values    func(trips []*ClaimState) []reading
}

type reading struct {
	value float64
	claim string
}

func shareOf(test func(f Facts) (yes, counts bool)) func([]*ClaimState) []reading {
	return func(trips []*ClaimState) []reading {
		var out []reading
		for _, c := range trips {
			if hit, counts := test(c.Facts); counts {
				v := 0.0
				if hit {
					v = 1
				}
				out = append(out, reading{v, c.ClaimID})
			}
		}
		return out
	}
}

// biggest finds how much of a month depends on one signer or one pickup place.
func biggest(of func(f Facts) string) func([]*ClaimState) []reading {
	return func(trips []*ClaimState) []reading {
		n, top := map[string]int{}, ""
		for _, c := range trips {
			if k := of(c.Facts); k != "" {
				if n[k]++; top == "" || n[k] > n[top] || n[k] == n[top] && k < top {
					top = k
				}
			}
		}
		return shareOf(func(f Facts) (bool, bool) { return of(f) == top, of(f) != "" })(trips)
	}
}

func to(route string) string {
	if len(route) == 2 {
		return route[1:]
	}
	return ""
}

func dialysisTrip(f Facts) bool { return strings.ContainsAny(f.Route, "GJ") }

var measures = []measure{
	{"als_share", "Trips billed as ALS", true, []string{"own-benchmark", "not-as-claimed"}, shareOf(func(f Facts) (bool, bool) {
		return has([]string{"A0426", "A0427", "A0433"}, f.HCPCS), true
	})},
	{"emergency_share", "Trips billed as an emergency", true, []string{"own-benchmark", "emergency"}, shareOf(func(f Facts) (bool, bool) { return f.HCPCS == "A0427" || f.HCPCS == "A0429", true })},
	{"highest_levels_share", "Trips billed as ALS 2 or specialty care", true, []string{"own-benchmark", "als2"}, shareOf(func(f Facts) (bool, bool) { return f.HCPCS == "A0433" || f.HCPCS == "A0434", true })},
	{"unlikely_level_share", "Trips whose level is unlikely for where they went, such as an emergency to somewhere other than a hospital", true, []string{"oig-level"}, shareOf(func(f Facts) (bool, bool) {
		facility := strings.Contains("HN", to(f.Route)) || strings.HasPrefix(f.Route, "H") || strings.HasPrefix(f.Route, "N")
		bad := (f.HCPCS == "A0427" || f.HCPCS == "A0429") && to(f.Route) != "H" || has([]string{"A0426", "A0427", "A0433", "A0434"}, f.HCPCS) && !facility
		return bad, len(f.Route) == 2
	})},
	{"average_miles", "Loaded miles for each trip", false, []string{"oig-miles"}, func(trips []*ClaimState) []reading {
		var out []reading
		for _, c := range trips {
			if c.Facts.Miles > 0 {
				out = append(out, reading{float64(c.Facts.Miles) / 1000, c.ClaimID})
			}
		}
		return out
	}},
	{"whole_mile_share", "Trips billed in whole miles, which real odometers rarely give", true, []string{"own-benchmark", "miles-tenth"}, shareOf(func(f Facts) (bool, bool) { return f.Miles%1000 == 0, f.Miles > 0 && f.Miles < 100_000 })},
	{"trips_per_patient", "Trips for each patient", false, []string{"oig-frequent"}, func(trips []*ClaimState) []reading {
		at, out := map[string]int{}, []reading{}
		for _, c := range trips {
			i, seen := at[c.Facts.Person]
			if !seen {
				i = len(out)
				at[c.Facts.Person] = i
				out = append(out, reading{0, c.ClaimID})
			}
			out[i].value++
		}
		return out
	}},
	{"dialysis_share", "Trips to or from dialysis", true, []string{"oig-frequent"}, shareOf(func(f Facts) (bool, bool) { return dialysisTrip(f), len(f.Route) == 2 })},
	{"bed_confined_share", "Non-emergency patients charted as bed-confined", true, []string{"own-benchmark", "necessity"}, shareOf(func(f Facts) (bool, bool) { return f.Bedbound, f.HCPCS == "A0426" || f.HCPCS == "A0428" })},
	{"crew_signed_share", "Trips where the crew signed for the patient", true, []string{"own-benchmark", "signature-crew"}, shareOf(func(f Facts) (bool, bool) { return f.SignedBy == "crew", f.SignedBy != "" })},
	{"one_certifier_share", "Certifications signed by the same person", true, []string{"own-benchmark", "pcs-who"}, biggest(func(f Facts) string { return f.Certifier })},
	{"one_pickup_share", "Facility pickups from the same place", true, []string{"own-benchmark"}, biggest(func(f Facts) string {
		if f.Route != "" && strings.Contains("HNEGJ", f.Route[:1]) {
			return f.Pickup
		}
		return ""
	})},
	{"repeated_story_share", "Charts with the same wording as another patient's chart", true, []string{"own-benchmark", "false-record"}, func(trips []*ClaimState) []reading {
		people := map[string]map[string]bool{}
		for _, c := range trips {
			if s := c.Facts.Story; s != "" {
				if people[s] == nil {
					people[s] = map[string]bool{}
				}
				people[s][c.Facts.Person] = true
			}
		}
		return shareOf(func(f Facts) (bool, bool) { return len(people[f.Story]) > 1, f.Story != "" })(trips)
	}},
}

type PatternsIn struct {
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id,omitempty"` // every agency when left out
	Month    string `json:"month"`               // YYYY-MM
}

type PatternsOut struct {
	Month      string          `json:"month"`
	Agencies   []AgencyPattern `json:"agencies"`
	Reminder   string          `json:"reminder"`
	NotSeen    string          `json:"cannot_see"`
	Sources    []Source        `json:"sources"`
	Unverified []string        `json:"unverified"`
}

type AgencyPattern struct {
	AgencyID string    `json:"agency_id"`
	Trips    int       `json:"trips"`
	Flags    []Flag    `json:"flags"`
	Measured []Measure `json:"measured"`
}

type Measure struct {
	Measure   string   `json:"measure"`
	Words     string   `json:"words"`
	Unit      string   `json:"unit"` // percent or number
	Trips     int      `json:"counted"`
	ThisMonth float64  `json:"this_month"`
	Usual     *float64 `json:"usual,omitempty"`
	Months    int      `json:"months_compared"`
	Result    string   `json:"result"` // usual, higher or not_enough_history
}

// Flag is one measure that rose well above the agency's own past.
type Flag struct {
	FlagID    string      `json:"flag_id"`
	AgencyID  string      `json:"agency_id"`
	Month     string      `json:"month"`
	Measure   string      `json:"measure"`
	Words     string      `json:"words"`
	ThisMonth float64     `json:"this_month"`
	Usual     float64     `json:"usual"`
	Compared  string      `json:"compared_with"`
	Claims    []string    `json:"claims"`
	Sources   []string    `json:"sources"`
	Answer    *FlagAnswer `json:"answer,omitempty"`
}

type FlagAnswer struct {
	FlagID      string `json:"flag_id"`
	Explanation string `json:"explanation"`
	Action      string `json:"action"`
	By          string `json:"by"`
	On          Date   `json:"on"`
}

func init() {
	readers["pattern_flagged"] = reads(func(b *Book, _ Entry, f *Flag) { b.s.flags[f.FlagID] = f })
	readers["pattern_answered"] = reads(func(b *Book, _ Entry, a *FlagAnswer) {
		if f := b.s.flags[a.FlagID]; f != nil {
			f.Answer = a
		}
	})
}

func mean(rs []reading) (avg, variance float64) {
	for _, r := range rs {
		avg += r.value
	}
	avg /= float64(len(rs))
	for _, r := range rs {
		variance += (r.value - avg) * (r.value - avg)
	}
	return avg, variance / float64(len(rs))
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// compare asks whether this month sits well above the agency's own earlier
// months, allowing for how much those months move by themselves and for how much
// a month of this size moves by chance.
func (s Settings) compare(m measure, now []reading, before [][]reading) (usual float64, higher, enough bool) {
	var means []float64
	var pooled []reading
	for _, b := range before {
		if len(b) >= s.PatternMinTrips {
			v, _ := mean(b)
			means = append(means, v)
			pooled = append(pooled, b...)
		}
	}
	if len(means) < s.PatternMinMonths || len(now) < s.PatternMinTrips {
		return 0, false, false
	}
	usual = 0
	for _, v := range means {
		usual += v / float64(len(means))
	}
	spread := 0.0
	for _, v := range means {
		spread += (v - usual) * (v - usual) / float64(len(means)-1)
	}
	value, varNow := mean(now)
	_, varThen := mean(pooled)
	sd := math.Sqrt(max(spread, max(varNow, varThen)/float64(len(now))))
	least := float64(s.PatternPoints) / 100
	if !m.share {
		least *= usual // a share moves in points; an average moves in proportion
	}
	return usual, value-usual > float64(s.PatternSD)*sd && value-usual >= least, true
}

// Patterns measures one month for each agency and compares it only with that
// agency's own past: the last 12 months, and also its first months on file, so a
// slow climb shows too.
func (b *Book) Patterns(in PatternsIn) (PatternsOut, error) {
	return do(b, func() (PatternsOut, error) {
		if !Date(in.Month + "-01").Valid() {
			return PatternsOut{}, errors.New("give month as YYYY-MM")
		}
		out := PatternsOut{Month: in.Month, Agencies: []AgencyPattern{}, Unverified: []string{"U-patterns", "U-pattern-data"},
			Reminder: "A flag is a reason to look. It is not proof of anything wrong.",
			NotSeen:  "This cannot see patients with stolen numbers, patients who got no care at either end, partial hospitalization trips, or patients shared with other companies. That needs data from Medicare or from other suppliers."}
		used := []string{"oig-not-proof", "own-benchmark"}
		months, agencies := b.tripsByMonth()
		for _, a := range agencies {
			if in.AgencyID != "" && a != in.AgencyID {
				continue
			}
			p := b.pattern(a, in.Month, months[a])
			for i := range p.Flags {
				f := &p.Flags[i]
				used = append(used, f.Sources...)
				if old := b.s.flags[f.FlagID]; old != nil {
					f.Answer = old.Answer
				} else {
					b.write(software, "pattern_flagged", ids{agency: a, ref: f.FlagID}, f)
				}
			}
			b.write(software, "patterns_checked", ids{agency: a, ref: in.Month}, struct {
				Trips    int `json:"trips"`
				Measured int `json:"measured"`
				Flags    int `json:"flags"`
			}{p.Trips, len(p.Measured), len(p.Flags)})
			out.Agencies = append(out.Agencies, p)
		}
		out.Sources = cited(used)
		return out, nil
	})
}

// tripsByMonth counts each trip once, however many payers it was billed to.
func (b *Book) tripsByMonth() (map[string]map[string][]*ClaimState, []string) {
	out, seen, agencies := map[string]map[string][]*ClaimState{}, map[claimKey]bool{}, []string{}
	for _, c := range b.s.order {
		k := claimKey{c.AgencyID, c.TripID}
		if c.SentOn == "" && !c.Loaded || seen[k] {
			continue
		}
		seen[k] = true
		if c.sentFile != "" { // measure what was billed, not a later version
			sent := *c
			sent.Facts = c.sentFacts
			c = &sent
		}
		if out[c.AgencyID] == nil {
			out[c.AgencyID] = map[string][]*ClaimState{}
			agencies = append(agencies, c.AgencyID)
		}
		m := c.Facts.Date.month()
		out[c.AgencyID][m] = append(out[c.AgencyID][m], c)
	}
	slices.Sort(agencies)
	return out, agencies
}

func (b *Book) pattern(agency, month string, months map[string][]*ClaimState) AgencyPattern {
	p := AgencyPattern{AgencyID: agency, Trips: len(months[month]), Flags: []Flag{}, Measured: []Measure{}}
	var earlier []string
	for m := range months {
		if m < month {
			earlier = append(earlier, m)
		}
	}
	slices.Sort(earlier)
	recent := earlier[max(0, len(earlier)-12):]
	var oldest []string
	for _, m := range earlier[:min(6, len(earlier))] {
		if m <= string(Date(month+"-01").time().AddDate(0, -6, 0).Format("2006-01")) {
			oldest = append(oldest, m)
		}
	}
	for _, m := range measures {
		now := m.values(months[month])
		if len(now) == 0 {
			continue
		}
		value, _ := mean(now)
		scale, unit := 1.0, "number"
		if m.share {
			scale, unit = 100, "percent"
		}
		row := Measure{Measure: m.id, Words: m.words, Unit: unit, Trips: len(now), ThisMonth: round1(value * scale), Result: "not_enough_history"}
		for _, base := range []struct {
			name string
			of   []string
		}{{"its last 12 months", recent}, {"its first months on file", oldest}} {
			var before [][]reading
			for _, e := range base.of {
				before = append(before, m.values(months[e]))
			}
			usual, higher, enough := b.s.settings.compare(m, now, before)
			if !enough {
				continue
			}
			if row.Usual == nil || higher {
				u := round1(usual * scale)
				row.Usual, row.Months = &u, len(before)
			}
			if row.Result = "usual"; higher {
				row.Result = "higher"
				f := Flag{FlagID: strings.Join([]string{agency, month, m.id}, "|"), AgencyID: agency, Month: month, Measure: m.id, Words: m.words, ThisMonth: row.ThisMonth, Usual: *row.Usual, Compared: base.name, Claims: []string{}, Sources: m.sources}
				for _, r := range now {
					if m.share && r.value == 1 || !m.share && r.value > usual {
						f.Claims = append(f.Claims, r.claim)
					}
				}
				p.Flags = append(p.Flags, f)
				break
			}
		}
		p.Measured = append(p.Measured, row)
	}
	return p
}

type PatternAnswerIn struct {
	Signer
	AsOf        Date   `json:"as_of,omitempty"`
	FlagID      string `json:"flag_id"`
	Explanation string `json:"explanation"`
	Action      string `json:"action"` // what was done, such as "none needed" or an overpayment_id
}

// PatternAnswer records what a person found when they looked at a flag.
func (b *Book) PatternAnswer(in PatternAnswerIn) (Flag, error) {
	return do(b, func() (Flag, error) {
		f := b.s.flags[in.FlagID]
		if f == nil {
			return Flag{}, fmt.Errorf("there is no flag %q", in.FlagID)
		}
		who, err := b.sign(in.Signer, mayClaims)
		if err != nil {
			return Flag{}, err
		}
		if blank(in.Explanation) || blank(in.Action) {
			return Flag{}, errors.New("give an explanation and the action taken")
		}
		b.write(who, "pattern_answered", ids{agency: f.AgencyID, ref: f.FlagID}, FlagAnswer{in.FlagID, in.Explanation, in.Action, in.By, b.day(in.AsOf)})
		return *b.s.flags[in.FlagID], nil
	})
}
