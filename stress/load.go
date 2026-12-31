package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Step is one amount of work and how the parts carried it.
type Step struct {
	Work     string             `json:"work"`
	Callers  int                `json:"callers"`
	PerSec   float64            `json:"per_second"`
	P50      float64            `json:"p50_ms"`
	P95      float64            `json:"p95_ms"`
	P99      float64            `json:"p99_ms"`
	Failed   int                `json:"failed"`
	Sample   string             `json:"failure,omitempty"`
	CPU      map[string]float64 `json:"processors"` // how many processors each part kept busy
	MemoryMB map[string]int     `json:"memory_mb"`
}

// meter reads what every process under ops uses. Linux only.
type meter struct {
	names map[int]string
	ticks map[int]uint64
	at    time.Time
}

func (m *meter) read(s standing) (cpu map[string]float64, mem map[string]int) {
	cpu, mem = map[string]float64{}, map[string]int{}
	names := map[int]string{}
	for _, p := range s.Parts {
		if p.Pid > 0 {
			names[p.Pid] = p.Name
		}
	}
	dirs, _ := filepath.Glob("/proc/[0-9]*/stat")
	ticks, now := map[int]uint64{}, time.Now()
	for _, f := range dirs {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(f)))
		open, shut := bytes.IndexByte(b, '('), bytes.LastIndexByte(b, ')')
		if open < 0 || shut < 0 {
			continue
		}
		name := names[pid]
		if string(b[open+1:shut]) == "postgres" {
			name = "database"
		}
		if name == "" {
			continue
		}
		w := strings.Fields(string(b[shut+1:]))
		u, _ := strconv.ParseUint(w[11], 10, 64)
		k, _ := strconv.ParseUint(w[12], 10, 64)
		ticks[pid] = u + k
		if old, ok := m.ticks[pid]; ok && u+k >= old {
			cpu[name] += float64(u+k-old) / 100 / now.Sub(m.at).Seconds()
		}
		mem[name] += private(pid)
	}
	m.ticks, m.at = ticks, now
	return
}

// private is the memory only this process uses, in MB, so shared memory is not counted for every database process.
func private(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", pid))
	if err != nil {
		return 0
	}
	kb := 0
	for l := range strings.Lines(string(b)) {
		if strings.HasPrefix(l, "Pss:") {
			kb, _ = strconv.Atoi(strings.Fields(l)[1])
		}
	}
	return kb / 1024
}

type loader struct {
	ctx   context.Context
	page  string
	c     *http.Client
	m     meter
	long  time.Duration
	steps []Step
}

// run keeps callers busy for a while. pause is how long each one waits between
// calls; zero means as fast as possible.
func (l *loader) run(work string, callers int, pause time.Duration, one func(caller, n int) error) Step {
	s, _ := look(l.ctx, l.page)
	l.m.read(s)
	ctx, stop := context.WithTimeout(l.ctx, l.long)
	defer stop()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var took []float64
	st := Step{Work: work, Callers: callers}
	start := time.Now()
	for i := range callers {
		wg.Go(func() {
			if pause > 0 {
				time.Sleep(time.Duration(rand.Int64N(int64(pause))))
			}
			for n := 0; ctx.Err() == nil; n++ {
				t := time.Now()
				err := one(i, n)
				d := time.Since(t)
				mu.Lock()
				if err != nil {
					st.Failed++
					if st.Sample == "" {
						st.Sample = fmt.Sprintf("%.200s", err)
					}
				} else {
					took = append(took, float64(d.Microseconds())/1000)
				}
				mu.Unlock()
				if pause > d {
					select {
					case <-ctx.Done():
					case <-time.After(pause - d):
					}
				}
			}
		})
	}
	wg.Wait()
	st.PerSec = float64(len(took)) / time.Since(start).Seconds()
	slices.Sort(took)
	at := func(p float64) float64 {
		if len(took) == 0 {
			return 0
		}
		return took[int(p*float64(len(took)-1))]
	}
	st.P50, st.P95, st.P99 = at(.5), at(.95), at(.99)
	s, _ = look(l.ctx, l.page)
	st.CPU, st.MemoryMB = l.m.read(s)
	l.steps = append(l.steps, st)
	busy := []string{}
	for _, n := range sortedBy(st.CPU) {
		if st.CPU[n] >= .02 {
			busy = append(busy, fmt.Sprintf("%s %.2f", n, st.CPU[n]))
		}
	}
	fmt.Printf("%-34s %5d callers %8.1f/s   p50 %7.1f ms  p95 %7.1f  p99 %7.1f  failed %d %s\n    processors: %s\n", work, callers, st.PerSec, st.P50, st.P95, st.P99, st.Failed, st.Sample, strings.Join(busy, ", "))
	return st
}

