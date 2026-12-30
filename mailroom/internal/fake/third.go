package fake

import (
	"fmt"
	"sort"
	"strings"

	"loadedmile/mailroom/internal/match"
)

// The third set. Written last, after all reading rules were finished, with
// layouts and wording in neither of the first two sets. The rules were run on
// it once and not changed afterwards. Its result is the fairest guess at how
// the mailroom does on a paper it has never seen.

var thirdLooks = []look{{"serif", "serifb", 30, 0}, {"dejavu", "dejavub", 24, 0}, {"sans", "sansb", 28, 0}, {"mono", "monob", 26, 0}, {"go", "gob", 25, 0}}

func thirdRecipes() []recipe {
	pq := []string{"P", "Q"}
	return []recipe{
		{"pcs", (*maker).pcs3, pq, []string{"plain", "plain", "unsigned", "plain", "undated", "plain"}},
		{"authorization", (*maker).authorization3, pq, []string{"plain", "plain", "plain", "denied"}},
		{"face_sheet", (*maker).faceSheet3, pq, []string{"plain", "plain", "stranger", "plain"}},
		{"payment_statement", (*maker).statement3, pq, []string{"plain", "plain", "single", "bad_total"}},
		{"denial_letter", (*maker).denial3, pq, []string{"plain", "stated", "plain", "no_deadline", "receipt"}},
		{"records_request", (*maker).request3, pq, []string{"plain", "attorney", "plain", "everything", "plain"}},
		{"insurance_card", (*maker).card3, pq, []string{"plain", "plain", "new_id"}},
		{"check", (*maker).check3, pq, []string{"plain", "plain", "unsigned", "amounts_differ", "plain"}},
		{"legal_letter", (*maker).legal3, pq, []string{"plain"}},
		{"other", (*maker).other3, pq, []string{"plain"}},
	}
}

func (m *maker) pcs3(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("pcs", t)
	nm, dob := m.patient(d, t)
	doc := Doctors[r.IntN(4)]
	signed := on(t.ServiceDate).AddDate(0, 0, -r.IntN(3))
	d.set("service_date", t.ServiceDate)
	d.set("origin", t.Origin)
	d.set("destination", t.Destination)
	d.set("signer_name", doc)
	d.Signed = "yes"
	switch kase {
	case "unsigned":
		d.Signed = "no"
		d.person("unsigned")
	case "undated":
		d.person("signature_not_dated")
	default:
		d.set("signature_date", signed.Format(day))
	}
	c := d.page()
	if layout == "P" { // a facility's own one-page form, questions with yes and no
		c.Text(130, 110, l.bold, 32, t.Origin)
		c.Text(130, 155, l.reg, 26, "Request and Certification for Ambulance Service")
		c.Line(3, 130, 180, 1570, 180)
		y := c.form(l, 130, 240, 1440, [][]cell{
			{{"Resident", "patient_name", nm}, {"Birthdate", "patient_dob", dob}},
			{{"Date of trip", "service_date", m.date(t.ServiceDate)}, {"Going to", "destination", t.Destination}},
			{{"Leaving from", "origin", t.Origin}},
		})
		for _, q := range []string{"Can the resident walk or stand without help?", "Can the resident sit safely in a wheelchair for the ride?", "Would travel by car or van put the resident at risk?"} {
			c.Text(130, y+20, l.reg, l.size, q)
			c.Text(1250, y+20, l.reg, l.size, "Yes      No")
			x := 1250 + width(l.reg, l.size, "Yes      ")
			if strings.HasPrefix(q, "Would") {
				x = 1250
			}
			c.Line(2.5, x-8, y-12, x+60, y-12, x+60, y+30, x-8, y+30, x-8, y-12)
			y += 58
		}
		y = c.Para(130, y+40, 1440, l.reg, l.size, "Reason an ambulance is needed: "+pick(r, pcsReasons))
		y = c.Para(130, y+20, 1440, l.reg, l.size, "My signature certifies that this patient's condition makes ambulance travel medically necessary.")
		y += 110
		c.Text(130, y, l.reg, l.size, "Attending physician:")
		x := 140 + width(l.reg, l.size, "Attending physician:")
		c.Line(2, x, y+4, x+560, y+4)
		if kase != "unsigned" {
			c.Sign(r, x+60, y, 340)
		}
		c.Fact("signer_name", x+20, y+42, l.reg, l.size*0.9, doc)
		c.Text(1130, y, l.reg, l.size, "Date:")
		c.Line(2, 1210, y+4, 1560, y+4)
		if _, ok := d.Facts["signature_date"]; ok {
			c.Fact("signature_date", 1220, y-4, l.reg, l.size, signed.Format("1/2/2006"))
		}
		return d
	}
	// A letter on the doctor's paper.
	c.Center(110, l.bold, 34, doc)
	c.Center(152, l.reg, 24, "Internal Medicine    Fennmoor, TX 77041")
	if _, ok := d.Facts["signature_date"]; ok {
		c.Fact("signature_date", 130, 250, l.reg, l.size, signed.Format("January 2, 2006"))
	}
	y := c.Para(130, 330, 1440, l.reg, l.size, "RE: {patient_name|"+natural(t.Patient.Name)+"}, date of birth {patient_dob|"+dob+"}")
	y = c.Para(130, y+20, 1440, l.reg, l.size, "To whom it may concern:")
	y = c.Para(130, y+20, 1440, l.reg, l.size, "This letter is my physician certification statement for the ambulance transport of the above patient on {service_date|"+m.date(t.ServiceDate)+"} from {origin|"+t.Origin+"} to {destination|"+t.Destination+"}. "+pick(r, pcsReasons)+" Any other way of travel would endanger the patient's health.")
	y += 140
	c.Line(2, 130, y, 760, y)
	if kase != "unsigned" {
		c.Sign(r, 180, y-4, 360)
	}
	c.Fact("signer_name", 130, y+36, l.reg, l.size, doc)
	c.Text(130, y+72, l.reg, l.size*0.85, "Signature of attending physician")
	return d
}

