package nemsis

import (
	"encoding/base64"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Problem is one thing wrong with a file. An error stops it from being sent.
type Problem struct {
	Path    string `json:"path"`  // like dAgency/dAgency.AgencyServiceGroup[1]/dAgency.06[2]
	Field   string `json:"field"` // like dAgency.06
	Title   string `json:"title"`
	Rule    string `json:"rule"`  // "structure", a national rule like nemSch_d006, or "ours"
	Level   string `json:"level"` // error or warning
	Message string `json:"message"`
}

const (
	bad  = "error"
	warn = "warning"
)

type checker struct {
	d   *Dict
	out []Problem
}

func (c *checker) add(path, field, rule, level, form string, a ...any) {
	c.out = append(c.out, Problem{path, field, c.d.Title(field), rule, level, fmt.Sprintf(form, a...)})
}

// Structure checks a whole file against the public schema: every part that must be
// there, in its order, and every value within its limits.
func Structure(n *Node) []Problem {
	d := D()
	c := &checker{d: d}
	var def *Def
	for _, t := range []*Def{d.Agency, d.Care, d.Setup} {
		if t.Name == n.Name {
			def = t
		}
	}
	if def == nil || n.Space != Space && n.Space != "" {
		c.add("", n.Name, "structure", bad, "This is not a NEMSIS 3 agency, care report or state file.")
		return c.out
	}
	c.node(def, n, "")
	return c.out
}

func in(path, name string) string {
	if path == "" {
		return name
	}
	return path + "/" + name
}

func (c *checker) node(def *Def, n *Node, path string) {
	if n.Space != "" && n.Space != Space {
		c.add(path, n.Name, "structure", bad, "It is not in the NEMSIS namespace.")
	}
	c.attributes(def, n, path)
	if def.Kids == nil {
		c.field(def, n, path)
		return
	}
	if n.Nil {
		c.add(path, n.Name, "structure", bad, "A group cannot be marked empty.")
	}
	if n.Mixed || len(n.Kids) == 0 && strings.TrimSpace(n.Text) != "" {
		c.add(path, n.Name, "structure", bad, "There are words between its parts.")
	}
	seen := make([]int, len(def.Kids))
	at := 0
	for _, k := range n.Kids {
		i, ok := def.kid[k.Name]
		if !ok {
			c.add(in(path, k.Name), k.Name, "structure", bad, "This does not belong in %s.", c.d.Title(def.Name))
			continue
		}
		seen[i]++
		kp := in(path, k.Name)
		if def.Kids[i].Many() {
			kp = fmt.Sprintf("%s[%d]", kp, seen[i])
		}
		kp = k.at(kp)
		if i < at {
			c.add(kp, k.Name, "structure", bad, "It is out of order in %s.", c.d.Title(def.Name))
		}
		at = max(at, i)
		c.node(def.Kids[i], k, kp)
	}
	for i, k := range def.Kids {
		if seen[i] < k.Min {
			c.add(in(path, k.Name), k.Name, "structure", bad, "%s", missing(c.d, k))
		}
		if k.Max > 0 && seen[i] > k.Max {
			c.add(in(path, k.Name), k.Name, "structure", bad, "It may be given only once here.")
		}
	}
}

func missing(d *Dict, k *Def) string {
	switch {
	case k.Kids != nil:
		return "At least one is needed."
	case k.attr("NV") != nil:
		return "It is blank. Give it, or say why there is no answer."
	}
	return "It is blank and must be given."
}

func (c *checker) attributes(def *Def, n *Node, path string) {
	for _, a := range n.Attrs {
		ad := def.attr(a.Name)
		if ad == nil {
			c.add(path, n.Name, "structure", bad, "%s does not belong on it.", a.Name)
			continue
		}
		if ad.Codes != nil {
			if !slices.ContainsFunc(ad.Codes, func(x [2]string) bool { return x[0] == a.Value }) {
				c.add(path, n.Name, "structure", bad, "%s is not one of its choices for %s.", quoted(a.Value), a.Name)
			}
		} else if why := c.d.fits(ad.Type, a.Value); why != "" {
			c.add(path, n.Name, "structure", bad, "%s: %s", a.Name, why)
		}
	}
	for _, ad := range def.Attributes {
		if ad.Required && !n.has(ad.Name) {
			c.add(path, n.Name, "structure", bad, "It has no %s.", ad.Name)
		}
	}
}

func (c *checker) field(def *Def, n *Node, path string) {
	if len(n.Kids) > 0 {
		c.add(path, n.Name, "structure", bad, "It holds other parts, and should hold one value.")
		return
	}
	if n.Nil {
		if !def.Nillable {
			c.add(path, n.Name, "structure", bad, "It cannot be left empty.")
		} else if n.Text != "" {
			c.add(path, n.Name, "structure", bad, "It is marked empty but has a value.")
		}
		return
	}
	if why := c.d.fits(def.Type, n.Text); why != "" {
		c.add(path, n.Name, "structure", bad, "%s", why)
	}
}

func quoted(s string) string {
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return "“" + s + "”"
}

var (
	whole   = regexp.MustCompile(`^[+-]?[0-9]+$`)
	decimal = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)$`)
	xsDate  = regexp.MustCompile(`^(\d{4}-\d\d-\d\d)(Z|[+-]\d\d:\d\d)?$`)
	formed  = map[string]string{ // what a pattern means, in words
		"ANSICountyCode":         "It should be the county's five-digit number.",
		"ANSIStateCode":          "It should be the state's two-digit number.",
		"CensusTracts":           "It should be the census tract's 11-digit number.",
		"EmailAddress":           "It should be an email address.",
		"GPSLocation":            "It should be latitude,longitude with up to six decimals, like 32.755500,-97.330800.",
		"NationalRegistryNumber": "It should be two letters or a letter and a digit, then six digits, like E1234567.",
		"PhoneNumber":            "It should be a phone number like 817-555-0142.",
		"USNG":                   "It should be national grid coordinates like 14SPA5571829871.",
		"UUID":                   "It should be a UUID.",
		"ZIP":                    "It should be a ZIP code like 76102 or 76102-1234.",
	}
)

// Fits says in words why a value does not fit a type, or "".
func (d *Dict) fits(name, v string) string {
	base := name
	t := d.Types[name]
	if t != nil {
		base = t.Base
	}
	if base != "xs:string" { // the other kinds ignore space around them
		v = strings.Join(strings.Fields(v), " ")
	}
	if v == "" && t != nil && (t.codes != nil || base != "xs:string" || t.MinLength != nil || t.Length != nil || t.res != nil) {
		return "It is blank."
	}
	switch base {
	case "xs:string":
	case "xs:integer", "xs:positiveInteger":
		if !whole.MatchString(v) {
			return quoted(v) + " is not a whole number."
		}
		if base == "xs:positiveInteger" && num(v).Sign() <= 0 {
			return "It must be more than zero."
		}
	case "xs:decimal":
		if !decimal.MatchString(v) {
			return quoted(v) + " is not a number."
		}
	case "xs:date":
		m := xsDate.FindStringSubmatch(v)
		if m == nil {
			return quoted(v) + " is not a date like 2026-12-30."
		}
		if _, err := time.Parse(time.DateOnly, m[1]); err != nil {
			return quoted(v) + " is not a real date."
		}
	case "xs:dateTime":
		if _, err := time.Parse(time.RFC3339Nano, v); err != nil {
			return quoted(v) + " is not a time with a time zone, like 2026-12-30T08:15:00-06:00."
		}
	case "xs:base64Binary":
		if _, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(v, " ", "")); err != nil {
			return "It is not base64."
		}
	default:
		return "This program does not know the kind " + base + "."
	}
	if t == nil {
		return ""
	}
	if t.codes != nil {
		if _, ok := t.codes[v]; !ok {
			return quoted(v) + " is not one of the choices."
		}
	}
	size := utf8.RuneCountInString(v)
	if t.Length != nil && size != *t.Length {
		return fmt.Sprintf("It must be exactly %d characters; it has %d.", *t.Length, size)
	}
	if t.MinLength != nil && size < *t.MinLength {
		return fmt.Sprintf("It is too short; the least is %d characters.", *t.MinLength)
	}
	if t.MaxLength != nil && size > *t.MaxLength {
		return fmt.Sprintf("It is too long; the most is %d characters, and it has %d.", *t.MaxLength, size)
	}
	if t.res != nil && !slices.ContainsFunc(t.res, func(r *regexp.Regexp) bool { return r.MatchString(v) }) {
		if w := formed[name]; w != "" {
			return quoted(v) + " does not fit. " + w
		}
		return quoted(v) + " is not in the right form."
	}
	if t.TotalDigits != nil || t.FractionDigits != nil {
		w, f, _ := strings.Cut(strings.TrimLeft(v, "+-"), ".")
		w, f = strings.TrimLeft(w, "0"), strings.TrimRight(f, "0")
		if t.FractionDigits != nil && len(f) > *t.FractionDigits {
			return fmt.Sprintf("It can have at most %d digits after the point.", *t.FractionDigits)
		}
		if t.TotalDigits != nil && len(w)+len(f) > *t.TotalDigits {
			return fmt.Sprintf("It can have at most %d digits.", *t.TotalDigits)
		}
	}
	if t.MinInclusive != nil && before(base, v, *t.MinInclusive) {
		return fmt.Sprintf("The least it can be is %s.", *t.MinInclusive)
	}
	if t.MaxInclusive != nil && before(base, *t.MaxInclusive, v) {
		return fmt.Sprintf("The most it can be is %s.", *t.MaxInclusive)
	}
	return ""
}

func num(s string) *big.Rat {
	r, ok := new(big.Rat).SetString(strings.TrimPrefix(s, "+"))
	if !ok {
		return new(big.Rat)
	}
	return r
}

func before(base, a, b string) bool {
	switch base {
	case "xs:date":
		return a[:10] < b[:10]
	case "xs:dateTime":
		x, _ := time.Parse(time.RFC3339Nano, a)
		y, _ := time.Parse(time.RFC3339Nano, b)
		return x.Before(y)
	}
	return num(a).Cmp(num(b)) < 0
}
