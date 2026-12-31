// Command claims checks ambulance trips, writes 837P files, sends them, and
// reads the replies. Every command prints JSON. See claims/README.md.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
	"loadedmile/claims/oa"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

const usage = `claims: check ambulance trips, write 837P files, send them and read the replies

  claims check   -in batch.json                         check trips, print the report
  claims write   -in batch.json -out DIR -settings s.json   write an 837P file, send nothing
  claims send    -in batch.json -settings s.json        check, then send what is ready
  claims poll    -in batch.json -settings s.json        read replies, correct, resend
  claims release -in batch.json -settings s.json -claim ID [-not-received]
                                                        send a stopped claim again
  claims release -in batch.json -settings s.json -file NAME -not-received
                                                        send a whole file again that never arrived
  claims correct -in batch.json -settings s.json -corrected c.json -approved-by NAME
                                                        send claims that payments corrected after a denial
  claims status  -settings s.json                       list where every claim stands
  claims read    -file REPLY                            turn one reply file into JSON
  claims pretend -dir DIR [-port 2222]                  run the pretend clearinghouse
  claims demo                                           run the whole loop, on this computer only
  claims sample                                         print the made-up batch
  claims rules                                          list every source and everything unverified

Use -in - to read from standard input.`

// Settings is the file given to -settings.
type Settings struct {
	Sender    x12.Sender `json:"sender"`
	Connector oa.Config  `json:"connector"`
	StateFile string     `json:"state_file"`
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "claims: "+err.Error())
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(out, usage)
		return nil
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	inFile, outDir := fs.String("in", "", ""), fs.String("out", "", "")
	settings, file := fs.String("settings", "", ""), fs.String("file", "", "")
	claim, dir := fs.String("claim", "", ""), fs.String("dir", "", "")
	corrected, approvedBy := fs.String("corrected", "", ""), fs.String("approved-by", "", "")
	notReceived, port := fs.Bool("not-received", false, ""), fs.Int("port", 2222, "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return fmt.Errorf("could not understand the options for %q. Run \"claims help\"", args[0])
	}
	show := func(v any) error {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		e.SetEscapeHTML(false)
		return e.Encode(v)
	}
	batch := func() (*engine.Batch, error) {
		if *inFile == "" {
			return nil, fmt.Errorf("-in is missing")
		}
		if *inFile == "-" {
			return engine.ReadBatch(in)
		}
		f, err := os.Open(*inFile)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return engine.ReadBatch(f)
	}

	switch args[0] {
	case "check":
		b, err := batch()
		if err != nil {
			return err
		}
		return show(b.Check())
	case "write":
		b, err := batch()
		if err != nil {
			return err
		}
		s, err := readSettings(*settings)
		if err != nil {
			return err
		}
		if *outDir == "" {
			return fmt.Errorf("-out is missing")
		}
		rep, claims := b.Check(), []*engine.Claim{}
		for i := range rep.Results {
			if c := rep.Results[i].Claim; c != nil {
				claims = append(claims, c)
			}
		}
		if len(claims) == 0 {
			return fmt.Errorf("no trip is ready, so there is no file to write")
		}
		// A preview always carries the test mark, so it can never be billed by accident.
		o, err := x12.Write(x12.Envelope{Sender: s.Sender, Control: 1, Time: time.Now(), Test: true}, claims)
		if err != nil {
			return err
		}
		o.Name = oa.ClaimFileName(s.Sender.ID, o.Control, true)
		if err := os.MkdirAll(*outDir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*outDir, o.Name), o.Body, 0o600); err != nil {
			return err
		}
		return show(o)
	case "send", "poll", "release", "correct", "status":
		s, err := readSettings(*settings)
		if err != nil {
			return err
		}
		if s.StateFile == "" {
			return fmt.Errorf("state_file is missing from the settings")
		}
		st, err := flow.OpenStore(s.StateFile)
		if err != nil {
			return err
		}
		defer st.Close()
		r := &flow.Runner{Store: st, Sender: s.Sender, Test: s.Connector.Test}
		if args[0] == "status" {
			return show(r.Summary())
		}
		b, err := batch()
		if err != nil {
			return err
		}
		var fixes []flow.Correction
		if args[0] == "correct" {
			f, err := os.Open(*corrected)
			if err != nil {
				return fmt.Errorf("-corrected: %w", err)
			}
			fixes, err = flow.ReadCorrections(f)
			f.Close()
			if err != nil {
				return err
			}
		}
		if args[0] == "release" && *file != "" && (!*notReceived || *claim != "") {
			return fmt.Errorf("-file goes with -not-received, and not with -claim")
		}
		box, err := oa.Open(s.Connector)
		if err != nil {
			return err
		}
		defer box.Close()
		r.Box = box
		var res any
		switch args[0] {
		case "send":
			res, err = r.Send(b)
		case "poll":
			res, err = r.Poll(b)
		case "correct":
			var cr *flow.CorrectResult
			if cr, err = r.Correct(b, fixes, *approvedBy); cr != nil {
				res = cr
			}
		default:
			if *file != "" {
				var fr *flow.FileResult
				if fr, err = r.ReleaseFile(b, *file); fr != nil {
					res = fr
				}
				break
			}
			var sr *flow.SendResult
			if sr, err = r.Release(b, *claim, *notReceived); sr != nil {
				res = sr
			}
		}
		if res != nil {
			if e := show(res); e != nil {
				return e
			}
		}
		return err
	case "read":
		body, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		r, err := x12.Read(filepath.Base(*file), body)
		if err != nil {
			return err
		}
		return show(r)
	case "sample":
		_, err := out.Write(append(sample.JSON(), '\n'))
		return err
	case "rules":
		return show(map[string]any{"sources_read_on": engine.SourcesReadOn, "sources": engine.AllSources(), "unverified": engine.Unverified})
	case "pretend":
		if *dir == "" {
			return fmt.Errorf("-dir is missing")
		}
		pw := os.Getenv("CLAIMS_PRETEND_PASSWORD")
		srv, err := pretend.StartAt(*dir, "pretend", pw, &pretend.House{User: "pretend", Members: sample.Members()}, *port)
		if err != nil {
			return fmt.Errorf("%w (its password comes from CLAIMS_PRETEND_PASSWORD)", err)
		}
		defer srv.Close()
		if err := show(oa.Config{Host: "127.0.0.1", Port: srv.Port, Username: "pretend", PasswordEnv: "CLAIMS_PRETEND_PASSWORD", HostKey: srv.HostKey, Inbound: "inbound", Outbound: "outbound", TimeoutSeconds: 30, Test: true}); err != nil {
			return err
		}
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return nil
			case <-tick.C:
				if made, err := srv.Work(); err != nil {
					return err
				} else if len(made) > 0 {
					fmt.Fprintln(os.Stderr, "answered with "+strings.Join(made, ", "))
				}
			}
		}
	case "demo":
		return demo(show)
	}
	return fmt.Errorf("there is no command called %q. Run \"claims help\"", args[0])
}

