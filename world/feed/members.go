package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"loadedmile/world"
)

// memberScore is how the coverage part found out who covered patients, asking
// this world's payers in real 270 and 271 files.
type memberScore struct {
	Checks      int               `json:"patients_checked"`
	Questions   int               `json:"questions_sent_to_payers"`
	Right       int               `json:"right_in_the_end"`
	Alone       int               `json:"right_without_a_person"`
	Nobody      int               `json:"said_nobody_when_a_payer_it_could_ask_covers"`
	Missed      int               `json:"missed_one_of_several_payers"`
	Extra       int               `json:"named_a_payer_that_does_not_cover"`
	WrongNumber int               `json:"gave_a_wrong_member_number"`
	Unfinished  int               `json:"never_finished"`
	Hidden      int               `json:"patients_covered_only_in_ways_no_payer_can_show"`
	Person      int               `json:"patients_who_needed_a_person"`
	Needless    int               `json:"of_those_the_card_was_right"`
	Why         []Count           `json:"why_a_person_was_needed"`
	Cards       int               `json:"cards_copied_wrong"`
	Repaired    int               `json:"wrong_cards_put_right_without_a_person"`
	Protected   int               `json:"patients_who_may_not_be_billed"`
	Unprotected int               `json:"of_those_not_marked"`
	Children    int               `json:"children_on_a_parents_plan"`
	NoHolder    int               `json:"of_those_without_the_policy_holder"`
	Faults      map[string]int    `json:"answers_that_went_wrong_on_the_way"`
	World       map[string]int    `json:"what_the_payers_did"`
	Examples    map[string]string `json:"examples"`
}

// payerLine is the payers' end of the connection.
type payerLine struct {
	seed   uint64
	desk   *world.Desk
	rides  *world.Approvals // set when payers are asked to approve rides
	mu     sync.Mutex
	asked  map[string]int
	faults map[string]int
	broken error
}

func (l *payerLine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		http.Error(w, "not a form", 400)
		return
	}
	if r.FormValue("UserName") != "loadedmile" || r.FormValue("Password") != "made-up-password" {
		http.Error(w, "no", 401)
		return
	}
	q := r.FormValue("Payload")
	l.mu.Lock()
	defer l.mu.Unlock()
	kind, answer := "X12_271_Response_005010X279A1", l.desk.Answer
	if t := r.FormValue("PayloadType"); strings.HasPrefix(t, "X12_278") && l.rides != nil {
		kind, answer = strings.Replace(t, "Request", "Response", 1), l.rides.Answer
	}
	raw, err := answer(q)
	if err != nil {
		l.broken = err
		http.Error(w, err.Error(), 400)
		return
	}
	// What goes wrong depends on who is asked about and how often, never on the clock.
	who := ""
	for _, s := range strings.Split(q, q[105:106]) {
		if p := strings.Split(s, q[3:4]); p[0] == "NM1" || p[0] == "DMG" || p[0] == "DTP" {
			who += s
		}
	}
	l.asked[who]++
	switch x := world.Roll(l.seed, "payer line", who, fmt.Sprint(l.asked[who])).N(1000); {
	case x < 12:
		l.faults["no answer"]++
		http.Error(w, "busy", 503)
		return
	case x < 22:
		l.faults["cut off"]++
		raw = raw[:len(raw)*2/3]
	case x < 30:
		l.faults["someone else's answer"]++
		raw = strings.Replace(raw, "TRN"+q[3:4]+"2"+q[3:4]+"LM", "TRN"+q[3:4]+"2"+q[3:4]+"XX", 1)
	}
	m := multipart.NewWriter(w)
	w.Header().Set("Content-Type", m.FormDataContentType())
	for _, x := range [][2]string{{"PayloadType", kind}, {"ProcessingMode", "RealTime"}, {"PayloadID", r.FormValue("PayloadID")}, {"SenderID", r.FormValue("ReceiverID")}, {"ReceiverID", r.FormValue("SenderID")},
		{"CORERuleVersion", "2.2.0"}, {"ErrorCode", "Success"}, {"ErrorMessage", ""}, {"Payload", raw}} {
		m.WriteField(x[0], x[1])
	}
	m.Close()
}

