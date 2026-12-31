package fake

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"time"

	"loadedmile/mailroom/internal/match"
)

// Doc is one made-up document and the truth about it.
type Doc struct {
	Kind, Layout, Case string
	Sheets             []*Canvas
	Trip               *match.Trip // nil when nobody in the trip list matches
	PatientOnly        bool        // the paper names a patient but no single trip
	Facts              map[string]any
	Signed             string   // yes, no, or empty when a signature does not matter
	Signer             string   // on a signature form: patient, representative or crew
	ReplyBy            string   // YYYY-MM-DD
	Items              []string // records asked for
	Person             []string // reasons a person must see it; empty means it can go on by itself
	Received           time.Time
	FromReceipt        int // days to answer, counted from the day it came
}

func (d *Doc) set(name string, v any) { d.Facts[name] = v }

func (d *Doc) person(why string) { d.Person = append(d.Person, why) }

func (d *Doc) page() *Canvas {
	c := sheet()
	c.Text(620, 2160, "sans", 18, "Made-up sample for testing. Not a real document.")
	d.Sheets = append(d.Sheets, c)
	return c
}

func money(c int64) string {
	s := fmt.Sprintf("%d", c/100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("$%s.%02d", s, c%100)
}

func on(s string) time.Time { t, _ := time.Parse(day, s); return t }

var dateStyles = []string{"01/02/2006", "1/2/2006", "January 2, 2006", "Jan 2, 2006", "01-02-2006", "2006-01-02"}

func natural(name string) string {
	l, f, _ := strings.Cut(name, ", ")
	return f + " " + l
}

type cell struct{ label, fact, text string }

type look struct {
	reg, bold string
	size      float64
	form      int // 0 label: value, 1 small label above the value in a box, 2 label column then value column
}

// form lays out labelled values and returns the y below them.
func (c *Canvas) form(l look, x, y, w float64, rows [][]cell) float64 {
	step := l.size * 1.9
	for _, row := range rows {
		cw := w / float64(len(row))
		for i, k := range row {
			cx := x + float64(i)*cw
			switch l.form {
			case 0:
				lw := c.Text(cx, y, l.bold, l.size, k.label+":")
				c.Fact(k.fact, cx+lw+12, y, l.reg, l.size, k.text)
			case 1:
				c.Box(cx, y-l.size, cw, l.size*2.5)
				c.Text(cx+8, y-l.size*0.25, l.reg, l.size*0.66, k.label)
				c.Fact(k.fact, cx+12, y+l.size*1.05, l.reg, l.size, k.text)
			case 2:
				c.Text(cx, y, l.reg, l.size, k.label)
				c.Fact(k.fact, cx+cw*0.42, y, l.bold, l.size, k.text)
			}
		}
		if l.form == 1 {
			y += l.size * 2.5
		} else {
			y += step
		}
	}
	return y
}

func (c *Canvas) head(l look, name, addr string, center bool) {
	if center {
		c.Center(130, l.bold, 44, name)
		c.Center(175, l.reg, 25, addr)
	} else {
		c.Text(130, 130, l.bold, 40, name)
		c.Text(130, 172, l.reg, 25, addr)
	}
}

var streets = []string{"4100 Heron Bay Ln", "900 Cutwater Dr", "2200 Tidewater Blvd", "310 Saltgrass Ct", "1515 Larkmoor Ave", "720 Juniper Pass"}

func addr(r *rand.Rand) string {
	return fmt.Sprintf("%s, Fennmoor, TX 770%02d   Phone (713) 555-01%02d   Fax (713) 555-01%02d", pick(r, streets), r.IntN(90)+10, r.IntN(100), r.IntN(100))
}

// signature line. how is "signed", "blank", "undated" or "electronic".
func (d *Doc) signLine(c *Canvas, l look, r *rand.Rand, y float64, label, who, dateLabel, date, how string, under bool) float64 {
	switch how {
	case "electronic":
		w := c.Text(130, y, l.reg, l.size, "Electronically signed by ")
		w += c.Fact("signer_name", 130+w, y, l.reg, l.size, who)
		w += c.Text(130+w, y, l.reg, l.size, " on ")
		c.Fact("signature_date", 130+w, y, l.reg, l.size, date)
		return y + 60
	}
	if under { // the line first, its label beneath
		c.Line(2, 130, y, 800, y)
		c.Line(2, 1000, y, 1450, y)
		c.Text(130, y+30, l.reg, l.size*0.8, label)
		c.Text(1000, y+30, l.reg, l.size*0.8, dateLabel)
		if how != "blank" {
			c.Sign(r, 190, y-4, 330)
		}
		if how == "signed" {
			c.Fact("signature_date", 1020, y-12, l.reg, l.size, date)
		}
		y += 95
	} else {
		w := c.Text(130, y, l.reg, l.size, label+":")
		c.Line(2, 150+w, y+4, 1010, y+4)
		dw := c.Text(1060, y, l.reg, l.size, dateLabel+":")
		c.Line(2, 1070+dw, y+4, 1560, y+4)
		if how != "blank" {
			c.Sign(r, 180+w, y, 300)
		}
		if how == "signed" {
			c.Fact("signature_date", 1080+dw, y-3, l.reg, l.size, date)
		}
		y += 75
	}
	w := c.Text(130, y, l.reg, l.size, "Printed name: ")
	c.Fact("signer_name", 130+w, y, l.reg, l.size, who)
	return y + 60
}

type maker struct {
	w  *World
	r  *rand.Rand
	df string
	l  look
	// used keeps one kind of paper from being made twice for one trip.
	used map[string]bool
	kind string
}

func (m *maker) date(s string) string { return on(s).Format(m.df) }

func (m *maker) trip(ok func(*match.Trip) bool) *match.Trip {
	for i := 0; i < 5000; i++ {
		t := &m.w.Trips[m.r.IntN(len(m.w.Trips))]
		if (ok == nil || ok(t)) && (i > 4000 || !m.used[m.kind+t.TripID]) {
			m.used[m.kind+t.TripID] = true
			return t
		}
	}
	panic("no such trip")
}

// count of trips for one patient, and on one day.
func (m *maker) trips(t *match.Trip) (all, sameDay int) {
	for _, u := range m.w.Trips {
		if u.AgencyID == t.AgencyID && u.Patient == t.Patient {
			all++
			if u.ServiceDate == t.ServiceDate {
				sameDay++
			}
		}
	}
	return
}

func (m *maker) single(t *match.Trip) bool { a, _ := m.trips(t); return a == 1 }
func (m *maker) oneDay(t *match.Trip) bool { _, s := m.trips(t); return s == 1 }

func (m *maker) agency(id string) string {
	for _, a := range m.w.Agencies {
		if a.AgencyID == id {
			return a.Name
		}
	}
	return ""
}

func (m *maker) name(t *match.Trip) string {
	if m.r.IntN(2) == 0 {
		return t.Patient.Name
	}
	return natural(t.Patient.Name)
}

func (m *maker) new(kind string, t *match.Trip) *Doc {
	d := &Doc{Kind: kind, Trip: t, Facts: map[string]any{}}
	base := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	d.Received = base.AddDate(0, 0, m.r.IntN(12))
	return d
}

func (m *maker) patient(d *Doc, t *match.Trip) (string, string) {
	d.set("patient_name", t.Patient.Name)
	d.set("patient_dob", t.Patient.DOB)
	return m.name(t), m.date(t.Patient.DOB)
}

var pcsReasons = []string{
	"Bed confined. Unable to get up from bed without help, walk, or sit in a chair.",
	"Contractures of both legs after a stroke. Cannot sit upright safely.",
	"Stage 4 sacral pressure wound. Must lie flat for the whole trip.",
	"Needs oxygen and monitoring by trained staff during the ride.",
}

// ---- Physician certification statements ----

func (m *maker) pcs(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(func(t *match.Trip) bool {
		if kase == "stale" {
			return t.Repetitive && m.oneDay(t)
		}
		return m.oneDay(t)
	})
	d := m.new("pcs", t)
	nm, dob := m.patient(d, t)
	doc := pick(r, Doctors)
	if t.Repetitive {
		doc = Doctors[r.IntN(4)]
	}
	reason := pick(r, pcsReasons)
	d.set("service_date", t.ServiceDate)
	d.set("origin", t.Origin)
	d.set("destination", t.Destination)
	signed := on(t.ServiceDate).AddDate(0, 0, -r.IntN(3))
	if t.Repetitive {
		signed = on(t.ServiceDate).AddDate(0, 0, -r.IntN(40))
	}
	how := "signed"
	d.Signed = "yes"
	switch kase {
	case "unsigned":
		how, d.Signed = "blank", "no"
		d.person("unsigned")
	case "undated":
		how = "undated"
		d.person("signature_not_dated")
	case "electronic":
		how = "electronic"
	case "stale":
		signed = on(t.ServiceDate).AddDate(0, 0, -61-r.IntN(60))
		d.person("signed_too_early")
	}
	if how == "signed" || how == "electronic" {
		d.set("signature_date", signed.Format(day))
	}
	d.set("signer_name", doc) // printed under the line, signed or not
	sd := signed.Format(m.df)
	c := d.page()
	switch layout {
	case "A":
		d.set("member_id", t.MemberID)
		c.Center(120, l.bold, 40, "PHYSICIAN CERTIFICATION STATEMENT")
		c.Center(165, l.reg, 27, "For Non-Emergency Ambulance Transportation")
		y := c.form(l, 130, 260, 1440, [][]cell{
			{{"Patient Name", "patient_name", nm}, {"Date of Birth", "patient_dob", dob}},
			{{"Date of Transport", "service_date", m.date(t.ServiceDate)}, {"Medicare/Member ID", "member_id", t.MemberID}},
			{{"Transported From", "origin", t.Origin}, {"Transported To", "destination", t.Destination}},
			{{"Ambulance Service", "", m.agency(t.AgencyID)}},
		})
		c.Text(130, y+30, l.bold, l.size, "SECTION II - MEDICAL NECESSITY")
		y = c.Para(130, y+80, 1440, l.reg, l.size, "Describe the condition that makes transport by other means unsafe: "+reason)
		y = c.Para(130, y+40, 1440, l.reg, l.size, "I certify that the above information is true and correct based on my evaluation of this patient, and that the patient requires transport by ambulance.")
		d.signLine(c, l, r, y+130, "Signature of Physician", doc, "Date Signed", sd, how, false)
	case "B":
		c.head(l, t.Origin, addr(r), true)
		c.Center(270, l.bold, 34, "Certificate of Medical Necessity - Ambulance Transport (PCS)")
		y := c.form(look{l.reg, l.bold, l.size, 1}, 130, 360, 1440, [][]cell{
			{{"PATIENT", "patient_name", nm}, {"DOB", "patient_dob", dob}, {"TRIP DATE", "service_date", m.date(t.ServiceDate)}},
			{{"PICK UP LOCATION", "origin", t.Origin}, {"DESTINATION", "destination", t.Destination}},
		})
		c.Text(130, y+60, l.bold, l.size, "Check each that applies:")
		y += 110
		for i, s := range []string{"Bed confined", "Danger to self or others", "Needs airway monitoring", "Cannot sit because of wounds"} {
			c.Box(130, y-24, 26, 26)
			if i == 0 || i == 3 {
				c.Line(3, 134, y-20, 152, y-2)
				c.Line(3, 152, y-20, 134, y-2)
			}
			c.Text(175, y, l.reg, l.size, s)
			y += 48
		}
		y = c.Para(130, y+20, 1440, l.reg, l.size, "Remarks: "+reason)
		d.signLine(c, l, r, y+150, "Physician Signature", doc, "Date", sd, how, true)
	default: // C
		c.Text(130, 130, l.bold, 36, "PCS - AMBULANCE PHYSICIAN CERTIFICATION")
		c.Line(4, 130, 155, 1570, 155)
		y := c.form(look{l.reg, l.bold, l.size, 2}, 130, 230, 1300, [][]cell{
			{{"Name of patient", "patient_name", nm}},
			{{"Birth date", "patient_dob", dob}},
			{{"Service date", "service_date", m.date(t.ServiceDate)}},
			{{"Trip number", "trip_id", t.TripID}},
			{{"Origin", "origin", t.Origin}},
			{{"Destination", "destination", t.Destination}},
		})
		d.set("trip_id", t.TripID)
		y = c.Para(130, y+50, 1440, l.reg, l.size, "Medical reason for ambulance: "+reason)
		y = c.Para(130, y+30, 1440, l.reg, l.size, "By signing below the physician or authorized clinician certifies that ambulance transportation is medically necessary.")
		d.signLine(c, l, r, y+140, "Signature of physician or authorized clinician", doc, "Signature date", sd, how, r.IntN(2) == 0)
	}
	return d
}

// ---- Authorizations ----

func (m *maker) authorization(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(func(t *match.Trip) bool { return m.oneDay(t) && (kase != "denied" || !t.Repetitive) })
	d := m.new("authorization", t)
	nm, dob := m.patient(d, t)
	from := on(t.ServiceDate).AddDate(0, 0, -r.IntN(2))
	to := from.AddDate(0, 0, 3+r.IntN(3))
	units := 1
	if t.Repetitive {
		// Covers every ride of the run, so no single trip is named.
		lo, hi := t.ServiceDate, t.ServiceDate
		for _, u := range m.w.Trips {
			if u.Patient == t.Patient && u.AgencyID == t.AgencyID {
				lo, hi = min(lo, u.ServiceDate), max(hi, u.ServiceDate)
			}
		}
		from, to, units = on(lo).AddDate(0, 0, -2), on(hi).AddDate(0, 0, 40), 24
		d.PatientOnly = true
	}
	code := "A0428"
	if !t.Repetitive && r.IntN(2) == 0 {
		code = "A0426"
	}
	d.set("payer_name", t.Payer)
	d.set("auth_number", t.AuthNumber)
	d.set("member_id", t.MemberID)
	d.set("valid_from", from.Format(day))
	d.set("valid_to", to.Format(day))
	d.set("service_code", code)
	word := "APPROVED"
	if kase == "denied" {
		word = "NOT APPROVED"
		d.person("not_approved")
	}
	if layout != "B" {
		d.set("decision", word)
	}
	c := d.page()
	switch layout {
	case "A":
		c.head(l, t.Payer, addr(r), false)
		c.Center(290, l.bold, 38, "NOTICE OF PRIOR AUTHORIZATION")
		y := c.form(l, 130, 390, 1440, [][]cell{
			{{"Authorization Number", "auth_number", t.AuthNumber}, {"Status", "decision", word}},
			{{"Member Name", "patient_name", nm}, {"Member ID", "member_id", t.MemberID}},
			{{"Date of Birth", "patient_dob", dob}, {"Provider", "", m.agency(t.AgencyID)}},
			{{"Effective Date", "valid_from", from.Format(m.df)}, {"Expiration Date", "valid_to", to.Format(m.df)}},
			{{"Procedure Code", "service_code", code}, {"Units", "", fmt.Sprint(units)}},
		})
		c.Para(130, y+50, 1440, l.reg, l.size, "This authorization is not a guarantee of payment. Payment depends on eligibility on the date of service.")
	case "B":
		c.head(l, t.Payer, "Utilization Management Department", true)
		c.Text(130, 290, l.reg, l.size, d.Received.AddDate(0, 0, -3).Format("January 2, 2006"))
		c.Text(130, 350, l.reg, l.size, "To: "+m.agency(t.AgencyID))
		verb := "has been approved"
		if kase == "denied" {
			verb = "was not approved"
		}
		y := c.Para(130, 430, 1440, l.reg, l.size, "Your request for ambulance transportation "+verb+". Please keep this letter for your records.")
		y = c.form(look{l.reg, l.bold, l.size, 2}, 130, y+50, 1300, [][]cell{
			{{"Auth #", "auth_number", t.AuthNumber}},
			{{"Patient", "patient_name", nm}},
			{{"DOB", "patient_dob", dob}},
			{{"Subscriber ID", "member_id", t.MemberID}},
			{{"Service", "service_code", code}},
		})
		c.Para(130, y+30, 1440, l.reg, l.size, "This authorization is valid from {valid_from|"+from.Format(m.df)+"} through {valid_to|"+to.Format(m.df)+"}.")
	default:
		c.head(l, t.Payer, addr(r), true)
		c.Center(260, l.bold, 34, "Transportation Authorization Approval Form")
		c.form(look{l.reg, l.bold, l.size, 1}, 130, 350, 1440, [][]cell{
			{{"AUTHORIZATION NO.", "auth_number", t.AuthNumber}, {"DECISION", "decision", word}, {"UNITS APPROVED", "", fmt.Sprint(units)}},
			{{"MEMBER", "patient_name", nm}, {"MEMBER NUMBER", "member_id", t.MemberID}, {"DATE OF BIRTH", "patient_dob", dob}},
			{{"START DATE", "valid_from", from.Format(m.df)}, {"END DATE", "valid_to", to.Format(m.df)}, {"HCPCS CODE", "service_code", code}},
			{{"FROM", "", t.Origin}, {"TO", "", t.Destination}},
		})
	}
	return d
}

// ---- Hospital face sheets ----

func (m *maker) faceSheet(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(func(t *match.Trip) bool {
		return m.single(t) && strings.Contains(strings.Join(Hospitals, "|"), t.Destination)
	})
	d := m.new("face_sheet", t)
	nm, dob := m.patient(d, t)
	if kase == "stranger" {
		d.Trip = nil
		nm, dob = "Zellweger, Ambrose", m.date("1950-04-17")
		d.set("patient_name", nm)
		d.set("patient_dob", "1950-04-17")
		d.person("no_match")
	}
	mem := t.MemberID
	if kase == "stranger" {
		mem = "0QQ55510293"
	}
	mrn := digits(r, 7)
	d.set("facility_name", t.Destination)
	d.set("medical_record_number", mrn)
	d.set("admit_date", t.ServiceDate)
	d.set("payer_name", t.Payer)
	d.set("member_id", mem)
	street := fmt.Sprintf("%d %s", 100+r.IntN(900), "Kestrel Way")
	ssn := "000-00-0000"
	c := d.page()
	c.head(l, t.Destination, addr(r), layout != "B")
	switch layout {
	case "A":
		c.Center(260, l.bold, 36, "PATIENT FACE SHEET")
		y := c.form(l, 130, 350, 1440, [][]cell{
			{{"Patient Name", "patient_name", nm}, {"MRN", "medical_record_number", mrn}},
			{{"Date of Birth", "patient_dob", dob}, {"Sex", "", pick(r, []string{"F", "M"})}},
			{{"SSN", "", ssn}, {"Phone", "", "(713) 555-0142"}},
			{{"Address", "", street}, {"City", "", "Fennmoor, TX 77034"}},
			{{"Admit Date", "admit_date", m.date(t.ServiceDate)}, {"Attending Physician", "", pick(r, Doctors)}},
		})
		c.Text(130, y+40, l.bold, l.size, "PRIMARY INSURANCE")
		c.form(l, 130, y+100, 1440, [][]cell{
			{{"Insurance Company", "payer_name", t.Payer}, {"Policy Number", "member_id", mem}},
			{{"Subscriber", "", "Self"}, {"Group", "", "G" + digits(r, 5)}},
		})
	case "B":
		c.Text(130, 280, l.bold, 34, "ADMISSION RECORD")
		c.form(look{l.reg, l.bold, l.size, 1}, 130, 360, 1440, [][]cell{
			{{"PATIENT NAME", "patient_name", nm}, {"BIRTHDATE", "patient_dob", dob}, {"AGE", "", "7" + digits(r, 1)}},
			{{"MEDICAL RECORD NO.", "medical_record_number", mrn}, {"ACCOUNT NO.", "", digits(r, 9)}, {"ADMISSION DATE", "admit_date", m.date(t.ServiceDate)}},
			{{"STREET", "", street}, {"EMERGENCY CONTACT", "", "Spouse (713) 555-0119"}},
			{{"PRIMARY PAYER", "payer_name", t.Payer}, {"INSURED ID", "member_id", mem}},
			{{"ADMITTING DIAGNOSIS", "", "Weakness"}, {"ARRIVED BY", "", "Ambulance"}},
		})
	default:
		c.Center(260, l.bold, 34, "Registration Summary / Demographics")
		y := c.form(look{l.reg, l.bold, l.size, 2}, 130, 350, 1300, [][]cell{
			{{"Name", "patient_name", nm}},
			{{"DOB", "patient_dob", dob}},
			{{"Med Rec #", "medical_record_number", mrn}},
			{{"Date of admission", "admit_date", m.date(t.ServiceDate)}},
			{{"Home address", "", street}},
			{{"Next of kin", "", "Rosa (daughter)"}},
		})
		c.Text(130, y+30, l.bold, l.size, "Insurance information")
		c.form(look{l.reg, l.bold, l.size, 2}, 130, y+85, 1300, [][]cell{
			{{"Plan name", "payer_name", t.Payer}},
			{{"Member ID", "member_id", mem}},
		})
	}
	return d
}

// ---- Paper payment statements ----

type payLine struct {
	t                             *match.Trip
	Billed, Allowed, Paid, Owes   int64
	Claim, Name, Date, PayerClaim string
}

func (m *maker) statement(layout, kase string) *Doc {
	r, l := m.r, m.l
	t0 := m.trip(nil)
	n := 2 + r.IntN(4)
	if kase == "single" {
		n = 1
	}
	if kase == "long" {
		n = 14
	}
	var ls []payLine
	seen := map[string]bool{}
	var total int64
	for i := 0; len(ls) < n && i < 5000; i++ {
		t := m.trip(func(t *match.Trip) bool {
			return t.AgencyID == t0.AgencyID && (t.Payer == t0.Payer || n > 5) && !seen[t.TripID]
		})
		seen[t.TripID] = true
		al := t.ChargeCents * int64(30+r.IntN(40)) / 100
		pd := al * int64(70+r.IntN(31)) / 100
		if r.IntN(9) == 0 {
			pd = 0
		}
		ls = append(ls, payLine{t, t.ChargeCents, al, pd, al - pd, t.ClaimID, t.Patient.Name, t.ServiceDate, t.PayerClaimNumber})
		total += pd
	}
	d := m.new("payment_statement", ls[0].t)
	if n > 1 {
		d.Trip = nil
		d.PatientOnly = true
	}
	shown := total
	if kase == "bad_total" {
		shown += 10000
		d.person("total_does_not_add_up")
	}
	check := digits(r, 7)
	paid := d.Received.AddDate(0, 0, -4)
	d.set("payer_name", t0.Payer)
	d.set("payment_number", check)
	d.set("payment_date", paid.Format(day))
	d.set("total_paid_cents", shown)
	d.set("agency_id", t0.AgencyID)
	d.set("lines", ls)
	title := map[string]string{"A": "EXPLANATION OF BENEFITS", "B": "Remittance Advice", "C": "PROVIDER PAYMENT STATEMENT"}[layout]
	heads := map[string][]string{
		"A": {"Claim Number", "Patient", "Service Date", "Billed", "Allowed", "Paid", "Patient Owes"},
		"B": {"Patient Name", "Acct No", "DOS", "Charges", "Allowed Amt", "Payment", "Pt Resp"},
		"C": {"Your Claim No.", "Member Name", "Date of Service", "Charge", "Allowed", "Amount Paid", "Patient Share"},
	}[layout]
	xs := []float64{130, 330, 650, 850, 1020, 1200, 1390}
	if layout == "B" {
		xs = []float64{130, 460, 650, 850, 1020, 1200, 1390}
	}
	per := 11
	pages := (len(ls) + per - 1) / per
	for p := 0; p < pages; p++ {
		c := d.page()
		c.head(l, t0.Payer, addr(r), layout == "C")
		c.Text(130, 260, l.bold, 36, title)
		if pages > 1 {
			c.Text(1380, 260, l.reg, 25, fmt.Sprintf("Page %d of %d", p+1, pages))
		}
		y := 330.0
		if layout == "B" {
			y = c.form(l, 130, y, 1440, [][]cell{{{"Payee", "", m.agency(t0.AgencyID)}, {"EFT/Check No.", "payment_number", check}}, {{"Issue Date", "payment_date", paid.Format(m.df)}, {"Payment Amount", "total_paid_cents", money(shown)}}})
		} else {
			y = c.form(l, 130, y, 1440, [][]cell{{{"Provider", "", m.agency(t0.AgencyID)}, {"Check Number", "payment_number", check}}, {{"Payment Date", "payment_date", paid.Format(m.df)}, {"Total Paid", "total_paid_cents", money(shown)}}})
		}
		y += 40
		small := l.size * 0.84
		for i, h := range heads {
			c.Text(xs[i], y, l.bold, small*0.92, h)
		}
		c.Line(3, 130, y+14, 1570, y+14)
		y += 56
		for i := p * per; i < min(len(ls), (p+1)*per); i++ {
			q := ls[i]
			vals := []string{q.Claim, q.Name, on(q.Date).Format("01/02/2006"), money(q.Billed), money(q.Allowed), money(q.Paid), money(q.Owes)}
			if layout == "B" {
				vals[0], vals[1] = vals[1], vals[0]
			}
			for k, v := range vals {
				c.Fact(fmt.Sprintf("line%d.%d", i, k), xs[k], y, l.reg, small, v)
			}
			y += 58
		}
		if p == pages-1 {
			c.Line(2, 130, y-28, 1570, y-28)
			c.Text(850, y+14, l.bold, small, "Total")
			c.Text(1200, y+14, l.bold, small, money(shown))
		}
	}
	return d
}

// ---- Denials ----

var denials = []struct{ code, text string }{
	{"CO-50", "The service was not medically necessary."},
	{"CO-16", "The claim lacks information needed to decide it."},
	{"CO-197", "Prior authorization was not obtained before the service."},
	{"CO-29", "The time limit for filing has expired."},
	{"CO-109", "This claim is not covered by this payer."},
}

var numWords = map[int]string{30: "thirty", 45: "forty-five", 60: "sixty", 90: "ninety", 120: "one hundred twenty", 180: "one hundred eighty"}

func (m *maker) denial(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("denial_letter", t)
	nm := m.name(t)
	d.set("patient_name", t.Patient.Name)
	why := pick(r, denials)
	letter := d.Received.AddDate(0, 0, -2-r.IntN(6))
	n := pick(r, []int{60, 90, 120, 180})
	d.set("payer_name", t.Payer)
	d.set("claim_id", t.ClaimID)
	d.set("service_date", t.ServiceDate)
	d.set("letter_date", letter.Format(day))
	d.set("denial_code", why.code)
	d.set("denied_cents", t.ChargeCents)
	due := letter.AddDate(0, 0, n)
	var how string
	switch kase {
	case "stated":
		how = "Your written appeal must be received by {reply_by|" + due.Format("January 2, 2006") + "}."
	case "words":
		how = fmt.Sprintf("You have the right to appeal. You must file your appeal {reply_by|within %s (%d) days from the date of this letter.}", numWords[n], n)
	case "receipt":
		due = d.Received.AddDate(0, 0, n)
		d.FromReceipt = n
		how = fmt.Sprintf("Appeals must be submitted {reply_by|within %d calendar days of receipt of this notice.}", n)
	case "no_deadline":
		due = time.Time{}
		how = "You may appeal this decision by writing to the address above."
		d.person("no_deadline_found")
	case "two":
		how = fmt.Sprintf("A peer-to-peer call may be requested within 14 days of the date of this letter. To appeal, send a written request {reply_by|within %d days of the date of this letter.} We will answer an appeal within 30 days.", n)
	default:
		how = fmt.Sprintf("If you disagree, you may request an appeal {reply_by|within %d days of the date of this notice.}", n)
	}
	if !due.IsZero() {
		d.ReplyBy = due.Format(day)
	}
	c := d.page()
	c.head(l, t.Payer, addr(r), layout == "B")
	ld := letter.Format("January 2, 2006")
	switch layout {
	case "A":
		c.Fact("letter_date", 130, 270, l.reg, l.size, ld)
		c.Text(130, 340, l.reg, l.size, m.agency(t.AgencyID))
		c.Text(130, 378, l.reg, l.size, "Billing Department")
		c.Text(130, 460, l.bold, l.size+4, "RE: NOTICE OF CLAIM DENIAL")
		y := c.form(l, 130, 520, 1440, [][]cell{
			{{"Patient", "patient_name", nm}, {"Claim Number", "claim_id", t.ClaimID}},
			{{"Date of Service", "service_date", m.date(t.ServiceDate)}, {"Amount Denied", "denied_cents", money(t.ChargeCents)}},
		})
		y = c.Para(130, y+30, 1440, l.reg, l.size, "We reviewed the claim listed above and we are unable to pay it. Reason code {denial_code|"+why.code+"}: "+why.text)
		y = c.Para(130, y+25, 1440, l.reg, l.size, how)
		c.Text(130, y+60, l.reg, l.size, "Claims Review Unit")
	case "B":
		c.Center(260, l.bold, 36, "ADVERSE BENEFIT DETERMINATION")
		y := c.form(look{l.reg, l.bold, l.size, 2}, 130, 340, 1300, [][]cell{
			{{"Notice date", "letter_date", ld}},
			{{"Member", "patient_name", nm}},
			{{"Provider claim no.", "claim_id", t.ClaimID}},
			{{"Our claim no.", "payer_claim_number", t.PayerClaimNumber}},
			{{"Service date", "service_date", m.date(t.ServiceDate)}},
			{{"Billed amount denied", "denied_cents", money(t.ChargeCents)}},
			{{"Denial code", "denial_code", why.code}},
		})
		d.set("payer_claim_number", t.PayerClaimNumber)
		y = c.Para(130, y+30, 1440, l.reg, l.size, "Explanation: "+why.text)
		y = c.Para(130, y+25, 1440, l.reg, l.size, "Your appeal rights: "+how)
	default:
		c.Text(1150, 270, l.reg, l.size, "Date: ")
		c.Fact("letter_date", 1240, 270, l.reg, l.size, ld)
		c.Text(130, 340, l.reg, l.size, "To: "+m.agency(t.AgencyID))
		y := c.Para(130, 440, 1440, l.reg, l.size, "This letter is about claim {claim_id|"+t.ClaimID+"} for {patient_name|"+natural(t.Patient.Name)+"}, date of service {service_date|"+m.date(t.ServiceDate)+"}. The claim for {denied_cents|"+money(t.ChargeCents)+"} has been denied.")
		y = c.Para(130, y+20, 1440, l.reg, l.size, "Denial reason: {denial_code|"+why.code+"} - "+why.text)
		y = c.Para(130, y+20, 1440, l.reg, l.size, how)
		c.Text(130, y+60, l.reg, l.size, "Sincerely,")
		c.Text(130, y+110, l.reg, l.size, "Appeals and Grievances")
	}
	return d
}

// ---- Records requests ----

var itemWords = map[string][]string{
	"patient_care_report":     {"Patient care report", "Ambulance run report", "Complete run sheet (PCR)"},
	"dispatch_record":         {"Dispatch record", "CAD dispatch log", "Dispatch times and notes"},
	"physician_certification": {"Physician certification statement", "PCS form", "Signed PCS"},
	"signature_form":          {"Patient signature form", "Assignment of benefits form", "Signature form"},
	"itemized_bill":           {"Itemized bill", "Itemized statement of charges", "Itemized billing statement"},
	"claim_form":              {"Copy of the claim form", "CMS-1500 claim form", "Claim form as filed"},
	"mileage_log":             {"Mileage log", "Odometer readings", "Mileage records"},
	"crew_certifications":     {"Crew certifications", "Crew licenses", "EMT and paramedic certifications"},
	"ecg_strips":              {"ECG strips", "Cardiac monitor strips", "EKG tracings"},
}

var itemOrder = func() []string {
	var ks []string
	for k := range itemWords {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}()

func (m *maker) request(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("records_request", t)
	nm, dob := m.patient(d, t)
	letter := d.Received.AddDate(0, 0, -2-r.IntN(5))
	n := pick(r, []int{15, 20, 30, 45})
	due := letter.AddDate(0, 0, n)
	ref := "RR-" + digits(r, 6)
	who := t.Payer
	d.set("service_date", t.ServiceDate)
	d.set("letter_date", letter.Format(day))
	d.set("reference_number", ref)
	perm := r.Perm(len(itemOrder))
	var items []string
	for _, i := range perm[:2+r.IntN(4)] {
		items = append(items, itemOrder[i])
	}
	unknown := ""
	switch kase {
	case "everything":
		d.person("asks_for_everything")
	case "odd_item":
		unknown = "Vehicle maintenance history"
		d.person("item_not_recognized")
	case "attorney":
		who = "Haldane & Pruett, Attorneys at Law"
		d.person("legal")
	case "patient_unsigned":
		who = natural(t.Patient.Name)
		d.Signed = "no"
		d.person("unsigned")
	case "patient_signed":
		who = natural(t.Patient.Name)
		d.Signed = "yes"
		d.person("requester_not_known")
	case "no_deadline":
		due = time.Time{}
		d.person("no_deadline_found")
	}
	d.set("requester_name", who)
	dueText := fmt.Sprintf("Please respond {reply_by|within %d days of the date of this letter.}", n)
	switch {
	case due.IsZero():
		dueText = "Please send the records as soon as you can."
	case layout == "B" || r.IntN(2) == 0:
		dueText = "Records must be received no later than {reply_by|" + due.Format(m.df) + "}."
	}
	if !due.IsZero() {
		d.ReplyBy = due.Format(day)
	}
	c := d.page()
	c.head(l, who, addr(r), layout == "C")
	ld := letter.Format("January 2, 2006")
	list := func(y float64) float64 {
		if kase == "everything" {
			return c.Para(170, y, 1350, l.reg, l.size, "Any and all records in your possession for this patient.")
		}
		sort.Strings(items)
		d.Items = append([]string{}, items...)
		if layout == "C" { // a printed list with only some boxes ticked
			for _, k := range itemOrder {
				c.Box(150, y-25, 27, 27)
				for _, w := range items {
					if w == k {
						c.Line(3.5, 153, y-14, 162, y-3, 180, y-30)
					}
				}
				c.Fact("item."+k, 200, y, l.reg, l.size, itemWords[k][0])
				y += 46
			}
			if unknown != "" {
				c.Box(150, y-25, 27, 27)
				c.Line(3.5, 153, y-14, 162, y-3, 180, y-30)
				c.Text(200, y, l.reg, l.size, "Other: "+unknown)
				y += 46
			}
			return y
		}
		for i, k := range items {
			b := "-"
			if layout == "B" {
				b = fmt.Sprintf("%d.", i+1)
			}
			c.Text(160, y, l.reg, l.size, b)
			c.Fact("item."+k, 205, y, l.reg, l.size, pick(r, itemWords[k]))
			y += 46
		}
		if unknown != "" {
			b := "-"
			if layout == "B" {
				b = fmt.Sprintf("%d.", len(items)+1)
			}
			c.Text(160, y, l.reg, l.size, b)
			c.Text(205, y, l.reg, l.size, unknown)
			y += 46
		}
		return y
	}
	if kase != "everything" {
		for _, k := range items {
			on := false
			for _, x := range t.Records {
				on = on || x.Type == k
			}
			if !on {
				d.person("record_not_on_file")
				break
			}
		}
	}
	var y float64
	switch layout {
	case "A":
		c.Fact("letter_date", 130, 270, l.reg, l.size, ld)
		c.Text(130, 330, l.reg, l.size, m.agency(t.AgencyID)+", Attn: Medical Records")
		c.Text(130, 410, l.bold, l.size+4, "REQUEST FOR MEDICAL RECORDS")
		y = c.form(l, 130, 470, 1440, [][]cell{
			{{"Patient", "patient_name", nm}, {"Date of Birth", "patient_dob", dob}},
			{{"Date of Service", "service_date", m.date(t.ServiceDate)}, {"Reference No.", "reference_number", ref}},
		})
		y = c.Para(130, y+20, 1440, l.reg, l.size, "We are reviewing a claim for the patient above. Please send copies of the following records:")
		y = list(y + 15)
		if len(items)%2 == 0 && kase == "plain" {
			y = c.Para(130, y+15, 1440, l.reg, l.size, "Please do not send crew schedules or other patients' records.")
		}
		y = c.Para(130, y+15, 1440, l.reg, l.size, dueText)
	case "B":
		c.Text(130, 260, l.bold, 34, "Additional Documentation Request")
		y = c.form(look{l.reg, l.bold, l.size, 2}, 130, 330, 1300, [][]cell{
			{{"Letter date", "letter_date", ld}},
			{{"Case number", "reference_number", ref}},
			{{"Patient name", "patient_name", nm}},
			{{"DOB", "patient_dob", dob}},
			{{"Service date", "service_date", m.date(t.ServiceDate)}},
			{{"Claim number", "claim_id", t.ClaimID}},
		})
		d.set("claim_id", t.ClaimID)
		y = c.Para(130, y+20, 1440, l.reg, l.size, "To complete our review we need the documents listed below:")
		y = list(y + 15)
		y = c.Para(130, y+15, 1440, l.reg, l.size, dueText)
	default:
		c.Center(260, l.bold, 34, "MEDICAL RECORDS REQUEST FORM")
		y = c.form(look{l.reg, l.bold, l.size, 1}, 130, 340, 1440, [][]cell{
			{{"PATIENT NAME", "patient_name", nm}, {"DATE OF BIRTH", "patient_dob", dob}},
			{{"DATE OF SERVICE", "service_date", m.date(t.ServiceDate)}, {"REQUEST DATE", "letter_date", ld}, {"REFERENCE NUMBER", "reference_number", ref}},
		})
		c.Text(130, y+30, l.bold, l.size, "Records requested (check all that apply):")
		y = list(y + 90)
		y = c.Para(130, y+15, 1440, l.reg, l.size, dueText)
	}
	if strings.HasPrefix(kase, "patient_") {
		how := "signed"
		if kase == "patient_unsigned" {
			how = "blank"
		}
		c.Text(130, y+20, l.reg, l.size, "I ask that these records be released to me.")
		d.signLine(c, l, r, y+140, "Signature of patient", natural(t.Patient.Name), "Date", ld, how, layout == "B")
		if how == "signed" {
			d.set("signature_date", letter.Format(day))
		}
	}
	return d
}

// ---- Insurance cards ----

func (m *maker) card(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.single)
	d := m.new("insurance_card", t)
	mem := t.MemberID
	if kase == "new_id" {
		mem = member(r, t.Payer)
		d.person("new_member_id")
		d.PatientOnly = true // whose it is can be told; the number is for a person
	}
	d.set("patient_name", t.Patient.Name)
	d.set("payer_name", t.Payer)
	d.set("member_id", mem)
	grp := digits(r, 6)
	d.set("group_number", grp)
	c := &Canvas{W: 1700, H: 1070}
	c.Text(560, 1050, "sans", 18, "Made-up sample. Not a real card.")
	d.Sheets = append(d.Sheets, c)
	c.Box(20, 20, 1660, 1000)
	big := look{l.reg, l.bold, 44, l.form}
	c.Text(80, 130, l.bold, 66, t.Payer)
	switch layout {
	case "A":
		big.form = 0
		c.form(big, 80, 300, 1560, [][]cell{
			{{"Member Name", "patient_name", natural(t.Patient.Name)}},
			{{"Member ID", "member_id", mem}, {"Group No", "group_number", grp}},
			{{"RxBIN", "", "0" + digits(r, 5)}, {"RxPCN", "", "ADV"}},
			{{"Office Visit", "", "$25"}, {"ER", "", "$250"}},
		})
		c.Text(80, 900, l.reg, 34, "Customer Service (800) 555-0162")
	case "B":
		c.Text(1200, 130, l.reg, 40, "PPO PLAN")
		big.form = 1
		big.size = 48
		c.form(big, 80, 300, 1540, [][]cell{
			{{"SUBSCRIBER", "patient_name", strings.ToUpper(natural(t.Patient.Name))}},
			{{"IDENTIFICATION NUMBER", "member_id", mem}, {"GROUP NUMBER", "group_number", grp}},
			{{"COPAY", "", "Office $30  ER $300"}, {"EFFECTIVE", "", "01/01/2026"}},
		})
		c.Text(80, 960, l.reg, 32, "Present this card when you receive care.")
	default:
		c.Fact("patient_name", 80, 330, l.bold, 52, natural(t.Patient.Name))
		big.form = 0
		c.form(big, 80, 440, 1500, [][]cell{
			{{"ID", "member_id", mem}},
			{{"GRP", "group_number", grp}, {"Plan", "", "HMO"}},
			{{"Payer ID", "", digits(r, 5)}},
		})
		c.Text(80, 880, l.reg, 34, "Members: call (800) 555-0177. Providers: submit claims to the address on the back.")
	}
	return d
}

// ---- Checks ----

var ones = strings.Fields("zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen")
var tens = strings.Fields("x x twenty thirty forty fifty sixty seventy eighty ninety")

func words(n int64) string {
	switch {
	case n < 20:
		return ones[n]
	case n < 100:
		s := tens[n/10]
		if n%10 > 0 {
			s += "-" + ones[n%10]
		}
		return s
	case n < 1000:
		s := ones[n/100] + " hundred"
		if n%100 > 0 {
			s += " " + words(n%100)
		}
		return s
	}
	s := words(n/1000) + " thousand"
	if n%1000 > 0 {
		s += " " + words(n%1000)
	}
	return s
}

func (m *maker) check(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(nil)
	d := m.new("check", t)
	cents := t.ChargeCents * int64(25+r.IntN(50)) / 100
	no := digits(r, 6)
	dt := d.Received.AddDate(0, 0, -3-r.IntN(5))
	d.set("payer_name", t.Payer)
	d.set("payment_number", no)
	d.set("check_date", dt.Format(day))
	d.set("amount_cents", cents)
	d.set("amount_in_words_cents", cents)
	d.set("claim_id", t.ClaimID)
	d.Signed = "yes"
	inWords := cents
	switch kase {
	case "unsigned":
		d.Signed = "no"
		d.person("unsigned")
	case "amounts_differ":
		inWords += 20000
		d.set("amount_in_words_cents", inWords)
		d.person("check_amounts_differ")
	case "no_claim":
		delete(d.Facts, "claim_id")
		d.Trip = nil
		d.person("no_match")
	}
	w := words(inWords / 100)
	w = strings.ToUpper(w[:1]) + w[1:] + fmt.Sprintf(" and %02d/100", inWords%100)
	c := &Canvas{W: 1700, H: 760}
	if layout == "B" { // a check with its stub on one sheet
		c = &Canvas{W: 1700, H: 2200}
	}
	d.Sheets = append(d.Sheets, c)
	c.Text(560, 745, "sans", 18, "Made-up sample. Not negotiable.")
	c.Text(80, 90, l.bold, 38, t.Payer)
	c.Text(80, 130, l.reg, 25, pick(r, streets)+", Fennmoor, TX 77034")
	c.Fact("payment_number", 1430, 90, l.bold, 38, no)
	switch layout {
	case "A", "B":
		c.Text(1050, 190, l.reg, l.size, "Date")
		c.Fact("check_date", 1130, 190, l.reg, l.size, dt.Format(m.df))
		c.Text(80, 290, l.reg, 25, "PAY TO THE ORDER OF")
		c.Text(420, 290, l.reg, l.size+4, m.agency(t.AgencyID))
		c.Line(2, 410, 298, 1180, 298)
		c.Box(1240, 250, 320, 60)
		c.Fact("amount_cents", 1255, 292, l.bold, l.size+6, money(cents))
		c.Text(80, 370, l.reg, l.size+2, w)
		c.Line(2, 80, 380, 1330, 380)
		c.Text(1350, 375, l.reg, l.size, "DOLLARS")
		c.Text(80, 560, l.reg, 25, "MEMO")
		if kase != "no_claim" {
			w := c.Text(190, 560, l.reg, l.size, "Claim ")
			c.Fact("claim_id", 190+w, 560, l.reg, l.size, t.ClaimID)
		}
		c.Line(2, 180, 568, 800, 568)
		c.Line(2, 1000, 560, 1600, 560)
		c.Text(1180, 592, l.reg, 23, "AUTHORIZED SIGNATURE")
		if kase != "unsigned" {
			c.Sign(r, 1060, 556, 380)
		}
	default:
		c.Text(1050, 190, l.reg, l.size, "Check Date:")
		c.Fact("check_date", 1230, 190, l.reg, l.size, dt.Format(m.df))
		c.Text(80, 260, l.reg, l.size, "Pay exactly")
		c.Text(80, 310, l.reg, l.size+2, w+" dollars")
		c.Fact("amount_cents", 1255, 310, l.bold, l.size+8, "***"+strings.TrimPrefix(money(cents), "$"))
		c.Text(80, 390, l.reg, l.size, "To the order of: "+m.agency(t.AgencyID))
		if kase != "no_claim" {
			c.Text(80, 520, l.reg, l.size, "For:")
			w := c.Fact("claim_id", 150, 520, l.reg, l.size, t.ClaimID)
			c.Text(165+w, 520, l.reg, l.size, natural(t.Patient.Name))
		}
		c.Line(2, 1000, 600, 1600, 600)
		c.Text(1180, 632, l.reg, 23, "Signature")
		if kase != "unsigned" {
			c.Sign(r, 1060, 596, 380)
		}
	}
	if layout == "B" {
		c.Line(2, 0, 800, 1700, 800)
		c.Text(80, 900, l.bold, l.size, "Remittance detail - detach before depositing")
		c.form(l, 80, 980, 1500, [][]cell{
			{{"Check No", "payment_number", no}, {"Amount", "amount_cents", money(cents)}},
		})
		if kase != "no_claim" {
			c.form(l, 80, 1050, 1500, [][]cell{{{"Claim", "claim_id", t.ClaimID}, {"Patient", "", t.Patient.Name}}, {{"Date of Service", "", m.date(t.ServiceDate)}}})
		}
	}
	return d
}

// ---- Legal letters ----

func (m *maker) legal(layout, kase string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("legal_letter", t)
	d.person("legal")
	nm, dob := natural(t.Patient.Name), m.date(t.Patient.DOB)
	d.set("patient_name", t.Patient.Name)
	letter := d.Received.AddDate(0, 0, -2-r.IntN(5))
	due := letter.AddDate(0, 0, 14+r.IntN(20))
	d.ReplyBy = due.Format(day)
	firm := pick(r, []string{"Haldane & Pruett, Attorneys at Law", "The Law Offices of Imogen Stratford", "Corbel Whitlock LLP"})
	c := d.page()
	ld := letter.Format("January 2, 2006")
	switch layout {
	case "A": // subpoena
		cause := "2026-" + digits(r, 5)
		c.Center(150, l.bold, 34, "CAUSE NO. "+cause)
		c.Fact("patient_name", 130, 240, l.reg, l.size, strings.ToUpper(nm))
		c.Text(130+width(l.reg, l.size, strings.ToUpper(nm)), 240, l.reg, l.size, ", Plaintiff")
		c.Text(130, 290, l.reg, l.size, "v.")
		c.Text(130, 340, l.reg, l.size, "HOLLOWAY FREIGHT CO., Defendant")
		c.Text(1000, 290, l.reg, l.size, "IN THE DISTRICT COURT")
		c.Center(450, l.bold, 38, "SUBPOENA DUCES TECUM")
		y := c.Para(130, 530, 1440, l.reg, l.size, "TO: Custodian of Records, "+m.agency(t.AgencyID)+". You are commanded to produce the records of {patient_name|"+nm+"}, date of birth {patient_dob|"+dob+"}, for care on {service_date|"+m.date(t.ServiceDate)+"}. You must produce the records on or before {reply_by|"+due.Format("January 2, 2006")+"}. Failure to obey this subpoena may be treated as contempt of court.")
		c.Para(130, y+60, 800, l.reg, l.size, "Issued {letter_date|"+ld+"}")
		d.set("letter_date", letter.Format(day))
		d.set("patient_dob", t.Patient.DOB)
		d.set("service_date", t.ServiceDate)
		d.set("reference_number", cause)
	case "B": // letter of representation and lien
		c.head(l, firm, addr(r), true)
		c.Fact("letter_date", 130, 280, l.reg, l.size, ld)
		c.Para(130, 350, 1440, l.reg, l.size, "Re: Our client {patient_name|"+nm+"}, injury of {service_date|"+m.date(t.ServiceDate)+"}")
		d.set("sender_name", firm)
		y := c.Para(130, 440, 1440, l.reg, l.size, "Please be advised that this firm represents {patient_name|"+nm+"} for injuries sustained on {service_date|"+m.date(t.ServiceDate)+"}. Stop all collection activity and send any notice of lien to this office. Please reply in writing by {reply_by|"+due.Format("January 2, 2006")+"}.")
		c.Text(130, y+60, l.reg, l.size, "Very truly yours,")
		c.Sign(r, 150, y+150, 320)
		d.set("letter_date", letter.Format(day))
		d.set("service_date", t.ServiceDate)
	default: // demand to preserve evidence
		c.head(l, firm, addr(r), false)
		c.Para(130, 280, 900, l.reg, l.size, "Date: {letter_date|"+ld+"}")
		d.set("sender_name", firm)
		c.Text(130, 350, l.bold, l.size, "NOTICE TO PRESERVE EVIDENCE AND NOTICE OF CLAIM")
		y := c.Para(130, 430, 1440, l.reg, l.size, "To "+m.agency(t.AgencyID)+": Our office has been retained by the family of {patient_name|"+nm+"}. You are asked to preserve all vehicle, dispatch and crew records from {service_date|"+m.date(t.ServiceDate)+"}. Confirm in writing no later than {reply_by|"+due.Format(m.df)+"} that you will do so. Litigation may follow.")
		c.Text(130, y+60, l.reg, l.size, "Counsel for the family")
		d.set("letter_date", letter.Format(day))
		d.set("service_date", t.ServiceDate)
	}
	return d
}

// ---- Things that are none of the nine ----

func (m *maker) other(layout, _ string) *Doc {
	r, l := m.r, m.l
	d := m.new("other", nil)
	d.person("unknown_kind")
	c := d.page()
	switch layout {
	case "A":
		c.Center(200, l.bold, 60, "HOLIDAY SALE ON TIRES")
		c.Para(130, 320, 1440, l.reg, 36, "Fleet managers save 20 percent on every set this month. Call our shop at (713) 555-0133 to book a time. Free brake check with any service.")
	case "B":
		c.head(l, "Fennmoor Oxygen Supply", addr(r), false)
		c.Text(130, 280, l.bold, 36, "INVOICE")
		c.form(l, 130, 350, 1440, [][]cell{{{"Invoice No", "", digits(r, 5)}, {"Terms", "", "Net 30"}}, {{"Item", "", "Oxygen cylinder, size D"}, {"Amount Due", "", "$412.50"}}})
	default:
		c.head(l, "City of Fennmoor", "Office of Vehicle Permits", true)
		c.Para(130, 330, 1440, l.reg, l.size, "Your ambulance permit renewal is ready for pickup. Bring a photo ID and this notice to the front counter during office hours.")
	}
	return d
}
