package owed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var npi = regexp.MustCompile(`^\d{10}$`)

// ReadTable reads the published rates and refuses a list with mistakes in it.
func ReadTable(r io.Reader) (*Table, error) {
	b, err := io.ReadAll(io.LimitReader(r, 64<<20))
	if err != nil {
		return nil, err
	}
	t := &Table{}
	if err := strict(b, t); err != nil {
		return nil, fmt.Errorf("the list of rates: %w", err)
	}
	var bad []error
	say := func(f string, a ...any) { bad = append(bad, fmt.Errorf(f, a...)) }
	if strings.TrimSpace(t.Source) == "" {
		say("source is empty: say where the rates come from")
	}
	if _, ok := day(t.Complete); !ok {
		say("complete_through must be a date")
	}
	names := map[string]bool{}
	for _, p := range t.Places {
		if p.Name == "" || names[p.Name] {
			say("place %q: the name is empty or used twice", p.Name)
		}
		names[p.Name] = true
		if len(p.Lists) == 0 {
			say("%s: it has no lists", p.Name)
		}
		from := map[string]bool{}
		for _, x := range p.Lists {
			if _, ok := day(x.AppliesFrom); !ok || from[x.AppliesFrom] {
				say("%s: applies_from %q is not a date, or is used twice", p.Name, x.AppliesFrom)
			}
			from[x.AppliesFrom] = true
			if len(x.ZIPs) == 0 {
				say("%s: a list has no zips", p.Name)
			}
			for _, z := range x.ZIPs {
				if !zip.MatchString(z) {
					say("%s: %q is not a ZIP code", p.Name, z)
				}
			}
			for _, n := range x.NPIs {
				if !npi.MatchString(n) {
					say("%s: %q is not an NPI", p.Name, n)
				}
			}
			for code, c := range x.Cents {
				other, two := x.Other[code]
				// Some places charge the people who live there nothing. Nothing for
				// anybody is not a price.
				if !hcpcs.MatchString(code) || c < 0 || other < 0 || max(c, other) > 10_000_000 || max(c, other) == 0 || two && c == other {
					say("%s: %s at %d and %d cents cannot be right", p.Name, code, c, other)
				}
			}
			for code := range x.Other {
				if _, ok := x.Cents[code]; !ok {
					say("%s: %s has only a price for nonresidents", p.Name, code)
				}
			}
		}
	}
	return t, errors.Join(bad...)
}

func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("there is something after the JSON")
	}
	return nil
}
