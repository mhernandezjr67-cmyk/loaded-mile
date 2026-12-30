package chart

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// An Event is one thing one person did on one tablet. Events are only ever
// added. Nothing on a chart is changed or deleted in place.
type Event struct {
	EventID  string   `json:"event_id"`
	AgencyID string   `json:"agency_id"`
	TripID   string   `json:"trip_id"`
	DeviceID string   `json:"device_id"`
	UserID   string   `json:"user_id"`
	Kind     string   `json:"kind"` // edit, close, amend
	MadeAt   string   `json:"made_at"`
	Changes  []Change `json:"changes,omitempty"`
	Reason   string   `json:"reason,omitempty"`   // amend: why
	Includes []string `json:"includes,omitempty"` // close: every entry the closing tablet could see
	Answers  []Answer `json:"answers,omitempty"`  // close: what the crew said about facts left open
	Settles  []string `json:"settles,omitempty"`  // amend: late entries this decides on
}

// A Change sets one field. Replaces names the entries whose value the person
// was looking at, so two people who changed the same field without seeing each
// other can be told apart from one who corrected the other.
type Change struct {
	Path     string   `json:"path"`
	Value    any      `json:"value"` // null clears the field
	Replaces []string `json:"replaces,omitempty"`
}

type Answer struct {
	QuestionID string `json:"question_id"`
	Question   string `json:"question"`
	Text       string `json:"answer"`
}

// A Record is an event as the server keeps it. Entries still waiting on a
// tablet have no Seq.
type Record struct {
	Event
	UserName      string `json:"user_name"`
	Seq           int64  `json:"seq,omitempty"`
	ReceivedAt    string `json:"received_at,omitempty"`
	ClockOffsetMS int64  `json:"clock_offset_ms,omitempty"` // tablet clock minus server clock
}

var (
	idRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	uuidRE   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	zipRE    = regexp.MustCompile(`^\d{5}(-\d{4})?$`)
	stateRE  = regexp.MustCompile(`^[A-Z]{2}$`)
	countyRE = regexp.MustCompile(`^\d{5}$`)
	phoneRE  = regexp.MustCompile(`^[2-9]\d\d-[2-9]\d\d-\d{4}$`)
	strokeRE = regexp.MustCompile(`^\d{1,4},\d{1,4}( \d{1,4},\d{1,4})*(;\d{1,4},\d{1,4}( \d{1,4},\d{1,4})*)*$`)
)

// GoodID reports whether s can be an agency_id, trip_id, device_id or user_id.
func GoodID(s string) bool { return idRE.MatchString(s) }

// Validate says what is wrong with an event, or returns nil.
func (e *Event) Validate() error {
	if !uuidRE.MatchString(e.EventID) {
		return fmt.Errorf("event_id must be a lower-case UUID")
	}
	for _, x := range [][2]string{{"agency_id", e.AgencyID}, {"trip_id", e.TripID}, {"device_id", e.DeviceID}, {"user_id", e.UserID}} {
		if !GoodID(x[1]) {
			return fmt.Errorf("%s is missing or has characters that are not allowed", x[0])
		}
	}
	if len(e.TripID) < 3 || len(e.TripID) > 50 {
		return fmt.Errorf("trip_id must have 3 to 50 characters")
	}
	if _, err := time.Parse(time.RFC3339, e.MadeAt); err != nil {
		return fmt.Errorf("made_at must be a time such as 2026-12-30T14:07:00-06:00")
	}
	if len(e.Changes) > 200 || len(e.Includes) > 20000 || len(e.Answers) > 500 || len(e.Settles) > 2000 {
		return fmt.Errorf("too many items in one event")
	}
	for _, ids := range [][]string{e.Includes, e.Settles} {
		for _, id := range ids {
			if !uuidRE.MatchString(id) {
				return fmt.Errorf("includes and settles must list event IDs")
			}
		}
	}
	switch e.Kind {
	case "edit":
		if len(e.Changes) == 0 {
			return fmt.Errorf("an edit needs at least one change")
		}
	case "amend":
		if strings.TrimSpace(e.Reason) == "" {
			return fmt.Errorf("a change to a finished chart needs a reason")
		}
		if len(e.Changes) == 0 && len(e.Settles) == 0 {
			return fmt.Errorf("an amendment needs a change or a late entry to decide on")
		}
	case "close":
		if len(e.Changes) > 0 {
			return fmt.Errorf("closing a chart cannot also change it")
		}
	default:
		return fmt.Errorf("kind must be edit, close or amend")
	}
	if utf8.RuneCountInString(e.Reason) > 1000 {
		return fmt.Errorf("the reason is too long")
	}
	for _, a := range e.Answers {
		if len(a.Text) > 4000 || len(a.Question) > 2000 || len(a.QuestionID) > 300 {
			return fmt.Errorf("an answer is too long")
		}
	}
	seen := map[string]bool{}
	for _, c := range e.Changes {
		if seen[c.Path] {
			return fmt.Errorf("%s is changed twice in one event", c.Path)
		}
		seen[c.Path] = true
		if len(c.Replaces) > 5000 {
			return fmt.Errorf("too many items in one event")
		}
		if err := CheckValue(c.Path, c.Value); err != nil {
			return err
		}
	}
	return nil
}

