// Package rulebook holds dated ambulance billing rules and rates and answers
// questions with the rules in force on the trip date. It never guesses: when no
// confirmed rule covers a date, or a fact is missing, it says so.
package rulebook

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

//go:embed data
var builtIn embed.FS

const (
	Medicare      = "medicare"
	TexasMedicaid = "texas_medicaid" // fee-for-service only, not managed care plans

	Verified   = "verified"
	Unverified = "unverified"
)

// Rule is one dated version of one rule. Versions of a rule never overlap.
type Rule struct {
	RuleID    string `json:"rule_id"`
	Payer     string `json:"payer"`
	Topic     string `json:"topic"`
	Title     string `json:"title"`
	Statement string `json:"statement"`
	// StartDate is official when the source sets it, or checked_from when the
	// rule is older than the first date this rulebook covers.
	StartDate  Date   `json:"start_date"`
	StartBasis string `json:"start_basis"`
	// EndDate is official when the source sets it, or review_by when the source
	// sets no end. After a review_by date a person must confirm the rule again.
	EndDate  Date   `json:"end_date"`
	EndBasis string `json:"end_basis"`
	// DateBasis says which date picks the version. Almost always trip_date.
	DateBasis  string                     `json:"date_basis"`
	Status     string                     `json:"status"`
	WhyNot     string                     `json:"why_unverified,omitempty"`
	CheckedOn  Date                       `json:"checked_on"`
	Sources    []Citation                 `json:"sources"`
	Params     map[string]json.RawMessage `json:"params"`
	ApprovedBy string                     `json:"approved_by,omitempty"`
	ApprovedAt string                     `json:"approved_at,omitempty"`
	DraftID    string                     `json:"draft_id,omitempty"`
}

// Citation points at the official text. Quote is a short phrase that must still
// be in the source. Extract is a pattern whose named groups are param values.
type Citation struct {
	SourceID string `json:"source_id"`
	Section  string `json:"section"`
	Quote    string `json:"quote"`
	Extract  string `json:"extract,omitempty"`
}

func (r *Rule) Version() string { return r.RuleID + "@" + string(r.StartDate) }

func (r *Rule) covers(d Date) bool { return d >= r.StartDate && d <= r.EndDate }

// param reads one value. Params are checked when a rule is loaded, so a failure
// here is a programming mistake.
func param[T any](r *Rule, name string) T {
	var v T
	raw, ok := r.Params[name]
	if !ok {
		panic("rule " + r.Version() + " has no param " + name)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		panic("rule " + r.Version() + " param " + name + ": " + err.Error())
	}
	return v
}

func has(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// TestCase is a worked example with the answer a person read from the source.
type TestCase struct {
	Name   string         `json:"name"`
	Rules  []string       `json:"rules"`
	Ask    Request        `json:"ask"`
	Expect map[string]any `json:"expect"`
}

// Book is one consistent set of rules, tables and tests. It never changes after
// it is built, so many callers can ask it at once.
type Book struct {
	rules     map[string][]*Rule
	tables    map[string]*table
	sources   map[string]*Source
	tests     []TestCase
	contracts []Contract
	version   string
}

type contents struct {
	Rules  []*Rule           `json:"rules"`
	Tables map[string]string `json:"tables,omitempty"`
	Tests  []TestCase        `json:"tests"`
}

func strict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("there is extra text after the JSON")
	}
	return nil
}

func builtInContents() (*contents, []*Source, error) {
	c := &contents{Tables: map[string]string{}}
	var sources []*Source
	for _, part := range []string{"medicare", "texas_medicaid"} {
		var rules []*Rule
		raw, err := builtIn.ReadFile("data/rules_" + part + ".json")
		if err != nil {
			return nil, nil, err
		}
		if err := strict(raw, &rules); err != nil {
			return nil, nil, fmt.Errorf("rules_%s.json: %w", part, err)
		}
		c.Rules = append(c.Rules, rules...)
		var tests []TestCase
		if raw, err = builtIn.ReadFile("data/tests_" + part + ".json"); err != nil {
			return nil, nil, err
		}
		if err := strict(raw, &tests); err != nil {
			return nil, nil, fmt.Errorf("tests_%s.json: %w", part, err)
		}
		c.Tests = append(c.Tests, tests...)
	}
	raw, err := builtIn.ReadFile("data/sources.json")
	if err != nil {
		return nil, nil, err
	}
	if err := strict(raw, &sources); err != nil {
		return nil, nil, fmt.Errorf("sources.json: %w", err)
	}
	files, err := builtIn.ReadDir("data/tables")
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		raw, err := builtIn.ReadFile("data/tables/" + f.Name())
		if err != nil {
			return nil, nil, err
		}
		c.Tables[strings.TrimSuffix(f.Name(), ".csv")] = string(raw)
	}
	return c, sources, nil
}

