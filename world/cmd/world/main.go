// Command world writes a made-up year of ambulance trips, and answers claim
// files the way payers, a clearinghouse and a bank would. It talks to nothing.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"loadedmile/world"
)

const usage = `usage: world <command> [flags]

  make     write the year        -seed 1 -trips 100000 -out year [-key answer-key.jsonl]
  answer   answer claim files    -seed 1 -trips 100000 -agency HBR -in outbox -out inbox -until 2027-06-30

The seed and the number of trips together name a year. Use the same two for both.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "world:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("name a command")
	}
	f := flag.NewFlagSet(args[0], flag.ExitOnError)
	seed := f.Uint64("seed", 1, "the same seed gives the same year")
	trips := f.Int("trips", 100000, "trips in the year")
	out := f.String("out", args[0], "folder to write")
	key := f.String("key", "", "make: also write the hidden answers to this file")
	agency := f.String("agency", "HBR", "answer: whose claim files these are")
	in := f.String("in", "", "answer: folder of 837P claim files")
	until := f.String("until", "2027-06-30", "answer: the last day")
	f.Parse(args[1:])
	if *trips < 100 {
		return errors.New("a year needs at least 100 trips")
	}
	switch args[0] {
	case "make":
		return write(world.Make(*seed, *trips), *out, *key)
	case "answer":
		return answer(world.Make(*seed, *trips), *agency, *in, *out, *until)
	}
	fmt.Fprint(os.Stderr, usage)
	return fmt.Errorf("there is no command %q", args[0])
}

// lines writes one JSON object to a line.
func lines(name string, each func(add func(any) error) error) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	b := bufio.NewWriterSize(f, 1<<20)
	e := json.NewEncoder(b)
	return errors.Join(each(e.Encode), b.Flush(), f.Close())
}

func write(w *world.World, out, key string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	agencies := []world.M{}
	for _, a := range w.Agencies {
		agencies = append(agencies, w.GivenAgency(a))
	}
	nothing := func(string) bool { return false }
	files := []struct {
		name string
		each func(func(any) error) error
	}{
		{"agencies.jsonl", func(add func(any) error) error {
			for _, a := range agencies {
				if err := add(a); err != nil {
					return err
				}
			}
			return nil
		}},
		{"charting-agencies.json", func(add func(any) error) error { return add(w.ChartAgencies()) }},
		{"trips.jsonl", func(add func(any) error) error {
			for _, t := range w.Trips {
				if err := add(w.Given(t, nothing, nil)); err != nil {
					return err
				}
			}
			return nil
		}},
		{"charts.jsonl", func(add func(any) error) error {
			for _, t := range w.Trips {
				for _, e := range w.Chart(t) {
					if err := add(e); err != nil {
						return err
					}
				}
			}
			return nil
		}},
	}
	for _, f := range files {
		if err := lines(filepath.Join(out, f.name), f.each); err != nil {
			return err
		}
	}
	if key != "" {
		if err := lines(key, func(add func(any) error) error {
			for _, t := range w.Trips {
				if err := add(t.Key); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	fmt.Printf("%d trips for %d agencies are in %s\n", len(w.Trips), len(w.Agencies), out)
	return nil
}

// answer sends each claim file on the day written in it, and saves all that
// comes back until the last day.
func answer(w *world.World, agency, in, out, until string) error {
	if w.Agency(agency) == nil {
		return fmt.Errorf("there is no agency %q", agency)
	}
	names, err := filepath.Glob(filepath.Join(in, "*"))
	if err != nil || len(names) == 0 {
		return fmt.Errorf("no claim files in %q", in)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	type sent struct{ day, name, body string }
	var files []sent
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			return err
		}
		if len(b) < 106 || string(b[:3]) != "ISA" {
			return fmt.Errorf("%s is not a claim file", n)
		}
		d := string(b[70:76]) // ISA09, always in the same place
		files = append(files, sent{"20" + d[:2] + "-" + d[2:4] + "-" + d[4:], filepath.Base(n), string(b)})
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].day < files[j].day })
	h := w.Open(agency, fmt.Sprintf("%d-01-01", w.Year))
	got := 0
	save := func() error {
		for _, x := range h.Files() {
			got++
			if err := os.WriteFile(filepath.Join(out, x.Name), []byte(x.Body), 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	for _, x := range files {
		h.Until(x.day)
		h.Send(x.name, x.body)
	}
	h.Until(until)
	if err := save(); err != nil {
		return err
	}
	if err := lines(filepath.Join(out, "deposits.jsonl"), func(add func(any) error) error {
		for _, d := range h.Deposits() {
			if err := add(world.M{"deposit_id": d.DepositID, "agency_id": agency, "payer_id": d.PayerID, "date": d.Day, "trace": d.Trace, "amount_cents": d.Cents}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	fmt.Printf("%d claim files sent, %d files came back to %s\n", len(files), got, out)
	return nil
}
