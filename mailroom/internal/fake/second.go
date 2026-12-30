package fake

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"loadedmile/mailroom/internal/match"
)

// The second set. These layouts, words, date styles and type faces were
// written after the reading rules were set on the first set. The first run on
// them is reported in README as it came out. The rules were then widened using
// what went wrong, so this set no longer counts as unseen.

var secondLooks = []look{{"go", "gob", 27, 0}, {"serif", "serifb", 29, 0}, {"narrow", "narrowb", 30, 0}, {"mono", "monob", 24, 0}, {"sans", "sansb", 26, 0}}

func secondRecipes() []recipe {
	xy := []string{"X", "Y"}
	return []recipe{
		{"pcs", (*maker).pcs2, xy, []string{"plain", "unsigned", "plain", "plain", "stale", "plain", "undated"}},
		{"authorization", (*maker).authorization2, xy, []string{"plain", "plain", "denied", "plain"}},
		{"face_sheet", (*maker).faceSheet2, xy, []string{"plain", "plain", "plain", "stranger", "plain"}},
		{"payment_statement", (*maker).statement2, xy, []string{"plain", "single", "plain", "bad_total"}},
		{"denial_letter", (*maker).denial2, xy, []string{"plain", "stated", "no_deadline", "plain", "business", "plain"}},
		{"records_request", (*maker).request2, xy, []string{"plain", "plain", "everything", "plain", "attorney", "plain"}},
		{"insurance_card", (*maker).card2, xy, []string{"plain", "plain", "new_id", "plain"}},
		{"check", (*maker).check2, xy, []string{"plain", "unsigned", "plain", "plain", "amounts_differ"}},
		{"legal_letter", (*maker).legal2, xy, []string{"plain"}},
		{"other", (*maker).other2, xy, []string{"plain"}},
	}
}

func (m *maker) shortDate(s string) string { return on(s).Format("01/02/06") }

