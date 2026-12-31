package series

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	freeRides  = 6  // three round trips
	mostRides  = 80 // in one request
	period     = 60 // days in one request
	certDays   = 60
	reviewDays = 7
	mailDays   = 3  // for getting it there and back; our own margin
	askDays    = 14 // before a physician's signature runs out; our own margin
	pause      = 30 // days without a ride after which a person has to look
)

var (
	number   = regexp.MustCompile(`^[A-Z0-9]{14}$`)
	npi      = regexp.MustCompile(`^\d{10}$`)
	codes    = []string{"A0426", "A0428"}
	statuses = []string{"done", "planned", "cancelled"}
	answers  = []string{"", "affirmed", "non_affirmed", "rejected", "cancelled"}
)

func isDay(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Year() >= 2000 && t.Year() < 2100
}

func plus(s string, n int) string {
	t, _ := time.Parse(time.DateOnly, s)
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

func between(a, b string) int {
	x, _ := time.Parse(time.DateOnly, a)
	y, _ := time.Parse(time.DateOnly, b)
	return int(y.Sub(x).Hours() / 24)
}

// Validate names what makes a case impossible to judge. A fact that is only
// missing for the request is not an error: the draft lists it.
func (c *Case) Validate(asOf string) error {
	var bad []error
	say := func(f string, a ...any) { bad = append(bad, fmt.Errorf(f, a...)) }
	if !isDay(asOf) {
		return errors.New("as_of must be a date like 2026-12-30")
	}
	if c.Agency.AgencyID == "" || c.Patient.PatientID == "" {
		say("agency_id and patient_id must be filled in")
	}
	seen := map[string]bool{}
	once := func(kind, id string) {
		if id == "" || seen[kind+id] {
			say("%s %q: the ID is empty or used twice", kind, id)
		}
		seen[kind+id] = true
	}
	for _, r := range c.Rides {
		once("ride", r.TripID)
		if !isDay(r.ServiceDate) {
			say("ride %s: service_date must be a date", r.TripID)
		}
		if r.From == "" || r.To == "" {
			say("ride %s: from or to is empty", r.TripID)
		}
		if !slices.Contains(statuses, r.Status) {
			say("ride %s: status must be done, planned or cancelled", r.TripID)
		}
		if r.Status == "done" && r.ServiceDate > asOf {
			say("ride %s: done, and still to come", r.TripID)
		}
	}
	for _, x := range c.Certifications {
		once("certification", x.DocumentID)
		if !isDay(x.SignedDate) {
			say("certification %s: signed_date must be a date", x.DocumentID)
		}
	}
	for _, x := range c.Records {
		once("record", x.DocumentID)
		if !isDay(x.Date) {
			say("record %s: date must be a date", x.DocumentID)
		}
	}
	for _, q := range c.Requests {
		once("request", q.RequestID)
		if !slices.Contains(codes, q.HCPCS) {
			say("request %s: hcpcs must be A0426 or A0428", q.RequestID)
		}
		if !isDay(q.StartDate) || !isDay(q.SentDate) {
			say("request %s: start_date and sent_date must be dates", q.RequestID)
		}
		if !slices.Contains(answers, q.Decision) {
			say("request %s: decision must be empty, affirmed, non_affirmed, rejected or cancelled", q.RequestID)
		}
		if q.Decision == "affirmed" {
			if !isDay(q.From) || !isDay(q.To) || q.To < q.From || q.RidesGiven < 1 || q.RidesGiven > 240 {
				say("request %s: an approval needs approved_from, approved_to and rides_approved, as the letter says", q.RequestID)
			}
		}
		if (q.Decision == "affirmed" || q.Decision == "non_affirmed") && !number.MatchString(q.Number) {
			say("request %s: the unique tracking number has 14 letters and digits", q.RequestID)
		}
	}
	slices.SortFunc(bad, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return errors.Join(bad...)
}

type run struct {
	*Case
	asOf  string
	out   *Result
	rides []Ride // the ones Medicare's rule is about, in order
}

// Look works out everything for one patient as things stand on the day asOf.
func Look(c Case, asOf string) (*Result, error) {
	if err := c.Validate(asOf); err != nil {
		return nil, err
	}
	r := &run{Case: &c, asOf: asOf, out: &Result{AgencyID: c.Agency.AgencyID, PatientID: c.Patient.PatientID, AsOf: asOf, Rides: []RideOut{}, Approvals: []Approval{}, Work: []Work{}}}
	if c.Patient.MedicareAdvantage {
		r.out.Why = "The patient has a Medicare Advantage plan. The plan has its own rules for approval; coverage can ask it."
		return r.out, nil
	}
	for _, x := range c.Rides {
		if x.Status != "cancelled" && x.Scheduled && slices.Contains(codes, x.HCPCS) {
			r.rides = append(r.rides, x)
		}
	}
	slices.SortStableFunc(r.rides, func(a, b Ride) int {
		return cmp.Or(cmp.Compare(a.ServiceDate, b.ServiceDate), cmp.Compare(a.PickupTime, b.PickupTime), cmp.Compare(a.TripID, b.TripID))
	})
	since, why := repeating(r.rides)
	r.out.Repeating, r.out.Since, r.out.Why = since != "", since, why
	if since == "" {
		return r.out, nil
	}
	if c.Agency.InstitutionBased || c.Agency.FraudReview {
		r.without()
		return r.out, nil
	}
	r.bill()
	r.certify()
	r.request()
	slices.SortStableFunc(r.out.Work, func(a, b Work) int { return cmp.Compare(a.DueDate, b.DueDate) })
	return r.out, nil
}

// roundTrips gives the date of every round trip: there and back on one day.
func roundTrips(rides []Ride) (days []string) {
	open := map[string]int{}
	for _, x := range rides {
		back := x.ServiceDate + "\x1f" + x.To + "\x1f" + x.From
		if open[back] > 0 {
			open[back]--
			days = append(days, x.ServiceDate)
		} else {
			open[x.ServiceDate+"\x1f"+x.From+"\x1f"+x.To]++
		}
	}
	return days
}

// repeating applies Medicare's rule: three round trips in ten days, or one a week
// for three weeks. It gives the day of the first ride that belongs to it.
func repeating(rides []Ride) (since, why string) {
	days := roundTrips(rides)
	best := func(from, say string) {
		if since == "" || from < since {
			since, why = from, say
		}
	}
	for i, d := range days {
		if i+2 < len(days) && between(d, days[i+2]) < 10 {
			best(d, "Three round trips within ten days, from "+d+".")
		}
		weeks := map[int]bool{}
		for _, x := range days[i:] {
			if n := between(d, x); n < 21 {
				weeks[n/7] = true
			}
		}
		if len(weeks) == 3 {
			best(d, "A round trip in each of three weeks, from "+d+".")
		}
	}
	if since == "" {
		why = "Fewer than three round trips in ten days, and not one a week for three weeks."
	}
	return since, why
}

func (r *run) work(what, about, due, say string) {
	r.out.Work = append(r.out.Work, Work{what, about, due, due < r.asOf, say})
}

// without is for agencies Medicare leaves out of prior authorization.
func (r *run) without() {
	why := "The agency belongs to a hospital or other institution, which this program leaves out."
	if r.Agency.FraudReview {
		why = "Medicare does not take these requests from an agency under fraud review. Send the claim as usual, without a number."
	}
	n := 0
	for _, x := range r.rides {
		if x.ServiceDate < r.out.Since {
			r.single(x)
			continue
		}
		if !x.OtherSupplier {
			r.out.Rides = append(r.out.Rides, RideOut{TripID: x.TripID, ServiceDate: x.ServiceDate, Billing: "no_number", Before: n, Certification: r.cert(x.ServiceDate), Say: why})
		}
		n++
	}
}

// single is a ride from before the rides began to repeat.
func (r *run) single(x Ride) {
	if !x.OtherSupplier {
		r.out.Rides = append(r.out.Rides, RideOut{TripID: x.TripID, ServiceDate: x.ServiceDate, Billing: "not_repeating", Certification: r.cert(x.ServiceDate), Say: "From before the rides began to repeat. The usual rules count."})
	}
}

// cert finds the certification that covers a day: signed by the attending
// physician, on that day or up to 60 days before.
func (r *run) cert(on string) string {
	best := ""
	signed := ""
	for _, x := range r.Certifications {
		if x.SignerRole == "attending_physician" && x.SignedDate <= on && between(x.SignedDate, on) <= certDays && x.SignedDate >= signed {
			best, signed = x.DocumentID, x.SignedDate
		}
	}
	return best
}

// bill decides ride by ride: free, under which approval, or held, and why.
func (r *run) bill() {
	list := []*Approval{}
	code := map[*Approval]string{}
	for _, q := range r.Requests {
		if q.Decision == "affirmed" {
			a := &Approval{Number: q.Number, From: q.From, To: q.To, Given: q.RidesGiven}
			list = append(list, a)
			code[a] = q.HCPCS
		}
	}
	// The one that runs out first is used up first.
	slices.SortStableFunc(list, func(a, b *Approval) int {
		return cmp.Or(cmp.Compare(a.To, b.To), cmp.Compare(a.From, b.From))
	})
	last, n := "", -1
	for _, x := range r.rides {
		if x.ServiceDate < r.out.Since {
			r.single(x)
			continue
		}
		n++
		o := RideOut{TripID: x.TripID, ServiceDate: x.ServiceDate, Before: n, Certification: r.cert(x.ServiceDate)}
		gap := last != "" && between(last, x.ServiceDate) > pause
		last = x.ServiceDate
		if x.OtherSupplier {
			continue // it counts toward the first three round trips, and that is all
		}
		var use *Approval
		full := false
		for _, a := range list {
			if code[a] != x.HCPCS || x.ServiceDate < a.From || x.ServiceDate > a.To {
				continue
			}
			if a.Used+a.Booked < a.Given {
				use = a
				break
			}
			full = true
		}
		switch {
		case n < freeRides:
			o.Billing, o.Say = "free", fmt.Sprintf("One-way ride %d of the first six, which need no approval.", n+1)
		case use != nil:
			o.Billing, o.Number, o.Say = "approved", use.Number, "This number goes on the claim, for the ride and not for the miles."
			if x.Status == "done" {
				use.Used++
			} else {
				use.Booked++
			}
		default:
			o.Billing, o.Say = r.held(x, full)
		}
		if gap {
			o.Say += fmt.Sprintf(" No ride for more than %d days before it: a person should check that this is still the same course of treatment.", pause)
		}
		if o.Certification == "" {
			if x.Status == "done" {
				o.Billing = "no_certification"
				o.Say = "No statement of the attending physician covers this day. It had to be signed before the ride, so it cannot be made up now. Have compliance look at it before anything is billed."
				if use != nil && n >= freeRides { // give the ride back to the approval
					use.Used--
					o.Number = ""
				}
			} else {
				o.Say += " The physician's statement is still missing for this day."
			}
		}
		r.out.Rides = append(r.out.Rides, o)
	}
	for _, a := range list {
		a.Left = a.Given - a.Used - a.Booked
		r.out.Approvals = append(r.out.Approvals, *a)
	}
}

// held says why a ride may not be billed yet.
func (r *run) held(x Ride, full bool) (billing, say string) {
	for _, q := range r.Requests {
		if q.Decision == "" && q.HCPCS == x.HCPCS && q.StartDate <= x.ServiceDate && between(q.StartDate, x.ServiceDate) < period {
			return "wait", "Medicare has not decided on the request of " + q.SentDate + ". Hold the claim: a yes can reach back to this ride."
		}
	}
	if full {
		return "wait", "The approval for this day is used up. Ask for more rides, and hold the claim."
	}
	for _, q := range slices.Backward(r.Requests) {
		if q.Decision == "non_affirmed" && q.HCPCS == x.HCPCS && q.StartDate <= x.ServiceDate && between(q.StartDate, x.ServiceDate) < period {
			return "wait", "Medicare said no on " + q.DecidedOn + ". Send the request again with what was missing. Billing with the number of a no brings a denial, which is only of use for an appeal or a second payer."
		}
	}
	return "wait", "No approval covers this day. Ask for one, and hold the claim. Without a number Medicare reads the records before it pays."
}

// certify finds the first planned ride no physician's statement covers.
func (r *run) certify() {
	newest := ""
	for _, x := range r.Certifications {
		if x.SignerRole == "attending_physician" {
			newest = max(newest, x.SignedDate)
		}
	}
	for _, x := range r.rides {
		if x.Status != "planned" || x.OtherSupplier || r.cert(x.ServiceDate) != "" {
			continue
		}
		due := plus(x.ServiceDate, -askDays)
		say := "Get the attending physician's statement, signed before the ride of " + x.ServiceDate + "."
		if newest != "" {
			say += " The last one was signed on " + newest + " and is good for 60 days."
		}
		r.work("certification", x.TripID, due, say)
		return
	}
}

// request works out the next request, and chases the ones that are out.
func (r *run) request() {
	var waiting bool
	for _, q := range r.Requests {
		if q.Decision == "" {
			waiting = true
			r.work("chase_decision", q.RequestID, plus(q.SentDate, reviewDays+1), "Medicare decides within seven days of getting the request. Ask when there is still no letter.")
		}
	}
	if !slices.ContainsFunc(r.rides, func(x Ride) bool { return x.Status == "planned" && !x.OtherSupplier && x.ServiceDate >= r.asOf }) {
		for _, a := range r.out.Approvals {
			if a.To >= r.asOf && a.Left > 0 {
				r.work("cancel_approval", a.Number, r.asOf, fmt.Sprintf("No more rides are planned, and %d are left until %s. If the patient now rides with someone else, ask Medicare to cancel it. The next company gets no approval before that.", a.Left, a.To))
			}
		}
	}
	// The first ride that has to wait and that no open request takes in.
	var first *Ride
	for i, o := range r.out.Rides {
		if o.Billing != "wait" {
			continue
		}
		x := r.ride(r.out.Rides[i].TripID)
		if !slices.ContainsFunc(r.Requests, func(q Request) bool {
			return q.Decision == "" && q.HCPCS == x.HCPCS && q.StartDate <= x.ServiceDate && between(q.StartDate, x.ServiceDate) < period
		}) {
			first = x
			break
		}
	}
	if first == nil {
		return
	}
	d := &Draft{Kind: "initial", HCPCS: first.HCPCS, StartDate: first.ServiceDate, EndDate: plus(first.ServiceDate, period-1), Agency: r.Agency, Patient: r.Patient, Route: []string{}, Attach: []string{}, Missing: []string{}, Notes: []string{}}
	r.out.NewRequest = d
	for _, q := range slices.Backward(r.Requests) {
		if q.HCPCS != d.HCPCS || q.StartDate > d.StartDate || between(q.StartDate, d.StartDate) >= period {
			continue
		}
		if q.Decision == "non_affirmed" {
			d.Kind, d.PriorNumber = "resubmission", q.Number
			d.Notes = append(d.Notes, "Medicare said no before: "+cmp.Or(q.Reason, "the reason is not recorded; it is in the letter")+". Send everything again, with what was missing.")
		} else if q.Decision == "rejected" {
			d.Notes = append(d.Notes, "The last request was sent back unread: "+cmp.Or(q.Reason, "the reason is not recorded; it is in the letter")+". This one is an initial request again.")
		}
		if q.Decision == "non_affirmed" || q.Decision == "rejected" {
			break
		}
	}
	for _, o := range r.out.Rides {
		x := r.ride(o.TripID)
		if o.Billing != "wait" || x.HCPCS != d.HCPCS || x.ServiceDate > d.EndDate {
			continue
		}
		if d.Rides == mostRides {
			d.Notes = append(d.Notes, "More than 80 one-way rides are planned in these 60 days. Medicare takes 80 in one request; the rest needs another.")
			break
		}
		d.Rides++
		if way := x.From + " to " + x.To; !slices.Contains(d.Route, way) {
			d.Route = append(d.Route, way)
		}
	}
	yes := 0
	for _, q := range r.Requests {
		if q.Decision != "affirmed" {
			continue
		}
		yes++
		if q.From <= d.EndDate && q.To >= d.StartDate {
			d.Notes = append(d.Notes, fmt.Sprintf("Approval %s runs until %s. Medicare sends back a request whose dates overlap it. Call first and ask how to add rides.", q.Number, q.To))
		}
	}
	if r.Patient.Chronic && yes >= 2 {
		d.Notes = append(d.Notes, "The condition is chronic and was approved twice. Medicare may approve 180 days and up to 240 rides this time, if the records show it has not improved. Still ask for at most 80.")
	}
	if waiting {
		d.Notes = append(d.Notes, "Another request is still open. Its dates and these must not overlap.")
	}
	if slices.ContainsFunc(r.rides, func(x Ride) bool { return x.OtherSupplier && between(x.ServiceDate, d.StartDate) < period }) {
		d.Notes = append(d.Notes, "Another ambulance company has driven this patient too. Only one company can hold an approval at a time. If it has one, it must ask Medicare to cancel it.")
	}
	r.fill(d)
	due := plus(d.StartDate, -reviewDays-mailDays)
	say := fmt.Sprintf("Send the request for %d one-way rides from %s.", d.Rides, d.StartDate)
	if !d.Ready {
		say += " Still missing: " + strings.Join(d.Missing, "; ") + "."
	}
	r.work("send_request", first.TripID, due, say)
}

func (r *run) ride(id string) *Ride {
	for i := range r.rides {
		if r.rides[i].TripID == id {
			return &r.rides[i]
		}
	}
	return nil
}

// fill adds what the guide asks for and lists what is not there.
func (r *run) fill(d *Draft) {
	need := func(v, what string) {
		if strings.TrimSpace(v) == "" {
			d.Missing = append(d.Missing, what)
		}
	}
	need(r.Patient.LastName, "the patient's last name")
	need(r.Patient.FirstName, "the patient's first name")
	need(r.Patient.MedicareNumber, "the Medicare number")
	need(r.Patient.BirthDate, "the birth date")
	need(r.Agency.Name, "the agency's name")
	need(r.Agency.Address, "the agency's address")
	need(r.Agency.ContactName, "a contact person")
	need(r.Agency.ContactPhone, "the contact's phone number")
	if !npi.MatchString(r.Agency.NPI) {
		d.Missing = append(d.Missing, "the agency's NPI")
	}
	var ok bool
	if d.SendTo, ok = officeFor(r.Agency.GaragedState, r.Patient.Railroad); !ok {
		d.Missing = append(d.Missing, "the state where the ambulance is garaged")
	}
	if id := r.cert(d.StartDate); id == "" {
		d.Missing = append(d.Missing, "the attending physician's statement, signed no more than 60 days before "+d.StartDate)
	} else {
		for _, x := range r.Certifications {
			if x.DocumentID != id {
				continue
			}
			d.Physician, d.NPI, d.Address = x.SignerName, x.SignerNPI, x.SignerAddress
			need(x.SignerName, "the physician's name")
			need(x.Credentials, "the physician's credentials on the statement")
			need(x.SignerAddress, "the physician's address")
			if !npi.MatchString(x.SignerNPI) {
				d.Missing = append(d.Missing, "the physician's NPI")
			}
			// Medicare's list of common reasons for a no says "less than 60 days".
			if between(x.SignedDate, d.StartDate) == certDays {
				d.Notes = append(d.Notes, "The statement is exactly 60 days old on the first day. A newer one is safer.")
			}
			if left := plus(x.SignedDate, certDays); left < d.EndDate {
				d.Notes = append(d.Notes, "The statement is good for rides until "+left+". A new one is needed after that, also within an approval.")
			}
		}
		d.Attach = append(d.Attach, id)
	}
	n := 0
	for _, x := range r.Records {
		if x.FromClinician && x.Date <= r.asOf {
			d.Attach = append(d.Attach, x.DocumentID)
			n++
		}
	}
	if n == 0 {
		d.Missing = append(d.Missing, "medical records from the patient's own doctor, nurse or facility that say what the condition is and why no other vehicle is safe")
	}
	d.Ready = len(d.Missing) == 0
}
