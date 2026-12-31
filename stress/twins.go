package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// twins sends the same request many times in the same instant: a double click,
// a program that lost its connection and tries again, two people on one trip.
// Nobody may get a server error, and the same message must get the same answer.
func twins(ctx context.Context, root, page string, seed uint64, only []string) error {
	s, err := look(ctx, page)
	if err != nil {
		return fmt.Errorf("start everything first, with ops up: %w", err)
	}
	faults := 0
	for _, p := range s.Parts {
		e, ok := entries[p.Name]
		if two, has := sides[p.Name]; has {
			e, ok = two[0], true
		}
		if !ok || len(only) > 0 && !slices.Contains(only, p.Name) {
			continue
		}
		folder := filepath.Join(root, p.Name)
		d := &door{name: p.Name, base: strings.TrimSuffix(p.Page, "/"), folder: folder, pid: p.Pid, entry: e, r: rand.New(rand.NewPCG(seed, 9)), seen: map[string][]string{}, faults: map[string]*Fault{}, open: map[string]int{}, deep: map[string]int{}, codes: map[int]int{},
			c: &http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 64}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
		if a := e.ids["agency"]; a != "" {
			d.seen["agency_id"], d.seen["agency"] = []string{a}, []string{a}
		}
		if err := d.enter(ctx); err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
		list := routes(folder, d.prefix)
		for range 2 {
			for _, r := range list {
				if path, ok := d.real(r.path, 0); ok && r.method == "GET" {
					d.send(ctx, ask{route: r.String(), method: "GET", path: path, signed: true, what: "a look"})
				}
			}
		}
		rounds, yes := 0, 0
		for _, r := range list {
			if r.method == "GET" || strings.Contains(r.path, "sign") || len(r.bodies) == 0 && !strings.HasSuffix(r.path, "/ack") {
				continue
			}
			told := map[string]bool{}
			for i := range 15 {
				path, ok := d.real(r.path, i)
				if !ok {
					break
				}
				var body []byte
				if len(r.bodies) > 0 {
					body = d.known(r.bodies[i%len(r.bodies)])
				}
				codes, words := d.together(ctx, 16, r.method, path, body)
				rounds++
				good := map[string]bool{}
				for j, c := range codes {
					if c/100 == 2 {
						yes++
						good[words[j]] = true
					}
					if c >= 500 && !told["500"] {
						told["500"] = true
						faults++
						fmt.Printf("    %s: a server error when sent %d times at once: %.200s\n        %.300s\n", r, len(codes), words[j], body)
					}
				}
				if bytes.Contains(body, []byte(`"message_id"`)) && r.path != "/api/v1/sync" && len(good) > 1 && !told["differ"] {
					told["differ"] = true
					faults++
					l := []string{}
					for w := range good {
						l = append(l, fmt.Sprintf("%.160s", w))
					}
					fmt.Printf("    %s: one message got %d different answers: %q\n", r, len(good), l[:2])
				}
			}
		}
		fmt.Printf("%-10s %d rounds of 16 at once, %d accepted\n", p.Name, rounds, yes)
	}
	if faults > 0 {
		return fmt.Errorf("%d faults", faults)
	}
	return nil
}

func (d *door) together(ctx context.Context, n int, method, path string, body []byte) ([]int, []string) {
	codes, words := make([]int, n), make([]string, n)
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	ready.Add(n)
	for i := range n {
		done.Go(func() {
			req, err := http.NewRequestWithContext(ctx, method, d.base+path, bytes.NewReader(body))
			ready.Done()
			if err != nil {
				return
			}
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			t := d.token
			if d.deskToken != "" && strings.Contains(path, "/desk") {
				t = d.deskToken
			}
			if t != "" {
				req.Header.Set("Authorization", "Bearer "+t)
			}
			for k, v := range d.header {
				req.Header.Set(k, v)
			}
			<-start
			res, err := d.c.Do(req)
			if err != nil {
				words[i] = err.Error()
				return
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			codes[i], words[i] = res.StatusCode, string(b)
		})
	}
	ready.Wait()
	close(start)
	done.Wait()
	return codes, words
}
