// Package coding reads a finished chart, the crew's own words included, and
// proposes diagnosis codes, level of service, miles and places. Every proposal
// carries the exact words or fields it rests on. It never raises a level on
// words alone, never codes what a crew only suspected, and hands what it cannot
// settle to a person.
package coding

import (
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Use says how the words speak about a thing they mention.
type Use string

const (
	Stated     Use = "stated"        // it is so
	Denied     Use = "denied"        // it is not so
	Past       Use = "history"       // it was so, or is a lasting condition
	Possible   Use = "only_possible" // someone suspects it
	Someone    Use = "someone_else"  // it is about another person
	Dispatched Use = "dispatch"      // what the caller or dispatch said, before the crew saw anyone
	Advice     Use = "advice"        // a warning or an instruction, not a finding
	Listed     Use = "list"          // a name in a list of allergies or medicines
)

// Mention is one thing found in the crew's words, with its exact place.
// text[From:To] gives the words.
type Mention struct {
	ID    string `json:"id"`
	Words string `json:"words"`
	From  int    `json:"from"`
	To    int    `json:"to"`
	Use   Use    `json:"use"`
	Side  string `json:"side,omitempty"`
	Code  string `json:"code,omitempty"`

	kind    kind
	rank    int
	hint    string
	what    string // for a part of the body: pain, injury, fracture, cut
	part    string
	section string
	chief   bool // the reason the patient gave, or the reason for the trip
	sure    bool // a diagnosis someone other than the crew made
}

// lower keeps every byte in its place, so positions still fit the original.
func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		} else if c == '\t' || c == '\r' {
			b[i] = ' '
		}
	}
	// A curly apostrophe is three bytes. A plain one and two that match nothing keep the length.
	return strings.NewReplacer("\u2019", "'\x01\x01", "\u2018", "'\x01\x01").Replace(string(b))
}

type stretch struct {
	from, to int
	section  string
}

var (
	heads = regexp.MustCompile(`(?m)(?:^|[\n.;]\s*|\s{2,})(c/c|cc|chief complaint|complaint|hpi|history of (?:present|the present) (?:illness|injury)|present illness|hx|pmhx?|medical (?:hx|history)|past (?:medical )?(?:hx|history)|history|allerg(?:y|ies)|nka|meds?|(?:home |current )?medications?|exam|pe|physical(?: exam)?|assessment|(?:secondary|primary) (?:assessment|survey)|rx|tx|treatments?|interventions?|plan|transport|dispatch(?: info(?:rmation)?)?|scene|arrival|disposition|impression|subjective|objective|[schartope])\s*[:\-](?:\s|$)`)
	// A full stop ends a sentence unless it belongs to a short form or a number.
	ends  = regexp.MustCompile(`[.!?]+(?:\s+|$)|\n+|;\s*`)
	short = regexp.MustCompile(`(?:\b(?:dr|mr|mrs|ms|st|pt|approx|lt|rt|vs|hx|dx|abd|temp|resp|ext|min|hr|hrs|yr|yrs|no|inc|sr|jr|ft|lb|lbs|e\.g|i\.e|y\.o|a\.m|p\.m)|\d)\.$`)
)

func sectionOf(h string) string {
	switch {
	case slices.Contains([]string{"cc", "c/c", "chief complaint", "complaint", "c", "s", "subjective"}, h), strings.HasPrefix(h, "hpi"), strings.Contains(h, "present"):
		return "complaint"
	case strings.HasPrefix(h, "allerg"), h == "nka":
		return "allergies"
	case strings.Contains(h, "medication"), h == "med", h == "meds":
		return "medicines"
	case h == "hx", strings.HasPrefix(h, "pmh"), strings.HasPrefix(h, "medical h"), strings.HasPrefix(h, "past"), h == "history":
		return "history"
	case strings.HasPrefix(h, "dispatch"):
		return "dispatch"
	case h == "assessment", h == "impression", h == "exam", h == "pe", h == "o", h == "objective", strings.HasPrefix(h, "physical"), strings.Contains(h, "survey"), strings.Contains(h, "assessment"):
		return "exam"
	case h == "rx", h == "tx", strings.HasPrefix(h, "treat"), strings.HasPrefix(h, "interv"), h == "plan", h == "p", h == "r":
		return "treatment"
	}
	return "" // H, A and T mean different things in different formats, so they say nothing
}

