package paper

import (
	"fmt"
	"strings"

	"loadedmile/claims/engine"
)

// Office is what the claims do not carry: where payers get their mail, and who
// signs for the agency.
type Office struct {
	Offset Offset             `json:"offset"` // lines the print up with the form on one printer
	Payers map[string]Address `json:"payers"` // by office_ally_payer_id
	// Agencies says who signs, by agency_id.
	Agencies map[string]Signer `json:"agencies"`
}

// Mail finds where a payer's paper claims go.
func (o *Office) Mail(payerID string) (Address, bool) {
	for id, a := range o.Payers {
		if engine.PayerID(id) == engine.PayerID(payerID) {
			return a, true
		}
	}
	return Address{}, false
}

// Address is a payer's address for paper claims.
type Address struct {
	Name   string `json:"name"`
	Street string `json:"street"`
	Second string `json:"second_line,omitempty"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

// Signer is the agency's side of box 31 and its phone number.
type Signer struct {
	Phone           string `json:"phone"`
	SignatureOnFile bool   `json:"signature_on_file"`      // the billing office keeps a letter from the agency that allows it
	NameOnForm      string `json:"name_on_form,omitempty"` // for box 33, when the agency's name is longer than the box
}

// Form is one claim on paper.
type Form struct {
	ClaimID  string        `json:"claim_id"`
	AgencyID string        `json:"agency_id"`
	TripID   string        `json:"trip_id"`
	Pages    []Page        `json:"pages"`
	Boxes    []Entry       `json:"boxes,omitempty"` // a hospital's claim: what goes where on the UB-04. Then there are no pages
	ByHand   []string      `json:"by_hand"`         // what a person must still write, sign or attach
	Errors   []string      `json:"errors"`          // why it cannot be printed. Then there are no pages
	Claim    *engine.Claim `json:"claim"`           // as printed
}

type page struct {
	Page
	f *Form
}

func (f *Form) fail(format string, a ...any) { f.Errors = append(f.Errors, fmt.Sprintf(format, a...)) }
func (f *Form) hand(format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	for _, x := range f.ByHand {
		if x == s {
			return
		}
	}
	f.ByHand = append(f.ByHand, s)
}

var plain = strings.NewReplacer("Á", "A", "À", "A", "Â", "A", "Ä", "A", "Ã", "A", "É", "E", "È", "E", "Ê", "E", "Ë", "E", "Í", "I", "Ì", "I", "Î", "I", "Ï", "I", "Ó", "O", "Ò", "O", "Ô", "O", "Ö", "O", "Õ", "O", "Ú", "U", "Ù", "U", "Û", "U", "Ü", "U", "Ñ", "N", "Ç", "C", "’", "'", "–", "-")

// words writes capitals without punctuation, as the form wants. keep lists the
// marks that may stay. A mark that parts two words becomes a space, and the
// point in 2.5 and the slash in 1/2 stay, so that no number changes.
func (f *Form) words(what, s, keep string) string {
	in := []rune(plain.Replace(strings.ToUpper(s)))
	at := func(i int, ok func(rune) bool) bool { return i >= 0 && i < len(in) && ok(in[i]) }
	letter := func(r rune) bool { return r >= 'A' && r <= 'Z' }
	digit := func(r rune) bool { return r >= '0' && r <= '9' }
	var out strings.Builder
	for i, r := range in {
		inNumber := at(i-1, digit) && at(i+1, digit)
		switch {
		case letter(r), digit(r), r < 128 && strings.ContainsRune(keep, r), inNumber && (r == '.' || r == '/'):
			out.WriteRune(r)
		case r >= 128:
			f.fail("The %s has a character the form cannot carry: %q.", what, r)
		case r == '\'', r == ',' && inNumber, r == '.' && !(at(i-2, letter) && at(i-1, letter)): // O'NEIL, 1,200 and U.S.
		default:
			out.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

// number is a policy, group or authorization number, which takes no spaces.
func (f *Form) number(what, s string) string {
	return strings.ReplaceAll(f.words(what, s, ""), " ", "")
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

// name is "LAST, FIRST, M".
func (f *Form) name(p engine.ClaimPerson) string {
	s := f.words("name", p.LastName, "-'") + ", " + f.words("name", p.FirstName, "-'")
	if m := f.words("name", p.MiddleName, ""); m != "" {
		s += ", " + m[:1]
	}
	return s
}

func money(cents int64) string { return fmt.Sprintf("%d %02d", cents/100, cents%100) }

// Fill puts a checked claim on the form. filed is the day it is printed.
func Fill(c *engine.Claim, o *Office, filed engine.Date) *Form {
	f := &Form{ClaimID: c.ClaimID, AgencyID: c.AgencyID, TripID: c.TripID, Pages: []Page{}, ByHand: []string{}, Errors: []string{}, Claim: c}
	medicare, medicaid := c.Payer.Kind == engine.Medicare, c.Payer.Kind == engine.TexasMedicaid || c.Payer.Kind == engine.OtherMedicaid
	if c.Institutional != nil {
		f.hospital(c, o)
		return f
	}
	n := (len(c.Lines) + linesOnPage - 1) / linesOnPage
	if n == 0 {
		f.fail("The claim has no lines.")
	}
	if medicare {
		f.hand("Medicare takes paper only from agencies that it lets off electronic claims, such as those with fewer than 10 full-time employees.")
	}
	if c.TestData {
		f.hand("This claim is made-up test data. Do not mail it.")
	}
	for i := range n {
		p := &page{f: f}
		f.top(p, c, o)
		f.patient(p, c, medicare, medicaid)
		f.others(p, c, medicare, medicaid)
		f.accident(p, c)
		f.middle(p, c, medicare)
		f.lines(p, c, i)
		f.bottom(p, c, o, filed, medicare)
		if n > 1 {
			p.put("page", fmt.Sprintf("PAGE %02d OF %02d", i+1, n))
		}
		if i < n-1 {
			p.put("28", "CONTINUE")
		} else {
			p.right("28", money(c.TotalCents))
			f.paid(p, c, medicare)
		}
		f.Pages = append(f.Pages, p.Page)
	}
	f.finish()
	return f
}

// finish leaves nothing to print when anything is wrong.
func (f *Form) finish() {
	if len(f.Errors) == 0 {
		return
	}
	seen, once := map[string]bool{}, []string{}
	for _, e := range f.Errors {
		if !seen[e] {
			seen[e], once = true, append(once, e)
		}
	}
	f.Errors, f.Pages, f.Boxes = once, []Page{}, nil
}

func (f *Form) top(p *page, c *engine.Claim, o *Office) {
	a, ok := o.Mail(c.Payer.OfficeAllyID)
	if !ok || a.Name == "" || a.Street == "" || a.City == "" || len(a.State) != 2 || (len(digits(a.Zip)) != 5 && len(digits(a.Zip)) != 9) {
		f.fail("There is no full mailing address for paper claims to %s (%s).", c.Payer.Name, c.Payer.OfficeAllyID)
		return
	}
	p.put("payer name", f.words("payer's name", a.Name, "&"))
	p.put("payer street", f.words("payer's address", a.Street, ""))
	p.put("payer second line", f.words("payer's address", a.Second, ""))
	p.put("payer city", f.words("payer's city", a.City, "")+" "+strings.ToUpper(a.State)+" "+digits(a.Zip))
}

func (f *Form) patient(p *page, c *engine.Claim, medicare, medicaid bool) {
	box := "1 Other"
	switch {
	case medicare:
		box = "1 Medicare"
	case medicaid:
		box = "1 Medicaid"
	case c.Payer.Kind == engine.Tricare:
		box = "1 TRICARE"
	case c.Payer.Kind == engine.Commercial && c.Payer.GroupNumber != "":
		box = "1 Group Health Plan"
	}
	p.put(box, "X")
	p.put("1a", f.number("member ID", c.Payer.MemberID))
	pt := c.Patient
	p.put("2", f.name(pt))
	f.day(p, "3", pt.BirthDate, true)
	f.sex(p, "3", pt.Sex)
	p.put("5", f.words("patient's address", pt.Address.Street, ""))
	p.put("5 city", f.words("patient's city", pt.Address.City, ""))
	p.put("5 state", pt.Address.State)
	p.put("5 ZIP", digits(pt.Address.Zip))
}

func (f *Form) day(p *page, box string, d engine.Date, long bool) {
	s := strings.Split(string(d), "-")
	if len(s) != 3 {
		f.fail("Box %s needs a date.", box)
		return
	}
	if !long {
		s[0] = s[0][2:]
	}
	p.put(box+" month", s[1])
	p.put(box+" day", s[2])
	p.put(box+" year", s[0])
}

func (f *Form) sex(p *page, box, sex string) {
	if sex == "M" || sex == "F" {
		p.put(box+" "+sex, "X") // unknown is left blank
	}
}

// others fills 4, 6, 7, 9 and 11: who holds the policy, and who else pays.
// before lists the payers that went first, and asks for the papers that show it.
func (f *Form) before(c *engine.Claim, medicare bool) []engine.ClaimPayer {
	var before []engine.ClaimPayer // payers that went first
	names := []string{}            // those with a statement of their own
	for _, x := range c.OtherPayers {
		switch d := x.PhoneDenial; {
		case x.Adjudication != nil:
			names = append(names, x.Name)
		case d != nil:
			f.hand("Attach a signed note: %s denied this trip by phone on %s. Say who said it (%s), the phone number and the reason (%s).", x.Name, d.On, d.SpokeWith, d.Reason)
		case x.BilledOn != "" && medicare:
			f.hand("Attach a signed statement: %s was billed on %s and has not answered in 120 days. Medicare pays on the condition that it gets the money back.", x.Name, x.BilledOn)
		case x.BilledOn != "":
			f.hand("Attach a signed statement: %s was billed on %s and has not answered in 110 days. Ask for the 110-day rule."+map[bool]string{true: " If it was billed for the trips of this day on different days, give each one."}[len(c.Trips) > 1], x.Name, x.BilledOn)
		default:
			continue
		}
		before = append(before, x)
	}
	if len(names) > 0 {
		f.hand("Attach the payment statement or denial from %s.", strings.Join(names, " and "))
	}
	return before
}

func (f *Form) others(p *page, c *engine.Claim, medicare, medicaid bool) {
	insured := func(x engine.ClaimPayer) {
		p.put("4", f.name(x.Subscriber))
		p.put(map[string]string{"18": "6 Self", "01": "6 Spouse", "19": "6 Child"}[x.Relationship]+strings.Repeat("6 Other", b2i(x.Relationship != "18" && x.Relationship != "01" && x.Relationship != "19")), "X")
		a := x.Subscriber.Address
		p.put("7", f.words("policy holder's address", a.Street, ""))
		p.put("7 city", f.words("policy holder's city", a.City, ""))
		p.put("7 state", a.State)
		p.put("7 ZIP", digits(a.Zip))
	}
	before := f.before(c, medicare)
	if len(before) > 1 {
		f.hand("Two payers went first, and the form has room for one. Check boxes 9 to 11 by hand.")
	}
	switch {
	case medicare && len(before) == 0:
		p.put("11", "NONE")
	case medicare:
		x := before[0]
		insured(x)
		p.put("11", f.number("policy number", first(x.GroupNumber, x.MemberID)))
		if x.Relationship != "18" {
			f.day(p, "11a", x.Subscriber.BirthDate, true)
			f.sex(p, "11a", x.Subscriber.Sex)
		}
		p.put("11c", f.words("payer's name", x.Name, "&"))
	case medicaid:
		if len(before) > 0 { // who paid, and when
			who, on := f.words("payer's name", before[0].Name, "&"), ""
			if a := before[0].Adjudication; a != nil && len(a.Date) == 10 {
				on = " " + string(a.Date[5:7]+a.Date[8:10]+a.Date[:4])
			}
			if len(who+on) > spots["11"].width && len(on) > 0 {
				who = strings.TrimSpace(who[:spots["11"].width-len(on)])
			}
			p.put("11", who+on)
		}
	default:
		if e := c.Payer.Employer; e != nil {
			p.put("4", f.words("employer's name", e.Name, "&"))
			p.put("6 Other", "X")
			p.put("7", f.words("employer's address", e.Address.Street, ""))
			p.put("7 city", f.words("employer's city", e.Address.City, ""))
			p.put("7 state", e.Address.State)
			p.put("7 ZIP", digits(e.Address.Zip))
		} else if c.Payer.Kind == engine.WorkersComp {
			f.hand("Boxes 4 and 7 want the employer's name and address. The claim does not have them.")
		} else {
			insured(c.Payer)
			f.day(p, "11a", c.Payer.Subscriber.BirthDate, true)
			f.sex(p, "11a", c.Payer.Subscriber.Sex)
		}
		n, group := f.number("insurer's claim number", c.Payer.ClaimNumber), f.number("group number", c.Payer.GroupNumber)
		if c.Payer.Kind == engine.WorkersComp && n != "" { // Texas looks for it here
			group = n
		}
		p.put("11", group)
		if n != "" {
			p.put("11b qualifier", "Y4")
			p.put("11b", n)
		}
		p.put("11c", f.words("plan's name", c.Payer.Name, "&"))
		if len(c.OtherPayers) == 0 {
			p.put("11d NO", "X")
			break
		}
		x := c.OtherPayers[0]
		if len(before) > 0 {
			x = before[0]
		}
		p.put("11d YES", "X")
		p.put("9", f.name(x.Subscriber))
		p.put("9a", f.number("other policy number", first(x.GroupNumber, x.MemberID)))
		p.put("9d", f.words("other plan's name", x.Name, "&"))
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (f *Form) accident(p *page, c *engine.Claim) {
	yes := map[string]string{"work": "10a", "auto": "10b", "other": "10c"}
	kind := ""
	if c.Accident != nil {
		kind = yes[c.Accident.Kind]
	}
	for _, b := range []string{"10a", "10b", "10c"} {
		if b == kind {
			p.put(b+" YES", "X")
		} else {
			p.put(b+" NO", "X")
		}
	}
	if kind == "10b" {
		p.put("10b state", c.Accident.State)
	}
	if c.Accident != nil {
		f.day(p, "14", c.Accident.Date, false)
		p.put("14 qualifier", "431")
	}
	// Medicare wants box 15 empty, and Texas Medicaid's list does not have 15 or 18.
	if c.Payer.Kind == engine.Medicare || c.Payer.Kind == engine.TexasMedicaid {
		return
	}
	if c.Accident != nil {
		f.day(p, "15", c.Accident.Date, false)
		p.put("15 qualifier", "439")
	}
	if c.AdmittedOn != "" {
		f.day(p, "18", c.AdmittedOn, false)
	}
}

func (f *Form) middle(p *page, c *engine.Claim, medicare bool) {
	const onFile = "SIGNATURE ON FILE"
	if c.ReleaseCode == "Y" {
		p.put("12", onFile)
	} else {
		f.hand("Box 12: no signed release is on record for this patient. Write why, or leave it blank.")
	}
	if c.AssignsBenefit {
		p.put("13", onFile)
	}
	f.note(p, c)
	p.put("21 indicator", "0")
	for i, d := range c.Diagnoses {
		if i < 12 {
			p.put("21"+string(rune('A'+i)), d)
		}
	}
	if c.Frequency == "7" {
		if medicare {
			f.fail("Medicare takes no replacement claims.")
		}
		p.put("22", "7")
		p.put("22 original number", f.number("payer's claim number", c.OriginalNumber))
	}
	// Box 23: Medicare wants the pickup ZIP there, everyone else the authorization.
	zips, auths := map[string]bool{}, map[string]bool{}
	rides := c.Trips
	if len(rides) == 0 {
		rides = []engine.ClaimTrip{{Ambulance: c.Ambulance, Authorization: c.Authorization}}
	}
	for _, t := range rides {
		zips[digits(t.Ambulance.Origin.Address.Zip)], auths[t.Authorization] = true, true
	}
	switch {
	case medicare && c.Authorization != "":
		f.fail("Medicare wants the pickup ZIP code in box 23, and this trip also has authorization %s. The form has one box for both, so this claim cannot go on paper.", c.Authorization)
	case medicare && len(zips) > 1:
		f.fail("The trips on this claim start in different ZIP codes, and Medicare wants a paper claim for each.")
	case medicare:
		p.put("23", digits(c.Ambulance.Origin.Address.Zip))
	case len(auths) > 1:
		f.fail("The trips on this claim have different authorizations, and the form has room for one.")
	default:
		p.put("23", f.number("authorization", c.Authorization))
	}
}

// note fills box 19 with the claim note. It starts with NTE and its kind.
func (f *Form) note(p *page, c *engine.Claim) {
	said := ""
	switch {
	case c.PCSNote != "":
		said = "NTECER" + f.words("note", c.PCSNote, "")
	case c.Note != "":
		said = "NTEADD" + f.words("note", c.Note, "")
	}
	for i, t := range c.Trips {
		if i > 0 && t.Note != "" {
			said += strings.Repeat(" ", 3*b2i(said != "")) + "NTEADD" + f.words("note", t.Note, "")
		}
	}
	line, line1 := spots["19"].width, spots["19 first line"].width
	if len(said) <= line {
		p.put("19", said)
		return
	}
	cut := strings.LastIndex(said[:min(line1+1, len(said))], " ")
	if cut <= 0 || len(said)-cut-1 > line {
		f.fail("The claim note does not fit in box 19: %s", said)
		return
	}
	p.put("19 first line", said[:cut])
	p.put("19", said[cut+1:])
}

func (f *Form) lines(p *page, c *engine.Claim, sheet int) {
	pointers, urgent := map[string][]int{}, map[string]bool{"": c.Ambulance.Emergency}
	for _, t := range c.Trips {
		pointers[t.TripID], urgent[t.TripID] = t.Diagnoses, t.Ambulance.Emergency
	}
	for i := range linesOnPage {
		k := sheet*linesOnPage + i
		if k >= len(c.Lines) {
			return
		}
		l, at := c.Lines[k], fmt.Sprintf("24.%d ", i+1)
		f.day(p, at+"from", c.DateOfService, false)
		f.day(p, at+"to", c.DateOfService, false)
		if c.Payer.Kind == engine.TexasMedicaid {
			p.put(at+"B", "9") // on paper it does not take the national code (ambulance handbook, 2.4.4.1)
		} else {
			p.put(at+"B", "41") // an ambulance on land
		}
		// Medicare does not read this box, and Texas Medicaid uses it for checkups.
		if urgent[l.TripID] && c.Payer.Kind != engine.Medicare && c.Payer.Kind != engine.TexasMedicaid {
			p.put(at+"C", "Y")
		}
		p.put(at+"D", l.HCPCS)
		if len(l.Modifiers) > 4 {
			f.fail("Line %d has more than four modifiers.", k+1)
			continue
		}
		for j, m := range l.Modifiers {
			p.put(at+fmt.Sprintf("modifier %d", j+1), m)
		}
		to := pointers[l.TripID]
		if len(to) == 0 {
			for j := range min(4, len(c.Diagnoses)) {
				to = append(to, j+1)
			}
		}
		letters := ""
		for _, n := range to {
			letters += string(rune('A' + n - 1))
		}
		p.put(at+"E", letters)
		p.right(at+"F", money(l.ChargeCents))
		p.put(at+"G", l.Units.String())
		if c.Payer.Kind == engine.TexasMedicaid && c.Agency.Taxonomy != "" {
			p.put(at+"I", "ZZ")
			p.put(at+"J", c.Agency.Taxonomy)
			p.put(at+"J NPI", c.Agency.NPI)
		}
	}
}

func (f *Form) paid(p *page, c *engine.Claim, medicare bool) {
	sum := c.PatientPaid
	for _, x := range c.OtherPayers {
		if x.Adjudication != nil && !medicare { // which wants only what the patient paid
			for _, l := range x.Adjudication.Lines {
				sum += l.PaidCents
			}
		}
	}
	if sum > 0 {
		p.right("29", money(sum))
	}
}

func (f *Form) bottom(p *page, c *engine.Claim, o *Office, filed engine.Date, medicare bool) {
	a := c.Agency
	p.put("25", digits(a.TaxID))
	p.put("25 EIN", "X")
	p.put("26", c.ClaimID)
	if c.AssignmentCode == "A" {
		p.put("27 YES", "X")
	} else {
		p.put("27 NO", "X")
	}
	s := o.Agencies[c.AgencyID]
	if s.SignatureOnFile {
		p.put("31", "SIGNATURE ON FILE")
		if len(filed) == 10 {
			p.put("31 date", string(filed[5:7])+" "+string(filed[8:10])+" "+string(filed[2:4]))
		}
	} else {
		f.hand("Box 31: someone from %s must sign and date the form.", a.Name)
	}
	if ph := digits(s.Phone); len(ph) == 10 {
		p.put("33 area code", ph[:3])
		p.put("33 phone", ph[3:])
	} else {
		f.hand("Box 33: there is no ten-digit phone number for %s.", a.Name)
	}
	city := func(what, box string, x engine.Address) string {
		z, start := digits(x.Zip), f.words(what, x.City, "")+" "+x.State+" "
		if len(start+z) > spots[box].width && len(z) == 9 {
			z = z[:5] // the last four digits are left out before anything else is
			if box == "33 city" && c.Payer.Kind == engine.TexasMedicaid {
				f.hand("Box 33: Texas Medicaid wants all nine digits of the agency's ZIP code (%s), and the line has no room. Write them in.", x.Zip)
			}
		}
		return start + z
	}
	name := f.words("agency's name", a.Name, "&")
	if s.NameOnForm != "" {
		name = f.words("agency's name on the form", s.NameOnForm, "&")
	}
	if w := spots["33 name"].width; len(name) > w {
		f.fail("The agency's name has %d characters, and box 33 has room for %d. Add name_on_form to the office file, the way the payer has the agency on record.", len(name), w)
		name = ""
	}
	p.put("33 name", name)
	p.put("33 street", f.words("agency's address", a.Address.Street, ""))
	p.put("33 city", city("agency's city", "33 city", a.Address))
	p.put("33a", a.NPI)
	if a.Taxonomy != "" {
		p.put("33b", "ZZ"+a.Taxonomy)
	}
	// Box 32: Texas Medicaid wants the hospital the patient went to. Medicare
	// wants where the service was given, which for a ride starts at the pickup.
	at := c.Ambulance.Origin
	if !medicare && c.Ambulance.Transported {
		at = c.Ambulance.Destination
	}
	if npi := c.Ambulance.Destination.NPI; c.Payer.Kind == engine.TexasMedicaid && engine.IsHospital(at.Kind) && engine.NPIValid(npi) {
		p.put("32a", npi)
	} else if c.Payer.Kind == engine.TexasMedicaid && engine.IsHospital(at.Kind) {
		f.hand("Box 32a: Texas Medicaid wants the hospital's NPI. The claim does not have it.")
	}
	fits := func(s string) string { // a long place name may be cut; its address may not
		if w := spots["32 name"].width; len(s) > w {
			return strings.TrimSpace(s[:w])
		}
		return s
	}
	p.put("32 name", fits(f.words("place", at.Name, "&")))
	p.put("32 street", f.words("place's address", at.Address.Street, ""))
	p.put("32 city", city("place's city", "32 city", at.Address))
}
