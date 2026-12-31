package read

import (
	"image"
	"regexp"
	"sort"
	"strings"
)

// Signature says whether the paper is signed. Present is yes, no or unclear.
type Signature struct {
	Present string
	How     string // ink or electronic
	Page    *Page
	Box     image.Rectangle // the ink, or the empty place where it belongs
	Date    *Fact
}

var (
	signWord  = regexp.MustCompile(`(?i)^(?:attending|ordering|certifying)\s+(?:physician|provider|clinician):$|\b(?:signature|signed(?:\s+by)?|signer|sign\s+here)\b`)
	signNot   = regexp.MustCompile(`(?i)date\s+signed|signature\s+date|signature\s+form|signature\s+page|\bbelow\b|\bsection\b|\bwitness|on\s+file|electronically|signed\s+(?:pcs|copy|form)`)
	signDate  = regexp.MustCompile(`(?i)\b(signature)\s+date\b`)
	partHead  = regexp.MustCompile(`(?i)^\W*(?:part|section|step)\s+[\dIl|]{1,3}\b`)
	signOther = regexp.MustCompile(`(?i)\bpatient|\bcrew|\bbeneficiary|\brepresentative|\bguardian|\bemt\b|\bparamedic|\bdriver|\breceiving`)
	signRole  = regexp.MustCompile(`(?i)physician|clinician|practitioner|professional|provider|doctor|authorized|attending`)
)

// signPlaces finds the labels that mark where to sign, best first.
func (p *Page) signPlaces(kind string) [][]int {
	type place struct {
		ws []int
		n  float64
	}
	var all []place
	for k, l := range p.Lines {
		for a := 0; a < len(l); {
			b := a + 1
			for b < len(l) && p.gapBefore(l[b]) < p.high*3/2 && !strings.HasSuffix(p.W[l[b-1]].Text, ":") {
				b++
			}
			var ws []int
			slash := false
			for n, i := range l[a:b] {
				slash = slash || n > 0 && strings.Trim(p.W[i].Text, "/|\\") == ""
			}
			for _, i := range l[a:b] { // not pen strokes caught between the words
				if p.W[i].Conf >= 0.4 && p.W[i].Box.Dy() <= p.high*5/2 {
					ws = append(ws, i)
				}
			}
			for n := len(ws); n > 1 && p.W[ws[n-1]].Conf < 0.6 && strings.Contains(strings.ToLower(p.join(ws[:n-1])), "signatur"); n-- {
				ws = ws[:n-1] // the start of the signature itself, read as a word
			}
			a = b
			t := p.join(ws)
			for _, i := range ws { // "Signattire" on a poor copy
				if g := p.low[i]; g != "signature" && len(g) >= 8 && edits(g, "signature", 2) <= 2 {
					t = strings.Replace(t, p.W[i].Text, "Signature", 1)
				}
			}
			if slash || kind == Form && !strings.Contains(t, ":") && len(ws) <= 6 && signerIn(t) != "" {
				// "Patient signature / date" is one label for two blanks.
				t = signDate.ReplaceAllString(t, "$1 / date")
			}
			label := signWord.MatchString(t) && !signNot.MatchString(t)
			if kind == Form && partHead.MatchString(t) {
				continue // "PART 1 PATIENT" names a part of the form; the line to sign on is inside
			}
			if kind == Form && !label && len(ws) > 0 && len(ws) <= 9 && !strings.Contains(t, ":") {
				// "Ambulance attendant" under a line is a place to sign too.
				label = signerIn(t) != "" && !notHeading.MatchString(t) && p.ruleOver(p.box(ws))
			}
			if len(ws) == 0 || len(ws) > 11 || !label || strings.HasSuffix(t, ".") {
				continue
			}
			n := float64(k) * 0.01 // lower on the page is likelier
			if signRole.MatchString(t) {
				n += 2
			}
			if signOther.MatchString(t) {
				if kind == PCS && !signRole.MatchString(t) {
					continue
				}
				if kind == Records {
					n += 2
				}
			}
			all = append(all, place{ws, n})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].n > all[j].n })
	var out [][]int
	for _, x := range all {
		out = append(out, x.ws)
	}
	return out
}

// Signer is one person who may sign a patient signature form.
type Signer struct {
	Who string // patient, representative, crew or facility
	*Signature
}

