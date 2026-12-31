// Package nemsis reads, writes and checks NEMSIS 3.5.1 files: an agency's own data
// (DEMDataSet), care reports (EMSDataSet) and a state's setup (StateDataSet).
//
// The structure comes from the public NEMSIS schemas, turned into data by
// tools/gen_dict.py. No field is named in this code except in the business rules.
package nemsis

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Space is the XML namespace of every NEMSIS file.
const Space = "http://www.nemsis.org"

// The three "Not Value" answers.
const (
	NotApplicable = "7701001"
	NotRecorded   = "7701003"
	NotReporting  = "7701005"
)

//go:embed data/nemsis.json.gz
var nemsisData []byte

//go:embed data/places.json.gz
var placesData []byte

// Def describes one element: a field, or a group of them.
type Def struct {
	Name       string    `json:"name"`
	Title      string    `json:"title,omitempty"`
	Means      string    `json:"means,omitempty"`
	Note       string    `json:"note,omitempty"`
	Usage      string    `json:"usage,omitempty"` // Mandatory, Required, Recommended or Optional
	National   bool      `json:"national,omitempty"`
	State      bool      `json:"state,omitempty"`
	Deprecated bool      `json:"deprecated,omitempty"`
	Nillable   bool      `json:"nillable,omitempty"`
	Min        int       `json:"min"`
	Max        int       `json:"max"` // -1 for no limit
	Type       string    `json:"type,omitempty"`
	Attributes []AttrDef `json:"attributes,omitempty"`
	Kids       []*Def    `json:"kids,omitempty"`

	kid map[string]int
}

// AttrDef describes one attribute.
type AttrDef struct {
	Name     string      `json:"name"`
	Required bool        `json:"required,omitempty"`
	Type     string      `json:"type,omitempty"`
	Codes    [][2]string `json:"codes,omitempty"`
}

// Type is the limits on a value.
type Type struct {
	Base           string      `json:"base"`
	Codes          [][2]string `json:"codes,omitempty"`
	Patterns       []string    `json:"patterns,omitempty"`
	Length         *int        `json:"length,omitempty"`
	MinLength      *int        `json:"minLength,omitempty"`
	MaxLength      *int        `json:"maxLength,omitempty"`
	TotalDigits    *int        `json:"totalDigits,omitempty"`
	FractionDigits *int        `json:"fractionDigits,omitempty"`
	MinInclusive   *string     `json:"minInclusive,omitempty"`
	MaxInclusive   *string     `json:"maxInclusive,omitempty"`

	res   []*regexp.Regexp
	codes map[string]string
}

// List is one of the code lists NEMSIS keeps current: code, words, group, kind of code.
type List struct {
	Date  string      `json:"date"`
	Codes [][4]string `json:"codes"`
}

// Dict is the whole data dictionary.
type Dict struct {
	Version string            `json:"version"`
	Agency  *Def              `json:"dem"`
	Care    *Def              `json:"ems"`
	Setup   *Def              `json:"state"`
	Types   map[string]*Type  `json:"types"`
	Names   map[string]string `json:"names"` // the title of every field in the three files
	Lists   map[string]List   `json:"lists"`

	States   map[string]string    `json:"-"` // 48 to TX
	Counties map[string]string    `json:"-"` // 48439 to Tarrant County
	Cities   map[string][3]string `json:"-"` // GNIS number to name, state number, counties
	cityList [][4]string
	listed   map[string]map[string]string // words for the codes of the lists, by type
}

// The kinds of value whose words are in the lists instead of the schema.
var listTypes = map[string]string{"snomed": "Procedure", "Medication": "Medication", "ProvidersImpression": "Impression", "AssociatedSymptoms": "Symptom", "icd10CodeInjury": "CauseOfInjury", "IncidentLocationType": "IncidentLocationType"}

func unzip(b []byte, out any) error {
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return err
	}
	return json.NewDecoder(z).Decode(out)
}

