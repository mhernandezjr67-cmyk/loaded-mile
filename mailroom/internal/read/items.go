package read

import (
	"image"
	"regexp"
	"strings"
	"unicode"
)

// Item is one record someone asked for. Type is empty when it is not a kind
// of record the mailroom knows.
type Item struct {
	Type string
	Fact *Fact
}

// RecordNames is what each kind of record is called in a reply.
var RecordNames = map[string]string{
	"patient_care_report":     "Patient care report",
	"dispatch_record":         "Dispatch record",
	"physician_certification": "Physician certification statement",
	"signature_form":          "Patient signature form",
	"itemized_bill":           "Itemized bill",
	"claim_form":              "Claim form",
	"mileage_log":             "Mileage log",
	"crew_certifications":     "Crew certifications",
	"ecg_strips":              "ECG strips",
	"hospital_face_sheet":     "Hospital face sheet",
}

var recordWords = func() map[string][][]string {
	in := map[string][]string{
		"patient_care_report":     {"patient care report", "patient care record", "run report", "run sheet", "trip report", "ambulance report", "pcr", "epcr", "trip sheet", "ambulance trip record", "prehospital care report"},
		"dispatch_record":         {"dispatch record", "dispatch log", "dispatch times", "cad", "cad report", "dispatch report", "dispatch notes", "call for service record"},
		"physician_certification": {"physician certification", "physicians certification", "pcs form", "pcs", "certificate of medical necessity", "certification statement"},
		"signature_form":          {"signature form", "assignment of benefits", "signature page", "beneficiary signature", "patient signature", "authorization of benefits"},
		"itemized_bill":           {"itemized bill", "itemized statement", "itemized billing", "itemized charges", "itemized invoice", "billing statement", "statement of charges"},
		"claim_form":              {"claim form", "cms 1500", "cms1500", "hcfa 1500", "copy of the claim"},
		"mileage_log":             {"mileage log", "odometer", "mileage records", "mileage record", "loaded mileage", "mileage documentation"},
		"crew_certifications":     {"crew certifications", "crew licenses", "crew credentials", "emt and paramedic", "paramedic certifications", "crew licensure", "crew certification", "personnel certifications"},
		"ecg_strips":              {"ecg", "ekg", "monitor strips", "rhythm strips", "cardiac strips", "12 lead"},
		"hospital_face_sheet":     {"face sheet", "facesheet"},
	}
	out := map[string][][]string{}
	for k, v := range in {
		for _, s := range v {
			out[k] = append(out[k], split(s))
		}
	}
	return out
}()

var (
	askCue     = regexp.MustCompile(`(?i)(?:send|mail|fax|bring|provide|give|furnish|return)\b[^.]{0,30}\b(?:these|following|below|listed)\b|(?:items|records|documents)\s+below|following\s+(?:records|documents|items|documentation|information)|listed\s+below|records\s+requested|documents\s+requested|check\s+all|send\s+(?:us\s+)?(?:a\s+)?cop(?:y|ies)|please\s+(?:send|provide|submit|furnish|forward)|we\s+(?:need|require)|items\s+(?:requested|needed)|requested\s+(?:records|documents|items)`)
	everything = regexp.MustCompile(`(?i)\b(?:any\s+and\s+all|all\s+(?:medical\s+|available\s+|of\s+the\s+)?(?:records|documents|documentation)|complete\s+(?:medical\s+)?(?:record|chart|file)|entire\s+(?:record|file|chart))\b`)
	doNot      = regexp.MustCompile(`(?i)\bdo\s+not\b|\bnot\s+(?:needed|required|necessary)\b|\bno\s+need\b|\bdon.?t\b`)
	bullet     = regexp.MustCompile(`^(?:[-•*«»+·o¢e©®—–=~]|\(?\d{1,2}[.)]|\(?[a-z][.)]|\[.?\]|\(.?\)|[oO0])$`)
)

