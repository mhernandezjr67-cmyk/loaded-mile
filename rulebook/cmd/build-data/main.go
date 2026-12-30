// Command build-data reads the official sources again and rewrites the data
// folder. Run it from the rulebook folder: go run ./cmd/build-data
package main

import (
	"fmt"
	"os"

	"loadedmile/rulebook"
)

func main() {
	if err := rulebook.BuildData("data", rulebook.HTTPFetch, func(s string) { fmt.Println(s) }); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
