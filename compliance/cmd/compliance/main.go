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
	"reflect"
	"slices"
	"strings"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

type action struct {
	what    string
	in, out reflect.Type
	run     func(b *engine.Book, in io.Reader) (any, error)
}

// on turns one method of the engine into an action that reads and writes JSON.
func on[I, O any](f func(*engine.Book, I) (O, error), what string) action {
	return action{what, reflect.TypeFor[I](), reflect.TypeFor[O](), func(b *engine.Book, r io.Reader) (any, error) {
		var in I
		if err := engine.Read(r, &in); err != nil {
			return nil, err
		}
		return f(b, in)
	}}
}

var actions = map[string]action{
	"check":              on((*engine.Book).Check, "Compares claims with their charts before they go out"),
	"release":            on((*engine.Book).Release, "A person lets a held claim go, with a reason"),
	"send":               on((*engine.Book).Send, "The last gate: says which of these exact claims may leave, and logs them as sent"),
	"finish":             on((*engine.Book).Finish, "Records that payers decided claims"),
	"claim_show":         on((*engine.Book).ClaimShow, "Shows the exact claim and chart that were checked"),
	"history_load":       on((*engine.Book).HistoryLoad, "Files claims sent before this program was in use"),
	"bill_check":         on((*engine.Book).BillCheck, "Stops a bill to a patient who does not owe it"),
	"bill_release":       on((*engine.Book).BillRelease, "A person lets a held patient bill go"),
	"patterns":           on((*engine.Book).Patterns, "Compares one month with each agency's own past"),
	"pattern_answer":     on((*engine.Book).PatternAnswer, "A person records what they found about a flag"),
	"overpayments":       on((*engine.Book).Overpayments, "Lists money that may have to go back, with deadlines"),
	"overpayment_open":   on((*engine.Book).OverpaymentOpen, "Records the first sign of an overpayment"),
	"overpayment_import": on((*engine.Book).OverpaymentImport, "Takes the credits the payments engine found"),
	"overpayment_step":   on((*engine.Book).OverpaymentStep, "A person moves an overpayment along, up to the refund"),
	"staff_load":         on((*engine.Book).StaffLoad, "Replaces an agency's staff and vendor list"),
	"screen":             on((*engine.Book).Screen, "Checks all staff against an exclusion list file"),
	"screens":            on((*engine.Book).Screens, "Lists staff who may be on an exclusion list"),
	"screen_answer":      on((*engine.Book).ScreenAnswer, "A person settles a possible match"),
	"sample":             on((*engine.Book).Sample, "Draws a month's random sample, or shows how its review is going"),
	"samples":            on((*engine.Book).Samples, "Lists samples with claims still to review"),
	"review":             on((*engine.Book).ReviewClaim, "A person records their review of one sampled claim"),
	"letters":            on((*engine.Book).Letters, "Lists audit letters with the countdown and what is missing"),
	"letter_add":         on((*engine.Book).LetterAdd, "Opens a case for an audit letter"),
	"letter_extend":      on((*engine.Book).LetterExtend, "A person records a new due date"),
	"letter_close":       on((*engine.Book).LetterClose, "A person records how the audit ended"),
	"record_add":         on((*engine.Book).RecordAdd, "Puts a document in a case"),
	"record_remove":      on((*engine.Book).RecordRemove, "A person takes a document out of a case"),
	"packet":             on((*engine.Book).MakePacket, "Builds the indexed PDF and asks a person to approve it"),
	"packet_sent":        on((*engine.Book).PacketSent, "A person records that they sent the approved packet"),
	"disclosures":        on((*engine.Book).Disclosures, "Lists what was sent out, for an agency or one patient"),
	"disclosure_draft":   on((*engine.Book).DisclosureDraft, "Drafts a disclosure and asks a person to approve it"),
	"disclosure_sent":    on((*engine.Book).DisclosureSent, "A person records that they sent an approved disclosure"),
	"approvals":          on((*engine.Book).Approvals, "Lists what is waiting for a person"),
	"approve":            on((*engine.Book).Approve, "A person says yes to the exact content they were shown"),
	"reject":             on((*engine.Book).Reject, "A person says no, and why"),
	"people_set":         on((*engine.Book).PeopleSet, "Adds or changes the people who may decide things"),
	"people":             on((*engine.Book).People, "Lists those people"),
	"passphrase_change":  on((*engine.Book).PassphraseChange, "A person replaces their own passphrase"),
	"settings":           on((*engine.Book).Settings, "Reads or changes the house choices"),
	"today":              on((*engine.Book).Today, "Lists everything due, most urgent first"),
	"log":                on((*engine.Book).Log, "Reads the log"),
	"checkpoint":         on((*engine.Book).Checkpoint, "Gives the newest hash, to keep somewhere else"),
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
	v, err := f.run(b, in)
	return errors.Join(show(v, err), b.Close())
}

func usage() string {
	var t strings.Builder
	t.WriteString("use: compliance -data FOLDER ACTION < in.json > out.json\n\n")
	names := []string{}
	for n := range actions {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		fmt.Fprintf(&t, "  %-19s %s\n", n, actions[n].what)
	}
	t.WriteString("  verify              Checks the log and every stored file, even when the log will not open\n")
	t.WriteString("  demo                Runs the whole loop on made-up data, in an empty folder\n")
	t.WriteString("  sample_input        Prints made-up input for check\n")
	t.WriteString("  sources             Prints every official source and every unverified item\n")
	return t.String()
}
