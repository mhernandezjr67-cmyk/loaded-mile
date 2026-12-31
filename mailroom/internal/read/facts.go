package read

import (
	"image"
	"regexp"
	"strings"
	"time"
)

// Fact is one thing the document says, and where it says it.
type Fact struct {
	Name   string
	Type   string // name, date, money, id, text
	Value  any    // text, or int64 cents
	AsRead string
	Page   *Page
	Box    image.Rectangle   // on the straightened page
	Parts  []image.Rectangle // one for each line, when the value runs over
	Conf   float64
	Guess  bool   // taken from its place on the page, with no label to say what it is
	Again  string // what a second look at the same spot gave: same, different, unread
	Other  any    // the second value when it was different
}

func (f *Fact) Str() string  { s, _ := f.Value.(string); return s }
func (f *Fact) Cents() int64 { n, _ := f.Value.(int64); return n }

type field struct {
	name, typ string
	labels    [][]string
}

func fl(name, typ string, labels ...string) field {
	f := field{name: name, typ: typ}
	for _, l := range labels {
		f.labels = append(f.labels, split(l))
	}
	return f
}

var (
	fPatient  = fl("patient_name", "name", "patient name", "name of patient", "patients name", "patient", "member name", "name of member", "member", "subscriber name", "subscriber", "insured name", "insured", "beneficiary name", "beneficiary", "enrollee", "enrollee name", "claimant", "name", "pt name", "pt", "legal name", "full name", "name of insured", "recipient name", "recipient", "resident name", "resident", "client name", "covered person", "participant", "employee name", "cardholder", "patient legal name", "member name full", "last name first name")
	fDOB      = fl("patient_dob", "date", "date of birth", "dob", "birth date", "birthdate", "patient dob", "born", "d o b", "birth dt", "bdate", "birthday", "date birth", "dob date", "patient date of birth")
	fService  = fl("service_date", "date", "date of service", "service date", "dates of service", "dos", "date of transport", "transport date", "trip date", "date of trip", "run date", "date of call", "incident date", "svc date", "date of svc", "service dates", "trip date time", "date you gave the service", "date service was given", "date of ambulance service", "date of transportation", "service from", "dos from", "date s of service", "transport date time", "date of the service", "date of care", "ambulance date", "date of pickup", "treatment date", "date services provided")
	fAdmit    = fl("admit_date", "date", "admit date", "admission date", "date of admission", "admitted", "date admitted", "adm date", "arrival date", "registration date", "admission date time", "admit date time", "admit dt", "adm dt", "visit date", "encounter date", "date of visit", "reg date", "admitted on", "arrival", "arrival date time", "arrived", "check in date", "date of arrival", "registered")
	fLetter   = fl("letter_date", "date", "letter date", "notice date", "date of notice", "date of letter", "request date", "date of request", "mailing date", "date mailed", "date", "mailed", "issued", "date issued", "mail date", "print date", "notice mailed", "letter dated", "dated", "date of issue", "sent", "date sent")
	fCheckDt  = fl("check_date", "date", "check date", "issue date", "date issued", "date", "dated", "date of check")
	fPayDt    = fl("payment_date", "date", "payment date", "date paid", "paid date", "issue date", "check date", "check issue date", "date", "paid on", "payment issued", "date of payment", "paid", "deposit date", "remit date", "remittance date", "eft date", "check eft date", "payment issue date")
	fClaim    = fl("claim_id", "id", "claim no", "claim id", "provider claim no", "your claim no", "acct no", "account no", "patient control no", "patient account no", "claim", "provider account no", "pt account", "patient acct", "pt acct", "pt acct no", "pt account no", "claim reference", "claim ref", "providers claim no", "provider account", "your account no", "your reference", "your claim", "patient account", "account")
	fPayClaim = fl("payer_claim_number", "id", "our claim no", "payer claim no", "claim control no", "payer claim control no", "icn", "internal control no", "plan claim no", "payers claim no", "plan claim", "health plan claim no", "dcn", "tcn", "carrier claim no", "our claim", "claim control")
	fTrip     = fl("trip_id", "id", "trip no", "trip id", "run no", "incident no", "call no", "run", "trip", "incident", "pcr no", "trip ticket no", "transport no")
	fMember   = fl("member_id", "id", "member id", "member no", "member id no", "subscriber id", "subscriber no", "policy no", "policy id", "insured id", "identification no", "id no", "member identification no", "medicare no", "id", "enrollee id", "health plan id", "policy", "recipient id", "medicaid no", "medicaid id", "mbi", "hicn", "certificate no", "card no", "insureds id", "member", "enrollee no", "subscriber", "medicare id", "insured id no", "plan id", "policy id no", "member id card")
	fGroup    = fl("group_number", "id", "group no", "group", "grp", "grp no", "group id", "employer group", "employer group no", "group plan", "plan group")
	fAuth     = fl("auth_number", "id", "authorization no", "auth no", "prior authorization no", "auth", "authorization", "authorization id", "auth id", "approval no", "certification no", "auth id", "pa no", "reference no", "reference auth no", "auth reference no", "precert no", "pre cert no", "precertification no", "confirmation no", "referral no", "case reference no", "prior auth no", "authorization reference", "authorization code", "pre auth no", "approval code", "approval")
	fFrom     = fl("valid_from", "date", "effective date", "start date", "valid from", "from date", "begin date", "approved from", "effective", "from", "first date", "service from", "approved start", "beginning", "service dates", "dates of service", "approved dates", "valid dates", "coverage dates", "authorized dates", "begins", "authorization dates", "starts", "start")
	fTo       = fl("valid_to", "date", "expiration date", "end date", "valid through", "valid to", "expires", "through", "thru", "approved through", "expiration", "last date", "to", "valid until", "approved end", "ending", "ends", "valid thru", "expires on", "last covered date", "service to", "finish", "end")
	fCode     = fl("service_code", "code", "procedure code", "hcpcs code", "hcpcs", "service", "cpt code", "service code", "code")
	fPayer    = fl("payer_name", "text", "insurance company", "primary payer", "plan name", "payer name", "payer", "insurance", "health plan", "carrier", "primary insurance", "insurer", "insurance name", "insurance plan", "coverage", "coverage 1", "ins 1", "primary coverage", "insurance 1", "primary ins", "ins co", "insurance co", "payor", "primary payor", "insurance plan name", "health insurance", "plan", "company", "financial class", "ins")
	fMRN      = fl("medical_record_number", "id", "mrn", "medical record no", "med rec no", "mr no", "medical record", "record no", "unit no", "hospital no", "med record no", "mr", "patient id", "chart no", "hospital id", "medical record id", "patient no", "med rec")
	fPayNo    = fl("payment_number", "id", "check no", "eft check no", "check eft no", "eft no", "payment no", "trace no", "check", "warrant no", "remittance no", "check trace no", "payment reference", "payment id", "payment ref", "reference", "draft no", "deposit no", "payment control no", "eft trace no", "payment", "voucher no", "check eft", "remittance id")
	fTotal    = fl("total_paid_cents", "money", "total paid", "payment amount", "check amount", "total payment", "net payment", "amount paid", "amount of check", "total amount paid", "amount", "net paid", "total amount", "total payments", "payment total", "amount of payment", "total net payment", "total we paid", "check eft amount", "eft amount", "eft check amount", "total payment amount", "net amount paid", "check total", "total amount", "grand total paid", "paid amount")
	fDenied   = fl("denied_cents", "money", "amount denied", "denied amount", "billed amount denied", "total denied", "billed amount", "amount billed", "charge", "total charge", "charges", "amount", "amount not paid", "not paid", "disallowed", "amount disallowed", "not covered", "charges denied", "submitted charge", "claim amount", "claim total", "amount of claim", "billed", "total billed", "unpaid amount")
	fRef      = fl("reference_number", "id", "reference no", "case no", "ref no", "reference", "ref", "request no", "request id", "cause no", "audit no", "review no", "file no", "our file no", "docket no", "case id", "tracking no", "case", "control no", "our file", "tracking", "request", "ticket no", "letter id", "correspondence id", "inquiry no", "reference id", "audit id", "docket", "matter no", "our reference", "file")
	fOrigin   = fl("origin", "text", "transported from", "pick up location", "pickup location", "origin", "from", "pick up", "pickup", "picked up at", "point of pickup", "sending facility", "transport from", "origin facility", "from facility", "transfer from", "point of origin", "patient picked up from", "pickup address", "leaving from", "from location", "transported from facility", "transport from facility")
	fDest     = fl("destination", "text", "transported to", "destination", "to", "drop off", "drop off location", "dropoff", "receiving facility", "taken to", "delivered to", "transport to", "destination facility", "to facility", "transfer to", "dropped off at", "drop off address", "going to", "to location", "transported to facility", "transport to facility", "receiving hospital", "dropoff location")
	fSigner   = fl("signer_name", "signer", "printed name", "print name", "name printed", "physician name", "name of physician", "name and title", "printed name and title", "name of signer", "ordering physician", "certifying physician", "physician", "attending physician", "printed name and credentials", "name of certifying clinician", "provider name", "name credentials", "doctor", "name print", "clinician name")
	fDue      = fl("due_date", "date", "due date", "response due", "respond by", "reply by", "return by", "due by", "response due date", "deadline", "records due", "due", "appeal by", "appeal deadline", "last day to appeal", "reply due", "records due by", "last day to respond", "please respond by", "answer by", "needed by", "respond no later than", "must be received by", "return no later than", "last day to file", "documents due", "submit by")
	fRelation = fl("signer_relationship", "relation", "relationship to patient", "relationship to beneficiary", "relation to patient", "relationship to the patient", "how are you related to the patient", "related to the patient", "relation to pt", "i am the patients", "relationship", "relation")
	fWhy      = fl("why_patient_could_not_sign", "text", "reason patient is unable to sign", "reason patient unable to sign", "reason patient could not sign", "reason patient did not sign", "why can the patient not sign", "why could the patient not sign", "why can patient not sign", "why the beneficiary cannot sign", "why the patient cannot sign", "why patient cannot sign", "patient could not sign because", "patient cannot sign because", "patient is unable to sign because", "unable to sign because", "reason the patient cannot sign", "reason for not signing", "reason unable to sign", "reason not signed", "the patient cant sign because", "patient cant sign because", "why nobody could sign", "why no one could sign", "pt did not sign due to", "patient did not sign due to", "not signed due to")
	fDecision = fl("decision", "text", "status", "decision", "determination", "outcome", "request status", "auth status", "review outcome", "result")
)

