package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// show plays some weeks of made-up trips and then leaves everything open, with
// work still waiting on every desk, so that people can look around.
func showIt(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	p := Plan{Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }, Patched: true, Screens: true}
	fs.StringVar(&p.Dir, "dir", "", "a new folder; left out, a temporary one that is deleted at the end")
	fs.StringVar(&p.Repo, "repo", "..", "the folder with all the parts")
	fs.IntVar(&p.Trips, "trips", 240, "how many trips")
	fs.IntVar(&p.Days, "days", 40, "days over which they happen")
	fs.IntVar(&p.Stop, "stop", 32, "the day on which the clock slows down to normal")
	fs.Uint64Var(&p.Seed, "seed", 1, "the same number makes the same trips")
	addr := fs.String("addr", "127.0.0.1:8090", "the first page; this computer only")
	help := fs.String("help-with", helpers, "facts the made-up world adds because no part can find them out yet")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !strings.HasPrefix(*addr, "127.0.0.1:") {
		return errors.New("this is a test and answers only on this computer, such as -addr 127.0.0.1:8090")
	}
	if p.Stop < 1 {
		return errors.New("-stop must be 1 or more")
	}
	if p.Dir == "" {
		dir, err := os.MkdirTemp("", "together-")
		if err != nil {
			return err
		}
		os.Chmod(dir, 0o755)    //nolint:errcheck // when root runs this, the database runs as somebody else
		defer os.RemoveAll(dir) //nolint:errcheck // only made-up data
		p.Dir = dir
	} else if l, err := os.ReadDir(p.Dir); err == nil && len(l) > 0 && os.Getenv(patchedHere) == "" {
		return fmt.Errorf("%s is not empty", p.Dir)
	}
	p.Helping = helping(*help)
	if done, err := rebuilt(ctx, p); done {
		return err
	}
	r, err := Start(ctx, p)
	if r != nil {
		defer r.Close()
	}
	if err != nil {
		return err
	}
	if err := r.Season(ctx); err != nil {
		return err
	}
	list, err := r.screens(ctx)
	if err != nil {
		return err
	}
	from, began := r.time(), time.Now()
	go func() { // from here on a minute is a minute
		for ctx.Err() == nil {
			time.Sleep(time.Second)
			say("clock", r.set(from.Add(time.Since(began))))
		}
	}()
	s := &http.Server{Addr: *addr, ReadHeaderTimeout: 10 * time.Second, Handler: r.door(list)}
	go func() { <-ctx.Done(); s.Close() }()
	r.Say("\nEverything is open. Start at http://%s and press Ctrl+C here to stop.", *addr)
	l, err := net.Listen("tcp", *addr) // written out, so that ops takes this for a command and not for a part to keep running
	if err != nil {
		return err
	}
	if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

type screen struct {
	Name, What, At string
	Email          string
	Password       string
	secret         string
	Code           string
	Letter, Born   string
	Crew           string
}