func (m *maker) pcs2(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(func(t *match.Trip) bool { return m.oneDay(t) && (kase != "stale" || t.Repetitive) })
	d := m.new("pcs", t)
	nm, _ := m.patient(d, t)
	doc := Doctors[r.IntN(4)]
	d.set("service_date", t.ServiceDate)
	d.set("origin", t.Origin)
	d.set("destination", t.Destination)
	d.set("signer_name", doc)
	signed := on(t.ServiceDate).AddDate(0, 0, -r.IntN(3))
	d.Signed = "yes"
	switch kase {
	case "unsigned":
		d.Signed = "no"
		d.person("unsigned")
	case "undated":
		d.person("signature_not_dated")
	case "stale":
		signed = on(t.ServiceDate).AddDate(0, 0, -70-r.IntN(40))
		d.person("signed_too_early")
	}
	if kase != "unsigned" && kase != "undated" {
		d.set("signature_date", signed.Format(day))
	}
	c := d.page()
	if layout == "X" {
		c.Text(130, 120, l.bold, 34, "Non-Emergency Ambulance Transport")
		c.Text(130, 162, l.bold, 34, "Medical Necessity Certification Statement")
		c.Text(130, 240, l.bold, l.size, "SECTION I: GENERAL INFORMATION")
		y := 300.0
		row := func(a, fa, va, b, fb, vb string) {
			w := c.Text(130, y, l.reg, l.size, a+" ")
			c.Fact(fa, 135+w, y-3, l.reg, l.size, va)
			c.Line(1.5, 130+w, y+5, 830, y+5)
			if b != "" {
				w = c.Text(880, y, l.reg, l.size, b+" ")
				c.Fact(fb, 885+w, y-3, l.reg, l.size, vb)
				c.Line(1.5, 880+w, y+5, 1570, y+5)
			}
			y += 60
		}
		row("Patient's Name:", "patient_name", nm, "Date of Birth:", "patient_dob", m.shortDate(t.Patient.DOB))
		row("Transport Date:", "service_date", m.shortDate(t.ServiceDate), "Medicare #:", "member_id", t.MemberID)
		d.set("member_id", t.MemberID)
		row("Origin:", "origin", t.Origin, "Destination:", "destination", t.Destination)
		y = c.Para(130, y+20, 1440, l.reg, l.size, "SECTION II: Ambulance transportation is medically necessary only if other means of transport are contraindicated. "+pick(r, pcsReasons))
		c.Text(130, y+40, l.bold, l.size, "SECTION III: SIGNATURE OF PHYSICIAN OR HEALTHCARE PROFESSIONAL")
		y = c.Para(130, y+90, 1440, l.reg, l.size, "I certify that the above information is accurate based on my evaluation of this patient.")
		y += 130
		c.Line(2, 130, y, 850, y)
		c.Line(2, 950, y, 1300, y)
		c.Text(130, y+28, l.reg, l.size*0.78, "Signature of Physician* or Healthcare Professional")
		c.Text(950, y+28, l.reg, l.size*0.78, "Date Signed")
		if kase != "unsigned" {
			c.Sign(r, 200, y-3, 380)
		}
		if _, ok := d.Facts["signature_date"]; ok {
			c.Fact("signature_date", 965, y-10, l.reg, l.size, signed.Format("01/02/06"))
		}
		y += 110
		c.Line(2, 130, y, 850, y)
		c.Fact("signer_name", 145, y-8, l.reg, l.size, doc)
		c.Text(130, y+28, l.reg, l.size*0.78, "Printed Name and Credentials of Physician or Healthcare Professional")
		return d
	}
	c.Center(110, l.bold, 30, m.agency(t.AgencyID))
	c.Center(160, l.bold, 36, "Physician's Order for Ambulance Transportation")
	y := c.form(look{l.reg, l.bold, l.size, 1}, 130, 260, 1440, [][]cell{
		{{"Pt. Name", "patient_name", nm}, {"D.O.B.", "patient_dob", m.shortDate(t.Patient.DOB)}, {"Date of Service", "service_date", m.shortDate(t.ServiceDate)}},
		{{"Transport From (facility)", "origin", t.Origin}, {"Transport To (facility)", "destination", t.Destination}},
		{{"Ordering Physician", "signer_name", doc}, {"NPI", "", "0" + digits(r, 9)}},
	})
	y = c.Para(130, y+50, 1440, l.reg, l.size, "Clinical condition requiring transport by stretcher: "+pick(r, pcsReasons))
	y = c.Para(130, y+20, 1440, l.reg, l.size, "I, the undersigned, attest that this patient cannot be moved safely by car, wheelchair van or taxi.")
	y += 120
	w := c.Text(130, y, l.reg, l.size, "X")
	c.Line(2, 135+w, y+4, 900, y+4)
	if kase != "unsigned" {
		c.Sign(r, 200, y, 350)
	}
	c.Text(200, y+38, l.reg, l.size*0.8, "Physician Signature")
	w = c.Text(980, y, l.reg, l.size, "Date/Time: ")
	c.Line(2, 980+w, y+4, 1560, y+4)
	if _, ok := d.Facts["signature_date"]; ok {
		w += c.Fact("signature_date", 985+w, y-3, l.reg, l.size, signed.Format("01/02/06"))
		c.Text(1000+w, y-3, l.reg, l.size, "14:20")
	}
	return d
}

