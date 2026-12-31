package parts

import (
	"fmt"
	"regexp"
	"strings"
)

// fullCode is what one of the chart's diagnosis choices is called in full.
type fullCode struct {
	code        string // what to use when nothing more is known, or "" when only a person can say
	settled     bool   // the book gives this code when nothing more is known
	right, left string // the codes for a side, when the choice is about one
	name, why   string
}

// bodyWords finds a side beside the part of the body a choice is about.
var bodyWords = map[string]string{
	"S79": "hip|thigh|femur|leg", "S79.91": "hip", "S79.92": "thigh|femur", "S49.9": "shoulder|arm|humerus|collarbone|clavicle", "S59.91": "forearm|elbow", "S69.9": "wrist|hand|finger|thumb",
	"S89.9": "leg|knee|shin|calf|tibia", "S89.90": "leg|knee|shin|calf|tibia", "S99.91": "ankle", "S99.92": "foot|toe|heel", "M25.51": "shoulder", "M25.55": "hip", "M25.56": "knee", "R10.2": "pelvis|pelvic|groin",
}

var sideRe = map[string]*regexp.Regexp{}

func init() {
	for code, parts := range bodyWords {
		sideRe[code] = regexp.MustCompile(`(?i)\b(?:(no|not|denies|without|vs)\s+(?:\S+\s+){0,3}?)?(left|right|lt|rt|l|r)\.?\s+(?:(?:upper|lower|proximal|distal|lateral|medial|outer|inner)\s+)?(?:` + parts + `)s?\b`)
	}
}

// side is right or left when the crew's words name one side for this part of the
// body and never the other.
func side(code, words string) string {
	re := sideRe[code]
	if re == nil {
		return ""
	}
	found := ""
	for _, m := range re.FindAllStringSubmatch(words, -1) {
		s := "left"
		if x := strings.ToLower(m[2]); x[0] == 'r' {
			s = "right"
		}
		if m[1] != "" || found != "" && found != s {
			return ""
		}
		found = s
	}
	return found
}

// exact turns a chart's choice into a code a payer takes. Many choices are only
// headings in the code book, and a clearinghouse refuses those. ask is what a
// person must settle first.
func exact(code, words string) (full, ask string) {
	x, short := inexact[strings.ToUpper(strings.TrimSpace(code))]
	switch {
	case !short:
		return code, ""
	case x.settled:
		return x.code, ""
	}
	switch side(code, words) {
	case "right":
		return x.right, ""
	case "left":
		return x.left, ""
	}
	ask = fmt.Sprintf("The chart's diagnosis code %s (%s) is only a heading in the code book, and no payer takes it: %s.", code, x.name, x.why)
	switch {
	case x.right != "":
		ask += fmt.Sprintf(" Give the full code: %s for the right side, %s for the left. %s says that nobody knows the side, and some payers refuse it.", x.right, x.left, x.code)
	case x.code != "":
		ask += " Give the full code, such as " + x.code + " if the chart supports it."
	default:
		ask += " Give the full code the chart supports."
	}
	return "", ask
}

// Heading says why a code cannot go on a claim, when it is one of the short ones.
func Heading(code string) string {
	if _, ask := exact(code, ""); ask != "" {
		return ask
	}
	return ""
}
