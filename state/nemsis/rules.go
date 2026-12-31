package nemsis

import (
	"fmt"
	"regexp"
	"slices"
	"time"
)

// Rules checks an agency file against the 17 national business rules for agency data
// (nemSch_d001 to nemSch_d017 in the public DEMDataSet.sch), in plain words. The rules
// for care reports are many more, and are run by the official checker instead.
func Rules(n *Node, now time.Time) []Problem {
	c := &checker{d: D()}
	if n.Name != c.d.Agency.Name {
		return nil
	}
	c.walk(c.d.Agency, n, "")
	for i, r := range n.All("DemographicReport") {
		c.report(r, fmt.Sprintf("DemographicReport[%d]", i+1), now)
	}
	return c.out
}

// walk runs the rules about empty values, which look at every element.
func (c *checker) walk(def *Def, n *Node, path string) {
	if n.Name != "dCustomResults.01" {
		nv := n.has("NV")
		if n.Nil && !nv {
			c.add(path, n.Name, "nemSch_d001", bad, "It is empty. Say why there is no answer, or leave it out.")
		}
		if nv && !n.Nil {
			c.add(path, n.Name, "nemSch_d002", bad, "It says there is no answer, so it should be empty.")
		}
	}
	at := map[string]int{}
	for i, k := range n.Kids {
		at[k.Name]++
		kp := in(path, k.Name)
		kd := def.Kid(k.Name)
		if kd == nil {
			continue // Structure says so
		}
		if kd.Many() {
			kp = fmt.Sprintf("%s[%d]", kp, at[k.Name])
		}
		kp = k.at(kp)
		beside := i > 0 && n.Kids[i-1].Name == k.Name || i+1 < len(n.Kids) && n.Kids[i+1].Name == k.Name
		if beside && k.has("NV") && k.Name != "dCustomResults.01" {
			c.add(kp, k.Name, "nemSch_d003", warn, "It says there is no answer, and another answer is given beside it.")
		}
		c.walk(kd, k, kp)
	}
}

var (
	rxNorm = regexp.MustCompile(`^[0-9]{2,7}$`)
	snomed = []string{"116762002", "116795008", "116861002", "116865006", "180208003", "33389009", "71493000"}
)

const (
	fireDepartment = "9912001"
	codeRxNorm     = "9924003"
	codeSNOMED     = "9924005"
)

func values(n []*Node) []string {
	var out []string
	for _, x := range n {
		out = append(out, x.Text)
	}
	return out
}

