package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loadedmile/ops/alert"
	"loadedmile/ops/backup"
	"loadedmile/ops/disk"
	"loadedmile/ops/leaks"
	"loadedmile/ops/parts"
	"loadedmile/ops/pg"
	"loadedmile/ops/proc"
)

// Runner is one running copy of the whole system.
type Runner struct {
	only  *os.File // held for as long as this runs
	doors []Site   // pages with a name of their own
	Config
	desk   *alert.Desk
	srv    *pg.Server
	store  backup.Store
	log    *leaks.Log
	dbUp   atomic.Bool
	dbBack atomic.Int64 // when the database last came back

	ctx  context.Context // ends everything this runner started
	end  context.CancelFunc
	back sync.WaitGroup

	job sync.Mutex // one backup, update or restore at a time

	mu      sync.Mutex
	units   []*unit
	found   []parts.Part
	broken  map[string]string // programs that could not be built
	logs    map[string]*leaks.Log
	told    map[string]time.Time
	hidden  int
	st      saved
	room    disk.Room
	gave    time.Time // when emergency space last went back; only watchDisk uses it
	dbWhy   string
	doing   string
	started time.Time
	rests   int // database restarts
}

// saved is what must survive a restart of this program.
type saved struct {
	Current   string          `json:"current"`
	Previous  string          `json:"previous,omitempty"`
	Ports     map[string]int  `json:"ports"`
	Updating  *updating       `json:"updating,omitempty"`
	KeysAt    time.Time       `json:"keysMade,omitzero"`
	Restoring string          `json:"restoring,omitempty"` // the backup that is being put back
	Updates   []Update        `json:"updates,omitempty"`
	Tests     []backup.Result `json:"restoreTests,omitempty"`
	Backup    *Attempt        `json:"lastBackup,omitempty"`
	Second    *Attempt        `json:"lastCopy,omitempty"`
}

// Attempt is the outcome of the last backup.
type Attempt struct {
	At    time.Time `json:"at"`
	OK    bool      `json:"ok"`
	Good  time.Time `json:"lastGood"`
	Error string    `json:"error,omitempty"`
}

type updating struct {
	To     string            `json:"to"`
	Frozen map[string]string `json:"frozen"`          // database to its untouched copy
	Files  string            `json:"files,omitempty"` // untouched copy of the parts' own files
	Whole  bool              `json:"whole,omitempty"` // every copy is complete, and the new version may have started
	Back   bool              `json:"back,omitempty"`  // the copies are being put back, which has to be finished
}

func (r *Runner) path(p ...string) string { return filepath.Join(append([]string{r.Dir}, p...)...) }

func (r *Runner) say(f string, a ...any) {
	s, _ := leaks.Clean(fmt.Sprintf(f, a...))
	_, _ = r.log.Write([]byte(s + "\n"))
	r.Say(s)
}

func (r *Runner) save() error {
	r.mu.Lock()
	b, err := json.MarshalIndent(r.st, "", " ")
	r.mu.Unlock()
	if err != nil {
		return err
	}
	return disk.Write(r.path("state.json"), b, 0o600)
}

// Open gets everything ready except the parts: folders, keys, alerts and the database.
func Open(ctx context.Context, c Config) (out *Runner, err error) {
	dir, err := filepath.Abs(c.Dir)
	if err != nil {
		return nil, err
	}
	c.Dir = dir
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return nil, err
	}
	// Two of these on the same data would restart each other's parts and stop each other's database.
	only, err := proc.Only(filepath.Join(dir, "only-one"))
	if errors.Is(err, proc.ErrHeld) {
		return nil, fmt.Errorf("this already runs with the data in %s. Look at its status page, or stop it first", dir)
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		if out == nil {
			_ = only.Close()
		}
	}()
	if c.PG == "" {
		find := pg.FindBin
		if c.AdminDB == "" {
			find = func() (string, error) { return pg.BinFor(filepath.Join(c.Dir, "postgres")) }
		}
		if c.PG, err = find(); err != nil {
			return nil, err
		}
	}
	r := &Runner{Config: c, only: only, store: backup.Store{Dir: c.Backups, Keep: c.Keep}, logs: map[string]*leaks.Log{}, told: map[string]time.Time{}, broken: map[string]string{}, started: time.Now(), st: saved{Ports: map[string]int{}}}
	if err := os.MkdirAll(r.path("logs"), 0o700); err != nil {
		return nil, err
	}
	r.log = leaks.OpenLog(r.path("logs"), "ops")
	b, err := os.ReadFile(r.path("state.json"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &r.st); err != nil {
			return nil, fmt.Errorf("%s is damaged: %w", r.path("state.json"), err)
		}
		if r.st.Ports == nil {
			r.st.Ports = map[string]int{}
		}
	}
	if r.PublicKey == "" {
		if r.PublicKey, err = backup.Public(r.KeyFile); errors.Is(err, fs.ErrNotExist) {
			if !r.Testing {
				return nil, errors.New("backups have no key. Make one with \"keygen\" on another computer, keep the file there, and set LM_BACKUP_PUBLIC_KEY_FILE here to the .pub file")
			}
			r.PublicKey, err = backup.NewKey(r.KeyFile)
		}
		if err != nil {
			return nil, err
		}
	}
	r.desk = alert.New(r.path("alerts.jsonl"), c.Senders...)
	r.ctx, r.end = context.WithCancel(context.WithoutCancel(ctx))
	if c.AdminDB != "" {
		r.srv = pg.Remote(c.PG, c.AdminDB)
	} else {
		port, err := r.pgPort()
		if err != nil {
			return nil, err
		}
		if r.srv, err = pg.Local(c.PG, r.path("postgres"), port); err != nil {
			return nil, err
		}
	}
	r.say("Starting PostgreSQL")
	if err := r.srv.Start(ctx); err != nil {
		return nil, err
	}
	r.dbUp.Store(true)
	if err := r.sweep(ctx); err != nil {
		return nil, err
	}
	return r, r.save()
}

