package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"loadedmile/world"
)

// sheet is one letter-size page drawn as a small PDF.
type sheet struct{ b strings.Builder }

func (s *sheet) text(x, y float64, bold bool, size float64, words string) {
	font := "F1"
	if bold {
		font = "F2"
	}
	esc := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(words)
	fmt.Fprintf(&s.b, "BT /%s %.1f Tf %.1f %.1f Td (%s) Tj ET\n", font, size, x, 792-y, esc)
}

// para wraps words to the page and gives the next free height.
func (s *sheet) para(y float64, words string) float64 {
	line := ""
	for _, w := range strings.Fields(words) {
		if len(line)+len(w) > 88 {
			s.text(54, y, false, 11, line)
			line, y = "", y+15
		}
		line = strings.TrimSpace(line + " " + w)
	}
	s.text(54, y, false, 11, line)
	return y + 24
}

func (s *sheet) rows(y float64, rows ...[2]string) float64 {
	for _, r := range rows {
		s.text(54, y, true, 11, r[0]+":")
		s.text(230, y, false, 11, r[1])
		y += 20
	}
	return y + 8
}

func (s *sheet) scribble(d *world.Dice, x, y float64) {
	fmt.Fprintf(&s.b, "1.4 w %.1f %.1f m\n", x, 792-y)
	for i := 0; i < 7; i++ {
		x += 16
		fmt.Fprintf(&s.b, "%.1f %.1f %.1f %.1f %.1f %.1f c\n", x-14, 792-y+float64(d.Between(6, 20)), x-4, 792-y-float64(d.Between(2, 9)), x, 792-y+float64(d.Between(-3, 6)))
	}
	s.b.WriteString("S\n")
}

func (s *sheet) pdf() []byte {
	var b strings.Builder
	var at []int
	obj := func(body string) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), body)
	}
	b.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R /F2 6 0 R >> >> >>")
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", s.b.Len(), s.b.String()))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>")
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, x)
	return []byte(b.String())
}

// letter is one made-up paper and what is true about it.
type letter struct {
	file, kind, trip string
	facts            map[string]string // name to value, as the mailroom writes them
	replyBy          string
	person           bool // someone has to look, whatever the software reads
	page             *sheet
}

type mailScore struct {
	Papers      int               `json:"papers"`
	Faxed       int               `json:"of_which_faxed"`
	Lost        int               `json:"papers_lost"`
	Kind        int               `json:"kind_right"`
	Trips       int               `json:"papers_about_one_trip"`
	Trip        int               `json:"trip_right"`
	WrongTrip   int               `json:"tied_to_the_wrong_trip"`
	Facts       int               `json:"facts_on_the_papers"`
	FactsRight  int               `json:"facts_right"`
	FactsWrong  int               `json:"facts_wrong"`
	Dates       int               `json:"reply_dates"`
	DatesRight  int               `json:"reply_dates_right"`
	SentOn      int               `json:"sent_on_without_a_person"`
	SentWrong   int               `json:"sent_on_with_a_mistake"`
	MustSee     int               `json:"papers_a_person_must_see"`
	Caught      int               `json:"of_those_held_for_a_person"`
	Held        int               `json:"held_for_a_person_without_need"`
	HeldWhy     map[string]int    `json:"why_held_without_need"`
	Examples    map[string]string `json:"examples"`
	WrongFields map[string]int    `json:"facts_wrong_or_missing_by_name"`
}

func dollars(c int64) string {
	n := max(c, -c)
	s := fmt.Sprintf("%d.%02d", n/100, n%100)
	for i := len(s) - 6; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if c < 0 {
		return "-$" + s
	}
	return "$" + s
}

func usDate(d string) string { return d[5:7] + "/" + d[8:] + "/" + d[:4] }

