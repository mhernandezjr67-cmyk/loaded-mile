package office

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"loadedmile/migrate/internal/books"
	"loadedmile/migrate/internal/load"
	"loadedmile/migrate/internal/value"
)

// Handed counts what was written for each other part.
type Handed struct {
	Version  int            `json:"live_version"`
	Files    map[string]int `json:"files"` // file: records in it
	LeftOut  map[string]int `json:"left_out"`
	Existing string         `json:"note"`
}

// Hand writes the live books in the shapes the other parts read. It sends nothing.
func (o *Office) Hand() (*Handed, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	d, v, err := o.Live()
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, no("nothing is live yet")
	}
	s, err := o.Settings()
	if err != nil {
		return nil, err
	}
	dir := o.file("out")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	h := &Handed{Version: v, Files: map[string]int{}, LeftOut: map[string]int{}, Existing: "Each file is made new every time. Nothing was sent."}
	people, trips := map[string]*load.Patient{}, map[string]*load.Trip{}
	for _, p := range d.Patients {
		people[p.PatientID] = p
	}
	for _, t := range d.Trips {
		trips[t.TripID] = t
	}
	billed := map[string]bool{}
	for _, c := range d.Claims {
		if c.Status != "not_billed" {
			billed[c.TripID] = true
		}
	}

	// claims and compliance: everything that was ever billed, so it is never
	// billed again.
	type prior struct {
		ClaimID  string `json:"claim_id"`
		AgencyID string `json:"agency_id"`
		TripID   string `json:"trip_id"`
		MemberID string `json:"member_id"`
		NPI      string `json:"npi"`
		Date     string `json:"date_of_service"`
		Code     string `json:"hcpcs"`
		Route    string `json:"route_modifier"`
		Total    int64  `json:"total_cents"`
		Status   string `json:"status"`
	}
	ps := []prior{}
	for _, c := range d.Claims {
		if c.Status == "not_billed" || c.Status == "void" {
			continue
		}
		x := prior{ClaimID: c.ClaimID, AgencyID: c.AgencyID, TripID: c.TripID, NPI: s.NPI[c.AgencyID], Total: c.Charge, Status: c.Status}
		if t := trips[c.TripID]; t != nil {
			x.Date = t.Date
		}
		if len(c.Insurance) > 0 {
			x.MemberID = c.Insurance[0].MemberID
		}
		if p := people[c.PatientID]; x.MemberID == "" && p != nil && len(p.Insurance) > 0 {
			x.MemberID = first(p.Insurance).MemberID
		}
		for _, l := range c.Lines {
			if l.Code != "" && l.Code != "A0425" {
				x.Code = l.Code
				if len(l.Modifiers) > 0 {
					x.Route = l.Modifiers[0]
				}
				break
			}
		}
		ps = append(ps, x)
	}
	if err := books.WriteJSON(filepath.Join(dir, "prior-claims.json"), map[string]any{"prior_claims": ps}); err != nil {
		return nil, err
	}
	h.Files["prior-claims.json"] = len(ps)

	places := placeKinds(d, trips)

	// core: only trips nobody billed yet.
	var out []any
	for _, t := range d.Trips {
		switch {
		case billed[t.TripID]:
			h.LeftOut["core: already billed by the old system"]++
			continue
		case t.Status == "cancelled" || t.Status == "void" || t.Status == "no_transport":
			h.LeftOut["core: nobody was transported"]++
			continue
		case t.AgencyID == "" || t.Date == "":
			h.LeftOut["core: no agency or no date"]++
			continue
		}
		out = append(out, coreTrip(t, people[t.PatientID], places))
	}
	if err := writeLines(filepath.Join(dir, "core-trips.jsonl"), out); err != nil {
		return nil, err
	}
	h.Files["core-trips.jsonl"] = len(out)

	// patients: balances the patient owes, by the old system's own word.
	out = nil
	for _, c := range d.Claims {
		if c.CopyOf != "" || !c.Open || c.Balance <= 0 {
			continue
		}
		due := int64(0)
		if c.Old.PatientBalance != nil {
			due = *c.Old.PatientBalance
		} else if n := lastAging(c); n != nil {
			due = *n
		} else if c.Status == "patient_owes" {
			due = c.Balance
		}
		t, p := trips[c.TripID], people[c.PatientID]
		switch {
		case due <= 0:
			h.LeftOut["patients: the patient owes nothing yet"]++
			continue
		case c.AddsUp == "no" || due > c.Balance:
			h.LeftOut["patients: the old numbers do not add up"]++
			continue
		case t == nil || p == nil || p.LastName == "" || p.FirstName == "" || p.BirthDate == "" || t.Date == "" || c.AgencyID == "":
			h.LeftOut["patients: the trip, name or birth date is missing"]++
			continue
		case !kindKnown(c, p):
			h.LeftOut["patients: the kind of insurance is not known, and Medicaid patients must never be billed"]++
			continue
		case c.PayerPaid < 0 || c.Adjusted < 0:
			h.LeftOut["patients: more was taken back than paid"]++
			continue
		}
		x, share := balance(c, t, p, due, o.Today, v)
		if share == 0 && c.PayerPaid > 0 {
			// Saying the share is zero would write the balance off without a word.
			if s.ShareBy == "" {
				h.LeftOut["patients: nothing shows the payer gave this share to the patient; a person has to confirm it in the settings"]++
				continue
			}
			x["amounts"].(map[string]any)["coinsurance_cents"] = due
		}
		out = append(out, x)
	}
	if err := writeLines(filepath.Join(dir, "patient-balances.jsonl"), out); err != nil {
		return nil, err
	}
	h.Files["patient-balances.jsonl"] = len(out)
	return h, books.WriteJSON(filepath.Join(dir, "summary.json"), h)
}