func (r *Runner) pgPort() (int, error) {
	if p := r.st.Ports["postgres"]; p != 0 {
		return p, nil // it may still be running from before
	}
	p, err := pg.FreePort(5439)
	r.st.Ports["postgres"] = p
	return p, err
}

// Guard starts the watchers that run beside the parts.
func (r *Runner) Guard() {
	r.back.Go(r.watchDB)
	r.back.Go(r.watchDisk)
	if r.BackupEvery > 0 {
		r.back.Go(r.schedule)
	}
	if r.Alive != "" {
		r.back.Go(r.alive)
	}
}

// Close stops the parts, then the database.
func (r *Runner) Close() error {
	r.say("Stopping")
	r.end()
	r.stopParts(r.live())
	r.back.Wait()
	r.job.Lock()
	defer r.job.Unlock()
	err := r.srv.Stop()
	r.desk.Close()
	r.mu.Lock()
	for _, l := range r.logs {
		_ = l.Close()
	}
	r.mu.Unlock()
	_ = r.log.Close()
	_ = r.only.Close()
	return err
}

func (r *Runner) live() []*unit { r.mu.Lock(); defer r.mu.Unlock(); return slices.Clone(r.units) }

// Leave says no patient detail got out, only that one was stopped.
func (r *Runner) leak(part string) func([]string) {
	return func(kinds []string) {
		r.mu.Lock()
		r.hidden++
		soon := time.Since(r.told[part]) < time.Hour
		if !soon {
			r.told[part] = time.Now()
		}
		r.mu.Unlock()
		if !soon {
			r.desk.Tell("leak:"+part, part+" tried to log something private", "It was hidden before it was written ("+strings.Join(kinds, ", ")+"). The part should stop logging it")
		}
	}
}

func (r *Runner) logFor(name string) *leaks.Log {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.logs[name] == nil {
		r.logs[name] = leaks.OpenLog(r.path("logs"), name)
		r.logs[name].OnLeak = r.leak(name)
	}
	return r.logs[name]
}

// LastWords gives the last lines of a part's log, for a person who is testing.
func (r *Runner) LastWords(name string, n int) []string {
	b, err := os.ReadFile(filepath.Join(r.path("logs"), name+".log"))
	if err != nil {
		return nil
	}
	l := strings.Split(strings.TrimSpace(string(b[max(0, len(b)-8000):])), "\n")
	return l[max(0, len(l)-n):]
}