var signerWords = []struct {
	who string
	re  *regexp.Regexp
}{
	{"witness", regexp.MustCompile(`(?i)\bwitness`)},
	{"facility", regexp.MustCompile(`(?i)\bfacility|\bhospital|\breceiving|\bstaff\b|\bnurse`)},
	{"crew", regexp.MustCompile(`(?i)\bcrew|\bemt\b|\bparamedic|\btechnician|\battendant|\bmedic\b|\bems\b|\bambulance`)},
	{"representative", regexp.MustCompile(`(?i)\bsomeone\b|\bsign(?:s|ing|ed)? for\b|\bsigned by \(if|\brepresentative|\bguardian|\bbehalf|\brelative|\bauthorized|\bfamily|\bsigning for|\bresponsible party|\bnext of kin`)},
	{"patient", regexp.MustCompile(`(?i)\bpatient|\bbeneficiary|\bresident|\bmember|\binsured|\bclient`)},
}

var (
	eitherSigns = regexp.MustCompile(`(?i)\b(?:patient|beneficiary|resident|member)(?:'?s)?\b[^.]{0,6}(?:\bor\b|/)[^.]{0,20}\b(?:guardian|representative|relative|agent|poa)`)
	notHeading  = regexp.MustCompile(`(?i)\?|\bI am\b|\bcan'?t\b|\bcannot\b|\b(?:relation|related|reason|why|because|name|birth|dob)\b`)
	// The form's own title names the patient too, and so does a line with the
	// patient's name filled in. Neither says who signs below.
	notWhose = regexp.MustCompile(`(?i)\b(?:claims?|authorization|assignment|form|records?|billing|submission|benefits|release)\b|\d{2}|,`)
)

// forAnother is a sentence that says somebody signs in the patient's place.
var forAnother = regexp.MustCompile(`(?i)\b(?:signing|signed|sign|acting) (?:for|on behalf of) (?:the )?(?:patient|beneficiary|resident|member)|\bI am the (?:patient|beneficiary|resident|member)(?:'?s)? (?:\w+ ){0,2}\w+|\bon behalf of the (?:patient|beneficiary|resident|member)`)

// saysAnother says whether the form's own words say that somebody signs for the patient.
func (g *Group) saysAnother() bool {
	for _, p := range g.Pages {
		for _, l := range p.Lines {
			if forAnother.MatchString(p.join(l)) {
				return true
			}
		}
	}
	return false
}

func signerIn(t string) string {
	for _, x := range signerWords {
		if x.re.MatchString(t) {
			return x.who
		}
	}
	return ""
}

// whose tells who is to sign at a label. A bare "Signature:" belongs to the
// nearest heading above it.
func (p *Page) whose(ws []int, s *Sheet) string {
	if t := p.join(ws); eitherSigns.MatchString(t) {
		return "either"
	} else if w := signerIn(t); w != "" {
		return w
	}
	for k := p.line[ws[0]] - 1; k >= 0 && k >= p.line[ws[0]]-12; k-- {
		t := p.join(p.Lines[k])
		if i := strings.Index(t, ":"); i >= 0 && i < len(t)-1 && !partHead.MatchString(t) {
			continue // a caption with its blank filled in
		}
		if len(p.Lines[k]) <= 9 && !strings.HasSuffix(t, ".") && !notHeading.MatchString(t) && !notWhose.MatchString(t) && !p.holds(p.Lines[k], s) {
			if w := signerIn(t); w != "" {
				return w
			}
		}
	}
	return "either"
}

// holds says whether a line carries a fact that was already read, such as the
// patient's name after "Beneficiary".
func (p *Page) holds(l []int, s *Sheet) bool {
	for _, n := range []string{"patient_name", "patient_dob", "service_date", "trip_id"} {
		if f := s.Get(n); f != nil && f.Page == p && f.Box.Overlaps(p.box(l)) {
			return true
		}
	}
	return false
}

// tickedSigner reads a row of boxes that say who signed, such as "Signed by:
// [ ] Patient [x] Representative". It gives "" when there is no such row, or when
// not exactly one box is ticked. row is the line it is on, which is no place to sign
// itself, or -1.
func (p *Page) tickedSigner() (who string, row int) {
	for k, l := range p.Lines {
		boxes, on := map[string]bool{}, ""
		many := false
		for _, w := range l {
			who := signerIn(p.W[w].Text)
			if who == "" || who == "witness" || boxes[who] {
				continue
			}
			boxed, tick := p.ticked(w)
			if !boxed {
				continue
			}
			boxes[who] = true
			if tick {
				many = many || on != ""
				on = who
			}
		}
		if len(boxes) >= 2 {
			if many {
				on = ""
			}
			return on, k
		}
	}
	return "", -1
}