func readSettings(path string) (*Settings, error) {
	if path == "" {
		return nil, fmt.Errorf("-settings is missing")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &Settings{}
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(s); err != nil {
		return nil, fmt.Errorf("could not read the settings: %w", err)
	}
	return s, nil
}

// demo sends the made-up batch to a pretend clearinghouse on this computer,
// reads the replies, and corrects the one refusal the records can prove.
func demo(show func(any) error) error {
	dir, err := os.MkdirTemp("", "claims-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	const env = "CLAIMS_DEMO_PASSWORD"
	os.Setenv(env, "made-up")
	defer os.Unsetenv(env)
	srv, err := pretend.Start(filepath.Join(dir, "house"), "pretend", "made-up", &pretend.House{User: "pretend", Members: sample.Members()})
	if err != nil {
		return err
	}
	defer srv.Close()
	box, err := oa.Open(oa.Config{Host: "127.0.0.1", Port: srv.Port, Username: "pretend", PasswordEnv: env, HostKey: srv.HostKey, Inbound: "inbound", Outbound: "outbound", Test: true})
	if err != nil {
		return err
	}
	defer box.Close()
	st, err := flow.OpenStore(filepath.Join(dir, "state.json"))
	if err != nil {
		return err
	}
	defer st.Close()
	r := &flow.Runner{Store: st, Box: box, Test: true, Sender: x12.Sender{ID: "PRETENDBILL", Name: "Pretend Billing", ContactName: "Pat Example", ContactPhone: "555-555-0100"}}
	sent, err := r.Send(sample.Batch())
	if err != nil {
		return err
	}
	if _, err := srv.Work(); err != nil {
		return err
	}
	first, err := r.Poll(sample.WithEligibility())
	if err != nil {
		return err
	}
	if _, err := srv.Work(); err != nil {
		return err
	}
	second, err := r.Poll(sample.WithEligibility())
	if err != nil {
		return err
	}
	return show(map[string]any{"1_send": sent, "2_poll": first, "3_poll": second, "log": st.Log})
}
