// Command sim runs the real dispatch part and the real crew server on a
// made-up clock, for the 30-day test and the browser test. It plays callers
// and the dispatcher's routine work; the phones are played by phones.mjs.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/crew/server"
	"loadedmile/dispatch/api"
	"loadedmile/dispatch/core"
	"loadedmile/dispatch/sim"
)

var (
	at    atomic.Int64
	away  atomic.Bool // dispatch is switched off
	clock = func() time.Time { return time.Unix(0, at.Load()).UTC() }
)

type repair struct {
	agency string
	at     time.Time
}

type host struct {
	mu     sync.Mutex
	d      *core.Service
	c      *server.Server
	db     *pgxpool.Pool
	r      *rand.Rand
	first  map[string]time.Time
	ready  map[string]time.Time
	fixed  map[string]repair
	counts map[string]int
	errs   []string
	book   bool
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "address for the crew app")
	start := flag.String("start", "2027-03-01T00:00:00-06:00", "first moment")
	seed := flag.Uint64("seed", 1, "random seed")
	web := flag.String("web", "../web", "the app's files")
	real := flag.Bool("real", false, "let the clock run by itself, for the browser test")
	flag.Parse()
	ctx := context.Background()
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	must(err)
	t0, err := time.Parse(time.RFC3339, *start)
	must(err)
	at.Store(t0.UnixNano())
	if *real {
		began := time.Now()
		clock = func() time.Time { return time.Unix(0, at.Load()).Add(time.Since(began)).UTC() }
	}
	now := func() time.Time { return clock() }
	d := core.New(db)
	n := 0
	var idmu sync.Mutex
	d.Now, d.NewID = now, func(p string) string {
		idmu.Lock()
		defer idmu.Unlock()
		n++
		return fmt.Sprintf("%s-SIM%09d", p, n)
	}
	must(d.Migrate(ctx))
	must(sim.Seed(ctx, d, t0))
	inner := api.Handler(d)
	dl, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	go http.Serve(dl, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if away.Load() {
			w.WriteHeader(503)
			return
		}
		inner.ServeHTTP(w, r)
	}))
	c, err := server.New(ctx, db, &server.Dispatch{URL: "http://" + dl.Addr().String()})
	must(err)
	c.Now, c.Sample, c.ChartURL = now, true, "https://charting.example"
	if u := os.Getenv("PROTOCOLS_URL"); u != "" {
		c.Protocols = &server.Protocols{URL: u, HTTP: http.DefaultClient}
	}
	for name, to := range map[string]**server.Program{"safety": &c.Safety, "incidents": &c.Incidents} {
		if u := os.Getenv(strings.ToUpper(name) + "_URL"); u != "" {
			*to = &server.Program{Name: name, URL: u, HTTP: http.DefaultClient}
		}
	}
	must(c.Files(os.DirFS(*web).(fs.FS)))
	h := &host{d: d, c: c, db: db, r: rand.New(rand.NewPCG(*seed, 9)), errs: []string{}, first: map[string]time.Time{}, ready: map[string]time.Time{}, fixed: map[string]repair{}, counts: map[string]int{}, book: !*real}
	h.step(ctx, 0)
	if *real {
		go func() {
			for range time.Tick(time.Second) {
				h.step(ctx, 0)
			}
		}()
	}
	m := http.NewServeMux()
	m.Handle("/", c.Handler())
	reply := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			w.WriteHeader(500)
			v = map[string]string{"error": err.Error()}
		}
		json.NewEncoder(w).Encode(v)
	}
	m.HandleFunc("POST /sim/step", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Seconds int  `json:"seconds"`
			Away    bool `json:"away"`
			Book    bool `json:"book"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		away.Store(in.Away)
		h.book = in.Book
		reply(w, h.step(ctx, in.Seconds), nil)
	})
	m.HandleFunc("POST /sim/query", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ SQL string }
		json.NewDecoder(r.Body).Decode(&in)
		var out json.RawMessage
		err := db.QueryRow(ctx, `SELECT COALESCE(json_agg(q),'[]') FROM (`+in.SQL+`) q`).Scan(&out)
		reply(w, out, err)
	})
	m.HandleFunc("POST /sim/book", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AgencyID string       `json:"agency_id"`
			Booking  core.Booking `json:"booking"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		var b *core.Booked
		if err == nil {
			b, err = d.Book(ctx, in.AgencyID, "DSP-"+in.AgencyID[4:]+"-1", in.Booking)
		}
		reply(w, b, err)
	})
	m.HandleFunc("POST /sim/assign", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AgencyID string `json:"agency_id"`
			TripID   string `json:"trip_id"`
			ShiftID  string `json:"shift_id"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		if err == nil {
			err = d.Assign(ctx, in.AgencyID, "DSP-"+in.AgencyID[4:]+"-1", in.TripID, in.ShiftID)
		}
		reply(w, map[string]bool{"ok": err == nil}, err)
	})
	l, err := net.Listen("tcp", *addr)
	must(err)
	fmt.Println("READY http://" + l.Addr().String())
	must(http.Serve(l, m))
}

func (h *host) note(err error) {
	if err != nil && len(h.errs) < 50 {
		h.errs = append(h.errs, clock().Format(time.RFC3339)+" "+err.Error())
	}
}

// step moves the clock, plays callers and the dispatcher, and lets both programs do their own work.
func (h *host) step(ctx context.Context, seconds int) any {
	h.mu.Lock()
	defer h.mu.Unlock()
	at.Add(int64(seconds) * int64(time.Second))
	now := clock()
	out := map[string]any{"now": now}
	boards := map[string]*core.Board{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	list, err := h.d.Agencies(ctx)
	h.note(err)
	for _, a := range list {
		wg.Go(func() {
			_, err := h.d.Tick(ctx, a.AgencyID)
			b, err2 := h.d.Board(ctx, a.AgencyID, "")
			mu.Lock()
			defer mu.Unlock()
			h.note(errors.Join(err, err2))
			boards[a.AgencyID] = b
		})
	}
	wg.Wait()
	for _, a := range list {
		if b := boards[a.AgencyID]; b != nil && h.book {
			h.callers(ctx, a, float64(seconds)/60)
			h.desk(ctx, a.AgencyID, b)
		}
	}
	for v, x := range h.fixed {
		if now.After(x.at) {
			delete(h.fixed, v)
			_, err := h.d.SetVehicle(ctx, x.agency, "DSP-"+x.agency[4:]+"-1", v, core.VehicleStatus{Status: "in_service"})
			h.note(err)
		}
	}
	if err := h.c.Tick(ctx); err != nil && !away.Load() {
		h.note(err)
	}
	out["counts"], out["errors"] = h.counts, h.errs
	return out
}

func (h *host) count(k string) { h.counts[k]++ }

func (h *host) callers(ctx context.Context, a core.Agency, minutes float64) {
	loc, _ := time.LoadLocation(a.Timezone)
	now, tag := clock().In(loc), a.AgencyID[4:]
	busy := 0.25
	if now.Hour() >= 8 && now.Hour() < 18 {
		busy = 1
	}
	rate := func(perHour float64) bool { return h.r.Float64() < perHour*minutes/60 }
	home := func() string { return fmt.Sprintf("PLC-%s-RES%d", tag, 1+h.r.IntN(8)) }
	hosp := func() string { return fmt.Sprintf("PLC-%s-HOSP%d", tag, 1+h.r.IntN(2)) }
	pat := func() string { return fmt.Sprintf("PAT-%s-%03d", tag, 20+h.r.IntN(40)) }
	book := func(k core.Booking) {
		k.CallerName, k.CallerPhone = "Sample Caller", "555-0100"
		var p *core.Problem
		if _, err := h.d.Book(ctx, a.AgencyID, "DSP-"+tag+"-1", k); errors.As(err, &p) {
			h.count("not_booked_" + p.Code)
		} else if err != nil {
			h.note(err)
		} else {
			h.count("booked_" + k.Priority)
		}
	}
	if rate(0.35 * busy) {
		book(core.Booking{Priority: "emergency", Level: []string{"ALS", "BLS"}[h.r.IntN(2)], Reason: "Fall with hip pain", PatientID: pat(), OriginID: home(), DestinationID: hosp()})
	}
	if rate(0.6 * busy) {
		t := now.Add(time.Duration(40+h.r.IntN(90)) * time.Minute)
		book(core.Booking{Priority: "urgent", Level: "BLS", PatientID: pat(), OriginID: hosp(), DestinationID: home(), PickupAt: &t, Reason: "Discharge", WhyAmbulance: "Cannot sit upright after hip surgery"})
	}
	if now.Hour() >= 8 && now.Hour() < 17 && rate(0.6) {
		t := time.Date(now.Year(), now.Month(), now.Day()+1+h.r.IntN(3), 8+h.r.IntN(6), 15*h.r.IntN(4), 0, 0, loc)
		appt := t.Add(75 * time.Minute)
		book(core.Booking{Priority: "scheduled", Level: "BLS", PatientID: pat(), OriginID: home(), DestinationID: hosp(), PickupAt: &t, AppointmentAt: &appt, Reason: "Wound care visit", WhyAmbulance: "Stage 4 pressure wound, cannot sit", Return: &core.ReturnRide{PickupAt: appt.Add(90 * time.Minute), WillCall: true}})
	}
}

// desk does what a dispatcher does on dispatch's own screen.
func (h *host) desk(ctx context.Context, agency string, b *core.Board) {
	who, now := "DSP-"+agency[4:]+"-1", clock()
	quiet := func(err error, codes ...string) {
		var p *core.Problem
		if errors.As(err, &p) && slices.Contains(append(codes, "patient_aboard"), p.Code) {
			return
		}
		h.note(err)
	}
	for _, t := range b.Trips {
		if t.ShiftID == nil && t.Status == "booked" && (t.Priority == "emergency" || t.NeedsRelief) {
			if h.first[t.TripID].IsZero() {
				h.first[t.TripID] = now
			}
			list, err := h.d.Suggest(ctx, agency, t.TripID)
			h.note(err)
			if len(list) > 0 && list[0].OK && list[0].ArriveAt.Sub(now) < 40*time.Minute {
				quiet(h.d.Assign(ctx, agency, who, t.TripID, list[0].ShiftID))
				h.count("emergency_or_relief_assigned")
			} else if now.Sub(h.first[t.TripID]) > 10*time.Minute {
				quiet(h.d.Cancel(ctx, agency, who, t.TripID, "no unit close enough", "Sample County Rescue"))
				h.count("handed_to_outside_help")
			}
		}
		if t.WillCall && (t.Status == "booked" || t.Status == "assigned") {
			if h.ready[t.TripID].IsZero() {
				h.ready[t.TripID] = t.PickupAt.Add(time.Duration(h.r.NormFloat64()*20) * time.Minute)
			}
			if now.After(h.ready[t.TripID]) {
				quiet(h.d.Ready(ctx, agency, who, t.TripID), "not_will_call") // its first leg may have been cancelled a moment ago
				h.count("ready_calls")
			}
		}
		if t.Status == "booked" && t.Priority != "emergency" && !t.NeedsRelief && !t.WillCall && now.Sub(t.PickupAt) > 3*time.Hour {
			quiet(h.d.Cancel(ctx, agency, who, t.TripID, "No unit available", ""))
			h.count("turned_away")
		}
		if (t.Status == "assigned" || t.Status == "enroute") && h.r.Float64() < 0.0004 {
			quiet(h.d.Cancel(ctx, agency, who, t.TripID, "Patient refused", ""))
			h.count("cancelled_by_caller")
		}
	}
	for _, u := range b.Units {
		if u.VehicleOut && h.fixed[u.VehicleID].agency == "" {
			h.fixed[u.VehicleID] = repair{agency, now.Add(time.Duration(2+h.r.IntN(20)) * time.Hour)}
		}
	}
}
