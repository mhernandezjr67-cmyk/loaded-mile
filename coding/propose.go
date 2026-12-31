package coding

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"loadedmile/coding/codes"
)

// Evidence is what a proposal rests on. For the crew's words, text[From:To] of
// the field named in Where gives Words exactly.
type Evidence struct {
	Where string `json:"where"` // a path on the chart, such as narrative/text
	Words string `json:"words"`
	From  *int   `json:"from,omitempty"`
	To    *int   `json:"to,omitempty"`
}

// Diagnosis is one proposed code.
type Diagnosis struct {
	Code     string     `json:"code"`
	Title    string     `json:"title"`
	Main     bool       `json:"main"`
	Settled  bool       `json:"settled"` // false means a person should look before it is used
	Why      string     `json:"why"`
	Evidence []Evidence `json:"evidence"`

	id   string
	rank int
	part string
	what string
	kind kind
}

// Question is what only a person can settle.
type Question struct {
	About    string     `json:"about"` // diagnosis, level, miles, places, need
	Question string     `json:"question"`
	Choices  []Choice   `json:"choices,omitempty"`
	Evidence []Evidence `json:"evidence"`
}

type Choice struct {
	Code  string `json:"code"`
	Title string `json:"title"`
}

// NotUsed is something the words mention that must not be coded, and why.
type NotUsed struct {
	Words string `json:"words"`
	Use   Use    `json:"use"`
	From  int    `json:"from"`
	To    int    `json:"to"`
}

// Level is the proposed level of service.
type Level struct {
	HCPCS    string     `json:"hcpcs"`
	Name     string     `json:"name"`
	Title    string     `json:"title"`
	Settled  bool       `json:"settled"`
	Why      []string   `json:"why"`
	Evidence []Evidence `json:"evidence"`
}

// Miles are the loaded miles the claim may rest on.
type Miles struct {
	Tenths   *int       `json:"tenths"` // whole tenths of a mile
	Settled  bool       `json:"settled"`
	Why      string     `json:"why"`
	Evidence []Evidence `json:"evidence"`
}

// Places give the two letters that say where the trip began and ended.
type Places struct {
	Origin      string     `json:"origin"`
	Destination string     `json:"destination"`
	Modifier    string     `json:"modifier"`
	Settled     bool       `json:"settled"`
	Evidence    []Evidence `json:"evidence"`
}

// Need is a fact about why the patient could not go another way.
type Need struct {
	Fact     string     `json:"fact"`
	Evidence []Evidence `json:"evidence"`
}

// Proposal is everything read from one chart. Nothing in it has been sent or
// changed anywhere.
type Proposal struct {
	AgencyID    string      `json:"agency_id"`
	TripID      string      `json:"trip_id"`
	ServiceDate string      `json:"service_date"`
	Ready       bool        `json:"ready"` // no question is open
	Diagnoses   []Diagnosis `json:"diagnoses"`
	AlsoTrue    []Diagnosis `json:"also_true"` // conditions the patient has that did not cause this trip
	Level       *Level      `json:"level"`     // null when nobody was carried
	Miles       *Miles      `json:"miles"`
	Places      *Places     `json:"places"`
	Need        []Need      `json:"need"`
	Questions   []Question  `json:"questions"`
	NotUsed     []NotUsed   `json:"not_used"`
}

// Agency holds what differs from one ambulance service to the next.
type Agency struct {
	// ALSProcedures and BLSProcedures are chart codes for treatments the state
	// reserves for advanced staff, and ones it does not. A treatment on neither
	// list goes to a person.
	ALSProcedures []string `json:"als_procedures"`
	BLSProcedures []string `json:"bls_procedures"`
	// ALSCalls are the chart's dispatch reasons that call for an advanced assessment.
	ALSCalls []string `json:"als_calls"`
	// Places are the ones the agency goes to again and again, each with the letter that
	// stands for it on a claim. Once a home or a dialysis unit is here, nobody is asked.
	Places []Place `json:"places"`
}

// Place is one the agency knows.
type Place struct {
	Name   string `json:"name"`
	Letter string `json:"letter"` // D, E, G, H, I, J, N, P, R or X, as on a claim
}

// placeKinds are the letters a claim has for where a trip begins or ends (Medicare Claims
// Processing Manual, chapter 15, 30 A).
var placeKinds = map[string]string{"D": "a place for tests or treatment that is no doctor's office and no hospital", "E": "a home that looks after people", "G": "a dialysis unit in a hospital", "H": "a hospital", "I": "a place to change ambulances",
	"J": "a dialysis center of its own", "N": "a skilled nursing facility", "P": "a doctor's office or clinic", "R": "a private home", "S": "the scene of an accident or sudden illness", "X": "a stop at a doctor's office on the way to a hospital"}

var notName = regexp.MustCompile(`[^a-z0-9]+`)

func plainName(s string) string {
	return strings.TrimPrefix(strings.Trim(notName.ReplaceAllString(strings.ReplaceAll(lower(s), "'", ""), " "), " "), "the ")
}

// known finds the letter of a place the agency has on its list, and the name there.
func (a Agency) known(name string) (letter, listed string) {
	n := plainName(name)
	if n == "" {
		return "", ""
	}
	for _, p := range a.Places {
		if plainName(p.Name) == n {
			return p.Letter, p.Name
		}
	}
	return "", ""
}

type coded struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

func (c *coded) is(l ...string) bool { return c != nil && slices.Contains(l, c.Code) }

type chart struct {
	AgencyID    string   `json:"agency_id"`
	TripID      string   `json:"trip_id"`
	ServiceDate string   `json:"service_date"`
	Miles       *float64 `json:"loaded_miles"`
	MilesFrom   string   `json:"loaded_miles_from"`
	Trip        struct {
		Service *coded `json:"service_type"`
		Reason  *coded `json:"dispatch_reason"`
		Mode    *coded `json:"response_mode"`
	} `json:"trip"`
	Crew []struct {
		ID    string `json:"user_id"`
		Level *coded `json:"level"`
	} `json:"crew"`
	Patient struct {
		Birth string `json:"birth_date"`
	} `json:"patient"`
	Situation struct {
		Complaint  string  `json:"complaint"`
		Symptom    *coded  `json:"symptom"`
		Others     []coded `json:"other_symptoms"`
		Impression *coded  `json:"impression"`
		OtherImp   []coded `json:"other_impressions"`
		Injury     *coded  `json:"possible_injury"`
		Cause      []coded `json:"injury_cause"`
		History    string  `json:"history"`
	} `json:"situation"`
	Vitals []struct {
		AVPU *coded `json:"avpu"`
		GCS  *int   `json:"gcs_total"`
	} `json:"vitals"`
	Exams []struct {
		Sit   *coded `json:"could_sit"`
		Stand *coded `json:"could_stand"`
		Walk  *coded `json:"could_walk"`
		Notes string `json:"notes"`
	} `json:"exams"`
	Treatments []struct {
		ID        string `json:"item_id"`
		Procedure *coded `json:"procedure"`
		Worked    *coded `json:"successful"`
		By        string `json:"by"`
		Before    *coded `json:"before_arrival"`
	} `json:"treatments"`
	Medications []struct {
		ID         string `json:"item_id"`
		Medication *coded `json:"medication"`
		Route      *coded `json:"route"`
		Full       *coded `json:"full_dose"`
		By         string `json:"by"`
		Before     *coded `json:"before_arrival"`
	} `json:"medications"`
	Transport struct {
		Contact  *coded `json:"contact"`
		Outcome  *coded `json:"outcome"`
		Pickup   *coded `json:"pickup_type"`
		PickName string `json:"pickup_name"`
		Dest     *coded `json:"destination_type"`
		DestName string `json:"destination_name"`
		Moved    *coded `json:"moved_to_ambulance"`
		Care     *coded `json:"care_level"`
	} `json:"transport"`
	Narrative struct {
		Text string `json:"text"`
	} `json:"narrative"`
}

