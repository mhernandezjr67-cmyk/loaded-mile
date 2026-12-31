package main

import (
	"fmt"
	"strings"
	"time"
)

// Party is a payer or an agency as the file names it.
type Party struct{ Name, ID string }

// file835 writes a finished notice the way an electronic payer sends it: an X12
// 835, version 005010X221A1. The check number is the trace number, so the bank's
// line for the check finds it. It is for our own programs only.
func file835(n *Notice, claims map[string]*Claim, payer, agency Party, control int, now time.Time) string {
	var b strings.Builder
	count := 0
	seg := func(f ...string) {
		for len(f) > 1 && f[len(f)-1] == "" {
			f = f[:len(f)-1]
		}
		b.WriteString(strings.Join(f, "*") + "~\n")
		count++
	}
	day := func(s string) string { return strings.ReplaceAll(s, "-", "") }
	id := func(s string) string { return fmt.Sprintf("%-15.15s", plain(s)) }
	ctl := fmt.Sprintf("%09d", control)
	fmt.Fprintf(&b, "ISA*00*          *00*          *ZZ*%s*ZZ*%s*%s*%s*^*00501*%s*0*T*:~\n", id("PAPERNOTICE"), id("LOADEDMILE"), now.Format("060102"), now.Format("1504"), ctl)
	fmt.Fprintf(&b, "GS*HP*PAPERNOTICE*LOADEDMILE*%s*%s*%d*X*005010X221A1~\n", now.Format("20060102"), now.Format("1504"), control)
	seg("ST", "835", "0001")
	how, trace := map[string]string{"check": "CHK", "transfer": "ACH", "no_money": "NON"}[n.Kind], n.Number
	handling := "I"
	if n.Kind == "no_money" {
		handling, trace = "H", n.ID
	}
	seg("BPR", handling, dollars(n.Total), "C", how, "", "", "", "", "", "", "", "", "", "", "", day(n.Date))
	seg("TRN", "1", trace, payer.ID)
	seg("DTM", "405", day(n.Date))
	seg("N1", "PR", plain(payer.Name), "XV", payer.ID)
	seg("N1", "PE", plain(agency.Name), "XX", agency.ID)
	if len(n.Entries) > 0 {
		seg("LX", "1")
	}
	for i := range n.Entries {
		e := &n.Entries[i]
		c := claims[e.ClaimID]
		sign := int64(1)
		status := fmt.Sprint(min(max(c.Order, 1), 3))
		if e.Back {
			sign, status = -1, "22"
		}
		var paid, owes int64
		for _, l := range e.Lines {
			paid += l.Paid
			for _, w := range l.Why {
				if g, _, _ := w.code(); g == "PR" {
					owes += w.Cents
				}
			}
		}
		if paid == 0 && owes == 0 && !e.Back {
			status = "4"
		}
		patient := ""
		if !e.Back { // a claim taken back has no patient's share
			patient = dollars(owes)
		}
		seg("CLP", e.ClaimID, status, dollars(sign*c.Cents), dollars(sign*paid), patient, "", plain(e.PayerClaim))
		last, first, _ := strings.Cut(c.Patient, ", ")
		seg("NM1", "QC", "1", plain(last), plain(first), "", "", "", "MI", plain(c.Member))
		for j, l := range e.Lines {
			x := c.Lines[j]
			seg("SVC", strings.Join(append([]string{"HC", x.Code}, x.Mods...), ":"), dollars(sign*x.Cents), dollars(sign*l.Paid), "", units(sign*x.Tenths))
			seg("DTM", "472", day(x.Day))
			for _, w := range l.Why {
				g, r, _ := w.code()
				seg("CAS", g, r, dollars(sign*w.Cents))
			}
			seg("REF", "6R", l.LineID)
		}
	}
	for _, o := range n.Others {
		code, cents := "WO", o.Cents // money kept back lowers the payment, so it is above zero here
		switch o.Kind {
		case "interest":
			code, cents = "L6", -o.Cents
		case "given_back":
			cents = -o.Cents
		}
		if o.ClaimID != "" {
			code += ":" + o.ClaimID
		}
		seg("PLB", agency.ID, n.Date[:4]+"1231", code, dollars(cents))
	}
	seg("SE", fmt.Sprint(count+1), "0001")
	fmt.Fprintf(&b, "GE*1*%d~\nIEA*1*%s~\n", control, ctl)
	return b.String()
}

func dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprintf("%d.%02d", c/100, c%100)
	s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
	if s == "0" {
		sign = ""
	}
	return sign + s
}

func units(tenths int64) string {
	if tenths%10 == 0 {
		return fmt.Sprint(tenths / 10)
	}
	sign := ""
	if tenths < 0 {
		sign, tenths = "-", -tenths
	}
	return fmt.Sprintf("%s%d.%d", sign, tenths/10, tenths%10)
}

// plain keeps what every X12 reader takes: capitals, digits and a few marks.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune(" -.,'/&()", r):
			return r
		}
		return ' '
	}, strings.ToUpper(s))
	return strings.Join(strings.Fields(s), " ")
}
