package main

import (
	"fmt"
	"os"

	"loadedmile/world"
)

func main() {
	w := world.Make(1, 100000)
	o, err := newOffice(w, os.Args[1], "/dev/shm/worldrun", func(k, n, b string) {
		os.MkdirAll("/tmp/world/"+k, 0o755)
		os.WriteFile("/tmp/world/"+k+"/"+n, []byte(b), 0o644)
	})
	if err != nil {
		panic(err)
	}
	defer o.close()
	if err := o.year("2027-06-30", 7, 2); err != nil {
		fmt.Println("ERR", err)
	}
	fmt.Println(o.h.Log)
	for _, m := range []map[string]int{o.touches, o.why, o.problems, o.exceptions, o.calls} {
		for _, k := range sortedKeys(m) {
			fmt.Println("  ", m[k], k, " e.g.", o.example[k])
		}
		fmt.Println()
	}
	for k, v := range o.wrong {
		fmt.Println(k, len(v), v[:min(3, len(v))])
	}
	var due, got, pat int64
	for _, f := range o.trips {
		for _, d := range f.t.Key.Due {
			due += d.Cents
			got += o.h.Got[f.t.TripID+"|"+d.PayerID]
		}
		pat += o.patientMoney[f.t.TripID]
	}
	fmt.Println("due", due/100, "got", got/100, "patients", pat/100, o.spent)
}