func sortedBy(m map[string]float64) []string {
	k := []string{}
	for n := range m {
		k = append(k, n)
	}
	slices.SortFunc(k, func(a, b string) int { return int((m[b] - m[a]) * 1e6) })
	return k
}

// call sends one request and reads the whole answer.
func (l *loader) call(method, url string, head map[string]string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(l.ctx, method, url, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range head {
		req.Header.Set(k, v)
	}
	res, err := l.c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%d: %.150s", res.StatusCode, b)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func load(ctx context.Context, root, page, out string, long time.Duration) error {
	s, err := look(ctx, page)
	if err != nil {
		return fmt.Errorf("start everything first, with ops up: %w", err)
	}
	at, pid := map[string]string{}, map[string]int{}
	for _, p := range s.Parts {
		at[p.Name], pid[p.Name] = strings.TrimSuffix(p.Page, "/"), p.Pid
	}
	l := &loader{ctx: ctx, page: page, long: long, c: &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 2000}}}
	fmt.Printf("%d processors, %s for each step\n", runtime.NumCPU(), long)
	l.run("nothing", 1, time.Second, func(int, int) error { return nil })
	var trouble []error
	if at["core"] != "" {
		trouble = append(trouble, l.billing(root, at["core"], pid["core"]))
	}
	if at["dispatch"] != "" && at["crew"] != "" {
		trouble = append(trouble, l.live(at["dispatch"], at["crew"]))
	}
	if at["workspace"] != "" {
		head := map[string]string{"X-User-Id": "kpham"}
		for _, n := range []int{1, 8, 32} {
			l.run("open the office inbox", n, 0, func(int, int) error { return l.call("GET", at["workspace"]+"/api/inbox", head, nil, nil) })
		}
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(l.steps, "", " ")
	if err != nil {
		return err
	}
	return errors.Join(append(trouble, os.WriteFile(filepath.Join(out, "load.json"), raw, 0o600))...)
}