var wanted = map[string][]field{
	PCS:       {fPatient, fDOB, fService, fOrigin, fDest, fTrip, fClaim, fMember, fSigner},
	Auth:      {fPatient, fDOB, fAuth, fMember, fFrom, fTo, fCode, fDecision, fService},
	Face:      {fPatient, fDOB, fMRN, fAdmit, fPayer, fMember},
	Statement: {fPayNo, fPayDt, fTotal},
	Denial:    {fPatient, fDOB, fService, fClaim, fPayClaim, fLetter, fDenied, fMember, fRef, fDue, fTrip},
	Records:   {fPatient, fDOB, fService, fClaim, fPayClaim, fLetter, fRef, fMember, fDue, fTrip},
	Card:      {fPatient, fMember, fGroup},
	Check:     {fPayNo, fCheckDt, fClaim, fTrip, fPayClaim},
	Legal:     {fPatient, fDOB, fService, fLetter, fRef, fClaim, fDue},
	Form:      {fPatient, fDOB, fService, fTrip, fClaim, fMember, fRelation, fWhy, fSigner},
	Other:     {fPatient, fDOB, fService, fClaim, fTrip, fLetter},
}

// Every label known, so a value stops where the next label starts.
var allLabels = func() [][]string {
	seen := map[string]bool{}
	var out [][]string
	add := func(l []string) {
		if k := strings.Join(l, " "); !seen[k] {
			seen[k] = true
			out = append(out, l)
		}
	}
	for _, f := range []field{fPatient, fDOB, fService, fAdmit, fLetter, fCheckDt, fPayDt, fClaim, fPayClaim, fTrip, fMember, fGroup, fAuth, fFrom, fTo, fCode, fPayer, fMRN, fPayNo, fTotal, fDenied, fRef, fOrigin, fDest, fSigner, fDue, fDecision, fRelation, fWhy} {
		for _, l := range f.labels {
			if len(l) > 1 || len(l[0]) > 3 || l[0] == "dob" || l[0] == "mrn" || l[0] == "dos" {
				add(l)
			}
		}
	}
	for _, s := range []string{"sex", "phone", "fax", "ssn", "address", "city", "age", "units", "units approved", "status", "decision", "provider", "payee", "group", "relationship", "account no", "npi", "copay", "plan", "terms", "ambulance service", "attending physician", "street", "emergency contact", "medicare member id", "room", "next of kin", "home address", "payer id", "rxbin", "rxpcn", "subscriber", "arrived by", "admitting diagnosis", "patient share", "patient owes", "date signed", "signature date"} {
		add(split(s))
	}
	return out
}()

