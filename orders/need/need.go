// Package need knows the rules: which vehicle a patient's answers speak for, which certification
// Medicare wants for a ride, who may sign it and until when. It keeps nothing and asks nobody.
//
// It never says beforehand which answer leads to an ambulance, and never fills one in.
package need

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Law is where a rule is written.
type Law struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// The sources. The regulation is 42 CFR 410.40; CMS explains it on the second page.
var (
	Rule   = Law{"42 CFR 410.40", "https://www.ecfr.gov/current/title-42/section-410.40"}
	Tips   = Law{"CMS, Provider Compliance Tips: Ambulance Services", "https://www.cms.gov/training-education/medicare-learning-networkr-mln/compliance/medicare-provider-compliance-tips/ambulance-services"}
	Manual = Law{"Medicare Program Integrity Manual, chapter 3, 3.3.2.4", "https://www.cms.gov/files/document/r12633pi.pdf"}
)

// Need is something a patient needs on the way.
type Need struct {
	Key, Words string
	Level      string // the least level of care it takes
	NoSeat     bool   // somebody with this cannot also sit in a wheelchair the whole way
	Weak       bool   // by itself it leaves open whether another way to ride is safe
}

// Needs in the order people see them. The words are plain, and say nothing about what follows from them.
var Needs = []Need{
	{"oxygen", "Oxygen that somebody else has to watch or adjust", "BLS", false, false},
	{"airway", "Suction, or somebody watching that they can breathe", "BLS", false, false},
	{"vent", "A ventilator", "CCT", false, false},
	{"monitor", "A heart monitor", "ALS", false, false},
	{"iv", "An IV that is running", "ALS", false, false},
	{"drip", "Medicine from a pump that a nurse has to watch", "CCT", false, false},
	{"watch", "Somebody watching, so that they do not hurt themselves or others", "BLS", false, false},
	{"isolation", "To be kept apart from others because of an infection", "BLS", false, true},
	{"still", "To lie still because of a broken bone or their back", "BLS", true, false},
	{"wound", "To stay off a wound they cannot sit on", "BLS", true, false},
	{"stiff", "Room for arms, legs or a neck that do not bend", "BLS", false, true},
	{"pain", "Strong pain medicine or care because moving hurts", "BLS", false, true},
}

func needOf(key string) (Need, bool) {
	i := slices.IndexFunc(Needs, func(n Need) bool { return n.Key == key })
	if i < 0 {
		return Need{}, false
	}
	return Needs[i], true
}

// Answers are what the person who orders knows about the patient today.
type Answers struct {
	Emergency bool     `json:"emergency"`
	Sit       string   `json:"sit"`  // can sit in a wheelchair the whole way: yes, no, unsure
	Up        string   `json:"up"`   // gets out of bed without help
	Walk      string   `json:"walk"` // can walk
	Needs     []string `json:"needs"`
	Why       string   `json:"why"`       // the condition, in their own words
	Lives     string   `json:"lives"`     // where the patient lives: here, home, elsewhere
	Inpatient bool     `json:"inpatient"` // is in this hospital and comes back to the same bed
	Weight    int      `json:"weight_lb"`
}

// Check says what keeps answers from being used, in words for the person who gave them.
func (a *Answers) Check() (out []string) {
	for _, x := range [][2]string{{a.Sit, "Say whether the patient can sit in a wheelchair the whole way."}, {a.Up, "Say whether the patient gets out of bed without help."}, {a.Walk, "Say whether the patient can walk."}} {
		if x[0] != "yes" && x[0] != "no" && x[0] != "unsure" {
			out = append(out, x[1])
		}
	}
	for _, n := range a.Needs {
		if _, ok := needOf(n); !ok {
			out = append(out, fmt.Sprintf("We do not know the need %q.", n))
		}
	}
	if a.Lives != "here" && a.Lives != "home" && a.Lives != "elsewhere" {
		out = append(out, "Say where the patient lives.")
	}
	if a.Weight < 0 || a.Weight > 1500 {
		out = append(out, "The weight must be up to 1,500 pounds.")
	}
	if words(a.Why) < 5 {
		out = append(out, "Describe the patient's condition in a sentence or two. Medicare wants to know what is wrong and why it matters for this ride.")
	}
	return out
}

// words counts words that say something. "Per facility" or "dialysis dialysis" is not a description.
func words(s string) int {
	seen := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r > 127) }) {
		seen[w] = true
	}
	return len(seen)
}

