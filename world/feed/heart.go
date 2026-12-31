package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/world"
)

// heartScore is how the core part ran a month of one agency's trips with
// nobody at the desk.
type heartScore struct {
	Agency      string            `json:"agency_id"`
	Trips       int               `json:"trips"`
	Days        int               `json:"business_days_played"`
	Refused     int               `json:"trips_it_would_not_take"`
	Finished    int               `json:"trips_finished_without_a_person"`
	Waiting     int               `json:"trips_waiting_for_a_person"`
	Moving      int               `json:"trips_still_moving"`
	Needless    int               `json:"waiting_though_software_could_settle_it"`
	Reasons     []Count           `json:"why_it_asked_for_a_person"`
	Claims      int               `json:"claims_sent"`
	Twice       int               `json:"claims_sent_twice"`
	RightClaim  int               `json:"claims_right"`
	WrongClaim  int               `json:"claims_wrong"`
	Wrong       []Count           `json:"what_was_wrong"`
	NotOwed     int               `json:"claims_sent_that_nobody_owes"`
	Due         int64             `json:"payers_should_have_paid_cents"`
	Got         int64             `json:"payers_paid_cents"`
	Papers      int               `json:"papers_it_asked_for"`
	Bills       int               `json:"patient_bills"`
	BillsRight  int               `json:"patient_bills_right"`
	Unreadable  int               `json:"requests_we_did_not_expect"`
	Examples    map[string]string `json:"examples"`
	wrongs      map[string]int
	reasonCount map[string]int
}

type corePayer struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Member string `json:"member_id"`
	QMB    bool   `json:"qmb_only,omitempty"`
	Active bool   `json:"active_on_date_of_service"`
}

type coreSend struct {
	SendID, Kind, On string
	ClaimID          string
	TripID           string
	Payer            corePayer
	Charge           int64
	Lines            []struct {
		Code      string `json:"code"`
		Modifiers string `json:"modifiers"`
		Quantity  string `json:"quantity"`
		Charge    int64  `json:"charge_cents"`
	}
}

func (c *coreSend) UnmarshalJSON(b []byte) error {
	type plain coreSend
	x := struct {
		SendID  *string `json:"send_id"`
		ClaimID *string `json:"claim_id"`
		TripID  *string `json:"trip_id"`
		Charge  *int64  `json:"charge_cents"`
		*plain
	}{&c.SendID, &c.ClaimID, &c.TripID, &c.Charge, (*plain)(c)}
	return json.Unmarshal(b, &x)
}

// outside answers core's questions with the truth about each trip.
type outside struct {
	mu    sync.Mutex
	o     *office
	r     *heartScore
	sends map[string]*coreSend
	claim map[string]*coreSend
	first map[string]string // trip and payer to the claim that was sent
	paid  map[string]bool
	bills map[string]int64
}

func member2(s string) string { return strings.ToUpper(strings.ReplaceAll(s, "-", "")) }

func (h *outside) note(k, trip string) {
	if h.r.Examples[k] == "" {
		h.r.Examples[k] = trip
	}
}

func place(t *world.Trip, member string) int {
	return slices.IndexFunc(t.Covers, func(c world.Cover) bool { return member2(c.Member) == member2(member) })
}

func (h *outside) take(c *coreSend) {
	h.sends[c.SendID] = c
	if c.Kind != "claim" {
		return
	}
	h.claim[c.ClaimID] = c
	h.r.Claims++
	t := h.o.w.Trip(c.TripID)
	if t == nil {
		h.r.Unreadable++
		return
	}
	k := c.TripID + "|" + member2(c.Payer.Member)
	if had := h.first[k]; had != "" {
		h.r.Twice++
		h.note("sent twice", c.TripID)
	}
	h.first[k] = c.ClaimID
	if !t.Key.Payable {
		h.r.NotOwed++
		h.note("not owed: "+t.Key.Why, c.TripID)
		return
	}
	if why := h.wrong(t, c); why != "" {
		h.r.WrongClaim++
		h.r.wrongs[why]++
		h.note("wrong claim: "+why, c.TripID)
	} else {
		h.r.RightClaim++
	}
}

func (h *outside) wrong(t *world.Trip, c *coreSend) string {
	want := t.Billed()
	if place(t, c.Payer.Member) < 0 {
		return "the patient does not have this coverage"
	}
	if len(c.Lines) != len(want) {
		return "the number of lines"
	}
	for i, l := range c.Lines {
		if l.Code != want[i].Code {
			if want[i].Code != "A0425" {
				return "the level: " + l.Code + " for " + want[i].Code
			}
			return "the lines"
		}
		if l.Charge != want[i].Charge {
			if l.Code == "A0425" {
				return "the miles or their charge"
			}
			return "the charge"
		}
	}
	return ""
}