func (c *checker) report(r *Node, path string, now time.Time) {
	if t, err := time.Parse(time.RFC3339Nano, r.Attr("timeStamp")); err == nil && !t.Before(now.Add(time.Hour)) {
		c.add(path, r.Name, "nemSch_d004", bad, "Its time is in the future. Check this computer's clock.")
	}
	ids := map[string]int{}
	r.Walk(func(n *Node) {
		if id := n.Attr("UUID"); id != "" && n != r {
			ids[id]++
		}
	})
	c.each(c.d.Agency.Kid(r.Name), r, path, func(n *Node, p string) {
		if id := n.Attr("UUID"); id != "" && n != r && ids[id] > 1 {
			c.add(p, n.Name, "nemSch_d005", bad, "Two parts have the same UUID.")
		}
	})

	a, ap := r.One("dAgency"), path+"/dAgency"
	state := a.Value("dAgency.04")
	if a != nil {
		ap = a.at(ap)
		for i, g := range a.All("dAgency.AgencyServiceGroup") {
			gp := g.at(fmt.Sprintf("%s/dAgency.AgencyServiceGroup[%d]", ap, i+1))
			st, counties := g.Value("dAgency.05"), values(g.All("dAgency.06"))
			for j, k := range g.All("dAgency.06") {
				if v := k.Text; first(v, 2) != st {
					c.add(k.at(fmt.Sprintf("%s/dAgency.06[%d]", gp, j+1)), "dAgency.06", "nemSch_d006", bad, "%s is not in %s.", c.d.Say("ANSICountyCode", v), c.d.Say("ANSIStateCode", st))
				}
			}
			for j, k := range g.All("dAgency.07") {
				if v := k.Text; v != "" && !slices.Contains(counties, first(v, 5)) {
					c.add(k.at(fmt.Sprintf("%s/dAgency.07[%d]", gp, j+1)), "dAgency.07", "nemSch_d007", warn, "Census tract %s is in a county that is not listed here.", v)
				}
			}
		}
		if t := a.One("dAgency.13"); t != nil {
			has := slices.ContainsFunc(values(a.All("dAgency.26")), func(s string) bool { return s != "" })
			if t.Text == fireDepartment && !has {
				c.add(ap+"/dAgency.13", "dAgency.13", "nemSch_d008", warn, "A fire department should give its Fire Department ID Number.")
			}
			if t.Text != fireDepartment && has {
				c.add(ap+"/dAgency.13", "dAgency.13", "nemSch_d009", warn, "Only a fire department should give a Fire Department ID Number.")
			}
		}
	}

	groups := r.All("dConfiguration", "dConfiguration.ConfigurationGroup")
	seen := map[string]bool{}
	var here []*Node
	for i, g := range groups {
		gp := g.at(fmt.Sprintf("%s/dConfiguration/dConfiguration.ConfigurationGroup[%d]", path, i+1))
		st := g.Value("dConfiguration.01")
		if seen[st] {
			c.add(gp+"/dConfiguration.01", "dConfiguration.01", "nemSch_d011", warn, "%s is listed more than once.", c.d.Say("ANSIStateCode", st))
		}
		seen[st] = true
		if st == state {
			here = append(here, g)
		}
		for j, m := range g.All("dConfiguration.MedicationGroup") {
			for k, x := range m.All("dConfiguration.09") {
				p := x.at(fmt.Sprintf("%s/dConfiguration.MedicationGroup[%d]/dConfiguration.09[%d]", gp, j+1, k+1))
				rx, sn, kind := rxNorm.MatchString(x.Text), slices.Contains(snomed, x.Text), x.Attr("CodeType")
				switch {
				case x.Text == "":
				case x.has("CodeType"):
					if kind == codeRxNorm && !rx {
						c.add(p, "dConfiguration.09", "nemSch_d014", bad, "%s is marked RxNorm, which has 2 to 7 digits.", quoted(x.Text))
					}
					if kind == codeSNOMED && !sn {
						c.add(p, "dConfiguration.09", "nemSch_d015", bad, "%s is marked SNOMED, and is not one of the few SNOMED codes allowed for medications.", quoted(x.Text))
					}
				case !rx && !sn:
					c.add(p, "dConfiguration.09", "nemSch_d016", bad, "%s is not an RxNorm code of 2 to 7 digits.", quoted(x.Text))
				}
			}
		}
		calls := map[string]bool{}
		for j, k := range g.All("dConfiguration.16") {
			v := k.Text
			if calls[v] {
				c.add(k.at(fmt.Sprintf("%s/dConfiguration.16[%d]", gp, j+1)), "dConfiguration.16", "nemSch_d017", warn, "Call sign %s is listed more than once.", v)
			}
			calls[v] = true
		}
	}
	if a == nil || a.One("dAgency.04") == nil {
		return
	}
	if len(here) == 0 {
		c.add(ap+"/dAgency.04", "dAgency.04", "nemSch_d010", warn, "What the agency can do in %s is not filled in.", c.d.Say("ANSIStateCode", state))
		return
	}
	level := a.Value("dAgency.11")
	var procs, meds []string
	for _, g := range here {
		procs = append(procs, values(g.All("dConfiguration.ProcedureGroup", "dConfiguration.06"))...)
		meds = append(meds, values(g.All("dConfiguration.MedicationGroup", "dConfiguration.08"))...)
	}
	if !slices.Contains(procs, level) {
		c.add(ap, "dConfiguration.06", "nemSch_d012", warn, "No procedures are listed for the agency's own level, %s.", c.d.Say("StateCertificationLicensureLevels", level))
	}
	if !slices.Contains(meds, level) {
		c.add(ap, "dConfiguration.08", "nemSch_d013", warn, "No medications are listed for the agency's own level, %s.", c.d.Say("StateCertificationLicensureLevels", level))
	}
}

// each visits every element with its path.
func (c *checker) each(def *Def, n *Node, path string, f func(*Node, string)) {
	f(n, path)
	at := map[string]int{}
	for _, k := range n.Kids {
		at[k.Name]++
		kd := def.Kid(k.Name)
		if kd == nil {
			continue
		}
		kp := in(path, k.Name)
		if kd.Many() {
			kp = fmt.Sprintf("%s[%d]", kp, at[k.Name])
		}
		kp = k.at(kp)
		c.each(kd, k, kp, f)
	}
}

func first(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

// Bad says whether any problem is an error.
func Bad(p []Problem) bool {
	return slices.ContainsFunc(p, func(p Problem) bool { return p.Level == bad })
}
