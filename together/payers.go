package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"loadedmile/app/parts"
	"loadedmile/app/world"
	"loadedmile/claims/engine"
	"loadedmile/coverage/pretend"
)

// payers answers eligibility questions in the real 270 and 271 form. What it
// knows about a member comes from the same made-up world that later decides the
// claims, so a wrong answer anywhere shows up as a wrong claim.
type payers struct {
	w        *world.World
	world    string // the world's own address
	password string
	names    map[string]string // the name in the question to the payer's Office Ally number
	kinds    map[string]string // Office Ally number to kind

	mu       sync.Mutex
	approved map[int]bool   // by the world's number of a trip: this plan has the question about the ride
	Rides    int            `json:"rides_asked_about"`
	Asked    int            `json:"questions"`
	Found    int            `json:"found"`
	Nobody   map[string]int `json:"not_found"` // by payer
	Broken   []string       `json:"not_understood"`
}

func newPayers(w *world.World, password string) *payers {
	p := &payers{w: w, world: w.Connections().Outside, password: password, names: map[string]string{}, kinds: map[string]string{}, Nobody: map[string]int{}, approved: map[int]bool{}}
	for _, a := range w.Set.Agencies {
		for _, x := range a.Payers {
			p.names[askAs(x)], p.kinds[x.OfficeAllyID] = x.OfficeAllyID, x.Kind
		}
	}
	return p
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

func (p *payers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "cut off", 400)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		http.Error(w, "not a form", 400)
		return
	}
	house := &pretend.House{User: "pretend", Password: p.password, Medicare: "CMS", Approve: p.approve}
	if !strings.HasPrefix(r.FormValue("PayloadType"), "X12_270") {
		p.mu.Lock()
		p.Rides++
		p.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.MultipartForm, r.Form, r.PostForm = nil, nil, nil
		house.ServeHTTP(w, r)
		return
	}
	list, err := p.policies(r.FormValue("Payload"))
	p.mu.Lock()
	p.Asked++
	if err != nil {
		p.Broken = append(p.Broken, err.Error())
	}
	p.mu.Unlock()
	if err != nil {
		http.Error(w, "the payer's computer is away", 503)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.MultipartForm, r.Form, r.PostForm = nil, nil, nil
	house.Policies = list
	for _, x := range list {
		if h := p.parent(x.Number); h != nil { // the pretend payer has one parent for everybody; ours are all different
			house.Fault = func(int, http.ResponseWriter, string) (bool, func(string) string) {
				return false, strings.NewReplacer("9 PARENT ROAD", strings.ToUpper(h.Street), "HOUSTON*TX*77003", "HOUSTON*TX*"+h.Zip, "19850303*F", strings.ReplaceAll(h.Birth, "-", "")+"*"+h.Sex).Replace
			}
		}
	}
	house.ServeHTTP(w, r)
}

