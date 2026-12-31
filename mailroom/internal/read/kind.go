package read

import (
	"regexp"
	"strconv"
	"strings"
)

// The kinds of paper the mailroom knows.
const (
	PCS       = "pcs"
	Auth      = "authorization"
	Face      = "face_sheet"
	Statement = "payment_statement"
	Denial    = "denial_letter"
	Records   = "records_request"
	Card      = "insurance_card"
	Check     = "check"
	Legal     = "legal_letter"
	Form      = "signature_form" // the patient, or somebody for the patient, allows billing
	Other     = "other"
)

var Kinds = []string{PCS, Auth, Face, Statement, Denial, Records, Card, Check, Legal, Form, Other}

type clue struct {
	kind   string
	weight float64
	words  []string
}

// clues are phrases that point to a kind of paper. A phrase in a heading
// counts half as much again.
var clues = func() []clue {
	var out []clue
	add := func(kind string, weight float64, phrases ...string) {
		for _, s := range phrases {
			out = append(out, clue{kind, weight, split(s)})
		}
	}
	add(PCS, 5, "physician certification statement", "physicians certification statement", "physician certification", "pcs", "certificate of medical necessity", "certification of medical necessity", "non physician certification statement", "medical necessity certification")
	add(PCS, 2, "bed confined", "medical necessity", "non emergency ambulance", "nonemergency ambulance", "transport by ambulance", "signature of physician", "physician signature", "transport by other means", "medically necessary", "medical reason for ambulance")
	add(PCS, 1, "origin", "destination", "ambulance transport", "ambulance transportation", "i certify", "certifies that", "authorized clinician")
	add(Auth, 5, "prior authorization", "authorization approval", "transportation authorization", "notice of authorization", "preauthorization", "precertification", "authorization notice", "approval notice", "service authorization")
	add(Auth, 3, "authorization no", "auth no", "authorization is valid", "utilization management", "units approved", "authorized units", "has been approved", "approved units", "not a guarantee of payment")
	add(Auth, 1, "expiration date", "effective date", "procedure code", "units", "hcpcs code", "approved")
	add(Face, 5, "face sheet", "facesheet", "admission record", "registration summary", "patient demographics", "patient registration", "admission summary", "patient information sheet", "patient registration form")
	add(Face, 2, "mrn", "medical record no", "med rec no", "admit date", "admission date", "date of admission", "admitting diagnosis", "next of kin", "emergency contact", "attending physician", "primary insurance", "account no")
	add(Face, 1, "ssn", "sex", "marital status", "demographics", "room", "guarantor", "insurance information", "home address")
	add(Statement, 5, "explanation of benefits", "remittance advice", "provider payment statement", "explanation of payment", "remittance statement", "payment voucher", "provider remittance", "claims payment summary", "payment summary")
	add(Statement, 2, "patient owes", "pt resp", "patient share", "patient responsibility", "allowed", "allowed amt", "amount paid", "total paid", "payment amount")
	add(Statement, 1, "billed", "charges", "paid", "check no", "payee")
	add(Denial, 5, "claim denial", "adverse benefit determination", "notice of denial", "denial of payment", "denial notice", "adverse determination", "notice of claim denial", "denial of claim")
	add(Denial, 3, "has been denied", "denial reason", "denial code", "unable to pay", "right to appeal", "appeal rights", "how to appeal", "file your appeal", "amount denied", "been denied", "is denied", "was denied", "written appeal", "cannot pay")
	add(Denial, 1, "appeal", "not covered", "denied", "reason code", "reconsideration", "not medically necessary")
	add(Records, 5, "request for medical records", "medical records request", "additional documentation request", "records request", "request for records", "request for documentation", "records requested", "release of records", "documentation request")
	add(Records, 3, "following records", "documents listed below", "medical records", "copies of the following", "where to send records", "send copies", "following documents", "records must be received", "requested documents")
	add(Records, 1, "patient care report", "run report", "dispatch record", "itemized bill", "records", "case no")
	add(Card, 4, "rxbin", "rxpcn", "rx bin", "rx pcn", "present this card", "group no member id", "submit claims to", "rx group", "rxgrp")
	add(Card, 2, "member id", "subscriber", "group no", "grp", "copay", "office visit", "customer service", "member services", "identification no", "payer id", "ppo", "hmo")
	add(Card, 1, "plan", "effective", "er")
	add(Check, 5, "pay to the order of", "to the order of", "pay exactly", "order of")
	add(Check, 3, "authorized signature", "dollars", "memo", "not negotiable", "void after", "check date")
	add(Legal, 6, "subpoena", "attorneys at law", "attorney at law", "law offices", "law office", "duces tecum", "summons", "preserve evidence", "letter of representation", "you are commanded", "notice of lien", "law firm", "notice of deposition", "litigation hold")
	add(Legal, 3, "plaintiff", "defendant", "firm represents", "our client", "district court", "litigation", "contempt of court", "counsel for", "retained by", "llp", "cause no", "notice of claim", "custodian of records", "attorney", "esq", "lawsuit", "pllc", "legal action", "legal counsel")
	add(Form, 5, "patient signature form", "ambulance billing authorization", "authorization to bill", "billing authorization", "consent to bill", "permission to bill", "assignment of benefits", "signature on file form", "lifetime signature", "authorization for billing", "beneficiary signature form")
	return out
}()

