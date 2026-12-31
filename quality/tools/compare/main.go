// Compare checks this program's measures against nemsqar, a separate program in R that
// was written by others from the same national specifications.
//
//	go run ./tools/compare make DIR 5000 1     writes 5,000 random charts as tables for R, and our results
//	Rscript tools/compare/nemsqar.R DIR        lets nemsqar work them out
//	go run ./tools/compare look DIR            says where the two differ
package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/quality/measure"
	"loadedmile/quality/sample"
	"loadedmile/state/nemsis"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) < 3 {
		log.Fatal("say make or look, and a folder")
	}
	dir := os.Args[2]
	if os.Args[1] == "look" {
		look(dir)
		return
	}
	count, _ := strconv.Atoi(os.Args[3])
	seed, _ := strconv.ParseUint(os.Args[4], 10, 64)
	make_(dir, count, seed)
}

func num(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', -1, 64)
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02 15:04:05")
}

func j(s []string) string { return strings.Join(s, ", ") }

func make_(dir string, count int, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 7))
	tables := map[string][][]string{
		"patient":     {{"id", "age", "unit"}},
		"response":    {{"id", "service", "delay", "toscene"}},
		"arrest":      {{"id", "arrest"}},
		"situation":   {{"id", "injured", "symptom", "symptoms", "primary", "second"}},
		"injury":      {{"id", "cause", "high", "moderate", "feet"}},
		"exam":        {{"id", "weight", "length", "limb", "neuro", "lung", "chest"}},
		"disposition": {{"id", "facility", "position", "mode", "alert", "eval", "transport"}},
		"vitals":      {{"id", "at", "ecg", "sbp", "dbp", "hr", "spo2", "rr", "effort", "etco2", "glucose", "motor", "gcs", "avpu", "pain", "strokeresult", "strokescale"}},
		"medications": {{"id", "med", "route"}},
		"procedures":  {{"id", "at", "before", "proc", "attempts", "success"}},
		"airway":      {{"id", "at", "how"}},
		"ours":        {{"measure", "id", "met", "why"}},
	}
	add := func(t string, row ...string) { tables[t] = append(tables[t], row) }
	charts := map[string]*measure.Facts{}
	for i := range count {
		made, x := sample.Wild(r, i)
		file, wrong, err := sample.File(made, x)
		if err != nil || len(wrong) > 0 {
			log.Fatal(err, wrong)
		}
		top, err := nemsis.Read(bytes.NewReader(file)) // the measures see only what is in the file
		if err != nil {
			log.Fatal(err)
		}
		f := measure.Read(top)[0]
		id := f.Number
		charts[id] = f
		age, unit := num(f.AgeYears), "2516009"
		if x.AgeUnit != "" {
			age, unit = x.Age, x.AgeUnit
		}
		if age == "" {
			unit = ""
		}
		add("patient", id, age, unit)
		add("response", id, f.Service, j(f.SceneDelay), j(f.ToScene))
		add("arrest", id, f.Arrest)
		symptom, others := "", ""
		if len(f.Symptoms) > 0 {
			symptom, others = f.Symptoms[0], j(f.Symptoms[1:])
		}
		second := ""
		if len(f.Impressions) > 1 {
			second = j(f.Impressions[1:])
		}
		add("situation", id, map[string]string{"yes": "9922005", "no": "9922001"}[f.Injured], symptom, others, f.Primary, second)
		add("injury", id, j(f.Causes), j(f.High), j(f.Moderate), num(f.FallFeet))
		add("exam", id, num(f.WeightKG), f.LengthColor, j(f.Limbs), j(f.Neuro), j(f.Lungs), j(f.Chest))
		place := "OTHER"
		if slices.ContainsFunc(f.Designation, func(c string) bool { return c >= "9908021" && c <= "9908029" }) {
			place = "TRAUMA"
		}
		add("disposition", id, place, j(f.Position), j(f.TransportMode), j(f.Alert), f.Eval, f.Transport)
		for _, v := range f.Vitals {
			add("vitals", id, stamp(v.At), j(v.ECG), num(v.SBP), num(v.DBP), num(v.HR), num(v.SpO2), num(v.RR), v.Effort, num(v.ETCO2), num(v.Glucose), v.Motor, num(v.GCS), v.AVPU, num(v.Pain), v.StrokeResult, v.StrokeScale)
		}
		if len(f.Vitals) == 0 {
			add("vitals", append([]string{id}, make([]string, 16)...)...)
		}
		for _, m := range f.Meds {
			add("medications", id, m.Code, m.Route)
		}
		if len(f.Meds) == 0 {
			add("medications", id, "", "")
		}
		for _, p := range f.Procs {
			before := "9923001"
			if p.Before {
				before = "9923003"
			}
			add("procedures", id, stamp(p.At), before, p.Code, num(p.Attempts), map[string]string{"yes": "9923003", "no": "9923001"}[p.Success])
		}
		if len(f.Procs) == 0 {
			add("procedures", append([]string{id}, make([]string, 5)...)...)
		}
		for _, a := range f.Airways {
			add("airway", id, stamp(a.At), j(a.How))
		}
		if len(f.Airways) == 0 {
			add("airway", id, "", "")
		}
		for _, x := range measure.Look(f) {
			add("ours", x.ID, id, strconv.FormatBool(x.Met), x.Why)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Fatal(err)
	}
	for name, rows := range tables {
		out, err := os.Create(filepath.Join(dir, name+".csv"))
		if err != nil {
			log.Fatal(err)
		}
		w := csv.NewWriter(out)
		_ = w.WriteAll(rows)
		if err := cmpErr(w.Error(), out.Close()); err != nil {
			log.Fatal(err)
		}
	}
	b, _ := json.Marshal(charts)
	if err := os.WriteFile(filepath.Join(dir, "charts.json"), b, 0o644); err != nil {
		log.Fatal(err)
	}
}

func cmpErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func table(path string) [][]string {
	f, err := os.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		log.Fatal(err)
	}
	return rows[1:]
}

// tally is how often a chart was counted and met for one measure.
type tally struct{ counted, met int }

func look(dir string) {
	read := func(name string) map[string]map[string]tally {
		out := map[string]map[string]tally{}
		for _, r := range table(filepath.Join(dir, name+".csv")) {
			if out[r[0]] == nil {
				out[r[0]] = map[string]tally{}
			}
			t := out[r[0]][r[1]]
			t.counted++
			if strings.EqualFold(r[2], "true") {
				t.met++
			}
			out[r[0]][r[1]] = t
		}
		return out
	}
	charts := map[string]*measure.Facts{}
	b, err := os.ReadFile(filepath.Join(dir, "charts.json"))
	if err != nil {
		log.Fatal(err)
	}
	if err := json.Unmarshal(b, &charts); err != nil {
		log.Fatal(err)
	}
	ours, theirs := read("ours"), read("theirs")
	fmt.Printf("%-16s %8s %8s %8s %9s %9s %9s  %s\n", "measure", "charts", "ours", "theirs", "same", "explained", "open", "why they differ")
	left := 0
	for _, m := range measure.All {
		o, t := ours[m.ID], theirs[m.ID]
		same, open, why := 0, 0, map[string]int{}
		for id, f := range charts {
			a, b := o[id], t[id]
			if a == b {
				same++
				continue
			}
			if w := explain(m.ID, f, a, b); w != "" {
				why[w]++
				continue
			}
			open++
			if open <= 3 && len(os.Args) > 3 {
				x, _ := json.Marshal(f)
				fmt.Println(m.ID, id, "ours", a, "theirs", b, string(x))
			}
		}
		left += open
		known, says := 0, []string{}
		for w, n := range why {
			known += n
			says = append(says, fmt.Sprintf("%d: %s", n, w))
		}
		slices.Sort(says)
		fmt.Printf("%-16s %8d %8d %8d %9d %9d %9d  %s\n", m.ID, len(charts), len(o), len(t), same, known, open, strings.Join(says, "; "))
	}
	if left > 0 {
		os.Exit(1)
	}
}

