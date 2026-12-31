// Command crosscheck compares two roads from one chart to a claim: our own app
// reading our own chart, and intake reading the same chart as a NEMSIS file. Every
// difference is printed with how often it happens, so none stays hidden.
//
//	cd world && go run . year -out /tmp/year     # makes the charts
//	cd intake/tools/crosscheck && go run . -agencies /tmp/year/charting-agencies.json -events /tmp/year/charts.jsonl
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/charting/chart"
	chartfile "loadedmile/charting/nemsis"
	"loadedmile/charting/setup"
	"loadedmile/claims/engine"
	"loadedmile/intake/care"
	"loadedmile/intake/nemsis"
)

func main() {
	agencies := flag.String("agencies", "", "charting's agencies file")
	events := flag.String("events", "", "chart entries, one JSON line each")
	show := flag.Int("show", 2, "examples of each difference")
	save := flag.String("save", "", "write the NEMSIS files to this folder")
	shape := flag.Bool("shape", false, "let the app read intake through charting's own API shape")
	zone := flag.String("zone", "America/Chicago", "the agencies' time zone. The charts of world carry one offset all year: Etc/GMT+6")
	flag.Parse()
	raw, err := os.ReadFile(*agencies)
	die(err)
	file, err := setup.Read(raw)
	die(err)
	f, err := os.Open(*events)
	die(err)
	defer f.Close()
	charts := map[string][]chart.Record{}
	var order []string
	s := bufio.NewScanner(f)
	s.Buffer(nil, 64<<20)
	for n := int64(1); s.Scan(); n++ {
		var r chart.Record
		die(json.Unmarshal(s.Bytes(), &r.Event))
		r.Seq = n
		k := r.AgencyID + "/" + r.TripID
		if charts[k] == nil {
			order = append(order, k)
		}
		charts[k] = append(charts[k], r)
	}
	die(s.Err())
	diffs, examples := map[string]int{}, map[string][]string{}
	asks := map[string]int{}
	same, read := 0, 0
	for _, k := range order {
		st := chart.Fold(charts[k], time.Now())
		if st == nil || st.Status != "finished" {
			continue
		}
		a := file.Agency(st.AgencyID)
		x, err := chartfile.Export(st, a)
		die(err)
		if *save != "" {
			die(os.WriteFile(*save+"/"+st.TripID+".xml", x, 0o644))
		}
		doc, err := json.Marshal(st.Document())
		die(err)
		ours := &parts.Agency{AgencyID: a.AgencyID}
		theirs := &care.Agency{AgencyID: a.AgencyID, State: a.State, TimeZone: *zone}
		for _, c := range a.Crew {
			name := c.FirstName + " " + c.LastName
			ours.Crew = append(ours.Crew, parts.Crew{UserID: c.UserID, Name: name})
			theirs.Staff = append(theirs.Staff, care.Person{Numbers: []string{c.UserID, c.StateID}, Name: name, Level: c.Level})
		}
		one, err := parts.TranslateChart(ours, st.TripID, doc)
		die(err)
		got, faults, err := nemsis.Read(x)
		die(err)
		if len(faults) > 0 {
			die(fmt.Errorf("%s: %v", k, faults))
		}
		two, err := care.ReadChart(theirs, st.TripID, got.Reports[0])
		die(err)
		read++
		if *shape { // the other door: our app reading intake as if it were charting
			payers := two.Trip.Payers
			doc, err := json.Marshal(care.AsCharting(two, got.Reports[0].Root, theirs.TimeZone))
			die(err)
			three, err := parts.TranslateChart(ours, st.TripID, doc)
			die(err)
			if len(payers) > 0 && (three.MemberID != payers[0].MemberID || three.PayerName != payers[0].Name) {
				diffs["(insurance)"]++
			}
			two.Trip = three.Trip
		}
		two.Trip.Payers = nil // our own chart keeps the insurance beside the trip
		for _, q := range two.Questions {
			asks[q.Code]++
		}
		d := map[string]string{}
		compare("", tree(one.Trip), tree(two.Trip), d)
		if len(d) == 0 {
			same++
		}
		for p, v := range d {
			diffs[p]++
			if len(examples[p]) < *show {
				examples[p] = append(examples[p], st.TripID+": "+v)
			}
		}
	}
	fmt.Printf("%d charts, %d the same in every field\n", read, same)
	keys := make([]string, 0, len(diffs))
	for k := range diffs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return diffs[keys[i]] > diffs[keys[j]] || diffs[keys[i]] == diffs[keys[j]] && keys[i] < keys[j]
	})
	for _, k := range keys {
		fmt.Printf("%6d  %s\n", diffs[k], k)
		for _, e := range examples[k] {
			fmt.Println("          " + e)
		}
	}
	fmt.Println("questions:", asks)
}

func tree(t engine.Trip) any {
	b, err := json.Marshal(t)
	die(err)
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	die(d.Decode(&v))
	return v
}

func compare(path string, a, b any, out map[string]string) {
	x, ok1 := a.(map[string]any)
	y, ok2 := b.(map[string]any)
	if ok1 && ok2 {
		for k := range x {
			compare(strings.TrimPrefix(path+"."+k, "."), x[k], y[k], out)
		}
		for k := range y {
			if _, there := x[k]; !there {
				compare(strings.TrimPrefix(path+"."+k, "."), nil, y[k], out)
			}
		}
		return
	}
	if l, ok := b.([]any); ok && a == nil && len(l) == 0 {
		return
	}
	if !reflect.DeepEqual(a, b) {
		p, _ := json.Marshal(a)
		q, _ := json.Marshal(b)
		out[path] = fmt.Sprintf("app %.160s, intake %.160s", p, q)
	}
}

func die(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "crosscheck:", err)
		os.Exit(1)
	}
}