// labelAt tells whether a label that stands on its own starts at word i.
func (p *Page) labelAt(i int) bool {
	for _, l := range allLabels {
		if n := p.phraseAt(i, l); n > 0 && p.form(i, n) >= 2 {
			return true
		}
	}
	return false
}

// form scores how much words i..i+n look like a form label and not running text.
func (p *Page) form(i, n int) int {
	s := 0
	e := i + n - 1
	if t := p.W[e].Text; strings.HasSuffix(t, ":") {
		s += 2
	} else if strings.HasSuffix(t, ".") && !strings.EqualFold(t, "no.") && len(t) > 4 {
		s--
	}
	if p.gapBefore(i) > 2*p.W[i].Box.Dy()*8/10 {
		s++
	}
	if e+1 >= len(p.W) || p.gapBefore(e+1) > 2*p.W[e].Box.Dy()*8/10 {
		s++
	}
	return s
}

type valueAt struct {
	words []int
	val   any
}

func (p *Page) parse(typ string, ws []int) (valueAt, bool) {
	none := valueAt{}
	if len(ws) == 0 {
		return none, false
	}
	switch typ {
	case "date":
		for s := 0; s < min(2, len(ws)); s++ {
			for _, n := range []int{3, 1, 2, 4} {
				if s+n <= len(ws) {
					t := p.join(ws[s : s+n])
					if v, ok := ParseDate(t); ok {
						return valueAt{ws[s : s+n], v}, true
					}
					if v, ok := ParseDate(strings.ReplaceAll(t, " ", "")); ok { // "2026- 10- 06"
						return valueAt{ws[s : s+n], v}, true
					}
				}
			}
		}
	case "money":
		for s := 0; s < min(2, len(ws)); s++ {
			for _, n := range []int{1, 2} {
				if s+n <= len(ws) {
					if v, ok := ParseMoney(p.join(ws[s : s+n])); ok {
						return valueAt{ws[s : s+n], v}, true
					}
				}
			}
		}
	case "id":
		for s := 0; s < min(2, len(ws)); s++ {
			if v, ok := ParseID(p.W[ws[s]].Text); ok {
				return valueAt{ws[s : s+1], v}, true
			}
			if s+2 <= len(ws) && len(ws) <= 3 { // a number the reader broke in two
				if v, ok := ParseID(strings.ReplaceAll(p.join(ws[s:s+2]), " ", "")); ok && len(v) >= 6 && !strings.ContainsAny(p.W[ws[s]].Text, "abcdefghijklmnopqrstuvwxyz") {
					return valueAt{ws[s : s+2], v}, true
				}
			}
		}
	case "days":
		for _, w := range ws {
			if d := strings.Trim(p.W[w].Text, "().,;:"); d != "" && strings.Trim(digitFix.Replace(d), "0123456789") == "" {
				return valueAt{[]int{w}, digitFix.Replace(d)}, true
			}
		}
	case "code":
		if t := strings.Trim(p.W[ws[0]].Text, ".,;:"); codeShape.MatchString(t) {
			return valueAt{ws[:1], "A" + zeros.Replace(t[1:])}, true
		}
	case "name", "signer":
		if typ == "signer" { // drop the title after the name
			cut := len(ws)
			for i, w := range ws {
				if i >= 2 && titles[p.low[w]] || i == 1 && titles[p.low[w]] && strings.HasSuffix(p.W[ws[0]].Text, ",") {
					cut = i
					break
				}
			}
			ws = ws[:cut]
		}
		for n := min(5, len(ws)); n >= 2; n-- {
			if v, ok := ParseName(p.join(ws[:n])); ok {
				return valueAt{ws[:n], v}, true
			}
		}
	case "relation":
		for n := min(3, len(ws)); n >= 1; n-- {
			if s := strings.Trim(p.join(ws[:n]), " .,;:|"); kinWords.MatchString(s) {
				return valueAt{ws[:n], s}, true
			}
		}
	case "text":
		s := strings.Trim(p.join(ws), " .,;:|")
		if len(s) >= 3 && !(signWord.MatchString(s) && (len(ws) < 8 || signWord.MatchString(p.W[ws[0]].Text))) && !p.labelAt(ws[0]) {
			return valueAt{ws, s}, true
		}
	}
	return none, false
}

