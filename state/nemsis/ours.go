package nemsis

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Setup is what a state's setup file (StateDataSet) says, ready to use.
type Setup struct {
	State      string              // two digits
	Wants      map[string]bool     // the fields the state collects
	Levels     []string            // the license levels it knows
	Procedures map[string][]string // what each level may do
	Meds       map[string][]string // what each level may give
	Protocols  []string
	Questions  []any // its own questions about agencies, as dCustomConfiguration groups
	Record     map[string]any
}

// ReadSetup takes a state's setup from its JSON.
func ReadSetup(rec map[string]any) *Setup {
	s := &Setup{State: deep(rec, "sState", "sState.01"), Wants: map[string]bool{}, Procedures: map[string][]string{}, Meds: map[string][]string{}, Record: rec}
	part := func(m map[string]any, k string) map[string]any { x, _ := m[k].(map[string]any); return x }
	texts := func(v any) []string {
		out := []string{}
		for _, x := range list(v) {
			t, ok := x.(string)
			if m, is := x.(map[string]any); is {
				t, ok = m["value"].(string)
			}
			if ok && t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	for _, f := range texts(part(rec, "sElement")["sElement.01"]) {
		s.Wants[f] = true
	}
	c := part(rec, "sConfiguration")
	s.Levels, s.Protocols = texts(c["sConfiguration.01"]), texts(c["sConfiguration.06"])
	for _, g := range []struct {
		group, level, codes string
		to                  map[string][]string
	}{{"sConfiguration.ProcedureGroup", "sConfiguration.02", "sConfiguration.03", s.Procedures}, {"sConfiguration.MedicationGroup", "sConfiguration.04", "sConfiguration.05", s.Meds}} {
		for _, x := range list(c[g.group]) {
			m, _ := x.(map[string]any)
			for _, l := range texts(m[g.level]) {
				g.to[l] = append(g.to[l], texts(m[g.codes])...)
			}
		}
	}
	for _, x := range list(part(rec, "sdCustomConfiguration")["sdCustomConfiguration.CustomGroup"]) {
		m, _ := x.(map[string]any)
		q := map[string]any{}
		for k, v := range m {
			q[strings.Replace(k, "sdCustomConfiguration", "dCustomConfiguration", 1)] = v
		}
		s.Questions = append(s.Questions, q)
	}
	return s
}

// WithQuestions gives the record with the state's own questions in it, which have to
// travel with their answers. The state's words win over older ones.
func (s *Setup) WithQuestions(rec Record) Record {
	if s == nil || len(s.Questions) == 0 {
		return rec
	}
	out := Record{}
	for k, v := range rec {
		out[k] = v
	}
	ids := []string{}
	for _, q := range s.Questions {
		ids = append(ids, deep(q.(map[string]any), "@CustomElementID"))
	}
	all := slices.Clone(s.Questions)
	was, _ := rec["dCustomConfiguration"].(map[string]any)
	for _, q := range list(was["dCustomConfiguration.CustomGroup"]) {
		if m, ok := q.(map[string]any); ok && !slices.Contains(ids, deep(m, "@CustomElementID")) {
			all = append(all, q)
		}
	}
	out["dCustomConfiguration"] = map[string]any{"dCustomConfiguration.CustomGroup": all}
	return out
}

const (
	notHere = "1531007" // neither an employee nor a volunteer
	// how a state's own question is used
	mandatory = "9903001"
	required  = "9903003"
)

func luhn(s string) bool {
	sum := 0
	for i := range len(s) {
		c := s[len(s)-1-i]
		if c < '0' || c > '9' {
			return false
		}
		v := int(c - '0')
		if i%2 == 1 {
			if v *= 2; v > 9 {
				v -= 9
			}
		}
		sum += v
	}
	return sum%10 == 0
}

func vinOK(v string) bool {
	const letters = "ABCDEFGH JKLMN P R STUVWXYZ"
	const worth = "12345678 12345 7 9 23456789"
	weights := []int{8, 7, 6, 5, 4, 3, 2, 10, 0, 9, 8, 7, 6, 5, 4, 3, 2}
	if len(v) != 17 {
		return false
	}
	sum := 0
	for i := range 17 {
		c := v[i]
		n := 0
		if c >= '0' && c <= '9' {
			n = int(c - '0')
		} else if at := strings.IndexByte(letters, c); at >= 0 && c != ' ' {
			n = int(worth[at] - '0')
		} else {
			return false
		}
		sum += n * weights[i]
	}
	want := byte('0' + sum%11)
	if sum%11 == 10 {
		want = 'X'
	}
	return v[8] == want
}

// Ours looks for what the national rules do not: numbers that cannot be right, and
// what this agency's state asks for. These never stop a file.
func Ours(n *Node, setup *Setup, now time.Time) []Problem {
	c := &checker{d: D()}
	r := n.One("DemographicReport")
	if r == nil {
		return nil
	}
	say := func(k *Node, form string, a ...any) { c.add(k.At, k.Name, "ours", warn, form, a...) }
	today := now.Format(time.DateOnly)
	r.Walk(func(k *Node) {
		if k.Text == "" {
			return
		}
		def := c.d.Agency.Find(k.Name)
		if def == nil {
			return
		}
		switch def.Type {
		case "NationalProviderIdentifier":
			if !luhn("80840" + k.Text) {
				say(k, "%s is not a real NPI: its last digit does not match the rest. Look for a mistyped digit.", k.Text)
			}
		case "VehicleIdentificationNumber":
			if !vinOK(k.Text) {
				say(k, "%s does not add up as a VIN. Look for a mistyped letter or digit.", k.Text)
			}
		case "ANSIStateCode":
			if len(k.Text) == 2 && c.d.States[k.Text] == "" {
				say(k, "There is no state with the number %s.", k.Text)
			}
		case "ANSICountyCode":
			if len(k.Text) == 5 && c.d.Counties[k.Text] == "" {
				say(k, "There is no county with the number %s in the 2020 census list.", k.Text)
			}
		}
	})
	seen := map[string]bool{}
	for _, p := range r.All("dPersonnel", "dPersonnel.PersonnelGroup") {
		name := strings.TrimSpace(p.Value("dPersonnel.NameGroup", "dPersonnel.02") + " " + p.Value("dPersonnel.NameGroup", "dPersonnel.01"))
		if name == "" {
			name = "This person"
		}
		if p.Value("dPersonnel.31") != notHere {
			best := ""
			var last *Node
			for _, l := range p.All("dPersonnel.LicensureGroup") {
				if x := l.One("dPersonnel.27"); x != nil && x.Text > best {
					best, last = x.Text, x
				}
			}
			if last != nil && first(best, 10) < today {
				say(last, "%s's license ran out on %s.", name, best)
			}
		}
		if id := p.One("dPersonnel.21"); id != nil {
			if seen["p"+id.Text] {
				say(id, "Two people have the ID %s.", id.Text)
			}
			seen["p"+id.Text] = true
		}
	}
	for _, v := range r.All("dVehicle", "dVehicle.VehicleGroup") {
		for _, f := range []string{"dVehicle.01", "dVehicle.02"} {
			if id := v.One(f); id != nil && id.Text != "" {
				if seen[f+id.Text] {
					say(id, "Two vehicles have the number %s.", id.Text)
				}
				seen[f+id.Text] = true
			}
		}
	}
	if setup != nil {
		c.setup(n, r, setup)
	}
	return c.out
}

func (c *checker) setup(top, r *Node, s *Setup) {
	name := c.d.Say("ANSIStateCode", s.State)
	has := map[string]bool{}
	r.Walk(func(k *Node) {
		if len(k.Kids) == 0 && (k.Text != "" || k.Nil) {
			has[k.Name] = true
		}
	})
	wants := []string{}
	for f := range s.Wants {
		wants = append(wants, f)
	}
	slices.Sort(wants)
	for _, f := range wants {
		def := c.d.Agency.Find(f)
		if def == nil || def.Kids != nil || has[f] || strings.HasPrefix(f, "dCustom") || strings.HasPrefix(f, "dRecord") || def.Min > 0 {
			continue
		}
		section, _, _ := strings.Cut(f, ".")
		if r.One(section) != nil {
			c.add(section, f, "ours", warn, "%s asks for this, and it is blank.", name)
		} else if !has[section] { // one message for a whole page nobody filled in
			has[section] = true
			c.add(section, section, "ours", warn, "%s asks for this page, and it is blank.", name)
		}
	}
	for _, g := range r.All("dConfiguration", "dConfiguration.ConfigurationGroup") {
		if g.Value("dConfiguration.01") != s.State {
			continue
		}
		for _, x := range []struct {
			group, level, code, kind, verb string
			may                            map[string][]string
		}{{"dConfiguration.ProcedureGroup", "dConfiguration.06", "dConfiguration.07", "snomed", "do", s.Procedures}, {"dConfiguration.MedicationGroup", "dConfiguration.08", "dConfiguration.09", "Medication", "give", s.Meds}} {
			for _, m := range g.All(x.group) {
				l := m.One(x.level)
				if l == nil || len(s.Levels) == 0 {
					continue
				}
				words := c.d.Say("StateCertificationLicensureLevels", l.Text)
				if !slices.Contains(s.Levels, l.Text) {
					c.add(l.At, l.Name, "ours", warn, "%s does not have the level %s.", name, words)
					continue
				}
				may, known := x.may[l.Text]
				if !known {
					continue
				}
				for _, k := range m.All(x.code) {
					if k.Text != "" && !slices.Contains(may, k.Text) {
						c.add(k.At, k.Name, "ours", warn, "%s's list does not let the level %s %s %s.", name, words, x.verb, c.d.Say(x.kind, k.Text))
					}
				}
			}
		}
		if len(s.Protocols) > 0 {
			for _, k := range g.All("dConfiguration.10") {
				if !slices.Contains(s.Protocols, k.Text) {
					c.add(k.At, k.Name, "ours", warn, "%s's list does not have the protocol %s.", name, c.d.Say("ProtocolsUsed", k.Text))
				}
			}
		}
	}
	answered := map[string]bool{}
	for _, a := range r.All("dCustomResults", "dCustomResults.ResultsGroup") {
		answered[a.Value("dCustomResults.02")] = true
	}
	for i, q := range s.Questions {
		m := q.(map[string]any)
		id := deep(m, "@CustomElementID")
		if use := deep(m, "dCustomConfiguration.05"); (use == mandatory || use == required) && !answered[id] {
			title := deep(m, "dCustomConfiguration.01")
			if t, ok := m["dCustomConfiguration.01"].(map[string]any); ok {
				title, _ = t["value"].(string)
			}
			c.add(fmt.Sprintf("dCustomResults/%s", id), "dCustomResults.01", "ours", warn, "%s's own question %d has no answer: %s.", name, i+1, title)
		}
	}
}
