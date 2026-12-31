// Command feed plays the made-up year against the other folders of this
// repository and writes a scorecard. Everything runs on this computer.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"loadedmile/world"
)

// part is one folder's line on the scorecard.
type part struct {
	Status string `json:"status"` // scored or not_run
	Why    string `json:"why,omitempty"`
	From   string `json:"from_another_run,omitempty"` // when one page was made of several runs
	Score  any    `json:"score,omitempty"`
}

// Card is scorecard.json.
type Card struct {
	Seed      uint64           `json:"seed"`
	Trips     int              `json:"trips"`
	Agencies  int              `json:"agencies"`
	Year      int              `json:"year"`
	Until     string           `json:"until"`
	Commit    string           `json:"commit"`
	WorldSHA  string           `json:"world_sha256"` // the answer key
	FilesSHA  string           `json:"files_sha256"` // every file sent and received
	Files     map[string]int   `json:"files"`
	Parts     map[string]*part `json:"parts"`
	ResultSHA string           `json:"result_sha256"` // everything above that must repeat exactly
}

var allParts = []string{"claims_and_payments", "learning", "charting", "coding", "rulebook", "patients", "dispatch", "mailroom", "core", "workspace", "compliance", "coverage", "approvals", "recheck", "checkup", "gateway", "series", "facilities", "accidents", "migrate", "owed", "joined", "storms", "ops"}

// loose parts run against a real clock or real programs, so they are left out
// of result_sha256.
var loose = []string{"core", "recheck", "joined", "storms", "ops"}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "feed:", err)
		os.Exit(1)
	}
}

