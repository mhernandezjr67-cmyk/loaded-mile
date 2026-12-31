package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"loadedmile/world"
)

// deskScore is how the biller's screen handled the year.
type deskScore struct {
	Trips      int               `json:"trips_given"`
	Shown      int               `json:"trips_shown"`
	Items      int               `json:"items_given"`
	ItemsShown int               `json:"items_shown"`
	Cents      int64             `json:"items_cents_given"`
	CentsShown int64             `json:"items_cents_shown"`
	Searches   int               `json:"searches"`
	Found      int               `json:"searches_that_found_the_trip_first"`
	Changes    int               `json:"changes_tried"`
	ChangesOK  int               `json:"changes_that_did_what_they_should"`
	Questions  int               `json:"questions_asked"`
	Right      int               `json:"questions_answered_right"`
	Refused    int               `json:"questions_it_said_it_could_not_answer"`
	Wrong      int               `json:"questions_answered_wrong"`
	Examples   map[string]string `json:"examples"`
}

var queueOf = []struct{ word, queue string }{{"signature", "papers"}, {"pcs", "papers"}, {"authorization", "papers"}, {"denial", "denials"}, {"appeal", "denials"}, {"coverage", "coverage"}, {"job", "coverage"}, {"details", "details"}, {"zip", "details"}, {"refused", "sentback"}, {"called", "quiet"}, {"exception", "money"}, {"takeback", "money"}, {"refund", "money"}, {"write_off", "money"}}

// screen is one trip in the shape the workspace part reads.
func (o *office) screen(f *file) world.M {
	t := f.t
	payer, member := "Self pay", ""
	if len(t.Covers) > 0 {
		payer, member = t.Covers[0].Payer.Name, t.Covers[0].Member
	}
	lines, charge := []world.M{}, int64(0)
	if t.Transported() {
		for i, l := range t.Billed() {
			charge += l.Charge
			lines = append(lines, world.M{"record_id": fmt.Sprintf("line-%d", i+1), "hcpcs": l.Code, "text": "Ambulance", "modifiers": l.Mods, "units": fmt.Sprintf("%d.%d", l.Tenths/10, l.Tenths%10), "charge_cents": l.Charge})
		}
	}
	claim := f.claimID
	if claim == "" {
		claim = "NOCLAIM-" + t.TripID
	}
	pays, balance := []world.M{}, charge
	history := []world.M{}
	if f.firstSent != "" {
		history = append(history, world.M{"record_id": "event-1", "at": f.firstSent + "T08:00:00-06:00", "user_id": "autopilot", "kind": "sent", "did": "Sent the claim", "reason": "Every check passed.", "proof": []world.M{{"record_id": "claim", "label": "Claim", "quote": ""}}})
	}
	for i, c := range t.Covers {
		state, denial := o.h.Standing(t, c.Payer.PayerID)
		got := o.h.Got[t.TripID+"|"+c.Payer.PayerID]
		if got != 0 {
			pays = append(pays, world.M{"record_id": fmt.Sprintf("pay-%d", i+1), "on": o.day, "kind": "payment", "from": c.Payer.Name, "amount_cents": got, "code": "", "text": c.Payer.Name + " paid " + dollars(got) + "."})
			balance -= got
		} else if state == "denied" {
			code, _, _ := strings.Cut(denial, " ")
			pays = append(pays, world.M{"record_id": fmt.Sprintf("pay-%d", i+1), "on": o.day, "kind": "denial", "from": c.Payer.Name, "amount_cents": 0, "code": "CO-" + code, "text": "The payer denied it."})
		}
	}
	items, status, text := []world.M{}, "closed", "Closed"
	if f.state != "closed" {
		status, text = "with_payer", "With the payer"
	}
	for i, why := range sortedKeys(o.touched[t.TripID]) {
		queue := "coding"
		for _, q := range queueOf {
			if strings.Contains(why, q.word) {
				queue = q.queue
				break
			}
		}
		status, text = "needs_person", "Needs a person"
		says := strings.ToUpper(why[:1]) + strings.ReplaceAll(why[1:], "_", " ")
		items = append(items, world.M{"item_id": fmt.Sprintf("%s-%d", t.TripID, i+1), "queue": queue, "kind": why, "title": says, "why": says + ".", "amount_cents": charge, "since": t.ChartDone, "due": world.AddDays(t.Date, 95), "due_why": "The filing deadline.",
			"rule": world.M{"text": "", "title": "", "url": ""}, "proof": []world.M{{"record_id": "claim", "label": "Claim", "quote": ""}}, "owner_id": "",
			"answers": []world.M{{"answer_id": "done", "label": "Done", "together": "", "says": "Settled it", "next": "It goes on.", "wait_days": 0, "meets_due": false, "input": nil}}})
	}
	dest, miles := "", ""
	if t.Dest != nil {
		dest, miles = t.Dest.Name, fmt.Sprintf("%d.%d miles with the patient on board.", t.Miles/10, t.Miles%10)
	}
	return world.M{"agency_id": o.id, "trip_id": t.TripID, "claim_id": claim, "patient_name": t.Patient.Last + ", " + t.Patient.First, "birth_date": t.Patient.Birth, "member_id": member, "date_of_service": t.Date, "payer": payer, "service": t.Code,
		"status": status, "status_text": text, "charge_cents": charge, "balance_cents": max(0, balance), "recent": []world.M{}, "items": items, "patient": world.M{"sex": t.Patient.Sex, "address": t.Patient.Street, "phone": ""},
		"chart":    world.M{"unit": t.Unit, "crew": []string{"Sample Crew"}, "from": t.Origin.Name, "to": dest, "sections": []world.M{{"record_id": "chart-story", "title": "Story", "text": "Called for " + t.Problem.Words() + ". " + t.Problem.Why() + "."}, {"record_id": "chart-miles", "title": "Miles", "text": miles}}},
		"claim":    world.M{"record_id": "claim", "sent_on": f.firstSent, "payer_claim_number": "", "diagnoses": []world.M{}, "lines": lines, "checks": []world.M{}, "replies": []world.M{}},
		"payments": pays, "papers": []world.M{}, "history": history}
}

