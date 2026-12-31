package x12

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/claims/engine"
)

// Office Ally's own identifiers, from its companion guide.
const (
	OfficeAllyID   = "330897513"
	OfficeAllyName = "OFFICE ALLY"
	Version        = "005010X222A1" // the professional claim, 837P
	VersionI       = "005010X223A2" // the institutional claim, 837I
)

// Sender is the company that sends the file.
type Sender struct {
	ID           string `json:"submitter_id"`
	Name         string `json:"submitter_name"`
	ContactName  string `json:"contact_name"`
	ContactPhone string `json:"contact_phone"`
}

func (s Sender) checkID() error {
	if len(s.ID) < 2 || len(s.ID) > 15 || strings.Trim(s.ID, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" {
		return fmt.Errorf("the submitter ID must be 2 to 15 capital letters or digits")
	}
	return nil
}

// Check says what is wrong with the sender's part of the settings.
func (s Sender) Check() error {
	n := 0
	for _, r := range s.ContactPhone {
		if r >= '0' && r <= '9' {
			n++
		}
	}
	switch err := s.checkID(); {
	case err != nil:
		return err
	case strings.TrimSpace(s.Name) == "":
		return fmt.Errorf("the submitter's name is missing")
	case strings.TrimSpace(s.ContactName) == "":
		return fmt.Errorf("the name of a contact person is missing")
	case n != 10:
		return fmt.Errorf("the submitter's phone number must have ten digits")
	}
	return nil
}

// Envelope is what changes from file to file.
type Envelope struct {
	Sender  Sender
	Control int       // unique for every file ever sent
	Time    time.Time // when the file was made
	Test    bool
}

// Sent says where each claim sits in the file, so a reply can find it again.
type Sent struct {
	ClaimID    string `json:"claim_id"`
	SetControl string `json:"set_control"`
	BatchRef   string `json:"batch_ref"`
}

// Output is a finished claim file.
type Output struct {
	Name    string `json:"file_name"`
	Control string `json:"control_number"`
	Body    []byte `json:"-"`
	Claims  []Sent `json:"claims"`

	Institutional bool `json:"institutional,omitempty"` // an 837I and not an 837P
}

// MaxClaims is Office Ally's limit of transaction sets in one file.
const MaxClaims = 5000

type writer struct {
	b     strings.Builder
	count int
	err   error
	kind  string // the version of the file
	texas bool   // this claim goes to Texas Medicaid
}

func (w *writer) seg(parts ...string) {
	for len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	w.b.WriteString(strings.Join(parts, "*"))
	w.b.WriteString("~")
	w.count++
}

var folded = strings.NewReplacer("Á", "A", "À", "A", "Â", "A", "Ä", "A", "Ã", "A", "É", "E", "È", "E", "Ê", "E", "Ë", "E", "Í", "I", "Ì", "I", "Î", "I", "Ï", "I",
	"Ó", "O", "Ò", "O", "Ô", "O", "Ö", "O", "Õ", "O", "Ú", "U", "Ù", "U", "Û", "U", "Ü", "U", "Ñ", "N", "Ç", "C", "’", "'", "–", "-")

// text prepares a value typed by a person. It writes capitals, writes accented
// letters plainly, and refuses anything that could break the file or be cut off.
func (w *writer) text(what, s string, max int) string {
	s = folded.Replace(strings.ToUpper(strings.Join(strings.Fields(s), " ")))
	if s == "" && max > 0 && w.err == nil {
		w.err = fmt.Errorf("the %s is empty", what)
	}
	for _, c := range s {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune(" .,'-&/()#+=;!\"?%@_", c) && w.err == nil {
			w.err = fmt.Errorf("the %s has a character that a claim file cannot carry: %q", what, c)
		}
	}
	if len(s) > max && max > 0 && w.err == nil {
		w.err = fmt.Errorf("the %s is longer than %d characters", what, max)
	}
	return s
}

func zip(z string) string { return strings.ReplaceAll(z, "-", "") }

func (w *writer) address(what string, a engine.Address) {
	w.seg("N3", w.text(what+" street", a.Street, 55))
	w.seg("N4", w.text(what+" city", a.City, 30), a.State, zip(a.Zip))
}

