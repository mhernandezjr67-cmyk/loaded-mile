// Package carry takes facts from the joined program to the parts that need them, and
// brings back what they found.
package carry

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"loadedmile/links/books"
)

// J is a piece of JSON.
type J = map[string]any

func state(s string) string {
	if len(s) == 2 {
		return strings.ToUpper(s)
	}
	return ""
}

var zip9 = regexp.MustCompile(`^(\d{5})-?(\d{4})$`)

func zip(s string) string {
	s = strings.TrimSpace(s)
	if m := zip9.FindStringSubmatch(s); m != nil {
		return m[1] + "-" + m[2]
	}
	if len(s) == 5 && strings.Trim(s, "0123456789") == "" {
		return s
	}
	return ""
}

// place is a place as veterans takes it.
func place(p, home books.Place) J {
	k, t := "other", strings.ToLower(p.Type+" "+p.Name)
	switch {
	case books.VA(p.Name):
		k = "va"
	case strings.Contains(t, "hospital") || strings.Contains(t, "emergency department"):
		k = "hospital"
	case strings.Contains(t, "nursing") || strings.Contains(t, "assisted"):
		k = "nursing"
	case strings.Contains(t, "residence") || p.Street != "" && key(p.Street) == key(home.Street):
		k = "home"
	case strings.Contains(t, "street") || strings.Contains(t, "highway"):
		k = "scene"
	}
	return J{"name": p.Name, "kind": k, "street": p.Street, "city": p.City, "state": state(p.State), "zip": zip(p.ZIP)}
}

// Veteran is a trip as the part veterans takes it, or nil when it has no use for it: nobody
// was carried, or VA's longest last day has passed.
func Veteran(t *books.Trip, today string) J {
	if !t.Carried || t.Day == "" || t.Last == "" || t.Person == "" || t.Day < years(today, -2) {
		return nil
	}
	served := ""
	payers := []J{}
	for _, p := range t.Payers {
		if p.Kind == "va" || books.VA(p.Name) {
			served = "yes"
			continue
		}
		payers = append(payers, J{"name": p.Name, "kind": p.Kind, "state": p.State, "paid_cents": max(0, p.Paid), "refused_why": p.Why})
	}
	if books.VA(t.PayerSaid) {
		served = "yes"
	}
	why := ""
	if t.Closest {
		why = "It was the closest place that could give the care"
	}
	called := ""
	if t.Emergency {
		called = "Somebody called 911"
	}
	died := ""
	if t.Dead {
		died = t.Day
	}
	return J{"trip_id": t.ID, "version": t.Steps, "patient_id": t.Person, "last_name": t.Last, "first_name": t.First, "birth_date": t.Birth, "sex": t.Sex, "died_on": died, "veteran": served,
		"picked_up_at": t.PickedUpAt, "from": place(t.From, t.Home), "to": place(t.To, t.Home), "emergency": t.Emergency, "reason": t.Reason, "requested_by": called, "why_not_va": why,
		"injury": t.Injury, "report": t.Finished, "charge_cents": t.Charge, "medicare_cents": t.Medicare, "payers": payers}
}

// Hospitals are the hospitals set up in the part hospital, by the name as it is compared.
type Hospitals map[string]string