// sentences cuts text into sentences and remembers which section each is in.
func sentences(t string) []stretch {
	var cuts [][2]int
	for _, m := range ends.FindAllStringIndex(t, -1) {
		if t[m[0]] == '.' && !strings.Contains(t[m[0]:m[1]], "\n") && short.MatchString(t[max(0, m[0]-8):m[0]+1]) && m[1] < len(t) {
			// "Dr. Smith", "5.2" and "pt. states" go on; "BP 120. He" does not.
			prev := t[m[0]-1]
			if prev < '0' || prev > '9' {
				continue
			}
		}
		cuts = append(cuts, [2]int{m[0], m[1]})
	}
	section := map[int]string{}
	starts := []int{}
	for _, m := range heads.FindAllStringSubmatchIndex(t, -1) {
		h := t[m[2]:m[3]]
		if len(h) == 1 && m[2] > 0 && t[m[2]-1] != '\n' { // a lone letter is a heading only at the start of a line
			continue
		}
		section[m[2]] = sectionOf(h)
		starts = append(starts, m[2])
	}
	var out []stretch
	at, now := 0, ""
	put := func(from, to int) {
		for from < to && t[from] == ' ' {
			from++
		}
		if from < to {
			out = append(out, stretch{from, to, now})
		}
	}
	for len(cuts) > 0 || len(starts) > 0 {
		if len(starts) > 0 && (len(cuts) == 0 || starts[0] <= cuts[0][0]) {
			put(at, starts[0])
			at, now = starts[0], section[starts[0]]
			starts = starts[1:]
			continue
		}
		if cuts[0][0] >= at {
			put(at, cuts[0][0])
			at = cuts[0][1]
			if strings.Count(t[cuts[0][0]:cuts[0][1]], "\n") > 1 { // an empty line ends a section
				now = ""
			}
		}
		cuts = cuts[1:]
	}
	put(at, len(t))
	return out
}

// ---- how a thing is spoken about ----

type cue struct {
	use  Use
	re   *regexp.Regexp
	stop *regexp.Regexp // words that end what the cue covers
}

const (
	who     = `(?:pt\.?|patient|he|she|they|family|staff|wife|husband|son|daughter|nurse|rn|ems|crew|medic|we|i)`
	speaks  = `(?:reports?|reported|states?|stated|says|said|complain(?:s|ed|ing)?|c/o|admits?|endorses?|advises?|advised|presents?|presented|describes?)`
	newTurn = `\bbut\b|\bhowever\b|\balthough\b|\bthough\b|\bexcept\b|\bother than\b|\bapart from\b|\baside from\b|\bbesides\b|\bwho\b|\buntil\b|\bwhich\b|\bbecause\b|\bsecondary to\b|\bdue to\b`
)