var kinWords = regexp.MustCompile(`(?i)^(?:(?:legal|court[- ]appointed)\s+)?(?:guardian|conservator)$|^(?:grand|step)?-?(?:daughter|son|mother|father|parent|child)(?:[- ]in[- ]law)?$|^(?:wife|husband|spouse|(?:domestic |life )?partner|brother|sister|sibling|aunt|uncle|niece|nephew|cousin|friend|neighbor|caregiver|relative|self|poa|(?:medical )?power of attorney|(?:registered )?nurse|rn|social worker|case manager|administrator|facility (?:staff|nurse|representative))$`)

var titles = map[string]bool{"md": true, "do": true, "np": true, "pa": true, "rn": true, "pac": true, "cns": true, "lvn": true, "lpn": true, "dpm": true}

// right gives the words beside a label, up to a wide gap or the next label.
func (p *Page) right(e int) (ws []int, gap int) {
	for i := e + 1; i < len(p.W) && p.line[i] == p.line[e]; i++ {
		g := p.gapBefore(i)
		if len(ws) == 0 {
			gap = g
		} else if g > 2*p.W[i-1].Box.Dy() && g > p.high*3/2 {
			break
		}
		if p.labelAt(i) {
			break
		}
		ws = append(ws, i)
	}
	return ws, gap
}

// below gives the words under a label, as in a boxed form.
func (p *Page) below(i, e int) []int {
	b := p.W[i].Box
	h := max(b.Dy(), p.high*6/10)
	right := p.W[e].Box.Max.X
	for k := p.line[i] + 1; k < len(p.Lines) && k <= p.line[i]+3; k++ {
		var ws []int
		for _, w := range p.Lines[k] {
			q := p.W[w].Box
			if q.Min.Y < b.Max.Y-h/3 || q.Min.Y > b.Max.Y+h*9/4 {
				continue
			}
			if len(ws) == 0 {
				if q.Min.X < b.Min.X-h || q.Min.X > max(right, b.Min.X+2*h) {
					continue
				}
			} else if p.gapBefore(w) > 2*q.Dy() {
				break
			}
			ws = append(ws, w)
		}
		if len(ws) > 0 {
			return ws
		}
	}
	return nil
}

// above gives the words over a label, as on a signature line.
func (p *Page) above(i int) []int {
	b := p.W[i].Box
	for k := p.line[i] - 1; k >= 0 && k >= p.line[i]-2; k-- {
		var ws []int
		for _, w := range p.Lines[k] {
			q := p.W[w].Box
			if q.Max.Y < b.Min.Y-3*p.high || q.Min.X < b.Min.X-p.high*2 {
				continue
			}
			if len(ws) > 0 && p.gapBefore(w) > 2*q.Dy() {
				break
			}
			ws = append(ws, w)
		}
		if len(ws) > 0 {
			return ws
		}
	}
	return nil
}

// pull finds the best value for one field on one page.
func (p *Page) pull(f field) (best valueAt, top float64, seen bool) {
	for li, l := range f.labels {
		for i := range p.W {
			n := p.phraseAt(i, l)
			if n == 0 || p.longerLabel(i, n, f) {
				continue
			}
			form := p.form(i, n)
			if len(l) == 1 && len(l[0]) <= 4 && form < 2 && !(f.typ == "date" && form == 1) || f.typ == "text" && form < 2 {
				continue
			}
			if f.typ != "date" && f.typ != "money" && f.typ != "code" && form < 1 && !(f.typ == "id" && (len(l) > 1 || l[0] == "reference")) {
				continue
			}
			r, gap := p.right(i + n - 1)
			b := p.below(i, i+n-1)
			rv, rok := p.parse(f.typ, r)
			bv, bok := p.parse(f.typ, b)
			colon := strings.HasSuffix(p.W[i+n-1].Text, ":")
			// When more words follow at once, this is only the front of a longer
			// label that is not known, and what lies below or beyond is not its
			// value. "Date" is not the label in "Date of last review: 11/22".
			if e := i + n; !colon && e < len(p.W) && p.gapBefore(e) < p.high*3/2 && !(rok && rv.words[0] == e) {
				rok, bok = false, false
				continue
			}
			v, ok := rv, rok
			if bok && !colon {
				taller := p.box(b).Dy() > p.box(seq(i, n)).Dy()*115/100
				if !rok || taller && gap > p.high*2 {
					v, ok = bv, true
				}
			} else if bok && !rok && len(r) == 0 && !(f.typ == "text" && p.blankAfter(i+n-1)) {
				v, ok = bv, true
			}
			if ok && f.typ == "id" && form < 1 { // in a sentence: the number must follow at once and be long
				t, _ := v.val.(string)
				ok = v.words[0] == i+n && len(strings.Trim(t, "ABCDEFGHIJKLMNOPQRSTUVWXYZ-")) >= 5
			}
			if !ok && f.typ == "signer" { // the name often stands on a line above its label
				if v, ok = p.parse(f.typ, p.above(i)); ok && len(v.words) == 0 {
					ok = false
				}
			}
			if !ok {
				// The label is there and what follows it cannot be read. One-word
				// labels are too common in running text to count.
				if form >= 2 && (len(l) > 1 || l[0] == "dob" || l[0] == "mrn" || l[0] == "group" || l[0] == "grp") && f.typ != "text" && f.typ != "signer" {
					seen = true
				}
				continue
			}
			s := 1 + float64(form)*0.5 - float64(li)*0.04 + p.conf(v.words)*0.3 - float64(p.line[i])*0.002
			if len(l) > 1 {
				s += 0.4
			}
			if s > top {
				best, top = v, s
			}
		}
	}
	return best, top, seen
}