func (w *writer) person(code string, p engine.ClaimPerson, idKind, id string) {
	middle := ""
	if p.MiddleName != "" {
		middle = w.text("middle name", p.MiddleName, 25)
	}
	w.seg("NM1", code, "1", w.text("last name", p.LastName, 60), w.text("first name", p.FirstName, 35), middle, "", "", idKind, id)
}

// Write makes one claim file, all of one kind: professional (837P) or, for
// claims that carry a hospital's part, institutional (837I). Each claim gets its own transaction set, so one bad
// claim cannot take the others down with it.
func Write(e Envelope, claims []*engine.Claim) (*Output, error) {
	if len(claims) == 0 || len(claims) > MaxClaims {
		return nil, fmt.Errorf("a file needs between 1 and %d claims, not %d", MaxClaims, len(claims))
	}
	if e.Control < 1 || e.Control > 999_999_999 {
		return nil, fmt.Errorf("control number %d is out of range", e.Control)
	}
	id := e.Sender.ID
	if err := e.Sender.checkID(); err != nil {
		return nil, err
	}
	w := &writer{kind: Version}
	if claims[0].Institutional != nil {
		w.kind = VersionI
	}
	usage := "P"
	if e.Test {
		usage = "T"
	}
	ctrl := fmt.Sprintf("%09d", e.Control)
	day, clock := e.Time.Format("20060102"), e.Time.Format("1504")
	w.seg("ISA", "00", strings.Repeat(" ", 10), "00", strings.Repeat(" ", 10), "ZZ", fmt.Sprintf("%-15s", id), "ZZ", fmt.Sprintf("%-15s", OfficeAllyID),
		e.Time.Format("060102"), clock, "^", "00501", ctrl, "0", usage, ":")
	w.seg("GS", "HC", id, "OA", day, clock, fmt.Sprint(e.Control), "X", w.kind)
	out := &Output{Control: ctrl, Institutional: w.kind == VersionI}
	seen := map[string]bool{}
	for i, c := range claims {
		if seen[c.ClaimID] {
			return nil, fmt.Errorf("claim %s is in the file twice", c.ClaimID)
		}
		if c.TestData && !e.Test {
			return nil, fmt.Errorf("claim %s is test data and cannot go in a production file", c.ClaimID)
		}
		if (c.Institutional != nil) != out.Institutional {
			return nil, fmt.Errorf("claim %s is of the other kind and needs a file of its own", c.ClaimID)
		}
		seen[c.ClaimID] = true
		s := Sent{ClaimID: c.ClaimID, SetControl: fmt.Sprintf("%04d", i+1)}
		s.BatchRef = ctrl + "-" + s.SetControl
		w.count = 0
		w.claim(e, c, s, day, clock)
		if w.err != nil {
			return nil, fmt.Errorf("claim %s: %w", c.ClaimID, w.err)
		}
		out.Claims = append(out.Claims, s)
	}
	w.seg("GE", fmt.Sprint(len(claims)), fmt.Sprint(e.Control))
	w.seg("IEA", "1", ctrl)
	out.Body = []byte(w.b.String())
	// Read the finished file back before anyone can send it.
	f, err := Parse(out.Body)
	if err != nil {
		return nil, fmt.Errorf("the finished file does not read back: %w", err)
	}
	for i, t := range f.Transactions() {
		if errs := CheckSet(f, t); len(errs) > 0 {
			return nil, fmt.Errorf("claim %s would be refused: %+v", out.Claims[i].ClaimID, errs[0])
		}
	}
	return out, nil
}

// ride writes how far and why, for the claim or for one line. A line repeats nothing
// that the claim already says: the guide wants only what differs there. claim is the
// claim's own ride, or nil when this is it.
func (w *writer) ride(amb engine.Ambulance, claim *engine.Ambulance) {
	how := func(a *engine.Ambulance) []string {
		if a == nil || !a.Transported {
			return nil
		}
		unit, weight := "", ""
		if a.WeightLb > 0 {
			unit, weight = "LB", fmt.Sprint(a.WeightLb)
		}
		return []string{"CR1", unit, weight, "", a.TransportCode, "DH", a.Miles.String()}
	}
	if s := how(&amb); s != nil && !slices.Equal(s, how(claim)) {
		w.seg(s...)
	}
	if amb.Transported && len(amb.ConditionCodes) > 0 && (claim == nil || !slices.Equal(amb.ConditionCodes, claim.ConditionCodes)) {
		w.seg(append([]string{"CRC", "07", "Y"}, amb.ConditionCodes...)...)
	}
}