var amountWords = regexp.MustCompile(`(?i)\band\s+(?:no|\d\d)\s*/\s*(?:100|xx)`)

// idea is a thought a page can put in many words. Each counts once however
// often it is said, so a page is sorted by what it is about and not by one
// exact phrase.
type idea struct {
	name string
	re   *regexp.Regexp
}

var ideas = func() []idea {
	var out []idea
	add := func(name, re string) { out = append(out, idea{name, regexp.MustCompile(`(?i)` + re)}) }
	add("ambulance", `\bambulance|\bparamedic|\bEMS\b|\bstretcher|\bnon-?emergency`)
	add("transport", `\btransport|\bpick ?-?up\b|\borigin\b|\bdestination\b`)
	add("necessity", `medical(?:ly)?\s+necess|necessity|contraindicat|bed[- ]?confined|\bstretcher|by (?:any )?other means|cannot (?:sit|be moved|walk|safely)|unsafe|physician'?s? (?:order|certif)`)
	add("certify", `\bcertif(?:y|ies|ication|icate)|\battest|\bphysician'?s?\s+(?:order|statement)`)
	add("doctor signs", `(?:signature|signed)[^.\n]{0,40}(?:physician|clinician|practitioner|professional|doctor|provider)|(?:physician|clinician|practitioner|doctor|provider)'?s?\s+signature|(?:ordering|attending|certifying|treating) (?:physician|doctor|clinician|provider)|my signature|electronically signed`)
	add("authorize", `\bpre-?auth|\bauth(?:oriz\w+)?\b|\bpre-?cert|\bprior approval|\bapproval\b|\breferral\b`)
	add("approved", `\bapproved\b|\bapproval\b|\bcertified (?:days|in total|in full)|\bunits\b|\bqty\b|has been (?:authorized|granted)|not (?:a guarantee|promise)|does not (?:guarantee|promise)`)
	add("code", `\bA0[34]\d\d\b|\bHCPCS|\bCPT\b|procedure code|service code`)
	add("date span", `(?:valid|effective|approved|covers|from)\b[^.]{0,60}?`+DateText+`\s*(?:to|through|thru|until|-|–)\s*`+DateText+`|expir`)
	add("refused", `\bden(?:y|ied|ial|ies)\b|\bdisallow|\breject|not\s+(?:able|going)\s+to\s+pay|unable\s+to\s+pay|cannot\s+(?:pay|be\s+paid)|will\s+not\s+pay|not\s+(?:payable|covered|paid)|not\s+to\s+pay|no\s+payment\s+will|non-?payment|non-?covered|adverse|did\s+not\s+pay|no\s+payment`)
	add("appeal", `\bappeal|\bchallenge|\breconsider|\bredetermin|\bdisput|\bgrievance|disagree|do not agree|second look|another review`)
	add("claim", `\bclaim`)
	add("deny code", `\b(?:CO|PR|OA|PI)\s*[- ]\s*\d{1,3}\b`)
	add("ask", `\bplease\s+(?:send|provide|submit|furnish|forward|return|mail|fax|supply|include)|\bsend\s+(?:us|a|the|copies)|we\s+(?:need|require|request|must have)|\brequest(?:ed|ing)?\b|\bneeded\b|\brequired\b|hand over|items?\s+(?:needed|requested)|return (?:these|the|this)|\b(?:mail|fax|send|bring)\b[^.]{0,30}\b(?:items|records|documents|copies)`)
	add("records", `\brecords?\b|\bdocument(?:s|ation)\b|\bpaperwork\b|\bpapers\b|\bcop(?:y|ies)\s+of`)
	add("paid", `\bpaid\b|\bpayment\b|\bremit`)
	add("statement", `explanation of (?:benefits|payment)|remittance|payment (?:summary|statement|detail|voucher)|claims? (?:paid|payment)|\bpayee\b|pay to\b`)
	add("columns", `\b(?:billed|submitted|charges?|charged)\b[^\n]*\b(?:allowed|approved|covered)\b[^\n]*\b(?:paid|payment)\b`)
	add("owes", `(?:patient|member|pt|mbr|subscriber)\s+(?:owes|resp\w*|share|balance|liability|pays)|co-?ins`)
	add("hospital number", `\bMRN\b|med(?:ical)?\.?\s*rec(?:ord)?\.?\s*(?:no|num|#)|medical record number|\bunit no|\bvisit no|\bencounter\b|\bCSN\b`)
	add("admitted", `\badmi(?:t|ssion|tted)\b|\barrival\b|\bregistration\b|\bfin class|\bdischarge\b|\binpatient\b`)
	add("family", `next of kin|emergency contact|guarantor|\bspouse\b|\bnotify\b|relationship|marital|\bemployer\b|rel\.? to|\breligion\b|\bPCP\b|attending`)
	add("face", `face\s*-?\s*sheet|demographic|patient registration|registration (?:record|summary)|admission record|patient information`)
	add("insurance", `\binsurance\b|\bcoverage\b|\bsubscriber\b|\bpolicy\b|\binsured\b|\bins\b|\bpayer\b`)
	add("member no", `\b(?:member|subscriber|enrollee|insured|identification|policy|card|cert\w*)\s*(?:id|no|num\w*|#)?\b`)
	add("card talk", `rx\s*-?\s*(?:bin|pcn|grp)|\bBIN\b|\bPCN\b|co-?pay|deductible|emergency room|\bER\b|office visit|\bPCP\b|specialist|this card|customer service|member services|provider line|mail claims|submit claims|\bPPO\b|\bHMO\b|\bRx\b`)
	add("group", `\bgroup\b|\bgrp\b`)
	add("pay order", `order\s+of\b|pay\s+to\s+the|\bpay\s+exactly|\bvoid after|not negotiable|\bdollars\b`)
	add("memo", `\bmemo\b|\bauthorized signature|\bcheck\s+(?:no|num|date|#)|\bdisbursement`)
	add("court", `\bsubpoena|\b(?:district|county|superior|supreme|federal|municipal|justice|probate|circuit|state|appeals)\s+court|\bcourt\s+(?:of|at law|order|clerk|reporter|costs)|\b(?:the|of|this)\s+court\b|\bsummons|\bdeposition|\bplaintiff|\bdefendant|\bcause no|\bcase no\.?\s*\d+[- ]?(?:cv|dcv|cr)|\baffidavit|\binterrogator|\bjudge\b|\bcounty of\b|\border to\b|\bcourt orders|\bnotary|\bin the matter of`)
	add("lawyer", `\battorneys?\b|\blaw\s+(?:firm|office|group)|\blawyers?\b|\bLLP\b|\bPLLC\b|\bP\.?C\.?,|\besq\b|\bcounsel\b|\bcounselor|\bparalegal`)
	add("dispute at law", `our client|represent(?:s|ed|ing)?\b[^.]{0,40}(?:client|injur|for|in)|\blitigation|file suit|\blawsuit|\bsue\b|legal action|\blien\b|preserve|\bdemand\b|\bsettlement\b|\bliabilit|\bstatute|\bnegligen|contempt|custodian`)
	add("claims", `\b(?:file|submit|send|make|forward|submission)\b[^.]{0,30}\bclaims?\b|\bclaims agreement|\bfile insurance|\bbill\s+(?:my|any|the|for)\b[^.]{0,30}insur|\bto bill\b|\bbilling\b`)
	add("pays the agency", `\bpa(?:y|id|yments?)\b[^.]{0,80}\b(?:ambulance|supplier|directly|on my behalf|company)\b|\b(?:rights?|request)\b[^.]{0,30}\b(?:payments?|benefits)\b|assign(?:ment)?\s+(?:of\s+)?(?:all\s+|my\s+)?(?:insurance\s+)?benefits|benefits be (?:made|paid)|\baccept (?:its|their|the) payments?\b`)
	add("I allow", `\b(?:request that|authorize|give permission|permission for)\s+(?:payment|the|any|that|my|anyone|release|submission)\b|\bI (?:ask|give|request|authorize|agree|allow|permit|let|assign|consent)\b|\bby signing\b|\bmy (?:insurance|name|plan|behalf)\b|\bauthorization to bill|\bconsent to bill|\bpermission to bill`)
	add("patient signs", `sign(?:ed|s|ature)?\s*\((?:the\s+)?(?:patient|beneficiary|representative)|patient signs\b|(?:patient|beneficiary|member|guardian|representative|resident)(?:'?s)?\s+(?:signature|signed)|signature\s+(?:of|on behalf of)\s+(?:the\s+)?(?:patient|beneficiary|resident|member|guardian|representative|authorized)|sign(?:ing)?\s+(?:for|on behalf of)\s+(?:the\s+)?(?:patient|beneficiary)|\b(?:patient|beneficiary|resident)\s+date(?:$|\W*$|\s+[^o\s])`)
	add("cannot sign", `(?:unable|not able|cannot|could not|can't|incapable|did not|not)\s+(?:to\s+|of\s+)?sign|(?:can|could) (?:the )?patient not sign|no one could sign|related to the patient|(?:crew ?member|crew|emt|paramedic)[^.\n]{0,25}signature|signature of (?:the )?(?:ambulance )?crew|relationship to (?:the )?(?:patient|beneficiary)`)
	return out
}()

