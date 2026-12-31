package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/app/parts"
	"loadedmile/charting/chart"
	"loadedmile/claims/engine"
	"loadedmile/claims/pretend"
	"loadedmile/claims/x12"
	"loadedmile/rulebook"
)

// Places the world finds the program at.
type At struct{ App, Charting, Dispatch, Patients string }

// World is the made-up outside.
type World struct {
	Seed  uint64
	Dir   string
	Set   *parts.Setup
	At    At
	Trips []*Truth

	// The outside world's own books.
	Checks    []*Check       // every payment a payer made
	Deposits  []Deposit      // every line the bank published
	Problems  []string       // anything that must never happen, such as a claim billed twice
	Surprises map[string]int // questions the office did not expect
	Handled   map[string]int // questions people answered, by kind
	Letters   map[string]parts.Letter
	LostFiles int
	LetGo     int // takebacks a payer dropped for want of other claims
	Paper     int // claims that came to a payer by mail
	WholeDays int // claims that carried more than one ride
	Stacks    int // checks that went to the bank together, as one deposit
	Asked     int // times the program asked a payer what became of a claim
	KeptBack  int // times a payer kept money back from a check for other claims

	mu       sync.Mutex
	now      time.Time
	clearing *pretend.Server
	house    *pretend.House
	book     *rulebook.Book
	http     *http.Server
	outside  string
	byKey    map[string]*Truth
	byTrip   map[string]*Truth
	byClaim  map[string]claimRef
	byICN    map[string]*Truth
	jobs     map[string][]func()
	answers  map[string][]answer // waiting for today's payment files
	icn      int
	trace    int
	token    map[string]string
	client   *http.Client
	overdue  []*Truth // charts that somebody forgot
	next     int
	lastMail time.Time
	r        *rand.Rand
	files    int
	seen     map[string]bool
	held     map[string]int
	ruled    map[string]bool         // coverage problems a person has settled
	days     map[string]*day         // what Texas Medicaid has for one patient and day
	said     map[string]*answer      // and what it last answered
	typed    map[string][]typed      // payment files made from notices on paper, by agency
	slips    map[string][]parts.Slip // checks that went to the bank together
	stack    map[string][]Deposit    // checks in the drawer
	stubs    map[string][]string     // the checks of a stack that nobody wrote a slip for
	keeps    map[string][]*kept      // money payers will keep back, by payer and agency
	linked   int
}

// Check is one payment by one payer.
type Check struct {
	OA, Agency, Trace, Date string
	Cents, Interest         int64
	Claims                  int
}

// Deposit is one line of the bank's list.
type Deposit struct {
	Seq         int64  `json:"seq"`
	DepositID   string `json:"deposit_id"`
	AgencyID    string `json:"agency_id"`
	Date        string `json:"date"`
	AmountCents int64  `json:"amount_cents"`
	Trace       string `json:"trace"`
}

type claimRef struct {
	t   *Truth
	oa  string
	c   claim
	day []part // the rides of a day on one claim
}