func (m *maker) authorization2(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(func(t *match.Trip) bool { return m.single(t) })
	d := m.new("authorization", t)
	nm, dob := m.patient(d, t)
	from := on(t.ServiceDate)
	to := from.AddDate(0, 0, 29)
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
	if layout == "X" { // a fax-back sheet
		c.Center(120, l.bold, 34, t.Payer+" - Provider Fax Back")
		c.Center(170, l.reg, 26, "Transportation Prior Auth Response")
		word := "APPROVED"
		if kase == "denied" {
			word = "DENIED"
		}
		c.Text(130, 260, l.bold, 40, "Request "+word)
		c.form(l, 130, 340, 1440, [][]cell{
			{{"Reference/Auth Number", "auth_number", t.AuthNumber}},
			{{"Enrollee", "patient_name", nm}, {"DOB", "patient_dob", dob}},
			{{"Enrollee ID", "member_id", t.MemberID}, {"Servicing Provider", "", m.agency(t.AgencyID)}},
			{{"Service Dates", "valid_from", from.Format("01/02/2006")}},
			{{"CPT/HCPCS", "service_code", "A0428"}, {"Qty", "", "1"}},
		})
		// The two dates stand side by side with a dash.
		x := 130 + width(l.bold, l.size, "Service Dates:") + 12 + width(l.reg, l.size, from.Format("01/02/2006"))
		c.Text(x+10, 340+3*l.size*1.9, l.reg, l.size, "-")
		c.Fact("valid_to", x+30, 340+3*l.size*1.9, l.reg, l.size, to.Format("01/02/2006"))
		return d
	}
	c.head(l, t.Payer, addr(r), false)
	c.Text(130, 260, l.reg, l.size, d.Received.AddDate(0, 0, -2).Format("January 2, 2006"))
	c.Para(130, 340, 1440, l.bold, l.size, "Subject: Ambulance service request for {patient_name|"+natural(t.Patient.Name)+"}")
	y := c.Para(130, 420, 1440, l.reg, l.size, "Dear Provider,")
	verb := "We have approved the ambulance service you asked for."
	if kase == "denied" {
		verb = "We have denied the ambulance service you asked for."
	}
	y = c.Para(130, y+20, 1440, l.reg, l.size, verb+" The member is {patient_name|"+natural(t.Patient.Name)+"} (ID {member_id|"+t.MemberID+"}, born {patient_dob|"+dob+"}).")
	y = c.Para(130, y+20, 1440, l.reg, l.size, "Your authorization number is {auth_number|"+t.AuthNumber+"}. It covers code {service_code|A0428} from {valid_from|"+from.Format("January 2, 2006")+"} to {valid_to|"+to.Format("January 2, 2006")+"}.")
	c.Para(130, y+20, 1440, l.reg, l.size, "Put this number on your claim. Approval does not promise payment.")
	return d
}

func (m *maker) faceSheet2(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(func(t *match.Trip) bool {
		return m.single(t) && strings.Contains(strings.Join(Hospitals, "|"), t.Destination)
	})
	d := m.new("face_sheet", t)
	nm := strings.ToUpper(t.Patient.Name)
	dob, mem := t.Patient.DOB, t.MemberID
	d.set("patient_name", t.Patient.Name)
	if kase == "stranger" {
		d.Trip, nm, dob, mem = nil, "QUILLFEATHER, SABINA", "1947-12-02", "0RT60418823"
		d.set("patient_name", "Quillfeather, Sabina")
		d.person("no_match")
	}
	mrn := "M" + digits(r, 7)
	d.set("patient_dob", dob)
	d.set("facility_name", t.Destination)
	d.set("medical_record_number", mrn)
	d.set("admit_date", t.ServiceDate)
	d.set("payer_name", t.Payer)
	d.set("member_id", mem)
	c := d.page()
	if layout == "X" {
		c.Text(130, 110, l.bold, 34, t.Destination)
		c.Text(1100, 110, l.bold, 28, "Inpatient Facesheet")
		c.Line(3, 130, 130, 1570, 130)
		c.Text(130, 190, l.bold, 30, "Patient Demographics")
		c.form(look{l.reg, l.bold, l.size, 1}, 130, 240, 1440, [][]cell{
			{{"Legal Name", "patient_name", nm}, {"MRN", "medical_record_number", mrn}, {"Birth Date", "patient_dob", m.shortDate(dob)}},
			{{"Admission Date/Time", "admit_date", m.shortDate(t.ServiceDate)}, {"Admit Source", "", "EMS"}, {"Bed", "", "4-212"}},
		})
		c.Text(130, 480, l.bold, 30, "Guarantor / Coverage")
		c.form(look{l.reg, l.bold, l.size, 1}, 130, 530, 1440, [][]cell{
			{{"Coverage 1", "payer_name", t.Payer}, {"Subscriber ID", "member_id", mem}, {"Rel. to Pt", "", "Self"}},
			{{"Coverage 2", "", "None"}, {"Employer", "", "Retired"}},
		})
		return d
	}
	c.Center(110, l.bold, 34, t.Destination)
	c.Center(155, l.reg, 26, "ED REGISTRATION FACE SHEET")
	y := 240.0
	for _, k := range []cell{{"PATIENT", "patient_name", nm}, {"BIRTH DT", "patient_dob", m.date(dob)}, {"MED REC NO", "medical_record_number", mrn}, {"ARRIVAL DATE", "admit_date", m.date(t.ServiceDate)}, {"PCP", "", pick(r, Doctors)}, {"INS 1", "payer_name", t.Payer}, {"POLICY #", "member_id", mem}, {"NOTIFY", "", "Son (713) 555-0126"}} {
		lw := width(l.bold, l.size, k.label)
		c.Text(480-lw, y, l.bold, l.size, k.label) // labels end at one edge
		c.Fact(k.fact, 510, y, l.reg, l.size, k.text)
		y += l.size * 1.8
	}
	return d
}

