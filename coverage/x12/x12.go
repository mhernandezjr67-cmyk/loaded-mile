// Package x12 writes the 270 eligibility question and reads the 271 answer
// (005010X279A1). It reads what a payer said and draws no conclusions.
package x12

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Separators are the four marks a payer wants. The zero value means * : ~ ^.
type Separators struct {
	Element   string `json:"element"`
	Component string `json:"component"`
	Segment   string `json:"segment"`
	Repeat    string `json:"repeat"`
}

func (s Separators) orDefault() Separators {
	set := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	set(&s.Element, "*")
	set(&s.Component, ":")
	set(&s.Segment, "~")
	set(&s.Repeat, "^")
	return s
}

func (s Separators) Check() error {
	d := s.orDefault()
	seen := map[string]bool{}
	for _, v := range []string{d.Element, d.Component, d.Segment, d.Repeat} {
		if len(v) != 1 || v[0] <= ' ' || v[0] > '~' || unicode.IsLetter(rune(v[0])) || unicode.IsDigit(rune(v[0])) || seen[v] {
			return fmt.Errorf("the four separators must be different single marks")
		}
		seen[v] = true
	}
	return nil
}

type Question struct {
	Test                     bool
	SenderID, ReceiverID     string // the envelope
	PayerName, PayerNumber   string
	ProviderName, NPI        string
	Control                  int    // 1 to 999999999
	Trace                    string // comes back in the answer
	LastName, FirstName      string
	MemberID, BirthDate, Sex string // left out of the question when empty
	ServiceDate              string
	ServiceTypes             []string
	Now                      time.Time
	Separators               Separators
}

var plain = strings.NewReplacer("Á", "A", "À", "A", "Â", "A", "Ä", "A", "Ã", "A", "Å", "A", "É", "E", "È", "E", "Ê", "E", "Ë", "E", "Í", "I", "Ì", "I", "Î", "I", "Ï", "I",
	"Ó", "O", "Ò", "O", "Ô", "O", "Ö", "O", "Õ", "O", "Ø", "O", "Ú", "U", "Ù", "U", "Û", "U", "Ü", "U", "Ñ", "N", "Ç", "C", "Ý", "Y", "ß", "SS", "’", "'", "‘", "'")

// Clean gives capital letters, digits, spaces and - ' . only, so no name can
// ever carry a separator into the file.
func Clean(s string) string {
	s = plain.Replace(strings.ToUpper(strings.TrimSpace(s)))
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '\'' || r == '.' {
			return r
		}
		return ' '
	}, s)), " ")
}

func cut(s string, n int) string { return strings.TrimSpace(s[:min(len(s), n)]) }

func compact(day string) (string, error) {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return "", fmt.Errorf("date %q is not YYYY-MM-DD", day)
	}
	return d.Format("20060102"), nil
}

func (q Question) Write() ([]byte, error) {
	if err := q.Separators.Check(); err != nil {
		return nil, err
	}
	p := q.Separators.orDefault()
	last, first, member, trace := cut(Clean(q.LastName), 60), cut(Clean(q.FirstName), 35), strings.ReplaceAll(Clean(q.MemberID), " ", ""), Clean(q.Trace)
	day, err := compact(q.ServiceDate)
	if err != nil {
		return nil, err
	}
	switch {
	case last == "":
		return nil, errors.New("the question needs a last name")
	case q.Control < 1 || q.Control > 999999999:
		return nil, errors.New("the control number is out of range")
	case trace == "" || len(trace) > 50 || trace != q.Trace:
		return nil, errors.New("the trace number must be 1 to 50 capitals and digits")
	case len(q.SenderID) == 0 || len(q.SenderID) > 15 || len(q.ReceiverID) == 0 || len(q.ReceiverID) > 15:
		return nil, errors.New("the sender and receiver IDs must be 1 to 15 characters")
	case len(q.NPI) != 10:
		return nil, errors.New("the agency's NPI must be ten digits")
	case len(member) > 80:
		return nil, errors.New("the member number is too long")
	}
	birth := ""
	if q.BirthDate != "" {
		if birth, err = compact(q.BirthDate); err != nil {
			return nil, err
		}
	}
	types := q.ServiceTypes
	if len(types) == 0 {
		types = []string{"30"}
	}
	mode := "P"
	if q.Test {
		mode = "T"
	}
	var b strings.Builder
	n := 0
	put := func(parts ...string) {
		for len(parts) > 1 && parts[len(parts)-1] == "" {
			parts = parts[:len(parts)-1]
		}
		b.WriteString(strings.Join(parts, p.Element) + p.Segment)
		n++
	}
	ymd, hm := q.Now.Format("20060102"), q.Now.Format("1504")
	put("ISA", "00", "          ", "00", "          ", "ZZ", fmt.Sprintf("%-15s", q.SenderID), "ZZ", fmt.Sprintf("%-15s", q.ReceiverID), ymd[2:], hm, p.Repeat, "00501", fmt.Sprintf("%09d", q.Control), "0", mode, p.Component)
	put("GS", "HS", q.SenderID, q.ReceiverID, ymd, hm, fmt.Sprint(q.Control), "X", "005010X279A1")
	n = 0
	put("ST", "270", "0001", "005010X279A1")
	put("BHT", "0022", "13", trace, ymd, hm)
	put("HL", "1", "", "20", "1")
	put("NM1", "PR", "2", cut(Clean(q.PayerName), 60), "", "", "", "", "PI", q.PayerNumber)
	put("HL", "2", "1", "21", "1")
	put("NM1", "1P", "2", cut(Clean(q.ProviderName), 60), "", "", "", "", "XX", q.NPI)
	put("HL", "3", "2", "22", "0")
	put("TRN", "1", trace, "9"+q.NPI[:9])
	if member != "" {
		put("NM1", "IL", "1", last, first, "", "", "", "MI", member)
	} else {
		put("NM1", "IL", "1", last, first)
	}
	if birth != "" {
		put("DMG", "D8", birth, q.Sex)
	}
	put("DTP", "291", "D8", day)
	put("EQ", strings.Join(types, p.Repeat))
	put("SE", fmt.Sprint(n+1), "0001")
	put("GE", "1", fmt.Sprint(q.Control))
	put("IEA", "1", fmt.Sprintf("%09d", q.Control))
	return []byte(b.String()), nil
}

