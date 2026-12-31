package coding

import (
	"strings"

	"loadedmile/coding/codes"
)

// Details are facts from the rest of the chart that make a code exact.
type Details struct {
	Side       string // right, left or both, for the part of the body the code names
	Part       string // for limb pain: shoulder, forearm, foot and so on
	Awake      *bool  // false when the patient did not respond
	Injury     bool
	Worse      bool // an asthma or COPD attack now
	Child      bool // under 18
	Overdose   bool
	OnPurpose  bool
	KnownSugar bool // diabetic
}

type pick struct {
	code    string
	why     string
	settled bool
}

// picks holds the short codes a crew can choose on a chart whose exact code
// follows from a rule of the book or from the rest of the chart. Every other
// heading is worked out by its children, or goes to a person.
var picks = map[string]func(Details) pick{
	"F10.92": func(Details) pick { return pick{"F10.929", "the book's code when nothing more is known", true} },
	"F10.9":  func(Details) pick { return pick{"F10.90", "the book's code when nothing more is known", true} },
	"F10.23": func(Details) pick { return pick{"F10.239", "the book's code when nothing more is known", true} },
	"F11": func(d Details) pick {
		if d.Overdose && !d.OnPurpose {
			return pick{"T40.601A", "a narcotic overdose; the book says accidental unless the chart says it was on purpose", false}
		}
		return pick{"", "the chart only says opioids were suspected. Use, abuse, dependence and poisoning are different codes", false}
	},
	"F13": func(Details) pick {
		return pick{"", "use, abuse, dependence and poisoning are different codes", false}
	},
	"F19": func(Details) pick {
		return pick{"", "use, abuse, dependence and poisoning are different codes", false}
	},
	"F32": func(Details) pick {
		return pick{"F32.A", "the book's code for depression with nothing more known", true}
	},
	"F60.8": func(Details) pick { return pick{"F60.89", "the book's code for other personality disorders", true} },
	"I21":   func(Details) pick { return pick{"I21.9", "a heart attack with no type given", true} },
	"R11.1": func(Details) pick { return pick{"R11.10", "vomiting with nothing more known", true} },
	"R45.85": func(Details) pick {
		return pick{"R45.850", "the chart's own words for this choice are homicidal ideation", true}
	},
	"R51":    func(Details) pick { return pick{"R51.9", "a headache with nothing more known", true} },
	"M54.5":  func(Details) pick { return pick{"M54.50", "low back pain with nothing more known", true} },
	"J96.9":  func(Details) pick { return pick{"J96.90", "respiratory failure with nothing more known", true} },
	"J11":    func(Details) pick { return pick{"J11.1", "flu with nothing more known", true} },
	"D49":    func(Details) pick { return pick{"D49.9", "a growth with no place given", true} },
	"T07":    func(Details) pick { return pick{"T07.XXXA", "first care for the injuries", true} },
	"T67":    func(Details) pick { return pick{"T67.9XXA", "an effect of heat with nothing more known", true} },
	"G89.2":  func(Details) pick { return pick{"G89.29", "chronic pain with no cause given", true} },
	"R05":    func(Details) pick { return pick{"R05.9", "a cough with nothing more known", true} },
	"R06":    func(Details) pick { return pick{"R06.9", "abnormal breathing with nothing more known", true} },
	"R56.0":  func(Details) pick { return pick{"R56.00", "a febrile convulsion with nothing more known", true} },
	"G40.3":  func(Details) pick { return pick{"", "an epilepsy of this kind needs a doctor's diagnosis", false} },
	"N18":    func(Details) pick { return pick{"N18.9", "chronic kidney disease with no stage given", true} },
	"T14":    func(Details) pick { return pick{"T14.90XA", "an injury with nothing more known", true} },
	"R10.3":  func(Details) pick { return pick{"R10.30", "lower belly pain with no side given", true} },
	"R10.1":  func(Details) pick { return pick{"R10.10", "upper belly pain with no side given", true} },
	"R10.81": func(Details) pick { return pick{"R10.819", "belly tenderness with no place given", true} },
	"S89.90": func(d Details) pick {
		return pick{"S89.9" + strings.Replace(d.digit(), "9", "0", 1) + "XA", "a lower leg injury with nothing more known", d.known()}
	},
	"R22": func(Details) pick { return pick{"R22.9", "a swelling with no place given", true} },
	"S06.0": func(Details) pick {
		return pick{"S06.0X0A", "the chart's own words for this choice are concussion without loss of consciousness", true}
	},
	"T50": func(Details) pick { return pick{"", "the drug and whether it was on purpose decide the code", false} },
	"T57.9": func(Details) pick {
		return pick{"", "the substance and whether it was on purpose decide the code", false}
	},
	"T17":   func(Details) pick { return pick{"", "what was swallowed and where it stuck decide the code", false} },
	"R29.8": func(Details) pick { return pick{"R29.818", "another sign of the nervous system", true} },
	"S79": func(d Details) pick {
		return pick{"S79.91" + d.digit() + "A", "a hip injury with nothing more known", d.known()}
	},
	"Z00": func(Details) pick {
		return pick{"", "no complaint was found. An ambulance claim needs the reason for the trip", false}
	},
	"Z00.12": func(Details) pick {
		return pick{"", "no complaint was found. An ambulance claim needs the reason for the trip", false}
	},
	"G89.1": func(d Details) pick {
		if d.Injury {
			return pick{"G89.11", "acute pain, and the chart says there was an injury", true}
		}
		return pick{"R52", "pain with no place and no injury", true}
	},
	"J45": func(d Details) pick {
		if d.Worse {
			return pick{"J45.901", "asthma, and the crew's words describe an attack", true}
		}
		return pick{"J45.909", "asthma with nothing more known", true}
	},
	"E13.64": func(d Details) pick {
		switch {
		case d.Awake == nil:
			return pick{"E13.649", "low sugar in a diabetic; the chart does not say whether the patient responded", false}
		case !*d.Awake:
			return pick{"E13.641", "low sugar in a diabetic who did not respond", false}
		}
		return pick{"E13.649", "low sugar in a diabetic who responded", true}
	},
	"T50.90": func(d Details) pick {
		if d.Overdose {
			return pick{"", "the drug and whether it was on purpose decide the code", false}
		}
		return pick{"T50.905A", "the chart's own words for this choice are adverse effect", true}
	},
	"T40.6": func(d Details) pick {
		if d.OnPurpose {
			return pick{"T40.602A", "a narcotic overdose the chart says was on purpose", false}
		}
		return pick{"T40.601A", "the book says accidental unless the chart says it was on purpose", false}
	},
	"T76": func(d Details) pick {
		if d.Child {
			return pick{"T76.92XA", "suspected mistreatment of a child", false}
		}
		return pick{"T76.91XA", "suspected mistreatment of an adult", false}
	},
	"M79.6": func(d Details) pick {
		for i := range parts {
			if p := &parts[i]; p.id == d.Part && strings.HasPrefix(p.pain[0], "M79.6") {
				r := bodyRule{p: p, what: "pain"}
				return pick{r.code(d.Side), "the limb and side come from the crew's words", d.known()}
			}
		}
		return pick{"M79.609", "limb pain with no limb given", false}
	},
}