func (m *maker) statement2(layout, kase string) *Doc {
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
		pd := al * 80 / 100
		ls = append(ls, payLine{t, t.ChargeCents, al, pd, al - pd, t.ClaimID, t.Patient.Name, t.ServiceDate, t.PayerClaimNumber})
		total += pd
	}
	d := m.new("payment_statement", ls[0].t)
	if len(ls) > 1 {
		d.Trip, d.PatientOnly = nil, true
	}
	shown := total
	if kase == "bad_total" {
		shown -= 5000
		d.person("total_does_not_add_up")
	}
	no := "E" + digits(r, 8)
	paid := d.Received.AddDate(0, 0, -5)
	d.set("payer_name", t0.Payer)
	d.set("payment_number", no)
	d.set("payment_date", paid.Format(day))
	d.set("total_paid_cents", shown)
	d.set("agency_id", t0.AgencyID)
	d.set("lines", ls)
	c := d.page()
	c.head(l, t0.Payer, addr(r), false)
	small := l.size * 0.84
	end := func(fact string, x, y float64, f, s string) { c.Fact(fact, x-width(f, small, s), y, f, small, s) }
	if layout == "X" { // amounts lined up on the right, with an adjustment column
		c.Text(130, 260, l.bold, 34, "Provider Explanation of Payment")
		c.form(l, 130, 320, 1440, [][]cell{{{"Pay To", "", m.agency(t0.AgencyID)}, {"Payment Reference", "payment_number", no}}, {{"Paid On", "payment_date", paid.Format("01/02/2006")}, {"Net Paid", "total_paid_cents", money(shown)}}})
		y := 320 + l.size*1.9*2 + 40
		for _, h := range [][2]string{{"130", "Pt Account"}, {"320", "Patient"}, {"640", "Svc Date"}} {
			x := 0.0
			fmt.Sscan(h[0], &x)
			c.Text(x, y, l.bold, small, h[1])
		}
		for i, h := range []string{"Billed", "Adjusted", "Allowed", "Paid", "Pt Owes"} {
			end("", 960+float64(i)*152, y, l.bold, h)
		}
		y += 50
		for i, q := range ls {
			c.Fact(fmt.Sprintf("line%d.0", i), 130, y, l.reg, small, q.Claim)
			c.Fact(fmt.Sprintf("line%d.1", i), 320, y, l.reg, small, q.Name)
			c.Fact(fmt.Sprintf("line%d.2", i), 640, y, l.reg, small, on(q.Date).Format("01/02/06"))
			for k, v := range []int64{q.Billed, q.Billed - q.Allowed, q.Allowed, q.Paid, q.Owes} {
				end(fmt.Sprintf("line%d.%d", i, 3+k), 960+float64(k)*152, y, l.reg, strings.TrimPrefix(money(v), "$"))
			}
			y += 46
		}
		c.Line(2, 800, y-26, 1570, y-26)
		c.Text(800, y+10, l.bold, small, "Totals")
		end("", 960+3*152, y+10, l.bold, strings.TrimPrefix(money(shown), "$"))
		return d
	}
	// Each claim in its own block, no table.
	c.Text(130, 260, l.bold, 34, "CLAIM PAYMENT SUMMARY")
	y := c.form(look{l.reg, l.bold, l.size, 2}, 130, 320, 1100, [][]cell{{{"Payment number", "payment_number", no}}, {{"Payment date", "payment_date", m.date(paid.Format(day))}}, {{"Total payment", "total_paid_cents", money(shown)}}})
	y += 30
	heads := []string{"Claim #", "Member", "Date of Svc", "Submitted", "Allowed", "Plan Paid", "Member Resp"}
	xs := []float64{130, 330, 640, 850, 1030, 1200, 1390}
	c.Box(120, y-32, 1460, 44)
	for i, h := range heads {
		c.Text(xs[i], y, l.bold, small, h)
	}
	for i, q := range ls {
		y += 44
		c.Box(120, y-32, 1460, 44)
		for k, v := range []string{q.Claim, q.Name, on(q.Date).Format("01/02/06"), money(q.Billed), money(q.Allowed), money(q.Paid), money(q.Owes)} {
			c.Fact(fmt.Sprintf("line%d.%d", i, k), xs[k], y, l.reg, small, v)
		}
	}
	return d
}

