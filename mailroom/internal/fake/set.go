package fake

import (
	"encoding/json"
	"fmt"
	"image"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"loadedmile/mailroom/internal/scan"
)

// TruthDoc is the answer key for one document.
type TruthDoc struct {
	Kind        string          `json:"kind"`
	Layout      string          `json:"layout"`
	Case        string          `json:"case"`
	Damage      string          `json:"damage"`
	File        string          `json:"file"`
	Part        int             `json:"part"`  // which attachment, from 0
	Pages       []int           `json:"pages"` // page numbers in the file, in reading order
	AgencyID    string          `json:"agency_id"`
	TripID      string          `json:"trip_id"`
	ClaimID     string          `json:"claim_id"`
	PatientOnly bool            `json:"patient_only"`
	Facts       json.RawMessage `json:"facts"`
	Signed      string          `json:"signed"`
	Signer      string          `json:"signer,omitempty"`
	ReplyBy     string          `json:"reply_by"`
	Items       []string        `json:"items"`
	Person      []string        `json:"person"` // why a person must see it
	Marks       []TruthMark     `json:"marks"`
	Mixed       bool            `json:"mixed"`
	Channel     string          `json:"channel"`
}

type TruthMark struct {
	Fact string        `json:"fact"`
	Page int           `json:"page"`
	Quad [4][2]float64 `json:"quad"` // corners as shares of the page as it arrived
}

type Truth struct {
	Set   string     `json:"set"`
	Seed  uint64     `json:"seed"`
	Files int        `json:"files"`
	Docs  []TruthDoc `json:"docs"`
}

// Recipe is one kind with the layouts and cases to draw it in.
type recipe struct {
	kind    string
	make    func(m *maker, layout, kase string) *Doc
	layouts []string
	cases   []string // repeated in turn; "plain" is the ordinary paper
}

func devRecipes() []recipe {
	abc := []string{"A", "B", "C"}
	return []recipe{
		{"pcs", (*maker).pcs, abc, []string{"plain", "plain", "unsigned", "electronic", "plain", "undated", "plain", "stale"}},
		{"authorization", (*maker).authorization, abc, []string{"plain", "plain", "plain", "denied", "plain"}},
		{"face_sheet", (*maker).faceSheet, abc, []string{"plain", "plain", "plain", "plain", "stranger"}},
		{"payment_statement", (*maker).statement, abc, []string{"plain", "single", "plain", "bad_total", "long"}},
		{"denial_letter", (*maker).denial, abc, []string{"plain", "stated", "words", "two", "receipt", "no_deadline"}},
		{"records_request", (*maker).request, abc, []string{"plain", "plain", "attorney", "plain", "patient_signed", "everything", "plain", "patient_unsigned", "odd_item", "no_deadline"}},
		{"insurance_card", (*maker).card, abc, []string{"plain", "plain", "plain", "new_id"}},
		{"check", (*maker).check, abc, []string{"plain", "plain", "unsigned", "plain", "amounts_differ", "plain", "no_claim"}},
		{"legal_letter", (*maker).legal, abc, []string{"plain"}},
		{"other", (*maker).other, abc, []string{"plain"}},
	}
}

var looks = []look{{"sans", "sansb", 29, 0}, {"serif", "serifb", 32, 0}, {"dejavu", "dejavub", 26, 0}, {"mono", "monob", 25, 0}, {"narrow", "narrowb", 32, 0}}

var tail = map[string][]string{
	"denial_letter":   {"HOW TO APPEAL", "Write to us and say why you believe the decision is wrong. Include a copy of the notice, the trip report and any medical records that support your view. Keep a copy of everything you send.", "An appeal is reviewed by someone who did not take part in the first decision. You may ask for the rule we used at no cost."},
	"records_request": {"WHERE TO SEND RECORDS", "Mail or fax the records to the address on the first page. Put the reference number on every sheet. Do not send original films or disks.", "Records received are kept private and are used only for this review."},
	"authorization":   {"TERMS OF THIS AUTHORIZATION", "The service must be medically necessary on the day it is given. Benefits are subject to the terms of the plan. A new request is needed for any service outside the dates approved.", "Call Provider Services with any question about this notice."},
}