// memberSetup is the coverage part's setup for this world.
func memberSetup(w *world.World, url string) world.M {
	agencies, payers := []world.M{}, []world.M{}
	for _, a := range w.Agencies {
		agencies = append(agencies, world.M{"agency_id": a.AgencyID, "name": a.Name, "npi": a.NPI})
	}
	full, byName := []string{"member_id", "last_name", "first_name", "birth_date"}, []string{"last_name", "first_name", "birth_date"}
	for _, p := range w.Payers {
		x := world.M{"payer_id": p.PayerID, "name": p.Name, "kind": p.OutKind(), "office_ally_payer_id": p.ClearingID, "eligibility_payer_id": p.ClearingID, "receiver_id": "WORLDPAYERS", "ask": "when_named", "searches": [][]string{full, byName}, "past_days": 40000, "future_days": 40000}
		switch p.Kind {
		case "medicare": // it never searches by name
			x["ask"], x["searches"], x["service_types"] = "from_65", [][]string{full, {"member_id", "last_name", "birth_date"}, {"member_id", "last_name", "first_name"}}, []string{"30", "45", "AG"}
			x["separators"] = world.M{"element": "*", "component": "|", "segment": "~", "repeat": "^"}
		case "texas_medicaid":
			x["ask"], x["separators"] = "always", world.M{"element": "*", "component": ":", "segment": "~", "repeat": "|"}
		case "medicare_advantage":
			x["contract_numbers"] = []string{p.ContractNumber()}
		case "auto_no_fault", "workers_comp":
			continue // they answer no such questions
		}
		payers = append(payers, x)
	}
	for i, x := range payers { // plans that approve rides; the last one takes no questions about a request
		if k := x["kind"]; k == "commercial" || k == "medicare_advantage" {
			auth := world.M{"auth_payer_id": x["eligibility_payer_id"], "receiver_id": "WORLDPAYERS", "date_code": []string{"AAH", "472"}[i%2]}
			if x["payer_id"] != "CAPROCK" {
				auth["inquiry"] = []string{"28", "51"}[i%2]
			}
			x["authorization_requests"] = auth
		}
	}
	return world.M{"test": true, "sender_id": "LOADEDMILE", "sender_name": "Loaded Mile Billing", "agencies": agencies, "payers": payers,
		"connector": world.M{"url": url, "username": "loadedmile", "password_env": "WORLD_PAYERS_PASSWORD", "timeout_seconds": 20, "allow_live": false}}
}

// startCoverage runs the coverage part's own program against this world's payers.
func startCoverage(ctx context.Context, repo, work string, w *world.World) (at string, line *payerLine, stop func(), err error) {
	dir := filepath.Join(work, "coverage")
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		return "", nil, nil, err
	}
	bin := filepath.Join(dir, "coverage")
	if out, err := command(filepath.Join(repo, "coverage"), nil, "go", "build", "-o", bin, "./cmd/coverage"); err != nil {
		return "", nil, nil, fmt.Errorf("the coverage part does not build: %s", lastLines(out, 3))
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, err
	}
	line = &payerLine{seed: w.Seed, desk: w.Members(), asked: map[string]int{}, faults: map[string]int{}}
	web := &http.Server{Handler: line}
	go web.Serve(l)
	port, err := spareRun(1)
	if err != nil {
		web.Close()
		return "", nil, nil, err
	}
	set, addr := filepath.Join(dir, "setup.json"), fmt.Sprintf("127.0.0.1:%d", port)
	if err := put(set, memberSetup(w, "http://"+l.Addr().String()+"/")); err != nil {
		web.Close()
		return "", nil, nil, err
	}
	end, err := launch(ctx, "coverage", dir, addr, []string{"WORLD_PAYERS_PASSWORD=made-up-password"}, bin, "serve", "-setup", set, "-data", filepath.Join(dir, "data"), "-addr", addr)
	if err != nil {
		web.Close()
		return "", nil, nil, err
	}
	return "http://" + addr, line, func() { end(false); web.Close() }, nil
}

// launch starts a part's own program and waits until it answers. end(true) pulls the plug.
func launch(ctx context.Context, part, dir, addr string, env []string, bin string, args ...string) (end func(now bool), err error) {
	c := exec.Command(bin, args...)
	var said bytes.Buffer
	c.Dir, c.Env, c.Stderr = dir, append(os.Environ(), env...), &said
	if err := c.Start(); err != nil {
		return nil, err
	}
	gone := make(chan struct{})
	go func() { c.Wait(); close(gone) }()
	end = func(now bool) {
		if now {
			c.Process.Kill()
			<-gone
			return
		}
		c.Process.Signal(syscall.SIGTERM)
		select {
		case <-gone:
		case <-time.After(15 * time.Second):
			c.Process.Kill()
			<-gone
		}
	}
	for limit := time.Now().Add(20 * time.Second); time.Now().Before(limit); time.Sleep(30 * time.Millisecond) {
		if p, err := http.Get("http://" + addr + "/healthz"); err == nil {
			p.Body.Close()
			if p.StatusCode == 200 {
				return end, nil
			}
		}
		select {
		case <-gone:
			return nil, fmt.Errorf("the %s part stopped: %s", part, lastLines(said.String(), 3))
		case <-ctx.Done():
			end(false)
			return nil, ctx.Err()
		default:
		}
	}
	end(true)
	return nil, fmt.Errorf("the %s part did not start: %s", part, lastLines(said.String(), 3))
}

