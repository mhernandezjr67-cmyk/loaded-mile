// Package record prints what ambulance crews and dispatchers wrote down. It adds nothing, corrects nothing
// and leaves nothing out: what it cannot print, it names.
package record

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/charting/chart"

	"loadedmile/packets/paper"
)

// Printed is one finished document.
type Printed struct {
	Kind   string
	Title  string
	Date   string // the day the record is about
	Who    string // the patient, as the record names them
	PDF    []byte
	Pages  int
	Text   string   // every word on it, to compare quotes with
	Doubts []string // what a person has to look at before it goes out
}

// Agency is who made the records. Units and Crew come from the charting part, so that names are printed and not numbers.
type Agency struct {
	AgencyID string   `json:"agency_id"`
	Name     string   `json:"name"`
	NPI      string   `json:"npi,omitempty"`
	Address  []string `json:"address,omitempty"`
	Phone    string   `json:"phone,omitempty"`
	Units    []Unit   `json:"units,omitempty"`
	Crew     []Member `json:"crew,omitempty"`
}

type Unit struct {
	UnitID   string `json:"unit_id"`
	CallSign string `json:"call_sign"`
	Vehicle  string `json:"vehicle_number"`
}

type Member struct {
	UserID  string `json:"user_id"`
	First   string `json:"first_name"`
	Last    string `json:"last_name"`
	Level   string `json:"level"`
	StateID string `json:"state_id"`
}

// Chart is a chart exactly as the charting part gives it.
type Chart struct {
	AgencyID    string            `json:"agency_id"`
	TripID      string            `json:"trip_id"`
	ServiceDate string            `json:"service_date"`
	Status      string            `json:"status"`
	LastSeq     int64             `json:"last_seq"`
	Review      []string          `json:"needs_review"`
	Miles       *float64          `json:"loaded_miles"`
	MilesFrom   string            `json:"loaded_miles_from"`
	Finished    *chart.Closing    `json:"finished"`
	Questions   []chart.Question  `json:"open_questions"`
	Conflicts   []chart.Conflict  `json:"conflicts"`
	Late        []chart.LateEntry `json:"late_entries"`
	Amendments  []chart.Amendment `json:"amendments"`
	Missing     []string          `json:"missing_events"`
	Removed     []string          `json:"removed_items"`
	all         map[string]any    // everything, also what this program does not know yet
}

var headKeys = []string{"agency_id", "trip_id", "service_date", "status", "last_seq", "needs_review", "loaded_miles", "loaded_miles_from", "finished", "open_questions", "conflicts", "late_entries", "amendments", "missing_events", "removed_items"}

func ReadChart(raw []byte) (*Chart, error) {
	c := &Chart{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("the chart cannot be read: %w", err)
	}
	if err := json.Unmarshal(raw, &c.all); err != nil {
		return nil, err
	}
	if c.AgencyID == "" || c.TripID == "" || c.ServiceDate == "" {
		return nil, fmt.Errorf("the chart does not say which agency, trip or day it is about")
	}
	return c, nil
}

// Hold says why this chart may not leave the house yet. Empty means it may.
func (c *Chart) Hold() string {
	if c.Status != "finished" {
		return "the chart is not finished"
	}
	words := map[string]string{"conflicts": "two corrections disagree", "late_entries_waiting": "a late entry waits for a decision", "entries_not_received": "part of it is still on a tablet", "not_finished": "it is not finished"}
	var out []string
	for _, r := range c.Review {
		out = append(out, or(words[r], strings.ReplaceAll(r, "_", " ")))
	}
	if len(out) > 0 {
		return "the chart needs a look first: " + strings.Join(out, ", ")
	}
	return ""
}

func (c *Chart) get(section, key string) any {
	m, _ := c.all[section].(map[string]any)
	return m[key]
}

func (c *Chart) Str(section, key string) string { s, _ := c.get(section, key).(string); return s }

// Code is the code of a coded value, such as the patient's sex.
func (c *Chart) Code(section, key string) string {
	m, _ := c.get(section, key).(map[string]any)
	s, _ := m["code"].(string)
	return s
}

