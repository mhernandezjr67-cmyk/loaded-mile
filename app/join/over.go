package join

import (
	"slices"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/demo/payments/edi835"
)

// Medicare never says that a patient has a supplement when it is asked who covers
// them. It says so only when it pays: it passes the claim on by itself, and its
// payment file names the insurer that got it. Until that insurer answers, the
// patient gets no bill. The answer brings the member number, which nobody had.

// daysForCrossover is how long the insurer may take before a person asks the
// patient for the card.
const daysForCrossover = 45

// over is a claim that a payer passed on to an insurer we did not know of.
type over struct {
	From  string `json:"from"` // the payer that passed it on
	Name  string `json:"name"` // whom it named
	ID    string `json:"id,omitempty"`
	On    string `json:"on"`
	Event string `json:"event,omitempty"` // tells core of the insurer; until core comes back with it, the patient's bill waits
	Back  bool   `json:"back,omitempty"`  // core has billed the insurer since
	Done  bool   `json:"done,omitempty"`  // the insurer is known, or a person says there is none
}

func passedOn(status string) bool { return slices.Contains([]string{"19", "20", "21"}, status) }

// hears reads who passed a claim on and who answered as a second payer, before the
// money is posted. trip names the trip and the payer of each of our claim numbers.
func (t *Tx) hears(f *edi835.File, trips map[string]*Trip, whose map[string][2]string) error {
	for _, tx := range f.Transactions {
		p := t.Agency.PayerByRemit(tx.PayerIDs)
		for _, c := range tx.Claims {
			w, ok := whose[c.ID]
			tr := trips[w[0]]
			if !ok || tr == nil || p == nil {
				continue
			}
			r := &tr.Rec
			known := func(id string) bool {
				return slices.ContainsFunc(r.covers(), func(x parts.Cover) bool { return t.Agency.PayerByOA(x.OfficeAllyID) == t.Agency.Payer(id) })
			}
			last := len(r.Order) - 1
			switch {
			case passedOn(c.Status) && c.PassedTo != "" && p.PayerID == w[1] && last >= 0 && r.Order[last] == p.PayerID && r.Over == nil:
				r.Over = &over{From: p.PayerID, Name: c.PassedTo, ID: c.PassedToID, On: t.Today}
				if err := joinErr(tr.step("payments", "claim.passed_on", map[string]any{"from": p.Name, "to": c.PassedTo}), tr.save()); err != nil {
					return err
				}
			case p.PayerID != w[1] && !known(p.PayerID) && c.MemberID != "" && (r.Over != nil || c.Status == "2" || c.Status == "3") && last >= 0 && t.Agency.Payer(r.Order[last]).Kind == engine.Medicare:
				// It answers under the number we gave Medicare, so it has the claim from there.
				if r.Over == nil {
					r.Over = &over{From: r.Order[last], Name: p.Name, On: t.Today}
				}
				if err := tr.covered(p, c); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// covered adds the insurer that answered a claim Medicare had passed on to it.
func (tr *Trip) covered(p *parts.Payer, c *edi835.Claim) error {
	f, err := tr.facts()
	if err != nil {
		return err
	}
	who := f.Patient
	x := parts.Cover{OfficeAllyID: p.OfficeAllyID, MemberID: c.MemberID, LastName: who.LastName, FirstName: who.FirstName, BirthDate: string(who.BirthDate), Sex: who.Sex}
	if c.Last != "" && !strings.EqualFold(clean(c.Last), clean(who.LastName)) {
		x.LastName, x.FirstName = c.Last, or(c.First, who.FirstName)
	}
	tr.Rec.Added = append(tr.Rec.Added, x)
	if err := tr.step("the program", "coverage.added", map[string]any{"payer": p.Name, "why": "it answered the claim that was passed on to it"}); err != nil {
		return err
	}
	return tr.settleOver()
}

// settleOver tells core of the insurer once it is known. Core hears it the way it
// hears of a card that a patient sends in, so it bills nobody twice.
func (tr *Trip) settleOver() error {
	t, r := tr.t, &tr.Rec
	if r.Over == nil || r.Over.Done {
		return nil
	}
	i := slices.IndexFunc(r.covers(), func(c parts.Cover) bool {
		p := t.Agency.PayerByOA(c.OfficeAllyID)
		return p != nil && p.PayerID != r.Over.From && !slices.Contains(r.Order, p.PayerID)
	})
	if i < 0 {
		return nil
	}
	c := r.covers()[i]
	p := t.Agency.PayerByOA(c.OfficeAllyID)
	f, err := tr.facts()
	if err != nil {
		return err
	}
	if why, _, plans, err := tr.look(f); err != nil {
		return err
	} else if why == "" && len(plans) == 0 {
		if r.GivenKey, err = tr.coreKey(f); err != nil {
			return err
		}
	}
	r.Over.Done, r.Over.Event, r.Money = true, "over-"+sum(t.Agency.AgencyID, tr.ID, p.PayerID), true
	tr.wake(t.Now)
	body := mustJSON(map[string]any{"event_id": r.Over.Event, "type": "claim.refile_requested", "trip_id": tr.ID,
		"insurance": map[string]any{"kind": p.Kind, "payer_name": p.Name, "member_id": c.MemberID, "group_number": ""}})
	_, err = t.event(r.Over.Event, "app", "claim.refile_requested", tr.ID, body, true)
	return err
}

// waitsForOver holds back a payer's answer while the insurer it passed the claim on
// to has not been heard. After that a person asks the patient.
func (tr *Trip) waitsForOver(payer string) (wait bool, need []ask) {
	t, o := tr.t, tr.Rec.Over
	if o == nil || o.Done || o.From != payer {
		return false, nil
	}
	if due := addDays(o.On, daysForCrossover); t.Today < due {
		tr.wake(at(due).Add(18 * time.Hour))
		return true, nil
	}
	name := o.Name
	if o.ID != "" {
		name += " (number " + o.ID + ")"
	}
	return true, []ask{{Code: "second_insurance", Subject: "over", Actions: []string{"new_card", "done"},
		Why: t.Agency.Payer(payer).Name + " passed the claim on to " + name + " on " + o.On + ", and no answer has come. Ask the patient for that card and give payer_name and member_id. Answer done if there is no such insurance: then the patient gets a bill for the rest."}}
}

// tooEarly says whether a balance comes from core before it has heard of the second
// insurer. The patient must not see it.
func (o *over) tooEarly(refile any) bool {
	return o != nil && o.Event != "" && !o.Back && refile != o.Event
}