func desk(ctx context.Context, repo, work string, offices []*office) (*deskScore, error) {
	r := &deskScore{Examples: map[string]string{}}
	bin := filepath.Join(work, "workspace")
	if out, err := command(filepath.Join(repo, "workspace"), nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the workspace part does not build: %s", lastLines(out, 3))
	}
	book := filepath.Join(work, "book.jsonl")
	h, err := os.Create(book)
	if err != nil {
		return nil, err
	}
	b := bufio.NewWriterSize(h, 1<<20)
	e := json.NewEncoder(b)
	agencies := []world.M{}
	for _, o := range offices {
		agencies = append(agencies, world.M{"agency_id": o.id, "name": o.a.Name})
	}
	e.Encode(world.M{"as_of": offices[0].day, "made_up": true, "agencies": agencies, "users": []world.M{{"user_id": "sample", "name": "S. Biller"}, {"user_id": "second", "name": "T. Biller"}}})
	type probe struct {
		m world.M
		t *world.Trip
	}
	var probes []probe
	for _, o := range offices {
		for i, f := range o.trips {
			m := o.screen(f)
			if err := e.Encode(m); err != nil {
				return nil, err
			}
			r.Trips++
			for _, x := range m["items"].([]world.M) {
				r.Items++
				r.Cents += x["amount_cents"].(int64)
			}
			if i%(len(o.trips)/40+1) == 0 {
				probes = append(probes, probe{m, f.t})
			}
		}
	}
	if err := b.Flush(); err != nil {
		return nil, err
	}
	h.Close()

	port, err := spare()
	if err != nil {
		return nil, err
	}
	at := fmt.Sprintf("127.0.0.1:%d", port)
	c := exec.Command(bin, "serve", "-addr", at, "-book", book, "-state", filepath.Join(work, "desk-state"))
	log, err := os.Create(filepath.Join(work, "workspace.log"))
	if err != nil {
		return nil, err
	}
	defer log.Close()
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		return nil, err
	}
	gone := make(chan error, 1)
	go func() { gone <- c.Wait() }()
	defer func() { c.Process.Signal(syscall.SIGTERM); <-gone }()
	client := &http.Client{Timeout: 30 * time.Second}
	call := func(method, path string, in, into any) (int, error) {
		var body io.Reader
		if in != nil {
			j, _ := json.Marshal(in)
			body = bytes.NewReader(j)
		}
		q, err := http.NewRequestWithContext(ctx, method, "http://"+at+path, body)
		if err != nil {
			return 0, err
		}
		q.Header.Set("X-User-Id", "sample")
		q.Header.Set("Content-Type", "application/json")
		p, err := client.Do(q)
		if err != nil {
			return 0, err
		}
		defer p.Body.Close()
		raw, err := io.ReadAll(p.Body)
		if err == nil && into != nil && p.StatusCode == 200 {
			err = json.Unmarshal(raw, into)
		}
		return p.StatusCode, err
	}
	for i := 0; ; i++ {
		if code, _ := call("GET", "/healthz", nil, nil); code == 200 {
			break
		}
		select {
		case err := <-gone:
			gone <- err
			return nil, fmt.Errorf("the workspace would not open the book: %s", tailOf(log.Name()))
		case <-time.After(200 * time.Millisecond):
		}
		if i > 900 {
			return nil, fmt.Errorf("the workspace did not start in three minutes")
		}
	}

	var trips struct {
		Total int
		Rows  []struct {
			TripID string `json:"trip_id"`
		}
	}
	if _, err := call("GET", "/api/trips?limit=1", nil, &trips); err != nil {
		return nil, err
	}
	r.Shown = trips.Total
	type inbox struct {
		Total struct {
			Items int
			Cents int64 `json:"amount_cents"`
		}
		Rows []struct {
			ItemID string `json:"item_id"`
			State  struct {
				Version int
				State   string
			}
		}
	}
	var in inbox
	if _, err := call("GET", "/api/inbox?limit=60", nil, &in); err != nil {
		return nil, err
	}
	r.ItemsShown, r.CentsShown = in.Total.Items, in.Total.Cents
	for _, p := range probes {
		for _, q := range []string{p.t.TripID, p.m["claim_id"].(string)} {
			trips.Rows = nil
			r.Searches++
			if _, err := call("GET", "/api/trips?limit=5&q="+url.QueryEscape(q), nil, &trips); err != nil {
				return nil, err
			}
			hit := len(trips.Rows) > 0 && trips.Rows[0].TripID == p.t.TripID
			for _, x := range trips.Rows[:min(3, len(trips.Rows))] { // one claim can hold the rides of a whole day
				hit = hit || q != p.t.TripID && x.TripID == p.t.TripID
			}
			if hit {
				r.Found++
			} else if r.Examples["not found"] == "" {
				r.Examples["not found"] = q
			}
		}
	}

	// Answer, answer again, answer with an old version, and take it back.
	try := func(what string, ok bool, id string) {
		r.Changes++
		if ok {
			r.ChangesOK++
		} else if r.Examples[what] == "" {
			r.Examples[what] = id
		}
	}
	open := in.Total.Items
	time.Sleep(300 * time.Millisecond)
	for i, x := range in.Rows {
		change := world.M{"request_id": fmt.Sprintf("world-%d", i), "kind": "answer", "answer_id": "done", "items": []world.M{{"item_id": x.ItemID, "version": x.State.Version}}}
		var got struct {
			ChangeID string `json:"change_id"`
			Changed  []any
			Skipped  []any
		}
		code, err := call("POST", "/api/changes", change, &got)
		if err != nil {
			return nil, err
		}
		try("an answer was not taken", code == 200 && len(got.Changed) == 1, x.ItemID)
		id := got.ChangeID
		call("POST", "/api/changes", change, &got)
		try("the same request twice made two changes", got.ChangeID == id, x.ItemID)
		change["request_id"] = fmt.Sprintf("late-%d", i)
		got.Changed = nil
		code, _ = call("POST", "/api/changes", change, &got)
		try("an answer from an old screen was taken", code == 409 || len(got.Changed) == 0, x.ItemID)
		if i%2 == 0 {
			code, _ = call("POST", "/api/undo", world.M{"request_id": fmt.Sprintf("undo-%d", i), "change_id": id}, nil)
			try("an undo failed", code == 200, x.ItemID)
		} else {
			open--
		}
	}
	if _, err := call("GET", "/api/inbox?limit=0", nil, &in); err != nil {
		return nil, err
	}
	try(fmt.Sprintf("the inbox says %d items and should say %d", in.Total.Items, open), in.Total.Items == open, "the whole inbox")

	for _, p := range probes {
		var charge = p.m["charge_cents"].(int64)
		asks := map[string]string{"How much did we charge?": dollars(charge)}
		for _, x := range p.m["payments"].([]world.M) {
			if x["kind"] == "denial" {
				asks["Why was this denied?"] = x["code"].(string)
			}
		}
		if s := p.m["claim"].(world.M)["sent_on"].(string); s != "" {
			d, _ := time.Parse(time.DateOnly, s)
			asks["When was the claim sent?"] = d.Format("Jan 2, 2006")
		}
		for _, q := range sortedKeys(asks) {
			if charge == 0 {
				continue
			}
			var got struct {
				Answered bool
				Lines    []struct{ Text string }
			}
			r.Questions++
			if _, err := call("POST", "/api/ask", world.M{"question": q, "agency_id": p.t.Agency.AgencyID, "trip_id": p.t.TripID}, &got); err != nil {
				return nil, err
			}
			all := ""
			for _, l := range got.Lines {
				all += l.Text + " "
			}
			switch {
			case !got.Answered:
				r.Refused++
				if r.Examples["could not answer: "+q] == "" {
					r.Examples["could not answer: "+q] = p.t.TripID
				}
			case strings.Contains(all, asks[q]):
				r.Right++
			default:
				r.Wrong++
				if r.Examples["wrong answer: "+q] == "" {
					r.Examples["wrong answer: "+q] = p.t.TripID + " wanted " + asks[q] + ", got " + all
				}
			}
		}
	}
	return r, nil
}