// make prepares the programs of a release to run against srv. Ports are kept
// from one start to the next so that links keep working. trial gets its own.
func (r *Runner) make(ctx context.Context, rel string, found []parts.Part, srv *pg.Server, trial bool) ([]*unit, error) {
	urls, ports, taken := map[string]string{}, map[string]int{}, map[int]bool{}
	r.mu.Lock()
	known := maps.Clone(r.st.Ports)
	r.mu.Unlock()
	for _, p := range known {
		taken[p] = true
	}
	for _, p := range found { // a part that uses several ports may have grown into its neighbour
		for _, q := range p.Processes {
			for i := 1; i < q.Ports && known[q.Name] != 0; i++ {
				if taken[known[q.Name]+i] {
					delete(known, q.Name)
				}
			}
			for i := 1; i < q.Ports && known[q.Name] != 0; i++ {
				taken[known[q.Name]+i] = true
			}
		}
	}
	// Another program may have taken an address while this one was off. With
	// names on the internet the way in front knows the numbers, so they stay.
	for _, p := range found {
		for _, q := range p.Processes {
			if port := known[q.Name]; port != 0 && !trial && !q.Worker && (r.Domain == "" || len(p.Sites) == 0) {
				if by := occupied(port, max(1, q.Ports)); by != 0 {
					r.say("%s gets a new address, because another program uses 127.0.0.1:%d", q.Name, by)
					delete(known, q.Name)
				}
			}
		}
	}
	next := 8100
	for _, p := range found {
		for _, q := range p.Processes {
			port := known[q.Name]
			if port == 0 || trial {
				var err error
				if port, err = freePort(next, max(1, q.Ports), taken); err != nil {
					return nil, err
				}
			}
			ports[q.Name] = port
			urls[q.Name] = fmt.Sprintf("http://127.0.0.1:%d", port)
		}
	}
	names, sites := r.sites(found, ports)
	var out []*unit
	dbs := map[string]string{}
	secret := func(name string) (string, error) {
		if trial {
			return pg.Secret(filepath.Join(srv.Dir, name+".secret"))
		}
		return pg.Secret(r.path("secrets", name+".secret"))
	}
	folder := func(name string) string {
		if trial {
			return filepath.Join(srv.Dir, "data-"+name)
		}
		return r.path("data", name)
	}
	ensure := func(p parts.Part) error {
		if dbs[p.Database] != "" {
			return nil
		}
		pass, err := secret(p.Database)
		if err == nil {
			dbs[p.Database], err = srv.Ensure(ctx, p.Database, pass)
		}
		return err
	}
	// others fills in {read:part}, a database login that can only read, and
	// {data:part}, that part's folder. A part that is not here gives nothing.
	others := func(q parts.Process) (parts.Process, error) {
		var pairs []string
		for _, x := range found {
			name := "{read:" + x.Name + "}"
			if q.Mentions(name) {
				if err := ensure(x); err != nil {
					return q, err
				}
				pass, err := secret(x.Database + "_reader")
				if err != nil {
					return q, err
				}
				link, err := srv.Reader(ctx, x.Database, x.Database+"_reader", pass)
				if err != nil {
					return q, err
				}
				pairs = append(pairs, name, link)
			}
			pairs = append(pairs, "{data:"+x.Name+"}", folder(x.Name))
		}
		pairs = append(append(pairs, names...), "{ops}", "http://"+r.Page)
		return q.With(strings.NewReplacer(pairs...)), nil
	}
	gate := slices.ContainsFunc(found, func(p parts.Part) bool { return p.Name == Gate && len(p.Processes) > 0 })
	for _, p := range found {
		for _, q := range p.Processes {
			bin := filepath.Join(rel, "bin", q.Name+exe())
			if _, err := os.Stat(bin); err != nil || (trial && q.NoTrial) {
				continue
			}
			if err := ensure(p); err != nil {
				return nil, err
			}
			whole := q
			for _, body := range p.Config { // what its settings files name counts too
				whole.Setup = append(slices.Clone(whole.Setup), string(body))
			}
			asks := func(name string) bool {
				return whole.Mentions("{read:"+name+"}") || whole.Mentions("{url:"+name+"}") || whole.Mentions("{url:"+name+"+") || whole.Mentions("{data:"+name+"}")
			}
			q, err := others(q)
			if err != nil {
				return nil, err
			}
			u := &unit{Process: q, bin: bin, port: ports[q.Name], state: Stopped, since: time.Now(), done: make(chan struct{})}
			u.share = func(ctx context.Context) error { return srv.Share(ctx, p.Database) }
			u.dir = filepath.Join(rel, "src", filepath.FromSlash(p.Name))
			data := r.path("data", p.Name)
			extra := []string{"LISTEN=" + fmt.Sprintf("127.0.0.1:%d", u.port), "LM_TEST=1"}
			if trial {
				data = filepath.Join(srv.Dir, "data-"+p.Name)
				extra = append(extra, "LM_TRIAL=1")
			}
			if !r.Testing && !trial {
				extra = extra[:1]
			}
			if r.Memory > 0 { // Go programs tidy up harder as they come near this
				extra = append(extra, fmt.Sprintf("GOMEMLIMIT=%d", r.Memory/10*8))
			}
			if err := errors.Join(os.MkdirAll(data, 0o700), p.Files.Lay(data)); err != nil {
				return nil, err
			}
			if err := p.Config.Write(data, func(s string) (string, error) {
				x, err := others(parts.Process{Args: []string{s}})
				if err != nil {
					return "", err
				}
				return fill(x.Args[0], u.port, dbs[p.Database], data, urls), nil
			}); err != nil {
				return nil, err
			}
			more, err := secretsFor(r.path("secrets", p.Name+".env"))
			if err != nil {
				return nil, err
			}
			if !trial { // a trial never gets the keys that reach the outside world
				extra = append(extra, more...)
			}
			if r.SignIn && gate {
				more, err := signIn(p, folder(Gate), found, secret)
				if err != nil {
					return nil, err
				}
				extra = append(extra, more...)
				if p.Service != "" && !trial {
					u.serviceKey, u.keyFile = p.Service, r.path("secrets", p.Name+"-access.secret")
				}
			}
			u.env = partEnv(q, u.port, dbs[p.Database], data, urls, extra...)
			u.Args = slices.Clone(q.Args)
			if r.Local && !trial {
				u.Args = append(u.Args, q.Local...)
			}
			if r.Domain != "" && !trial {
				u.Args = append(u.Args, q.Site...)
				for _, x := range r.after(p, sites) {
					for _, a := range q.Each {
						u.Args = append(u.Args, strings.NewReplacer("{name}", x.Name, "{at}", x.URL).Replace(a))
					}
				}
			}
			if r.SignIn && gate && !trial {
				u.Args = append(u.Args, q.SignIn...)
			}
			for i, a := range u.Args {
				u.Args[i] = fill(a, u.port, dbs[p.Database], data, urls)
			}
			u.Setup = slices.Clone(q.Setup)
			for i, a := range u.Setup {
				u.Setup[i] = fill(a, u.port, dbs[p.Database], data, urls)
			}
			if r.Local && !trial && len(q.Sample) > 0 {
				u.sampled = filepath.Join(data, sampleFile)
				for _, a := range q.Sample {
					u.Sample = append(u.Sample[:len(u.Sample):len(u.Sample)], fill(a, u.port, dbs[p.Database], data, urls))
				}
			}
			u.log = r.logFor(q.Name)
			u.asks = asks
			out = append(out, u)
		}
	}
	for _, u := range out {
		for _, o := range out {
			if o.Name == Gate && u.serviceKey != "" {
				u.gate = o
			}
			// Behind the gate every part reads the gate's keys as it starts.
			if o != u && (u.asks(o.Name) || r.SignIn && o.Name == Gate) {
				u.after = append(u.after, o)
			}
		}
	}
	if !trial {
		r.mu.Lock()
		maps.Copy(r.st.Ports, ports)
		r.doors = sites
		r.mu.Unlock()
	}
	return out, nil
}

