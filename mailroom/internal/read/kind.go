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
	Other     = "other"
)

var Kinds = []string{PCS, Auth, Face, Statement, Denial, Records, Card, Check, Legal, Other}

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
	add(Face, 5, "face sheet", "facesheet", "admission record", "registration summary", "patient demographics", "patient registration", "admission summary", "patient information sheet", "registration form")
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
	return out
}()

var amountWords = regexp.MustCompile(`(?i)\band\s+(?:no|\d\d)\s*/\s*(?:100|xx)`)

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
		s[c.kind] += best
	}
	if amountWords.MatchString(p.Text) {
		s[Check] += 5
	}
	// A card is small. The same words on a full sheet belong to something else.
	if w, h := p.Img.Rect.Dx(), p.Img.Rect.Dy(); float64(w) < 1.25*float64(h) {
		s[Card] *= 0.35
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

const sureKind = 6 // points needed before a page can start a document of its own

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
		if len(docs) == 1 && (f.no == 0 || docs[0].first.of == f.of && !hasPage(docs[0].by, f.no)) {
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
		g.Kind, g.Top, g.Next = g.Scores.best()
		if g.Top < sureKind {
			g.Kind = Other
		}
		groups = append(groups, g)
	}
	return groups, blank, covers
}

func hasPage(m map[int]face, n int) bool { _, ok := m[n]; return ok }

// IsLegal reports lawyers' or court words on any page, whatever the kind.
func (g *Group) IsLegal() bool { return g.Scores[Legal] >= 6 }
