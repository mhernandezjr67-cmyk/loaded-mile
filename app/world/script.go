package world

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"time"

	"loadedmile/charting/chart"
)

// script writes a chart as a tablet does: one entry with the facts, then one that
// finishes the chart. The charting part's own sample writer does the same, and
// this one follows it so that entries sent twice carry the same IDs.
type script struct {
	agency, trip, user string
	start              time.Time
	events             []chart.Event
	n                  int
}

func newScript(agency, trip, user string, start time.Time) *script {
	return &script{agency: agency, trip: trip, user: user, start: start}
}

func (s *script) event(kind string) chart.Event {
	s.n++
	h := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%d", s.agency, s.trip, s.n))
	h[6], h[8] = h[6]&0x0f|0x50, h[8]&0x3f|0x80
	return chart.Event{EventID: fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16]), AgencyID: s.agency, TripID: s.trip, DeviceID: "tablet-" + s.agency, UserID: s.user, Kind: kind,
		MadeAt: s.start.Add(time.Duration(50+s.n) * time.Minute).Format(time.RFC3339)}
}

func (s *script) set(pairs ...any) *script {
	e := s.event("edit")
	for i := 0; i < len(pairs); i += 2 {
		v := pairs[i+1]
		switch x := v.(type) {
		case int:
			v = float64(x)
		case []string:
			list := []any{}
			for _, c := range x {
				list = append(list, c)
			}
			v = list
		}
		e.Changes = append(e.Changes, chart.Change{Path: pairs[i].(string), Value: v})
	}
	s.events = append(s.events, e)
	return s
}

func (s *script) close() []chart.Event {
	rec := []chart.Record{}
	for i, e := range s.events {
		rec = append(rec, chart.Record{Event: e, UserName: s.user, Seq: int64(i + 1), ReceivedAt: e.MadeAt})
	}
	st := chart.Fold(rec, s.start.Add(24*time.Hour))
	e := s.event("close")
	for _, x := range s.events {
		e.Includes = append(e.Includes, x.EventID)
	}
	for _, q := range st.Questions {
		e.Answers = append(e.Answers, chart.Answer{QuestionID: q.ID, Question: q.Text, Text: "Not known"})
	}
	s.events = append(s.events, e)
	return slices.Clone(s.events)
}

// scrawl draws a signature. No two people, and no two trips, draw quite the same.
func scrawl(n int) string {
	return fmt.Sprintf("80,%d 140,%d 200,%d 260,%d 330,620 380,420 450,610 520,380 600,600;640,560 720,540 820,570 930,520", 500+n%97, 300+n%89, 600+n%83, 300+n/97%79)
}
