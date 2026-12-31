// Command claims checks ambulance trips, writes 837P files, sends them, and
// reads the replies. Every command but explain prints JSON. See claims/README.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"loadedmile/claims/desk"
	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
	"loadedmile/claims/golive"
	"loadedmile/claims/oa"
	"loadedmile/claims/paper"
	"loadedmile/claims/pass"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

const usage = `claims: check ambulance trips, write 837P files, send them and read the replies

  claims check   -in batch.json                         check trips, print the report
  claims missing -in batch.json [-settings s.json] [-office office.json]
                                                        list what is still missing before real claims can go
  claims explain -in batch.json [-trip ID]              say in plain text what is billed, what is not, and why
  claims write   -in batch.json -out DIR -settings s.json   write an 837P file, send nothing
  claims send    -in batch.json -settings s.json        check, then send what is ready
  claims poll    -in batch.json -settings s.json        read replies, correct, resend
  claims release -in batch.json -settings s.json -claim ID [-not-received]
                                                        send a stopped claim again
  claims release -in batch.json -settings s.json -file NAME -not-received
                                                        send a whole file again that never arrived
  claims release -in batch.json -settings s.json -claim ID -alike
                                                        send again every claim that the payer refused for the same reason
  claims correct -in batch.json -settings s.json -corrected c.json -approved-by NAME
                                                        send claims that payments corrected after a denial
  claims reopen  -in batch.json -settings s.json -corrected c.json -approved-by NAME -out DIR [-office office.json] [-again]
                                                        write the request to Medicare to reopen a claim it has decided
  claims proof   -settings s.json -claim ID [-out DIR]     show when a claim was filed, for a payer that says it was too late
  claims print   -in batch.json -settings s.json -office office.json -claim ID,ID -out DIR
                                                        fill in the paper form, CMS-1500, for these claims.
                                                        -claim paper-only takes all that can go no other way
  claims print   -align -office office.json -out DIR    a test sheet, to line the printer up
  claims mailed  -settings s.json -file DIR/ID.json -approved-by NAME
                                                        write down that a printed claim was mailed
  claims add-trips -in batch.json -settings s.json -claim ID -payer-number NO -approved-by NAME [-send-by DATE]
                                                        send a Texas Medicaid claim again with trips of that day found later
  claims desk    -in batch.json -answers answers.jsonl [-addr 127.0.0.1:8795]
                                                        open the screen that asks people what holds up claims
  claims connect -settings s.json                       check the connection to the clearinghouse, send nothing
  claims status  -settings s.json                       list where every claim stands
  claims read    -file REPLY                            turn one reply file into JSON
  claims pretend -dir DIR [-port 2222]                  run the pretend clearinghouse
  claims demo                                           run the whole loop, on this computer only
  claims sample                                         print the made-up batch
  claims rules                                          list every source and everything unverified

Add -answers answers.jsonl to check, explain, write, send, poll, release, correct,
reopen, add-trips or print, and the answers people gave on the screen count.

Use -in - to read from standard input.`

