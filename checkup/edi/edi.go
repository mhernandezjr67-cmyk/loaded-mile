// Package edi reads the two files every billing program can save: the claims it sent
// (837P) and the answers and payments that came back (835), version 5010.
package edi

import (
	"archive/zip"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Line is one line of a claim. Units are thousandths, as miles have tenths.
type Line struct {
	Code   string
	Mods   []string
	Units  int64
	Charge int64
}

// Claim is one claim as it was sent.
type Claim struct {
	File, No, Freq, PayerNo string // CLM01, CLM05-3, REF F8
	Sent                    string // the day of the file
	Order                   int    // 1 when this payer is the first, 2 the second
	Payer, PayerID, Kind    string
	Member                  string
	Others                  []Other // the other insurers on the claim
	Last, First, Birth      string
	Day, Zip                string // of the pickup
	Miles                   int64  // CR1, thousandths; 0 when it is not there
	Charge                  int64
	Lines                   []Line
	NPI                     string
}

// Other is another insurer a claim names.
type Other struct{ Payer, PayerID, Kind, Member string }

// Cut is one reason why a payer did not pay an amount.
type Cut struct {
	Group, Code string
	Cents       int64
}

// Paid is one line of an answer. Allowed is -1 when the payer does not say.
type Paid struct {
	Line
	Paid, Allowed int64
	Cuts          []Cut
	Remarks       []string
}

// Answer is what a payer said about one claim.
type Answer struct {
	File, Check, On, Payer string // On is the day of the payment
	No, Status, PayerNo    string // CLP01, CLP02, CLP07
	Kind, Member           string
	Charge, Paid, Share    int64
	Last, First, Day       string
	Next                   string // the insurer it was passed on to
	Cuts                   []Cut
	Remarks                []string
	Lines                  []Paid
	Torn                   bool // the file was cut off within this answer
}

// Reversal says whether this answer takes an earlier one back.
func (a *Answer) Reversal() bool { return a.Status == "22" }

// Extra is money outside any claim, such as an amount kept back. Below zero it made a
// payment smaller.
type Extra struct {
	File, Check, On, Payer, Reason string
	About                          []string // claim numbers it names, ours or the payer's
	Cents                          int64
}

// Refused is a file that was not used, and why.
type Refused struct {
	File string `json:"file"`
	Why  string `json:"why"`
}

// Files is everything that was read.
type Files struct {
	Claims   []*Claim
	Answers  []*Answer
	Extras   []Extra
	Read     int // files used
	Refused  []Refused
	Repeated int // claims and answers that came twice, in two copies of a file
	Warnings []string

	seen map[string]bool
}

// Most is the largest file that is read, and all of a zip together.
const Most = 1 << 30

// Add reads one file. A zip is opened and everything in it is read.
func (f *Files) Add(name string, b []byte) {
	if bytes.HasPrefix(b, []byte("PK\x03\x04")) {
		f.zip(name, b)
		return
	}
	s := strings.TrimLeft(strings.TrimPrefix(string(b), "\ufeff"), "\r\n\t \x00")
	if strings.TrimSpace(s) == "" {
		f.no(name, "It is empty.")
		return
	}
	if !strings.HasPrefix(s, "ISA") {
		f.no(name, "It is no 837 or 835 file. Those begin with the letters ISA.")
		return
	}
	if len(s) > 105 && strings.ContainsAny(s[:105], "\r\n") { // broken after so many letters, even in its first line
		s = strings.NewReplacer("\r", "", "\n", "").Replace(s)
	}
	n := len(f.Claims) + len(f.Answers) + len(f.Extras) + f.Repeated
	kinds := map[string]bool{}
	for _, part := range split(s) {
		if err := f.one(name, part, kinds); err != nil {
			f.no(name, err.Error())
			return
		}
	}
	switch {
	case len(f.Claims)+len(f.Answers)+len(f.Extras)+f.Repeated > n:
		f.Read++
	case kinds["837"] || kinds["835"]:
		f.no(name, "It holds no claims and no payments.")
	default:
		var k []string
		for x := range kinds {
			k = append(k, x)
		}
		slices.Sort(k)
		f.no(name, "It holds only "+strings.Join(k, ", ")+". This look needs 837 and 835 files.")
	}
}

func (f *Files) no(name, why string) { f.Refused = append(f.Refused, Refused{name, why}) }

func (f *Files) zip(name string, b []byte) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		f.no(name, "The zip file is damaged.")
		return
	}
	left := int64(Most)
	for _, e := range z.File {
		if e.FileInfo().IsDir() || strings.HasPrefix(path.Base(e.Name), ".") || strings.HasPrefix(e.Name, "__MACOSX/") {
			continue
		}
		in := name + " / " + e.Name
		r, err := e.Open()
		if err != nil {
			f.no(in, "It can not be opened. A zip with a password has to be unpacked first.")
			continue
		}
		c, err := io.ReadAll(io.LimitReader(r, left+1))
		r.Close()
		if err != nil {
			f.no(in, "It is damaged.")
			continue
		}
		if left -= int64(len(c)); left < 0 {
			f.no(in, "The zip holds more than 1 GB. Give it in smaller parts.")
			return
		}
		if bytes.HasPrefix(c, []byte("PK\x03\x04")) {
			f.no(in, "A zip inside a zip is not opened.")
			continue
		}
		f.Add(in, c)
	}
}

