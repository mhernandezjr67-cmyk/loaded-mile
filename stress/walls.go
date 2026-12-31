package main

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Two agencies that must never see each other. Each entry is one side.
var sides = map[string][2]entry{
	"core":     {keyed("BAY", "9000000015"), keyed("CFA", "9000000023")},
	"patients": {keyed("BAY", "(555) 555-0100", "12 Dock St, Houston, TX 77089"), keyed("CFA", "(555) 555-0101", "14 Dock St, Houston, TX 77089")},
	"clients": {
		{ids: map[string]string{"agency": "BAY"}, run: [][]string{{"add-agency", "-id", "BAY", "-name", "Bayline EMS", "-contact", "Pat Example", "-email", "pat@example.com", "-first", "2026-01"}, {"add-key", "BAY", "stress"}}},
		{ids: map[string]string{"agency": "CFA"}, run: [][]string{{"add-agency", "-id", "CFA", "-name", "Cedar Fork", "-contact", "Sam Example", "-email", "sam@example.com", "-first", "2026-01"}, {"add-key", "CFA", "stress"}}}},
	"charting": {
		{ids: map[string]string{"agency": "BAY"}, signin: "/api/v1/sign-in", body: `{"user_id":"BAY-101","pin":"246810","device_id":"stress-1"}`},
		{ids: map[string]string{"agency": "CFA"}, signin: "/api/v1/sign-in", body: `{"user_id":"CFA-201","pin":"246810","device_id":"stress-2"}`}},
	"crew": {
		{ids: map[string]string{"agency": "AGY-CEDAR"}, signin: "/api/v1/sign-in", body: `{"staff_id":"CRW-CEDAR-01","pin":"246810","phone_id":"0b9f0c0e-6a55-4d0e-9d39-0d8f7a9f3c11"}`, desk: `{"staff_id":"DSP-CEDAR-1","pin":"246810","phone_id":"0b9f0c0e-6a55-4d0e-9d39-0d8f7a9f3c12"}`},
		{ids: map[string]string{"agency": "AGY-MESA"}, signin: "/api/v1/sign-in", body: `{"staff_id":"CRW-MESA-01","pin":"246810","phone_id":"0b9f0c0e-6a55-4d0e-9d39-0d8f7a9f3c21"}`, desk: `{"staff_id":"DSP-MESA-1","pin":"246810","phone_id":"0b9f0c0e-6a55-4d0e-9d39-0d8f7a9f3c22"}`}},
	"dispatch": {
		{prefix: "/api/agencies/{agency_id}", ids: map[string]string{"agency": "AGY-CEDAR"}, header: map[string]string{"X-User-Id": "DSP-CEDAR-1"}},
		{prefix: "/api/agencies/{agency_id}", ids: map[string]string{"agency": "AGY-MESA"}, header: map[string]string{"X-User-Id": "DSP-MESA-1"}}},
}

func keyed(id string, more ...string) entry {
	return entry{ids: map[string]string{"agency": id}, run: [][]string{append([]string{"add-agency", id, "Agency " + id}, more...), {"add-key", id, "stress"}}}
}

// Read by hand: these say yes to anybody signed in, and touch only the caller's own agency.
var harmless = map[string]string{
	"charting POST /api/v1/sync":           "each entry is judged by itself, and none was taken",
	"crew POST /api/v1/sync":               "the answer is the caller's own day",
	"crew POST /api/v1/desk/messages/read": "the change names the caller's agency, so nothing of another one is marked",
	"patients POST /v1/texts/inbound":      "it stops the caller's own texts to that number",
}