func (m *maker) denial2(layout, kase string) *Doc {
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
	n := pick(r, []int{60, 90, 180})
	due := letter.AddDate(0, 0, n)
	how := fmt.Sprintf("If you do not agree with this decision, you or your representative may ask for a reconsideration. We must get your request {reply_by|within %d days of the date on this letter.}", n)
	switch kase {
	case "stated":
		how = "The last day to ask for an appeal is {reply_by|" + due.Format("January 2, 2006") + "}."
	case "no_deadline":
		due = time.Time{}
		how = "See your provider manual for how to dispute this decision."
		d.person("no_deadline_found")
	case "business":
		due = letter
		for k := 0; k < 30; {
			due = due.AddDate(0, 0, 1)
			h := due.Format("01-02")
			off := due.Weekday() == time.Saturday || due.Weekday() == time.Sunday || h == "12-25" || h == "01-01" || due.Format(day) == "2027-01-18"
			if !off {
				k++
			}
		}
		how = "Disputes must be filed {reply_by|within thirty (30) business days after the date of this letter.}"
	}
	if !due.IsZero() {
		d.ReplyBy = due.Format(day)
	}
	c := d.page()
	c.head(l, t.Payer, addr(r), layout == "Y")
	if layout == "X" {
		c.Text(130, 270, l.reg, l.size, "Mailed: ")
		c.Fact("letter_date", 130+width(l.reg, l.size, "Mailed: "), 270, l.reg, l.size, letter.Format("01/02/2006"))
		c.Text(130, 340, l.bold, 32, "WE ARE NOT ABLE TO PAY THIS CLAIM")
		y := c.Para(130, 410, 1440, l.reg, l.size, "Patient: {patient_name|"+natural(t.Patient.Name)+"}")
		y = c.Para(130, y, 1440, l.reg, l.size, "Provider's claim number: {claim_id|"+t.ClaimID+"}")
		y = c.Para(130, y, 1440, l.reg, l.size, "Date you gave the service: {service_date|"+m.date(t.ServiceDate)+"}")
		y = c.Para(130, y, 1440, l.reg, l.size, "Amount not paid: {denied_cents|"+money(t.ChargeCents)+"}")
		y = c.Para(130, y+25, 1440, l.reg, l.size, "Why: "+why.text+" (code {denial_code|"+why.code+"})")
		c.Para(130, y+25, 1440, l.reg, l.size, how)
		return d
	}
	c.Fact("letter_date", 130, 280, l.reg, l.size, letter.Format("January 2, 2006"))
	c.Text(130, 350, l.reg, l.size, "Attention: "+m.agency(t.AgencyID)+" Billing")
	y := c.Para(130, 430, 1440, l.reg, l.size, "Reference: {patient_name|"+t.Patient.Name+"} / {claim_id|"+t.ClaimID+"} / {service_date|"+on(t.ServiceDate).Format("01/02/2006")+"}")
	y = c.Para(130, y+30, 1440, l.reg, l.size, "Payment for the ambulance claim shown above, billed at {denied_cents|"+money(t.ChargeCents)+"}, has been disallowed under {denial_code|"+why.code+"}. "+why.text)
	y = c.Para(130, y+20, 1440, l.reg, l.size, how)
	c.Text(130, y+70, l.reg, l.size, "Provider Claims Department")
	return d
}

