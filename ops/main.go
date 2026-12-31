// Command ops keeps the billing software running. See README.md.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"loadedmile/ops/backup"
	"loadedmile/ops/leaks"
	"loadedmile/ops/parts"
	"loadedmile/ops/prove"
	"loadedmile/ops/run"
)

const help = `Usage: ops <command>

Every day
  up             build and start everything on this computer, for testing
  status         say how everything is doing
  parts          list the parts found and what will be started
  test [part]    run the parts' own tests, each with an empty database

  run <part> ... run a part's own command with its settings, such as
                 run access first-owner USER_ID EMAIL "NAME"

  front          print the settings for Caddy, the web server with HTTPS in front

Data
  backup         make an encrypted backup now
  backups        list the backups
  new-keys       give every part a new database password and new keys
  restore-test   restore the newest backup on an empty server and compare every row
  restore <id>   put a backup in place of the live data (the live data is set aside)
  keygen <file>  make a backup key; keep the file away from the server

Versions
  update <ref>   install a version from Git, for example origin/main, and undo it if it fails
  serve          start the installed version without building; for a server

Safety
  scan           look for passwords and patient details in the code
  hook           run the scan before every commit on this computer
  prove          crash, freeze, fill and restore everything, on made-up data
`

func main() {
	if err := cli(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "ops:", err)
		os.Exit(1)
	}
}

func cli(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	repo, err := repoRoot()
	if err != nil {
		return err
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	switch cmd {
	case "up", "serve":
		root := fs.String("root", "", "folder whose sub-folders are the parts")
		once := fs.Bool("once", false, "start everything, check it, stop, and report")
		samples := fs.Bool("samples", false, "use the sample parts even if real ones exist")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return start(ctx, repo, cmd, *root, *once, *samples)
	case "parts":
		set, err := parts.Settings(filepath.Join(repo, "ops", "parts.json"))
		if err != nil {
			return err
		}
		found, err := parts.Detect(repo, set)
		if err != nil {
			return err
		}
		if len(args) > 0 && args[0] == "--json" {
			return json.NewEncoder(os.Stdout).Encode(append([]parts.Part{}, found...))
		}
		printParts(found)
		return nil
	case "test":
		race := fs.Bool("race", false, "also look for two things touching the same data at once (Linux only)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return testParts(ctx, repo, *race, fs.Args())
	case "scan":
		staged := fs.Bool("staged", false, "only what is about to be committed")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return scan(ctx, repo, *staged, fs.Args())
	case "hook":
		return hook(repo)
	case "keygen":
		if len(args) != 1 {
			return errors.New("say where to put the private key, for example keygen /media/usb/loadedmile.key")
		}
		if _, err := backup.NewKey(args[0]); err != nil {
			return err
		}
		fmt.Printf("Private key: %s\nKeep it off the server, with a second copy somewhere safe. Without it the backups cannot be opened.\n\nPublic key: %s.pub\nCopy this one to the server and set LM_BACKUP_PUBLIC_KEY_FILE to where it is.\n", args[0], args[0])
		return nil
	case "prove":
		only := fs.String("only", "", "run the drills whose name contains this")
		report := fs.String("report", "", "write the results to this file")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return prove.Run(ctx, repo, *only, *report)
	case "front":
		return front(ctx, repo)
	case "run":
		if len(args) < 2 {
			return errors.New("say which part and which command, for example: run access letters")
		}
		return runCommand(ctx, repo, args[0], args[1:])
	case "status", "backup", "backups", "restore-test", "restore", "update", "new-keys":
		return ask(ctx, repo, cmd, args)
	case "help", "-h", "--help":
		fmt.Print(help)
		return nil
	}
	return fmt.Errorf("there is no command %q. Run ops help", cmd)
}

func repoRoot() (string, error) {
	if v := os.Getenv("LM_REPO"); v != "" {
		return filepath.Abs(v)
	}
	d, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(d, "ops", "go.mod")); err == nil {
			return d, nil
		}
		up := filepath.Dir(d)
		if up == d {
			return "", errors.New("run this inside the loaded-mile repository")
		}
		d = up
	}
}

