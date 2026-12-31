package run

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"loadedmile/ops/alert"
	"loadedmile/ops/backup"
	"loadedmile/ops/leaks"
	"loadedmile/ops/parts"
	"loadedmile/ops/pg"
	"loadedmile/ops/proc"
)

// Update is the record of one update.
type Update struct {
	At     time.Time `json:"at"`
	From   string    `json:"from,omitempty"`
	To     string    `json:"to"`
	Result string    `json:"result"` // updated, refused, undone
	Why    string    `json:"why,omitempty"`
	Took   string    `json:"took"`
	Away   string    `json:"away,omitempty"` // how long the parts were stopped
}

// ErrRefused means the live system was never touched.
var ErrRefused = errors.New("refused before anything live was touched")

// ErrUndone means the update failed and the old version is running again.
var ErrUndone = errors.New("the update failed and was undone")

// Update installs a version from Git. It is checked, built and tried on a copy
// of the data first. If it then misbehaves for real, it is undone.
func (r *Runner) Update(ctx context.Context, ref string) (u Update, err error) {
	defer r.begin("updating")()
	start := time.Now()
	r.mu.Lock()
	u = Update{At: start.UTC(), From: r.st.Current, To: ref}
	r.mu.Unlock()
	defer func() {
		u.Took = time.Since(start).Round(time.Millisecond).String()
		switch {
		case err == nil:
			u.Result = "updated"
			r.say("Updated to %s in %s. The parts were stopped for %s", u.To, u.Took, u.Away)
		case errors.Is(err, ErrUndone):
			u.Result, u.Why = "undone", plain(err)
			r.desk.Tell("update", "An update was undone", plain(err)+". The old version is running")
		default:
			u.Result, u.Why = "refused", plain(err)
			r.desk.Tell("update", "An update was refused", plain(err)+". The live system was not touched")
			err = fmt.Errorf("%w: %w", ErrRefused, err)
		}
		if err != nil {
			r.say("Update %s: %s", u.Result, u.Why)
		}
		r.mu.Lock()
		r.st.Updates = slices.Insert(r.st.Updates, 0, u)
		r.st.Updates = r.st.Updates[:min(len(r.st.Updates), 20)]
		r.mu.Unlock()
		_ = r.save()
		r.tidy()
	}()

	r.mu.Lock()
	room, old := r.room, r.st.Current
	r.mu.Unlock()
	if room.Limit > 0 && room.Share() < roomLow {
		return u, errors.New("there is not enough disk space to update safely")
	}
	id, err := r.fetch(ctx, ref)
	if err != nil {
		return u, err
	}
	u.To = id
	if id == old {
		return u, errors.New("that version is already running")
	}
	rel := r.path("releases", id)
	r.say("Checking %s for passwords and patient details", id)
	allow, err := leaks.ReadAllowed(r.own(rel, filepath.Join(r.Repo, "ops", "scan-allow.json")))
	if err != nil {
		return u, err
	}
	bad, err := leaks.ScanTree(filepath.Join(rel, "src"), allow)
	if err != nil {
		return u, err
	}
	if len(bad) > 0 {
		return u, fmt.Errorf("the code holds %d things that look private, the first in %s", len(bad), bad[0])
	}
	r.say("Building %s", id)
	set, err := parts.Settings(r.settings(rel))
	if err != nil {
		return u, err
	}
	found, err := parts.Detect(filepath.Join(rel, "src"), set)
	if err != nil {
		return u, err
	}
	for name, why := range r.buildAll(ctx, rel, found) {
		return u, fmt.Errorf("%s: %s", name, why)
	}
	dbs, err := r.srv.Databases(ctx)
	if err != nil {
		return u, err
	}
	if len(dbs) > 0 {
		if _, err := r.backup(ctx, "before-update"); err != nil {
			return u, fmt.Errorf("the backup before the update failed: %w", err)
		}
	}
	r.say("Trying %s on a copy of the data", id)
	if err := r.trial(ctx, id, old, dbs); err != nil {
		return u, fmt.Errorf("the trial failed: %w", err)
	}

	// From here on the live system changes.
	r.say("Switching to %s", id)
	away := time.Now()
	r.stopParts(r.live())
	tag := fmt.Sprint(time.Now().UnixMilli())
	job := &updating{To: id, Frozen: map[string]string{}, Files: r.path("aside", "before-"+tag)}
	for _, db := range dbs {
		job.Frozen[db] = db + "_before_" + tag
	}
	r.mu.Lock()
	r.st.Updating = job // so that a crash in the middle is undone at the next start
	r.mu.Unlock()
	if err := r.save(); err != nil {
		return u, r.undo(ctx, "the state could not be saved: "+plain(err))
	}
	for _, db := range dbs {
		if err := backup.Freeze(ctx, r.srv, db, job.Frozen[db]); err != nil {
			return u, r.undo(ctx, "the data could not be set aside: "+plain(err))
		}
	}
	if err := backup.CopyFolder(ctx, r.path("data"), job.Files); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return u, r.undo(ctx, "the files could not be set aside: "+plain(err))
	}
	r.mu.Lock()
	job.Whole = true
	r.mu.Unlock()
	if err := r.save(); err != nil {
		return u, r.undo(ctx, "the state could not be saved: "+plain(err))
	}
	units, _, err := r.release(ctx, id, r.srv, false)
	if err != nil {
		return u, r.undo(ctx, plain(err))
	}
	r.startParts(units)
	if err := settle(ctx, units, r.StartMax); err != nil {
		return u, r.undo(ctx, "after the switch, "+plain(err))
	}
	u.Away = time.Since(away).Round(time.Millisecond).String()
	r.say("Watching %s for %s", id, r.Watch)
	if why := watch(ctx, units, r.Watch); why != "" {
		return u, r.undo(ctx, why)
	}
	r.mu.Lock()
	r.found, r.broken = found, map[string]string{}
	r.st.Previous, r.st.Current, r.st.Updating = old, id, nil
	r.mu.Unlock()
	if err := r.save(); err != nil {
		return u, r.undo(ctx, "the state could not be saved: "+plain(err))
	}
	r.dropFrozen(job)
	return u, nil
}

