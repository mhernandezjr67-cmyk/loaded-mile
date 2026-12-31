package world

import (
	"fmt"
	"strings"
)

// Filed is one claim as it reached the outside world.
type Filed struct {
	ClaimID, ClearingID, Member string
	Last, First, Birth, Sex     string // the policy holder
	PatientLast, PatientFirst   string
	NPI, Day, PickupZip         string
	Frequency, OriginalNo, Auth string
	Taxonomy                    string // what kind of provider bills
	Diagnoses                   []string
	Lines                       []Line
	Total                       int64
	Prior                       []Paid         // what the payer before this one answered, line by line
	auths, zips                 map[int]string // a later ride's own, by its first line
	batch, set                  string
	errs                        []formatError
}

type formatError struct{ segment, position, loop, element, code string }

// segments splits an X12 file by the separators its own header names.
func segments(raw string) (segs [][]string, sub string, err error) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 106 || raw[:3] != "ISA" {
		return nil, "", fmt.Errorf("the file does not start with a full ISA header")
	}
	el, sub, end := raw[3:4], raw[104:105], raw[105:106]
	for _, s := range strings.Split(raw, end) {
		if s = strings.TrimSpace(s); s != "" {
			segs = append(segs, strings.Split(s, el))
		}
	}
	if last := segs[len(segs)-1]; last[0] != "IEA" {
		return nil, "", fmt.Errorf("the file is cut off before its end")
	}
	return segs, sub, nil
}

func at(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return ""
}

// cents reads dollars without floating point. A bad amount is an error, never zero.
func cents(s string) (int64, error) {
	neg := strings.HasPrefix(s, "-")
	whole, frac, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 2 {
		return 0, fmt.Errorf("%q has parts of a cent", s)
	}
	var n int64
	for _, c := range whole + (frac + "00")[:2] {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("%q is not an amount", s)
		}
		n = n*10 + int64(c-'0')
	}
	if neg {
		n = -n
	}
	return n, nil
}

func dash(day string) string {
	if len(day) != 8 {
		return ""
	}
	return day[:4] + "-" + day[4:6] + "-" + day[6:]
}

type claimFile struct {
	control, group, version, sender, test string
	claims                                []*Filed
}

