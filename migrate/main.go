// Migrate moves an ambulance billing company's records out of an old system and
// into Loaded Mile. Made-up data only.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/load"
	"loadedmile/migrate/internal/office"
	"loadedmile/migrate/internal/value"
	"loadedmile/migrate/internal/web"
)

const help = `migrate moves billing records from an old system into Loaded Mile.

  migrate setup    -work DIR -agencies BAY="Bayline EMS" [-cutover DATE]
  migrate plan     -in DIR -work DIR            what is in the files, and which column is which
  migrate approve  -work DIR -answer FILE       approve one layout (JSON, see README)
  migrate practice -in DIR -work DIR            do everything except going live
  migrate status   -work DIR                    what is still open
  migrate problems -work DIR [-kind KIND]       the list a person works through
  migrate accept   -work DIR -kind KIND -count N -amount CENTS -person NAME [-note TEXT]
  migrate same     -work DIR -pair ID -answer same|different [-right RECORD] -person NAME
  migrate live     -in DIR -work DIR -person NAME [-note TEXT]
  migrate undo     -work DIR -person NAME [-note TEXT]
  migrate compare  -in DIR -work DIR [-activity FILE]    old and new, side by side
  migrate finish   -work DIR -person NAME       end the side by side time
  migrate hand     -work DIR                    write files for the other parts
  migrate serve    -in DIR -work DIR [-addr 127.0.0.1:8793] [-fresh DIR] [-activity FILE]
  migrate samples  -out DIR [-trips N] [-seed N] [-style a|b|c]
  migrate trial    -out DIR [-trips N] [-seed N] [-style a|b|c]      samples, a whole move, and its score
  migrate damage   -out DIR [-trips N] [-seed N] [-style a|c] -count N    break one thing at a time and see if it is noticed
  migrate score    -truth FILE -work DIR        hold a practice run against the answer key

Answers are JSON. Problems go to standard error, and the exit code is then 1.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func say(v any) error {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	return e.Encode(v)
}

func officeStops(kind string) bool { return load.KindOf(kind).Stops }

func stamp() string { return time.Now().UTC().Format(time.RFC3339) }

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(help)
		return nil
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	in := f.String("in", "", "")
	work := f.String("work", "work", "")
	today := f.String("today", time.Now().Format("2006-01-02"), "")
	agencies := f.String("agencies", "", "")
	cutover := f.String("cutover", "", "")
	clean := f.Int("clean-days", 5, "")
	answer := f.String("answer", "", "")
	kind := f.String("kind", "", "")
	count := f.Int("count", 0, "")
	amount := f.Int64("amount", 0, "")
	person := f.String("person", "", "")
	note := f.String("note", "", "")
	pair := f.String("pair", "", "")
	right := f.String("right", "", "")
	activity := f.String("activity", "", "")
	fresh := f.String("fresh", "", "")
	addr := f.String("addr", "127.0.0.1:8793", "")
	out := f.String("out", "", "")
	trips := f.Int("trips", 2000, "")
	seed := f.Int64("seed", 1, "")
	style := f.String("style", "a", "")
	truth := f.String("truth", "", "")
	f.Usage = func() { fmt.Fprint(os.Stderr, help) }
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return fmt.Errorf("%q was not expected. Write options as -name value", f.Arg(0))
	}
	if d, _, err := value.Date(*today, value.MonthFirst, "2099-12-31"); err != nil || d != *today {
		return errors.New("-today must be a date written YYYY-MM-DD")
	}
	switch args[0] {
	case "samples":
		return samples(*out, *trips, *seed, *style, *today)
	case "score":
		return scored(*truth, *work)
	case "damage":
		d, err := damage(*out, *trips, *seed, *style, *today, *count)
		if err != nil {
			return err
		}
		return say(d)
	case "trial":
		return trialCommand(*out, *trips, *seed, *style, *today)
	}
	needs := map[string]bool{"plan": true, "practice": true, "live": true, "compare": true, "serve": true}
	if needs[args[0]] {
		if st, err := os.Stat(*in); err != nil || !st.IsDir() {
			return errors.New("-in must be the folder with the old system's files")
		}
	}
	o, err := office.Open(*in, *work, *today, stamp)
	if err != nil {
		return err
	}
	defer o.Close()
	done := func(v any, err error) error {
		if err != nil {
			return err
		}
		return say(v)
	}
	switch args[0] {
	case "setup":
		s, err := o.Settings()
		if err != nil {
			return err
		}
		if *agencies != "" {
			s.Agencies = nil
			for _, a := range strings.Split(*agencies, ",") {
				id, name, _ := strings.Cut(a, "=")
				s.Agencies = append(s.Agencies, columns.Agency{AgencyID: strings.TrimSpace(id), Name: strings.TrimSpace(name)})
			}
		}
		if *cutover != "" {
			s.CutoverOn = *cutover
		}
		s.CleanNeeded = *clean
		return done(s, o.SaveSettings(s))
	case "plan":
		return done(o.Plan())
	case "approve":
		b, err := os.ReadFile(*answer)
		if err != nil {
			return err
		}
		var a columns.Answer
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.DisallowUnknownFields()
		if err := d.Decode(&a); err != nil {
			return fmt.Errorf("%s: %w", *answer, err)
		}
		return done(o.Approve(a))
	case "practice":
		return done(o.Practice())
	case "status":
		b, err := o.Blockers()
		if err != nil {
			return err
		}
		s, err := o.Side()
		if err != nil {
			return err
		}
		l, err := o.Log()
		return done(map[string]any{"open": b, "ready": len(b) == 0, "side_by_side": s, "log": l}, err)
	case "problems":
		return done(o.Problems(*kind))
	case "accept":
		a := office.Accept{Kind: *kind, Count: *count, Amount: *amount, Person: *person, Date: *today, Note: *note}
		return done(a, o.Accept(a))
	case "same":
		s := office.Same{PairID: *pair, Answer: *answer, Right: *right, Person: *person, Date: *today}
		return done(s, o.SamePerson(s))
	case "live":
		n, err := o.GoLive(*person, *note)
		return done(map[string]int{"live_version": n}, err)
	case "undo":
		return done(o.Undo(*person, *note))
	case "compare":
		return done(o.Compare(*in, *activity))
	case "finish":
		return done(map[string]bool{"finished": true}, o.Finish(*person, *note))
	case "hand":
		return done(o.Hand())
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return web.Serve(ctx, *addr, o, web.Fresh{Dir: *fresh, Activity: *activity})
	}
	return fmt.Errorf("there is no command %q. Run migrate help", args[0])
}
