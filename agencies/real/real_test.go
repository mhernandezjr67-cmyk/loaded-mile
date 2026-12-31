// Package real holds one test: every other part, as it is in this repository, is started
// for real, writes its own setup, gets a new agency from this program, and has to take it.
package real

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
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/agencies/desk"
	"loadedmile/agencies/ojson"
	"loadedmile/agencies/parts"
	"loadedmile/agencies/profile"
)

const key = "a-made-up-key-for-this-test-only"

type part struct {
	name, pkg string
	args      []string
	health    string
	migrate   bool
	// proof reads the part's own database: how many agencies called NEW it has. Empty: starting is the proof.
	proof string
}

var all = []part{
	{"app", ".", []string{"serve", "-addr", "{addr}", "-data", "{data}"}, "/healthz", true, "SELECT count(*) FROM core.agencies WHERE agency_id='NEW'"},
	{"gateway", ".", []string{"serve", "-addr", "{addr}", "-data", "{data}"}, "/healthz", true, ""},
	{"packets", ".", []string{"serve", "-addr", "{addr}", "-data", "{data}"}, "/healthz", false, ""},
	{"collections", ".", []string{"serve", "-addr", "{addr}", "-data", "{data}"}, "/healthz", true, ""},
	{"drugs", ".", []string{"serve", "-addr", "{addr}", "-data", "{data}"}, "/healthz", true, ""},
	{"clients", "./cmd/clients", []string{"serve", "-addr", "{addr}"}, "/healthz", true, "SELECT count(*) FROM clients.agencies WHERE agency_id='NEW' AND name='Sample EMS 5 (made up)' AND closed_through='2026-12-01'"},
	{"facilities", "./cmd/facilities", []string{"serve", "-addr", "{addr}"}, "/healthz", true, "SELECT count(*) FROM facilities.agencies WHERE agency_id='NEW' AND billed_through='2026-12-31'"},
	{"accidents", "./cmd/accidents", []string{"serve", "-addr", "{addr}"}, "/healthz", true, "SELECT count(*) FROM accidents.agencies WHERE agency_id='NEW'"},
	{"costs", "./cmd/costs", []string{"serve", "-addr", "{addr}"}, "/healthz", true, "SELECT count(*) FROM costs.agencies WHERE agency_id='NEW'"},
	{"orders", "./cmd/orders", []string{"serve", "-addr", "{addr}"}, "/healthz", true, "SELECT count(*) FROM orders.agencies WHERE agency_id='NEW' AND name='Sample EMS 5 (made up)' AND dispatcher=''"},
}

type running struct {
	cmd *exec.Cmd
	out *bytes.Buffer
}

func (r *running) stop() {
	r.cmd.Process.Signal(os.Interrupt) //nolint:errcheck // it may be gone
	done := make(chan struct{})
	go func() { r.cmd.Wait(); close(done) }() //nolint:errcheck // stopped on purpose
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		r.cmd.Process.Kill() //nolint:errcheck // it may be gone
		<-done
	}
}

// free finds a run of ports, because app takes five in a row.
func free(t *testing.T) string {
	for range 50 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		n := l.Addr().(*net.TCPAddr).Port
		l.Close() //nolint:errcheck // only its number was needed
		ok := n < 65000
		for i := 1; i < 6 && ok; i++ {
			m, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", n+i))
			if ok = err == nil; ok {
				m.Close() //nolint:errcheck // only tried
			}
		}
		if ok {
			return fmt.Sprintf("127.0.0.1:%d", n)
		}
	}
	t.Fatal("no free ports")
	return ""
}