// Items are the entries of a repeating section.
func (c *Chart) Items(section string) []map[string]any {
	list, _ := c.all[section].([]any)
	var out []map[string]any
	for _, x := range list {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func (c *Chart) Patient() string {
	return strings.TrimSpace(strings.Join(strings.Fields(c.Str("patient", "first_name")+" "+c.Str("patient", "middle_name")+" "+c.Str("patient", "last_name")), " "))
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// printer turns chart values into words.
type printer struct {
	*paper.Paper
	a     *Agency
	c     *Chart
	words strings.Builder
}

func (p *printer) say(s string) string { p.words.WriteString(s + "\n"); return s }

func (p *printer) Heading(s string) { p.Paper.Heading(p.say(s)) }
func (p *printer) Small(s string)   { p.Paper.Small(p.say(s)) }
func (p *printer) Text(s string)    { p.Paper.Text(p.say(s)) }
func (p *printer) Facts(f []paper.Fact) {
	for _, x := range f {
		p.say(x.Name + ": " + x.Value)
	}
	p.Paper.Facts(f)
}
func (p *printer) Table(n []string, r [][]string) {
	for _, x := range r {
		p.say(strings.Join(x, " | "))
	}
	p.Paper.Table(n, r)
}

func coded(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	label, _ := m["label"].(string)
	code, _ := m["code"].(string)
	return or(label, code)
}

func (p *printer) crew(id string) string {
	for _, m := range p.a.Crew {
		if m.UserID == id {
			return strings.TrimSpace(m.First + " " + m.Last)
		}
	}
	return id
}

// who names the person behind an entry, and keeps the number so that nobody is mixed up.
func (p *printer) who(id, name string) string {
	if name == "" || name == id {
		name = p.crew(id)
	}
	if name == id || id == "" {
		return or(name, "somebody not named")
	}
	return name + " (" + id + ")"
}

func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (p *printer) unit(id string) string {
	for _, u := range p.a.Units {
		if u.UnitID == id {
			if u.Vehicle != "" && u.Vehicle != u.CallSign {
				return u.CallSign + ", vehicle " + u.Vehicle
			}
			return u.CallSign
		}
	}
	return id
}

// clock writes a time as the crew saw it. The day is added when it is not the trip's day.
func clock(s, day string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	form := "15:04"
	if t.Second() != 0 {
		form = "15:04:05"
	}
	if t.Format(time.DateOnly) != day {
		form += " on 2006-01-02"
	}
	return t.Format(form)
}

func number(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

// value writes one field. Signatures are drawn apart.
func (p *printer) value(f *chart.Field, v any) string {
	switch {
	case v == nil:
		return ""
	case f == nil:
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	switch x := v.(type) {
	case string:
		switch f.Type {
		case "time":
			return clock(x, p.c.ServiceDate)
		case "unit":
			return p.unit(x)
		case "crew":
			return p.crew(x)
		case "strokes":
			return "drawn"
		case "code": // a bare code, as corrections show it
			return or(chart.Label(f.List, x), x)
		}
		return x
	case float64:
		return strings.TrimSpace(number(x) + " " + f.Unit)
	case bool:
		return map[bool]string{true: "yes", false: "no"}[x]
	case map[string]any:
		return coded(x)
	case []any:
		var out []string
		for _, y := range x {
			if s, ok := y.(string); ok {
				out = append(out, or(chart.Label(f.List, s), s))
			} else {
				out = append(out, coded(y))
			}
		}
		return strings.Join(out, "; ")
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func (p *printer) facts(sec *chart.Section, m map[string]any, skip ...string) []paper.Fact {
	var out []paper.Fact
	for i := range sec.Fields {
		f := &sec.Fields[i]
		if m[f.Key] == nil || slices.Contains(skip, f.Key) {
			continue
		}
		out = append(out, paper.Fact{Name: f.Label, Value: p.value(f, m[f.Key])})
	}
	return append(out, p.strange(sec, m)...)
}

// strange finds values the field list does not know. A newer tablet may send them, and they are printed all the same.
func (p *printer) strange(sec *chart.Section, m map[string]any) (out []paper.Fact) {
	var keys []string
	for k, v := range m {
		if v != nil && k != "item_id" && k != "gcs_total" && !slices.ContainsFunc(sec.Fields, func(f chart.Field) bool { return f.Key == k }) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = append(out, paper.Fact{Name: k, Value: p.value(nil, m[k])})
	}
	return
}

func field(path string) *chart.Field {
	parts := strings.Split(path, "/")
	for i := range chart.Sections {
		if s := &chart.Sections[i]; s.Key == parts[0] {
			for j := range s.Fields {
				if s.Fields[j].Key == parts[len(parts)-1] {
					return &s.Fields[j]
				}
			}
		}
	}
	return nil
}

func (p *printer) changes(list []chart.ShownChange) [][]string {
	var rows [][]string
	for _, ch := range list {
		f := field(ch.Path)
		rows = append(rows, []string{ch.Label, or(p.value(f, ch.From), "blank"), or(p.value(f, ch.To), "blank")})
	}
	return rows
}

func start(a *Agency, c *Chart, kind, title string, made time.Time) *printer {
	who := or(c.Patient(), "Name not recorded")
	if d := c.Str("patient", "birth_date"); d != "" {
		who += ", born " + d
	}
	head := [2]string{who, "Trip " + c.TripID + ", " + c.ServiceDate}
	return &printer{Paper: paper.New(title, head, a.Name, made), a: a, c: c}
}

func (p *printer) done(kind, title string, doubts ...string) (*Printed, error) {
	pdf, n, err := p.Paper.Done()
	if err != nil {
		return nil, err
	}
	if len(p.Unknown) > 0 {
		doubts = append(doubts, "These characters could not be printed and are spelled out: "+strings.Join(p.Unknown, " "))
	}
	return &Printed{Kind: kind, Title: title, Date: p.c.ServiceDate, Who: p.c.Patient(), PDF: pdf, Pages: n, Text: p.words.String(), Doubts: doubts}, nil
}

// RunReport prints the whole chart. made is the time the chart was last changed, not today,
// so printing it twice gives the same document.
func RunReport(a *Agency, c *Chart) (*Printed, error) {
	const title = "Patient care report"
	p := start(a, c, "run_report", title, c.changed())
	p.Facts([]paper.Fact{{Name: "Agency", Value: a.Name}, {Name: "Trip number", Value: c.TripID}, {Name: "Date of the trip", Value: c.ServiceDate}, {Name: "Record version", Value: strconv.FormatInt(c.LastSeq, 10)}})
	for i := range chart.Sections {
		sec := &chart.Sections[i]
		if sec.Key == "signatures" {
			continue // printed last
		}
		if !sec.Repeats {
			m, _ := c.all[sec.Key].(map[string]any)
			var long, short []paper.Fact
			for _, f := range p.facts(sec, m) {
				if len(f.Value) > 160 || sec.Key == "narrative" {
					long = append(long, f)
				} else {
					short = append(short, f)
				}
			}
			if sec.Key == "mileage" && c.Miles != nil {
				short = append(short, paper.Fact{Name: "Miles with the patient", Value: number(*c.Miles) + ", from the " + or(strings.ReplaceAll(c.MilesFrom, "_", " "), "chart")})
			}
			if len(short)+len(long) == 0 {
				continue
			}
			p.Heading(sec.Label)
			p.Facts(short)
			for _, f := range long {
				if f.Name != sec.Label {
					p.Small(f.Name)
				}
				p.Text(f.Value)
			}
			continue
		}
		items := c.Items(sec.Key)
		if len(items) == 0 {
			continue
		}
		p.Heading(sec.Label)
		if sec.Key == "crew" {
			var rows [][]string
			for _, m := range items {
				id, _ := m["user_id"].(string)
				state := ""
				for _, x := range a.Crew {
					if x.UserID == id {
						state = x.StateID
					}
				}
				rest := ""
				for _, f := range p.strange(sec, m) {
					rest += f.Name + ": " + f.Value + " "
				}
				rows = append(rows, []string{p.crew(id), coded(m["level"]), p.value(field("crew/x/roles"), m["roles"]), state, strings.TrimSpace(rest)})
			}
			p.Table([]string{"Name", "Certification", "Role on this trip", "State number", "Other"}, rows)
			continue
		}
		p.table(sec, items)
	}
	if err := p.signatures(); err != nil {
		return nil, err
	}
	if c.Finished != nil {
		p.Heading("Finishing the chart")
		p.Text(fmt.Sprintf("Finished by %s at %s.", p.who(c.Finished.UserID, c.Finished.User), clock(c.Finished.At, "")))
		var rows [][]string
		for _, x := range c.Finished.Answers {
			rows = append(rows, []string{x.Question, x.Text})
		}
		p.Table([]string{"Question the tablet asked", "The crew's answer"}, rows)
	}
	if len(c.Amendments) > 0 {
		p.Heading("Corrections made after the chart was finished")
		for _, m := range c.Amendments {
			p.Small(fmt.Sprintf("%s, %s. Reason: %s", p.who(m.UserID, m.User), clock(m.MadeAt, ""), or(m.Reason, "none given")))
			if len(m.Changes) == 0 {
				p.Text("This entry decided about a late entry and changed no field itself.")
			}
			p.Table([]string{"Field", "Before", "After"}, p.changes(m.Changes))
		}
	}
	if len(c.Late) > 0 {
		p.Heading("Entries that arrived after the chart was finished")
		words := map[string]string{"waiting": "not decided yet, not part of the chart above", "accepted": "added to the chart above", "left_out": "left out of the chart above", "same_as_chart": "the same as the chart"}
		for _, l := range c.Late {
			p.Small(fmt.Sprintf("%s, %s: %s", p.who(l.UserID, l.User), clock(l.MadeAt, ""), or(words[l.Decision], l.Decision)))
			p.Table([]string{"Field", "The chart said", "This entry said"}, p.changes(l.Changes))
		}
	}
	if len(c.Removed) > 0 {
		p.Heading("Taken out by the crew")
		p.Text(fmt.Sprintf("%d entries were removed before or after finishing. They stay in the tablet system's history: %s.", len(c.Removed), strings.Join(c.Removed, ", ")))
	}
	var more []string // whole parts this program has never heard of
	for k, v := range c.all {
		if v != nil && !slices.Contains(headKeys, k) && !slices.ContainsFunc(chart.Sections, func(s chart.Section) bool { return s.Key == k }) {
			more = append(more, k)
		}
	}
	if len(more) > 0 {
		slices.Sort(more)
		p.Heading("Other entries")
		for _, k := range more {
			raw, _ := json.Marshal(c.all[k])
			p.Small(k)
			p.Text(string(raw))
		}
	}
	p.f()
	return p.done("run_report", title)
}

func (p *printer) f() {
	p.Heading("About this printout")
	p.Text("Every value the crew recorded is printed. A field that is not shown was left blank. Times are local, as the crew saw them. Nothing was changed or added when this was printed.")
}

// changed is when the record last changed.
func (c *Chart) changed() time.Time {
	best := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	note := func(s string) {
		if t, err := time.Parse(time.RFC3339, s); err == nil && t.After(best) {
			best = t.UTC()
		}
	}
	if c.Finished != nil {
		note(c.Finished.At)
	}
	for _, m := range c.Amendments {
		note(m.MadeAt)
	}
	for _, m := range c.Late {
		note(m.MadeAt)
	}
	return best
}

// table prints a repeating section: small numbers as a table, the rest of each item under it.
func (p *printer) table(sec *chart.Section, items []map[string]any) {
	inTable := func(f *chart.Field) bool {
		switch sec.Key {
		case "vitals":
			return f.Type == "time" || f.Type == "number"
		case "medications", "treatments":
			return true
		}
		return false
	}
	names := []string{}
	for i := range sec.Fields {
		if inTable(&sec.Fields[i]) {
			n := sec.Fields[i].Label
			if u := sec.Fields[i].Unit; u != "" {
				n += " " + u
			}
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		for i, m := range items {
			p.Small(fmt.Sprintf("%s %d", title(or(sec.Item, sec.Label)), i+1))
			p.Facts(p.facts(sec, m))
		}
		return
	}
	if sec.Key == "vitals" {
		names = append(names, "GCS total")
	}
	var rows [][]string
	var under []struct {
		title string
		facts []paper.Fact
	}
	for i, m := range items {
		row, rest := []string{}, []paper.Fact{}
		for j := range sec.Fields {
			f := &sec.Fields[j]
			v := p.value(f, m[f.Key])
			if inTable(f) {
				if x, ok := m[f.Key].(float64); ok {
					v = number(x) // the unit stands in the column's name
				}
				row = append(row, v)
			} else if v != "" {
				rest = append(rest, paper.Fact{Name: f.Label, Value: v})
			}
		}
		if sec.Key == "vitals" {
			g := ""
			if x, ok := m["gcs_total"].(float64); ok {
				g = number(x)
			}
			row = append(row, g)
		}
		rest = append(rest, p.strange(sec, m)...)
		rows = append(rows, row)
		if len(rest) > 0 {
			at, _ := m["time"].(string)
			under = append(under, struct {
				title string
				facts []paper.Fact
			}{strings.TrimSpace(fmt.Sprintf("%s %d %s", title(or(sec.Item, sec.Label)), i+1, clock(at, p.c.ServiceDate))), rest})
		}
	}
	p.Table(names, rows)
	for _, u := range under {
		p.Small(u.title)
		p.Facts(u.facts)
	}
}

func (p *printer) signatures() error {
	sec := &chart.Sections[slices.IndexFunc(chart.Sections, func(s chart.Section) bool { return s.Key == "signatures" })]
	items := p.c.Items("signatures")
	p.Heading(sec.Label)
	if len(items) == 0 {
		p.Text("Nobody signed.")
	}
	for i, m := range items {
		p.Room(62) // the name, the facts and the drawing stay on one page
		p.Small(fmt.Sprintf("Signature %d: %s", i+1, or(coded(m["signer"]), "signer not recorded")))
		p.Facts(p.facts(sec, m, "signer", "strokes"))
		ink, _ := m["strokes"].(string)
		if !p.Signature(ink) {
			p.Text("Nothing is drawn.")
		}
	}
	return nil
}

// SignatureForm prints the signatures alone, with the trip they belong to.
func SignatureForm(a *Agency, c *Chart) (*Printed, error) {
	const title = "Signatures"
	p := start(a, c, "signature", title, c.changed())
	p.Facts([]paper.Fact{{Name: "Agency", Value: a.Name}, {Name: "Trip number", Value: c.TripID}, {Name: "Date of the trip", Value: c.ServiceDate}, {Name: "Patient", Value: or(c.Patient(), "Name not recorded")},
		{Name: "Picked up at", Value: or(c.Str("transport", "pickup_name"), or(c.Str("transport", "pickup_address"), "not recorded"))}, {Name: "Taken to", Value: or(c.Str("transport", "destination_name"), or(c.Str("transport", "destination_address"), "not recorded"))}})
	if err := p.signatures(); err != nil {
		return nil, err
	}
	p.Text("Copied from the patient care report, record version " + strconv.FormatInt(c.LastSeq, 10) + ".")
	return p.done("signature", title)
}

// MileageRecord prints the odometer readings and what was made of them.
func MileageRecord(a *Agency, c *Chart) (*Printed, error) {
	const title = "Mileage record"
	p := start(a, c, "mileage_record", title, c.changed())
	sec := &chart.Sections[slices.IndexFunc(chart.Sections, func(s chart.Section) bool { return s.Key == "mileage" })]
	m, _ := c.all["mileage"].(map[string]any)
	p.Facts([]paper.Fact{{Name: "Agency", Value: a.Name}, {Name: "Unit", Value: or(p.unit(c.Str("trip", "unit")), "not recorded")}, {Name: "Trip number", Value: c.TripID}, {Name: "Date of the trip", Value: c.ServiceDate}})
	p.Heading(sec.Label)
	p.Facts(p.facts(sec, m))
	var doubts []string
	if c.Miles != nil {
		p.Text(fmt.Sprintf("Miles with the patient: %s, from the %s.", number(*c.Miles), or(strings.ReplaceAll(c.MilesFrom, "_", " "), "chart")))
	} else {
		p.Text("The record does not show how many miles the patient was carried.")
		doubts = append(doubts, "The chart does not show the miles with the patient.")
	}
	var rows [][]string
	for _, x := range c.Amendments {
		for _, ch := range x.Changes {
			if strings.HasPrefix(ch.Path, "mileage/") {
				f := field(ch.Path)
				rows = append(rows, []string{ch.Label, or(p.value(f, ch.From), "blank"), or(p.value(f, ch.To), "blank"), p.who(x.UserID, x.User) + ", " + clock(x.MadeAt, ""), x.Reason})
			}
		}
	}
	if len(rows) > 0 {
		p.Heading("Corrections")
		p.Table([]string{"Field", "Before", "After", "Who and when", "Reason"}, rows)
	}
	p.Text("Copied from the patient care report, record version " + strconv.FormatInt(c.LastSeq, 10) + ".")
	return p.done("mileage_record", title, doubts...)
}