// Site is a page people open by name, and where it really is on this computer.
type Site struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	To   string `json:"to"`
}

// sites works out the address of every page that has a name. Without a domain
// they are ports on this computer. pairs fill in the {site:name} placeholders.
func (r *Runner) sites(found []parts.Part, ports map[string]int) (pairs []string, out []Site) {
	for _, p := range found {
		if len(p.Processes) == 0 {
			continue
		}
		first := ports[p.Processes[0].Name]
		for _, name := range slices.Sorted(maps.Keys(p.Sites)) {
			to := net.JoinHostPort("127.0.0.1", strconv.Itoa(first+p.Sites[name]))
			at := "http://" + to
			if r.Domain != "" {
				at = "https://" + name + "." + r.Domain
			}
			pairs, out = append(pairs, "{site:"+name+"}", at), append(out, Site{name, at, to})
		}
	}
	return pairs, out
}

// Logins lists the files with logins of made-up people, by part.
func (r *Runner) Logins() map[string]string {
	out := map[string]string{}
	list, _ := filepath.Glob(r.path("data", "*", sampleFile))
	for _, f := range list {
		if b, err := os.ReadFile(f); err == nil && bytes.Contains(bytes.ToLower(b), []byte("password")) {
			out[filepath.Base(filepath.Dir(f))] = f
		}
	}
	return out
}

// sampleFile says in a part's folder that made-up data is in, and what the part said about it.
const sampleFile = "loaded-mile-sample.txt"

// after lists a part's pages without its first one.
func (r *Runner) after(p parts.Part, all []Site) []Site {
	return slices.DeleteFunc(slices.Clone(all), func(s Site) bool { n, mine := p.Sites[s.Name]; return !mine || n == 0 })
}

// Gate is the part everybody signs in at.
const Gate = "access"

// signIn is what a part is told once people come through the gate only: where
// the gate's public keys are, its own key for programs, and the keys of the
// parts it asks things of. The gate itself is told nothing.
func signIn(p parts.Part, gate string, found []parts.Part, secret func(string) (string, error)) ([]string, error) {
	if p.Name == Gate {
		return nil, nil
	}
	out := []string{"LM_ACCESS_KEYS=" + filepath.Join(gate, "keys", "public.txt")}
	for _, o := range found {
		if o.Own == "" || o.Name != p.Name && !slices.Contains(p.Uses, o.Name) {
			continue
		}
		key, err := secret(o.Name + "-programs")
		if err != nil {
			return nil, err
		}
		out = append(out, o.Own+"="+key)
	}
	return out, nil
}

// secretsFor reads KEY=value lines a part needs, such as a payer password.
func secretsFor(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		if k, _, ok := strings.Cut(line, "="); ok && k != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out, err
}

func (r *Runner) startParts(units []*unit) {
	for _, u := range units {
		ctx, stop := context.WithCancel(r.ctx)
		u.stop = stop
		u.set(Starting, "")
		go r.keep(ctx, u)
	}
	r.mu.Lock()
	r.units = units
	r.mu.Unlock()
}

func (r *Runner) stopParts(units []*unit) {
	for _, u := range units {
		if u.stop != nil {
			u.stop()
		}
	}
	for _, u := range units {
		if u.stop != nil {
			<-u.done
		}
	}
}

