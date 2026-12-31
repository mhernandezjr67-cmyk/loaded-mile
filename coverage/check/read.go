package check

import (
	"fmt"
	"regexp"
	"strings"

	"loadedmile/coverage/x12"
)

// Service types that say something about an ambulance trip: the whole plan,
// medically related transportation, and licensed ambulance.
var general = []string{"30"}
var ambulance = []string{"59", "56"}

// Periods that say when a benefit was in force.
var inForce = []string{"291", "307", "290", "292", "356", "346", "348", "472"}
var ends = []string{"357", "347", "349"}

func covers(ps []x12.Period, day string) (dated, hit bool) {
	end := ""
	for _, p := range ps {
		if has(ends, p.Kind) {
			end = p.From
		}
	}
	for _, p := range ps {
		if !has(inForce, p.Kind) {
			continue
		}
		dated = true
		to := p.To
		if p.Open {
			to = end
		}
		hit = hit || p.From <= day && (to == "" || day <= to)
	}
	if !dated && end != "" {
		return true, day <= end
	}
	return
}

// ended is the last day, when that is all the dates say.
func ended(ps []x12.Period) (end string) {
	for _, p := range ps {
		if has(inForce, p.Kind) {
			return ""
		}
		if has(ends, p.Kind) {
			end = p.From
		}
	}
	return end
}

type verdict struct {
	state string // yes, no, unclear, silent
	why   string
}

// policy decides whether a policy was in force on a day, from the benefits the
// caller picks. An inactive period beats an active one only by making it a
// person's question: Medicare sends both when someone was in custody.
func policy(a *x12.Answer, day string, pick func(*x12.Benefit) bool, types []string) verdict {
	var yes, no, elsewhere, pending bool
	for _, b := range a.Benefits {
		about := len(b.ServiceTypes) == 0
		for _, t := range b.ServiceTypes {
			about = about || has(types, t)
		}
		if !about || !pick(b) {
			continue
		}
		e := ended(b.Dates)
		if e == "" && len(b.Dates) == 0 {
			e = ended(a.Person().Dates)
		}
		if has([]string{"6", "7", "8"}, b.Info) && e != "" {
			no = no || day > e // "inactive, ended on that day". Before it, this says nothing
			continue
		}
		dated, hit := covers(b.Dates, day)
		if !dated {
			if d, h := covers(a.Person().Dates, day); d {
				hit = h
			} else {
				hit = true // no dates at all: the answer is about the day we asked for
			}
		}
		switch b.Info {
		case "1", "2", "3", "4":
			yes, elsewhere = yes || hit, elsewhere || !hit
		case "5":
			pending = pending || hit
		case "6", "7", "8":
			no = no || hit
		}
	}
	switch {
	case yes && no:
		return verdict{"unclear", "the payer shows the policy as both active and inactive that day"}
	case yes:
		return verdict{"yes", ""}
	case pending:
		return verdict{"unclear", "the payer is still looking into this policy"}
	case no:
		return verdict{"no", "the policy was not active that day"}
	case elsewhere:
		return verdict{"no", "the policy was active, but not on that day"}
	}
	return verdict{"silent", "the answer does not say whether the policy was active"}
}

// other is a different payer named in an answer.
type other struct {
	kind   string // medicare_advantage, or the kind of insurance that pays before Medicare
	name   string
	number string // plan contract, or policy number
	option string // Medicare Advantage bill option
}

// Insurance that pays before Medicare (EB04).
var before = map[string]struct {
	word    string
	related bool // pays only for one injury or illness
}{
	"12": {"a job plan of the patient or spouse", false}, "43": {"a large job plan", false}, "13": {"a job plan, for kidney failure", false},
	"14": {"no-fault insurance", true}, "15": {"workers' compensation", true}, "WC": {"workers' compensation", true}, "47": {"liability insurance", true}, "AP": {"auto insurance", true},
	"41": {"the Black Lung program", true}, "42": {"the Veterans Administration", true}, "16": {"a federal public health program", false},
}

var optionCode = regexp.MustCompile(`(?i)bill option code\s*[-–]\s*([A-C12])\b`)
var drugCode = regexp.MustCompile(`^\s*P\s*[-–]`)
var basisCode = regexp.MustCompile(`^\s*([0-3])\s*[-–]`)