// places writes the hospital, the pickup and the drop-off, for the claim or for one
// line, which again says only what differs.
func (w *writer) places(amb engine.Ambulance, claim *engine.Ambulance) {
	at := amb.Destination
	if w.texas && servedAt(&amb) && (claim == nil || !servedAt(claim) || claim.Destination.NPI != at.NPI) {
		w.seg("NM1", "77", "2", w.text("hospital's name", at.Name, 60), "", "", "", "", "XX", at.NPI)
		w.address("hospital", at.Address)
	}
	if claim == nil || claim.Origin.Address != amb.Origin.Address {
		w.seg("NM1", "PW", "2")
		w.address("pickup", amb.Origin.Address)
	}
	if amb.Transported && (claim == nil || !claim.Transported || claim.Destination.Address != at.Address || claim.Destination.Name != at.Name) {
		w.seg("NM1", "45", "2", w.text("drop-off name", at.Name, 60))
		w.address("drop-off", at.Address)
	}
}

// servedAt says whether a ride ended at a hospital that the claim can name in full.
func servedAt(a *engine.Ambulance) bool {
	at := a.Destination
	return a.Transported && engine.IsHospital(at.Kind) && engine.NPIValid(at.NPI) && len(zip(at.Address.Zip)) == 9
}

// left is what an insurer's answer leaves to the patient, which is what the next payer
// is asked for. The guide calls it the remaining patient liability.
func left(list []engine.Adjustment) int64 {
	sum := int64(0)
	for _, a := range list {
		if a.Group == "PR" {
			sum += a.AmountCents
		}
	}
	return max(0, sum)
}

// HolderDetails sends the policy holder's address, birth date and sex also when the
// patient is somebody else. The guide wants them only when they are the same person.
// It stays on until the made-up payers of the world part look for the patient's own.
var HolderDetails = true

// insurersForTexas writes who paid first the way Texas Medicaid's guide lays it
// out: fixed positions inside attachment numbers. Medicare's own claims come to it
// another way.
func (w *writer) insurersForTexas(c *engine.Claim) {
	n := 0
	for _, o := range c.OtherPayers {
		if o.Adjudication == nil && o.PhoneDenial == nil || o.Kind == engine.Medicare || o.Kind == engine.MedicareAdvantage {
			continue
		}
		n++
		put := func(mark, rest string) { w.seg("PWK", "EB", "EL", "", "", "AC", fmt.Sprintf("%s%d%s", mark, n, rest)) }
		cut := func(what, s string, max int) string { // a name for a person to read may be cut
			if s = w.text(what, s, 0); len(s) > max {
				s = strings.TrimSpace(s[:max])
			}
			return s
		}
		phone := strings.Map(func(r rune) rune {
			if r < '0' || r > '9' {
				return -1
			}
			return r
		}, o.Phone)
		if a := o.Address; a != nil && len(phone) == 10 && len(a.State) == 2 {
			put("A5Q", phone+cut("payer's street", a.Street, 18))
			put("A5R", fmt.Sprintf("%-20s%s%s", cut("payer's city", a.City, 20), strings.ToUpper(a.State), zip(a.Zip)))
		}
		if no := o.PhoneDenial; o.Adjudication == nil {
			put("V5X", fmt.Sprintf(" %-10s %-25s %s", phone, cut("the person's name", no.SpokeWith, 25), no.On.Compact()))
			put("V5Y", cut("the reason", no.Reason, 30))
			put("B8Z", no.On.Compact())
			continue
		}
		put("B8Z", o.Adjudication.Date.Compact())
	}
}

func joinInts(l []int) string {
	s := []string{}
	for _, n := range l {
		s = append(s, fmt.Sprint(n))
	}
	return strings.Join(s, ":")
}

