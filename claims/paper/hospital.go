package paper

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"loadedmile/claims/engine"
)

// Entry is one box of the UB-04 and what goes in it.
type Entry struct {
	Box   string `json:"box"` // its number and line, as on the form
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ubLines is how many charges one sheet of the UB-04 holds. Line 23 is the total.
const ubLines = 22

// hospital says what goes in each box of the UB-04. It does not print on the form,
// because the drawing with the exact places is sold and was not read. Boxes and their
// sizes are those of chapter 25 of Medicare's claims manual.
func (f *Form) hospital(c *engine.Claim, o *Office) {
	h := c.Institutional
	put := func(box, name string, size int, value string) {
		if value = strings.TrimSpace(value); value == "" {
			return
		}
		if n := utf8.RuneCountInString(value); n > size {
			f.fail("The %s has %d letters, and box %s has room for %d.", strings.ToLower(name[:1])+name[1:], n, box, size)
		}
		f.Boxes = append(f.Boxes, Entry{box, name, value})
	}
	name := func(p engine.ClaimPerson) string {
		s := f.words("name", p.LastName, "-'") + ", " + f.words("name", p.FirstName, "-'")
		if m := f.words("name", p.MiddleName, ""); m != "" {
			s += " " + m[:1]
		}
		return s
	}
	short := func(d engine.Date) string { // MMDDYY
		if len(d) != 10 {
			return ""
		}
		return string(d[5:7] + d[8:10] + d[2:4])
	}
	a, s := c.Agency, o.Agencies[c.AgencyID]
	if len(digits(s.Phone)) != 10 {
		f.hand("Box 1 also wants the hospital's phone number. It is not on file.")
	}
	put("1, line 1", "Hospital", 25, f.words("hospital's name", first(s.NameOnForm, a.Name), "&-"))
	put("1, line 2", "Hospital's street", 25, f.words("hospital's street", a.Address.Street, "-"))
	put("1, line 3", "Hospital's city", 25, f.words("hospital's city", a.Address.City, "-")+" "+a.Address.State+" "+digits(a.Address.Zip))
	put("1, line 4", "Hospital's phone", 25, digits(s.Phone))
	put("3a", "Patient control number", 24, c.ClaimID)
	put("4", "Type of bill", 4, "0"+h.BillType+c.BillFrequency())
	put("5", "Hospital's tax number", 10, a.TaxID)
	put("6 from", "Statement covers from", 6, short(c.DateOfService))
	put("6 through", "Statement covers through", 6, short(c.DateOfService))
	put("8b", "Patient", 29, name(c.Patient))
	put("9a", "Patient's street", 40, f.words("patient's street", c.Patient.Address.Street, "-"))
	put("9b", "Patient's city", 30, f.words("patient's city", c.Patient.Address.City, "-"))
	put("9c", "Patient's state", 2, c.Patient.Address.State)
	put("9d", "Patient's ZIP code", 9, digits(c.Patient.Address.Zip))
	if b := c.Patient.BirthDate; len(b) == 10 {
		put("10", "Birth date", 8, string(b[5:7]+b[8:10]+b[:4]))
	}
	put("11", "Sex", 1, c.Patient.Sex)
	put("14", "Type of visit", 1, h.VisitType)
	put("15", "Point of origin", 1, h.PointOfOrigin)
	put("17", "Patient status", 2, h.PatientStatus)

	conditions := slices.Sorted(slices.Values(h.Conditions))
	if len(conditions) > 11 {
		f.fail("The claim has %d condition codes, and the form has room for 11.", len(conditions))
	}
	for i, x := range conditions {
		put(strconv.Itoa(18+i), "Condition code", 2, x)
	}
	if x := c.Accident; x != nil && x.Kind == "auto" {
		put("29", "State of the car accident", 2, x.State)
	}
	happened := c.Happened()
	slices.SortStableFunc(happened, func(a, b engine.CodeDate) int { return strings.Compare(a.Code, b.Code) })
	if len(happened) > 8 {
		f.fail("The claim has %d occurrence codes, and the form has room for 8.", len(happened))
	}
	for i, x := range happened { // 31a to 34a, then 31b to 34b
		box := fmt.Sprintf("%d%c", 31+i%4, 'a'+rune(i/4))
		put(box+" code", "Occurrence", 2, x.Code)
		put(box+" date", "Occurrence", 6, short(x.Date))
	}
	type amount struct{ code, value string }
	amounts := []amount{}
	if n := c.Ambulance.PatientsOnBoard; n > 1 {
		amounts = append(amounts, amount{"32", strconv.Itoa(n)})
	}
	for _, x := range h.Values {
		amounts = append(amounts, amount{x.Code, cents(x.AmountCents)})
	}
	if z := digits(c.Ambulance.Origin.Address.Zip); len(z) >= 5 {
		amounts = append(amounts, amount{"A0", z[:5]}) // the pickup
	}
	slices.SortStableFunc(amounts, func(a, b amount) int { return strings.Compare(a.code, b.code) })
	if len(amounts) > 12 {
		f.fail("The claim has %d value codes, and the form has room for 12.", len(amounts))
	}
	for i, x := range amounts { // 39a, 40a, 41a, then 39b
		box := fmt.Sprintf("%d%c", 39+i%3, 'a'+rune(i/3))
		put(box+" code", "Value", 2, x.code)
		what := "Value"
		if !strings.Contains(x.value, ".") {
			what = "Value, left of the cents line"
		}
		put(box+" amount", what, 10, x.value)
	}

	if len(c.Lines) == 0 || len(c.Lines) > ubLines {
		f.fail("The claim has %d lines, and one sheet holds 1 to %d.", len(c.Lines), ubLines)
	}
	refused := int64(0)
	for i, l := range c.Lines {
		box := func(n int) string { return fmt.Sprintf("%d, line %d", n, i+1) }
		put(box(42), "Revenue code", 4, "0540")
		put(box(43), "Description", 24, "AMBULANCE")
		put(box(44), "Procedure code and letters", 14, l.HCPCS+strings.Join(l.Modifiers, ""))
		put(box(45), "Service date", 6, short(c.DateOfService))
		put(box(46), "Units", 7, l.Units.String())
		put(box(47), "Charge", 10, cents(l.ChargeCents))
		if x := h.Refused(l); x != 0 {
			refused += x
			put(box(48), "Not covered", 10, cents(x))
		}
	}
	put("42, line 23", "Total line", 4, "0001")
	put("47, line 23", "Total charge", 10, cents(c.TotalCents))
	if refused != 0 {
		put("48, line 23", "Total not covered", 10, cents(refused))
	}

	payers := append([]engine.ClaimPayer{c.Payer}, c.OtherPayers...)
	slices.SortStableFunc(payers, func(a, b engine.ClaimPayer) int { return strings.Compare(a.Position, b.Position) }) // P, S, T
	if len(payers) > 3 {
		f.fail("The claim names %d payers, and the form has room for 3.", len(payers))
	}
	release, assigns := c.ReleaseCode, "N"
	if c.AssignsBenefit {
		assigns = "Y"
	}
	for i, p := range payers {
		row := string('A' + rune(i))
		put("50"+row, "Payer", 23, f.words("payer's name", p.Name, "&"))
		put("52"+row, "Release of information", 1, release)
		put("53"+row, "Benefits assigned", 1, assigns)
		if p.Adjudication != nil {
			paid := int64(0)
			for _, l := range p.Adjudication.Lines {
				paid += l.PaidCents
			}
			put("54"+row, "Already paid", 10, cents(paid))
		}
		if e := p.Employer; e != nil {
			put("58"+row, "Insured", 25, f.words("employer's name", e.Name, "&"))
			put("59"+row, "Patient is the insured's", 2, "20")
			put("65"+row, "Employer", 25, f.words("employer's name", e.Name, "&"))
		} else {
			put("58"+row, "Insured", 25, name(p.Subscriber))
			put("59"+row, "Patient is the insured's", 2, p.Relationship)
		}
		put("60"+row, "Insured's number", 20, f.number("member ID", first(p.MemberID, p.ClaimNumber)))
		put("62"+row, "Group number", 17, f.number("group number", p.GroupNumber))
		if p.Position == c.Payer.Position {
			put("63"+row, "Authorization", 30, f.number("authorization number", c.Authorization))
			put("64"+row, "Payer's number for the claim being replaced", 26, f.number("payer's claim number", c.OriginalNumber))
		}
	}
	put("56", "Hospital's NPI", 15, a.NPI)
	put("66", "Kind of diagnosis codes", 1, "0") // ICD-10
	for i, d := range c.Diagnoses {
		if box := "67"; i == 0 {
			put(box, "Main diagnosis", 8, strings.ReplaceAll(d, ".", ""))
		} else {
			put(box+string('A'+rune(i-1)), "Other diagnosis", 8, strings.ReplaceAll(d, ".", ""))
		}
	}
	if x := h.Attending; x != nil {
		put("76 NPI", "Attending physician", 11, x.NPI)
		put("76 last", "Attending physician's last name", 16, f.words("physician's name", x.LastName, "-'"))
		put("76 first", "Attending physician's first name", 12, f.words("physician's name", x.FirstName, "-'"))
	}
	f.remarks(strings.Join(strings.Fields(h.Remarks+" "+c.PCSNote+" "+c.Note), " "), put)
	if a.Taxonomy != "" {
		put("81a", "Code for the kind of number", 2, "B3")
		put("81a, second part", "Hospital's taxonomy code", 10, a.Taxonomy)
	}

	f.before(c, c.Payer.Kind == engine.Medicare)
	if c.Payer.Kind == engine.Medicare {
		f.hand("Medicare takes paper only from hospitals that it lets off electronic claims, such as those with fewer than 25 full-time employees.")
	}
	if to, ok := o.Payers[c.Payer.OfficeAllyID]; ok && to.Name != "" && to.Street != "" {
		f.hand("Mail it to %s.", strings.Join(slices.DeleteFunc([]string{to.Name, to.Street, to.Second, to.City + ", " + to.State + " " + to.Zip}, func(s string) bool { return s == "" }), ", "))
	} else {
		f.fail("There is no full mailing address for paper claims to %s (%s).", c.Payer.Name, c.Payer.OfficeAllyID)
	}
	f.hand("Write or type each value into its box on the UB-04. Ask the payer whether it wants its own number in box 51.")
	if c.TestData {
		f.hand("This claim is made-up test data. Do not mail it.")
	}
	f.finish()
}

// remarks fills the four lines of box 80, breaking between words.
func (f *Form) remarks(s string, put func(string, string, int, string)) {
	sizes, line, n := []int{21, 26, 26, 26}, "", 0
	flush := func() {
		if line != "" {
			if n >= len(sizes) {
				f.fail("The remarks do not fit in box 80.")
			} else {
				put(fmt.Sprintf("80, line %d", n+1), "Remarks", sizes[n], line)
			}
			n, line = n+1, ""
		}
	}
	for _, w := range strings.Fields(f.words("remarks", s, "-")) {
		if n < len(sizes) && line != "" && len(line)+1+len(w) > sizes[n] {
			flush()
		}
		line = strings.TrimSpace(line + " " + w)
	}
	flush()
}

func cents(n int64) string { return fmt.Sprintf("%d.%02d", n/100, n%100) }

// Sheet writes the boxes as plain text, for a person to copy from.
func (f *Form) Sheet() string {
	var b strings.Builder
	fmt.Fprintf(&b, "UB-04 for claim %s, trip %s\n\n", f.ClaimID, f.TripID)
	wide := 0
	for _, x := range f.Boxes {
		wide = max(wide, len(x.Box))
	}
	for _, x := range f.Boxes {
		fmt.Fprintf(&b, "%-*s  %-44s %s\n", wide, x.Box, x.Name, x.Value)
	}
	b.WriteString("\nBoxes that are not listed stay empty.\n\nBefore it goes in the mail:\n")
	for _, x := range f.ByHand {
		b.WriteString("- " + x + "\n")
	}
	return b.String()
}