// blankAfter says whether an empty line to write on follows a word. Then the answer
// was left out, and the words underneath belong to something else.
func (p *Page) blankAfter(w int) bool {
	b := p.W[w].Box
	for _, r := range p.Rules {
		if r.Min.X > b.Max.X-p.high && r.Min.X < b.Max.X+4*p.high && r.Min.Y > b.Min.Y && r.Min.Y < b.Max.Y+p.high {
			return true
		}
	}
	return false
}

func seq(i, n int) []int {
	out := make([]int, n)
	for k := range out {
		out[k] = i + k
	}
	return out
}

// longerLabel guards "patient" against matching inside "patient signature" or
// "date" inside "date of birth": some longer known label covers these words.
func (p *Page) longerLabel(i, n int, own field) bool {
	for _, l := range allLabels {
		mine := false
		for _, o := range own.labels {
			if len(o) == len(l) && strings.Join(o, " ") == strings.Join(l, " ") {
				mine = true
			}
		}
		if mine {
			continue
		}
		for s := max(0, i-3); s <= i; s++ {
			if m := p.phraseAt(s, l); m > 0 && s+m >= i+n && m > n {
				return true
			}
		}
	}
	return false
}

func (p *Page) fact(name, typ string, v valueAt) *Fact {
	f := &Fact{Name: name, Type: typ, Value: v.val, AsRead: p.join(v.words), Page: p, Box: p.box(v.words), Conf: p.conf(v.words)}
	// A value that runs onto a second line is pointed to by its longer part. A
	// box around both would take in half the paragraph.
	for a := 0; a < len(v.words); {
		b := a + 1
		for b < len(v.words) && p.line[v.words[b]] == p.line[v.words[a]] {
			b++
		}
		f.Parts = append(f.Parts, p.box(v.words[a:b]))
		a = b
	}
	if len(f.Parts) < 2 {
		f.Parts = nil
	}
	for i, r := range f.Parts {
		if i == 0 || r.Dx() > f.Box.Dx() {
			f.Box = r
		}
	}
	return f
}

func denyGroup(s string) string {
	s = strings.ToUpper(s)
	switch {
	case s[0] == 'C':
		return "CO"
	case s == "PR":
		return "PR"
	case s[0] == 'P':
		return "PI"
	}
	return "OA"
}

// Expected lists the facts each kind of paper usually carries. One that was
// not found is named in the output, so a gap is never silent.
var Expected = map[string][]string{
	PCS:       {"patient_name", "patient_dob", "service_date", "origin", "destination", "signature_date"},
	Auth:      {"patient_name", "auth_number", "member_id", "valid_from", "valid_to", "service_code", "payer_name"},
	Face:      {"patient_name", "patient_dob", "medical_record_number", "admit_date", "facility_name", "payer_name", "member_id"},
	Statement: {"payer_name", "payment_number", "payment_date", "total_paid_cents"},
	Denial:    {"payer_name", "patient_name", "claim_id", "service_date", "letter_date", "denial_code", "denied_cents"},
	Records:   {"requester_name", "patient_name", "service_date", "letter_date", "reference_number"},
	Card:      {"patient_name", "payer_name", "member_id", "group_number"},
	Check:     {"payer_name", "payment_number", "check_date", "amount_cents", "amount_in_words_cents", "claim_id"},
	Legal:     {"patient_name", "service_date", "letter_date", "sender_name"},
	Form:      {"patient_name", "patient_dob", "service_date", "signature_date"},
}

// Sheet is what one document says.
type Sheet struct {
	*Group
	Facts      map[string]*Fact
	Order      []string
	Sign       *Signature
	SignedBy   string   // on a signature form: patient, representative or crew
	WhoUnsure  bool     // the label did not say plainly who signs there
	Signers    []Signer // everybody a signature form has a place for
	Deadline   *Deadline
	Others     []*Deadline
	Items      []Item
	Everything bool
	Rows       []*Row
	Unread     []string // facts whose label is there but whose value cannot be read
	NoTable    bool
}

func (s *Sheet) Put(f *Fact) {
	if f == nil {
		return
	}
	if f.Name == "signer_relationship" || f.Name == "why_patient_could_not_sign" { // the same with or without a capital
		if v, ok := f.Value.(string); ok && v != "" {
			f.Value = strings.ToUpper(v[:1]) + v[1:]
		}
	}
	if _, ok := s.Facts[f.Name]; !ok {
		s.Order = append(s.Order, f.Name)
	}
	s.Facts[f.Name] = f
}

func (s *Sheet) Get(name string) *Fact { return s.Facts[name] }

// Known is what the trip list lets the reader recognize without a label.
type Known struct {
	Payers []string
	// IDs maps a folded number to the kind of number it is.
	IDs map[string]string
	// Names maps "first last", letters only, to the name as listed.
	Names map[string]string
}

var (
	validText  = regexp.MustCompile(`(?i)(` + DateText + `)\s*(?:through|thru|to|until|and|-|–|—)\s*(` + DateText + `)`)
	fileText   = regexp.MustCompile(`(?i)\b(?:cause|case|docket|file|matter)?\s*no\.?\s*:?\s*(\d[\w-]{5,20})`)
	eSigned    = regexp.MustCompile(`(?i)(?:electronically|digitally|e-?)\s*signed\s+by:?\s+([^\n]{4,60}?)\s+(?:on\s+)?(` + DateText + `)`)
	chargeWord = regexp.MustCompile(`(?i)claim|charge|bill|amount|denied|total|for`)
	datedText  = regexp.MustCompile(`(?i)\b(?:issued|dated|date|entered)\b:?\s*(?:on\s+)?(` + DateText + `)`)
	aboutText  = regexp.MustCompile(`(?i)(?:claim (?:for|of)|represents|records (?:of|for)|family of|client,?|for)\s+([A-Z][A-Za-z'\-]+(?:\s+[A-Z]\.?)?\s+[A-Z][A-Za-z'\-]+)\s*(?:,|\.|for injuries|date|born|who)`)
)