// watch returns why a new version is not good enough, or nothing.
func watch(ctx context.Context, units []*unit, d time.Duration) string {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if ctx.Err() != nil {
			return "the update was interrupted"
		}
		for _, u := range units {
			u.mu.Lock()
			s, n := u.state, u.restarts
			u.mu.Unlock()
			if n > 0 || s == Down {
				return u.Name + " failed while it was being watched"
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, u := range units {
		if s, _ := u.now(); s != Well {
			return u.Name + " was not working at the end of the watch"
		}
	}
	return ""
}

// undo brings the old version back. It keeps the data as it is when the old
// version can work with it, so nothing entered meanwhile is lost. Only when it
// cannot does the untouched copy go back, and then the newer data is set aside.
func (r *Runner) undo(ctx context.Context, why string) error {
	if r.ctx.Err() != nil {
		return errors.New("stopped in the middle of an update. The next start brings the old version back")
	}
	ctx = context.WithoutCancel(ctx)
	r.say("The new version is not good: %s. Going back", why)
	r.stopParts(r.live())
	fail := func(step string, err error) error {
		r.desk.Raise("undo", alert.Critical, "An update could not be undone", step+": "+plain(err)+". A person has to look now")
		return fmt.Errorf("%w, but %s: %w", ErrUndone, step, err)
	}
	r.mu.Lock()
	old, job := r.st.Current, r.st.Updating
	r.mu.Unlock()
	clear := func() error {
		r.mu.Lock()
		r.st.Updating = nil
		r.mu.Unlock()
		return r.save()
	}
	if old == "" {
		_ = clear()
		return fmt.Errorf("%w: %s. No version was installed before", ErrUndone, why)
	}
	if !job.Back { // else some of the copies are back already, and the rest has to follow
		units, _, err := r.release(ctx, old, r.srv, false)
		if err != nil {
			return fail("the old version could not be started", err)
		}
		r.startParts(units)
		longest := max(3*r.Poll+5*time.Second, r.StartMax/2)
		if err = settle(ctx, units, longest); err == nil {
			if bad := watch(ctx, units, 4*r.Poll); bad == "" {
				if err := clear(); err != nil {
					return fail("the state could not be saved", err)
				}
				r.dropFrozen(job)
				r.desk.Clear("undo", "The old version is running")
				return fmt.Errorf("%w: %s. The old version is back and no data was lost", ErrUndone, why)
			}
		}
		if !job.Whole { // the new version never ran, so the data is as it was, and a copy may be half made
			if err == nil {
				err = errors.New("it does not stay up")
			}
			return fail("the old version does not start again, although nothing was changed yet", err)
		}
		r.say("The old version cannot work with the changed data. Putting the untouched copy back")
		r.stopParts(r.live())
		r.mu.Lock()
		job.Back = true
		r.mu.Unlock()
		if err := r.save(); err != nil {
			return fail("the state could not be saved", err)
		}
	}
	have, err := r.srv.Everything(ctx)
	if err != nil {
		return fail("the databases could not be listed", err)
	}
	tag, kept := fmt.Sprint(time.Now().UnixMilli()), []string{}
	for db, frozen := range job.Frozen {
		if !slices.Contains(have, frozen) {
			continue // it was never changed
		}
		k, err := backup.Swap(ctx, r.srv, db, frozen, db+"_failed_"+tag)
		if err != nil {
			return fail("the data could not be put back", err)
		}
		kept = append(kept, k)
	}
	if _, err := os.Stat(job.Files); err == nil && job.Files != "" {
		k, err := backup.SwapFolder(r.path("data"), job.Files, r.path("aside"))
		if err != nil {
			return fail("the files could not be put back", err)
		}
		if k != "" {
			kept = append(kept, k)
		}
	}
	if err := r.again(ctx); err != nil {
		return fail("the old version could not be started", err)
	}
	if err := settle(ctx, r.live(), r.StartMax); err != nil {
		return fail("the old version does not work either", err)
	}
	if err := clear(); err != nil {
		return fail("the state could not be saved", err)
	}
	r.desk.Raise("undo-data", alert.Warning, "An undone update changed data", "Anything entered during the update is set aside in "+strings.Join(kept, ", ")+". A person should compare it")
	return fmt.Errorf("%w: %s. The old version is back with the data from just before the update; the newer data is kept in %s", ErrUndone, why, strings.Join(kept, ", "))
}

func (r *Runner) dropFrozen(job *updating) {
	if job == nil {
		return
	}
	if job.Files != "" {
		_ = os.RemoveAll(job.Files)
	}
	for _, f := range job.Frozen {
		_ = r.srv.Exec(r.ctx, "postgres", `drop database if exists "`+strings.ReplaceAll(f, `"`, `""`)+`" with (force)`)
	}
}

// recover undoes an update that was cut off, for example by a power failure.
func (r *Runner) recover(ctx context.Context) error {
	r.mu.Lock()
	job := r.st.Updating
	r.mu.Unlock()
	if job == nil {
		return nil
	}
	doing := func(what string) { r.mu.Lock(); r.doing = what; r.mu.Unlock() }
	doing("undoing an update that was cut off")
	defer doing("")
	r.desk.Tell("update", "An update was interrupted", "The old version is being brought back")
	if err := r.undo(ctx, "it was interrupted"); !errors.Is(err, ErrUndone) || r.desk.IsOpen("undo") {
		return err
	}
	r.stopParts(r.live())
	return nil
}

// sweep clears up after a power cut: servers and folders of tests that were
// going on, copies that nothing needs any more, and doors left shut.
func (r *Runner) sweep(ctx context.Context) error {
	ents, _ := os.ReadDir(r.path("tmp"))
	for _, e := range ents {
		dir := r.path("tmp", e.Name())
		pg.End(ctx, r.PG, filepath.Join(dir, "pg"))
		if err := os.RemoveAll(dir); err != nil {
			r.say("%s could not be deleted: %s", dir, plain(err))
		}
	}
	half, _ := filepath.Glob(filepath.Join(r.Backups, "partial-*")) // a backup that was being made
	were, _ := filepath.Glob(r.path("secrets", oldKeys+"*"))        // passwords that were being replaced
	for _, f := range append(half, were...) {
		_ = os.RemoveAll(f)
	}
	if err := r.srv.Open(ctx); err != nil {
		return err
	}
	r.mu.Lock()
	busy, restoring := r.st.Updating != nil, r.st.Restoring
	r.mu.Unlock()
	if restoring != "" {
		r.desk.Raise("restore-cut", alert.Critical, "Restoring a backup was cut off", "Some of the data is from the backup "+restoring+" and some is not. Restore it again now. What was live before is set aside, not deleted")
	}
	if busy {
		return nil // the copies are still needed to go back
	}
	all, err := r.srv.Everything(ctx)
	if err != nil {
		return err
	}
	for _, db := range all {
		if spare.MatchString(db) {
			if err := r.srv.Exec(ctx, "postgres", `drop database if exists "`+strings.ReplaceAll(db, `"`, `""`)+`" with (force)`); err != nil {
				return err
			}
		}
	}
	for _, d := range []string{r.path("aside", "before-*"), r.path("data", ".incoming-*")} {
		list, _ := filepath.Glob(d)
		for _, f := range list {
			_ = os.RemoveAll(f)
		}
	}
	return nil
}

// spare are copies made for one update or one restore only. Those a person may want to look at have other names.
var spare = regexp.MustCompile(`_(before|incoming)_[0-9]+$`)

// trial runs a version on a copy of the data, on a server of its own, with none
// of the keys that reach the outside world.
func (r *Runner) trial(ctx context.Context, id, old string, dbs []string) error {
	dir := r.path("tmp")
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, "trial-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o711); err != nil { //nolint:gosec // the database user has to pass through; the files inside stay private
		return err
	}
	port, err := pg.FreePort(0)
	if err != nil {
		return err
	}
	srv, err := pg.Local(r.PG, filepath.Join(tmp, "pg"), port)
	if err != nil {
		return err
	}
	if err := srv.Start(ctx); err != nil {
		return err
	}
	defer srv.Stop() //nolint:errcheck // the folder is deleted next
	if err := backup.Copy(ctx, r.srv, srv, dbs); err != nil {
		return err
	}
	parts, _ := os.ReadDir(r.path("data"))
	for _, p := range parts {
		if err := backup.CopyFolder(ctx, r.path("data", p.Name()), filepath.Join(srv.Dir, "data-"+p.Name())); err != nil {
			return err
		}
	}
	if err := r.tryOut(ctx, id, srv); err != nil {
		return err
	}
	if old != "" {
		// Can the old version still work once the new one has changed the tables?
		if err := r.tryOut(ctx, old, srv); err != nil {
			r.say("Undo plan: the old version needs its old data back, so a copy is kept ready")
		} else {
			r.say("Undo plan: the old version works with the new tables, so going back would lose nothing")
		}
	}
	return nil
}

func (r *Runner) tryOut(ctx context.Context, id string, srv *pg.Server) error {
	units, _, err := r.release(ctx, id, srv, true)
	if err != nil {
		return err
	}
	for _, u := range units {
		if err := u.prepare(ctx, r.StartMax); err != nil {
			return fmt.Errorf("%s: %w", u.Name, err)
		}
		cmd, exited, err := u.launch()
		if err != nil {
			return fmt.Errorf("%s could not be started: %w", u.Name, err)
		}
		defer proc.Stop(cmd, exited, 5*time.Second)
		if u.bare, err = u.ready(ctx, exited, r.StartMax); err != nil {
			return fmt.Errorf("%s: %w", u.Name, err)
		}
		u.done = exited
	}
	for end := time.Now().Add(r.Trial); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		for _, u := range units {
			select {
			case <-u.done:
				return fmt.Errorf("%s stopped during the trial", u.Name)
			default:
			}
		}
	}
	for _, u := range units {
		if !u.bare {
			if err := u.check(ctx); err != nil {
				return fmt.Errorf("%s: %w", u.Name, err)
			}
		}
	}
	return ctx.Err()
}

