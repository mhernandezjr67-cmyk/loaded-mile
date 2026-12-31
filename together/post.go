package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/app/parts"
	"loadedmile/app/world"
	"loadedmile/claims/engine"
	gp "loadedmile/gateway/pretend"
)

// front stands where app expects the outside. It hands everything to the real
// gateway, and only remembers what each letter said, so that the payer can read
// it once the mail or fax service has really delivered it.
type front struct {
	to       *httputil.ReverseProxy
	world    string
	coverage string
	gateway  string
	w        *world.World
	rides    map[string]*ride
	schedule *scheduler

	mu      sync.Mutex
	letters map[string]parts.Letter
	arrived map[string]bool
	Helps   map[string]int `json:"facts_no_part_supplies_yet"`
	Refused map[string]int `json:"coverage_not_settled"`
	Rides   map[string]int `json:"rides_plans_were_asked_to_approve"`
	helping map[string]bool
}

type problem struct {
	ID    string `json:"problem_id"`
	Code  string `json:"code"`
	Payer string `json:"payer_id"`
	Why   string `json:"why"`
}

func newFront(gateway, coverage string, w *world.World, helping map[string]bool) (*front, error) {
	u, err := url.Parse(gateway)
	if err != nil {
		return nil, err
	}
	f := &front{to: httputil.NewSingleHostReverseProxy(u), world: w.Connections().Outside, letters: map[string]parts.Letter{}, arrived: map[string]bool{}, coverage: coverage, gateway: gateway, w: w, rides: map[string]*ride{}, Rides: map[string]int{}, Helps: map[string]int{}, Refused: map[string]int{}, helping: helping}
	f.to.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(502) }
	return f, nil
}

func (f *front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "cut off", 400)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if r.URL.Path == "/letters" && r.Method == "POST" {
		var l parts.Letter
		if json.Unmarshal(raw, &l) == nil {
			f.mu.Lock()
			f.letters[l.LetterID] = l
			f.mu.Unlock()
		}
	}
	if r.URL.Path != "/eligibility" {
		f.to.ServeHTTP(w, r)
		return
	}
	f.eligibility(w, r, raw)
}

type held struct {
	h    http.Header
	code int
	body bytes.Buffer
}

func (h *held) Header() http.Header         { return h.h }
func (h *held) WriteHeader(c int)           { h.code = c }
func (h *held) Write(b []byte) (int, error) { return h.body.Write(b) }

// eligibility adds the facts that no part can find out yet. Each kind has a
// name, is counted, and can be switched off to see what happens without it.
func (f *front) eligibility(w http.ResponseWriter, r *http.Request, raw []byte) {
	var q parts.CoverageQuestion
	more := map[string]any{} // everything app said, also what this program does not know yet
	if json.Unmarshal(raw, &q) == nil && q.TripID != "" && json.Unmarshal(raw, &more) == nil {
		f.mu.Lock()
		if t := f.trip(q.TripID); t != nil && f.helping["ask_for_a_card"] && q.PayerName == "" && q.MemberID == "" && len(t.Covers) > 0 && !public(t.Covers[0].OA) && t.CardWay == "" {
			if p := f.payer(t.Agency, t.Covers[0].OA); p != nil { // the crew wrote down no card, and nothing in the program makes anybody ask
				q.PayerName, q.MemberID = p.Name, t.Covers[0].Number
				more["payer_name"], more["member_id"] = q.PayerName, q.MemberID
				f.Helps["ask_for_a_card"]++
			}
		}
		if t := f.trip(q.TripID); t != nil && f.helping["second_card"] {
			for _, c := range t.Covers {
				if p := f.payer(t.Agency, c.OA); p != nil && p.Kind == engine.MedicareSupp {
					if !slices.ContainsFunc(q.OtherCards, func(x parts.Card) bool { return x.MemberID == c.Number }) {
						q.OtherCards = append(q.OtherCards, parts.Card{PayerName: p.Name, MemberID: c.Number})
						cards, _ := more["other_cards"].([]any)
						more["other_cards"] = append(cards, map[string]string{"payer_name": p.Name, "member_id": c.Number})
						f.Helps["second_card"]++
					}
				}
			}
		}
		f.mu.Unlock()
		raw, _ = json.Marshal(more)
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
	}
	got := &held{h: http.Header{}, code: 200}
	f.to.ServeHTTP(got, r)
	body := got.body.Bytes()
	if got.code != 200 {
		var no struct {
			Code   string `json:"code"`
			Result struct {
				Problems []problem `json:"problems"`
			} `json:"result"`
		}
		json.Unmarshal(body, &no) //nolint:errcheck // an unreadable refusal is counted as one
		f.mu.Lock()
		for _, p := range no.Result.Problems {
			f.Refused[fmt.Sprintf("%d %s %s %s", got.code, no.Code, p.Payer, p.Code)]++
		}
		if len(no.Result.Problems) == 0 {
			f.Refused[fmt.Sprintf("%d %s", got.code, no.Code)]++
		}
		f.mu.Unlock()
	} else if len(f.helping) > 0 {
		var c, truth parts.Coverage
		whole := q // the real part finds people by name too, where the made-up one wants the number
		if t := f.trip(q.TripID); t != nil && len(t.Covers) > 0 {
			whole.MemberID = t.Covers[0].Number
		}
		if json.Unmarshal(body, &c) == nil && post(f.world+"/eligibility", whole, &truth) == nil {
			asked := false
			for _, t := range truth.Covers {
				for _, x := range c.Covers {
					if x.OfficeAllyID == t.OfficeAllyID && !public(t.OfficeAllyID) && t.Authorization != nil && x.Authorization == nil && f.trip(q.TripID) != nil {
						if err := f.approval(q, t); err != nil {
							http.Error(w, err.Error(), 503)
							return
						}
						asked = true
					}
				}
			}
			if asked { // the plan may have answered at once
				var again parts.Coverage
				if err := post(f.gateway+"/eligibility", more, &again); err != nil {
					http.Error(w, err.Error(), 503)
					return
				}
				c = again
			}
			f.help(&c, &truth)
			body, _ = json.Marshal(c)
			got.h.Del("Content-Length")
		}
	}
	for k, v := range got.h {
		w.Header()[k] = v
	}
	w.WriteHeader(got.code)
	w.Write(body) //nolint:errcheck // the caller asks again
}