// CheckValue says whether a value fits its field.
func CheckValue(path string, v any) error {
	_, _, f := Split(path)
	if f == nil {
		return fmt.Errorf("there is no field %q", path)
	}
	if v == nil {
		return nil
	}
	bad := func(why string) error { return fmt.Errorf("%s: %s", f.Label, why) }
	if f.Type == "number" {
		n, ok := v.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return bad("enter a number")
		}
		if n < f.Min || n > f.Max {
			return bad(fmt.Sprintf("must be from %s to %s", Num(f.Min), Num(f.Max)))
		}
		if p := math.Pow10(f.Decimals); math.Abs(n*p-math.Round(n*p)) > 1e-6*math.Max(1, math.Abs(n*p)/1e6) {
			if f.Decimals == 0 {
				return bad("must be a whole number")
			}
			return bad(fmt.Sprintf("can have at most %d decimal places", f.Decimals))
		}
		return nil
	}
	if f.Type == "codes" {
		list, ok := v.([]any)
		if !ok || len(list) == 0 || len(list) > 60 {
			return bad("must be a list of choices, or null")
		}
		seen := map[string]bool{}
		for _, x := range list {
			s, _ := x.(string)
			if _, ok := labels[f.List][s]; !ok || seen[s] {
				return bad("has a choice that is not on the list")
			}
			seen[s] = true
		}
		return nil
	}
	s, ok := v.(string)
	if !ok {
		return bad("must be text")
	}
	if strings.TrimSpace(s) == "" {
		return bad("send null to clear a field")
	}
	if f.MaxLen > 0 && utf8.RuneCountInString(s) > f.MaxLen {
		return bad(fmt.Sprintf("is longer than %d characters", f.MaxLen))
	}
	for _, r := range s {
		if r < 0x20 && r != '\n' && r != '\t' || r == 0xFFFE || r == 0xFFFF || r == utf8.RuneError {
			return bad("has a character that cannot be stored")
		}
	}
	switch f.Type {
	case "code":
		if _, ok := labels[f.List][s]; !ok {
			return bad("is not on the list")
		}
	case "date":
		if d, err := time.Parse("2006-01-02", s); err != nil || d.Year() < 1890 || d.Year() > 2049 {
			return bad("must be a date such as 2026-12-30")
		} else if f.Key != "birth_date" && d.Year() < 1950 {
			return bad("is too long ago")
		}
	case "time":
		if d, err := time.Parse(time.RFC3339, s); err != nil || d.Year() < 1950 || d.Year() > 2049 {
			return bad("must be a time such as 2026-12-30T14:07:00-06:00")
		}
	case "crew":
		if !GoodID(s) {
			return bad("must be a user ID")
		}
	case "strokes":
		if !strokeRE.MatchString(s) {
			return bad("is not a drawn signature")
		}
	}
	for name, re := range map[string]*regexp.Regexp{"zip": zipRE, "state": stateRE, "county": countyRE, "phone": phoneRE} {
		if f.Format == name && !re.MatchString(s) {
			return bad(map[string]string{
				"zip": "must be 5 digits, or 5 and 4", "state": "must be two letters",
				"county": "must be 5 digits", "phone": "must look like 281-555-0142",
			}[name])
		}
	}
	return nil
}

// Num writes a number without trailing zeros.
func Num(n float64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
