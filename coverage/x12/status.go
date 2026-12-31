package x12

import (
	"errors"
	"fmt"
	"strings"
)

// StatusQuestion is a 276 (005010X212): what became of a claim?
type StatusQuestion struct {
	Envelope
	PayerName, PayerNumber string
	SenderName             string
	ProviderName, NPI      string
	Trace                  string
	LastName, FirstName    string
	MemberID, BirthDate    string
	Sex                    string
	ClaimID, PayerClaimNo  string // our number, and the payer's when we have it
	ServiceFrom, ServiceTo string
	ChargeCents            int64
}

// dollars writes cents the X12 way: no sign for plus, no needless zeros.
func dollars(n int64) string {
	s := fmt.Sprintf("%d.%02d", n/100, n%100)
	return strings.TrimSuffix(strings.TrimSuffix(s, "0"), ".0")
}

func (q StatusQuestion) Write() ([]byte, error) {
	last, first, member := cut(Clean(q.LastName), 60), cut(Clean(q.FirstName), 35), strings.ReplaceAll(Clean(q.MemberID), " ", "")
	claim, theirs := strings.TrimSpace(q.ClaimID), strings.TrimSpace(q.PayerClaimNo)
	switch {
	case last == "" || member == "":
		return nil, errors.New("the question needs the patient's last name and member number")
	case !goodTrace(q.Trace):
		return nil, errors.New("the trace number must be 1 to 50 capitals and digits")
	case len(q.NPI) != 10:
		return nil, errors.New("the agency's NPI must be ten digits")
	case claim == "" || len(claim) > 38 || Clean(claim) != strings.ToUpper(claim):
		return nil, errors.New("the claim number is empty, too long, or has marks a payer cannot read")
	case Clean(theirs) != strings.ToUpper(theirs):
		return nil, errors.New("the payer's claim number has marks a payer cannot read")
	case q.ChargeCents <= 0:
		return nil, errors.New("the question needs the amount billed")
	}
	birth, err := compact(q.BirthDate)
	if err != nil {
		return nil, err
	}
	from, err := compact(q.ServiceFrom)
	if err != nil {
		return nil, err
	}
	to, err := compact(q.ServiceTo)
	if err != nil {
		return nil, err
	}
	if to < from {
		return nil, errors.New("the service ends before it starts")
	}
	m := &message{}
	m.put("BHT", "0010", "13", q.Trace, q.Now.Format("20060102"), q.Now.Format("1504"))
	payer := m.level(0, "20", "1")
	m.put("NM1", "PR", "2", cut(Clean(q.PayerName), 60), "", "", "", "", "PI", q.PayerNumber)
	sender := m.level(payer, "21", "1")
	m.put("NM1", "41", "2", cut(Clean(q.SenderName), 60), "", "", "", "", "46", q.SenderID)
	agency := m.level(sender, "19", "1")
	m.put("NM1", "1P", "2", cut(Clean(q.ProviderName), 60), "", "", "", "", "XX", q.NPI)
	m.level(agency, "22", "0")
	m.put("DMG", "D8", birth, q.Sex)
	m.person("IL", last, first, member)
	m.put("TRN", "1", q.Trace)
	if theirs != "" {
		m.put("REF", "1K", theirs)
	}
	m.put("REF", "EJ", claim)
	m.put("AMT", "T3", dollars(q.ChargeCents))
	if from == to {
		m.put("DTP", "472", "D8", from)
	} else {
		m.put("DTP", "472", "RD8", from+"-"+to)
	}
	return q.Envelope.wrap("HR", "276", "005010X212", m)
}

// State is one status a payer gives (STC).
type State struct {
	Category, Code, Entity string
	More                   [][3]string // the second and third codes of the same status
	Date                   string
	ChargeCents, PaidCents *int64
	DecidedOn, PaidOn      string
	Check                  string // check or EFT number
}

// Found is one claim in the answer. One question can bring back several.
type Found struct {
	Trace        string
	States       []State
	PayerClaimNo string
	ClaimID      string
	From, To     string
	Lines        int
}

type StatusAnswer struct {
	Kind    string
	Stopped []State // said about the payer, the sender or the agency, not about a claim
	Person  Person
	Claims  []*Found
}

// Cents reads a decimal dollar amount without floating point.
func Cents(s string) (int64, error) {
	t, neg := strings.CutPrefix(strings.TrimSpace(s), "-")
	whole, frac, _ := strings.Cut(t, ".")
	for len(frac) > 2 && strings.HasSuffix(frac, "0") {
		frac = frac[:len(frac)-1]
	}
	if whole+frac == "" || len(frac) > 2 || len(whole) > 11 {
		return 0, fmt.Errorf("amount %q cannot be read", s)
	}
	var n int64
	for _, c := range whole + (frac + "00")[:2] {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("amount %q cannot be read", s)
		}
		n = n*10 + int64(c-'0')
	}
	if neg {
		n = -n
	}
	return n, nil
}

