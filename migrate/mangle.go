package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"loadedmile/migrate/internal/books"
	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/fake"
	"loadedmile/migrate/internal/office"
	"loadedmile/migrate/internal/score"
)

// Damage counts what became of many single damages to an export.
type Damage struct {
	Runs     int      `json:"damages"`
	Harmless int      `json:"changed_nothing"` // every value still right
	Stopped  int      `json:"stopped"`         // going live is refused until a person looks
	Listed   int      `json:"listed"`          // a person is told, going live is possible
	Silent   int      `json:"not_noticed"`     // something is wrong and nothing says so
	Details  []string `json:"not_noticed_details"`
}

// damage makes one export, then again and again breaks one thing in it and looks
// whether the move notices.
func damage(out string, trips int, seed int64, style, today string, runs int) (*Damage, error) {
	clean := filepath.Join(out, "clean")
	base, err := trial(clean, trips, seed, style, today)
	if err != nil {
		return nil, err
	}
	if !base.OK {
		return nil, fmt.Errorf("the undamaged move is not right")
	}
	k, err := score.ReadKey(filepath.Join(clean, "truth.json"))
	if err != nil {
		return nil, err
	}
	want, err := books.Read(filepath.Join(clean, "work", "practice"))
	if err != nil {
		return nil, err
	}
	was := map[string]int{}
	for _, p := range want.Problems {
		was[p.ID+p.Text]++
	}
	d := &Damage{Runs: runs, Details: []string{}}
	for i := range runs {
		dir := filepath.Join(out, "damaged")
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
		if err := os.CopyFS(filepath.Join(dir, "export"), os.DirFS(filepath.Join(clean, "export"))); err != nil {
			return nil, err
		}
		what, err := fake.Mangle(filepath.Join(dir, "export"), seed*100000+int64(i))
		if err != nil {
			return nil, err
		}
		o, err := office.Open(filepath.Join(dir, "export"), filepath.Join(dir, "work"), today, stamp)
		if err != nil {
			return nil, err
		}
		kind, err := func() (string, error) {
			defer o.Close()
			s := office.Settings{Agencies: []columns.Agency{{AgencyID: "BAY", Name: "Bayline EMS"}}, CleanNeeded: 5}
			if style == "c" {
				s.Agencies = append(s.Agencies, columns.Agency{AgencyID: "CFA", Name: "Coastal First Ambulance"})
			}
			if err := o.SaveSettings(s); err != nil {
				return "", err
			}
			p, err := o.Plan()
			if err != nil {
				return "", err
			}
			for _, a := range score.Answers(p.Mappings, k, today) {
				if a.Holds == "" {
					a.Holds, a.Columns = columns.Nothing, nil
				}
				if _, err := o.Approve(a); err != nil {
					return "stopped", nil // a new word or a new layout needs a person
				}
			}
			r, err := o.Practice()
			if err != nil {
				return "stopped", nil
			}
			got, err := books.Read(filepath.Join(dir, "work", "practice"))
			if err != nil {
				return "", err
			}
			if !r.Proof.OK {
				return "stopped", nil
			}
			listed := false
			for _, p := range got.Problems {
				k := p.ID + p.Text
				if was[k] == 0 {
					if officeStops(p.Kind) {
						return "stopped", nil
					}
					listed = true
				}
			}
			if len(got.Pairs) != len(want.Pairs) {
				listed = true
			}
			if listed {
				return "listed", nil
			}
			if equal(want, got) {
				return "harmless", nil
			}
			return "silent", nil
		}()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		switch kind {
		case "stopped":
			d.Stopped++
		case "listed":
			d.Listed++
		case "harmless":
			d.Harmless++
		default:
			d.Silent++
			d.Details = append(d.Details, what)
		}
	}
	sort.Strings(d.Details)
	return d, nil
}

// equal compares the records themselves, not where in the file they stood.
func equal(a, b *books.Data) bool {
	flat := func(d *books.Data) []string {
		var out []string
		add := func(v any) {
			x, _ := json.Marshal(v)
			var m map[string]any
			json.Unmarshal(x, &m)
			strip(m)
			x, _ = json.Marshal(m)
			out = append(out, string(x))
		}
		for _, x := range d.Patients {
			add(x)
		}
		for _, x := range d.Trips {
			add(x)
		}
		for _, x := range d.Claims {
			add(x)
		}
		for _, x := range d.Payments {
			add(x)
		}
		for _, x := range d.Notes {
			add(x)
		}
		sort.Strings(out)
		return out
	}
	x, y := flat(a), flat(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func strip(v any) {
	switch m := v.(type) {
	case map[string]any:
		delete(m, "from")
		for _, x := range m {
			strip(x)
		}
	case []any:
		for _, x := range m {
			strip(x)
		}
	}
}
