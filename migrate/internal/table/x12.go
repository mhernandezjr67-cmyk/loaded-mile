package table

import (
	"fmt"
	"strconv"
	"strings"
)

// readX12 reads 837P claim files and 835 payment files, version 5010.
func readX12(s, name string) ([]*Table, error) {
	if len(s) < 106 {
		return nil, bad("the file stops inside its first line")
	}
	el, sub, end := s[3:4], s[104:105], s[105:106]
	if strings.TrimSpace(end) == "" && end != "\n" && end != "\r" {
		return nil, bad("its first line (ISA) does not have the standard length")
	}
	x := &x12{name: name, sub: sub}
	n := 0
	for _, g := range strings.Split(s, end) {
		g = strings.Trim(g, "\r\n \t")
		if g == "" {
			continue
		}
		n++
		x.segs = append(x.segs, seg{n, strings.Split(g, el)})
	}
	kinds := map[string]bool{}
	for _, g := range x.segs {
		if g.id() == "ST" {
			kinds[g.e(1)] = true
		}
	}
	if len(kinds) != 1 {
		return nil, bad("it holds no claims or payments, or mixes both. One kind for each file is expected")
	}
	var out []*Table
	var err error
	switch {
	case kinds["835"]:
		out, err = x.payments()
	case kinds["837"]:
		out, err = x.bills()
	default:
		for k := range kinds {
			err = bad("it is an X12 %s file. Only 837P claims and 835 payments are used", k)
		}
	}
	if err != nil {
		return nil, err
	}
	out[0].Warnings = append(out[0].Warnings, x.envelope()...)
	return out, nil
}

type seg struct {
	at int
	p  []string
}

func (g seg) id() string { return strings.ToUpper(g.p[0]) }
func (g seg) e(i int) string {
	if i < len(g.p) {
		return strings.TrimSpace(g.p[i])
	}
	return ""
}

type x12 struct {
	name, sub string
	segs      []seg
}

// envelope checks the counts the file carries about itself.
func (x *x12) envelope() []string {
	var w []string
	sts, first, open := 0, 0, false
	iea := false
	for i, g := range x.segs {
		switch g.id() {
		case "ST":
			if open {
				w = append(w, fmt.Sprintf("Cut off: transaction %d never ends.", sts))
			}
			sts, first, open = sts+1, i, true
		case "SE":
			open = false
			if n, err := strconv.Atoi(g.e(1)); err != nil || n != i-first+1 {
				w = append(w, fmt.Sprintf("Damaged: transaction %d says it has %s lines and has %d.", sts, g.e(1), i-first+1))
			}
		case "GE":
			sts, open = 0, false
		case "IEA":
			iea = true
		}
	}
	if open || !iea {
		w = append(w, "Cut off: the file has no proper end.")
	}
	return w
}

func fixed(name, sheet, source, holds string, cols ...string) *Table {
	return &Table{ID: name + "#" + sheet, File: name, Sheet: sheet, Source: source, Fixed: true, Holds: holds, Columns: cols}
}

func (t *Table) add(at int, v map[string]string) {
	c := make([]string, len(t.Columns))
	for i, n := range t.Columns {
		c[i] = v[n]
		delete(v, n)
	}
	r := Row{At: at, Cells: c}
	for k, x := range v {
		if k == "bad" {
			r.Bad = "bad_record"
			r.Note = x
		} else {
			panic("no column for " + k)
		}
	}
	t.Rows = append(t.Rows, r)
}

func day8(s string) string {
	if len(s) >= 8 {
		if _, err := strconv.Atoi(s[:8]); err == nil {
			return s[:4] + "-" + s[4:6] + "-" + s[6:8]
		}
	}
	return s
}