// addSecond gives a document a second sheet that says whose it is.
func (m *maker) addSecond(d *Doc) bool {
	t, ok := tail[d.Kind]
	if !ok || d.Trip == nil || len(d.Sheets) != 1 {
		return false
	}
	c0 := d.Sheets[0]
	c0.Text(1380, 2100, m.l.reg, 25, "Page 1 of 2")
	c := d.page()
	who := d.Trip.Payer
	if v, ok := d.Facts["requester_name"].(string); ok {
		who = v
	}
	c.Text(130, 130, m.l.bold, m.l.size, who)
	c.Text(1380, 2100, m.l.reg, 25, "Page 2 of 2")
	id := "Claim " + d.Trip.ClaimID
	if d.Kind == "records_request" {
		id = "Reference " + d.Facts["reference_number"].(string)
	} else if d.Kind == "authorization" {
		id = "Authorization " + d.Trip.AuthNumber
	}
	name, _, _ := strings.Cut(id, " ")
	fact := map[string]string{"Claim": "claim_id", "Reference": "reference_number", "Authorization": "auth_number"}[name]
	c.Para(130, 180, 1440, m.l.reg, m.l.size, "Patient: {patient_name|"+natural(d.Trip.Patient.Name)+"} "+name+" {"+fact+"|"+strings.TrimPrefix(id, name+" ")+"}")
	c.Text(130, 290, m.l.bold, m.l.size+3, t[0])
	y := c.Para(130, 350, 1440, m.l.reg, m.l.size, t[1])
	c.Para(130, y+30, 1440, m.l.reg, m.l.size, t[2])
	return true
}

type item struct {
	d      *Doc
	damage string
	mixed  bool
}

type builder struct {
	r     *rand.Rand
	dir   string
	truth *Truth
	n     int
}

// Build writes a whole set: trips.json, inbox/ and truth.json.
func Build(dir, set string, n int, seed uint64) error {
	recipes, theme := devRecipes(), looks
	if set == "second" {
		recipes, theme = secondRecipes(), secondLooks
	} else if set == "third" {
		recipes, theme = thirdRecipes(), thirdLooks
	} else if set == "forms" {
		recipes = formRecipes()
	} else if set == "forms2" {
		recipes, theme = formRecipes2(), secondLooks
	} else if set == "forms3" {
		recipes, theme = formRecipes3(), thirdLooks
	} else if set == "forms4" {
		recipes, theme = formRecipes4(), secondLooks
	} else if set != "first" {
		return fmt.Errorf("there is no set %q; use first, second, third, forms, forms2, forms3 or forms4", set)
	}
	w := NewWorld(seed)
	r := rand.New(rand.NewPCG(seed, 1))
	if err := os.MkdirAll(filepath.Join(dir, "inbox"), 0o755); err != nil {
		return err
	}
	defer func() { today = "" }()
	today = "2026-12-30"
	b := &builder{r: r, dir: dir, truth: &Truth{Set: set, Seed: seed}}
	used := map[string]bool{}
	newDoc := func(rc recipe, k int) *Doc {
		m := &maker{used: used, kind: rc.kind, w: w, r: r, df: pick(r, dateStyles), l: pick(r, theme)}
		lay, kase := rc.layouts[k%len(rc.layouts)], rc.cases[(k/len(rc.layouts)+k)%len(rc.cases)]
		d := rc.make(m, lay, kase)
		d.Layout, d.Case = lay, kase
		if k%4 == 1 {
			m.addSecond(d)
		}
		return d
	}
	var queue []item
	count := map[string]int{}
	for i := 0; len(queue) < n; i++ {
		rc := recipes[i%len(recipes)]
		if rc.kind == "other" && i%20 >= 10 {
			continue
		}
		k := count[rc.kind]
		count[rc.kind]++
		queue = append(queue, item{d: newDoc(rc, k), damage: Damages[(k*3+i)%len(Damages)]})
	}
	// One in twenty is close to unreadable, one in thirty lost its last page,
	// and one in twenty-five came a second time by another route.
	for i := range queue {
		q := &queue[i]
		switch {
		case i%20 == 7:
			q.damage = "ruined"
		case i%15 == 4 && len(q.d.Sheets) > 1:
			q.d.Sheets = q.d.Sheets[:len(q.d.Sheets)-1]
			q.d.person("missing_page")
		}
	}
	// Mixed batches: several documents fed through the scanner in no order.
	for i := 0; i < len(queue); {
		if i%9 == 5 && i+3 < len(queue) {
			k := 3 + r.IntN(2)
			k = min(k, len(queue)-i)
			var g []item
			for _, q := range queue[i : i+k] {
				if q.damage == "ruined" || q.damage == "photo" {
					q.damage = "crooked"
				}
				q.mixed = true
				g = append(g, q)
			}
			if err := b.batch(g); err != nil {
				return err
			}
			i += k
			continue
		}
		if err := b.single(queue[i]); err != nil {
			return err
		}
		i++
	}
	// Second copies, sent later.
	var again []item
	for i, q := range queue {
		if i%25 == 11 && len(q.d.Person) == 0 && q.d.Kind != "insurance_card" {
			c := *q.d
			c.Person = []string{"possible_duplicate"}
			c.Received = time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
			c.Case += "+copy"
			if q.d.Case == "receipt" {
				continue
			}
			again = append(again, item{d: &c, damage: "crooked"})
		}
	}
	for _, q := range again {
		if err := b.single(q); err != nil {
			return err
		}
	}
	if err := writeJSON(filepath.Join(dir, "trips.json"), w.Book); err != nil {
		return err
	}
	b.truth.Files = b.n
	return writeJSON(filepath.Join(dir, "truth.json"), b.truth)
}

