package fake

import "strings"

// The fourth set was written after the reader had learned from the first three, with
// layouts and words of its own, and its first score is the one that is reported.
func formRecipes4() []recipe {
	cases := []string{"patient", "representative", "crew", "patient", "undated", "patient", "unsigned", "representative", "patient", "no_reason", "patient", "crew_alone"}
	return []recipe{
		{"signature_form", (*maker).formFour, []string{"S", "T", "U"}, cases},
		{"signature_form", (*maker).formFour, []string{"U", "S", "T"}, cases},
		{"other", (*maker).notAForm4, []string{"S", "T"}, []string{"plain"}},
		{"pcs", (*maker).pcs3, []string{"P", "Q"}, []string{"plain", "plain", "unsigned"}},
	}
}

func (m *maker) formFour(layout, kase string) *Doc {
	l, r := m.l, m.r
	d, who, nm, dob := m.formStart(kase)
	t := d.Trip
	c := d.page()
	pt, rep, crew, fac := who["patient"], who["representative"], who["crew"], who["facility"]
	why := or1(rep.why, crew.why)
	put := func(x, y float64, s signed, main bool) {
		if !s.present {
			return
		}
		c.Sign(r, x+30, y-4, 300)
		if s.dated {
			mark := "other_date"
			if main {
				mark = "signature_date"
			}
			c.Fact(mark, x+480, y-12, l.reg, l.size, m.date(s.date))
		}
	}
	switch layout {
	case "S": // three numbered parts, each in its frame
		c.Center(105, l.bold, 32, m.agency(t.AgencyID))
		c.Center(150, l.reg, 27, "Consent to Bill and Privacy Notice Receipt")
		y := c.form(look{l.reg, l.bold, l.size, 1}, 130, 215, 1440, [][]cell{{{"Name of patient", "patient_name", nm}, {"Birthdate", "patient_dob", dob}, {"Transport date", "service_date", m.date(t.ServiceDate)}}})
		y = c.Para(130, y+35, 1440, l.reg, l.size*0.92, "The ambulance service may file claims with Medicare, Medicaid or any insurer I have, and be paid directly. I understand I may owe what they do not pay. I was given the privacy notice.")
		part := func(y float64, h float64, title string) {
			c.Box(130, y, 1440, h)
			c.Text(150, y+38, l.bold, l.size, title)
		}
		part(y+20, 170, "PART 1  PATIENT")
		put(150, y+140, pt, true)
		c.Line(2, 150, y+145, 600, y+145)
		c.Text(150, y+175, l.reg, l.size*0.75, "Sign here")
		c.Text(630, y+175, l.reg, l.size*0.75, "Date")
		y += 200
		part(y+20, 270, "PART 2  SOMEBODY SIGNING FOR THE PATIENT")
		x := 150 + c.Text(150, y+95, l.reg, l.size, "I am the patient's: ")
		c.Text(x, y+95, l.reg, l.size, strings.ToLower(rep.relation))
		c.Line(1, x, y+100, x+380, y+100)
		x = 150 + c.Text(150, y+145, l.reg, l.size, "The patient can't sign because: ")
		c.Text(x, y+145, l.reg, l.size, rep.why)
		c.Line(1, x, y+150, 1540, y+150)
		put(150, y+240, rep, true)
		c.Line(2, 150, y+245, 600, y+245)
		c.Text(150, y+275, l.reg, l.size*0.75, "Sign here")
		c.Text(630, y+275, l.reg, l.size*0.75, "Date")
		y += 300
		part(y+20, 330, "PART 3  CREW AND HOSPITAL (only if nobody could sign above)")
		x = 150 + c.Text(150, y+95, l.reg, l.size, "Why nobody could sign: ")
		c.Text(x, y+95, l.reg, l.size, crew.why)
		c.Line(1, x, y+100, 1540, y+100)
		put(150, y+190, crew, true)
		c.Line(2, 150, y+195, 600, y+195)
		c.Text(150, y+225, l.reg, l.size*0.75, "Medic or EMT sign here")
		put(150, y+300, fac, false)
		c.Line(2, 150, y+305, 600, y+305)
		c.Text(150, y+335, l.reg, l.size*0.75, "Hospital staff who took over care sign here")
	case "T": // a letter with blanks in its sentences
		c.head(l, m.agency(t.AgencyID), addr(r), false)
		c.Text(130, 260, l.bold, 30, "Permission to Bill Insurance")
		y := 340.0
		c.Fact("patient_name", 130+c.Text(130, y, l.reg, l.size, "Patient: "), y, l.reg, l.size, nm)
		c.Fact("patient_dob", 1000+c.Text(1000, y, l.reg, l.size, "DOB "), y, l.reg, l.size, dob)
		y += 50
		c.Fact("service_date", 130+c.Text(130, y, l.reg, l.size, "Ride on "), y, l.reg, l.size, m.date(t.ServiceDate))
		y = c.Para(130, y+60, 1440, l.reg, l.size, "Please bill my insurance for this ambulance ride and accept its payment for me. You may share the records it asks for.")
		switch {
		case rep.present:
			s := "I am signing for the patient. I am the patient's " + strings.ToLower(rep.relation) + "."
			if rep.why != "" {
				s += " The patient could not sign because of the following: " + strings.ToLower(rep.why) + "."
			}
			y = c.Para(130, y+20, 1440, l.reg, l.size, s)
		case crew.present:
			s := "Ambulance crew statement: the patient was unable to sign and nobody else was there to sign."
			if crew.why != "" {
				s += " Reason: " + strings.ToLower(crew.why) + "."
			}
			y = c.Para(130, y+20, 1440, l.reg, l.size, s)
		}
		first := pt
		label := "Patient"
		if rep.present {
			first, label = rep, "On behalf of the patient"
		} else if crew.present {
			first, label = crew, "Crew member"
		}
		y += 150
		c.Text(130, y, l.bold, 34, "X")
		put(160, y, first, true)
		c.Line(2, 165, y+4, 800, y+4)
		c.Text(165, y+34, l.reg, l.size*0.8, label)
		c.Text(645, y+34, l.reg, l.size*0.8, "Date")
		if crew.present {
			y += 160
			c.Text(130, y, l.bold, 34, "X")
			put(160, y, fac, false)
			c.Line(2, 165, y+4, 800, y+4)
			c.Text(165, y+34, l.reg, l.size*0.8, "Receiving nurse")
			c.Text(645, y+34, l.reg, l.size*0.8, "Date")
		}
	default: // a wide slip with the ink on the right
		c.Text(130, 105, l.bold, 30, "SIGNATURE ON FILE")
		c.Text(130, 150, l.reg, 26, m.agency(t.AgencyID))
		y := c.form(look{l.reg, l.bold, l.size, 0}, 130, 215, 1440, [][]cell{{{"PT NAME", "patient_name", nm}, {"PT DOB", "patient_dob", dob}}, {{"DOS", "service_date", m.date(t.ServiceDate)}}})
		y = c.Para(130, y+15, 1440, l.reg, l.size*0.9, "By signing I assign my insurance benefits for ambulance transport to the company named above and agree that my records may be released for payment.")
		row := func(y float64, label string, s signed, main bool) float64 {
			c.Text(130, y, l.bold, l.size, label)
			put(620, y, s, main)
			c.Line(2, 620, y+6, 1080, y+6)
			c.Line(2, 1100, y+6, 1400, y+6)
			return y + 105
		}
		y = row(y+110, "Patient signature / date", pt, true)
		y = row(y, "Responsible party signature / date", rep, true)
		if rep.present || r.IntN(2) == 0 {
			y = m.printed(c, y-20, "Relation to pt", rep.relation) + 45
		}
		y = row(y+20, "EMS employee signature / date", crew, true)
		y = row(y, "Receiving facility signature / date", fac, false)
		m.printed(c, y-10, "Pt did not sign due to", why)
	}
	return d
}

// notAForm4 is signed, and lets nobody bill.
func (m *maker) notAForm4(layout, _ string) *Doc {
	l := m.l
	t := m.trip(m.oneDay)
	d := m.new("other", t)
	d.person("unknown_kind")
	c := d.page()
	nm := m.name(t)
	if layout == "S" {
		c.Center(130, l.bold, 32, "Refusal of Transport")
		y := c.Para(130, 240, 1440, l.reg, l.size, "Patient: "+nm+". I was told that I should go to the hospital, and what may happen if I do not. I choose not to go. I will call 911 again if I feel worse.")
		m.line(c, y+140, "Patient signature", signed{present: true, dated: true, date: t.ServiceDate}, false, true)
		return d
	}
	c.head(l, t.Destination, addr(m.r), true)
	c.Text(130, 270, l.bold, 32, "Visitor Badge Agreement")
	y := c.Para(130, 350, 1440, l.reg, l.size, "I am visiting "+nm+". I will wear the badge, keep to the visiting hours, and give the badge back at the desk.")
	m.line(c, y+140, "Visitor signature", signed{present: true, dated: true, date: t.ServiceDate}, false, false)
	return d
}
