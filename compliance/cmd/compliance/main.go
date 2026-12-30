// Command compliance checks ambulance claims before they go out and keeps the
// records an auditor asks for. JSON goes in on standard input and comes out on
// standard output.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

type action func(b *engine.Book, in io.Reader) (any, error)

// on turns one method of the engine into an action that reads and writes JSON.
func on[I, O any](f func(*engine.Book, I) (O, error)) action {
	return func(b *engine.Book, r io.Reader) (any, error) {
		var in I
		if err := engine.Read(r, &in); err != nil {
			return nil, err
		}
		return f(b, in)
	}
}

var actions = map[string]action{
	"check":              on((*engine.Book).Check),
	"release":            on((*engine.Book).Release),
	"send":               on((*engine.Book).Send),
	"finish":             on((*engine.Book).Finish),
	"claim_show":         on((*engine.Book).ClaimShow),
	"history_load":       on((*engine.Book).HistoryLoad),
	"bill_check":         on((*engine.Book).BillCheck),
	"bill_release":       on((*engine.Book).BillRelease),
	"patterns":           on((*engine.Book).Patterns),
	"pattern_answer":     on((*engine.Book).PatternAnswer),
	"overpayments":       on((*engine.Book).Overpayments),
	"overpayment_open":   on((*engine.Book).OverpaymentOpen),
	"overpayment_import": on((*engine.Book).OverpaymentImport),
	"overpayment_step":   on((*engine.Book).OverpaymentStep),
	"staff_load":         on((*engine.Book).StaffLoad),
	"screen":             on((*engine.Book).Screen),
	"screen_answer":      on((*engine.Book).ScreenAnswer),
	"sample":             on((*engine.Book).Sample),
	"review":             on((*engine.Book).ReviewClaim),
	"letters":            on((*engine.Book).Letters),
	"letter_add":         on((*engine.Book).LetterAdd),
	"letter_extend":      on((*engine.Book).LetterExtend),
	"letter_close":       on((*engine.Book).LetterClose),
	"record_add":         on((*engine.Book).RecordAdd),
	"record_remove":      on((*engine.Book).RecordRemove),
	"packet":             on((*engine.Book).MakePacket),
	"packet_sent":        on((*engine.Book).PacketSent),
	"disclosures":        on((*engine.Book).Disclosures),
	"disclosure_draft":   on((*engine.Book).DisclosureDraft),
	"disclosure_sent":    on((*engine.Book).DisclosureSent),
	"approvals":          on((*engine.Book).Approvals),
	"approve":            on((*engine.Book).Approve),
	"reject":             on((*engine.Book).Reject),
	"people_set":         on((*engine.Book).PeopleSet),
	"people":             on((*engine.Book).People),
	"passphrase_change":  on((*engine.Book).PassphraseChange),
	"settings":           on((*engine.Book).Settings),
	"today":              on((*engine.Book).Today),
	"log":                on((*engine.Book).Log),
	"checkpoint":         on((*engine.Book).Checkpoint),
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("compliance", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("data", "", "the data folder")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, usage())
	}
	if fs.NArg() != 1 {
		return errors.New(usage())
	}
	show := func(v any, err error) error {
		if err != nil {
			return err
		}
		e := json.NewEncoder(out)
		e.SetEscapeHTML(false)
		e.SetIndent("", "  ")
		return e.Encode(v)
	}
	name := fs.Arg(0)
	switch name {
	case "sources":
		return show(engine.Sources(), nil)
	case "sample_input":
		return show(sample.Batch(), nil)
	}
	f, ok := actions[name]
	if !ok && name != "verify" && name != "demo" {
		return fmt.Errorf("%q is not an action\n%s", name, usage())
	}
	if *dir == "" {
		return errors.New("give the data folder: compliance -data FOLDER " + name)
	}
	switch name {
	case "demo":
		return sample.Demo(*dir, out)
	case "verify": // must work on a log that is too broken to open
		var v engine.VerifyIn
		if err := engine.Read(in, &v); err != nil {
			return err
		}
		got, err := engine.Verify(*dir, v)
		if err := show(got, err); err != nil {
			return err
		}
		if !got.OK {
			return errors.New("the log or a stored file has a problem")
		}
		return nil
	}
	b, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	v, err := f(b, in)
	return errors.Join(show(v, err), b.Close())
}

func usage() string {
	names := []string{"verify", "sources", "sample_input", "demo"}
	for n := range actions {
		names = append(names, n)
	}
	slices.Sort(names)
	return "use: compliance -data FOLDER ACTION < in.json > out.json\nactions: " + strings.Join(names, ", ")
}