// billing pours finished charts into core as fast as it takes them, then waits
// for its workers to carry every one of them to the payer or to a person.
func (l *loader) billing(root, base string, pid int) error {
	var example []byte
	for _, r := range routes(filepath.Join(root, "core"), "") {
		if r.String() == "POST /v1/trips" {
			for _, b := range r.bodies {
				if bytes.Contains(b, []byte(`"trip"`)) && example == nil {
					example = b
				}
			}
		}
	}
	if example == nil {
		return errors.New("the core README has no example of a trip")
	}
	const agencies = 10
	keys := make([]string, agencies)
	tag := strconv.FormatInt(time.Now().Unix()%1e6, 36)
	name := func(i int) string { return fmt.Sprintf("L%s%d", tag, i) }
	for i := range agencies {
		d := &door{name: "core", pid: pid, entry: entry{run: [][]string{{"add-agency", name(i), "Load " + name(i), "9000000015"}, {"add-key", name(i), "stress"}}}}
		if err := d.enter(l.ctx); err != nil {
			return err
		}
		keys[i] = d.token
	}
	var sent atomic.Int64
	first := time.Now()
	for _, n := range []int{1, 4, 16, 64} {
		l.run("send charts to core", n, 0, func(caller, _ int) error {
			i := sent.Add(1)
			a := int(i) % agencies
			var m map[string]any
			if err := json.Unmarshal(example, &m); err != nil {
				return err
			}
			t := m["trip"].(map[string]any)
			m["message_id"] = fmt.Sprintf("load-%s-%d", tag, i)
			t["trip_id"], t["agency_id"] = fmt.Sprintf("LT-%s-%d", tag, i), name(a)
			t["date_of_service"] = time.Now().AddDate(0, 0, -2-int(i)%60).Format(time.DateOnly)
			p := t["patient"].(map[string]any)
			p["first_name"], p["last_name"] = letters(i), letters(i/7+3)
			for _, x := range t["payers"].([]any) {
				x.(map[string]any)["member_id"] = fmt.Sprintf("TEST-PAID-%d", i)
			}
			return l.call("POST", base+"/v1/trips", map[string]string{"Authorization": "Bearer " + keys[a]}, m, nil)
		})
	}
	total := sent.Load()
	// How long until none of a sample is still on its way to the payer?
	start := time.Now()
	stages := map[string]int{}
	for time.Since(start) < 15*time.Minute {
		busy := 0
		clear(stages)
		for k := range int64(50) {
			i := 1 + k*(total-1)/49
			var got struct{ Stage, Status string }
			if err := l.call("GET", fmt.Sprintf("%s/v1/trips/LT-%s-%d", base, tag, i), map[string]string{"Authorization": "Bearer " + keys[int(i)%agencies]}, nil, &got); err != nil {
				continue // that one was refused at the door
			}
			stages[got.Stage+" "+got.Status]++
			if got.Status == "moving" && !strings.HasPrefix(got.Stage, "awaiting") {
				busy++
			}
		}
		if busy == 0 {
			break
		}
		select {
		case <-l.ctx.Done():
			return l.ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	whole := time.Since(first)
	fmt.Printf("%d charts were carried to a payer or a person in %s: %.1f a second. They ended as %v\n", total, whole.Round(time.Second), float64(total)/whole.Seconds(), stages)
	l.steps = append(l.steps, Step{Work: "charts carried all the way", Callers: 1, PerSec: float64(total) / whole.Seconds()})
	return nil
}

func letters(n int64) string {
	b := []byte("Aaaaa")
	for i := range b {
		b[i] += byte(n % 26)
		n /= 26
	}
	return string(b)
}

// live is a working day in dispatch: phones that report every few seconds and
// boards that refresh.
func (l *loader) live(dispatch, crew string) error {
	var list struct {
		Agencies []struct {
			ID string `json:"agency_id"`
		} `json:"agencies"`
	}
	if err := l.call("GET", dispatch+"/api/agencies", nil, nil, &list); err != nil {
		return err
	}
	type person struct{ token, phone string }
	var people []person
	for _, a := range list.Agencies {
		var set struct {
			Staff []struct {
				ID string `json:"id"`
			} `json:"staff"`
		}
		if err := l.call("GET", dispatch+"/api/agencies/"+a.ID+"/setup", nil, nil, &set); err != nil {
			return err
		}
		for _, p := range set.Staff {
			if !strings.HasPrefix(p.ID, "CRW-") {
				continue
			}
			phone := fmt.Sprintf("%08x-0000-4000-a000-%012x", rand.Uint32(), rand.Uint64()>>16)
			var got struct {
				Token string `json:"token"`
			}
			if err := l.call("POST", crew+"/api/v1/sign-in", nil, map[string]string{"staff_id": p.ID, "pin": "246810", "phone_id": phone}, &got); err != nil {
				return fmt.Errorf("%s: %w", p.ID, err)
			}
			people = append(people, person{got.Token, phone})
		}
	}
	if len(people) == 0 {
		return errors.New("dispatch has no made-up crews")
	}
	fmt.Printf("%d made-up crew members, %d agencies\n", len(people), len(list.Agencies))
	sync := func(caller, n int) error {
		p := people[caller%len(people)]
		return l.call("POST", crew+"/api/v1/sync", map[string]string{"Authorization": "Bearer " + p.token}, map[string]any{"phone_id": p.phone, "shift_id": "", "actions": []any{}, "positions": []any{}}, nil)
	}
	for _, n := range []int{50, 200, 800} {
		l.run("phones that report every 5 s", n, 5*time.Second, sync)
	}
	l.run("phones, as fast as possible", 32, 0, sync)
	board := func(caller, n int) error {
		return l.call("GET", dispatch+"/api/agencies/"+list.Agencies[caller%len(list.Agencies)].ID+"/board", nil, nil, nil)
	}
	for _, n := range []int{10, 100} {
		l.run("boards that refresh every 5 s", n, 5*time.Second, board)
	}
	l.run("boards, as fast as possible", 16, 0, board)
	return nil
}
