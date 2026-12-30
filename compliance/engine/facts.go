package engine

import (
	"slices"
	"strings"
	"time"
)

// Facts are the few things later checks need from a claim: finding copies and
// watching patterns. Names and member numbers are kept only as scrambled keys.
type Facts struct {
	Person     string   `json:"person,omitempty"`
	Member     string   `json:"member,omitempty"`
	Date       Date     `json:"date"`
	Start      string   `json:"start,omitempty"` // clock times
	End        string   `json:"end,omitempty"`
	HCPCS      string   `json:"hcpcs"`
	Route      string   `json:"route,omitempty"`
	Miles      Quantity `json:"miles"`
	TotalCents int64    `json:"total_cents"`
	PayerKind  string   `json:"payer_kind"`
	Payer      string   `json:"payer,omitempty"`
	Position   string   `json:"position,omitempty"`
	Crew       []string `json:"crew,omitempty"`
	Riders     int      `json:"riders,omitempty"`
	SignedBy   string   `json:"signed_by,omitempty"`
	SignImage  string   `json:"sign_image,omitempty"`
	Certifier  string   `json:"certifier,omitempty"`
	Story      string   `json:"story,omitempty"`
	Bedbound   bool     `json:"bedbound,omitempty"`
	Pickup     string   `json:"pickup,omitempty"`
}

func key(parts ...string) string {
	for i := range parts {
		parts[i] = plain(parts[i])
	}
	if strings.Join(parts, "") == "" {
		return ""
	}
	return sum([]byte(strings.Join(parts, "|")))[:20]
}

func factsOf(t Trip, c Claim, n ChartNote) Facts {
	f := Facts{
		Person: key(c.Patient.LastName, c.Patient.FirstName, string(c.Patient.BirthDate)), Member: key(c.Payer.MemberID),
		Date: t.DateOfService, Start: t.PickupTime, End: t.DropoffTime, Miles: c.Ambulance.Miles, TotalCents: c.TotalCents,
		PayerKind: c.Payer.Kind, Payer: key(c.Payer.Kind, c.Payer.Name), Position: c.Payer.Position, Riders: t.PatientsOnBoard,
		SignImage: n.SignatureImage, Bedbound: yes(t.Necessity.CannotGetUpAlone) && yes(t.Necessity.CannotWalk) && yes(t.Necessity.CannotSit),
		Pickup: key(t.Origin.Name, t.Origin.Address.Street, t.Origin.Address.Zip),
	}
	if b, ok := baseLine(c); ok {
		f.HCPCS = b.HCPCS
		if len(b.Modifiers) > 0 {
			f.Route = b.Modifiers[0]
		}
	}
	for _, m := range t.Crew {
		f.Crew = append(f.Crew, key(m.Name))
	}
	if t.Signature != nil {
		f.SignedBy = t.Signature.Kind
	}
	if t.PCS != nil {
		f.Certifier = key(t.PCS.SignerName)
	}
	if story := n.Narrative + " " + t.Necessity.Reason; len(strings.Fields(story)) >= 8 {
		f.Story = key(story) // a few words like "hip fracture" match by chance
	}
	return f
}

// span is when the patient was on board. ok is false when a time is missing.
func (f Facts) span() (start, end time.Time, ok bool) {
	a, okA := moment(f.Date, f.Start)
	b, okB := moment(f.Date, f.End)
	if !okA || !okB {
		return a, b, false
	}
	if b.Before(a) {
		b = b.AddDate(0, 0, 1) // past midnight
	}
	return a, b, true
}

// meets says whether two trips overlap in time, and whether the times prove it.
func (f Facts) meets(g Facts) (overlap, known bool) {
	a1, a2, ok1 := f.span()
	b1, b2, ok2 := g.span()
	if !ok1 || !ok2 {
		return false, false
	}
	return a1.Before(b2) && b1.Before(a2), true
}

func (f Facts) samePatient(g Facts) bool {
	return f.Person != "" && f.Person == g.Person || f.Member != "" && f.Member == g.Member
}

func (f Facts) sharesCrew(g Facts) bool {
	return slices.ContainsFunc(f.Crew, func(c string) bool { return c != "" && has(g.Crew, c) })
}
