package door

import "slices"

// What a person can be allowed to do. A part's routes each need one of these.
const (
	TripsLook     = "trips.look"     // read a trip, its chart, claim and money
	TripsWork     = "trips.work"     // answer questions, leave notes
	BillsLook     = "bills.look"     // read a patient's bill
	BillsWork     = "bills.work"     // act on a patient's bill
	MailLook      = "mail.look"      // read incoming papers
	MailWork      = "mail.work"      // decide on incoming papers
	DispatchLook  = "dispatch.look"  // read the trip board
	DispatchWork  = "dispatch.work"  // book, assign, cancel
	DispatchStep  = "dispatch.step"  // say how your own trip is going
	PeopleManage  = "people.manage"  // add and remove people
	LogLook       = "log.look"       // read who looked at what, and the alerts
	SystemLook    = "system.look"    // see whether the parts are running
	EmergencyOpen = "emergency.open" // open an agency that is not theirs, with a reason
)

// Role is a job.
type Role struct {
	Role string   `json:"role"`
	Name string   `json:"name"`
	Text string   `json:"text"`
	May  []string `json:"may"`
}

// Roles lists every job. Nobody has more than their jobs give them.
var Roles = []Role{
	{"owner", "Billing company owner", "Everything, at every agency.", []string{TripsLook, TripsWork, BillsLook, BillsWork, MailLook, MailWork, DispatchLook, DispatchWork, PeopleManage, LogLook, SystemLook}},
	{"biller", "Biller", "Works claims, papers and bills.", []string{TripsLook, TripsWork, BillsLook, BillsWork, MailLook, MailWork, EmergencyOpen}},
	{"agency_manager", "Agency manager", "Reads everything at their agency, and adds its dispatchers and crews.", []string{TripsLook, BillsLook, DispatchLook, PeopleManage, LogLook, EmergencyOpen}},
	{"dispatcher", "Dispatcher", "Runs the trip board.", []string{DispatchLook, DispatchWork, EmergencyOpen}},
	{"crew", "Crew", "Reports steps on their own trips.", []string{DispatchStep}},
	{"auditor", "Auditor", "Reads everything, changes nothing.", []string{TripsLook, BillsLook, MailLook, DispatchLook, LogLook}},
}

// inEmergency is what emergency access opens: reading, never changing.
var inEmergency = []string{TripsLook, BillsLook, DispatchLook}

func role(id string) *Role {
	for i := range Roles {
		if Roles[i].Role == id {
			return &Roles[i]
		}
	}
	return nil
}

// Everywhere is the agency_id that means every agency.
const Everywhere = "*"

// Grant is one job at one agency.
type Grant struct {
	Role     string `json:"role"`
	AgencyID string `json:"agency_id"`
}

// Emergency is a short time in which someone may read an agency that is not theirs.
type Emergency struct {
	EmergencyID string `json:"emergency_id"`
	AgencyID    string `json:"agency_id"`
	EndsAt      string `json:"ends_at"`
}

// Who is a signed-in person.
type Who struct {
	UserID      string      `json:"user_id"`
	Name        string      `json:"name"`
	Email       string      `json:"email"`
	SessionID   string      `json:"session_id"`
	Address     string      `json:"-"`
	Fresh       bool        `json:"fresh"` // typed a code in the last few minutes
	Grants      []Grant     `json:"grants"`
	Emergencies []Emergency `json:"emergencies"`
}

// Can says whether their own jobs let them do something at an agency.
func (w *Who) Can(what, agencyID string) bool {
	if w == nil || agencyID == "" {
		return false
	}
	return slices.ContainsFunc(w.Grants, func(g Grant) bool {
		r := role(g.Role)
		return r != nil && slices.Contains(r.May, what) && (g.AgencyID == Everywhere || g.AgencyID == agencyID)
	})
}

// Allowed is Can, or emergency access. It says which emergency let them in.
func (w *Who) Allowed(what, agencyID string) (ok bool, emergency string) {
	if w.Can(what, agencyID) {
		return true, ""
	}
	if w != nil && slices.Contains(inEmergency, what) {
		for _, e := range w.Emergencies {
			if e.AgencyID == agencyID {
				return true, e.EmergencyID
			}
		}
	}
	return false, ""
}

// Anywhere says whether they may do something at one agency at least.
func (w *Who) Anywhere(what string) bool {
	ids, all := w.Agencies(what)
	return all || len(ids) > 0
}

// Agencies lists where they may do something, emergencies included.
func (w *Who) Agencies(what string) (ids []string, all bool) {
	if w == nil {
		return nil, false
	}
	for _, g := range w.Grants {
		if r := role(g.Role); r != nil && slices.Contains(r.May, what) {
			if g.AgencyID == Everywhere {
				return nil, true
			}
			ids = append(ids, g.AgencyID)
		}
	}
	if slices.Contains(inEmergency, what) {
		for _, e := range w.Emergencies {
			ids = append(ids, e.AgencyID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), false
}

// May is everything they may do, agency by agency, for a pass.
func (w *Who) May() map[string][]string {
	out := map[string][]string{}
	add := func(agency string, may []string) {
		for _, m := range may {
			if !slices.Contains(out[agency], m) {
				out[agency] = append(out[agency], m)
			}
		}
	}
	for _, g := range w.Grants {
		if r := role(g.Role); r != nil {
			add(g.AgencyID, r.May)
		}
	}
	for _, e := range w.Emergencies {
		add(e.AgencyID, inEmergency)
	}
	for _, m := range out {
		slices.Sort(m)
	}
	return out
}

// mayGive says whether someone may hand out, change or take away a job. A manager
// may only deal with the dispatchers and crews of their own agency.
func (w *Who) mayGive(g Grant) bool {
	for _, own := range w.Grants {
		if own.Role == "owner" && own.AgencyID == Everywhere {
			return true
		}
		if own.Role == "agency_manager" && own.AgencyID == g.AgencyID && g.AgencyID != Everywhere && (g.Role == "dispatcher" || g.Role == "crew") {
			return true
		}
	}
	return false
}