func (f *front) help(c, truth *parts.Coverage) {
	count := func(k string) { f.mu.Lock(); f.Helps[k]++; f.mu.Unlock() }
	for _, t := range truth.Covers {
		at := -1
		for i := range c.Covers {
			if c.Covers[i].OfficeAllyID == t.OfficeAllyID {
				at = i
			}
		}
		if at < 0 {
			continue
		}
		x := &c.Covers[at]
		if f.helping["authorization"] && public(t.OfficeAllyID) && t.Authorization != nil && x.Authorization == nil {
			x.Authorization = t.Authorization
			count("authorization")
		}
	}
}

// public says that Medicare, Texas Medicaid or a health plan that runs it pays. There the kidney center or the
// hospital asks for the approval, on the program's own form, and tells us the number.
func public(oa string) bool { return oa == "T0001" || oa == "T0002" || oa == "T0007" }

func post(at string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", at, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mailroom", "1") // the mailroom wants to know that no other website sent this
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("%d: %s", resp.StatusCode, b)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// carrier is the mail and fax service. A few fax lines are busy, a few numbers
// are wrong and a few letters come back.
type carrier struct {
	*gp.Carrier
	r     *rand.Rand
	mu    sync.Mutex
	plans int
}

func newCarrier(seed uint64, now func() time.Time) *carrier {
	return &carrier{Carrier: gp.NewCarrier(seed, now), r: rand.New(rand.NewPCG(seed, 77))}
}

func (c *carrier) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "cut off", 400)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var in struct{ Key, To string }
		json.Unmarshal(raw, &in) //nolint:errcheck // the carrier refuses it itself
		letter, rest, _ := strings.Cut(in.Key, "/")
		if strings.HasPrefix(rest, "1/") && strings.HasSuffix(rest, "/1") { // the first try of a letter decides its fate
			to, _, _ := strings.Cut(in.To, "\n")
			c.mu.Lock()
			x := c.r.IntN(100)
			c.mu.Unlock()
			mail := strings.Contains(rest, "/mail/")
			switch {
			case mail && x < 2:
				c.Plan(letter+"|"+to, "returned", "delivered")
			case !mail && x < 6:
				c.Plan(letter+"|"+to, "busy", "no_answer", "delivered")
			case !mail && x < 8:
				c.Plan(letter+"|"+to, "wrong_number")
			case !mail && x < 10:
				c.Plan(letter+"|"+to, "partial", "delivered")
			}
		}
	}
	c.Carrier.ServeHTTP(w, r)
}

// handOver lets the payers and hospitals read what really arrived, once.
func (f *front) handOver(gateway string, agencies []string) (n int, err error) {
	for _, a := range agencies {
		var got struct {
			Letters []struct {
				ID     string `json:"letter_id"`
				Status string `json:"status"`
			} `json:"letters"`
		}
		if err := get(gateway+"/letters?status=delivered&agency_id="+url.QueryEscape(a), &got); err != nil {
			return n, err
		}
		for _, x := range got.Letters {
			f.mu.Lock()
			l, ok := f.letters[x.ID]
			done := f.arrived[x.ID]
			f.mu.Unlock()
			if done {
				continue
			}
			if !ok {
				return n, fmt.Errorf("letter %s arrived, and app never wrote it", x.ID)
			}
			if err := post(f.world+"/letters", l, nil); err != nil {
				return n, fmt.Errorf("letter %s: %w", x.ID, err)
			}
			f.mu.Lock()
			f.arrived[x.ID] = true
			f.mu.Unlock()
			n++
		}
	}
	return n, nil
}

func get(at string, out any) error {
	resp, err := http.Get(at)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("%s: %d: %s", at, resp.StatusCode, b)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func say(what string, err error) {
	if err != nil {
		slog.Error(what, "error", err)
	}
}
