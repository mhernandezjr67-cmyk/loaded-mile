package prove

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/ops/backup"
	"loadedmile/ops/parts"
	"loadedmile/ops/pg"
	"loadedmile/ops/run"
)

// realParts does to the software itself what the other drills do to the samples.
func realParts(f *field) (string, error) {
	c := run.Default(f.home)
	c.SignIn = true // as on a server
	c.Dir, c.Page, c.Senders, c.Say = f.conf.Dir, f.conf.Page, f.conf.Senders, f.conf.Say
	c.KeyFile, c.Backups, c.BackupEvery, c.TestEvery = f.conf.KeyFile, f.conf.Backups, 0, 0
	c.Poll, c.Limit, c.Reserve = f.conf.Poll, 4<<30, f.conf.Reserve
	f.conf = c
	var err error
	if f.r, err = run.Open(f.ctx, c); err != nil {
		return "", err
	}
	f.r.Guard()
	if err := f.r.Up(f.ctx); err != nil {
		return "", err
	}
	s := f.r.Status()
	if len(s.Parts) == 0 {
		return "", skip("No real part stays running yet")
	}
	for _, m := range s.Missing {
		if parts.Fault(m.Why) {
			return "", fmt.Errorf("%s: %s", m.Name, m.Why)
		}
	}
	if err := f.r.Settle(f.ctx, 90*time.Second); err != nil {
		return "", err
	}
	var words []string
	for _, p := range f.r.Status().Parts {
		if err := f.kill(p.Name); err != nil {
			return "", err
		}
		took, err := f.until(p.Name, p.Pid, 40*time.Second)
		if err != nil {
			return "", err
		}
		words = append(words, fmt.Sprintf("%s in %s", p.Name, short(took)))
	}
	if _, err := f.r.Backup(f.ctx, "by-hand"); err != nil {
		return "", err
	}
	res := f.r.TestRestore(f.ctx, "")
	if !res.OK {
		return "", errors.New(res.Error)
	}
	return fmt.Sprintf("Each was killed and came back: %s. Their %d tables and %d separate file(s) were then backed up and restored on an empty server with nothing different.", strings.Join(words, ", "), res.Tables, res.Files), nil
}

func crashPart(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	c := f.hire()
	pause(700 * time.Millisecond)
	p, err := f.part("frontdesk")
	if err != nil {
		return "", err
	}
	if err := f.kill("frontdesk"); err != nil {
		return "", err
	}
	took, err := f.until("frontdesk", p.Pid, 15*time.Second)
	if err != nil {
		return "", err
	}
	if _, err := f.inbox.wait("frontdesk failed and was restarted", 5*time.Second); err != nil {
		return "", err
	}
	pause(500 * time.Millisecond)
	n, err := c.leave()
	return fmt.Sprintf("It was working again after %s and a person was told. All %d claims saved before, during and after were there once.", short(took), n), err
}

func freezePart(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	p, err := f.part("frontdesk")
	if err != nil {
		return "", err
	}
	if err := freeze(p.Pid); err != nil {
		return "", err
	}
	took, err := f.until("frontdesk", p.Pid, 40*time.Second)
	if err != nil {
		return "", err
	}
	_, err = f.inbox.wait("frontdesk failed and was restarted", 5*time.Second)
	if err != nil {
		_, err = f.inbox.wait("frontdesk is working again", time.Second)
	}
	return fmt.Sprintf("The watchdog noticed that it stopped answering and replaced it in %s.", short(took)), err
}