// Extract pulls the facts for the kind of paper this is.
func Extract(g *Group, k Known) *Sheet {
	s := &Sheet{Group: g, Facts: map[string]*Fact{}}
	first := g.Pages[0]
	for _, f := range wanted[g.Kind] {
		top := 0.0
		var hit *Fact
		blank := false
		for n, p := range g.Pages {
			v, sc, seen := p.pull(f)
			if seen && n == 0 {
				blank = true
			}
			if sc > 0 {
				if sc -= float64(n) * 0.6; sc > top {
					top, hit = sc, p.fact(f.name, f.typ, v)
				}
			}
		}
		if hit == nil && blank {
			s.Unread = append(s.Unread, f.name)
		}
		s.Put(hit)
	}
	if f := s.Get("patient_dob"); f != nil && f.Str() > time.Now().Format(Day) {
		// "32" on a birth date is 1932.
		if t, err := time.Parse(Day, f.Str()); err == nil {
			f.Value = t.AddDate(-100, 0, 0).Format(Day)
		}
	}
	s.running(g)
	s.spot(g, k)
	s.payer(first, k)
	if f := s.Get("denied_cents"); f != nil && f.Cents() == 0 { // nothing is ever denied for nothing
		delete(s.Facts, "denied_cents")
		s.Unread = append(s.Unread, "denied_cents")
	}
	s.spotName(g, k)
	if g.Kind == Card && s.Get("patient_name") == nil {
		s.Put(first.loneName())
	}
	switch g.Kind {
	case Check:
		s.check(first)
	case Statement:
		s.table(g)
	case Records:
		s.items(g)
	}
	if g.Kind == Denial || g.Kind == Records || g.Kind == Legal {
		if s.Get("letter_date") == nil {
			s.Put(first.topDate())
		}
	}
	s.sign(g)
	return s
}

var (
	kinText = regexp.MustCompile(`(?i)\b(?:I am|[l1|]\s?am) the (?:patient|beneficiary)'?s?:?\s+([a-z-]+(?:\s+[a-z-]+){0,2}?)(?:\s+(?:and|who)\b|\s*[,.])`)
	whyText = regexp.MustCompile(`(?i)(?:unable to|not able to|cannot|can'?t|could not|did not) sign(?:[^.:]{0,20}(?:because|due to|:)|[^.:]{0,60}\.\s*Reason:)\s*:?\s*([^.:]{4,80}?)\s*(?:\.|$)`)
)

// running reads facts out of sentences.
func (s *Sheet) running(g *Group) {
	for _, p := range g.Pages {
		if g.Kind == Auth {
			if m := validText.FindStringSubmatchIndex(strings.ReplaceAll(p.Text, "\n", " ")); m != nil {
				for i, n := range []string{"valid_from", "valid_to"} {
					ws := p.span(m[2+2*i], m[3+2*i])
					if v, ok := ParseDate(p.Text[m[2+2*i]:m[3+2*i]]); ok {
						s.Put(p.fact(n, "date", valueAt{ws, v}))
					}
				}
			}
		}
		if s.Get("reference_number") == nil && g.Kind == Legal {
			if m := fileText.FindStringSubmatchIndex(p.Text); m != nil {
				if v, ok := ParseID(p.Text[m[2]:m[3]]); ok {
					s.Put(p.fact("reference_number", "id", valueAt{p.span(m[2], m[3]), v}))
				}
			}
		}
		if s.Get("service_code") == nil && g.Kind == Auth {
			for i, w := range p.W {
				if codeShape.MatchString(strings.Trim(w.Text, ".,;:")) {
					v, _ := p.parse("code", []int{i})
					s.Put(p.fact("service_code", "code", v))
					break
				}
			}
		}
		if g.Kind == Denial && s.Get("denial_code") == nil {
			if m := denyShape.FindStringSubmatchIndex(p.Text); m != nil {
				grp := denyGroup(p.Text[m[2]:m[3]])
				s.Put(p.fact("denial_code", "code", valueAt{p.span(m[0], m[1]), grp + "-" + digitFix.Replace(p.Text[m[4]:m[5]])}))
			}
		}
		if s.Get("patient_name") == nil && (g.Kind == Legal || g.Kind == Denial || g.Kind == Records || g.Kind == Other) {
			flat := strings.ReplaceAll(p.Text, "\n", " ")
			for _, m := range aboutText.FindAllStringSubmatchIndex(flat, -1) {
				if v, ok := ParseName(flat[m[2]:m[3]]); ok {
					s.Put(p.fact("patient_name", "name", valueAt{p.span(m[2], m[3]), v}))
					break
				}
			}
		}
		if g.Kind == Form {
			flat := strings.ReplaceAll(p.Text, "\n", " ")
			if m := kinText.FindStringSubmatchIndex(flat); m != nil && s.Get("signer_relationship") == nil {
				if v, ok := p.parse("relation", p.span(m[2], m[3])); ok {
					s.Put(p.fact("signer_relationship", "relation", v))
				}
			}
			if m := whyText.FindStringSubmatchIndex(flat); m != nil {
				ws := p.span(m[2], m[3])
				for i := 1; i < len(ws); i++ { // it runs on only from a line that is full
					if p.line[ws[i]] != p.line[ws[i-1]] && p.W[ws[i-1]].Box.Max.X < p.Img.Rect.Dx()*8/10 {
						ws = ws[:i]
						break
					}
				}
				if len(ws) == 0 || signWord.MatchString(p.join(ws)) {
					continue // the blank is empty, and this is the next caption
				}
				if lab := p.span(m[0], m[2]); len(lab) > 0 {
					if n := lab[len(lab)-1]; n != ws[0] && p.line[n] != p.line[ws[0]] && p.W[n].Box.Max.X < p.Img.Rect.Dx()*7/10 {
						continue // nothing beside the label, so the words further down are not an answer to it
					}
				}
				s.Put(p.fact("why_patient_could_not_sign", "text", valueAt{ws, strings.Trim(p.join(ws), " .,;:|")}))
			}
		}
		if s.Get("denied_cents") == nil && g.Kind == Denial {
			for i, w := range p.W {
				if v, ok := ParseMoney(w.Text); ok && v > 0 {
					f := p.fact("denied_cents", "money", valueAt{[]int{i}, v})
					f.Guess = i == 0 || !chargeWord.MatchString(p.join(seq(max(0, i-6), min(i, 6))))
					s.Put(f)
					break
				}
			}
		}
	}
	// Court papers give the date of care in a sentence.
	if s.Get("service_date") == nil && g.Kind == Legal {
		p := g.Pages[0]
		flat := strings.ReplaceAll(p.Text, "\n", " ")
		if m := regexp.MustCompile(`(?i)(?:care|sustained|records|injured|accident|transport\w*|treat\w*|incident|collision)\s+(?:\w+\s+)?(?:on|from|of)\s+(` + DateText + `)`).FindStringSubmatchIndex(flat); m != nil {
			if v, ok := ParseDate(flat[m[2]:m[3]]); ok {
				s.Put(p.fact("service_date", "date", valueAt{p.span(m[2], m[3]), v}))
			}
		}
	}
}

