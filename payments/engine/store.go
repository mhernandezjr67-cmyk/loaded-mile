package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

// Load reads a folder of JSON records and a remits folder of payment files.
// A misspelled field is an error, so nobody's data is dropped in silence.
func Load(dir, asOf string) (Input, error) {
	in := Input{AsOf: asOf}
	for _, f := range []struct {
		name string
		key  string
		into any
		must bool
	}{
		{"agencies.json", "agencies", &in.Agencies, true},
		{"payers.json", "payers", &in.Payers, true},
		{"rates.json", "rates", &in.Rates, false},
		{"claims.json", "claims", &in.Claims, true},
		{"documents.json", "documents", &in.Documents, false},
		{"deposits.json", "deposits", &in.Deposits, false},
		{"patient_payments.json", "patient_payments", &in.PatientPayments, false},
		{"staff.json", "staff", &in.Staff, false},
		{"decisions.json", "decisions", &in.Decisions, false},
	} {
		raw, err := os.ReadFile(filepath.Join(dir, f.name))
		if errors.Is(err, fs.ErrNotExist) && !f.must {
			continue
		}
		if err != nil {
			return in, err
		}
		if err := decode(raw, f.key, f.into); err != nil {
			return in, fmt.Errorf("%s: %w", f.name, err)
		}
	}
	root := filepath.Join(dir, "remits")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		in.Files = append(in.Files, File{filepath.ToSlash(name), raw})
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return in, err
}

func decode(raw []byte, key string, into any) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return err
	}
	list, ok := top[key]
	if !ok {
		return fmt.Errorf("it needs a list named %q", key)
	}
	d := json.NewDecoder(bytes.NewReader(list))
	d.DisallowUnknownFields()
	return d.Decode(into)
}

// outputs names each result file and what goes in it.
func (o *Output) outputs() map[string]any {
	return map[string]any{
		"files": o.Files, "balances": o.Balances, "ledger": o.Ledger, "held": o.Held, "claims": o.Claims, "denials": o.Denials,
		"corrected_claims": o.Corrected, "appeals": o.Appeals, "underpayments": o.Underpayments, "takebacks": o.Takebacks,
		"provider_level": o.ProviderLevel, "credits": o.Credits, "missing": o.Missing, "next_payer_claims": o.NextPayer,
		"patient_bills": o.PatientBills, "patient_holds": o.PatientHolds, "approvals": o.Approvals, "input_problems": o.InputProblems,
	}
}

// Render turns the output into JSON files, by name.
func (o *Output) Render() (map[string][]byte, error) {
	files := map[string][]byte{}
	noNulls(reflect.ValueOf(o))
	put := func(name string, v any) error {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		err := enc.Encode(v)
		files[name+".json"] = b.Bytes()
		return err
	}
	if err := put("summary", o.Summary); err != nil {
		return nil, err
	}
	for name, v := range o.outputs() {
		if err := put(name, map[string]any{name: v}); err != nil {
			return nil, err
		}
	}
	return files, nil
}

// noNulls gives every empty list its brackets, so readers never meet a null.
func noNulls(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			noNulls(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				noNulls(v.Field(i))
			}
		}
	case reflect.Slice:
		if v.IsNil() && v.CanSet() {
			v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		}
		for i := range v.Len() {
			noNulls(v.Index(i))
		}
	}
}

// Changed lists money that was posted by an earlier run and is different now.
// Posted cash should only ever be added to, so any hit needs a person.
func (o *Output) Changed(before []Entry) (out []string) {
	now := map[string]bool{}
	for _, x := range o.Ledger {
		now[x.EntryID] = true
	}
	for _, x := range before {
		if x.Cash != 0 && x.Kind != KindHeld && x.Kind != KindUnexplained && !now[x.EntryID] {
			out = append(out, fmt.Sprintf("%s %s of %s on claim %s, dated %s", x.EntryID, strings.ReplaceAll(x.Kind, "_", " "), x.Cash, x.ClaimID, x.Date))
		}
	}
	slices.Sort(out)
	return out
}

// Save writes every result file, after checking that no posted money vanished.
func (o *Output) Save(dir string, accept bool) error {
	if raw, err := os.ReadFile(filepath.Join(dir, "ledger.json")); err == nil && !accept {
		var old []Entry
		if err := decode(raw, "ledger", &old); err != nil {
			return fmt.Errorf("the ledger from the last run cannot be read: %w", err)
		}
		if gone := o.Changed(old); len(gone) > 0 {
			return fmt.Errorf("%d posted entries from the last run have changed or disappeared, so nothing was saved. Find out why, then run again with -accept-changes.\n  %s", len(gone), strings.Join(gone, "\n  "))
		}
	}
	files, err := o.Render()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for name, b := range files {
		// Write beside the old file and swap, so a crash never leaves half a file.
		tmp := filepath.Join(dir, "."+name+".tmp")
		if err := os.WriteFile(tmp, b, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}