func (m *maker) authorization3(layout, kase string) *Doc {
	l := m.l
	t := m.trip(m.single)
	d := m.new("authorization", t)
	nm, dob := m.patient(d, t)
	from := on(t.ServiceDate).AddDate(0, 0, -1)
	to := from.AddDate(0, 0, 13)
	d.set("payer_name", t.Payer)
	d.set("auth_number", t.AuthNumber)
	d.set("member_id", t.MemberID)
	d.set("valid_from", from.Format(day))
	d.set("valid_to", to.Format(day))
	d.set("service_code", "A0428")
	if kase == "denied" {
		d.person("not_approved")
	}
	c := d.page()
	if layout == "P" { // printed from a payer's web portal
		c.Text(130, 90, l.reg, 22, "Provider Portal  >  Referrals and Authorizations  >  Detail")
		c.Text(130, 160, l.bold, 38, t.Payer)
		c.Text(130, 215, l.bold, 30, "Service Request Detail")
		status := "Certified in Total"
		if kase == "denied" {
			status = "Denied"
		}
		c.form(look{l.reg, l.bold, l.size, 2}, 130, 300, 1200, [][]cell{
			{{"Certification Number", "auth_number", t.AuthNumber}},
			{{"Status", "", status}},
			{{"Patient", "patient_name", nm}},
			{{"Patient DOB", "patient_dob", dob}},
			{{"Member Number", "member_id", t.MemberID}},
			{{"Service Type", "", "Ambulance, ground, non-emergency"}},
			{{"Procedure", "service_code", "A0428"}},
			{{"Begin Date", "valid_from", from.Format("01/02/2006")}},
			{{"End Date", "valid_to", to.Format("01/02/2006")}},
			{{"Rendering Provider", "", m.agency(t.AgencyID)}},
		})
		return d
	}
	c.head(l, t.Payer, "Medical Management", true)
	c.Center(260, l.bold, 32, "Authorization for Ambulance Services")
	yes, no := "X", " "
	if kase == "denied" {
		yes, no = " ", "X"
	}
	c.Text(130, 340, l.reg, l.size, "[ "+yes+" ] Approved as requested")
	if kase == "denied" {
		c.Text(130, 390, l.reg, l.size, "[ "+no+" ] Not approved. A separate notice will follow.")
	}
	y := c.form(l, 130, 470, 1440, [][]cell{
		{{"Covered Person", "patient_name", nm}, {"Date of Birth", "patient_dob", dob}},
		{{"Health Plan ID", "member_id", t.MemberID}, {"Auth ID", "auth_number", t.AuthNumber}},
		{{"HCPCS", "service_code", "A0428"}, {"Trips Allowed", "", "1"}},
	})
	c.Para(130, y+20, 1440, l.reg, l.size, "Dates approved: {valid_from|"+from.Format("Jan 2, 2006")+"} thru {valid_to|"+to.Format("Jan 2, 2006")+"}")
	return d
}

