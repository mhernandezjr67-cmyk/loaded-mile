// Package score holds the mailroom's output against the answer key.
package score

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"loadedmile/mailroom/internal/fake"
	"loadedmile/mailroom/internal/read"
	"loadedmile/mailroom/internal/room"
)

// Tally counts right answers out of all.
type Tally struct {
	Right int `json:"right"`
	All   int `json:"all"`
}

func (t *Tally) add(ok bool) {
	t.All++
	if ok {
		t.Right++
	}
}

func (t Tally) String() string {
	if t.All == 0 {
		return "none"
	}
	return fmt.Sprintf("%d of %d (%.1f%%)", t.Right, t.All, 100*float64(t.Right)/float64(t.All))
}

type Group struct {
	Docs     int   `json:"docs"`
	Kind     Tally `json:"kind"`
	Facts    Tally `json:"facts"`
	Match    Tally `json:"match"`
	SentOn   int   `json:"sent_on"`
	SentBad  int   `json:"sent_on_with_a_mistake"`
	CouldGo  int   `json:"could_have_gone_on"`
	HeldBack int   `json:"held_back_needlessly"`
}

type Miss struct {
	File, Kind, Layout, Case, Damage, What string
	SentOn                                 bool
}

type Report struct {
	Set   string `json:"set"`
	Seed  uint64 `json:"seed"`
	Files int    `json:"files"`
	Docs  int    `json:"documents"`
	Pages int    `json:"pages"`

	Split     Tally `json:"pages_put_together_right"`
	Kind      Tally `json:"kind_right"`
	Facts     Tally `json:"facts_right"`
	Wrong     int   `json:"facts_wrong"`
	Missing   int   `json:"facts_not_found"`
	Place     Tally `json:"facts_pointed_to_the_right_place"`
	Match     Tally `json:"patient_and_trip_right"`
	WrongTrip int   `json:"matched_to_a_wrong_trip"`
	Signature Tally `json:"signature_right"`
	Deadline  Tally `json:"deadline_right"`
	Items     Tally `json:"requested_records_right"`
	Lines     Tally `json:"payment_lines_right"`

	SentOn       int               `json:"sent_on"`
	SentClean    int               `json:"sent_on_all_right"`
	SentWrong    int               `json:"sent_on_with_a_mistake"`
	SentGap      int               `json:"sent_on_with_a_fact_missing"`
	NeedsPerson  Tally             `json:"papers_for_a_person_caught"`
	RightReason  Tally             `json:"papers_for_a_person_with_the_right_reason"`
	HeldNeedless int               `json:"held_back_needlessly"`
	CouldGo      int               `json:"could_have_gone_on"`
	Unaccounted  int               `json:"pages_not_accounted_for"`
	ByKind       map[string]*Group `json:"by_kind"`
	ByDamage     map[string]*Group `json:"by_damage"`
	HoldReasons  map[string]int    `json:"reasons_for_needless_holds"`
	Unscored     map[string]int    `json:"facts_with_no_answer_key"`
	Confused     map[string]int    `json:"kinds_confused"`
	Misses       []Miss            `json:"misses"`
}

func Run(truthFile, outDir string) (*Report, error) {
	b, err := os.ReadFile(truthFile)
	if err != nil {
		return nil, err
	}
	var t fake.Truth
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	st, err := room.OpenStore(outDir)
	if err != nil {
		return nil, err
	}
	docs, err := st.List("")
	if err != nil {
		return nil, err
	}
	byFile := map[string][]*room.Document{}
	for _, d := range docs {
		byFile[d.Source.File] = append(byFile[d.Source.File], d)
	}
	r := &Report{Set: t.Set, Seed: t.Seed, Files: t.Files, Docs: len(t.Docs), ByKind: map[string]*Group{}, ByDamage: map[string]*Group{}, HoldReasons: map[string]int{}, Unscored: map[string]int{}, Confused: map[string]int{}}
	taken := map[*room.Document]bool{}
	for i := range t.Docs {
		r.one(&t.Docs[i], byFile[t.Docs[i].File], taken, outDir)
	}
	for _, d := range docs {
		if !taken[d] {
			r.Misses = append(r.Misses, Miss{File: d.Source.File, Kind: d.Kind, What: "a document that is not in the answer key", SentOn: d.Status == "clear"})
			if d.Status == "clear" {
				r.SentOn++
				r.SentWrong++
			}
		}
	}
	r.pages(outDir)
	return r, nil
}