// settle waits until every part works, or says which does not.
func settle(ctx context.Context, units []*unit, longest time.Duration) error {
	end := time.Now().Add(longest)
	for {
		var bad []string
		for _, u := range units {
			if s, _ := u.now(); s != Well {
				bad = append(bad, u.Name)
			}
		}
		if len(bad) == 0 {
			return nil
		}
		if time.Now().After(end) || ctx.Err() != nil {
			return fmt.Errorf("not working: %s", strings.Join(bad, ", "))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Up copies the working folder, builds it and starts every part. This is the
// one command for a test computer. A part that does not build is reported, and
// the rest still start.
func (r *Runner) Up(ctx context.Context) error {
	r.job.Lock()
	defer r.job.Unlock()
	if err := r.recover(ctx); err != nil {
		return err
	}
	id := "work-" + time.Now().UTC().Format("20060102T150405")
	rel := r.path("releases", id)
	r.say("Copying and building the code")
	if err := CopyTree(r.Root, filepath.Join(rel, "src"), r.Dir); err != nil {
		return err
	}
	set, err := parts.Settings(r.Settings)
	if err != nil {
		return err
	}
	found, err := parts.Detect(filepath.Join(rel, "src"), set)
	if err != nil {
		return err
	}
	parts.Lacking(found)
	bad := r.buildAll(ctx, rel, found)
	units, err := r.make(ctx, rel, found, r.srv, false)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.found, r.broken = found, bad
	if r.st.Current != id {
		r.st.Previous = r.st.Current
	}
	r.st.Current = id
	r.mu.Unlock()
	if err := r.save(); err != nil {
		return err
	}
	r.startParts(units)
	r.tidy()
	for name, why := range bad {
		r.say("%s was left out: %s", name, why)
	}
	return nil
}

func (r *Runner) buildAll(ctx context.Context, rel string, found []parts.Part) map[string]string {
	bad := map[string]string{}
	for _, p := range found {
		if p.Problem != "" {
			continue
		}
		if err := Steps(ctx, filepath.Join(rel, "src", p.Name), p.Build); err != nil {
			bad[p.Name] = "a build step failed: " + plain(err)
			continue
		}
		if p.Command { // nothing to run, but it still has to be sound
			if err := compile(ctx, filepath.Join(rel, "src"), p.Name); err != nil {
				bad[p.Name] = err.Error()
			}
			continue
		}
		for name, err := range build(ctx, filepath.Join(rel, "src"), filepath.Join(rel, "bin"), p.Processes) {
			bad[name] = err.Error()
		}
	}
	return bad
}

// Serve starts the release that was running last, without building anything.
func (r *Runner) Serve(ctx context.Context) error {
	r.job.Lock()
	defer r.job.Unlock()
	if err := r.recover(ctx); err != nil {
		return err
	}
	r.mu.Lock()
	id := r.st.Current
	r.mu.Unlock()
	if id == "" {
		r.say("Nothing is installed yet. Run the update command to install a version")
		return nil
	}
	units, found, err := r.release(ctx, id, r.srv, false)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.found = found
	r.mu.Unlock()
	r.startParts(units)
	return r.save()
}

func (r *Runner) release(ctx context.Context, id string, srv *pg.Server, trial bool) ([]*unit, []parts.Part, error) {
	rel := r.path("releases", id)
	set, err := parts.Settings(r.settings(rel))
	if err != nil {
		return nil, nil, err
	}
	found, err := parts.Detect(filepath.Join(rel, "src"), set)
	if err != nil {
		return nil, nil, fmt.Errorf("release %s is missing: %w", id, err)
	}
	parts.Lacking(found)
	u, err := r.make(ctx, rel, found, srv, trial)
	return u, found, err
}

// settings is the parts.json that belongs to a release. The one in the checkout
// can be older than the version that is installed from it, or newer.
func (r *Runner) settings(rel string) string { return r.own(rel, r.Settings) }

// own gives a file of ours as the release has it, or else as the checkout has it.
func (r *Runner) own(rel, file string) string {
	in, err := filepath.Rel(r.Repo, file)
	if err != nil || !filepath.IsLocal(in) {
		return file
	}
	if f := filepath.Join(rel, "src", in); isFile(f) {
		return f
	}
	return file
}

func isFile(p string) bool { st, err := os.Stat(p); return err == nil && st.Mode().IsRegular() }

// tidy keeps the running release, the one before it and nothing else.
func (r *Runner) tidy() {
	r.mu.Lock()
	keep := []string{r.st.Current, r.st.Previous}
	r.mu.Unlock()
	ents, _ := os.ReadDir(r.path("releases"))
	for _, e := range ents {
		if !slices.Contains(keep, e.Name()) {
			_ = os.RemoveAll(r.path("releases", e.Name()))
		}
	}
}

// CopyTree copies the code, leaving out Git, this program's own data and
// whatever is in skip. This program's code goes along, because a part may use it.
func CopyTree(from, to, skip string) error {
	from, err := filepath.Abs(from)
	if err != nil {
		return err
	}
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		if d.IsDir() && (path == skip || rel == ".git" || d.Name() == "node_modules" || rel == filepath.Join("ops", ".run") || rel == filepath.Join("ops", "bin")) {
			return filepath.SkipDir
		}
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
}

// watchDB restarts our database server when it stops or stops answering.
func (r *Runner) watchDB() {
	misses := 0
	var broke, counted time.Time
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-time.After(min(r.Poll, 2*time.Second)):
		}
		err := r.srv.Ping(r.ctx)
		if r.ctx.Err() != nil {
			return
		}
		if err == nil {
			if !broke.IsZero() {
				r.dbBack.Store(time.Now().UnixMilli())
				took := time.Since(broke).Round(100 * time.Millisecond)
				if r.desk.IsOpen("database") {
					r.desk.Clear("database", fmt.Sprintf("The database is working again after %s", took))
				} else {
					r.desk.Tell("database", "The database failed and was restarted", fmt.Sprintf("It was working again after %s", took))
				}
				r.say("The database is working again after %s", took)
			}
			broke, misses = time.Time{}, 0
			r.dbUp.Store(true)
			r.setDB("")
			if time.Since(counted) > 20*time.Second {
				counted = time.Now()
				if open, most, err := r.srv.Crowd(r.ctx); err == nil {
					r.crowd(open, most)
				}
			}
			continue
		}
		misses++
		if broke.IsZero() {
			broke = time.Now()
		}
		if r.srv.Dir == "" {
			if misses >= 2 {
				r.dbUp.Store(false)
				r.setDB("not answering")
			}
			if time.Since(broke) > r.DownAfter {
				r.desk.Raise("database", alert.Critical, "The database is not answering", "It runs outside this program, so a person has to look")
			}
			continue
		}
		gone := !r.srv.Running(r.ctx)
		if !gone && misses < 5 {
			continue // busy, perhaps
		}
		r.dbUp.Store(false)
		r.setDB("restarting")
		r.mu.Lock()
		r.rests++
		r.mu.Unlock()
		r.say("The database stopped. Restarting it")
		ctx, cancel := context.WithTimeout(r.ctx, 90*time.Second)
		if gone {
			err = r.srv.Start(ctx)
		} else {
			err = r.srv.Kick(ctx)
		}
		cancel()
		if err != nil && time.Since(broke) > r.DownAfter && r.ctx.Err() == nil {
			r.setDB("down")
			r.desk.Raise("database", alert.Critical, "The database is down", "Restarting has not helped")
		}
	}
}

// crowd warns before the database has to turn parts away.
func (r *Runner) crowd(open, most int) {
	const key = "connections"
	switch {
	case open*100 >= most*85:
		r.desk.Raise(key, alert.Warning, "The database is running out of connections", fmt.Sprintf("%d of %d are in use. When none is left, parts cannot save. Restart the part that holds the most", open, most))
	case open*100 < most*70 && r.desk.IsOpen(key):
		r.desk.Clear(key, fmt.Sprintf("The database has room for connections again: %d of %d in use", open, most))
	}
}

func (r *Runner) setDB(why string) { r.mu.Lock(); r.dbWhy = why; r.mu.Unlock() }

// Limits, as a share of the space allowed.
const (
	roomWarn = 0.20
	roomLow  = 0.10
)

func (r *Runner) reserve() disk.Reserve {
	return disk.Reserve{Path: r.path("reserve"), Size: r.Reserve}
}

// watchDisk warns while there is still time, and makes room when there is not.
func (r *Runner) watchDisk() {
	for {
		r.checkDisk()
		select {
		case <-r.ctx.Done():
			return
		case <-time.After(r.Poll):
		}
	}
}

func (r *Runner) checkDisk() {
	room, err := disk.Measure(r.Dir, r.Limit)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.room = room
	r.mu.Unlock()
	mb := func(n int64) string { return fmt.Sprintf("%d MB", n>>20) }
	switch s := room.Share(); {
	case s >= roomWarn:
		r.gave = time.Time{}
		if r.desk.IsOpen("disk") {
			r.desk.Clear("disk", "There is enough disk space again, "+mb(room.Free)+" free")
		}
		if r.desk.IsOpen("disk-last") {
			r.desk.Clear("disk-last", "The emergency disk space is being set aside again")
		}
		if err := r.reserve().Hold(room); err != nil {
			r.say("The emergency space could not be set aside: %s", plain(err))
		}
	case s >= roomLow:
		r.desk.Raise("disk", alert.Warning, "Disk space is running low", mb(room.Free)+" left. Nothing has stopped yet")
	default:
		freed := r.makeRoom(room)
		detail := mb(room.Free) + " left."
		if freed > 0 {
			detail += " Clearing old logs, spare backups or emergency space gave back " + mb(freed) + "."
		}
		r.desk.Raise("disk", alert.Critical, "The disk is almost full", detail+" Updates are paused. A person has to free space or raise the limit")
		if r.Reserve > 0 && r.reserve().Needed(room) && r.reserve().Left() == 0 {
			r.desk.Raise("disk-last", alert.Critical, "The emergency disk space is used up", "Something is still filling the disk. The parts may stop saving work. A person has to free space now")
		}
	}
}

// makeRoom clears only what can be made again. The newest two backups always stay.
func (r *Runner) makeRoom(room disk.Room) (freed int64) {
	r.mu.Lock()
	for _, l := range r.logs {
		freed += l.Trim()
	}
	r.mu.Unlock()
	freed += r.log.Trim()
	if strings.HasPrefix(r.store.Dir, r.Dir) && r.job.TryLock() {
		freed += r.store.Shrink(2)
		r.job.Unlock()
	}
	// The emergency space is for when there is nothing else, and goes slowly so
	// that some is left once the thing filling the disk has stopped.
	if freed == 0 && r.reserve().Needed(room) && time.Since(r.gave) >= 10*r.Poll {
		if freed = r.reserve().Release(); freed > 0 {
			r.gave = time.Now()
		}
	}
	if freed > 0 {
		r.say("The disk is almost full. Cleared %d MB", freed>>20)
	}
	return freed
}

// schedule makes backups and tests them on time.
func (r *Runner) schedule() {
	for {
		r.mu.Lock()
		due := r.st.Backup == nil || time.Since(r.st.Backup.At) >= r.BackupEvery
		test := r.TestEvery > 0 && (len(r.st.Tests) == 0 || time.Since(r.st.Tests[0].At) >= r.TestEvery)
		busy := len(r.units) == 0
		for _, u := range r.units {
			if s, _ := u.now(); s == Starting {
				busy = true // let the parts make their tables first
			}
		}
		r.mu.Unlock()
		if due && !busy {
			_, _ = r.Backup(r.ctx, "schedule")
		} else if _, err := os.Stat(r.KeyFile); test && !due && !busy && err == nil {
			_ = r.TestRestore(r.ctx, "")
		}
		r.mu.Lock()
		again := r.Second != "" && r.st.Backup != nil && (r.st.Second == nil || !r.st.Second.OK && time.Since(r.st.Second.At) > min(r.BackupEvery, 10*time.Minute))
		r.mu.Unlock()
		if again && !due && !busy { // the drive may be back
			done := r.begin("copying backups")
			r.copyAway(r.ctx)
			done()
		}
		wait := max(time.Second, min(r.BackupEvery/10, time.Minute))
		if busy {
			wait = min(wait, 3*time.Second)
		}
		select {
		case <-r.ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (r *Runner) begin(what string) func() {
	r.job.Lock()
	r.mu.Lock()
	r.doing = what
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		r.doing = ""
		r.mu.Unlock()
		r.job.Unlock()
	}
}

// Backup makes one now.
func (r *Runner) Backup(ctx context.Context, why string) (backup.Manifest, error) {
	defer r.begin("backing up")()
	return r.backup(ctx, why)
}

func (r *Runner) backup(ctx context.Context, why string) (backup.Manifest, error) {
	m, err := r.store.Make(ctx, r.srv, r.path("data"), r.PublicKey, why)
	if ctx.Err() != nil && err != nil {
		return m, err
	}
	a := &Attempt{At: time.Now().UTC(), OK: err == nil}
	r.mu.Lock()
	if r.st.Backup != nil {
		a.Good = r.st.Backup.Good
	}
	if err == nil {
		a.Good = a.At
	} else {
		a.Error = plain(err)
	}
	r.st.Backup = a
	r.mu.Unlock()
	if e := r.save(); e != nil {
		r.say("The state could not be saved: %s", plain(e))
	}
	if err != nil {
		r.desk.Raise("backup", alert.Critical, "A backup failed", plain(err))
		r.say("Backup failed: %s", plain(err))
		return m, err
	}
	r.desk.Clear("backup", "Backups are working again")
	files := ""
	if n := len(m.Folders); n > 0 {
		files = " and the files of " + count(n, "part")
	}
	r.say("Backed up %s%s in %s", count(len(m.Databases), "database"), files, m.Took)
	r.copyAway(ctx)
	return m, nil
}

// copyAway puts the backups in the second place too. The caller holds the job.
func (r *Runner) copyAway(ctx context.Context) {
	if r.Second == "" {
		return
	}
	r.mu.Lock()
	old := r.st.Second
	r.mu.Unlock()
	n, err := r.store.CopyAway(ctx, r.Second, old == nil || old.Good.IsZero())
	if ctx.Err() != nil {
		return
	}
	a := &Attempt{At: time.Now().UTC(), OK: err == nil}
	if err == nil {
		a.Good = a.At
	} else {
		a.Error = plain(err)
		if old != nil {
			a.Good = old.Good
		}
	}
	r.mu.Lock()
	r.st.Second = a
	r.mu.Unlock()
	if e := r.save(); e != nil {
		r.say("The state could not be saved: %s", plain(e))
	}
	if err != nil {
		level := alert.Warning
		if !a.Good.IsZero() && time.Since(a.Good) > 24*time.Hour {
			level = alert.Critical
		}
		r.desk.Raise("backup-copy", level, "Backups are not reaching their second place", "They are still made on this computer. "+plain(err))
		r.say("The second copy failed: %s", plain(err))
		return
	}
	r.desk.Clear("backup-copy", "Backups are reaching their second place again")
	if n > 0 {
		r.say("Copied %s to the second place", count(n, "backup"))
	}
}

// alive asks for an address every minute. When the requests stop, the service
// behind it calls a person. That is how anyone hears that this whole computer
// died. Nothing about the software goes along.
func (r *Runner) alive() {
	for misses := 0; ; {
		if err := alert.Ping(r.ctx, r.Alive); err == nil {
			misses = 0
			r.desk.Clear("alive", "The outside monitor can be reached again")
		} else if misses++; misses == 5 && r.ctx.Err() == nil {
			r.desk.Raise("alive", alert.Warning, "The outside monitor cannot be reached", "It may call you although the software is working: "+plain(err))
		}
		select {
		case <-r.ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// TestRestore restores a backup on an empty server and compares every row.
func (r *Runner) TestRestore(ctx context.Context, id string) backup.Result {
	defer r.begin("testing a restore")()
	m, err := r.store.Get(id)
	res := backup.Result{At: time.Now().UTC()}
	if err != nil {
		res.Error = plain(err)
	} else {
		res = r.store.Rehearse(ctx, m, r.KeyFile, r.PG, r.path("tmp"), nil)
	}
	if ctx.Err() != nil {
		return res
	}
	r.mu.Lock()
	r.st.Tests = slices.Insert(r.st.Tests, 0, res)
	r.st.Tests = r.st.Tests[:min(len(r.st.Tests), 20)]
	r.mu.Unlock()
	_ = r.save()
	if res.OK {
		r.desk.Clear("restore", "The restore test passes again")
		r.say("Restore test passed: %d rows in %d tables and %s came back the same, in %s", res.Rows, res.Tables, count(res.Files, "file"), res.Took)
	} else {
		r.desk.Raise("restore", alert.Critical, "A restore test failed", "The backups may not be usable: "+res.Error)
		r.say("Restore test failed: %s", res.Error)
	}
	return res
}

// Restore puts a backup in place of the live data. The live data is set aside, not deleted.
func (r *Runner) Restore(ctx context.Context, id string) error {
	defer r.begin("restoring a backup")()
	m, err := r.store.Get(id)
	if err != nil {
		return err
	}
	r.say("Stopping the parts to restore the backup from %s", m.At.Format(time.RFC1123))
	r.stopParts(r.live())
	mark := func(id string) error { r.mu.Lock(); r.st.Restoring = id; r.mu.Unlock(); return r.save() }
	if err := mark(id); err != nil {
		return err
	}
	defer mark("") //nolint:errcheck // saved again with the next change
	for _, d := range m.Databases {
		kept, err := r.store.Replace(ctx, m, d.Database, r.KeyFile, r.srv, "replaced")
		if err != nil {
			r.say("Restoring %s failed: %s. The data that was live is still in place", d.Database, plain(err))
			_ = r.again(ctx)
			return err
		}
		if kept != "" {
			r.say("%s is restored. What was live before is kept as %s", d.Database, kept)
		} else {
			r.say("%s is restored", d.Database)
		}
	}
	for _, f := range m.Folders {
		incoming, err := os.MkdirTemp(r.path("data"), ".incoming-")
		if err == nil {
			err = r.store.Unpack(ctx, m, f, r.KeyFile, incoming)
		}
		var kept string
		if err == nil {
			kept, err = backup.SwapFolder(r.path("data", f.Part), incoming, r.path("aside"))
		}
		if err != nil {
			_ = os.RemoveAll(incoming)
			r.say("Restoring the files of %s failed: %s. The files that were live are still in place", f.Part, plain(err))
			_ = r.again(ctx)
			return err
		}
		r.say("The files of %s are restored. What was live before is kept in %s", f.Part, kept)
	}
	if err := r.again(ctx); err != nil {
		return err
	}
	r.desk.Clear("restore-cut", "The backup was restored whole")
	return settle(ctx, r.live(), r.StartMax)
}

// again starts the current release after it was stopped.
func (r *Runner) again(ctx context.Context) error {
	r.mu.Lock()
	id := r.st.Current
	r.mu.Unlock()
	if id == "" {
		return nil
	}
	units, _, err := r.release(ctx, id, r.srv, false)
	if err != nil {
		return err
	}
	r.startParts(units)
	return nil
}

// Settle waits until every part works.
func (r *Runner) Settle(ctx context.Context, longest time.Duration) error {
	return settle(ctx, r.live(), longest)
}
