// Command mailroom reads the mail of an ambulance billing office and sorts it.
package main

import (
	"flag"
	"fmt"
	"os"

	"loadedmile/mailroom/internal/fake"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: mailroom samples|run|serve|score [flags]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	dir := fs.String("dir", "work/dev", "")
	set := fs.String("set", "dev", "")
	n := fs.Int("n", 240, "")
	seed := fs.Uint64("seed", 1, "")
	fs.Parse(os.Args[2:])
	if err := fake.Build(*dir, *set, *n, *seed); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