// points says how much each idea speaks for each kind.
var points = map[string]map[string]float64{
	PCS:       {"ambulance": 2, "transport": 2, "necessity": 4, "certify": 3, "doctor signs": 4},
	Auth:      {"authorize": 5, "approved": 3, "code": 2, "date span": 3, "ambulance": 0.5, "member no": 0.5},
	Face:      {"hospital number": 4, "admitted": 3, "family": 3, "face": 5, "insurance": 1},
	Statement: {"statement": 4, "columns": 7, "owes": 2, "paid": 2, "claim": 0.5},
	Denial:    {"refused": 5, "appeal": 4, "claim": 1.5, "deny code": 2.5},
	Records:   {"ask": 3.5, "records": 3.5, "claim": 0.5},
	Card:      {"card talk": 4, "member no": 2.5, "group": 2.5, "insurance": 1},
	Check:     {"pay order": 5, "memo": 3, "paid": 0.5},
	Legal:     {"court": 7, "lawyer": 7, "dispute at law": 4},
	Form:      {"claims": 4, "pays the agency": 4, "I allow": 4, "patient signs": 4, "cannot sign": 3},
}

type score map[string]float64

func (p *Page) kinds() score {
	s := score{}
	H := p.Img.Rect.Dy()
	for _, c := range clues {
		best := 0.0
		for i := range p.W {
			n := p.phraseAt(i, c.words)
			if n == 0 {
				continue
			}
			if len(c.words) == 1 && len(c.words[0]) <= 4 && p.W[i].Conf < 0.5 {
				continue
			}
			w := c.weight
			b := p.W[i].Box
			if l := p.Lines[p.line[i]]; l[0] != i && bullet.MatchString(strings.ToLower(p.W[l[0]].Text)) {
				w *= 0.3 // an entry in a list names a paper; it is not that paper
			}
			if w >= 3 && b.Min.Y < H*45/100 && (b.Dy() > p.high*115/100 || strings.ToUpper(p.W[i].Text) == p.W[i].Text) {
				w *= 1.5
			}
			best = max(best, w)
		}
		if c.weight >= 4 { // titles; the ideas below cover the rest
			s[c.kind] = max(s[c.kind], best)
		}
	}
	flat := strings.ReplaceAll(p.Text, "\n", " ")
	has := map[string]bool{}
	for _, x := range ideas {
		t := flat
		if x.name == "columns" {
			t = p.Text
		}
		if !x.re.MatchString(t) {
			continue
		}
		has[x.name] = true
		for k, m := range points {
			s[k] += m[x.name]
		}
	}
	listed := 0
	for _, phs := range recordWords {
	next:
		for _, ph := range phs {
			for i := range p.W {
				if p.phraseAt(i, ph) > 0 {
					listed++
					break next
				}
			}
		}
	}
	if has["ask"] && listed >= 2 { // names several records and asks for something
		s[Records] += 5
		s[PCS] *= 0.6
		s[Denial] *= 0.7
	}
	if has["refused"] && has["appeal"] { // the way to appeal often asks for records too
		s[Records] *= 0.6
		s[Statement] *= 0.6
	}
	if !has["doctor signs"] {
		s[PCS] *= 0.6
	}
	if amountWords.MatchString(flat) {
		s[Check] += 6
	} else {
		s[Check] *= 0.6
	}
	if !has["I allow"] || !has["claims"] && !has["pays the agency"] || !has["patient signs"] && !has["cannot sign"] { // a signed refusal or a privacy notice lets nobody bill
		s[Form] *= 0.3
	} else {
		s[Auth] *= 0.5 // "authorize", "request" and "records" are the patient's words here
		s[Records] *= 0.5
	}
	if !has["hospital number"] && !has["face"] {
		s[Face] *= 0.5
	}
	if !has["columns"] && !has["statement"] {
		s[Statement] *= 0.6
	}
	if len(p.W) > 90 { // nobody prints an essay on a card
		s[Card] *= 0.3
	}
	// A card is small. The same words on a full sheet belong to something else.
	if w, h := p.Img.Rect.Dx(), p.Img.Rect.Dy(); float64(w) < 1.25*float64(h) {
		s[Card] *= 0.35
	} else if !amountWords.MatchString(flat) && (has["member no"] || has["group"]) {
		s[Card] += 3
	}
	return s
}