func (m *maker) request2(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("records_request", t)
	nm, dob := m.patient(d, t)
	letter := d.Received.AddDate(0, 0, -2-r.IntN(5))
	n := pick(r, []int{14, 21, 30, 45})
	due := letter.AddDate(0, 0, n)
	ref := digits(r, 8)
	who := t.Payer
	if kase == "attorney" {
		who = "Bramwell Okafor PLLC, Trial Lawyers"
		d.person("legal")
	}
	d.set("requester_name", who)
	d.set("service_date", t.ServiceDate)
	d.set("letter_date", letter.Format(day))
	d.set("reference_number", ref)
	d.ReplyBy = due.Format(day)
	word := map[string]string{"patient_care_report": "ambulance trip report", "dispatch_record": "dispatch report", "physician_certification": "physician's certification statement", "signature_form": "beneficiary signature form", "itemized_bill": "itemized invoice", "claim_form": "CMS 1500", "mileage_log": "odometer log", "crew_certifications": "crew credentials", "ecg_strips": "12-lead EKG"}
	var items []string
	for _, i := range r.Perm(len(itemOrder))[:2+r.IntN(3)] {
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
	c.head(l, who, addr(r), layout == "Y")
	if layout == "X" { // everything in sentences
		c.Fact("letter_date", 130, 280, l.reg, l.size, letter.Format("January 2, 2006"))
		c.Text(130, 350, l.reg, l.size, m.agency(t.AgencyID)+", Custodian of Medical Records")
		y := c.Para(130, 420, 1440, l.reg, l.size, "Re: {patient_name|"+natural(t.Patient.Name)+"}, DOB {patient_dob|"+dob+"}, our file {reference_number|"+ref+"}")
		what := "a full copy of every record you hold"
		if kase != "everything" {
			var ws []string
			for i, k := range items {
				s := "{item." + k + "|" + word[k] + "}"
				if i == len(items)-1 {
					s = "and the " + s
				} else {
					s = "the " + s
				}
				ws = append(ws, s)
			}
			what = strings.Join(ws, ", ")
		}
		y = c.Para(130, y+30, 1440, l.reg, l.size, "To finish our review of the ambulance service on {service_date|"+m.date(t.ServiceDate)+"}, please send us "+what+".")
		y = c.Para(130, y+20, 1440, l.reg, l.size, "We ask that you return these papers {reply_by|within "+fmt.Sprint(n)+" days of the date of this letter.}")
		c.Text(130, y+60, l.reg, l.size, "Thank you,")
		c.Text(130, y+110, l.reg, l.size, "Claims Audit")
		return d
	}
	c.Center(270, l.bold, 32, "Documentation Needed to Process Claim")
	y := c.form(l, 130, 340, 1440, [][]cell{
		{{"Letter Date", "letter_date", letter.Format("01/02/2006")}, {"Tracking #", "reference_number", ref}},
		{{"Beneficiary", "patient_name", nm}, {"DOB", "patient_dob", dob}},
		{{"DOS", "service_date", m.date(t.ServiceDate)}, {"Response Due", "reply_by", due.Format("01/02/2006")}},
	})
	c.Text(130, y+30, l.reg, l.size, "Items needed:")
	y += 90
	if kase == "everything" {
		c.Text(190, y, l.reg, l.size, "(a) The entire medical record")
	} else {
		for i, k := range items {
			w := c.Text(190, y, l.reg, l.size, fmt.Sprintf("(%c) ", 'a'+i))
			c.Fact("item."+k, 190+w, y, l.reg, l.size, strings.ToUpper(word[k][:1])+word[k][1:])
			y += 46
		}
	}
	c.Para(130, y+50, 1440, l.reg, l.size, "Attach this page to the front of the documents you return.")
	return d
}

func (m *maker) card2(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.single)
	d := m.new("insurance_card", t)
	mem := t.MemberID
	if kase == "new_id" {
		mem = member(r, t.Payer)
		d.person("new_member_id")
		d.PatientOnly = true // whose it is can be told; the number is for a person
	}
	grp := "G" + digits(r, 5)
	d.set("patient_name", t.Patient.Name)
	d.set("payer_name", t.Payer)
	d.set("member_id", mem)
	d.set("group_number", grp)
	c := &Canvas{W: 1700, H: 1070}
	c.Text(560, 1050, "sans", 18, "Made-up sample. Not a real card.")
	d.Sheets = append(d.Sheets, c)
	c.Text(1620-width(l.bold, 60, t.Payer), 120, l.bold, 60, t.Payer)
	if layout == "X" {
		c.Text(80, 300, l.reg, 34, "Name")
		c.Fact("patient_name", 80, 350, l.bold, 46, natural(t.Patient.Name))
		c.Text(80, 450, l.reg, 34, "Member ID #")
		c.Fact("member_id", 80, 500, l.bold, 46, mem)
		c.Text(900, 450, l.reg, 34, "Group #")
		c.Fact("group_number", 900, 500, l.bold, 46, grp)
		c.Text(80, 640, l.reg, 34, "Deductible $1,500     Emergency Room 20%     PCP $20")
		c.Text(80, 760, l.reg, 34, "BIN 0"+digits(r, 5)+"     PCN SMP")
		c.Text(80, 930, l.reg, 30, "This card does not guarantee coverage. Provider line (800) 555-0114")
		return d
	}
	y := 330.0
	for _, k := range []cell{{"Insured", "patient_name", strings.ToUpper(natural(t.Patient.Name))}, {"Policy", "member_id", mem}, {"Employer Group", "group_number", grp}, {"Coverage", "", "Medical / Rx"}} {
		c.Text(80, y, l.reg, 40, k.label)
		c.Fact(k.fact, 520, y, l.bold, 44, k.text)
		y += 90
	}
	c.Text(80, 900, l.reg, 32, "Mail claims to: PO Box 4410, Fennmoor, TX 77034")
	return d
}