func key(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

// Hospital is a trip as the part hospital takes it, or nil when neither end is a hospital
// it is connected to, or the trip is older than it looks for.
func Hospital(t *books.Trip, hs Hospitals, agency, today string) J {
	if !t.Carried || t.Day < add(today, -90) {
		return nil
	}
	way, at, id := "to", cmp.Or(t.ArrivedAt, t.PickedUpAt), hs[key(t.To.Name)]
	if id == "" {
		way, at, id = "from", t.PickedUpAt, hs[key(t.From.Name)]
	}
	if id == "" || at == "" {
		return nil
	}
	members := []string{}
	for _, p := range t.Payers {
		if p.MemberID != "" {
			members = append(members, p.MemberID)
		}
	}
	return J{"agency_id": agency, "trip_id": t.ID, "version": t.Steps, "hospital_id": id, "way": way, "service_date": t.Day, "at": at,
		"patient":        J{"last_name": t.Last, "first_name": t.First, "birth_date": t.Birth, "sex": t.Sex, "phone": t.Phone, "address": J{"street": t.Home.Street, "city": t.Home.City, "state": state(t.Home.State), "zip": zip(t.Home.ZIP)}, "member_ids": members},
		"patient_number": "", "visit_number": ""}
}

// Debts are what a person owes, as estates takes it.
func Debts(ts []*books.Trip) []J {
	out := []J{}
	for _, t := range ts {
		if t.Day == "" {
			continue
		}
		d := J{"trip_id": t.ID, "day": t.Day, "charge_cents": t.Charge, "balance_cents": int64(0), "insurance": "done"}
		open := t.Stage != "closed" && slices.ContainsFunc(t.Payers, func(p books.Payer) bool { return p.State == "open" })
		switch {
		case t.Account != nil:
			d["balance_cents"] = max(0, t.Account.Balance)
			if t.Account.Paused("payer_pending", "insurance_added") || open && t.Account.Balance == 0 {
				d["insurance"] = "open"
			}
		case t.Stage != "closed" && t.Finished:
			d["insurance"] = "open"
		default:
			continue // closed, and the patient never owed anything
		}
		out = append(out, d)
	}
	return out
}

var (
	caseNumber = regexp.MustCompile(`\b\d{2}-\d{4,6}\b`)
	chapter    = regexp.MustCompile(`(?i)\bch(?:apter|\.)?\s*(7|11|12|13)\b`)
)

// Matters are the deaths and bankruptcies that billing knows of a person, each as estates
// takes it. What billing took back is left out.
func Matters(ts []*books.Trip) []J {
	var out []J
	have := map[string]bool{}
	for _, t := range ts {
		who := func(kind string) J {
			return J{"kind": kind, "patient_id": t.Person, "last_name": t.Last, "first_name": t.First}
		}
		if t.Dead && !have["death"] {
			have["death"] = true
			m := who("estate")
			m["estate"] = J{"died_on": t.Day, "proof": "other", "county": "", "state": cmp.Or(state(t.Home.State), "TX")}
			out = append(out, m)
		}
		if t.Account == nil {
			continue
		}
		for i := range t.Account.Pauses {
			p := &t.Account.Pauses[i]
			switch p.Reason {
			case "death":
				if !have["death"] && p.On() >= t.Day {
					have["death"] = true
					m := who("estate")
					m["estate"] = J{"died_on": p.On(), "proof": "other", "county": "", "state": cmp.Or(state(t.Home.State), "TX")}
					out = append(out, m)
				}
			case "bankruptcy":
				if k := "bankruptcy " + p.On(); !have[k] && !strings.Contains(p.Outcome, "dismiss") {
					have[k] = true
					n := 0
					if x := chapter.FindStringSubmatch(p.Detail); x != nil {
						fmt.Sscan(x[1], &n) //nolint:errcheck // the pattern holds a number
					}
					m := who("bankruptcy")
					m["bankruptcy"] = J{"chapter": n, "filed_on": p.On(), "learned_on": max(p.On(), p.OpenedOn), "case_number": caseNumber.FindString(p.Detail)}
					out = append(out, m)
				}
			}
		}
	}
	return out
}

// Member is the question to the part members: does a membership pay what this patient
// still owes? It is only asked about an open bill.
func Member(t *books.Trip) J {
	if t.Account == nil || t.Account.Status != "open" || t.Account.Balance <= 0 {
		return nil
	}
	payer, needed, decided := "none", "unknown", true
	for i, p := range t.Payers {
		if p.State == "open" {
			decided = false
		}
		if p.State == "paid" {
			needed = "yes" // no insurer pays a trip that was not needed
		}
		if i == 0 || p.Kind == "medicaid" {
			switch p.Kind {
			case "medicare", "medicaid":
				payer = p.Kind
			default:
				payer = "other"
			}
		}
	}
	not := min(t.NotCovered, t.Account.Balance)
	return J{"trip_id": t.ID, "claim_id": "", "patient_name": strings.TrimSuffix(t.Last+", "+t.First, ", "), "patient_dob": t.Birth, "trip_date": t.Day, "emergency": t.Emergency, "payer": payer, "insurance_decided": decided, "medically_necessary": needed,
		"deductible_cents": 0, "coinsurance_cents": t.Account.Balance - not, "copay_cents": 0, "not_covered_cents": not, "charge_cents": t.Account.Balance}
}

func add(d string, n int) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

func years(d string, n int) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return ""
	}
	return t.AddDate(n, 0, 0).Format(time.DateOnly)
}

