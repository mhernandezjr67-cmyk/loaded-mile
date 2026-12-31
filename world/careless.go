package world

import (
	"fmt"
	"slices"
	"strings"
)

// Careless is a year of an office that sends its claims and does little else:
// the claim files it sent and the payment files it got, as they lie in a folder,
// and what really became of the money.
type Careless struct {
	Agency  *Agency
	Until   string // the day somebody looks at the folder
	Claims  []File // 837, in the former program's own layout
	Pays    []File // 835
	Bills   map[string]*OldBill
	Rides   []*OldRide
	Clerked map[string]int // what the office did, for the record
}

// OldBill is one claim to one payer.
type OldBill struct {
	ClaimID, PayerID, SentOn string
	Trip                     *Trip
	Place                    int // the payer's place in line
	Charge                   int64
}

// OldRide is what one trip should have brought and did.
type OldRide struct {
	Trip  *Trip
	Bills []*OldBill
	Due   map[string]int64 // by payer, what a careful office would have got
	Got   map[string]int64
}

// Careless plays one agency's year in an office where nobody reads the answers.
func (w *World) Careless(agency string) *Careless {
	a := w.Agency(agency)
	until := fmt.Sprintf("%d-12-31", w.Year)
	o := &Careless{Agency: a, Until: until, Bills: map[string]*OldBill{}, Clerked: map[string]int{}}
	h := w.Open(agency, fmt.Sprintf("%d-01-01", w.Year))
	queue := map[string][]*Filed{} // by the day it goes out
	place := map[*Filed]*OldBill{}
	friday := func(day string) string { // the batch goes out once a week
		for asTime(day).Weekday() != 5 {
			day = AddDays(day, 1)
		}
		return day
	}
	next := 48210
	bill := func(t *Trip, i int, day string, prior []Paid) {
		next += 7
		id := fmt.Sprintf("%d-%d", next, i+1)
		f := h.Truth(t, i, id, prior)
		f.Auth = ""
		if t.Auth != nil && !t.Has("no_authorization") {
			f.Auth = t.Auth.Number
		}
		if i == 0 && t.Has("member_id_typo") { // typed as the crew wrote it
			f.Member = strings.ReplaceAll(t.flawAt["member_id_typo"].Note, "-", "")
			o.Clerked["wrong member number"]++
		}
		b := &OldBill{ClaimID: id, PayerID: t.Covers[i].Payer.PayerID, Trip: t, Place: i, Charge: f.Total}
		b.SentOn = friday(day)
		o.Bills[id], place[f] = b, b
		queue[b.SentOn] = append(queue[b.SentOn], f)
	}
	rides := map[*Trip]*OldRide{}
	for _, t := range w.Of(agency) {
		if t.CopyOf != nil || !t.transported() || len(t.Shown()) == 0 || t.Added != "" {
			continue
		}
		d := Roll(w.Seed, "careless", t.TripID)
		r := &OldRide{Trip: t, Due: map[string]int64{}, Got: map[string]int64{}}
		for _, x := range t.Key.Due {
			r.Due[x.PayerID] += x.Cents
		}
		rides[t] = r
		o.Rides = append(o.Rides, r)
		wait := d.Between(3, 25)
		if d.Chance(300) { // it lay in a drawer
			wait = d.Between(90, 200)
			o.Clerked["lay in a drawer"]++
		}
		bill(t, 0, AddDays(t.ChartDone, wait), nil)
	}
	control, asked := 7000, map[*Trip]bool{}
	for day := h.Day; day < until; {
		day = AddDays(day, 1)
		h.Until(day)
		for _, f := range h.Files() {
			if f.For == "" && strings.Contains(f.Body, "*835*") {
				o.Pays = append(o.Pays, f)
			}
		}
		h.Deposits()
		for _, r := range o.Rides { // now and then somebody bills the second payer
			t := r.Trip
			if len(t.Covers) < 2 || asked[t] {
				continue
			}
			if state, _ := h.Standing(t, t.Covers[0].Payer.PayerID); state != "paid" {
				continue
			}
			asked[t] = true
			d := Roll(w.Seed, "careless second", t.TripID)
			if !d.Chance(5500) {
				o.Clerked["second payer forgotten"]++
				continue
			}
			bill(t, 1, AddDays(day, d.Between(5, 40)), h.Notice(t, t.Covers[0].Payer.PayerID))
		}
		list := queue[day]
		if len(list) == 0 {
			continue
		}
		delete(queue, day)
		control++
		name := fmt.Sprintf("CLM%s_%d.txt", compact(day), control)
		h.Send(name, file837(a, day, control, list, true))
		if slices.Contains(h.Lost, name) {
			o.Clerked["file lost on the way"]++
		}
		o.Claims = append(o.Claims, File{Name: name, Day: day, Body: file837(a, day, control, list, false)})
	}
	for day := range queue { // still in the drawer at the end of the year
		for _, f := range queue[day] {
			delete(o.Bills, f.ClaimID)
		}
	}
	for _, b := range o.Bills {
		rides[b.Trip].Bills = append(rides[b.Trip].Bills, b)
	}
	for _, r := range o.Rides {
		slices.SortFunc(r.Bills, func(x, y *OldBill) int { return strings.Compare(x.ClaimID, y.ClaimID) })
		for _, c := range r.Trip.Covers {
			r.Got[c.Payer.PayerID] += h.Got[r.Trip.TripID+"|"+c.Payer.PayerID]
		}
	}
	return o
}

