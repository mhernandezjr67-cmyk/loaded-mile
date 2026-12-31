package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Mark is what one part held at one moment.
type Mark struct {
	At      time.Time      `json:"at"`
	Memory  map[string]int `json:"memory_mb"`
	Files   map[string]int `json:"open_files"`
	Restart map[string]int `json:"restarts"`
	DiskMB  int64          `json:"disk_mb"`
	Failed  int            `json:"failed"`
	Asked   int            `json:"asked"`
}

// soak keeps everything lightly busy for hours and looks for what only shows
// with time: memory that is never given back, files left open, a disk that fills.
func soak(ctx context.Context, root, page, data, out string, long, every time.Duration, seed uint64) error {
	s, err := look(ctx, page)
	if err != nil {
		return fmt.Errorf("start everything first, with ops up: %w", err)
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	type target struct {
		d    *door
		list []route
	}
	var all []target
	for _, p := range s.Parts {
		folder := filepath.Join(root, p.Name)
		if _, err := os.Stat(folder); err != nil || p.Page == "" {
			continue
		}
		e := entries[p.Name]
		if two, ok := sides[p.Name]; ok {
			e = two[0]
		}
		d := &door{name: p.Name, base: strings.TrimSuffix(p.Page, "/"), folder: folder, pid: p.Pid, entry: e, r: rand.New(rand.NewPCG(seed, 3)), seen: map[string][]string{}, faults: map[string]*Fault{}, open: map[string]int{}, deep: map[string]int{}, codes: map[int]int{}, c: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
		if a := e.ids["agency"]; a != "" {
			d.seen["agency_id"], d.seen["agency"] = []string{a}, []string{a}
		}
		if err := d.enter(ctx); err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
		all = append(all, target{d, routes(folder, d.prefix)})
	}
	log, err := os.Create(filepath.Join(out, "soak.jsonl"))
	if err != nil {
		return err
	}
	defer log.Close()
	var marks []Mark
	asked := 0
	mark := func() {
		s, err := look(ctx, page)
		if err != nil {
			return
		}
		m := Mark{At: time.Now(), Memory: map[string]int{}, Files: map[string]int{}, Restart: map[string]int{}, Asked: asked}
		for _, p := range s.Parts {
			if p.Pid == 0 {
				continue
			}
			m.Memory[p.Name], m.Restart[p.Name] = private(p.Pid), p.Restarts
			if l, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", p.Pid)); err == nil {
				m.Files[p.Name] = len(l)
			}
		}
		if data != "" {
			_ = filepath.WalkDir(data, func(_ string, e fs.DirEntry, err error) error {
				if err == nil && !e.IsDir() {
					if i, err := e.Info(); err == nil {
						m.DiskMB += i.Size()
					}
				}
				return nil
			})
			m.DiskMB >>= 20
		}
		for _, t := range all {
			for _, f := range t.d.faults {
				m.Failed += f.Times
			}
		}
		marks = append(marks, m)
		b, _ := json.Marshal(m)
		_, _ = log.Write(append(b, '\n'))
	}
	mark()
	next, end := time.Now().Add(every), time.Now().Add(long)
	for time.Now().Before(end) && ctx.Err() == nil {
		for _, t := range all {
			d := t.d
			for range 4 { // plain work, not an attack: real addresses and good examples
				r := t.list[d.r.IntN(len(t.list))]
				if strings.Contains(r.path, "sign") {
					continue
				}
				path, ok := d.real(r.path, d.r.IntN(50))
				if !ok || strings.Contains(path, "autopilot") {
					continue
				}
				a := ask{route: r.String(), method: r.method, path: path, signed: true, what: "ordinary work"}
				if r.method != "GET" {
					if len(r.bodies) == 0 {
						continue
					}
					a.body = d.known(r.bodies[d.r.IntN(len(r.bodies))])
				}
				d.send(ctx, a)
				asked++
			}
		}
		if time.Now().After(next) {
			next = next.Add(every)
			mark()
		}
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
	mark()
	for _, t := range all {
		for _, f := range t.d.faults {
			fmt.Printf("%s %s %dx %s: %d %.200s\n    %.300s\n", f.Part, f.Kind, f.Times, f.Route, f.Status, f.Words, f.Send)
		}
	}
	return judge(marks)
}

// judge compares the second quarter of the time with the last. The first
// quarter is left out, because caches fill then.
func judge(marks []Mark) error {
	if len(marks) < 8 {
		return fmt.Errorf("only %d readings, so nothing can be said about growth", len(marks))
	}
	q := len(marks) / 4
	middle := func(l []Mark, get func(Mark) int) int {
		v := []int{}
		for _, m := range l {
			v = append(v, get(m))
		}
		slices.Sort(v)
		return v[len(v)/2]
	}
	names := []string{}
	for n := range marks[len(marks)-1].Memory {
		names = append(names, n)
	}
	slices.Sort(names)
	bad := 0
	fmt.Printf("%d requests over %s. Disk: %d MB, then %d MB\n%-22s %10s %10s %8s %8s %s\n", marks[len(marks)-1].Asked, marks[len(marks)-1].At.Sub(marks[0].At).Round(time.Minute), marks[0].DiskMB, marks[len(marks)-1].DiskMB, "", "memory MB", "at the end", "files", "at end", "restarts")
	for _, n := range names {
		m1, m2 := middle(marks[q:2*q], func(m Mark) int { return m.Memory[n] }), middle(marks[3*q:], func(m Mark) int { return m.Memory[n] })
		f1, f2 := middle(marks[q:2*q], func(m Mark) int { return m.Files[n] }), middle(marks[3*q:], func(m Mark) int { return m.Files[n] })
		re := marks[len(marks)-1].Restart[n] - marks[0].Restart[n]
		say := ""
		if m2 > m1*3/2 && m2-m1 > 20 {
			say, bad = say+"  memory keeps growing", bad+1
		}
		if f2 > f1*3/2 && f2-f1 > 20 {
			say, bad = say+"  files are left open", bad+1
		}
		if re > 0 {
			say, bad = say+"  it was restarted", bad+1
		}
		fmt.Printf("%-22s %10d %10d %8d %8d %8d%s\n", n, m1, m2, f1, f2, re, say)
	}
	if bad > 0 {
		return fmt.Errorf("%d signs of trouble", bad)
	}
	return nil
}
