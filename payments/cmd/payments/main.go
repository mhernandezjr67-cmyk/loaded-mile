// Command payments runs the payment engine on JSON files.
//
//	payments run -in input.json -out output.json [-files folder] [-state state.json]
//	payments sample -out folder
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"loadedmile/demo/payments"
	"loadedmile/demo/payments/internal/sample"
)

func main() {
	err := errors.New("usage: payments run -in input.json -out output.json [-files folder] [-state state.json]\n       payments sample -out folder")
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "run":
			err = run(os.Args[2:])
		case "sample":
			err = writeSample(os.Args[2:])
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "payments:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	f := flag.NewFlagSet("run", flag.ExitOnError)
	in := f.String("in", "", "input JSON")
	out := f.String("out", "", "output JSON")
	files := f.String("files", "", "folder of payment files to add to the input")
	state := f.String("state", "", "file that keeps the state between runs; read if present, then replaced")
	f.Parse(args)
	if *in == "" || *out == "" {
		return errors.New("run needs -in and -out")
	}
	r, err := os.Open(*in)
	if err != nil {
		return err
	}
	defer r.Close()
	input, err := payments.Decode(r)
	if err != nil {
		return err
	}
	if *state != "" {
		b, err := os.ReadFile(*state)
		if err == nil {
			if input.State != nil {
				return errors.New("the input holds a state and -state was given; use one")
			}
			input.State = &payments.State{}
			if err := json.Unmarshal(b, input.State); err != nil {
				return fmt.Errorf("%s: %w", *state, err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if *files != "" {
		list, err := os.ReadDir(*files)
		if err != nil {
			return err
		}
		sort.Slice(list, func(a, b int) bool { return list[a].Name() < list[b].Name() })
		for _, x := range list {
			if x.IsDir() {
				continue
			}
			b, err := os.ReadFile(filepath.Join(*files, x.Name()))
			if err != nil {
				return err
			}
			input.PaymentFiles = append(input.PaymentFiles, payments.PaymentFile{FileName: x.Name(), Content: string(b)})
		}
	}
	o, err := payments.Run(input)
	if err != nil {
		return err
	}
	if err := save(*out, o); err != nil {
		return err
	}
	if *state != "" {
		if err := save(*state, o.State); err != nil {
			return err
		}
	}
	fmt.Printf("%d files, %d postings, %d approvals waiting, %d exceptions\n", len(o.Files), len(o.State.Postings), waiting(o), len(o.Exceptions))
	return nil
}

func waiting(o *payments.Output) (n int) {
	for _, a := range o.Approvals {
		if a.Status == "waiting" {
			n++
		}
	}
	return
}

// save replaces the file in one step, so a crash never leaves half a ledger.
func save(name string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".payments-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(b, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}

func writeSample(args []string) error {
	f := flag.NewFlagSet("sample", flag.ExitOnError)
	out := f.String("out", "", "folder to write")
	f.Parse(args)
	if *out == "" {
		return errors.New("sample needs -out")
	}
	dir := filepath.Join(*out, "835")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	in, want := sample.Build()
	for _, x := range in.PaymentFiles {
		if err := os.WriteFile(filepath.Join(dir, x.FileName), []byte(x.Content), 0o644); err != nil {
			return err
		}
	}
	in.PaymentFiles = nil
	if err := save(filepath.Join(*out, "input.json"), in); err != nil {
		return err
	}
	return save(filepath.Join(*out, "expected.json"), want)
}
