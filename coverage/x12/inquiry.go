package x12

import (
	"errors"
	"strings"
)

// AuthInquiry is a 278 inquiry (005010X215): it asks where a request stands and
// opens nothing. The layout follows the public guides of two payers.
type AuthInquiry struct {
	Envelope
	Purpose                string // BHT02: 28 searches, 51 asks about one numbered case
	PayerName, PayerNumber string
	ProviderName, NPI      string
	Trace                  string
	LastName, FirstName    string
	MemberID, BirthDate    string
	Sex                    string
	Number                 string // the payer's number, when we know one
	NumberKind             string // NT for its file number, BB for an authorization number
	From, To               string
}

func (q AuthInquiry) Write() ([]byte, error) {
	last, first, member := cut(Clean(q.LastName), 60), cut(Clean(q.FirstName), 35), strings.ReplaceAll(Clean(q.MemberID), " ", "")
	switch {
	case last == "" || first == "" || member == "":
		return nil, errors.New("the inquiry needs the patient's name and member number")
	case !goodTrace(q.Trace):
		return nil, errors.New("the trace number must be 1 to 50 capitals and digits")
	case len(q.NPI) != 10:
		return nil, errors.New("the agency's NPI must be ten digits")
	case q.Purpose != "28" && q.Purpose != "51":
		return nil, errors.New("the purpose must be 28 or 51")
	case q.Purpose == "51" && q.Number == "":
		return nil, errors.New("the payer's number is needed to ask about one case")
	case q.Number != "" && q.NumberKind != "NT" && q.NumberKind != "BB":
		return nil, errors.New("the kind of number must be NT or BB")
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
	m := &message{}
	m.put("BHT", "0007", q.Purpose, q.Trace, q.Now.Format("20060102"), q.Now.Format("1504"))
	payer := m.level(0, "20", "1")
	m.put("NM1", "X3", "2", cut(Clean(q.PayerName), 60), "", "", "", "", "PI", q.PayerNumber)
	agency := m.level(payer, "21", "1")
	m.put("NM1", "1P", "2", cut(Clean(q.ProviderName), 60), "", "", "", "", "XX", q.NPI)
	patient := m.level(agency, "22", "1")
	m.person("IL", last, first, member)
	m.put("DMG", "D8", birth, q.Sex)
	m.level(patient, "EV", "0")
	m.put("TRN", "1", q.Trace, "9"+q.NPI[:9])
	m.put("UM", "HS")
	if q.Number != "" {
		m.put("REF", q.NumberKind, cut(Clean(q.Number), 50))
	}
	if from == to {
		m.put("DTP", "AAH", "D8", from)
	} else {
		m.put("DTP", "AAH", "RD8", from+"-"+to)
	}
	return q.Envelope.wrap("HI", "278", "005010X215", m)
}

// AuthCase is one case in the answer to an inquiry.
type AuthCase struct {
	Whole *Decision
	Lines []*Decision
}