func printParts(found []parts.Part) {
	if len(found) == 0 {
		fmt.Println("No parts yet. A part is a top-level folder with a Go program in it.")
	}
	for _, p := range found {
		fmt.Printf("%s (database %s)\n", p.Name, p.Database)
		for _, q := range p.Processes {
			kind := "web page and process are watched"
			if q.Worker {
				kind = "background worker, process is watched"
			}
			fmt.Printf("  runs %-22s from %s (%s)\n", q.Name, q.Package, kind)
		}
		for _, t := range p.Tools {
			if !p.Command {
				fmt.Printf("  found %s, not started: it looks like a tool\n", t)
			}
		}
		if p.Command {
			fmt.Println("  run when needed, so there is nothing to keep running")
		}
		if p.Problem != "" {
			fmt.Printf("  not started: %s\n", p.Problem)
		}
	}
}

func start(ctx context.Context, repo, cmd, root string, once, samples bool) error {
	c := run.Default(repo)
	if err := c.FromEnv(); err != nil {
		return err
	}
	if cmd == "serve" && os.Getenv("LM_SIGNIN") == "" {
		c.SignIn = true // on a server people come through the sign-in and nowhere else
	}
	c.Say = func(s string) { fmt.Println(time.Now().Format("15:04:05"), s) }
	if root != "" {
		c.Root = root
	}
	if cmd == "up" {
		c.Local = true
		if root == "" && !samples {
			set, err := parts.Settings(c.Settings)
			if err != nil {
				return err
			}
			found, err := parts.Detect(repo, set)
			if err != nil {
				return err
			}
			runs := 0
			for _, p := range found {
				runs += len(p.Processes)
			}
			samples = runs == 0
		}
		if samples {
			c.Root, c.Settings = filepath.Join(repo, "ops", "samples"), filepath.Join(repo, "ops", "samples", "parts.json")
			if os.Getenv("LM_DIR") == "" {
				c.Dir = filepath.Join(repo, "ops", ".run", "samples")
				c.KeyFile, c.Backups = filepath.Join(c.Dir, "keys", "backup.key"), filepath.Join(c.Dir, "backups")
			}
			c.Say("Using the sample parts, which only exist to test this program")
		}
	}
	if once {
		c.BackupEvery = 0
	}
	r, err := run.Open(ctx, c)
	if err != nil {
		return err
	}
	link, err := r.Listen()
	if err != nil {
		return errors.Join(err, r.Close())
	}
	r.Guard()
	if cmd == "up" {
		err = r.Up(ctx)
	} else {
		err = r.Serve(ctx)
	}
	if err != nil {
		return errors.Join(err, r.Close())
	}
	fmt.Printf("\nStatus page: %s\nPress Ctrl+C to stop.\n\n", link)
	settled := r.Settle(ctx, c.StartMax+10*time.Second)
	s := r.Status()
	for _, p := range s.Parts {
		fmt.Printf("  %-22s %-14s %s\n", p.Name, p.State, p.Page)
		if c.Local && p.State != run.Well { // only while testing: a log can hold more than belongs on a screen
			for _, l := range r.LastWords(p.Name, 6) {
				fmt.Println("      " + l)
			}
		}
	}
	if logins := r.Logins(); c.Local && len(logins) > 0 {
		fmt.Println("\n  Logins of made-up people:")
		for _, p := range slices.Sorted(maps.Keys(logins)) {
			fmt.Printf("  %-22s %s\n", p, logins[p])
		}
		fmt.Println()
	}
	for _, m := range s.Missing {
		fmt.Printf("  %-22s not running: %s\n", m.Name, m.Why)
	}
	if len(s.Commands) > 0 {
		fmt.Printf("  Run when needed: %s\n", strings.Join(s.Commands, ", "))
	}
	fmt.Println()
	if once {
		if settled == nil && s.Overall == "bad" {
			settled = errors.New(s.Headline)
		}
		if _, err := r.Backup(ctx, "by-hand"); err != nil && len(s.Parts) > 0 {
			settled = errors.Join(settled, err)
		} else if len(s.Parts) > 0 {
			if res := r.TestRestore(ctx, ""); !res.OK {
				settled = errors.Join(settled, errors.New("the restore test failed: "+res.Error))
			}
		}
		return errors.Join(settled, r.Close())
	}
	if settled != nil && ctx.Err() == nil {
		c.Say("Some parts are not well yet, and are still being tried: " + settled.Error())
	}
	<-ctx.Done()
	return r.Close()
}

