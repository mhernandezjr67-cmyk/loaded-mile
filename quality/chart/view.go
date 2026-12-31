package chart

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/state/nemsis"
)

// View is one report in words, in the order of the file.
type View struct {
	Sections []Section `json:"sections"`
}

// Section is one part of a report.
type Section struct {
	Name   string   `json:"name"`
	Title  string   `json:"title"`
	Rows   []Row    `json:"rows"`
	Groups []Group  `json:"groups"`
	Blank  []string `json:"blank"` // what the crew marked as not recorded
}

// Row is one field.
type Row struct {
	Field string `json:"field"`
	Label string `json:"label"`
	Value string `json:"value"`
	Time  string `json:"time,omitempty"` // the same as value, when value is a time
}

// Group is one of several alike, such as one set of vital signs.
type Group struct {
	Title string `json:"title"`
	Time  string `json:"time,omitempty"`
	Rows  []Row  `json:"rows"`
}

var titles = map[string]string{
	"eResponse": "Call", "eDispatch": "Dispatch", "eCrew": "Crew", "eTimes": "Times", "ePatient": "Patient", "eScene": "Scene", "eSituation": "Why EMS was called", "eInjury": "Injury", "eArrest": "Cardiac arrest", "eHistory": "History", "eNarrative": "Narrative",
	"eVitals": "Vital signs", "eLabs": "Lab results", "eExam": "Exam", "eProtocols": "Protocols", "eMedications": "Medications given", "eProcedures": "Procedures", "eAirway": "Airway", "eDevice": "Monitor", "eDisposition": "How it ended", "eOutcome": "Hospital outcome", "eOther": "Other",
}

var groupTitles = map[string]string{
	"eVitals.VitalGroup": "Vital signs", "eMedications.MedicationGroup": "Medication", "eProcedures.ProcedureGroup": "Procedure", "eCrew.CrewGroup": "Crew member", "eInjury.CollisionGroup": "Crash", "eLabs.LabGroup": "Lab results", "eExam.AssessmentGroup": "Exam",
	"eAirway.AirwayGroup": "Airway", "eDevice.DeviceGroup": "Monitor event", "eProtocols.ProtocolGroup": "Protocol", "eScene.ResponderGroup": "Others at the scene", "eHistory.CurrentMedsGroup": "Medication at home", "eOutcome.EmergencyDepartmentProceduresGroup": "Emergency department procedure", "eOutcome.HospitalProceduresGroup": "Hospital procedure", "eDisposition.DestinationGroup": "Destination", "eDisposition.IncidentDispositionGroup": "Outcome of the call",
	"eDisposition.HospitalTeamActivationGroup": "Alert to the hospital", "eSituation.PatientComplaintGroup": "Complaint", "eSituation.WorkRelatedGroup": "Work", "eOther.EMSCrewMemberGroup": "Crew member safety",
}

// These are for machines, or shown elsewhere.
var unseen = []string{"eRecord", "eResponse.01", "eResponse.02", "eMedications.CodeType"}

