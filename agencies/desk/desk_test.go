package desk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/agencies/parts"
	"loadedmile/agencies/profile"
	"loadedmile/agencies/scratch"
)

type bench struct {
	*testing.T
	ctx                  context.Context
	s                    *Service
	mu                   sync.Mutex
	now                  time.Time
	dir                  string
	one, two, alex, look *Who
}

func (b *bench) ok(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func (b *bench) no(err error, code string) {
	b.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Code != code {
		b.Fatalf("got %v, wanted the refusal %q", err, code)
	}
}

func (b *bench) later(d time.Duration) { b.mu.Lock(); b.now = b.now.Add(d); b.mu.Unlock() }

func start(t *testing.T, names ...string) *bench {
	b := &bench{T: t, ctx: context.Background(), now: time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC), dir: t.TempDir()}
	dsn := scratch.DB(t)
	for range 2 {
		b.ok(Migrate(b.ctx, dsn))
	}
	clock := func() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.now }
	var l []*parts.Target
	for _, s := range parts.Specs {
		if slices.Contains(names, s.Name) {
			f := filepath.Join(b.dir, s.Name+".json")
			b.ok(os.WriteFile(f, []byte(`{"made_up_data": true, "agencies": []}`), 0o600))
			l = append(l, &parts.Target{Spec: s, File: f, Now: time.Now})
		}
	}
	var err error
	b.s, err = Open(b.ctx, dsn, clock, l)
	b.ok(err)
	t.Cleanup(b.s.DB.Close)
	all := map[string][]string{"*": {Look, Work, Approve}}
	b.one, b.two = &Who{"1", "One", all}, &Who{"2", "Two", all}
	b.alex = &Who{"3", "Alex", map[string][]string{"NEW": {Look, Work, Approve}}} // "approve" at one agency means nothing
	b.look = &Who{"4", "Reader", map[string][]string{"*": {Look}}}
	return b
}

func (b *bench) save(p *profile.Profile, base int) int {
	b.Helper()
	n, err := b.s.Save(b.ctx, b.one, p, base, "Told us on the phone")
	b.ok(err)
	return n
}

func (b *bench) view(id string) *View {
	b.Helper()
	v, err := b.s.One(b.ctx, b.one, id)
	b.ok(err)
	return v
}