// fetch unpacks a version from Git into its own folder and returns its name.
func (r *Runner) fetch(ctx context.Context, ref string) (string, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", errors.New("say which version, for example origin/main")
	}
	git := func(a ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", append([]string{"-C", r.Repo}, a...)...)
	}
	if strings.HasPrefix(ref, "origin/") {
		if b, err := git("fetch", "--quiet", "origin", strings.TrimPrefix(ref, "origin/")).CombinedOutput(); err != nil {
			return "", fmt.Errorf("the newest code could not be fetched: %s", firstLine(string(b)))
		}
	}
	b, err := git("rev-parse", "--verify", "--quiet", ref+"^{commit}").Output()
	if err != nil {
		return "", fmt.Errorf("there is no version %s", ref)
	}
	sha := strings.TrimSpace(string(b))
	id := sha[:min(12, len(sha))]
	r.mu.Lock()
	keep := id == r.st.Current || id == r.st.Previous
	r.mu.Unlock()
	if keep {
		return id, nil // already unpacked; going back to it is fine
	}
	rel := r.path("releases", id)
	if err := os.RemoveAll(rel); err != nil {
		return "", err
	}
	cmd := git("archive", "--format=tar", sha)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	err = untar(out, filepath.Join(rel, "src"))
	_, _ = io.Copy(io.Discard, out)
	if e := cmd.Wait(); err == nil {
		err = e
	}
	return id, err
}

func untar(in io.Reader, to string) error {
	t := tar.NewReader(in)
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(h.Name)
		if !filepath.IsLocal(name) {
			continue
		}
		dst := filepath.Join(to, name)
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(dst, 0o755)
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			var f *os.File
			if f, err = os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644); err != nil {
				return err
			}
			_, err = io.Copy(f, t) //nolint:gosec // our own repository, and the disk guard is watching
			if e := f.Close(); err == nil {
				err = e
			}
		}
		if err != nil {
			return err
		}
	}
}

func firstLine(s string) string { s, _, _ = strings.Cut(strings.TrimSpace(s), "\n"); return s }