// ---- the answer ----

type Period struct {
	Kind     string // DTP01
	From, To string // To is empty while it goes on, or equal to From for one day
	Open     bool   // the payer gave a start only
}

type Named struct {
	Role, Name, Number string
}

// Benefit is one EB loop, as the payer sent it.
type Benefit struct {
	Info         string   // EB01
	ServiceTypes []string // EB03
	Insurance    string   // EB04
	Plan         string   // EB05
	Dates        []Period
	Refs         map[string]string // REF01 to REF02
	RefNames     map[string]string // REF01 to REF03
	Messages     []string
	Named        []Named
}

type Reject struct {
	Where  string // payer, agency, patient
	Reason string // AAA03
	Next   string // AAA04
}

type Person struct {
	LastName, FirstName, MemberID, BirthDate, Sex, DeathDate string
	Dates                                                    []Period
}

type Answer struct {
	Kind     string // 271, 999 or TA1
	Traces   []string
	Rejects  []Reject
	Member   Person  // whose policy it is
	Patient  *Person // when the patient is covered under someone else
	Benefits []*Benefit
}

// Person is the patient the answer is about.
func (a *Answer) Person() *Person {
	if a.Patient != nil {
		return a.Patient
	}
	return &a.Member
}

func day(v string) (string, error) {
	d, err := time.Parse("20060102", v)
	if err != nil {
		return "", fmt.Errorf("date %q is not valid", v)
	}
	return d.Format(time.DateOnly), nil
}