// split takes apart several transmissions that were put into one file.
func split(s string) []string {
	var out []string
	for {
		if len(s) < 106 {
			return append(out, s)
		}
		end := s[105:106]
		i := -1
		for from := 106; ; {
			j := strings.Index(s[from:], "ISA"+s[3:4])
			if j < 0 {
				break
			}
			// Only after the end of a line, or it is part of a name.
			if t := strings.TrimRight(s[:from+j], "\r\n \t"); strings.HasSuffix(t, end) || end == "\n" || end == "\r" {
				i = from + j
				break
			}
			from += j + 3
		}
		if i < 0 {
			return append(out, s)
		}
		out, s = append(out, s[:i]), s[i:]
	}
}

type seg []string

func (g seg) e(i int) string {
	if i < len(g) {
		return strings.TrimSpace(g[i])
	}
	return ""
}

func (f *Files) one(name, s string, kinds map[string]bool) error {
	if len(s) < 106 {
		return fmt.Errorf("it stops inside its first line")
	}
	el, sub, end := s[3:4], s[104:105], s[105:106]
	if strings.TrimSpace(end) == "" && end != "\n" && end != "\r" {
		return fmt.Errorf("its first line (ISA) does not have the standard length")
	}
	if end != "\n" && end != "\r" {
		s = strings.NewReplacer("\r", "", "\n", "").Replace(s) // some programs break the lines at 80 letters
	}
	var gs []seg
	for _, g := range strings.Split(s, end) {
		if g = strings.Trim(g, "\r\n \t"); g != "" {
			gs = append(gs, strings.Split(g, el))
		}
	}
	mark, sent := "", ""
	for i := 0; i < len(gs); i++ {
		switch g := gs[i]; g[0] {
		case "ISA":
			mark = g.e(6) + "/" + g.e(13)
		case "GS":
			sent = Day(g.e(4))
			mark += "/" + g.e(6)
		case "ST":
			j := i + 1
			for j < len(gs) && gs[j][0] != "SE" && gs[j][0] != "ST" {
				j++
			}
			torn := j == len(gs) || gs[j][0] != "SE"
			if torn {
				f.Warnings = append(f.Warnings, name+": it is cut off. What came before the cut was read.")
			}
			kinds[g.e(1)] = true
			switch g.e(1) {
			case "837":
				if v := g.e(3); v != "" && !strings.Contains(v, "X222") {
					return fmt.Errorf("it is an 837 for hospitals or dentists. Ambulance claims to those payers are not read here")
				}
				f.claims(name, mark+"/"+g.e(2), sent, sub, gs[i+1:j])
			case "835":
				f.answers(name, sub, gs[i+1:j], torn)
			}
			i = j - 1
		}
	}
	return nil
}

// twice says whether this very claim or answer was read before, from another copy.
func (f *Files) twice(key string) bool {
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	if f.seen[key] {
		f.Repeated++
		return true
	}
	f.seen[key] = true
	return false
}