// explain names the known reason why the two differ on a chart, if there is one.
func explain(id string, f *measure.Facts, ours, theirs tally) string {
	age := 999.0
	if f.AgeYears != nil {
		age = *f.AgeYears
	}
	has := func(codes ...string) bool {
		return slices.ContainsFunc(f.Procs, func(p measure.Proc) bool { return slices.Contains(codes, p.Code) })
	}
	newborn := age <= 1/365.0
	onlyOurs, onlyTheirs := ours.counted > theirs.counted, theirs.counted > ours.counted
	oursMet := ours.counted == theirs.counted && ours.met > theirs.met
	switch id {
	case "Hypoglycemia-01":
		if oursMet && has("710925007", "225285007") {
			return "food given counts, as the national list says; nemsqar has the list and does not use it"
		}
		if !oursMet && ours.counted == theirs.counted && has("57485005") {
			return "nemsqar takes oxygen therapy (57485005) for glucose (4850), because it looks for codes anywhere in the text"
		}
	case "Trauma-04", "Trauma-14":
		sbp := func(test func(float64) bool) bool {
			return slices.ContainsFunc(f.Vitals, func(v measure.Vital) bool { return v.SBP != nil && test(*v.SBP) })
		}
		if onlyTheirs && age < 10 && sbp(func(x float64) bool { return x >= 70+2*age }) {
			return "nemsqar counts a child's pressure as dangerous when it is normal (it says at least 70 plus twice the age, where the national guide says below)"
		}
		if onlyOurs && slices.ContainsFunc(f.High, func(c string) bool { return c >= "2903023" }) {
			return "NEMSIS has added codes for the 2021 triage guide that nemsqar does not know"
		}
		if onlyOurs && age >= 65 && sbp(func(x float64) bool { return x < 110 }) {
			return "pressure under 110 at 65 or older is in the national guide; nemsqar works it out and does not use it"
		}
		if onlyOurs && age < 10 && sbp(func(x float64) bool { return x < 70+2*age }) {
			return "low pressure for a child's age is in the national guide; nemsqar has it the wrong way round"
		}
	case "Respiratory-01":
		if onlyOurs && slices.Contains(f.Impressions, "J45") {
			return "asthma is J45 in NEMSIS's own list now; nemsqar knows only J45.901 here"
		}
	case "Asthma-01":
		if onlyTheirs && (f.AgeYears == nil || age < 2) {
			return "the national measure starts at age 2"
		}
	case "Respiratory-02":
		if onlyTheirs && newborn {
			return "newborns under a day are left out"
		}
	case "Pediatrics-03b":
		if onlyOurs && (f.WeightKG != nil || f.LengthColor != "") && slices.ContainsFunc(f.Meds, func(m measure.Med) bool { return m.Route == "9927009" || m.Route == "9927049" }) {
			return "a weight-free medication is an exception only when no weight is on the chart"
		}
	case "Airway-01", "Airway-05":
		if onlyOurs && f.AgeYears == nil {
			return "a patient with no age on the chart is not taken for a newborn"
		}
		if onlyOurs && age > 0.9/365 && age < 1.1/365 {
			return "a patient of one day is not under a day old"
		}
		if id == "Airway-05" && onlyOurs && twice(f.Procs) {
			return "nemsqar takes two entries of one procedure in the same minute for one"
		}
	case "Airway-18":
		if oursMet && len(f.Airways) == 0 {
			return "a chart without the airway confirmation part is judged by its end-tidal CO2"
		}
	case "Safety-04":
		if onlyTheirs && f.Transport != "4230001" && f.Transport != "4230003" && f.Transport != "4230007" {
			return "a child who was not transported needs no car seat"
		}
		if onlyTheirs && slices.Contains(f.High, "2903019") {
			return "nemsqar has a slip in the code for a pressure under 90 (3903019 for 2903019)"
		}
		if onlyTheirs && len(f.Procs) > 1 {
			return "nemsqar looks only at the first procedure for a long board or an airway"
		}
	}
	return ""
}

func twice(list []measure.Proc) bool {
	seen := map[string]bool{}
	for _, p := range list {
		k := fmt.Sprint(p.At, p.Code)
		if seen[k] {
			return true
		}
		seen[k] = true
	}
	return false
}
