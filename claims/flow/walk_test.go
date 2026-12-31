package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/oa"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

var errCrash = errors.New("the computer stopped")

// badDay is a clearinghouse with a bad connection. It answers when it likes.
type badDay struct {
	r     *rand.Rand
	house *pretend.House
	fault int // what happens to the next upload

	inbox   map[string][]byte // arrived, not answered yet
	waiting []pretend.File    // answered, not to be seen yet
	out     []pretend.File
	lost    map[string]bool   // files that never arrived
	seen    map[string]int    // how often a claim arrived as a first claim, after the payer had it
	taken   map[string]string // claims a payer accepted, as they were
	halves  int               // replies that were first seen half written
}

func (d *badDay) Put(name string, body []byte) error {
	switch fault := d.fault; fault {
	case 1, 2, 3, 4, 5:
		d.fault = 0
		if fault != 2 && fault != 4 {
			d.lost[name] = true
		} else {
			d.inbox[name] = body
		}
		switch fault {
		case 1:
			return errors.New("connection refused") // surely not arrived
		case 2, 3:
			return fmt.Errorf("timeout: %w", oa.ErrUnsure)
		case 4:
			panic(errCrash)
		}
		return nil // and dropped on the way, with nobody told
	}
	d.inbox[name] = body
	return nil
}

func (d *badDay) List() ([]oa.Remote, error) {
	if d.r.IntN(12) == 0 {
		return nil, errors.New("no answer")
	}
	l := []oa.Remote{}
	for _, f := range d.out {
		l = append(l, oa.Remote{Name: f.Name, Size: int64(len(f.Body))})
	}
	return l, nil
}

func (d *badDay) Get(x oa.Remote) ([]byte, error) {
	if d.r.IntN(20) == 0 {
		return nil, errors.New("broken off")
	}
	for _, f := range d.out {
		if f.Name == x.Name {
			return f.Body, nil
		}
	}
	return nil, errors.New("gone")
}

// work lets the clearinghouse and the payers answer what arrived.
func (d *badDay) work() {
	names := []string{}
	for n := range d.inbox {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		came := map[string]string{} // each claim as it came
		for _, set := range strings.Split(string(d.inbox[n]), "~ST*")[1:] {
			_, claim, _ := strings.Cut(set, "~CLM*")
			id, _, _ := strings.Cut(claim, "*")
			came[id], _, _ = strings.Cut(claim, "~SE*")
			if was := d.taken[id]; was != "" && (was == came[id] || !strings.Contains(claim, ":B:7*")) {
				d.seen[n+" "+id]++
			}
		}
		for _, f := range d.house.Answer(n, d.inbox[n]) {
			if rep, err := x12.Read(f.Name, f.Body); err == nil {
				for _, o := range rep.Outcomes {
					if rep.Kind == "277CA" && rep.From == x12.FromPayer && o.Status == x12.Accepted {
						d.taken[o.ClaimID] = came[o.ClaimID]
					}
				}
			}
			d.waiting = append(d.waiting, f)
		}
		delete(d.inbox, n)
	}
	late := []pretend.File{}
	for _, f := range d.waiting {
		switch i := slices.IndexFunc(d.out, func(x pretend.File) bool { return x.Name == f.Name }); {
		case d.r.IntN(3) == 0:
			late = append(late, f)
		case i >= 0:
			d.out[i] = f
		case d.r.IntN(5) == 0: // the clearinghouse is still writing it
			d.out = append(d.out, pretend.File{Name: f.Name, Body: f.Body[:d.r.IntN(len(f.Body))]})
			late = append(late, f)
			d.halves++
		default:
			d.out = append(d.out, f)
		}
	}
	if d.r.IntN(15) == 0 { // something that is none of ours
		junk := []string{"", "ISA*", "\x00\xff\xfe", "Dear customer, we are closed on Friday."}
		name := []string{"NOTICE_%d.txt", "%d_EDI_STATUS_20270101.txt", "FS_HCFA_%d_IN_C.txt", "%d_EDI_STATUS_HCFA_20270101.277", "%d_x_999.999"}[d.r.IntN(5)]
		d.out = append(d.out, pretend.File{Name: fmt.Sprintf(name, 900000+len(d.out)), Body: []byte(junk[d.r.IntN(len(junk))])})
	}
	d.waiting = late
}

