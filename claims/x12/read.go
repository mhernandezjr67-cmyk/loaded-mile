package x12

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// What a reply says about a claim or a file.
const (
	Accepted = "accepted"
	Rejected = "rejected"
	Received = "received" // it arrived, but nobody has accepted it yet
	Unclear  = "unclear"  // a person has to read it
)

// Who is speaking.
const (
	FromClearinghouse = "clearinghouse"
	FromPayer         = "payer"
)

// Reply is one file that came back, in plain JSON.
type Reply struct {
	FileName string    `json:"file_name"`
	Kind     string    `json:"kind"` // 999, 277CA, TA1, file_summary, edi_status, 835 or unknown
	From     string    `json:"from"`
	FileID   string    `json:"office_ally_file_id,omitempty"`
	Outcomes []Outcome `json:"outcomes"`
}

// Outcome is one answer. Which identifiers are filled depends on the reply: a
// 999 knows the group and set numbers, a 277CA knows the claim_id.
type Outcome struct {
	ClaimID            string       `json:"claim_id,omitempty"`
	InterchangeControl string       `json:"interchange_control,omitempty"`
	GroupControl       string       `json:"group_control,omitempty"`
	SetControl         string       `json:"set_control,omitempty"`
	BatchRef           string       `json:"batch_ref,omitempty"`
	Status             string       `json:"status"`
	Codes              []StatusCode `json:"codes,omitempty"`
	Errors             []FieldError `json:"errors,omitempty"`
	PayerClaimNumber   string       `json:"payer_claim_number,omitempty"`
	Message            string       `json:"message"`
}

// StatusCode is a claim status from a 277CA: category, code and who it is about.
type StatusCode struct {
	Category string `json:"category"`
	Code     string `json:"code"`
	Entity   string `json:"entity,omitempty"`
}

// FieldError is where a 999 found a format problem.
type FieldError struct {
	Segment  string `json:"segment"`
	Position string `json:"position"`
	Loop     string `json:"loop,omitempty"`
	Element  string `json:"element,omitempty"`
	Code     string `json:"code"`
	Value    string `json:"value,omitempty"`
}

var (
	nameFS       = regexp.MustCompile(`^FS_(?:HCFA|UB)_(\d+)_IN_C\.txt$`)
	nameEDIText  = regexp.MustCompile(`^(\d+)_EDI_STATUS_\d{8}\.txt$`)
	name999      = regexp.MustCompile(`^(\d+)_(.+)_999\.999$`)
	name277File  = regexp.MustCompile(`^.+_(\d+)_(?:HCFA|UB)_277ca_\d{8}\.txt$`)
	name277Payer = regexp.MustCompile(`^(\d+)_EDI_STATUS_(?:HCFA|UB)_\d{8}\.277$`)
)

// Read recognises a reply by its content first and its name second.
func Read(name string, body []byte) (*Reply, error) {
	r := &Reply{FileName: name, Kind: "unknown", Outcomes: []Outcome{}}
	for _, re := range []*regexp.Regexp{nameFS, nameEDIText, name999, name277File, name277Payer} {
		if m := re.FindStringSubmatch(name); m != nil {
			r.FileID = m[1]
			switch re {
			case nameEDIText, name277Payer:
				r.From = FromPayer
			default:
				r.From = FromClearinghouse
			}
			break
		}
	}
	if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff")), "ISA") {
		f, err := Parse(body)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return r, r.fromX12(f)
	}
	switch {
	case nameFS.MatchString(name):
		r.Kind = "file_summary"
		r.fileSummary(string(body))
	case nameEDIText.MatchString(name):
		r.Kind = "edi_status"
		r.ediStatus(string(body))
	}
	return r, nil
}

