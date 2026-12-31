package prove

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/ops/run"
)

// box is a computer whose plug can be pulled: the program runs by itself, and everything it started goes with it.
type box struct {
	f    *field
	self string
	out  *os.File
}

func (b *box) env() []string {
	return append(os.Environ(), "LM_REPO="+b.f.repo, "LM_DIR="+filepath.Join(b.f.dir, "run"), "LM_PAGE=127.0.0.1:0", "LM_BACKUP_EVERY=0s", "LM_RESTORE_TEST_EVERY=0s", "LM_UPDATE_TRIAL=1s", "LM_UPDATE_WATCH=2s", "LM_SIGNIN=off", "LM_START_MAX=12s", "LM_DISK_LIMIT_GB=2")
}

func (b *box) do(args ...string) *exec.Cmd {
	cmd := exec.Command(b.self, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = b.env(), b.out, b.out
	return cmd
}

func (b *box) status() (s run.Status, err error) {
	var k run.Control
	raw, err := os.ReadFile(filepath.Join(b.f.dir, "run", "control.json"))
	if err == nil {
		err = json.Unmarshal(raw, &k)
	}
	if err != nil {
		return s, err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + k.Addr + "/status.json")
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	return s, json.NewDecoder(resp.Body).Decode(&s)
}

// on switches the computer on and waits until people can work.
func (b *box) on(want int) (s run.Status, took time.Duration, err error) {
	_ = os.Remove(filepath.Join(b.f.dir, "run", "control.json")) // the old one names a program that is gone
	start := time.Now()
	cmd := b.do("serve")
	if err := cmd.Start(); err != nil {
		return s, 0, err
	}
	gone := make(chan error, 1)
	go func() { gone <- cmd.Wait() }()
	for time.Since(start) < 90*time.Second {
		select {
		case err := <-gone:
			return s, 0, fmt.Errorf("it stopped as it started (%v): %s", err, b.words())
		case <-time.After(50 * time.Millisecond):
		}
		if s, err = b.status(); err == nil && s.Overall != "bad" && s.Doing == "" && len(s.Parts) == want && !slices.ContainsFunc(s.Parts, func(p run.PartStatus) bool { return p.State != run.Well }) {
			return s, time.Since(start), nil
		}
	}
	return s, 0, fmt.Errorf("it did not come back (%s, %v): %s", s.Headline, err, b.words())
}

func (b *box) words() string {
	raw, _ := os.ReadFile(b.out.Name())
	return string(raw[max(0, len(raw)-1500):])
}

// mine lists every process that belongs to this computer: its folder is in its environment or its command.
func (b *box) mine() (pids []int) {
	dir := filepath.Join(b.f.dir, "run")
	list, _ := os.ReadDir("/proc")
	for _, e := range list {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		cmd, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		cwd, _ := os.Readlink(filepath.Join("/proc", e.Name(), "cwd"))
		if strings.Contains(string(env), dir) || strings.Contains(string(cmd), dir) || strings.HasPrefix(cwd, dir) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// off pulls the plug. Everything is stopped first, so nothing notices that the rest is gone.
func (b *box) off() error {
	for range 2 {
		for _, p := range b.mine() {
			_ = freeze(p)
		}
	}
	for range 100 {
		left := b.mine()
		if len(left) == 0 {
			return nil
		}
		for _, p := range left {
			if x, err := os.FindProcess(p); err == nil {
				_ = x.Kill()
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("some programs could not be ended")
}

// pullThePlug cuts the power at moments nobody chose, while a version is installed and while a backup is made.
func pullThePlug(f *field) (string, error) {
	if runtime.GOOS != "linux" {
		return "", skip("This drill needs Linux")
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	out, err := os.Create(filepath.Join(f.dir, "said.txt"))
	if err != nil {
		return "", err
	}
	defer out.Close()
	b := &box{f: f, self: self, out: out}
	defer b.off() //nolint:errcheck // the last word was said before
	// A key made elsewhere, as on a real server.
	key := filepath.Join(f.dir, "away", "backup.key")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		return "", err
	}
	if err := b.do("keygen", key).Run(); err != nil {
		return "", fmt.Errorf("keygen: %w: %s", err, b.words())
	}
	raw, err := os.ReadFile(key)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "run", "keys"), 0o755); err != nil {
		return "", err
	}
	for name, body := range map[string][]byte{"backup.key": raw} {
		if err := os.WriteFile(filepath.Join(f.dir, "run", "keys", name), body, 0o600); err != nil {
			return "", err
		}
	}

	// The very first start, when even the database files are only half made.
	first := 0
	for _, wait := range []time.Duration{300, 700, 1200, 2000} {
		cmd := b.do("serve")
		if err := cmd.Start(); err != nil {
			return "", err
		}
		time.Sleep(wait * time.Millisecond)
		if err := b.off(); err != nil {
			return "", err
		}
		_ = cmd.Wait()
		first++
	}
	if _, _, err := b.on(0); err != nil {
		return "", fmt.Errorf("after %d power cuts during the first start, %w", first, err)
	}
	begin := time.Now()
	if err := b.do("update", "main").Run(); err != nil {
		return "", fmt.Errorf("the first version: %w: %s", err, b.words())
	}
	whole := time.Since(begin)

	var mu sync.Mutex
	saved, page := []string{}, ""
	stop, done := make(chan struct{}), make(chan struct{})
	enough := sync.OnceFunc(func() { close(stop); <-done })
	defer enough()
	go func() { // somebody enters claims all the time
		defer close(done)
		c := &http.Client{Timeout: time.Second}
		for n := 0; ; {
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Millisecond):
			}
			mu.Lock()
			at := page
			mu.Unlock()
			id := fmt.Sprintf("LM-PLUG-%06d", n)
			resp, err := c.Post(at+"claims/"+id, "", nil)
			if err != nil {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusCreated {
				mu.Lock()
				saved = append(saved, id)
				mu.Unlock()
				n++
			}
		}
	}()
	check := func(s run.Status, may ...string) error {
		at := ""
		for _, p := range s.Parts {
			if p.Name == "frontdesk" {
				at = p.Page
			}
		}
		mu.Lock()
		page = at
		have := slices.Clone(saved)
		mu.Unlock()
		resp, err := http.Get(at)
		if err != nil {
			return err
		}
		words, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !slices.ContainsFunc(may, func(v string) bool { return strings.Contains(string(words), "version "+v+".") }) {
			return fmt.Errorf("version %s should run, and the page says %q", strings.Join(may, " or "), words)
		}
		if resp, err = http.Get(at + "claims"); err != nil {
			return err
		}
		defer resp.Body.Close()
		var ids []string
		if err := json.NewDecoder(resp.Body).Decode(&ids); err != nil {
			return err
		}
		times := map[string]int{}
		for _, id := range ids {
			times[id]++
		}
		for _, id := range have {
			if times[id] != 1 {
				return fmt.Errorf("the saved claim %s is there %d times", id, times[id])
			}
		}
		return nil
	}
	s, err := b.status()
	if err != nil {
		return "", err
	}
	runs := "1"
	if err := check(s, runs); err != nil {
		return "", err
	}
	r := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 1))
	seed := r.Uint64()
	if n, err := strconv.ParseUint(os.Getenv("LM_PROVE_SEED"), 10, 64); err == nil {
		seed = n
	}
	r = rand.New(rand.NewPCG(seed, 1))
	cuts, slowest, undone := 6, time.Duration(0), 0
	if n, err := strconv.Atoi(os.Getenv("LM_PROVE_CUTS")); err == nil {
		cuts = n
	}
	for i := range cuts {
		var cmd *exec.Cmd
		next, wait := runs, time.Duration(0)
		if i%4 == 3 {
			cmd, wait = b.do("backup"), time.Duration(r.Int64N(int64(1200*time.Millisecond)))
		} else {
			next = strconv.Itoa(i + 2)
			if _, err := f.version(next, "", nil); err != nil {
				return "", err
			}
			// Spread over the whole update, from the first step to the last.
			cmd, wait = b.do("update", "main"), time.Duration((float64(i%4)+r.Float64())/3*float64(whole+500*time.Millisecond))
		}
		if err := cmd.Start(); err != nil {
			return "", err
		}
		time.Sleep(wait)
		if err := b.off(); err != nil {
			return "", err
		}
		_ = cmd.Wait()
		s, took, err := b.on(2)
		if err != nil {
			return "", fmt.Errorf("cut %d, %s into %s, seed %d: %w", i+1, short(wait), cmd.Args[1], seed, err)
		}
		slowest = max(slowest, took)
		if err := check(s, runs, next); err != nil {
			return "", fmt.Errorf("cut %d, %s into %s, seed %d: %w: %s", i+1, short(wait), cmd.Args[1], seed, err, b.words())
		}
		if next != runs && check(s, next) == nil {
			runs = next
		}
	}
	// The worst moment: a version has changed the tables, does not hold, and the copy from before is being put back.
	enough()
	if _, err := f.version("bad", "breaks-later", nil); err != nil {
		return "", err
	}
	begin = time.Now()
	if err := b.do("update", "main").Run(); err == nil {
		return "", errors.New("a version that breaks was kept")
	}
	whole = time.Since(begin)
	for i := range cuts / 3 {
		if _, err := f.version("bad"+strconv.Itoa(i), "breaks-later", nil); err != nil {
			return "", err
		}
		cmd, wait := b.do("update", "main"), time.Duration((0.3+0.7*r.Float64())*float64(whole))
		if err := cmd.Start(); err != nil {
			return "", err
		}
		time.Sleep(wait)
		if err := b.off(); err != nil {
			return "", err
		}
		_ = cmd.Wait()
		s, took, err := b.on(2)
		if err != nil {
			return "", fmt.Errorf("bad version %d, cut after %s of %s, seed %d: %w", i, short(wait), short(whole), seed, err)
		}
		slowest = max(slowest, took)
		if err := check(s, runs); err != nil {
			return "", fmt.Errorf("bad version %d, cut after %s of %s, seed %d: %w: %s", i, short(wait), short(whole), seed, err, b.words())
		}
		undone++
	}
	// Afterwards an update and a backup work as ever, and nothing is left over.
	if _, err := f.version("last", "", nil); err != nil {
		return "", err
	}
	for _, a := range [][]string{{"update", "main"}, {"backup"}, {"restore-test"}} {
		if err := b.do(a...).Run(); err != nil {
			return "", fmt.Errorf("after the cuts, %s: %w: %s", a[0], err, b.words())
		}
	}
	enough()
	if s, err = b.status(); err != nil {
		return "", err
	}
	if err := check(s, "last"); err != nil {
		return "", err
	}
	if f.r != nil {
		return "", errors.New("the wrong computer was watched")
	}
	var left []string
	for _, d := range []string{"tmp", "aside"} {
		ents, _ := os.ReadDir(filepath.Join(f.dir, "run", d))
		for _, e := range ents {
			if !strings.HasPrefix(e.Name(), "data-") { // set aside for a person to compare
				left = append(left, d+"/"+e.Name())
			}
		}
	}
	ents, _ := os.ReadDir(filepath.Join(f.dir, "run", "backups"))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "partial-") {
			left = append(left, "backups/"+e.Name())
		}
	}
	if n, _ := os.ReadDir(filepath.Join(f.dir, "run", "releases")); len(n) > 2 {
		left = append(left, fmt.Sprintf("%d releases", len(n)))
	}
	if len(left) > 0 {
		return "", fmt.Errorf("seed %d: these were left behind: %s", seed, strings.Join(left, ", "))
	}
	mu.Lock()
	defer mu.Unlock()
	return fmt.Sprintf("The power went %d times during the very first start, %d times at random moments of an update or a backup, and %d times while a bad version was tried and undone. It always came back by itself, within %s at the slowest, with the old version or the new one whole. All %d claims saved around the cuts were there once, and no half-made copies stayed behind.", first, cuts, undone, short(slowest), len(saved)), nil
}
