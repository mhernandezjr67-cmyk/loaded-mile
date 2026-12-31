package fake

// Patient signature forms: the paper that lets the agency bill. The first set was
// drawn before the reader learned them, the second after.

func formRecipes() []recipe {
	cases := []string{"patient", "representative", "patient", "crew", "patient", "unsigned", "representative", "undated", "patient", "crew_alone", "patient", "no_reason"}
	return []recipe{
		{"signature_form", (*maker).formOne, []string{"A", "B", "C"}, cases},
		{"signature_form", (*maker).formOne, []string{"C", "A", "B"}, cases},
		{"other", (*maker).notAForm, []string{"A", "B"}, []string{"plain"}},
		{"pcs", (*maker).pcs, []string{"A", "B", "C"}, []string{"plain", "plain", "unsigned"}},
		{"authorization", (*maker).authorization, []string{"A", "B", "C"}, []string{"plain"}},
	}
}

var (
	kin      = [][2]string{{"Marabel", "Daughter"}, {"Corwin", "Son"}, {"Philippa", "Wife"}, {"Thaddeus", "Husband"}, {"Odalys", "Legal guardian"}, {"Renwick", "Brother"}}
	whyNot   = []string{"Unconscious", "Confused, does not know the date", "Severe tremor in both hands", "Sedated by the hospital"}
	crewName = []string{"Dale Whitcombe", "Priya Longacre", "Tobin Marsh", "Selene Orchard"}
	nurses   = []string{"Greta Hollis, RN", "Amos Tilley, RN", "Noor Sandbrook, LVN"}
)

type signed struct {
	who, name, relation, why, date string
	present, dated                 bool
}

// signers decides who signed and writes the truth.
func (m *maker) signers(d *Doc, kase string) map[string]signed {
	r, t := m.r, d.Trip
	date := t.ServiceDate
	out := map[string]signed{}
	last := cutName(t.Patient.Name)
	put := func(who, name string) {
		s := signed{who: who, name: name, date: date, present: true, dated: kase != "undated"}
		out[who] = s
	}
	d.Signed = "yes"
	k := pick(r, kin)
	why := pick(r, whyNot)
	switch kase {
	case "patient", "undated":
		put("patient", natural(t.Patient.Name))
		d.Signer = "patient"
		if kase == "undated" {
			d.person("signature_not_dated")
		}
	case "representative", "no_reason":
		put("representative", k[0]+" "+last)
		s := out["representative"]
		s.relation = k[1]
		if kase == "representative" {
			s.why = why
			d.set("why_patient_could_not_sign", why)
		} else {
			d.person("no_reason_given")
		}
		out["representative"] = s
		d.set("signer_relationship", k[1])
		d.Signer = "representative"
	case "crew", "crew_alone":
		put("crew", pick(r, crewName))
		s := out["crew"]
		s.why = why
		out["crew"] = s
		d.set("why_patient_could_not_sign", why)
		d.Signer = "crew"
		if kase == "crew" {
			put("facility", pick(r, nurses))
		} else {
			d.person("facility_not_signed")
		}
	case "unsigned":
		d.Signed = "no"
		d.person("unsigned")
	}
	if s, ok := out[d.Signer]; ok && s.dated {
		d.set("signature_date", s.date)
	}
	return out
}

func cutName(n string) string {
	for i := range n {
		if n[i] == ',' {
			return n[:i]
		}
	}
	return n
}

// line draws one place to sign. main marks the one whose date counts.
func (m *maker) line(c *Canvas, y float64, label string, s signed, main, under bool) float64 {
	l, r := m.l, m.r
	mark := "other_date"
	if main {
		mark = "signature_date"
	}
	if under {
		c.Line(2, 130, y, 800, y)
		c.Line(2, 1000, y, 1450, y)
		c.Text(130, y+30, l.reg, l.size*0.8, label)
		c.Text(1000, y+30, l.reg, l.size*0.8, "Date")
		if s.present {
			c.Sign(r, 190, y-4, 330)
			if s.dated {
				c.Fact(mark, 1020, y-12, l.reg, l.size, m.date(s.date))
			}
		}
		return y + 85
	}
	w := c.Text(130, y, l.reg, l.size, label+":")
	c.Line(2, 150+w, y+4, 1040, y+4)
	dw := c.Text(1090, y, l.reg, l.size, "Date:")
	c.Line(2, 1100+dw, y+4, 1560, y+4)
	if s.present {
		c.Sign(r, 180+w, y, 280)
		if s.dated {
			c.Fact(mark, 1110+dw, y-3, l.reg, l.size, m.date(s.date))
		}
	}
	return y + 70
}