// items lists the records asked for, reading ticked boxes when the paper is a
// form with boxes.
func (s *Sheet) items(g *Group) {
	got := map[string]bool{}
	for _, p := range g.Pages {
		if pageTwo(p, g) {
			continue // the asking is on the first page; later pages say how to send
		}
		start := -1
		for k, l := range p.Lines {
			t := p.join(l)
			if m := everything.FindString(t); m != "" && !doNot.MatchString(t) {
				s.Everything = true
			}
			if start < 0 && askCue.MatchString(t) && k > 1 {
				start = k
			}
		}
		if start < 0 {
			continue
		}
		left := p.W[p.Lines[start][0]].Box.Min.X
		cueEnd := 0
		if m := askCue.FindStringIndex(p.join(p.Lines[start])); m != nil {
			cueEnd = p.off[p.Lines[start][0]] + m[0]
		}
		type entry struct {
			line        int
			typ         string
			words       []int
			boxed, tick bool
		}
		var es []entry
		boxes := 0
		inList := false
		for k := start; k < len(p.Lines); k++ {
			l := p.Lines[k]
			t := p.join(l)
			if doNot.MatchString(t) {
				inList = false
				continue
			}
			if len(es) > 0 && (p.box(l).Min.Y > p.box(es[len(es)-1].words).Max.Y+p.high*5 || within.MatchString(t) || dueBy.MatchString(t)) {
				break
			}
			var hits []entry
			for typ, phs := range recordWords {
				for _, ph := range phs {
					done := false
					for _, i := range l {
						if p.off[i] < cueEnd {
							continue // before the asking starts
						}
						if n := p.phrase(i, ph, true); n > 0 {
							hits = append(hits, entry{line: k, typ: typ, words: seq(i, n)})
							done = true
							break
						}
					}
					if done {
						break
					}
				}
			}
			// The line's own first word, past any bullet or box.
			body := -1
			for _, i := range l {
				if !bullet.MatchString(strings.ToLower(p.W[i].Text)) && len(p.low[i]) >= 3 {
					body = i
					break
				}
			}
			indented := body >= 0 && p.W[body].Box.Min.X > left+p.high*2
			if len(hits) == 0 {
				if indented && k > start && inList && len(l) <= 9 {
					es = append(es, entry{line: k, words: from(l, body)})
				} else if k > start && len(es) > 0 && !indented {
					break
				}
				inList = inList || k == start || len(es) > 0
				continue
			}
			inList = true
			whole := indented && len(hits) == 1
			for _, h := range hits {
				if whole {
					h.words = from(l, body)
				}
				es = append(es, h)
			}
		}
		if len(es) > 0 && es[0].line == start {
			// The records are named in a sentence. Every part of it must be one the
			// mailroom knows, or a person is asked: a reply must not leave out
			// something that was wanted.
			from := cueEnd
			if m := askCue.FindStringIndex(p.Text[cueEnd:]); m != nil {
				from += m[1]
			}
			flat := strings.ReplaceAll(p.Text[from:], "\n", " ")
			if z := sentences(flat); len(z) > 0 {
				flat = flat[:z[0].b]
			}
			at := 0
			for _, m := range append(partEnd.FindAllStringIndex(flat, -1), []int{len(flat), len(flat)}) {
				ws := p.span(from+at, from+m[0])
				at = m[1]
				known, words := false, 0
				for _, w := range ws {
					for _, e := range es {
						for _, x := range e.words {
							known = known || x == w
						}
					}
					if len(p.low[w]) >= 3 && !smallWord[p.low[w]] {
						words++
					}
				}
				if !known && words > 0 {
					es = append(es, entry{line: p.line[ws[0]], words: ws})
				}
			}
		}
		for i := range es {
			if es[i].boxed, es[i].tick = p.ticked(es[i].words[0]); es[i].boxed {
				boxes++
			}
		}
		form := boxes >= 2 && boxes*2 >= len(es)
		for _, e := range es {
			if form && !(e.boxed && e.tick) || e.typ != "" && got[e.typ] {
				continue
			}
			got[e.typ] = true
			if e.typ == "" && s.Everything && everything.MatchString(p.join(p.Lines[e.line])) {
				continue
			}
			s.Items = append(s.Items, Item{e.typ, p.fact("requested_item", "text", valueAt{e.words, p.join(e.words)})})
		}
	}
}

var (
	partEnd   = regexp.MustCompile(`[,;:]|\band\b|\bas well as\b|\bplus\b`)
	smallWord = map[string]bool{"the": true, "any": true, "your": true, "all": true, "following": true, "records": true, "documents": true, "copies": true, "copy": true, "also": true, "his": true, "her": true, "their": true, "this": true, "these": true, "for": true, "patient": true, "please": true, "send": true}
)

func from(l []int, i int) []int {
	for k, w := range l {
		if w == i {
			return l[k:]
		}
	}
	return l
}

func pageTwo(p *Page, g *Group) bool { return len(g.Pages) > 1 && p != g.Pages[0] }

func letters(s string) (n int) {
	for _, c := range s {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			n++
		}
	}
	return n
}

// ticked looks left of a word for a small square and whether it is marked.
func (p *Page) ticked(i int) (boxed, tick bool) {
	b := p.W[i].Box
	h := max(p.high, b.Dy())
	a := image.Rect(b.Min.X-h*3, b.Min.Y-h*3/4, b.Min.X-h/6, b.Max.Y+h/2).Intersect(p.Clean.Rect)
	if a.Dx() < h {
		return
	}
	for k, w := range p.W { // a word stands there, so there is no box
		if k != i && w.Conf > 0.6 && letters(p.low[k]) >= 2 && w.Box.Overlaps(a.Inset(h/4)) {
			return
		}
	}
	dark := func(x, y int) bool { return p.Clean.Pix[y*p.Clean.Stride+x] < 150 }
	// The left and right sides of a square are columns of nearly solid ink.
	type col struct{ x, top, bot int }
	var cols []col
	for x := a.Min.X; x < a.Max.X; x++ {
		run, best, end := 0, 0, 0
		for y := a.Min.Y; y < a.Max.Y; y++ {
			if dark(x, y) || x+1 < a.Max.X && dark(x+1, y) {
				if run++; run > best {
					best, end = run, y+1
				}
			} else {
				run = 0
			}
		}
		if best >= h*65/100 && best <= h*18/10 {
			cols = append(cols, col{x, end - best, end})
		}
	}
	if len(cols) < 2 {
		return
	}
	// The right side is the one nearest the word. The last letter of the word before
	// may stand in the area too, so the left side is the farthest that still makes a box.
	l, r := cols[0], cols[len(cols)-1]
	for i := 0; i < len(cols)-1 && r.x-l.x > h*17/10; i++ {
		l = cols[i+1]
	}
	if w := r.x - l.x; w < h*6/10 {
		return
	}
	boxed = true
	top, bot := max(l.top, r.top), min(l.bot, r.bot)
	in := image.Rect(l.x+(r.x-l.x)/5, top+(bot-top)/5, r.x-(r.x-l.x)/5, bot-(bot-top)/5)
	n, all := 0, 0
	for y := in.Min.Y; y < in.Max.Y; y++ {
		for x := in.Min.X; x < in.Max.X; x++ {
			all++
			if dark(x, y) {
				n++
			}
		}
	}
	return true, all > 0 && n*100 > all*9
}