// read837 reads a professional claim file without using anybody else's code.
func read837(raw string) (*claimFile, error) {
	segs, sub, err := segments(raw)
	if err != nil {
		return nil, err
	}
	f := &claimFile{control: at(segs[0], 13), sender: strings.TrimSpace(at(segs[0], 6)), test: at(segs[0], 15)}
	var c *Filed
	n, who, other, line := 0, "", 0, -1
	bad := func(s []string, element, code string) {
		c.errs = append(c.errs, formatError{s[0], fmt.Sprint(n), "", element, code})
	}
	money := func(s []string, i int) int64 {
		v, err := cents(at(s, i))
		if err != nil {
			bad(s, fmt.Sprint(i), "6")
		}
		return v
	}
	for _, s := range segs {
		n++
		switch s[0] {
		case "GS":
			f.group, f.version = at(s, 6), at(s, 8)
			if at(s, 1) != "HC" || !strings.HasPrefix(f.version, "005010X222") {
				return nil, fmt.Errorf("group %s %s is not a professional claim", at(s, 1), f.version)
			}
			continue
		case "ST":
			c = &Filed{set: at(s, 2), Frequency: "1", auths: map[int]string{}, zips: map[int]string{}}
			f.claims = append(f.claims, c)
			n, who, other, line = 1, "", 0, -1
			continue
		case "GE", "IEA":
			c = nil
			continue
		}
		if c == nil {
			continue
		}
		switch s[0] {
		case "SE":
			if at(s, 1) != fmt.Sprint(n) {
				bad(s, "1", "4")
			}
			for _, need := range []struct {
				ok  bool
				seg string
			}{{c.ClaimID != "", "CLM"}, {c.Member != "", "NM1"}, {c.NPI != "", "NM1"}, {len(c.Diagnoses) > 0, "HI"}, {len(c.Lines) > 0, "SV1"}, {c.Day != "", "DTP"}, {c.PickupZip != "", "N4"}} {
				if !need.ok {
					c.errs = append(c.errs, formatError{need.seg, fmt.Sprint(n), "", "", "3"})
				}
			}
			var sum int64
			for _, l := range c.Lines {
				sum += l.Charge
			}
			if sum != c.Total {
				c.errs = append(c.errs, formatError{"CLM", fmt.Sprint(n), "2300", "2", "7"})
			}
		case "BHT":
			c.batch = at(s, 3)
		case "SBR":
			if c.ClaimID != "" {
				other++
			}
		case "PRV":
			if at(s, 1) == "BI" && at(s, 2) == "PXC" && c.ClaimID == "" {
				c.Taxonomy = at(s, 3)
			}
		case "NM1":
			who = at(s, 1)
			switch {
			case other > 0 && line < 0:
				who = "other"
			case who == "85":
				c.NPI = at(s, 9)
			case who == "IL":
				c.Last, c.First, c.Member = at(s, 3), at(s, 4), at(s, 9)
				c.PatientLast, c.PatientFirst = c.Last, c.First
			case who == "QC":
				c.PatientLast, c.PatientFirst = at(s, 3), at(s, 4)
			case who == "PR":
				c.ClearingID = at(s, 9)
			}
		case "DMG":
			if who == "IL" {
				c.Birth, c.Sex = dash(at(s, 2)), at(s, 3)
			}
		case "N4":
			if who == "PW" && line >= 0 {
				c.zips[line] = at(s, 3)
			} else if who == "PW" {
				c.PickupZip = at(s, 3)
			}
		case "CLM":
			c.ClaimID, c.Total = at(s, 1), money(s, 2)
			if p := strings.Split(at(s, 5), sub); len(p) == 3 {
				c.Frequency = p[2]
			} else {
				bad(s, "5", "2")
			}
		case "REF":
			switch at(s, 1) {
			case "G1":
				if line >= 0 {
					c.auths[line] = at(s, 2)
				} else {
					c.Auth = at(s, 2)
				}
			case "F8":
				c.OriginalNo = at(s, 2)
			case "6R":
				if line >= 0 {
					c.Lines[line].ID = at(s, 2)
				}
			}
		case "HI":
			for _, x := range s[1:] {
				c.Diagnoses = append(c.Diagnoses, at(strings.Split(x, sub), 1))
			}
		case "SV1":
			p := strings.Split(at(s, 1), sub)
			l := Line{Code: at(p, 1), Charge: money(s, 2)}
			if len(p) > 2 {
				l.Mods = p[2:]
			}
			whole, frac, _ := strings.Cut(at(s, 4), ".")
			t, err := cents(whole + "." + (frac + "0")[:1])
			if err != nil || len(frac) > 1 {
				bad(s, "4", "6")
			}
			l.Tenths = t / 10
			c.Lines, line = append(c.Lines, l), len(c.Lines)
			c.Prior = append(c.Prior, Paid{Code: l.Code})
		case "DTP":
			if at(s, 1) == "472" {
				c.Day = dash(at(s, 3))
			}
		case "SVD":
			// With two earlier payers, the last one's answer is the one that counts.
			c.Prior[line] = Paid{Code: c.Lines[line].Code, Paid: money(s, 2)}
		case "CAS":
			if line >= 0 {
				for i := 2; i+1 < len(s); i += 3 {
					if at(s, i) != "" {
						c.Prior[line].Adjs = append(c.Prior[line].Adjs, Adj{at(s, 1), at(s, i), money(s, i+1)})
					}
				}
			}
		}
	}
	for _, c := range f.claims {
		empty := true
		for _, p := range c.Prior {
			empty = empty && p.Paid == 0 && len(p.Adjs) == 0
		}
		if empty {
			c.Prior = nil
		}
	}
	return f, nil
}

// writer builds reply files.
type writer struct {
	b     strings.Builder
	count int
}

func (w *writer) seg(parts ...string) {
	for len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	w.b.WriteString(strings.Join(parts, "*"))
	w.b.WriteString("~\n")
	w.count++
}

// envelope wraps finished transaction sets.
func envelope(kind, version, from, to, day string, control int, sets []string) string {
	d := compact(day)
	return fmt.Sprintf("ISA*00*          *00*          *ZZ*%-15s*ZZ*%-15s*%s*0600*^*00501*%09d*0*T*:~\nGS*%s*%s*%s*%s*0600*%d*X*%s~\n", from, to, d[2:], control, kind, from, to, d, control, version) +
		strings.Join(sets, "") + fmt.Sprintf("GE*%d*%d~\nIEA*1*%09d~\n", len(sets), control, control)
}