func eatMemory(f *field) (string, error) {
	f.conf.Memory = 400 << 20
	if err := f.start(); err != nil {
		return "", err
	}
	p, err := f.part("frontdesk")
	if err != nil {
		return "", err
	}
	other, err := f.part("nightjob")
	if err != nil {
		return "", err
	}
	c := f.hire()
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Post(p.Page+"eat", "", nil)
	if err == nil {
		resp.Body.Close()
		return "", errors.New("the part took memory without end and nobody stopped it")
	}
	ended := time.Since(start)
	took, err := f.until("frontdesk", p.Pid, 20*time.Second)
	if err != nil {
		return "", err
	}
	if _, err := f.inbox.wait("frontdesk failed and was restarted", 5*time.Second); err != nil {
		return "", err
	}
	if o, err := f.part("nightjob"); err != nil || o.Pid != other.Pid {
		return "", fmt.Errorf("the other part was disturbed: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	n, err := c.leave()
	return fmt.Sprintf("At its limit of 400 MB it was ended, after %s, and worked again %s later. The other part and the database were not touched. %d claims entered, none lost.", short(ended), short(took), n), err
}

func killWorker(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	p, err := f.part("nightjob")
	if err != nil {
		return "", err
	}
	if err := f.kill("nightjob"); err != nil {
		return "", err
	}
	took, err := f.until("nightjob", p.Pid, 15*time.Second)
	if err != nil {
		return "", err
	}
	_, err = f.inbox.wait("nightjob failed", 5*time.Second)
	return fmt.Sprintf("It was working again after %s and a person was told.", short(took)), err
}

func crashLoop(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	times := 0
	for end := time.Now().Add(60 * time.Second); f.inbox.find("keeps failing") == nil; {
		if time.Now().After(end) {
			return "", errors.New("no one was told that it keeps failing")
		}
		if p, err := f.part("frontdesk"); err == nil && p.State == run.Well && f.kill("frontdesk") == nil {
			times++
			for q := p; q.Pid == p.Pid && q.State == run.Well; q, _ = f.part("frontdesk") {
				pause(10 * time.Millisecond)
			}
		}
		pause(10 * time.Millisecond)
	}
	if s := f.r.Status(); s.Overall != "bad" {
		return "", fmt.Errorf("the status page still says %q", s.Headline)
	}
	if p, err := f.part("nightjob"); err != nil || p.State != run.Well || p.Restarts != 0 {
		return "", errors.New("the other part was disturbed")
	}
	if _, err := f.until("frontdesk", 0, 20*time.Second); err != nil {
		return "", err
	}
	_, err := f.inbox.wait("frontdesk is working again", 5*time.Second)
	return fmt.Sprintf("After %d crashes it raised a critical alert, slowed its retries and kept the other part running. Once the crashing stopped it came back by itself and sent an all-clear.", times), err
}

func killDatabase(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	c := f.hire()
	pause(700 * time.Millisecond)
	before := c.count()
	b, err := os.ReadFile(filepath.Join(f.conf.Dir, "postgres", "data", "postmaster.pid"))
	if err != nil {
		return "", err
	}
	var pid int
	if _, err := fmt.Sscan(string(b), &pid); err != nil {
		return "", err
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return "", err
	}
	start := time.Now()
	if err := p.Kill(); err != nil {
		return "", err
	}
	for c.count() < before+20 {
		if time.Since(start) > 60*time.Second {
			return "", errors.New("claims could not be saved again within a minute")
		}
		pause(10 * time.Millisecond)
	}
	took := time.Since(start)
	if _, err := f.inbox.wait("database", 10*time.Second); err != nil {
		return "", err
	}
	if q, err := f.part("frontdesk"); err != nil || q.Restarts != 0 {
		return "", errors.New("a healthy part was restarted for no reason")
	}
	n, err := c.leave()
	return fmt.Sprintf("Claims were being saved again after %s and a person was told. All %d saved claims were there once, including those saved just before the kill.", short(took), n), err
}

func killWatchdog(f *field) (string, error) {
	if runtime.GOOS != "linux" {
		return "", skip("This drill needs Linux")
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(f.dir, "run")
	launch := func() (*exec.Cmd, run.Status, error) {
		cmd := exec.Command(self, "up", "--root", f.repo)
		cmd.Env = append(os.Environ(), "LM_REPO="+f.repo, "LM_DIR="+dir, "LM_PAGE=127.0.0.1:0", "LM_BACKUP_EVERY=0s")
		if err := cmd.Start(); err != nil {
			return nil, run.Status{}, err
		}
		for end := time.Now().Add(60 * time.Second); time.Now().Before(end); pause(50 * time.Millisecond) {
			var k run.Control
			b, err := os.ReadFile(filepath.Join(dir, "control.json"))
			if err != nil || json.Unmarshal(b, &k) != nil {
				continue
			}
			resp, err := http.Get("http://" + k.Addr + "/status.json")
			if err != nil {
				continue
			}
			var s run.Status
			err = json.NewDecoder(resp.Body).Decode(&s)
			resp.Body.Close()
			if err == nil && s.Overall == "good" && len(s.Parts) == 2 {
				return cmd, s, nil
			}
		}
		_ = cmd.Process.Kill()
		return nil, run.Status{}, errors.New("it did not come up")
	}
	cmd, s, err := launch()
	if err != nil {
		return "", err
	}
	if resp, err := http.Post(s.Parts[0].Page+"claims/LM-WATCHDOG", "", nil); err != nil || resp.StatusCode != http.StatusCreated {
		return "", errors.New("the claim was not saved")
	}
	// Somebody starts it a second time by mistake.
	again := exec.Command(self, "up", "--root", f.repo)
	again.Env = append(os.Environ(), "LM_REPO="+f.repo, "LM_DIR="+dir, "LM_PAGE=127.0.0.1:0", "LM_BACKUP_EVERY=0s")
	if b, err := again.CombinedOutput(); err == nil || !strings.Contains(string(b), "already runs") {
		return "", fmt.Errorf("a second one started on the same data: %s", b)
	}
	if resp, err := http.Post(s.Parts[0].Page+"claims/LM-WATCHDOG-2", "", nil); err != nil || resp.StatusCode != http.StatusCreated {
		return "", errors.New("the second start disturbed the first")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	pause(300 * time.Millisecond)
	for _, p := range s.Parts {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d/cmdline", p.Pid)); err == nil {
			if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", p.Pid)); len(b) > 0 {
				return "", fmt.Errorf("%s kept running on its own", p.Name)
			}
		}
	}
	start := time.Now()
	cmd, s, err = launch()
	if err != nil {
		return "", err
	}
	took := time.Since(start)
	resp, err := http.Get(s.Parts[0].Page + "claims")
	if err != nil {
		return "", err
	}
	var ids []string
	err = json.NewDecoder(resp.Body).Decode(&ids)
	resp.Body.Close()
	_ = cmd.Process.Signal(os.Interrupt)
	_ = cmd.Wait()
	if err != nil || len(ids) != 2 {
		return "", fmt.Errorf("a saved claim is gone: %v", ids)
	}
	return fmt.Sprintf("A second one, started by mistake on the same data, was turned away first. When the first was killed, its parts stopped with it, so none ran unwatched. Starting it again took %s with the data intact. On a server the system starts it again by itself.", short(took)), nil
}

func fillDisk(f *field) (string, error) {
	// A real small disk when we may make one, otherwise the limit alone.
	const size = 600 << 20
	real := false
	if runtime.GOOS == "linux" {
		dir := filepath.Join(f.dir, "disk")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		args := []string{"mount", "-t", "tmpfs", "-o", fmt.Sprintf("size=%d,mode=755", size), "tmpfs", dir}
		undo := []string{"umount", "-l", dir}
		if os.Geteuid() != 0 {
			args, undo = append([]string{"sudo", "-n"}, args...), append([]string{"sudo", "-n"}, undo...)
		}
		if exec.Command(args[0], args[1:]...).Run() == nil {
			defer func() { _ = exec.Command(undo[0], undo[1:]...).Run() }()
			if os.Geteuid() != 0 {
				_ = exec.Command("sudo", "-n", "chown", fmt.Sprint(os.Geteuid()), dir).Run()
			}
			real = true
			f.conf.Dir = dir
			f.conf.KeyFile, f.conf.Backups = filepath.Join(dir, "keys", "backup.key"), filepath.Join(dir, "backups")
		}
	}
	f.conf.Limit = size
	f.conf.Reserve = 96 << 20
	if err := f.start(); err != nil {
		return "", err
	}
	defer func() { f.close(); f.r = nil }() // before the disk goes away
	for range 4 {
		if _, err := f.r.Backup(f.ctx, "by-hand"); err != nil {
			return "", err
		}
	}
	c := f.hire()
	pause(time.Second)
	reserve := filepath.Join(f.conf.Dir, "reserve.1")
	if _, err := os.Stat(reserve); err != nil {
		return "", errors.New("no emergency space was set aside")
	}
	junk, err := os.Create(filepath.Join(f.conf.Dir, "junk"))
	if err != nil {
		return "", err
	}
	defer os.Remove(junk.Name())
	block := make([]byte, 1<<20)
	filled := 0
	full := false
	for range 2 * size >> 20 {
		if !real && f.r.Status().Room.Free == 0 {
			full = true
			break
		}
		if _, err := junk.Write(block); err != nil {
			full = true
			break
		}
		filled++
		if !real {
			pause(5 * time.Millisecond)
		}
	}
	if !full {
		return "", errors.New("the disk never filled")
	}
	// Whatever fills a disk does not stop politely. It grabs any room it is given.
	if real {
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
			if n, err := junk.Write(block); err != nil {
				pause(time.Millisecond)
			} else {
				filled += n >> 20
			}
		}
	}
	junk.Close()
	stopped := time.Now()
	a, err := f.inbox.wait("almost full", 15*time.Second)
	if err != nil {
		return "", err
	}
	_ = a
	if s := f.r.Status(); s.Overall != "bad" {
		return "", fmt.Errorf("the status page says %q", s.Headline)
	}
	for end := time.Now().Add(15 * time.Second); ; pause(20 * time.Millisecond) { // the guard looks once per round
		if _, err := os.Stat(reserve); errors.Is(err, fs.ErrNotExist) {
			break
		} else if time.Now().After(end) {
			return "", errors.New("the emergency space was not given back")
		}
	}
	// The filler stopped, so claims must be saved again although nobody has helped yet.
	at := c.count()
	for end := time.Now().Add(20 * time.Second); c.count() < at+20; pause(20 * time.Millisecond) {
		if time.Now().After(end) {
			return "", errors.New("claims were not being saved after the emergency space was freed")
		}
	}
	again := time.Since(stopped).Round(10 * time.Millisecond)
	if _, err := f.r.Update(f.ctx, "main"); !errors.Is(err, run.ErrRefused) {
		return "", errors.New("an update was allowed on a full disk")
	}
	if err := os.Remove(junk.Name()); err != nil {
		return "", err
	}
	if _, err := f.inbox.wait("enough disk space again", 15*time.Second); err != nil {
		return "", err
	}
	for end := time.Now().Add(10 * time.Second); ; pause(50 * time.Millisecond) {
		if _, err := os.Stat(reserve); err == nil {
			break
		}
		if time.Now().After(end) {
			return "", errors.New("the emergency space was not set aside again")
		}
	}
	if _, err := f.r.Backup(f.ctx, "by-hand"); err != nil {
		return "", err
	}
	n, err := c.leave()
	where := "a real 600 MB disk, and the filler kept grabbing room for 3 more seconds"
	if !real {
		where = "the 600 MB limit"
	}
	return fmt.Sprintf("Wrote %d MB of junk to fill %s. A person was told, older backups and emergency space were cleared, and updates were refused. Saving can pause while a disk is truly full; %s after the filler stopped, 20 more claims had been saved with no help from anyone. After the junk was removed it sent an all-clear and set the space aside again. All %d saved claims were there once.", filled, where, again, n), err
}

func (f *field) server() (*pg.Server, error) {
	bin, err := pg.FindBin()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(f.conf.Dir, "state.json"))
	if err != nil {
		return nil, err
	}
	var s struct{ Ports map[string]int }
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return pg.Local(bin, filepath.Join(f.conf.Dir, "postgres"), s.Ports["postgres"])
}