func (m *maker) faceSheet3(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(func(t *match.Trip) bool {
		return m.single(t) && strings.Contains(strings.Join(Hospitals, "|"), t.Destination)
	})
	d := m.new("face_sheet", t)
	name, dob, mem := t.Patient.Name, t.Patient.DOB, t.MemberID
	if kase == "stranger" {
		d.Trip, name, dob, mem = nil, "Marchbanks, Eleanora", "1939-06-21", "0JK70211946"
		d.person("no_match")
	}
	mrn := digits(r, 8)
	d.set("patient_name", name)
	d.set("patient_dob", dob)
	d.set("facility_name", t.Destination)
	d.set("medical_record_number", mrn)
	d.set("admit_date", t.ServiceDate)
	d.set("payer_name", t.Payer)
	d.set("member_id", mem)
	c := d.page()
	if layout == "P" { // dense, two columns, labels in small type before values
		c.Center(100, l.bold, 32, t.Destination)
		c.Center(140, l.bold, 26, "PATIENT INFORMATION RECORD")
		c.form(l, 130, 230, 1440, [][]cell{
			{{"Name", "patient_name", name}, {"Med Rec Num", "medical_record_number", mrn}},
			{{"DOB", "patient_dob", m.date(dob)}, {"Encounter", "", digits(r, 10)}},
			{{"Admitted", "admit_date", m.date(t.ServiceDate)}, {"Service", "", "Observation"}},
			{{"Race", "", "Declined"}, {"Language", "", "English"}},
			{{"Contact", "", "Daughter (713) 555-0107"}, {"Religion", "", "None given"}},
			{{"Primary Insurance", "payer_name", t.Payer}},
			{{"Insurance ID", "member_id", mem}, {"Plan Type", "", "Managed care"}},
			{{"Admitting MD", "", pick(r, Doctors)}},
		})
		return d
	}
	c.Text(130, 110, l.bold, 34, t.Destination)
	c.Text(130, 150, l.reg, 24, "Admitting and Registration    Face Sheet")
	y := c.form(look{l.reg, l.bold, l.size, 1}, 130, 230, 1440, [][]cell{
		{{"PATIENT NAME (LAST, FIRST)", "patient_name", strings.ToUpper(name)}, {"HOSPITAL NO.", "medical_record_number", mrn}},
		{{"DATE OF BIRTH", "patient_dob", on(dob).Format("01/02/2006")}, {"ADMIT DATE", "admit_date", on(t.ServiceDate).Format("01/02/2006")}, {"DISCHARGE", "", ""}},
		{{"HOME PHONE", "", "(713) 555-0128"}, {"MARITAL STATUS", "", "Widowed"}, {"SEX", "", "F"}},
	})
	c.form(look{l.reg, l.bold, l.size, 1}, 130, y+60, 1440, [][]cell{
		{{"PRIMARY INSURANCE CARRIER", "payer_name", t.Payer}, {"POLICY / ID NUMBER", "member_id", mem}},
		{{"SECONDARY INSURANCE CARRIER", "", "NONE"}, {"POLICY / ID NUMBER", "", ""}},
	})
	return d
}

