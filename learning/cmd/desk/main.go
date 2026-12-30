// Command desk does what the Windows app's Learning calls do, on JSON from standard input:
// {"do": "look", "book": "...", "rules": "..."} or "approve" or "close" with id, by, on and why.
// tools/learned.js and test/learning.js use it.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"loadedmile/learning/desk"
)

func main() {
	var q struct{ Do, Book, Rules, ID, By, On, Why string }
	err := json.NewDecoder(os.Stdin).Decode(&q)
	out := ""
	switch {
	case err != nil:
	case q.Do == "look":
		out, err = desk.Text(desk.Look(q.Book, q.Rules))
	case q.Do == "approve" || q.Do == "close":
		out, err = desk.Text(desk.Change(q.Rules, q.ID, q.By, q.On, q.Why, q.Do == "approve"))
	default:
		err = fmt.Errorf("there is nothing called %q to do", q.Do)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(out)
}
