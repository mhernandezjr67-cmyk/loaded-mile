// Command rulebook runs one rulebook action with JSON on standard input and
// JSON on standard output.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"loadedmile/rulebook"
)

func main() {
	dir := flag.String("data", "state", "folder for contracts, drafts and approvals")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: rulebook [-data folder] action < input.json\nActions: %s\n", strings.Join(rulebook.Actions(), ", "))
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*dir, flag.Arg(0)); err != nil {
		json.NewEncoder(os.Stdout).Encode(map[string]string{"error": err.Error()})
		os.Exit(1)
	}
}

func run(dir, action string) error {
	var in []byte
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice == 0 {
		if in, err = io.ReadAll(io.LimitReader(os.Stdin, 256<<20)); err != nil {
			return err
		}
	}
	s, err := rulebook.Open(dir, nil)
	if err != nil {
		return err
	}
	out, err := s.Call(action, in)
	if err != nil {
		return err
	}
	fmt.Println(string(out))
	return nil
}