// SubmittedName is our own file name, taken from the name of a 999.
func SubmittedName(replyName string) (fileID, submitted string, ok bool) {
	m := name999.FindStringSubmatch(replyName)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

func (r *Reply) fromX12(f *File) error {
	for _, s := range f.Segments {
		if s[0] == "TA1" {
			r.Kind = "TA1"
			o := Outcome{InterchangeControl: s.At(1), Status: map[string]string{"A": Received, "E": Received, "R": Rejected}[s.At(4)], Codes: []StatusCode{{Category: "TA1", Code: s.At(5)}}}
			if o.Status == "" {
				o.Status = Unclear
			}
			o.Message = "The whole file was " + map[string]string{Received: "received", Rejected: "refused", Unclear: "answered with an unknown code"}[o.Status] + ". Note code " + s.At(5) + "."
			r.Outcomes = append(r.Outcomes, o)
		}
	}
	for _, t := range f.Transactions() {
		switch t.Segments[0].At(1) {
		case "999":
			r.Kind = "999"
			r.read999(t)
		case "277":
			if v := t.Segments[0].At(3); v != "" && !strings.HasPrefix(v, "005010X214") {
				return fmt.Errorf("%s: this 277 is version %s, not a claim acknowledgement", r.FileName, v)
			}
			r.Kind = "277CA"
			r.read277(f, t)
		case "835":
			r.Kind = "835"
		}
	}
	return nil
}

func (r *Reply) read999(t Transaction) {
	if r.From == "" {
		r.From = FromClearinghouse
	}
	group, group9 := "", ""
	cur := -1
	for _, s := range t.Segments {
		switch s[0] {
		case "AK1":
			group = s.At(2)
		case "AK2":
			r.Outcomes = append(r.Outcomes, Outcome{GroupControl: group, SetControl: s.At(2), Status: Unclear, Message: "The 999 gives no result for this claim."})
			cur = len(r.Outcomes) - 1
		case "IK3":
			if cur >= 0 {
				o := &r.Outcomes[cur]
				o.Errors = append(o.Errors, FieldError{Segment: s.At(1), Position: s.At(2), Loop: s.At(3), Code: s.At(4)})
			}
		case "IK4":
			if cur >= 0 && len(r.Outcomes[cur].Errors) > 0 {
				e := &r.Outcomes[cur].Errors[len(r.Outcomes[cur].Errors)-1]
				if e.Element != "" { // a second bad element in the same segment
					r.Outcomes[cur].Errors = append(r.Outcomes[cur].Errors, FieldError{Segment: e.Segment, Position: e.Position, Loop: e.Loop})
					e = &r.Outcomes[cur].Errors[len(r.Outcomes[cur].Errors)-1]
				}
				e.Element, e.Code, e.Value = s.At(1), s.At(3), s.At(4)
			}
		case "IK5":
			if cur < 0 {
				continue
			}
			o := &r.Outcomes[cur]
			switch s.At(1) {
			case "A":
				o.Status, o.Message = Received, "The claim's format was accepted."
			case "E":
				o.Status, o.Message = Received, "The claim's format was accepted, with errors noted."
			case "R", "M", "W", "X":
				o.Status, o.Message = Rejected, "The claim's format was refused."
			}
		case "AK9":
			group9 = s.At(1)
		}
	}
	mine := 0
	for i := range r.Outcomes {
		o := &r.Outcomes[i]
		if o.GroupControl != group {
			continue
		}
		mine++
		if group9 != "A" && group9 != "E" && group9 != "P" && o.Status == Received {
			o.Status, o.Message = Unclear, "The 999 accepts this claim but refuses its group."
		}
	}
	if mine == 0 {
		o := Outcome{GroupControl: group, Status: Unclear, Message: "The 999 answers for the whole group with code " + group9 + "."}
		if group9 == "R" || group9 == "M" || group9 == "W" || group9 == "X" {
			o.Status, o.Message = Rejected, "The whole group was refused."
		} else if group9 == "A" || group9 == "E" {
			o.Status, o.Message = Received, "The whole group's format was accepted."
		}
		r.Outcomes = append(r.Outcomes, o)
	}
}

// Meaning of the claim status categories, shortened from X12's public list.
var categoryStatus = map[string]string{
	"A0": Received, "A1": Received, "A2": Accepted, "A3": Rejected, "A4": Unclear, "A5": Unclear, "A6": Rejected, "A7": Rejected, "A8": Rejected,
}

func (r *Reply) read277(f *File, t Transaction) {
	level, batch := "", ""
	cur := -1
	type votes struct{ codes, actions map[string]bool }
	v := map[int]*votes{}
	open := func(o Outcome) {
		r.Outcomes = append(r.Outcomes, o)
		cur = len(r.Outcomes) - 1
		v[cur] = &votes{map[string]bool{}, map[string]bool{}}
	}
	for _, s := range t.Segments {
		switch s[0] {
		case "HL":
			level, cur = s.At(3), -1
		case "NM1":
			if level == "20" && r.From == "" {
				r.From = FromPayer
				if s.At(1) == "AY" {
					r.From = FromClearinghouse
				}
			}
		case "TRN":
			switch level {
			case "21":
				batch = s.At(2)
			case "PT":
				open(Outcome{ClaimID: s.At(2), BatchRef: batch, Status: Unclear})
			}
		case "REF":
			if level == "PT" && cur >= 0 && s.At(1) == "1K" {
				r.Outcomes[cur].PayerClaimNumber = s.At(2)
			}
		case "STC":
			if (level == "21" || level == "19") && cur < 0 {
				// A verdict on the whole batch or agency matters only when it is a refusal.
				if categoryStatus[f.Part(s.At(1), 1)] == Rejected {
					open(Outcome{BatchRef: batch, Status: Unclear})
				}
			}
			if cur < 0 {
				continue
			}
			o := &r.Outcomes[cur]
			for _, n := range []int{1, 10, 11} {
				if e := s.At(n); e != "" {
					c := StatusCode{f.Part(e, 1), f.Part(e, 2), f.Part(e, 3)}
					o.Codes = append(o.Codes, c)
					v[cur].codes[categoryStatus[c.Category]] = true
				}
			}
			if a := s.At(3); a != "" {
				v[cur].actions[a] = true
			}
			if m := s.At(12); m != "" {
				o.Message = strings.TrimSpace(o.Message + " " + m)
			}
		}
	}
	for i, x := range v {
		o := &r.Outcomes[i]
		switch {
		case x.codes[""] || x.codes[Unclear] || len(x.codes) == 0:
			o.Status = Unclear
		case x.codes[Rejected]:
			o.Status = Rejected
		case x.codes[Accepted]:
			o.Status = Accepted
		default:
			o.Status = Received
		}
		// WQ means accept and U means reject. When it argues with the category, a person looks.
		if (x.actions["U"] && o.Status != Rejected) || (x.actions["WQ"] && o.Status == Rejected) {
			o.Status = Unclear
		}
		// The clearinghouse taking a claim is not the payer taking it, but it is an acceptance of its own.
		if o.Status == Received && r.From == FromClearinghouse && x.actions["WQ"] {
			o.Status = Accepted
		}
		if o.Message == "" {
			o.Message = plain(o.Codes)
		}
	}
}

// Meanings of the status codes this engine can act on or meets often, reworded
// from X12's public claim status code list.
var meaning = map[string]string{
	"19": "it was received", "20": "it was accepted for processing", "33": "the member was not found", "54": "it repeats a claim already processed", "116": "it went to the wrong payer",
	"157": "the sex does not match", "158": "the birth date does not match", "164": "the member number is wrong", "178": "the total charge is wrong", "252": "the authorization number is wrong",
	"254": "the main diagnosis code is wrong", "255": "a diagnosis code is wrong", "400": "the amounts do not add up", "453": "a modifier is wrong", "454": "the service code is wrong", "476": "the units are wrong",
	"500": "a ZIP code is wrong", "501": "a state is wrong", "502": "a city is wrong", "503": "a street address is wrong", "504": "a last name does not match", "505": "a first name does not match",
	"535": "the claim frequency code is wrong", "562": "an NPI is wrong", "718": "it came after the filing deadline",
}

func plain(cs []StatusCode) string {
	said := []string{}
	for _, c := range cs {
		if m := meaning[c.Code]; m != "" {
			said = append(said, m)
		}
	}
	if len(said) == 0 {
		return "Status " + codeList(cs) + "."
	}
	return "The reply says " + strings.Join(said, " and ") + " (" + codeList(cs) + ")."
}

func codeList(cs []StatusCode) string {
	s := []string{}
	for _, c := range cs {
		s = append(s, strings.TrimSuffix(c.Category+":"+c.Code+":"+c.Entity, ":"))
	}
	return strings.Join(s, ", ")
}

// column reads a fixed-width field the way the guide counts it, from 1.
func column(line string, start, length int) string {
	r := []rune(line)
	if start > len(r) {
		return ""
	}
	end := start - 1 + length
	if end > len(r) {
		end = len(r)
	}
	return strings.TrimSpace(string(r[start-1 : end]))
}

func number(s string) bool { _, err := strconv.ParseInt(s, 10, 64); return err == nil }

// fileSummary reads Office Ally's File Summary text report. Rows count only when
// they stand under one of the three headings the guide names.
func (r *Reply) fileSummary(body string) {
	status := Unclear
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r", ""), "\n") {
		up := strings.ToUpper(line)
		if strings.Contains(up, "CLAIM DETAIL") {
			switch {
			case strings.Contains(up, "ACCEPTED"):
				status = Accepted
			case strings.Contains(up, "PENDING"):
				status = Received
			case strings.Contains(up, "ERROR"):
				status = Rejected
			default:
				status = Unclear
			}
			continue
		}
		if !number(column(line, 1, 6)) || !number(column(line, 8, 10)) || len([]rune(line)) < 122 {
			continue
		}
		account := column(line, 122, 20)
		account, _, _ = strings.Cut(account, " ")
		shift := max(0, len(account)-14)
		o := Outcome{ClaimID: account, Status: status, Message: "Listed as " + status + " in the File Summary."}
		if e := column(line, 154+shift, 200); e != "" {
			o.Message += " Office Ally's error text: " + e + "."
		}
		r.Outcomes = append(r.Outcomes, o)
	}
}

// ediStatus reads Office Ally's EDI Status text report, the payer's answers.
func (r *Reply) ediStatus(body string) {
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r", ""), "\n") {
		if !number(column(line, 5, 9)) || !number(column(line, 15, 10)) {
			continue
		}
		o := Outcome{ClaimID: column(line, 27, 14), PayerClaimNumber: column(line, 123, 15), Message: column(line, 153, 255)}
		switch strings.ToUpper(column(line, 143, 8)) {
		case "ACCEPTED":
			o.Status = Accepted
		case "REJECTED":
			o.Status = Rejected
		default:
			o.Status = Unclear
		}
		if o.Message == "" {
			o.Message = "The payer's report says " + o.Status + "."
		}
		r.Outcomes = append(r.Outcomes, o)
	}
}
