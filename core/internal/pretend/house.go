// Package pretend stands in for the outside world in tests and demos: payers,
// a clearinghouse and patient billing. It fails on purpose. It never removes a
// duplicate claim; it keeps every one it gets, so tests can catch them.
//
// What a payer does depends on words in the made-up member number:
//
//	INACTIVE   not covered that day
//	WRONGID    covered, under another member number
//	QMB        Medicare with the Qualified Medicare Beneficiary program
//	NOAUTH     refuses to authorize the trip
//	SLOWAUTH   takes two days to authorize
//	REJECT     the clearinghouse refuses the claim
//	DENY       denied as not medically necessary
//	DENYWIN    denied, then paid after an appeal
//	GONE       denied because coverage had ended
//	SILENT     never answers
//	LATEPAY    answers after 60 days
//	ODD        amounts that do not add up
//	FULL       paid with nothing left for the patient
//	FORWARD    Medicare that passes its answer on to the supplement, which then
//	           pays the patient's share 20 days later
//	FORGETS    says the same, but the supplement never answers
//	TWOCARDS   answers after 20 days; as soon as the claim is in, the patient
//	           tells patient billing about Medicaid as well
//	NOCARD     the same, but the patient takes it back at once
package pretend

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"loadedmile/core/internal/flow"
)

// Faults says how often things go wrong, from 0 to 1.
type Faults struct {
	Broken    float64       // answers 500 and does nothing
	LostReply float64       // does the work, then drops the line before answering
	Slow      float64       // stalls for Stall, then does the work anyway
	Stall     time.Duration // longer than the caller waits
	OnlySends bool          // leave everything but claims and appeals alone
}

// Received is one claim or appeal that reached the clearinghouse.
type Received struct {
	flow.SendAsk
	At     time.Time
	Answer flow.SendAnswer
}

// House is the pretend clearinghouse, with the payers behind it.
type House struct {
	mu       sync.Mutex
	faults   Faults
	off      bool
	got      []Received
	bySend   map[string]int
	byClaim  map[string]int // latest accepted send for a claim
	patients *Patients      // hears what patients do while a claim is out
	working  map[int]time.Time
	n        int
	authDay  map[string]string
	Calls    int
	Dropped  int
}

func NewHouse(f Faults) *House {
	return &House{faults: f, bySend: map[string]int{}, byClaim: map[string]int{}, working: map[int]time.Time{}, authDay: map[string]string{}}
}

// Off takes the whole service down, or brings it back.
func (h *House) Off(off bool) { h.mu.Lock(); h.off = off; h.mu.Unlock() }

// Received lists everything that arrived.
func (h *House) Received() []Received {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Received(nil), h.got...)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func drop(w http.ResponseWriter) {
	if c, _, err := http.NewResponseController(w).Hijack(); err == nil {
		c.Close()
	}
}

func has(p *flow.Payer, word string) bool {
	return p != nil && strings.Contains(strings.ToUpper(p.MemberID), word)
}

func (h *House) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /eligibility", h.eligibility)
	m.HandleFunc("POST /authorizations", h.authorize)
	m.HandleFunc("POST /sends", h.send)
	m.HandleFunc("GET /sends/{agency}/{id}", h.lookup)
	m.HandleFunc("GET /answers/{agency}/{claim}", h.answer)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h.mu.Lock()
		h.Calls++
		off, f := h.off, h.faults
		if f.OnlySends && r.URL.Path != "/sends" {
			f = Faults{}
		}
		h.n++
		id := h.n
		if r.Method == "POST" && r.URL.Path == "/sends" {
			h.working[id] = start
		}
		h.mu.Unlock()
		defer func() { h.mu.Lock(); delete(h.working, id); h.mu.Unlock() }()
		if off || rand.Float64() < f.Broken {
			http.Error(w, "out of order", 503)
			return
		}
		if rand.Float64() < f.Slow {
			time.Sleep(f.Stall)
		}
		if rand.Float64() < f.LostReply {
			h.mu.Lock()
			h.Dropped++
			h.mu.Unlock()
			m.ServeHTTP(nowhere{}, r)
			drop(w)
			return
		}
		m.ServeHTTP(w, r)
	})
}

// nowhere swallows a reply.
type nowhere struct{}