func kindKnown(c *load.Claim, p *load.Patient) bool {
	n := 0
	for _, i := range append(append([]load.Insurance(nil), c.Insurance...), p.Insurance...) {
		if i.PayerKind == "" || i.PayerKind == "other" {
			return false
		}
		n++
	}
	return n > 0 || c.PayerPaid == 0
}

func lastAging(c *load.Claim) *int64 {
	var n *int64
	on := ""
	for _, a := range c.Aging {
		if a.Patient != nil && a.AsOf >= on {
			n, on = a.Patient, a.AsOf
		}
	}
	return n
}

func writeLines(path string, xs []any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".out-*")
	if err != nil {
		return err
	}
	e := json.NewEncoder(f)
	e.SetEscapeHTML(false)
	for _, x := range xs {
		if err := e.Encode(x); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func first(xs []load.Insurance) load.Insurance {
	if len(xs) == 0 {
		return load.Insurance{}
	}
	ys := append([]load.Insurance(nil), xs...)
	sort.SliceStable(ys, func(i, j int) bool { return n1(ys[i].Order) < n1(ys[j].Order) })
	return ys[0]
}

func n1(n int) int {
	if n == 0 {
		return 9
	}
	return n
}

// The first modifier on an ambulance bill says where the trip began and ended.
var letters = map[byte]string{'D': "diagnostic_site", 'E': "custodial_facility", 'G': "hospital_dialysis", 'H': "hospital", 'I': "transfer_point", 'J': "dialysis_center", 'N': "skilled_nursing", 'P': "physician_office", 'R': "residence", 'S': "scene", 'X': "physician_stop"}

// placeKinds learns what kind of place each name is from the bills the old system
// already sent. It takes only names that were billed the same way every time, and
// at least three times.
func placeKinds(d *books.Data, trips map[string]*load.Trip) map[string]string {
	seen := map[string]map[byte]int{}
	for _, c := range d.Claims {
		t := trips[c.TripID]
		if t == nil {
			continue
		}
		for _, l := range c.Lines {
			if len(l.Modifiers) == 0 || len(l.Modifiers[0]) != 2 || letters[l.Modifiers[0][0]] == "" || letters[l.Modifiers[0][1]] == "" {
				continue
			}
			for i, n := range []string{t.Origin.Name, t.Dest.Name} {
				if k := value.Key(n); k != "" {
					if seen[k] == nil {
						seen[k] = map[byte]int{}
					}
					seen[k][l.Modifiers[0][i]]++
				}
			}
			break
		}
	}
	out := map[string]string{}
	for k, m := range seen {
		for b, n := range m {
			if len(m) == 1 && n >= 3 {
				out[k] = letters[b]
			}
		}
	}
	return out
}

// The words core and claims use for a kind of payer. An empty one is left for a
// person: guessing it could bill the wrong way.
var coreKind = map[string]string{"medicare": "medicare", "medicare_advantage": "medicare_advantage", "medicaid": "texas_medicaid", "commercial": "commercial", "auto": "auto_no_fault", "workers_comp": "workers_comp", "va": "va", "supplement": "medicare_supplement"}

func coreTrip(t *load.Trip, p *load.Patient, places map[string]string) map[string]any {
	addr := func(a load.Address) map[string]string {
		return map[string]string{"street": a.Street, "city": a.City, "state": a.State, "zip": a.Zip}
	}
	x := map[string]any{"agency_id": t.AgencyID, "trip_id": t.TripID, "date_of_service": t.Date, "outcome": t.Status, "vehicle": "ground"}
	if t.PickupTime != "" {
		x["pickup_time"] = t.PickupTime
	}
	pay := []map[string]any{}
	if p != nil {
		x["patient"] = map[string]any{"first_name": p.FirstName, "last_name": p.LastName, "birth_date": p.BirthDate, "death_date": p.DeathDate, "address": addr(p.Address), "phone": p.Phone, "email": p.Email}
		ins := p.Insurance
		if len(t.Insurance) > 0 {
			ins = t.Insurance
		}
		for _, i := range ins {
			k := coreKind[i.PayerKind]
			if i.PayerKind == "medicaid" && p.Address.State != "TX" && p.Address.State != "" {
				k = "other_medicaid"
			}
			// The kind is left out when the old system did not say, so core stops and asks.
			pay = append(pay, map[string]any{"kind": k, "name": i.PayerName, "member_id": i.MemberID, "group_number": i.GroupNo})
		}
	}
	x["payers"] = pay
	place := func(x load.Place) map[string]any {
		// Left empty when the records do not settle it, so core stops and asks.
		k := places[value.Key(x.Name)]
		if p != nil && x.Address.Street != "" && value.Key(x.Address.Street) == value.Key(p.Address.Street) && x.Address.Zip[:min(5, len(x.Address.Zip))] == p.Address.Zip[:min(5, len(p.Address.Zip))] {
			k = "residence"
		}
		return map[string]any{"kind": k, "name": x.Name, "address": addr(x.Address)}
	}
	x["origin"], x["destination"] = place(t.Origin), place(t.Dest)
	if t.Miles > 0 {
		x["mileage"] = map[string]any{"charted_miles": float64(t.Miles) / 10}
	}
	if t.Reason != "" {
		x["necessity"] = map[string]any{"why_other_transport_unsafe": t.Reason}
	}
	return map[string]any{"message_id": "migrate-" + t.TripID, "trip": x}
}

var patientKind = map[string]string{"medicare": "medicare", "medicare_advantage": "medicare_advantage", "medicaid": "medicaid", "commercial": "commercial", "workers_comp": "workers_comp", "va": "va", "supplement": "medicare"}

func balance(c *load.Claim, t *load.Trip, p *load.Patient, due int64, today string, version int) (map[string]any, int64) {
	cov := map[string]any{"type": "none", "payer_name": "", "claim_status": "none", "denial_reason": ""}
	ins := p.Insurance
	if len(c.Insurance) > 0 {
		ins = c.Insurance
	}
	also := false
	for _, i := range append(append([]load.Insurance(nil), ins...), p.Insurance...) {
		also = also || i.PayerKind == "medicaid"
	}
	if len(ins) > 0 && first(ins).PayerKind != "self_pay" {
		i := first(ins)
		k := patientKind[i.PayerKind]
		if k == "" {
			k = "other"
		}
		st := "pending"
		if c.PayerPaid > 0 {
			st = "paid"
		} else if c.Status == "denied" {
			st = "denied"
		}
		cov = map[string]any{"type": k, "payer_name": i.PayerName, "claim_status": st, "denial_reason": ""}
		if st == "denied" {
			cov["denial_reason"] = "other"
		}
	}
	cov["also_medicaid"] = also
	var share int64
	for _, r := range c.Replies {
		share += r.Share
	}
	state := p.Address.State
	if t.Origin.Address.State != "" {
		state = t.Origin.Address.State
	}
	charge := c.Charge
	phone := value.Digits(p.Phone)
	if len(phone) == 10 {
		phone = phone[:3] + "-" + phone[3:6] + "-" + phone[6:]
	} else {
		phone = ""
	}
	return map[string]any{
		"message_id": strings.Join([]string{"migrate", c.ClaimID, today}, "-"), "agency_id": c.AgencyID, "trip_id": c.TripID, "claim_id": c.ClaimID, "as_of": today, "date_of_service": t.Date, "service_state": state, "transport": "ground", "emergency": false,
		"first_billed_on": "", "refile_event_id": "",
		"patient": map[string]any{"first_name": p.FirstName, "last_name": p.LastName, "date_of_birth": p.BirthDate, "language": "en", "email": "", "email_consent": false, "phone": phone, "text_consent": false,
			"address": map[string]string{"line1": p.Address.Street, "line2": "", "city": p.Address.City, "state": p.Address.State, "zip": p.Address.Zip[:min(5, len(p.Address.Zip))]}, "deceased_on": p.DeathDate, "bankruptcy_filed_on": ""},
		"guardian_name": "", "coverage": cov,
		"amounts": map[string]any{"charge_cents": charge, "insurance_paid_cents": c.PayerPaid, "adjustment_cents": c.Adjusted + c.WrittenOff, "deductible_cents": 0, "coinsurance_cents": share, "copay_cents": 0, "patient_responsibility_cents": due},
		"lines":   []map[string]any{{"code": "", "description": "Ambulance service", "description_es": "Servicio de ambulancia", "quantity": "1", "charge_cents": charge}},
	}, share
}
