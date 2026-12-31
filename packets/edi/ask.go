package edi

import (
	"errors"
	"strings"
)

// Ask is one claim about which a payer wants papers (one loop 2200D of a 277).
type Ask struct {
	PayerID     string   `json:"payer_id"`
	PayerName   string   `json:"payer_name"`
	NPI         string   `json:"npi"`
	First       string   `json:"first_name"`
	Last        string   `json:"last_name"`
	MemberID    string   `json:"member_id"`
	PayerClaim  string   `json:"payer_claim_number"`
	ClaimNumber string   `json:"claim_number"` // ours, when the payer gives it back
	Case        string   `json:"case_number"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	AskedOn     string   `json:"asked_on"`
	Due         string   `json:"due"` // "" when the file does not say
	Contact     string   `json:"contact"`
	Reach       string   `json:"reach"` // telephone, fax or mail as the payer gives them
	Address     string   `json:"address"`
	Wants       []Want   `json:"wants"`
	Other       []string `json:"other,omitempty"` // what this program does not read, word for word
	Batch       string   `json:"batch"`           // the payer's own name for the file
}

// Want is one thing the payer asks for.
type Want struct {
	Category string   `json:"category"` // such as R4
	Code     string   `json:"code"`     // LOINC, when List is LOI
	List     string   `json:"list"`
	More     []string `json:"more,omitempty"` // codes that narrow it down
	Line     string   `json:"line,omitempty"` // our number for the claim line, when only a line is meant
	Name     string   `json:"name"`           // "" when this program does not know the code
	Words    string   `json:"words,omitempty"`
	Kinds    []string `json:"kinds"` // the papers that usually answer it
}

// The codes this program knows. Names are LOINC's, looked up one by one. Others are shown as a bare number, and never guessed.
var loinc = map[string]struct {
	name  string
	kinds []string
}{
	"18682-5": {"Ambulance claims attachment", []string{"run_report"}},
	"67796-3": {"EMS patient care report", []string{"run_report"}},
	"52016-3": {"Ambulance transport, physician certification for transport information", []string{"physician_certification"}},
	"52017-1": {"Ambulance transport, physician certification for transport statement", []string{"physician_certification"}},
	"11503-0": {"Medical records", []string{"run_report"}},
}

// CodeFor is the LOINC code and name of one of our papers, for the HL7 document around it.
func CodeFor(kind string) (code, name string) {
	code = map[string]string{"run_report": "67796-3", "physician_certification": "52017-1"}[kind]
	if code == "" {
		code = "11503-0"
	}
	return code, loinc[code].name
}

var ErrOther = errors.New("this file is not a payer's request for papers (277)")

// ReadAsks reads a payer's requests for papers.
func ReadAsks(raw []byte) ([]Ask, error) {
	files, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	var out []Ask
	for _, f := range files {
		sets, _ := f.Sets()
		for _, set := range sets {
			guide := set.Body[0].At(3)
			if guide == "" {
				guide = set.Group.At(8)
			}
			// 277 is also the answer to a claim file and to a status question. Those are for other parts.
			if set.Body[0].At(1) != "277" || !strings.HasPrefix(guide, "005010X213") && !strings.HasPrefix(guide, "006020X313") {
				return nil, ErrOther
			}
			out = append(out, set.asks()...)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no claim is named in this file")
	}
	return out, nil
}

func (set Set) asks() (out []Ask) {
	var above Ask // what stands above the claims: payer, agency, patient
	var now *Ask
	batch, inLine, line := "", false, ""
	lineFrom := 0 // the first want of the line we are in
	done := func() {
		if now != nil {
			out = append(out, *now)
		}
		now, inLine, line = nil, false, ""
	}
	for _, s := range set.Body {
		switch s[0] {
		case "BHT":
			batch = s.At(3)
		case "HL":
			done()
			above.First, above.Last, above.MemberID = "", "", ""
		case "NM1":
			switch s.At(1) {
			case "PR":
				done()
				above.PayerName, above.PayerID = s.At(3), s.At(9)
			case "1P":
				done()
				above.NPI = s.At(9)
			case "QC", "IL":
				done()
				above.Last, above.First, above.MemberID = s.At(3), s.At(4), s.At(9)
			}
		case "PER":
			var reach []string
			for i := 3; i+1 < len(s); i += 2 {
				reach = append(reach, strings.TrimSpace(map[string]string{"TE": "telephone", "FX": "fax", "EM": "mail", "EX": "extension", "UR": "page"}[s.At(i)]+" "+s.At(i+1)))
			}
			to := &above
			if now != nil {
				to = now
			}
			to.Contact, to.Reach = s.At(2), strings.Join(reach, ", ")
		case "TRN":
			if now != nil {
				done()
			}
			if above.Last == "" && above.MemberID == "" { // a number that belongs to the agency, not to a claim
				continue
			}
			x := above
			x.PayerClaim, x.Batch, x.Wants = s.At(2), batch, []Want{}
			now = &x
		case "SVC":
			if now != nil {
				inLine, line, lineFrom = true, "", len(now.Wants)
			}
		case "STC":
			if now == nil {
				continue
			}
			if now.AskedOn == "" {
				now.AskedOn, _ = day("D8", s.At(2))
			}
			now.Wants = append(now.Wants, set.want(s, line))
		case "REF":
			if now == nil {
				continue
			}
			switch v := s.At(2); s.At(1) {
			case "EJ", "X1", "QC":
				now.ClaimNumber = v
			case "FJ":
				if line = v; inLine {
					for i := lineFrom; i < len(now.Wants); i++ {
						now.Wants[i].Line = v
					}
				}
			case "BLT", "EA", "D9", "1K": // type of bill, medical record, clearinghouse number: nothing to act on
				now.Other = append(now.Other, strings.Join(s, " "))
			default:
				now.Case = v
			}
		case "DTP":
			if now == nil {
				continue
			}
			from, to := day(s.At(2), s.At(3))
			switch s.At(1) {
			case "472", "232", "434":
				if now.From == "" || !inLine {
					now.From, now.To = from, to
				}
			case "106":
				now.Due = to
			default:
				now.Other = append(now.Other, strings.Join(s, " "))
			}
		case "N3", "N4":
			if now != nil {
				now.Address = strings.TrimPrefix(now.Address+", "+strings.Join(s[1:], " "), ", ")
			}
		case "ST", "SE":
		default:
			if now != nil {
				now.Other = append(now.Other, strings.Join(s, " "))
			}
		}
	}
	done()
	return
}

func (set Set) want(s Segment, line string) Want {
	x := Want{Category: set.Part(s.At(1), 1), Code: set.Part(s.At(1), 2), List: set.Part(s.At(1), 4), Line: line, Words: s.At(12), Kinds: []string{}}
	for _, i := range []int{10, 11} {
		if c := set.Part(s.At(i), 2); c != "" {
			x.More = append(x.More, c)
		}
	}
	if k, ok := loinc[x.Code]; ok && x.List == "LOI" {
		x.Name, x.Kinds = k.name, k.kinds
	}
	return x
}