func (m *maker) check2(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(nil)
	d := m.new("check", t)
	cents := t.ChargeCents * int64(25+r.IntN(50)) / 100
	no := digits(r, 8)
	dt := d.Received.AddDate(0, 0, -3-r.IntN(5))
	inWords := cents
	d.Signed = "yes"
	switch kase {
	case "unsigned":
		d.Signed = "no"
		d.person("unsigned")
	case "amounts_differ":
		inWords -= 10000
		d.person("check_amounts_differ")
	}
	d.set("payer_name", t.Payer)
	d.set("payment_number", no)
	d.set("check_date", dt.Format(day))
	d.set("amount_cents", cents)
	d.set("amount_in_words_cents", inWords)
	d.set("claim_id", t.ClaimID)
	w := strings.ToUpper(words(inWords/100)) + fmt.Sprintf(" AND %02d/100", inWords%100)
	c := &Canvas{W: 1700, H: 760}
	d.Sheets = append(d.Sheets, c)
	c.Text(560, 745, "sans", 18, "Made-up sample. Not negotiable.")
	c.Text(80, 90, l.bold, 38, t.Payer)
	if layout == "X" {
		c.Text(80, 130, l.reg, 25, "Claims Disbursement Account")
		c.Text(1250, 90, l.reg, 28, "NO.")
		c.Fact("payment_number", 1320, 90, l.bold, 34, no)
		c.Text(1250, 150, l.reg, 28, "DATE")
		c.Fact("check_date", 1350, 150, l.reg, l.size, dt.Format("01/02/2006"))
		c.Text(80, 260, l.reg, 28, "PAY")
		c.Text(170, 260, l.reg, l.size, w+" DOLLARS")
		c.Text(80, 340, l.reg, 25, "TO THE")
		c.Text(80, 370, l.reg, 25, "ORDER OF")
		c.Text(260, 360, l.reg, l.size, m.agency(t.AgencyID))
		c.Text(1250, 330, l.reg, 28, "AMOUNT")
		c.Fact("amount_cents", 1250, 375, l.bold, l.size+6, money(cents)+"**")
		c.Text(80, 560, l.reg, 26, "RE: ")
		c.Fact("claim_id", 140, 560, l.reg, l.size, t.ClaimID)
	} else {
		c.Fact("payment_number", 1600-width(l.bold, 34, no), 80, l.bold, 34, no)
		c.Fact("check_date", 1200, 170, l.reg, l.size, dt.Format("January 2, 2006"))
		c.Text(80, 260, l.reg, 26, "Pay to the")
		c.Text(80, 290, l.reg, 26, "order of")
		c.Text(230, 285, l.reg, l.size+4, m.agency(t.AgencyID))
		c.Fact("amount_cents", 1300, 285, l.bold, l.size+6, money(cents))
		c.Text(80, 370, l.reg, l.size, w)
		c.Line(2, 80, 380, 1450, 380)
		c.Text(80, 560, l.reg, 26, "For patient account ")
		c.Fact("claim_id", 80+width(l.reg, 26, "For patient account "), 560, l.reg, l.size, t.ClaimID)
	}
	c.Line(2, 1000, 580, 1600, 580)
	c.Text(1130, 612, l.reg, 23, "Authorized Signature")
	if kase != "unsigned" {
		c.Sign(r, 1080, 576, 360)
	}
	return d
}