func field(path string, c *coded) Evidence { return Evidence{Where: path, Words: c.Label} }

type found struct {
	Mention
	where string
}

func (f *found) proof() Evidence {
	from, to := f.From, f.To
	return Evidence{f.where, f.Words, &from, &to}
}

// Propose reads one finished chart as charting writes it.
func Propose(raw []byte, a Agency) (*Proposal, error) {
	for _, x := range a.Places {
		if placeKinds[x.Letter] == "" || x.Letter == "S" || plainName(x.Name) == "" {
			return nil, fmt.Errorf("the agency's place %q has %q as its letter; it needs a name and one of D, E, G, H, I, J, N, P, R or X", x.Name, x.Letter)
		}
	}
	var c chart
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("this is not a chart from charting: %w", err)
	}
	if c.TripID == "" || c.AgencyID == "" {
		return nil, errors.New("the chart has no agency_id or trip_id")
	}
	if _, err := time.Parse(time.DateOnly, c.ServiceDate); err != nil {
		return nil, errors.New("the chart has no service_date, and codes depend on the day")
	}
	p := &Proposal{AgencyID: c.AgencyID, TripID: c.TripID, ServiceDate: c.ServiceDate, Diagnoses: []Diagnosis{}, AlsoTrue: []Diagnosis{}, Need: []Need{}, Questions: []Question{}, NotUsed: []NotUsed{}}
	var all []found
	hear := func(where, text, section string) {
		for _, m := range Read(text) {
			if section == "complaint" && m.Use == Stated {
				m.chief = true
			}
			if section == "history" && m.Use == Stated {
				m.Use = Past
			}
			all = append(all, found{m, where})
		}
	}
	hear("situation/complaint", c.Situation.Complaint, "complaint")
	hear("narrative/text", c.Narrative.Text, "")
	hear("situation/history", c.Situation.History, "history")
	for _, x := range c.Exams {
		hear("exams/notes", x.Notes, "")
	}
	for _, f := range all {
		if f.where == "narrative/text" && f.Use != Stated && f.kind != necessity && !(f.Use == Past && (f.kind == chronic || f.kind == status)) {
			p.NotUsed = append(p.NotUsed, NotUsed{f.Words, f.Use, f.From, f.To})
		}
	}
	carried := c.Transport.Outcome.is("4230001", "4230003")
	if c.Transport.Contact.is("4227003", "4227005", "4227007", "4227009") { // cancelled, or nobody was there
		return p, nil
	}
	if c.Transport.Outcome == nil {
		p.ask("level", "The chart does not say whether the patient was taken anywhere. Were they?", nil)
	}
	emergency := c.Trip.Service.is("2205001", "2205003", "2205009")
	p.diagnose(&c, all, emergency)
	if carried {
		p.level(&c, all, a, emergency)
		p.miles(&c)
		p.places(&c, a)
	}
	p.need(&c, all)
	p.Ready = len(p.Questions) == 0 && len(p.Diagnoses) > 0
	return p, nil
}

func (p *Proposal) ask(about, q string, ev []Evidence, choices ...string) {
	x := Question{About: about, Question: q, Evidence: ev}
	if ev == nil {
		x.Evidence = []Evidence{}
	}
	for _, c := range choices {
		if a := codes.Diagnosis(c, p.ServiceDate); a.Valid && !slices.ContainsFunc(x.Choices, func(y Choice) bool { return y.Code == c }) {
			x.Choices = append(x.Choices, Choice{c, a.Row.Title})
		}
	}
	p.Questions = append(p.Questions, x)
}

// covers says what a definite finding already explains, so its parts are not
// coded beside it. The book asks for this (guideline I.B.5).
var covers = map[string][]string{
	"stemi": {"chest_pain"}, "nstemi": {"chest_pain"}, "heart_attack": {"chest_pain"}, "angina": {"chest_pain"}, "pneumonia": {"cough", "fever", "short_of_breath"},
	"copd_worse": {"short_of_breath", "wheezing", "cough", "respiratory_distress"}, "asthma_worse": {"short_of_breath", "wheezing", "respiratory_distress"}, "respiratory_failure": {"respiratory_distress", "short_of_breath", "low_oxygen"},
	"respiratory_distress": {"short_of_breath"}, "cardiac_arrest": {"unconscious", "not_breathing"}, "unconscious": {"altered_mental_status", "confused", "tired"}, "altered_mental_status": {"confused", "tired"},
	"anaphylaxis": {"allergic_reaction", "hives", "short_of_breath"}, "low_sugar": {"unconscious", "altered_mental_status", "confused", "tired", "slurred_speech"}, "drunk": {"slurred_speech", "altered_mental_status", "confused", "tired"}, "gi_bleed": {"black_stool", "vomiting_blood", "rectal_bleeding"}, "nausea_and_vomiting": {"nausea", "vomiting"},
	"dka": {"high_sugar", "diabetes"}, "fainting": {"dizzy"}, "sepsis": {"fever"}, "epilepsy": {}, "muscle_weakness": {"weakness"}, "fever": {"chills"}, "tia": {"facial_droop", "slurred_speech"},
}

