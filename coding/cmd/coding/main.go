// Command coding proposes codes from finished charts, checks codes against the
// official lists, and answers the same questions over HTTP for other parts.
//
//	coding propose [-agency agency.json] [chart.json ...]   read charts, or one from standard input
//	coding read                                            show what the reader finds in words from standard input
//	coding check CODE DAY                                  is this diagnosis, HCPCS or ZIP code in force that day?
//	coding search DAY words ...                            find a diagnosis code by words
//	coding serve [-addr 127.0.0.1:8096]                     the JSON service
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"loadedmile/coding"
	"loadedmile/coding/codes"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "coding:", err)
		os.Exit(1)
	}
}

func show(v any) error {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("say what to do: propose, read, check, search or serve")
	}
	switch args[0] {
	case "propose":
		f := flag.NewFlagSet("propose", flag.ContinueOnError)
		file := f.String("agency", "", "the agency's lists, as JSON")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		var a coding.Agency
		if *file != "" {
			raw, err := os.ReadFile(*file)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return fmt.Errorf("%s: %w", *file, err)
			}
		}
		one := func(raw []byte) error {
			p, err := coding.Propose(raw, a)
			if err != nil {
				return err
			}
			return show(p)
		}
		if f.NArg() == 0 {
			raw, err := io.ReadAll(os.Stdin)
			if err != nil {
				return err
			}
			return one(raw)
		}
		for _, n := range f.Args() {
			raw, err := os.ReadFile(n)
			if err != nil {
				return err
			}
			if err := one(raw); err != nil {
				return fmt.Errorf("%s: %w", n, err)
			}
		}
		return nil
	case "read":
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		return show(coding.Read(string(raw)))
	case "check":
		if len(args) != 3 {
			return errors.New("check needs a code and a day, such as: check R07.9 2027-01-05")
		}
		return show(check(args[1], args[2]))
	case "search":
		if len(args) < 3 {
			return errors.New("search needs a day and words, such as: search 2027-01-05 hip fracture")
		}
		return show(coding.Find(strings.Join(args[2:], " "), args[1], 25))
	case "serve":
		f := flag.NewFlagSet("serve", flag.ContinueOnError)
		where := os.Getenv("ADDR")
		if where == "" {
			where = "127.0.0.1:8096"
		}
		addr := f.String("addr", where, "where to listen; it has no sign-in, so keep it on this computer")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		s := &http.Server{Addr: *addr, Handler: handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
		go func() {
			<-ctx.Done()
			c, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			s.Shutdown(c)
		}()
		log.Printf("coding on http://%s", *addr)
		if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
	return fmt.Errorf("%q is not something this can do", args[0])
}

var (
	zip   = regexp.MustCompile(`^\d{5}(-?\d{4})?$`)
	hcpcs = regexp.MustCompile(`(?i)^([a-v]\d{4}|[a-z0-9]{2})$`)
)

// check tells by its shape which list a code belongs to. A few HCPCS codes look
// like diagnosis codes without their dot, so those are looked up in both.
func check(code, day string) codes.Answer {
	code = strings.TrimSpace(code)
	switch {
	case zip.MatchString(code):
		return codes.ZIP(code, day)
	case hcpcs.MatchString(code):
		if a := codes.HCPCS(code, day); a.Valid || len(code) == 2 || strings.HasPrefix(strings.ToUpper(code), "A0") {
			return a
		}
	}
	return codes.Diagnosis(code, day)
}

func handler() http.Handler {
	m := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	no := func(w http.ResponseWriter, status int, code, words string) {
		reply(w, status, map[string]any{"error": map[string]string{"code": code, "message": words}})
	}
	body := func(w http.ResponseWriter, r *http.Request, v any) bool {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
		d.DisallowUnknownFields()
		if err := d.Decode(v); err != nil {
			no(w, 400, "bad_json", "The request cannot be read: "+err.Error())
			return false
		}
		return true
	}
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, map[string]any{"ok": codes.Diagnosis("R07.9", "2027-01-05").Valid, "part": "coding"})
	})
	m.HandleFunc("POST /v1/propose", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Chart  json.RawMessage `json:"chart"`
			Agency coding.Agency   `json:"agency"`
		}
		if !body(w, r, &in) {
			return
		}
		p, err := coding.Propose(in.Chart, in.Agency)
		if err != nil {
			no(w, 422, "not_a_chart", err.Error())
			return
		}
		reply(w, 200, p)
	})
	m.HandleFunc("POST /v1/check", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Day   string   `json:"day"`
			Codes []string `json:"codes"`
		}
		if !body(w, r, &in) {
			return
		}
		if len(in.Codes) > 1000 {
			no(w, 413, "too_many", "Send up to 1,000 codes at once.")
			return
		}
		type clash struct {
			A     string `json:"a"`
			B     string `json:"b"`
			Words string `json:"words"`
		}
		out := struct {
			Answers       []codes.Answer `json:"answers"`
			NeverTogether []clash        `json:"never_together"`
		}{[]codes.Answer{}, []clash{}}
		for _, c := range in.Codes {
			out.Answers = append(out.Answers, check(c, in.Day))
		}
		for i := range min(len(in.Codes), 50) {
			for j := range i {
				if words, yes := codes.NeverTogether(in.Codes[j], in.Codes[i]); yes {
					out.NeverTogether = append(out.NeverTogether, clash{in.Codes[j], in.Codes[i], words})
				}
			}
		}
		reply(w, 200, out)
	})
	m.HandleFunc("POST /v1/exact", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Day  string `json:"day"`
			Code string `json:"code"`
			Side string `json:"side"`
		}
		if !body(w, r, &in) {
			return
		}
		code, why, settled := coding.Exact(in.Code, in.Day, coding.Details{Side: in.Side})
		reply(w, 200, map[string]any{"code": code, "why": why, "settled": settled})
	})
	m.HandleFunc("GET /v1/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if _, err := time.Parse(time.DateOnly, q.Get("day")); err != nil || len(q.Get("words")) > 200 {
			no(w, 400, "bad_question", "Send day, such as 2027-01-05, and words, up to 200 letters.")
			return
		}
		reply(w, 200, map[string]any{"codes": coding.Find(q.Get("words"), q.Get("day"), 25)})
	})
	m.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { no(w, 404, "not_found", "There is no such address.") })
	return m
}
