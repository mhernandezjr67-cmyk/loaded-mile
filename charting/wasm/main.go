//go:build js && wasm

// Command wasm runs the chart rules inside the tablet's browser, so the tablet
// follows exactly the same rules as the server when there is no internet.
package main

import (
	"encoding/json"
	"syscall/js"
	"time"

	"loadedmile/charting/chart"
)

func main() {
	// Every function takes and returns JSON text. A failure comes back as {"error": "..."}.
	export := func(name string, f func(args []js.Value) (any, error)) {
		js.Global().Set(name, js.FuncOf(func(_ js.Value, args []js.Value) any {
			v, err := f(args)
			if err != nil {
				v = map[string]string{"error": err.Error()}
			}
			b, err := json.Marshal(v)
			if err != nil {
				return `{"error":"could not write the result"}`
			}
			return string(b)
		}))
	}
	export("chartCatalog", func([]js.Value) (any, error) {
		return map[string]any{"sections": chart.Sections, "lists": chart.Lists}, nil
	})
	export("chartFold", func(a []js.Value) (any, error) {
		var r []chart.Record
		if err := json.Unmarshal([]byte(a[0].String()), &r); err != nil {
			return nil, err
		}
		return chart.Fold(r, time.Now()), nil
	})
	export("chartCheckEvent", func(a []js.Value) (any, error) {
		var e chart.Event
		if err := json.Unmarshal([]byte(a[0].String()), &e); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, e.Validate()
	})
	js.Global().Call("chartReady")
	select {}
}
