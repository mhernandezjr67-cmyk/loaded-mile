// Command speedtest measures the pages, the JSON interface and the daily work
// with a lot of bills on file. Run it on the database a crash test left behind;
// it first copies one agency's bills until that agency has enough. Made-up data
// only: never point it at a database that matters.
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

	"loadedmile/patients/internal/bill"
)

//go:embed grow.sql
var grow string

func main() {
	agency := flag.String("agency", "alder", "the agency to grow and measure")
	copies := flag.Int("copies", 0, "copies of its bills to add first")
	slow := flag.Duration("slow", 300*time.Millisecond, "fail when anything people wait for takes longer than this")
	from := flag.String("from", "", "the first of those days, YYYY-MM-DD; empty for the day after the last thing that happened")
	days := flag.Int("days", 1, "days of statements to work through")
	flag.Parse()
	if err := run(context.Background(), *agency, *copies, *days, *from, *slow); err != nil {
		fmt.Fprintln(os.Stderr, "FAILED:", err)
		os.Exit(1)
	}
	fmt.Println("PASSED")
}

func run(ctx context.Context, agency string, copies, days int, from string, slow time.Duration) error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("set DATABASE_URL")
	}
	conn, err := pgx.Connect(ctx, dsn) // as the owner; the program itself works with fewer rights
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	if copies > 0 {
		began := time.Now()
		sql := strings.NewReplacer("{agency}", agency, "{copies}", fmt.Sprint(copies)).Replace(grow)
		if _, err = conn.PgConn().Exec(ctx, sql).ReadAll(); err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, "VACUUM ANALYZE"); err != nil {
			return err
		}
		fmt.Printf("added %d copies in %s\n", copies, time.Since(began).Round(time.Second))
	}
	s, err := bill.Open(ctx, dsn, "http://localhost")
	if err != nil {
		return err
	}
	defer s.DB.Close()
	// A clock just after the last thing that happened, so nothing looks ages old.
	var now time.Time
	var one, letter, first, last string
	if err := s.In(ctx, agency, func(t *bill.Tx) error {
		if err := t.QueryRow(ctx, "SELECT max(at) FROM audit_log WHERE agency_id=$1", agency).Scan(&now); err != nil {
			return err
		}
		return t.QueryRow(ctx, "SELECT trip_id, message_id, first_name, last_name FROM messages JOIN accounts USING (agency_id, trip_id) WHERE agency_id=$1 AND channel='mail' ORDER BY message_id DESC LIMIT 1", agency).Scan(&one, &letter, &first, &last)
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
	measure("patient's bill page", func() (int, error) { v, err := s.View(ctx, agency, one); return len(v.Letters), err })
	measure("one letter", func() (int, error) { b, err := s.Letter(ctx, agency, one, letter); return len(b), err })
	measure("staff waiting list", func() (int, error) { w, err := s.WorkPart(ctx, agency, "", "", 200); return len(w), err })
	measure("staff waiting list, how many of each", func() (int, error) { k, err := s.WorkKinds(ctx, agency); return len(k), err })
	measure("what waits on one trip", func() (int, error) { w, err := s.WorkPart(ctx, agency, "", one, 50); return len(w), err })
	for what, q := range map[string]string{"trip number": one, "last name": last, "first and last name": first + " " + last, "phone": "940-555-0101", "bill code": "ABCDE-12345"} {
		measure("find by "+what, func() (int, error) { f, err := s.Find(ctx, agency, q); return len(f), err })
	}
	measure("staff trip page", func() (int, error) { h, err := s.History(ctx, agency, one); return len(h.Audit), err })
	measure("events", func() (int, error) { l, err := s.Events(ctx, agency, 100); return len(l), err })
	now = now.AddDate(0, 0, 1)
	if from != "" {
		if now, err = time.Parse("2006-01-02 15:04", from+" 18:00"); err != nil {
			return err
		}
	}
	for range days {
		for i, what := range []string{"the day's work", "again, with nothing left to do"} {
			began := time.Now()
			c, err := s.RunOnce(ctx)
			if err != nil {
				return err
			}
			fmt.Printf("%9.1f s   %s, %s: %+v\n", time.Since(began).Seconds(), now.Format(time.DateOnly), what, c)
			if i == 1 && time.Since(began) > 5*time.Second {
				late = append(late, "looking for work is slow")
			}
		}
		now = now.AddDate(0, 0, 1)
	}
	if len(late) > 0 {
		return errors.New(strings.Join(late, "; "))
	}
	return nil
}