func (m *maker) legal2(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("legal_letter", t)
	d.person("legal")
	nm := natural(t.Patient.Name)
	letter := d.Received.AddDate(0, 0, -2-r.IntN(5))
	due := letter.AddDate(0, 0, 20)
	d.ReplyBy = due.Format(day)
	d.set("patient_name", t.Patient.Name)
	d.set("service_date", t.ServiceDate)
	d.set("letter_date", letter.Format(day))
	c := d.page()
	if layout == "X" { // a deposition on written questions
		cause := "26-DCV-" + digits(r, 6)
		d.set("reference_number", cause)
		c.Center(130, l.bold, 30, "No. "+cause)
		c.Para(130, 210, 860, l.reg, l.size, "In the Matter of {patient_name|"+nm+"}")
		c.Text(1000, 210, l.reg, l.size, "County Court at Law No. 2")
		c.Center(320, l.bold, 34, "NOTICE OF INTENT TO TAKE DEPOSITION BY WRITTEN QUESTIONS")
		y := c.Para(130, 400, 1440, l.reg, l.size, "To the records custodian for "+m.agency(t.AgencyID)+": You are directed to answer the attached questions and hand over the billing file for {patient_name|"+nm+"} about transport on {service_date|"+m.date(t.ServiceDate)+"}, by {reply_by|"+due.Format("January 2, 2006")+"}.")
		y = c.Para(130, y+40, 1440, l.reg, l.size, "Signed and dated {letter_date|"+letter.Format("January 2, 2006")+"}")
		c.Text(130, y+30, l.reg, l.size, "Officer of the Court")
		return d
	}
	c.head(l, "Bramwell Okafor PLLC", "Trial Lawyers    1515 Larkmoor Ave, Fennmoor, TX 77010", true)
	d.set("sender_name", "Bramwell Okafor PLLC")
	c.Fact("letter_date", 130, 270, l.reg, l.size, letter.Format("January 2, 2006"))
	c.Text(130, 340, l.bold, l.size, "Via certified mail: Balance claimed from our client")
	y := c.Para(130, 420, 1440, l.reg, l.size, "To "+m.agency(t.AgencyID)+": We speak for {patient_name|"+nm+"}, who was carried by your ambulance on {service_date|"+m.date(t.ServiceDate)+"}. Our client disputes the bill. If we do not hear from you by {reply_by|"+due.Format("January 2, 2006")+"} we will file suit.")
	c.Text(130, y+60, l.reg, l.size, "For the firm,")
	c.Sign(r, 140, y+150, 300)
	return d
}

func (m *maker) other2(layout, _ string) *Doc {
	l := m.l
	d := m.new("other", nil)
	d.person("unknown_kind")
	c := d.page()
	if layout == "X" {
		c.Center(180, l.bold, 44, "Employee Benefits Open Enrollment")
		c.Para(130, 280, 1440, l.reg, l.size, "Your group health plan choices for next year are ready. Pick a plan by Friday. Questions about your deductible or member ID card go to Human Resources.")
		return d
	}
	c.head(l, "Fennmoor Regional EMS Council", "Training Office", false)
	c.Para(130, 300, 1440, l.reg, l.size, "The next paramedic refresher class meets on January 14. Bring your current certification and a completed registration form. Seats go to the first twenty crews that reply.")
	return d
}
