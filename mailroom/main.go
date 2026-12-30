// Command mailroom reads the mail of an ambulance billing office, sorts it and
// ties each paper to its trip. All reading happens on this machine.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"time"

	"loadedmile/mailroom/internal/fake"
	"loadedmile/mailroom/internal/read"
	"loadedmile/mailroom/internal/room"
	"loadedmile/mailroom/internal/scan"
	"loadedmile/mailroom/internal/score"
	"loadedmile/mailroom/internal/web"
)

const usage = `usage: mailroom <command> [flags]

  run      read every file in a folder        -in DIR -trips FILE -out DIR
  serve    the review screen, and reading a   -trips FILE -out DIR [-in DIR] [-addr 127.0.0.1:8787]
           folder as files are dropped in it
  samples  make a set of made-up mail         -out DIR [-set dev|heldout] [-n 240] [-seed 1]
  look     print what is read from one file   FILE
  score    hold a run against its answer key  -truth FILE -out DIR [-report FILE.json]
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	in := fs.String("in", "inbox", "folder of incoming files")
	out := fs.String("out", "out", "output folder")
	trips := fs.String("trips", "trips.json", "the trip list")
	today := fs.String("today", time.Now().Format("2006-01-02"), "today's date, for drafts and late papers")
	set := fs.String("set", "dev", "which sample set to make")
	n := fs.Int("n", 240, "how many documents to make")
	addr := fs.String("addr", "127.0.0.1:8787", "where the review screen listens; this computer only")
	seed := fs.Uint64("seed", 1, "sample seed")
	truth := fs.String("truth", "truth.json", "answer key")
	report := fs.String("report", "", "write the full report here as JSON")
	fs.Parse(os.Args[2:])
	var err error
	switch os.Args[1] {
	case "samples":
		err = fake.Build(*out, *set, *n, *seed)
	case "run":
		err = run(ctx, *in, *out, *trips, *today)
	case "serve":
		watch := ""
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "in" {
				watch = *in
			}
		})
		err = serve(ctx, *addr, watch, *out, *trips, *today)
	case "look":
		err = look(ctx, fs.Args())
	case "score":
		err = grade(*truth, *out, *report)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "mailroom:", err)
		os.Exit(1)
	}
}

func open(out, trips, today string) (*room.Room, error) {
	for _, p := range []string{"tesseract", "pdftoppm", "pdftotext", "pdfimages", "pdfinfo"} {
		if _, err := exec.LookPath(p); err != nil {
			return nil, fmt.Errorf("%s is not installed; see README.md", p)
		}
	}
	if _, err := time.Parse("2006-01-02", today); err != nil {
		return nil, fmt.Errorf("-today must be YYYY-MM-DD")
	}
	book, err := room.LoadBook(trips)
	if err != nil {
		return nil, err
	}
	st, err := room.OpenStore(out)
	if err != nil {
		return nil, err
	}
	return room.New(book, st, today), nil
}

func run(ctx context.Context, in, out, trips, today string) error {
	r, err := open(out, trips, today)
	if err != nil {
		return err
	}
	clear, review := 0, 0
	err = r.Folder(ctx, in, nil, func(name string, docs []*room.Document) {
		for _, d := range docs {
			if d.Status == "review" {
				review++
			} else {
				clear++
			}
			why := ""
			if len(d.Reasons) > 0 {
				why = d.Reasons[0].Message
			}
			fmt.Printf("%-22s %-7s %-18s %-14s %s\n", name, d.Status, d.Kind, d.Match.TripID, why)
		}
	})
	fmt.Printf("%d sent on, %d for a person. Output is in %s\n", clear, review, out)
	return err
}

func serve(ctx context.Context, addr, in, out, trips, today string) error {
	r, err := open(out, trips, today)
	if err != nil {
		return err
	}
	if in != "" {
		go func() {
			err := r.Watch(ctx, in, 5*time.Second, func(name string, docs []*room.Document) {
				for _, d := range docs {
					fmt.Printf("%s %s %s %s\n", name, d.DocID, d.Status, d.Kind)
				}
			})
			if err != nil && ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "mailroom: the folder is no longer being read:", err)
			}
		}()
	}
	return web.Serve(ctx, addr, r)
}

// look shows the plain reading of a file, for finding out why a paper went
// where it did.
func look(ctx context.Context, files []string) error {
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		for _, part := range scan.Open(ctx, f, b) {
			fmt.Printf("== %s %s\n", part.Name, part.Err)
			for i, p := range part.Pages {
				if p.Err != "" {
					fmt.Printf("-- page %d: %s\n", i+1, p.Err)
					continue
				}
				r, err := scan.Read(ctx, p)
				if err != nil {
					return err
				}
				q := read.NewPage(r, i+1)
				fmt.Printf("-- page %d: turned %d, tilt %.1f, blank %v, from the PDF itself %v\n", i+1, r.Turn*90, r.Skew, r.Blank, r.Typed)
				for _, l := range q.Lines {
					for _, w := range l {
						fmt.Printf("%s{%.0f@%d,%d+%dx%d} ", q.W[w].Text, q.W[w].Conf*100, q.W[w].Box.Min.X, q.W[w].Box.Min.Y, q.W[w].Box.Dx(), q.W[w].Box.Dy())
					}
					fmt.Println()
				}
			}
		}
	}
	return nil
}

func grade(truth, out, report string) error {
	r, err := score.Run(truth, out)
	if err != nil {
		return err
	}
	fmt.Print(r.Markdown())
	if report != "" {
		b, _ := json.MarshalIndent(r, "", " ")
		if err := os.MkdirAll(filepath.Dir(report), 0o755); err != nil {
			return err
		}
		return os.WriteFile(report, append(b, '\n'), 0o644)
	}
	return nil
}
