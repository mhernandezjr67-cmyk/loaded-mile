package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"loadedmile/world"
)

// paperScore is how a clerk typed the notices of payers that pay by check into
// the paperpay part, while the joined program was running.
type paperScore struct {
	Notices int     `json:"notices_that_came_by_mail"`
	Trips   int     `json:"trips_on_them"`
	Cents   int64   `json:"money_on_them_cents"`
	Files   int     `json:"payment_files_made_of_them"`
	Again   int     `json:"answers_to_a_claim_that_was_answered_before"`
	Back    int     `json:"answers_taken_back"`
	Failed  []Count `json:"notices_it_would_not_take"`
}

// checkClerk types notices. When paperpay will not take one, the file itself goes in,
// so that only paperpay's score suffers.
type checkClerk struct {
	j   *joined
	at  string
	end func(bool)
	web *http.Client
	no  moveList
}

func (j *joined) hireClerk(ctx context.Context, repo, dir, dsn, setup string) (*checkClerk, error) {
	work := filepath.Join(dir, "paperpay")
	if err := os.MkdirAll(filepath.Join(work, "data"), 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(work, "paperpay")
	if out, err := command(filepath.Join(repo, "paperpay"), nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the paperpay part does not build: %s", lastLines(out, 3))
	}
	port, err := spareRun(1)
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	end, err := launch(ctx, "paperpay", work, addr, []string{"APP_DATABASE_URL=" + dsn + "?sslmode=disable", "APP_SETUP=" + setup, "DATA_DIR=" + filepath.Join(work, "data")}, bin, "serve", "-addr", addr)
	if err != nil {
		return nil, err
	}
	return &checkClerk{j: j, at: "http://" + addr, end: end, web: &http.Client{Timeout: time.Minute}, no: newList()}, nil
}

// onPaper says whether a payer sends checks and paper. Car insurers and
// employers' insurers do.
func onPaper(w *world.World, p *world.PaperNotice) *world.Payer {
	for _, x := range w.Payers {
		if x.RemitID == p.RemitID && (x.Kind == "auto_no_fault" || x.Kind == "workers_comp") {
			return x
		}
	}
	return nil
}

type said struct {
	status int
	words  string
}

func (s *said) Error() string { return s.words }

func (c *checkClerk) call(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = strings.NewReader(string(b))
	}
	q, err := http.NewRequest(method, c.at+path, body)
	if err != nil {
		return err
	}
	q.Header.Set("Content-Type", "application/json")
	p, err := c.web.Do(q)
	if err != nil {
		return err
	}
	defer p.Body.Close()
	raw, err := io.ReadAll(p.Body)
	if err != nil {
		return err
	}
	if p.StatusCode/100 != 2 {
		var x struct {
			Message  string   `json:"message"`
			Problems []string `json:"problems"`
		}
		json.Unmarshal(raw, &x)
		return &said{p.StatusCode, strings.TrimSpace(x.Message + " " + strings.Join(x.Problems, " "))}
	}
	if raw2, ok := out.(*[]byte); ok {
		*raw2 = raw
		return nil
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

var plainWords = map[string]string{"CO-45": "contract", "PR-1": "deductible", "PR-2": "coinsurance", "PR-3": "copay", "OA-23": "other_insurance", "CO-96": "not_covered", "CO-197": "no_approval", "CO-50": "not_needed", "CO-29": "too_late", "CO-27": "no_cover_that_day", "CO-109": "not_theirs", "CO-18": "twice", "CO-16": "facts_missing"}

// notice types one paper and gives back the payment file made of it.
func (c *checkClerk) notice(id string, p *world.Payer, n *world.PaperNotice) ([]byte, error) {
	s, trips := c.j.r.Checks, []world.M{}
	for _, t := range n.Trips {
		lines := []world.M{}
		for _, l := range t.Lines {
			why := []world.M{}
			for _, a := range l.Adjs {
				if k := a.Group + "-" + a.Reason; plainWords[k] != "" {
					why = append(why, world.M{"why": plainWords[k], "amount_cents": a.Cents})
				} else {
					why = append(why, world.M{"why": "code", "code": k, "amount_cents": a.Cents})
				}
			}
			lines = append(lines, world.M{"line_id": l.ID, "paid_cents": l.Paid, "not_paid": why})
		}
		x := world.M{"claim_id": t.ClaimID, "payer_claim_number": t.PayerNo, "lines": lines}
		if t.Back {
			x["taken_back"] = true
			s.Back++
		}
		trips = append(trips, x)
	}
	others := []world.M{}
	for _, o := range n.Others {
		if o.Code != "WO" {
			return nil, &said{0, "the notice speaks of " + o.Code + ", which no field is for"}
		}
		_, claim, _ := strings.Cut(o.Ref, " ")
		kind, cents := "kept_back", o.Cents
		if cents < 0 {
			kind, cents = "given_back", -cents
		}
		others = append(others, world.M{"kind": kind, "claim_id": claim, "amount_cents": cents})
	}
	kind := "check"
	if n.Cents == 0 {
		kind = "no_money"
	}
	head := world.M{"agency_id": id, "payer_id": p.PayerID, "kind": kind, "number": n.Trace, "date": n.Day, "total_cents": n.Cents}
	var got struct {
		Notice   map[string]any `json:"notice"`
		Problems []string       `json:"problems"`
	}
	if err := c.call("POST", "/v1/notices", world.M{"by": "Bea Biller", "notice": head}, &got); err != nil {
		return nil, err
	}
	at := "/v1/notices/" + fmt.Sprint(got.Notice["notice_id"])
	for try := 0; ; try++ {
		full := world.M{}
		for k, v := range head {
			full[k] = v
		}
		full["notice_id"], full["version"], full["trips"], full["others"] = got.Notice["notice_id"], got.Notice["version"], trips, others
		if err := c.call("PUT", at, full, &got); err != nil {
			return nil, err
		}
		err := c.call("POST", at+"/finish", world.M{"by": "Bea Biller", "version": got.Notice["version"]}, &got)
		var no *said
		if errors.As(err, &no) && try == 0 && strings.Contains(no.words, "has answered it before") { // yes, it is one more answer
			for _, x := range trips {
				if strings.Contains(no.words, fmt.Sprint(x["claim_id"])+": this payer has answered it before") {
					x["answered_before"] = true
					s.Again++
				}
			}
			continue
		}
		if err != nil {
			c.call("POST", at+"/cancel", world.M{"by": "Bea Biller", "version": got.Notice["version"]}, nil)
			return nil, err
		}
		break
	}
	var raw []byte
	err := c.call("GET", "/v1/files/"+fmt.Sprint(got.Notice["file_name"]), nil, &raw)
	return raw, err
}

// mail is a check with its notice on the way to the office, instead of a file.
func (c *checkClerk) mail(id string, f world.File) bool {
	n, err := f.OnPaper()
	if err != nil {
		return false
	}
	p := onPaper(c.j.w, n)
	if p == nil {
		return false
	}
	s, j := c.j.r.Checks, c.j
	s.Notices++
	s.Trips += len(n.Trips)
	s.Cents += n.Cents
	day := world.AddDays(max(n.Day, f.Day), world.Roll(j.w.Seed, "notice by mail", f.Name).Between(1, 5))
	j.papers = append(j.papers, jobs{day, func() error {
		body, err := c.notice(id, p, n)
		var no *said
		if errors.As(err, &no) {
			c.no.add(plainReason(no.words), id+" "+f.Name)
			body = []byte(f.Body)
		} else if err != nil {
			return err
		} else {
			s.Files++
		}
		return put(filepath.Join(j.clear, "outbound", f.Name), body)
	}})
	return true
}

func (c *checkClerk) quit() {
	c.end(false)
	c.j.r.Checks.Failed = c.no.list()
}