// policies are what this payer has on file, today, for the person in the question.
func (p *payers) policies(q string) ([]pretend.Policy, error) {
	if len(q) < 106 {
		return nil, fmt.Errorf("a question of %d letters", len(q))
	}
	e, term := q[3:4], q[105:106]
	var payer, last, first, number, birth, day string
	for _, s := range strings.Split(q, term) {
		f := strings.Split(strings.TrimSpace(s), e)
		at := func(i int) string {
			if i < len(f) {
				return strings.TrimSpace(f[i])
			}
			return ""
		}
		switch {
		case f[0] == "NM1" && at(1) == "PR":
			payer = at(9)
		case f[0] == "NM1" && at(1) == "IL":
			last, first, number = at(3), at(4), at(9)
		case f[0] == "DMG":
			birth = at(2)
		case f[0] == "DTP" && at(1) == "291":
			day = at(3)
		}
	}
	oa := p.names[payer]
	if oa == "" || last == "" || len(day) < 8 {
		return nil, fmt.Errorf("a question for payer %q about %q on %q", payer, last, day)
	}
	day = day[:4] + "-" + day[4:6] + "-" + day[6:8]
	out := []pretend.Policy{}
	seen := map[string]bool{}
	for _, t := range p.w.Trips { // who they are never changes; what the payer has on file is asked below
		x := t.Person
		if t.Day != day || t.Hidden != nil && !mine(oa, number, *t.Hidden) && len(t.Covers) == 0 {
			continue
		}
		same := clean(x.Last) == clean(last) && (first == "" || clean(x.First) == clean(first)) && (birth == "" || clean(x.Birth) == birth)
		for _, c := range t.Covers {
			same = same || mine(oa, number, c)
		}
		if t.Hidden != nil {
			same = same || mine(oa, number, *t.Hidden)
		}
		if !same {
			continue
		}
		ask := parts.CoverageQuestion{AgencyID: t.Agency, TripID: t.TripID, LastName: x.Last, FirstName: x.First, BirthDate: x.Birth, ServiceDate: t.Day}
		if len(t.Covers) == 0 && t.Hidden != nil {
			ask.TripID, ask.MemberID = "", t.Hidden.Number
		}
		if len(t.Covers) > 0 { // the world wants to hear the number; whether we may know it is coverage's business
			ask.MemberID = t.Covers[0].Number
		}
		for _, c := range t.Covers {
			if c.Name != "" && clean(c.Name) == clean(last) {
				ask.LastName = c.Name
			}
		}
		known, err := p.onFile(ask)
		if err != nil {
			return nil, err
		}
		ma := false
		for _, c := range known.Covers {
			ma = ma || p.kinds[c.OfficeAllyID] == engine.MedicareAdvantage
		}
		for _, c := range known.Covers {
			if c.OfficeAllyID != oa || seen[c.MemberID+c.LastName] {
				continue
			}
			seen[c.MemberID+c.LastName] = true
			n := pretend.Policy{Payer: payer, Last: strings.ToUpper(c.LastName), First: strings.ToUpper(c.FirstName), Birth: c.BirthDate, Sex: c.Sex, Number: clean(c.MemberID), From: "2018-01-01"}
			if c.QMB {
				n.Lines = append(n.Lines, "EB*R***QM*TX QMB Plan", "DTP*290*D8*20250101")
			}
			if p.kinds[oa] == engine.TexasMedicaid && len(known.Covers) > 1 {
				n.Lines = append(n.Lines, "EB*1**30*QM", "DTP*291*D8*20180101") // full Medicaid, and Medicare's share too
			}
			if h := p.parent(n.Number); h != nil {
				n.Insured = []string{strings.ToUpper(h.Last), strings.ToUpper(h.First)}
			}
			out = append(out, n)
		}
	}
	p.mu.Lock()
	if len(out) > 0 {
		p.Found++
	} else {
		p.Nobody[payer]++
	}
	p.mu.Unlock()
	return out, nil
}

// parent is whose policy it is, when the patient is a child on it.
func (p *payers) parent(number string) *world.Person {
	for _, t := range p.w.Trips {
		if t.Holder != nil && len(t.Covers) > 0 && (clean(t.Covers[0].Number) == clean(number) || t.Covers[0].Old != "" && clean(t.Covers[0].Old) == clean(number)) {
			return t.Holder
		}
	}
	return nil
}

func mine(oa, number string, c world.Policy) bool {
	return number != "" && c.OA == oa && (clean(c.Number) == number || c.Old != "" && clean(c.Old) == number)
}

func (p *payers) onFile(q parts.CoverageQuestion) (*parts.Coverage, error) {
	raw, _ := json.Marshal(q)
	resp, err := http.Post(p.world+"/eligibility", "application/json", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	c := &parts.Coverage{}
	if resp.StatusCode == 422 && q.TripID != "" {
		// The world would like a person to be asked about this patient. Here the real
		// coverage part decides who is asked what, so the world is told at once.
		if err := post(p.world+"/v1/rulings", parts.Ruling{AgencyID: q.AgencyID, ProblemID: "prb-" + q.TripID, Person: "D. Clerk", Date: q.ServiceDate, Reason: "Coverage does the asking"}, nil); err != nil {
			return nil, err
		}
		again, err := http.Post(p.world+"/eligibility", "application/json", bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer again.Body.Close()
		resp = again
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("the world answered %d", resp.StatusCode)
	}
	return c, json.NewDecoder(resp.Body).Decode(c)
}