func (h *outside) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	bits := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch r.Method + " " + bits[0] {
	case "POST eligibility":
		var a struct {
			Last  string `json:"last_name"`
			First string `json:"first_name"`
			Birth string `json:"birth_date"`
			Day   string `json:"date_of_service"`
			Payer *corePayer
		}
		json.Unmarshal(body, &a)
		var covers []world.Cover
		best := 0
		for _, f := range h.o.trips { // the patient as the payers know them that day
			t, n := f.t, 0
			if t.Date != a.Day {
				continue
			}
			for _, same := range []bool{a.Payer != nil && place(t, a.Payer.Member) >= 0, t.Patient.Birth == a.Birth, strings.EqualFold(t.Patient.Last, a.Last), strings.EqualFold(t.Patient.First, a.First)} {
				if same {
					n++
				}
			}
			if n > best && n >= 2 {
				best, covers = n, t.Covers
			}
		}
		for _, c := range covers {
			if a.Payer == nil || a.Payer.Kind == c.Payer.OutKind() {
				reply(world.M{"active": true, "payer": corePayer{Kind: c.Payer.OutKind(), Name: c.Payer.Name, Member: c.Member, Active: true, QMB: a.Payer != nil && a.Payer.QMB}})
				return
			}
		}
		reply(world.M{"active": false, "payer": nil})
	case "POST authorizations":
		var a struct {
			TripID string `json:"trip_id"`
		}
		json.Unmarshal(body, &a)
		t := h.o.w.Trip(a.TripID)
		if t != nil && t.Auth != nil && !t.Has("no_authorization") {
			reply(world.M{"decision": "approved", "number": t.Auth.Number, "reason": ""})
		} else if t != nil && len(t.Covers) > 0 && !t.Covers[0].Payer.AuthNeeded && !t.Has("no_authorization") {
			reply(world.M{"decision": "approved", "number": "NOTNEEDED" + t.TripID[len(t.TripID)-6:], "reason": ""})
		} else {
			reply(world.M{"decision": "denied", "number": "", "reason": "No request was made before the trip."})
		}
	case "POST sends":
		c := &coreSend{}
		if err := json.Unmarshal(body, c); err != nil {
			h.r.Unreadable++
			http.Error(w, err.Error(), 400)
			return
		}
		h.take(c)
		reply(world.M{"status": "accepted", "ref": "R" + c.SendID, "reason": ""})
	case "GET sends":
		_, ok := h.sends[bits[len(bits)-1]]
		reply(world.M{"found": ok, "status": "accepted", "ref": "", "reason": "", "complete_through": time.Now()})
	case "GET answers":
		c := h.claim[bits[len(bits)-1]]
		if c == nil || r.URL.Query().Get("on") < world.AddDays(c.On, 14) {
			reply(world.M{"answer": nil})
			return
		}
		a := world.M{"message_id": "ans-" + c.ClaimID, "agency_id": h.o.id, "claim_id": c.ClaimID, "answered_on": world.AddDays(c.On, 14), "result": "denied", "denial_reason": "provider_error", "denial_text": "The claim does not match our records.",
			"paid_cents": 0, "adjustment_cents": 0, "deductible_cents": 0, "coinsurance_cents": 0, "copay_cents": 0}
		if t := h.o.w.Trip(c.TripID); t != nil && !t.Key.Payable {
			a["denial_reason"], a["denial_text"] = "not_covered", t.Key.Why
		} else if t != nil && h.wrong(t, c) == "" {
			n, all := place(t, c.Payer.Member), h.o.w.Answers(t)
			if n < len(all) {
				x := all[n]
				a["result"], a["denial_reason"], a["denial_text"] = "paid", "", ""
				a["paid_cents"], a["deductible_cents"], a["coinsurance_cents"], a["copay_cents"] = x.Paid, x.Deductible, x.Coinsurance, x.Copay
				a["adjustment_cents"] = x.Charge - x.Paid - x.Deductible - x.Coinsurance - x.Copay
				if !h.paid[c.ClaimID] {
					h.paid[c.ClaimID] = true
					h.r.Got += x.Paid
				}
			}
		}
		reply(world.M{"answer": a})
	case "POST v1": // a patient's bill, or an event we need not hear about again
		var b struct {
			TripID  string `json:"trip_id"`
			Amounts struct {
				Owes int64 `json:"patient_responsibility_cents"`
			} `json:"amounts"`
		}
		if json.Unmarshal(body, &b); bits[1] == "balances" {
			h.bills[b.TripID] = b.Amounts.Owes
		}
		reply(world.M{})
	case "GET v1":
		if bits[1] == "events" {
			reply(world.M{"events": []any{}})
			return
		}
		status := "paid"
		if t := h.o.w.Trip(bits[len(bits)-1]); t != nil && t.Key.Protected {
			status = "not_billable"
		}
		reply(world.M{"status": status, "paused": []any{}, "balance_cents": 0})
	default:
		h.r.Unreadable++
		http.NotFound(w, r)
	}
}

