package room

import (
	"path/filepath"
	"strings"
	"time"

	"loadedmile/mailroom/internal/match"
	"loadedmile/mailroom/internal/read"
	"loadedmile/mailroom/internal/reply"
)

const (
	enough = 0.55 // text read with less than this is not taken on its own
	// Two readings by one program can make the same slip. When nothing but the
	// second reading backs a fact, both must have been clear.
	enoughTwice = 0.9
)

// KindNames is what each kind is called on screen.
var KindNames = map[string]string{
	read.PCS: "PCS form", read.Auth: "Authorization", read.Face: "Hospital face sheet", read.Statement: "Payment statement", read.Denial: "Denial letter",
	read.Records: "Records request", read.Card: "Insurance card", read.Check: "Check", read.Legal: "Legal letter", read.Form: "Patient signature form", read.Other: "Other",
}

var factNames = map[string]string{
	"patient_name": "the patient's name", "patient_dob": "the date of birth", "service_date": "the date of service", "auth_number": "the authorization number",
	"valid_from": "the first approved date", "valid_to": "the last approved date", "payment_number": "the check or payment number", "total_paid_cents": "the total paid",
	"amount_cents": "the amount", "amount_in_words_cents": "the amount in words", "member_id": "the member number", "payer_name": "the payer", "letter_date": "the letter date",
	"signature_date": "the date beside the signature", "claim_id": "the claim number", "service_code": "the service code", "denied_cents": "the denied amount", "denial_code": "the denial code",
	"facility_name": "the hospital", "admit_date": "the admission date", "medical_record_number": "the medical record number", "group_number": "the group number", "check_date": "the check date",
	"payment_date": "the payment date", "reference_number": "the reference number", "payer_claim_number": "the payer's claim number", "trip_id": "the trip number", "requester_name": "who is asking",
	"signer_name": "the signer's name", "origin": "the pickup place", "destination": "the destination", "decision": "the decision",
	"signer_relationship": "how the signer is related to the patient", "why_patient_could_not_sign": "why the patient could not sign",
}

func called(name string) string {
	if s := factNames[name]; s != "" {
		return s
	}
	return strings.ReplaceAll(name, "_", " ")
}

// need lists what must be on the paper before it can go on by itself.
var need = map[string][]string{
	read.PCS:       {"patient_name", "service_date"},
	read.Auth:      {"patient_name", "auth_number", "valid_from", "valid_to"},
	read.Face:      {"patient_name", "patient_dob"},
	read.Statement: {"payer_name", "payment_number", "total_paid_cents"},
	read.Denial:    {"payer_name"},
	read.Records:   {"requester_name", "patient_name"},
	read.Card:      {"patient_name", "member_id", "payer_name"},
	read.Check:     {"payer_name", "payment_number", "amount_cents", "amount_in_words_cents"},
	read.Form:      {"patient_name", "service_date"},
}

func str(s *read.Sheet, name string) string {
	if f := s.Get(name); f != nil {
		return f.Str()
	}
	return ""
}

func (r *Room) clues(d *Document, s *read.Sheet, agency string) match.Clues {
	c := match.Clues{ClaimID: str(s, "claim_id"), PayerClaim: str(s, "payer_claim_number"), TripID: str(s, "trip_id"), Member: str(s, "member_id"), Auth: str(s, "auth_number"),
		Name: str(s, "patient_name"), DOB: str(s, "patient_dob"), Service: str(s, "service_date"), Origin: str(s, "origin"), Dest: str(s, "destination"), AgencyID: agency, Payer: str(s, "payer_name")}
	c.Card = s.Kind == read.Card
	if s.Kind == read.Auth {
		c.From, c.To = str(s, "valid_from"), str(s, "valid_to")
	}
	if s.Kind == read.Face {
		c.Service, c.Dest = str(s, "admit_date"), str(s, "facility_name")
	}
	var t strings.Builder
	for _, p := range s.Pages {
		t.WriteString(p.Text)
	}
	c.NamedAgency = r.Book().Named(t.String())
	return c
}