// signForm finds everybody who signed a patient signature form. The first of
// patient, representative and crew who did is the one that counts.
func (s *Sheet) signForm(g *Group) {
	rank := map[string]int{"no": 0, "unclear": 1, "yes": 2}
	got := map[string]*Signature{}
	put := func(who string, x *Signature) {
		if old := got[who]; old == nil || rank[x.Present] > rank[old.Present] {
			got[who] = x
		}
	}
	for _, p := range g.Pages {
		if p.signTable(put) {
			continue
		}
		_, row := p.tickedSigner()
		for _, ws := range p.signPlaces(g.Kind) {
			if p.line[ws[0]] == row {
				continue
			}
			x := p.signedAt(ws)
			if x.Present == "no" {
				if y := p.signedBelow(ws); y != nil {
					x = y
				}
			}
			put(p.whose(ws, s), x)
		}
	}
	guessed := false
	if x := got["either"]; x != nil { // "Patient or guardian", or a label that cannot be read: the lines about a relative tell who it was
		who := "patient"
		if s.Get("signer_relationship") != nil || s.Get("why_patient_could_not_sign") != nil {
			who = "representative"
		}
		sure := false
		for _, p := range g.Pages {
			if t, _ := p.tickedSigner(); t != "" {
				// A tick for the patient beside a relative's details is a contradiction.
				sure = !(t == "patient" && who == "representative")
				who = t
			}
		}
		if x.Present != "no" || got["patient"] == nil {
			if old := got[who]; old == nil || rank[x.Present] > rank[old.Present] {
				got[who] = x
				guessed = x.Present != "no" && !sure
			}
		}
	}
	for _, who := range []string{"patient", "representative", "crew", "facility"} {
		if x := got[who]; x != nil {
			s.Signers = append(s.Signers, Signer{who, x})
			if who != "facility" && (s.Sign == nil || rank[x.Present] > rank[s.Sign.Present]) {
				s.Sign, s.SignedBy = x, who
			}
		}
	}
	s.WhoUnsure = guessed && s.Sign == got[s.SignedBy] && s.Sign != nil && s.Sign == got["either"]
	// Only a patient's place was found, yet the form says somebody signs for the
	// patient: the caption was most likely read short, so a person looks.
	if s.Sign != nil && s.Sign.Present != "no" && s.SignedBy == "patient" && got["representative"] == nil && g.saysAnother() {
		s.WhoUnsure = true
	}
	if s.Sign != nil && s.Sign.Present != "no" && s.Sign.Date != nil {
		s.Put(s.Sign.Date)
	}
}

// signTable reads a form with a row for each signer and a column for the ink.
func (p *Page) signTable(put func(string, *Signature)) bool {
	for k, l := range p.Lines {
		at := -1
		date := false
		for i, w := range l {
			switch strings.Trim(p.low[w], ".,;:|") {
			case "signature", "signatures", "sign":
				at = i
			case "date":
				date = true
			}
		}
		if at < 1 || !date || len(l) > 7 || at+1 >= len(l) || strings.HasSuffix(p.W[l[at]].Text, ":") {
			continue
		}
		left, right := p.W[l[at]].Box.Min.X-p.high, p.W[l[at+1]].Box.Min.X-p.high
		if right-left < p.high*6 {
			continue
		}
		rows := 0
		for _, m := range p.Lines[k+1:] {
			first := p.W[m[0]].Box
			var ws []int
			for _, w := range m {
				if p.W[w].Box.Max.X < left {
					ws = append(ws, w)
				}
			}
			if len(ws) == 0 {
				continue
			}
			who := signerIn(p.join(ws))
			if who == "" || len(ws) > 5 || first.Min.Y > p.W[l[at]].Box.Max.Y+p.high*26 || notHeading.MatchString(p.join(ws)) {
				break
			}
			lab := p.box(ws)
			cell := image.Rect(left, lab.Min.Y-p.high*2, right, lab.Max.Y+p.high*2).Intersect(p.Clean.Rect)
			x := &Signature{Page: p, Box: cell, How: "ink", Present: "no"}
			p.judge(x, cell, p.high)
			var rest []int
			for _, w := range m {
				if p.W[w].Box.Min.X >= right-p.high {
					rest = append(rest, w)
				}
			}
			if v, ok := p.parse("date", rest); ok {
				x.Date = p.fact("signature_date", "date", v)
			}
			put(who, x)
			rows++
		}
		if rows >= 2 {
			return true
		}
	}
	return false
}