// Has says whether a need was ticked.
func (a *Answers) Has(key string) bool { return slices.Contains(a.Needs, key) }

// Confined is Medicare's bed-confined: all three at once.
func (a *Answers) Confined() bool { return a.Up == "no" && a.Walk == "no" && a.Sit == "no" }

// The vehicles an answer can speak for.
const (
	Ambulance = "ambulance"
	Van       = "van"  // a wheelchair van
	Ask       = "ask"  // the answers do not fit together, or do not say enough
	Call      = "call" // an emergency is not ordered on a page
)

// Advice is what the answers speak for. A person at the ambulance service decides.
type Advice struct {
	Vehicle string   `json:"vehicle"`
	Level   string   `json:"level"` // WC, BLS, ALS or CCT
	Say     []string `json:"say"`
	Unclear []string `json:"unclear"`
	// Medicare says how likely it is that Medicare pays: likely, doubtful, no.
	Medicare string `json:"medicare"`
	Because  string `json:"because"`
	Laws     []Law  `json:"laws"`
}

var rank = map[string]int{"BLS": 1, "ALS": 2, "CCT": 3}

// Advise reads the answers. to is the kind of place the patient goes to.
func Advise(a *Answers, to string) *Advice {
	d := &Advice{Say: []string{}, Unclear: []string{}, Laws: []Law{Rule, Tips}}
	if a.Emergency {
		d.Vehicle, d.Say = Call, append(d.Say, "Do not wait for this page. Call now.")
		return d
	}
	level := "BLS"
	for _, k := range a.Needs {
		n, _ := needOf(k)
		if rank[n.Level] > rank[level] {
			level = n.Level
		}
		if n.NoSeat && a.Sit == "yes" {
			d.Unclear = append(d.Unclear, fmt.Sprintf("You said the patient can sit in a wheelchair the whole way, and also needs this: %s. Which is right?", strings.ToLower(n.Words[:1])+n.Words[1:]))
		}
	}
	if a.Sit == "unsure" || a.Up == "unsure" || a.Walk == "unsure" {
		d.Unclear = append(d.Unclear, "One of the first three questions is answered with \"not sure\". Ask the nurse who knows the patient today.")
	}
	if a.Walk == "yes" && a.Up == "no" && a.Sit == "no" {
		d.Unclear = append(d.Unclear, "You said the patient can walk, but can neither sit nor get up alone. Which is right?")
	}
	if a.Sit == "no" && (a.Up == "yes" || a.Walk == "yes") && len(a.Needs) == 0 {
		d.Unclear = append(d.Unclear, "The patient gets up or walks, and still cannot sit in a wheelchair. What keeps them from sitting?")
	}
	if len(d.Unclear) > 0 {
		d.Vehicle, d.Level, d.Medicare = Ask, level, "doubtful"
		return d
	}
	if a.Sit == "yes" && len(a.Needs) == 0 {
		d.Vehicle, d.Level, d.Medicare = Van, "WC", "no"
		d.Say = append(d.Say, "By these answers a wheelchair van is enough. Medicare does not pay for an ambulance then, and it does not pay for the van.")
		d.Because = "The patient can sit in a wheelchair and needs nothing on the way."
		return d
	}
	d.Vehicle, d.Level = Ambulance, level
	switch {
	case !Covered(to):
		d.Medicare, d.Because = "no", "Medicare pays only for rides to certain places, and a doctor's office or clinic is not one of them."
	case a.Confined():
		d.Medicare, d.Because = "likely", "The patient cannot get up without help, cannot walk and cannot sit in a wheelchair, and you say why other ways to ride are not safe."
	case slices.ContainsFunc(a.Needs, func(k string) bool { n, _ := needOf(k); return !n.Weak }):
		d.Medicare, d.Because = "likely", "The patient needs care on the way that only an ambulance has."
	default:
		// An infection, stiff limbs or pain, and the patient is not confined to bed. That is for a person to judge.
		d.Medicare, d.Because = "doubtful", "What you ticked does not show by itself that riding in another way would be unsafe."
	}
	if d.Medicare != "likely" {
		d.Say = append(d.Say, d.Because+" Somebody else may have to pay for this ride. Tell the patient or the family before it.")
	}
	if a.Inpatient {
		d.Say = append(d.Say, "The patient stays in your hospital and comes back to the same bed. Rides like this are usually part of what the hospital is paid for the stay, so the hospital pays.")
		if d.Medicare == "likely" {
			d.Medicare = "no"
		}
	}
	return d
}

