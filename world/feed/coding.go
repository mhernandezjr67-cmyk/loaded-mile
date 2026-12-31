package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"loadedmile/charting/chart"
	"loadedmile/coding"
	"loadedmile/world"
)

// codeScore is how the coding part read finished charts.
type codeScore struct {
	Charts     int               `json:"charts"`
	Ready      int               `json:"charts_with_no_question"`
	Needless   int               `json:"questions_on_charts_with_nothing_wrong"`
	Asked      []Count           `json:"needless_questions_by_kind"`
	Diagnosis  codeTally         `json:"main_diagnosis"`
	Level      codeTally         `json:"level_of_service"`
	Miles      codeTally         `json:"loaded_miles"`
	Places     codeTally         `json:"places"`
	Wrong      []Count           `json:"what_was_wrong"`
	NotACode   int               `json:"codes_no_payer_takes"`
	Difference map[string]string `json:"examples"`
}

// codeTally counts the answers of one kind.
type codeTally struct {
	Right int `json:"right"`
	Left  int `json:"left_to_a_person"`
	Wrong int `json:"wrong"`
}

// codes gives the coding part every ride of the year with its chart as the crew
// wrote it, and holds what it proposes against the truth.
func codes(w *world.World) (*codeScore, error) {
	r := &codeScore{Difference: map[string]string{}}
	als, bls := world.ChartSkills()
	a := coding.Agency{ALSProcedures: als, BLSProcedures: bls, ALSCalls: append(world.AssessmentCalls(), urgentCall)}
	homes := map[string][]coding.Place{} // the agency knows once and for all what its usual places are
	for _, t := range w.Trips {
		for _, p := range []*world.Place{t.Origin, t.Dest} {
			if p == nil || p.Kind == "residence" || p.Kind == "scene" {
				continue
			}
			x := coding.Place{Name: p.Name, Letter: p.Letter()}
			if !slices.Contains(homes[t.Agency.AgencyID], x) {
				homes[t.Agency.AgencyID] = append(homes[t.Agency.AgencyID], x)
			}
		}
	}
	now := time.Date(w.Year+1, 1, 15, 0, 0, 0, 0, time.UTC)
	wrong, first, asked, firstAsked := map[string]int{}, map[string]string{}, map[string]int{}, map[string]string{}
	for _, t := range w.Trips {
		if !t.Transported() || t.DiedBeforeLoading || t.CopyOf != nil {
			continue
		}
		var list []chart.Record
		for i, m := range fullChart(w, t) {
			var e chart.Event
			if err := strict(m, &e); err != nil {
				return nil, fmt.Errorf("trip %s: %w", t.TripID, err)
			}
			list = append(list, chart.Record{Event: e, UserName: e.UserID, Seq: int64(i + 1), ReceivedAt: e.MadeAt})
		}
		raw, err := json.Marshal(chart.Fold(list, now).Document())
		if err != nil {
			return nil, err
		}
		a.Places = homes[t.Agency.AgencyID]
		p, err := coding.Propose(raw, a)
		if err != nil {
			return nil, fmt.Errorf("trip %s: %w", t.TripID, err)
		}
		r.Charts++
		if p.Ready {
			r.Ready++
		}
		judge := func(to *codeTally, what, said, want string, settled bool) {
			switch {
			case !settled || said == "":
				to.Left++
			case said == want:
				to.Right++
			default:
				to.Wrong++
				k := fmt.Sprintf("%s: said %s, should be %s", what, said, want)
				wrong[k]++
				if first[k] == "" {
					first[k] = t.TripID
				}
			}
		}
		main, settled := "", false
		for _, d := range p.Diagnoses {
			if d.Main {
				main, settled = d.Code, d.Settled
			}
			if full, _, _ := coding.Exact(d.Code, t.Date, coding.Details{}); full != d.Code {
				r.NotACode++
			}
		}
		want := t.Diagnosis()
		if side, written := t.Side(); side != "" && !written && settled { // nobody could know the side
			want = main
		}
		judge(&r.Diagnosis, "diagnosis", main, want, settled)
		if p.Level != nil {
			judge(&r.Level, "level", p.Level.HCPCS, t.Code, p.Level.Settled)
		} else {
			r.Level.Left++
		}
		if p.Miles != nil && p.Miles.Tenths != nil {
			judge(&r.Miles, "miles", fmt.Sprint(*p.Miles.Tenths == int(t.Miles)), "true", p.Miles.Settled)
		} else {
			r.Miles.Left++
		}
		if p.Places != nil {
			judge(&r.Places, "places", p.Places.Modifier, t.Origin.Letter()+t.Dest.Letter(), p.Places.Settled)
		} else {
			r.Places.Left++
		}
		if len(t.Flaws) == 0 {
			for _, q := range p.Questions {
				r.Needless++
				k := q.About + ": " + plainReason(q.Question)
				asked[k]++
				if firstAsked[k] == "" {
					firstAsked[k] = t.TripID
				}
			}
		}
	}
	r.Wrong, r.Asked = counts(wrong, first), counts(asked, firstAsked)
	return r, nil
}