// signedBelow looks in a box under its caption, as tablets print a signature.
func (p *Page) signedBelow(words []int) *Signature {
	lab := p.box(words)
	h := max(p.high, lab.Dy())
	top := -1
	for _, r := range p.Rules {
		if r.Min.Y > lab.Max.Y-h/4 && r.Min.Y < lab.Max.Y+2*h && r.Min.X < lab.Min.X+2*h && r.Dx() > p.Img.Rect.Dx()/5 {
			top = r.Max.Y
		}
	}
	if top < 0 {
		return nil
	}
	a := image.Rect(lab.Min.X+h/2, top+h/4, lab.Min.X+p.Img.Rect.Dx()*45/100, top+h*6).Intersect(p.Clean.Rect)
	for i, w := range p.W { // another label in the box: then it is not a box to sign in
		if w.Conf > 0.8 && len(p.low[i]) > 3 && w.Box.Overlaps(a) && w.Box.Dy() < p.high*17/10 {
			return nil
		}
	}
	x := &Signature{Page: p, Box: a, How: "ink"}
	p.judge(x, a, h)
	if x.Present == "no" {
		return nil
	}
	x.Date = p.dateNear(lab, a)
	return x
}

// sign looks for ink where a signature belongs. It does not judge whose
// signature it is.
func (s *Sheet) sign(g *Group) {
	if g.Kind == Form {
		s.signForm(g)
		return
	}
	if g.Kind != PCS && g.Kind != Records && g.Kind != Check {
		return
	}
	for _, p := range g.Pages {
		flat := strings.ReplaceAll(p.Text, "\n", " ")
		if m := eSigned.FindStringSubmatchIndex(flat); m != nil && g.Kind == PCS {
			if d, ok := ParseDate(flat[m[4]:m[5]]); ok {
				ws := p.span(m[0], m[1])
				s.Sign = &Signature{Present: "yes", How: "electronic", Page: p, Box: p.box(ws), Date: p.fact("signature_date", "date", valueAt{p.span(m[4], m[5]), d})}
				name := strings.TrimSpace(flat[m[2]:m[3]])
				if i := strings.IndexByte(name, ','); i > 0 {
					name = name[:i]
				}
				if n, ok := ParseName(name); ok {
					s.Put(p.fact("signer_name", "signer", valueAt{p.span(m[2], m[2]+len(name)), n}))
				}
				s.Put(s.Sign.Date)
				return
			}
		}
	}
	for _, p := range g.Pages {
		if at := p.signPlaces(g.Kind); len(at) > 0 {
			s.Sign = p.signedAt(at[0])
			if s.Sign.Date != nil {
				s.Put(s.Sign.Date)
			}
			return
		}
	}
}

// ruleOver says whether a printed line runs just above a label.
func (p *Page) ruleOver(lab image.Rectangle) bool {
	h := max(p.high, lab.Dy())
	for _, r := range p.Rules {
		if r.Max.Y <= lab.Min.Y+h/4 && r.Min.Y > lab.Min.Y-2*h && r.Min.X < lab.Max.X && r.Max.X > lab.Min.X && r.Min.X > lab.Min.X-3*h && r.Dx() < p.Img.Rect.Dx()*7/10 {
			return true
		}
	}
	return false
}

