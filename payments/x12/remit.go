package x12

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Adj is one adjustment: who is responsible, why, and how much.
type Adj struct {
	Group  string `json:"group"`
	Reason string `json:"reason"`
	Amount Cents  `json:"amount_cents"`
}

// Tag is the way billers say it, such as CO-45.
func (a Adj) Tag() string { return a.Group + "-" + a.Reason }

// Line is one service line of a claim payment.
type Line struct {
	Code         string
	Mods         []string
	OrigCode     string // the code we billed, when the payer changed it
	OrigMods     []string
	Charge, Paid Cents
	Units        int64 // thousandths
	Date         string
	LineID       string // our own line number, sent back by the payer
	Allowed      *Cents
	Adjs         []Adj
	Remarks      []string
	Problems     []string
}

// Claim is one CLP loop.
type Claim struct {
	ClaimNo         string // the number we put on the claim
	Status          string // CLP02
	Charge, Paid    Cents
	PatientShare    Cents
	PayerClaimNo    string
	Last, First     string
	MemberID        string
	CorrectedMember string
	Forwarded       string // the next payer the file was passed on to
	Date            string
	Adjs            []Adj
	Remarks         []string
	Lines           []Line
	Problems        []string
}

// ProviderAdj is money moved at the level of the whole payment. A positive
// amount lowers the payment.
type ProviderAdj struct {
	Code   string
	Ref    string
	Amount Cents
}

// Remit is one payment: a single ST to SE transaction.
type Remit struct {
	Control       string
	Test          bool
	Amount        Cents
	Debit         bool
	Method        string
	Date          string
	Trace         string
	PayerName     string
	PayerIDs      []string
	PayeeName     string
	PayeeIDs      []string
	Claims        []Claim
	ProviderAdjs  []ProviderAdj
	Problems      []string
	Complete      bool // read cleanly from ST to SE
	AmountMissing bool
}

// File is everything found in one payment file.
type File struct {
	Remits   []Remit
	Problems []string
	Err      error // set only when nothing could be read
}

// Parse reads a file. It does not panic on any input.
func Parse(raw []byte) File {
	ics, notes, err := split(raw)
	f := File{Problems: notes, Err: err}
	for _, ic := range ics {
		f.read(ic)
	}
	if f.Err == nil && len(f.Remits) == 0 {
		f.Err = fmt.Errorf("no payment found in the file")
		if len(f.Problems) > 0 {
			f.Err = fmt.Errorf("no payment found in the file: %s", f.Problems[0])
		}
	}
	return f
}

func (f *File) read(ic interchange) {
	say := func(format string, a ...any) { f.Problems = append(f.Problems, fmt.Sprintf(format, a...)) }
	if ic.cut {
		say("the file stops in the middle")
	}
	test, sets, groups, isa := false, 0, 0, ""
	var body []Segment
	inside := false
	flush := func(closed bool) {
		if inside {
			r := readRemit(body, closed, ic.cut)
			r.Test = test
			f.Remits = append(f.Remits, r)
		}
		inside, body = false, nil
	}
	for _, s := range ic.segs {
		switch s.El[0] {
		case "ISA":
			test, isa = s.Get(15) == "T", s.Get(13)
		case "GS":
			groups++
			if v := s.Get(1); v != "HP" {
				say("group type is %q, not a payment (HP)", v)
			}
		case "ST":
			flush(false)
			sets++
			if s.Get(1) != "835" {
				say("transaction %s is a %q, not an 835 payment", s.Get(2), s.Get(1))
				continue
			}
			inside, body = true, []Segment{s}
		case "SE":
			if inside {
				body = append(body, s)
				flush(true)
			}
		case "GE":
			flush(false)
			if n, err := strconv.Atoi(s.Get(1)); err != nil || n != sets {
				say("the group says it holds %s transactions, but %d were found", s.Get(1), sets)
			}
			sets = 0
		case "IEA":
			flush(false)
			if n, err := strconv.Atoi(s.Get(1)); err != nil || n != groups {
				say("the file says it holds %s groups, but %d were found", s.Get(1), groups)
			}
			if s.Get(2) != isa {
				say("the closing control number %s does not match the opening one %s", s.Get(2), isa)
			}
		default:
			if inside {
				body = append(body, s)
			}
		}
	}
	flush(false)
}