func (m *maker) statement3(layout, kase string) *Doc {
	r, l := m.r, m.l
	t0 := m.trip(nil)
	n := 2 + r.IntN(4)
	if kase == "single" {
		n = 1
	}
	var ls []payLine
	var total int64
	for i := 0; len(ls) < n && i < 3000; i++ {
		t := m.trip(func(t *match.Trip) bool { return t.AgencyID == t0.AgencyID && t.Payer == t0.Payer })
		dup := false
		for _, q := range ls {
			dup = dup || q.t == t
		}
		if dup {
			continue
		}
		al := t.ChargeCents * int64(35+r.IntN(35)) / 100
		pd := al * 9 / 10
		ls = append(ls, payLine{t, t.ChargeCents, al, pd, al - pd, t.ClaimID, t.Patient.Name, t.ServiceDate, t.PayerClaimNumber})
		total += pd
	}
	d := m.new("payment_statement", ls[0].t)
	if len(ls) > 1 {
		d.Trip, d.PatientOnly = nil, true
	}
	shown := total
	if kase == "bad_total" {
		shown += 12500
		d.person("total_does_not_add_up")
	}
	no := digits(r, 9)
	paid := d.Received.AddDate(0, 0, -6)
	d.set("payer_name", t0.Payer)
	d.set("payment_number", no)
	d.set("payment_date", paid.Format(day))
	d.set("total_paid_cents", shown)
	d.set("agency_id", t0.AgencyID)
	d.set("lines", ls)
	c := d.page()
	c.head(l, t0.Payer, addr(r), true)
	small := l.size * 0.84
	order := []int{2, 1, 0, 3, 4, 5, 6} // date first
	heads := []string{"DOS", "Patient", "Patient Control #", "Chg Amt", "Allowed", "Paid Amt", "Pt Resp"}
	xs := []float64{130, 290, 610, 840, 1010, 1180, 1370}
	if layout == "P" {
		c.Center(260, l.bold, 34, "Provider Remittance Advice")
		c.form(l, 130, 330, 1440, [][]cell{{{"Provider Name", "", m.agency(t0.AgencyID)}}, {{"Check/EFT Date", "payment_date", paid.Format("01/02/2006")}, {"Check/EFT Number", "payment_number", no}}, {{"Check/EFT Amount", "total_paid_cents", money(shown)}}})
	} else {
		order = []int{1, 0, 2, 3, 4, 6, 5} // paid last
		heads = []string{"Member", "Your Acct", "Date", "Billed Amount", "Allowed Amount", "Member Owes", "We Paid"}
		xs = []float64{130, 420, 600, 760, 970, 1200, 1400}
		c.Text(130, 260, l.bold, 34, "How we paid your claims")
		c.form(l, 130, 330, 1440, [][]cell{{{"Paid to", "", m.agency(t0.AgencyID)}, {"Payment no", "payment_number", no}}, {{"Date paid", "payment_date", m.date(paid.Format(day))}, {"Total we paid", "total_paid_cents", money(shown)}}})
	}
	y := 540.0
	for i, h := range heads {
		c.Text(xs[i], y, l.bold, small*0.92, h)
	}
	c.Line(2, 130, y+12, 1570, y+12)
	for i, q := range ls {
		y += 52
		vals := []string{q.Claim, q.Name, on(q.Date).Format("01/02/06"), money(q.Billed), money(q.Allowed), money(q.Paid), money(q.Owes)}
		for k, o := range order {
			c.Fact(fmt.Sprintf("line%d.%d", i, o), xs[k], y, l.reg, small, vals[o])
		}
	}
	c.Text(130, y+70, l.bold, l.size, "Claims in this payment: "+fmt.Sprint(len(ls)))
	return d
}