// New makes the world and its season of n trips.
func New(dir string, seed uint64, n, days int, from time.Time) (*World, error) {
	w := &World{Seed: seed, Dir: dir, Set: Setup(), Surprises: map[string]int{}, Handled: map[string]int{}, Letters: map[string]parts.Letter{}, byKey: map[string]*Truth{}, byTrip: map[string]*Truth{},
		byClaim: map[string]claimRef{}, byICN: map[string]*Truth{}, jobs: map[string][]func(){}, answers: map[string][]answer{}, token: map[string]string{}, client: &http.Client{Timeout: 30 * time.Second}, now: from,
		r: rand.New(rand.NewPCG(seed, 999)), seen: map[string]bool{}, held: map[string]int{}, ruled: map[string]bool{}, keeps: map[string][]*kept{}, typed: map[string][]typed{}, slips: map[string][]parts.Slip{}, stack: map[string][]Deposit{}, stubs: map[string][]string{}, days: map[string]*day{}, said: map[string]*answer{}}
	for _, d := range []string{"clearinghouse", "mail/clear", "sent", "lists"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	var err error
	if w.book, err = rulebook.BuiltIn(); err != nil {
		return nil, err
	}
	w.makeTrips(n, from, days)
	if err := WriteList(filepath.Join(dir, "lists"), from); err != nil {
		return nil, err
	}
	w.house = &pretend.House{User: "loadedmile", Now: func() time.Time { return w.now }}
	for _, t := range w.Trips {
		w.enroll(t)
	}
	return w, nil
}

func key(oa, member, day string) string {
	return oa + "|" + strings.ReplaceAll(member, "-", "") + "|" + day
}

// enroll writes a patient onto the payers' files.
func (w *World) enroll(t *Truth) {
	list := append([]Policy{}, t.Covers...)
	if t.Hidden != nil {
		list = append(list, *t.Hidden)
	}
	for _, p := range list {
		mod := ""
		if t.Kind == "dialysis" {
			mod = fmt.Sprint(t.Leg)
		}
		for _, n := range []string{p.Number, p.Old} {
			if n != "" {
				w.byKey[key(p.OA, n, t.Day)+mod] = t
			}
		}
		m := pretend.Member{PayerID: p.OA, MemberID: p.Number, LastName: t.Person.Last, FirstName: t.Person.First, BirthDate: t.Person.Birth, Sex: t.Person.Sex}
		if h := t.Holder; h != nil { // the plan knows the policy holder
			m.LastName, m.FirstName, m.BirthDate, m.Sex = h.Last, h.First, h.Birth, h.Sex
		}
		if p.Name != "" {
			m.LastName = p.Name
		}
		if t.Payer == "new_number" && p.Old != "" {
			m.MemberID = p.Old // the front door still takes the old number; the payer itself will not
		}
		if p.LateUntil != "" || w.seen["member "+p.OA+m.MemberID] {
			continue
		}
		w.seen["member "+p.OA+m.MemberID] = true
		w.house.Members = append(w.house.Members, m)
	}
	if len(w.house.Members) == 0 {
		return
	}
}

const password = "made-up-password"

// Start opens the clearinghouse and the web address for coverage, bank and mail.
func (w *World) Start() (err error) {
	for _, oa := range []string{oaMedicare, oaMedicaid, oaAdvantage, oaCommercial, oaUnion, oaSupplement, oaStar} { // so no payer is unknown for lack of members
		w.house.Members = append(w.house.Members, pretend.Member{PayerID: oa, MemberID: "NOBODY" + oa, LastName: "Nobody", FirstName: "No", BirthDate: "1900-01-01", Sex: "U"})
	}
	if w.clearing, err = pretend.Start(filepath.Join(w.Dir, "clearinghouse"), "loadedmile", password, w.house); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	m := http.NewServeMux()
	on := func(route string, f func(*http.Request) (any, error)) {
		m.HandleFunc(route, func(rw http.ResponseWriter, r *http.Request) {
			w.mu.Lock()
			out, err := f(r)
			w.mu.Unlock()
			rw.Header().Set("Content-Type", "application/json")
			var no *cardTrouble
			if errors.As(err, &no) {
				rw.WriteHeader(422)
				out = map[string]any{"code": no.Code, "message": no.Why, "result": map[string]any{"problems": []parts.CoverProblem{no.CoverProblem}}}
			} else if err != nil {
				rw.WriteHeader(400)
				out = map[string]string{"code": "bad_request", "message": err.Error()}
			}
			if raw, ok := out.([]byte); ok {
				rw.Write(raw) //nolint:errcheck // the caller asks again
				return
			}
			json.NewEncoder(rw).Encode(out) //nolint:errcheck // the caller asks again
		})
	}
	on("POST /eligibility", w.eligibility)
	on("POST /v1/claim-status", w.claimStatus)
	on("POST /v1/rulings", func(r *http.Request) (any, error) {
		var x parts.Ruling
		if err := json.NewDecoder(r.Body).Decode(&x); err != nil {
			return nil, err
		}
		if x.Person == "" || x.Reason == "" || w.byTrip[strings.TrimPrefix(x.ProblemID, "prb-")] == nil {
			return nil, fmt.Errorf("no problem %s, or nobody says why", x.ProblemID)
		}
		w.ruled[x.ProblemID] = true
		return map[string]bool{"saved": true}, nil
	})
	on("POST /letters", w.letter)
	on("GET /v1/files", func(r *http.Request) (any, error) {
		return map[string]any{"files": w.typed[r.URL.Query().Get("agency_id")]}, nil
	})
	on("GET /v1/files/{name}", func(r *http.Request) (any, error) {
		for _, list := range w.typed {
			for _, f := range list {
				if f.Name == r.PathValue("name") {
					return f.body, nil
				}
			}
		}
		return nil, errors.New("no such file")
	})
	on("GET /v1/deposits", func(r *http.Request) (any, error) {
		return map[string]any{"deposits": w.slips[r.URL.Query().Get("agency_id")]}, nil
	})
	on("GET /bank/deposits", func(r *http.Request) (any, error) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		out := []Deposit{}
		for _, d := range w.Deposits {
			if d.AgencyID == r.URL.Query().Get("agency_id") && d.Seq > after {
				out = append(out, d)
			}
		}
		return map[string]any{"deposits": out}, nil
	})
	w.http = &http.Server{Handler: m, ReadHeaderTimeout: 10 * time.Second}
	w.outside = "http://" + ln.Addr().String()
	go w.http.Serve(ln) //nolint:errcheck // it ends with the world
	return nil
}

