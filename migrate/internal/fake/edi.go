package fake

import (
	"fmt"
	"strings"
)

func day(d string) string { return strings.ReplaceAll(d, "-", "") }

func isa(kind, ver string, body []string) string {
	const f = "ISA*00*          *00*          *ZZ*OLDSYSTEM      *ZZ*SAMPLE         *261201*1200*^*00501*000000001*0*T*:~"
	var b strings.Builder
	b.WriteString(f + "\n")
	fmt.Fprintf(&b, "GS*%s*OLDSYSTEM*SAMPLE*20261201*1200*1*X*%s~\n", kind, ver)
	for _, s := range body {
		b.WriteString(s + "~\n")
	}
	b.WriteString("GE*1*1~\nIEA*1*000000001~\n")
	return b.String()
}

func up(s string) string {
	return strings.ToUpper(strings.NewReplacer("*", " ", ":", " ", "~", " ").Replace(s))
}

// x837 writes the newest n first claims the way the old system sent them.
func (c *company) x837(n int) string {
	b := []string{"ST*837*0001*005010X222A1", "BHT*0019*00*1*20261201*1200*CH", "HL*1**20*1", "NM1*85*2*BAYLINE EMS*****XX*9000000015", "N3*12 DOCK ST", "N4*HOUSTON*TX*770890001", "REF*EI*001234567"}
	hl := 1
	for i := len(c.claims) - 1; i >= 0 && n > 0; i-- {
		x := c.claims[i]
		if x.copyOf >= 0 || x.cover.member == "" {
			continue
		}
		n--
		hl++
		t := c.trips[x.trip]
		p := c.recs[t.rec].person
		code := map[string]string{"medicare": "MB", "medicaid": "MC", "medicare_advantage": "16", "auto": "AM", "workers_comp": "WC"}[x.cover.kind]
		if code == "" {
			code = "CI"
		}
		b = append(b, fmt.Sprintf("HL*%d*1*22*0", hl), "SBR*P*18*"+x.cover.group+"******"+code, fmt.Sprintf("NM1*IL*1*%s*%s****MI*%s", up(p.last), up(p.first), x.cover.member), "N3*"+up(p.street), fmt.Sprintf("N4*%s*TX*%s", up(p.city), p.zip))
		if p.birth != "" {
			b = append(b, "DMG*D8*"+day(p.birth)+"*"+p.sex)
		}
		b = append(b, fmt.Sprintf("NM1*PR*2*%s*****PI*%s", up(x.cover.name), x.cover.no), fmt.Sprintf("CLM*%s*%s***41:B:1*Y*A*Y*Y", x.no, dollars(x.charge)), fmt.Sprintf("CR1****A*DH*%.1f", float64(t.miles)/10), "HI*ABK:"+strings.ReplaceAll(x.diag, ".", ""),
			"NM1*PW*2", "N3*"+up(t.from.street), fmt.Sprintf("N4*%s*TX*%s", up(t.from.city), t.from.zip), "NM1*45*2*"+up(t.to.name), "N3*"+up(t.to.street), fmt.Sprintf("N4*%s*TX*%s", up(t.to.city), t.to.zip),
			"LX*1", fmt.Sprintf("SV1*HC:%s:%s*%s*UN*1***1", t.code, t.from.kind+t.to.kind, dollars(x.base)), "DTP*472*D8*"+day(t.date),
			"LX*2", fmt.Sprintf("SV1*HC:A0425:%s*%s*UN*%.1f***1", t.from.kind+t.to.kind, dollars(x.charge-x.base), float64(t.miles)/10), "DTP*472*D8*"+day(t.date))
	}
	b = append(b, fmt.Sprintf("SE*%d*0001", len(b)+1))
	return isa("HC", "005010X222A1", b)
}

// x835 writes n payments that are in the old ledger, and one that is not.
func (c *company) x835(n int) (string, map[string]bool) {
	var b []string
	told := map[string]bool{}
	st := 0
	one := func(check, payer, date string, claim claim, paid, cut int64) {
		st++
		s := len(b)
		p := c.recs[c.trips[claim.trip].rec].person
		b = append(b, fmt.Sprintf("ST*835*%04d", st), fmt.Sprintf("BPR*I*%s*C*ACH************%s", dollars(paid), day(date)), "TRN*1*"+check+"*1900000009", "N1*PR*"+up(payer), "N1*PE*BAYLINE EMS*XX*9000000015", "LX*1",
			fmt.Sprintf("CLP*%s*1*%s*%s*%s*12*%s", claim.no, dollars(claim.charge), dollars(paid), dollars(claim.charge-paid-cut), claim.icn), fmt.Sprintf("CAS*CO*45*%s", dollars(cut)))
		if r := claim.charge - paid - cut; r != 0 {
			b = append(b, "CAS*PR*2*"+dollars(r))
		}
		b = append(b, fmt.Sprintf("NM1*QC*1*%s*%s****MI*%s", up(p.last), up(p.first), claim.cover.member), "DTM*232*"+day(c.trips[claim.trip].date))
		b = append(b, fmt.Sprintf("SE*%d*%04d", len(b)-s+1, st))
	}
	extra := false
	for i := len(c.claims) - 1; i >= 0 && n > 0; i-- {
		x := c.claims[i]
		if x.copyOf >= 0 || len(x.entries) < 2 || c.entries[x.entries[0]].by != "payer" {
			if !extra && x.copyOf < 0 && len(x.entries) == 0 && x.cover.member != "" {
				extra = true
				one("E99999999", x.cover.name, c.today.AddDate(0, 0, -1).Format("2006-01-02"), x, 12345, 0)
			}
			continue
		}
		n--
		e, a := c.entries[x.entries[0]], c.entries[x.entries[1]]
		one(e.check, e.payer, e.date, x, e.amount, a.amount)
		told[e.no] = true
	}
	return isa("HP", "005010X221A1", b), told
}

func (c *company) nemsis(n int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<EMSDataSet xmlns="http://www.nemsis.org"><Header>`)
	el := func(k, v string) {
		if v != "" {
			b.WriteString("<" + k + ">" + esc(v) + "</" + k + ">")
		}
	}
	for i := max(0, len(c.trips)-n); i < len(c.trips); i++ {
		t := c.trips[i]
		p := c.recs[t.rec].person
		fmt.Fprintf(&b, "\n<PatientCareReport UUID=\"00000000-0000-4000-8000-%012d\"><eRecord>", i)
		el("eRecord.01", "PCR"+t.no)
		b.WriteString("</eRecord><eResponse>")
		el("eResponse.03", t.incident)
		el("eResponse.04", t.no)
		b.WriteString("</eResponse><eTimes>")
		el("eTimes.03", t.date+"T"+t.up+":00-06:00")
		if t.status == "transported" {
			el("eTimes.09", t.date+"T"+t.up+":00-06:00")
			el("eTimes.11", t.date+"T"+t.down+":00-06:00")
		}
		b.WriteString("</eTimes><ePatient>")
		el("ePatient.02", p.last)
		el("ePatient.03", p.first)
		el("ePatient.17", p.birth)
		el("ePatient.25", map[string]string{"F": "9919001", "M": "9919003"}[p.sex])
		b.WriteString("</ePatient><eNarrative>")
		el("eNarrative.01", "Made-up report. "+t.why+".")
		b.WriteString("</eNarrative><eDisposition>")
		el("eDisposition.30", map[string]string{"transported": "4230001", "refused": "4230009", "cancelled": ""}[t.status])
		b.WriteString("</eDisposition></PatientCareReport>")
	}
	b.WriteString("\n</Header></EMSDataSet>\n")
	return b.String()
}