// Months of bad luck: uploads that fail in every way, a computer that stops in the
// middle, late replies, wrong records and people who put things right. No claim may
// reach a payer twice, none may be forgotten, and the state file always opens.
func TestBadLuck(t *testing.T) {
	seeds := 60
	if n, err := strconv.Atoi(os.Getenv("BAD_LUCK")); err == nil {
		seeds = n // BAD_LUCK=5000 go test -run TestBadLuck ./flow
	}
	stops, crashes, halves := 0, 0, 0
	for seed := range seeds {
		r := rand.New(rand.NewPCG(uint64(seed), 1))
		clock := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
		now := func() time.Time { return clock }
		house := &pretend.House{User: "pretend", Members: sample.Members(), Refuse: map[string]*pretend.Refusal{}, SilentOn: map[string]bool{}, Now: now}
		box := &badDay{r: r, house: house, inbox: map[string][]byte{}, lost: map[string]bool{}, seen: map[string]int{}, taken: map[string]string{}}
		path := filepath.Join(t.TempDir(), "state.json")
		var run *Runner
		open := func() {
			st, err := OpenStore(path)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			run = &Runner{Store: st, Box: box, Test: true, Now: now, FirstClaims: seed % 4, Sender: x12.Sender{ID: "PRETENDBILL", Name: "Pretend Billing", ContactName: "Pat Example", ContactPhone: "5555550100"}}
		}
		open()
		log := []string{}
		say := func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }
		// do runs one step of the program. A crash leaves the lock behind, as a real one does.
		do := func(what string, f func() error) {
			defer func() {
				if e := recover(); e != nil {
					if e != errCrash {
						panic(e)
					}
					crashes++
					say("%s: crash", what)
					run.Store.Close()
					open()
				}
			}()
			err := f()
			say("%s: %v", what, err)
		}
		right := sample.WithEligibility() // the record as the payers have it
		for i := range right.Trips {
			if right.Trips[i].TripID == "2003" {
				right.Trips[i].Patient.BirthDate = "1951-01-22"
			}
		}
		today := func() *engine.Batch {
			raw, _ := json.Marshal(right)
			b := &engine.Batch{}
			_ = json.Unmarshal(raw, b)
			for i := range b.Trips {
				if x := &b.Trips[i]; r.IntN(4) == 0 {
					x.Patient.FirstName = []string{"Wrong", x.Patient.FirstName}[r.IntN(2)]
					if r.IntN(3) == 0 {
						x.Necessity.Reason = ""
					}
				}
			}
			if r.IntN(3) == 0 {
				b.Trips = b.Trips[:1+r.IntN(len(b.Trips))]
			}
			return b
		}
		// honest is a person who asks the clearinghouse before saying a file never came.
		honest := func(b *engine.Batch) {
			ids := []string{}
			for id := range run.Store.Claims {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			for _, id := range ids {
				rec := run.Store.Claims[id]
				if rec == nil || len(rec.Attempts) == 0 {
					continue
				}
				name := rec.last().FileName
				if box.lost[name] {
					do("file never came "+name, func() error { _, err := run.ReleaseFile(b, name); return err })
				}
				if rec = run.Store.Claims[id]; rec != nil && rec.Status == NeedsPerson {
					stops++
					do("release "+id, func() error { _, err := run.Release(b, id, box.lost[rec.last().FileName]); return err })
				}
			}
		}
		for range 25 + r.IntN(40) {
			switch r.IntN(8) {
			case 0, 1:
				do("send", func() error { _, err := run.Send(today()); return err })
			case 2, 3:
				box.work()
				do("poll", func() error { _, err := run.Poll(today()); return err })
			case 4:
				clock = clock.Add(time.Duration(1+r.IntN(60)) * time.Hour)
			case 5:
				box.fault = 1 + r.IntN(5)
			case 6:
				honest(today())
			case 7:
				run.Store.Close()
				open()
			}
		}
		// The weather clears and the records are right.
		box.fault = 0
		clean := func() *engine.Batch {
			raw, _ := json.Marshal(right)
			b := &engine.Batch{}
			_ = json.Unmarshal(raw, b)
			return b
		}
		for range 12 {
			clock = clock.Add(30 * time.Hour)
			do("send", func() error { _, err := run.Send(clean()); return err })
			box.work()
			do("poll", func() error { _, err := run.Poll(clean()); return err })
			honest(clean())
		}
		bad := func(f string, a ...any) {
			t.Fatalf("seed %d: %s\n%s", seed, fmt.Sprintf(f, a...), strings.Join(log, "\n"))
		}
		halves += box.halves
		if len(box.seen) > 0 {
			bad("a payer got a claim twice: %v", box.seen)
		}
		for _, x := range clean().Check().Results {
			if x.Claim == nil {
				continue
			}
			rec := run.Store.Claims[x.ClaimID]
			if rec == nil {
				bad("trip %s was forgotten", x.TripID)
			}
			if rec.Status != PayerTook {
				told := []string{}
				for _, a := range rec.Attempts {
					told = append(told, fmt.Sprintf("%s lost=%t file=%q %+v", a.FileName, box.lost[a.FileName], run.Store.Files[a.FileName].FileID, a.Answers))
				}
				bad("trip %s ended as %s: %s\n%s\nearly %v", x.TripID, rec.Status, rec.Reason, strings.Join(told, "\n"), run.Store.Early)
			}
		}
		before, _ := json.Marshal(run.Store.State)
		run.Store.Close()
		open()
		after, _ := json.Marshal(run.Store.State)
		var a, b any
		_ = json.Unmarshal(before, &a)
		_ = json.Unmarshal(after, &b)
		if !reflect.DeepEqual(a, b) {
			bad("the state file does not hold what was in memory")
		}
		run.Store.Close()
	}
	if seeds >= 60 && (stops == 0 || crashes == 0 || halves == 0) {
		t.Errorf("%d stops, %d crashes and %d half replies: the luck was not bad enough", stops, crashes, halves)
	}
	t.Logf("%d stops for a person, %d crashes, %d half replies", stops, crashes, halves)
}
