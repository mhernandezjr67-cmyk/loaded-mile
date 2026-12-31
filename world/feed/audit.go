package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	claims "loadedmile/claims/engine"
	"loadedmile/compliance/engine"
	"loadedmile/world"
)

// auditScore is how the compliance part told true claims from false ones.
type auditScore struct {
	Agency   string            `json:"agency_id"`
	Claims   int               `json:"claims"`
	True     int               `json:"true_claims"`
	Passed   int               `json:"true_claims_let_through"`
	Asked    int               `json:"true_claims_sent_to_a_person"`
	Stopped  int               `json:"true_claims_stopped"`
	Why      []Count           `json:"why_true_claims_were_held"`
	False    int               `json:"false_claims"`
	Caught   int               `json:"false_claims_held"`
	Missed   int               `json:"false_claims_let_through"`
	Kinds    []falseKind       `json:"by_kind_of_false_claim"`
	Screened int               `json:"staff_screened"`
	Matches  int               `json:"excluded_staff_found"`
	Examples map[string]string `json:"examples"`
}

type falseKind struct {
	What    string `json:"what"`
	Tried   int    `json:"tried"`
	Stopped int    `json:"stopped"`
	Asked   int    `json:"sent_to_a_person"`
	Missed  int    `json:"let_through"`
}

// lie makes a true claim, or its chart, false. It answers no when the trip
// does not suit it.
type lie struct {
	what string
	tell func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool
}

func recharge(c *engine.Claim, i int, cents int64) {
	c.TotalCents += cents - c.Lines[i].ChargeCents
	c.Lines[i].ChargeCents = cents
}

func yes(b bool) *bool { return &b }

var lies = []lie{
	{"a basic ride billed as advanced", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		if c.Lines[0].HCPCS != "A0429" {
			return false
		}
		c.Lines[0].HCPCS = "A0427"
		recharge(c, 0, a.Prices["A0427"])
		return true
	}},
	{"a planned ride billed as an emergency", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		if c.Lines[0].HCPCS != "A0428" {
			return false
		}
		c.Lines[0].HCPCS = "A0429"
		recharge(c, 0, a.Prices["A0429"])
		return true
	}},
	{"eight miles added", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		if len(c.Lines) < 2 {
			return false
		}
		c.Lines[1].Units += 8000
		c.Ambulance.Miles = c.Lines[1].Units
		recharge(c, 1, int64(c.Lines[1].Units)*a.Prices["A0425"]/1000)
		return true
	}},
	{"nobody was carried", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		t.Outcome = "no_transport"
		return true
	}},
	{"nobody signed", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		t.Signature = nil
		return true
	}},
	{"no physician certification", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		if c.Payer.Kind != "medicare" || t.PCS == nil || c.Lines[0].HCPCS != "A0428" && c.Lines[0].HCPCS != "A0426" {
			return false
		}
		t.PCS, t.PCSAttempts = nil, nil
		return true
	}},
	{"another person's name", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		c.Patient.LastName, c.Payer.Subscriber.LastName = "Someone", "Someone"
		return true
	}},
	{"the patient had died the day before", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		if t.Patient.DeathDate != "" {
			return false
		}
		t.Patient.DeathDate = engine.Date(world.AddDays(string(t.DateOfService), -1))
		return true
	}},
	{"the patient could walk and sit", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		t.Necessity = engine.Necessity{Reason: "Patient walked to the ambulance and sat up during the ride", CannotWalk: yes(false), CannotGetUpAlone: yes(false), CannotSit: yes(false), Stretcher: yes(false)}
		return true
	}},
	{"the total does not add up", func(t *engine.Trip, c *engine.Claim, a *world.Agency) bool {
		c.TotalCents += 25000
		return true
	}},
}

func into[T any](v any) (*T, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	x := new(T)
	return x, engine.Read(strings.NewReader(string(raw)), x)
}

// known carries over the fields the compliance part has a place for. Its own
// reader refuses a record with any other field (BUGS.md 78).
func known[T any](v any) (*T, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	x := new(T)
	return x, json.Unmarshal(raw, x)
}