// ReadStatus reads a 277 (005010X212). It refuses the other kind of 277, the
// acknowledgement, which says only that a claim got in the door.
func ReadStatus(raw []byte) (*StatusAnswer, error) {
	x, err := Open(raw)
	if err != nil {
		return nil, err
	}
	a := &StatusAnswer{Kind: x.Kind}
	if x.Kind == "TA1" || x.Kind == "999" {
		return a, nil
	}
	if x.Kind != "277" || !strings.HasPrefix(x.Version, "005010X212") {
		return nil, fmt.Errorf("this is a %q %s, not a claim status answer", x.Kind, x.Version)
	}
	level, line := "", false
	var c *Found
	people := 0
	for _, e := range x.Segments {
		switch e[0] {
		case "BHT", "PER", "N3", "N4", "INS":
		case "HL":
			level, c, line = at(e, 3), nil, false
			switch level {
			case "20", "21", "19", "23":
			case "22":
				if people++; people > 1 {
					return nil, errors.New("the answer is about more than one member")
				}
			default:
				return nil, fmt.Errorf("HL level %q is not known", level)
			}
		case "NM1":
			if at(e, 1) == "IL" || at(e, 1) == "QC" {
				a.Person.LastName, a.Person.FirstName = at(e, 3), at(e, 4)
				if at(e, 9) != "" {
					a.Person.MemberID = at(e, 9)
				}
			}
		case "DMG":
			if at(e, 2) != "" {
				if a.Person.BirthDate, err = day(at(e, 2)); err != nil {
					return nil, err
				}
			}
		case "TRN":
			if level == "22" || level == "23" {
				c, line = &Found{Trace: at(e, 2)}, false
				a.Claims = append(a.Claims, c)
			}
		case "STC":
			s, err := state(e, x.Component)
			if err != nil {
				return nil, err
			}
			switch {
			case level != "22" && level != "23":
				a.Stopped = append(a.Stopped, s)
			case c == nil:
				return nil, errors.New("a status sits outside any claim")
			case !line:
				c.States = append(c.States, s)
			}
		case "REF":
			if c != nil && !line {
				switch at(e, 1) {
				case "1K":
					c.PayerClaimNo = at(e, 2)
				case "EJ":
					c.ClaimID = at(e, 2)
				}
			}
		case "SVC":
			if c == nil {
				return nil, errors.New("a line sits outside any claim")
			}
			c.Lines++
			line = true
		case "DTP":
			if c == nil || line || at(e, 1) != "472" {
				break
			}
			from, to, ranged := strings.Cut(at(e, 3), "-")
			if c.From, err = day(from); err != nil {
				return nil, err
			}
			c.To = c.From
			if ranged {
				if c.To, err = day(to); err != nil {
					return nil, err
				}
			}
		default:
			return nil, fmt.Errorf("segment %.12q is not known, so the answer may be damaged", e[0])
		}
	}
	for _, c := range a.Claims {
		if len(c.States) == 0 {
			return nil, errors.New("a claim in the answer has no status")
		}
	}
	if len(a.Claims) == 0 && len(a.Stopped) == 0 {
		return nil, errors.New("the answer says nothing")
	}
	return a, nil
}

func state(e []string, comp string) (State, error) {
	var s State
	for i, n := range []int{1, 10, 11} {
		p := append(strings.Split(at(e, n), comp), "", "", "")
		if i == 0 {
			s.Category, s.Code, s.Entity = strings.TrimSpace(p[0]), strings.TrimSpace(p[1]), strings.TrimSpace(p[2])
		} else if p[0] != "" {
			s.More = append(s.More, [3]string{p[0], p[1], p[2]})
		}
	}
	if s.Category == "" {
		return s, errors.New("a status has no code")
	}
	for _, x := range []struct {
		n  int
		to *string
	}{{2, &s.Date}, {6, &s.DecidedOn}, {8, &s.PaidOn}} {
		if v := at(e, x.n); v != "" {
			d, err := day(v)
			if err != nil {
				return s, err
			}
			*x.to = d
		}
	}
	for _, x := range []struct {
		n  int
		to **int64
	}{{4, &s.ChargeCents}, {5, &s.PaidCents}} {
		if v := at(e, x.n); v != "" {
			c, err := Cents(v)
			if err != nil {
				return s, err
			}
			*x.to = &c
		}
	}
	s.Check = at(e, 9)
	return s, nil
}
