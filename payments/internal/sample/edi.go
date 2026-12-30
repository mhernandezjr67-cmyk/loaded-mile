// Package sample builds made-up claims and 835 files with known answers. Every
// person, agency and payer is invented. The expected answers are worked out
// here, without calling the engine.
package sample

import (
	"fmt"
	"strings"
)

type cas struct {
	group, reason string
	cents         int64
}

type svc struct {
	code, mods, orig string // orig is "A0427:RH" when the payer changed the code
	charge, paid     int64
	control          string
	adj              []cas
	remarks          []string
	raw              string // replaces the SVC segment, to break it
}

type clp struct {
	id, status, payerNo string
	charge, paid        int64
	last, first, member string
	date                string
	adj                 []cas
	moa                 string
	lines               []svc
	raw                 string // replaces the CLP segment
}

type plb struct {
	code, ref string
	cents     int64
}

type remit struct {
	payerName, payerID, payeeNPI string
	date, trace                  string
	claims                       []clp
	plb                          []plb
	pay                          *int64 // overrides the total
	raw                          map[string]string
}

func usd(n int64) string {
	s := ""
	if n < 0 {
		s, n = "-", -n
	}
	out := fmt.Sprintf("%s%d.%02d", s, n/100, n%100)
	return strings.TrimSuffix(strings.TrimSuffix(out, "0"), ".0")
}

func ymd(s string) string { return strings.ReplaceAll(s, "-", "") }

func casSegments(list []cas) (out []string) {
	for _, g := range []string{"CO", "OA", "PI", "PR"} {
		seg := "CAS*" + g
		for _, a := range list {
			if a.group == g {
				seg += "*" + a.reason + "*" + usd(a.cents) + "*"
			}
		}
		if seg != "CAS*"+g {
			out = append(out, strings.TrimRight(seg, "*"))
		}
	}
	return
}

func (r remit) total() (n int64) {
	for _, c := range r.claims {
		n += c.paid
	}
	for _, p := range r.plb {
		n -= p.cents
	}
	if r.pay != nil {
		n = *r.pay
	}
	return
}

func (r remit) segments(control int) []string {
	method, total := "ACH", r.total()
	if total == 0 {
		method = "NON"
	}
	s := []string{
		fmt.Sprintf("ST*835*%04d", control),
		fmt.Sprintf("BPR*I*%s*C*%s*CCP*01*999999999*DA*000000001*%s**01*999999999*DA*000000002*%s", usd(total), method, r.payerID, ymd(r.date)),
		fmt.Sprintf("TRN*1*%s*%s", r.trace, r.payerID),
		"DTM*405*" + ymd(r.date),
		"N1*PR*" + r.payerName, "N3*1 SAMPLE PLAZA", "N4*HOUSTON*TX*77000",
		"N1*PE*SAMPLE EMS*XX*" + r.payeeNPI,
		"LX*1",
	}
	for _, c := range r.claims {
		if c.raw != "" {
			s = append(s, c.raw)
		} else {
			s = append(s, fmt.Sprintf("CLP*%s*%s*%s*%s**MB*%s*41*1", c.id, c.status, usd(c.charge), usd(c.paid), c.payerNo))
		}
		s = append(s, casSegments(c.adj)...)
		s = append(s, fmt.Sprintf("NM1*QC*1*%s*%s****MI*%s", c.last, c.first, c.member))
		if c.moa != "" {
			s = append(s, "MOA***"+c.moa)
		}
		s = append(s, "DTM*232*"+ymd(c.date))
		for _, l := range c.lines {
			if l.raw != "" {
				s = append(s, l.raw)
			} else {
				seg := fmt.Sprintf("SVC*HC:%s:%s*%s*%s**1", l.code, l.mods, usd(l.charge), usd(l.paid))
				if l.orig != "" {
					seg += "*HC:" + l.orig
				}
				s = append(s, seg)
			}
			s = append(s, "DTM*472*"+ymd(c.date))
			s = append(s, casSegments(l.adj)...)
			if l.control != "" {
				s = append(s, "REF*6R*"+l.control)
			}
			for _, m := range l.remarks {
				s = append(s, "LQ*HE*"+m)
			}
		}
	}
	for i := 0; i < len(r.plb); i += 6 {
		seg := "PLB*" + r.payeeNPI + "*20261231"
		for _, p := range r.plb[i:min(i+6, len(r.plb))] {
			seg += "*" + p.code + ":" + p.ref + "*" + usd(p.cents)
		}
		s = append(s, seg)
	}
	for i := range s {
		tag, _, _ := strings.Cut(s[i], "*")
		if v, ok := r.raw[tag]; ok {
			s[i] = v
		}
	}
	return append(s, fmt.Sprintf("SE*%d*%04d", len(s)+1, control))
}

// file wraps payments in an envelope. Some payers put each segment on its own line.
func file(n int, list ...remit) string {
	s := []string{
		fmt.Sprintf("ISA*00*          *00*          *ZZ*%-15s*ZZ*%-15s*261228*0900*^*00501*%09d*0*T*:", "SAMPLEPAYER", "LOADEDMILE", n),
		fmt.Sprintf("GS*HP*SAMPLEPAYER*LOADEDMILE*20261228*0900*%d*X*005010X221A1", n),
	}
	for i, r := range list {
		s = append(s, r.segments(i+1)...)
	}
	s = append(s, fmt.Sprintf("GE*%d*%d", len(list), n), fmt.Sprintf("IEA*1*%09d", n))
	if n%2 == 0 {
		return strings.Join(s, "~\n") + "~\n"
	}
	return strings.Join(s, "~") + "~"
}