// swap takes the second reading of a fact when only that one fits the trip.
func swap(s *read.Sheet, t *match.Trip) bool {
	did := false
	for name, want := range map[string]string{"patient_dob": t.Patient.DOB, "service_date": t.ServiceDate} {
		if f := s.Get(name); f != nil && f.Again == "different" && f.Str() != want && f.Other == any(want) {
			f.Value, f.Other = want, f.Value
			did = true
		}
	}
	if f := s.Get("patient_name"); f != nil && f.Again == "different" {
		if o, _ := f.Other.(string); match.SameName(o, t.Patient.Name) > match.SameName(f.Str(), t.Patient.Name) {
			f.Value, f.Other = f.Other, f.Value
			did = true
		}
	}
	return did
}

// unlabelled takes a date of service or birth printed without a label the
// reader knows, when it is the only date on the paper that fits the patient.
func (r *Room) unlabelled(s *read.Sheet, c match.Clues, res match.Result) bool {
	if c.Name == "" {
		return false
	}
	did := false
	born, rode := map[string]bool{}, map[string]bool{}
	book := r.Book()
	for i := range book.Trips {
		t := &book.Trips[i]
		if match.SameName(c.Name, t.Patient.Name) == match.Same && (c.NamedAgency == "" || c.NamedAgency == t.AgencyID) {
			born[t.Patient.DOB] = true
			rode[t.ServiceDate] = true
		}
	}
	name := "service_date"
	if s.Kind == read.Face {
		name = "admit_date"
	}
	for field, fits := range map[string]map[string]bool{"patient_dob": born, name: rode} {
		if s.Get(field) != nil {
			continue
		}
		var hit *read.Fact
		many := false
		for _, f := range s.Dates() {
			if !fits[f.Str()] {
				continue
			}
			if hit != nil && hit.Str() != f.Str() {
				many = true
			}
			if hit == nil {
				hit = f
			}
		}
		if hit != nil && !many {
			hit.Name = field
			hit.Again = "same" // the trip list is the second witness
			s.Put(hit)
			did = true
		}
	}
	return did
}