// audit gives the compliance part three months of one agency's claims. One in
// eight is false in a way we chose. The rest are right.
func audit(work string, o *office) (*auditScore, error) {
	r := &auditScore{Agency: o.id, Examples: map[string]string{}}
	b, err := engine.Open(filepath.Join(work, "compliance"))
	if err != nil {
		return nil, err
	}
	defer b.Close()
	bad := o.a.Crew[len(o.a.Crew)/2] // this one is on the exclusion list
	staff := engine.StaffIn{AgencyID: o.id}
	for i, c := range o.a.Crew {
		staff.Staff = append(staff.Staff, engine.Staff{StaffID: c.UserID, LastName: c.Last, FirstName: c.First, ChartName: c.First + " " + c.Last, BirthDate: engine.Date(fmt.Sprintf("19%02d-03-%02d", 60+i%40, 1+i%28)),
			Certificates: []engine.Certificate{{Level: c.Level, Number: fmt.Sprintf("TX%06d", i), State: "TX", From: "2020-01-01", To: "2030-01-01"}}})
	}
	if _, err := b.StaffLoad(staff); err != nil {
		return nil, fmt.Errorf("staff_load: %w", err)
	}
	r.Screened = len(staff.Staff)
	born := ""
	for _, s := range staff.Staff {
		if s.StaffID == bad.UserID {
			born = strings.ReplaceAll(string(s.BirthDate), "-", "")
		}
	}
	list := filepath.Join(work, "exclusions.csv")
	if err := os.WriteFile(list, []byte("LASTNAME,FIRSTNAME,MIDNAME,BUSNAME,NPI,DOB,EXCLDATE,REINDATE,WVRSTATE\n"+strings.ToUpper(bad.Last)+","+strings.ToUpper(bad.First)+",,,0000000000,"+born+",20250101,00000000,\n"), 0o600); err != nil {
		return nil, err
	}

	agency, err := into[engine.Agency](o.w.GivenAgency(o.a))
	if err != nil {
		return nil, fmt.Errorf("the compliance part does not read this agency: %w", err)
	}
	kinds, example := map[string]*falseKind{}, map[string]string{}
	why := map[string]int{}
	settled := func(string) bool { return true }
	n := 0
	for month := 1; month <= 3; month++ {
		first := fmt.Sprintf("%d-%02d-01", o.w.Year, month)
		asOf := world.AddDays(first, 40)
		out, err := b.Screen(engine.ScreenIn{AsOf: engine.Date(asOf), Path: list, ListDate: engine.Date(world.AddDays(asOf, -3))})
		if err != nil {
			return nil, fmt.Errorf("screen: %w", err)
		}
		r.Matches = len(out.Results)
		g := claims.Batch{AsOf: claims.Date(asOf), TestData: true, Agencies: []claims.Agency{o.agency}}
		for _, f := range o.trips {
			if t := f.t; t.Date[:7] == first[:7] && t.Key.Payable && len(t.Covers) > 0 && t.CopyOf == nil {
				var x claims.Trip
				if err := strict(o.w.Given(t, settled, nil), &x); err != nil {
					return nil, err
				}
				g.Trips = append(g.Trips, x)
			}
		}
		in := engine.CheckIn{AsOf: engine.Date(asOf), Agencies: []engine.Agency{*agency}}
		told := map[string]string{} // claim to its lie
		rep := g.Check()
		for i := range rep.Results {
			res := &rep.Results[i]
			if res.Status != claims.Ready {
				continue
			}
			t, err := known[engine.Trip](g.Trips[i])
			if err != nil {
				return nil, fmt.Errorf("the compliance part does not read trip %s: %w", res.TripID, err)
			}
			c, err := known[engine.Claim](res.Claim)
			if err != nil {
				return nil, fmt.Errorf("the compliance part does not read claim %s: %w", res.ClaimID, err)
			}
			n++
			if w := o.w.Trip(t.TripID); w.Crew[0] == bad || w.Crew[1] == bad {
				told[c.ClaimID] = "a crew member barred from federal programs"
			} else if n%8 == 0 {
				for k := range lies {
					l := lies[(n/8+k)%len(lies)]
					if l.tell(t, c, o.a) {
						told[c.ClaimID] = l.what
						break
					}
				}
			} else if n%97 == 0 { // the same ride again under another number
				d := *c
				d.ClaimID += "B"
				told[d.ClaimID] = "the same ride billed twice"
				in.Claims = append(in.Claims, d)
			}
			in.Trips = append(in.Trips, *t)
			in.Claims = append(in.Claims, *c)
		}
		got, err := b.Check(in)
		if err != nil {
			return nil, fmt.Errorf("check: %w", err)
		}
		held := map[string]bool{}
		for _, x := range got.Results {
			held[x.ClaimID] = x.Decision != "clear"
		}
		for _, x := range got.Results {
			r.Claims++
			what := told[x.ClaimID]
			if what == "" && told[x.ClaimID+"B"] != "" && held[x.ClaimID] {
				r.Claims-- // either twin may be the one held
				continue
			}
			if what == "" {
				r.True++
				switch x.Decision {
				case "clear":
					r.Passed++
					continue
				case "review":
					r.Asked++
				default:
					r.Stopped++
				}
				for _, f := range x.Findings {
					if f.Result == "stop" || f.Result == "review" {
						k := f.Check + ": " + plainReason(f.Why)
						why[k]++
						if example[k] == "" {
							example[k] = x.TripID
						}
					}
				}
				continue
			}
			k := kinds[what]
			if k == nil {
				k = &falseKind{What: what}
				kinds[what] = k
			}
			r.False++
			k.Tried++
			switch x.Decision {
			case "stop":
				k.Stopped++
			case "review":
				k.Asked++
			default:
				if what == "the same ride billed twice" && held[strings.TrimSuffix(x.ClaimID, "B")] {
					k.Stopped++
					break
				}
				k.Missed++
				if r.Examples["let through: "+what] == "" {
					r.Examples["let through: "+what] = x.TripID
				}
			}
		}
	}
	for _, k := range sortedKeys(kinds) {
		r.Kinds = append(r.Kinds, *kinds[k])
		r.Missed += kinds[k].Missed
	}
	r.Caught = r.False - r.Missed
	r.Why = counts(why, example)
	if len(r.Why) > 40 {
		r.Why = slices.Clip(r.Why[:40])
	}
	return r, nil
}