func restoreBackup(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	srv, err := f.server()
	if err != nil {
		return "", err
	}
	const many = 100000
	if err := srv.Exec(f.ctx, "lm_frontdesk", fmt.Sprintf(`insert into claims(claim_id, trip_id, agency_id, amount_cents, service_date) select 'BULK-'||g, 'T-'||g, 'MADE-UP', g, date '2026-01-01' + g%%365 from generate_series(1,%d) g`, many)); err != nil {
		return "", err
	}
	c := f.hire()
	pause(500 * time.Millisecond)
	m, err := f.r.Backup(f.ctx, "by-hand") // taken while claims are being entered
	if err != nil {
		return "", err
	}
	pause(300 * time.Millisecond)
	if _, err := c.leave(); err != nil {
		return "", err
	}
	if res := f.r.TestRestore(f.ctx, ""); !res.OK {
		return "", errors.New(res.Error)
	}
	if err := srv.Exec(f.ctx, "lm_frontdesk", `drop table claims`); err != nil {
		return "", err
	}
	papers := filepath.Join(f.conf.Dir, "data", "frontdesk", "received.txt")
	if err := os.WriteFile(papers, []byte("scribbled over\n"), 0o600); err != nil {
		return "", err
	}
	start := time.Now()
	if err := f.r.Restore(f.ctx, m.ID); err != nil {
		return "", err
	}
	took := time.Since(start)
	have, err := f.claims()
	if err != nil {
		return "", err
	}
	want := m.Databases[0].Contents.Tables["public.claims"].Rows
	if int64(len(have)) != want || want < many {
		return "", fmt.Errorf("%d claims came back, not %d", len(have), want)
	}
	if b, err := os.ReadFile(papers); err != nil || !strings.Contains(string(b), c.saved[0]+"\n") || strings.Contains(string(b), "scribbled") {
		return "", errors.New("the part's own file did not come back")
	}
	if err := srv.Exec(f.ctx, "lm_frontdesk", `delete from audit`); err == nil {
		return "", errors.New("the audit record can be edited after a restore")
	}
	all, err := srv.Everything(f.ctx)
	if err != nil {
		return "", err
	}
	if !strings.Contains(strings.Join(all, " "), "_replaced_") {
		return "", errors.New("the data that was live was not kept")
	}
	more := f.hire()
	pause(300 * time.Millisecond)
	if n, err := more.leave(); err != nil || n == 0 {
		return "", fmt.Errorf("new claims cannot be saved after the restore: %w", err)
	}
	return fmt.Sprintf("The backup first passed a restore on an empty server, with every row compared. Then the claims table was dropped and a file scribbled over. The restore brought back all %d claims, the file and the uneditable audit record in %s. The damaged data was set aside, not deleted.", want, short(took)), nil
}