// running finds the copy that is running.
func running(c run.Config) (k run.Control, err error) {
	b, err := os.ReadFile(filepath.Join(c.Dir, "control.json"))
	if err != nil {
		if b, err = os.ReadFile(filepath.Join(c.Dir, "samples", "control.json")); err != nil {
			return k, errors.New("nothing is running here. Start it with \"up\" first")
		}
	}
	return k, json.Unmarshal(b, &k)
}

// front prints a Caddyfile: one name with HTTPS for each page people open. Caddy gets and renews the certificates by itself.
func front(ctx context.Context, repo string) error {
	c := run.Default(repo)
	if err := c.FromEnv(); err != nil {
		return err
	}
	k, err := running(c)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+k.Addr+"/status.json", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("it has stopped answering")
	}
	defer resp.Body.Close()
	var s run.Status
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return err
	}
	fmt.Println("# Made by ops front. Run it again after a part was added, because it can move to another port.")
	n := 0
	for _, x := range s.Sites {
		if name, ok := strings.CutPrefix(x.URL, "https://"); ok {
			fmt.Printf("\n%s {\n\theader Strict-Transport-Security \"max-age=31536000\"\n\treverse_proxy %s\n}\n", name, x.To)
			n++
		}
	}
	if n == 0 {
		return errors.New("set LM_SITE to your domain first, such as LM_SITE=example.com, and start it again")
	}
	return nil
}

// runCommand runs a part's own command inside the running copy, which knows its database and keys.
func runCommand(ctx context.Context, repo, part string, args []string) error {
	c := run.Default(repo)
	if err := c.FromEnv(); err != nil {
		return err
	}
	k, err := running(c)
	if err != nil {
		return err
	}
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+k.Addr+"/run/"+url.PathEscape(part), bytes.NewReader(b)) // #nosec G704 -- the address comes from our own private file
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+k.Token)
	resp, err := http.DefaultClient.Do(req) // #nosec G704 -- as above
	if err != nil {
		return errors.New("the running copy stopped answering")
	}
	defer resp.Body.Close()
	if _, err := io.Copy(os.Stdout, resp.Body); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New("the command did not work")
	}
	return nil
}