func (m *maker) denial3(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("denial_letter", t)
	why := pick(r, denials)
	letter := d.Received.AddDate(0, 0, -2-r.IntN(6))
	d.set("patient_name", t.Patient.Name)
	d.set("payer_name", t.Payer)
	d.set("claim_id", t.ClaimID)
	d.set("service_date", t.ServiceDate)
	d.set("letter_date", letter.Format(day))
	d.set("denial_code", why.code)
	d.set("denied_cents", t.ChargeCents)
	n := pick(r, []int{45, 60, 120, 180})
	due := letter.AddDate(0, 0, n)
	how := fmt.Sprintf("You can challenge this decision. Send your written appeal, with any records that help, {reply_by|no later than %d days after the date of this notice.}", n)
	switch kase {
	case "stated":
		how = "Appeal deadline: {reply_by|" + due.Format("01/02/2006") + "}"
	case "receipt":
		due = d.Received.AddDate(0, 0, n)
		d.FromReceipt = n
		how = fmt.Sprintf("You have {reply_by|%d days from the day you receive this notice} to file an appeal.", n)
	case "no_deadline":
		how = "Appeal rights are described on our website."
		d.person("no_deadline_found")
	}
	if kase != "no_deadline" {
		d.ReplyBy = due.Format(day)
	}
	c := d.page()
	c.head(l, t.Payer, addr(r), layout == "P")
	if layout == "P" {
		c.Center(260, l.bold, 32, "Notice of Non-Payment")
		y := c.form(look{l.reg, l.bold, l.size, 1}, 130, 340, 1440, [][]cell{
			{{"Date of Notice", "letter_date", letter.Format("01/02/2006")}, {"Claim No.", "claim_id", t.ClaimID}},
			{{"Name of Insured", "patient_name", m.name(t)}, {"Service Date", "service_date", m.date(t.ServiceDate)}, {"Total Charge", "denied_cents", money(t.ChargeCents)}},
			{{"Reason", "denial_code", why.code}, {"Paid", "", "$0.00"}},
		})
		y = c.Para(130, y+50, 1440, l.reg, l.size, "No payment will be made on this claim. "+why.text)
		c.Para(130, y+20, 1440, l.reg, l.size, how)
		return d
	}
	c.Text(130, 270, l.reg, l.size, m.agency(t.AgencyID))
	c.Fact("letter_date", 1200, 270, l.reg, l.size, letter.Format("Jan 2, 2006"))
	y := c.Para(130, 350, 1440, l.bold, l.size, "Decision on claim {claim_id|"+t.ClaimID+"}")
	y = c.Para(130, y+20, 1440, l.reg, l.size, "We looked at the ambulance trip that {patient_name|"+natural(t.Patient.Name)+"} took on {service_date|"+m.date(t.ServiceDate)+"}. You charged {denied_cents|"+money(t.ChargeCents)+"}. We decided not to pay for it. "+why.text+" Our reason code is {denial_code|"+why.code+"}.")
	y = c.Para(130, y+20, 1440, l.reg, l.size, how)
	c.Text(130, y+60, l.reg, l.size, "Respectfully,")
	c.Text(130, y+105, l.reg, l.size, "Coverage Review Team")
	return d
}