var cues = []cue{
	{Denied, regexp.MustCompile(`\b(?:den(?:ies|ied|ying)|negative for|neg\.? for|no (?:complaints?|c/o|signs?|s/s|evidence|indications?|reports?|hx|history|obvious|apparent|visible) (?:of )?|did not (?:have|report|complain of)|does not (?:have|report|complain of)|doesn't have|didn't have|free of|absence of|absent|rul(?:ed|es) out|never (?:had|lost)|(?:no|without) (?:any )?|w/o|nor|neither|non)(?:\b|\s|$)|(?:^|\s)\(-\)|(?:^|\s)-(?:ve )?(?:\b)`),
		regexp.MustCompile(newTurn + `|\b(?:and|,)\s*` + who + `\b|\b` + who + ` (?:is|was|has|had|does|did|appears?|` + speaks + `)\b|\b(?:c/o|complain\w*|positive for|admits?|found|noted to (?:have|be)|with (?:a |an |some )?(?:pain|deform|swell|obvious))\b|\b(?:is|was) (?:noted|present|found|observed)\b|:|\(\+\)`)},
	{Denied, regexp.MustCompile(`\b(?:is|was|are|were|does|do|did|has|had|have|but|and)(?:n't| not)|\bnot(?: currently| actively| really| at all)?\b`), // "he is not short of breath": reaches three words
		regexp.MustCompile(newTurn + `|[,:]|(?:\S+\s+){3,}\S*|\b(?:sure|only|just|mean|meant|intend\w*|try\w*|change|improve\w*|better|relie\w*|know|remember|recall|want|follow|taking|take|taken|eaten|respond\w*)\b`)},
	{Past, regexp.MustCompile(`\b(?:(?:medical |past |past medical |significant |extensive |long |known |prior |previous )*(?:history|hx|h/o|pmhx?)(?: (?:of|includes?|including|significant for|positive for|is|:))?|previous(?:ly)?|prior|in the past|had an? (?:old|previous|prior)|old|(?:recent(?:ly)?|previous(?:ly)?|last|prior|after|following) (?:\w+ ){0,2}?(?:hospitali[sz](?:ation|ed)|admitted|admission|discharged?) (?:\w+ ){0,6}?(?:for|with|after)|discharged (?:\w+ ){0,8}?(?:after|following)|(?:seen|treated) (?:\w+ ){0,3}?for|status[- ]post|s/p|years? ago|last (?:year|month))(?:\b|\s|$)`),
		regexp.MustCompile(newTurn + `|\b(?:presents?|presenting|complain\w*|c/o|chief complaint|called|calling|now|today|tonight|currently|found|is being|being transported|new onset|new|acute|denies|denied|states?|reports?|fell|this (?:morning|afternoon|evening)|for the (?:past|last))\b`)},
	{Possible, regexp.MustCompile(`\b(?:poss(?:ible|ibly)?|probabl[ey]|suspect(?:ed|s|ing)?|suspicion of|r/o|rule[- ]?out|ruling out|concern(?:s|ed)? (?:for|of|about)|consistent with|questionable|could be|may (?:have|be)|might (?:have|be)|likely|unlikely|versus|vs\.?|differential|thinks? (?:it|he|she|they)|believes? (?:it|he|she|they)|worried (?:about|it)|potential(?:ly)?|appears to (?:be|have)|if (?:it|this) is)(?:\b|\s|$)|\?\s*$|\?(?:[a-z])`),
		regexp.MustCompile(newTurn + `|\b(?:complain\w*|c/o|with|found|states?|reports?|and (?:has|is|was))\b|,`)},
	{Someone, regexp.MustCompile(`\b(?:(?:his|her|their|the|a|pt'?s|patient'?s|other) )?(?:wife|husband|spouse|son|daughter|mother|father|mom|dad|brother|sister|roommate|room mate|neighbor|friend|driver|passenger|bystander|caregiver|other (?:patient|driver|person|occupant)|family (?:history|hx)|(?:mother|father|brother|sister) (?:died|passed))(?:'s)?(?: (?:also|recently|just|who))* (?:is|was|has|had|have|of|died of|passed from|passed away from|suffers?|suffered|complain\w*|tested|with|got|been)\b`),
		regexp.MustCompile(newTurn + `|\b(?:pt\.?|patient|he|she) (?:is|was|has|had|` + speaks + `)\b|\b(?:called|states?|stated|reports?|reported|says|said|found|noticed|witnessed|heard|saw)\b`)},
	{Dispatched, regexp.MustCompile(`\b(?:dispatched|toned(?: out)?|paged(?: out)?|call(?:ed)? out|responded|sent|en ?route|called|activated|requested) (?:\w+ ){0,8}?(?:for|as|to)(?: an?| the| report of)?\b|\b(?:in reference to|reference|reported as|call (?:came in|type)|caller (?:reports?|states?|said))\b`),
		regexp.MustCompile(`\b(?:upon|on) (?:our )?arrival\b|\bu/a\b|\bfound\b|\b(?:c/o|complain\w*|with|w/)\b|\b(?:pt\.?|patient|he|she) (?:is|was|has|had|` + speaks + `)\b|\bwho (?:is|was|has|` + speaks + `)`)},
	{Advice, regexp.MustCompile(`\b(?:if (?:he|she|they|pt|patient|symptoms?|any|the|you|it)\b[^.]*?|call (?:911|back|ems) (?:if|for)|return (?:if|for|of)|(?:advised|instructed|educated|warned|informed|told|explained) (?:\w+ ){0,3}?(?:of|about|that|on|to)(?: the)?(?: risks?)?|risks? (?:of|for|including|include|such as)|(?:to |watch |monitor(?:ed|ing)? |assess(?:ed)? |observe(?:d)? |alert )for|to (?:prevent|avoid|reduce)|in case (?:of)?|precautions?|could (?:lead to|cause|result in)|including but not limited to|protocol)(?:\b|\s|$)`),
		regexp.MustCompile(newTurn + `|\b` + who + ` (?:is|was|has|had|` + speaks + `)\b|\bc/o\b`)},
}

