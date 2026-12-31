// Stress attacks the other parts of Loaded Mile the way real life does: broken
// files, broken requests, and more work than usual. It only reads the folders of
// the other parts. Made-up data only.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
)

const usage = `stress readers   feed broken files to every reader
stress doors     send broken requests to every part that ops is running
stress walls     ask for one agency's data as another agency
stress agree     ask several parts the same question about a rule that each works out by itself
stress insiders  sign in as people with different jobs and ask for what is not theirs
stress starts    start every program again when its address is taken, without a database, and stop it half way
stress twins     send the same request many times in the same instant
stress load      more work than usual, and what it takes from the computer
stress years     years of old work, to see which pages get slow
stress soak      hours of ordinary work, to see what grows and never shrinks

Run "stress COMMAND -h" for the settings of one command.`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "stress:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("name a command\n%s", usage)
	}
	fs := flag.NewFlagSet("stress "+args[0], flag.ExitOnError)
	root := fs.String("root", "..", "the folder that holds all parts")
	out := fs.String("out", "out", "where to put what was found")
	each := fs.Duration("for", 20*time.Second, "how long to try each target")
	seed := fs.Uint64("seed", 1, "another number tries other broken files")
	only := fs.String("only", "", "parts to try, with commas. Empty means all")
	page := fs.String("ops", "http://127.0.0.1:7070", "doors: the ops status page")
	n := fs.Int("n", 60, "doors: changed examples for each address")
	data := fs.String("data", "", "soak, years and insiders: the data folder of ops")
	rows := fs.Int("rows", 200_000, "years: rows in the largest table of each part")
	closed := fs.Bool("closed", false, "doors: the shared sign-in is on (LM_SIGNIN=on), so nobody else may get in")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	var parts []string
	if *only != "" {
		parts = strings.Split(*only, ",")
	}
	switch args[0] {
	case "readers":
		list, err := readers(ctx, *root, *out, *each, *seed, parts)
		if err != nil {
			return err
		}
		return report(list, *out)
	case "agree":
		return agree(ctx, *root, *seed, parts)
	case "walls":
		return walls(ctx, *root, *page, *seed, parts)
	case "insiders":
		return insiders(ctx, *root, *page, *data, *seed, parts)
	case "starts":
		return starts(ctx, *page, parts)
	case "twins":
		return twins(ctx, *root, *page, *seed, parts)
	case "years":
		return years(ctx, *root, *page, *data, *rows, *seed, parts)
	case "soak":
		return soak(ctx, *root, *page, *data, *out, *each, max(*each/200, 5*time.Second), *seed)
	case "load":
		return load(ctx, *root, *page, *out, *each)
	case "doors":
		return doors(ctx, *root, *page, *out, *n, *seed, parts, *closed)
	}
	return fmt.Errorf("%q is not a command\n%s", args[0], usage)
}

func report(list []Result, out string) error {
	raw, err := json.MarshalIndent(list, "", " ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "readers.json"), raw, 0o600); err != nil {
		return err
	}
	faults := 0
	for _, r := range list {
		if r.Trouble != "" {
			fmt.Printf("%-24s COULD NOT RUN\n%s\n", r.Target, r.Trouble)
			faults++
			continue
		}
		fmt.Printf("%-24s %8d tries, %7d taken, %8d refused, %d faults\n", r.Target, r.Tries, r.Taken, r.Refused, len(r.Findings))
		for _, f := range r.Findings {
			faults++
			fmt.Printf("    %-5s %6dx  %s\n                    %.300s\n                    %s\n", f.Kind, f.Times, f.Sign, f.Words, f.Input)
		}
	}
	if faults > 0 {
		return fmt.Errorf("%d faults. The files that caused them are in %s", faults, out)
	}
	return nil
}
