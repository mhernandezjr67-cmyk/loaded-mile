// Command learn runs the learning package on JSON files.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"loadedmile/learning"
	"loadedmile/learning/sample"
)

const usage = `learn <command> [flags]

  sample    write a made-up history             -out book.json -seed 1 -trips 9000
  run       predict, find lost money, update rules, write daily briefs
                                                -in book.json -rules rules.json -out out
  month     write monthly reports               -in book.json -rules rules.json -out out -month 2026-11
  contracts each payer next to Medicare         -in book.json -out out
  accuracy  test on claims it has not seen      -in book.json -train-to 2026-07-31 -out out
  approve   turn a proposed rule on             -rules rules.json -id rule-... -by "Name" -date YYYY-MM-DD
  close     reject a rule or switch it off      -rules rules.json -id rule-... -by "Name" -date YYYY-MM-DD -why "..."
  trial     accuracy on fresh made-up histories -from 101 -to 110
  trial-watch     changes noticed and false alarms, day by day      -from 101 -to 110
  trial-forecast  past forecasts against what came in               -from 101 -to 110, or -in book.json
`

func main() {
	if err := do(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func do(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	in, out, rules := f.String("in", "book.json", "input file"), f.String("out", "out", "output folder"), f.String("rules", "rules.json", "rules file")
	seed, trips := f.Uint64("seed", 1, "seed"), f.Int("trips", 9000, "number of trips")
	id, by, date, why := f.String("id", "", "rule ID"), f.String("by", "", "person's name"), f.String("date", "", "date"), f.String("why", "", "reason")
	month, trainTo := f.String("month", "", "month"), f.String("train-to", "", "last day it may learn from")
	from, to := f.Uint64("from", 101, "first seed"), f.Uint64("to", 110, "last seed")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "sample":
		b, _ := sample.Make(*seed, *trips)
		path := *out
		if !strings.HasSuffix(path, ".json") {
			path = filepath.Join(path, "book.json")
		}
		return learning.WriteJSON(path, b)
	case "run":
		b, rb, err := both(*in, *rules)
		if err != nil {
			return err
		}
		return run(b, rb, *rules, *out)
	case "month":
		b, rb, err := both(*in, *rules)
		if err != nil {
			return err
		}
		l, err := learning.MonthlyReports(b, *month, rb)
		if err != nil {
			return err
		}
		for _, m := range l {
			if err := write(filepath.Join(*out, "monthly", m.AgencyID+"-"+m.Month), m, m.Markdown()); err != nil {
				return err
			}
		}
		return nil
	case "contracts":
		b, err := learning.ReadFile(*in)
		if err != nil {
			return err
		}
		for _, x := range learning.CompareContracts(b) {
			if err := write(filepath.Join(*out, "contracts", x.AgencyID+"-"+x.To), x, x.Markdown()); err != nil {
				return err
			}
		}
		return nil
	case "accuracy":
		b, err := learning.ReadFile(*in)
		if err != nil {
			return err
		}
		if *trainTo == "" {
			*trainTo = learning.AddDays(b.AsOf, -140)
		}
		a, err := learning.Measure(b, *trainTo)
		if err != nil {
			return err
		}
		fmt.Println(a.Words)
		return learning.WriteJSON(filepath.Join(*out, "accuracy.json"), a)
	case "approve", "close":
		rb, err := learning.ReadRules(*rules)
		if err != nil {
			return err
		}
		if args[0] == "approve" {
			err = rb.Approve(*id, *by, *date)
		} else {
			err = rb.Close(*id, *by, *date, *why)
		}
		if err != nil {
			return err
		}
		return learning.WriteJSON(*rules, rb)
	case "trial":
		return trial(*from, *to, *trips)
	case "trial-watch":
		return watchTrial(*from, *to, *trips)
	case "trial-forecast":
		if *in == "book.json" { // only a book someone names
			*in = ""
		}
		return forecastTrial(*from, *to, *trips, *in)
	}
	return fmt.Errorf("there is no command %q\n\n%s", args[0], usage)
}

func both(in, rules string) (*learning.Book, *learning.RuleBook, error) {
	b, err := learning.ReadFile(in)
	if err != nil {
		return nil, nil, err
	}
	rb, err := learning.ReadRules(rules)
	return b, rb, err
}

func write(path string, v any, page string) error {
	if err := learning.WriteJSON(path+".json", v); err != nil {
		return err
	}
	return learning.WriteText(path+".md", page)
}

func run(b *learning.Book, rb *learning.RuleBook, rules, out string) error {
	var pred *learning.Predictions
	m, err := learning.Train(b)
	switch {
	case err == nil:
		p := m.Predict(b)
		pred = &p
	case errors.Is(err, learning.ErrNotEnough): // everything else still works without predictions
		fmt.Println(err)
		pred = &learning.Predictions{AsOf: b.AsOf, Note: err.Error(), Claims: []learning.Prediction{}}
	default:
		return err
	}
	lost := learning.FindLost(b)
	if err := learning.UpdateRules(b, rb); err != nil {
		return err
	}
	for path, v := range map[string]any{filepath.Join(out, "predictions.json"): pred, filepath.Join(out, "lost_money.json"): lost, filepath.Join(out, "answers.json"): learning.AnswerQuestions(b, rb), filepath.Join(out, "payer_watch.json"): learning.WatchPayers(b, ""), filepath.Join(out, "forecast.json"): learning.ForecastCash(b, ""), rules: rb} {
		if err := learning.WriteJSON(path, v); err != nil {
			return err
		}
	}
	briefs := learning.DailyBriefs(b, lost, pred, rb)
	learning.AddForecasts(b, briefs)
	for _, x := range briefs {
		if err := write(filepath.Join(out, "daily", x.AgencyID+"-"+x.Date), x, x.Markdown()); err != nil {
			return err
		}
	}
	return nil
}

func trial(from, to uint64, trips int) error {
	fmt.Println("seed  tested  denied  flagged  right  caught  reason  AUC    best possible  checklist right/caught")
	var sum, fresh [7]float64
	for s := from; s <= to; s++ {
		b, truth := sample.Make(s, trips)
		if err := b.Prepare(); err != nil {
			return err
		}
		a, err := learning.Measure(b, learning.AddDays(b.AsOf, -140))
		if err != nil {
			return err
		}
		fmt.Printf("%4d  %6d  %6d  %7d  %4.0f%%  %5.0f%%  %5.0f%%  %.3f  %.3f          %.0f%% / %.0f%%\n", s, a.TestClaims, a.TestDenied, a.Model.Flagged, a.Model.Precision*100, a.Model.Recall*100,
			100*float64(a.ReasonRight)/float64(max(a.Model.Caught, 1)), a.AUC, a.RankingOfTruth(b, truth), a.Checklist.Precision*100, a.Checklist.Recall*100)
		for i, v := range []float64{a.Model.Precision, a.Model.Recall, float64(a.ReasonRight) / float64(max(a.Model.Caught, 1)), a.AUC, a.Checklist.Precision, a.Checklist.Recall, a.ChecklistAUC} {
			sum[i] += v
		}
		for _, x := range b.Agencies {
			n, err := learning.MeasureNewAgency(b, learning.AddDays(b.AsOf, -140), x.AgencyID)
			if err != nil {
				return err
			}
			for i, v := range []float64{n.Model.Precision, n.Model.Recall, float64(n.ReasonRight) / float64(max(n.Model.Caught, 1)), n.AUC, n.Checklist.Precision, n.Checklist.Recall, n.ChecklistAUC} {
				fresh[i] += v / float64(len(b.Agencies))
			}
		}
	}
	for name, v := range map[string][7]float64{"average": sum, "an agency it never saw, average": fresh} {
		for i := range v {
			v[i] /= float64(to - from + 1)
		}
		fmt.Printf("%s: right %.1f%%, caught %.1f%%, reason %.1f%%, AUC %.3f. Checklist: right %.1f%%, caught %.1f%%, AUC %.3f\n", name, v[0]*100, v[1]*100, v[2]*100, v[3], v[4]*100, v[5]*100, v[6])
	}
	return nil
}