func (m *maker) request3(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("records_request", t)
	nm, dob := m.patient(d, t)
	letter := d.Received.AddDate(0, 0, -1-r.IntN(4))
	n := pick(r, []int{20, 30, 45})
	due := letter.AddDate(0, 0, n)
	ref := "ADR" + digits(r, 7)
	who := t.Payer
	if kase == "attorney" {
		who = "Office of Corwin Tabor, Attorney and Counselor"
		d.person("legal")
	}
	d.set("requester_name", who)
	d.set("service_date", t.ServiceDate)
	d.set("letter_date", letter.Format(day))
	d.set("reference_number", ref)
	d.ReplyBy = due.Format(day)
	word := map[string]string{"patient_care_report": "Ambulance trip record", "dispatch_record": "CAD report", "physician_certification": "Physician certification (PCS)", "signature_form": "Beneficiary signature page", "itemized_bill": "Billing statement", "claim_form": "HCFA 1500 form", "mileage_log": "Loaded mileage record", "crew_certifications": "Crew licensure", "ecg_strips": "Rhythm strips"}
	var items []string
	for _, i := range r.Perm(len(itemOrder))[:2+r.IntN(4)] {
		items = append(items, itemOrder[i])
	}
	sort.Strings(items)
	if kase == "everything" {
		d.person("asks_for_everything")
	} else {
		d.Items = items
		for _, k := range items {
			ok := false
			for _, x := range t.Records {
				ok = ok || x.Type == k
			}
			if !ok {
				d.person("record_not_on_file")
				break
			}
		}
	}
	c := d.page()
	c.head(l, who, addr(r), layout == "Q")
	if layout == "P" { // a table of what is wanted
		c.Text(130, 260, l.bold, 32, "Records needed for claim review")
		y := c.form(look{l.reg, l.bold, l.size, 2}, 130, 330, 1200, [][]cell{
			{{"Date sent", "letter_date", letter.Format("01/02/2006")}},
			{{"Request ID", "reference_number", ref}},
			{{"Patient", "patient_name", nm}},
			{{"Birth date", "patient_dob", dob}},
			{{"Date of service", "service_date", m.date(t.ServiceDate)}},
			{{"Please reply by", "reply_by", due.Format("01/02/2006")}},
		})
		c.Text(130, y+20, l.reg, l.size, "Send us these records for the date of service above:")
		y += 80
		if kase == "everything" {
			c.Text(190, y, l.reg, l.size, "Complete medical record")
			return d
		}
		for i, k := range items {
			c.Box(130, y-32, 1100, 44)
			c.Text(145, y, l.reg, l.size, fmt.Sprint(i+1))
			c.Fact("item."+k, 200, y, l.reg, l.size, word[k])
			y += 44
		}
		return d
	}
	c.Fact("letter_date", 130, 270, l.reg, l.size, letter.Format("January 2, 2006"))
	y := c.Para(130, 350, 1440, l.bold, l.size, "Medical review of {patient_name|"+natural(t.Patient.Name)+"} (born {patient_dob|"+dob+"}), trip of {service_date|"+m.date(t.ServiceDate)+"}. Reference {reference_number|"+ref+"}")
	y = c.Para(130, y+20, 1440, l.reg, l.size, "Our nurse reviewer cannot finish this file without more information. Kindly mail or fax the items below.")
	y += 25
	if kase == "everything" {
		c.Text(180, y, l.reg, l.size, "* All records for this patient")
		y += 48
	} else {
		for _, k := range items {
			c.Text(180, y, l.reg, l.size, "*")
			c.Fact("item."+k, 215, y, l.reg, l.size, word[k])
			y += 48
		}
	}
	c.Para(130, y+20, 1440, l.reg, l.size, "The claim stays open for "+fmt.Sprint(n)+" days. We must have your answer {reply_by|within "+fmt.Sprint(n)+" days of the date of this letter.}")
	return d
}

func (m *maker) card3(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.single)
	d := m.new("insurance_card", t)
	mem := t.MemberID
	if kase == "new_id" {
		mem = member(r, t.Payer)
		d.person("new_member_id")
		d.PatientOnly = true
	}
	grp := digits(r, 7)
	d.set("patient_name", t.Patient.Name)
	d.set("payer_name", t.Payer)
	d.set("member_id", mem)
	d.set("group_number", grp)
	c := &Canvas{W: 1700, H: 1070}
	c.Text(560, 1050, "sans", 18, "Made-up sample. Not a real card.")
	d.Sheets = append(d.Sheets, c)
	c.Text(70, 120, l.bold, 58, t.Payer)
	c.Line(6, 70, 150, 1630, 150)
	if layout == "P" { // the number above the name, plan details on the right
		c.Text(70, 250, l.reg, 36, "SUBSCRIBER NO.")
		c.Fact("member_id", 70, 305, l.bold, 52, mem)
		c.Text(70, 420, l.reg, 36, "SUBSCRIBER NAME")
		c.Fact("patient_name", 70, 475, l.bold, 52, t.Patient.Name)
		c.Text(70, 590, l.reg, 36, "GROUP")
		c.Fact("group_number", 70, 645, l.bold, 52, grp)
		c.Text(1050, 250, l.reg, 36, "PLAN  Choice Plus")
		c.Text(1050, 320, l.reg, 36, "Specialist $45")
		c.Text(1050, 390, l.reg, 36, "Urgent care $60")
		c.Text(70, 930, l.reg, 32, "Eligibility and claims: (800) 555-0181")
		return d
	}
	y := 260.0
	c.form(look{l.reg, l.bold, 42, 0}, 70, y, 1500, [][]cell{
		{{"Member", "patient_name", natural(t.Patient.Name)}},
		{{"Member No", "member_id", mem}},
		{{"Group No", "group_number", grp}},
	})
	c.Text(70, 640, l.reg, 34, "In network: PCP $15, Specialist $40, ER $200")
	c.Text(70, 700, l.reg, 34, "Rx: Generic $5, Brand $35")
	c.Text(70, 900, l.reg, 30, "Show this card each time you get care. Dependents are covered under the same number.")
	return d
}

