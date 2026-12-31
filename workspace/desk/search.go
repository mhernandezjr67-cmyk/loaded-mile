package desk

import (
	"regexp"
	"strings"
	"time"

	"loadedmile/workspace/records"
)

func haystack(s records.Summary) string {
	plain := strings.NewReplacer("-", "", ",", "")
	w := []string{"", s.PatientName, s.TripID, s.ClaimID, s.MemberID, plain.Replace(s.MemberID), s.BirthDate, s.DateOfService, s.Payer, s.Service, s.AgencyID}
	return strings.ToLower(strings.ReplaceAll(strings.Join(w, " "), ",", ""))
}

// has says whether every word starts some word of the trip.
func (r *row) has(words []string) bool {
	for _, w := range words {
		if !strings.Contains(r.hay, w) {
			return false
		}
	}
	return true
}

var usDate = regexp.MustCompile(`^(\d{1,2})[/-](\d{1,2})[/-](\d{4})$`)

// searchWords turns what a person typed into words to look for. A date typed the
// American way is found too.
func searchWords(q string) []string {
	out := []string{}
	for _, w := range strings.Fields(strings.ToLower(strings.ReplaceAll(q, ",", " "))) {
		if usDate.MatchString(w) {
			if t, err := time.Parse("1/2/2006", strings.ReplaceAll(w, "-", "/")); err == nil {
				w = t.Format("2006-01-02")
			}
		}
		out = append(out, " "+w)
	}
	return out
}

// Hit is one trip in the search results.
type Hit struct {
	AgencyID      string `json:"agency_id"`
	TripID        string `json:"trip_id"`
	ClaimID       string `json:"claim_id"`
	PatientName   string `json:"patient_name"`
	BirthDate     string `json:"birth_date"`
	MemberID      string `json:"member_id"`
	DateOfService string `json:"date_of_service"`
	Payer         string `json:"payer"`
	Service       string `json:"service"`
	ChargeCents   int64  `json:"charge_cents"`
	BalanceCents  int64  `json:"balance_cents"`
	Status        Status `json:"status"`
}

type Hits struct {
	Total  int   `json:"total"`
	Offset int   `json:"offset"`
	Rows   []Hit `json:"rows"`
}

func (d *Desk) hit(i int32) Hit {
	t := &d.trips[i]
	return Hit{t.AgencyID, t.TripID, t.ClaimID, t.PatientName, t.BirthDate, t.MemberID, t.DateOfService, t.Payer, t.Service, t.ChargeCents, t.BalanceCents, d.status(&t.Summary)}
}

// Search looks through every trip. An exact trip or claim number comes first, then
// the newest.
func (d *Desk) Search(may May, q, agencyID, status string, offset, limit int) Hits {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := Hits{Offset: offset, Rows: []Hit{}}
	words := searchWords(q)
	exact := int32(-1)
	if len(words) == 1 {
		w := strings.TrimSpace(words[0])
		for i := range d.trips {
			t := &d.trips[i]
			if may.ok(t.AgencyID) && (t.TripID == w || strings.EqualFold(t.ClaimID, w)) && (agencyID == "" || t.AgencyID == agencyID) && (status == "" || d.status(&t.Summary).Status == status) {
				exact = int32(i)
				break
			}
		}
	}
	put := func(i int32) {
		if out.Total++; out.Total > offset && len(out.Rows) < limit {
			out.Rows = append(out.Rows, d.hit(i))
		}
	}
	if exact >= 0 {
		put(exact)
	}
	for i := range d.trips {
		t := &d.trips[i]
		if int32(i) == exact || !may.ok(t.AgencyID) || agencyID != "" && t.AgencyID != agencyID || !t.has(words) || status != "" && !d.is(t, status) {
			continue
		}
		put(int32(i))
	}
	return out
}

func (d *Desk) is(t *row, status string) bool {
	if len(t.Items) == 0 && len(d.trip) == 0 {
		return t.Status == status
	}
	return d.status(&t.Summary).Status == status
}