func (w *writer) claim(e Envelope, c *engine.Claim, s Sent, day, clock string) {
	w.seg("ST", "837", s.SetControl, w.kind)
	w.seg("BHT", "0019", "00", s.BatchRef, day, clock, "CH")
	w.seg("NM1", "41", "2", w.text("submitter name", e.Sender.Name, 35), "", "", "", "", "46", e.Sender.ID)
	phone := strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, e.Sender.ContactPhone)
	if len(phone) != 10 && w.err == nil {
		w.err = fmt.Errorf("the submitter's phone number must have ten digits")
	}
	w.seg("PER", "IC", w.text("submitter contact", e.Sender.ContactName, 60), "TE", phone)
	w.seg("NM1", "40", "2", OfficeAllyName, "", "", "", "", "46", OfficeAllyID)

	// Billing agency
	w.seg("HL", "1", "", "20", "1")
	if c.Agency.Taxonomy != "" {
		w.seg("PRV", "BI", "PXC", c.Agency.Taxonomy)
	}
	w.seg("NM1", "85", "2", w.text("agency name", c.Agency.Name, 60), "", "", "", "", "XX", c.Agency.NPI)
	w.address("agency", c.Agency.Address)
	w.seg("REF", "EI", c.Agency.TaxID)

	// Policy holder and payer
	p := c.Payer
	self := p.Relationship == "18" && p.Employer == nil
	child, rel := "1", ""
	if self {
		child, rel = "0", "18"
	}
	group := ""
	if p.GroupNumber != "" {
		group = w.text("group number", p.GroupNumber, 50)
	}
	w.seg("HL", "2", "1", "22", child)
	hospital := c.Institutional != nil
	if hospital {
		w.seg("SBR", p.Position, rel, group, "", "", "", "", "", p.FilingCode)
	} else {
		w.seg("SBR", p.Position, rel, group, "", p.InsuranceType, "", "", "", p.FilingCode)
	}
	if self && c.Patient.DeathDate != "" && !hospital {
		w.seg("PAT", "", "", "", "", "D8", c.Patient.DeathDate.Compact())
	}
	if e := p.Employer; e != nil { // a work accident: the insurance is the employer's
		if p.MemberID == "" {
			w.seg("NM1", "IL", "2", w.text("employer", e.Name, 60))
		} else {
			w.seg("NM1", "IL", "2", w.text("employer", e.Name, 60), "", "", "", "", "MI", w.text("member ID", p.MemberID, 80))
		}
		w.address("employer", e.Address)
	} else {
		w.person("IL", p.Subscriber, "MI", w.text("member ID", p.MemberID, 80))
		if self || HolderDetails {
			w.address("policy holder", p.Subscriber.Address)
			w.seg("DMG", "D8", p.Subscriber.BirthDate.Compact(), p.Subscriber.Sex)
		}
		if self {
			w.accidentClaim(p)
		}
	}
	w.seg("NM1", "PR", "2", w.text("payer name", p.Name, 35), "", "", "", "", "PI", w.text("payer ID", p.OfficeAllyID, 80))
	if !self {
		if p.Employer != nil {
			p.Relationship = "20" // employee
		}
		w.seg("HL", "3", "2", "23", "0")
		if c.Patient.DeathDate != "" && !hospital {
			w.seg("PAT", p.Relationship, "", "", "", "D8", c.Patient.DeathDate.Compact())
		} else {
			w.seg("PAT", p.Relationship)
		}
		w.person("QC", c.Patient, "", "")
		w.address("patient", c.Patient.Address)
		w.seg("DMG", "D8", c.Patient.BirthDate.Compact(), c.Patient.Sex)
		w.accidentClaim(p)
	}

	// Claim
	assigns := "N"
	if c.AssignsBenefit {
		assigns = "Y"
	}
	cause := ""
	if a := c.Accident; a != nil {
		cause = map[string]string{"auto": "AA", "work": "EM", "other": "OA"}[a.Kind]
		if a.Kind == "auto" {
			cause += ":::" + a.State
		}
	}
	frequency := c.Frequency
	switch {
	case frequency == "" || frequency == "1":
		frequency = "1"
	case w.err != nil:
	case frequency != "7":
		w.err = fmt.Errorf("claim %s has frequency code %q, and only 1 and 7 are used", c.ClaimID, frequency)
	case c.Payer.Kind == engine.Medicare && !hospital: // it takes a hospital's corrections as xx7
		w.err = fmt.Errorf("claim %s is marked as a replacement, which Medicare refuses", c.ClaimID)
	}
	if hospital {
		w.hospital(c, frequency, assigns)
		w.seg("SE", fmt.Sprint(w.count+1), s.SetControl)
		return
	}
	w.seg("CLM", c.ClaimID, engine.Dollars(c.TotalCents), "", "", "41:B:"+frequency, "Y", c.AssignmentCode, assigns, c.ReleaseCode, "", cause)
	if c.Accident != nil {
		w.seg("DTP", "439", "D8", c.Accident.Date.Compact())
	}
	if w.texas = c.Payer.Kind == engine.TexasMedicaid; w.texas {
		w.insurersForTexas(c)
	}
	if c.Authorization != "" {
		w.seg("REF", "G1", w.text("authorization number", c.Authorization, 50))
	}
	if frequency == "7" {
		w.seg("REF", "F8", w.text("payer's number for the claim being replaced", c.OriginalNumber, 50))
	}
	if c.PCSNote != "" {
		w.seg("NTE", "CER", w.text("certification note", c.PCSNote, 80))
	}
	if c.Note != "" { // a claim carries one note
		if c.PCSNote != "" && w.err == nil {
			w.err = fmt.Errorf("claim %s has two notes and room for one", c.ClaimID)
		}
		w.seg("NTE", "ADD", w.text("claim note", c.Note, 80))
	}
	amb := c.Ambulance
	w.ride(amb, nil)
	hi := []string{"HI"}
	for i, d := range c.Diagnoses {
		k := "ABF:"
		if i == 0 {
			k = "ABK:"
		}
		hi = append(hi, k+d)
	}
	w.seg(hi...)
	for i := range c.OtherPayers {
		if o := &c.OtherPayers[i]; o.Kind == engine.WorkersComp && c.OnCondition(o) != "" {
			w.seg("HI", "BG:02") // the condition comes from the job
		}
	}
	w.places(amb, nil)

	w.others(c, assigns)

	// Lines
	point := "1"
	for i := 2; i <= len(c.Diagnoses) && i <= 4; i++ {
		point += fmt.Sprintf(":%d", i)
	}
	trips, noted := map[string]*engine.ClaimTrip{}, map[string]bool{}
	for i := range c.Trips {
		trips[c.Trips[i].TripID] = &c.Trips[i]
	}
	for i, l := range c.Lines {
		// The claim speaks for its first trip. Lines of the others say for themselves
		// where, how far and why.
		var other *engine.ClaimTrip
		if t := trips[l.TripID]; t != nil {
			amb, point = t.Ambulance, joinInts(t.Diagnoses)
			if l.TripID != c.TripID {
				other = t
			}
		} else if len(c.Trips) > 0 && w.err == nil {
			w.err = fmt.Errorf("line %d of claim %s belongs to no trip on it", i+1, c.ClaimID)
		}
		code := "HC:" + strings.Join(append([]string{l.HCPCS}, l.Modifiers...), ":")
		w.seg("LX", fmt.Sprint(i+1))
		w.seg("SV1", code, engine.Dollars(l.ChargeCents), "UN", l.Units.String(), "", "", point)
		if other != nil {
			w.ride(amb, &c.Ambulance)
		}
		w.seg("DTP", "472", "D8", c.DateOfService.Compact())
		if amb.PatientsOnBoard > 1 {
			w.seg("QTY", "PT", fmt.Sprint(amb.PatientsOnBoard))
		}
		if other != nil && other.Authorization != "" && other.Authorization != c.Authorization {
			w.seg("REF", "G1", w.text("authorization number", other.Authorization, 50))
		}
		w.seg("REF", "6R", fmt.Sprintf("%s-%d", c.ClaimID, i+1))
		if other != nil {
			if other.Note != "" && !noted[l.TripID] {
				w.seg("NTE", "ADD", w.text("line note", other.Note, 80))
				noted[l.TripID] = true
			}
			w.places(amb, &c.Ambulance)
		}
		for _, o := range c.OtherPayers {
			if o.Adjudication == nil {
				continue
			}
			a := o.Adjudication.Lines[i]
			w.seg("SVD", o.OfficeAllyID, engine.Dollars(a.PaidCents), code, "", l.Units.String())
			groups, by := []string{}, map[string][]string{}
			for _, adj := range a.Adjustments {
				if by[adj.Group] == nil {
					groups = append(groups, adj.Group)
				} else {
					by[adj.Group] = append(by[adj.Group], "") // no quantity
				}
				by[adj.Group] = append(by[adj.Group], adj.Reason, engine.Dollars(adj.AmountCents))
				if len(by[adj.Group]) > 17 && w.err == nil {
					w.err = fmt.Errorf("an earlier payer gave more than six adjustments of one kind")
				}
			}
			for _, g := range groups {
				w.seg(append([]string{"CAS", g}, by[g]...)...)
			}
			on := o.Adjudication.Date
			if len(o.Adjudication.Dates) > i {
				on = o.Adjudication.Dates[i]
			}
			w.seg("DTP", "573", "D8", on.Compact())
			w.seg("AMT", "EAF", engine.Dollars(left(a.Adjustments)))
		}
	}
	w.seg("SE", fmt.Sprint(w.count+1), s.SetControl)
}