// build checks everything and refuses a book with any fault in it.
func build(c *contents, sources []*Source, contracts []Contract) (*Book, error) {
	b := &Book{rules: map[string][]*Rule{}, tables: map[string]*table{}, sources: map[string]*Source{}, tests: c.Tests, contracts: contracts}
	for _, s := range sources {
		if b.sources[s.SourceID] != nil {
			return nil, fmt.Errorf("source %s is listed twice", s.SourceID)
		}
		b.sources[s.SourceID] = s
	}
	for name, text := range c.Tables {
		t, err := parseTable(text)
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", name, err)
		}
		b.tables[name] = t
	}
	for _, r := range c.Rules {
		if err := b.check(r); err != nil {
			return nil, fmt.Errorf("rule %s: %w", r.Version(), err)
		}
		b.rules[r.RuleID] = append(b.rules[r.RuleID], r)
	}
	for id, list := range b.rules {
		sort.Slice(list, func(i, j int) bool { return list[i].StartDate < list[j].StartDate })
		for i := 1; i < len(list); i++ {
			if list[i].StartDate <= list[i-1].EndDate {
				return nil, fmt.Errorf("rule %s has two versions in force on %s", id, list[i].StartDate)
			}
		}
	}
	raw, err := json.Marshal(struct {
		R map[string][]*Rule
		T map[string]string
	}{b.rules, c.Tables})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	b.version = hex.EncodeToString(sum[:6])
	return b, nil
}