// Said is what the parts said last about a trip.
type Said struct {
	Veterans *struct {
		Stage    string `json:"stage"`
		May      string `json:"may_bill"`
		Why      string `json:"why"`
		First    string `json:"first"`
		FirstWhy string `json:"first_why"`
	}
	Estates *struct {
		May      string `json:"may_bill"`
		Why      string `json:"why"`
		Paid     int64  `json:"paid_cents"`
		WriteOff int64  `json:"write_off_cents"`
	}
	Members *struct {
		Outcome string `json:"outcome"`
		Why     string `json:"why"`
		Waive   int64  `json:"waive_cents"`
	}
	Hospital *hospitalSaid
	// Told: estates knows of the death only because this hospital told of it over this trip.
	Told bool
}

// hospitalSaid is all that is kept of what a hospital said.
type hospitalSaid struct {
	Tied    bool   `json:"tied"`
	Name    string `json:"hospital_name"`
	LeftAt  string `json:"left_at"`
	Patient struct {
		DiedAt string `json:"died_at"`
	} `json:"patient"`
	Known     bool `json:"insurance_known"`
	Insurance []struct {
		PayerName string `json:"payer_name"`
		Kind      string `json:"kind"`
		MemberID  string `json:"member_id"`
	} `json:"insurance"`
}

// Found is one place where two parts do not agree, or one knows what the other needs.
type Found struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Text  string `json:"text"`
	Do    string `json:"do"`
	Cents int64  `json:"cents,omitempty"`
}

// Kinds are the things a person can find in the list, in the order of their weight.
var Kinds = map[string]string{
	"stop_bill":   "A bill should stop",
	"tell_death":  "Patient billing does not know of a death",
	"not_dead":    "The hospital took a death back",
	"write_off":   "A debt has ended",
	"membership":  "A membership pays the patient's share",
	"va_first":    "VA comes before the other insurance",
	"insurance":   "The hospital knows of another insurance",
	"tell_estate": "The bill has to go to the estate",
}

func dollars(c int64) string {
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("$%s.%02d", s, c%100)
}

func member(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		return -1
	}, s)
}

// on gives " on" and the day. A hospital may also say only that the patient died.
func on(at string) string {
	if len(at) < 10 {
		return ""
	}
	return " on " + at[:10]
}

