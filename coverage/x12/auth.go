package x12

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Stop is one end of a ride.
type Stop struct {
	Letter                   string // origin and destination modifier letter
	Name                     string
	Street, City, State, Zip string
}

// AuthRequest is a 278 request (005010X217) for planned ambulance rides. It is
// laid out like X12's own published example of one.
type AuthRequest struct {
	Envelope
	PayerName, PayerNumber string
	ProviderName, NPI      string
	Trace                  string
	LastName, FirstName    string
	MemberID, BirthDate    string
	Sex                    string
	TripRef                string // our trip number, comes back in REF*EJ
	DateCode               string // DTP01: AAH, or 472 when the payer wants that
	From, To               string
	Diagnoses              []string
	Conditions             []string // ambulance condition codes the records support
	RoundTrip              bool
	Miles                  int64 // tenths, for one way
	Reason                 string
	Origin, Destination    Stop
	Code                   string
	Rides                  int // each way counts as one
}

func (q AuthRequest) Write() ([]byte, error) {
	last, first, member := cut(Clean(q.LastName), 60), cut(Clean(q.FirstName), 35), strings.ReplaceAll(Clean(q.MemberID), " ", "")
	switch {
	case last == "" || first == "" || member == "":
		return nil, errors.New("the request needs the patient's name and member number")
	case !goodTrace(q.Trace):
		return nil, errors.New("the trace number must be 1 to 50 capitals and digits")
	case len(q.NPI) != 10:
		return nil, errors.New("the agency's NPI must be ten digits")
	case len(q.Diagnoses) == 0 || len(q.Diagnoses) > 12:
		return nil, errors.New("the request needs 1 to 12 diagnosis codes")
	case q.RoundTrip && q.Rides%2 != 0:
		return nil, errors.New("round trips are an even number of rides")
	case q.Rides < 1:
		return nil, errors.New("the request needs at least one ride")
	case q.DateCode != "AAH" && q.DateCode != "472":
		return nil, errors.New("the date code must be AAH or 472")
	}
	birth, err := compact(q.BirthDate)
	if err != nil {
		return nil, err
	}
	from, err := compact(q.From)
	if err != nil {
		return nil, err
	}
	to, err := compact(q.To)
	if err != nil {
		return nil, err
	}
	if to < from {
		return nil, errors.New("the request ends before it starts")
	}
	m := &message{}
	m.put("BHT", "0007", "13", q.Trace, q.Now.Format("20060102"), q.Now.Format("1504"))
	payer := m.level(0, "20", "1")
	m.put("NM1", "X3", "2", cut(Clean(q.PayerName), 60), "", "", "", "", "PI", q.PayerNumber)
	agency := m.level(payer, "21", "1")
	m.put("NM1", "1P", "2", cut(Clean(q.ProviderName), 60), "", "", "", "", "XX", q.NPI)
	patient := m.level(agency, "22", "1")
	m.person("IL", last, first, member)
	if ref := Clean(q.TripRef); ref != "" {
		m.put("REF", "EJ", cut(ref, 50))
	}
	m.put("DMG", "D8", birth, q.Sex)
	event := m.level(patient, "EV", "1")
	m.put("TRN", "1", q.Trace, "9"+q.NPI[:9])
	m.put("UM", "HS", "I", "56", "41{C}B")
	if from == to {
		m.put("DTP", q.DateCode, "D8", from)
	} else {
		m.put("DTP", q.DateCode, "RD8", from+"-"+to)
	}
	hi := []string{"HI"}
	for i, d := range q.Diagnoses {
		kind := "ABF"
		if i == 0 {
			kind = "ABK"
		}
		code := key(strings.ToUpper(d))
		if len(code) < 3 || len(code) > 7 {
			return nil, fmt.Errorf("diagnosis %q is not an ICD-10 code", d)
		}
		hi = append(hi, kind+"{C}"+code)
	}
	m.put(hi...)
	for i := 0; i < len(q.Conditions); i += 5 {
		m.put(append([]string{"CRC", "07", "Y"}, q.Conditions[i:min(i+5, len(q.Conditions))]...)...)
	}
	way, about := "I", ""
	if q.RoundTrip {
		way, about = "X", cut(Clean(q.Origin.Name+" to "+q.Destination.Name+" and back"), 80)
	}
	miles := ""
	if q.Miles > 0 {
		miles = fmt.Sprint((q.Miles + 9) / 10) // whole miles, rounded up: this sizes a request, it is not billed
	}
	unit := ""
	if miles != "" {
		unit = "DH"
	}
	m.put("CR1", "", "", way, "", unit, miles, "", "", about, cut(Clean(q.Reason), 80))
	for _, s := range []struct {
		role string
		at   Stop
	}{{"PW", q.Origin}, {"FS", q.Destination}} {
		if Clean(s.at.Street) == "" || Clean(s.at.City) == "" || len(s.at.State) != 2 || len(key(s.at.Zip)) < 5 {
			return nil, errors.New("both ends of the ride need a full address")
		}
		m.put("NM1", s.role, "2", cut(Clean(s.at.Name), 60))
		m.put("N3", cut(Clean(s.at.Street), 55))
		m.put("N4", cut(Clean(s.at.City), 30), strings.ToUpper(s.at.State), key(s.at.Zip))
	}
	ways := []string{q.Origin.Letter + q.Destination.Letter}
	rides := q.Rides
	if q.RoundTrip {
		ways, rides = append(ways, q.Destination.Letter+q.Origin.Letter), q.Rides/2
	}
	for _, w := range ways {
		m.level(event, "SS", "0")
		m.put("SV1", "HC{C}"+q.Code+"{C}"+w, "", "UN", fmt.Sprint(rides))
	}
	return q.Envelope.wrap("HI", "278", "005010X217", m)
}

