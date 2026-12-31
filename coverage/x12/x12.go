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
	Envelope
	PayerName, PayerNumber   string
	ProviderName, NPI        string
	Trace                    string // comes back in the answer
	LastName, FirstName      string
	MemberID, BirthDate, Sex string // left out of the question when empty
	ServiceDate              string
	ServiceTypes             []string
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

// Envelope is what every question needs around it.
type Envelope struct {
	Test                 bool
	SenderID, ReceiverID string
	Control              int // 1 to 999999999
	Now                  time.Time
	Separators           Separators
}

// Trace is safe to send and to compare when it has only capitals and digits.
func goodTrace(t string) bool { return t != "" && len(t) <= 50 && key(t) == t }

func key(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// message collects the segments of one transaction. {C} in an element stands
// for the component separator and {R} for the repeat separator.
type message struct {
	segs [][]string
	hl   int
}

func (m *message) put(parts ...string) {
	for len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	m.segs = append(m.segs, parts)
}

func (m *message) level(parent int, code, child string) int {
	m.hl++
	up := ""
	if parent > 0 {
		up = fmt.Sprint(parent)
	}
	m.put("HL", fmt.Sprint(m.hl), up, code, child)
	return m.hl
}

// wrap puts the envelope around one transaction.
func (v Envelope) wrap(group, set, version string, m *message) ([]byte, error) {
	if err := v.Separators.Check(); err != nil {
		return nil, err
	}
	switch {
	case v.Control < 1 || v.Control > 999999999:
		return nil, errors.New("the control number is out of range")
	case len(v.SenderID) == 0 || len(v.SenderID) > 15 || len(v.ReceiverID) == 0 || len(v.ReceiverID) > 15:
		return nil, errors.New("the sender and receiver IDs must be 1 to 15 characters")
	}
	p := v.Separators.orDefault()
	mode := "P"
	if v.Test {
		mode = "T"
	}
	var b strings.Builder
	marks := strings.NewReplacer("{C}", p.Component, "{R}", p.Repeat)
	put := func(parts ...string) { b.WriteString(marks.Replace(strings.Join(parts, p.Element)) + p.Segment) }
	ymd, hm := v.Now.Format("20060102"), v.Now.Format("1504")
	put("ISA", "00", "          ", "00", "          ", "ZZ", fmt.Sprintf("%-15s", v.SenderID), "ZZ", fmt.Sprintf("%-15s", v.ReceiverID), ymd[2:], hm, p.Repeat, "00501", fmt.Sprintf("%09d", v.Control), "0", mode, p.Component)
	put("GS", group, v.SenderID, v.ReceiverID, ymd, hm, fmt.Sprint(v.Control), "X", version)
	put("ST", set, "0001", version)
	for _, s := range m.segs {
		put(s...)
	}
	put("SE", fmt.Sprint(len(m.segs)+2), "0001")
	put("GE", "1", fmt.Sprint(v.Control))
	put("IEA", "1", fmt.Sprintf("%09d", v.Control))
	return []byte(b.String()), nil
}

func (q Question) Write() ([]byte, error) {
	last, first, member := cut(Clean(q.LastName), 60), cut(Clean(q.FirstName), 35), strings.ReplaceAll(Clean(q.MemberID), " ", "")
	day, err := compact(q.ServiceDate)
	if err != nil {
		return nil, err
	}
	switch {
	case last == "":
		return nil, errors.New("the question needs a last name")
	case !goodTrace(q.Trace):
		return nil, errors.New("the trace number must be 1 to 50 capitals and digits")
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
	m := &message{}
	m.put("BHT", "0022", "13", q.Trace, q.Now.Format("20060102"), q.Now.Format("1504"))
	payer := m.level(0, "20", "1")
	m.put("NM1", "PR", "2", cut(Clean(q.PayerName), 60), "", "", "", "", "PI", q.PayerNumber)
	agency := m.level(payer, "21", "1")
	m.put("NM1", "1P", "2", cut(Clean(q.ProviderName), 60), "", "", "", "", "XX", q.NPI)
	m.level(agency, "22", "0")
	m.put("TRN", "1", q.Trace, "9"+q.NPI[:9])
	m.person("IL", last, first, member)
	if birth != "" {
		m.put("DMG", "D8", birth, q.Sex)
	}
	m.put("DTP", "291", "D8", day)
	m.put("EQ", strings.Join(types, "{R}"))
	return q.Envelope.wrap("HS", "270", "005010X279A1", m)
}

func (m *message) person(role, last, first, member string) {
	if member != "" {
		m.put("NM1", role, "1", last, first, "", "", "", "MI", member)
	} else {
		m.put("NM1", role, "1", last, first)
	}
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
	Street, City, State, Zip                                 string
	Relation                                                 string // INS02: the patient's relationship to the insured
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

// Raw is one checked transaction: whole, with its counts right.
type Raw struct {
	Kind      string // 271, 277, 278, 999 or TA1
	Version   string
	TA1       string     // the envelope error, for a TA1
	Segments  [][]string // between ST and SE
	Repeat    string
	Component string
}

func at(e []string, i int) string {
	if i < len(e) {
		return strings.TrimSpace(e[i])
	}
	return ""
}

// Open checks the envelope and the counts. Damage is an error, never a shorter
// answer: a missing piece could be the piece that matters.
func Open(raw []byte) (*Raw, error) {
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
	out := &Raw{Repeat: repeat, Component: s[pos+1 : pos+2]}
	count, sets := 0, 0
	open, groups, closed := false, false, false
	for _, e := range segs {
		count++
		if closed {
			return nil, errors.New("there is text after the end of the answer")
		}
		switch e[0] {
		case "ISA":
			if count > 1 {
				return nil, errors.New("the answer holds more than one envelope")
			}
		case "GS":
			groups = true
		case "TA1":
			out.Kind, out.TA1 = "TA1", at(e, 5)
		case "ST":
			if open || sets > 0 {
				return nil, errors.New("the answer holds more than one transaction")
			}
			out.Kind, out.Version, open, count = at(e, 1), at(e, 3), true, 1
			sets++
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
		default:
			if !open {
				return nil, fmt.Errorf("segment %.12q sits outside the transaction", e[0])
			}
			out.Segments = append(out.Segments, e)
		}
	}
	switch {
	case !closed:
		return nil, errors.New("the answer is cut off")
	case out.Kind == "TA1":
	case open || sets == 0 || !groups:
		return nil, errors.New("the answer holds no complete transaction")
	}
	return out, nil
}

// Read reads a 271, or notes that a 999 or TA1 came instead.
func Read(raw []byte) (*Answer, error) {
	x, err := Open(raw)
	if err != nil {
		return nil, err
	}
	a := &Answer{Kind: x.Kind}
	switch x.Kind {
	case "TA1":
		a.Rejects = []Reject{{"envelope", x.TA1, ""}}
		return a, nil
	case "999":
		return a, nil
	case "271":
	default:
		return nil, fmt.Errorf("this is a %q, not a 271", x.Kind)
	}
	repeat := x.Repeat
	var (
		where  = "payer"
		who    = &a.Member
		eb     *Benefit
		inside bool // between LS and LE
	)
	for _, e := range x.Segments {
		switch e[0] {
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
		case "N3":
			if where == "patient" && eb == nil {
				who.Street = strings.TrimSpace(at(e, 1) + " " + at(e, 2))
			}
		case "N4":
			if where == "patient" && eb == nil {
				who.City, who.State, who.Zip = at(e, 1), at(e, 2), at(e, 3)
			}
		case "INS":
			if where == "patient" && eb == nil {
				who.Relation = at(e, 2)
			}
		case "PER", "PRV", "HI", "HSD", "III", "MPI":
			// Valid, and nothing here is needed from them.
		default:
			return nil, fmt.Errorf("segment %.12q is not known, so the answer may be damaged", e[0])
		}
	}
	return a, nil
}
