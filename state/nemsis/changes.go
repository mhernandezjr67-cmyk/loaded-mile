package nemsis

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Changes says in words what is different between two records. Groups are matched by
// their UUID, so moving one up a list is not a change.
func Changes(before, after Record) []string {
	out := []string{}
	for _, s := range Sections() {
		diff(s, before[s.Name], after[s.Name], "", &out)
	}
	return out
}

// ChangesIn does the same for any part of a file, such as a care report.
func ChangesIn(def *Def, before, after any) []string {
	out := []string{}
	diff(def, before, after, "", &out)
	return out
}

// Words puts one field's value, as JSON has it, in words.
func Words(def *Def, v any) string { return say(def, v) }

func diff(def *Def, a, b any, where string, out *[]string) {
	d := D()
	if def.Kids == nil {
		x, y := sayAll(def, a), sayAll(def, b)
		if x == y {
			return
		}
		title := where + d.Title(def.Name)
		switch {
		case x == "":
			*out = append(*out, fmt.Sprintf("%s: added %s", title, y))
		case y == "":
			*out = append(*out, fmt.Sprintf("%s: removed %s", title, x))
		default:
			*out = append(*out, fmt.Sprintf("%s: %s, was %s", title, y, x))
		}
		return
	}
	al, bl := list(a), list(b)
	id := func(v any) string {
		m, _ := v.(map[string]any)
		s, _ := m["@UUID"].(string)
		return s
	}
	used := make([]bool, len(al))
	for i, y := range bl {
		at := -1
		for j, x := range al {
			if !used[j] && (id(y) != "" && id(x) == id(y) || id(y) == "" && i == j) {
				at = j
				break
			}
		}
		name := where
		if def.Many() {
			name = where + label(def, y) + ", "
		}
		if at < 0 && def.Many() {
			*out = append(*out, where+"added "+label(def, y))
			continue
		}
		var x any
		if at >= 0 {
			used[at] = true
			x = al[at]
		}
		xm, _ := x.(map[string]any)
		ym, _ := y.(map[string]any)
		for _, k := range def.Kids {
			diff(k, xm[k.Name], ym[k.Name], name, out)
		}
	}
	for j, x := range al {
		if !used[j] {
			*out = append(*out, where+"removed "+label(def, x))
		}
	}
}

func list(v any) []any {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		return v
	}
	return []any{v}
}

// say puts one value in words.
func say(def *Def, v any) string {
	d := D()
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return d.Say(def.Type, v)
	case map[string]any:
		if nv, _ := v["@NV"].(string); nv != "" {
			return d.Say("NV", nv)
		}
		s, _ := v["value"].(string)
		return d.Say(def.Type, s)
	}
	b, _ := json.Marshal(v) //nolint:errcheck // it came from JSON
	return string(b)
}

func sayAll(def *Def, v any) string {
	out := []string{}
	for _, x := range list(v) {
		if s := say(def, x); s != "" {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	if len(out) > 6 {
		return fmt.Sprintf("%v and %d more", out[:6], len(out)-6)
	}
	t := ""
	for i, s := range out {
		if i > 0 {
			t += "; "
		}
		t += s
	}
	return t
}

// named lists the fields that tell one of a repeating group from the next.
var named = map[string][]string{
	"dAgency.AgencyServiceGroup":               {"dAgency.05"},
	"dAgency.AgencyYearGroup":                  {"dAgency.15"},
	"dContact.ContactInfoGroup":                {"dContact.03", "dContact.02", "dContact.01"},
	"dConfiguration.ConfigurationGroup":        {"dConfiguration.01"},
	"dConfiguration.ProcedureGroup":            {"dConfiguration.06"},
	"dConfiguration.MedicationGroup":           {"dConfiguration.08"},
	"dLocation.LocationGroup":                  {"dLocation.02", "dLocation.03"},
	"dVehicle.VehicleGroup":                    {"dVehicle.01", "dVehicle.03"},
	"dVehicle.VehicleCertificationLevelsGroup": {"dVehicle.05"},
	"dVehicle.YearGroup":                       {"dVehicle.11"},
	"dPersonnel.PersonnelGroup":                {"dPersonnel.02", "dPersonnel.01"},
	"dPersonnel.LicensureGroup":                {"dPersonnel.22", "dPersonnel.23"},
	"dPersonnel.ImmunizationsGroup":            {"dPersonnel.18"},
	"dPersonnel.CertificationLevelGroup":       {"dPersonnel.38"},
	"dDevice.DeviceGroup":                      {"dDevice.02", "dDevice.01"},
	"dFacilityGroup":                           {"dFacility.01"},
	"dFacility.FacilityGroup":                  {"dFacility.02"},
	"dCustomConfiguration.CustomGroup":         {"dCustomConfiguration.01"},
	"dCustomResults.ResultsGroup":              {"dCustomResults.02"},
}

// Groups gives plain names for the repeating groups, which NEMSIS does not name.
var Groups = map[string]string{
	"dAgency.AgencyServiceGroup":               "area served",
	"dAgency.AgencyYearGroup":                  "yearly numbers",
	"dContact.ContactInfoGroup":                "contact",
	"dContact.EMSMedicalDirectorGroup":         "medical director",
	"dConfiguration.ConfigurationGroup":        "state setup",
	"dConfiguration.ProcedureGroup":            "procedures for a level",
	"dConfiguration.MedicationGroup":           "medications for a level",
	"dLocation.LocationGroup":                  "station",
	"dVehicle.VehicleGroup":                    "vehicle",
	"dVehicle.VehicleCertificationLevelsGroup": "usual crew",
	"dVehicle.YearGroup":                       "yearly use",
	"dPersonnel.PersonnelGroup":                "person",
	"dPersonnel.NameGroup":                     "name",
	"dPersonnel.AddressGroup":                  "home address",
	"dPersonnel.LicensureGroup":                "state license",
	"dPersonnel.ImmunizationsGroup":            "immunization",
	"dPersonnel.CertificationLevelGroup":       "practice level",
	"dDevice.DeviceGroup":                      "device",
	"dFacilityGroup":                           "kind of facility",
	"dFacility.FacilityGroup":                  "facility",
	"dCustomConfiguration.CustomGroup":         "question of the state's own",
	"dCustomResults.ResultsGroup":              "answer to a question of the state's own",
}

// Named lists the fields that name a group's entries.
func Named(group string) []string { return named[group] }

func label(def *Def, v any) string {
	m, _ := v.(map[string]any)
	t := ""
	for _, f := range named[def.Name] {
		k := def.Find(f)
		val := m[f]
		for _, g := range def.Kids { // a person's name is one group further in
			if in, ok := m[g.Name].(map[string]any); ok && val == nil {
				val = in[f]
			}
		}
		if k != nil {
			if s := say(k, val); s != "" {
				if t != "" {
					t += " "
				}
				t += s
			}
		}
	}
	g := Groups[def.Name]
	if g == "" {
		g = D().Title(def.Name)
	}
	if t == "" {
		return g
	}
	return g + " " + t
}