// where the reader is inside a transaction
const (
	inHeader = iota
	inClaim
	inLine
	inTrailer
)

func readRemit(segs []Segment, closed, cut bool) Remit {
	r := Remit{Control: segs[0].Get(2), Complete: closed, AmountMissing: true}
	say := func(format string, a ...any) { r.Problems = append(r.Problems, fmt.Sprintf(format, a...)) }
	at, party := inHeader, ""
	var c *Claim
	var l *Line
	// money reads an amount and files the complaint with the smallest part it touches
	money := func(s Segment, i int, what string) Cents {
		v, err := ParseMoney(s.Get(i))
		if err == nil {
			return v
		}
		msg := fmt.Sprintf("%s: %v", what, err)
		switch at {
		case inLine:
			l.Problems = append(l.Problems, msg)
		case inClaim:
			c.Problems = append(c.Problems, msg)
		default:
			r.Problems = append(r.Problems, msg)
			r.Complete = false
		}
		return 0
	}
	for _, s := range segs {
		switch s.El[0] {
		case "BPR":
			r.AmountMissing = s.Get(2) == ""
			if !r.AmountMissing {
				r.Amount = money(s, 2, "payment amount")
			}
			r.Debit, r.Method = s.Get(3) == "D", s.Get(4)
			if d, err := ParseDate(s.Get(16)); err == nil {
				r.Date = d
			} else {
				say("payment date: %v", err)
			}
		case "TRN":
			if r.Trace == "" {
				r.Trace = s.Get(2)
				r.PayerIDs = add(r.PayerIDs, strings.TrimPrefix(s.Get(3), "1"), s.Get(3))
			}
		case "N1":
			party = s.Get(1)
			if at != inHeader {
				continue
			}
			switch party {
			case "PR":
				r.PayerName, r.PayerIDs = s.Get(2), add(r.PayerIDs, s.Get(4))
			case "PE":
				r.PayeeName, r.PayeeIDs = s.Get(2), add(r.PayeeIDs, s.Get(4))
			}
		case "REF":
			switch q, v := s.Get(1), s.Get(2); {
			case at == inHeader && party == "PR":
				r.PayerIDs = add(r.PayerIDs, v)
			case at == inHeader && party == "PE":
				r.PayeeIDs = add(r.PayeeIDs, v)
			case at == inLine && q == "6R":
				l.LineID = v
			}
		case "CLP":
			r.Claims = append(r.Claims, Claim{ClaimNo: s.Get(1), Status: s.Get(2), PayerClaimNo: s.Get(7)})
			c, l, at = &r.Claims[len(r.Claims)-1], nil, inClaim
			c.Charge = money(s, 3, "claim charge")
			c.Paid = money(s, 4, "claim payment")
			if s.Get(5) != "" {
				c.PatientShare = money(s, 5, "patient share")
			}
		case "SVC":
			if c == nil || at == inTrailer {
				say("a service line appears outside any claim")
				continue
			}
			c.Lines = append(c.Lines, Line{})
			l, at = &c.Lines[len(c.Lines)-1], inLine
			l.Code, l.Mods = procedure(s.Parts(1))
			l.OrigCode, l.OrigMods = procedure(s.Parts(6))
			l.Charge = money(s, 2, "line charge")
			l.Paid = money(s, 3, "line payment")
			l.Units = 1000
			if q := s.Get(5); q != "" {
				n, err := ParseThousandths(q)
				if err != nil {
					l.Problems = append(l.Problems, fmt.Sprintf("units: %v", err))
				}
				l.Units = n
			}
		case "CAS":
			if at != inClaim && at != inLine {
				say("an adjustment appears outside any claim")
				continue
			}
			var got []Adj
			for i := 2; i+1 < len(s.El) && i < 20; i += 3 {
				if s.Get(i) == "" {
					continue
				}
				got = append(got, Adj{s.Get(1), strings.TrimLeft(strings.ToUpper(s.Get(i)), "0"), money(s, i+1, "adjustment "+s.Get(i))})
			}
			if len(got) == 0 {
				money(Segment{}, 0, "adjustment")
			}
			if at == inLine {
				l.Adjs = append(l.Adjs, got...)
			} else {
				c.Adjs = append(c.Adjs, got...)
			}
		case "NM1":
			if at != inClaim {
				continue
			}
			switch s.Get(1) {
			case "QC":
				c.Last, c.First, c.MemberID = s.Get(3), s.Get(4), s.Get(9)
			case "74":
				c.CorrectedMember = s.Get(9)
			case "TT":
				c.Forwarded = s.Get(3)
			}
		case "MOA", "MIA":
			if at != inClaim {
				continue
			}
			first := 3
			if s.El[0] == "MIA" {
				first = 5
			}
			for i := first; i < len(s.El); i++ {
				if isRemark(s.Get(i)) {
					c.Remarks = add(c.Remarks, s.Get(i))
				}
			}
		case "DTM":
			d, err := ParseDate(s.Get(2))
			switch q := s.Get(1); {
			case at == inClaim && (q == "232" || q == "472"):
				if err != nil {
					c.Problems = append(c.Problems, "service date: "+err.Error())
				}
				c.Date = d
			case at == inLine && (q == "472" || q == "150"):
				if err != nil {
					l.Problems = append(l.Problems, "service date: "+err.Error())
				}
				l.Date = d
			}
		case "AMT":
			if at == inLine && s.Get(1) == "B6" {
				v := money(s, 2, "allowed amount")
				l.Allowed = &v
			}
		case "LQ":
			if at == inLine && s.Get(2) != "" {
				l.Remarks = add(l.Remarks, s.Get(2))
			}
		case "PLB":
			at = inTrailer
			for i := 3; i+1 < len(s.El) && i < 15; i += 2 {
				p := s.Parts(i)
				if len(p) == 0 {
					continue
				}
				a := ProviderAdj{Code: strings.ToUpper(p[0]), Amount: money(s, i+1, "provider adjustment")}
				if len(p) > 1 {
					a.Ref = p[1]
				}
				r.ProviderAdjs = append(r.ProviderAdjs, a)
			}
		case "SE":
			if n, err := strconv.Atoi(s.Get(1)); err != nil || n != len(segs) {
				say("the payment says it has %s segments, but %d were found", s.Get(1), len(segs))
				r.Complete = false
			}
			if s.Get(2) != r.Control {
				say("the closing number %s does not match the opening one %s", s.Get(2), r.Control)
			}
		}
	}
	if !closed {
		say("the payment has no ending")
		// Whatever came last may be missing its tail, so nobody should trust it.
		if c != nil && cut && at != inTrailer {
			c.Problems = append(c.Problems, "the file stops in the middle of this claim")
		}
	}
	if r.AmountMissing {
		say("the payment has no total")
		r.Complete = false
	}
	if r.Trace == "" {
		say("the payment has no trace number")
	}
	return r
}

func procedure(p []string) (string, []string) {
	if len(p) < 2 {
		return "", nil
	}
	var mods []string
	for i := 2; i < len(p) && i < 6; i++ {
		if p[i] != "" {
			mods = append(mods, strings.ToUpper(p[i]))
		}
	}
	return strings.ToUpper(p[1]), mods
}

// isRemark tells a remark code (N115, MA04) from the amounts that share the segment.
func isRemark(s string) bool {
	return len(s) >= 2 && (s[0] == 'M' || s[0] == 'N') && s[len(s)-1] >= '0' && s[len(s)-1] <= '9'
}

func add(list []string, vs ...string) []string {
	for _, v := range vs {
		if v != "" && !slices.Contains(list, v) {
			list = append(list, v)
		}
	}
	return list
}