// accidentClaim writes the insurer's number for the accident. Texas wants the word
// UNKNOWN when nobody knows it.
func (w *writer) accidentClaim(p engine.ClaimPayer) {
	number := p.ClaimNumber
	if number == "" && p.Employer != nil {
		number = "UNKNOWN"
	}
	if number != "" {
		w.seg("REF", "Y4", w.text("insurer's claim number", number, 50))
	}
}

// others writes who else covers the patient.
func (w *writer) others(c *engine.Claim, assigns string) {
	for i := range c.OtherPayers {
		o := &c.OtherPayers[i]
		silent := c.OnCondition(o) // its 120 days were over that day
		og := ""
		if o.GroupNumber != "" {
			og = w.text("group number", o.GroupNumber, 50)
		}
		w.seg("SBR", o.Position, o.Relationship, og, "", "", "", "", "", o.FilingCode)
		if a := o.Adjudication; a != nil {
			paid := int64(0)
			for _, l := range a.Lines {
				paid += l.PaidCents
			}
			if c.Institutional != nil {
				w.adjusted(a) // a hospital's claim has the insurer's answer once, for the whole claim
			}
			w.seg("AMT", "D", engine.Dollars(paid))
			if c.Institutional != nil {
				owed := int64(0)
				for _, l := range a.Lines {
					owed += left(l.Adjustments)
				}
				w.seg("AMT", "EAF", engine.Dollars(owed))
			}
		} else if silent != "" {
			w.seg("CAS", "OA", "192", engine.Dollars(c.TotalCents))
			w.seg("AMT", "D", "0")
		}
		w.seg("OI", "", "", assigns, "", "", c.ReleaseCode)
		w.person("IL", o.Subscriber, "MI", w.text("other member ID", o.MemberID, 80))
		w.address("other policy holder", o.Subscriber.Address)
		w.seg("NM1", "PR", "2", w.text("other payer name", o.Name, 60), "", "", "", "", "PI", w.text("other payer ID", o.OfficeAllyID, 80))
		if (c.Institutional != nil || c.Payer.Kind == engine.Medicare) && (o.Adjudication != nil || silent != "") && o.Address.Whole() {
			w.address("other payer", *o.Address)
		}
		if o.Adjudication != nil && (c.Payer.Kind == engine.TexasMedicaid || c.Institutional != nil) {
			w.seg("DTP", "573", "D8", o.Adjudication.Date.Compact())
		} else if silent != "" {
			w.seg("DTP", "573", "D8", silent.Compact())
		}
	}
}

