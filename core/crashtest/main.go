// Command crashtest runs thousands of made-up trips through real worker
// programs while killing them, freezing them, crashing the database and
// breaking the outside services. Then it checks every trip and every claim.
//
//	go build -o core ./cmd/core
//	DATABASE_URL=... go run ./crashtest -core ./core -trips 10000 \
//	    -crash-db "pg_ctl -D DATA stop -m immediate; pg_ctl -D DATA -w start"
//
// The database must be empty; this fills it.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

var (
	core     = flag.String("core", "./core", "the built program")
	trips    = flag.Int("trips", 10000, "how many trips")
	workers  = flag.Int("workers", 3, "worker programs at once")
	speed    = flag.Float64("speed", 20000, "how much faster than real time business runs")
	crashDB  = flag.String("crash-db", "", "shell command that crashes the database and starts it again")
	freezers = flag.Int("freezers", 1, "how many workers may be frozen at once")
	broken   = flag.Float64("broken", .04, "share of calls that fail and do nothing")
	limit    = flag.Duration("limit", 25*time.Minute, "give up after this long")
)

func must[T any](v T, err error) T {
	check(err)
	return v
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// again keeps trying while the database is being crashed.
func again(f func() error) error {
	var err error
	for range 200 {
		if err = f(); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

type pool struct {
	mu   sync.Mutex
	cmds []*exec.Cmd
	env  []string
	stop bool
}

func (p *pool) start(i int) {
	c := exec.Command(*core, "work")
	c.Env, c.Stderr = p.env, logFile
	check(c.Start())
	p.cmds[i] = c
	go c.Wait()
}

// do runs f on one worker while nobody else touches the pool.
func (p *pool) do(f func(i int, c *exec.Cmd)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stop {
		i := rand.IntN(len(p.cmds))
		f(i, p.cmds[i])
	}
}

var logFile *os.File

func main() {
	flag.Parse()
	ctx := context.Background()
	dsn := os.Getenv("DATABASE_URL")
	check(flow.Migrate(ctx, dsn))
	s := must(flow.Open(ctx, dsn))
	logFile = must(os.Create("crashtest.log"))

	// The world outside: fails often, and never throws a duplicate away.
	faults := pretend.Faults{Broken: *broken, LostReply: .04, Slow: .01, Stall: 1500 * time.Millisecond}
	house, patients := pretend.NewHouse(faults), pretend.NewPatients(pretend.Faults{Broken: .04, LostReply: .04})
	ln := must(net.Listen("tcp", "127.0.0.1:0"))
	go http.Serve(ln, pretend.Handler(house, patients))

	begin := time.Now()
	day0 := time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC)
	flow.Speed = *speed
	s.Now = func() time.Time {
		return day0.Add(time.Duration(float64(time.Since(time.Unix(begin.Unix(), 0))) * *speed))
	}
	agencies := []string{"alder", "birch", "cedar", "dogwood"}
	made := map[string][]pretend.Made{}
	later := map[string]map[string]any{}
	for i, a := range agencies {
		check(s.AddAgency(ctx, a, strings.ToUpper(a[:1])+a[1:]+" EMS (made up)", "9000000015", flow.ExamplePrices, []string{"IV access"}))
		// One big agency and three small ones.
		n := *trips / 10
		if i == 0 {
			n = *trips - 3*(*trips/10)
		}
		made[a] = pretend.Trips(a, n, uint64(i+11), day0)
		for _, m := range made[a] {
			if m.Later != nil {
				later[a+"/"+m.Trip["trip_id"].(string)] = m.Later
			}
		}
	}

	p := &pool{cmds: make([]*exec.Cmd, *workers), env: append(os.Environ(), "HOUSE_URL=http://"+ln.Addr().String(), "PATIENTS_URL=", "WORKERS=8",
		fmt.Sprintf("CORE_TEST_CLOCK=%s,%d,%g", day0.Format(time.RFC3339), begin.Unix(), *speed), "CORE_TEST_TUNE=5s,1s,1s,2s")}
	for i := range p.cmds {
		p.start(i)
	}

	// Trips arrive while everything is running. One in ten is sent twice.
	var sent atomic.Int64
	send := func(agency, id string, trip map[string]any) {
		raw, _ := json.Marshal(map[string]any{"message_id": id, "trip": trip})
		check(again(func() error { _, err := s.TakeTrip(ctx, agency, raw); return err }))
	}
	arrivals := make(chan func())
	var arriving sync.WaitGroup
	for range 6 {
		arriving.Go(func() {
			for f := range arrivals {
				f()
			}
		})
	}
	go func() {
		// A copy of a trip comes in after everything else, so we know which of
		// the two should be billed.
		for i := range 2 * len(agencies) {
			a, copies := agencies[i%len(agencies)], i >= len(agencies)
			for _, m := range made[a] {
				if (m.Reason == "possible_duplicate") != copies {
					continue
				}
				arrivals <- func() {
					id := m.Trip["trip_id"].(string)
					send(a, "first-"+id, m.Trip)
					if rand.IntN(10) == 0 {
						send(a, "first-"+id, m.Trip)
					}
					sent.Add(1)
				}
			}
		}
		close(arrivals)
	}()

	// The mailroom: finds the papers that can be found.
	stopMail := make(chan struct{})
	mailDone := make(chan struct{})
	go func() {
		defer close(mailDone)
		for {
			for _, a := range agencies {
				ev, err := s.Events(ctx, a, 500)
				if err != nil {
					continue
				}
				for _, raw := range ev {
					var e struct {
						ID, Type, Trip string
					}
					var m map[string]any
					json.Unmarshal(raw, &m)
					e.ID, e.Type, e.Trip = m["event_id"].(string), m["type"].(string), m["trip_id"].(string)
					if t := later[a+"/"+e.Trip]; e.Type == "document.needed" && t != nil {
						send(a, "paper-"+e.Trip, t)
					}
					again(func() error { return s.Ack(ctx, a, e.ID) })
				}
			}
			select {
			case <-stopMail:
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	}()

	// Trouble.
	var kills, freezes, dbCrashes, outages atomic.Int64
	quit := make(chan struct{})
	var trouble sync.WaitGroup
	every := func(low, high time.Duration, f func()) {
		trouble.Go(func() {
			for {
				select {
				case <-quit:
					return
				case <-time.After(low + rand.N(high-low)):
					f()
				}
			}
		})
	}
	every(700*time.Millisecond, 2*time.Second, func() {
		p.do(func(i int, c *exec.Cmd) { c.Process.Kill(); kills.Add(1); p.start(i) })
	})
	freeze := func() {
		// Freeze one long enough for its lease to run out and others to take
		// over, then let it wake up and carry on as if nothing happened.
		var c *exec.Cmd
		p.do(func(i int, x *exec.Cmd) { c = x; c.Process.Signal(syscall.SIGSTOP); freezes.Add(1); p.start(i) })
		if c != nil {
			time.Sleep(7 * time.Second)
			c.Process.Signal(syscall.SIGCONT)
			time.Sleep(2 * time.Second)
			c.Process.Kill()
		}
	}
	for range *freezers {
		every(4*time.Second, 9*time.Second, freeze)
	}
	every(25*time.Second, 35*time.Second, func() {
		house.Off(true)
		outages.Add(1)
		time.Sleep(4 * time.Second)
		house.Off(false)
	})
	if *crashDB != "" {
		every(15*time.Second, 25*time.Second, func() {
			out, err := exec.Command("sh", "-c", *crashDB).CombinedOutput()
			if err != nil {
				fmt.Printf("could not crash the database: %v %s\n", err, out)
			}
			dbCrashes.Add(1)
		})
	}

	moving := func() (n int) {
		for _, a := range agencies {
			var k int
			check(again(func() error {
				return s.In(ctx, a, func(t *flow.Tx) error {
					return t.QueryRow(ctx, "SELECT count(*) FROM trips WHERE agency_id=$1 AND status='moving'", a).Scan(&k)
				})
			}))
			n += k
		}
		return
	}
	// About one claim in 100,000 is lost five times in a row here. Then core asks a
	// person, who says "try again". This is that person; the trip must still end right.
	var again5 int64
	tryAgain := func() {
		for _, a := range agencies {
			var lost []string
			check(again(func() error {
				return s.In(ctx, a, func(t *flow.Tx) error {
					rows, err := t.Query(ctx, "SELECT trip_id FROM tasks WHERE agency_id=$1 AND closed_at IS NULL AND detail LIKE 'The clearinghouse lost this claim %'", a)
					if err != nil {
						return err
					}
					lost, err = pgx.CollectRows(rows, pgx.RowTo[string])
					return err
				})
			}))
			for _, id := range lost {
				if s.Act(ctx, a, id, flow.User{ID: "tester", Name: "Tester", Role: "biller"}, "retry", nil) == nil { // a crash just now: next round
					again5++
				}
			}
		}
	}
	for {
		time.Sleep(5 * time.Second)
		tryAgain()
		left := moving()
		fmt.Printf("%4.0fs  business day %3.0f  %5d arrived  %5d moving  %d kills, %d freezes, %d database crashes, %d outages\n",
			time.Since(begin).Seconds(), s.Now().Sub(day0).Hours()/24, sent.Load(), left, kills.Load(), freezes.Load(), dbCrashes.Load(), outages.Load())
		if sent.Load() == int64(*trips) && left == 0 {
			break
		}
		if time.Since(begin) > *limit {
			fmt.Println("Ran out of time. Checking what there is.")
			break
		}
	}
	close(quit)
	trouble.Wait()
	arriving.Wait()
	close(stopMail)
	<-mailDone
	p.mu.Lock()
	p.stop = true
	for _, c := range p.cmds {
		c.Process.Kill()
	}
	p.mu.Unlock()

	os.Exit(report(ctx, s, made, house, patients, begin, map[string]int64{"worker kills": kills.Load(), "worker freezes": freezes.Load(), "database crashes": dbCrashes.Load(), "clearinghouse outages": outages.Load(), "claims lost five times in a row, that a person sent again": again5}))
}

func report(ctx context.Context, s *flow.Service, made map[string][]pretend.Made, house *pretend.House, patients *pretend.Patients, begin time.Time, harm map[string]int64) int {
	bad := 0
	fail := func(f string, a ...any) {
		if bad++; bad <= 25 {
			fmt.Printf("WRONG: "+f+"\n", a...)
		}
	}
	// 1. Every trip ended where it should, and nothing else reached a person.
	kinds, total, people, wantClaims := map[string]int{}, 0, 0, 0
	want := map[string]int{}
	for a, list := range made {
		for _, m := range list {
			total++
			id := m.Trip["trip_id"].(string)
			st, err := s.Status(ctx, a, id)
			if err != nil {
				fail("%s is lost: %v", id, err)
				continue
			}
			reason := ""
			if st.Waiting != nil {
				reason = st.Waiting.Reason
				people++
			}
			if !m.Right(st.Outcome, reason) {
				fail("%s (%s): %q %q at %s, want %q %q", id, m.Kind, st.Outcome, reason, st.Stage, m.Outcome, m.Reason)
			}
			kinds[m.Outcome+m.Reason]++
			want[a+"/"+id] = m.Payers
			wantClaims += m.Payers
		}
	}
	// 2. The clearinghouse kept every claim it got. No bill may be there twice.
	seen, per, got := map[string]int{}, map[string]int{}, 0
	for _, r := range house.Received() {
		if r.Answer.Status != "accepted" {
			continue
		}
		got++
		seen[r.AgencyID+"/"+r.TripID+"/"+r.Payer.Kind+"/"+r.Payer.MemberID+"/"+r.Kind+"/"+r.Frequency]++
		per[r.AgencyID+"/"+r.TripID]++
	}
	twice := 0
	for k, n := range seen {
		if n > 1 {
			twice++
			fail("billed %d times: %s", n, k)
		}
	}
	for k, n := range want {
		if per[k] != n {
			fail("%s: payers got %d claims, want %d", k, per[k], n)
		}
	}
	// 3. Patient billing never got one message with two meanings, and every
	// balance adds up.
	if patients.Changed > 0 {
		fail("%d balances changed on a retry", patients.Changed)
	}
	for k, b := range patients.Balances() {
		if m := b.Amounts; m.InsurancePaid+m.Adjustment+m.PatientResponsibility != m.Charge {
			fail("%s: the balance does not add up", k)
		}
	}
	// 4. Our own books agree with the clearinghouse's.
	recovered, resent, asked := 0, 0, 0
	for a := range made {
		var n, live, rec, lost, unknown int
		check(s.In(ctx, a, func(t *flow.Tx) error {
			return t.QueryRow(ctx, `SELECT (SELECT count(*) FROM claims WHERE agency_id=$1 AND sent_on IS NOT NULL AND forwarded_from=''), (SELECT count(*) FROM sends WHERE agency_id=$1 AND state='accepted'),
				(SELECT count(*) FROM audit_log WHERE agency_id=$1 AND action='recovered'), (SELECT count(*) FROM sends WHERE agency_id=$1 AND state='not_received'),
				(SELECT count(*) FROM audit_log WHERE agency_id=$1 AND detail->>'note' LIKE 'asked, and it had arrived%')`, a).Scan(&n, &live, &rec, &lost, &unknown)
		}))
		theirs := 0
		for k, v := range per {
			if strings.HasPrefix(k, a+"/") {
				theirs += v
			}
		}
		if live != theirs || n != live {
			fail("%s: our books show %d claims and %d sends, theirs %d", a, n, live, theirs)
		}
		recovered, resent, asked = recovered+rec, resent+lost, asked+unknown
	}

	fmt.Printf("\n%d trips in %s.\n", total, time.Since(begin).Round(time.Second))
	for _, k := range slices.Sorted(func(y func(string) bool) {
		for k := range harm {
			if !y(k) {
				return
			}
		}
	}) {
		fmt.Printf("  %5d %s\n", harm[k], k)
	}
	fmt.Printf("  %5d service calls, %d replies lost on purpose\n", house.Calls, house.Dropped)
	fmt.Printf("  %5d trips picked up after a worker died holding them\n", recovered)
	fmt.Printf("  %5d sends with no clear answer that turned out to have arrived, and were not sent again\n", asked)
	fmt.Printf("  %5d sends that never arrived, and were sent again\n", resent)
	fmt.Printf("  %5d claims accepted by payers, %d expected, %d billed twice\n", got, wantClaims, twice)
	fmt.Printf("  %5d trips finished with no person, %d sent to a person\n", total-people, people)
	for _, k := range slices.Sorted(func(y func(string) bool) {
		for k := range kinds {
			if !y(k) {
				return
			}
		}
	}) {
		fmt.Printf("        %5d %s\n", kinds[k], strings.ReplaceAll(k, "_", " "))
	}
	if bad > 0 {
		fmt.Printf("FAILED: %d things are wrong.\n", bad)
		return 1
	}
	fmt.Println("PASSED: every trip ended where it should, and nothing was billed twice.")
	return 0
}