// WriteList publishes this month's list of people barred from Federal programs,
// in the columns of the real one. The first name on it works for nobody here. The
// second is a stranger who shares a name with one crew member of each agency.
func WriteList(dir string, now time.Time) error {
	path := filepath.Join(dir, "exclusions-"+now.Format("2006-01")+"-01.csv")
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.WriteFile(path+".new", []byte("LASTNAME,FIRSTNAME,MIDNAME,BUSNAME,NPI,DOB,EXCLDATE,REINDATE,WVRSTATE\nMadeupson,Barred,,,,19700101,20250115,,\nOkafor,Jude,,,,,20240601,,\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func (w *World) Close() {
	if w.http != nil {
		w.http.Close()
	}
	if w.clearing != nil {
		w.clearing.Close()
	}
}

// Connections is what the program must be told to reach the world.
type Connections struct {
	Outside  string `json:"outside"`
	Coverage string `json:"coverage,omitempty"` // the coverage part's own address, when it is another one
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	HostKey  string `json:"host_key"`
	MailDir  string `json:"mail_dir"`
	// MailTrips is where to write the list of trips for the mailroom part.
	MailTrips string `json:"mail_trips_file,omitempty"`
	// PaperPay is the part that makes payment files from notices on paper.
	PaperPay string `json:"paperpay,omitempty"`
	Lists    string `json:"exclusion_lists_dir"`
}

func (w *World) Connections() Connections {
	return Connections{Outside: w.outside, PaperPay: w.outside, Host: "127.0.0.1", Port: w.clearing.Port, User: "loadedmile", HostKey: w.clearing.HostKey, MailDir: filepath.Join(w.Dir, "mail"), MailTrips: filepath.Join(w.Dir, "trips.json"), Lists: filepath.Join(w.Dir, "lists")}
}

// Password is the made-up clearinghouse password.
func (w *World) Password() string { return password }

// later runs f some days from now, before anything else that day.
func (w *World) later(days int, f func()) {
	d := w.now.AddDate(0, 0, days).Format(time.DateOnly)
	w.jobs[d] = append(w.jobs[d], f)
}

func (w *World) today() string { return w.now.Format(time.DateOnly) }

// Busy says whether anything is still to come from outside.
func (w *World) Busy() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.next < len(w.Trips) || len(w.jobs) > 0
}

// Day lets the outside live through one moment. The program may be killed at
// any point while it runs, so every call is made again until it is answered.
func (w *World) Day(ctx context.Context, now time.Time) error {
	w.mu.Lock()
	w.now = now
	due := []string{}
	for d := range w.jobs {
		if d <= w.today() {
			due = append(due, d)
		}
	}
	sort.Strings(due)
	for _, d := range due {
		list := w.jobs[d]
		delete(w.jobs, d)
		for _, f := range list {
			f()
		}
	}
	err := WriteList(filepath.Join(w.Dir, "lists"), now)
	if err == nil {
		err = w.clear()
	}
	if err == nil {
		err = w.pay()
	}
	w.mu.Unlock()
	if err != nil {
		return err
	}
	if err := w.crews(ctx); err != nil {
		return fmt.Errorf("crews: %w", err)
	}
	if err := w.mail(ctx); err != nil {
		return fmt.Errorf("patients: %w", err)
	}
	if err := w.medicaid(ctx); err != nil {
		return fmt.Errorf("patients with Medicaid: %w", err)
	}
	return nil
}

// ---- calls to the program ----

type refusal struct {
	status     int
	code, text string
}

func (r *refusal) Error() string { return fmt.Sprintf("%d %s: %s", r.status, r.code, r.text) }

// call keeps trying until the program answers. A program that was killed comes
// back, and must not do the same thing twice.
func (w *World) call(ctx context.Context, method, at string, headers map[string]string, in, out any) error {
	var body []byte
	if in != nil {
		body, _ = json.Marshal(in)
	}
	var last error
	for try := 0; try < 400; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, at, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := w.client.Do(req)
		if err != nil {
			last = err
			continue
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode >= 500 {
			last = fmt.Errorf("%s %s: %d %s", method, at, resp.StatusCode, raw[:min(200, len(raw))])
			continue
		}
		if resp.StatusCode >= 400 {
			var e struct{ Code, Message string }
			json.Unmarshal(raw, &e) //nolint:errcheck // shown as it came
			var in struct {
				Error struct{ Code, Message string }
			} // dispatch puts it one level down
			if e.Code == "" && json.Unmarshal(raw, &in) == nil {
				e.Code, e.Message = in.Error.Code, in.Error.Message
			}
			return &refusal{resp.StatusCode, e.Code, e.Message + strings.TrimSpace(string(raw[:min(300, len(raw))]))}
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(raw, out)
	}
	return fmt.Errorf("the program never answered: %w", last)
}

// ---- crews ----

// crews runs the day's trips: dispatch books some, tablets chart most.
func (w *World) crews(ctx context.Context) error {
	batch := map[string][]json.RawMessage{}
	shifts := map[string]string{}
	hand := func(t *Truth) {
		for _, e := range w.chart(t) {
			raw, _ := json.Marshal(e)
			batch[t.lead()] = append(batch[t.lead()], raw)
		}
	}
	rest := []*Truth{}
	for _, t := range w.overdue {
		if at(t.Day).AddDate(0, 0, t.ChartLate).Format(time.DateOnly) <= w.today() {
			hand(t)
		} else {
			rest = append(rest, t)
		}
	}
	w.overdue = rest
	for w.next < len(w.Trips) && w.Trips[w.next].Day <= w.today() {
		t := w.Trips[w.next]
		if t.Booked {
			if err := w.dispatch(ctx, t, shifts); err != nil {
				return fmt.Errorf("booking trip %d: %w", t.N, err)
			}
		} else {
			t.TripID = fmt.Sprintf("%s-%s-%05d", t.Agency, strings.ReplaceAll(t.Day[2:], "-", ""), t.N)
		}
		w.mu.Lock()
		w.byTrip[t.TripID] = t
		t.created = true
		if t.Paper == "pcs_late" {
			w.later(4+w.r.IntN(6), func() { w.paper(t, "pcs") })
		}
		w.mu.Unlock()
		if t.ChartLate > 0 {
			w.overdue = append(w.overdue, t)
		} else if !t.Cancelled {
			hand(t)
		}
		w.next++
	}
	for user, list := range batch {
		for len(list) > 0 {
			n := min(len(list), 200)
			if err := w.sync(ctx, user, list[:n]); err != nil {
				return err
			}
			list = list[n:]
		}
	}
	return nil
}

func (w *World) sync(ctx context.Context, user string, events []json.RawMessage) error {
	for try := 0; ; try++ {
		if w.token[user] == "" {
			var in struct {
				Token string `json:"token"`
			}
			if err := w.call(ctx, "POST", w.At.Charting+"/api/v1/sign-in", nil, map[string]string{"user_id": user, "pin": "246810", "device_id": "tablet-" + user[:3]}, &in); err != nil {
				return fmt.Errorf("tablet sign-in: %w", err)
			}
			w.token[user] = in.Token
		}
		var out struct {
			Results []struct {
				EventID string `json:"event_id"`
				Status  string `json:"status"`
				Reason  string `json:"reason"`
			} `json:"results"`
		}
		err := w.call(ctx, "POST", w.At.Charting+"/api/v1/sync", map[string]string{"Authorization": "Bearer " + w.token[user]}, map[string]any{"device_time": w.now.Format(time.RFC3339), "events": events, "pull": []any{}}, &out)
		var no *refusal
		if errors.As(err, &no) && no.status == 401 && try == 0 {
			w.token[user] = ""
			continue
		}
		if err != nil {
			return err
		}
		for _, r := range out.Results {
			if r.Status == "refused" {
				return fmt.Errorf("charting refused entry %s: %s", r.EventID, r.Reason)
			}
		}
		return nil
	}
}

var tripInText = regexp.MustCompile(`trip (\S+) from there`)

// dispatch books a ride, sends a crew and finishes it, as a desk would.
func (w *World) dispatch(ctx context.Context, t *Truth, shifts map[string]string) error {
	base := w.At.Dispatch + "/api/agencies/" + t.Agency
	me := map[string]string{"X-User-Id": "DSP-" + t.Agency}
	payer, member := "PAY-"+t.Agency+"-SELF", ""
	if len(t.Covers) > 0 {
		for _, p := range w.agency(t.Agency).Payers {
			if p.OfficeAllyID == t.Covers[0].OA {
				payer, member = "PAY-"+t.Agency+"-"+p.PayerID, t.card(0)
			}
		}
	}
	pickup := w.now.Add(time.Duration(t.N%50) * time.Minute)
	in := map[string]any{"priority": "scheduled", "level": "BLS", "caller_name": "Ward clerk (made up)", "caller_phone": "555-010-0100", "origin_id": t.From.PlaceID, "destination_id": t.To.PlaceID, "pickup_at": pickup,
		"new_patient": map[string]any{"name": t.Person.First + " " + t.Person.Last, "birth_date": t.Person.Birth, "weight_lb": 165}, "reason": "Transfer after hospital care, cannot sit in a wheelchair",
		"why_ambulance": "Cannot sit upright or stand, needs a stretcher", "payer_id": payer, "member_id": member}
	var out struct {
		Trips []struct {
			TripID string `json:"trip_id"`
		} `json:"trips"`
	}
	err := w.call(ctx, "POST", base+"/trips", me, in, &out)
	var no *refusal
	if errors.As(err, &no) && no.code == "possible_duplicate" { // our first call did get through
		if m := tripInText.FindStringSubmatch(no.text); m != nil {
			t.TripID, err = m[1], nil
		}
	} else if err == nil {
		t.TripID = out.Trips[0].TripID
	}
	if err != nil {
		return err
	}
	step := func(path string, in any) error {
		err := w.call(ctx, "POST", base+"/trips/"+t.TripID+path, me, in, nil)
		if errors.As(err, &no) && no.status == 409 && (no.code == "wrong_step" || no.code == "too_late_to_assign" || no.code == "already_over") {
			return nil // done on the first try
		}
		return err
	}
	if t.Cancelled {
		return step("/cancel", map[string]string{"reason": "The hospital kept the patient"})
	}
	if shifts[t.Agency] == "" {
		var b struct {
			Units []struct {
				ShiftID string `json:"shift_id"`
				OnDuty  bool   `json:"on_duty"`
			} `json:"units"`
		}
		if err := w.call(ctx, "GET", base+"/board", me, nil, &b); err != nil {
			return err
		}
		for _, u := range b.Units {
			if u.OnDuty && shifts[t.Agency] == "" {
				shifts[t.Agency] = u.ShiftID
			}
		}
	}
	odo := int64(100000 + t.N*400)
	for _, s := range []struct {
		path string
		in   any
	}{{"/assign", map[string]string{"shift_id": shifts[t.Agency]}}, {"/status", map[string]any{"status": "enroute"}}, {"/status", map[string]any{"status": "on_scene"}}, {"/status", map[string]any{"status": "transporting", "odometer_tenths": odo}},
		{"/status", map[string]any{"status": "arrived", "odometer_tenths": odo + int64(t.Miles)}}, {"/status", map[string]any{"status": "completed"}}} {
		if err := step(s.path, s.in); err != nil {
			return fmt.Errorf("%s %v: %w", s.path, s.in, err)
		}
	}
	return nil
}

func (w *World) agency(id string) *parts.Agency {
	for i := range w.Set.Agencies {
		if w.Set.Agencies[i].AgencyID == id {
			return &w.Set.Agencies[i]
		}
	}
	return nil
}

// card is the number on the patient's card, which may be out of date.
// hurt is what the crew wrote about an injured hip. Sometimes they forget the side.
func (t *Truth) hurt() string {
	if t.Dx != "S79.91" || t.Side == "" {
		return ""
	}
	return " Pain in the " + t.Side + " hip after a fall."
}

func (t *Truth) card(i int) string {
	if t.CardWay == "no_number" && i == 0 {
		return ""
	}
	if t.Covers[i].Old != "" {
		return t.Covers[i].Old
	}
	return t.Covers[i].Number
}

// chart writes the patient care report as a tablet sends it.
func (w *World) chart(t *Truth) []chart.Event {
	loc, _ := time.LoadLocation("America/Chicago")
	d := at(t.Day)
	start := time.Date(d.Year(), d.Month(), d.Day(), t.hour(), t.N%8, 0, 0, loc)
	when := func(min int) string { return start.Add(time.Duration(min) * time.Minute).Format(time.RFC3339) }
	s := newScript(t.Agency, t.TripID, t.lead(), start)
	p := t.Person
	sex := "9919003"
	if p.Sex == "F" {
		sex = "9919001"
	}
	kind, mode := "2205001", "2223001"
	if !t.Emergency {
		kind, mode = "2205017", "2223005"
	}
	v := []any{"trip/service_date", t.Day, "trip/run_number", fmt.Sprintf("RUN-%05d", t.N), "trip/unit", t.Agency + "-U1", "trip/service_type", kind, "trip/dispatch_reason", t.Call, "trip/response_mode", mode}
	second := "9925005"
	first := "9925007"
	if !t.ALS && t.Emergency || !t.Emergency {
		first = "9925005" // a basic crew
	}
	v = append(v, "crew/aaaa01/user_id", t.lead(), "crew/aaaa01/level", first, "crew/aaaa02/user_id", t.mate(), "crew/aaaa02/level", second,
		"times/dispatched", when(0), "times/en_route", when(1), "times/at_scene", when(8), "times/at_patient", when(10), "times/left_scene", when(20), "times/at_destination", when(38), "times/transfer_of_care", when(42), "times/available", when(50),
		"patient/last_name", p.Last, "patient/first_name", p.First, "patient/birth_date", p.Birth, "patient/sex", sex, "patient/weight_kg", 74.5, "patient/address", p.Street, "patient/home_city", "Houston", "patient/home_state", "TX", "patient/home_zip", p.Zip, "patient/home_county", "48201", "patient/phone", p.Phone,
		"situation/complaint", "Made-up complaint", "situation/impression", t.Dx, "situation/possible_injury", "9922001", "situation/cardiac_arrest", "3001001",
		"vitals/bbbb01/time", when(12), "vitals/bbbb01/sbp", 138, "vitals/bbbb01/dbp", 82, "vitals/bbbb01/hr", 88, "vitals/bbbb01/rr", 18, "vitals/bbbb01/spo2", 96, "vitals/bbbb01/avpu", "3326001",
		"exams/cccc01/time", when(11), "exams/cccc01/mental", []string{"3519007"}, "exams/cccc01/could_sit", "yes_helped", "exams/cccc01/could_stand", "no", "exams/cccc01/could_walk", "no", "exams/cccc01/notes", "Could not stand or walk without help and needed care on the way",
		"narrative/text", strings.TrimSpace("Made-up report. The patient could not stand or walk and was moved by stretcher."+t.hurt()))
	if t.Said && len(t.Covers) > 0 {
		method, name := "2601001", ""
		for _, x := range w.agency(t.Agency).Payers {
			if x.OfficeAllyID == t.Covers[0].OA {
				name = x.Name
			}
		}
		if t.Covers[0].OA == oaMedicare {
			method = "2601005"
		} else if t.Covers[0].OA == oaMedicaid {
			method = "2601003"
		}
		v = append(v, "coverage/payment_method", method, "coverage/payer_name", name)
		if no := t.card(0); no != "" {
			v = append(v, "coverage/member_id", no)
		}
	} else if len(t.Covers) == 0 {
		v = append(v, "coverage/payment_method", "2601011")
	}
	if t.ALS {
		v = append(v, "treatments/dddd01/time", when(13), "treatments/dddd01/procedure", "268400002", "treatments/dddd01/by", t.lead(), "treatments/dddd02/time", when(14), "treatments/dddd02/procedure", "392230005", "treatments/dddd02/by", t.lead())
	}
	types := map[string][2]string{"residence": {"Y92.09", "4221001"}, "hospital": {"Y92.23", "4221003"}, "dialysis_center": {"Y92.538", "4221025"}, "skilled_nursing": {"Y92.12", "4221033"}}
	v = append(v, "transport/pickup_type", types[t.From.Kind][0], "transport/pickup_name", t.From.Name, "transport/pickup_address", t.From.Address.Street, "transport/pickup_city", "Houston", "transport/pickup_state", "TX", "transport/pickup_zip", t.From.Address.Zip, "transport/pickup_county", "48201")
	if t.Kind == "refusal" {
		v = append(v, "transport/contact", "4227001", "transport/evaluation", "4228003", "transport/crew_outcome", "4229013", "transport/outcome", "4230009")
		return s.set(v...).set("signatures/ffff01/signer", "4512015", "signatures/ffff01/status", "4515031", "signatures/ffff01/last_name", p.Last, "signatures/ffff01/first_name", p.First, "signatures/ffff01/time", when(16), "signatures/ffff01/reasons", []string{"4513009", "4513021"}, "signatures/ffff01/strokes", scrawl(t.N)).close()
	}
	if t.Died { // the crew tried, and nobody could be loaded
		v = append(v, "transport/contact", "4227001", "transport/evaluation", "4228001", "transport/crew_outcome", "4229001", "transport/outcome", "4230013", "transport/final_acuity", "4219009", "mileage/odo_scene", 40104.5)
		if t.N%2 == 0 { // the other crews forgot the reading at the start
			v = append(v, "mileage/odo_start", 40100.3)
		}
		return s.set(v...).close()
	}
	reasons := []string{"4220001"}
	v = append(v, "transport/contact", "4227001", "transport/evaluation", "4228001", "transport/crew_outcome", "4229001", "transport/outcome", "4230001",
		"transport/destination_type", types[t.To.Kind][1], "transport/destination_name", t.To.Name, "transport/destination_address", t.To.Address.Street, "transport/destination_city", "Houston", "transport/destination_state", "TX", "transport/destination_zip", t.To.Address.Zip, "transport/destination_county", "48201", "transport/destination_reason", reasons,
		"transport/moved_to_ambulance", "9909013", "transport/moved_from_ambulance", "9909013", "transport/mode", "4217005", "transport/patients_in_unit", 1)
	if t.Lacked != "" {
		v = append(v, "transport/transfer_reason", "2820001")
	}
	if t.PCSDay != "" && t.Paper != "pcs_late" {
		v = append(v, "transport/pcs", "9922005", "transport/pcs_date", t.PCSDay, "transport/pcs_signer_type", "2605005", "transport/pcs_signer_last", "Oyelaran", "transport/pcs_signer_first", "Lola")
	}
	if !t.NoMiles {
		from := float64(40000+t.N%5000) + 0.3
		v = append(v, "mileage/odo_scene", from, "mileage/odo_destination", float64(int64(from*10+0.5)+int64(t.Miles))/10)
	}
	if t.Signer != "" { // the patient's own line says why not, and someone else signs
		v = append(v, "signatures/ffff01/signer", "4512015", "signatures/ffff01/status", pick4(t.N, "4515013", "4515023", "4515005", "4515017"), "signatures/ffff01/last_name", p.Last, "signatures/ffff01/first_name", p.First,
			"signatures/ffff02/reasons", []string{"4513005"}, "signatures/ffff02/status", "4515033", "signatures/ffff02/time", when(37), "signatures/ffff02/strokes", scrawl(t.N))
		if t.Signer == "crew" {
			v = append(v, "signatures/ffff02/signer", "4512001", "signatures/ffff02/user_id", t.mate(), "signatures/ffff02/others_able", "9923001",
				"signatures/ffff03/signer", "4512005", "signatures/ffff03/status", "4515033", "signatures/ffff03/reasons", []string{"4513007"}, "signatures/ffff03/last_name", "Receiver", "signatures/ffff03/first_name", "Sample", "signatures/ffff03/time", when(42), "signatures/ffff03/strokes", scrawl(t.N+7))
		} else {
			v = append(v, "signatures/ffff02/signer", "4512017", "signatures/ffff02/relationship", t.Signer, "signatures/ffff02/last_name", p.Last, "signatures/ffff02/first_name", "Relative")
		}
	} else if t.Paper != "signature_late" && t.Paper != "signature_very_late" {
		v = append(v, "signatures/ffff01/signer", "4512015", "signatures/ffff01/status", "4515031", "signatures/ffff01/last_name", p.Last, "signatures/ffff01/first_name", p.First, "signatures/ffff01/time", when(36), "signatures/ffff01/reasons", []string{"4513005", "4513019"}, "signatures/ffff01/strokes", scrawl(t.N))
	}
	return s.set(v...).close()
}

func pick4(n int, list ...string) string { return list[n/9%len(list)] }

// paper puts a document in the mailroom's folder, as the mailroom part writes it.
func (w *World) paper(t *Truth, kind string) {
	h := hashed(t.TripID + kind)[:12]
	signed := max(t.Day, w.now.AddDate(0, 0, -1).Format(time.DateOnly))
	facts := []map[string]any{{"name": "patient_name", "value": t.Person.Last + ", " + t.Person.First}, {"name": "trip_id", "value": t.TripID}}
	if kind == "pcs" {
		signed = t.Day
		facts = append(facts, map[string]any{"name": "signer_name", "value": "Oyelaran, Lola"}, map[string]any{"name": "signature_date", "value": signed})
	}
	sign := map[string]any{"present": "yes", "how": "ink", "signed_on": signed}
	var seen any
	if kind == "signature_form" {
		sign["who"] = "patient"
		if t.N%2 == 0 { // a daughter signed, and says so on the form
			sign["who"] = "representative"
			facts = append(facts, map[string]any{"name": "signer_name", "value": t.Person.Last + ", Ann"}, map[string]any{"name": "signer_relationship", "value": "Daughter"},
				map[string]any{"name": "why_patient_could_not_sign", "value": "Too weak to hold a pen"})
		}
		if t.N%3 == 0 { // the ink was faint, and somebody in the mailroom looked
			sign["how"], seen = "person", map[string]any{"by": "Pat Reader", "at": w.now.Format(time.RFC3339), "changes": []any{}}
		}
	}
	d := map[string]any{"schema": "loadedmile.mailroom.document/1", "doc_id": "d-" + h + "-1", "status": "clear", "kind": kind, "source": map[string]any{"channel": "fax", "received_on": w.today()},
		"match": map[string]any{"status": "trip", "agency_id": t.Agency, "trip_id": t.TripID}, "facts": facts, "signature": sign, "reviewed": seen}
	raw, _ := json.Marshal(d)
	path := filepath.Join(w.Dir, "mail", "clear", "d-"+h+"-1.json")
	if err := os.WriteFile(path+".tmp", raw, 0o600); err == nil {
		err = os.Rename(path+".tmp", path)
		if err != nil {
			slog.Error("paper", "error", err)
		}
	}
}

// ---- coverage ----

// cardTrouble is a check that cannot finish until a person has asked the patient.
type cardTrouble struct{ parts.CoverProblem }

func (c *cardTrouble) Error() string { return c.Why }

func (w *World) eligibility(r *http.Request) (any, error) {
	var q parts.CoverageQuestion
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		return nil, err
	}
	out := parts.Coverage{CheckedOn: w.today(), Covers: []parts.Cover{}}
	t := w.byTrip[q.TripID]
	if t == nil { // someone asks about a card, not a trip
		for _, x := range w.Trips {
			if x.Hidden != nil && x.Hidden.Number == q.MemberID && x.Person.Last == q.LastName && x.Added <= w.today() {
				c := w.cover(x, *x.Hidden)
				if x.N%3 > 0 { // the others leave it to a person to look the day up
					c.AddedOn = x.Added
				}
				return parts.Coverage{CheckedOn: w.today(), Covers: []parts.Cover{c}}, nil
			}
		}
		return out, nil
	}
	if len(t.Covers) == 0 {
		return out, nil
	}
	id := "prb-" + t.TripID
	switch {
	case t.CardWay == "no_number" && q.MemberID != t.Covers[0].Number:
		return nil, &cardTrouble{parts.CoverProblem{ProblemID: id, Code: "number_needed", Why: "The payer needs the member number, and the card does not show one. Check the card"}}
	case t.CardWay == "never_had" && !w.ruled[id]:
		return nil, &cardTrouble{parts.CoverProblem{ProblemID: id, Code: "unclear", Why: "The patient is over 65 and Medicare does not know them. Ask whether they ever signed up"}}
	}
	if first := t.first(); !t.Said && q.MemberID != t.Covers[0].Number && slices.Contains([]string{oaCommercial, oaUnion, oaAdvantage}, first) {
		return out, nil // nobody can look up a plan without its card
	}
	for i, p := range t.Covers {
		if p.Ended && t.decided[p.OA] > 0 {
			continue
		}
		if i > 0 && t.Unnamed && q.MemberID != p.Number && !slices.ContainsFunc(q.OtherCards, func(c parts.Card) bool { return c.MemberID == p.Number }) {
			continue // only the card names it
		}
		c := w.cover(t, p)
		if p.Name != "" && q.LastName == p.Name { // asked with the right name, the payer knows it
			c.LastName = p.Name
		}
		out.Covers = append(out.Covers, c)
	}
	return out, nil
}

// claimStatus is a payer's answer when the program asks what became of a claim.
func (w *World) claimStatus(r *http.Request) (any, error) {
	var q parts.StatusQuestion
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		return nil, err
	}
	w.Asked++
	out := parts.ClaimStatus{Status: "not_found", Next: "person", Why: "The payer says it does not have this claim"}
	ref, ok := w.byClaim[q.ClaimID]
	if !ok {
		return out, nil
	}
	oa := ""
	for _, p := range w.agency(q.AgencyID).Payers {
		if p.PayerID == q.PayerID {
			oa = p.OfficeAllyID
		}
	}
	if q.ChargeCents != ref.c.Cents || q.ServiceDate != ref.c.Day {
		w.Problems = append(w.Problems, fmt.Sprintf("a payer was asked about claim %s of %s for %s, and it has %s for %s", q.ClaimID, q.ServiceDate, dollars(q.ChargeCents), ref.c.Day, dollars(ref.c.Cents)))
	}
	about := ref.t
	if about == nil {
		about = ref.aboutTrip(q.TripID)
	}
	if about.decided[oa] > 0 {
		return parts.ClaimStatus{Status: "finished", Next: "get_remittance", Why: "The payer says it has decided this claim"}, nil
	}
	if had := int(w.now.Sub(at(q.SentOn)).Hours() / 24); had > 75 {
		return parts.ClaimStatus{Status: "pending", Next: "person", Slow: true, Why: fmt.Sprintf("The payer has it for %d days and is still working on it", had)}, nil
	}
	return parts.ClaimStatus{Status: "pending", Next: "wait", LookAgain: w.now.AddDate(0, 0, 15).Format(time.DateOnly), Why: "The payer has it and is working on it"}, nil
}