func (f *Files) claims(name, mark, sent, sub string, gs []seg) {
	var npi, where, who string
	var base Claim // what the subscriber and the patient say, before the claim
	var c *Claim
	first, holder := false, Claim{}
	end := func() {
		if c == nil {
			return
		}
		if !f.twice("c/" + mark + "/" + c.No + "/" + strconv.Itoa(len(c.Lines)) + "/" + c.Day + "/" + strconv.FormatInt(c.Charge, 10)) {
			f.Claims = append(f.Claims, c)
		}
		c, where = nil, "patient"
	}
	name3 := func(to *Claim, g seg) { to.Last, to.First = g.e(3), g.e(4) }
	for _, g := range gs {
		switch g[0] {
		case "HL":
			end()
			switch g.e(3) {
			case "20":
				where, npi = "billing", ""
			case "22":
				where, base, holder = "holder", Claim{}, Claim{}
			case "23":
				where = "patient"
				base.Last, base.First, base.Birth = "", "", ""
			}
		case "SBR":
			if c != nil {
				where = "other"
				c.Others = append(c.Others, Other{Kind: filing(g.e(9))})
			} else {
				base.Order, base.Kind = map[string]int{"P": 1, "S": 2, "T": 3}[g.e(1)], filing(g.e(9))
			}
		case "NM1":
			switch who = g.e(1); {
			case who == "85" && where == "billing":
				npi = g.e(9)
			case who == "IL" && where == "holder":
				name3(&base, g)
				base.Member = g.e(9)
				holder = base
			case who == "QC" && c == nil:
				name3(&base, g)
			case who == "PR" && c == nil:
				base.Payer, base.PayerID = g.e(3), g.e(9)
			case where == "other" && c != nil && len(c.Others) > 0:
				o := &c.Others[len(c.Others)-1]
				if who == "PR" {
					o.Payer, o.PayerID = g.e(3), g.e(9)
				} else if who == "IL" {
					o.Member = g.e(9)
				}
			}
		case "N4":
			if who == "PW" && c != nil {
				c.Zip = g.e(3)
			}
		case "DMG":
			if c == nil {
				base.Birth = Day(g.e(2))
			}
		case "CLM":
			end()
			x := base
			if x.Last == "" {
				x.Last, x.First, x.Birth = holder.Last, holder.First, holder.Birth
			}
			x.File, x.No, x.Charge, x.Sent, x.NPI = name, g.e(1), Cents(g.e(2)), sent, npi
			if p := strings.Split(g.e(5), sub); len(p) > 2 {
				x.Freq = p[2]
			}
			c, where, first = &x, "claim", true
		case "REF":
			if c != nil && len(c.Lines) == 0 && g.e(1) == "F8" && where == "claim" {
				c.PayerNo = g.e(2)
			}
		case "CR1":
			if c != nil && c.Miles == 0 && g.e(5) == "DH" {
				c.Miles = Thousandths(g.e(6))
			}
		case "SV1":
			if c != nil {
				where = "claim"
				p := strings.Split(g.e(1), sub)
				l := Line{Charge: Cents(g.e(2)), Units: Thousandths(g.e(4))}
				if len(p) > 1 {
					l.Code = strings.ToUpper(p[1])
				}
				if len(p) > 2 {
					l.Mods = mods(p[2:min(len(p), 6)])
				}
				c.Lines = append(c.Lines, l)
			}
		case "DTP":
			if c != nil && g.e(1) == "472" && first {
				c.Day, first = Day(g.e(3)), false
			}
		}
	}
	end()
}

func mods(p []string) []string {
	var out []string
	for _, m := range p {
		if m = strings.ToUpper(strings.TrimSpace(m)); m != "" {
			out = append(out, m)
		}
	}
	return out
}

func cuts(g seg) []Cut {
	var out []Cut
	for i := 2; i+1 < len(g); i += 3 {
		if g.e(i) != "" {
			out = append(out, Cut{g.e(1), strings.TrimLeft(g.e(i), "0"), Cents(g.e(i + 1))})
		}
	}
	return out
}