// reading is what one answer means for one day.
type reading struct {
	verdict
	basis    string
	qmb      bool
	medicaid bool // full Medicaid, not only help with Medicare's share
	hospice  bool
	snf      bool
	railroad bool
	others   []other
	notes    []string
}

func anyBenefit(b *x12.Benefit) bool { return true }

func understand(p *Payer, a *x12.Answer, day string) reading {
	r := reading{}
	on := func(b *x12.Benefit) bool { dated, hit := covers(b.Dates, day); return !dated || hit }
	if d := a.Person().DeathDate; d != "" && d < day {
		r.verdict = verdict{"unclear", "the payer says the patient died on " + d + ", before the trip"}
		return r
	}
	switch p.Kind {
	case "medicare":
		// Ambulance is a Part B service. Part A alone does not pay for one.
		partB := func(b *x12.Benefit) bool { return b.Insurance == "MB" && !drugOnly(b) }
		none := func(b *x12.Benefit) bool { return b.Insurance == "" && has([]string{"6", "7", "8"}, b.Info) }
		r.verdict = policy(a, day, func(b *x12.Benefit) bool { return partB(b) || none(b) }, general)
		if r.state == "silent" || r.state == "no" {
			if v := policy(a, day, func(b *x12.Benefit) bool { return b.Insurance == "MA" }, general); v.state == "yes" {
				r.verdict = verdict{"no", "the patient had Part A only, and ambulance trips are paid by Part B"}
			}
		}
		for _, b := range a.Benefits {
			if b.Insurance == "MA" || b.Insurance == "MB" {
				for _, m := range b.Messages {
					if c := basisCode.FindStringSubmatch(m); c != nil && b.Info == "1" && on(b) && r.basis == "" {
						r.basis = map[string]string{"0": "age", "1": "disability", "2": "esrd"}[c[1]]
					}
				}
			}
			for _, m := range b.Messages {
				r.railroad = r.railroad || on(b) && strings.Contains(strings.ToUpper(m), "RAILROAD")
			}
			if b.Info == "D" && b.Insurance == "MA" && has(b.ServiceTypes, "AH") {
				for _, d := range b.Dates { // days a nursing home has billed to Part A
					r.snf = r.snf || d.Kind == "435" && d.From <= day && (d.To == "" && d.From == day || day <= d.To)
				}
			}
			name := ""
			for _, n := range b.Named {
				if n.Role == "PR" || n.Role == "PRP" {
					name = n.Name
				}
			}
			switch {
			case !on(b):
			case b.Info == "R" && b.Insurance == "QM":
				r.qmb = true
			case b.Info == "X" && has(b.ServiceTypes, "45") && !revoked(b, day):
				r.hospice = true
			case (b.Info == "U" || b.Info == "R") && has([]string{"HM", "HN", "IN", "PR", "PS"}, b.Insurance) && !has(b.ServiceTypes, "88"):
				o := other{kind: "medicare_advantage", name: name, number: b.Refs["18"]}
				for _, m := range b.Messages {
					if c := optionCode.FindStringSubmatch(m); c != nil {
						o.option = strings.ToUpper(c[1])
					}
				}
				r.others = append(r.others, o)
			case b.Info == "R" && before[b.Insurance].word != "":
				r.others = append(r.others, other{kind: b.Insurance, name: name, number: b.Refs["IG"]})
			case b.Info == "R" && b.Insurance != "OT" && !has(b.ServiceTypes, "88") && name != "":
				r.others = append(r.others, other{kind: "unknown", name: name})
			}
		}
	case "texas_medicaid", "other_medicaid":
		full := func(b *x12.Benefit) bool { return b.Insurance != "QM" }
		r.verdict = policy(a, day, full, append(append([]string{}, general...), ambulance...))
		r.medicaid = r.state == "yes"
		for _, b := range a.Benefits {
			if b.Insurance == "QM" && on(b) && has([]string{"1", "2", "3", "4", "R"}, b.Info) {
				r.qmb = true
			}
			if b.Info == "R" && b.Insurance != "QM" && on(b) {
				for _, n := range b.Named {
					r.others = append(r.others, other{kind: "unknown", name: n.Name})
				}
			}
			if b.Insurance != "QM" && has([]string{"1", "3", "4"}, b.Info) && on(b) {
				for _, n := range b.Named { // a managed care plan runs this person's Medicaid
					r.others = append(r.others, other{kind: "medicaid_plan", name: n.Name, number: b.Plan})
				}
			}
		}
		if r.qmb && r.state != "yes" && r.state != "unclear" {
			r.verdict = verdict{"yes", ""}
			r.notes = addOnce(r.notes, "pays only the patient's share of Medicare")
		}
	default:
		r.verdict = policy(a, day, anyBenefit, general)
		if r.state == "silent" {
			r.verdict = policy(a, day, anyBenefit, ambulance)
		}
		if r.state == "yes" {
			for _, b := range a.Benefits {
				if b.Info == "I" && has(b.ServiceTypes, "59") && on(b) {
					r.notes = addOnce(r.notes, "the plan says it does not cover ambulance trips")
				}
			}
		}
		for _, b := range a.Benefits {
			if b.Info == "R" && on(b) {
				for _, n := range b.Named {
					r.others = append(r.others, other{kind: "unknown", name: n.Name})
				}
			}
		}
	}
	return r
}