// refused is the charge on a line that Medicare is not asked to pay.
func refused(h *engine.Hospital, l engine.ClaimLine) string {
	if !h.Asks() || slices.Contains(l.Modifiers, "GY") {
		return engine.Dollars(l.ChargeCents)
	}
	return ""
}

// adjusted writes an insurer's reasons for the whole claim, each added up over the lines.
func (w *writer) adjusted(a *engine.Adjudication) {
	type key struct{ group, reason string }
	sums, groups, reasons := map[key]int64{}, []string{}, map[string][]string{}
	for _, l := range a.Lines {
		for _, adj := range l.Adjustments {
			k := key{adj.Group, strings.ToUpper(strings.TrimSpace(adj.Reason))}
			if _, seen := sums[k]; !seen {
				if reasons[k.group] == nil {
					groups = append(groups, k.group)
				}
				reasons[k.group] = append(reasons[k.group], k.reason)
			}
			sums[k] += adj.AmountCents
		}
	}
	for _, g := range groups {
		seg := []string{"CAS", g}
		for _, r := range reasons[g] {
			if n := sums[key{g, r}]; n != 0 {
				if len(seg) > 2 {
					seg = append(seg, "") // no quantity
				}
				seg = append(seg, r, engine.Dollars(n))
			}
		}
		if len(seg) > 19 && w.err == nil {
			w.err = fmt.Errorf("an earlier payer gave more than six adjustments of one kind")
		}
		if len(seg) > 2 {
			w.seg(seg...)
		}
	}
}