// Covered says whether Medicare pays for rides to this kind of place at all.
func Covered(kind string) bool {
	return slices.Contains([]string{"hospital", "nursing_home", "dialysis", "home"}, kind)
}

// Repeating says whether round trips on these days are what Medicare calls repetitive: three or
// more in ten days, or at least one a week for three weeks. days are dates of the way out.
func Repeating(days []string) bool {
	var l []time.Time
	for _, d := range days {
		if t, err := time.Parse(time.DateOnly, d); err == nil {
			l = append(l, t)
		}
	}
	slices.SortFunc(l, time.Time.Compare)
	for i, first := range l {
		if i+2 < len(l) && l[i+2].Sub(first) < 10*24*time.Hour {
			return true
		}
		weeks := map[int]bool{}
		for _, t := range l[i:] {
			if w := int(t.Sub(first).Hours()/24) / 7; w < 3 {
				weeks[w] = true
			}
		}
		if len(weeks) == 3 {
			return true
		}
	}
	return false
}

// Credentials are the letters behind a signer's name.
var Credentials = []struct{ Key, Words string }{{"MD", "Physician (MD)"}, {"DO", "Physician (DO)"}, {"NP", "Nurse practitioner"}, {"PA", "Physician assistant"}, {"CNS", "Clinical nurse specialist"}, {"RN", "Registered nurse"}, {"LPN", "Licensed practical or vocational nurse"}, {"SW", "Social worker"}, {"CM", "Case manager"}, {"DP", "Discharge planner"}}

// Physician says whether these letters are a physician's.
func Physician(credential string) bool { return credential == "MD" || credential == "DO" }

// Known says whether we know these letters.
func Known(credential string) bool {
	return slices.ContainsFunc(Credentials, func(c struct{ Key, Words string }) bool { return c.Key == credential })
}

// Paper is what a ride needs signed.
type Paper struct {
	Needed    bool   `json:"needed"`
	Physician bool   `json:"physician_only"` // only the attending physician may sign
	Before    bool   `json:"before"`         // it has to be signed before the ride
	Why       string `json:"why"`
	Laws      []Law  `json:"laws"`
}

// PaperFor says it for one ride. level is what was ordered, lives where the patient lives.
func PaperFor(level, lives string, inpatient, repeating bool) Paper {
	p := Paper{Laws: []Law{Rule, Tips}}
	switch {
	case level == "WC":
		p.Why = "A wheelchair van needs no certification."
	case repeating:
		p.Needed, p.Physician, p.Before = true, true, true
		p.Why = "The patient rides again and again. Medicare then wants the attending physician's own signature, before the ride and not more than 60 days old."
	case lives == "home" && !inpatient:
		p.Why = "The patient lives at home and is not under a physician's direct care here, so Medicare asks for no certification."
	default:
		p.Needed = true
		p.Why = "Medicare wants a signed certification within 48 hours after the ride. Before the ride is best."
	}
	return p
}

// Signer is who signs, and what they say about themselves.
type Signer struct {
	Name       string `json:"name"`
	Credential string `json:"credential"`
	Employer   string `json:"employer"`          // facility or physician: whom they work for
	FirstHand  bool   `json:"first_hand"`        // knows the patient's condition first hand, at the time of the order
	WhyNot     string `json:"why_not_physician"` // why the attending physician's signature could not be had
	Physician  string `json:"physician_name"`    // the attending physician
}

// MaySign says why somebody may not sign this paper at this moment, or nothing.
// done is when the ride ended, zero while it has not.
func MaySign(p Paper, s Signer, now, ride, done time.Time) string {
	switch {
	case !p.Needed:
		return "This ride needs no certification."
	case !Known(s.Credential):
		return "Only a physician, a nurse practitioner, physician assistant, clinical nurse specialist, nurse, social worker, case manager or discharge planner may sign."
	case p.Physician && !Physician(s.Credential):
		return "For rides that repeat only the attending physician may sign."
	case p.Before && !done.IsZero():
		return "For rides that repeat it has to be signed before the ride, and the ride is over."
	case Physician(s.Credential):
		return ""
	case s.Employer != "facility" && s.Employer != "physician":
		return "Only somebody who works for this facility or for the attending physician may sign."
	case !s.FirstHand:
		return "Only somebody who knows the patient's condition first hand may sign."
	case words(s.WhyNot) < 2:
		return "Say why the attending physician cannot sign."
	case words(s.Physician) < 1:
		return "Name the attending physician."
	}
	return ""
}