func (x *x12) bills() ([]*Table, error) {
	c := fixed(x.name, "claims", X837, "claims", "claim.no", "claim.order", "claim.charge", "claim.billed_on", "claim.payer_claim_no", "claim.diagnoses", "claim.auth_no", "trip.date",
		"patient.last_name", "patient.first_name", "patient.middle_name", "patient.suffix", "patient.birth_date", "patient.sex", "patient.street", "patient.city", "patient.state", "patient.zip",
		"insurance.payer_name", "insurance.payer_no", "insurance.payer_kind", "insurance.member_id", "insurance.group_no",
		"insurance2.payer_name", "insurance2.payer_no", "insurance2.payer_kind", "insurance2.member_id", "insurance2.group_no",
		"trip.origin_name", "trip.origin_street", "trip.origin_city", "trip.origin_state", "trip.origin_zip",
		"trip.dest_name", "trip.dest_street", "trip.dest_city", "trip.dest_state", "trip.dest_zip", "trip.miles", "Frequency", "Billing NPI", "Subscriber")
	l := fixed(x.name, "lines", X837, "lines", "claim.no", "line.no", "line.code", "line.modifiers", "line.units", "line.charge", "line.date")
	var npi, sent string
	var sub, pay, pat, cl map[string]string // subscriber, payer, patient, claim
	where, who := "", ""
	var code string
	var line map[string]string
	at, claimAt, sum, charge := 0, 0, int64(0), int64(0)
	endLine := func() {
		if line != nil {
			l.add(at, line)
			line = nil
		}
	}
	end := func() {
		endLine()
		if cl == nil {
			return
		}
		v := map[string]string{"Billing NPI": npi, "claim.billed_on": sent}
		p := pat
		if len(p) == 0 {
			p = sub
		} else {
			v["Subscriber"] = strings.TrimSpace(sub["patient.first_name"] + " " + sub["patient.last_name"])
		}
		for _, m := range []map[string]string{sub, p, pay, cl} {
			for k, s := range m {
				if s != "" {
					v[k] = s
				}
			}
		}
		if len(pat) > 0 {
			// Nothing of the policy holder may be left on the patient.
			for k := range sub {
				if strings.HasPrefix(k, "patient.") && pat[k] == "" {
					delete(v, k)
				}
			}
		}
		if sum != charge {
			v["bad"] = fmt.Sprintf("the lines add up to %s and the claim says %s", dollars(sum), dollars(charge))
		}
		c.add(claimAt, v)
		cl = nil
		if where == "other" { // the other insurance belonged to the claim that just ended
			where = ""
		}
	}
	for _, g := range x.segs {
		switch g.id() {
		case "GS":
			sent = day8(g.e(4))
		case "ST":
			if v := g.e(3); v != "" && !strings.Contains(v, "X222") {
				return nil, bad("it is an 837 for hospitals or dentists (%s). Only professional claims (837P) are read", v)
			}
		case "SE":
			end()
			sub, pay, pat, where = nil, nil, nil, ""
		case "HL":
			end()
			switch g.e(3) {
			case "20":
				where, npi = "billing", ""
			case "22":
				where, sub, pay, pat = "subscriber", map[string]string{}, map[string]string{}, nil
			case "23":
				where, pat = "patient", map[string]string{}
			}
		case "SBR":
			if cl != nil {
				where, who = "other", ""
				cl["insurance2.group_no"], cl["insurance2.payer_kind"] = g.e(3), filing(g.e(9))
			} else if pay != nil {
				pay["claim.order"] = map[string]string{"P": "1", "S": "2", "T": "3"}[g.e(1)]
				pay["insurance.group_no"], pay["insurance.payer_kind"] = g.e(3), filing(g.e(9))
			}
		case "NM1":
			who = g.e(1)
			m := map[string]string(nil)
			switch {
			case who == "85" && where == "billing":
				npi = g.e(9)
			case who == "IL" && where == "subscriber":
				m, pay["insurance.member_id"] = sub, g.e(9)
			case who == "QC" && where == "patient":
				m = pat
			case who == "PR" && where == "subscriber" && cl == nil:
				pay["insurance.payer_name"], pay["insurance.payer_no"] = g.e(3), g.e(9)
			case who == "IL" && where == "other":
				cl["insurance2.member_id"] = g.e(9)
			case who == "PR" && where == "other":
				cl["insurance2.payer_name"], cl["insurance2.payer_no"] = g.e(3), g.e(9)
			case who == "PW" && cl != nil && line == nil:
				cl["trip.origin_name"] = g.e(3)
			case who == "45" && cl != nil && line == nil:
				cl["trip.dest_name"] = g.e(3)
			}
			if m != nil {
				m["patient.last_name"], m["patient.first_name"], m["patient.middle_name"], m["patient.suffix"] = g.e(3), g.e(4), g.e(5), g.e(7)
			}
		case "N3", "N4":
			var m map[string]string
			pre := ""
			switch {
			case who == "IL" && where == "subscriber" && cl == nil:
				m, pre = sub, "patient."
			case who == "QC" && where == "patient" && cl == nil:
				m, pre = pat, "patient."
			case who == "PW" && cl != nil && line == nil:
				m, pre = cl, "trip.origin_"
			case who == "45" && cl != nil && line == nil:
				m, pre = cl, "trip.dest_"
			}
			if m != nil && g.id() == "N3" {
				m[pre+"street"] = strings.TrimSpace(g.e(1) + " " + g.e(2))
			} else if m != nil {
				m[pre+"city"], m[pre+"state"], m[pre+"zip"] = g.e(1), g.e(2), g.e(3)
			}
		case "DMG":
			m := sub
			if where == "patient" {
				m = pat
			}
			if cl == nil && m != nil {
				m["patient.birth_date"], m["patient.sex"] = day8(g.e(2)), g.e(3)
			}
		case "CLM":
			end()
			if sub == nil {
				return nil, bad("a claim comes before its patient, at segment %d", g.at)
			}
			claimAt, sum, charge = g.at, 0, cents(g.e(2))
			cl = map[string]string{"claim.no": g.e(1), "claim.charge": g.e(2)}
			if p := strings.Split(g.e(5), x.sub); len(p) > 2 {
				cl["Frequency"] = p[2]
			}
			code = g.e(1)
			where = "claim"
		case "REF":
			if cl != nil && line == nil && g.e(1) == "F8" {
				cl["claim.payer_claim_no"] = g.e(2)
			}
			if cl != nil && line == nil && g.e(1) == "G1" {
				cl["claim.auth_no"] = g.e(2)
			}
		case "HI":
			if cl != nil {
				var d []string
				for i := 1; i < len(g.p); i++ {
					if p := strings.Split(g.e(i), x.sub); len(p) > 1 && (p[0] == "ABK" || p[0] == "ABF" || p[0] == "BK" || p[0] == "BF") {
						d = append(d, p[1])
					}
				}
				if len(d) > 0 {
					cl["claim.diagnoses"] = strings.TrimSpace(cl["claim.diagnoses"] + " " + strings.Join(d, " "))
				}
			}
		case "CR1":
			if cl != nil && line == nil {
				cl["trip.miles"] = g.e(6)
			}
		case "LX":
			endLine()
			if cl != nil {
				at = g.at
				line = map[string]string{"claim.no": code, "line.no": g.e(1)}
			}
		case "SV1":
			if line != nil {
				p := strings.Split(g.e(1), x.sub)
				if len(p) > 1 {
					line["line.code"] = p[1]
				}
				if len(p) > 2 {
					line["line.modifiers"] = strings.Join(p[2:min(len(p), 6)], " ")
				}
				line["line.charge"], line["line.units"] = g.e(2), g.e(4)
				sum += cents(g.e(2))
			}
		case "DTP":
			if g.e(1) == "472" {
				if line != nil {
					line["line.date"] = day8(g.e(3))
				}
				if cl != nil && cl["trip.date"] == "" {
					cl["trip.date"] = day8(g.e(3))
				}
			}
		}
	}
	end()
	if len(c.Rows) == 0 {
		return nil, bad("it holds no claims")
	}
	return []*Table{c, l}, nil
}

