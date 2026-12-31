// Command try prints what the reader finds in a narrative, or proposes from a chart file.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"loadedmile/coding"
)

func main() {
	b, _ := io.ReadAll(os.Stdin)
	if len(b) > 0 && b[0] == '{' {
		p, err := coding.Propose(b, coding.Agency{ALSProcedures: []string{"268400002", "386358000", "425074000", "46825001", "23852006"}, BLSProcedures: []string{"371907003", "371908008", "33747003", "89666000", "58715004"}})
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", " ")
		e.Encode(p)
		return
	}
	for _, m := range coding.Read(string(b)) {
		fmt.Printf("%-14s %-24s %-9s %-6s %q\n", m.Use, m.ID, m.Code, m.Side, m.Words)
	}
}