func damagedBackup(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	c := f.hire()
	pause(300 * time.Millisecond)
	if _, err := c.leave(); err != nil {
		return "", err
	}
	m, err := f.r.Backup(f.ctx, "by-hand")
	if err != nil {
		return "", err
	}
	file := filepath.Join(f.conf.Backups, m.ID, m.Databases[0].Name)
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	if s := string(b); strings.Contains(s, "MADE-UP") || strings.Contains(s, "PGDMP") {
		return "", errors.New("the backup can be read without the key")
	}
	b[len(b)/2] ^= 1
	if err := os.WriteFile(file, b, 0o600); err != nil {
		return "", err
	}
	if res := f.r.TestRestore(f.ctx, m.ID); res.OK {
		return "", errors.New("a damaged backup passed")
	}
	if _, err := f.inbox.wait("A restore test failed", 5*time.Second); err != nil {
		return "", err
	}
	if err := f.r.Restore(f.ctx, m.ID); err == nil {
		return "", errors.New("a damaged backup was restored over good data")
	}
	if have, err := f.claims(); err != nil || len(have) != len(c.saved) {
		return "", errors.New("the live data changed")
	}
	b[len(b)/2] ^= 1
	if err := os.WriteFile(file, b, 0o600); err != nil {
		return "", err
	}
	other := filepath.Join(f.dir, "other.key")
	if _, err := backup.NewKey(other); err != nil {
		return "", err
	}
	bin, err := pg.FindBin()
	if err != nil {
		return "", err
	}
	if res := (backup.Store{Dir: f.conf.Backups}).Rehearse(f.ctx, m, other, bin, filepath.Join(f.dir, "tmp"), nil); res.OK {
		return "", errors.New("another key opened it")
	}
	if res := f.r.TestRestore(f.ctx, m.ID); !res.OK {
		return "", errors.New(res.Error)
	}
	return "One changed bit was caught and a person was told. Restoring it was refused and the live data was untouched. The wrong key opened nothing. Once repaired, the backup passed.", nil
}