var (
	// "no relief of chest pain" and the like still say the thing is there.
	stillThere = regexp.MustCompile(`\b(?:no|not|without|never|did not) (?:\w+ )?(?:relie(?:f|ve|ved)|change|improvement|better|longer able|longer|only|resolution|resolve[ds]?|full resolution|help(?:ed)?|worse|just|sure)\b[^,]*$`)
	// After the words: "chest pain denied", "fever: none", "SOB (-)".
	afterNo    = regexp.MustCompile(`^\s*(?:[:=\-]\s*(?:no|none|neg(?:ative)?|denie[sd]|nil)\b|(?:(?:is|was|are|were) )?(?:denied|absent|negative|not (?:present|noted|observed|found|seen)|ruled out)\b|\(-\)|\?*:\s*n\b)`)
	afterMaybe = regexp.MustCompile(`^\s*(?:\?+|(?:is |was )?(?:suspected|possible|likely|questionable|vs\b|versus\b|not confirmed))`)
	longAgo    = regexp.MustCompile(`^[^.;]{0,30}?\b(?:\d+|several|many|a few|two|three|four|five|ten) (?:years?|yrs?|months?) ago\b|^\s*(?:x|times|for|since) ?(?:\d+|many|several) (?:years?|yrs?)\b|^\s*(?:in|since) (?:19|20)\d\d\b|^ last (?:year|month|week)\b|^ (?:earlier in|earlier this) (?:the )?week\b`)
	chiefCue   = regexp.MustCompile(`\b(?:c/o|cc|c/c|chief complaint(?: of| is| was)?|complain(?:s|ed|ing|t)?(?: of| is| was)?|presents? with|presenting with|(?:being )?transported (?:\w+ )?(?:to \w+(?: \w+){0,4} )?(?:for|due to|secondary to)|(?:transport|transfer|admitted|admission|evaluation|treatment|eval|care) (?:for|of|due to|secondary to)|reason for (?:transport|transfer|call)(?: is| was)?|because of|due to|secondary to|diagnos(?:ed|is)(?: with| of)?|dx(?: with| of)?:?)[^.;]*$`)
	madeCue    = regexp.MustCompile(`\b(?:diagnos(?:ed|is)|dx|confirmed|per (?:[\w']+ ){0,3}?(?:x-?ray|ct|mri|imaging|facility|staff|rn|lvn|lpn|nurse|md|np|pa|doctor|physician|report|paperwork|discharge)|x-?rays?|ct(?: scan)?|mri|imaging|known|admi(?:tted|ssion) (?:for|with)|being treated for|treated for|hospitalized (?:for|with)|er (?:md|physician)|discharge(?:d)? (?:diagnosis|with)|(?:transfer|txfr|tx) (?:to|from|for)|(?:md|physician|doctor|facility|er|ed|hospital) (?:states?|reports?|says|said|dx|diagnosed))\b`)
)

// use works out how a thing at [s,e) of a sentence is spoken about.
func use(sent string, s, e int, section string) Use {
	switch section {
	case "allergies", "medicines":
		return Listed
	}
	before, after := sent[:s], sent[e:]
	if afterNo.MatchString(after) {
		return Denied
	}
	found := map[Use]bool{}
	for _, c := range cues {
		for _, m := range c.re.FindAllStringIndex(before, -1) {
			between := before[m[1]:]
			if c.use == Denied {
				w := strings.TrimSpace(before[m[0]:m[1]])
				if stillThere.MatchString(before[m[0]:]) {
					continue
				}
				if (w == "non" || w == "-") && strings.TrimSpace(between) != "" {
					continue
				}
				if w == "no" || w == "without" || w == "w/o" {
					// "No trauma noted, left leg shortened": a new piece with its own verb is a new thought.
					if i := strings.LastIndexByte(between, ','); i >= 0 && ownVerb.MatchString(sent[s-(len(between)-i):min(len(sent), e+40)]) {
						continue
					}
				}
			}
			if c.stop.MatchString(between) {
				continue
			}
			if c.use == Possible && len(between) > 45 {
				continue
			}
			found[c.use] = true
		}
	}
	if afterMaybe.MatchString(after) || strings.HasSuffix(strings.TrimRight(before, " "), "?") {
		found[Possible] = true
	}
	for _, u := range []Use{Denied, Someone, Advice, Dispatched, Past, Possible} { // the first that fits wins
		if found[u] {
			return u
		}
	}
	if section == "dispatch" {
		return Dispatched
	}
	if section == "history" || longAgo.MatchString(after) {
		return Past
	}
	return Stated
}