func (m *maker) printed(c *Canvas, y float64, label, v string) float64 {
	w := c.Text(130, y, m.l.reg, m.l.size, label+": ")
	if v != "" {
		c.Text(130+w, y, m.l.reg, m.l.size, v)
	}
	c.Line(1, 130+w, y+6, 900, y+6)
	return y + 55
}

func (m *maker) formStart(kase string) (*Doc, map[string]signed, string, string) {
	t := m.trip(m.oneDay)
	d := m.new("signature_form", t)
	nm, dob := m.patient(d, t)
	d.set("service_date", t.ServiceDate)
	return d, m.signers(d, kase), nm, dob
}

func (m *maker) formOne(layout, kase string) *Doc {
	l := m.l
	d, who, nm, dob := m.formStart(kase)
	t := d.Trip
	c := d.page()
	switch layout {
	case "A": // three sections, as many agencies use
		c.Center(110, l.bold, 36, "AMBULANCE BILLING AUTHORIZATION")
		c.Center(155, l.reg, 28, "Patient Signature Form")
		d.set("trip_id", t.TripID)
		y := c.form(look{l.reg, l.bold, l.size, 0}, 130, 230, 1440, [][]cell{{{"Patient Name", "patient_name", nm}, {"Date of Birth", "patient_dob", dob}}, {{"Date of Service", "service_date", m.date(t.ServiceDate)}, {"Trip No", "trip_id", t.TripID}}})
		y = c.Para(130, y+20, 1440, l.reg, l.size*0.85, "I authorize the submission of a claim to Medicare, Medicaid, or any other payer for any services provided to me by "+m.agency(t.AgencyID)+" now, in the past, or in the future. I assign all benefits payable for these services to the ambulance service and authorize the release of medical information needed to pay the claim.")
		c.Text(130, y+40, l.bold, l.size, "SECTION I - PATIENT SIGNATURE")
		y = m.line(c, y+140, "Patient Signature", who["patient"], true, true)
		c.Text(130, y+40, l.bold, l.size, "SECTION II - AUTHORIZED REPRESENTATIVE SIGNATURE")
		y = c.Para(130, y+85, 1440, l.reg, l.size*0.85, "Complete this section only if the patient is physically or mentally unable to sign.")
		rep, crew := who["representative"], who["crew"]
		y = m.printed(c, y+20, "Reason patient is unable to sign", or1(rep.why, crew.why))
		y = m.line(c, y+90, "Representative Signature", rep, d.Signer == "representative", true)
		y = m.printed(c, y+10, "Printed Name", rep.name)
		y = m.printed(c, y, "Relationship to Patient", rep.relation)
		c.Text(130, y+30, l.bold, l.size, "SECTION III - AMBULANCE CREW AND RECEIVING FACILITY SIGNATURES")
		y = c.Para(130, y+75, 1440, l.reg, l.size*0.85, "My signature below indicates that, at the time of service, the patient was unable to sign and that none of the authorized representatives were available or willing to sign.")
		y = m.line(c, y+90, "Signature of Crewmember", crew, d.Signer == "crew", true)
		m.line(c, y+90, "Signature of Receiving Facility Representative", who["facility"], false, true)
	case "B": // a letter with one signature place
		c.head(l, m.agency(t.AgencyID), addr(m.r), true)
		c.Center(270, l.bold, 34, "Assignment of Benefits and Authorization to Bill")
		y := c.Para(130, 350, 1440, l.reg, l.size, "I request that payment of authorized Medicare, Medicaid or other insurance benefits be made on my behalf to "+m.agency(t.AgencyID)+" for ambulance services furnished to me on {service_date|"+m.date(t.ServiceDate)+"}. I authorize any holder of medical information about me to release it for determining these benefits. I am responsible for charges not covered.")
		y = c.form(look{l.reg, l.bold, l.size, 0}, 130, y+40, 1440, [][]cell{{{"Beneficiary Name", "patient_name", nm}, {"DOB", "patient_dob", dob}}})
		y = m.line(c, y+100, "Signature of Beneficiary", who["patient"], true, false)
		rep, crew := who["representative"], who["crew"]
		y = c.Para(130, y+20, 1440, l.reg, l.size, "If the beneficiary cannot sign, the person signing on the beneficiary's behalf completes the lines below.")
		y = m.line(c, y+60, "Signature on Behalf of Beneficiary", rep, d.Signer == "representative", false)
		y = m.printed(c, y+10, "Relationship", rep.relation)
		y = m.printed(c, y, "Why the beneficiary cannot sign", or1(rep.why, crew.why))
		y = m.line(c, y+60, "Crew Member Signature", crew, d.Signer == "crew", false)
		m.line(c, y+40, "Receiving Facility Staff Signature", who["facility"], false, false)
	default: // a short form for the clipboard
		c.Text(130, 110, l.bold, 34, "SIGNATURE FORM - CONSENT TO BILL")
		c.Line(3, 130, 130, 1570, 130)
		y := c.form(look{l.reg, l.bold, l.size, 1}, 130, 200, 1440, [][]cell{{{"PATIENT", "patient_name", nm}, {"DOB", "patient_dob", dob}, {"TRANSPORT DATE", "service_date", m.date(t.ServiceDate)}}})
		y = c.Para(130, y+60, 1440, l.reg, l.size, "I allow "+m.agency(t.AgencyID)+" to bill my insurance and to be paid directly. I allow my records to be shared for billing. A copy of this form is as good as the original.")
		y = m.line(c, y+90, "Patient signature", who["patient"], true, false)
		rep, crew := who["representative"], who["crew"]
		y = m.line(c, y+50, "Guardian or representative signature", rep, d.Signer == "representative", false)
		y = m.printed(c, y+5, "Relationship to patient", rep.relation)
		y = m.printed(c, y, "Patient could not sign because", or1(rep.why, crew.why))
		y = m.line(c, y+50, "EMT or paramedic signature", crew, d.Signer == "crew", false)
		m.line(c, y+50, "Hospital or facility staff signature", who["facility"], false, false)
	}
	return d
}