func (f *Files) answers(name, sub string, gs []seg, torn bool) {
	var check, on, payer string
	var a *Answer
	var raw strings.Builder
	count := map[string]int{}
	end := func() {
		if a == nil {
			return
		}
		if a.Day == "" { // some payers give the day only for the lines, others only for the claim
			a.Day = on
		}
		k := "a/" + payer + "/" + check + "/" + raw.String()
		count[k]++ // the same answer twice within one payment is two answers
		if !f.twice(k + "/" + strconv.Itoa(count[k])) {
			f.Answers = append(f.Answers, a)
		}
		a = nil
	}
	var total, sum int64
	dated := false
	for _, g := range gs {
		if a != nil && g[0] != "CLP" && g[0] != "PLB" && g[0] != "LX" {
			raw.WriteString(strings.Join(g, "*"))
		}
		switch g[0] {
		case "BPR":
			total, on = Cents(g.e(2)), Day(g.e(16))
			if g.e(3) == "D" {
				total = -total
			}
		case "TRN":
			check = g.e(2)
		case "N1":
			if g.e(1) == "PR" {
				payer = g.e(2)
			}
		case "DTM":
			switch g.e(1) {
			case "405":
				on = cmp.Or(on, Day(g.e(2)))
			case "232", "472", "150":
				if a != nil && !dated {
					a.Day, dated = Day(g.e(2)), true
				}
			}
		case "LX":
			end()
		case "CLP":
			end()
			raw.Reset()
			raw.WriteString(strings.Join(g, "*"))
			dated = false
			a = &Answer{File: name, Check: check, On: on, Payer: payer, No: g.e(1), Status: g.e(2), Charge: Cents(g.e(3)), Paid: Cents(g.e(4)), Share: Cents(g.e(5)), Kind: filing(g.e(6)), PayerNo: g.e(7)}
			sum += a.Paid
		case "NM1":
			if a == nil {
				continue
			}
			switch g.e(1) {
			case "QC":
				a.Last, a.First, a.Member = g.e(3), g.e(4), cmp.Or(a.Member, g.e(9))
			case "IL":
				a.Member = cmp.Or(g.e(9), a.Member)
			case "TT":
				a.Next = cmp.Or(g.e(3), g.e(9))
			}
		case "MOA":
			if a != nil {
				a.Remarks = append(a.Remarks, mods(g[min(3, len(g)):min(8, len(g))])...)
			}
		case "CAS":
			if a == nil {
				continue
			}
			if n := len(a.Lines); n > 0 {
				a.Lines[n-1].Cuts = append(a.Lines[n-1].Cuts, cuts(g)...)
			} else {
				a.Cuts = append(a.Cuts, cuts(g)...)
			}
		case "SVC":
			if a == nil {
				continue
			}
			p := strings.Split(g.e(1), sub)
			l := Paid{Line: Line{Charge: Cents(g.e(2)), Units: Thousandths(cmp.Or(g.e(5), "1"))}, Paid: Cents(g.e(3)), Allowed: -1}
			if len(p) > 1 {
				l.Code = strings.ToUpper(p[1])
			}
			if len(p) > 2 {
				l.Mods = mods(p[2:min(len(p), 6)])
			}
			a.Lines = append(a.Lines, l)
		case "AMT":
			if a != nil && len(a.Lines) > 0 && g.e(1) == "B6" {
				a.Lines[len(a.Lines)-1].Allowed = Cents(g.e(2))
			}
		case "LQ":
			if a != nil && g.e(1) == "HE" {
				if n := len(a.Lines); n > 0 {
					a.Lines[n-1].Remarks = append(a.Lines[n-1].Remarks, strings.ToUpper(g.e(2)))
				} else {
					a.Remarks = append(a.Remarks, strings.ToUpper(g.e(2)))
				}
			}
		case "PLB":
			end()
			for i := 3; i+1 < len(g); i += 2 {
				if g.e(i) == "" {
					continue
				}
				c := -Cents(g.e(i + 1)) // above zero here makes the payment smaller
				sum += c
				why, about, _ := strings.Cut(g.e(i), sub)
				k := fmt.Sprint("p/", payer, "/", check, "/", strings.Join(g, "*"), "/", i)
				if !f.twice(k) {
					f.Extras = append(f.Extras, Extra{name, check, on, payer, why, strings.Fields(about), c})
				}
			}
		}
	}
	if a != nil {
		a.Torn = torn
	}
	end()
	if sum != total && !torn {
		f.Warnings = append(f.Warnings, fmt.Sprintf("%s: payment %s says %s, and its parts add up to %s.", name, check, Dollars(total), Dollars(sum)))
	}
}

// filing turns the X12 code for a kind of insurance into a word.
func filing(s string) string {
	switch strings.ToUpper(s) {
	case "MB", "MA":
		return "medicare"
	case "16":
		return "medicare_plan"
	case "MC":
		return "medicaid"
	case "WC":
		return "work"
	case "VA":
		return "va"
	case "AM", "LM":
		return "auto"
	case "":
		return ""
	}
	return "commercial"
}

// Day reads YYYYMMDD, or the first day of a range. Anything else gives "".
func Day(s string) string {
	if len(s) < 8 {
		return ""
	}
	t, err := time.Parse("20060102", s[:8])
	if err != nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// Cents reads an X12 amount. What is no amount counts as zero.
func Cents(s string) int64 { return scaled(s, 2) }

// Thousandths reads a count with up to three places.
func Thousandths(s string) int64 { return scaled(s, 3) }

func scaled(s string, places int) int64 {
	neg := strings.HasPrefix(s, "-")
	a, b, _ := strings.Cut(strings.TrimLeft(s, "-+"), ".")
	b = (b + "000")[:places]
	n, err := strconv.ParseInt(cmp.Or(a, "0")+b, 10, 64)
	if err != nil || n > 1e15 {
		return 0
	}
	if neg {
		return -n
	}
	return n
}

// Dollars writes cents as $1,234.56.
func Dollars(c int64) string {
	neg := ""
	if c < 0 {
		neg, c = "-", -c
	}
	s := strconv.FormatInt(c/100, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", neg, s, c%100)
}