func TestRealParts(t *testing.T) {
	admin := os.Getenv("REAL_PARTS_ADMIN_URL")
	if admin == "" {
		t.Skip("set REAL_PARTS_ADMIN_URL to a login that may create databases, to try this with every real part")
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	ctx, dir := context.Background(), t.TempDir()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx) //nolint:errcheck // the test is over
	cfg := c.Config()
	base := func(db string) string {
		u := strings.Split(admin, "?")
		i := strings.LastIndex(u[0], "/")
		u[0] = u[0][:i+1] + db
		return strings.Join(u, "?")
	}
	_ = cfg
	fresh := func(name string) string {
		db := "real_" + name + "_test"
		for _, q := range []string{"DROP DATABASE IF EXISTS " + db + " WITH (FORCE)", "CREATE DATABASE " + db} {
			if _, err := c.Exec(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { c.Exec(ctx, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)") }) //nolint:errcheck // cleaning up
		return base(db)
	}
	build := func(name, pkg string) string {
		exe := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", exe, pkg)
		cmd.Dir = filepath.Join(repo, name)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s does not build: %v\n%s", name, err, out)
		}
		return exe
	}
	fill := func(l []string, addr, data string) (out []string) {
		for _, a := range l {
			out = append(out, strings.NewReplacer("{addr}", addr, "{data}", data).Replace(a))
		}
		return
	}
	env := func(dsn, data, addr string) []string {
		return append(os.Environ(), "DATABASE_URL="+dsn, "DATA_DIR="+data, "ADDR="+addr, "LM_TEST=1", "LM_CLIENTS_KEY="+key, "LM_FACILITIES_KEY="+key, "LM_ACCIDENTS_KEY="+key, "LM_COSTS_KEY="+key, "LM_ORDERS_KEY="+key, "LM_ACCESS_KEYS=")
	}
	start := func(p part, exe, dsn, data, addr string) *running {
		t.Helper()
		r := &running{cmd: exec.Command(exe, fill(p.args, addr, data)...), out: &bytes.Buffer{}}
		r.cmd.Env, r.cmd.Stdout, r.cmd.Stderr, r.cmd.Dir = env(dsn, data, addr), r.out, r.out, filepath.Join(repo, p.name)
		if err := r.cmd.Start(); err != nil {
			t.Fatal(p.name, err)
		}
		for range 600 {
			if resp, err := http.Get("http://" + addr + p.health); err == nil {
				io.Copy(io.Discard, resp.Body) //nolint:errcheck // only its status counts
				resp.Body.Close()              //nolint:errcheck // read
				if resp.StatusCode == 200 {
					return r
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		r.stop()
		t.Fatalf("%s does not get well:\n%.3000s", p.name, r.out)
		return nil
	}

	type place struct {
		part
		exe, dsn, data, addr string
		run                  *running
	}
	var places []*place
	var targets []*parts.Target
	before := map[string]ojson.Value{}
	for _, p := range all {
		x := &place{part: p, exe: build(p.name, p.pkg), dsn: fresh(p.name), data: filepath.Join(dir, p.name+"-data"), addr: free(t)}
		if err := os.MkdirAll(x.data, 0o700); err != nil {
			t.Fatal(err)
		}
		if p.migrate {
			args := []string{"migrate"}
			if p.name == "app" {
				args = append(args, "-data", x.data)
			}
			cmd := exec.Command(x.exe, args...)
			cmd.Env, cmd.Dir = env(x.dsn, x.data, x.addr), filepath.Join(repo, p.name)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s migrate: %v\n%s", p.name, err, out)
			}
		}
		x.run = start(p, x.exe, x.dsn, x.data, x.addr)
		places = append(places, x)
		t.Logf("%s runs, with a setup of its own", p.name)
	}
	defer func() {
		for _, x := range places {
			if x.run != nil {
				x.run.stop()
			}
		}
	}()
	// coverage is a file and a command.
	cov := filepath.Join(dir, "coverage-setup.json")
	raw, err := os.ReadFile(filepath.Join(repo, "coverage/testdata/setup.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cov, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, s := range parts.Specs {
		n := &parts.Target{Spec: s, Now: time.Now, HTTP: http.DefaultClient}
		for _, x := range places {
			if x.name == s.Name && s.Web {
				n.URL, n.Pass = "http://"+x.addr, key
			} else if x.name == s.Name {
				n.File = filepath.Join(x.data, "setup.json")
			}
		}
		if s.Name == "coverage" {
			n.File = cov
		}
		if !s.Web {
			b, err := os.ReadFile(n.File)
			if err != nil {
				t.Fatalf("%s wrote no setup: %v", s.Name, err)
			}
			if before[s.Name], err = ojson.Parse(b); err != nil {
				t.Fatal(err)
			}
		}
		targets = append(targets, n)
	}

	// Two people start an agency.
	dsn := fresh("agencies")
	if err := desk.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	s, err := desk.Open(ctx, dsn, time.Now, targets)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	office := map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}
	one, two := &desk.Who{ID: "1", Name: "One", May: office}, &desk.Who{ID: "2", Name: "Two", May: office}
	p := profile.Sample("NEW", 5)
	p.KeepsDrugs = true
	n, err := s.Save(ctx, one, p, 0, "A new contract")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Decide(ctx, two, "NEW", n, true); err != nil {
		t.Fatal(err)
	}
	if wrote, err := s.Round(ctx); err != nil || wrote != len(parts.Specs) {
		t.Fatalf("%d of %d parts were written: %v", wrote, len(parts.Specs), err)
	}
	v, err := s.One(ctx, one, "NEW")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range v.Parts {
		if x.State != "written" || len(x.Differences) > 0 {
			t.Errorf("%s: %+v", x.Name, x)
		}
	}
	// Nothing else in any file has changed.
	for _, n := range targets {
		if n.Web {
			continue
		}
		b, err := os.ReadFile(n.File)
		if err != nil {
			t.Fatal(err)
		}
		now, err := ojson.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		l := now.(*ojson.Object).Vals["agencies"].(*ojson.List)
		l.Items = slices.DeleteFunc(l.Items, func(v ojson.Value) bool { return v.(*ojson.Object).Vals["agency_id"] == "NEW" })
		if !ojson.Same(before[n.Name], now) {
			t.Errorf("%s: something else in its setup changed", n.Name)
		}
	}
	// Every part starts again with the new agency.
	for _, x := range places {
		x.run.stop()
		x.run = start(x.part, x.exe, x.dsn, x.data, x.addr)
		if x.proof != "" {
			d, err := pgx.Connect(ctx, x.dsn)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			err = d.QueryRow(ctx, x.proof).Scan(&n)
			d.Close(ctx) //nolint:errcheck // read
			if err != nil || n != 1 {
				t.Errorf("%s started again, and has %d agencies called NEW (%v)", x.name, n, err)
			}
		}
		t.Logf("%s started again with the new agency", x.name)
	}
	// coverage reads its file when it starts, and answers questions only for agencies in it.
	os.Setenv("COVERAGE_PRETEND_PASSWORD", "made-up") //nolint:errcheck // for the test's own children
	question, err := os.ReadFile(filepath.Join(repo, "coverage/testdata/question.json"))
	if err != nil {
		t.Fatal(err)
	}
	covData := filepath.Join(dir, "coverage-data")
	os.MkdirAll(covData, 0o700) //nolint:errcheck // the program says so if it is missing
	covAddr := free(t)
	r := start(part{name: "coverage", args: []string{"serve", "-setup", cov, "-data", "{data}", "-addr", "{addr}"}, health: "/healthz"}, build("coverage", "./cmd/coverage"), "", covData, covAddr)
	defer r.stop()
	for id, known := range map[string]bool{"NEW": true, "NOBODY": false} {
		ask := map[string]any{}
		if err := json.Unmarshal(question, &ask); err != nil {
			t.Fatal(err)
		}
		ask["agency_id"] = id
		b, _ := json.Marshal(ask)
		resp, err := http.Post("http://"+covAddr+"/eligibility", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		resp.Body.Close() //nolint:errcheck // read
		if refused := strings.Contains(string(out), "agency"); refused == known && resp.StatusCode >= 400 || !known && resp.StatusCode == 200 {
			t.Errorf("coverage answers %d for %s: %s", resp.StatusCode, id, out)
		}
		t.Logf("coverage on %s: %d %.160s", id, resp.StatusCode, out)
	}
	// What a person has to do by hand works as the page says.
	for _, st := range parts.Steps(p) {
		switch st.ID {
		case "intake":
			f := filepath.Join(dir, "NEW.json")
			if err := os.WriteFile(f, []byte(st.File), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(build("intake", "."), "setup", f)
			cmd.Env = env(fresh("intake"), dir, "")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("intake does not take its file: %v\n%s", err, out)
			}
		case "state":
			data := filepath.Join(dir, "state-data")
			os.MkdirAll(data, 0o700) //nolint:errcheck // the command says so if it is missing
			cmd := exec.Command(build("state", "."), "agency", "NEW", p.Name)
			cmd.Env = env(fresh("state"), data, "")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("state does not take the agency: %v\n%s", err, out)
			}
		}
	}
}