func (w *World) cover(t *Truth, p Policy) parts.Cover {
	news := t.Refused > 0 || t.decided[p.OA] > 0 // once the payer has said no, its file is up to date
	c := parts.Cover{OfficeAllyID: p.OA, MemberID: p.Number, LastName: t.Person.Last, FirstName: t.Person.First, BirthDate: t.Person.Birth, Sex: t.Person.Sex, SNFPartA: ptr(t.SNF)}
	if p.Old != "" && !news {
		c.MemberID = p.Old
	}
	if p.Name != "" && news {
		c.LastName = p.Name
	}
	if p.OA == oaMedicare {
		c.MedicareBasis = t.Person.Basis
		if c.MedicareBasis == "" {
			c.MedicareBasis = "age"
		}
		c.QMB = t.Person.QMB
	}
	if h := t.Holder; h != nil {
		c.Insured = &parts.Insured{Subscriber: engine.Subscriber{Relationship: "19", LastName: h.Last, FirstName: h.First, BirthDate: engine.Date(h.Birth), Sex: h.Sex,
			Address: engine.Address{Street: h.Street, City: "Houston", State: "TX", Zip: h.Zip}}}
	}
	if p.OA == oaMedicaid && len(t.Covers) > 1 {
		c.QMBOnly = ptr(false)
	}
	if t.AuthNo != "" {
		c.Authorization = &parts.Approval{Number: t.AuthNo, Decision: "approved", From: at(t.Day).AddDate(0, 0, -30).Format(time.DateOnly), To: at(t.Day).AddDate(0, 0, 30).Format(time.DateOnly), RequestedBy: "facility"}
	}
	return c
}