func or1(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// notAForm is signed by the patient and does not let anybody bill.
func (m *maker) notAForm(layout, _ string) *Doc {
	r, l := m.r, m.l
	t := m.trip(m.oneDay)
	d := m.new("other", t)
	d.person("unknown_kind")
	c := d.page()
	nm := m.name(t)
	if layout == "A" {
		c.Center(130, l.bold, 34, "NOTICE OF PRIVACY PRACTICES - ACKNOWLEDGEMENT")
		y := c.Para(130, 260, 1440, l.reg, l.size, "I have received a copy of the Notice of Privacy Practices of "+m.agency(t.AgencyID)+". The notice describes how my health information may be used and shared.")
		w := c.Text(130, y+60, l.reg, l.size, "Patient Name: ")
		c.Text(130+w, y+60, l.reg, l.size, nm)
		m.line(c, y+180, "Patient Signature", signed{present: true, dated: true, date: t.ServiceDate}, false, false)
		return d
	}
	c.Center(130, l.bold, 34, "REFUSAL OF TREATMENT AND TRANSPORT")
	y := c.Para(130, 260, 1440, l.reg, l.size, "I refuse further care and transport to a hospital by "+m.agency(t.AgencyID)+". The crew explained the risks, which may include serious injury or death. I am leaving against medical advice.")
	w := c.Text(130, y+60, l.reg, l.size, "Patient: ")
	c.Text(130+w, y+60, l.reg, l.size, nm)
	y = m.line(c, y+180, "Patient Signature", signed{present: true, dated: true, date: t.ServiceDate}, false, false)
	m.line(c, y+60, "Witness", signed{present: r.IntN(2) == 0, dated: false, date: t.ServiceDate}, false, false)
	return d
}

// The second set was written after the reader was finished with the first, and the
// reader was not changed to fit it before it was scored once.
func formRecipes2() []recipe {
	cases := []string{"patient", "crew", "representative", "patient", "unsigned", "patient", "representative", "crew_alone", "patient", "undated", "no_reason", "patient"}
	return []recipe{
		{"signature_form", (*maker).formTwo, []string{"X", "Y", "Z"}, cases},
		{"signature_form", (*maker).formTwo, []string{"Y", "Z", "X"}, cases},
		{"other", (*maker).notAForm2, []string{"X", "Y"}, []string{"plain"}},
		{"pcs", (*maker).pcs2, []string{"X", "Y"}, []string{"plain", "plain", "unsigned"}},
		{"face_sheet", (*maker).faceSheet2, []string{"X", "Y"}, []string{"plain"}},
	}
}

func (m *maker) formTwo(layout, kase string) *Doc {
	l, r := m.l, m.r
	d, who, nm, dob := m.formStart(kase)
	t := d.Trip
	c := d.page()
	pt, rep, crew, fac := who["patient"], who["representative"], who["crew"], who["facility"]
	why := or1(rep.why, crew.why)
	switch layout {
	case "X": // boxes, with the signer named above each line
		c.head(l, m.agency(t.AgencyID), addr(r), false)
		c.Text(130, 260, l.bold, 32, "Permission to File Insurance and Release Information")
		y := c.form(look{l.reg, l.bold, l.size, 2}, 130, 340, 1440, [][]cell{{{"Name of patient", "patient_name", nm}, {"Birth date", "patient_dob", dob}}, {{"Date of transport", "service_date", m.date(t.ServiceDate)}, {"Policy number", "", ""}}})
		y = c.Para(130, y+30, 1440, l.reg, l.size*0.9, "By signing I ask "+m.agency(t.AgencyID)+" to file claims with any insurance that covers me. I ask my insurance to pay the ambulance company directly, and I let anyone who has my medical records share them so that the bill can be paid. This permission stays good until I take it back in writing.")
		box := func(y float64, head, label string, s signed, main bool, extra [][2]string) float64 {
			h := 170 + 50*float64(len(extra))
			c.Box(130, y, 1440, h)
			c.Text(150, y+38, l.bold, l.size*0.9, head)
			yy := y + 85
			for _, e := range extra {
				w := c.Text(150, yy, l.reg, l.size*0.9, e[0]+" ")
				c.Text(150+w, yy, l.reg, l.size, e[1])
				yy += 50
			}
			mark := "other_date"
			if main {
				mark = "signature_date"
			}
			w := c.Text(150, yy+45, l.reg, l.size*0.9, label)
			c.Line(2, 160+w, yy+50, 1000, yy+50)
			c.Text(1050, yy+45, l.reg, l.size*0.9, "Date signed")
			c.Line(2, 1230, yy+50, 1550, yy+50)
			if s.present {
				c.Sign(r, 200+w, yy+46, 300)
				if s.dated {
					c.Fact(mark, 1240, yy+40, l.reg, l.size, m.date(s.date))
				}
			}
			return y + h + 25
		}
		y = box(y+30, "1. The patient signs here", "Signature", pt, true, nil)
		y = box(y, "2. Someone signs for the patient", "Signature", rep, d.Signer == "representative", [][2]string{{"Why can the patient not sign?", why}, {"How are you related to the patient?", rep.relation}})
		box(y, "3. No one could sign: ambulance crew", "Signature", crew, d.Signer == "crew", nil)
		if fac.present {
			c.Sign(r, 300, 2050, 260)
		}
		c.Line(2, 130, 2056, 800, 2056)
		c.Text(130, 2090, l.reg, l.size*0.8, "Staff member at the receiving hospital")
	case "Y": // narrow fax form in capitals
		c.Center(100, l.bold, 30, "MEDICARE / INSURANCE SIGNATURE STATEMENT")
		c.Center(140, l.reg, 25, m.agency(t.AgencyID))
		y := c.form(look{l.reg, l.reg, l.size, 0}, 130, 220, 1440, [][]cell{{{"PT NAME", "patient_name", nm}}, {{"DOB", "patient_dob", dob}, {"DOS", "service_date", m.date(t.ServiceDate)}}})
		y = c.Para(130, y+15, 1440, l.reg, l.size*0.9, "I REQUEST PAYMENT OF MEDICARE OR OTHER INSURANCE BENEFITS TO THE ABOVE AMBULANCE SUPPLIER FOR ANY SERVICE GIVEN TO ME. I AUTHORIZE RELEASE OF ANY RECORDS NEEDED TO DECIDE THESE BENEFITS.")
		y = m.line(c, y+110, "PATIENT OR LEGAL GUARDIAN SIGNATURE", merge(pt, rep, rep.relation == "Legal guardian"), d.Signer == "patient" || rep.relation == "Legal guardian", true)
		if rep.relation == "Legal guardian" {
			rep.present = false
		}
		y = m.line(c, y+60, "SIGNATURE OF PERSON SIGNING FOR PATIENT", rep, d.Signer == "representative" && rep.relation != "Legal guardian", true)
		y = m.printed(c, y+10, "RELATIONSHIP", rep.relation)
		y = m.printed(c, y, "REASON PATIENT DID NOT SIGN", why)
		y = c.Para(130, y+30, 1440, l.reg, l.size*0.85, "CREW: NO ONE WHO MAY SIGN FOR THE PATIENT WAS THERE OR WILLING.")
		y = m.line(c, y+100, "AMBULANCE ATTENDANT", crew, d.Signer == "crew", true)
		m.line(c, y+70, "HOSPITAL STAFF WHO TOOK THE PATIENT", fac, false, true)
	default: // a paragraph with the lines at the bottom
		c.head(l, m.agency(t.AgencyID), addr(r), true)
		c.Center(260, l.bold, 32, "Financial Responsibility and Claims Agreement")
		y := c.Para(130, 340, 1440, l.reg, l.size, "Patient: {patient_name|"+nm+"}, born {patient_dob|"+dob+"}. Service on {service_date|"+m.date(t.ServiceDate)+"}. I give "+m.agency(t.AgencyID)+" my right to insurance payments for this trip and agree that it may send claims in my name. I will forward any check the plan mails to me. I understand I may owe the part my plan does not pay.")
		if rep.present {
			y = c.Para(130, y+30, 1440, l.reg, l.size, "I am the patient's {signer_relationship|"+rep.relation+"} and sign for the patient"+map[bool]string{true: ", who is unable to sign because: " + rep.why, false: ""}[rep.why != ""]+".")
		} else if crew.present {
			y = c.Para(130, y+30, 1440, l.reg, l.size, "Crew statement: the patient is unable to sign because: "+crew.why+". Nobody else could sign.")
		}
		label, s := "Signed (patient)", pt
		if rep.present {
			label, s = "Signed (representative)", rep
		} else if crew.present {
			label, s = "Signed (crew member)", crew
		}
		y = m.line(c, y+130, label, s, true, false)
		if crew.present {
			m.line(c, y+60, "Signed (receiving facility)", fac, false, false)
		}
	}
	return d
}

func merge(a, b signed, second bool) signed {
	if second {
		return b
	}
	return a
}

// notAForm2 also carries a patient's signature and lets nobody bill.
func (m *maker) notAForm2(layout, _ string) *Doc {
	l := m.l
	t := m.trip(m.oneDay)
	d := m.new("other", t)
	d.person("unknown_kind")
	c := d.page()
	nm := m.name(t)
	if layout == "X" {
		c.head(l, t.Destination, addr(m.r), true)
		c.Center(260, l.bold, 32, "Consent to Treatment")
		y := c.Para(130, 340, 1440, l.reg, l.size, "I, "+nm+", agree to the examination and care that my doctors think I need. I know that no promise was made about the result. I may stop at any time.")
		m.line(c, y+140, "Signature of patient", signed{present: true, dated: true, date: t.ServiceDate}, false, true)
		return d
	}
	c.Text(130, 120, l.bold, 32, "Belongings List")
	y := c.Para(130, 220, 1440, l.reg, l.size, "Patient: "+nm+". Items handed to the hospital: glasses, one ring, a wallet with no cash, house keys.")
	m.line(c, y+140, "Received by (hospital staff)", signed{present: true, dated: true, date: t.ServiceDate}, false, false)
	return d
}

// The third set was written after the reader had learned from the first two, and
// is scored once.
func formRecipes3() []recipe {
	cases := []string{"patient", "representative", "crew", "patient", "undated", "patient", "unsigned", "representative", "patient", "no_reason", "patient", "crew_alone"}
	return []recipe{
		{"signature_form", (*maker).formThree, []string{"P", "Q", "R"}, cases},
		{"signature_form", (*maker).formThree, []string{"R", "P", "Q"}, cases},
		{"other", (*maker).notAForm3, []string{"P", "Q"}, []string{"plain"}},
		{"pcs", (*maker).pcs3, []string{"P", "Q"}, []string{"plain", "plain", "unsigned"}},
		{"denial_letter", (*maker).denial3, []string{"P", "Q"}, []string{"plain"}},
	}
}

func (m *maker) formThree(layout, kase string) *Doc {
	l, r := m.l, m.r
	d, who, nm, dob := m.formStart(kase)
	t := d.Trip
	c := d.page()
	pt, rep, crew, fac := who["patient"], who["representative"], who["crew"], who["facility"]
	why := or1(rep.why, crew.why)
	tick := func(x, y float64, on bool, s string) float64 {
		c.Box(x, y-22, 24, 24)
		if on {
			c.Line(3, x+3, y-18, x+20, y-2)
			c.Line(3, x+20, y-18, x+3, y-2)
		}
		return 40 + c.Text(x+36, y, l.reg, l.size, s)
	}
	switch layout {
	case "P": // one line for everybody, with boxes that say who it is
		c.Text(130, 110, l.bold, 34, m.agency(t.AgencyID))
		c.Text(130, 160, l.reg, 28, "Medicare Lifetime Beneficiary Claim Authorization")
		c.Line(3, 130, 185, 1570, 185)
		y := c.form(look{l.reg, l.bold, l.size, 0}, 130, 250, 1440, [][]cell{{{"Beneficiary", "patient_name", nm}}, {{"Date of Birth", "patient_dob", dob}, {"Date of Trip", "service_date", m.date(t.ServiceDate)}}})
		y = c.Para(130, y+20, 1440, l.reg, l.size, "I request that payment under the medical insurance program be made to the ambulance company on any bills for services furnished to me. I authorize any holder of medical or other information about me to release to Medicare and its agents any information needed for this or a related claim.")
		y = m.line(c, y+140, "Signature", merge(merge(pt, rep, rep.present), crew, crew.present), true, true)
		x := 130 + c.Text(130, y+20, l.reg, l.size, "Signed by: ")
		x += tick(x, y+20, pt.present, "Patient") + 30
		x += tick(x, y+20, rep.present, "Representative") + 30
		tick(x, y+20, crew.present, "Ambulance crew")
		y = m.printed(c, y+90, "If not the patient, relationship to patient", rep.relation)
		y = m.printed(c, y, "Reason the patient cannot sign", why)
		m.line(c, y+80, "Signature of hospital employee (when crew signs)", fac, false, true)
	case "Q": // a table with a row for each signer
		c.Center(120, l.bold, 34, "PATIENT AUTHORIZATION FOR CLAIM SUBMISSION")
		c.Center(165, l.reg, 26, m.agency(t.AgencyID))
		y := c.form(look{l.reg, l.bold, l.size, 1}, 130, 240, 1440, [][]cell{{{"Last, First", "patient_name", t.Patient.Name}, {"D.O.B.", "patient_dob", dob}, {"Date of Service", "service_date", m.date(t.ServiceDate)}}})
		y = c.Para(130, y+40, 1440, l.reg, l.size, "I give permission for my insurance company to be billed and to send its payment straight to the ambulance service. Copies of my chart may go to my insurance company for this purpose.")
		cols := []float64{130, 470, 1010, 1290, 1570}
		row := func(y float64, a string, s signed, main bool, note string) {
			for i := 0; i+1 < len(cols); i++ {
				c.Box(cols[i], y, cols[i+1]-cols[i], 90)
			}
			c.Text(cols[0]+10, y+52, l.reg, l.size*0.85, a)
			c.Text(cols[3]+10, y+52, l.reg, l.size*0.8, note)
			if s.present {
				c.Sign(r, cols[1]+40, y+66, 300)
				if s.dated {
					mark := "other_date"
					if main {
						mark = "signature_date"
					}
					c.Fact(mark, cols[2]+10, y+55, l.reg, l.size, m.date(s.date))
				}
			}
		}
		y += 30
		for i, h := range []string{"Who signs", "Signature", "Date", "Relation"} {
			c.Box(cols[i], y, cols[i+1]-cols[i], 50)
			c.Text(cols[i]+10, y+35, l.bold, l.size*0.85, h)
		}
		y += 50
		row(y, "Patient", pt, true, "")
		row(y+90, "Representative", rep, d.Signer == "representative", rep.relation)
		row(y+180, "Crew member", crew, d.Signer == "crew", "")
		row(y+270, "Facility nurse", fac, false, "")
		m.printed(c, y+430, "Patient unable to sign because", why)
	default: // a tablet's printout: the ink with its caption above
		c.Text(130, 110, l.bold, 32, "Electronic Signature Record")
		c.Text(130, 155, l.reg, 25, m.agency(t.AgencyID)+"  |  Trip "+t.TripID)
		d.set("trip_id", t.TripID)
		y := c.form(look{l.reg, l.bold, l.size, 0}, 130, 230, 1440, [][]cell{{{"Patient", "patient_name", nm}, {"DOB", "patient_dob", dob}}, {{"Service Date", "service_date", m.date(t.ServiceDate)}}})
		y = c.Para(130, y+20, 1440, l.reg, l.size, "Billing authorization: I authorize the ambulance service to submit claims to my insurance and to receive payment directly. I authorize the release of my records for this claim.")
		put := func(y float64, cap string, s signed, main bool, lines ...string) float64 {
			c.Text(130, y+30, l.bold, l.size, cap)
			c.Box(130, y+45, 760, 130)
			if s.present {
				c.Sign(r, 220, y+150, 360)
				if s.dated {
					mark := "other_date"
					if main {
						mark = "signature_date"
					}
					w := c.Text(930, y+90, l.reg, l.size, "Date: ")
					c.Fact(mark, 930+w, y+90, l.reg, l.size, m.date(s.date))
				}
			}
			for i, x := range lines {
				c.Text(930, y+130+40*float64(i), l.reg, l.size*0.9, x)
			}
			return y + 215
		}
		y += 20
		if pt.present || !rep.present && !crew.present {
			put(y, "Patient Signature", pt, true)
		}
		if rep.present {
			x := []string{"Relationship: " + rep.relation}
			if rep.why != "" {
				x = append(x, "Reason patient did not sign: "+rep.why)
			}
			put(y, "Representative Signature", rep, true, x...)
		}
		if crew.present {
			y = put(y, "Crew Signature", crew, true, "Reason patient did not sign: "+crew.why)
			put(y, "Receiving Facility Signature", fac, false)
		}
	}
	return d
}

// notAForm3 is signed, and lets nobody bill.
func (m *maker) notAForm3(layout, _ string) *Doc {
	l := m.l
	t := m.trip(m.oneDay)
	d := m.new("other", t)
	d.person("unknown_kind")
	c := d.page()
	nm := m.name(t)
	if layout == "P" {
		c.Center(130, l.bold, 32, "Do Not Resuscitate Order")
		y := c.Para(130, 240, 1440, l.reg, l.size, "Patient: "+nm+". I direct that no resuscitation be started if my heart or breathing stops. I made this choice after talking with my doctor.")
		m.line(c, y+140, "Patient or guardian signature", signed{present: true, dated: true, date: t.ServiceDate}, false, true)
		return d
	}
	c.head(l, m.agency(t.AgencyID), addr(m.r), false)
	c.Text(130, 270, l.bold, 32, "How did we do?")
	y := c.Para(130, 350, 1440, l.reg, l.size, "Name: "+nm+". The crew was kind and on time. The ride was smooth. I would call this ambulance service again.")
	m.line(c, y+140, "Signature", signed{present: true, dated: true, date: t.ServiceDate}, false, false)
	return d
}
