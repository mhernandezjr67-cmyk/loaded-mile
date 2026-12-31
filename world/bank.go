package world

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Move is one line on an agency's bank account. Money out is negative.
type Move struct {
	Day    string // the day the bank books it
	Cents  int64
	Kind   string // payer_ach, payer_check, payer_reversal, or what else moves on an account
	Payer  string
	Trace  string // the payment number, as the payer wrote it
	Shown  bool   // the bank's file carries that number
	Undoes string // for a reversal: the Ref of the deposit it takes back
	Ref    string // the bank's own number for the line
	Check  string
	Name   string // who sent it, as the bank writes it
	Words  string // the rest of the bank's text
}

// FromPayer says whether the billing office has to hear of the line.
func (m Move) FromPayer() bool { return strings.HasPrefix(m.Kind, "payer_") }

// BankStyle is how one bank writes its files. The six cover the three formats
// that banks give their business customers.
type BankStyle struct {
	Name   string
	Format string // bai2, ofx or csv
	Wide   bool   // BAI2: every line is filled up to 80 characters
	Zero   bool   // BAI2: the control sums are left at zero
	XML    bool   // OFX: the newer kind, with closing tags
	Layout string // CSV: columns, split or tagged
}

// BankStyles are the banks of this world.
var BankStyles = []BankStyle{
	{Name: "Pecan Sample Bank", Format: "bai2"},
	{Name: "Mesquite Sample Bank", Format: "bai2", Wide: true, Zero: true},
	{Name: "Bluebonnet Sample Bank", Format: "ofx"},
	{Name: "Live Oak Sample Bank", Format: "ofx", XML: true},
	{Name: "Cypress Sample Bank", Format: "csv", Layout: "split"},
	{Name: "Juniper Sample Bank", Format: "csv", Layout: "columns"},
}

// bankHoliday says whether the Federal Reserve is closed.
func bankHoliday(day string) bool {
	t := asTime(day)
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return true
	}
	fixed := func(m time.Month, d int) bool { // one that falls on a Sunday is kept on Monday; on a Saturday not at all
		x := time.Date(t.Year(), m, d, 0, 0, 0, 0, time.UTC)
		if x.Weekday() == time.Sunday {
			x = x.AddDate(0, 0, 1)
		}
		return x.Equal(t)
	}
	nth := func(m time.Month, wd time.Weekday, n int) bool {
		return t.Month() == m && t.Weekday() == wd && (t.Day()-1)/7+1 == n
	}
	return fixed(1, 1) || nth(1, time.Monday, 3) || nth(2, time.Monday, 3) || t.Month() == 5 && t.Weekday() == time.Monday && t.Day() > 24 ||
		fixed(6, 19) || fixed(7, 4) || nth(9, time.Monday, 1) || nth(10, time.Monday, 2) || fixed(11, 11) || nth(11, time.Thursday, 4) || fixed(12, 25)
}

// BankDay moves a day forward to one on which banks book money.
func BankDay(day string) string {
	for bankHoliday(day) {
		day = AddDays(day, 1)
	}
	return day
}