// spot recognizes numbers from the trip list wherever they are printed.
func (s *Sheet) spot(g *Group, k Known) {
	found := map[string]*Fact{}
	many := map[string]bool{}
	for _, p := range g.Pages {
		for i, w := range p.W {
			v, ok := ParseID(w.Text)
			if !ok || len(v) < 6 {
				continue
			}
			c := Canon(v)
			name := k.IDs[c]
			if name == "" {
				continue
			}
			if o := found[name]; o != nil && Canon(o.Str()) != c {
				many[name] = true
				continue
			}
			if found[name] == nil {
				found[name] = p.fact(name, "id", valueAt{[]int{i}, v})
			}
		}
	}
	for _, name := range []string{"claim_id", "trip_id", "payer_claim_number", "auth_number", "member_id"} {
		f := found[name]
		if f == nil || many[name] || g.Kind == Statement || g.Kind == Card && name != "member_id" {
			continue
		}
		have := s.Get(name)
		if have == nil || k.IDs[Canon(have.Str())] != name {
			s.Put(f)
		}
	}
}

// spotName finds a patient from the trip list by name, when no label or
// sentence gave one. Two different patients on one paper settle nothing.
func (s *Sheet) spotName(g *Group, k Known) {
	if s.Get("patient_name") != nil || g.Kind == Statement {
		return
	}
	var hit *Fact
	for _, p := range g.Pages {
		flat := squeezeMap(p)
		for i := range p.W {
			for n := 2; n <= 3 && i+n <= len(p.W); n++ {
				if p.line[i+n-1]-p.line[i] > 1 {
					break
				}
				a, b := flat[i], flat[i+n-1]
				if len(a) < 2 || len(b) < 2 || n == 3 && len(flat[i+1]) != 1 && len(b) != 1 {
					continue
				}
				name := k.Names[a+" "+b]
				if name == "" { // "Last, First" and "Last, First M"
					name = k.Names[flat[i+1]+" "+a]
				}
				if name == "" {
					continue
				}
				if hit != nil && hit.Str() != name {
					return
				}
				if hit == nil {
					hit = p.fact("patient_name", "name", valueAt{seq(i, n), name})
					if v, ok := ParseName(hit.AsRead); ok {
						hit.Value = v
					}
				}
			}
		}
	}
	s.Put(hit)
}

func squeezeMap(p *Page) []string {
	out := make([]string, len(p.W))
	for i, w := range p.W {
		out[i] = strings.TrimFunc(squeeze(w.Text), func(r rune) bool { return r >= '0' && r <= '9' })
	}
	return out
}

// Dates lists every date printed on the paper.
func (s *Sheet) Dates() []*Fact {
	var out []*Fact
	for _, p := range s.Pages {
		flat := strings.ReplaceAll(p.Text, "\n", " ")
		for _, m := range anyDate.FindAllStringIndex(flat, -1) {
			if v, ok := ParseDate(flat[m[0]:m[1]]); ok {
				out = append(out, p.fact("", "date", valueAt{p.span(m[0], m[1]), v}))
			}
		}
	}
	return out
}