// hospital writes the claim of a hospital that owns the ambulance, from the claim
// segment on. Revenue code 0540 is ambulance, value code A0 the pickup ZIP code and
// value code 32 the number of patients on board.
func (w *writer) hospital(c *engine.Claim, frequency, assigns string) {
	h, day := c.Institutional, c.DateOfService.Compact()
	if !h.Asks() && frequency == "1" {
		frequency = "0" // a claim that only asks for a refusal
	}
	w.seg("CLM", c.ClaimID, engine.Dollars(c.TotalCents), "", "", h.BillType+":A:"+frequency, "", c.AssignmentCode, assigns, c.ReleaseCode)
	w.seg("DTP", "434", "RD8", day+"-"+day)
	w.seg("CL1", h.VisitType, h.PointOfOrigin, h.PatientStatus)
	if c.Authorization != "" {
		w.seg("REF", "G1", w.text("authorization number", c.Authorization, 50))
	}
	if frequency == "7" {
		w.seg("REF", "F8", w.text("payer's number for the claim being replaced", c.OriginalNumber, 50))
	}
	if note := strings.TrimSpace(h.Remarks + " " + c.PCSNote + " " + c.Note); note != "" {
		w.seg("NTE", "ADD", w.text("claim note", note, 80))
	}
	for i, d := range c.Diagnoses {
		if i == 0 {
			w.seg("HI", "ABK:"+d)
		}
	}
	if len(c.Diagnoses) > 1 {
		hi := []string{"HI"}
		for _, d := range c.Diagnoses[1:] {
			hi = append(hi, "ABF:"+d)
		}
		w.seg(hi...)
	}
	when := []string{"HI"}
	if c.Accident != nil && !slices.ContainsFunc(h.Occurrences, func(o engine.CodeDate) bool { return o.Code <= "04" }) {
		when = append(when, "BH:05:D8:"+c.Accident.Date.Compact()) // an accident no other insurance covers
	}
	for _, o := range h.Occurrences {
		when = append(when, "BH:"+o.Code+":D8:"+o.Date.Compact())
	}
	if h.PatientStatus == "20" {
		when = append(when, "BH:55:D8:"+c.Patient.DeathDate.Compact())
	}
	if len(when) > 1 {
		w.seg(when...)
	}
	values := []string{"HI", "BE:A0:::" + zip(c.Ambulance.Origin.Address.Zip)[:5]}
	if n := c.Ambulance.PatientsOnBoard; n > 1 {
		values = append(values, fmt.Sprintf("BE:32:::%d", n))
	}
	for _, v := range h.Values {
		values = append(values, "BE:"+v.Code+":::"+engine.Dollars(v.AmountCents))
	}
	w.seg(values...)
	conditions := []string{"HI"}
	for _, c := range h.Conditions {
		conditions = append(conditions, "BG:"+c)
	}
	if len(conditions) > 1 {
		w.seg(conditions...)
	}
	if a := h.Attending; a != nil {
		w.seg("NM1", "71", "1", w.text("attending physician's last name", a.LastName, 60), w.text("attending physician's first name", a.FirstName, 35), "", "", "", "XX", a.NPI)
	}
	w.others(c, assigns)
	for i, l := range c.Lines {
		w.seg("LX", fmt.Sprint(i+1))
		w.seg("SV2", "0540", "HC:"+strings.Join(append([]string{l.HCPCS}, l.Modifiers...), ":"), engine.Dollars(l.ChargeCents), "UN", l.Units.String(), "", refused(h, l))
		w.seg("DTP", "472", "D8", day)
		w.seg("REF", "6R", fmt.Sprintf("%s-%d", c.ClaimID, i+1))
	}
}