func goodUpdate(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	c := f.hire()
	pause(400 * time.Millisecond)
	if _, err := f.version("2", "", nil); err != nil {
		return "", err
	}
	u, err := f.r.Update(f.ctx, "main")
	if err != nil {
		return "", err
	}
	if err := f.says("2"); err != nil {
		return "", err
	}
	pause(300 * time.Millisecond)
	n, err := c.leave()
	if err != nil {
		return "", err
	}
	srv, err := f.server()
	if err != nil {
		return "", err
	}
	if all, err := srv.Everything(f.ctx); err != nil || len(all) != 1 {
		return "", fmt.Errorf("spare copies were left behind: %v", all)
	}
	return fmt.Sprintf("It was backed up, tried on a copy of the data, then switched. The parts were stopped for %s. All %d claims saved around it were there once.", u.Away, n), nil
}

func badUpdates(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	good, err := git(f.repo, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	c := f.hire()
	p, err := f.part("frontdesk")
	if err != nil {
		return "", err
	}
	for i, fault := range []string{"crash-at-start", "bad-tables", "no-build"} {
		var more map[string]string
		if fault == "no-build" {
			more = map[string]string{"frontdesk/oops.go": "package main\n\nvar x int = \"no\"\n"}
		}
		if _, err := f.version(fmt.Sprint("9", i), fault, more); err != nil {
			return "", err
		}
		if _, err := f.r.Update(f.ctx, "main"); !errors.Is(err, run.ErrRefused) {
			return "", fmt.Errorf("%s was not refused: %w", fault, err)
		}
		if err := f.back(good); err != nil {
			return "", err
		}
	}
	if q, err := f.part("frontdesk"); err != nil || q.Pid != p.Pid || q.Restarts != 0 {
		return "", errors.New("the live part was disturbed")
	}
	if err := f.says("1"); err != nil {
		return "", err
	}
	tries := c.tries.Load()
	n, err := c.leave()
	if err != nil {
		return "", err
	}
	if tries > int64(n)+2 {
		return "", fmt.Errorf("%d claims had to be sent again", tries-int64(n))
	}
	return fmt.Sprintf("All three were refused before the live system was touched. The running part was never restarted, and %d claims were saved meanwhile without one retry.", n), nil
}

func lateFailure(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	good, err := git(f.repo, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	c := f.hire()
	for i, fault := range []string{"dies-later", "goes-sick"} {
		if _, err := f.version(fmt.Sprint("8", i), fault, nil); err != nil {
			return "", err
		}
		if _, err := f.r.Update(f.ctx, "main"); !errors.Is(err, run.ErrUndone) || !strings.Contains(err.Error(), "no data was lost") {
			return "", fmt.Errorf("%s was not undone cleanly: %w", fault, err)
		}
		if err := f.says("1"); err != nil {
			return "", err
		}
		if err := f.back(good); err != nil {
			return "", err
		}
	}
	if _, err := f.inbox.wait("An update was undone", 5*time.Second); err != nil {
		return "", err
	}
	pause(300 * time.Millisecond)
	n, err := c.leave()
	return fmt.Sprintf("One version crashed and one began answering with errors. Both were undone without anyone acting, and a person was told. All %d claims were kept, including those entered while the bad versions ran.", n), err
}

func dataUndo(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	c := f.hire()
	pause(300 * time.Millisecond)
	if _, err := c.leave(); err != nil {
		return "", err
	}
	if _, err := f.version("7", "breaks-later", nil); err != nil {
		return "", err
	}
	_, err := f.r.Update(f.ctx, "main")
	if !errors.Is(err, run.ErrUndone) || !strings.Contains(err.Error(), "just before the update") {
		return "", fmt.Errorf("not undone as expected: %w", err)
	}
	if err := f.says("1"); err != nil {
		return "", err
	}
	have, err := f.claims()
	if err != nil {
		return "", err
	}
	for _, id := range c.saved {
		if have[id] != 1 {
			return "", errors.New("a claim from before the update is missing")
		}
	}
	srv, err := f.server()
	if err != nil {
		return "", err
	}
	all, err := srv.Everything(f.ctx)
	if err != nil || !strings.Contains(strings.Join(all, " "), "_failed_") {
		return "", errors.New("the changed data was not kept")
	}
	if _, err := f.inbox.wait("An undone update changed data", 5*time.Second); err != nil {
		return "", err
	}
	more := f.hire()
	pause(300 * time.Millisecond)
	if n, err := more.leave(); err != nil || n == 0 {
		return "", fmt.Errorf("claims cannot be saved after the undo: %w", err)
	}
	return fmt.Sprintf("The old version could not read the changed tables, so the copy frozen at the switch went back. All %d earlier claims were there. The changed data was set aside, and a person was told to compare it.", len(c.saved)), nil
}

func privateDetails(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	p, err := f.part("frontdesk")
	if err != nil {
		return "", err
	}
	resp, err := http.Post(p.Page+"mistake", "", nil)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	if _, err := f.inbox.wait("tried to log something private", 5*time.Second); err != nil {
		return "", err
	}
	pause(200 * time.Millisecond)
	words := []string{"zebra-9-orange", "Zebediah", "Orangetree", "ORANGETREE", "1949-06-14", "0T52KN8PA16"}
	seen := false
	for _, d := range []string{"logs", "alerts.jsonl"} {
		err := filepath.WalkDir(filepath.Join(f.conf.Dir, d), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			b, err := os.ReadFile(path)
			for _, w := range words {
				if strings.Contains(string(b), w) {
					return fmt.Errorf("%s holds %q", e.Name(), w)
				}
			}
			seen = seen || strings.Contains(string(b), "T-77")
			return err
		})
		if err != nil {
			return "", err
		}
	}
	if !seen {
		return "", errors.New("the harmless part of the line was lost too")
	}
	key := "AKIA" + "QWERTYUIOPASDFGH"
	if _, err := f.version("6", "", map[string]string{"frontdesk/notes.txt": "key " + key + "\n"}); err != nil {
		return "", err
	}
	if _, err := f.r.Update(f.ctx, "main"); !errors.Is(err, run.ErrRefused) || strings.Contains(err.Error(), key) {
		return "", fmt.Errorf("an update holding a key was not refused quietly: %w", err)
	}
	if err := f.says("1"); err != nil {
		return "", err
	}
	return "The password, name, birth date and Medicare number never reached the logs or the alerts, while the trip number stayed readable. A person was told which part did it. The update that held a cloud key was refused.", nil
}

// loseComputer is the worst day: the machine is gone, with its data and its own
// backups. Only the second copies, the code and the private key are left.
func loseComputer(f *field) (string, error) {
	second := filepath.Join(f.dir, "another-machine")
	if err := os.Mkdir(second, 0o700); err != nil {
		return "", err
	}
	f.conf.Second = second
	if err := f.start(); err != nil {
		return "", err
	}
	c := f.hire()
	pause(700 * time.Millisecond)
	m, err := f.r.Backup(f.ctx, "by-hand")
	if err != nil {
		return "", err
	}
	want := m.Databases[0].Contents.Tables["public.claims"].Rows
	// The other machine cannot be reached for a while.
	if err := os.Rename(second, second+"-away"); err != nil {
		return "", err
	}
	if _, err := f.r.Backup(f.ctx, "by-hand"); err != nil {
		return "", fmt.Errorf("a missing second place must not stop a backup: %w", err)
	}
	if _, err := f.inbox.wait("not reaching their second place", 10*time.Second); err != nil {
		return "", err
	}
	if err := os.Rename(second+"-away", second); err != nil {
		return "", err
	}
	if m, err = f.r.Backup(f.ctx, "by-hand"); err != nil {
		return "", err
	}
	want = max(want, m.Databases[0].Contents.Tables["public.claims"].Rows)
	there, err := backup.Store{Dir: second}.List()
	if err != nil || len(there) < 3 {
		return "", fmt.Errorf("%d backups are at the second place, and all 3 or more should be: %w", len(there), err)
	}
	if _, err := c.leave(); err != nil {
		return "", err
	}
	key, err := os.ReadFile(f.conf.KeyFile)
	if err != nil {
		return "", err
	}
	if err := f.r.Close(); err != nil {
		return "", err
	}
	f.r = nil
	if err := os.RemoveAll(f.conf.Dir); err != nil {
		return "", err
	}

	start := time.Now()
	f.conf.Dir, f.conf.Second = filepath.Join(f.dir, "new-computer"), ""
	f.conf.Backups, f.conf.KeyFile = second, filepath.Join(f.dir, "from-the-bank-box.key")
	if err := os.WriteFile(f.conf.KeyFile, key, 0o600); err != nil {
		return "", err
	}
	f.conf.PublicKey = ""
	if err := f.start(); err != nil {
		return "", err
	}
	if err := f.r.Restore(f.ctx, m.ID); err != nil {
		return "", err
	}
	took := time.Since(start)
	have, err := f.claims()
	if err != nil {
		return "", err
	}
	if int64(len(have)) != want || want == 0 {
		return "", fmt.Errorf("%d claims came back, not %d", len(have), want)
	}
	more := f.hire()
	pause(300 * time.Millisecond)
	if n, err := more.leave(); err != nil || n == 0 {
		return "", fmt.Errorf("new claims cannot be saved on the new computer: %w", err)
	}
	return fmt.Sprintf("While the second place was out of reach, a person was told and backups went on. It caught up by itself. Then the computer's data, its backups and its settings were deleted. A new one, given only the code, the second copies and the key, had all %d backed-up claims and was taking new ones in %s.", want, short(took)), nil
}

// takeAddress has another program sit down at a part's address, while the part is away and while everything is off.
func takeAddress(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	c := f.hire()
	pause(300 * time.Millisecond)
	if _, err := c.leave(); err != nil {
		return "", err
	}
	p, err := f.part("frontdesk")
	if err != nil {
		return "", err
	}
	at := strings.TrimSuffix(strings.TrimPrefix(p.Page, "http://"), "/")
	// It answers "well" to every question, so only the address can tell.
	liar := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }), ReadHeaderTimeout: time.Second}
	defer liar.Close()
	sit := func() error {
		for range 2000 {
			if l, err := net.Listen("tcp", at); err == nil {
				go liar.Serve(l) //nolint:errcheck // it is closed below
				return nil
			}
			time.Sleep(time.Millisecond)
		}
		return errors.New("the other program did not get the address")
	}
	if err := f.r.Close(); err != nil {
		return "", err
	}
	if err := sit(); err != nil {
		return "", err
	}
	if f.r, err = run.Open(f.ctx, f.conf); err != nil {
		return "", err
	}
	if _, err := f.r.Listen(); err != nil {
		return "", err
	}
	f.r.Guard()
	if err := f.r.Serve(f.ctx); err != nil {
		return "", err
	}
	if err := f.r.Settle(f.ctx, 20*time.Second); err != nil {
		return "", err
	}
	if p, err = f.part("frontdesk"); err != nil || strings.Contains(p.Page, at) {
		return "", fmt.Errorf("the other program's address was kept: %s %w", p.Page, err)
	}
	have, err := f.claims()
	if err != nil {
		return "", err
	}
	for _, id := range c.saved {
		if have[id] != 1 {
			return "", errors.New("a saved claim is missing at the new address")
		}
	}
	return fmt.Sprintf("It held the address of a part and answered every question with a yes. The start noticed, gave the part a new address, and all %d claims were there.", len(c.saved)), nil
}