func (p *Page) signedAt(words []int) *Signature {
	lab := p.box(words)
	last := words[len(words)-1]
	h := max(p.high, lab.Dy())
	W := p.Img.Rect.Dx()
	// Where is the line to sign on: after the label, or above it?
	var over, beside *image.Rectangle
	for i := range p.Rules {
		r := p.Rules[i]
		if r.Min.Y > lab.Min.Y && r.Max.Y < lab.Max.Y+h && r.Max.X > lab.Max.X+2*h && r.Min.X < lab.Max.X+10*h && r.Max.X-lab.Max.X > W/9 {
			if beside == nil {
				beside = &r
			}
		} else if r.Max.Y <= lab.Min.Y+h/4 && r.Min.Y > lab.Min.Y-4*h && r.Min.X < lab.Max.X && r.Max.X > lab.Min.X {
			over = &r
		}
	}
	if beside != nil && over != nil && beside.Min.X < lab.Min.X {
		beside = nil // it runs under the whole caption: the edge of a frame
	}
	var place image.Rectangle
	switch {
	case beside != nil:
		place = image.Rect(lab.Max.X+h/3, beside.Min.Y-3*h, beside.Max.X, beside.Max.Y+h/2)
	case over != nil:
		place = image.Rect(over.Min.X, over.Min.Y-3*h, over.Max.X, over.Max.Y+h/3)
	default:
		if strings.HasSuffix(p.W[last].Text, ":") {
			place = image.Rect(lab.Max.X+h/3, lab.Min.Y-2*h, min(W, lab.Max.X+W*35/100), lab.Max.Y+h/2)
		} else {
			place = image.Rect(max(0, lab.Min.X-2*h), lab.Min.Y-3*h, min(W, max(lab.Max.X+2*h, lab.Min.X+W*30/100)), lab.Min.Y-h/6)
		}
	}
	place = place.Intersect(p.Clean.Rect)
	s := &Signature{Page: p, Box: place, How: "ink"}
	p.judge(s, place, h)
	s.Date = p.dateNear(lab, place)
	return s
}

// judge says whether the ink in an area is a signature.
func (p *Page) judge(s *Signature, place image.Rectangle, h int) {
	ink, box := p.scrawl(place)
	switch {
	case box.Dx() > p.Img.Rect.Dx()*8/100 && box.Dy() > h*8/10 && ink > h*8:
		s.Present, s.Box = "yes", box
	case box.Dx() > 2*h && box.Dy() > h/2 && ink > h*4:
		s.Present, s.Box = "unclear", box
	default:
		s.Present, s.How = "no", ""
	}
}

// scrawl measures ink in an area that is not printed words, in points of a
// pen stroke, and the box around the largest cluster.
func (p *Page) scrawl(a image.Rectangle) (int, image.Rectangle) {
	w, h := a.Dx(), a.Dy()
	if w <= 0 || h <= 0 {
		return 0, image.Rectangle{}
	}
	dark := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dark[y*w+x] = p.Clean.Pix[(y+a.Min.Y)*p.Clean.Stride+x+a.Min.X] < 150
		}
	}
	for i, wd := range p.W {
		b := wd.Box.Inset(-2).Intersect(a)
		if b.Empty() || wd.Conf < 0.6 || len(p.low[i]) < 3 || wd.Box.Dy() > p.high*17/10 {
			continue
		}
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				dark[(y-a.Min.Y)*w+x-a.Min.X] = false
			}
		}
	}
	// Join strokes that nearly touch, then take the largest piece.
	seen := make([]bool, w*h)
	bestN := 0
	var best image.Rectangle
	reach := max(3, p.high/4)
	var stack []int
	for i := range dark {
		if !dark[i] || seen[i] {
			continue
		}
		n := 0
		r := image.Rect(i%w, i/w, i%w+1, i/w+1)
		stack = append(stack[:0], i)
		seen[i] = true
		for len(stack) > 0 {
			q := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			n++
			x, y := q%w, q/w
			r = r.Union(image.Rect(x, y, x+1, y+1))
			for dy := -reach; dy <= reach; dy++ {
				for dx := -reach; dx <= reach; dx++ {
					nx, ny := x+dx, y+dy
					if nx >= 0 && ny >= 0 && nx < w && ny < h && dark[ny*w+nx] && !seen[ny*w+nx] {
						seen[ny*w+nx] = true
						stack = append(stack, ny*w+nx)
					}
				}
			}
		}
		if n > bestN && r.Dx() > p.high {
			bestN, best = n, r
		}
	}
	return bestN, best.Add(a.Min)
}

// dateNear finds the date written beside a signature.
func (p *Page) dateNear(lab, place image.Rectangle) *Fact {
	zone := image.Rect(lab.Min.X, min(place.Min.Y, lab.Min.Y)-p.high, p.Img.Rect.Dx(), max(place.Max.Y, lab.Max.Y)+p.high*3/2)
	for _, m := range anyDate.FindAllStringIndex(p.Text, -1) {
		ws := p.span(m[0], m[1])
		if b := p.box(ws); len(ws) > 0 && b.Overlaps(zone) && b.Min.X > lab.Min.X+p.high*4 {
			if v, ok := ParseDate(p.Text[m[0]:m[1]]); ok {
				return p.fact("signature_date", "date", valueAt{ws, v})
			}
		}
	}
	return nil
}