func has(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (r *Room) settle(d *Document, s *read.Sheet) error {
	d.Kind = s.Kind
	d.KindConfidence = round(min(1, s.Top/12) * min(1, 0.4+(s.Top-s.Next)/max(1, s.Top)))
	pageNo := map[*read.Page]int{}
	for i, p := range s.Pages {
		pageNo[p] = i + 1
	}
	at := func(f *read.Fact) *Box {
		if f == nil {
			return nil
		}
		return place(f.Page, pageNo[f.Page], f.Box)
	}

	// Who is it about?
	agency := d.mailbox
	c := r.clues(d, s, agency)
	res := r.Book().Find(c)
	if s.Kind != read.Statement && s.Kind != read.Card && r.unlabelled(s, c, res) {
		c = r.clues(d, s, agency)
		res = r.Book().Find(c)
	}
	if res.Trip != nil && len(res.Differs) > 0 && swap(s, res.Trip) {
		c = r.clues(d, s, agency)
		res = r.Book().Find(c)
	}
	if s.Kind == read.Statement {
		r.lines(d, s, c, at)
	} else {
		d.Match.Status, d.Match.Agreed, d.Match.Differs = res.Status, append([]string{}, res.Agreed...), append([]string{}, res.Differs...)
		if t := res.Trip; t != nil && (res.Status == "trip" || res.Status == "patient") {
			d.Match.AgencyID, d.Match.Patient = t.AgencyID, &match.Patient{Name: t.Patient.Name, DOB: t.Patient.DOB}
			if res.Status == "trip" {
				d.Match.TripID, d.Match.ClaimID = t.TripID, t.ClaimID
				d.Match.TripIDs = []string{t.TripID}
			}
			for _, u := range res.Trips {
				if !has(d.Match.TripIDs, u.TripID) {
					d.Match.TripIDs = append(d.Match.TripIDs, u.TripID)
				}
			}
		}
	}

	// Write the facts, noting how each was checked.
	sure := map[string]bool{}
	for _, name := range s.Order {
		f := s.Get(name)
		if f == nil {
			continue
		}
		o := Fact{Name: name, Type: f.Type, Value: f.Value, AsRead: f.AsRead, Confidence: round(f.Conf), Checked: "read_once", Box: at(f)}
		if f.Type == "signer" {
			o.Type = "name"
		} else if f.Type == "relation" {
			o.Type = "text"
		}
		switch f.Again {
		case "same":
			o.Checked = "read_twice"
		case "different":
			o.Checked, o.Other = "readings_differ", f.Other
		}
		if t := res.Trip; t != nil && d.Match.AgencyID != "" && s.Kind != read.Statement {
			if v, ok := listed(t, s.Kind, name); ok && v != "" && (has(res.Agreed, name) || name == "patient_name" && has(res.Differs, "patient_name_spelling") && len(res.Agreed) >= 2) {
				// Settled by the trip list: use its spelling, keep what was read.
				o.Value, o.Checked = v, "trip_list"
			}
			if s.Kind == read.Face && (name == "admit_date" && has(res.Agreed, "service_date") || name == "facility_name" && has(res.Agreed, "destination")) {
				o.Checked = "trip_list"
			}
		}
		if has([]string{"payer_name", "requester_name"}, name) && has(r.known().Payers, f.Str()) {
			o.Checked = "trip_list"
		}
		sure[name] = o.Checked == "trip_list" || o.Checked == "read_twice" && f.Conf >= enoughTwice && !f.Guess || o.Checked == "read_twice" && f.Page.Typed && !f.Guess || (f.Type == "text" || f.Type == "relation") && f.Conf >= enough
		d.Facts = append(d.Facts, o)
	}

	for _, n := range read.Expected[s.Kind] {
		if s.Get(n) == nil {
			d.NotFound = append(d.NotFound, n)
		}
	}

	// Reasons for a person to look.
	if s.Kind == read.Other {
		d.why("unknown_kind", "This does not look like any of the ten kinds of paper the mailroom sorts.")
	} else if s.Top-s.Next < 2.5 && s.Next >= 6 {
		d.why("unsure_kind", "This could be a %s, but it has signs of another kind of paper too.", strings.ToLower(KindNames[s.Kind]))
	}
	if s.Kind == read.Legal || s.IsLegal() {
		d.why("legal", "This comes from a lawyer or a court. A person must handle it.")
	}
	if len(s.Missing) > 0 {
		d.why("missing_page", "Page %s of %d did not come through.", list(s.Missing), s.Of)
	}
	if s.NoCount {
		d.why("missing_page", "It carries a page number that could not be read, so a page may be missing.")
	}
	if f := s.Get("requester_name"); s.Kind == read.Records && f != nil && !has(r.known().Payers, f.Str()) {
		d.why("requester_not_known", "\"%s\" is not a payer in the trip list. A person must check who is asking before any record is released.", f.Str())
	}
	if s.Loose {
		d.why("loose_page", "One page does not say which document it belongs to. It was kept with this one because they came together.")
	}
	if s.Kind != read.Other && s.Kind != read.Legal && s.Kind != read.Statement {
		switch res.Status {
		case "none":
			d.why("no_match", "No patient or trip in the trip list fits this paper.")
		case "unsure":
			d.why("unsure_match", "More than one trip could fit, or too little agrees to be certain.")
		case "patient":
			if s.Kind != read.Auth && s.Kind != read.Card {
				d.why("unsure_match", "The patient is clear, but it is not clear which of %d trips this is about.", len(res.Trips))
			}
		}
		if res.Status == "trip" || res.Status == "patient" {
			for _, n := range res.Differs {
				switch n {
				case "patient_name_spelling":
				case "member_id":
					d.why("new_member_id", "The member number here is not the one on file for this patient.")
				default:
					d.why("facts_disagree", "%s on the paper does not agree with the trip list.", upper(called(n)))
				}
			}
			if s.Kind == read.Card && len(res.Differs) > 0 && has(res.Differs, "patient_name_spelling") && !has(res.Agreed, "member_id") {
				d.why("unsure_match", "The name on the card is not spelled the way it is on file.")
			}
		}
	}
	for _, n := range need[s.Kind] {
		switch f := s.Get(n); {
		case f == nil && n == "patient_name" && res.Status == "trip":
		case f == nil:
			d.why("missing_fact", "%s could not be found on the page.", upper(called(n)))
		case !sure[n]:
			d.why("unsure_fact", "%s is hard to read. Please check it.", upper(called(n)))
		}
	}
	// Other facts are sent on too, so a doubtful one also stops the paper.
	for _, n := range s.Order {
		if f := s.Get(n); f != nil && !sure[n] && !has(need[s.Kind], n) && s.Kind != read.Other && s.Kind != read.Legal {
			d.why("unsure_fact", "%s is hard to read. Please check it.", upper(called(n)))
		}
	}

	for _, n := range s.Unread {
		if s.Kind == read.Form && has([]string{"signer_relationship", "why_patient_could_not_sign", "signer_name"}, n) {
			continue // blank when the patient signed; form asks for them when somebody else did
		}
		if !has(need[s.Kind], n) {
			d.why("unsure_fact", "%s has a label on the page, but what follows it could not be read.", upper(called(n)))
		}
	}
	if f := s.Get("payer_name"); f != nil && s.Kind != read.Other {
		if !has(r.known().Payers, f.Str()) {
			d.why("payer_not_known", "The payer was read as \"%s\", which is not a payer in the trip list.", f.Str())
		} else if res.Trip != nil && d.Match.Patient != nil && res.Trip.Payer != "" && f.Str() != res.Trip.Payer && s.Kind != read.Statement {
			d.why("payer_differs", "The payer on the paper is not the one on file for this trip.")
		}
	}

	r.signature(d, s, res, at)
	r.deadline(d, s, sure, at)
	switch s.Kind {
	case read.Auth:
		for _, p := range s.Pages {
			t := strings.ToLower(strings.ReplaceAll(p.Text, "\n", " "))
			for _, w := range []string{"not approved", "denied", "disapproved", "not authorized", "pended", "pending review", "partially approved", "withdrawn", "void"} {
				if strings.Contains(t, w) {
					d.why("not_approved", "The paper says \"%s\", so it is not a plain approval.", w)
				}
			}
		}
		if a, b := str(s, "valid_from"), str(s, "valid_to"); a != "" && b != "" && a > b {
			d.why("facts_disagree", "The approval ends before it starts.")
		}
	case read.Check:
		a, w := s.Get("amount_cents"), s.Get("amount_in_words_cents")
		if a != nil && w != nil && a.Cents() != w.Cents() {
			d.why("check_amounts_differ", "The figures say %s and the words say %s.", read.Dollars(a.Cents()), read.Dollars(w.Cents()))
		}
	}
	if err := r.records(d, s, res, at); err != nil {
		return err
	}
	r.related(d, s)
	return nil
}

func upper(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// listed gives the trip list's value for a fact.
func listed(t *match.Trip, kind, name string) (string, bool) {
	switch name {
	case "patient_name":
		return t.Patient.Name, true
	case "patient_dob":
		return t.Patient.DOB, true
	case "service_date":
		return t.ServiceDate, true
	case "claim_id":
		return t.ClaimID, true
	case "trip_id":
		return t.TripID, true
	case "payer_claim_number":
		return t.PayerClaimNumber, true
	case "member_id":
		return t.MemberID, true
	case "auth_number":
		return t.AuthNumber, true
	case "origin":
		return t.Origin, true
	case "destination":
		return t.Destination, true
	}
	return "", false
}

func (r *Room) signature(d *Document, s *read.Sheet, res match.Result, at func(*read.Fact) *Box) {
	g := s.Sign
	must := s.Kind == read.PCS || s.Kind == read.Check || s.Kind == read.Form
	if g == nil {
		if must {
			d.why("signature_unclear", "The place for a signature could not be found.")
		}
		return
	}
	n := 1
	for i, p := range s.Pages {
		if p == g.Page {
			n = i + 1
		}
	}
	d.Signature = &Signature{Present: g.Present, How: g.How, Box: place(g.Page, n, g.Box), Who: s.SignedBy}
	for _, x := range s.Signers {
		o := Signer{Who: x.Who, Present: x.Present}
		for i, p := range s.Pages {
			if p == x.Page {
				o.Box = place(p, i+1, x.Box)
			}
		}
		if x.Date != nil && x.Present != "no" {
			o.SignedOn = x.Date.Str()
		}
		d.Signers = append(d.Signers, o)
	}
	if g.Date != nil && s.Kind != read.Check {
		d.Signature.SignedOn = g.Date.Str()
	}
	switch g.Present {
	case "no":
		d.why("unsigned", "The place for a signature is empty.")
		return
	case "unclear":
		d.why("signature_unclear", "There is a mark where the signature goes, but it may not be a signature.")
	}
	if s.Kind == read.Form {
		r.form(d, s)
		return
	}
	if s.Kind != read.PCS {
		return
	}
	if g.Date == nil {
		d.why("signature_not_dated", "It is signed, but no date was found beside the signature.")
		return
	}
	on, err1 := time.Parse(read.Day, g.Date.Str())
	ride, err2 := time.Parse(read.Day, str(s, "service_date"))
	if err1 != nil || err2 != nil {
		return
	}
	// 42 CFR 410.40(e): a repeat ride needs a certificate signed before the
	// ride and dated no more than 60 days earlier.
	gap := int(ride.Sub(on).Hours() / 24)
	repeat := res.Trip != nil && res.Trip.Repetitive
	switch {
	case repeat && gap > 60:
		d.why("signed_too_early", "It was signed %d days before the ride. For repeat rides the limit is 60 days.", gap)
	case repeat && gap < 0, gap < -2:
		d.why("signed_after_ride", "It was signed %d days after the ride.", -gap)
	case gap > 366:
		d.why("unsure_fact", "The date beside the signature is more than a year before the ride. Please check it.")
	}
}

// form holds a patient signature form to what the Medicare rule asks when somebody
// signs for the patient (42 CFR 424.36).
func (r *Room) form(d *Document, s *read.Sheet) {
	if s.Sign.Date == nil {
		d.why("signature_not_dated", "It is signed, but no date was found beside the signature.")
	}
	if s.WhoUnsure {
		d.why("who_signed_unclear", "It is signed, but the form does not say plainly who signed. It was read as the %s.", s.SignedBy)
	}
	has := map[string]string{}
	for _, x := range s.Signers {
		has[x.Who] = x.Present
	}
	if s.SignedBy == "patient" {
		return
	}
	if s.Get("why_patient_could_not_sign") == nil {
		d.why("no_reason_given", "Somebody signed for the patient, and the form does not say why the patient could not.")
	}
	if s.SignedBy == "representative" && s.Get("signer_relationship") == nil {
		d.why("no_relationship", "The form does not say how the signer is related to the patient.")
	}
	if s.SignedBy == "crew" && has["facility"] != "yes" {
		d.why("facility_not_signed", "Only the crew signed. The place that received the patient did not, so other proof of the arrival is needed.")
	}
}

func (r *Room) deadline(d *Document, s *read.Sheet, sure map[string]bool, at func(*read.Fact) *Box) {
	out := func(x *read.Deadline) Deadline {
		o := Deadline{ReplyBy: x.Date, For: x.For, How: x.How, CountedFrom: x.From, Days: x.Days, WorkingDays: x.Working}
		if x.Quote != nil {
			o.Quote, o.Box = x.Quote.AsRead, at(x.Quote)
		}
		return o
	}
	for _, x := range s.Others {
		if x.Date != "" {
			d.OtherDeadlines = append(d.OtherDeadlines, out(x))
		}
	}
	if s.Kind != read.Denial && s.Kind != read.Records && s.Kind != read.Legal {
		return
	}
	x := s.Deadline
	if x == nil || x.Date == "" {
		if x != nil && x.Problem == "letter_date_missing" {
			d.why("no_deadline_found", "It gives %d days to answer, but the letter's own date could not be read.", x.Days)
		} else {
			d.why("no_deadline_found", "No date for an answer was found.")
		}
		return
	}
	o := out(x)
	d.Deadline = &o
	if x.Problem == "start_unclear" {
		d.why("deadline_unclear", "It gives %d days to answer, but does not say plainly from when.", x.Days)
	}
	if x.For == "call" {
		d.why("deadline_unclear", "The only date found is for a phone call, not for a written answer.")
	}
	check := x.Quote
	if x.How == "counted" {
		check = x.Count
	}
	if check != nil && (check.Again != "same" || check.Conf < enough) || x.From == "letter_date" && !sure["letter_date"] {
		d.why("deadline_unclear", "The date for an answer is hard to read. Please check it.")
	}
	for _, y := range s.Others {
		if y.Date != "" && y.Date != x.Date && y.For == x.For {
			d.why("deadline_unclear", "It gives two dates for an answer: %s and %s. The one shown is the earlier.", x.Date, y.Date)
			break
		}
	}
	if x.Date < r.Today() {
		d.why("deadline_passed", "The date for an answer, %s, has already passed.", x.Date)
	}
	if l, o := str(s, "letter_date"), str(s, "service_date"); l != "" && l <= o && s.Kind != read.Legal {
		d.why("facts_disagree", "The letter's date is not later than the date of service, so one of them was read from the wrong place.")
	}
	if l := str(s, "letter_date"); l != "" && l > d.Source.ReceivedOn {
		d.why("facts_disagree", "The letter is dated after it was received.")
	}
}

func (r *Room) lines(d *Document, s *read.Sheet, c match.Clues, at func(*read.Fact) *Box) {
	cents := func(f *read.Fact) *int64 {
		if f == nil {
			return nil
		}
		n := f.Cents()
		return &n
	}
	fstr := func(f *read.Fact) string {
		if f == nil {
			return ""
		}
		return f.Str()
	}
	agencies := map[string]bool{}
	matched := 0
	for i, row := range s.Rows {
		k := match.Clues{ClaimID: fstr(row.Claim), Name: fstr(row.Name), Service: fstr(row.Date), AgencyID: c.AgencyID, NamedAgency: c.NamedAgency}
		if row.Date != nil && row.Date.Again == "different" {
			if o, _ := row.Date.Other.(string); o != "" {
				alt := k
				alt.Service = o
				if a := r.Book().Find(alt); a.Status == "trip" && has(a.Agreed, "service_date") {
					k, row.Date.Value = alt, o
				}
			}
		}
		res := r.Book().Find(k)
		l := Line{ClaimID: k.ClaimID, PatientName: k.Name, ServiceDate: k.Service, BilledCents: cents(row.Billed), AllowedCents: cents(row.Allowed), PaidCents: cents(row.Paid), PatientOwesCents: cents(row.Owes)}
		var b = row.Paid
		for _, f := range []*read.Fact{row.Claim, row.Name, row.Date, row.Billed, row.Allowed, row.Owes} {
			if f == nil {
				continue
			}
			if b == nil {
				b = f
			}
			q := *b
			q.Box = q.Box.Union(f.Box)
			b = &q
		}
		l.Box = at(b)
		if res.Status == "trip" && len(res.Differs) == 0 || res.Status == "trip" && len(res.Differs) == 1 && res.Differs[0] == "patient_name_spelling" {
			t := res.Trip
			l.AgencyID, l.TripID, l.ClaimID, l.PatientName, l.ServiceDate, l.Matched = t.AgencyID, t.TripID, t.ClaimID, t.Patient.Name, t.ServiceDate, true
			agencies[t.AgencyID] = true
			matched++
			if !has(d.Match.TripIDs, t.TripID) {
				d.Match.TripIDs = append(d.Match.TripIDs, t.TripID)
			}
			if len(s.Rows) == 1 {
				d.Match.Status, d.Match.TripID, d.Match.ClaimID = "trip", t.TripID, t.ClaimID
				d.Match.Patient = &match.Patient{Name: t.Patient.Name, DOB: t.Patient.DOB}
				d.Match.Agreed, d.Match.Differs = append(d.Match.Agreed, res.Agreed...), append(d.Match.Differs, res.Differs...)
			}
		} else {
			d.why("line_not_matched", "Line %d could not be tied to a trip.", i+1)
		}
		least := enoughTwice
		if row.Allowed != nil && row.Paid != nil && row.Owes != nil && row.Paid.Cents()+row.Owes.Cents() == row.Allowed.Cents() {
			least = enough // the arithmetic is a witness too
		}
		for _, f := range []*read.Fact{row.Billed, row.Allowed, row.Paid, row.Owes} {
			if f == nil || f.Again != "same" || f.Conf < least {
				d.why("unsure_fact", "An amount on line %d is hard to read. Please check it.", i+1)
				break
			}
		}
		d.PaymentLines = append(d.PaymentLines, l)
	}
	if len(s.Rows) > 1 && matched > 0 {
		d.Match.Status = "lines"
	}
	if len(agencies) == 1 {
		for a := range agencies {
			d.Match.AgencyID = a
		}
	} else if len(agencies) > 1 {
		d.why("facts_disagree", "The claims on it belong to more than one agency.")
	}
	if len(s.Rows) == 0 {
		d.why("missing_fact", "The list of claims could not be read.")
		return
	}
	if f := s.Get("total_paid_cents"); f != nil {
		if n, ok := s.Total(); !ok {
			d.why("total_does_not_add_up", "Not every paid amount could be read, so the total could not be checked.")
		} else if n != f.Cents() {
			d.why("total_does_not_add_up", "The lines add up to %s and the total says %s.", read.Dollars(n), read.Dollars(f.Cents()))
		}
	}
}

func (r *Room) records(d *Document, s *read.Sheet, res match.Result, at func(*read.Fact) *Box) error {
	if s.Kind != read.Records {
		return nil
	}
	for _, it := range s.Items {
		d.Requested = append(d.Requested, Requested{it.Type, it.Fact.AsRead, at(it.Fact)})
		if it.Type == "" {
			d.why("item_not_recognized", "It asks for \"%s\", which is not a kind of record the mailroom knows.", it.Fact.AsRead)
		} else if it.Fact.Conf < 0.3 {
			d.why("unsure_fact", "One of the records asked for is hard to read. Please check the list.")
		}
	}
	if s.Everything {
		d.why("asks_for_everything", "It asks for every record. A person should settle what is really needed.")
	} else if len(s.Items) == 0 {
		d.why("missing_fact", "The list of records asked for could not be read.")
	}
	if res.Status != "trip" || s.Everything || len(s.Items) == 0 {
		return nil // no draft: it is not certain whose records, or which
	}
	return r.draft(d, res.Trip)
}

// draft writes the reply for the trip the request is tied to.
func (r *Room) draft(d *Document, t *match.Trip) error {
	var holds []string
	for _, w := range d.Reasons {
		holds = append(holds, w.Message)
	}
	var asks []reply.Ask
	for _, q := range d.Requested {
		asks = append(asks, reply.Ask{Type: q.RecordType, AsRead: q.AsRead})
	}
	due := ""
	if d.Deadline != nil {
		due = d.Deadline.ReplyBy
	}
	dr := reply.Write(d.DocID, d.text("requester_name"), d.text("reference_number"), due, r.Today(), t, r.agencyName(t.AgencyID), asks, holds)
	d.ReplyDraft = "replies/" + d.DocID + ".json"
	if len(dr.NotOnFile) > 0 && d.Reviewed == nil {
		d.why("record_not_on_file", "Asked for but not on file: %s.", strings.Join(dr.NotOnFile, ", "))
		dr.Status = "hold"
		dr.HoldReasons = append(dr.HoldReasons, d.Reasons[len(d.Reasons)-1].Message)
	}
	if err := writeJSON(filepath.Join(r.Store.Dir, "replies", d.DocID+".json"), dr); err != nil {
		return err
	}
	return write(filepath.Join(r.Store.Dir, "replies", d.DocID+".txt"), []byte(dr.Letter))
}

func (d *Document) text(name string) string {
	for _, f := range d.Facts {
		if f.Name == name {
			s, _ := f.Value.(string)
			return s
		}
	}
	return ""
}

// related spots a second copy of a paper, and ties a check to its statement.
func (r *Room) related(d *Document, s *read.Sheet) {
	who := d.Match.AgencyID + "|" + strings.Join(d.Match.TripIDs, ",")
	var key string
	switch s.Kind {
	case read.Statement, read.Check:
		if n := str(s, "payment_number"); n != "" {
			key = str(s, "payer_name") + "|" + n
		}
	case read.PCS, read.Form:
		if g := d.Signature; g != nil && len(d.Match.TripIDs) > 0 {
			key = who + "|" + g.Present + g.SignedOn
		}
	case read.Auth:
		if n := str(s, "auth_number"); n != "" && len(d.Match.TripIDs) > 0 {
			key = who + "|" + read.Canon(n) + str(s, "valid_from") + str(s, "valid_to")
		}
	case read.Denial, read.Records:
		if l := str(s, "letter_date"); l != "" && len(d.Match.TripIDs) > 0 {
			key = who + "|" + l + "|" + read.Canon(str(s, "reference_number"))
		}
	case read.Face, read.Legal:
		if len(d.Match.TripIDs) > 0 {
			key = who + "|" + str(s, "letter_date") + str(s, "medical_record_number") + str(s, "reference_number")
		}
	}
	if key == "" {
		return
	}
	if old, ok := r.Store.idx.Keys[s.Kind+"|"+key]; ok && old != d.DocID {
		d.Related = append(d.Related, old)
		d.why("possible_duplicate", "This looks like a second copy of %s.", old)
	} else {
		r.Store.idx.Keys[s.Kind+"|"+key] = d.DocID
	}
	pair := map[string]string{read.Statement: read.Check, read.Check: read.Statement}[s.Kind]
	if old, ok := r.Store.idx.Keys[pair+"|"+key]; pair != "" && ok {
		d.Related = append(d.Related, old)
		mine, theirs := "amount_cents", "total_paid_cents"
		if s.Kind == read.Statement {
			mine, theirs = theirs, mine
		}
		if o, err := r.Store.Get(old); err == nil && s.Get(mine) != nil {
			if v, ok := o.cents(theirs); ok && v != s.Get(mine).Cents() {
				d.why("payment_does_not_match", "The check and its statement (%s) are for different amounts.", old)
			}
		}
	}
}

func (d *Document) cents(name string) (int64, bool) {
	for _, f := range d.Facts {
		if f.Name == name {
			switch v := f.Value.(type) {
			case float64:
				return int64(v), true
			case int64:
				return v, true
			}
		}
	}
	return 0, false
}
