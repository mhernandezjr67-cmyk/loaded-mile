package chart

import (
	"slices"
	"time"
)

// Coded is how a choice from a list appears in the JSON output.
type Coded struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// Document is the chart as plain JSON for other software to read.
func (s *State) Document() map[string]any {
	d := map[string]any{
		"agency_id": s.AgencyID, "trip_id": s.TripID, "status": s.Status, "last_seq": s.LastSeq,
		"service_date": s.Values["trip/service_date"], "loaded_miles": s.Miles, "loaded_miles_from": s.MilesFrom,
		"open_questions": s.Questions, "conflicts": s.Conflicts, "late_entries": s.Late, "amendments": s.Amendments,
		"missing_events": s.Missing, "removed_items": s.Removed, "finished": nil, "needs_review": s.Review(),
	}
	if s.Closing != nil {
		d["finished"] = s.Closing
	}
	show := func(f *Field, v any) any {
		switch {
		case v == nil:
			return nil
		case f.Type == "code":
			return Coded{v.(string), Label(f.List, v.(string))}
		case f.Type == "codes":
			out := []Coded{}
			for _, x := range v.([]any) {
				out = append(out, Coded{x.(string), Label(f.List, x.(string))})
			}
			return out
		}
		return v
	}
	for i := range Sections {
		sec := &Sections[i]
		if !sec.Repeats {
			m := map[string]any{}
			for j := range sec.Fields {
				f := &sec.Fields[j]
				m[f.Key] = show(f, s.Values[sec.Key+"/"+f.Key])
			}
			d[sec.Key] = m
			continue
		}
		list := []map[string]any{}
		for _, id := range s.Items[sec.Key] {
			m := map[string]any{"item_id": id}
			for j := range sec.Fields {
				if f := &sec.Fields[j]; f.Key != "removed" {
					m[f.Key] = show(f, s.Values[sec.Key+"/"+id+"/"+f.Key])
				}
			}
			if sec.Key == "vitals" {
				m["gcs_total"] = nil
				if g, ok := s.GCS(id); ok {
					m["gcs_total"] = g
				}
			}
			list = append(list, m)
		}
		d[sec.Key] = list
	}
	return d
}

// Review lists why a finished chart should be looked at before anyone relies
// on it. An empty list means nothing is waiting.
func (s *State) Review() []string {
	out := []string{}
	if s.Status != "finished" {
		out = append(out, "not_finished")
	}
	if len(s.Conflicts) > 0 {
		out = append(out, "conflicts")
	}
	if slices.ContainsFunc(s.Late, func(l LateEntry) bool { return l.Decision == "waiting" }) {
		out = append(out, "late_entries_waiting")
	}
	if len(s.Missing) > 0 {
		out = append(out, "entries_not_received")
	}
	return out
}

// Age gives the patient's age on the trip date and its NEMSIS unit code. It
// uses the date of birth when there is one, and the age the crew entered when
// there is not. The unit is empty when neither is known.
func (s *State) Age() (int, string) {
	b, err1 := time.Parse("2006-01-02", s.Str("patient/birth_date"))
	d, err2 := time.Parse("2006-01-02", s.Str("trip/service_date"))
	if err1 != nil || err2 != nil || b.After(d) {
		n, ok := s.Number("patient/age")
		if u := s.Str("patient/age_units"); ok && u != "" {
			return int(n), u
		}
		return 0, ""
	}
	months := (d.Year()-b.Year())*12 + int(d.Month()) - int(b.Month())
	if d.Day() < b.Day() {
		months--
	}
	switch days := int(d.Sub(b).Hours() / 24); {
	case months >= 12 && months/12 <= 120:
		return months / 12, "2516009"
	case months >= 12:
		return 0, ""
	case months >= 1:
		return months, "2516007"
	case days >= 1:
		return days, "2516001"
	}
	return 0, ""
}
