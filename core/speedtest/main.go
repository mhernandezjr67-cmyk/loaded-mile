// Command speedtest measures the pages, the JSON interface and the worker with
// a lot of trips on file. Run it on the database a crash test left behind; it
// first copies one agency's finished work until that agency has enough trips.
// Made-up data only: never point it at a database that matters.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/core/internal/flow"
)

//go:embed grow.sql
var grow string

func main() {
	agency := flag.String("agency", "alder", "the agency to grow and measure")
	copies := flag.Int("copies", 0, "copies of its trips to add first")
	others := flag.Int("others", 0, "more agencies to make, each with as many copies")
	slow := flag.Duration("slow", 300*time.Millisecond, "fail when anything people wait for takes longer than this")
	flag.Parse()
	if err := run(context.Background(), *agency, *copies, *others, *slow); err != nil {
		fmt.Fprintln(os.Stderr, "FAILED:", err)
		os.Exit(1)
	}
	fmt.Println("PASSED")
}

func run(ctx context.Context, agency string, copies, others int, slow time.Duration) error {
	s, err := flow.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer s.DB.Close()
	if copies > 0 {
		began := time.Now()
		conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL")) // as the owner; the program itself works with fewer rights
		if err != nil {
			return err
		}
		defer conn.Close(ctx)
		for o := range others + 1 {
			to := agency
			if o > 0 {
				to = fmt.Sprintf("%s-%d", agency, o)
			}
			sql := strings.NewReplacer("{from}", agency, "{to}", to, "{first}", "1", "{last}", fmt.Sprint(copies)).Replace(grow)
			if _, err = conn.PgConn().Exec(ctx, sql).ReadAll(); err != nil {
				return err
			}
		}
		if _, err := conn.Exec(ctx, "VACUUM ANALYZE"); err != nil {
			return err
		}
		fmt.Printf("added %d copies to %d agencies in %s\n", copies, others+1, time.Since(began).Round(time.Second))
	}
	// A clock just after the last thing that happened, so nothing looks ages old.
	var now time.Time
	var one, claim, name string
	if err := s.In(ctx, agency, func(t *flow.Tx) error {
		if err := t.QueryRow(ctx, "SELECT max(at) FROM audit_log WHERE agency_id=$1", agency).Scan(&now); err != nil {
			return err
		}
		return t.QueryRow(ctx, "SELECT trip_id, claim_id, patient_name FROM claims JOIN trips USING (agency_id, trip_id) WHERE agency_id=$1 ORDER BY claim_id DESC LIMIT 1", agency).Scan(&one, &claim, &name)
	}); err != nil {
		return err
	}
	s.Now = func() time.Time { return now }

	var late []string
	measure := func(what string, f func() (int, error)) {
		var took []time.Duration
		n := 0
		for range 7 {
			began := time.Now()
			got, err := f()
			if err != nil {
				late = append(late, what+": "+err.Error())
				return
			}
			n = got
			took = append(took, time.Since(began))
		}
		slices.Sort(took)
		fmt.Printf("%9.1f ms  %-34s %d rows\n", float64(took[3].Microseconds())/1000, what, n)
		if took[3] > slow {
			late = append(late, what+" is slow")
		}
	}
	measure("work page", func() (int, error) { b, err := s.Board(ctx, agency); return b.Done + b.Need + b.Moving, err })
	measure("waiting list", func() (int, error) { q, err := s.Waiting(ctx, agency, flow.Filter{}, 200); return len(q), err })
	measure("waiting list, one kind", func() (int, error) {
		q, err := s.Waiting(ctx, agency, flow.Filter{Reason: "denied"}, 200)
		return len(q), err
	})
	measure("waiting list, how many of each", func() (int, error) { k, err := s.Kinds(ctx, agency, ""); return len(k), err })
	measure("the next one", func() (int, error) {
		k, err := s.Next(ctx, agency, flow.User{ID: "x", Role: "biller"}, flow.QA)
		if k == nil {
			return 0, err
		}
		return 1, err
	})
	measure("find by trip number", func() (int, error) { q, err := s.Find(ctx, agency, one); return len(q), err })
	measure("find by claim number", func() (int, error) { q, err := s.Find(ctx, agency, claim); return len(q), err })
	measure("find by last name", func() (int, error) {
		q, err := s.Find(ctx, agency, strings.Fields(name)[1])
		return len(q), err
	})
	measure("find by a common first name", func() (int, error) {
		q, err := s.Find(ctx, agency, strings.Fields(name)[0])
		return len(q), err
	})
	measure("find, nothing there", func() (int, error) { q, err := s.Find(ctx, agency, "zzzz"); return len(q), err })
	measure("trip page", func() (int, error) { d, err := s.Detail(ctx, agency, one); return len(d.Log), err })
	measure("audit log", func() (int, error) { l, err := s.Audit(ctx, agency, "", 300); return len(l), err })
	measure("audit log, one person", func() (int, error) { l, err := s.Audit(ctx, agency, "nobody", 300); return len(l), err })
	measure("audit log, the worker", func() (int, error) { l, err := s.Audit(ctx, agency, "worker", 300); return len(l), err })
	measure("events, none waiting", func() (int, error) { l, err := s.Events(ctx, agency, 100); return len(l), err })
	measure("worker, nothing due", func() (int, error) { _, err := s.Step(ctx, agency); return 0, err })
	if len(late) > 0 {
		return errors.New(strings.Join(late, "; "))
	}
	return nil
}