// ---- the clearinghouse ----

// clear lets the clearinghouse work through its folder and notes, from the files
// themselves, which claims the payers' front doors took.
func (w *World) clear() error {
	in := filepath.Join(w.Dir, "clearinghouse", "inbound")
	list, err := os.ReadDir(in)
	if err != nil {
		return err
	}
	copies := map[string]string{} // the clearinghouse deletes what it reads, so keep a second name for the same bytes
	for _, e := range list {
		w.linked++
		to := filepath.Join(w.Dir, "sent", fmt.Sprintf("%05d-%s", w.linked, e.Name()))
		if err := os.Link(filepath.Join(in, e.Name()), to); err == nil {
			copies[e.Name()] = to
		}
		if w.r.IntN(100) == 0 { // the clearinghouse loses a file: nobody ever answers about it
			if err := lose(filepath.Join(in, e.Name())); err != nil {
				return err
			}
			delete(copies, e.Name())
			w.LostFiles++
			continue
		}
		// The pretend clearinghouse of the claims part knows only first-time claims.
		// We have read the mark of a replacement ourselves; it gets the file without.
		if raw, err := os.ReadFile(to); err == nil && bytes.Contains(raw, []byte(":B:7*")) {
			if err := os.WriteFile(filepath.Join(w.Dir, "plain"), bytes.ReplaceAll(raw, []byte(":B:7*"), []byte(":B:1*")), 0o600); err != nil {
				return err
			}
			if err := os.Rename(filepath.Join(w.Dir, "plain"), filepath.Join(in, e.Name())); err != nil {
				return err
			}
		}
	}
	for _, t := range w.Trips {
		if t.Payer == "door_late" && t.created && t.Covers[0].LateUntil != "" && t.Covers[0].LateUntil <= w.today() {
			t.Covers[0].LateUntil = ""
			w.enroll(t)
		}
	}
	made, err := w.clearing.Work()
	if err != nil {
		return err
	}
	for _, n := range made {
		body, err := os.ReadFile(filepath.Join(w.Dir, "clearinghouse", "outbound", n))
		if err != nil {
			return err
		}
		if !strings.HasSuffix(n, ".277") && !strings.Contains(n, "_277ca_") {
			continue
		}
		rep, err := x12.Read(n, body)
		if err != nil {
			return err
		}
		for _, o := range rep.Outcomes {
			if o.ClaimID == "" {
				continue
			}
			c, ok := w.sentClaim(copies, o.ClaimID)
			if !ok {
				return fmt.Errorf("the clearinghouse answered about claim %s, and no file has it", o.ClaimID)
			}
			if whole := w.dayOf(c); len(whole) > 0 {
				for _, p := range whole {
					if o.Status == x12.Rejected {
						p.t.Refused++
					}
				}
				if o.Status == x12.Accepted && rep.From == x12.FromPayer {
					w.takeDay(whole, c)
				}
				continue
			}
			t := w.find(c)
			if t == nil {
				return fmt.Errorf("claim %s is about nobody: %+v", o.ClaimID, c)
			}
			if o.Status == x12.Rejected {
				t.Refused++
			} else if o.Status == x12.Accepted && rep.From == x12.FromPayer {
				w.take(t, c)
			}
		}
	}
	return nil
}

func readAll(resp *http.Response) (string, error) {
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	return string(raw), err
}

// Save writes down everything the outside world knows, for the audit.
func (w *World) Save(path string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// hour skips two o'clock, which does not exist on the day the clocks change.
func (t *Truth) hour() int {
	if t.Slot >= 2 {
		return t.Slot + 1
	}
	return t.Slot
}

// lose puts something unreadable in a file's place without touching our copy.
func lose(path string) error {
	if err := os.WriteFile(path+".gone", []byte("lost"), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".gone", path)
}