var ownVerb = regexp.MustCompile(`^,[^,]*\b(?:is|was|are|were|has|had|noted|found|shortened|rotated|swollen|deformed|present|positive|complain\w*|c/o)\b`)

func sideOf(s string) string {
	switch strings.Trim(s, "() ") {
	case "right", "rt", "r":
		return "right"
	case "left", "lt", "l":
		return "left"
	case "bilateral", "both":
		return "both"
	}
	return ""
}

// Read finds everything the word list knows in a text, and says how each is
// spoken about.
func Read(text string) []Mention {
	t := lower(text)
	var out []Mention
	add := func(st stretch, m Mention) {
		m.section = st.section
		m.Words = text[m.From:m.To]
		sent := t[st.from:st.to]
		s, e := m.From-st.from, m.To-st.from
		m.Use = use(sent, s, e, st.section)
		m.chief = st.section == "complaint" && m.Use == Stated || chiefCue.MatchString(sent[:s])
		m.sure = madeCue.MatchString(sent)
		out = append(out, m)
	}
	for _, st := range sentences(t) {
		sent := t[st.from:st.to]
		for i := range list {
			x := &list[i]
			for _, m := range x.re.FindAllStringIndex(sent, -1) {
				from, to := m[0], m[1]
				for to > from && (sent[to-1] == ' ' || sent[to-1] == ',') {
					to--
				}
				if from == to || notThat(x.id, sent, from, to) {
					continue
				}
				add(st, Mention{ID: x.id, From: st.from + from, To: st.from + to, Code: x.code, kind: x.kind, rank: x.rank, hint: x.hint})
			}
		}
		hurt := harmed.MatchString(sent)
		var last *part
		here := false
		for i := range body {
			r := &body[i]
			if !hurt {
				break
			}
			if r.p != last {
				last, here = r.p, named[r.p].MatchString(sent)
			}
			if !here {
				continue
			}
			for _, m := range r.re.FindAllStringSubmatchIndex(sent, -1) {
				side := ""
				if m[2] >= 0 {
					side = sideOf(sent[m[2]:m[3]])
				}
				from, to := m[0], m[1]
				for from < to && sent[from] == ' ' {
					from++
				}
				rank := map[string]int{"pain": 60, "injury": 73, "fracture": 87, "cut": 74}[r.what]
				if r.p.id == "jaw" {
					rank += 8 // with the chest and the arm, the jaw is where a heart attack hurts
				}
				add(st, Mention{ID: r.name(), From: st.from + from, To: st.from + to, Side: side, Code: r.code(side), kind: symptom, rank: rank, what: r.what, part: r.p.id})
			}
		}
		for _, m := range ulcerRE.FindAllStringIndex(sent, -1) {
			near := sent[max(0, m[0]-40):min(len(sent), m[1]+70)]
			site, side, stage := "", "", ""
			if x := siteRE.FindStringSubmatch(near); x != nil {
				side, site = sideOf(x[1]), x[2]
			}
			if x := stageRE.FindStringSubmatch(near); x != nil {
				stage = x[1] + x[2]
			}
			add(st, Mention{ID: "pressure_ulcer", From: st.from + m[0], To: st.from + m[1], Side: side, Code: ulcerCode(site, side, stage), kind: chronic, rank: 54})
		}
	}
	return tidy(out)
}

var known sync.Map

// cached keeps a pattern after its first use.
func cached(pattern string) *regexp.Regexp {
	if r, ok := known.Load(pattern); ok {
		return r.(*regexp.Regexp)
	}
	r := regexp.MustCompile(pattern)
	known.Store(pattern, r)
	return r
}

