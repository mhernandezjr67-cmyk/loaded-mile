package x12_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"loadedmile/claims/desk"
	"loadedmile/claims/engine"
	"loadedmile/claims/sample"
)

// reply is something a person might answer. Some of it is wrong on purpose, and
// then the screen has to say so at once.
func reply(r *rand.Rand, q *desk.Question) desk.Value {
	yes, no := true, false
	pick := func(l ...string) desk.Value { return desk.Value{Text: l[r.IntN(len(l))]} }
	switch q.What {
	case engine.AskNoTransport, engine.AskAuth, engine.AskPCS:
		if r.IntN(2) == 0 {
			return desk.Value{Yes: &no}
		}
		return desk.Value{Yes: &yes}
	case engine.AskLetters:
		return pick(engine.NoLetters, engine.PickupTwice)
	case engine.AskNotCovered:
		return pick(engine.BillForDenial, engine.NoMedicareClaim)
	case engine.AskShared:
		return pick(engine.SharedGM, engine.SharedNone)
	case engine.AskForm:
		return pick(engine.Professional, engine.Institutional)
	case engine.AskDeadline:
		return desk.Value{Days: 90 + r.IntN(400)}
	case engine.AskFilingCode:
		return pick("CI", "BL", "16", "HM")
	case engine.SeparateTrips:
		if r.IntN(2) == 0 && len(q.AskedOf) > 0 {
			return desk.Value{Keep: q.AskedOf[r.IntN(len(q.AskedOf))]}
		}
		return desk.Value{Yes: &yes}
	case engine.DenialIsFinal, engine.SignerIsNotCrew, engine.LiabilityWithdrawn:
		return desk.Value{Yes: &yes}
	case engine.AskNearer:
		miles := engine.Quantity(100 * (1 + r.IntN(120)))
		return desk.Value{Text: "Pretend General", Miles: &miles}
	case engine.AskEmergencyCode:
		return pick("R07.9", "R55", "S72.001A")
	case engine.AskLacked:
		return pick("cardiology", "a cardiac catheterization laboratory with surgical backup", "neurosurgery", "burn unit")
	}
	return desk.Value{}
}

// recount counts the screen's numbers another way. Above all, each reason a trip waits
// has to stand somewhere: as a question, or among the reasons for somebody else.
func recount(d *desk.Desk, rep *engine.Report) string {
	p := d.Questions(nil, "", 0, 500)
	reasons := d.Elsewhere(nil, "")
	var want desk.Totals
	shown := map[string]map[string]bool{} // by question, the trips that wait on it
	for _, q := range p.Questions {
		shown[q.QuestionID] = map[string]bool{}
		x, err := d.Question(nil, q.QuestionID)
		if err != nil {
			return err.Error()
		}
		for _, l := range x.Trips {
			shown[q.QuestionID][l.TripID] = true
		}
	}
	only, waiting := 0, map[string]int{}
	for _, r := range rep.Results {
		switch r.Status {
		case engine.Ready:
			want.Ready++
			continue
		case engine.NotBillable:
			want.NotBillable++
			continue
		}
		want.Held++
		asked, others := map[string]bool{}, 0
		for _, h := range r.Holds {
			at := ""
			for _, q := range p.Questions {
				if a := h.Ask; a != nil && a.What == q.What && q.AgencyID == r.AgencyID && a.PayerID == q.PayerID && shown[q.QuestionID][r.TripID] && (a.PayerID != "" || reflect.DeepEqual(slices.Sorted(slices.Values(a.TripIDs)), slices.Sorted(slices.Values(q.AskedOf)))) {
					at = q.QuestionID
				}
			}
			if at != "" {
				asked[at] = true
				continue
			}
			others++
			if !slices.ContainsFunc(reasons, func(x desk.Reason) bool { return x.Rule == h.Rule && x.Text == desk.Plain(h.Reason) }) {
				return "nobody is told about " + r.TripID + ": " + h.Reason
			}
		}
		for id := range asked {
			waiting[id]++
		}
		if others == 0 {
			want.WaitOnUs++
			if len(asked) == 1 {
				only++
			}
		}
	}
	want.Questions = len(p.Questions)
	for _, q := range p.Questions {
		if only -= q.Only; q.Waiting != waiting[q.QuestionID] || q.Only > q.Waiting {
			return q.What + ": the number of trips is wrong"
		}
	}
	if p.Totals != want || only != 0 || p.Total != want.Questions {
		return fmt.Sprintf("the totals say %+v and the trips %+v; %d", p.Totals, want, only)
	}
	return ""
}