func TestApprovals(t *testing.T) {
	b := start(t)
	p := profile.Sample("NEW", 1)
	_, err := b.s.Save(b.ctx, b.alex, p, 0, "I want my own agency")
	b.no(err, "not_found")
	_, err = b.s.Save(b.ctx, b.look, p, 0, "I want my own agency")
	b.no(err, "not_allowed")
	b.save(p, 0)
	_, err = b.s.Save(b.ctx, b.one, p, 0, "Once more please")
	b.no(err, "agency_exists")
	_, err = b.s.Save(b.ctx, b.one, p, 1, "Once more please")
	b.no(err, "no_change")
	q := profile.Sample("TWO", 1)
	_, err = b.s.Save(b.ctx, b.one, q, 0, "The same number twice")
	b.no(err, "npi_taken")
	b.no(b.s.Decide(b.ctx, b.one, "NEW", 1, true), "same_person")
	b.no(b.s.Decide(b.ctx, b.alex, "NEW", 1, true), "not_allowed")
	b.no(b.s.Decide(b.ctx, b.look, "NEW", 1, true), "not_allowed")
	b.no(b.s.Decide(b.ctx, b.two, "NEW", 2, true), "not_found")
	if _, err := b.s.DB.Exec(b.ctx, "UPDATE versions SET approved_by=made_by, approved_at=now()"); err == nil {
		t.Error("the database lets one person approve their own version")
	}
	b.ok(b.s.Decide(b.ctx, b.two, "NEW", 1, true))
	b.no(b.s.Decide(b.ctx, b.two, "NEW", 1, true), "decided")
	for _, q := range []string{"UPDATE versions SET body='{}'", "DELETE FROM versions", "UPDATE log SET who='x'", "UPDATE versions SET approved_at=NULL, approved_by=NULL"} {
		if _, err := b.s.DB.Exec(b.ctx, q); err == nil {
			t.Errorf("%s went through", q)
		}
	}
	// Two people start from the same version. The second hears of it, and nothing is lost.
	p.Phone = "555-010-0199"
	_, err = b.s.Save(b.ctx, b.alex, p, 1, "We have a new number")
	b.ok(err)
	p.Phone = "555-010-0200"
	_, err = b.s.Save(b.ctx, b.one, p, 1, "They have a new number")
	b.no(err, "changed")
	v := b.view("NEW")
	if len(v.Changes) != 1 || v.Changes[0] != (Change{"phone", "555-010-0142", "555-010-0199"}) || v.Name != "Sample EMS 1 (made up)" {
		t.Fatalf("%+v", v.Changes)
	}
	// A profile with a mistake is kept, and cannot be approved.
	p.Payers[0].FilingDays = 95
	b.save(p, 2)
	b.no(b.s.Decide(b.ctx, b.two, "NEW", 2, true), "decided") // the newer version took its place
	b.no(b.s.Decide(b.ctx, b.two, "NEW", 3, true), "has_mistakes")
	b.ok(b.s.Decide(b.ctx, b.alex, "NEW", 3, false))
	if v = b.view("NEW"); v.Approved.Version != 1 || v.Draft != nil || v.Newest != 3 {
		t.Fatalf("%+v", v)
	}
	if l, err := b.s.List(b.ctx, b.alex); err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if l, err := b.s.List(b.ctx, &Who{ID: "5", May: map[string][]string{"OTHER": {Look}}}); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
}

func TestParts(t *testing.T) {
	b := start(t, "app", "gateway", "drugs")
	p := profile.Sample("NEW", 1)
	b.save(p, 0)
	round := func(want int) {
		t.Helper()
		if n, err := b.s.Round(b.ctx); err != nil || n != want {
			t.Fatalf("wrote %d, should be %d (%v)", n, want, err)
		}
	}
	state := func(part string) PartNow {
		t.Helper()
		for _, x := range b.view("NEW").Parts {
			if x.Name == part {
				return x
			}
		}
		return PartNow{}
	}
	round(0) // nothing leaves before it is approved
	b.ok(b.s.Decide(b.ctx, b.two, "NEW", 1, true))
	round(2)
	round(0)
	if state("app").State != "written" || state("drugs").Name != "" { // it keeps no controlled drugs
		t.Fatalf("%+v", b.view("NEW").Parts)
	}
	// Somebody types another phone number into app's file. We say so once a day, and do not write over it.
	f := filepath.Join(b.dir, "app.json")
	raw, err := os.ReadFile(f)
	b.ok(err)
	b.ok(os.WriteFile(f, []byte(strings.Replace(string(raw), `"phone": "555-010-0142"`, `"phone": "555-010-0999"`, 1)), 0o600))
	round(0)
	b.later(25 * time.Hour)
	round(0)
	x := state("app")
	if len(x.Differences) != 1 || x.Differences[0].Has != "555-010-0999" {
		t.Fatalf("%+v", x)
	}
	if m := b.view("NEW").Missing; !slices.ContainsFunc(m, func(s string) bool { return strings.Contains(s, "says something else") }) {
		t.Fatalf("%v", m)
	}
	b.no(b.s.Again(b.ctx, b.look, "NEW", "app"), "not_allowed")
	b.no(b.s.Again(b.ctx, b.one, "NEW", "nothing"), "not_found")
	b.ok(b.s.Again(b.ctx, b.one, "NEW", "app"))
	round(1)
	if x = state("app"); len(x.Differences) != 0 || x.State != "written" {
		t.Fatalf("%+v", x)
	}
	// A broken file stops only its own part, and is tried again after a while.
	b.ok(os.WriteFile(f, []byte("{"), 0o600))
	p.Name = "Renamed EMS"
	b.save(p, 1)
	b.ok(b.s.Decide(b.ctx, b.two, "NEW", 2, true))
	round(1)
	if x = state("app"); x.State != "broken" || x.Note == "" || state("gateway").State != "written" {
		t.Fatalf("%+v", x)
	}
	b.ok(os.WriteFile(f, raw, 0o600))
	round(0) // too early
	b.later(3 * time.Minute)
	round(1)
	// A part that goes away is not a fault, and gets the agency when it is back.
	b.ok(os.Remove(f))
	b.later(25 * time.Hour)
	round(0)
	if x = state("app"); x.State != "away" {
		t.Fatalf("%+v", x)
	}
	b.ok(os.WriteFile(f, []byte(`{"agencies": []}`), 0o600))
	b.later(7 * time.Hour)
	round(1)
	if b.view("NEW").Name != "Renamed EMS" {
		t.Error("the list has the old name")
	}
}