// Look puts one report in words.
func Look(report *nemsis.Node) View {
	d := nemsis.D()
	top := d.Care.Kid("Header").Kid("PatientCareReport")
	out := View{Sections: []Section{}}
	for _, n := range report.Kids {
		def := top.Kid(n.Name)
		if def == nil || slices.Contains(unseen, n.Name) {
			continue
		}
		s := Section{Name: n.Name, Title: titles[n.Name], Rows: []Row{}, Groups: []Group{}, Blank: []string{}}
		if s.Title == "" {
			s.Title = d.Title(n.Name)
		}
		for i := 0; i < len(n.Kids); i++ {
			k := n.Kids[i]
			kd := def.Kid(k.Name)
			if kd == nil || slices.Contains(unseen, k.Name) {
				continue
			}
			if kd.Kids == nil {
				add(&s.Rows, &s.Blank, kd, k)
				continue
			}
			if !kd.Many() && groupTitles[k.Name] == "" {
				inside(&s.Rows, &s.Blank, kd, k)
				continue
			}
			g := Group{Title: groupTitles[k.Name], Rows: []Row{}}
			if g.Title == "" {
				g.Title = plain(k.Name)
			}
			inside(&g.Rows, &s.Blank, kd, k)
			if len(g.Rows) == 0 {
				continue
			}
			if g.Rows[0].Time != "" {
				g.Time = g.Rows[0].Time
				g.Rows = g.Rows[1:]
			}
			s.Groups = append(s.Groups, g)
		}
		slices.SortStableFunc(s.Groups, func(a, b Group) int {
			if a.Title != b.Title || a.Time == "" || b.Time == "" {
				return 0
			}
			x, _ := time.Parse(time.RFC3339Nano, a.Time)
			y, _ := time.Parse(time.RFC3339Nano, b.Time)
			return x.Compare(y)
		})
		slices.Sort(s.Blank)
		s.Blank = slices.Compact(s.Blank)
		if len(s.Rows)+len(s.Groups)+len(s.Blank) > 0 {
			out.Sections = append(out.Sections, s)
		}
	}
	return out
}

// plain turns a group's name in the file, such as eExam.LungGroup, into words.
func plain(name string) string {
	_, t, ok := strings.Cut(name, ".")
	if !ok {
		t = name
	}
	t = strings.TrimSuffix(t, "Group")
	var b strings.Builder
	for i, r := range t {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte(' ')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func inside(rows *[]Row, blank *[]string, def *nemsis.Def, n *nemsis.Node) {
	for _, k := range n.Kids {
		kd := def.Kid(k.Name)
		switch {
		case kd == nil || slices.Contains(unseen, k.Name):
		case kd.Kids == nil:
			add(rows, blank, kd, k)
		default:
			inside(rows, blank, kd, k)
		}
	}
}

// add puts one field in words. The same field given again joins the row it already has.
func add(rows *[]Row, blank *[]string, def *nemsis.Def, n *nemsis.Node) {
	d := nemsis.D()
	label := d.Title(n.Name)
	text := strings.TrimSpace(n.Text)
	value := d.Say(def.Type, text)
	if kind := n.Attr("CodeType"); kind != "" && value == text && text != "" { // a code that NEMSIS's own list does not name
		for _, a := range def.Attributes {
			for _, c := range a.Codes {
				if a.Name == "CodeType" && c[0] == kind {
					value = c[1] + " " + text
				}
			}
		}
	}
	if pn := n.Attr("PN"); pn != "" {
		said := d.Say("PN", pn)
		if value == "" {
			value = said
		} else {
			value += " (" + strings.ToLower(said) + ")"
		}
	}
	if value == "" {
		if n.Attr("NV") == nemsis.NotRecorded {
			*blank = append(*blank, label)
		}
		return
	}
	if unit := units[n.Name]; unit != "" && n.Attr("PN") == "" {
		value += unit
	}
	switch {
	case n.Name == "eVitals.24" && text != "":
		if c, err := strconv.ParseFloat(text, 64); err == nil {
			value = fmt.Sprintf("%s °C (%.1f °F)", text, c*9/5+32)
		}
	case n.Name == "eVitals.16" && text != "":
		if u := d.Say("ETCO2Type", n.Attr("ETCO2Type")); u != "" {
			value += " " + u
		}
	}
	r := Row{Field: n.Name, Label: label, Value: value}
	if def.Type == "DateTimeType" {
		r.Time = text
	}
	if l := len(*rows); l > 0 && (*rows)[l-1].Field == n.Name && r.Time == "" {
		(*rows)[l-1].Value += "; " + value
		return
	}
	*rows = append(*rows, r)
}

var units = map[string]string{"eVitals.12": "%", "eExam.01": " kg", "eInjury.09": " feet", "eVitals.06": " mmHg", "eVitals.07": " mmHg", "eVitals.18": " mg/dL"}
