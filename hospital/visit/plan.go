package visit

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
	"time"

	"loadedmile/hospital/hl7"
)

// Kinds of insurance, named as core names them, and none for a patient who pays alone.
var Kinds = []string{"medicare", "medicare_advantage", "medicare_supplement", "texas_medicaid", "other_medicaid", "commercial", "auto_no_fault", "liability", "workers_comp", "va", "none", "unknown"}

// mbi is the shape of a Medicare number: 11 places, and never S, L, O, I, B or Z.
var mbi = regexp.MustCompile(`^[1-9][AC-HJKMNP-RT-Y][0-9AC-HJKMNP-RT-Y][0-9][AC-HJKMNP-RT-Y][0-9AC-HJKMNP-RT-Y][0-9][AC-HJKMNP-RT-Y]{2}[0-9]{2}$`)

// words that give a plan away, looked at in this order.
var words = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"none", regexp.MustCompile(`(?i)\bself.?pay\b|\bno insurance|\buninsured|\bcharity|\bprivate pay|\bpatient pay|\bindigent`)},
	{"workers_comp", regexp.MustCompile(`(?i)\bwork(?:er|man|men)'?s?'? ?comp|\bw/?c\b|\btexas mutual\b`)},
	{"auto_no_fault", regexp.MustCompile(`(?i)\bPIP\b|\bmed.?pay\b|\bno.?fault`)},
	{"liability", regexp.MustCompile(`(?i)\bauto\b|\bMVA\b|\bmotor vehicle|\bliability|\bthird.?party|\battorney`)},
	{"medicare_supplement", regexp.MustCompile(`(?i)\bsupplement|\bmedigap|\bmed.?supp?\b|\bplan [fgn]\b`)},
	{"medicare_advantage", regexp.MustCompile(`(?i)medicare.{0,20}(?:adv|hmo|ppo|replac|complete|part c|\bmco\b|dual|snp)|(?:adv\w*|complete|gold|hmo|replacement|dual|snp|managed)\b.{0,20}medicare|\bmedicare\b.{0,3}\b(?:aetna|humana|uhc|united|cigna|bcbs|blue|wellmed|wellcare|devoted|molina)|(?:aetna|humana|uhc|united\w*|cigna|bcbs|blue \w+|wellcare|devoted|molina|kelsey\w*|wellmed)\b.{0,20}medicare`)},
	{"medicare", regexp.MustCompile(`(?i)\bmedicare\b|\bmcr\b|\bpart [ab]\b`)},
	{"texas_medicaid", regexp.MustCompile(`(?i)\btmhp\b|\b(?:texas|tx|traditional)\b.{0,12}\b(?:medicaid|mcd)\b|\bstar ?(?:plus|kids|health)\b|\bmedicaid\b.{0,16}\b(?:texas|tx|star)\b`)},
	{"other_medicaid", regexp.MustCompile(`(?i)\bmedicaid\b|\bmcd\b|\bsooner ?care|\bmedi-?cal\b`)},
	{"va", regexp.MustCompile(`(?i)\bveterans?\b|\bVA\b|\bVAMC\b|\bchampva\b`)},
}

// Guess tells the kind of a plan from its name. A number in the shape of Medicare's own
// says Medicare too, but never against the name of an insurer.
func Guess(name, member string) string {
	for _, w := range words {
		if w.re.MatchString(name) {
			if w.kind == "other_medicaid" && regexp.MustCompile(`^[1-9]\d{8}$`).MatchString(member) {
				return "texas_medicaid" // nine digits are how Texas numbers its people
			}
			return w.kind
		}
	}
	switch {
	case name == "" && mbi.MatchString(member):
		return "medicare"
	case name == "":
		return "unknown"
	}
	return "commercial"
}

var relations = map[string]string{
	"SEL": "self", "SELF": "self", "S": "self", "18": "self", "1": "self", "01": "self", "PATIENT": "self",
	"SPO": "spouse", "SPOUSE": "spouse", "2": "spouse", "WIFE": "spouse", "HUSBAND": "spouse", "DOM": "spouse",
	"CHD": "child", "CHILD": "child", "19": "child", "3": "child", "03": "child", "SON": "child", "DAUGHTER": "child", "NCH": "child", "SCH": "child", "FCH": "child", "WRD": "child",
}