func writeJSON(path string, v any) error {
	j, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(j, '\n'), 0o644)
}

func (b *builder) shoot(c *Canvas, how string) shot {
	if how != "ruined" {
		return damage(b.r, c, how)
	}
	s := damage(b.r, c, "faded")
	for i, p := range s.img.Pix {
		v := 238 - (238-float64(p))*0.45 + gauss(b.r)*13
		s.img.Pix[i] = uint8(max(0, min(255, v)))
	}
	s.img = soften(s.img)
	return s
}

// today is the day the sets are meant to be read on.
var today string

func (b *builder) record(it item, file, channel string, part int, pages []int, shots []shot) {
	d := it.d
	if d.ReplyBy != "" && d.ReplyBy < today {
		d.person("deadline_passed")
	}
	t := TruthDoc{Kind: d.Kind, Layout: d.Layout, Case: d.Case, Damage: it.damage, File: file, Part: part, Pages: pages,
		PatientOnly: d.PatientOnly, Signed: d.Signed, Signer: d.Signer, ReplyBy: d.ReplyBy, Items: d.Items, Person: d.Person, Mixed: it.mixed, Channel: channel}
	if d.Trip != nil {
		t.AgencyID, t.TripID, t.ClaimID = d.Trip.AgencyID, d.Trip.TripID, d.Trip.ClaimID
	} else if v, ok := d.Facts["agency_id"].(string); ok {
		t.AgencyID = v
	}
	t.Facts, _ = json.Marshal(d.Facts)
	for i, c := range d.Sheets {
		w, h := float64(shots[i].img.Rect.Dx()), float64(shots[i].img.Rect.Dy())/shots[i].yk
		for _, k := range c.Marks {
			var q [4][2]float64
			for j, p := range []image.Point{k.Box.Min, {X: k.Box.Max.X, Y: k.Box.Min.Y}, k.Box.Max, {X: k.Box.Min.X, Y: k.Box.Max.Y}} {
				x, y := shots[i].to.at(float64(p.X), float64(p.Y))
				q[j] = [2]float64{x / w, y / h}
			}
			t.Marks = append(t.Marks, TruthMark{k.Fact, pages[i], q})
		}
	}
	b.truth.Docs = append(b.truth.Docs, t)
}

func (b *builder) drop(name string, data []byte, channel string, d *Doc, agency string) error {
	p := filepath.Join(b.dir, "inbox", name)
	side := map[string]string{"channel": channel, "received_on": d.Received.Format(day)}
	if agency != "" {
		side["agency_id"] = agency
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return err
	}
	return writeJSON(p+".meta.json", side)
}