func heart(ctx context.Context, repo, work string, db *database, offices []*office, n int) (*heartScore, error) {
	const days, perDay = 100, 2 * time.Second
	o := offices[0]
	r := &heartScore{Agency: o.id, Days: days, Examples: map[string]string{}, wrongs: map[string]int{}, reasonCount: map[string]int{}}
	bin := filepath.Join(work, "core")
	if out, err := command(filepath.Join(repo, "core"), nil, "go", "build", "-o", bin, "./cmd/core"); err != nil {
		return nil, fmt.Errorf("the core part does not build: %s", lastLines(out, 3))
	}
	dsn, err := db.create(ctx, "core")
	if err != nil {
		return nil, err
	}
	h := &outside{o: o, r: r, sends: map[string]*coreSend{}, claim: map[string]*coreSend{}, first: map[string]string{}, paid: map[string]bool{}, bills: map[string]int64{}}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	house := &http.Server{Handler: h}
	go house.Serve(l)
	defer house.Close()
	port, err := spare()
	if err != nil {
		return nil, err
	}
	at := fmt.Sprintf("127.0.0.1:%d", port)

	start := time.Date(2026, 4, 1, 13, 0, 0, 0, time.UTC)
	env := []string{"DATABASE_URL=" + dsn + "?sslmode=disable", "HOUSE_URL=http://" + l.Addr().String(), "PATIENTS_URL=http://" + l.Addr().String(), "PATIENT_KEYS=" + o.id + "=made-up", "LISTEN=" + at}
	if out, err := command(work, env, bin, "migrate"); err != nil {
		return nil, fmt.Errorf("core migrate: %s", lastLines(out, 3))
	}
	if out, err := command(work, env, bin, "add-agency", o.id, o.a.Name, o.a.NPI); err != nil {
		return nil, fmt.Errorf("core add-agency: %s", lastLines(out, 3))
	}
	for _, code := range sortedKeys(o.a.Prices) {
		if out, err := command(work, env, bin, "set-price", o.id, code, fmt.Sprint(o.a.Prices[code])); err != nil {
			return nil, fmt.Errorf("core set-price: %s", lastLines(out, 3))
		}
	}
	// add-agency always writes the same two advanced skills and no command
	// changes them, so the agency's real list goes in by hand.
	als, _ := json.Marshal(o.w.GivenAgency(o.a)["als_procedures"])
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	_, err = pool.Exec(ctx, "UPDATE core.agencies SET als_procedures = $1 WHERE agency_id = $2", als, o.id)
	pool.Close()
	if err != nil {
		return nil, fmt.Errorf("core's agency list has changed: %w", err)
	}
	out, err := command(work, env, bin, "add-key", o.id, "world")
	if err != nil {
		return nil, fmt.Errorf("core add-key: %s", lastLines(out, 3))
	}
	key := strings.TrimSpace(out[strings.LastIndex(out, ":")+1:])

	began := time.Now()
	speed := float64(24*time.Hour) / float64(perDay)
	c := exec.Command(bin, "serve")
	c.Dir, c.Env = work, append(append(os.Environ(), env...), fmt.Sprintf("CORE_TEST_CLOCK=%s,%d,%g", start.Format(time.RFC3339), began.Unix(), speed))
	log, err := os.Create(filepath.Join(work, "core.log"))
	if err != nil {
		return nil, err
	}
	defer log.Close()
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		return nil, err
	}
	defer func() { c.Process.Signal(syscall.SIGTERM); c.Wait() }()

	client := &http.Client{Timeout: 20 * time.Second}
	call := func(method, path string, in, into any) (int, error) {
		b, _ := json.Marshal(in)
		q, err := http.NewRequestWithContext(ctx, method, "http://"+at+path, bytes.NewReader(b))
		if err != nil {
			return 0, err
		}
		q.Header.Set("Authorization", "Bearer "+key)
		q.Header.Set("Content-Type", "application/json")
		p, err := client.Do(q)
		if err != nil {
			return 0, err
		}
		defer p.Body.Close()
		if into != nil {
			return p.StatusCode, json.NewDecoder(p.Body).Decode(into)
		}
		return p.StatusCode, nil
	}
	for i := 0; ; i++ {
		if code, _ := call("GET", "/v1/health", nil, nil); code == 200 {
			break
		}
		if i > 100 {
			return nil, fmt.Errorf("core did not start; its log ends: %s", tailOf(log.Name()))
		}
		time.Sleep(100 * time.Millisecond)
	}

	var trips []*world.Trip
	for _, f := range o.trips {
		if f.t.Date >= "2026-03-01" && f.t.Date <= "2026-03-31" && f.t.ChartDone <= start.Format(time.DateOnly) && len(trips) < n {
			trips = append(trips, f.t)
		}
	}
	r.Trips = len(trips)
	send := func(t *world.Trip, version int) (int, string, error) {
		fixed := func(kind string) bool {
			f := o.byID[t.TripID]
			fl := o.flaw(f, kind)
			return version > 1 && fl != nil && fl.Fix >= 0
		}
		var got struct{ Error, Message string }
		code, err := call("POST", "/v1/trips", world.M{"message_id": fmt.Sprintf("%s-%d", t.TripID, version), "trip": o.w.Given(t, fixed, nil)}, &got)
		return code, got.Error + ": " + got.Message, err
	}
	for _, t := range trips {
		code, why, err := send(t, 1)
		if err != nil {
			return nil, err
		}
		if code != 200 {
			r.Refused++
			h.note("refused "+plainReason(why), t.TripID)
		}
	}
	type due struct {
		t  *world.Trip
		at time.Time
	}
	var papers []due
	asked := map[string]bool{}
	for time.Since(began) < days*perDay {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var ev struct {
			Events []struct {
				ID   string `json:"event_id"`
				Type string `json:"type"`
				Trip string `json:"trip_id"`
			} `json:"events"`
		}
		if _, err := call("GET", "/v1/events?limit=200", nil, &ev); err != nil {
			return nil, err
		}
		for _, e := range ev.Events {
			if e.Type == "document.needed" {
				r.Papers++
				if !asked[e.Trip] {
					asked[e.Trip] = true
					papers = append(papers, due{o.w.Trip(e.Trip), time.Now().Add(3 * perDay)}) // the paper takes three days
				}
			}
			if _, err := call("POST", "/v1/events/"+e.ID+"/ack", nil, nil); err != nil {
				return nil, err
			}
		}
		for len(papers) > 0 && time.Now().After(papers[0].at) {
			if _, _, err := send(papers[0].t, 2); err != nil {
				return nil, err
			}
			papers = papers[1:]
		}
		time.Sleep(200 * time.Millisecond)
	}

	reasons := map[string]string{}
	for _, t := range trips {
		var s struct {
			Status  string
			Waiting *struct{ Reason, Detail string } `json:"waiting_for"`
		}
		if code, err := call("GET", "/v1/trips/"+t.TripID, nil, &s); err != nil {
			return nil, err
		} else if code != 200 {
			continue
		}
		switch s.Status {
		case "finished":
			r.Finished++
		case "needs_person":
			r.Waiting++
			k := s.Waiting.Reason
			if k != "denied" {
				k += ": " + plainReason(s.Waiting.Detail)
			}
			r.reasonCount[k]++
			if reasons[k] == "" {
				reasons[k] = t.TripID
			}
			if !t.Key.PersonNeeded && t.Key.Payable {
				r.Needless++
			}
		default:
			r.Moving++
		}
		for _, d := range t.Key.Due {
			r.Due += d.Cents
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, cents := range h.bills {
		t := o.w.Trip(id)
		r.Bills++
		f := o.w.Final(t)
		want := f.Deductible + f.Coinsurance + f.Copay
		if len(t.Covers) == 0 {
			want = f.Charge
		}
		if cents == want {
			r.BillsRight++
		} else {
			k := "wrong patient bill"
			if old := r.Examples[k]; old == "" || id < old {
				r.Examples[k] = id
			}
		}
	}
	r.Reasons, r.Wrong = counts(r.reasonCount, reasons), counts(r.wrongs, nil)
	return r, nil
}

func tailOf(name string) string {
	b, _ := os.ReadFile(name)
	return lastLines(string(b), 3)
}