// card reads one IN1 segment. It gives nil for a line that names no insurance.
func card(s hl7.Segment, h *Hospital, zone *time.Location, p Person) *Card {
	c := &Card{Plan: strings.ToUpper(blank(s.Get(2))), Payer: blank(s.Get(4)), Group: blank(s.Get(8)), order: 1000}
	for _, f := range []int{1, 22} { // the order on the page, and the order of payment, which wins
		if n, err := strconv.Atoi(strings.TrimSpace(s.Get(f))); err == nil && n > 0 && n < 100 {
			c.order = n
		}
	}
	if c.Payer == "" {
		if r := s.Reps(2); len(r) > 0 {
			c.Payer = blank(r[0].C(2))
		}
	}
	in := map[string]string{"IN1-49": squeeze(s.Get(49)), "IN1-36": squeeze(s.Get(36)), "IN1-2": squeeze(s.Get(2))}
	a, b := in["IN1-49"], in["IN1-36"]
	switch {
	case h.MemberID != "":
		c.Member = in[h.MemberID]
	case a != "" && b != "" && a != b && mbi.MatchString(b) && !mbi.MatchString(a):
		c.Member = b
	case a != "":
		c.Member = a
	default:
		c.Member = b
	}
	if h.MemberID == "" && a != "" && b != "" && a != b {
		other := a
		if c.Member == a {
			other = b
		}
		c.Notes = append(c.Notes, "The hospital has a second number for this plan: "+other+".")
	}
	c.finish(h)
	c.From, c.To = day(s.Get(12), zone), day(s.Get(13), zone)
	c.Relation = relations[strings.ToUpper(s.Get(17))]
	if c.Relation == "" && blank(s.Get(17)) != "" {
		c.Relation = "other"
	}
	if q := name(s.Reps(16)); q.Last != "" && q.Last != hl7.Null && c.Relation != "self" && !(Fold(q.Last) == Fold(p.Last) && Fold(q.First) == Fold(p.First)) {
		c.Holder = strings.TrimSuffix(q.Last+", "+q.First, ", ")
		c.HolderDOB = day(s.Get(18), zone)
	}
	if c.Payer == "" && c.Member == "" {
		return nil
	}
	return c
}

// Finish names the plan and looks at the number, for a card that did not come in a
// message.
func (c *Card) Finish(h *Hospital, relation string) {
	c.Member = squeeze(c.Member)
	c.finish(h)
	if relation != "" {
		c.Relation = cmp.Or(relations[strings.ToUpper(relation)], "other")
	}
}

func (c *Card) finish(h *Hospital) {
	if badID.MatchString(c.Member) {
		if c.Member != "" {
			c.Notes = append(c.Notes, "The hospital wrote "+c.Member+" where the member number belongs.")
		}
		c.Member = ""
	}
	if x, ok := h.Plans[c.Plan]; ok {
		c.Payer, c.Kind = x.Name, x.Kind
	} else {
		c.Kind = Guess(c.Payer, c.Member)
	}
	if c.Kind == "medicare" {
		if m := strings.ReplaceAll(c.Member, "-", ""); mbi.MatchString(m) {
			c.Member = m
		} else if c.Member != "" {
			c.Notes = append(c.Notes, "This is not the shape of a Medicare number.")
		}
	}
}

func day(s string, zone *time.Location) string {
	if t, ok, _ := hl7.Time(s, zone); ok && t.Year() > 1901 && t.Year() < 2099 {
		return t.Format(Day)
	}
	return ""
}

func blank(s string) string {
	if s == hl7.Null {
		return ""
	}
	return s
}

func squeeze(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(blank(s)), ""))
}

// Order is the card's place in line.
func (c *Card) Order() int { return c.order }

// SetOrder gives it one.
func (c *Card) SetOrder(n int) { c.order = n }