func (nowhere) Header() http.Header         { return http.Header{} }
func (nowhere) Write(b []byte) (int, error) { return len(b), nil }
func (nowhere) WriteHeader(int)             {}

func (h *House) eligibility(w http.ResponseWriter, r *http.Request) {
	var a flow.EligibilityAsk
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	switch {
	case a.Payer == nil && strings.Contains(a.LastName, "Findable"):
		reply(w, flow.EligibilityAnswer{Active: true, Payer: &flow.Payer{Kind: flow.Commercial, Name: "Example Health Plan", MemberID: "TEST-FOUND-1"}})
	case a.Payer == nil && strings.Contains(a.LastName, "Findmedicare"):
		reply(w, flow.EligibilityAnswer{Active: true, Payer: &flow.Payer{Kind: flow.Medicare, Name: "Medicare Part B", MemberID: "TEST-FOUND-2"}})
	case a.Payer == nil || has(a.Payer, "INACTIVE"):
		reply(w, flow.EligibilityAnswer{})
	default:
		p := *a.Payer
		if has(&p, "WRONGID") {
			p.MemberID = "TEST-CORRECTED-1"
		}
		p.QMB = has(&p, "QMB")
		reply(w, flow.EligibilityAnswer{Active: true, Payer: &p})
	}
}

func (h *House) authorize(w http.ResponseWriter, r *http.Request) {
	var a flow.AuthAsk
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.authDay[a.RequestID] == "" {
		h.authDay[a.RequestID] = a.On
	}
	first, _ := time.Parse(time.DateOnly, h.authDay[a.RequestID])
	switch {
	case has(&a.Payer, "NOAUTH"):
		reply(w, flow.AuthAnswer{Decision: "denied", Reason: "a wheelchair van would do"})
	case has(&a.Payer, "SLOWAUTH") && a.On < first.AddDate(0, 0, 2).Format(time.DateOnly):
		reply(w, flow.AuthAnswer{Decision: "pending"})
	default:
		reply(w, flow.AuthAnswer{Decision: "approved", Number: fmt.Sprintf("AUTH%08d", sum(a.RequestID)%100000000)})
	}
}

func (h *House) send(w http.ResponseWriter, r *http.Request) {
	var a flow.SendAsk
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ans := flow.SendAnswer{Status: "accepted", Ref: fmt.Sprintf("R%010d", sum(a.SendID))}
	if a.Kind == "claim" && has(&a.Payer, "REJECT") {
		ans = flow.SendAnswer{Status: "rejected", Reason: "Member number is not valid for this payer."}
	}
	h.mu.Lock()
	h.got = append(h.got, Received{a, time.Now(), ans})
	h.bySend[a.AgencyID+"/"+a.SendID] = len(h.got) - 1
	if ans.Status == "accepted" {
		h.byClaim[a.AgencyID+"/"+a.ClaimID] = len(h.got) - 1
	}
	h.mu.Unlock()
	if h.patients != nil && ans.Status == "accepted" && a.Kind == "claim" {
		event := map[string]any{"event_id": "evt2-" + a.TripID, "type": "claim.refile_requested", "agency_id": a.AgencyID, "trip_id": a.TripID,
			"insurance": map[string]string{"kind": "medicaid", "payer_name": "Texas Medicaid", "member_id": "TEST-SECOND-" + a.TripID}}
		if has(&a.Payer, "TWOCARDS") || has(&a.Payer, "NOCARD") {
			h.patients.Say(a.AgencyID, event)
		}
		if has(&a.Payer, "NOCARD") {
			h.patients.Say(a.AgencyID, map[string]any{"event_id": "evt3-" + a.TripID, "type": "claim.refile_cancelled", "agency_id": a.AgencyID, "trip_id": a.TripID, "refile_event_id": "evt2-" + a.TripID})
		}
	}
	reply(w, ans)
}

func (h *House) lookup(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := flow.LookupAnswer{CompleteThrough: time.Now()}
	for _, t := range h.working { // anything still being worked on may yet arrive
		if t.Before(out.CompleteThrough) {
			out.CompleteThrough = t
		}
	}
	if i, ok := h.bySend[r.PathValue("agency")+"/"+r.PathValue("id")]; ok {
		out.Found, out.SendAnswer = true, h.got[i].Answer
	}
	reply(w, out)
}