// filing turns the claim filing code into our words for a kind of payer.
func filing(s string) string {
	switch s {
	case "MB", "MA":
		return "medicare"
	case "16":
		return "medicare_advantage"
	case "MC":
		return "medicaid"
	case "WC":
		return "workers_comp"
	case "VA":
		return "va"
	case "AM", "LM":
		return "auto"
	case "BL", "CI", "HM", "12", "13", "14", "15":
		return "commercial"
	}
	return ""
}

// cents reads a plain X12 amount. Bad text counts as zero here; the checks on each
// value come later and stop on it.
func cents(s string) int64 {
	neg := strings.HasPrefix(s, "-")
	a, b, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	b = (b + "00")[:2]
	n, err := strconv.ParseInt(a+b, 10, 64)
	if err != nil {
		return 0
	}
	if neg {
		return -n
	}
	return n
}

func dollars(c int64) string {
	s := ""
	if c < 0 {
		s, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", s, c/100, c%100)
}

// realCut lists contract reasons that lower the bill for good. Any other provider
// adjustment may be a denial, so its money stays open.
var realCut = map[string]bool{"45": true, "253": true, "131": true, "161": true, "237": true, "94": true}

func (x *x12) payments() ([]*Table, error) {
	t := fixed(x.name, "payments", X835, "payments", "payment.no", "claim.no", "payment.from", "payment.kind", "payment.date", "payment.amount", "payment.adjusted", "payment.check_no", "payment.payer_name",
		"claim.payer_claim_no", "trip.date", "patient.last_name", "patient.first_name", "insurance.member_id", "Payer status", "Charge", "Patient share", "Not paid, reason", "Adjustment codes", "Provider adjustment")
	var trace, date, payer string
	var total, sum int64
	var cur map[string]string
	at, n := 0, 0
	var cut, share int64
	var why, codes []string
	var warn []string
	end := func() {
		if cur == nil {
			return
		}
		cur["payment.adjusted"], cur["Patient share"] = dollars(cut), dollars(share)
		cur["Not paid, reason"], cur["Adjustment codes"] = strings.Join(why, " "), strings.Join(codes, " ")
		t.add(at, cur)
		cur, cut, share, why, codes = nil, 0, 0, nil, nil
	}
	base := func(g seg) map[string]string {
		n++
		at = g.at
		return map[string]string{"payment.no": fmt.Sprintf("%s-%d", trace, n), "payment.from": "payer", "payment.kind": "payment", "payment.date": date, "payment.check_no": trace, "payment.payer_name": payer}
	}
	for _, g := range x.segs {
		switch g.id() {
		case "ST":
			trace, date, payer, total, sum, n = "", "", "", 0, 0, 0
		case "BPR":
			total, date = cents(g.e(2)), day8(g.e(16))
			if g.e(3) == "D" {
				total = -total
			}
		case "TRN":
			trace = g.e(2)
		case "DTM":
			switch g.e(1) {
			case "405":
				if date == "" {
					date = day8(g.e(2))
				}
			case "232", "472":
				if cur != nil && cur["trip.date"] == "" {
					cur["trip.date"] = day8(g.e(2))
				}
			}
		case "N1":
			if g.e(1) == "PR" {
				payer = g.e(2)
			}
		case "CLP":
			end()
			cur = base(g)
			cur["claim.no"], cur["Payer status"], cur["Charge"], cur["payment.amount"], cur["claim.payer_claim_no"] = g.e(1), g.e(2), g.e(3), g.e(4), g.e(7)
			sum += cents(g.e(4))
		case "NM1":
			if cur != nil && g.e(1) == "QC" {
				cur["patient.last_name"], cur["patient.first_name"], cur["insurance.member_id"] = g.e(3), g.e(4), g.e(9)
			}
		case "CAS":
			for i := 2; i+1 < len(g.p) && cur != nil; i += 3 {
				c := cents(g.e(i + 1))
				if g.e(i) == "" {
					continue
				}
				codes = append(codes, g.e(1)+"-"+g.e(i)+"="+dollars(c))
				switch {
				case g.e(1) == "PR":
					share += c
				case realCut[g.e(i)] && g.e(1) != "OA":
					cut += c
				default:
					why = append(why, g.e(1)+"-"+g.e(i))
				}
			}
		case "PLB":
			end()
			for i := 3; i+1 < len(g.p); i += 2 {
				if g.e(i) == "" {
					continue
				}
				// A positive number here makes the payment smaller.
				c := -cents(g.e(i + 1))
				sum += c
				v := base(g)
				v["payment.amount"], v["payment.kind"], v["Provider adjustment"] = dollars(c), "provider_adjustment", g.e(i)
				t.add(at, v)
			}
		case "SE":
			end()
			if sum != total {
				warn = append(warn, fmt.Sprintf("Payment %s says %s and its parts add up to %s.", trace, dollars(total), dollars(sum)))
			}
		}
	}
	end()
	if len(t.Rows) == 0 {
		return nil, bad("it holds no payments")
	}
	t.Warnings = warn
	return []*Table{t}, nil
}