// Look compares what billing does with what the parts say.
func Look(t *books.Trip, s *Said) []Found {
	var out []Found
	a := t.Account
	billing := a != nil && a.Status == "open" && a.Balance > 0 && !a.Paused()
	if v := s.Veterans; v != nil {
		if billing && v.May != "yes" && v.Stage != "find" { // while nobody asked about service, veterans keeps that on its own list
			out = append(out, Found{"stop_bill", Kinds["stop_bill"], "The patient is being billed " + dollars(a.Balance) + ", but: " + v.Why, "Pause the bill in patient billing, and look at the trip under Veterans.", a.Balance})
		}
		if v.First == "va" && slices.ContainsFunc(t.Payers, func(p books.Payer) bool { return p.Kind != "va" && p.State == "open" }) {
			out = append(out, Found{"va_first", Kinds["va_first"], v.FirstWhy, "Put VA first in the claim, with this reason, before the other insurance pays.", 0})
		}
	}
	if e := s.Estates; e != nil && a != nil {
		// Money the estate sent and a write-off have to reach the patient's bill.
		switch {
		case e.May == "never" && e.WriteOff > 0 && a.Balance > 0 && (a.Status == "open" || a.Status == "collections"):
			out = append(out, Found{"write_off", Kinds["write_off"], strings.TrimSuffix(e.Why, ".") + ". " + dollars(e.WriteOff) + " will never be paid.", "Have the write-off approved in patient billing.", e.WriteOff})
		case e.May == "estate" && a.BillTo != "estate" && a.Balance > 0 && a.Status == "open":
			out = append(out, Found{"tell_estate", Kinds["tell_estate"], e.Why, "Name the representative in patient billing. The letters then go there, by mail only.", a.Balance})
		case billing && e.May != "yes" && a.BillTo != "estate":
			out = append(out, Found{"stop_bill", Kinds["stop_bill"], "The patient is being billed " + dollars(a.Balance) + ", but: " + e.Why, "Tell patient billing of the death or the bankruptcy today.", a.Balance})
		}
	}
	if h := s.Hospital; h != nil && s.Told && h.Patient.DiedAt == "" && s.Estates != nil && s.Estates.May != "yes" {
		out = append(out, Found{"not_dead", Kinds["not_dead"], h.Name + " had told that the patient died, and does not say so any more.", "Call the hospital. If the patient lives, close the matter under Deaths and bankruptcies as a mistake, and tell patient billing.", 0})
	}
	if m := s.Members; m != nil && billing && m.Outcome == "waive" && m.Waive > 0 {
		out = append(out, Found{"membership", Kinds["membership"], m.Why, "Take " + dollars(min(m.Waive, a.Balance)) + " off the bill under the membership.", min(m.Waive, a.Balance)})
	}
	if h := s.Hospital; h != nil && h.Tied {
		if h.Patient.DiedAt != "" && a != nil && a.Status == "open" && !a.Paused("death") && a.BillTo != "estate" {
			out = append(out, Found{"tell_death", Kinds["tell_death"], h.Name + " says that the patient died" + on(h.Patient.DiedAt) + ".", "Tell patient billing today, so that no letter goes to the family.", a.Balance})
		}
		if h.Known && t.Stage != "closed" {
			var news []string
			for _, i := range h.Insurance {
				if i.Kind == "self_pay" || i.MemberID == "" {
					continue
				}
				known := slices.ContainsFunc(t.Payers, func(p books.Payer) bool {
					return p.MemberID != "" && member(p.MemberID) == member(i.MemberID) || p.MemberID == "" && p.Kind == i.Kind && p.Kind != "plan"
				})
				if !known {
					news = append(news, cmp.Or(i.PayerName, i.Kind)+", member number "+i.MemberID)
				}
			}
			if len(news) > 0 {
				out = append(out, Found{"insurance", Kinds["insurance"], h.Name + " has on file: " + strings.Join(news, "; ") + ". Billing does not.", "Answer billing's question about insurance with it, or add it to the patient.", 0})
			}
		}
	}
	// Telling of the death stops the bill too, so that is one thing to do.
	if slices.ContainsFunc(out, func(f Found) bool { return f.Kind == "tell_death" }) {
		out = slices.DeleteFunc(out, func(f Found) bool { return f.Kind == "stop_bill" && s.Estates != nil && s.Estates.May != "yes" })
	}
	// One line for each kind: the first is the one with the better reason.
	var once []Found
	for _, f := range out {
		if !slices.ContainsFunc(once, func(x Found) bool { return x.Kind == f.Kind }) {
			once = append(once, f)
		}
	}
	return once
}
