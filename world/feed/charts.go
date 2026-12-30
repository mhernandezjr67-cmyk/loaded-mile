package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/charting/chart"
	"loadedmile/charting/setup"
	"loadedmile/world"
)

// chartScore is how the charting part did.
type chartScore struct {
	Charts        int               `json:"charts"`
	Entries       int               `json:"entries"`
	Refused       int               `json:"entries_refused"`
	RefusedWhy    map[string]int    `json:"entries_refused_why"`
	NotFinished   int               `json:"charts_not_finished"`
	Gaps          int               `json:"planted_gaps"`
	Noticed       int               `json:"planted_gaps_asked_about"`
	MissedGaps    map[string]int    `json:"planted_gaps_not_asked_about"`
	Clean         int               `json:"charts_with_nothing_wrong"`
	Needless      int               `json:"charts_with_nothing_wrong_that_got_a_question"`
	NeedlessWhy   map[string]int    `json:"needless_questions"`
	WrongMiles    int               `json:"charts_with_wrong_miles"`
	WrongFacts    int               `json:"charts_with_a_changed_fact"`
	FirstNeedless map[string]string `json:"needless_question_examples"`
}

// charts writes every trip as a crew would, folds it with the charting part's
// own code and holds the finished chart against the truth.
func charts(w *world.World) (*chartScore, error) {
	s := &chartScore{RefusedWhy: map[string]int{}, MissedGaps: map[string]int{}, NeedlessWhy: map[string]int{}, FirstNeedless: map[string]string{}}
	raw, _ := json.Marshal(w.ChartAgencies())
	if _, err := setup.Read(raw); err != nil {
		return nil, fmt.Errorf("the agencies file: %w", err)
	}
	now := time.Date(w.Year+1, 1, 15, 0, 0, 0, 0, time.UTC)
	for _, t := range w.Trips {
		s.Charts++
		var list []chart.Record
		for i, m := range w.Chart(t) {
			var e chart.Event
			if err := strict(m, &e); err != nil {
				return nil, fmt.Errorf("trip %s: %w", t.TripID, err)
			}
			s.Entries++
			if err := e.Validate(); err != nil {
				s.Refused++
				s.RefusedWhy[plainReason(err.Error())]++
				continue
			}
			list = append(list, chart.Record{Event: e, UserName: e.UserID, Seq: int64(i + 1), ReceivedAt: e.MadeAt})
		}
		st := chart.Fold(list, now)
		if st.Status != "finished" || len(st.Review()) > 0 {
			s.NotFinished++
		}
		doc := st.Document()
		planted := 0
		for _, f := range t.Flaws {
			part := world.ChartGaps[f.Kind]
			if part == "" || !t.Transported() || f.Kind == "no_signature" && (t.DiedAfterLoading || t.DiedBeforeLoading) {
				continue
			}
			planted++
			s.Gaps++
			if slices.ContainsFunc(st.Questions, func(q chart.Question) bool {
				return slices.ContainsFunc(q.Paths, func(p string) bool { return strings.HasPrefix(p, part) })
			}) {
				s.Noticed++
			} else {
				s.MissedGaps[f.Kind]++
			}
		}
		if planted == 0 {
			s.Clean++
			if len(st.Questions) > 0 {
				s.Needless++
				for _, q := range st.Questions {
					k := plainReason(q.Text)
					s.NeedlessWhy[k]++
					if s.FirstNeedless[k] == "" {
						s.FirstNeedless[k] = t.TripID
					}
				}
			}
		}
		if t.Transported() && !t.Has("no_miles") && (st.Miles == nil || int64(*st.Miles*10+0.5) != t.Miles) {
			s.WrongMiles++
		}
		if doc["service_date"] != t.Date || st.Str("situation/impression") != "" && t.Transported() && st.Str("patient/birth_date") != t.Patient.Birth {
			s.WrongFacts++
		}
	}
	return s, nil
}