// pages checks that every page that came in is in a document or was noted as
// blank or a cover.
func (r *Report) pages(dir string) {
	b, _ := os.ReadFile(filepath.Join(dir, "intake.jsonl"))
	st, _ := room.OpenStore(dir)
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var in room.Intake
		if json.Unmarshal([]byte(l), &in) != nil || in.SeenBefore {
			continue
		}
		n := in.BlankPages + in.FaxCovers
		for _, id := range in.Documents {
			if d, err := st.Get(id); err == nil && len(d.Pages) > 0 {
				n += len(d.Pages)
			}
		}
		r.Pages += in.Pages
		if n < in.Pages {
			r.Unaccounted += in.Pages - n
		}
	}
}

func eq(name string, want, got any) bool {
	if w, ok := want.(float64); ok {
		switch g := got.(type) {
		case float64:
			return w == g
		case int64:
			return int64(w) == g
		}
		return false
	}
	w, g := fmt.Sprint(want), fmt.Sprint(got)
	switch name {
	case "origin", "destination", "payer_name", "facility_name", "requester_name", "sender_name":
		return sq(w) == sq(g)
	case "signer_name":
		n, _, _ := strings.Cut(w, ",")
		p, _ := read.ParseName(n)
		return p == g
	}
	return w == g
}