func (m *maker) check3(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(nil)
	d := m.new("check", t)
	cents := t.ChargeCents * int64(25+r.IntN(50)) / 100
	no := digits(r, 7)
	dt := d.Received.AddDate(0, 0, -3-r.IntN(5))
	inWords := cents
	d.Signed = "yes"
	switch kase {
	case "unsigned":
		d.Signed = "no"
		d.person("unsigned")
	case "amounts_differ":
		inWords += 5000
		d.person("check_amounts_differ")
	}
	d.set("payer_name", t.Payer)
	d.set("payment_number", no)
	d.set("check_date", dt.Format(day))
	d.set("amount_cents", cents)
	d.set("amount_in_words_cents", inWords)
	d.set("claim_id", t.ClaimID)
	w := strings.ToUpper(words(inWords / 100)[:1]) + words(inWords / 100)[1:] + fmt.Sprintf(" dollars and %02d/100", inWords%100)
	if layout == "P" { // a stub above the check
		c := &Canvas{W: 1700, H: 1300}
		d.Sheets = append(d.Sheets, c)
		c.Text(560, 1285, "sans", 18, "Made-up sample. Not negotiable.")
		c.Text(80, 80, l.reg, l.size*0.9, "Account")
		c.Text(420, 80, l.reg, l.size*0.9, "Patient")
		c.Text(1000, 80, l.reg, l.size*0.9, "Amount")
		c.Fact("claim_id", 80, 125, l.reg, l.size*0.9, t.ClaimID)
		c.Text(420, 125, l.reg, l.size*0.9, t.Patient.Name)
		c.Fact("amount_cents", 1000, 125, l.reg, l.size*0.9, money(cents))
		c.Line(1.5, 0, 420, 1700, 420)
		c.Text(80, 510, l.bold, 38, t.Payer)
		c.Text(1200, 510, l.reg, 28, "Check No.")
		c.Fact("payment_number", 1350, 510, l.bold, 32, no)
		c.Fact("check_date", 1350, 580, l.reg, l.size, dt.Format("01/02/2006"))
		c.Text(80, 690, l.reg, 26, "PAY TO THE ORDER OF")
		c.Text(420, 690, l.bold, l.size+2, m.agency(t.AgencyID))
		c.Fact("amount_cents", 1350, 690, l.bold, l.size+4, money(cents))
		c.Text(80, 780, l.reg, l.size, w)
		c.Line(2, 1050, 1060, 1620, 1060)
		c.Text(1200, 1092, l.reg, 23, "Authorized signer")
		if kase != "unsigned" {
			c.Sign(r, 1110, 1056, 380)
		}
		return d
	}
	c := &Canvas{W: 1700, H: 760}
	d.Sheets = append(d.Sheets, c)
	c.Text(560, 745, "sans", 18, "Made-up sample. Not negotiable.")
	c.Center(80, l.bold, 36, t.Payer)
	c.Fact("payment_number", 1480, 80, l.reg, 34, no)
	c.Text(80, 180, l.reg, 28, "Date issued")
	c.Fact("check_date", 270, 180, l.reg, l.size, dt.Format("Jan 2, 2006"))
	c.Text(80, 270, l.reg, 28, "Pay to the order of")
	c.Text(370, 270, l.reg, l.size+2, m.agency(t.AgencyID))
	c.Text(80, 360, l.reg, l.size, "The sum of "+strings.ToLower(w[:1])+w[1:])
	c.Fact("amount_cents", 1330, 270, l.bold, l.size+6, money(cents))
	c.Text(80, 520, l.reg, 28, "Reference")
	c.Fact("claim_id", 240, 520, l.reg, l.size, t.ClaimID)
	c.Line(2, 980, 590, 1600, 590)
	c.Text(1140, 622, l.reg, 23, "Authorized signature")
	if kase != "unsigned" {
		c.Sign(r, 1060, 586, 380)
	}
	return d
}