func (d Details) digit() string {
	switch d.Side {
	case "right":
		return "1"
	case "left":
		return "2"
	}
	return "9"
}
func (d Details) known() bool { return d.Side == "right" || d.Side == "left" }

// partOf says which part of the body a chart choice is about, so its side can
// be looked for in the crew's words.
var partOf = map[string][]string{
	"S99.91": {"ankle"}, "S99.92": {"foot", "toe"}, "S59.91": {"forearm"}, "S79.91": {"hip"}, "S79.92": {"thigh"}, "S89.9": {"lower_leg", "knee", "leg"}, "S89.90": {"lower_leg", "knee", "leg"},
	"S49.9": {"shoulder", "upper_arm", "arm", "collarbone"}, "S69.9": {"wrist", "hand", "finger"}, "S79": {"hip", "thigh"}, "M25.55": {"hip"}, "M25.56": {"knee"}, "M25.51": {"shoulder", "collarbone"},
	"R10.2": {"pelvis", "groin"}, "M79.6": {"leg", "lower_leg", "thigh", "foot", "toe", "arm", "upper_arm", "forearm", "hand", "finger"},
}

// Exact turns a code from the chart into one a payer accepts on that day. The
// last result says whether the chart settles it or a person should look.
func Exact(code, day string, d Details) (string, string, bool) {
	code = codes.Dotted(code)
	a := codes.Diagnosis(code, day)
	if a.Valid {
		return code, "", true
	}
	if !a.Known {
		return "", a.Why, false
	}
	if f, ok := picks[code]; ok {
		p := f(d)
		if p.code == "" || codes.Diagnosis(p.code, day).Valid {
			return p.code, p.why, p.settled && p.code != ""
		}
	}
	if len(a.More) == 0 {
		return "", a.Why, false
	}
	// First care for an injury is the one ending in A.
	kids := a.More
	first := kids[:0:0]
	for _, k := range kids {
		if len(k.Code) == 8 && strings.HasSuffix(k.Code, "A") && strings.Contains(k.Title, "initial encounter") {
			first = append(first, k)
		}
	}
	if len(first) > 0 {
		kids = first
	}
	if len(kids) == 1 {
		return kids[0].Code, "the only code under " + code + " for a first visit", true
	}
	sided := false
	for _, k := range kids {
		sided = sided || strings.Contains(" "+k.Title+" ", " left ") || strings.Contains(k.Title, "left side")
	}
	for _, k := range kids {
		t := " " + strings.ToLower(k.Title) + " "
		switch {
		case sided && d.known() && strings.Contains(t, " "+d.Side+" "):
			return k.Code, "the side comes from the crew's words", true
		case sided && !d.known() && strings.Contains(t, "unspecified") && !strings.Contains(t, "bilateral") && !strings.Contains(t, " right ") && !strings.Contains(t, " left "):
			return k.Code, "the chart does not say which side", false
		}
	}
	if !sided {
		for _, k := range kids {
			if t := strings.ToLower(k.Title); strings.HasSuffix(t, ", unspecified") || strings.HasPrefix(t, "unspecified ") {
				return k.Code, "nothing more is known", true
			}
		}
	}
	return "", a.Why, false
}

// onDay swaps a code from the word list for the one in force on an earlier day.
// The lists change every October, so today's exact code can be younger than the trip.
func onDay(code, day string) (string, bool) {
	if code == "" {
		return "", false
	}
	for c := code; len(c) >= 3; c = strings.TrimSuffix(c[:len(c)-1], ".") {
		if codes.Diagnosis(c, day).Valid {
			return c, true
		}
	}
	if strings.HasPrefix(code, "R10.A") && codes.Diagnosis("R10.9", day).Valid {
		return "R10.9", true // flank pain had no code of its own before October 2025
	}
	return "", false
}