func sq(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

type rect struct{ x0, y0, x1, y1 float64 }

func around(q [4][2]float64) rect {
	r := rect{9, 9, -9, -9}
	for _, p := range q {
		r.x0, r.x1 = min(r.x0, p[0]), max(r.x1, p[0])
		r.y0, r.y1 = min(r.y0, p[1]), max(r.y1, p[1])
	}
	return r
}

// spot is right when at least half of the printed value lies in the box given
// and the box is not more than four times its size.
func spot(want, got rect) bool {
	w, h := min(want.x1, got.x1)-max(want.x0, got.x0), min(want.y1, got.y1)-max(want.y0, got.y0)
	if w <= 0 || h <= 0 {
		return false
	}
	a, b := (want.x1-want.x0)*(want.y1-want.y0), (got.x1-got.x0)*(got.y1-got.y0)
	return w*h > a/2 && b < 4*a+0.0004
}

func (r *Report) one(t *fake.TruthDoc, ds []*room.Document, taken map[*room.Document]bool, dir string) {
	var d *room.Document
	best := 0
	for _, x := range ds {
		if taken[x] {
			continue
		}
		n := 0
		for _, a := range t.Pages {
			for _, b := range x.Source.Pages {
				if a == b {
					n++
				}
			}
		}
		if n > best {
			best, d = n, x
		}
	}
	gk, gd := r.ByKind[t.Kind], r.ByDamage[t.Damage]
	if gk == nil {
		gk = &Group{}
		r.ByKind[t.Kind] = gk
	}
	if gd == nil {
		gd = &Group{}
		r.ByDamage[t.Damage] = gd
	}
	var wrong, gaps []string
	bad := func(s string, a ...any) { wrong = append(wrong, fmt.Sprintf(s, a...)) }
	each := func(f func(g *Group)) { f(gk); f(gd) }
	each(func(g *Group) { g.Docs++ })
	if d == nil {
		r.Misses = append(r.Misses, Miss{t.File, t.Kind, t.Layout, t.Case, t.Damage, "lost: no document covers these pages", false})
		r.Split.add(false)
		r.Kind.add(false)
		each(func(g *Group) { g.Kind.add(false) })
		return
	}
	taken[d] = true
	split := fmt.Sprint(t.Pages) == fmt.Sprint(d.Source.Pages)
	r.Split.add(split)
	if !split {
		bad("pages %v, should be %v", d.Source.Pages, t.Pages)
	}
	ok := t.Kind == d.Kind
	r.Kind.add(ok)
	each(func(g *Group) { g.Kind.add(ok) })
	if !ok {
		bad("sorted as %s", d.Kind)
		r.Confused[t.Kind+" as "+d.Kind]++
	}

	// Facts and where they were found.
	var want map[string]any
	json.Unmarshal(t.Facts, &want)
	got := map[string]room.Fact{}
	for _, f := range d.Facts {
		got[f.Name] = f
	}
	marks := map[string][]fake.TruthMark{}
	for _, m := range t.Marks {
		marks[m.Fact] = append(marks[m.Fact], m)
	}
	filePage := func(n int) int {
		if n >= 1 && n <= len(d.Source.Pages) {
			return d.Source.Pages[n-1]
		}
		return 0
	}
	where := func(name string, b *room.Box) {
		ms := marks[name]
		if len(ms) == 0 || b == nil {
			return
		}
		hit := false
		for _, m := range ms {
			hit = hit || m.Page == filePage(b.Page) && spot(around(m.Quad), around(b.Original))
		}
		r.Place.add(hit)
		if !hit {
			r.Misses = append(r.Misses, Miss{t.File, t.Kind, t.Layout, t.Case, t.Damage, "place of " + name, d.Status == "clear"})
		}
	}
	names := make([]string, 0, len(want))
	for n := range want {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if n == "lines" || n == "agency_id" {
			continue
		}
		g, have := got[n]
		ok := have && eq(n, want[n], g.Value)
		r.Facts.add(ok)
		each(func(x *Group) { x.Facts.add(ok) })
		switch {
		case !have:
			r.Missing++
			gaps = append(gaps, n)
		case !ok:
			r.Wrong++
			bad("%s read as %v, should be %v", n, g.Value, want[n])
		default:
			where(n, g.Box)
		}
	}
	for n := range got {
		if _, ok := want[n]; !ok {
			r.Unscored[t.Kind+"."+n]++
		}
	}
	if t.Kind == read.Statement {
		r.lines(want["lines"], d, bad, where)
	}

	// Patient and trip.
	if t.Kind != read.Other && !(t.Kind == read.Statement && t.TripID == "") {
		var ok bool
		switch {
		case t.TripID == "":
			ok = d.Match.TripID == "" && d.Match.AgencyID == ""
		case t.PatientOnly:
			ok = d.Match.AgencyID == t.AgencyID && strings.Contains(" "+strings.Join(d.Match.TripIDs, " ")+" ", " "+t.TripID+" ")
		default:
			ok = d.Match.TripID == t.TripID && d.Match.ClaimID == t.ClaimID && d.Match.AgencyID == t.AgencyID
		}
		r.Match.add(ok)
		each(func(g *Group) { g.Match.add(ok) })
		if d.Match.TripID != "" && !ok {
			r.WrongTrip++
			bad("matched to %s, should be %q", d.Match.TripID, t.TripID)
		} else if !ok {
			gaps = append(gaps, "match")
		}
	}
	if t.Signed != "" {
		ok := d.Signature != nil && d.Signature.Present == t.Signed
		if ok && t.Signer != "" && d.Signature.Who != t.Signer {
			ok = false
			bad("signed by the %s, should be the %s", d.Signature.Who, t.Signer)
		}
		r.Signature.add(ok)
		if !ok && d.Signature != nil && d.Signature.Present != t.Signed {
			bad("signature %s, should be %s", d.Signature.Present, t.Signed)
		} else if !ok {
			gaps = append(gaps, "signature")
		}
	}
	if t.Kind == read.Denial || t.Kind == read.Records || t.Kind == read.Legal {
		g := ""
		if d.Deadline != nil {
			g = d.Deadline.ReplyBy
		}
		r.Deadline.add(g == t.ReplyBy)
		if g != t.ReplyBy {
			if g == "" {
				gaps = append(gaps, "deadline")
			} else {
				bad("deadline %s, should be %q", g, t.ReplyBy)
			}
		} else if g != "" {
			where("reply_by", d.Deadline.Box)
		}
	}
	if t.Kind == read.Records && len(t.Items) > 0 {
		var g []string
		for _, i := range d.Requested {
			if i.RecordType != "" {
				g = append(g, i.RecordType)
				where("item."+i.RecordType, i.Box)
			}
		}
		sort.Strings(g)
		ok := strings.Join(g, " ") == strings.Join(t.Items, " ")
		r.Items.add(ok)
		if !ok {
			bad("asked for %v, should be %v", g, t.Items)
		}
	}

	// Where it went.
	sent := d.Status == "clear"
	needs := len(t.Person) > 0
	if sent {
		r.SentOn++
		each(func(g *Group) { g.SentOn++ })
		if needs {
			bad("went on alone, but needed a person: %s", strings.Join(t.Person, ", "))
		}
		switch {
		case len(wrong) > 0:
			r.SentWrong++
			each(func(g *Group) { g.SentBad++ })
		case len(gaps) > 0:
			r.SentGap++
		default:
			r.SentClean++
		}
	}
	var codes []string
	for _, x := range d.Reasons {
		codes = append(codes, x.Code)
	}
	if needs {
		r.NeedsPerson.add(!sent)
		all := true
		for _, p := range t.Person {
			all = all && strings.Contains(" "+strings.Join(codes, " ")+" ", " "+p+" ")
		}
		r.RightReason.add(all)
		if !all {
			gaps = append(gaps, fmt.Sprintf("reason %v, gave %v", t.Person, codes))
		}
	} else {
		r.CouldGo++
		each(func(g *Group) { g.CouldGo++ })
		if !sent {
			r.HeldNeedless++
			each(func(g *Group) { g.HeldBack++ })
			seen := map[string]bool{}
			for _, x := range d.Reasons {
				if !seen[x.Code] {
					seen[x.Code] = true
					r.HoldReasons[x.Code]++
				}
			}
			var ms []string
			for _, x := range d.Reasons {
				ms = append(ms, x.Code+": "+x.Message)
			}
			gaps = append(gaps, "held: "+strings.Join(ms, " / "))
		}
	}
	if len(wrong) > 0 {
		r.Misses = append(r.Misses, Miss{t.File, t.Kind, t.Layout, t.Case, t.Damage, "WRONG " + strings.Join(wrong, "; "), sent})
	}
	if len(gaps) > 0 {
		r.Misses = append(r.Misses, Miss{t.File, t.Kind, t.Layout, t.Case, t.Damage, "gap " + strings.Join(gaps, "; "), sent})
	}
	_ = dir
}

func (r *Report) lines(v any, d *room.Document, bad func(string, ...any), where func(string, *room.Box)) {
	rows, _ := v.([]any)
	for _, x := range rows {
		m := x.(map[string]any)
		ok := false
		for _, l := range d.PaymentLines {
			if l.ClaimID != m["Claim"] {
				continue
			}
			same := func(p *int64, k string) bool { return p != nil && float64(*p) == m[k].(float64) }
			ok = l.Matched && l.PatientName == m["Name"] && l.ServiceDate == m["Date"] && same(l.BilledCents, "Billed") && same(l.AllowedCents, "Allowed") && same(l.PaidCents, "Paid") && same(l.PatientOwesCents, "Owes")
		}
		r.Lines.add(ok)
		if !ok {
			bad("line for %v is wrong or missing", m["Claim"])
		}
	}
	if len(d.PaymentLines) > len(rows) {
		bad("%d lines, should be %d", len(d.PaymentLines), len(rows))
	}
}

// Markdown is the report for people.
func (r *Report) Markdown() string {
	var b strings.Builder
	p := func(s string, a ...any) { fmt.Fprintf(&b, s+"\n", a...) }
	p("| Measure | Result |\n|---|---|")
	p("| Documents, files, pages | %d, %d, %d |", r.Docs, r.Files, r.Pages)
	p("| Pages lost | %d |", r.Unaccounted)
	p("| Pages put together right | %s |", r.Split)
	p("| Sorted into the right kind | %s |", r.Kind)
	p("| Key facts right | %s |", r.Facts)
	p("| Key facts wrong, not found | %d, %d |", r.Wrong, r.Missing)
	p("| Facts pointed to the right place on the page | %s |", r.Place)
	p("| Payment statement lines all right | %s |", r.Lines)
	p("| Tied to the right patient and trip | %s |", r.Match)
	p("| Tied to a wrong trip | %d |", r.WrongTrip)
	p("| Signature called right | %s |", r.Signature)
	p("| Reply deadline right | %s |", r.Deadline)
	p("| Requested records read exactly | %s |", r.Items)
	p("| Papers for a person that reached one | %s |", r.NeedsPerson)
	p("| Of those, with every right reason given | %s |", r.RightReason)
	p("| **Sent on without a person** | **%d of the %d that could go** |", r.SentOn, r.CouldGo)
	p("| **Sent on with a mistake** | **%d** |", r.SentWrong)
	p("| Sent on with a fact not found | %d |", r.SentGap)
	p("| Held for a person needlessly | %d of %d |", r.HeldNeedless, r.CouldGo)
	table := func(title string, m map[string]*Group) {
		p("\n| %s | Documents | Right kind | Facts right | Patient and trip | Sent on | With a mistake | Held needlessly |\n|---|---|---|---|---|---|---|---|", title)
		var ks []string
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		pc := func(t Tally) string {
			if t.All == 0 {
				return "–"
			}
			return fmt.Sprintf("%.0f%%", 100*float64(t.Right)/float64(t.All))
		}
		for _, k := range ks {
			g := m[k]
			p("| %s | %d | %s | %s | %s | %d | %d | %d of %d |", k, g.Docs, pc(g.Kind), pc(g.Facts), pc(g.Match), g.SentOn, g.SentBad, g.HeldBack, g.CouldGo)
		}
	}
	table("Kind", r.ByKind)
	table("Arrived", r.ByDamage)
	return b.String()
}