func (h *House) answer(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	i, ok := h.byClaim[r.PathValue("agency")+"/"+r.PathValue("claim")]
	var s Received
	if ok {
		s = h.got[i]
	}
	h.mu.Unlock()
	out := map[string]*flow.ClaimAnswer{"answer": nil}
	sent, err := time.Parse(time.DateOnly, s.On)
	ready := sent.AddDate(0, 0, 3+int(sum(s.ClaimID)%15)).Format(time.DateOnly)
	if has(&s.Payer, "TWOCARDS") || has(&s.Payer, "NOCARD") {
		ready = sent.AddDate(0, 0, 20).Format(time.DateOnly)
	}
	if has(&s.Payer, "LATEPAY") {
		ready = sent.AddDate(0, 0, 60).Format(time.DateOnly)
	}
	if !ok || err != nil || has(&s.Payer, "SILENT") || r.URL.Query().Get("on") < ready {
		reply(w, out)
		return
	}
	a := &flow.ClaimAnswer{MessageID: "ans-" + s.SendID, AgencyID: s.AgencyID, ClaimID: s.ClaimID, AnsweredOn: ready, Result: "paid"}
	c := s.ChargeCents
	switch {
	case has(&s.Payer, "GONE"):
		a.Result, a.DenialReason, a.DenialText = "denied", "coverage_inactive", "Coverage had ended before the trip"
	case has(&s.Payer, "DENY") && !(s.Kind == "appeal" && has(&s.Payer, "DENYWIN")):
		a.Result, a.DenialReason, a.DenialText = "denied", "not_medically_necessary", "The record does not show why other transport was unsafe"
	case has(&s.Payer, "ODD"):
		a.Paid, a.Adjustment = c/2, c/3
	case s.Payer.Kind == flow.TexasMedicaid || s.Payer.Kind == flow.OtherMedicaid || s.Payer.Kind == flow.Supplement || s.Payer.Kind == flow.WorkersComp || has(&s.Payer, "FULL"):
		a.Paid = c * 3 / 10
		a.Adjustment = c - a.Paid
	default:
		allowed := c * 7 / 10
		if s.Payer.Kind == flow.Medicare || s.Payer.Kind == flow.Advantage {
			allowed = c * 45 / 100
		}
		a.Paid = allowed * 8 / 10
		a.Coinsurance = allowed - a.Paid
		a.Adjustment = c - allowed
	}
	a.Forwarded = a.Result == "paid" && (has(&s.Payer, "FORWARD") || has(&s.Payer, "FORGETS"))
	if by := r.URL.Query().Get("by"); by != "" { // the payer it was passed on to
		first, _ := time.Parse(time.DateOnly, ready)
		later := first.AddDate(0, 0, 20).Format(time.DateOnly)
		if !a.Forwarded || has(&s.Payer, "FORGETS") || r.URL.Query().Get("on") < later {
			reply(w, out)
			return
		}
		share := a.Deductible + a.Coinsurance + a.Copay
		a = &flow.ClaimAnswer{MessageID: a.MessageID + "-" + by, AgencyID: a.AgencyID, ClaimID: a.ClaimID, AnsweredBy: by, AnsweredOn: later, Result: "paid", Paid: share, Adjustment: c - share}
	}
	out["answer"] = a
	reply(w, out)
}

func sum(s string) uint32 { h := fnv.New32a(); h.Write([]byte(s)); return h.Sum32() }

// Patients is a pretend patient billing. A person named Lateinsured tells it
// about Medicaid after the first bill.
type Patients struct {
	mu       sync.Mutex
	faults   Faults
	messages map[string]string // message_id to body
	trips    map[string]flow.PatientBalance
	looks    map[string]int
	added    map[string]bool // trips paused because the patient added insurance
	events   map[string][]map[string]any
	Changed  int // times a message_id came back with a different body
}

func NewPatients(f Faults) *Patients {
	return &Patients{faults: f, messages: map[string]string{}, trips: map[string]flow.PatientBalance{}, looks: map[string]int{}, added: map[string]bool{}, events: map[string][]map[string]any{}}
}

// Key is the key it wants for an agency.
func Key(agency string) string { return "pretend-" + agency }

// Balances gives the latest balance for every trip.
func (p *Patients) Balances() map[string]flow.PatientBalance {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]flow.PatientBalance{}
	for k, v := range p.trips {
		out[k] = v
	}
	return out
}