// walls fills one agency with work, then asks for all of it as another agency.
func walls(ctx context.Context, root, page string, seed uint64, only []string) error {
	s, err := look(ctx, page)
	if err != nil {
		return fmt.Errorf("start everything first, with ops up: %w", err)
	}
	faults := 0
	for _, p := range s.Parts {
		two, ok := sides[p.Name]
		if !ok || len(only) > 0 && !slices.Contains(only, p.Name) {
			continue
		}
		folder := filepath.Join(root, p.Name)
		side := func(e entry) (*door, error) {
			d := &door{name: p.Name, base: strings.TrimSuffix(p.Page, "/"), folder: folder, pid: p.Pid, entry: e, r: rand.New(rand.NewPCG(seed, 5)), seen: map[string][]string{}, faults: map[string]*Fault{}, open: map[string]int{}, deep: map[string]int{}, codes: map[int]int{},
				c: &http.Client{Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
			d.seen["agency_id"], d.seen["agency"] = []string{e.ids["agency"]}, []string{e.ids["agency"]}
			return d, d.enter(ctx)
		}
		a, err := side(two[0])
		if err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
		b, err := side(two[1])
		if err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
		list := routes(folder, a.prefix)
		work := func(d *door) {
			for range 3 {
				for _, r := range list {
					if strings.Contains(r.path, "sign") {
						continue
					}
					if r.method == "GET" {
						if path, ok := d.real(r.path, 0); ok {
							d.send(ctx, ask{route: r.String(), method: "GET", path: path, signed: true, what: "its own data"})
						}
						continue
					}
					for range 6 {
						if len(r.bodies) > 0 {
							if path, ok := d.real(r.path, d.r.IntN(50)); ok {
								d.send(ctx, ask{route: r.String(), method: r.method, path: path, body: d.known(r.bodies[d.r.IntN(len(r.bodies))]), signed: true, what: "its own data"})
							}
						}
					}
				}
			}
		}
		work(a)
		// Only names the other side never meets by itself count as a leak.
		mine := map[string]bool{}
		for k, l := range a.seen {
			for _, v := range l {
				if strings.HasSuffix(k, "_id") && len(v) > 4 {
					mine[v] = true
				}
			}
		}
		for _, r := range list { // what the other side sees in its own work
			if r.method == "GET" && !strings.Contains(r.path, "sign") {
				if path, ok := b.real(r.path, 0); ok {
					if _, raw := b.send(ctx, ask{route: r.String(), method: "GET", path: path, signed: true, what: "its own data"}); raw != nil {
						for v := range mine {
							if bytes.Contains(raw, []byte(v)) && !strings.Contains(r.path, "{") && v != two[0].ids["agency"] {
								delete(mine, v)
							}
						}
					}
				}
			}
		}
		b.frozen, a.frozen = true, true // what the second side sees from here on is not the first side's
		b.seen = a.seen                 // now it asks for the first agency's things by name
		asked, held := 0, 0
		tell := func(r route, who, path string, code int, raw []byte, why string) {
			faults++
			fmt.Printf("    %s %s: %s %.200s answered %d with %s\n        %.300s\n", who, map[bool]string{true: "can read", false: "can change"}[r.method == "GET"], r.method, path, code, why, strings.Join(strings.Fields(string(raw)), " "))
		}
		for _, r := range list {
			if strings.Contains(r.path, "sign") {
				continue
			}
			told := map[string]bool{"another agency": harmless[p.Name+" "+r.String()] != ""}
			for i := range 12 {
				path, ok := a.real(r.path, i)
				if !ok || i > 0 && !strings.Contains(r.path, "{") && r.method == "GET" {
					break
				}
				q := ask{route: r.String(), method: r.method, path: path, signed: true, what: "the other agency's data"}
				if r.method == "GET" {
					code, own := a.send(ctx, q)
					found := ""
					for v := range mine {
						if bytes.Contains(own, []byte(v)) {
							found = v
							break
						}
					}
					if code != 200 || found == "" {
						continue
					}
				} else {
					if len(r.bodies) == 0 {
						break
					}
					q.body = a.known(r.bodies[i%len(r.bodies)])
				}
				for _, who := range []string{"another agency", "a stranger"} {
					q.signed = who == "another agency"
					asked++
					code, raw := b.send(ctx, q)
					if code/100 != 2 || told[who] {
						held++
						continue
					}
					if r.method == "GET" {
						for v := range mine {
							if bytes.Contains(raw, []byte(v)) {
								told[who] = true
								tell(r, who, path, code, raw, "the first agency's "+v)
								break
							}
						}
					} else if !bytes.Contains(raw, []byte("refused")) && !bytes.Contains(raw, []byte("not_yours")) {
						told[who] = true
						tell(r, who, path, code, raw, "a yes")
					}
					if !told[who] {
						held++
					}
				}
			}
		}
		fmt.Printf("%-10s %d names of the first agency, %d requests as somebody else, %d turned away or empty\n", p.Name, len(mine), asked, held)
	}
	if faults > 0 {
		return fmt.Errorf("%d addresses to look at", faults)
	}
	return nil
}

// real fills an address with things this agency really has. ok is false when it has none.
func (d *door) real(path string, n int) (string, bool) {
	ok := true
	out := holder.ReplaceAllStringFunc(path, func(m string) string {
		k := strings.Trim(strings.TrimSuffix(strings.Trim(m, "{}"), "..."), "$")
		l := d.seen[k]
		if len(l) == 0 {
			ok = false
			return "none"
		}
		return l[n%len(l)]
	})
	return out, ok
}