// D gives the data dictionary.
var D = sync.OnceValue(func() *Dict {
	d := &Dict{}
	if err := unzip(nemsisData, d); err != nil {
		panic(fmt.Sprintf("the NEMSIS data in this program is broken: %v", err))
	}
	var p struct {
		States   map[string]string `json:"states"`
		Counties map[string]string `json:"counties"`
		Cities   [][4]string       `json:"cities"`
	}
	if err := unzip(placesData, &p); err != nil {
		panic(fmt.Sprintf("the places in this program are broken: %v", err))
	}
	d.States, d.Counties, d.cityList = p.States, p.Counties, p.Cities
	d.Cities = make(map[string][3]string, len(p.Cities))
	for _, c := range p.Cities {
		d.Cities[c[0]] = [3]string{c[1], c[2], c[3]}
	}
	for _, t := range d.Types {
		for _, p := range t.Patterns {
			t.res = append(t.res, regexp.MustCompile(`^(?:`+p+`)$`))
		}
		if t.Codes != nil {
			t.codes = make(map[string]string, len(t.Codes))
			for _, c := range t.Codes {
				t.codes[c[0]] = c[1]
			}
		}
	}
	d.listed = map[string]map[string]string{}
	for t, l := range listTypes {
		m := map[string]string{}
		for _, c := range d.Lists[l].Codes {
			m[c[0]] = c[1]
		}
		d.listed[t] = m
	}
	for _, top := range []*Def{d.Agency, d.Care, d.Setup} {
		index(top)
	}
	return d
})

func index(d *Def) {
	d.kid = make(map[string]int, len(d.Kids))
	for i, k := range d.Kids {
		d.kid[k.Name] = i
		index(k)
	}
}

// Kid gives the part with a name, or nil.
func (d *Def) Kid(name string) *Def {
	if i, ok := d.kid[name]; ok {
		return d.Kids[i]
	}
	return nil
}

// Many says whether it may appear more than once.
func (d *Def) Many() bool { return d.Max != 1 }

func (d *Def) attr(name string) *AttrDef {
	for i := range d.Attributes {
		if d.Attributes[i].Name == name {
			return &d.Attributes[i]
		}
	}
	return nil
}

func (a *AttrDef) codes(d *Dict) [][2]string {
	if a == nil {
		return nil
	}
	if a.Codes != nil {
		return a.Codes
	}
	if t := d.Types[a.Type]; t != nil {
		return t.Codes
	}
	return nil
}

// Find gives a field or group by name anywhere under this one.
func (d *Def) Find(name string) *Def {
	if d.Name == name {
		return d
	}
	for _, k := range d.Kids {
		if f := k.Find(name); f != nil {
			return f
		}
	}
	return nil
}

// Say gives the words for a code of a field's type, or the code itself.
func (d *Dict) Say(typeName, code string) string {
	if t := d.Types[typeName]; t != nil && t.codes[code] != "" {
		return t.codes[code]
	}
	switch typeName {
	case "ANSIStateCode":
		if s := d.States[code]; s != "" {
			return s
		}
	case "ANSICountyCode":
		if c := d.Counties[code]; c != "" {
			return c
		}
	case "CityGnisCode":
		if c, ok := d.Cities[code]; ok {
			return c[0] + ", " + d.States[c[1]]
		}
	}
	if l := d.listed[typeName]; l != nil && l[code] != "" {
		return l[code]
	}
	return code
}

// Title gives a field's name in words.
func (d *Dict) Title(name string) string {
	if t := d.Names[name]; t != "" {
		return t
	}
	return name
}

// City is one place with its GNIS number, which is how NEMSIS writes a city.
type City struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	State    string `json:"state"`
	Counties string `json:"counties"`
}

// FindCities gives places whose name starts with, or contains, the words. state is a
// two-digit number or empty.
func (d *Dict) FindCities(words, state string, most int) []City {
	words = strings.ToLower(strings.TrimSpace(words))
	out := []City{}
	if words == "" {
		return out
	}
	for _, starts := range []bool{true, false} {
		for _, c := range d.cityList {
			if state != "" && c[2] != state {
				continue
			}
			name := strings.ToLower(c[1])
			if has := strings.HasPrefix(name, words); has != starts || !has && !strings.Contains(name, words) {
				continue
			}
			out = append(out, City{c[0], c[1], d.States[c[2]], c[3]})
		}
	}
	slices.SortStableFunc(out, func(a, b City) int {
		an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name)
		return score(bn, words) - score(an, words)
	})
	if len(out) > most {
		out = out[:most]
	}
	return out
}

func score(name, words string) int {
	switch {
	case name == words:
		return 2
	case strings.HasPrefix(name, words):
		return 1
	}
	return 0
}