func run() error {
	seed := flag.Uint64("seed", 1, "the same seed gives the same year")
	trips := flag.Int("trips", 100000, "trips in the year")
	out := flag.String("out", "out", "where to write")
	work := flag.String("work", "", "scratch folder (default: memory if there is room, or the temporary folder)")
	repo := flag.String("repo", "", "the loaded-mile folder (default: found from here)")
	from := flag.String("from", "2026-01-01", "first day of the year of trips; one in the middle of 2026 crosses New Year, when Medicare's prices change")
	until := flag.String("until", "", "last day played (default: half a year after the last trip, 2027-06-30)")
	every := flag.Int("every", 7, "days between rounds of work in the billing office")
	pay := flag.Int("pay-every", 2, "rounds between runs of the payments part")
	parts := flag.String("parts", strings.Join(allParts, ","), "which parts to score")
	together := flag.String("joined", "CDR,LNC", "agencies the joined program works for")
	month := flag.Int("joined-days", 30, "days of trips the joined program gets")
	begin := flag.String("joined-from", "2026-03-02", "the first of those days")
	leave := flag.Bool("keep", false, "leave the scratch folder behind, to look into a result")
	trip := flag.String("explain", "", "print all that happened to one trip, and stop")
	pages := flag.String("page", "", "make one scorecard of several scorecard.json files, with commas between, and stop")
	flag.Parse()
	if *pages != "" {
		return onePage(*pages, *out)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if *repo == "" {
		at, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		if err != nil {
			return errors.New("not inside the repository; name it with -repo")
		}
		*repo = strings.TrimSpace(string(at))
	}
	if *work == "" {
		*work = os.TempDir()
		if s, err := os.Stat("/dev/shm"); err == nil && s.IsDir() {
			*work = "/dev/shm"
		}
	}
	dir, err := os.MkdirTemp(*work, "world-")
	if err != nil {
		return err
	}
	defer func() {
		if *leave {
			fmt.Fprintln(os.Stderr, "scratch folder:", dir)
			return
		}
		os.RemoveAll(dir)
	}()
	if err := os.Chmod(dir, 0o755); err != nil { // PostgreSQL runs as another user
		return err
	}
	if *trips < 100 || *every < 1 || *pay < 1 {
		return errors.New("a year needs at least 100 trips, and the office at least a day between rounds")
	}
	want := strings.Split(*parts, ",")
	for _, p := range want {
		if !slices.Contains(allParts, p) {
			return fmt.Errorf("there is no part %q; choose from %s", p, strings.Join(allParts, ", "))
		}
	}

	say := func(f string, a ...any) { fmt.Fprintf(os.Stderr, time.Now().Format("15:04:05 ")+f+"\n", a...) }
	w := world.MakeFrom(*seed, *trips, *from)
	if *until == "" {
		*until = world.AddDays(w.Last, 181)
	}
	say("made %d trips for %d agencies", len(w.Trips), len(w.Agencies))
	if *trip != "" {
		return explain(os.Stdout, w, *trip, dir, *until, *every, *pay)
	}
	if err := os.MkdirAll(filepath.Join(*out, "samples"), 0o755); err != nil {
		return err
	}
	c := &Card{Seed: *seed, Trips: len(w.Trips), Agencies: len(w.Agencies), Year: w.Year, Until: *until, Files: map[string]int{}, Parts: map[string]*part{}}
	if b, err := exec.Command("git", "-C", *repo, "rev-parse", "--short", "HEAD").Output(); err == nil {
		c.Commit = strings.TrimSpace(string(b))
	}
	if c.WorldSHA, err = writeKey(w, filepath.Join(*out, "answer-key.jsonl")); err != nil {
		return err
	}

	took := map[string]float64{}
	try := func(name string, f func() (any, error)) {
		if !slices.Contains(want, name) {
			c.Parts[name] = &part{Status: "not_run", Why: "not asked for"}
			return
		}
		say("%s ...", name)
		at := time.Now()
		v, err := f()
		took[name] = time.Since(at).Round(time.Millisecond).Seconds()
		if err != nil {
			c.Parts[name] = &part{Status: "not_run", Why: err.Error()}
			say("%s could not be scored: %v", name, err)
			return
		}
		c.Parts[name] = &part{Status: "scored", Score: v}
		say("%s done in %.0f seconds", name, took[name])
	}

	offices := make([]*office, len(w.Agencies))
	ran := false
	try("claims_and_payments", func() (any, error) {
		if err := everyYear(w, offices, *out, dir, *until, *every, *pay, c, took, say); err != nil {
			return nil, err
		}
		ran = true
		return score(w, offices), nil
	})
	if !ran { // the other parts need the offices' trips, not their money
		for i, a := range w.Agencies {
			if offices[i], err = newOffice(w, a.AgencyID, dir, func(string, string, string) {}); err != nil {
				return err
			}
		}
	}
	try("learning", func() (any, error) {
		if !ran {
			return nil, errors.New("it learns from claims_and_payments, which did not run")
		}
		return learn(w, offices)
	})
	try("charting", func() (any, error) { return charts(w) })
	try("coding", func() (any, error) { return codes(w) })
	try("rulebook", func() (any, error) { return rules(w) })

	var db *database
	withDB := func(f func(*database) (any, error)) func() (any, error) {
		return func() (any, error) {
			if db == nil {
				if db, err = startDatabase(filepath.Join(dir, "pg")); err != nil {
					db = nil
					return nil, err
				}
				db.keep = *leave
			}
			return f(db)
		}
	}
	defer func() {
		if db != nil {
			db.stop()
		}
	}()
	try("patients", withDB(func(db *database) (any, error) { return patients(ctx, *repo, dir, db, offices, 10000) }))
	try("dispatch", withDB(func(db *database) (any, error) {
		for _, o := range offices {
			if o.id == "CDR" {
				return calls(ctx, o, db, "2026-03-02", 14)
			}
		}
		return nil, errors.New("the agency it plays is missing")
	}))
	try("mailroom", func() (any, error) { return mail(ctx, *repo, dir, filepath.Join(*out, "samples"), offices, 150) })
	try("core", withDB(func(db *database) (any, error) { return heart(ctx, *repo, dir, db, offices, 1000) }))
	try("workspace", func() (any, error) { return desk(ctx, *repo, dir, offices) })
	try("compliance", func() (any, error) {
		for _, o := range offices {
			if o.id == "GLD" {
				return audit(dir, o)
			}
		}
		return nil, errors.New("the agency it plays is missing")
	})
	try("coverage", func() (any, error) { return members(ctx, *repo, dir, w, min(4000, len(w.Trips)/5)) })
	try("checkup", func() (any, error) { return lookBack(ctx, *repo, dir, w) })
	try("recheck", func() (any, error) { return booked(ctx, *repo, dir, w, min(1000, len(w.Trips)/20)) })
	try("approvals", func() (any, error) { return approvals(ctx, *repo, dir, w, 1500) })
	try("series", func() (any, error) { return standing(ctx, *repo, dir, w) })
	try("gateway", withDB(func(db *database) (any, error) { return bankFiles(ctx, *repo, dir, db, w) }))
	try("facilities", withDB(func(db *database) (any, error) { return whoPays(ctx, *repo, dir, db, w, 20000) }))
	try("accidents", withDB(func(db *database) (any, error) { return accidents(ctx, *repo, dir, db, w, "HBR", "2026-03-02", 90) }))
	try("owed", func() (any, error) {
		if !ran {
			return nil, errors.New("it needs the money of claims_and_payments, which did not run")
		}
		return lawful(ctx, *repo, dir, offices)
	})
	try("migrate", func() (any, error) { return move(ctx, *repo, dir, w) })
	try("joined", withDB(func(db *database) (any, error) {
		return runJoined(ctx, *repo, dir, db, w, strings.Split(*together, ","), *begin, *month, false)
	}))
	try("storms", withDB(func(db *database) (any, error) {
		return runJoined(ctx, *repo, filepath.Join(dir, "storms"), db, w, strings.Split(*together, ","), *begin, *month, true)
	}))
	try("ops", func() (any, error) { return watch(ctx, *repo, dir) })

	same := *c
	same.Commit, same.Parts = "", map[string]*part{}
	for k, p := range c.Parts {
		if !slices.Contains(loose, k) {
			same.Parts[k] = p
		}
	}
	b, err := json.Marshal(same)
	if err != nil {
		return err
	}
	x := sha256.Sum256(b)
	c.ResultSHA = hex.EncodeToString(x[:])
	if err := save(filepath.Join(*out, "scorecard.json"), c); err != nil {
		return err
	}
	if err := save(filepath.Join(*out, "timings.json"), took); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*out, "scorecard.md"), []byte(c.markdown()), 0o644); err != nil {
		return err
	}
	say("done; result %s", c.ResultSHA[:16])
	fmt.Println(filepath.Join(*out, "scorecard.md"))
	return nil
}