func (r *Run) screens(ctx context.Context) ([]screen, error) {
	app := r.World.At
	app.App, app.Dispatch = r.App, r.Dispatch
	list := []screen{
		{Name: "The whole company", What: "Every agency's trips and money on one page, and what waits for a person", At: app.App},
		{Name: "The biller's desk", What: "The list of work: what stops a claim, and what to do about it", At: r.Work},
		{Name: "Dispatch", What: "The board for calls and crews. Take a call, or look at another day or agency", At: app.Dispatch},
		{Name: "Charting", What: "What a crew fills in on the truck. It also works without internet", At: app.Charting, Crew: r.World.Set.Agencies[0].AgencyID + "-101"},
		{Name: "The patient's bill", What: "What a patient sees. The link is in the letter each one gets", At: app.Patients},
	}
	if c, born, err := r.letter(); err != nil {
		return nil, err
	} else if c != "" {
		p := &list[len(list)-1]
		p.What = "What a patient sees, with the code from the letter"
		p.Letter, p.Born = c, usDate(born)
	}
	list = append(list, screen{Name: "The rounds", What: "What the licenses, the codes, Texas law and Medicare's approvals say about these trips, the most urgent first", At: r.Rounds})
	if err := again(ctx, r.comingRides); err != nil {
		return nil, fmt.Errorf("booking rides for the next days: %w", err)
	}
	list = append(list, screen{Name: "Approvals", What: "Planned rides that a private plan has to approve before they are driven", At: r.Schedule.at},
		screen{Name: "Payments on paper", What: "One insurer sends no files. Its notices are typed in here and balanced to the check", At: r.Paper.at})
	if r.Papers.bin != "" {
		at, err := r.Papers.leaveOpen(ctx, r.time().Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		list = append(list, screen{Name: "The mailroom", What: "Scanned papers the program would not decide by itself", At: at})
	}
	who := []string{}
	for k := range r.Office.people {
		who = append(who, k)
	}
	sort.Strings(who)
	for _, k := range who {
		l := r.Office.people[k]
		s := screen{Name: "The agencies' pages, as " + k, What: "What the ambulance service sees: its trips, the papers we ask for, its monthly statement", At: r.Office.at, Email: l.email, Password: l.password, secret: l.secret}
		if k == "biller" {
			s.Name, s.What = "The agencies' pages, as our biller", "Every agency, and the papers they sent in"
		}
		list = append(list, s)
	}
	return list, nil
}

// comingRides books a few rides for the next days with plans that have to approve
// them, and leaves the asking to whoever looks around.
func (r *Run) comingRides() error {
	a := &r.World.Set.Agencies[0]
	var home, clinic string
	for _, p := range a.Places {
		switch {
		case p.Kind == "skilled_nursing" && home == "":
			home = p.PlaceID
		case p.Kind == "hospital" && clinic == "":
			clinic = p.PlaceID
		}
	}
	days := 1
	for _, p := range a.Payers {
		if public(p.OfficeAllyID) || p.AuthNonEmergency == nil || !*p.AuthNonEmergency || r.booked[p.PayerID] {
			continue
		}
		days++
		at := r.time().AddDate(0, 0, days)
		in := map[string]any{"priority": "scheduled", "level": "BLS", "caller_name": "Ward clerk (made up)", "caller_phone": "555-010-0100", "origin_id": home, "destination_id": clinic, "pickup_at": at.Format(time.RFC3339), "appointment_at": at.Add(time.Hour).Format(time.RFC3339),
			"return": map[string]any{"pickup_at": at.Add(4 * time.Hour).Format(time.RFC3339), "will_call": false}, "new_patient": map[string]any{"name": []string{"Casey", "Robin", "Jordan"}[days%3] + " Samplebook", "birth_date": "1961-04-12", "weight_lb": 170},
			"reason": "Wound care at the hospital", "why_ambulance": "Cannot sit upright, needs a stretcher", "payer_id": "PAY-" + a.AgencyID + "-" + p.PayerID, "member_id": fmt.Sprintf("T9000%04d", days)}
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		req, err := http.NewRequest("POST", r.Dispatch+"/api/agencies/"+a.AgencyID+"/trips", bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-Id", "DSP-"+a.AgencyID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		said, _ := io.ReadAll(io.LimitReader(resp.Body, 500)) //nolint:errcheck // only for the message
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("%d: %s", resp.StatusCode, said)
		}
		r.booked[p.PayerID] = true
	}
	return post(r.Schedule.at+"/v1/look", nil, nil)
}

// letter picks one patient's bill that is still open, for looking at.
func (r *Run) letter() (code, born string, err error) {
	var got struct {
		Letters []struct {
			Code, BirthDate string
			BalanceCents    int64
		} `json:"letters"`
	}
	if err := get(r.World.At.App+"/v1/test/letters", &got); err != nil {
		return "", "", err
	}
	for _, l := range got.Letters {
		if l.Code != "" && l.BirthDate != "" && l.BalanceCents > 0 {
			code, born = l.Code, l.BirthDate
		}
	}
	return code, born, nil
}

var first = template.Must(template.New("").Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta http-equiv="refresh" content="20">
<title>Loaded Mile, everything together</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:46rem;margin:2rem auto;padding:0 1rem;color:#1c2430;background:#fff}
h1{font-size:1.5rem;margin:0}li{margin:0 0 1.1rem}ol,ul{padding:0;list-style:none}a{color:#0a58a8;font-weight:600}code{background:#eef1f5;padding:.1rem .35rem;border-radius:4px}
.note{background:#fff6dc;padding:.7rem 1rem;border-radius:6px}small{color:#55606f}
@media(prefers-color-scheme:dark){body{background:#12161c;color:#e6eaf0}a{color:#8ec2ff}code{background:#232a34}.note{background:#3a3214}small{color:#a3adba}}</style>
<h1>Loaded Mile, everything together</h1>
<p>It is <b>{{.Now}}</b> in here. {{.Trips}} made-up trips so far.</p>
<p class="note">Every patient, trip, payer and dollar is made up. Nothing leaves this computer.</p>
<ul>{{range .List}}<li><a href="{{.At}}" target="_blank" rel="noopener">{{.Name}}</a><br>{{.What}}{{if .Email}}<br><small>Sign in with <code>{{.Email}}</code> <code>{{.Password}}</code> and the code <code>{{.Code}}</code></small>{{end}}{{if .Crew}}<br><small>Sign in as <code>{{.Crew}}</code> with the PIN <code>246810</code></small>{{end}}{{if .Letter}}<br><small>One letter's code is <code>{{.Letter}}</code>, and that patient was born on <code>{{.Born}}</code></small>{{end}}</li>{{end}}</ul>
<p><small>The codes change every half minute, like the ones on a phone. Each works once.</small></p></html>`))

// door is the first page: where everything is, and how to get in.
func (r *Run) door(list []screen) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/" {
			http.NotFound(w, q)
			return
		}
		now := r.time()
		view := append([]screen{}, list...)
		for i := range view {
			if view[i].secret != "" {
				view[i].Code = code(view[i].secret, now)
			}
		}
		started := 0
		for _, t := range r.World.Trips {
			if t.Day <= now.Format(time.DateOnly) {
				started++
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		zone, err := time.LoadLocation("America/Chicago")
		if err != nil {
			zone = time.UTC
		}
		first.Execute(w, map[string]any{"Now": now.In(zone).Format("Monday, January 2, 2006, 3:04 PM"), "Trips": started, "List": view}) //nolint:errcheck // the reader has gone away
	})
}