// Say adds an event, as if a patient had just done something.
func (p *Patients) Say(agency string, event map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events[agency] = append(p.events[agency], event)
	if trip, ok := event["trip_id"].(string); ok {
		p.added[agency+"/"+trip] = event["type"] == "claim.refile_requested"
	}
}

// Waiting counts events nobody has picked up.
func (p *Patients) Waiting(agency string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.events[agency])
}

func (p *Patients) Handler() http.Handler {
	m := http.NewServeMux()
	agencyOf := func(r *http.Request) string {
		return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer pretend-")
	}
	m.HandleFunc("POST /v1/balances", func(w http.ResponseWriter, r *http.Request) {
		var b flow.PatientBalance
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		j, _ := json.Marshal(b)
		p.mu.Lock()
		defer p.mu.Unlock()
		key, trip := b.AgencyID+"/"+b.MessageID, b.AgencyID+"/"+b.TripID
		if had, ok := p.messages[key]; ok {
			if had != string(j) {
				p.Changed++
				w.WriteHeader(409)
				reply(w, map[string]string{"error": "message_reused", "message": "used before"})
				return
			}
			reply(w, map[string]any{})
			return
		}
		p.messages[key] = string(j)
		p.trips[trip] = b
		if b.RefileEventID != "" {
			delete(p.added, trip)
		}
		if strings.Contains(b.Patient.LastName, "Lateinsured") && b.RefileEventID == "" && !strings.HasSuffix(b.MessageID, "-2") {
			p.events[b.AgencyID] = append(p.events[b.AgencyID], map[string]any{"event_id": "evt-" + b.TripID, "type": "claim.refile_requested", "agency_id": b.AgencyID, "trip_id": b.TripID,
				"insurance": map[string]string{"kind": "medicaid", "payer_name": "Texas Medicaid", "member_id": "TEST-LATE-" + b.TripID}})
		}
		reply(w, map[string]any{})
	})
	m.HandleFunc("GET /v1/trips/{id}", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		key := agencyOf(r) + "/" + r.PathValue("id")
		b, ok := p.trips[key]
		if !ok {
			w.WriteHeader(404)
			reply(w, map[string]string{"error": "not_found", "message": "No such trip."})
			return
		}
		p.looks[key]++
		status, paused := "open", []string{}
		switch {
		case p.added[key], strings.Contains(b.Patient.LastName, "Lateinsured") && b.RefileEventID == "":
			paused = []string{"insurance_added"}
		case b.Amounts.PatientResponsibility == 0 || b.Coverage.Type == "medicaid":
			status = "not_billable"
		case p.looks[key] > 1:
			status = "paid"
		}
		reply(w, map[string]any{"status": status, "paused": paused, "balance_cents": 0})
	})
	m.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		ev := p.events[agencyOf(r)]
		if len(ev) > 200 {
			ev = ev[:200]
		}
		reply(w, map[string]any{"events": append([]map[string]any{}, ev...)})
	})
	m.HandleFunc("POST /v1/events/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		a := agencyOf(r)
		for i, e := range p.events[a] {
			if e["event_id"] == r.PathValue("id") {
				p.events[a] = append(p.events[a][:i:i], p.events[a][i+1:]...)
				break
			}
		}
		reply(w, map[string]any{"acked": true})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		f := p.faults
		p.mu.Unlock()
		if rand.Float64() < f.Broken {
			http.Error(w, "out of order", 503)
			return
		}
		if rand.Float64() < f.LostReply {
			m.ServeHTTP(nowhere{}, r)
			drop(w)
			return
		}
		m.ServeHTTP(w, r)
	})
}

// Handler puts the house and patient billing at one address.
func Handler(h *House, p *Patients) http.Handler {
	h.patients = p
	hh, ph := h.Handler(), p.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			ph.ServeHTTP(w, r)
			return
		}
		hh.ServeHTTP(w, r)
	})
}

// SetFaults changes how often things go wrong.
func (h *House) SetFaults(f Faults) { h.mu.Lock(); h.faults = f; h.mu.Unlock() }

// SetFaults changes how often things go wrong.
func (p *Patients) SetFaults(f Faults) { p.mu.Lock(); p.faults = f; p.mu.Unlock() }