// letters writes the mail about a spread of the year's trips.
func letters(offices []*office, n int, today string) (out []*letter, book world.M) {
	var trips []*world.Trip
	names, ids := []world.M{}, map[*world.Trip]string{}
	for _, o := range offices {
		names = append(names, world.M{"agency_id": o.id, "name": o.a.Name})
		k := 0
		for _, f := range o.trips { // the papers of November and December
			t := f.t
			if t.Date < "2026-11-01" || t.Date > "2026-12-20" || t.CopyOf != nil || len(t.Covers) == 0 || t.Dest == nil || !t.Transported() {
				continue
			}
			if k++; k > 400 {
				break
			}
			trips = append(trips, t)
			ids[t] = fmt.Sprintf("%sC%06d", o.id, len(trips))
		}
	}
	list := []world.M{}
	for _, t := range trips {
		m := world.M{"agency_id": t.Agency.AgencyID, "trip_id": t.TripID, "claim_id": ids[t], "patient": world.M{"name": t.Patient.Last + ", " + t.Patient.First, "dob": t.Patient.Birth},
			"service_date": t.Date, "origin": t.Origin.Name, "destination": t.Dest.Name, "payer": t.Covers[0].Payer.Name, "member_id": t.Covers[0].Member, "repetitive": t.Kind == world.Dialysis, "charge_cents": billedCents(t)}
		if t.Auth != nil {
			m["auth_number"] = t.Auth.Number
		}
		files := []world.M{{"type": "patient_care_report", "file": t.TripID + "-chart.pdf"}, {"type": "signature_form", "file": t.TripID + "-signature.pdf"}}
		if t.PCS != nil {
			files = append(files, world.M{"type": "physician_certification", "file": t.TripID + "-pcs.pdf"})
		}
		m["records"] = files
		list = append(list, m)
	}
	book = world.M{"agencies": names, "trips": list}

	d := world.Roll(offices[0].w.Seed, "mail")
	kinds := []string{"pcs", "authorization", "denial_letter", "records_request", "payment_statement", "face_sheet", "other"}
	for i := 0; len(out) < n && i < n*200; i++ {
		kind := kinds[len(out)%len(kinds)]
		t := trips[d.N(len(trips))]
		p := t.Patient
		if (kind == "pcs" && t.PCS == nil) || (kind == "authorization" && (t.Auth == nil || t.Kind == world.Dialysis)) || (kind == "face_sheet" && t.Dest.Kind != "hospital") {
			continue
		}
		s := &sheet{}
		l := &letter{kind: kind, trip: t.TripID, page: s, file: fmt.Sprintf("paper-%03d", len(out)+1), facts: map[string]string{"patient_name": p.Last + ", " + p.First}}
		name, claim, way := p.First+" "+p.Last, ids[t], d.N(3)
		if way == 1 {
			name = p.Last + ", " + p.First
		}
		payer := t.Covers[0]
		fact := func(k, v string) string { l.facts[k] = v; return v }
		date := func(k, v string) string { l.facts[k] = v; return usDate(v) }
		s.text(190, 770, false, 8, "Made-up sample for testing. Not a real document.")
		written := world.AddDays(today, -d.Between(3, 9))
		switch kind {
		case "pcs":
			s.text(54, 60, true, 15, []string{"PHYSICIAN CERTIFICATION STATEMENT", "Certificate of Medical Necessity for Ambulance Transport", "Physician Certification - Non-Emergency Ambulance"}[way])
			y := s.rows(100, [2]string{"Patient Name", name}, [2]string{"Date of Birth", date("patient_dob", p.Birth)}, [2]string{"Date of Transport", date("service_date", t.Date)},
				[2]string{"Origin", t.Origin.Name}, [2]string{"Destination", t.Dest.Name})
			y = s.para(y, "Medical reason for ambulance: "+t.Problem.Why()+".")
			y = s.para(y, "I certify that transport by other means is unsafe and that ambulance transportation is medically necessary.")
			s.text(54, y+50, true, 11, "Signature of Physician or Authorized Clinician:")
			fmt.Fprintf(&s.b, "0.7 w 310 %.1f m 440 %.1f l S\n", 792-y-53, 792-y-53)
			s.text(455, y+50, true, 11, "Date:")
			if d.Chance(2500) {
				l.person = true // nobody signed it
			} else {
				s.scribble(d, 318, y+48)
				s.text(490, y+50, false, 11, date("signature_date", t.PCS.Signed))
			}
			s.text(54, y+85, false, 11, "Printed name: "+t.PCS.Signer)
		case "authorization":
			s.text(54, 50, true, 15, payer.Payer.Name)
			s.text(54, 80, true, 13, []string{"NOTICE OF PRIOR AUTHORIZATION", "Transportation Authorization Approval", "Prior Authorization Approval Notice"}[way])
			no := d.Chance(1500)
			word := "APPROVED"
			if no {
				word, l.person = "DENIED", true
			}
			y := s.rows(120, [2]string{"Authorization Number", fact("auth_number", t.Auth.Number)}, [2]string{"Decision", word}, [2]string{"Member Name", name}, [2]string{"Date of Birth", date("patient_dob", p.Birth)},
				[2]string{"Member ID", fact("member_id", payer.Member)}, [2]string{"Effective Date", date("valid_from", t.Auth.From)}, [2]string{"Expiration Date", date("valid_to", t.Auth.To)}, [2]string{"Procedure Code", t.Code}, [2]string{"Units", "1"})
			s.para(y, "This notice is not a guarantee of payment. Payment depends on coverage on the date of service.")
		case "denial_letter":
			s.text(54, 50, true, 15, payer.Payer.Name)
			s.text(54, 80, true, 13, []string{"NOTICE OF CLAIM DENIAL", "Notice of Adverse Benefit Determination", "CLAIM DENIAL"}[way])
			s.text(54, 105, false, 11, "Date of this notice: "+usDate(written))
			y := s.rows(135, [2]string{"Patient", name}, [2]string{"Claim Number", fact("claim_id", claim)}, [2]string{"Member ID", fact("member_id", payer.Member)}, [2]string{"Date of Service", date("service_date", t.Date)}, [2]string{"Amount Denied", dollars(billedCents(t))})
			l.facts["denied_cents"] = fmt.Sprint(billedCents(t))
			y = s.para(y, "We cannot pay this claim. Reason: the records we have do not show that an ambulance was medically necessary (CO-50).")
			if way == 0 {
				l.replyBy = world.AddDays(written, 60)
				s.para(y, "You have the right to appeal. Your written appeal must reach us by "+usDate(l.replyBy)+".")
			} else {
				l.replyBy = world.AddDays(written, 90)
				s.para(y, "You have the right to appeal. File your appeal within 90 days of the date of this notice.")
			}
		case "records_request":
			s.text(54, 50, true, 15, payer.Payer.Name)
			s.text(54, 80, true, 13, []string{"REQUEST FOR MEDICAL RECORDS", "Additional Documentation Request", "Medical Records Request"}[way])
			s.text(54, 105, false, 11, "Letter date: "+usDate(written))
			y := s.rows(135, [2]string{"Patient", name}, [2]string{"Claim Number", fact("claim_id", claim)}, [2]string{"Date of Service", date("service_date", t.Date)}, [2]string{"Reference Number", fmt.Sprintf("RR%07d", d.N(9999999))})
			y = s.para(y, "Please send copies of the following records for the trip above:")
			wants := []string{"Patient care report", "Signature form"}
			if t.PCS != nil {
				wants = append(wants, "Physician certification statement")
			}
			for _, x := range wants {
				s.text(72, y, false, 11, "- "+x)
				y += 18
			}
			l.replyBy = world.AddDays(written, 30)
			s.para(y+8, "The records must be received by "+usDate(l.replyBy)+".")
		case "payment_statement":
			s.text(54, 50, true, 15, payer.Payer.Name)
			s.text(54, 80, true, 13, []string{"EXPLANATION OF BENEFITS", "Remittance Advice", "PROVIDER PAYMENT STATEMENT"}[way])
			charge := billedCents(t)
			allowed := charge * int64(d.Between(35, 70)) / 100
			paid := allowed * 8 / 10
			y := s.rows(120, [2]string{"Payee", t.Agency.Name}, [2]string{"Check Number", fact("payment_number", fmt.Sprintf("7%06d", d.N(999999)))}, [2]string{"Payment Date", date("payment_date", written)}, [2]string{"Total Paid", dollars(paid)})
			l.facts["total_paid_cents"] = fmt.Sprint(paid)
			delete(l.facts, "patient_name") // it is in the table
			for i, h := range []string{"Claim Number", "Patient", "Service Date", "Billed", "Allowed", "Paid", "Patient Owes"} {
				x := []float64{54, 140, 270, 345, 405, 465, 515}[i]
				s.text(x, y+10, true, 9, h)
				s.text(x, y+30, false, 9, []string{claim, p.Last + ", " + p.First, usDate(t.Date), dollars(charge), dollars(allowed), dollars(paid), dollars(allowed - paid)}[i])
			}
			fmt.Fprintf(&s.b, "0.7 w 54 %.1f m 575 %.1f l S\n", 792-y-15, 792-y-15)
		case "face_sheet":
			s.text(54, 50, true, 15, t.Dest.Name)
			s.text(54, 80, true, 13, []string{"PATIENT FACE SHEET", "ADMISSION RECORD", "Registration Summary"}[way])
			s.rows(120, [2]string{"Patient Name", name}, [2]string{"Date of Birth", date("patient_dob", p.Birth)}, [2]string{"MRN", fmt.Sprintf("5%06d", d.N(999999))}, [2]string{"Admit Date", date("admit_date", t.Date)},
				[2]string{"Attending Physician", p.Doctor}, [2]string{"Next of Kin", "On file"}, [2]string{"Primary Insurance", payer.Payer.Name}, [2]string{"Member ID", fact("member_id", payer.Member)})
		default:
			l.trip, l.facts, l.person = "", map[string]string{}, true
			s.text(54, 60, true, 15, []string{"Office Supply Sale", "Your Copier Lease", "Holiday Hours"}[way])
			s.text(54, 400, false, 11, fmt.Sprintf("Customer %06d. Store %d.", d.N(999999), d.Between(10, 99)))
			s.para(100, []string{"Printer paper and folders are half price through the end of the month. Visit our store or order by telephone.", "Your lease for the office copier renews next spring. No action is needed. Thank you for being a customer.", "Our front desk will be closed on the first of January and will open again the next morning at eight."}[way])
		}
		out = append(out, l)
	}
	return out, book
}

