// Package score holds a move of made-up data against its answer key.
package score

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"loadedmile/migrate/internal/books"
	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/fake"
	"loadedmile/migrate/internal/value"
)

// Columns says how well the headings were understood before anybody helped.
type Columns struct {
	Tables     int      `json:"tables"`
	KindRight  int      `json:"tables_understood"`
	Columns    int      `json:"columns"`
	Sure       int      `json:"right_and_sure"`
	Asked      int      `json:"right_but_asked"`
	WrongAsked int      `json:"wrong_but_asked"`
	WrongSure  int      `json:"wrong_and_sure"` // the dangerous kind
	Words      int      `json:"words"`
	WordsRight int      `json:"words_right"`
	WordsAsked int      `json:"words_asked"`
	WordsWrong int      `json:"words_wrong"`
	Details    []string `json:"details"`
}

// ReadKey reads an answer key.
func ReadKey(path string) (*fake.Key, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k := &fake.Key{}
	return k, json.Unmarshal(b, k)
}

func tableKey(k *fake.Key, m *columns.Mapping) (map[string]string, string, bool) {
	for _, t := range m.Tables {
		n := t
		if i := strings.IndexByte(t, '#'); i >= 0 {
			n = t[i+1:]
		}
		if c, ok := k.Columns[n]; ok {
			return c, k.Holds[n], true
		}
	}
	return nil, "", false
}

// Mapping scores the guesses.
func Mapping(ms []*columns.Mapping, k *fake.Key) *Columns {
	s := &Columns{Details: []string{}}
	for _, m := range ms {
		want, holds, ok := tableKey(k, m)
		if !ok || m.Status == columns.Standard {
			continue
		}
		if holds == "" {
			continue // a sheet that is not data; a person says so
		}
		s.Tables++
		if m.Holds == holds {
			s.KindRight++
		} else {
			s.Details = append(s.Details, fmt.Sprintf("%s: taken for %s, is %s", m.Tables[0], m.Holds, holds))
		}
		for _, c := range m.Columns {
			w := want[c.Name]
			if c.State == columns.Blank {
				continue
			}
			s.Columns++
			right := c.Field == w
			switch {
			case right && c.State == columns.Check:
				s.Asked++
				s.Details = append(s.Details, fmt.Sprintf("%s: %q is %q, asked", m.Tables[0], c.Name, w))
			case right:
				s.Sure++
			case c.State == columns.Check:
				s.WrongAsked++
				s.Details = append(s.Details, fmt.Sprintf("%s: %q taken for %q, is %q, asked", m.Tables[0], c.Name, c.Field, w))
			default:
				s.WrongSure++
				s.Details = append(s.Details, fmt.Sprintf("%s: %q taken for %q, is %q, NOT asked", m.Tables[0], c.Name, c.Field, w))
			}
		}
		for f, ws := range m.Words {
			for w, got := range ws {
				right, ok := k.Words[f][w]
				if !ok {
					continue
				}
				s.Words++
				switch {
				case got == right:
					s.WordsRight++
				case got == "":
					s.WordsAsked++
				default:
					s.WordsWrong++
					s.Details = append(s.Details, fmt.Sprintf("%s: the word %q taken for %q, is %q", f, w, got, right))
				}
			}
		}
	}
	return s
}

// Answers plays the person who approves the columns, knowing the right ones.
func Answers(ms []*columns.Mapping, k *fake.Key, date string) []columns.Answer {
	var out []columns.Answer
	for _, m := range ms {
		if m.Status != columns.Waiting {
			continue
		}
		want, holds, ok := tableKey(k, m)
		if !ok {
			continue
		}
		a := columns.Answer{Layout: m.Layout, Person: "Pat Example", Date: date, Holds: holds, Columns: map[string]string{}, Words: map[string]map[string]string{}, DateOrder: map[string]value.Order{}}
		have := map[string]bool{}
		for _, c := range m.Columns {
			a.Columns[c.Name] = want[c.Name]
			f := columns.ByName(want[c.Name])
			if f == nil {
				continue
			}
			have[f.Name] = true
			if f.Type == "date" {
				a.DateOrder[c.Name] = value.MonthFirst
				if k.Style == "c" {
					a.DateOrder[c.Name] = value.DayFirst
				}
			}
		}
		for f := range have {
			if k.Words[f] != nil {
				a.Words[f] = map[string]string{}
				for w, x := range k.Words[f] {
					a.Words[f][w] = x
				}
			}
		}
		neg := k.Style == "a"
		if holds == "payments" {
			a.CreditsNegative = &neg
		}
		out = append(out, a)
	}
	return out
}

// Result is the score of the records.
type Result struct {
	Patients Line `json:"patients"`
	Trips    Line `json:"trips"`
	Claims   Line `json:"claims"`
	Payments Line `json:"payments"`

	ProvableJoined  int `json:"provable_duplicates_joined"`
	Provable        int `json:"provable_duplicates"`
	UnprovenAsked   int `json:"unproven_duplicates_asked"`
	Unproven        int `json:"unproven_duplicates"`
	WronglyJoined   int `json:"different_people_joined"` // must be 0
	QuestionsPeople int `json:"questions_about_people"`

	Problems map[string][2]int `json:"problems_found_and_planted"`
	Details  []string          `json:"details"`
	OK       bool              `json:"ok"`
}

// Line counts one kind of record.
type Line struct {
	Want  int `json:"in_key"`
	Got   int `json:"brought_in"`
	Right int `json:"every_value_right"`
}

