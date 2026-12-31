// Command crashtest runs patient billing for thousands of made-up patients over
// many months of business, while killing and freezing the programs and crashing the
// database. The patients use the real website. Then audit.go checks every bill
// from the tables alone.
//
//	DATABASE_URL=... go run ./crashtest -bin ./patientbilling -patients 5000 \
//	    -crash-db "pg_ctl -D DATA stop -m immediate; pg_ctl -D DATA -w start"
//
// The database must be empty.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"loadedmile/patients/internal/bill"
)

var (
	bin      = flag.String("bin", "./patientbilling", "the built program")
	patients = flag.Int("patients", 5000, "how many patients")
	servers  = flag.Int("servers", 3, "programs at once")
	speed    = flag.Float64("speed", 86400, "how much faster than real time business runs. 86400 is a day a second")
	crashDB  = flag.String("crash-db", "", "shell command that crashes the database and starts it again")
	freezers = flag.Int("freezers", 2, "how many programs may be frozen at once")
	calm     = flag.Bool("calm", false, "crash nothing, to see what the test does by itself")
	limit    = flag.Duration("limit", 9*time.Minute, "give up after this long")
)

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func must[T any](v T, err error) T { check(err); return v }

// again keeps trying while the database is being crashed.
func again(f func() error) (err error) {
	for range 300 {
		if err = f(); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

// pool is the running programs, each on a port of its own.
type pool struct {
	mu    sync.Mutex
	cmds  []*exec.Cmd
	ports []string
	env   []string
	stop  bool
	log   *os.File
}

func (p *pool) start(i int) {
	l := must(net.Listen("tcp", "127.0.0.1:0")) // a frozen program still holds its old port
	at := l.Addr().String()
	l.Close()
	c := exec.Command(*bin, "serve")
	c.Env, c.Stderr = append(p.env, "LISTEN="+at), p.log
	check(c.Start())
	p.cmds[i], p.ports[i] = c, at
	go c.Wait()
}

func (p *pool) do(f func(i int, c *exec.Cmd)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stop {
		i := rand.IntN(len(p.cmds))
		f(i, p.cmds[i])
	}
}

func (p *pool) at() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return "http://" + p.ports[rand.IntN(len(p.ports))]
}

var (
	servs = &pool{}
	web   = &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	keys  = map[string]string{}
	lost  atomic.Int64 // answers that never came back
)

// api calls the JSON interface. ok is false when we cannot know what happened.
func api(agency, method, path string, body any) (status int, out []byte, ok bool) {
	raw, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, servs.at()+path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+keys[agency])
	res, err := web.Do(r)
	if err != nil {
		lost.Add(1)
		return 0, nil, false
	}
	defer res.Body.Close()
	out, err = io.ReadAll(res.Body)
	return res.StatusCode, out, err == nil && res.StatusCode < 500
}