func (m *maker) legal3(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("legal_letter", t)
	d.person("legal")
	nm := natural(t.Patient.Name)
	letter := d.Received.AddDate(0, 0, -2-r.IntN(5))
	due := letter.AddDate(0, 0, 21)
	d.ReplyBy = due.Format(day)
	d.set("patient_name", t.Patient.Name)
	d.set("service_date", t.ServiceDate)
	d.set("letter_date", letter.Format(day))
	c := d.page()
	if layout == "P" { // a hospital lien and settlement notice
		c.head(l, "Tabor & Quist", "Injury Attorneys    Fennmoor, TX 77019", false)
		d.set("sender_name", "Tabor & Quist")
		c.Fact("letter_date", 130, 270, l.reg, l.size, letter.Format("Jan 2, 2006"))
		y := c.Para(130, 350, 1440, l.bold, l.size, "Claimant: {patient_name|"+nm+"}     Date of loss: {service_date|"+m.date(t.ServiceDate)+"}")
		c.Para(130, y+30, 1440, l.reg, l.size, "Our office is handling the injury claim of the person named above. A settlement is close. Tell us the full balance owed to "+m.agency(t.AgencyID)+" and whether you will accept a lower amount. We need your answer in writing by {reply_by|"+due.Format("January 2, 2006")+"}, or we will pay out the settlement without you.")
		return d
	}
	c.Center(140, l.bold, 34, "STATE OF TEXAS, COUNTY OF FENNMOOR")
	c.Center(190, l.bold, 30, "ORDER TO APPEAR AND PRODUCE")
	y := c.Para(130, 290, 1440, l.reg, l.size, "The court orders the records manager of "+m.agency(t.AgencyID)+" to bring all billing and transport papers of {patient_name|"+nm+"} for {service_date|"+m.date(t.ServiceDate)+"} to the clerk's office no later than {reply_by|"+due.Format("January 2, 2006")+"}.")
	y = c.Para(130, y+30, 1440, l.reg, l.size, "Entered on {letter_date|"+letter.Format("January 2, 2006")+"}.")
	c.Line(2, 900, y+120, 1500, y+120)
	c.Sign(r, 960, y+116, 340)
	c.Text(900, y+150, l.reg, l.size, "Presiding Judge")
	return d
}

func (m *maker) other3(layout, _ string) *Doc {
	l := m.l
	d := m.new("other", nil)
	d.person("unknown_kind")
	c := d.page()
	if layout == "P" {
		c.head(l, "Saltgrass Uniform Co.", "Work shirts, boots and jackets", false)
		c.Para(130, 300, 1440, l.reg, l.size, "Your order has shipped. Track it with the number in your email. Returns are free for 30 days. Thank you for your business.")
		return d
	}
	c.Center(160, l.bold, 36, "Notice of Road Work")
	c.Para(130, 260, 1440, l.reg, l.size, "Crews will repave Heron Bay Lane from January 11 to January 22. Emergency vehicles may pass at all times. Call the city with questions.")
	return d
}