// newKeys changes every password while people work, and checks that the old one opens nothing.
func newKeys(f *field) (string, error) {
	if err := f.start(); err != nil {
		return "", err
	}
	c := f.hire()
	pause(300 * time.Millisecond)
	file := filepath.Join(f.conf.Dir, "secrets", "lm_frontdesk.secret")
	was, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	srv, err := f.server()
	if err != nil {
		return "", err
	}
	admin, err := url.Parse(srv.Admin)
	if err != nil {
		return "", err
	}
	open := func(pass []byte) error {
		c, err := pgx.Connect(f.ctx, (&url.URL{Scheme: "postgres", User: url.UserPassword("lm_frontdesk", strings.TrimSpace(string(pass))), Host: admin.Host, Path: "/lm_frontdesk", RawQuery: "sslmode=disable"}).String())
		if err == nil {
			_ = c.Close(f.ctx)
		}
		return err
	}
	if err := open(was); err != nil {
		return "", fmt.Errorf("the password did not work before: %w", err)
	}
	start := time.Now()
	if err := f.r.NewKeys(f.ctx); err != nil {
		return "", err
	}
	took := time.Since(start)
	pause(300 * time.Millisecond)
	n, err := c.leave()
	if err != nil {
		return "", err
	}
	now, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	if open(was) == nil {
		return "", errors.New("the old password still opens the database")
	}
	if err := open(now); err != nil {
		return "", fmt.Errorf("the new password does not: %w", err)
	}
	if left, _ := filepath.Glob(filepath.Join(f.conf.Dir, "secrets", "old-*")); len(left) > 0 {
		return "", errors.New("the old passwords were kept")
	}
	return fmt.Sprintf("The parts were back with new ones in %s, and the old password opened nothing. All %d claims saved around it were there once.", short(took), n), nil
}
