package book

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"loadedmile/response/rule"
)

// Facts is what a source says about a call.
type Facts struct {
	CallID     string        `json:"call_id"`
	Received   *time.Time    `json:"received,omitempty"`
	Complete   *time.Time    `json:"complete,omitempty"`
	Dispatched *time.Time    `json:"dispatched,omitempty"`
	Arrived    *time.Time    `json:"arrived,omitempty"`
	Cancelled  *time.Time    `json:"cancelled,omitempty"`
	Category   string        `json:"category,omitempty"`
	Changes    []rule.Change `json:"changes,omitempty"`
	Zone       string        `json:"zone,omitempty"`
	Unit       string        `json:"unit,omitempty"`
	// Its times stand in the hour that comes twice in autumn, and can also be read this way. The one above takes longest.
	Short []*time.Time `json:"or_shorter,omitempty"`
}

func (f *Facts) times() []**time.Time {
	return []**time.Time{&f.Received, &f.Complete, &f.Dispatched, &f.Arrived, &f.Cancelled}
}

// Refused is a row that could not be taken, and why.
type Refused struct {
	Row    int    `json:"row"` // as a spreadsheet counts: the names stand in row 1
	CallID string `json:"call_id"`
	Why    string `json:"why"`
}

var layouts = []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "1/2/2006 15:04:05", "1/2/2006 3:04:05 PM", "2006-01-02 3:04:05 PM"}
var noSeconds = regexp.MustCompile(`^\d{1,4}[-/]\d{1,2}[-/]\d{2,4}[ T]\d{1,2}:\d{2}( ?[AaPp][Mm])?$`)
var parts = regexp.MustCompile(`\.\d+`)

// readTime gives every moment a cell can mean: one, or two in the hour that comes twice.
func readTime(s string, zone *time.Location) ([]time.Time, error) {
	s = strings.Join(strings.Fields(strings.ToUpper(parts.ReplaceAllString(s, ""))), " ")
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return []time.Time{t}, nil
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			if out := rule.Local(t, zone); len(out) > 0 {
				return out, nil
			}
			return nil, fmt.Errorf("%s does not exist: the clocks went forward over it", s)
		}
	}
	if noSeconds.MatchString(s) {
		return nil, fmt.Errorf("%s has no seconds, and one second can decide", s)
	}
	return nil, fmt.Errorf("%q is not a time such as 2026-12-31 14:05:09", s)
}

type row struct {
	n     int
	cells map[string]string
	times [5][]time.Time
	moves []move
}

type move struct {
	at []time.Time
	to string
}

// ReadFile reads a spreadsheet of calls. A call may stand in several rows, one for each unit that went.
func ReadFile(raw []byte, c *rule.Contract) ([]Facts, []Refused, error) {
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	head, _, _ := bytes.Cut(raw, []byte("\n"))
	r := csv.NewReader(bytes.NewReader(raw))
	for _, sep := range ";\t" {
		if bytes.Count(head, []byte(string(sep))) > bytes.Count(head, []byte{byte(r.Comma)}) {
			r.Comma = sep
		}
	}
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	names, err := r.Read()
	if err != nil {
		return nil, nil, no(400, "bad_file", "The file cannot be read as a spreadsheet (CSV).")
	}
	plain := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(s, "_", " ")), " "))
	}
	where := map[string]int{}
	for _, col := range rule.Columns {
		want := c.Columns[col]
		if want == "" {
			want = col
		}
		for i, n := range names {
			if plain(n) != plain(want) {
				continue
			}
			if _, twice := where[col]; twice {
				return nil, nil, no(400, "bad_file", "The column %q is there twice.", want)
			}
			where[col] = i
		}
		if _, ok := where[col]; !ok && (slices.Contains([]string{"call_id", "received", "arrived", "category"}, col) || col == c.Clock || c.Columns[col] != "") {
			return nil, nil, no(400, "bad_file", "The file has no column %q (%s). It has: %s.", want, strings.ReplaceAll(col, "_", " "), strings.Join(names, ", "))
		}
	}
	var refused []Refused
	order := []string{}
	of := map[string][]*row{}
	bad := map[string]bool{}
	for n := 2; ; n++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		} else if err != nil {
			return nil, nil, no(400, "bad_file", "Row %d cannot be read: %s.", n, err)
		}
		x := &row{n: n, cells: map[string]string{}}
		for col, i := range where {
			if i < len(rec) {
				x.cells[col] = strings.TrimSpace(rec[i])
			}
		}
		if strings.Join(rec, "") == "" {
			continue
		}
		id := x.cells["call_id"]
		no := func(why string) {
			refused = append(refused, Refused{n, id, why})
			bad[id] = true
		}
		if id == "" || len(id) > 60 {
			no("It has no call number, or one that is too long.")
			continue
		}
		if len(of[id]) == 0 && !bad[id] {
			order = append(order, id)
		}
		if why := x.read(c); why != "" {
			no(why)
			continue
		}
		of[id] = append(of[id], x)
	}
	out := []Facts{}
	for _, id := range order {
		if bad[id] { // half a call is worse than none
			continue
		}
		f, why := join(id, of[id], c)
		if why != "" {
			refused = append(refused, Refused{of[id][0].n, id, why})
			continue
		}
		out = append(out, f)
	}
	return out, refused, nil
}