func (b *builder) single(it item) error {
	b.n++
	d := it.d
	agency := ""
	if d.Trip != nil && b.r.IntN(2) == 0 {
		agency = d.Trip.AgencyID
	}
	var pages []int
	for i := range d.Sheets {
		pages = append(pages, i+1)
	}
	stem := fmt.Sprintf("%04d", b.n)
	channel := pick(b.r, []string{"mail", "email", "mail"})
	if it.damage == "fax" || it.damage == "coarse_fax" {
		channel = "fax"
	}
	// A clean paper is as likely to be a PDF made by a program.
	if it.damage == "clean" && b.r.IntN(2) == 0 {
		it.damage = "typed_pdf"
		data := typedPDF(d.Sheets)
		shots := make([]shot, len(d.Sheets))
		for i, c := range d.Sheets {
			shots[i] = shot{img: &image.Gray{Rect: image.Rect(0, 0, c.W, c.H)}, to: proj{1, 0, 0, 0, 1, 0, 0, 0, 1}, yk: 1}
		}
		name := stem + ".pdf"
		if channel == "email" {
			data = email("sender@example.com", "Documents attached", "Please see attached.", d.Received.Format(time.RFC1123Z), []attachment{{"letter.pdf", "application/pdf", data}})
			name = stem + ".eml"
		} else {
			channel = "pdf"
		}
		b.record(it, name, channel, 0, pages, shots)
		return b.drop(name, data, channel, d, agency)
	}
	var shots []shot
	var imgs []*image.Gray
	for _, c := range d.Sheets {
		s := b.shoot(c, it.damage)
		shots = append(shots, s)
		imgs = append(imgs, s.img)
	}
	var data []byte
	var name, mt string
	switch {
	case channel == "fax":
		data, name = faxTIFF(shots), stem+".tif"
	case len(imgs) == 1 && b.r.IntN(3) == 0:
		data, name, mt = pngOf(imgs[0]), stem+".png", "image/png"
	case len(imgs) == 1 && (it.damage == "photo" || b.r.IntN(3) == 0):
		data, name, mt = jpg(imgs[0], 62), stem+".jpg", "image/jpeg"
	default:
		data, name, mt = scannedPDF(imgs), stem+".pdf", "application/pdf"
	}
	if channel == "email" {
		data = email("sender@example.com", "Scanned papers", "See attached.", d.Received.Format(time.RFC1123Z), []attachment{{name, mt, data}})
		name = stem + ".eml"
	}
	b.record(it, name, channel, 0, pages, shots)
	return b.drop(name, data, channel, d, agency)
}

// batch feeds the sheets of several documents through in a shuffled order.
func (b *builder) batch(g []item) error {
	b.n++
	type sheetOf struct{ doc, sheet int }
	var all []sheetOf
	first := g[0].d
	for _, it := range g {
		if it.d.Received.After(first.Received) {
			first.Received = it.d.Received
		}
	}
	for i, it := range g {
		it.d.Received = first.Received
		if it.d.FromReceipt > 0 {
			it.d.ReplyBy = first.Received.AddDate(0, 0, it.d.FromReceipt).Format(day)
		}
		for j := range it.d.Sheets {
			all = append(all, sheetOf{i, j})
		}
	}
	b.r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
	pages := make([][]int, len(g))
	shots := make([][]shot, len(g))
	for i, it := range g {
		pages[i] = make([]int, len(it.d.Sheets))
		shots[i] = make([]shot, len(it.d.Sheets))
	}
	var imgs []*image.Gray
	blankAt := b.r.IntN(len(all) + 1)
	for i, s := range all {
		if i == blankAt { // a separator sheet
			imgs = append(imgs, scan.White(1700, 2200))
		}
		if g[s.doc].damage == "fax" || g[s.doc].damage == "coarse_fax" {
			g[s.doc].damage = "faded"
		}
		sh := b.shoot(g[s.doc].d.Sheets[s.sheet], g[s.doc].damage)
		imgs = append(imgs, sh.img)
		pages[s.doc][s.sheet] = len(imgs)
		shots[s.doc][s.sheet] = sh
	}
	name := fmt.Sprintf("%04d-batch.pdf", b.n)
	for i, it := range g {
		b.record(it, name, "mail", 0, pages[i], shots[i])
	}
	return b.drop(name, scannedPDF(imgs), "mail", first, "")
}