func (p *Proposal) diagnose(c *chart, all []found, emergency bool) {
	var props []Diagnosis
	byID := map[string][]found{} // stated, or lasting and in the history
	denied := map[string][]found{}
	for _, f := range all {
		if f.Use == Denied {
			denied[f.ID] = append(denied[f.ID], f)
		}
	}
	// Swelling with no accident is swelling, not an injury.
	accident := c.Situation.Injury.is("9922005") || slices.ContainsFunc(all, func(f found) bool {
		return f.kind == cause && f.Use != Denied && f.Use != Someone && f.Use != Advice || f.Use == Stated && f.what == "cut"
	})
	for i := range all {
		if f := &all[i]; f.what == "injury" && !accident && onlySwelling.MatchString(lower(f.Words)) && !cached(`\b(?:struck|hit|landed|fell|twisted|rolled|injur\w*|kicked|crushed|jammed)\b`).MatchString(lower(c.Narrative.Text)) {
			f.what, f.ID, f.Code, f.rank = "swelling", "swelling", "R60.0", 35
		}
	}
	// "Twisted knee, right knee pain": the side is said once and holds for both.
	for i := range all {
		f := &all[i]
		if f.part == "" || f.Side != "" || f.Use != Stated {
			continue
		}
		side := ""
		for _, g := range all {
			if g.part == f.part && g.Use == Stated && g.Side != "" {
				if side != "" && side != g.Side {
					side = "both"
				} else {
					side = g.Side
				}
			}
		}
		if side == "left" || side == "right" {
			f.Side = side
			r := bodyRule{p: partByID(f.part), what: f.what}
			f.Code = r.code(side)
		}
	}
	for _, f := range all {
		if f.kind != necessity && (f.Use == Stated || f.Use == Past && (f.kind == chronic || f.kind == status)) {
			byID[f.ID] = append(byID[f.ID], f)
		}
	}
	injury := c.Situation.Injury.is("9922005")
	d := Details{Injury: injury, Worse: len(byID["asthma_worse"])+len(byID["copd_worse"])+len(byID["wheezing"])+len(byID["short_of_breath"])+len(byID["respiratory_distress"]) > 0, Overdose: len(byID["overdose"]) > 0,
		OnPurpose: len(byID["suicidal"]) > 0, KnownSugar: len(byID["diabetes"]) > 0}
	if b, err := time.Parse(time.DateOnly, c.Patient.Birth); err == nil {
		day, _ := time.Parse(time.DateOnly, c.ServiceDate)
		d.Child = b.AddDate(18, 0, 0).After(day)
	}
	for _, v := range c.Vitals {
		if v.AVPU != nil {
			awake := !v.AVPU.is("3326007", "3326005") // unresponsive, or only to pain
			if d.Awake == nil || !awake {
				d.Awake = &awake
			}
		}
	}

	// What the crew chose on the chart comes first: it is their finding.
	fromChart := func(path string, x *coded, rank int) {
		if x == nil || x.Code == "" {
			return
		}
		dd := d
		ev := []Evidence{field(path, x)}
		short := codes.Dotted(x.Code)
		where, text := "narrative/text", c.Narrative.Text
		for _, f := range all {
			if f.Use == Stated && slices.Contains(partOf[short], f.part) {
				if dd.Part == "" {
					dd.Part = f.part
				}
				ev = append(ev, f.proof())
			}
		}
		for _, t := range [][2]string{{where, text}, {"situation/complaint", c.Situation.Complaint}} {
			for _, id := range partOf[short] {
				for _, m := range sidedPart(id).FindAllStringSubmatchIndex(lower(t[1]), -1) {
					side := sideOf(lower(t[1])[m[2]:m[3]])
					if dd.Part != "" && dd.Part != id || side == "" {
						continue
					}
					if dd.Side != "" && dd.Side != side {
						side = "both"
					}
					dd.Side, dd.Part = side, id
					from, to := m[0], m[1]
					if len(ev) < 5 {
						ev = append(ev, Evidence{t[0], t[1][from:to], &from, &to})
					}
				}
			}
		}
		code, why, settled := Exact(x.Code, c.ServiceDate, dd)
		if code == "" {
			p.ask("diagnosis", fmt.Sprintf("The chart says %q (%s). Which code fits: %s?", x.Label, x.Code, strings.TrimSuffix(why, "?")), ev, p.near(x.Code)...)
			return
		}
		if why == "" {
			why = "the crew chose this on the chart"
		} else {
			why = fmt.Sprintf("the crew chose %s on the chart, which is not exact enough for a claim: %s", x.Code, why)
		}
		if !settled {
			if len(partOf[short]) > 0 && !dd.known() {
				p.ask("diagnosis", fmt.Sprintf("The chart says %q. Which side is it?", x.Label), ev, p.near(x.Code)...)
			} else {
				p.ask("diagnosis", fmt.Sprintf("The chart says %q. Is %s right?", x.Label, code), ev, append([]string{code}, p.near(x.Code)...)...)
			}
		}
		props = append(props, Diagnosis{Code: code, Why: why, Settled: settled, Evidence: ev, id: "chart", rank: rank})
	}
	fromChart("situation/impression", c.Situation.Impression, 1000)
	for i := range c.Situation.OtherImp {
		fromChart("situation/other_impressions", &c.Situation.OtherImp[i], 500)
	}

	// Then the crew's words.
	if l := byID["one_side_paralysis"]; len(l) > 0 { // the book: right counts as the side used most, left does not, unless the chart says otherwise
		side := ""
		for _, f := range l {
			text := map[string]string{"narrative/text": c.Narrative.Text, "situation/history": c.Situation.History}[f.where]
			t := lower(text)
			near := t[max(0, f.From-25):min(len(t), f.To+30)]
			if m := hemiSide.FindStringSubmatch(near); m != nil {
				side = sideOf(m[1])
			}
		}
		stroke := len(byID["stroke"]) > 0 || slices.ContainsFunc(all, func(f found) bool { return f.ID == "stroke" && f.Use == Past })
		for i := range l {
			switch {
			case side == "left" && stroke:
				l[i].Code = "I69.354"
			case side == "right" && stroke:
				l[i].Code = "I69.351"
			}
		}
	}
	if shortened := append(slices.Clone(byID["leg_injury"]), byID["lower_leg_injury"]...); len(shortened) > 0 && len(byID["hip_pain"]) > 0 && cached(`shorten|rotat`).MatchString(strings.ToLower(shortened[0].Words)) {
		// A short, turned leg and a painful hip are one injury, of the hip.
		f := byID["hip_pain"][0]
		if f.Side == "" {
			f.Side = shortened[0].Side
		}
		f.ID, f.what, f.rank = "hip_injury", "injury", 80
		r := bodyRule{p: partByID("hip"), what: "injury"}
		f.Code = r.code(f.Side)
		byID["hip_injury"] = append([]found{f}, shortened...)
		for i := range byID["hip_injury"] {
			byID["hip_injury"][i].Code = f.Code
		}
		delete(byID, "hip_pain")
		delete(byID, "leg_injury")
		delete(byID, "lower_leg_injury")
	}
	hurt := false
	for _, l := range byID {
		hurt = hurt || slices.ContainsFunc(l, func(f found) bool {
			return f.what == "injury" || f.what == "fracture" || f.what == "cut" || f.ID == "head_injury"
		})
	}
	sore := slices.ContainsFunc(all, func(f found) bool { return f.Use == Stated && f.what == "pain" })
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	guesses := []found{}
	for _, f := range all {
		if f.Use == Possible && f.kind != necessity {
			guesses = append(guesses, f)
		}
	}
	for _, id := range ids {
		l := byID[id]
		f := l[0]
		side := ""
		var ev []Evidence
		chief := false
		sure := false
		for _, x := range l {
			if x.Side != "" && side != "" && x.Side != side {
				side = "both"
			} else if x.Side != "" {
				side = x.Side
			}
			if x.Code != "" && (f.Side == "" && x.Side != "" || strings.HasSuffix(f.Code, "9") && f.ID == "pressure_ulcer") {
				f = x
			}
			chief = chief || x.chief && x.Use == Stated
			sure = sure || x.sure || x.Use == Past || x.where == "situation/history"
			if len(ev) < 4 {
				ev = append(ev, x.proof())
			}
		}
		rank := f.rank
		if chief {
			rank += 40
		}
		switch {
		case f.Code == "" || f.what == "fracture" && !sure || f.kind == illness && !sure:
			// Fall through to the questions below.
		default:
			code, ok := onDay(f.Code, c.ServiceDate)
			if !ok {
				p.ask("diagnosis", fmt.Sprintf("%q has no code here that was in force on %s. Which one fits?", f.Words, c.ServiceDate), ev)
				continue
			}
			if f.kind == illness {
				rank += 30 // someone made this diagnosis; it says more than a symptom
			}
			g := Diagnosis{Code: code, Settled: true, Why: "the crew's words say so", Evidence: ev, id: id, rank: rank, part: f.part, what: f.what, kind: f.kind}
			if side == "both" && f.part != "" {
				g.Why = "the crew's words name both sides"
			}
			if f.kind == cause {
				if !hurt && !injury && !sore {
					continue // a cause goes only beside an injury
				}
				g.rank, g.Why = 1, "how it happened, for use beside the injury"
			}
			props = append(props, g)
			continue
		}
		onChart := c.Situation.Impression != nil && same(f.Code, c.Situation.Impression.Code) || slices.ContainsFunc(c.Situation.OtherImp, func(x coded) bool { return same(f.Code, x.Code) })
		if onChart {
			for i := range props {
				if props[i].id == "chart" && same(props[i].Code, f.Code) {
					props[i].Evidence = append(props[i].Evidence, ev...)
				}
			}
			continue
		}
		switch {
		case f.what == "fracture":
			r := bodyRule{p: partByID(f.part), what: "injury"}
			if inj, ok := onDay(r.code(f.Side), c.ServiceDate); ok {
				props = append(props, Diagnosis{Code: inj, Settled: true, Why: "the crew wrote that it is broken, and nothing on the chart shows an X-ray or a doctor's word, so it is coded as an injury", Evidence: ev, id: id, rank: rank, part: f.part, what: "injury"})
			}
		case f.hint != "":
			p.ask("diagnosis", f.hint, ev)
		case len(props) == 0 || chief:
			q := fmt.Sprintf("The crew wrote %q. Did a doctor or a facility make that diagnosis? A crew's own view is not enough to code it.", f.Words)
			p.ask("diagnosis", q, ev, f.Code)
		}
	}

	// A wound says more than "injury" of the same part.
	for i := range props {
		if props[i].what == "injury" && slices.ContainsFunc(props, func(x Diagnosis) bool { return x.what == "cut" && x.part == props[i].part }) {
			props[i].rank = -1
		}
	}
	// A person who fell and hurts gets the injury of that part, not only its pain.
	if hurt || injury || len(byID["fall"])+len(byID["car_crash"])+len(byID["assault"]) > 0 {
		for i := range props {
			g := &props[i]
			if g.what == "pain" && g.part != "" && (injury || hurt) {
				if q := partByID(g.part); q.injury != nil && slices.ContainsFunc(props, func(x Diagnosis) bool {
					return x.part == g.part && (x.what == "injury" || x.what == "cut" || x.what == "fracture")
				}) {
					g.rank = -1 // the injury says it already
				}
			}
		}
	}
	props = slices.DeleteFunc(props, func(x Diagnosis) bool { return x.rank < 0 })

	// One code once, with everything that supports it.
	slices.SortStableFunc(props, func(a, b Diagnosis) int { return b.rank - a.rank })
	var kept []Diagnosis
	for _, x := range props {
		if i := slices.IndexFunc(kept, func(y Diagnosis) bool {
			return y.Code == x.Code || y.id == "chart" && family(y.Code) == family(x.Code) && x.what != ""
		}); i >= 0 {
			for _, e := range x.Evidence {
				if !slices.ContainsFunc(kept[i].Evidence, func(y Evidence) bool { return y.Where == e.Where && y.Words == e.Words && num(y.From) == num(e.From) }) {
					kept[i].Evidence = append(kept[i].Evidence, e)
				}
			}
			if x.id != "chart" && kept[i].id == "chart" {
				kept[i].what, kept[i].part = x.what, x.part
			}
			continue
		}
		kept = append(kept, x)
	}
	// Leave out what a surer finding already says, and what the book forbids side by side.
	idOf := func(x *Diagnosis) string {
		if x.id != "chart" {
			return x.id
		}
		for i := range list {
			if list[i].code == x.Code {
				return list[i].id
			}
		}
		return ""
	}
	out := kept[:0:0]
	for i := range kept {
		x := &kept[i]
		skip := false
		for j := range kept {
			if i != j && slices.Contains(covers[idOf(&kept[j])], idOf(x)) && idOf(x) != "" {
				skip = true
				if i == 0 { // the crew's main choice is the smaller word; the fuller one takes its place in line
					kept[j].rank = max(kept[j].rank, x.rank)
				}
			}
		}
		for j := range out {
			if words, no := codes.NeverTogether(out[j].Code, x.Code); no && !skip {
				skip = true
				p.NotUsed = append(p.NotUsed, notUsed(x, words)...)
			}
		}
		if !skip {
			out = append(out, *x)
		}
	}
	if !emergency && (c.Transport.Dest.is("4221025") || toDialysis.MatchString(lower(c.Narrative.Text))) {
		for i := range out { // a ride to dialysis is about the kidneys, whatever else the patient has
			if out[i].Code == "N18.6" && out[i].id != "chart" {
				out[i].rank += 200
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Diagnosis) int { return b.rank - a.rank })

	// Lasting conditions go on the claim when they are why an ambulance came.
	if emergency && len(out) > 0 && !slices.ContainsFunc(out, func(x Diagnosis) bool {
		return x.id == "chart" || x.kind != chronic && x.kind != status || slices.ContainsFunc(byID[x.id], func(f found) bool { return f.Use == Stated && f.chief })
	}) {
		// Only old conditions are left, and none of them says why the ambulance came today.
		p.AlsoTrue, out = append(p.AlsoTrue, out...), nil
	}
	for _, x := range out {
		lasting := x.id != "chart" && (x.kind == chronic || x.kind == status)
		if lasting && len(p.Diagnoses) > 0 && (emergency || x.rank < 44) {
			p.AlsoTrue = append(p.AlsoTrue, x)
			continue
		}
		p.Diagnoses = append(p.Diagnoses, x)
	}
	for _, l := range []*[]Diagnosis{&p.Diagnoses, &p.AlsoTrue} {
		for i := range *l {
			x := &(*l)[i]
			if a := codes.Diagnosis(x.Code, c.ServiceDate); a.Row != nil {
				x.Title = a.Row.Title
			}
		}
	}
	if len(p.Diagnoses) > 12 {
		p.AlsoTrue = append(p.AlsoTrue, p.Diagnoses[12:]...)
		p.Diagnoses = p.Diagnoses[:12]
	}
	if len(p.Diagnoses) > 0 {
		p.Diagnoses[0].Main = true
	}

	// Where the chart and the words disagree, a person looks.
	if imp := c.Situation.Impression; imp != nil {
		for i := range list {
			x := &list[i]
			if x.code == "" || !same(x.code, imp.Code) {
				continue
			}
			if no := denied[x.id]; len(no) > 0 && len(byID[x.id]) == 0 {
				p.ask("diagnosis", fmt.Sprintf("The chart says %q and the crew wrote that the patient did not have it. Which is right?", imp.Label), []Evidence{field("situation/impression", imp), no[0].proof()})
			}
		}
	}
	for _, q := range parts {
		var l, r []found
		for _, f := range all {
			if f.Use == Stated && f.part == q.id && (f.what == "injury" || f.what == "fracture") {
				if f.Side == "left" {
					l = append(l, f)
				} else if f.Side == "right" {
					r = append(r, f)
				}
			}
		}
		if len(l) > 0 && len(r) > 0 {
			p.ask("diagnosis", fmt.Sprintf("The crew wrote left and right for the same part of the body: %q and %q. Were both sides hurt?", l[0].Words, r[0].Words), []Evidence{l[0].proof(), r[0].proof()})
		}
	}
	if len(p.Diagnoses) == 0 && !slices.ContainsFunc(p.Questions, func(q Question) bool { return q.About == "diagnosis" }) {
		if len(guesses) > 0 {
			g := guesses[0]
			choice := []string{}
			if g.Code != "" {
				choice = append(choice, g.Code)
			}
			p.ask("diagnosis", fmt.Sprintf("The crew only suspected %q, and a suspicion is not coded. What did the patient complain of, or what did the crew see?", g.Words), []Evidence{g.proof()}, choice...)
		} else {
			p.ask("diagnosis", "Neither the chart nor the narrative says what was wrong with the patient. What was the reason for the trip?", nil)
		}
	}
	for i := range p.Diagnoses {
		if p.Diagnoses[i].Evidence == nil {
			p.Diagnoses[i].Evidence = []Evidence{}
		}
	}
}

var sidedParts = map[string]*regexp.Regexp{}

func init() {
	for _, p := range parts {
		sidedParts[p.id] = regexp.MustCompile(`\b(right|left|bilateral|both|rt|lt|r|l)\b\.? (?:proximal |distal |lateral |medial |anterior |posterior |inner |outer |upper |lower )*(?:` + p.re + `)\b`)
	}
}

func sidedPart(id string) *regexp.Regexp { return sidedParts[id] }

var onlySwelling = regexp.MustCompile(`^(?:[^a-z]|\b(?:swell(?:ing)?|swollen|red|and|both|the|his|her|to|in|of|on|noted|with|is|are|was|were|has|had|legs?|feet|foot|ankles?|lower|upper|extremit(?:y|ies)|arms?|hands?|face|left|right|bilateral|l|r|lt|rt|calf|calves|knees?|very|slightly|pitting|severe|severely)\b)*$`)

var toDialysis = regexp.MustCompile(`\b(?:to|for|from) (?:\w+ ){0,6}?(?:dialysis|hd|davita|fresenius)\b`)

var hemiSide = regexp.MustCompile(`\b(right|left|rt|lt|r|l|\(r\)|\(l\))\b`)

func notUsed(x *Diagnosis, words string) (out []NotUsed) {
	for _, e := range x.Evidence {
		if e.Where == "narrative/text" && e.From != nil {
			out = append(out, NotUsed{e.Words, Use("not_together: " + words), *e.From, *e.To})
		}
	}
	return
}

func num(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

func partByID(id string) *part {
	for i := range parts {
		if parts[i].id == id {
			return &parts[i]
		}
	}
	return &part{}
}

// family is the first six signs of a code without its side, enough to see that
// "ankle injury" on the chart and "left ankle deformity" in the words are one thing.
func family(c string) string {
	c = strings.ReplaceAll(c, ".", "")
	return c[:min(len(c), 5)]
}

// same says whether an exact code belongs to a chart choice, which may be a heading.
func same(code, choice string) bool {
	a, b := strings.ReplaceAll(codes.Dotted(code), ".", ""), strings.ReplaceAll(codes.Dotted(choice), ".", "")
	return a != "" && b != "" && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a))
}

