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
		if len(p.ZIPs) == 0 || len(p.Rates) == 0 {
			say("%s: zips or rates are empty", p.Name)
		}
		for _, z := range p.ZIPs {
			if !zip.MatchString(z) {
				say("%s: %q is not a ZIP code", p.Name, z)
			}
		}
		for _, n := range p.NPIs {
			if !npi.MatchString(n) {
				say("%s: %q is not an NPI", p.Name, n)
			}
		}
		from := map[string]bool{}
		for _, x := range p.Rates {
			if _, ok := day(x.AppliesFrom); !ok || from[x.AppliesFrom] {
				say("%s: applies_from %q is not a date, or is used twice", p.Name, x.AppliesFrom)
			}
			from[x.AppliesFrom] = true
			for code, c := range x.Cents {
				if !hcpcs.MatchString(code) || c <= 0 || c > 10_000_000 {
					say("%s: %s at %d cents cannot be right", p.Name, code, c)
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
