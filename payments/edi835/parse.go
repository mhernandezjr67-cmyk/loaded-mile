// Package edi835 reads X12 005010X221A1 (835) payment files. It keeps going past
// damage: a bad element spoils only the line, claim or payment it belongs to.
package edi835

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

type Adj struct {
	Group, Reason string
	Cents         int64
}

type Line struct {
	Code, OrigCode string // paid code, and the billed code when the payer changed it
	Mods, OrigMods []string
	Charge, Paid   int64
	ControlNo      string // REF*6R, our line_id
	Date           string
	Adjs           []Adj
	Remarks        []string
	Problems       []string
}

type Claim struct {
	ID, Status, PayerControl string
	Charge, Paid             int64
	Last, First, MemberID    string
	PassedTo, PassedToID     string // the insurer this payer passed the claim on to by itself
	Before, BeforeID         string // the insurer this payer says should have been billed before it
	Date                     string
	Adjs                     []Adj // claim level
	Remarks                  []string
	Lines                    []*Line
	Problems                 []string
	PaidReadable             bool
}

type ProviderAdj struct {
	Code, Ref string
	Cents     int64 // as sent: positive lowers the payment
}

type Transaction struct {
	Control, Method, Date, Trace string
	Payment                      int64
	PayerName                    string
	PayerIDs, PayeeIDs           []string
	Claims                       []*Claim
	PLB                          []ProviderAdj
	Problems                     []string
	Fatal                        string // the payment cannot be identified, so nothing in it may post
}

type File struct {
	Transactions []*Transaction
	Problems     []string
	Fatal        string
}

const maxCents = 100_000_000_000 // one billion dollars; anything larger is damage

// Money reads a decimal dollar amount into cents without floating point.
func Money(s string) (int64, error) {
	t, neg := strings.TrimSpace(s), false
	if strings.HasPrefix(t, "-") {
		neg, t = true, t[1:]
	}
	whole, frac, _ := strings.Cut(t, ".")
	if whole == "" && frac == "" {
		return 0, fmt.Errorf("amount %q is not a number", s)
	}
	for len(frac) > 2 && frac[len(frac)-1] == '0' {
		frac = frac[:len(frac)-1]
	}
	if len(frac) > 2 || len(whole) > 15 {
		return 0, fmt.Errorf("amount %q is not whole cents or is too large", s)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	var n int64
	for _, c := range whole + frac {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("amount %q is not a number", s)
		}
		n = n*10 + int64(c-'0')
	}
	if n > maxCents {
		return 0, fmt.Errorf("amount %q is too large", s)
	}
	if neg {
		n = -n
	}
	return n, nil
}

func date(s string) (string, error) {
	d, err := time.Parse("20060102", s)
	if err != nil {
		return "", fmt.Errorf("date %q is not valid", s)
	}
	return d.Format("2006-01-02"), nil
}

type segment []string

func (s segment) at(i int) string {
	if i < len(s) {
		return strings.TrimSpace(s[i])
	}
	return ""
}

// split finds the separators in the ISA envelope and cuts the file into segments.
func split(raw string) (segs []segment, comp string, unended bool, err error) {
	raw = strings.TrimLeft(strings.TrimPrefix(raw, "\ufeff"), " \r\n\t")
	if raw == "" {
		return nil, "", false, errors.New("the file is empty")
	}
	if !strings.HasPrefix(raw, "ISA") || len(raw) < 60 {
		return nil, "", false, errors.New("the file does not start with an ISA envelope")
	}
	elem, pos := raw[3], 3
	if elem >= '0' && elem <= '9' || elem >= 'A' && elem <= 'Z' || elem >= 'a' && elem <= 'z' || elem == ' ' {
		return nil, "", false, errors.New("the ISA envelope does not name usable separators")
	}
	for n := 1; n < 16; n++ {
		i := strings.IndexByte(raw[pos+1:], elem)
		if i < 0 {
			return nil, "", false, errors.New("the ISA envelope is cut short")
		}
		pos += i + 1
	}
	if pos+2 >= len(raw) || pos > 200 {
		return nil, "", false, errors.New("the ISA envelope is damaged")
	}
	comp = raw[pos+1 : pos+2]
	term := raw[pos+2]
	plain := func(c byte) bool {
		return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == ' ' || c == elem
	}
	if plain(term) || plain(comp[0]) || comp[0] == term {
		return nil, "", false, errors.New("the ISA envelope does not name usable separators")
	}
	parts := strings.Split(raw, string([]byte{term}))
	for i, p := range parts {
		p = strings.Trim(p, "\r\n\t ")
		if p == "" {
			continue
		}
		if i == len(parts)-1 {
			unended = true // text after the last terminator: a segment that was cut off
			continue
		}
		segs = append(segs, strings.Split(p, string([]byte{elem})))
	}
	return segs, comp, unended, nil
}