// ask passes a command to the copy that is running.
func ask(ctx context.Context, repo, cmd string, args []string) error {
	c := run.Default(repo)
	if err := c.FromEnv(); err != nil {
		return err
	}
	if cmd == "backups" {
		l, err := backup.Store{Dir: c.Backups}.List()
		for _, m := range l {
			var n int64
			for _, d := range m.Databases {
				n += d.Bytes
			}
			fmt.Printf("%s  %-13s %d databases, %d KB\n", m.ID, m.Reason, len(m.Databases), n>>10)
		}
		if len(l) == 0 && err == nil {
			fmt.Println("There are no backups yet.")
		}
		return err
	}
	k, err := running(c)
	if err != nil {
		return err
	}
	if cmd == "status" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+k.Addr+"/status.json", nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return errors.New("it has stopped answering")
		}
		defer resp.Body.Close()
		var s run.Status
		if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
			return err
		}
		fmt.Printf("%s\n\n  %-22s %s\n", s.Headline, "database", s.Database)
		for _, p := range s.Parts {
			fmt.Printf("  %-22s %-14s restarts: %d  %s\n", p.Name, p.State, p.Restarts, p.Why)
		}
		fmt.Printf("\nhttp://%s\n", k.Addr)
		if s.Overall == "bad" {
			os.Exit(2)
		}
		return nil
	}
	arg := ""
	if len(args) > 0 {
		arg = args[0]
	}
	switch {
	case cmd == "update" && arg == "":
		return errors.New("say which version, for example update origin/main")
	case cmd == "restore" && arg == "":
		return errors.New("say which backup. The backups command lists them")
	case cmd == "restore":
		fmt.Printf("This replaces the live data with backup %s. The live data is set aside, not deleted.\nType restore to go on: ", arg)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != "restore" {
			return errors.New("nothing was changed")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+k.Addr+"/do/"+cmd+"?arg="+url.QueryEscape(arg), nil) // #nosec G704 -- the address comes from our own private file
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+k.Token)
	fmt.Println("Working. The window that runs everything shows each step.")
	resp, err := http.DefaultClient.Do(req) // #nosec G704 -- as above
	if err != nil {
		return errors.New("the running copy stopped answering")
	}
	defer resp.Body.Close()
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return errors.New(strings.TrimSpace(string(said)))
	}
	fmt.Print(string(said))
	return nil
}

func scan(ctx context.Context, repo string, staged bool, files []string) error {
	allow, err := leaks.ReadAllowed(filepath.Join(repo, "ops", "scan-allow.json"))
	if err != nil {
		return err
	}
	git := func(a ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "git", append([]string{"-C", repo}, a...)...).Output()
	}
	var found []leaks.Finding
	n := 0
	if len(files) == 0 {
		list := []string{"ls-files", "-z", "--cached", "--others", "--exclude-standard"}
		if staged {
			list = []string{"diff", "--cached", "--name-only", "--diff-filter=ACMR", "-z"}
		}
		b, err := git(list...)
		if err != nil {
			return errors.New("the list of files could not be read from Git")
		}
		for f := range bytes.SplitSeq(b, []byte{0}) {
			if len(f) > 0 {
				files = append(files, string(f))
			}
		}
	}
	for _, f := range files {
		var b []byte
		var err error
		if staged {
			b, err = git("show", ":"+f)
		} else {
			b, err = os.ReadFile(filepath.Join(repo, filepath.FromSlash(f)))
		}
		if err != nil {
			continue // deleted, or a link to a folder
		}
		n++
		found = append(found, leaks.ScanFile(f, b, allow)...)
	}
	for _, f := range found {
		if os.Getenv("GITHUB_ACTIONS") != "" {
			fmt.Printf("::error file=%s,line=%d::%s\n", f.File, f.Line, f)
		} else {
			fmt.Println(f)
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("%d things look private. Take them out, or add them to ops/scan-allow.json with a reason", len(found))
	}
	fmt.Printf("Checked %d files. No passwords or patient details found.\n", n)
	return nil
}

func hook(repo string) error {
	b, err := exec.Command("git", "-C", repo, "rev-parse", "--git-path", "hooks/pre-commit").Output()
	if err != nil {
		return err
	}
	p := strings.TrimSpace(string(b))
	if !filepath.IsAbs(p) {
		p = filepath.Join(repo, p)
	}
	if old, err := os.ReadFile(p); err == nil && !strings.Contains(string(old), "ops scan") {
		return errors.New("this computer already has another commit check, so it was left alone")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n# ops scan: blocks passwords and patient details\ncd \"$(git rev-parse --show-toplevel)/ops\" && exec go run . scan --staged\n"), 0o755); err != nil {
		return err
	}
	fmt.Println("Every commit on this computer is now checked first.")
	return nil
}
