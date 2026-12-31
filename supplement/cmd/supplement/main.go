// Command supplement prepares and checks the yearly Texas cost report for public ambulance services.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"loadedmile/supplement"
	"loadedmile/supplement/sample"
)

const usage = `supplement <command> [flags]

  sample    write a made-up city ambulance service   -out book.json -seed 1 -trips 4000
  report    work out the report and list what is open -in book.json -out out
  compare   check what the state sent back            -in book.json -state settlement.json -out out
  dates     deadlines for a fiscal year               -year 2026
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
	in, out, state := f.String("in", "book.json", "input file"), f.String("out", "out", "output folder"), f.String("state", "settlement.json", "the state's numbers")
	seed, trips, year := f.Uint64("seed", 1, "seed"), f.Int("trips", 4000, "number of trips"), f.Int("year", 2026, "fiscal year")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "sample":
		b, _ := sample.Make(*seed, *trips)
		return write(*out, b)
	case "report":
		b, err := supplement.ReadFile(*in)
		if err != nil {
			return err
		}
		r, err := supplement.Make(b)
		if err != nil {
			return err
		}
		if err := write(filepath.Join(*out, "report.json"), r); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*out, "report.md"), []byte(r.Markdown()), 0o600); err != nil {
			return err
		}
		d, err := os.OpenFile(filepath.Join(*out, "charity_detail.csv"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if err := supplement.WriteDetail(d, b, r); err != nil {
			d.Close()
			return err
		}
		fmt.Println(r.StatusText)
		return d.Close()
	case "compare":
		b, err := supplement.ReadFile(*in)
		if err != nil {
			return err
		}
		s, err := os.Open(*state)
		if err != nil {
			return err
		}
		defer s.Close()
		got, err := supplement.ReadSettlement(s)
		if err != nil {
			return err
		}
		c, err := supplement.Compare(b, got)
		if err != nil {
			return err
		}
		fmt.Println(c.Words)
		return write(filepath.Join(*out, "comparison.json"), c)
	case "dates":
		for _, d := range supplement.Deadlines(fmt.Sprintf("%d-09-30", *year)) {
			fmt.Println(d.Date, d.What)
		}
		return nil
	}
	return fmt.Errorf("there is no command %q\n\n%s", args[0], usage)
}

func write(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o600)
}