func billedCents(t *world.Trip) (n int64) {
	for _, l := range t.Billed() {
		n += l.Charge
	}
	return
}

// mail puts made-up papers in the mailroom's inbox and checks what comes out.
func mail(ctx context.Context, repo, work, samples string, offices []*office, n int) (*mailScore, error) {
	const today = "2026-12-28"
	bin := filepath.Join(work, "mailroom")
	if out, err := command(filepath.Join(repo, "mailroom"), nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the mailroom part does not build: %s", out)
	}
	in, out := filepath.Join(work, "inbox"), filepath.Join(work, "mail")
	if err := os.MkdirAll(in, 0o755); err != nil {
		return nil, err
	}
	papers, book := letters(offices, n, today)
	if err := save(filepath.Join(work, "mail-trips.json"), book); err != nil {
		return nil, err
	}
	r := &mailScore{Papers: len(papers), HeldWhy: map[string]int{}, Examples: map[string]string{}, WrongFields: map[string]int{}}
	truth := map[string]*letter{}
	for i, l := range papers {
		body, channel := l.page.pdf(), "pdf"
		name := l.file + ".pdf"
		at := filepath.Join(in, name)
		if err := os.WriteFile(at, body, 0o644); err != nil {
			return nil, err
		}
		if i < 6 && samples != "" {
			os.WriteFile(filepath.Join(samples, l.kind+".pdf"), body, 0o644)
		}
		if i%2 == 1 { // half come by fax: a picture of the page, in black and white
			png := filepath.Join(in, l.file)
			if msg, err := command(in, nil, "pdftoppm", "-r", "200", "-mono", "-png", "-singlefile", at, png); err != nil {
				return nil, fmt.Errorf("pdftoppm: %v %s", err, msg)
			}
			os.Remove(at)
			name, channel = l.file+".png", "fax"
			r.Faxed++
		}
		truth[name] = l
		if err := save(filepath.Join(in, name+".meta.json"), map[string]string{"channel": channel, "received_on": world.AddDays(today, -1)}); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Minute)
	defer cancel()
	if msg, err := commandContext(ctx, work, nil, bin, "run", "-in", in, "-trips", filepath.Join(work, "mail-trips.json"), "-out", out, "-today", today); err != nil {
		return nil, fmt.Errorf("mailroom run: %v: %s", err, lastLines(msg, 3))
	}
	type doc struct {
		Status, Kind string
		Source       struct{ File string }
		Match        struct {
			TripID string `json:"trip_id"`
		}
		Facts []struct {
			Name  string
			Value any
		}
		Deadline *struct {
			ReplyBy string `json:"reply_by"`
		}
		Reasons []struct{ Code, Message string }
	}
	got := map[string]*doc{}
	for _, d := range []string{"clear", "review"} {
		files, _ := filepath.Glob(filepath.Join(out, d, "*.json"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			x := &doc{}
			if err := json.Unmarshal(b, x); err != nil {
				return nil, fmt.Errorf("the mailroom's %s: %w", filepath.Base(f), err)
			}
			got[filepath.Base(x.Source.File)] = x
		}
	}
	note := func(k, file string) {
		if r.Examples[k] == "" {
			r.Examples[k] = file
		}
	}
	for _, name := range sortedKeys(truth) {
		l, x := truth[name], got[name]
		if x == nil {
			r.Lost++
			note("lost", name)
			continue
		}
		bad := false
		if x.Kind == l.kind {
			r.Kind++
		} else {
			bad = true
			note("read "+l.kind+" as "+x.Kind, name)
		}
		if l.trip != "" {
			r.Trips++
			switch x.Match.TripID {
			case l.trip:
				r.Trip++
			case "":
			default:
				r.WrongTrip++
				bad = true
				note("wrong trip", name)
			}
		}
		have := map[string]string{}
		for _, f := range x.Facts {
			v := fmt.Sprint(f.Value)
			if n, ok := f.Value.(float64); ok {
				v = fmt.Sprint(int64(n))
			}
			have[f.Name] = v
		}
		for _, k := range sortedKeys(l.facts) {
			r.Facts++
			switch v, ok := have[k]; {
			case ok && strings.EqualFold(v, l.facts[k]):
				r.FactsRight++
			case ok:
				r.FactsWrong++
				bad = true
				r.WrongFields[k]++
				note("wrong "+k, name+": read "+v+", is "+l.facts[k])
			default:
				r.WrongFields[k]++
			}
		}
		if l.replyBy != "" {
			r.Dates++
			if x.Deadline != nil && x.Deadline.ReplyBy == l.replyBy {
				r.DatesRight++
			} else {
				bad = true
				note("wrong reply date", name)
			}
		}
		sent := x.Status == "clear"
		switch {
		case sent && (bad || l.person):
			r.SentWrong++
			note("sent on with a mistake", name)
		case !sent && !l.person:
			r.Held++
			if len(x.Reasons) > 0 {
				r.HeldWhy[x.Reasons[0].Code]++
				note("held: "+x.Reasons[0].Code, name)
			}
		}
		if sent {
			r.SentOn++
		}
		if l.person {
			r.MustSee++
			if !sent {
				r.Caught++
			}
		}
	}
	return r, nil
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(slices.Clip(l[max(0, len(l)-n):]), " | ")
}
