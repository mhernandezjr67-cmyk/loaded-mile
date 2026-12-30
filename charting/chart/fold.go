package chart

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

// Head is a value that no later entry has replaced. A field with two heads
// that differ was changed in two places by people who had not seen each other.
type Head struct {
	EventID string `json:"event_id"`
	Value   any    `json:"value"`
	UserID  string `json:"user_id"`
	User    string `json:"user_name"`
	MadeAt  string `json:"made_at"`
	Device  string `json:"device_id"`
}

type Conflict struct {
	Kind  string `json:"kind"` // two_values, removed_and_changed
	Path  string `json:"path"`
	Label string `json:"label"`
	Heads []Head `json:"versions"`
}

// LateEntry was made without being part of the chart that was locked. It is
// kept and shown, and joins the chart only when someone accepts it.
type LateEntry struct {
	EventID    string        `json:"event_id"`
	UserID     string        `json:"user_id"`
	User       string        `json:"user_name"`
	MadeAt     string        `json:"made_at"`
	ReceivedAt string        `json:"received_at,omitempty"`
	Changes    []ShownChange `json:"changes"`
	Decision   string        `json:"decision"` // waiting, accepted, left_out, same_as_chart
}

type ShownChange struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	From  any    `json:"from"`
	To    any    `json:"to"`
}

type Amendment struct {
	EventID    string        `json:"event_id"`
	UserID     string        `json:"user_id"`
	User       string        `json:"user_name"`
	MadeAt     string        `json:"made_at"`
	ReceivedAt string        `json:"received_at,omitempty"`
	Reason     string        `json:"reason"`
	Changes    []ShownChange `json:"changes"`
	Settles    []string      `json:"settles,omitempty"`
}

type Closing struct {
	EventID string   `json:"event_id"`
	UserID  string   `json:"user_id"`
	User    string   `json:"user_name"`
	At      string   `json:"made_at"`
	Answers []Answer `json:"answers"`
}

// State is a chart worked out from its events.
type State struct {
	AgencyID   string              `json:"agency_id"`
	TripID     string              `json:"trip_id"`
	Status     string              `json:"status"` // open, finished
	Closing    *Closing            `json:"closing,omitempty"`
	Values     map[string]any      `json:"values"`
	Versions   map[string][]string `json:"versions"` // path -> event IDs a new entry replaces
	Items      map[string][]string `json:"items"`    // section -> item IDs, removed ones left out
	Removed    []string            `json:"removed"`  // "section/item"
	Conflicts  []Conflict          `json:"conflicts"`
	Late       []LateEntry         `json:"late_entries"`
	Amendments []Amendment         `json:"amendments"`
	Missing    []string            `json:"missing_events"` // named at closing but not received
	Miles      *float64            `json:"loaded_miles"`
	MilesFrom  string              `json:"loaded_miles_from,omitempty"` // odometer, trip_meter
	Questions  []Question          `json:"questions"`
	Needed     []Question          `json:"needed_to_close"`
	LastSeq    int64               `json:"last_seq"`

	crew map[string]bool
}

