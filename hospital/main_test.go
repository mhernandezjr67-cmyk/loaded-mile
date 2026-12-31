package main

import (
	"bufio"
	"context"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/hospital/fake"
	"loadedmile/hospital/hl7"
	"loadedmile/hospital/store"
)

// TestKilled plays a hospital that sends on a socket while the program is killed again and
// again. The hospital sends a message until it is answered, as real ones do. At the end
// every message has to be there once.
func TestKilled(t *testing.T) {
	dsn := os.Getenv("HOSPITAL_TEST_DB")
	if dsn == "" {
		t.Skip("HOSPITAL_TEST_DB is not set")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "hospital")
	if b, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	seal, err := store.KeyFile(filepath.Join(dir, "data", "hospital.key"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fresh(t, dsn)
	s, err := store.Open(ctx, dsn, seal)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	town := fake.Make(5, 10, 40, time.Now().Add(-24*time.Hour), 1)
	for i := range town.Hospitals {
		if err := s.SaveHospital(ctx, &town.Hospitals[i], 0, "test"); err != nil {
			t.Fatal(err)
		}
	}
	free := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	web, line := free(), free()
	var p *exec.Cmd
	var gone chan bool
	start := func() {
		p = exec.Command(bin, "serve", "-addr", web, "-hl7", line)
		p.Env = append(os.Environ(), "HOSPITAL_DB="+dsn, "DATA_DIR="+filepath.Join(dir, "data"), "LM_ACCESS_KEYS=")
		if err := p.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan bool)
		gone = done
		go func(p *exec.Cmd) {
			p.Wait() //nolint:errcheck // it was killed
			close(done)
		}(p)
	}
	start()
	defer func() { p.Process.Kill(); <-gone }() //nolint:errcheck // the test is over
	want := map[string]bool{}
	kills := 0
	var c net.Conn
	var r *bufio.Reader
	drop := func() {
		if c != nil {
			c.Close()
			c = nil
		}
	}
	for i, l := range town.Lines {
		m, _ := hl7.Parse([]byte(l.Text))
		h := m.Head(time.UTC)
		if e := h.Event; e != "A20" {
			want[h.Control] = true
		}
		if i%25 == 24 {
			go func(p *exec.Cmd, after time.Duration) {
				time.Sleep(after)
				p.Process.Kill() //nolint:errcheck // it may be gone
			}(p, time.Duration(rand.IntN(30))*time.Millisecond)
			kills++
		}
		for deadline := time.Now().Add(20 * time.Second); ; {
			if time.Now().After(deadline) {
				t.Fatal("the program does not answer")
			}
			if c == nil {
				if c, err = net.Dial("tcp", line); err != nil {
					c = nil
					select {
					case <-gone:
						start()
					default: // it is still coming up
					}
					time.Sleep(20 * time.Millisecond)
					continue
				}
				r = bufio.NewReader(c)
			}
			c.SetDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck // the read fails
			if hl7.WriteFrame(c, []byte(l.Text)) != nil {
				drop()
				continue
			}
			b, err := hl7.ReadFrame(r)
			if err != nil {
				drop()
				continue
			}
			a, err := hl7.Parse(b)
			if err != nil || a.First("MSA").Get(1) != "AA" || a.First("MSA").Get(2) != h.Control {
				t.Fatalf("%v %s for\n%s", err, b, l.Text)
			}
			break
		}
	}
	drop()
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM hospital.event").Scan(&n); err != nil || n != len(want) {
		t.Fatalf("%d messages are kept, and %d were sent (%v)", n, len(want), err)
	}
	t.Logf("%d messages, %d kills, every message there once", len(want), kills)
}

func fresh(t *testing.T, dsn string) {
	t.Helper()
	out, err := exec.Command("psql", "-q", dsn, "-c", "DROP SCHEMA IF EXISTS hospital CASCADE").CombinedOutput()
	if err != nil {
		t.Skip("psql is needed to empty the test database: " + string(out))
	}
}

func TestSocketStaysHome(t *testing.T) {
	for _, k := range []string{"HL7_CERT", "HL7_CERT_KEY", "HL7_CLIENTS"} {
		t.Setenv(k, "")
	}
	for _, a := range []string{"0.0.0.0:0", ":0", "192.168.1.5:2575"} {
		if l, err := socket(a); err == nil || !strings.Contains(err.Error(), "HL7_CERT") {
			if l != nil {
				l.Close()
			}
			t.Errorf("%s is open to the network: %v", a, err)
		}
	}
	l, err := socket("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