// Late is how a signature after the ride stands.
type Late struct {
	Hours int    // since the ride ended
	Say   string // empty when it is in time
}

// Lateness says it for a signature at one moment.
func Lateness(s Signer, at, done time.Time) Late {
	if done.IsZero() || !at.After(done) {
		return Late{}
	}
	h := int(at.Sub(done).Hours())
	l := Late{Hours: h}
	switch {
	case at.Sub(done) > 21*24*time.Hour:
		l.Say = "It was signed more than 21 days after the ride. The proof of every try has to go with the claim."
	case at.Sub(done) > 48*time.Hour && Physician(s.Credential):
		l.Say = "It was signed more than 48 hours after the ride. A person has to look before a claim goes out."
	case at.Sub(done) > 48*time.Hour:
		l.Say = "It was signed more than 48 hours after the ride, by somebody other than the physician. The try to reach the physician has to be on file."
	}
	return l
}

// Good says until which day a signature covers rides: 60 days for a physician's on repeating rides, else only the ride itself.
func Good(p Paper, signed, lastRide string) string {
	if !p.Physician {
		return lastRide
	}
	t, _ := time.Parse(time.DateOnly, signed)
	return t.AddDate(0, 0, 60).Format(time.DateOnly)
}

// Tries are the days after a ride on which we ask again for a missing signature. The last one goes by
// certified mail, because Medicare takes the signed receipt as proof that we asked.
var Tries = []struct {
	After time.Duration
	Mail  bool
}{{20 * time.Hour, false}, {44 * time.Hour, false}, {5 * 24 * time.Hour, false}, {9 * 24 * time.Hour, true}, {15 * 24 * time.Hour, false}}

// Facts are what goes into a certification besides the answers.
type Facts struct {
	Patient, Born string
	From, To      string
	When          string // the day, or the days when it repeats
	By, ByRole    string // who answered
	Facility      string
	Answered      string // the day
}

// Text writes the certification. Every sentence is an answer somebody gave, and nothing is added to it.
func Text(a *Answers, f *Facts, p Paper) string {
	yes := map[string]string{"yes": "can", "no": "cannot"}
	var b strings.Builder
	fmt.Fprintf(&b, "Patient: %s, born %s\nRide: from %s to %s, %s\n\n", f.Patient, written(f.Born), f.From, f.To, f.When)
	fmt.Fprintf(&b, "On %s, %s (%s) at %s answered these questions about the patient:\n", written(f.Answered), f.By, f.ByRole, f.Facility)
	fmt.Fprintf(&b, "- The patient %s get out of bed without help.\n", yes[a.Up])
	fmt.Fprintf(&b, "- The patient %s walk.\n", yes[a.Walk])
	fmt.Fprintf(&b, "- The patient %s sit in a wheelchair the whole way.\n", yes[a.Sit])
	if len(a.Needs) > 0 {
		fmt.Fprintf(&b, "- On the way the patient needs:\n")
		for _, n := range Needs {
			if a.Has(n.Key) {
				fmt.Fprintf(&b, "  - %s\n", n.Words)
			}
		}
	}
	fmt.Fprintf(&b, "- In their own words: \"%s\"\n\n", strings.Join(strings.Fields(a.Why), " "))
	b.WriteString("I certify that this is right, that riding in any other way would endanger the patient's health because of the condition above, and that the patient needs an ambulance for this ride.")
	if p.Physician {
		b.WriteString(" I am the patient's attending physician. This certification covers the rides above for up to 60 days after I sign it.")
	}
	return b.String()
}

func written(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return d
	}
	return t.Format("January 2, 2006")
}

// Oath is what somebody who is not a physician adds about themselves.
func Oath(s Signer) string {
	if Physician(s.Credential) {
		return ""
	}
	who := "this facility"
	if s.Employer == "physician" {
		who = "the attending physician"
	}
	return fmt.Sprintf("I work for %s and know the patient's condition first hand. The attending physician, %s, could not sign: %s", who, strings.TrimSpace(s.Physician), strings.TrimSpace(s.WhyNot))
}

// Same says whether two sets of answers describe the patient alike, so that a signature for one still fits the other.
func Same(a, b *Answers) bool {
	x, y := slices.Sorted(slices.Values(a.Needs)), slices.Sorted(slices.Values(b.Needs))
	return a.Sit == b.Sit && a.Up == b.Up && a.Walk == b.Walk && slices.Equal(x, y) && strings.EqualFold(strings.Join(strings.Fields(a.Why), " "), strings.Join(strings.Fields(b.Why), " "))
}