func (s score) best() (kind string, top, next float64) {
	kind = Other
	for _, k := range Kinds { // fixed order, so ties always fall the same way
		if v := s[k]; v > top {
			kind, top, next = k, v, top
		} else if v > next {
			next = v
		}
	}
	return
}

const sureKind = 7 // points needed before a page can start a document of its own

var (
	pageOf    = regexp.MustCompile(`(?i)\b(?:page|pg|paqe)[.:]?\s*(\d{1,3})\s*(?:of|/|0f)\s*(\d{1,3})\b`)
	faxCover  = regexp.MustCompile(`(?i)fax\s+cover|cover\s+sheet|fax\s+transmittal`)
	idLike    = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9\-]{5,}`)
	dateShape = regexp.MustCompile(`^\d{1,4}[-/]\d{1,2}[-/]\d{1,4}$`)
	phone     = regexp.MustCompile(`^\d{3}-\d{4}$`)
)

// Group is the pages of one document, in reading order.
type Group struct {
	Pages   []*Page
	Kind    string
	Top     float64
	Next    float64
	Scores  score
	Of      int // pages it says it has, 0 when it does not say
	Missing []int
	NoCount bool // a page number is printed and cannot be read
	Loose   bool // holds a page tied to it only by its place in the file
}

type face struct {
	p      *Page
	s      score
	kind   string
	top    float64
	no, of int
	ids    map[string]bool
	head   string
	who    string // the patient named on the page
}

// Canon folds letters and digits that scans confuse, for comparing numbers.
func Canon(s string) string {
	var b strings.Builder
	for _, c := range strings.ToUpper(s) {
		switch c {
		case 'O', 'Q', 'D':
			c = '0'
		case 'I', 'L', '|', '!':
			c = '1'
		case 'S', '$':
			c = '5'
		case 'B':
			c = '8'
		case 'Z':
			c = '2'
		case 'G':
			c = '6'
		}
		if c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

func (p *Page) idSet() map[string]bool {
	out := map[string]bool{}
	for _, w := range idLike.FindAllString(p.Text, -1) {
		n := 0
		for _, c := range w {
			if c >= '0' && c <= '9' {
				n++
			}
		}
		if n >= 5 && !dateShape.MatchString(w) && !phone.MatchString(w) {
			out[Canon(w)] = true
		}
	}
	return out
}

func looksAt(p *Page) face {
	f := face{p: p, ids: map[string]bool{}}
	if len(p.W) == 0 {
		return f
	}
	f.s = p.kinds()
	f.kind, f.top, _ = f.s.best()
	if m := pageOf.FindStringSubmatch(p.Text); m != nil {
		f.no, _ = strconv.Atoi(m[1])
		f.of, _ = strconv.Atoi(m[2])
		if f.no < 1 || f.no > f.of || f.of > 100 {
			f.no, f.of = 0, 0
		}
	}
	f.ids = p.idSet()
	f.head = strings.ToLower(p.headline())
	if v, _, _ := p.pull(fPatient); v.val != nil {
		f.who, _ = v.val.(string)
	}
	return f
}

// headline is the first line of the page: on a letter, who it is from.
func (p *Page) headline() string {
	ws := p.headWords()
	return p.join(ws)
}

func (p *Page) headWords() []int {
	for _, l := range p.Lines {
		letters := 0
		for _, i := range l {
			if p.W[i].Conf > 0.35 {
				for _, c := range p.W[i].Text {
					if c >= 'A' && c <= 'z' {
						letters++
					}
				}
			}
		}
		if letters < 5 {
			continue
		}
		var out []int
		for k, i := range l {
			if k > 0 && p.gapBefore(i) > 3*p.W[i].Box.Dy() {
				break
			}
			out = append(out, i)
		}
		return out
	}
	return nil
}

func (a face) ties(b face) float64 {
	n := 0.0
	for id := range a.ids {
		if b.ids[id] {
			n += 2
		}
	}
	if a.who != "" && strings.EqualFold(a.who, b.who) {
		n += 1.5
	}
	if len(a.head) > 5 && near(strings.ReplaceAll(a.head, " ", ""), strings.ReplaceAll(b.head, " ", "")) {
		n += 0.5
	}
	return n
}

// Sort splits one file into documents. It also reports the pages that carry
// nothing: blank sheets and fax covers.
func Sort(pages []*Page) (groups []*Group, blank, covers []int) {
	var fs []face
	for _, p := range pages {
		if p.Reading == nil || p.Blank || len(p.W) == 0 {
			if p.Reading != nil {
				blank = append(blank, p.No)
			}
			continue
		}
		f := looksAt(p)
		if faxCover.MatchString(p.Text) && f.top < sureKind && len(pages) > 1 {
			covers = append(covers, p.No)
			continue
		}
		fs = append(fs, f)
	}
	type build struct {
		first face
		by    map[int]face // by printed page number
		loose []face
		weak  bool
	}
	var docs []*build
	var rest []face
	for _, f := range fs {
		// A second page of the same letter can look like a letter itself. With
		// the same patient, numbers and kind, it is kept with the first, and a
		// person is told.
		if joined := false; f.no == 0 {
			for _, d := range docs {
				if d.first.kind == f.kind && f.kind != Statement && f.kind != Other && f.ties(d.first) >= 2.5 {
					if f.top > d.first.top { // the fuller page leads
						f, d.first = d.first, f
						d.by = map[int]face{1: d.first}
					}
					d.loose, d.weak, joined = append(d.loose, f), true, true
					break
				}
			}
			if joined {
				continue
			}
		}
		if f.no == 1 || f.no == 0 && f.top >= sureKind {
			docs = append(docs, &build{first: f, by: map[int]face{max(1, f.no): f}})
		} else {
			rest = append(rest, f)
		}
	}
	var alone []face
	for _, f := range rest {
		var best *build
		top, second := 0.0, 0.0
		for _, d := range docs {
			if f.no > 0 && (d.first.of != f.of || hasPage(d.by, f.no)) {
				continue
			}
			s := f.ties(d.first)
			if f.top >= sureKind && f.kind == d.first.kind {
				s += 0.5
			}
			if s > top {
				best, top, second = d, s, top
			} else if s > second {
				second = s
			}
		}
		switch {
		case best != nil && top >= 2 && top > second && f.no > 0:
			best.by[f.no] = f
		case best != nil && top >= 2 && top > second:
			best.loose = append(best.loose, f)
		default:
			alone = append(alone, f)
		}
	}
	for _, f := range alone {
		// With one document in the file and nothing that disagrees, the page is
		// kept with it, and a person is told.
		// A page that names someone else, or carries numbers of its own, is
		// not a stray page of the only document here.
		own := len(docs) == 1 && (f.who != "" && docs[0].first.who != "" && !strings.EqualFold(f.who, docs[0].first.who) ||
			f.no == 0 && len(f.ids) > 0 && f.ties(docs[0].first) < 2)
		if len(docs) == 1 && !own && (f.no == 0 || docs[0].first.of == f.of && !hasPage(docs[0].by, f.no)) {
			docs[0].weak = true
			if f.no > 0 {
				docs[0].by[f.no] = f
			} else {
				docs[0].loose = append(docs[0].loose, f)
			}
			continue
		}
		docs = append(docs, &build{first: f, by: map[int]face{max(1, f.no): f}})
	}
	for _, d := range docs {
		g := &Group{Of: d.first.of, Loose: d.weak, Scores: score{}}
		last := g.Of
		for n := range d.by {
			last = max(last, n)
		}
		for n := 1; n <= last; n++ {
			if f, ok := d.by[n]; ok {
				g.Pages = append(g.Pages, f.p)
				for k, v := range f.s {
					g.Scores[k] = max(g.Scores[k], v)
				}
			} else if g.Of > 0 {
				g.Missing = append(g.Missing, n)
			}
		}
		for _, f := range d.loose {
			g.Pages = append(g.Pages, f.p)
		}
		for _, p := range g.Pages {
			g.NoCount = g.NoCount || g.Of == 0 && p.lonePage()
		}
		g.Kind, g.Top, g.Next = g.Scores.best()
		if g.Top < sureKind {
			g.Kind = Other
		}
		groups = append(groups, g)
	}
	return groups, blank, covers
}

// lonePage finds "Page" at the foot or head of a sheet with no number that
// could be read after it. Part of the document may then be somewhere else.
func (p *Page) lonePage() bool {
	h := p.Img.Rect.Dy()
	for i, w := range p.low {
		b := p.W[i].Box
		if (w != "page" && w != "pg") || b.Min.Y > h/7 && b.Max.Y < h*4/5 {
			continue
		}
		// Standing alone, not in a sentence such as "attach this page to".
		if p.gapBefore(i) < p.high*2 || i+3 < len(p.W) && p.line[i+3] == p.line[i] && p.gapBefore(i+1) < p.high && p.gapBefore(i+3) < p.high {
			continue
		}
		return !pageOf.MatchString(p.Text)
	}
	return false
}

func hasPage(m map[int]face, n int) bool { _, ok := m[n]; return ok }

// IsLegal reports lawyers' or court words on any page, whatever the kind.
func (g *Group) IsLegal() bool { return g.Scores[Legal] >= 6 }