func set(kind, version string, n int, fill func(*writer)) string {
	w := &writer{}
	id := fmt.Sprintf("%04d", n)
	w.seg("ST", kind, id, version)
	fill(w)
	w.seg("SE", fmt.Sprint(w.count+1), id)
	return w.b.String()
}

func dollars(n int64) string {
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	s := fmt.Sprintf("%s%d.%02d", sign, n/100, n%100)
	return strings.TrimSuffix(strings.TrimSuffix(s, "0"), ".0")
}

// reply999 says whether each claim's format was accepted.
func reply999(f *claimFile, day string, control int) string {
	return envelope("FA", "005010X231A1", "330897513", f.sender, day, control, []string{set("999", "005010X231A1", 1, func(w *writer) {
		w.seg("AK1", "HC", f.group, f.version)
		good := 0
		for _, c := range f.claims {
			w.seg("AK2", "837", c.set, f.version)
			for _, e := range c.errs {
				code := e.code
				if e.element != "" {
					code = "8"
				}
				w.seg("IK3", e.segment, e.position, e.loop, code)
				if e.element != "" {
					w.seg("IK4", e.element, "", e.code)
				}
			}
			if len(c.errs) > 0 {
				w.seg("IK5", "R", "5")
			} else {
				w.seg("IK5", "A")
				good++
			}
		}
		all := "P"
		if good == len(f.claims) {
			all = "A"
		} else if good == 0 {
			all = "R"
		}
		w.seg("AK9", all, fmt.Sprint(len(f.claims)), fmt.Sprint(len(f.claims)), fmt.Sprint(good))
	})})
}

// status is one claim's line in a 277CA. verdict is like A2:20:PR.
type status struct {
	c       *Filed
	verdict string
	refused bool
	payerNo string
}

// reply277 is a claim acknowledgement, from the clearinghouse (AY) or a payer (PR).
func reply277(from, name string, list []status, sender, day string, control int) string {
	sets, d := []string{}, compact(day)
	for i, x := range list {
		sets = append(sets, set("277", "005010X214", i+1, func(w *writer) {
			action := "WQ"
			if x.refused {
				action = "U"
			}
			w.seg("BHT", "0085", "08", fmt.Sprintf("%d%04d", control, i+1), d, "0600", "TH")
			w.seg("HL", "1", "", "20", "1")
			w.seg("NM1", from, "2", name, "", "", "", "", "46", "330897513")
			w.seg("TRN", "1", fmt.Sprintf("%d-%d", control, i+1))
			w.seg("DTP", "050", "D8", d)
			w.seg("DTP", "009", "D8", d)
			w.seg("HL", "2", "1", "21", "1")
			w.seg("NM1", "41", "2", "SAMPLE BILLING OFFICE", "", "", "", "", "46", sender)
			w.seg("TRN", "2", x.c.batch)
			w.seg("STC", "A1:19:PR", d, "WQ", dollars(x.c.Total))
			w.seg("HL", "3", "2", "19", "1")
			w.seg("NM1", "85", "2", "SAMPLE AGENCY", "", "", "", "", "XX", x.c.NPI)
			w.seg("HL", "4", "3", "PT")
			w.seg("NM1", "QC", "1", x.c.PatientLast, x.c.PatientFirst, "", "", "", "MI", x.c.Member)
			w.seg("TRN", "2", x.c.ClaimID)
			w.seg("STC", x.verdict, d, action, dollars(x.c.Total))
			if x.payerNo != "" {
				w.seg("REF", "1K", x.payerNo)
			}
			w.seg("DTP", "472", "D8", compact(x.c.Day))
		}))
	}
	return envelope("HN", "005010X214", "330897513", sender, day, control, sets)
}

// remit is one claim in a payment file.
type remit struct {
	c        *Filed
	status   string // 1 paid first, 2 second, 3 third, 4 denied, 19 paid and passed on, 22 taken back
	lines    []Paid
	remarks  []string
	payerNo  string
	passedTo *Payer
	sign     int64
	rides    []ride
}

func (r remit) paid() int64 { return r.sign * total(r.lines) }

// plb is money moved outside any claim. A positive amount lowers the payment.
type plb struct {
	code, ref string
	cents     int64
}