func save(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(name, append(b, '\n'), 0o644)
}

// writeKey saves the hidden answers and gives their fingerprint.
func writeKey(w *world.World, name string) (string, error) {
	f, err := os.Create(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, sum := bufio.NewWriter(f), sha256.New()
	for _, t := range w.Trips {
		line, err := json.Marshal(t.Key)
		if err != nil {
			return "", err
		}
		line = append(line, '\n')
		sum.Write(line)
		if _, err := b.Write(line); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), b.Flush()
}

// everyYear runs each agency's whole year, as many at once as there are processors.
func everyYear(w *world.World, offices []*office, out, dir, until string, every, pay int, c *Card, took map[string]float64, say func(string, ...any)) error {
	type count struct {
		sum   hash.Hash
		files map[string]int
	}
	counts, errs := make([]count, len(offices)), make([]error, len(offices))
	slots, done := make(chan bool, runtime.NumCPU()), make(chan int)
	for i, a := range w.Agencies {
		k := count{sha256.New(), map[string]int{}}
		counts[i] = k
		go func() {
			slots <- true
			defer func() { <-slots; done <- i }()
			o, err := newOffice(w, a.AgencyID, dir, func(kind, name, body string) {
				fmt.Fprintf(k.sum, "%s %s %d\n%s", kind, name, len(body), body)
				if k.files[kind]++; k.files[kind] == 3 && i == 0 {
					os.WriteFile(filepath.Join(out, "samples", name), []byte(body), 0o644)
				}
			})
			if err == nil {
				err = o.year(until, every, pay)
				o.close()
			}
			offices[i], errs[i] = o, err
		}()
	}
	for range offices {
		i := <-done
		if errs[i] == nil {
			say("  %s: %d trips", offices[i].id, len(offices[i].trips))
			for k, d := range offices[i].spent {
				took["seconds in "+k] += d.Seconds()
			}
		}
	}
	all := sha256.New()
	for _, k := range counts {
		all.Write(k.sum.Sum(nil))
		for kind, n := range k.files {
			c.Files[kind] += n
		}
	}
	c.FilesSHA = hex.EncodeToString(all.Sum(nil))
	return errors.Join(errs...)
}