func TestStart(t *testing.T) {
	b := start(t, "app")
	p := profile.Sample("NEW", 1)
	b.save(p, 0)
	b.no(b.s.Mark(b.ctx, b.one, "NEW", "papers", true, "Signed on June 3"), "not_approved")
	b.no(b.s.Start(b.ctx, b.two, "NEW"), "not_ready")
	b.ok(b.s.Decide(b.ctx, b.two, "NEW", 1, true))
	b.no(b.s.Mark(b.ctx, b.one, "NEW", "papers", true, ""), "no_reason")
	b.no(b.s.Mark(b.ctx, b.one, "NEW", "nothing", true, "Signed on June 3"), "not_found")
	for _, x := range parts.Steps(p) {
		b.no(b.s.Start(b.ctx, b.two, "NEW"), "not_ready")
		b.ok(b.s.Mark(b.ctx, b.one, "NEW", x.ID, true, "Seen on June 3"))
	}
	b.no(b.s.Start(b.ctx, b.two, "NEW"), "not_ready") // app does not have it yet
	if _, err := b.s.Round(b.ctx); err != nil {
		t.Fatal(err)
	}
	b.ok(b.s.Mark(b.ctx, b.one, "NEW", "papers", false, ""))
	b.no(b.s.Start(b.ctx, b.two, "NEW"), "not_ready")
	b.ok(b.s.Mark(b.ctx, b.one, "NEW", "papers", true, "Seen on June 4"))
	b.no(b.s.Start(b.ctx, b.alex, "NEW"), "not_allowed")
	b.ok(b.s.Start(b.ctx, b.two, "NEW"))
	b.no(b.s.Start(b.ctx, b.two, "NEW"), "started")
	l, err := b.s.Events(b.ctx, 10)
	b.ok(err)
	if len(l) != 2 || l[0].Type != "agency_approved" || l[1].Type != "agency_started" {
		t.Fatalf("%+v", l)
	}
	b.ok(b.s.Ack(b.ctx, l[0].EventID))
	b.ok(b.s.Ack(b.ctx, l[0].EventID))
	b.no(b.s.Ack(b.ctx, "x"), "not_found")
}

// Twenty people save at once. One version after another is kept, nobody's work vanishes without a word.
func TestAtOnce(t *testing.T) {
	b := start(t)
	b.save(profile.Sample("NEW", 1), 0)
	var wg sync.WaitGroup
	var mu sync.Mutex
	fine := 0
	for i := range 20 {
		wg.Go(func() {
			p := profile.Sample("NEW", 1)
			p.Fee.PercentBps = int64(100 + i)
			_, err := b.s.Save(b.ctx, b.one, p, 1, "All at the same time")
			var pr *Problem
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				fine++
			} else if !errors.As(err, &pr) || pr.Code != "changed" {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if fine != 1 || b.view("NEW").Newest != 2 {
		t.Fatalf("%d were saved, newest is %d", fine, b.view("NEW").Newest)
	}
}