// Statement is everything that moves on one agency's account over some days.
func (w *World) Statement(a *Agency, from, to string) []Move {
	var out []Move
	serial := 0
	add := func(m Move) string {
		serial++
		m.Day = BankDay(m.Day)
		m.Ref = fmt.Sprintf("%s%07d", compact(m.Day)[2:], serial)
		if m.Day <= to {
			out = append(out, m)
		}
		return m.Ref
	}
	for day := from; day <= to; day = AddDays(day, 1) {
		if bankHoliday(day) {
			continue
		}
		for i, p := range w.Payers {
			d := Roll(w.Seed, "bank", a.AgencyID, p.PayerID, day)
			often := map[string]int{"medicare": 9000, "texas_medicaid": 2000, "medicaid_plan": 4500, "medicare_advantage": 4500, "commercial": 3000}[p.Kind]
			if !d.Chance(max(often, 700)) {
				continue
			}
			for n := 0; n < 1+d.weigh(92, 7, 1); n++ {
				control := d.digits(5)
				trace := pick(d, []string{p.ClearingID[1:] + compact(day)[2:] + control, "EFT" + compact(day)[2:] + control, "C" + compact(day)[2:] + "-" + control, "8" + compact(day)[3:] + control})
				if i%4 != 0 { // most payers number all their payments the same way
					trace = p.ClearingID[1:] + compact(day)[2:] + control
				}
				m := Move{Day: day, Cents: int64(d.Between(1800, 990000)), Kind: "payer_ach", Payer: p.PayerID, Trace: trace, Shown: !d.Chance(250), Name: bankName(p.Name)}
				words := "HCCLAIMPMT " + a.NPI
				if m.Shown {
					words += fmt.Sprintf(" TRN*1*%s*1%s", trace, p.ClearingID[1:]+"0000")
					if d.Chance(3000) {
						words += "*" + d.digits(9)
					}
					words += pick(d, []string{"~", "\\"})
				}
				m.Words = words
				if p.Kind != "medicare" && p.Kind != "texas_medicaid" && d.Chance(1500) { // a paper check through the lockbox
					m.Kind, m.Check, m.Trace = "payer_check", "00"+d.digits(7), ""
					m.Trace, m.Words, m.Name, m.Shown = strings.TrimLeft(m.Check, "0"), "LOCKBOX DEPOSIT "+d.digits(6), "", true
				}
				if d.Chance(120) { // two payments of the same amount on the same day
					add(m)
					if m.Kind == "payer_check" {
						m.Check = fmt.Sprintf("00%07d", number(m.Check)+1)
						m.Trace = strings.TrimLeft(m.Check, "0")
					} else {
						m.Trace += "7"
						m.Words = strings.Replace(m.Words, m.Trace[:len(m.Trace)-1]+"*", m.Trace+"*", 1)
					}
				}
				ref := add(m)
				if m.Kind == "payer_ach" && d.Chance(90) { // the payer's bank takes it back within five banking days
					r := m
					r.Kind, r.Cents, r.Undoes, r.Day = "payer_reversal", -m.Cents, ref, AddDays(day, d.Between(1, 5))
					r.Words = "REVERSAL " + strings.Replace(m.Words, "HCCLAIMPMT ", "HCCLAIMPMT RVSL ", 1)
					add(r)
				}
			}
		}
		// What else an ambulance company's account sees.
		d := Roll(w.Seed, "bank", a.AgencyID, "other", day)
		other := func(chance int, kind, name, words string, lo, hi int) {
			if d.Chance(chance) {
				add(Move{Day: day, Kind: kind, Name: name, Words: words, Cents: int64(d.Between(min(lo, hi), max(lo, hi)))})
			}
		}
		other(7000, "card_payout", "MERCHANT BANKCD", "DEPOSIT "+d.digits(12), 2500, 140000)
		other(1200, "subsidy", "SAMPLE COUNTY AP", "EMS SUBSIDY "+compact(day)[:6], 2500000, 9000000)
		other(6000, "fuel", "FLEET FUEL SAMPLE", "FUEL "+d.digits(8), -240000, -30000)
		other(2500, "supplier", "SAMPLE MEDICAL SUPPLY", "INV "+d.digits(6), -480000, -9000)
		other(400, "tax", "IRS", "USATAXPYMT 941 TAX RETURN PAYMENT", -4000000, -900000)
		other(300, "patient_check_returned", "", "DEPOSITED ITEM RETURNED CHECK "+d.digits(4), -90000, -4000)
		other(300, "fee", "", "RETURNED ITEM FEE", -1200, -1200)
		if asTime(day).Weekday() == time.Friday && asTime(day).YearDay()%14 < 7 {
			other(10000, "payroll", "PAYROLL SAMPLE", "DIRECT DEP BATCH", -9000000, -4000000)
		}
		if AddDays(day, 1)[8:] == "01" {
			other(10000, "interest", "", "INTEREST PAID", 100, 2600)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return out
}

func number(s string) (n int) {
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return
}

// bankName is a company as the bank writes it: 16 letters, capitals.
func bankName(s string) string {
	s = strings.ToUpper(s)
	return strings.TrimSpace(s[:min(16, len(s))])
}

func plain(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}

// Write makes the bank's file for some days. moves are the lines of those days.
func (s BankStyle) Write(account, day string, moves []Move) string {
	switch s.Format {
	case "bai2":
		return s.bai2(account, day, moves)
	case "ofx":
		return s.ofx(account, day, moves)
	}
	return s.csv(day, moves)
}

// typeCode is the BAI2 code for a line.
func (m Move) typeCode() string {
	switch m.Kind {
	case "payer_ach", "card_payout", "subsidy":
		return "165" // preauthorized ACH credit
	case "payer_check":
		return "115" // lockbox deposit
	case "payer_reversal":
		return "455" // preauthorized ACH debit
	case "interest":
		return "354"
	case "patient_check_returned":
		return "555" // deposited item returned
	case "fee":
		return "698"
	}
	return "455"
}

// text is the line in the bank's words.
func (m Move) text() string { return strings.TrimSpace(m.Name + " " + m.Words) }

// bai2 follows the Cash Management Balance Reporting Specifications, version 2:
// one previous-day file, one account, long texts carried on in 88 records.
func (s BankStyle) bai2(account, day string, moves []Move) string {
	yy := compact(day)[2:]
	var lines []string
	line := func(x string) { lines = append(lines, x) }
	line("01,121999999,LOADEDMILE," + yy + ",0410,1," + map[bool]string{true: "80", false: ""}[s.Wide] + ",,2/")
	line("02,LOADEDMILE,121999999,1," + yy + ",,USD,2/")
	start := len(lines)
	var in, out, sum int64
	for _, m := range moves {
		if m.Cents > 0 {
			in += m.Cents
		} else {
			out -= m.Cents
		}
		sum += max(m.Cents, -m.Cents)
	}
	open := int64(48210000)
	closing := open + in - out
	line(fmt.Sprintf("03,%s,USD,010,%s,,,015,%s,,/", account, signed(open), signed(closing)))
	line(fmt.Sprintf("88,100,%d,,,400,%d,,/", in, out))
	sum += open + closing + in + out
	for _, m := range moves {
		c := max(m.Cents, -m.Cents)
		funds := "0" // same-day money
		if m.Kind == "payer_check" {
			funds = fmt.Sprintf("S,0,%d,0", c) // a check: usable tomorrow
		}
		head := fmt.Sprintf("16,%s,%d,%s,%s,%s,", m.typeCode(), c, funds, m.Ref, m.Check)
		text, wide := m.text(), 80
		if !s.Wide {
			wide = 64
		}
		for first := true; first || text != ""; first = false {
			room := wide - len(head)
			cut := min(room, len(text))
			line(head + text[:cut])
			text, head = text[cut:], "88,"
		}
	}
	zero := func(n int64) string {
		if s.Zero {
			return "0"
		}
		return signed(n)
	}
	line(fmt.Sprintf("49,%s,%d/", zero(sum), len(lines)-start+1))
	line(fmt.Sprintf("98,%s,1,%d/", zero(sum), len(lines)))
	line(fmt.Sprintf("99,%s,1,%d/", zero(sum), len(lines)+1))
	var b strings.Builder
	for _, x := range lines {
		if s.Wide {
			x = fmt.Sprintf("%-80s", x)
		}
		b.WriteString(x + "\r\n")
	}
	return b.String()
}

func signed(n int64) string {
	if n < 0 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("+%d", n)
}

var ofxText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// ofx is the download that bookkeeping programs read, version 1 or 2.
func (s BankStyle) ofx(account, day string, moves []Move) string {
	var b strings.Builder
	el := func(tag, v string) {
		b.WriteString("<" + tag + ">" + ofxText.Replace(v))
		if s.XML {
			b.WriteString("</" + tag + ">")
		}
		b.WriteString("\r\n")
	}
	group := func(tags ...string) {
		for _, t := range tags {
			b.WriteString("<" + t + ">\r\n")
		}
	}
	if s.XML {
		b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"no\"?>\r\n<?OFX OFXHEADER=\"200\" VERSION=\"211\" SECURITY=\"NONE\" OLDFILEUID=\"NONE\" NEWFILEUID=\"NONE\"?>\r\n")
	} else {
		b.WriteString("OFXHEADER:100\r\nDATA:OFXSGML\r\nVERSION:102\r\nSECURITY:NONE\r\nENCODING:USASCII\r\nCHARSET:1252\r\nCOMPRESSION:NONE\r\nOLDFILEUID:NONE\r\nNEWFILEUID:NONE\r\n\r\n")
	}
	group("OFX", "SIGNONMSGSRSV1", "SONRS", "STATUS")
	el("CODE", "0")
	el("SEVERITY", "INFO")
	group("/STATUS")
	el("DTSERVER", compact(day)+"051500")
	el("LANGUAGE", "ENG")
	group("/SONRS", "/SIGNONMSGSRSV1", "BANKMSGSRSV1", "STMTTRNRS")
	el("TRNUID", "1")
	group("STATUS")
	el("CODE", "0")
	el("SEVERITY", "INFO")
	group("/STATUS", "STMTRS")
	el("CURDEF", "USD")
	group("BANKACCTFROM")
	el("BANKID", "121999999")
	el("ACCTID", account)
	el("ACCTTYPE", "CHECKING")
	group("/BANKACCTFROM", "BANKTRANLIST")
	first := day
	if len(moves) > 0 {
		first = moves[0].Day
	}
	el("DTSTART", compact(first)+"120000")
	el("DTEND", compact(day)+"120000")
	for _, m := range moves {
		group("STMTTRN")
		el("TRNTYPE", map[bool]string{true: "CREDIT", false: "DEBIT"}[m.Cents > 0])
		el("DTPOSTED", compact(m.Day)+"120000[-6:CST]")
		el("TRNAMT", plain(m.Cents))
		el("FITID", m.Ref)
		if m.Check != "" {
			el("CHECKNUM", m.Check)
		}
		name, memo := m.Name, m.Words
		if name == "" {
			name, memo = memo[:min(32, len(memo))], ""
		}
		el("NAME", name)
		if memo != "" {
			el("MEMO", memo)
		}
		group("/STMTTRN")
	}
	group("/BANKTRANLIST", "LEDGERBAL")
	el("BALAMT", "482100.00")
	el("DTASOF", compact(day)+"120000")
	group("/LEDGERBAL", "/STMTRS", "/STMTTRNRS", "/BANKMSGSRSV1", "/OFX")
	return b.String()
}

// csv is the spreadsheet of a bank's web page.
func (s BankStyle) csv(day string, moves []Move) string {
	var b strings.Builder
	us := func(d string) string { return d[5:7] + "/" + d[8:] + "/" + d[:4] }
	quote := func(x string) string { return `"` + strings.ReplaceAll(x, `"`, `""`) + `"` }
	balance := int64(48210000)
	switch s.Layout {
	case "split":
		b.WriteString("Date,Bank Reference,Check Number,Description,Debit,Credit,Balance\r\n")
	case "columns":
		b.WriteString("Posting Date,Description,Amount,Reference,Check or Slip #,Balance\r\n")
	}
	for _, m := range moves {
		balance += m.Cents
		if s.Layout == "split" {
			in, out := "", ""
			if m.Cents < 0 {
				out = plain(-m.Cents)
			} else {
				in = plain(m.Cents)
			}
			fmt.Fprintf(&b, "%s,%s,%s,%s,%s,%s,%s\r\n", us(m.Day), m.Ref, m.Check, quote(m.text()), out, in, plain(balance))
			continue
		}
		fmt.Fprintf(&b, "%s,%s,%s,%s,%s,%s\r\n", us(m.Day), quote(m.text()), plain(m.Cents), m.Ref, m.Check, plain(balance))
	}
	return b.String()
}