// Parse never panics and never guesses at an amount.
func Parse(raw string) *File {
	f := &File{}
	segs, comp, unended, err := split(raw)
	if err != nil {
		f.Fatal = err.Error()
		return f
	}
	var (
		t       *Transaction
		c       *Claim
		l       *Line
		party   string
		count   int
		sawBPR  bool
		ended   bool
		version string
	)
	fatal := func(why string) {
		if t.Fatal == "" {
			t.Fatal = why
		}
	}
	bad := func(format string, a ...any) {
		m := fmt.Sprintf(format, a...)
		switch {
		case l != nil:
			l.Problems = append(l.Problems, m)
		case c != nil:
			c.Problems = append(c.Problems, m)
		default:
			t.Problems = append(t.Problems, m)
		}
	}
	money := func(s segment, i int) int64 {
		n, err := Money(s.at(i))
		if err != nil {
			bad("%s%02d: %v", s[0], i, err)
		}
		return n
	}
	finish := func(closed bool) {
		if t == nil {
			return
		}
		if !closed {
			t.Problems = append(t.Problems, "the payment is cut off before its end (no SE)")
		}
		if !sawBPR {
			fatal("the payment has no BPR segment, so its amount is unknown")
		} else if t.Trace == "" {
			fatal("the payment has no TRN trace number, so it cannot be tied to a deposit")
		}
		t, c, l = nil, nil, nil
	}
	product := func(v string) (code string, mods []string) {
		p := strings.Split(v, comp)
		if len(p) < 2 || p[0] != "HC" || p[1] == "" {
			return "", nil
		}
		for i := 2; i < len(p) && i < 6; i++ {
			if p[i] != "" {
				mods = append(mods, p[i])
			}
		}
		return p[1], mods
	}
	for _, s := range segs {
		count++
		switch s[0] {
		case "GS":
			version = s.at(8)
			if s.at(1) != "HP" {
				f.Problems = append(f.Problems, fmt.Sprintf("GS01 is %q, not HP, so this is not a payment file", s.at(1)))
			}
			continue
		case "ST":
			finish(false)
			t, count, sawBPR, party = &Transaction{Control: s.at(2)}, 1, false, ""
			f.Transactions = append(f.Transactions, t)
			if s.at(1) != "835" {
				fatal(fmt.Sprintf("the transaction is type %q, not 835", s.at(1)))
			} else if version != "" && !strings.HasPrefix(version, "005010X221") {
				fatal(fmt.Sprintf("version %q is not supported; 005010X221 is", version))
			}
			continue
		case "IEA":
			ended = true
			continue
		case "ISA", "GE", "TA1":
			continue
		}
		if t == nil {
			f.Problems = append(f.Problems, fmt.Sprintf("segment %s sits outside any payment", s[0]))
			continue
		}
		switch s[0] {
		case "SE":
			c, l = nil, nil
			if s.at(1) != fmt.Sprint(count) {
				bad("SE says %s segments and the payment has %d, so part of it may be missing", s.at(1), count)
			}
			finish(true)
		case "BPR":
			if sawBPR {
				fatal("the payment has two BPR segments")
				break
			}
			sawBPR = true
			n, err := Money(s.at(2))
			if err != nil || n < 0 || s.at(3) == "D" {
				fatal("the payment amount in BPR02 is unreadable or is not a credit")
			}
			t.Payment, t.Method = n, s.at(4)
			t.PayerIDs = add(t.PayerIDs, s.at(10))
			if d, err := date(s.at(16)); err != nil {
				bad("BPR16: %v", err)
			} else {
				t.Date = d
			}
		case "TRN":
			t.Trace = s.at(2)
			t.PayerIDs = add(t.PayerIDs, s.at(3))
		case "N1":
			party = s.at(1)
			if party == "PR" {
				t.PayerName = s.at(2)
				t.PayerIDs = add(t.PayerIDs, s.at(4))
			} else if party == "PE" {
				t.PayeeIDs = add(t.PayeeIDs, s.at(4))
			}
		case "REF":
			switch {
			case l != nil && s.at(1) == "6R":
				l.ControlNo = s.at(2)
			case c == nil && party == "PR" && s.at(1) == "2U":
				t.PayerIDs = add(t.PayerIDs, s.at(2))
			case c == nil && party == "PE":
				t.PayeeIDs = add(t.PayeeIDs, s.at(2))
			}
		case "CLP":
			c, l = &Claim{ID: s.at(1), Status: s.at(2), PayerControl: s.at(7)}, nil
			t.Claims = append(t.Claims, c)
			if c.ID == "" || c.Status == "" {
				bad("CLP is missing its claim number or status")
			}
			c.Charge = money(s, 3)
			before := len(c.Problems)
			c.Paid = money(s, 4)
			c.PaidReadable = len(c.Problems) == before
		case "CAS":
			if c == nil {
				bad("CAS sits outside any claim")
				break
			}
			switch s.at(1) {
			case "CO", "PR", "OA", "PI":
			default:
				bad("CAS01 %q is not a known group", s.at(1))
			}
			if len(s) < 4 {
				bad("CAS is cut short")
			}
			for i := 2; i < len(s) && i < 20; i += 3 {
				if s.at(i) == "" && s.at(i+1) == "" {
					continue
				}
				if s.at(i) == "" {
					bad("CAS%02d has an amount and no reason", i)
				}
				a := Adj{s.at(1), s.at(i), money(s, i+1)}
				if l != nil {
					l.Adjs = append(l.Adjs, a)
				} else {
					c.Adjs = append(c.Adjs, a)
				}
			}
		case "NM1":
			if c != nil && s.at(1) == "TT" {
				c.PassedTo, c.PassedToID = s.at(3), s.at(9)
			} else if c != nil && s.at(1) == "PR" {
				c.Before, c.BeforeID = s.at(3), s.at(9)
			} else if c != nil && s.at(1) == "QC" {
				c.Last, c.First = s.at(3), s.at(4)
				if s.at(9) != "" {
					c.MemberID = s.at(9)
				}
			} else if c != nil && s.at(1) == "IL" && c.MemberID == "" {
				c.MemberID = s.at(9)
			}
		case "MOA", "MIA":
			if c != nil {
				from := 3
				if s[0] == "MIA" {
					from = 5
				}
				for i := from; i < len(s); i++ {
					if v := s.at(i); len(v) >= 2 && (v[0] == 'M' || v[0] == 'N') {
						c.Remarks = append(c.Remarks, v)
					}
				}
			}
		case "SVC":
			if c == nil {
				bad("SVC sits outside any claim")
				break
			}
			l = &Line{}
			c.Lines = append(c.Lines, l)
			l.Code, l.Mods = product(s.at(1))
			if l.Code == "" {
				bad("SVC01 %q does not name a procedure", s.at(1))
			}
			if s.at(6) != "" {
				l.OrigCode, l.OrigMods = product(s.at(6))
			}
			l.Charge, l.Paid = money(s, 2), money(s, 3)
		case "DTM":
			if c == nil || s.at(1) != "472" && s.at(1) != "150" && s.at(1) != "232" {
				break
			}
			d, err := date(s.at(2))
			if err != nil {
				bad("DTM: %v", err)
			} else if l != nil {
				l.Date = d
			} else {
				c.Date = d
			}
		case "LQ":
			if l != nil && s.at(1) == "HE" {
				l.Remarks = append(l.Remarks, s.at(2))
			}
		case "PLB":
			c, l = nil, nil
			if len(s) < 5 {
				bad("PLB is cut short")
			}
			for i := 3; i+1 < len(s) && i < 15; i += 2 {
				if s.at(i) == "" && s.at(i+1) == "" {
					continue
				}
				code, ref, _ := strings.Cut(s.at(i), comp)
				if n, err := Money(s.at(i + 1)); err != nil || code == "" {
					bad("PLB%02d is unreadable", i+1)
				} else {
					t.PLB = append(t.PLB, ProviderAdj{code, ref, n})
				}
			}
		case "CUR", "RDM", "N3", "N4", "PER", "LX", "TS3", "TS2", "AMT", "QTY":
			// Valid segments this engine does not need.
		default:
			// A damaged tag may be a lost CLP or SVC. What follows must not attach to the claim before it.
			t.Problems = append(t.Problems, fmt.Sprintf("unknown segment %.12q", s[0]))
			if c != nil {
				c, l = &Claim{Problems: []string{"follows a damaged segment"}}, nil
				t.Claims = append(t.Claims, c)
			}
		}
	}
	finish(false)
	if unended || !ended {
		f.Problems = append(f.Problems, "the file is cut off before its end (no IEA)")
	}
	if len(f.Transactions) == 0 {
		f.Fatal = "the file holds no payment (no ST segment)"
	}
	return f
}

func add(list []string, v string) []string {
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