// notThat catches short words that mean something else here.
func notThat(id, sent string, from, to int) bool {
	w := sent[from:to]
	near := sent[max(0, from-22):min(len(sent), to+22)]
	has := func(pattern string) bool { return cached(pattern).MatchString(near) }
	switch id {
	case "low_oxygen", "needs_oxygen":
		return has(`\broom air\b`) && !has(`\b(?:lpm|liters?|nrb|nc)\b`)
	case "stroke":
		return has(`\b(?:stroke (?:scale|screen|assessment|exam|alert criteria|center|team)|cincinnati|heat stroke)\b`)
	case "altered_mental_status":
		return w == "altered" && has(`\baltered (?:gait|sensation|skin)`) || w == "aloc" && has(`\bno aloc\b`)
	case "fall":
		return has(`\b(?:fell asleep|fall risk|fall precautions|falls? asleep|falling)\b`)
	case "seizure":
		return has(`\bseizure (?:disorder|meds?|medication|precautions|activity free)\b|\bsz (?:disorder|meds?)\b`)
	case "heart_attack":
		return w == "mi" && has(`\b\d+(?:\.\d)? ?mi\b`)
	case "chest_pain":
		return w == "cp" && has(`\bcp arrest\b`)
	case "depressed":
		return has(`\bdepressed (?:skull|fracture|area|st|respirations?)\b|\bst depression\b|\brespiratory depression\b`)
	case "weakness":
		return has(`\bweak (?:pulse|cough|radial|grip)\b|\bmuscle weakness\b|\bfacial weakness\b`)
	case "drunk":
		return has(`\bnot intoxicated\b`)
	case "dialysis":
		return has(`\bdialysis (?:access|fistula|shunt|cath\w*)\b`)
	case "trach":
		return has(`\btrachea\b|\btracheal deviation\b`)
	case "tia":
		return false
	case "pneumonia":
		return has(`\bpneumonia (?:vaccine|shot)\b`)
	case "flu":
		return has(`\bflu (?:shot|vaccine)\b`)
	}
	return false
}

// better lists pairs where the first says all the second does, and more.
var better = map[string][]string{
	"copd_worse": {"copd"}, "asthma_worse": {"asthma"}, "vomiting_blood": {"vomiting"}, "coughing_blood": {"cough"}, "respiratory_failure": {}, "epilepsy": {"seizure"},
	"nausea_and_vomiting": {"nausea", "vomiting"}, "stemi": {"heart_attack", "nstemi"}, "nstemi": {"heart_attack", "stemi"}, "tia": {"stroke"}, "one_side_paralysis": {},
	"belly_rlq": {"belly_pain", "belly_low"}, "belly_llq": {"belly_pain", "belly_low"}, "belly_ruq": {"belly_pain"}, "belly_luq": {"belly_pain"}, "belly_top": {"belly_pain"},
	"belly_low": {"belly_pain"}, "belly_all": {"belly_pain"}, "heat_stroke": {"stroke"}, "muscle_weakness": {"weakness"}, "facial_droop": {"weakness"},
}

// tidy drops a find that lies inside a longer one of the same sort.
func tidy(l []Mention) []Mention {
	inside := func(a, b *Mention) bool { return a.From >= b.From && a.To <= b.To }
	drop := make([]bool, len(l))
	for i := range l {
		for j := range l {
			a, b := &l[i], &l[j]
			if i == j || drop[j] || !(a.From < b.To && b.From < a.To) {
				continue
			}
			switch {
			case a.ID == b.ID && a.From == b.From && a.To == b.To:
				drop[i] = i > j
			case slices.Contains(better[b.ID], a.ID):
				drop[i] = true
			case a.what != "" && b.what != "" && inside(a, b) && a.To-a.From < b.To-b.From:
				drop[i] = true
			case a.what != "" && b.what != "" && a.From == b.From && a.To == b.To && i > j:
				drop[i] = true // the more exact part of the body stands first in the list
			case a.what == "pain" && b.what == "" && (strings.HasPrefix(b.ID, "belly") || b.ID == "chest_pain" || b.ID == "headache"):
				drop[i] = true
			case a.what == "injury" && b.ID == "head_injury":
				drop[i] = true
			case a.ID == b.ID && a.what == b.what && inside(a, b):
				drop[i] = true
			}
			if drop[i] {
				break
			}
		}
	}
	out := []Mention{}
	for i := range l {
		if !drop[i] {
			out = append(out, l[i])
		}
	}
	slices.SortStableFunc(out, func(a, b Mention) int {
		if a.From != b.From {
			return a.From - b.From
		}
		return b.To - a.To
	})
	return out
}