// near lists codes under a heading for a person to choose from, first visits only.
func (p *Proposal) near(code string) (out []string) {
	for _, k := range codes.Diagnosis(code, p.ServiceDate).More {
		if len(k.Code) == 8 && !strings.HasSuffix(k.Code, "A") {
			continue
		}
		if out = append(out, k.Code); len(out) == 12 {
			break
		}
	}
	return
}

// ---- level of service ----

// ivFluids do not count toward the second advanced level (42 CFR 414.605).
var ivFluids = []string{"313002", "1008377", "7806"}

var als2 = map[string]string{"450601000124103": "intubation", "232674004": "intubation", "241689008": "intubation", "250980009": "manual cardioversion", "426220008": "manual defibrillation", "18590009": "pacing", "182705007": "chest decompression", "430824005": "a line into the bone", "116859006": "a blood transfusion"}

func (p *Proposal) level(c *chart, all []found, a Agency, emergency bool) {
	l := &Level{Settled: true, Why: []string{}, Evidence: []Evidence{}}
	p.Level = l
	advanced := func(id string) bool {
		for _, m := range c.Crew {
			if m.ID == id {
				return m.Level.is("9925001", "9925002", "9925007", "9925033", "9925035", "9925027", "9925037", "9925039", "9925043")
			}
		}
		return id == ""
	}
	medic := slices.ContainsFunc(c.Crew, func(m struct {
		ID    string `json:"user_id"`
		Level *coded `json:"level"`
	}) bool {
		return m.Level.is("9925001", "9925002", "9925007", "9925033", "9925035")
	})
	var als, second, unknown []string
	doses := 0
	for _, t := range c.Treatments {
		if t.Procedure == nil || t.Before.is("9923003") {
			continue
		}
		ev := field("treatments/"+t.ID+"/procedure", t.Procedure)
		switch {
		case als2[t.Procedure.Code] != "":
			second = append(second, als2[t.Procedure.Code])
			l.Evidence = append(l.Evidence, ev)
		case slices.Contains(a.ALSProcedures, t.Procedure.Code):
			if !advanced(t.By) {
				p.ask("level", fmt.Sprintf("%s is reserved for advanced staff, and the chart says a basic crew member did it. Who did it?", t.Procedure.Label), []Evidence{ev})
				l.Settled = false
				continue
			}
			als = append(als, t.Procedure.Label)
			l.Evidence = append(l.Evidence, ev)
		case !slices.Contains(a.BLSProcedures, t.Procedure.Code):
			unknown = append(unknown, t.Procedure.Label)
		}
	}
	unsureDose := false
	for _, m := range c.Medications {
		if m.Medication == nil || m.Before.is("9923003") {
			continue
		}
		if m.Route.is("9927023", "9927069") && !slices.Contains(ivFluids, m.Medication.Code) {
			als = append(als, m.Medication.Label+" by IV")
			l.Evidence = append(l.Evidence, field("medications/"+m.ID+"/medication", m.Medication))
			if m.Full.is("9923003") || m.Full != nil && m.Full.Code == "yes" {
				doses++
			} else if m.Full == nil {
				doses++
				unsureDose = true
			}
		}
	}
	hospitalToHospital := c.Trip.Service.is("2205005")
	switch {
	case c.Transport.Care.is("4232009") && hospitalToHospital:
		l.HCPCS, l.Name, l.Settled = "A0434", "Specialty care transport", false
		l.Why = append(l.Why, "the chart says critical care was given between two hospitals")
		l.Evidence = append(l.Evidence, field("transport/care_level", c.Transport.Care))
		p.ask("level", "The chart says critical care was given. What care did the patient need that is beyond what a paramedic may do, and who gave it?", l.Evidence)
	case len(second) > 0:
		l.HCPCS, l.Name = "A0433", "Advanced life support, level 2"
		l.Why = append(l.Why, "the chart lists "+strings.Join(uniq(second), " and "))
	case doses >= 3:
		l.HCPCS, l.Name = "A0433", "Advanced life support, level 2"
		l.Why = append(l.Why, fmt.Sprintf("the chart lists %d separate doses of medicine by IV, fluids not counted", doses))
		if unsureDose {
			l.Settled = false
			p.ask("level", "Three doses count toward this level only when each was a full dose under the protocol. Were they?", l.Evidence)
		}
	case len(als) > 0 && emergency:
		l.HCPCS, l.Name = "A0427", "Advanced life support, level 1, emergency"
		l.Why = append(l.Why, "an emergency, and advanced staff gave "+strings.Join(uniq(als), ", "))
	case len(als) > 0:
		l.HCPCS, l.Name = "A0426", "Advanced life support, level 1"
		l.Why = append(l.Why, "advanced staff gave "+strings.Join(uniq(als), ", "))
	case emergency && medic && len(c.Exams) > 0 && c.Trip.Reason != nil && slices.Contains(a.ALSCalls, c.Trip.Reason.Code):
		l.HCPCS, l.Name = "A0427", "Advanced life support, level 1, emergency"
		l.Why = append(l.Why, "the call itself needed an advanced assessment, and an advanced crew made one")
		l.Evidence = append(l.Evidence, field("trip/dispatch_reason", c.Trip.Reason))
	case emergency:
		l.HCPCS, l.Name = "A0429", "Basic life support, emergency"
		l.Why = append(l.Why, "an emergency, and the chart lists no advanced care")
		if len(c.Exams) > 0 && c.Trip.Reason != nil && slices.Contains(a.ALSCalls, c.Trip.Reason.Code) {
			// The call needed an advanced assessment. Whether one was made hangs on who
			// was there, and a blank level is no proof that nobody was advanced.
			blank := []string{}
			for _, m := range c.Crew {
				if m.Level == nil {
					blank = append(blank, m.ID)
				}
			}
			if len(blank) > 0 || len(c.Crew) == 0 {
				l.Settled = false
				who := "the crew"
				if len(blank) > 0 {
					who = strings.Join(blank, " and ")
				}
				p.ask("level", fmt.Sprintf("The chart does not give a certification level for %s. What was it on that day?", who), []Evidence{field("trip/dispatch_reason", c.Trip.Reason)})
			}
		}
	default:
		l.HCPCS, l.Name = "A0428", "Basic life support"
		l.Why = append(l.Why, "not an emergency, and the chart lists no advanced care")
	}
	if c.Trip.Service == nil {
		l.Settled = false
		p.ask("level", "The chart does not say what kind of call this was. Was it an emergency?", nil)
	} else {
		l.Evidence = append(l.Evidence, field("trip/service_type", c.Trip.Service))
	}
	if len(unknown) > 0 && (l.HCPCS == "A0428" || l.HCPCS == "A0429") {
		l.Settled = false
		p.ask("level", fmt.Sprintf("Does the state reserve this for advanced staff: %s? The agency's lists do not say.", strings.Join(uniq(unknown), ", ")), nil)
	}
	if h := codes.HCPCS(l.HCPCS, c.ServiceDate); h.Row != nil {
		l.Title = h.Row.Title
	}
	// Care in the words that the chart's lists do not hold never raises the level.
	for _, f := range careWords(c.Narrative.Text) {
		if f.has(c) {
			continue
		}
		from, to := f.from, f.to
		p.ask("level", fmt.Sprintf("The crew wrote %q and the chart's lists do not show %s. Was it done, and by whom? The level here does not count it.", c.Narrative.Text[from:to], f.name), []Evidence{{"narrative/text", c.Narrative.Text[from:to], &from, &to}})
		l.Settled = false
	}
}