// fromJob says whether a plan comes from a job, so that Medicare knows about it.
func fromJob(t *world.Trip, p *world.Payer) bool {
	for _, c := range t.Patient.Covers {
		if c.Payer == p {
			return c.Job
		}
	}
	return false
}

type memberResult struct {
	Complete bool `json:"complete"`
	Covers   []struct {
		PayerID  string `json:"payer_id"`
		MemberID string `json:"member_id"`
		QMB      bool   `json:"qmb"`
		QMBOnly  *bool  `json:"qmb_only"`
		Insured  *struct {
			LastName  string `json:"last_name"`
			FirstName string `json:"first_name"`
			BirthDate string `json:"birth_date"`
		} `json:"insured"`
	} `json:"covers"`
	Problems []struct {
		ProblemID string `json:"problem_id"`
		Code      string `json:"code"`
		PayerID   string `json:"payer_id"`
		Why       string `json:"why"`
		TryAgain  bool   `json:"try_again"`
	} `json:"problems"`
}

func postJSON(at string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	p, err := http.Post(at, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer p.Body.Close()
	raw, err := io.ReadAll(p.Body)
	if err != nil {
		return err
	}
	if p.StatusCode != 200 {
		return fmt.Errorf("%s answered %d: %.300s", at, p.StatusCode, raw)
	}
	return json.Unmarshal(raw, out)
}

// members asks about one patient after another, one trip each.
func members(ctx context.Context, repo, work string, w *world.World, most int) (*memberScore, error) {
	at, line, stop, err := startCoverage(ctx, repo, work, w)
	if err != nil {
		return nil, err
	}
	defer stop()
	r := &memberScore{Faults: line.faults, World: line.desk.Log, Examples: map[string]string{}}
	why, first := map[string]int{}, map[string]string{}
	example := func(what string, t *world.Trip, words string) {
		if r.Examples[what] == "" {
			r.Examples[what] = t.TripID + ": " + words
		}
	}
	seen := map[*world.Patient]bool{}
	step := max(1, len(w.Trips)/(most*3))
	for i := 0; i < len(w.Trips) && r.Checks < most; i += step {
		t := w.Trips[i]
		if seen[t.Patient] || ctx.Err() != nil {
			continue
		}
		seen[t.Patient] = true
		r.Checks++
		line.desk.Today = t.Date
		truth := map[string]string{}
		hidden := len(t.Shown()) > 0
		for _, h := range line.desk.Policies(t) {
			if h.Findable {
				truth[h.Payer.PayerID], hidden = h.Member, false
			}
		}
		card := w.CardFor(t)
		wrong := t.Has("member_id_typo") || t.Has("two_details_wrong") || t.Has("unchecked_typo") || card.Last != t.Patient.Last || card.Birth != t.Patient.Birth
		all := map[string]string{}
		for _, h := range line.desk.Policies(t) {
			if h.Findable {
				all[h.Payer.PayerID] = h.Member
			}
		}
		// Without the right card nothing leads to a private plan, and for someone
		// under 65 nothing but a card leads to Medicare.
		young, known := world.DaysBetween(t.Patient.Birth, t.Date) < 65*365, ""
		if !t.Has("old_coverage") && !t.Has("coverage_unknown") && len(t.Patient.Covers) > 0 {
			known = t.Patient.Covers[0].Payer.Kind
		}
		for _, h := range line.desk.Policies(t) {
			switch k := h.Payer.Kind; {
			case k == known:
			case k == "commercial" && (young || !fromJob(t, h.Payer)), k == "medicare" && young, k == "medicare_advantage" && young:
				delete(truth, h.Payer.PayerID)
			}
		}
		hidden = hidden || len(all) > 0 && len(truth) == 0
		if hidden {
			r.Hidden++
		}
		if wrong {
			r.Cards++
		}
		more := []world.M{} // the other cards, once a person has asked for them
		ask := func(c world.Card) (*memberResult, error) {
			var out memberResult
			for try := 0; ; try++ {
				out = memberResult{}
				if err := postJSON(at+"/v1/checks", world.M{"agency_id": t.Agency.AgencyID, "trip_id": t.TripID, "last_name": c.Last, "first_name": c.First, "birth_date": c.Birth, "sex": c.Sex, "service_date": t.Date, "payer_name": c.PayerName, "member_id": c.Member, "other_cards": more}, &out); err != nil {
					return nil, err
				}
				again := false
				for _, p := range out.Problems {
					again = again || p.TryAgain
				}
				if !again || try == 4 {
					return &out, nil
				}
			}
		}
		got, err := ask(card)
		if err != nil {
			return nil, err
		}
		alone := got.Complete
		if !alone {
			r.Person++
			if !wrong {
				r.Needless++
			}
			for _, p := range got.Problems {
				k := p.Code
				if p.PayerID != "" {
					k += ", " + p.PayerID
				}
				if wrong {
					k += ", and the card was copied wrong"
				}
				why[k]++
				if first[k] == "" {
					first[k] = t.TripID
				}
			}
			right := w.TrueCard(t) // a person looks at the card again, or asks for it, and for every other card
			for _, id := range sortedKeys(all) {
				if p := w.Payer(id); p.Name != right.PayerName {
					more = append(more, world.M{"payer_name": p.Name, "member_id": all[id]})
				}
			}
			if wrong || t.Has("coverage_unknown") || t.Has("old_coverage") {
				if got, err = ask(right); err != nil {
					return nil, err
				}
			}
			for _, p := range got.Problems { // and settles the rest by phone
				var ok struct{ Saved bool }
				if !p.TryAgain {
					if err := postJSON(at+"/v1/rulings", world.M{"agency_id": t.Agency.AgencyID, "problem_id": p.ProblemID, "person": "Bea Biller", "date": time.Now().Format(time.DateOnly), "reason": "Asked the patient's family"}, &ok); err != nil {
						return nil, err
					}
				}
			}
			truth = all
			if len(got.Problems) > 0 {
				if number := all["MEDICARE"]; number != "" && right.PayerName != "Medicare" { // asked for the other card too
					right.PayerName, right.Member = "Medicare", number
				}
				if got, err = ask(right); err != nil {
					return nil, err
				}
			}
		}
		if !got.Complete {
			r.Unfinished++
			example("never finished", t, got.Problems[0].Why)
			continue
		}
		have, bad := map[string]bool{}, false
		qmb := false
		for _, c := range got.Covers {
			have[c.PayerID] = true
			qmb = qmb || c.QMB || c.QMBOnly != nil
			if want, ok := truth[c.PayerID]; !ok {
				bad = true
				r.Extra++
				example("named a payer that does not cover", t, c.PayerID)
			} else if !strings.EqualFold(want, c.MemberID) {
				bad = true
				r.WrongNumber++
				example("wrong member number", t, c.PayerID)
			}
			if t.Patient.Guardian != "" && c.PayerID != "TXMEDICAID" && c.PayerID != "BAYSTAR" {
				r.Children++
				if c.Insured == nil || !strings.EqualFold(c.Insured.FirstName, t.Patient.Guardian) || c.Insured.BirthDate != t.Patient.GuardianBirth {
					r.NoHolder++
					example("no policy holder", t, c.PayerID)
				}
			}
		}
		lost := []string{}
		for id := range truth {
			if !have[id] {
				lost = append(lost, id)
			}
		}
		sort.Strings(lost)
		switch {
		case len(lost) > 0 && len(got.Covers) == 0:
			r.Nobody++
			example("said nobody", t, strings.Join(lost, ", "))
			bad = true
		case len(lost) > 0:
			r.Missed++
			example("missed a payer", t, strings.Join(lost, ", "))
			bad = true
		}
		if t.Patient.QMB {
			r.Protected++
			if !qmb {
				r.Unprotected++
				example("not marked as protected", t, "a Qualified Medicare Beneficiary")
			}
		}
		if !bad {
			r.Right++
			if alone {
				r.Alone++
				if wrong {
					r.Repaired++
				}
			}
		}
	}
	line.mu.Lock()
	defer line.mu.Unlock()
	if line.broken != nil {
		return nil, fmt.Errorf("a question the payers cannot read: %w", line.broken)
	}
	r.Questions = line.desk.Log["questions"]
	r.Why = counts(why, first)
	return r, nil
}