// file835 is a payment file with one payment in it.
func file835(p *Payer, a *Agency, day, trace string, amount int64, list []remit, extra []plb, control int, year int, check bool) string {
	d := compact(day)
	return envelope("HP", "005010X221A1", p.RemitID, "LOADEDMILE", day, control, []string{set("835", "", 1, func(w *writer) {
		method := "ACH"
		if amount == 0 {
			method = "NON"
		}
		if check && amount > 0 {
			w.seg("BPR", "I", dollars(amount), "C", "CHK", "", "", "", "", "", "", "", "", "", "", "", d)
		} else {
			w.seg("BPR", "I", dollars(amount), "C", method, "CCP", "01", "999999999", "DA", "000000001", p.RemitID, "", "01", "999999999", "DA", "000000002", d)
		}
		w.seg("TRN", "1", trace, p.RemitID)
		w.seg("DTM", "405", d)
		w.seg("N1", "PR", strings.ToUpper(p.Name), "XV", p.RemitID)
		w.seg("N3", "1 SAMPLE PAYER PLAZA")
		w.seg("N4", "AUSTIN", "TX", "78701")
		w.seg("PER", "BL", "SAMPLE HELP DESK", "TE", "5125550100")
		w.seg("N1", "PE", strings.ToUpper(a.Name), "XX", a.NPI)
		w.seg("REF", "TJ", strings.ReplaceAll(a.TaxID, "-", ""))
		w.seg("LX", "1")
		for _, r := range list {
			var share int64
			for _, l := range r.lines {
				share += l.sum("PR")
			}
			s := ""
			if share > 0 && r.sign > 0 {
				s = dollars(share)
			}
			w.seg("CLP", r.c.ClaimID, r.status, dollars(r.sign*r.c.Total), dollars(r.paid()), s, map[string]string{"medicare": "MB", "texas_medicaid": "MC", "medicaid_plan": "MC", "medicare_advantage": "16", "workers_comp": "WC", "auto_no_fault": "AM"}[p.Kind], r.payerNo, "41", r.c.Frequency)
			w.seg("NM1", "QC", "1", r.c.PatientLast, r.c.PatientFirst, "", "", "", "MI", r.c.Member)
			if r.passedTo != nil {
				w.seg("NM1", "TT", "2", strings.ToUpper(r.passedTo.Name), "", "", "", "", "PI", r.passedTo.RemitID)
			}
			if p.Kind == "medicare" && r.sign > 0 {
				w.seg(append([]string{"MOA", "", ""}, "MA01")...)
			}
			w.seg("DTM", "232", compact(r.c.Day))
			for i, l := range r.lines {
				b := r.c.Lines[i]
				code := func(c string) string { return strings.Join(append([]string{"HC", c}, b.Mods...), ":") }
				units := fmt.Sprint(b.Tenths / 10)
				if b.Tenths%10 != 0 {
					units += fmt.Sprintf(".%d", b.Tenths%10)
				}
				if l.Code != b.Code {
					w.seg("SVC", code(l.Code), dollars(r.sign*b.Charge), dollars(r.sign*l.Paid), "", units, code(b.Code))
				} else {
					w.seg("SVC", code(b.Code), dollars(r.sign*b.Charge), dollars(r.sign*l.Paid), "", units)
				}
				w.seg("DTM", "472", compact(r.c.Day))
				for _, g := range []string{"CO", "OA", "PR"} {
					out := []string{"CAS", g}
					for _, x := range l.Adjs {
						if x.Group == g {
							out = append(out, x.Reason, dollars(r.sign*x.Cents), "")
						}
					}
					if len(out) > 2 {
						w.seg(out...)
					}
				}
				w.seg("REF", "6R", b.ID)
				if ok := b.Charge - l.sum("CO", "45"); r.status != "4" && r.sign > 0 {
					w.seg("AMT", "B6", dollars(ok))
				}
				for _, m := range r.remarks {
					w.seg("LQ", "HE", m)
				}
			}
		}
		for i := 0; i < len(extra); i += 6 {
			out := []string{"PLB", a.NPI, fmt.Sprintf("%d1231", year)}
			for _, x := range extra[i:min(i+6, len(extra))] {
				out = append(out, x.code+":"+x.ref, dollars(x.cents))
			}
			w.seg(out...)
		}
	})})
}
