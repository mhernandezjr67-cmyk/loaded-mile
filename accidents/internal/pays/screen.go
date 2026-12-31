package pays

import (
	"slices"
	"strings"
)

// Hint is what the chart and the call say about an accident.
type Hint struct {
	Accident // only what the codes prove
	Later    bool
	Why      string
}

type span struct {
	from, to, kind string
}

// Outside causes of an injury, by the first three signs of the ICD-10 code.
var causes = []span{
	{"V00", "V00", "other"}, // skates and boards
	{"V01", "V01", "other"}, // struck by a bicycle
	{"V02", "V04", "vehicle"}, {"V05", "V08", "other"}, {"V09", "V09", "vehicle"}, {"V10", "V11", "other"}, {"V12", "V14", "vehicle"}, {"V15", "V18", "other"}, {"V19", "V19", "vehicle"},
	{"V20", "V79", "vehicle"}, {"V80", "V80", "other"}, {"V81", "V82", "other"}, {"V83", "V87", "vehicle"}, {"V88", "V88", "other"}, {"V89", "V89", "vehicle"}, {"V90", "V99", "other"},
	{"W00", "W19", "fall"}, {"W20", "W52", "other"}, {"W53", "W59", "animal"}, {"W60", "W99", "other"}, {"X00", "X58", "other"},
	{"X92", "Y09", "assault"}, {"Y21", "Y33", "other"}, {"Y35", "Y38", "other"},
}

// Codes that name the place, all of code Y92.
var places = []struct{ code, place string }{
	{"Y921", "health_facility"}, {"Y9223", "health_facility"}, {"Y9221", "school"}, {"Y922", "business"}, {"Y923", "business"}, {"Y924", "street"}, {"Y925", "business"}, {"Y926", "work"}, {"Y927", "work"},
}

// Screen reads the codes. Happened is yes when they show an accident, no when they show
// none, and empty when the patient was hurt and nothing says how.
func Screen(c Clues) Hint {
	h := Hint{}
	hurt, none := false, false
	for _, code := range c.Codes {
		x := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(code)), ".", "")
		if len(x) < 3 {
			continue
		}
		three := x[:3]
		again := len(x) == 7 && (x[6] == 'D' || x[6] == 'S') && x[0] != 'Z'
		switch {
		case three >= "X71" && three <= "X83", len(x) >= 6 && (three >= "T36" && three <= "T65" || three == "T71") && x[5] == '2', three == "T14" && strings.HasPrefix(x, "T1491"):
			// The patient did this. It is nobody else's bill, and no letter may ask about it.
			return Hint{Accident: Accident{Happened: "no", Private: true}, Why: "The chart shows that nobody else is involved."}
		case strings.HasPrefix(x, "Y990"), strings.HasPrefix(x, "Y991"):
			h.AtWork = "yes"
		case strings.HasPrefix(x, "Y99"):
			h.AtWork = "no"
		case three == "Y92":
			for _, p := range places {
				if strings.HasPrefix(x, p.code) && h.Place == "" {
					h.Place = p.place
				}
			}
		case x[0] == 'S', three >= "T07" && three <= "T35", three >= "T66" && three <= "T79":
			hurt = true
			h.Later = h.Later || again
		default:
			for _, s := range causes {
				if three >= s.from && three <= s.to {
					h.Later = h.Later || again
					if h.Kind == "" || h.Kind == "other" {
						h.Kind = s.kind
					}
					if s.kind == "vehicle" && h.Role == "" {
						h.Role = role(x)
					}
				}
			}
		}
	}
	call := map[string]string{"traffic_accident": "vehicle", "fall": "fall", "assault": "assault", "animal_bite": "animal", "industrial_accident": "other", "struck_by_object": "other", "burn": "other"}[c.Call]
	if h.Kind == "" && (hurt || call != "" && len(c.Codes) == 0) {
		h.Kind = call
	}
	if c.Call == "industrial_accident" && h.AtWork == "" && h.Kind != "" {
		h.AtWork = "yes"
	}
	switch {
	case h.Kind != "":
		h.Happened, h.Why = "yes", "The chart says how the patient was hurt."
	case hurt || c.Call == "injury" || call != "":
		h.Why = "The patient was hurt, and the chart does not say how."
	default:
		none = true
	}
	if none {
		h = Hint{Accident: Accident{Happened: "no"}, Why: "The chart shows an illness or a planned ride."}
	}
	return h
}

// role reads who the patient was in a crash.
func role(x string) string {
	switch {
	case x[:2] == "V0" || x[:2] == "V1":
		return "on_foot_or_bike"
	case len(x) < 4 || x[:2] == "V8":
		return ""
	case x[:2] == "V2": // motorcycles: 0 and 4 the driver, 1 and 5 a passenger
		if slices.Contains([]byte{'0', '4'}, x[3]) {
			return "driver"
		} else if slices.Contains([]byte{'1', '5'}, x[3]) {
			return "passenger"
		}
	case slices.Contains([]byte{'0', '5'}, x[3]):
		return "driver"
	case slices.Contains([]byte{'1', '6'}, x[3]):
		return "passenger"
	}
	return ""
}