func (x *row) read(c *rule.Contract) string {
	for i, col := range []string{"received", "complete", "dispatched", "arrived", "cancelled"} {
		if s := x.cells[col]; s != "" {
			t, err := readTime(s, c.Zone())
			if err != nil {
				return strings.ToUpper(col[:1]) + col[1:] + ": " + err.Error() + "."
			}
			if y := t[0].In(c.Zone()).Year(); y != 9999 && y > 1900 { // many systems write the end or the beginning of time for "no time"
				x.times[i] = t
			}
		}
	}
	if x.times[0] == nil {
		return "It does not say when the call came in."
	}
	for _, s := range strings.Split(x.cells["changes"], ";") { // P1@2026-12-31 14:05:09
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		to, when, ok := strings.Cut(s, "@")
		t, err := readTime(when, c.Zone())
		if !ok || err != nil {
			return fmt.Sprintf("The change %q is not written like P1@2026-12-31 14:05:09.", s)
		}
		x.moves = append(x.moves, move{t, strings.TrimSpace(to)})
	}
	return ""
}

// join makes one call out of its rows: the first unit sent, and the first one there that can carry a patient.
func join(id string, rows []*row, c *rule.Contract) (Facts, string) {
	f := Facts{CallID: id, Category: rows[0].cells["category"], Zone: rows[0].cells["zone"]}
	all := rows[0].times
	moves := rows[0].moves
	first := func(to *[]time.Time, t []time.Time) bool {
		if len(t) > 0 && (len(*to) == 0 || t[0].Before((*to)[0])) {
			*to = t
			return true
		}
		return false
	}
	carries := func(x *row) bool {
		return !slices.Contains([]string{"no", "n", "0", "false"}, strings.ToLower(x.cells["carries"]))
	}
	all[3], all[4] = nil, nil
	some := slices.ContainsFunc(rows, carries)
	for _, x := range rows { // a row may know fewer changes than another, but not other ones
		if len(x.moves) > len(moves) {
			moves = x.moves
		}
	}
	for _, x := range rows {
		for _, m := range x.moves {
			if !slices.ContainsFunc(moves, func(o move) bool { return o.to == m.to && slices.EqualFunc(o.at, m.at, time.Time.Equal) }) {
				return f, "Its rows disagree about when its category changed."
			}
		}
	}
	gone, going := 0, 0
	for _, x := range rows {
		if !x.times[0][0].Equal(all[0][0]) || x.cells["category"] != f.Category || x.cells["zone"] != f.Zone {
			return f, "Its rows disagree about when it came in, its category or its zone."
		}
		first(&all[1], x.times[1])
		first(&all[2], x.times[2])
		if carries(x) && first(&all[3], x.times[3]) {
			f.Unit = x.cells["unit"]
		}
		if some && !carries(x) { // a car that cannot carry a patient neither stops the clock nor keeps a call open
			continue
		}
		if going++; len(x.times[4]) > 0 {
			gone++
			if len(all[4]) == 0 || x.times[4][0].After(all[4][0]) { // the call is over when the last unit is sent back
				all[4] = x.times[4]
			}
		}
	}
	if gone < going { // somebody still goes
		all[4] = nil
	}
	if f.Unit == "" {
		f.Unit = rows[0].cells["unit"]
	}
	// Every way to read the times that keeps their order. More than one length means that nobody can know from the file.
	lists := all[:]
	type reading []time.Time
	var long, short reading
	clock := map[string]int{"complete": 1, "dispatched": 2}[c.Clock]
	took := func(r reading) time.Duration {
		start, end := r[clock], r[3]
		if start.IsZero() {
			start = r[0]
		}
		if end.IsZero() || !r[4].IsZero() && r[4].Before(end) {
			end = r[4]
		}
		if end.IsZero() {
			return 0
		}
		return end.Sub(start)
	}
	spread := func(r reading) (d time.Duration) { // of two readings of the same length, the one whose times lie together
		for _, t := range r {
			if !t.IsZero() {
				d += t.Sub(r[0]).Abs()
			}
		}
		return
	}
	var try func(i int, r reading)
	try = func(i int, r reading) {
		if i == len(lists) {
			if long == nil || took(r) > took(long) || took(r) == took(long) && spread(r) < spread(long) {
				long = slices.Clone(r)
			}
			if short == nil || took(r) < took(short) || took(r) == took(short) && spread(r) < spread(short) {
				short = slices.Clone(r)
			}
			return
		}
		if len(lists[i]) == 0 {
			try(i+1, append(r, time.Time{}))
			return
		}
		for _, t := range lists[i] {
			after := time.Time{} // nothing comes before the call. An ambulance is often sent before the address is complete
			for j, p := range r {
				if (i == 3 || j == 0) && p.After(after) {
					after = p
				}
			}
			if !t.Before(after) {
				try(i+1, append(r, t))
			}
		}
	}
	try(0, reading{})
	if long == nil { // no way keeps the order: as it stands, for a person to see
		for _, l := range lists {
			t := time.Time{}
			if len(l) > 0 {
				t = l[0]
			}
			long = append(long, t)
		}
		short = long
	}
	ref := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		t = t.UTC()
		return &t
	}
	for i, to := range f.times() {
		*to = ref(long[i])
	}
	if took(long) != took(short) {
		for _, t := range short {
			f.Short = append(f.Short, ref(t))
		}
	}
	for _, m := range moves {
		t := m.at[0]
		for _, x := range m.at { // the first reading that lies in the call
			if !x.Before(long[0]) {
				t = x
				break
			}
		}
		f.Changes = append(f.Changes, rule.Change{At: t.UTC(), To: m.to})
	}
	return f, ""
}