// Settings is the file given to -settings.
type Settings struct {
	Sender    x12.Sender `json:"sender"`
	Connector oa.Config  `json:"connector"`
	StateFile string     `json:"state_file"`
	First     int        `json:"first_claims"` // to each payer, before it has accepted one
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
	trip := fs.String("trip", "", "")
	corrected, approvedBy := fs.String("corrected", "", ""), fs.String("approved-by", "", "")
	answers, addr := fs.String("answers", "", ""), fs.String("addr", "127.0.0.1:8795", "")
	number, sendBy := fs.String("payer-number", "", ""), fs.String("send-by", "", "")
	office, align := fs.String("office", "", ""), fs.Bool("align", false, "")
	again, alike := fs.Bool("again", false, ""), fs.Bool("alike", false, "")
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
	plain := func() (*engine.Batch, error) {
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
	batch := func() (*engine.Batch, error) {
		b, err := plain()
		if err != nil || *answers == "" {
			return b, err
		}
		a, err := desk.ReadAnswers(*answers)
		if err != nil {
			return nil, err
		}
		return a.Apply(b), nil
	}

	switch args[0] {
	case "check":
		b, err := batch()
		if err != nil {
			return err
		}
		return show(b.Check())
	case "missing":
		b, err := batch()
		if err != nil {
			return err
		}
		needs := golive.Records(b)
		if *settings != "" {
			s, err := readSettings(*settings)
			if err != nil {
				return err
			}
			needs = append(needs, golive.Connection(s.Sender, s.Connector, s.StateFile, s.First)...)
		}
		if *office != "" {
			o, err := readOffice(*office)
			if err != nil {
				return err
			}
			needs = append(needs, golive.Paper(b, o)...)
		}
		golive.Sort(needs)
		return show(map[string]any{"ready": !slices.ContainsFunc(needs, func(n golive.Need) bool { return n.Stops == golive.Everything }), "missing": needs})
	case "explain":
		b, err := batch()
		if err != nil {
			return err
		}
		rep, said := b.Check(), 0
		for i := range rep.Results {
			if *trip == "" || b.Trips[i].TripID == *trip {
				if said++; said > 1 {
					fmt.Fprintf(out, "\n%s\n\n", strings.Repeat("-", 72))
				}
				fmt.Fprint(out, rep.Results[i].Explain(b.Trips[i].DateOfService))
			}
		}
		if said == 0 {
			return fmt.Errorf("trip %s is not in the batch", *trip)
		}
		return nil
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
		if err := os.MkdirAll(*outDir, 0o700); err != nil {
			return err
		}
		// A preview always carries the test mark, so it can never be billed by accident.
		// A hospital's claims are another kind and get a file of their own.
		control := 0
		for _, hospital := range []bool{false, true} {
			kind := []*engine.Claim{}
			for _, c := range claims {
				if (c.Institutional != nil) == hospital {
					kind = append(kind, c)
				}
			}
			if len(kind) == 0 {
				continue
			}
			control++
			o, err := x12.Write(x12.Envelope{Sender: s.Sender, Control: control, Time: time.Now(), Test: true}, kind)
			if err != nil {
				return err
			}
			o.Name = oa.ClaimFileName(s.Sender.ID, o.Control, true, hospital)
			if err := os.WriteFile(filepath.Join(*outDir, o.Name), o.Body, 0o600); err != nil {
				return err
			}
			if err := show(o); err != nil {
				return err
			}
		}
		return nil
	case "send", "poll", "release", "correct", "status", "print", "mailed", "add-trips", "reopen", "proof":
		var forms *paper.Office
		if args[0] == "print" || args[0] == "reopen" && *office != "" {
			var err error
			if forms, err = readOffice(*office); err != nil {
				return err
			}
			if *align && args[0] == "print" {
				if *outDir == "" {
					return fmt.Errorf("-out is missing")
				}
				name := filepath.Join(*outDir, "align.pdf")
				if err := os.MkdirAll(*outDir, 0o700); err != nil {
					return err
				}
				if err := os.WriteFile(name, paper.PDF([]paper.Page{paper.Aligner()}, forms.Offset), 0o600); err != nil {
					return err
				}
				return show(map[string]string{"pdf": name})
			}
		}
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
		r := &flow.Runner{Store: st, Sender: s.Sender, Test: s.Connector.Test, FirstClaims: s.First}
		if args[0] == "status" {
			return show(r.Summary())
		}
		if args[0] == "proof" {
			p, err := r.Proof(*claim)
			if err != nil {
				return err
			}
			if *outDir != "" {
				if err := os.MkdirAll(*outDir, 0o700); err != nil {
					return err
				}
				p.File = filepath.Join(*outDir, p.ClaimID+"-filed.txt")
				if err := os.WriteFile(p.File, []byte(p.Text), 0o600); err != nil {
					return err
				}
			}
			return show(p)
		}
		if args[0] == "mailed" {
			if err := mailed(r, *file, *approvedBy, *notReceived); err != nil {
				return err
			}
			return show(r.Summary())
		}
		b, err := batch()
		if err != nil {
			return err
		}
		if args[0] == "print" {
			p, err := printForms(r, b, forms, *claim, *outDir, *notReceived)
			if err != nil {
				return err
			}
			return show(p)
		}
		var fixes []flow.Correction
		if args[0] == "correct" || args[0] == "reopen" {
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
		if args[0] == "reopen" {
			q, err := reopen(r, b, fixes, forms, *approvedBy, *outDir, *again)
			if err != nil {
				return err
			}
			return show(q)
		}
		if *alike && (args[0] != "release" || *file != "" || *notReceived || *claim == "") {
			return fmt.Errorf("-alike goes with release and -claim, and with neither -file nor -not-received")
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
		case "add-trips":
			var by engine.Date
			if *sendBy != "" {
				if err := by.UnmarshalJSON([]byte(`"` + *sendBy + `"`)); err != nil {
					return fmt.Errorf("-send-by: %w", err)
				}
			}
			var cr *flow.CorrectResult
			if cr, err = r.AddTrips(b, *claim, *number, by, *approvedBy); cr != nil {
				res = cr
			}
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
			if *alike {
				var fr *flow.FileResult
				if fr, err = r.ReleaseAlike(b, *claim); fr != nil {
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
	case "connect":
		s, err := readSettings(*settings)
		if err != nil {
			return err
		}
		t := oa.Try(s.Connector)
		if err := show(t); err != nil {
			return err
		}
		if !t.OK {
			return fmt.Errorf("the connection is not ready")
		}
		return nil
	case "desk":
		return openDesk(*inFile, *answers, *addr, out)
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

// openDesk serves the screen until it is stopped. It reads the batch again when
// the file changes.
func openDesk(in, answers, addr string, out io.Writer) error {
	if in == "" || in == "-" || answers == "" {
		return fmt.Errorf("desk needs -in with a file, and -answers with the file to keep answers in")
	}
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
		return fmt.Errorf("-addr must be an address on this computer, such as 127.0.0.1:8795")
	}
	var keys pass.Keys
	if file := os.Getenv("LM_ACCESS_KEYS"); file != "" {
		if keys, err = pass.ReadKeys(file); err != nil {
			return err
		}
	}
	a, err := desk.OpenAnswers(answers)
	if err != nil {
		return err
	}
	defer a.Close()
	d := desk.New(a)
	fresh := desk.Follow(d, in)
	if err := fresh(); err != nil {
		return err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "{\"open\": \"http://%s/\"}\n", l.Addr())
	srv := &http.Server{Handler: desk.Handler(d, keys, fresh), ReadHeaderTimeout: 10 * time.Second}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()
	if err := srv.Serve(l); err != http.ErrServerClosed {
		return err
	}
	return nil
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