// Records scores a version against the key.
func Records(d *books.Data, k *fake.Key) *Result {
	s := &Result{Problems: map[string][2]int{}, Details: []string{}, OK: true}
	bad := func(f string, a ...any) {
		s.OK = false
		if len(s.Details) < 40 {
			s.Details = append(s.Details, fmt.Sprintf(f, a...))
		}
	}
	where := map[string]string{} // old patient number: our id
	names := map[string][3]string{}
	for _, p := range d.Patients {
		for _, n := range p.OldNumbers {
			where[n] = p.PatientID
		}
		names[p.PatientID] = [3]string{value.Key(p.LastName), value.Key(p.FirstName), p.BirthDate}
	}
	flat := k.Style == "c"
	trips := map[string]string{}
	s.Trips = Line{Want: len(k.Trips), Got: len(d.Trips)}
	for _, t := range d.Trips {
		trips[t.TripID] = t.OldNumber
		w, ok := k.Trips[t.OldNumber]
		if flat {
			where[t.OldNumber] = t.PatientID
			w.Patient = t.OldNumber
		}
		if !ok {
			bad("trip %s is not in the key", t.OldNumber)
			continue
		}
		if t.Date != w.Date || t.Miles != w.Miles || t.AgencyID != w.Agency || t.PatientID == "" || where[w.Patient] != t.PatientID {
			bad("trip %s: got %s %d %s %q, want %+v", t.OldNumber, t.Date, t.Miles, t.AgencyID, t.PatientID, w)
			continue
		}
		s.Trips.Right++
	}
	s.Patients = Line{Want: len(k.Patients), Got: len(where)}
	owner := map[string]int{}
	for n, w := range k.Patients {
		id, ok := where[n]
		if !ok {
			bad("patient %s is missing", n)
			continue
		}
		got := names[id]
		if o, ok := owner[id]; ok && o != w.Person {
			s.WronglyJoined++
			bad("patient %s was joined with a different person", n)
		}
		owner[id] = w.Person
		same := got[0] == value.Key(w.Last) && got[1] == value.Key(w.First)
		if same && got[2] == w.BirthDate {
			s.Patients.Right++
		} else {
			bad("patient %s: got %v, want %+v", n, got, w)
		}
	}
	s.Claims = Line{Want: len(k.Claims), Got: len(d.Claims)}
	claim := map[string]string{}
	for _, c := range d.Claims {
		claim[c.ClaimID] = c.OldNumber
		w, ok := k.Claims[c.OldNumber]
		if !ok {
			bad("claim %s is not in the key", c.OldNumber)
			continue
		}
		ok = c.Charge == w.Charge && trips[c.TripID] == w.Trip && (c.CopyOf != "") == w.Copy
		if ok && !w.Copy {
			ok = c.PayerPaid+c.PatientPaid+c.OtherPaid == w.Paid && c.Adjusted+c.WrittenOff == w.Adjusted+w.WrittenOff && c.Balance == w.Balance && c.Owed != nil && *c.Owed == w.Old
		}
		if !ok {
			bad("claim %s: got trip %s charge %d paid %d less %d balance %d copy %q, want %+v", c.OldNumber, trips[c.TripID], c.Charge, c.PayerPaid+c.PatientPaid+c.OtherPaid, c.Adjusted+c.WrittenOff, c.Balance, c.CopyOf, w)
			continue
		}
		s.Claims.Right++
	}
	count := map[fake.KeyPayment]int{}
	for _, p := range k.Payments {
		if k.Style == "b" && p.Kind == "write_off" || k.Style == "c" && p.Kind != "adjustment" && p.Kind != "write_off" {
			// b tells them apart by its own type, c shows only that money moved.
			if k.Style == "c" {
				p.Kind = "payment"
			}
		}
		count[p]++
	}
	s.Payments = Line{Want: len(k.Payments), Got: len(d.Payments)}
	for _, p := range d.Payments {
		x := fake.KeyPayment{Claim: claim[p.ClaimID], Kind: p.Kind, Amount: p.Amount}
		if count[x] > 0 {
			count[x]--
			s.Payments.Right++
		} else {
			bad("payment %s %+v is not in the key", p.OldNumber, x)
		}
	}
	for x, n := range count {
		if n > 0 {
			bad("payment %+v is missing %d times", x, n)
		}
	}
	asked := map[string]bool{}
	for _, p := range d.Pairs {
		asked[p.A.OldNumber+"|"+p.B.OldNumber], asked[p.B.OldNumber+"|"+p.A.OldNumber] = true, true
	}
	s.QuestionsPeople = len(d.Pairs)
	s.Provable, s.Unproven = len(k.Certain), len(k.Ask)
	for _, x := range k.Certain {
		if where[x[0]] == where[x[1]] {
			s.ProvableJoined++
		} else {
			bad("%v is provably one person and was not joined", x)
		}
	}
	for _, x := range k.Ask {
		if asked[x[0]+"|"+x[1]] {
			s.UnprovenAsked++
		} else {
			bad("%v is probably one person and nobody was asked", x)
		}
	}
	got := map[string]int{}
	for _, p := range d.Problems {
		got[p.Kind]++
	}
	for n, w := range k.Problems {
		s.Problems[n] = [2]int{got[n], w}
		if got[n] != w {
			bad("%s: found %d, planted %d", n, got[n], w)
		}
	}
	for n, g := range got {
		if _, ok := k.Problems[n]; !ok {
			s.Problems[n] = [2]int{g, 0}
		}
	}
	for _, l := range []Line{s.Trips, s.Claims, s.Payments} {
		s.OK = s.OK && l.Want == l.Got && l.Right == l.Want
	}
	sort.Strings(s.Details)
	return s
}