// file837 is a claim file the way the former program writes it. Its own files
// hold all claims in one transaction, on one line, with other separators.
// single gives the clearinghouse of this world one transaction for each claim.
func file837(a *Agency, day string, control int, list []*Filed, single bool) string {
	head := func(w *writer, n int) {
		w.seg("BHT", "0019", "00", fmt.Sprintf("%d%04d", control, n), compact(day), "1412", "CH")
		w.seg("NM1", "41", "2", strings.ToUpper(a.Name), "", "", "", "", "46", a.TaxID)
		w.seg("PER", "IC", "BILLING", "TE", "7135550144")
		w.seg("NM1", "40", "2", "OFFICE ALLY", "", "", "", "", "46", "330897513")
		w.seg("HL", "1", "", "20", "1")
		w.seg("PRV", "BI", "PXC", taxonomy)
		w.seg("NM1", "85", "2", strings.ToUpper(a.Name), "", "", "", "", "XX", a.NPI)
		w.seg("N3", strings.ToUpper(a.Street))
		w.seg("N4", strings.ToUpper(a.Town.City()), "TX", a.Town.Zip()+"0001")
		w.seg("REF", "EI", a.TaxID)
	}
	level := 1
	one := func(w *writer, f *Filed) {
		level++
		sub := level
		child := f.PatientFirst != f.First
		more := "0"
		if child {
			more = "1"
		}
		w.seg("HL", fmt.Sprint(sub), "1", "22", more)
		seq, own := "P", "18"
		if f.Prior != nil {
			seq = "S"
		}
		if child {
			own = ""
		}
		w.seg("SBR", seq, own, "", "", "", "", "", "", "ZZ")
		w.seg("NM1", "IL", "1", f.Last, f.First, "", "", "", "MI", f.Member)
		w.seg("N3", "PO BOX 1200")
		w.seg("N4", strings.ToUpper(a.Town.City()), "TX", a.Town.Zip())
		w.seg("DMG", "D8", compact(f.Birth), f.Sex)
		w.seg("NM1", "PR", "2", "PAYER "+f.ClearingID, "", "", "", "", "PI", f.ClearingID)
		if child {
			level++
			w.seg("HL", fmt.Sprint(level), fmt.Sprint(sub), "23", "0")
			w.seg("PAT", "19")
			w.seg("NM1", "QC", "1", f.PatientLast, f.PatientFirst)
			w.seg("N3", "PO BOX 1200")
			w.seg("N4", strings.ToUpper(a.Town.City()), "TX", a.Town.Zip())
		}
		w.seg("CLM", f.ClaimID, dollars(f.Total), "", "", "41:B:"+f.Frequency, "Y", "A", "Y", "Y")
		if f.Auth != "" {
			w.seg("REF", "G1", f.Auth)
		}
		w.seg("CR1", "", "", "A", "DH", fmt.Sprintf("%d.%d", f.Lines[len(f.Lines)-1].Tenths/10, f.Lines[len(f.Lines)-1].Tenths%10))
		dx := []string{"HI"}
		for i, x := range f.Diagnoses {
			dx = append(dx, []string{"ABK", "ABF"}[min(i, 1)]+":"+x)
		}
		w.seg(dx...)
		w.seg("NM1", "PW", "2")
		w.seg("N3", "AS ON FILE")
		w.seg("N4", strings.ToUpper(a.Town.City()), "TX", f.PickupZip)
		w.seg("NM1", "45", "2")
		w.seg("N3", "AS ON FILE")
		w.seg("N4", strings.ToUpper(a.Town.City()), "TX", a.Town.Zip())
		if f.Prior != nil {
			paid := int64(0)
			for _, p := range f.Prior {
				paid += p.Paid
			}
			w.seg("SBR", "P", "18", "", "", "", "", "", "", "ZZ")
			w.seg("AMT", "D", dollars(paid))
			w.seg("OI", "", "", "Y", "", "", "Y")
			w.seg("NM1", "IL", "1", f.Last, f.First, "", "", "", "MI", f.Member)
			w.seg("NM1", "PR", "2", "FIRST PAYER", "", "", "", "", "PI", "FIRST")
		}
		for i, l := range f.Lines {
			w.seg("LX", fmt.Sprint(i+1))
			w.seg("SV1", strings.Join(append([]string{"HC", l.Code}, l.Mods...), ":"), dollars(l.Charge), "UN", strings.TrimSuffix(fmt.Sprintf("%d.%d", l.Tenths/10, l.Tenths%10), ".0"), "", "", "1")
			w.seg("DTP", "472", "D8", compact(f.Day))
			if i < len(f.Prior) {
				p := f.Prior[i]
				w.seg("SVD", "FIRST", dollars(p.Paid), "HC:"+l.Code, "", "1")
				for _, x := range p.Adjs {
					w.seg("CAS", x.Group, x.Reason, dollars(x.Cents))
				}
				w.seg("DTP", "573", "D8", compact(day))
			}
		}
	}
	var sets []string
	if single {
		for i, f := range list {
			sets = append(sets, set("837", "005010X222A1", i+1, func(w *writer) { level = 1; head(w, i+1); one(w, f) }))
		}
		return envelope("HC", "005010X222A1", a.AgencyID+"BILL", "330897513", day, control, sets)
	}
	sets = append(sets, set("837", "005010X222A1", 1, func(w *writer) {
		head(w, 1)
		for _, f := range list {
			one(w, f)
		}
	}))
	out := envelope("HC", "005010X222A1", a.AgencyID+"BILL", "330897513", day, control, sets)
	return strings.NewReplacer("~\n", "'", "*", "|", ":", ">").Replace(out)
}