func (b *Book) check(r *Rule) error {
	f, ok := families[r.RuleID]
	if !ok {
		return fmt.Errorf("the program has no rule with this rule_id")
	}
	if want := strings.SplitN(r.RuleID, ".", 3); r.Payer != want[0] || r.Topic != want[1] {
		return fmt.Errorf("payer and topic must match the rule_id")
	}
	for name, d := range map[string]Date{"start_date": r.StartDate, "end_date": r.EndDate, "checked_on": r.CheckedOn} {
		if _, err := ParseDate(string(d)); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	switch {
	case r.EndDate < r.StartDate:
		return fmt.Errorf("it ends before it starts")
	case r.StartBasis != "official" && r.StartBasis != "checked_from":
		return fmt.Errorf("start_basis must be official or checked_from")
	case r.EndBasis != "official" && r.EndBasis != "review_by":
		return fmt.Errorf("end_basis must be official or review_by")
	case r.DateBasis != f.dateBasis():
		return fmt.Errorf("date_basis must be %s", f.dateBasis())
	case r.Title == "" || r.Statement == "":
		return fmt.Errorf("title and statement are required")
	case r.Status != Verified && r.Status != Unverified:
		return fmt.Errorf("status must be verified or unverified")
	case r.Status == Unverified && r.WhyNot == "":
		return fmt.Errorf("an unverified rule must say why")
	case r.Status == Verified && r.WhyNot != "":
		return fmt.Errorf("a verified rule cannot have why_unverified")
	case len(r.Sources) == 0:
		return fmt.Errorf("an official source is required")
	}
	for _, c := range r.Sources {
		if b.sources[c.SourceID] == nil {
			return fmt.Errorf("there is no source called %s", c.SourceID)
		}
		if c.Section == "" || (c.Quote == "" && r.Status == Verified) {
			return fmt.Errorf("each source needs a section and a quote")
		}
		if c.Extract != "" {
			re, err := compileExtract(c.Extract)
			if err != nil {
				return fmt.Errorf("extract: %w", err)
			}
			for _, name := range re.SubexpNames() {
				if name != "" && f.Params[name] != kindInt {
					return fmt.Errorf("extract names %s, which is not a whole-number param", name)
				}
			}
		}
	}
	if len(r.Params) == 0 && r.Status == Unverified {
		return nil // nothing is known yet, and nothing may use it
	}
	for name := range r.Params {
		if _, ok := f.Params[name]; !ok {
			return fmt.Errorf("unknown param %s", name)
		}
	}
	for name, kind := range f.Params {
		raw, ok := r.Params[name]
		if !ok {
			return fmt.Errorf("param %s is missing", name)
		}
		if err := kind.check(raw); err != nil {
			return fmt.Errorf("param %s: %w", name, err)
		}
		if kind == kindTable {
			if n := param[string](r, name); b.tables[n] == nil {
				return fmt.Errorf("there is no table called %s", n)
			}
		}
	}
	return nil
}

type paramKind int

const (
	kindInt paramKind = iota + 1
	kindText
	kindTextList
	kindTextMap
	kindIntMap
	kindDates
	kindTable
)

func (k paramKind) check(raw json.RawMessage) error {
	var err error
	switch k {
	case kindInt:
		var v int64
		if err = strict(raw, &v); err == nil && v < 0 {
			err = fmt.Errorf("it cannot be negative")
		}
	case kindText, kindTable:
		var v string
		if err = strict(raw, &v); err == nil && v == "" {
			err = fmt.Errorf("it is empty")
		}
	case kindTextList:
		var v []string
		if err = strict(raw, &v); err == nil && len(v) == 0 {
			err = fmt.Errorf("the list is empty")
		}
	case kindTextMap:
		var v map[string]string
		if err = strict(raw, &v); err == nil && len(v) == 0 {
			err = fmt.Errorf("it is empty")
		}
	case kindIntMap:
		var v map[string]int64
		if err = strict(raw, &v); err == nil && len(v) == 0 {
			err = fmt.Errorf("it is empty")
		}
		for _, n := range v {
			if n < 0 {
				err = fmt.Errorf("an amount is negative")
			}
		}
	case kindDates:
		var v []Date
		if err = strict(raw, &v); err == nil && len(v) == 0 {
			err = fmt.Errorf("the list is empty")
		}
	}
	return err
}

type family struct {
	Params map[string]paramKind
	Basis  string
}

func (f family) dateBasis() string {
	if f.Basis == "" {
		return "trip_date"
	}
	return f.Basis
}

type p = map[string]paramKind

// families lists every rule the program knows how to use and the values each needs.
var families = map[string]family{
	"medicare.level.ground":              {Params: p{"codes": kindTextMap, "als2_min_iv_doses": kindInt, "als2_procedures": kindTextList}},
	"medicare.level.specialty_care":      {Params: p{"code": kindText, "facility_codes": kindTextList}},
	"medicare.level.air":                 {Params: p{"codes": kindTextMap}},
	"medicare.level.paramedic_intercept": {Params: p{"code": kindText}},
	"medicare.level.death":               {Params: p{"modifier": kindText, "emergency_code": kindText, "other_code": kindText}},
	"medicare.mileage.rounding":          {Params: p{"codes": kindTextMap, "whole_miles_from": kindInt}},
	"medicare.mileage.nearest":           {},
	"medicare.modifiers.route":           {Params: p{"origins": kindTextList, "destinations": kindTextList}},
	"medicare.modifiers.multiple":        {Params: p{"modifier": kindText}},
	"medicare.modifiers.institution":     {Params: p{"arranged": kindText, "direct": kindText}},
	"medicare.destination.covered":       {Params: p{"facilities": kindTextList, "home": kindTextList, "dialysis": kindTextList, "diagnostic": kindTextList, "not_covered": kindTextList}},
	"medicare.destination.inpatient":     {},
	"medicare.pcs.repetitive":            {Params: p{"days_before": kindInt, "signers": kindTextList}},
	"medicare.pcs.nonrepetitive":         {Params: p{"hours": kindInt, "wait_days": kindInt, "physician": kindTextList, "others": kindTextList}},
	"medicare.signature.who":             {Params: p{"others": kindTextList}},
	"medicare.signature.crew":            {Params: p{"keep_years": kindInt, "facility_proof": kindTextList}},
	"medicare.prior_auth.rsnat":          {Params: p{"codes": kindTextList, "free_round_trips": kindInt, "trips_in_ten_days": kindInt, "weeks": kindInt}},
	"medicare.prior_auth.review_time":    {Params: p{"days": kindInt, "day_type": kindText}, Basis: "request_date"},
	"medicare.deadline.filing":           {Params: p{"years": kindInt}},
	"medicare.deadline.holidays":         {Params: p{"fixed": kindTextList, "floating": kindTextList}, Basis: "deadline_date"},
	"medicare.deadline.redetermination":  {Params: p{"days": kindInt, "receipt_days": kindInt}},
	"medicare.deadline.reconsideration":  {Params: p{"days": kindInt, "receipt_days": kindInt}},
	"medicare.deadline.alj_hearing":      {Params: p{"days": kindInt, "receipt_days": kindInt}},
	"medicare.deadline.council":          {Params: p{"days": kindInt, "receipt_days": kindInt}},
	"medicare.deadline.court":            {Params: p{"days": kindInt, "receipt_days": kindInt}},
	"medicare.deadline.minimums":         {Params: p{"alj_cents": kindInt, "court_cents": kindInt}, Basis: "filing_date"},
	"medicare.rates.fee_schedule":        {Params: p{"table": kindTable}},
	"medicare.rates.zip_areas":           {Params: p{"table": kindTable}},
	"medicare.rates.add_ons":             {Params: p{"urban_hundredths_percent": kindInt, "rural_hundredths_percent": kindInt, "super_rural_hundredths_percent": kindInt}},
	"medicare.rates.inflation":           {Params: p{"tenths_percent": kindInt}},
	"medicare.rates.rural_miles":         {Params: p{"first_miles": kindInt}},
	"medicare.rates.multiple":            {Params: p{"two_base_percent": kindInt, "two_miles_percent": kindInt, "more_base_percent": kindInt}},
	"medicare.rates.lesser_of":           {},
	"medicare.rates.dialysis_cut":        {Params: p{"percent": kindInt, "code": kindText}},
	"medicare.rates.data_reporting_cut":  {Params: p{"percent": kindInt}},

	"texas_medicaid.level.ground":             {Params: p{"codes": kindTextMap, "als2_min_iv_doses": kindInt, "als2_procedures": kindTextList}},
	"texas_medicaid.level.specialty_care":     {Params: p{"code": kindText, "facility_codes": kindTextList}},
	"texas_medicaid.level.air":                {Params: p{"codes": kindTextMap}},
	"texas_medicaid.level.treatment_in_place": {Params: p{"destination": kindText, "origins": kindTextList, "codes": kindTextList}},
	"texas_medicaid.level.death":              {},
	"texas_medicaid.mileage.actual":           {Params: p{"codes": kindTextMap}},
	"texas_medicaid.mileage.part_miles":       {Params: p{"rounding": kindText}},
	"texas_medicaid.modifiers.route":          {Params: p{"origins": kindTextList, "destinations": kindTextList, "alternative": kindTextList}},
	"texas_medicaid.modifiers.emergency":      {Params: p{"modifier": kindText}},
	"texas_medicaid.modifiers.multiple":       {Params: p{"modifier": kindText}},
	"texas_medicaid.destination.emergency":    {Params: p{"hospital_transfers": kindTextList}},
	"texas_medicaid.destination.nonemergency": {},
	"texas_medicaid.destination.inpatient":    {},
	"texas_medicaid.pcs.request_form":         {Params: p{"one_time": kindTextList, "recurring": kindTextList, "exception": kindTextList}},
	"texas_medicaid.signature.patient":        {},
	"texas_medicaid.signature.provider":       {},
	"texas_medicaid.prior_auth.nonemergency":  {Params: p{"late_business_days": kindInt, "early_days": kindInt, "recurring_days": kindInt}},
	"texas_medicaid.prior_auth.out_of_state":  {Params: p{"border_miles": kindInt}},
	"texas_medicaid.prior_auth.qmb":           {},
	"texas_medicaid.deadline.filing":          {Params: p{"days": kindInt, "federal_days": kindInt}},
	"texas_medicaid.deadline.out_of_state":    {Params: p{"days": kindInt}},
	"texas_medicaid.deadline.after_medicare":  {Params: p{"days": kindInt}},
	"texas_medicaid.deadline.after_other":     {Params: p{"days": kindInt}},
	"texas_medicaid.deadline.added_later":     {Params: p{"days": kindInt, "federal_days": kindInt}},
	"texas_medicaid.deadline.appeal":          {Params: p{"days": kindInt}},
	"texas_medicaid.deadline.second_appeal":   {Params: p{"days": kindInt, "months_from_trip": kindInt}},
	"texas_medicaid.deadline.holidays":        {Params: p{"dates": kindDates}, Basis: "deadline_date"},
	"texas_medicaid.rates.transport":          {Params: p{"fees_cents": kindIntMap}},
	"texas_medicaid.rates.supplies":           {Params: p{"fees_cents": kindIntMap, "most_units": kindIntMap}},
	"texas_medicaid.rates.multiple":           {Params: p{"base_percent": kindInt}},
	"texas_medicaid.rates.lesser_of":          {},
}

// Rules lists rule versions. Empty filters match everything.
func (b *Book) Rules(payer, topic string, on Date) []*Rule {
	var out []*Rule
	for _, list := range b.rules {
		for _, r := range list {
			if (payer == "" || r.Payer == payer) && (topic == "" || r.Topic == topic) && (on == "" || r.covers(on)) {
				out = append(out, r)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version() < out[j].Version() })
	return out
}

// Version changes whenever any rule or rate changes.
func (b *Book) Version() string { return b.version }