func squeeze(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// payer names who sent it, from a label, a payer in the trip list, or the
// letterhead.
func (s *Sheet) payer(p *Page, k Known) {
	name := ""
	switch s.Kind {
	case Auth, Statement, Denial, Card, Check:
		name = "payer_name"
	case Records:
		name = "requester_name"
	case Legal:
		name = "sender_name"
	case Face:
		name = "facility_name"
	default:
		return
	}
	head := p.headWords()
	if s.Kind == Face {
		if len(head) > 0 {
			s.Put(p.fact(name, "text", valueAt{head, strings.Trim(p.join(head), " .,;:|")}))
		}
		if f := s.Get("payer_name"); f != nil {
			f.Value = knownPayer(f.Str(), k)
		}
		if f := s.Get("payer_name"); f == nil || !isPayer(f.Str(), k) {
			if ws, py := p.anyPayer(k, len(p.Lines)); ws != nil {
				s.Put(p.fact("payer_name", "text", valueAt{ws, py}))
			}
		}
		return
	}
	if name == "payer_name" || name == "requester_name" {
		// A payer from the trip list, high on the page.
		if ws, py := p.anyPayer(k, 6); ws != nil {
			s.Put(p.fact(name, "text", valueAt{ws, py}))
			return
		}
	}
	if len(head) > 0 {
		s.Put(p.fact(name, "text", valueAt{head, strings.Trim(p.join(head), " .,;:|")}))
	}
}

func isPayer(s string, k Known) bool {
	for _, py := range k.Payers {
		if py == s {
			return true
		}
	}
	return false
}

// anyPayer finds the first payer from the trip list in the top lines.
func (p *Page) anyPayer(k Known, lines int) ([]int, string) {
	for _, l := range p.Lines[:min(len(p.Lines), lines)] {
		for a := range l {
			for n := 2; n <= 4 && a+n <= len(l); n++ {
				got := squeeze(p.join(l[a : a+n]))
				for _, py := range k.Payers {
					if want := squeeze(py); got != "" && edits(got, want, 2) <= 2 {
						return l[a : a+n], py
					}
				}
			}
		}
	}
	return nil, ""
}

func knownPayer(s string, k Known) string {
	for _, py := range k.Payers {
		if edits(squeeze(s), squeeze(py), 2) <= 2 {
			return py
		}
	}
	return s
}

// loneName finds a line that is nothing but a person's name, as many cards
// print it.
func (p *Page) loneName() *Fact {
	for _, l := range p.Lines {
		for a := 0; a < len(l); {
			b := a + 1
			for b < len(l) && p.gapBefore(l[b]) < 2*p.W[l[b]].Box.Dy() {
				b++
			}
			if b-a >= 2 && b-a <= 4 && p.conf(l[a:b]) > 0.5 {
				if v, ok := ParseName(p.join(l[a:b])); ok {
					return p.fact("patient_name", "name", valueAt{l[a:b], v})
				}
			}
			a = b
		}
	}
	return nil
}

// topDate is an unlabelled date above the body of a letter.
func (p *Page) topDate() *Fact {
	flat := strings.ReplaceAll(p.Text, "\n", " ")
	if m := datedText.FindStringSubmatchIndex(flat); m != nil {
		if v, ok := ParseDate(flat[m[2]:m[3]]); ok {
			return p.fact("letter_date", "date", valueAt{p.span(m[2], m[3]), v})
		}
	}
	lim := p.Img.Rect.Dy() * 40 / 100
	for _, m := range anyDate.FindAllStringIndex(p.Text, -1) {
		ws := p.span(m[0], m[1])
		if len(ws) == 0 || p.box(ws).Min.Y > lim {
			continue
		}
		l := p.Lines[p.line[ws[0]]]
		if dueBy.MatchString(flat[max(0, m[0]-20):m[1]]) || len(l) > len(ws)+3 { // inside a sentence
			continue
		}
		if ws[0] > 0 && p.line[ws[0]-1] == p.line[ws[0]] && p.gapBefore(ws[0]) < p.high*2 && p.low[ws[0]-1] != "date" && p.low[ws[0]-1] != "dated" && p.low[ws[0]-1] != "issued" {
			continue
		}
		if v, ok := ParseDate(p.Text[m[0]:m[1]]); ok {
			return p.fact("letter_date", "date", valueAt{ws, v})
		}
	}
	return nil
}

// check reads the parts of a check that carry no label.
func (s *Sheet) check(p *Page) {
	stub := p.Img.Rect.Dy()
	if c, ws, ok := p.AmountInWords(); ok {
		s.Put(p.fact("amount_in_words_cents", "money", valueAt{ws, c}))
		if p.Img.Rect.Dy() > p.Img.Rect.Dx() {
			stub = p.box(ws).Max.Y + p.Img.Rect.Dx()*18/100
		}
	}
	type cand struct {
		i int
		v int64
	}
	var best *cand
	for i, w := range p.W {
		if v, ok := ParseMoney(w.Text); ok && w.Box.Min.Y < stub {
			if best == nil || w.Box.Min.X > p.W[best.i].Box.Min.X {
				best = &cand{i, v}
			}
		}
	}
	if best != nil {
		s.Put(p.fact("amount_cents", "money", valueAt{[]int{best.i}, best.v}))
	}
	if s.Get("check_date") == nil { // often printed with no label
		flat := strings.ReplaceAll(p.Text, "\n", " ")
		for _, m := range anyDate.FindAllStringIndex(flat, -1) {
			ws := p.span(m[0], m[1])
			if v, ok := ParseDate(flat[m[0]:m[1]]); ok && len(ws) > 0 && p.box(ws).Max.Y < stub {
				s.Put(p.fact("check_date", "date", valueAt{ws, v}))
				break
			}
		}
	}
	// The check number stands alone in the top right corner.
	W, H := p.Img.Rect.Dx(), min(p.Img.Rect.Dy(), p.Img.Rect.Dx()*45/100)
	var no *Fact
	for i, w := range p.W {
		if w.Box.Min.X > W*65/100 && w.Box.Min.Y < H*30/100 {
			if v, ok := ParseID(w.Text); ok && len(v) >= 3 && strings.Trim(v, "0123456789") == "" {
				no = p.fact("payment_number", "id", valueAt{[]int{i}, v})
				break
			}
		}
	}
	if no != nil {
		s.Put(no)
	}
}