// Decision is one HCR: what the payer decided, about the whole request or one ride code.
type Decision struct {
	Action, Number, Reason string
	Code                   string // the ride code, when it is about one
	Modifiers              string
	Rides                  string
	From, To               string // the days it is good for, or else the days of the rides
	RideFrom, RideTo       string // the days of the rides, when it names them
	Ref                    string // the payer's file number (REF*NT)
	Before                 string // an authorization number named beside the decision (REF*BB)
	Messages               []string
}

type AuthAnswer struct {
	Kind      string
	Traces    []string
	Rejects   []Reject
	Person    Person
	Whole     *Decision   // about the event
	Cases     []*AuthCase // every event with its rides; an inquiry can bring several
	Lines     []*Decision
	Diagnoses int
}

// ReadAuth reads a 278 response.
func ReadAuth(raw []byte) (*AuthAnswer, error) { return readAuth(raw, "005010X217", "11") }

// ReadInquiry reads the answer to a 278 inquiry. Only Cases says what belongs together.
func ReadInquiry(raw []byte) (*AuthAnswer, error) { return readAuth(raw, "005010X215", "49 52 11") }

func readAuth(raw []byte, version, purposes string) (*AuthAnswer, error) {
	inquiry := version == "005010X215"
	x, err := Open(raw)
	if err != nil {
		return nil, err
	}
	a := &AuthAnswer{Kind: x.Kind}
	if x.Kind == "TA1" || x.Kind == "999" {
		return a, nil
	}
	if x.Kind != "278" || !strings.HasPrefix(x.Version, version) {
		return nil, fmt.Errorf("this is a %q %s, not an answer about an authorization", x.Kind, x.Version)
	}
	level := ""
	var d *Decision
	for _, e := range x.Segments {
		switch e[0] {
		case "BHT":
			if !slices.Contains(strings.Fields(purposes), at(e, 2)) {
				return nil, errors.New("this is a request, not an answer")
			}
			a.Traces = append(a.Traces, at(e, 3))
		case "HL":
			level, d = at(e, 3), nil
			switch level {
			case "20", "21", "22", "23":
			case "EV":
				if a.Whole != nil && !inquiry {
					return nil, errors.New("the answer is about more than one request")
				}
				a.Whole = &Decision{}
				d = a.Whole
				a.Cases = append(a.Cases, &AuthCase{Whole: d})
			case "SS":
				d = &Decision{}
				a.Lines = append(a.Lines, d)
				if n := len(a.Cases); n > 0 {
					a.Cases[n-1].Lines = append(a.Cases[n-1].Lines, d)
				}
			default:
				return nil, fmt.Errorf("HL level %q is not known", level)
			}
		case "TRN":
			a.Traces = append(a.Traces, at(e, 2))
		case "AAA":
			where := map[string]string{"20": "payer", "21": "agency", "22": "patient", "23": "patient"}[level]
			if where == "" {
				where = "request"
			}
			a.Rejects = append(a.Rejects, Reject{where, at(e, 3), at(e, 4)})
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
		case "HCR":
			if d == nil {
				return nil, errors.New("a decision sits outside any request")
			}
			if d.Action != "" {
				return nil, errors.New("one request has two decisions")
			}
			d.Action, d.Number, d.Reason = at(e, 1), at(e, 2), at(e, 3)
			if d.Action == "" {
				return nil, errors.New("a decision does not say what it is")
			}
		case "DTP":
			if d == nil {
				break
			}
			switch at(e, 1) {
			case "AAH", "472", "007", "036":
				from, to, ranged := strings.Cut(at(e, 3), "-")
				f, err := day(from)
				if err != nil {
					return nil, err
				}
				t := f
				if ranged {
					if t, err = day(to); err != nil {
						return nil, err
					}
				}
				if k := at(e, 1); k == "AAH" || k == "472" {
					d.RideFrom, d.RideTo = f, t
				}
				switch {
				case at(e, 1) == "036": // the day it runs out
					d.To = t
				case at(e, 1) == "007" || d.From == "": // the dates it is good for beat the dates of the rides
					d.From = f
					if ranged || d.To == "" {
						d.To = t
					}
				}
			}
		case "REF":
			if d != nil && at(e, 1) == "NT" {
				d.Ref = at(e, 2)
			}
			if d != nil && at(e, 1) == "BB" {
				d.Before = at(e, 2)
			}
		case "MSG":
			if d != nil {
				d.Messages = append(d.Messages, at(e, 1))
			}
		case "SV1":
			if d == nil {
				return nil, errors.New("a ride sits outside any request")
			}
			p := strings.Split(at(e, 1), x.Component)
			if len(p) > 1 {
				d.Code = p[1]
			}
			if len(p) > 2 {
				d.Modifiers = p[2]
			}
			d.Rides = at(e, 4)
		case "UM", "HI", "CR1", "CR2", "CR5", "CR6", "CRC", "HSD", "PWK", "N3", "N4", "PER", "PRV", "INS", "CL1", "III", "SV2", "SV3", "TOO":
		default:
			return nil, fmt.Errorf("segment %.12q is not known, so the answer may be damaged", e[0])
		}
	}
	return a, nil
}