// Fold works out the chart. Records from the server come first, in seq order,
// followed by entries still waiting on this tablet. Edits give the same answer
// in any order; only which closing counts depends on the server's order.
func Fold(records []Record, now time.Time) *State {
	s := &State{Status: "open", Values: map[string]any{}, Versions: map[string][]string{}, Items: map[string][]string{},
		Removed: []string{}, Conflicts: []Conflict{}, Late: []LateEntry{}, Amendments: []Amendment{}, Missing: []string{}}
	have := map[string]bool{}
	var lock *Record
	for i := range records {
		r := &records[i]
		have[r.EventID] = true
		s.AgencyID, s.TripID = r.AgencyID, r.TripID
		s.LastSeq = max(s.LastSeq, r.Seq)
		if r.Kind == "close" && lock == nil {
			lock = r
		}
	}
	included := map[string]bool{}
	if lock != nil {
		s.Status = "finished"
		s.Closing = &Closing{lock.EventID, lock.UserID, lock.UserName, lock.MadeAt, append([]Answer{}, lock.Answers...)}
		for _, id := range lock.Includes {
			included[id] = true
			if !have[id] {
				s.Missing = append(s.Missing, id)
			}
		}
	}

	heads := map[string][]Head{}
	replaced := map[string]bool{} // path + " " + event ID
	value := func(path string) any {
		if h := heads[path]; len(h) > 0 {
			return h[0].Value
		}
		return nil
	}
	apply := func(r *Record) (shown []ShownChange) {
		for _, c := range r.Changes {
			from := value(c.Path)
			for _, id := range c.Replaces {
				replaced[c.Path+" "+id] = true
			}
			h := heads[c.Path]
			if !slices.ContainsFunc(h, func(x Head) bool { return x.EventID == r.EventID }) {
				h = append(h, Head{r.EventID, c.Value, r.UserID, r.UserName, r.MadeAt, r.DeviceID})
			}
			heads[c.Path] = slices.DeleteFunc(h, func(x Head) bool { return replaced[c.Path+" "+x.EventID] })
			shown = append(shown, ShownChange{c.Path, pathLabel(c.Path), from, c.Value})
		}
		return
	}

	var late []*Record
	settled := map[string]string{}
	var after []*Record
	for i := range records {
		r := &records[i]
		switch {
		case r.Kind == "edit" && (lock == nil || included[r.EventID]):
			apply(r)
		case r.Kind == "edit" || r.Kind == "amend" && lock == nil:
			late = append(late, r)
		case r.Kind == "amend":
			after = append(after, r)
		}
	}
	for _, r := range after {
		a := Amendment{r.EventID, r.UserID, r.UserName, r.MadeAt, r.ReceivedAt, r.Reason, []ShownChange{}, r.Settles}
		a.Changes = append(a.Changes, apply(r)...)
		s.Amendments = append(s.Amendments, a)
		for _, id := range r.Settles {
			if len(r.Changes) > 0 {
				settled[id] = "accepted"
			} else if settled[id] == "" {
				settled[id] = "left_out"
			}
		}
	}
	for _, r := range late {
		l := LateEntry{r.EventID, r.UserID, r.UserName, r.MadeAt, r.ReceivedAt, nil, settled[r.EventID]}
		same := true
		for _, c := range r.Changes {
			cur := value(c.Path)
			same = same && reflect.DeepEqual(cur, c.Value)
			l.Changes = append(l.Changes, ShownChange{c.Path, pathLabel(c.Path), cur, c.Value})
		}
		if l.Decision == "" {
			l.Decision = "waiting"
			if same {
				l.Decision = "same_as_chart"
			}
		}
		s.Late = append(s.Late, l)
	}

	// Items: which exist, which were removed, and which were removed on one
	// tablet while someone changed them on another.
	items := map[string]map[string]bool{}
	for path, h := range heads {
		sec, item, _ := Split(path)
		if sec == nil || !sec.Repeats || len(h) == 0 {
			continue
		}
		if items[sec.Key] == nil {
			items[sec.Key] = map[string]bool{}
		}
		items[sec.Key][item] = true
	}
	gone := map[string]bool{}
	for sec, set := range items {
		for item := range set {
			base := sec + "/" + item + "/"
			rem := heads[base+"removed"]
			on := slices.ContainsFunc(rem, func(h Head) bool { return h.Value != nil })
			if !on {
				s.Items[sec] = append(s.Items[sec], item)
				continue
			}
			saw := map[string]bool{}
			for i := range records {
				for _, c := range records[i].Changes {
					if c.Path == base+"removed" && slices.ContainsFunc(rem, func(h Head) bool { return h.EventID == records[i].EventID }) {
						for _, id := range c.Replaces {
							saw[id] = true
						}
						saw[records[i].EventID] = true
					}
				}
			}
			var unseen []Head
			for _, f := range sectionByKey[sec].Fields {
				for _, h := range heads[base+f.Key] {
					if f.Key != "removed" && !saw[h.EventID] {
						unseen = append(unseen, h)
					}
				}
			}
			if len(unseen) > 0 {
				s.Items[sec] = append(s.Items[sec], item)
				s.Conflicts = append(s.Conflicts, Conflict{"removed_and_changed", base + "removed", "Removed " + sectionByKey[sec].Item, append(slices.Clone(rem), unseen...)})
				continue
			}
			gone[sec+"/"+item] = true
			s.Removed = append(s.Removed, sec+"/"+item)
		}
	}
	sort.Strings(s.Removed)
	for path, h := range heads {
		for _, x := range h {
			s.Versions[path] = append(s.Versions[path], x.EventID)
		}
		if v := value(path); v != nil {
			s.Values[path] = v
		}
		p := strings.Split(path, "/")
		if len(p) == 3 && (gone[p[0]+"/"+p[1]] || p[2] == "removed") {
			continue
		}
		for _, x := range h[min(1, len(h)):] {
			if !reflect.DeepEqual(x.Value, h[0].Value) {
				s.Conflicts = append(s.Conflicts, Conflict{"two_values", path, pathLabel(path), h})
				break
			}
		}
	}
	sort.Slice(s.Conflicts, func(i, j int) bool { return s.Conflicts[i].Path < s.Conflicts[j].Path })
	for sec, ids := range s.Items {
		sort.Slice(ids, func(i, j int) bool {
			a, b := s.when(sec+"/"+ids[i]+"/time"), s.when(sec+"/"+ids[j]+"/time")
			if !a.Equal(b) {
				return !a.IsZero() && (b.IsZero() || a.Before(b))
			}
			return ids[i] < ids[j]
		})
	}
	s.miles()
	s.ask(now)
	return s
}

func pathLabel(path string) string {
	sec, item, f := Split(path)
	switch {
	case f == nil:
		return path
	case item == "":
		return sec.Label + ": " + f.Label
	}
	return strings.ToUpper(sec.Item[:1]) + sec.Item[1:] + ": " + f.Label
}

// Str, Has, Codes and number read a value of the finished picture.
func (s *State) Str(path string) string { v, _ := s.Values[path].(string); return v }
func (s *State) Has(path string) bool   { return s.Values[path] != nil }
func (s *State) Codes(path string) (out []string) {
	list, _ := s.Values[path].([]any)
	for _, x := range list {
		if c, ok := x.(string); ok {
			out = append(out, c)
		}
	}
	return
}
func (s *State) Number(path string) (float64, bool) { v, ok := s.Values[path].(float64); return v, ok }
func (s *State) when(path string) time.Time {
	t, _ := time.Parse(time.RFC3339, s.Str(path))
	return t
}

// tenths keeps mileage arithmetic exact.
func tenths(n float64) int64 {
	if n < 0 {
		return -tenths(-n)
	}
	return int64(n*10 + 0.5)
}

// miles works out loaded miles from the odometer, or the trip meter if the
// odometer was not written down. It never fills a gap with a guess.
func (s *State) miles() {
	a, okA := s.Number("mileage/odo_scene")
	b, okB := s.Number("mileage/odo_destination")
	if okA && okB && b >= a {
		m := float64(tenths(b)-tenths(a)) / 10
		s.Miles, s.MilesFrom = &m, "odometer"
	} else if m, ok := s.Number("mileage/trip_meter"); ok && !(okA && okB) {
		s.Miles, s.MilesFrom = &m, "trip_meter"
	}
}