// drugOnly is Part B for transplant drugs alone (reason P). It pays for no ambulance.
func drugOnly(b *x12.Benefit) bool {
	for _, m := range b.Messages {
		if drugCode.MatchString(m) {
			return true
		}
	}
	return false
}

// revoked reports whether a hospice choice had ended by the day.
func revoked(b *x12.Benefit, day string) bool {
	for _, d := range b.Dates {
		if d.Kind == "349" && d.From <= day {
			return true
		}
	}
	return false
}

func addOnce(list []string, v string) []string {
	if v == "" || has(list, v) {
		return list
	}
	return append(list, v)
}

// refusal sorts the payer's reason for not answering (AAA03).
type refusal struct {
	kind string // later, person, not_found, details
	why  string
}

var refusals = map[string]refusal{
	"42": {"later", "the payer's system cannot answer right now"}, "80": {"later", "the payer sent no answer"},
	"04": {"person", "too many questions were sent at once"}, "41": {"person", "the payer does not let this agency ask"}, "43": {"person", "the payer does not know the agency's NPI"},
	"44": {"person", "the payer does not accept the agency's name"}, "45": {"person", "the payer does not accept the agency's specialty"}, "46": {"person", "the payer does not accept the agency's phone"},
	"47": {"person", "the payer does not accept the agency's state"}, "48": {"person", "the payer does not accept the agency's number"}, "49": {"person", "the agency is not the patient's primary care provider"},
	"50": {"person", "the agency may not ask about this patient"}, "51": {"person", "the payer does not know the agency"}, "79": {"person", "the payer number or sender number is wrong"}, "T4": {"person", "the payer's name or number is missing"},
	"52": {"person", "the service dates are not covered by the agency's contract with the payer"}, "15": {"person", "the payer wants more facts"}, "33": {"person", "the payer wants something entered again"},
	"56": {"person", "the payer does not accept the date"}, "57": {"person", "the payer does not accept the service date"}, "60": {"person", "the birth date is after the service date"}, "61": {"person", "the patient died before the service date"},
	"62": {"person", "the trip is outside the dates this payer answers for"}, "63": {"person", "the service date is in the future"},
	"58": {"details", "the birth date is missing or wrong"}, "71": {"details", "the birth date does not match the payer's record"}, "64": {"details", "the patient number is missing or wrong"}, "65": {"details", "the patient's name is missing or wrong"},
	"66": {"details", "the patient's sex is missing or wrong"}, "72": {"details", "the member number is missing or wrong"}, "73": {"details", "the insured person's name is missing or wrong"}, "74": {"details", "the insured person's sex is missing or wrong"},
	"68": {"person", "the payer has two people with these facts"}, "76": {"person", "the payer has two people with this number"}, "78": {"details", "the member is not in the group named"},
	"67": {"not_found", "the payer does not know this patient"}, "75": {"not_found", "the payer does not know this member"}, "77": {"not_found", "the payer knows the member but not the patient"},
}

func refused(list []x12.Reject) (refusal, string) {
	order := []string{"person", "later", "details", "not_found"}
	best, codes := refusal{}, []string{}
	for _, r := range list {
		x, ok := refusals[r.Reason]
		if !ok {
			x = refusal{"person", fmt.Sprintf("the payer refused with code %q", r.Reason)}
		}
		codes = append(codes, r.Reason)
		if best.kind == "" || index(order, x.kind) < index(order, best.kind) {
			best = x
		}
	}
	return best, strings.Join(codes, ", ")
}

func index(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return len(list)
}