// Every question can be answered, and an answer that was taken settles it.
func TestAnAnswerSettlesItsQuestion(t *testing.T) {
	rounds := 1500
	if n, _ := strconv.Atoi(os.Getenv("ASK_ROUNDS")); n > 0 {
		rounds = n
	}
	raw, _ := json.Marshal(sample.Batch())
	asked := map[string]int{}
	dir := t.TempDir()
	for i := range rounds {
		r := rand.New(rand.NewPCG(uint64(i), 31))
		b := &engine.Batch{}
		if err := json.Unmarshal(raw, b); err != nil {
			t.Fatal(err)
		}
		from := b.Trips
		b.Trips, b.OnPaper, b.JoinTexasDays, b.WantEmergencyCodes = nil, r.IntN(4) == 0, r.IntN(2) == 0, r.IntN(2) == 0
		if r.IntN(6) == 0 {
			yes, a := true, &b.Agencies[0]
			a.InstitutionBased, a.Institution = &yes, &engine.Institution{Name: "St. Brendan Medical Center", NPI: a.NPI, TaxID: "00-7654321", Address: a.Address, BillType: "13", Arrangement: "own", VisitUrgent: "1", VisitPlanned: "3", PointOfOrigin: "1", PatientStatus: "01"}
		}
		for n := range 1 + r.IntN(2) {
			x := from[r.IntN(len(from))]
			insure(r, &x)
			for k := range x.Payers { // terms that nobody has written down yet
				if c := x.Payers[k].Contract; c != nil && r.IntN(2) == 0 {
					scramble(r, reflect.ValueOf(c).Elem(), 0.3)
				}
				if r.IntN(4) == 0 {
					x.Payers[k].Contract = nil
				}
				if r.IntN(6) == 0 {
					x.Payers[k].FilingCode = ""
				}
				if r.IntN(10) == 0 {
					x.Payers[k].OfficeAllyID = ""
				}
			}
			if r.IntN(3) == 0 {
				no := false
				x.NearestAppropriate, x.TransportReason = &no, "near_family"
				if miles := engine.Quantity(100 * r.IntN(150)); r.IntN(2) == 0 {
					x.NearestFacility = &engine.NearerPlace{Name: "Pretend General", LoadedMiles: miles, AnsweredBy: []string{"Pat", ""}[r.IntN(2)], Basis: "map", AnsweredOn: b.AsOf}
				}
			}
			if r.IntN(4) == 0 {
				yes, no := true, false
				x.Origin.Kind, x.Destination.Kind, x.Call.EmergencyLine, x.Call.ImmediateResponse = "hospital", []string{"hospital", "physician_office"}[r.IntN(2)], &[]bool{yes, no}[r.IntN(2)], &no
				x.ServiceLacked = []string{"", "a cardiac catheterization laboratory with surgical backup"}[r.IntN(2)]
			}
			if r.IntN(4) == 0 {
				x.PatientsOnBoard = 2
			}
			if p := x.PCS; p != nil && len(x.Crew) > 0 { // the nurse has a crew member's name
				own := *p
				if own.SignerEmployer = "facility"; r.IntN(2) == 0 {
					own.SignerName = x.Crew[0].Name
				}
				x.PCS = &own
			}
			if len(x.Payers) > 1 && x.Payers[0].Kind == engine.Medicare && r.IntN(2) == 0 { // Medicare said no
				alone := *b
				one := x
				one.Payers, one.AgencyID = x.Payers[:1], b.Agencies[0].AgencyID
				alone.Trips = []engine.Trip{one}
				if c := alone.Check().Results[0].Claim; c != nil {
					a := &engine.Adjudication{Date: b.AsOf}
					for _, l := range c.Lines {
						a.Lines = append(a.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, Adjustments: []engine.Adjustment{{Group: "CO", Reason: "50", AmountCents: l.ChargeCents}}})
					}
					x.Payers[0].Adjudication = a
				}
			}
			scramble(r, reflect.ValueOf(&x).Elem(), 0.005)
			x.TripID, x.AgencyID = "T"+strconv.Itoa(n), b.Agencies[0].AgencyID
			b.Trips = append(b.Trips, x)
			if r.IntN(3) == 0 { // the same trip, entered twice
				twin := x
				twin.TripID = "T" + strconv.Itoa(n) + "B"
				b.Trips = append(b.Trips, twin)
			}
		}
		list, err := desk.OpenAnswers(filepath.Join(dir, strconv.Itoa(i)))
		if err != nil {
			t.Fatal(err)
		}
		d := desk.New(list)
		d.Load(b)
		fail := func(q *desk.Question, why string, v desk.Value) {
			rec, _ := json.Marshal(b)
			said, _ := json.Marshal(v)
			t.Fatalf("round %d, %s about %v %s: %s\n%s\n%s\n%s", i, q.What, q.AskedOf, q.PayerName, why, said, q.Reason, rec)
		}
		if why := recount(d, b.Check()); why != "" {
			rec, _ := json.Marshal(b)
			t.Fatalf("round %d: %s\n%s", i, why, rec)
		}
		for step := 0; ; step++ {
			p := d.Questions(nil, "", 0, 50)
			if len(p.Questions) == 0 {
				break
			}
			q := p.Questions[r.IntN(len(p.Questions))]
			if step > 40 {
				fail(q, "the questions never end", desk.Value{})
			}
			asked[q.What]++
			var v desk.Value
			taken := false
			for range 60 {
				v = reply(r, q)
				g := desk.Given{QuestionID: q.QuestionID, Value: v, Basis: "asked", LastAnswer: q.LastAnswer}
				before, waited := d.Questions(nil, "", 0, 0).Totals, q.Waiting
				would, wrong := d.Try(nil, desk.Who{Name: "Pat Example"}, g)
				did, err := d.Give(nil, desk.Who{Name: "Pat Example"}, g)
				if (err == nil) != (wrong == nil) {
					fail(q, fmt.Sprint("trying it says ", wrong, " and saving it says ", err), v)
				}
				if err == nil {
					would.Answer, did.Answer = nil, nil
					now := d.Questions(nil, "", 0, 0).Totals
					if !reflect.DeepEqual(would, did) || did.Ready+did.Closed+did.Paper+did.Held != waited ||
						did.Loosened == 0 && (now.Ready != before.Ready+did.Ready || now.NotBillable != before.NotBillable+did.Closed) {
						fail(q, fmt.Sprintf("trying it says %+v and saving it %+v; %+v became %+v", would, did, before, now), v)
					}
				}
				var no *desk.Problem
				if err == nil {
					taken = true
					break
				}
				if !errors.As(err, &no) || no.Status != 400 {
					fail(q, err.Error(), v)
				}
			}
			if !taken {
				fail(q, "no answer is taken", v)
			}
			for _, again := range d.Questions(nil, "", 0, 50).Questions {
				if again.QuestionID == q.QuestionID {
					fail(again, "asked again after an answer was taken", v)
				}
			}
		}
		list.Close()
	}
	if rounds >= 1500 && len(asked) < 14 {
		t.Errorf("too few kinds of questions: %v", asked)
	}
	t.Log(asked)
}
