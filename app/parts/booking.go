package parts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Bookings is where booked trips come from: the dispatch part.
type Bookings interface {
	// Between returns every trip of those service dates, open, done and cancelled.
	Between(ctx context.Context, agency, from, to string) ([]Booking, error)
	// SetClaim writes our claim number back on a finished trip. Doing it twice is harmless.
	SetClaim(ctx context.Context, agency, trip, claim string) error
}

// Booking is one trip as dispatch gives it, kept in dispatch's own words.
type Booking struct {
	TripID       string     `json:"trip_id"`
	AgencyID     string     `json:"agency_id"`
	RepeatID     *string    `json:"repeat_id"`
	RoundID      *string    `json:"round_id"`
	ServiceDate  string     `json:"service_date"`
	Priority     string     `json:"priority"`
	Level        string     `json:"level"`
	PatientName  *string    `json:"patient_name"`
	Weight       *int       `json:"weight_lb"`
	OriginID     string     `json:"origin_id"`
	OriginName   string     `json:"origin_name"`
	DestID       string     `json:"destination_id"`
	DestName     string     `json:"destination_name"`
	Reason       string     `json:"reason"`
	WhyAmbulance string     `json:"why_ambulance"`
	PayerName    *string    `json:"payer_name"`
	PayerKind    *string    `json:"payer_kind"`
	MemberID     string     `json:"member_id"`
	MilesLoaded  *int64     `json:"miles_loaded_tenths"`
	Status       string     `json:"status"`
	CompletedAt  *time.Time `json:"completed_at"`
	CancelReason string     `json:"cancel_reason"`
	AuthNumber   *string    `json:"auth_number"` // the plan's own number for an approval that covers this ride
	AuthFrom     *string    `json:"auth_from"`
	AuthTo       *string    `json:"auth_to"`
	Gaps         []struct {
		Code string `json:"code"`
	} `json:"billing_gaps"`
}

// Same reports that nothing billing cares about has changed.
func (b *Booking) Same(o *Booking) bool {
	x, _ := json.Marshal(b)
	y, _ := json.Marshal(o)
	return string(x) == string(y)
}

// Names splits dispatch's single name field. The last word is the family name.
func (b *Booking) Names() (first, last string) {
	if b.PatientName == nil {
		return "", ""
	}
	w := strings.Fields(*b.PatientName)
	if len(w) == 0 {
		return "", ""
	}
	return strings.Join(w[:len(w)-1], " "), w[len(w)-1]
}

// Dispatch reads the dispatch part through its billing feed.
type Dispatch struct {
	Remote
	User string
}

func (d *Dispatch) Between(ctx context.Context, agency, from, to string) ([]Booking, error) {
	var feed struct {
		Trips []Booking `json:"trips"`
	}
	err := d.do(ctx, "GET", fmt.Sprintf("/api/agencies/%s/billing?from=%s&to=%s", agency, from, to), map[string]string{"X-User-Id": d.User}, nil, &feed)
	return feed.Trips, err
}

func (d *Dispatch) SetClaim(ctx context.Context, agency, trip, claim string) error {
	return d.do(ctx, "POST", "/api/agencies/"+agency+"/trips/"+trip+"/claim", map[string]string{"X-User-Id": d.User}, map[string]string{"claim_id": claim}, nil)
}

// Mail is where read papers come from: the mailroom part.
type Mail interface {
	// New returns clear papers for one agency that Took has not been called for.
	New(ctx context.Context, agency string) ([]Paper, error)
	Took(agency, docID string)
}

// Paper is what the mailroom read from one document. Only the fields billing
// uses are named; the whole reading is kept too.
type Paper struct {
	DocID  string `json:"doc_id"`
	Status string `json:"status"` // clear, review or handled
	Kind   string `json:"kind"`
	Source struct {
		ReceivedOn string `json:"received_on"`
	} `json:"source"`
	Match struct {
		Status   string `json:"status"`
		AgencyID string `json:"agency_id"`
		TripID   string `json:"trip_id"`
	} `json:"match"`
	Facts []struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	} `json:"facts"`
	Signature *struct {
		Present  string `json:"present"`
		How      string `json:"how"` // ink, electronic, or person when somebody said so
		SignedOn string `json:"signed_on"`
		Who      string `json:"who"` // on a signature form: patient, representative or crew
	} `json:"signature"`
	Reviewed *struct {
		By string `json:"by"`
	} `json:"reviewed"`
}

// Fact is one value the mailroom read, as text.
func (p *Paper) Fact(name string) string {
	for _, f := range p.Facts {
		if f.Name == name && f.Value != nil {
			return strings.TrimSpace(fmt.Sprint(f.Value))
		}
	}
	return ""
}