// Read reads one answer. Damage is an error, never a shorter answer: a missing
// piece could be the piece that says the patient is covered.
func Read(raw []byte) (*Answer, error) {
	s := strings.TrimLeft(strings.TrimPrefix(string(raw), "\ufeff"), " \r\n\t")
	if !strings.HasPrefix(s, "ISA") || len(s) < 106 {
		return nil, errors.New("the answer does not start with an ISA envelope")
	}
	elem, pos := s[3:4], 3
	for range 15 {
		i := strings.Index(s[pos+1:], elem)
		if i < 0 {
			return nil, errors.New("the ISA envelope is cut short")
		}
		pos += i + 1
	}
	if pos+2 >= len(s) {
		return nil, errors.New("the ISA envelope is cut short")
	}
	term := s[pos+2 : pos+3]
	head := strings.Split(s[:pos], elem)
	repeat := strings.TrimSpace(head[11])
	end := term
	if end == "\n" || end == "\r" {
		end = "~" // a line break is a fair way to end a segment
	}
	if repeat == "" || (Separators{Element: elem, Component: s[pos+1 : pos+2], Segment: end, Repeat: repeat}).Check() != nil {
		return nil, errors.New("the ISA envelope does not name usable separators")
	}
	parts := strings.Split(s, term)
	if strings.TrimSpace(parts[len(parts)-1]) != "" {
		return nil, errors.New("the answer is cut off")
	}
	var segs [][]string
	for _, p := range parts[:len(parts)-1] {
		if p = strings.Trim(p, "\r\n\t "); p != "" {
			segs = append(segs, strings.Split(p, elem))
		}
	}
	at := func(e []string, i int) string {
		if i < len(e) {
			return strings.TrimSpace(e[i])
		}
		return ""
	}
	a := &Answer{}
	var (
		where        = "payer"
		who          = &a.Member
		eb           *Benefit
		inside       bool // between LS and LE
		count, sets  int
		open, groups bool
		closed       bool
	)
	for _, e := range segs {
		count++
		if a.Kind == "TA1" && e[0] != "IEA" {
			continue
		}
		switch e[0] {
		case "ISA":
		case "GS":
			groups = true
		case "TA1":
			a.Kind = "TA1"
			a.Rejects = append(a.Rejects, Reject{"envelope", at(e, 5), ""})
		case "ST":
			if open || sets > 0 {
				return nil, errors.New("the answer holds more than one transaction")
			}
			a.Kind, open, count = at(e, 1), true, 1
			sets++
			if a.Kind != "271" && a.Kind != "999" {
				return nil, fmt.Errorf("this is a %q, not a 271", a.Kind)
			}
		case "SE":
			if !open || at(e, 1) != fmt.Sprint(count) {
				return nil, fmt.Errorf("SE says %s segments and there are %d", at(e, 1), count)
			}
			open = false
		case "GE":
		case "IEA":
			if at(e, 2) != strings.TrimSpace(head[13]) {
				return nil, errors.New("the end of the answer does not match its start")
			}
			closed = true
		case "BHT":
			a.Traces = append(a.Traces, at(e, 3))
		case "TRN":
			a.Traces = append(a.Traces, at(e, 2))
		case "HL":
			eb, inside = nil, false
			switch at(e, 3) {
			case "20":
				where = "payer"
			case "21":
				where = "agency"
			case "22":
				if where == "patient" {
					return nil, errors.New("the answer is about more than one policy")
				}
				where, who = "patient", &a.Member
			case "23":
				if a.Patient != nil {
					return nil, errors.New("the answer is about more than one patient")
				}
				a.Patient = &Person{MemberID: a.Member.MemberID}
				where, who = "patient", a.Patient
			default:
				return nil, fmt.Errorf("HL level %q is not known", at(e, 3))
			}
		case "AAA":
			a.Rejects = append(a.Rejects, Reject{where, at(e, 3), at(e, 4)})
		case "NM1":
			switch {
			case eb != nil:
				eb.Named = append(eb.Named, Named{at(e, 1), at(e, 3), at(e, 9)})
			case at(e, 1) == "IL" || at(e, 1) == "03":
				who.LastName, who.FirstName = at(e, 3), at(e, 4)
				if at(e, 9) != "" {
					who.MemberID = at(e, 9)
				}
			}
		case "DMG":
			if where == "patient" && eb == nil && at(e, 2) != "" {
				d, err := day(at(e, 2))
				if err != nil {
					return nil, err
				}
				who.BirthDate, who.Sex = d, at(e, 3)
			}
		case "EB":
			if where != "patient" {
				return nil, errors.New("a benefit sits outside any patient")
			}
			eb, inside = &Benefit{Info: at(e, 1), Insurance: at(e, 4), Plan: at(e, 5), Refs: map[string]string{}, RefNames: map[string]string{}}, false
			if eb.Info == "" {
				return nil, errors.New("a benefit does not say what it is")
			}
			if v := at(e, 3); v != "" {
				eb.ServiceTypes = strings.Split(v, repeat)
			}
			a.Benefits = append(a.Benefits, eb)
		case "DTP":
			if where != "patient" || inside {
				break
			}
			p := Period{Kind: at(e, 1)}
			from, to, ranged := strings.Cut(at(e, 3), "-")
			var err error
			if p.From, err = day(from); err != nil {
				return nil, err
			}
			switch {
			case at(e, 2) == "RD8" && ranged:
				if p.To, err = day(to); err != nil {
					return nil, err
				}
				if p.To < p.From {
					return nil, fmt.Errorf("a period ends (%s) before it starts (%s)", p.To, p.From)
				}
			case at(e, 2) == "D8" && !ranged:
				p.Open = true
			default:
				return nil, fmt.Errorf("DTP format %q is not known", at(e, 2))
			}
			if eb != nil {
				eb.Dates = append(eb.Dates, p)
			} else if p.Kind == "442" {
				who.DeathDate = p.From
			} else {
				who.Dates = append(who.Dates, p)
			}
		case "REF":
			if eb != nil && !inside {
				eb.Refs[at(e, 1)], eb.RefNames[at(e, 1)] = at(e, 2), at(e, 3)
			}
		case "MSG":
			if eb != nil {
				eb.Messages = append(eb.Messages, at(e, 1))
			}
		case "LS":
			inside = true
		case "LE":
			inside = false
		case "N3", "N4", "PER", "PRV", "INS", "HI", "HSD", "III", "MPI", "AK1", "AK2", "IK3", "IK4", "IK5", "AK9", "CTX":
			// Valid, and nothing here is needed from them.
		default:
			return nil, fmt.Errorf("segment %.12q is not known, so the answer may be damaged", e[0])
		}
	}
	switch {
	case !closed:
		return nil, errors.New("the answer is cut off")
	case a.Kind == "TA1":
	case open || sets == 0 || !groups:
		return nil, errors.New("the answer holds no complete transaction")
	}
	return a, nil
}
