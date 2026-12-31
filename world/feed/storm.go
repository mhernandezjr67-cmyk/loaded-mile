package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"loadedmile/world"
)

// Bad days for the joined program: it is killed in the middle of its work, the
// database falls over, and the lines to the clearinghouse and to the payers are
// cut, or dead for days. All of it comes from the seed, except where exactly a
// kill lands, because that depends on how fast the computer is.

// stormScore is what the program had to go through.
type stormScore struct {
	Kills    int `json:"times_the_program_was_killed"`
	Falls    int `json:"times_the_database_fell_over"`
	DeadDays int `json:"days_without_the_clearinghouse"`
	DeadWeb  int `json:"days_without_the_payers_website"`
	Cuts     int `json:"connections_cut_in_the_middle"`
	Turned   int `json:"connections_turned_away"`
}

// wire is a line between two programs on this computer that can fail.
type wire struct {
	l  net.Listener
	to string

	mu     sync.Mutex
	dead   bool
	cut    func(n int) int64 // for the nth connection of the day: bytes until it breaks, 0 for a good one
	n      int
	cuts   int
	turned int
}

func newWire(to string) (*wire, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	w := &wire{l: l, to: to}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go w.carry(c)
		}
	}()
	return w, nil
}

func (w *wire) port() int { return w.l.Addr().(*net.TCPAddr).Port }

func (w *wire) day(dead bool, cut func(int) int64) {
	w.mu.Lock()
	w.dead, w.cut, w.n = dead, cut, 0
	w.mu.Unlock()
}

func (w *wire) carry(c net.Conn) {
	defer c.Close()
	w.mu.Lock()
	w.n++
	dead, left := w.dead, int64(0)
	if w.cut != nil {
		left = w.cut(w.n)
	}
	if dead {
		w.turned++
	}
	w.mu.Unlock()
	if dead {
		return
	}
	far, err := net.Dial("tcp", w.to)
	if err != nil {
		return
	}
	defer far.Close()
	b := &budget{left: left, on: left > 0}
	done := make(chan bool, 2)
	pass := func(to, from net.Conn) {
		buf := make([]byte, 16<<10)
		for {
			n, err := from.Read(buf)
			n, broke := b.take(n)
			if n > 0 {
				if _, e := to.Write(buf[:n]); e != nil {
					err = e
				}
			}
			if broke {
				w.mu.Lock()
				w.cuts++
				w.mu.Unlock()
			}
			if broke || err != nil {
				if err == io.EOF { // the other direction may still have something to say
					if t, ok := to.(*net.TCPConn); ok {
						t.CloseWrite()
					}
				}
				done <- broke || err != io.EOF
				return
			}
		}
	}
	go pass(far, c)
	go pass(c, far)
	if !<-done {
		<-done
	}
}

// budget is how many bytes a line still carries, both ways together.
type budget struct {
	mu   sync.Mutex
	on   bool
	left int64
}

func (b *budget) take(n int) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.on || n == 0 {
		return n, false
	}
	if int64(n) < b.left {
		b.left -= int64(n)
		return n, false
	}
	n, b.left = int(b.left), 0
	return n, true
}

// program is the joined program as a process of its own.
type program struct {
	bin, config, dir string
	log              *os.File
	c                *exec.Cmd
	gone             chan error
}

func (p *program) start() error {
	p.c = exec.Command(p.bin, "serve", "-config", p.config)
	p.c.Dir, p.c.Env, p.c.Stdout, p.c.Stderr = p.dir, append(os.Environ(), "LM_APP_CLEARINGHOUSE_PASSWORD=made-up-password"), p.log, p.log
	if err := p.c.Start(); err != nil {
		return err
	}
	c, gone := p.c, make(chan error, 1)
	p.gone = gone
	go func() { gone <- c.Wait() }()
	return nil
}

// kill ends it the way a power cut does. Nothing gets a chance to tidy up.
func (p *program) kill() {
	p.c.Process.Kill()
	<-p.gone
}

func (p *program) stop() {
	p.c.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.gone:
	case <-time.After(20 * time.Second):
		p.c.Process.Kill()
	}
}

// storm decides what goes wrong on which day.
type storm struct {
	s          *stormScore
	seed       uint64
	house, web *wire
	db         *database
	deadHouse  int // days it is still down
}

func (s *storm) morning(day string) {
	d := world.Roll(s.seed, "storm", day)
	if s.deadHouse == 0 && d.Chance(400) {
		s.deadHouse = d.Between(1, 4)
	}
	s.house.day(s.deadHouse > 0, cuts(world.Roll(s.seed, "clearinghouse line", day), 1500, 400_000))
	if s.deadHouse > 0 {
		s.deadHouse--
		s.s.DeadDays++
	}
	dead := d.Chance(400)
	if dead {
		s.s.DeadWeb++
	}
	s.web.day(dead, cuts(world.Roll(s.seed, "payers line", day), 500, 20_000))
}

// dark is whether a line is dead today.
func (s *storm) dark() bool { return s.house.isDead() || s.web.isDead() }

func (w *wire) isDead() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dead
}

// cuts breaks some of a day's connections after some bytes.
func cuts(d *world.Dice, chance int, most int) func(int) int64 {
	return func(int) int64 {
		if !d.Chance(chance) {
			return 0
		}
		return int64(d.Between(1, d.Between(2, most)))
	}
}

// hour is after how long the program is killed, and whether the database goes
// down with it. Zero: a quiet hour.
func (s *storm) hour(now time.Time) (after time.Duration, database bool) {
	d := world.Roll(s.seed, "power", now.Format(time.RFC3339))
	if !d.Chance(2000) {
		return 0, false
	}
	return time.Duration(d.Between(1, d.Between(2, 1500))) * time.Millisecond, d.Chance(2000)
}

// fall ends the database at once, and starts it again from what it had saved.
func (d *database) fall() error {
	if err := d.run("pg_ctl", "-D", d.dir+"/data", "-m", "immediate", "-w", "stop"); err != nil {
		return fmt.Errorf("the database would not fall: %w", err)
	}
	return d.up("on")
}