func main() {
	flag.Parse()
	ctx := context.Background()
	dsn := os.Getenv("DATABASE_URL")
	check(bill.Migrate(ctx, dsn))
	s := must(bill.Open(ctx, dsn, "http://localhost"))
	begin := time.Now()
	day0 := time.Date(2026, 1, 5, 14, 0, 0, 0, time.UTC)
	s.Now = func() time.Time {
		return day0.Add(time.Duration(float64(time.Since(time.Unix(begin.Unix(), 0))) * *speed))
	}
	agencies := []string{"alder", "birch", "cedar"}
	for _, a := range agencies {
		must(s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, phone, address) VALUES ($1,$2,'555-010-0142','100 Example Road')", a, strings.ToUpper(a[:1])+a[1:]+" EMS (made up)"))
		keys[a] = must(s.AddKey(ctx, a, "crash test"))
	}
	asker := bill.Staff{Name: "Bea", Role: "biller"}
	decider := bill.Staff{Name: "Ann", Role: "approver"}
	for who, role := range map[*bill.Staff]string{&asker: "biller", &decider: "approver"} {
		who.ID, _, _ = s.AddStaff(ctx, role+"@example.com", who.Name, "made up password", nil)
	}

	servs.env = append(os.Environ(), "SITE_URL=http://localhost", fmt.Sprintf("PATIENTS_TEST_CLOCK=%s,%d,%g", day0.Format(time.RFC3339), begin.Unix(), *speed))
	servs.log = must(os.Create("crashtest.log"))
	servs.cmds, servs.ports = make([]*exec.Cmd, *servers), make([]string, *servers)
	for i := range servs.cmds {
		servs.start(i)
	}

	t := &town{s: s, asker: asker, decider: decider, people: map[string]*person{}, count: map[string]int{}, last: map[string]map[string]seen{}, houses: map[string][]*person{}}
	for i := range *patients {
		t.add(agencies[i%len(agencies)], i)
	}

	// Trouble.
	var kills, freezes, dbCrashes atomic.Int64
	quit := make(chan struct{})
	var trouble sync.WaitGroup
	every := func(low, high time.Duration, f func()) {
		if *calm {
			return
		}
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
		servs.do(func(i int, c *exec.Cmd) { c.Process.Kill(); kills.Add(1); servs.start(i) })
	})
	for range *freezers {
		every(2*time.Second, 5*time.Second, func() {
			// Freeze one for days of business, let the others carry on, then wake it.
			var c *exec.Cmd
			servs.do(func(i int, x *exec.Cmd) { c = x; c.Process.Signal(syscall.SIGSTOP); freezes.Add(1); servs.start(i) })
			if c != nil {
				time.Sleep(4 * time.Second)
				c.Process.Signal(syscall.SIGCONT)
				time.Sleep(2 * time.Second)
				c.Process.Kill()
			}
		})
	}
	if *crashDB != "" {
		every(12*time.Second, 20*time.Second, func() {
			if out, err := exec.Command("sh", "-c", *crashDB).CombinedOutput(); err != nil {
				fmt.Printf("could not crash the database: %v %s\n", err, out)
			}
			dbCrashes.Add(1)
		})
	}

	for tick := 0; ; tick++ {
		left, err := t.round(ctx, agencies)
		if tick%10 == 0 && err == nil {
			fmt.Printf("%4.0fs  business day %3.0f  %5d patients left  %d kills, %d freezes, %d database crashes, %d lost answers\n",
				time.Since(begin).Seconds(), s.Now().Sub(day0).Hours()/24, left, kills.Load(), freezes.Load(), dbCrashes.Load(), lost.Load())
		}
		if err == nil && left == 0 {
			break
		}
		if time.Since(begin) > *limit {
			fmt.Println("out of time")
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	close(quit)
	trouble.Wait()
	time.Sleep(3 * time.Second) // let the last notices go out
	servs.mu.Lock()
	servs.stop = true
	for _, c := range servs.cmds {
		c.Process.Signal(syscall.SIGTERM)
	}
	servs.mu.Unlock()
	time.Sleep(time.Second)
	fmt.Printf("\n%d patients in %s: %d kills, %d freezes, %d database crashes, %d answers lost on the way.\n", *patients, time.Since(begin).Round(time.Second), kills.Load(), freezes.Load(), dbCrashes.Load(), lost.Load())
	os.Exit(audit(ctx, dsn, agencies, t))
}

// form sends one page of the patient website, signing in first. The answer is the
// word at the end of the thank-you address, or the error shown.
func (p *person) form(page string, v url.Values) (done, sure bool) {
	at := servs.at()
	post := func(to string, v url.Values, cookie string) (*http.Response, error) {
		r, _ := http.NewRequest("POST", at+to, strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		res, err := web.Do(r)
		if err != nil {
			lost.Add(1)
			return nil, err
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res, nil
	}
	res, err := post("/", url.Values{"code": {p.code}, "birth": {p.birth}}, "")
	if err != nil || res.StatusCode != http.StatusSeeOther {
		return false, false
	}
	cookie := strings.Split(res.Header.Get("Set-Cookie"), ";")[0]
	res, err = post("/bill/"+page, v, cookie)
	if err != nil || res.StatusCode >= 500 || res.StatusCode == http.StatusSeeOther && !strings.Contains(res.Header.Get("Location"), "done=") {
		return false, false // the session may have run out: a day passes every second
	}
	return res.StatusCode == http.StatusSeeOther, true
}