func uniq(l []string) (out []string) {
	for _, x := range l {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return
}

type careWord struct {
	name       string
	from, to   int
	treatments []string
	meds       bool
}

var care = []struct {
	name       string
	re         *regexp.Regexp
	treatments []string
	medicine   bool
}{
	{"an IV", regexp.MustCompile(`\b(?:\d\d ?(?:g|ga|gauge)\b[^.;]{0,30}\biv\b|iv (?:access|established|started|initiated|placed)|(?:started|established|placed|initiated|obtained) (?:an? )?(?:\d\d ?(?:g|ga|gauge) )?iv\b|saline lock)`), []string{"386358000", "431393006", "103744005", "425074000", "392247006", "430824005"}, true},
	{"a tube in the airway", regexp.MustCompile(`\b(?:intubated|successful(?:ly)? intubat\w+|et tube (?:placed|passed)|rsi (?:performed|done))\b`), []string{"429705000", "427753009", "424979004", "232674004", "450601000124103", "241689008", "450611000124100", "225718003", "243140006"}, false},
	{"a shock", regexp.MustCompile(`\b(?:(?:was |were )?(?:defibrillated|cardioverted)|shock(?:s|ed)? (?:was |were )?(?:given|delivered|at \d+)|defib(?:rillation)? at \d+)`), []string{"250980009", "450661000124102", "426220008"}, false},
	{"pacing", regexp.MustCompile(`\b(?:transcutaneous(?:ly)? pac(?:ing|ed)|tcp (?:initiated|started)|paced at \d+)`), []string{"18590009"}, false},
	{"a needle in the chest", regexp.MustCompile(`\b(?:needle (?:decompression|thoracostomy)|chest decompress\w+)\b`), []string{"182705007"}, false},
	{"a line into the bone", regexp.MustCompile(`\b(?:io (?:access|placed|established|started)|intraosseous)\b`), []string{"430824005"}, true},
	{"a heart tracing", regexp.MustCompile(`\b(?:12[- ]?lead|twelve[- ]lead)\b`), []string{"268400002", "29303009", "46825001", "23852006"}, false},
}

// careWords finds advanced care in the words, when the words say this crew did it.
func careWords(text string) (out []careWord) {
	t := lower(text)
	for _, st := range sentences(t) {
		sent := t[st.from:st.to]
		for _, x := range care {
			m := x.re.FindStringIndex(sent)
			if m == nil || use(sent, m[0], m[1], st.section) != Stated {
				continue
			}
			if cached(`\b(?:prior to (?:our |ems )?arrival|pta|(?:by|per) (?:the )?(?:fire|fd|first responders|er|ed|hospital|facility|staff|sending|rn|nurse)|already|had an?|existing|in place|attempted|unsuccessful|refused|removed|discontinued|d/c)\b`).MatchString(sent) {
				continue
			}
			out = append(out, careWord{x.name, st.from + m[0], st.from + m[1], x.treatments, x.medicine})
		}
	}
	return
}

func (w careWord) has(c *chart) bool {
	for _, t := range c.Treatments {
		if t.Procedure != nil && slices.Contains(w.treatments, t.Procedure.Code) {
			return true
		}
	}
	for _, m := range c.Medications {
		if w.meds && m.Route.is("9927023", "9927021", "9927069") {
			return true
		}
	}
	return false
}

// ---- miles and places ----

var milesRE = regexp.MustCompile(`\b(?:(?:total|loaded|transport(?:ed)?)(?: miles| mileage| of| for| was| is|:| approximately| approx\.?)* (\d{1,3}(?:\.\d)?)(?: (?:loaded )?mi(?:les?)?)?\b|(\d{1,3}(?:\.\d)?) (?:loaded|total|transport) miles?\b|(\d{1,3}(?:\.\d)?) miles? (?:loaded|transport\w*))`)

func (p *Proposal) miles(c *chart) {
	m := &Miles{Settled: true, Evidence: []Evidence{}}
	p.Miles = m
	if c.Miles == nil {
		m.Settled, m.Why = false, "the chart has no loaded miles"
		p.ask("miles", "The chart has no loaded miles. What did the odometer show at the pickup and at the destination?", nil)
	} else {
		n := int(math.Round(*c.Miles * 10))
		m.Tenths, m.Why = &n, "from the chart: "+strings.ReplaceAll(c.MilesFrom, "_", " ")
		m.Evidence = append(m.Evidence, Evidence{Where: "loaded_miles", Words: fmt.Sprintf("%.1f", *c.Miles)})
	}
	t := lower(c.Narrative.Text)
	for _, x := range milesRE.FindAllStringSubmatchIndex(t, -1) {
		g := 2
		for x[g] < 0 {
			g += 2
		}
		var said float64
		fmt.Sscanf(t[x[g]:x[g+1]], "%f", &said)
		if !strings.Contains(t[x[0]:x[1]], "mi") {
			continue
		}
		from, to := x[0], x[1]
		ev := Evidence{"narrative/text", c.Narrative.Text[from:to], &from, &to}
		if c.Miles == nil || math.Abs(said-*c.Miles) > 1 {
			if c.Miles != nil {
				m.Settled = false
				p.ask("miles", fmt.Sprintf("The chart has %.1f loaded miles and the crew wrote %q. Which is right?", *c.Miles, ev.Words), append(slices.Clone(m.Evidence), ev))
			}
		} else {
			m.Evidence = append(m.Evidence, ev)
		}
		break
	}
}

var (
	fromLetter = map[string]string{"Y92.23": "H", "Y92.531": "P", "Y92.532": "P", "Y92.1": "E", "Y92.09": "R", "Y92.03": "R", "Y92.02": "R", "Y92.0": "R"}
	toLetter   = map[string]string{"4221001": "R", "4221003": "H", "4221005": "H", "4221023": "H", "4221007": "P", "4221021": "P", "4221025": "J", "4221027": "D", "4221029": "E", "4221041": "N"}
	placeWords = []struct{ letter, words string }{
		{"J", `dialysis(?: center| clinic| unit)?|davita|fresenius|kidney center`}, {"N", `nursing home|nursing facility|snf|skilled nursing(?: facility)?|rehab(?:ilitation)?(?: center| facility)?|nh`}, {"E", `assisted living(?: facility)?|alf|group home`},
		{"H", `hospital|er|ed|emergency (?:room|department)|medical center|icu|cath lab`}, {"P", `(?:doctor|physician|md)(?:'s)? office|clinic`}, {"R", `(?:his |her |their |private |the )?(?:home|residence|house|apartment|apt)`},
	}
	toRE, fromRE []*regexp.Regexp
)

func init() {
	for _, w := range placeWords {
		toRE = append(toRE, regexp.MustCompile(`\b(?:transport(?:ed|ing)?|taken|transferred|returned|brought|moved)(?: \w+){0,5}? (?:back )?to (?:the |a |an )?(?:[a-z.']+ ){0,4}?(?:`+w.words+`)\b`))
		fromRE = append(fromRE, regexp.MustCompile(`\b(?:transport(?:ed|ing)?|taken|transferred|picked up|discharged)(?: \w+){0,5}? from (?:the |a |an )?(?:[a-z.']+ ){0,4}?(?:`+w.words+`)\b`))
	}
}

// dialysisName is a name that says what the place is.
var dialysisName = regexp.MustCompile(`\b(?:dialysis|davita|fresenius|kidney (?:center|care)|renal (?:center|care))\b`)

func (p *Proposal) places(c *chart, a Agency) {
	x := &Places{Settled: true, Evidence: []Evidence{}}
	p.Places = x
	home := func(name string) string {
		return fmt.Sprintf("Is %q a skilled nursing facility or a home that only looks after people?", name)
	}
	words := lower(c.Narrative.Text)
	// end finds the letter of one end of the trip. byChart is what the chart's own choice
	// gives, or nothing when a claim has no letter for it.
	end := func(t *coded, name, which, path, byChart string, nursing bool, re []*regexp.Regexp) string {
		if l, listed := a.known(name); l != "" {
			near := byChart == "" || byChart == l || nursing || strings.Contains("HGJ", byChart) && strings.Contains("HGJ", l) || strings.Contains("NER", byChart) && strings.Contains("NER", l) || strings.Contains("PDJ", byChart) && strings.Contains("PDJ", l) || byChart == "S"
			ev := Evidence{Where: "agency/places", Words: listed}
			if t != nil && !near {
				x.Settled = false
				p.ask("places", fmt.Sprintf("The chart says the %s was %q, and on the agency's list %q is %s. Which is right?", which, t.Label, listed, placeKinds[l]), []Evidence{field(path+"_type", t), ev})
				return byChart
			}
			x.Evidence = append(x.Evidence, ev)
			return l
		}
		switch {
		case t == nil:
			p.ask("places", fmt.Sprintf("The chart does not say what kind of place the %s was. What was it?", which), nil)
			return ""
		case nursing:
			p.ask("places", home(or(name, "the "+which)), []Evidence{field(path+"_type", t)})
			return ""
		case byChart != "":
			x.Evidence = append(x.Evidence, field(path+"_type", t))
			return byChart
		}
		// The chart's choice covers many kinds of place. A name or the crew's words may say.
		if m := dialysisName.FindString(lower(name)); m != "" {
			x.Evidence = append(x.Evidence, field(path+"_type", t), Evidence{Where: path + "_name", Words: name})
			return "J"
		}
		if m := re[0].FindStringIndex(words); m != nil {
			x.Evidence = append(x.Evidence, field(path+"_type", t), Evidence{"narrative/text", c.Narrative.Text[m[0]:m[1]], &m[0], &m[1]})
			return placeWords[0].letter
		}
		p.ask("places", fmt.Sprintf("The chart says the %s was %q, and a claim has no letter for that. What kind of place is %s?", which, t.Label, or(quoted(name), "it")), []Evidence{field(path+"_type", t)})
		return ""
	}
	from := ""
	if t := c.Transport.Pickup; t != nil && !t.is("Y92.538") { // "other ambulatory care" is a dialysis unit as often as not
		from = or(fromLetter[t.Code], "S") // the book's letter for the scene of an accident or sudden illness
	}
	x.Origin = end(c.Transport.Pickup, c.Transport.PickName, "pickup place", "transport/pickup", from, c.Transport.Pickup.is("Y92.12"), fromRE)
	to := ""
	if t := c.Transport.Dest; t != nil {
		to = toLetter[t.Code]
	}
	x.Destination = end(c.Transport.Dest, c.Transport.DestName, "destination", "transport/destination", to, c.Transport.Dest.is("4221033"), toRE)
	if x.Origin != "" && x.Destination != "" {
		x.Modifier = x.Origin + x.Destination
	} else {
		x.Settled = false
	}
	// The words should name the same kind of place.
	t := words
	check := func(re []*regexp.Regexp, letter, which string, chartSays *coded) {
		best := -1
		var at []int
		for i, r := range re {
			if m := r.FindStringIndex(t); m != nil && (at == nil || m[1]-m[0] < at[1]-at[0]) {
				best, at = i, m
			}
		}
		if best < 0 || letter == "" || chartSays == nil {
			return
		}
		said := placeWords[best].letter
		ev := Evidence{"narrative/text", c.Narrative.Text[at[0]:at[1]], &at[0], &at[1]}
		if said == letter || said == "N" && letter == "E" || said == "R" && (letter == "E" || letter == "N") || said == "J" && (letter == "H" || letter == "G") || said == "H" && letter == "G" || said == "P" && (letter == "J" || letter == "D") {
			x.Evidence = append(x.Evidence, ev)
			return
		}
		x.Settled = false
		p.ask("places", fmt.Sprintf("The chart says the %s was %q and the crew wrote %q. Which is right?", which, chartSays.Label, ev.Words), []Evidence{field("transport", chartSays), ev})
	}
	check(toRE, x.Destination, "destination", c.Transport.Dest)
	check(fromRE, x.Origin, "pickup place", c.Transport.Pickup)
}

func quoted(name string) string {
	if name == "" {
		return ""
	}
	return fmt.Sprintf("%q", name)
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ---- why an ambulance ----

func (p *Proposal) need(c *chart, all []found) {
	facts := map[string][]Evidence{}
	var walked []Evidence
	put := func(k string, e Evidence) { facts[k] = append(facts[k], e) }
	for _, x := range c.Exams {
		for _, y := range []struct {
			name, path string
			v          *coded
		}{{"cannot_sit", "exams/could_sit", x.Sit}, {"cannot_walk", "exams/could_walk", x.Walk}, {"cannot_get_up", "exams/could_stand", x.Stand}} {
			if y.v.is("no") {
				put(y.name, field(y.path, y.v))
			}
		}
		if x.Walk.is("yes_alone") {
			walked = append(walked, field("exams/could_walk", x.Walk))
		}
	}
	if c.Transport.Moved.is("9909013", "9909007", "9909003") {
		put("moved_by_stretcher", field("transport/moved_to_ambulance", c.Transport.Moved))
	} else if c.Transport.Moved.is("9909001") {
		walked = append(walked, field("transport/moved_to_ambulance", c.Transport.Moved))
	}
	for _, f := range all {
		if f.kind == status && f.ID == "bed_confined" && f.Use != Denied && f.Use != Someone && f.Use != Advice {
			put("bed_confined_in_words", f.proof())
		}
		if f.kind != necessity || f.Use != Stated {
			continue
		}
		if f.ID == "walked" {
			walked = append(walked, f.proof())
		} else {
			put(f.ID, f.proof())
		}
	}
	keys := make([]string, 0, len(facts))
	for k := range facts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		p.Need = append(p.Need, Need{k, facts[k][:min(4, len(facts[k]))]})
	}
	if cannot := append(slices.Clone(facts["cannot_walk"]), facts["bed_confined_in_words"]...); len(walked) > 0 && len(cannot) > 0 {
		p.ask("need", "One place says the patient could not walk or stayed in bed, and another says they walked. Which is right?", []Evidence{cannot[0], walked[0]})
	}
}

// Find looks a diagnosis code up by everyday words. What the word list knows
// comes first, such as "bed sore on left heel", then the official index.
func Find(words, day string, most int) []codes.Hit {
	out := []codes.Hit{}
	add := func(code, matched string) {
		c, ok := onDay(code, day)
		if !ok || slices.ContainsFunc(out, func(h codes.Hit) bool { return h.Code == c }) {
			return
		}
		out = append(out, codes.Hit{Row: *codes.Diagnosis(c, day).Row, Matched: matched})
	}
	for _, m := range Read(words) {
		if m.Code != "" {
			add(m.Code, m.Words)
		}
	}
	for _, h := range codes.Search(words, day, most) {
		if len(out) < most && !slices.ContainsFunc(out, func(x codes.Hit) bool { return x.Code == h.Code }) {
			out = append(out, h)
		}
	}
	return out
}
