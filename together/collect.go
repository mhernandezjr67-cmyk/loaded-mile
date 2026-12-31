package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/prove"
	"loadedmile/collections/book"
	"loadedmile/collections/pretend"
)

// The collections part follows the patients part inside app by itself. A made-up
// collection agency for each ambulance agency reads the files it puts out and
// says that it has them. It brings nothing in, because app cannot book that yet.

func (r *Run) collectorsSetup() map[string]any {
	list := []map[string]any{}
	for i, a := range r.World.Set.Agencies {
		b := a.Billing.Address
		phone := a.Phone
		if phone == "" {
			phone = fmt.Sprintf("713-555-%04d", 100+i)
		}
		list = append(list, map[string]any{"agency_id": a.AgencyID, "name": a.Billing.Name, "address": fmt.Sprintf("%s, %s, %s %s", b.Street, b.City, b.State, b.Zip), "phone": phone, "time_zone": a.Timezone, "smallest_cents": 1000,
			"collectors": []map[string]any{{"collector_id": "NORTH", "name": "North Sample Recovery", "rate_basis_points": 2500, "remits": "net", "bond_until": "2029-12-31", "privacy_agreement_on": "2026-01-01"}}})
	}
	return map[string]any{"made_up_data": true, "bank_url": "", "agencies": list}
}

func partCollections(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("part-collections", flag.ContinueOnError)
	addr, data, clock := fs.String("addr", "", ""), fs.String("data", "", ""), fs.String("clock", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	db, err := book.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := book.Migrate(ctx, db); err != nil {
		return err
	}
	set, err := book.Load(filepath.Join(*data, "setup.json"))
	if err != nil {
		return err
	}
	b := &book.Book{DB: db, Set: set, Now: (&prove.FileClock{Path: *clock}).Now, Folder: filepath.Join(*data, "files")}
	if b.Patients, err = book.OpenPatients(ctx, os.Getenv("PATIENTS_DATABASE_URL")); err != nil {
		return err
	}
	defer b.Patients.Close()
	go b.Run(ctx, 300*time.Millisecond)
	return listen(ctx, *addr, b.Handler())
}

// collectors lets each made-up collection agency read its new files.
func (r *Run) collectors(today string) (n int, err error) {
	if r.Collectors == nil {
		r.Collectors, r.tookFile = map[string]*pretend.Collector{}, map[string]bool{}
	}
	for i, a := range r.World.Set.Agencies {
		dir := filepath.Join(r.Dir, "collections", "files", a.AgencyID, "NORTH")
		c := r.Collectors[a.AgencyID]
		if c == nil {
			c = pretend.New(r.Seed+uint64(i), 2500, false, true)
			r.Collectors[a.AgencyID] = c
		}
		list, err := filepath.Glob(filepath.Join(dir, "to_them", "*.csv"))
		if err != nil {
			return n, err
		}
		sort.Strings(list)
		for _, f := range list {
			if r.tookFile[f] {
				continue
			}
			raw, err := os.ReadFile(f)
			if err != nil {
				return n, err
			}
			c.Take(raw, today)
			r.tookFile[f] = true
			n++
		}
		raw, no, _, _ := c.File(today)
		if raw == nil {
			continue
		}
		at := filepath.Join(dir, "from_them", fmt.Sprintf("NORTH_%05d", no))
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at+".part", raw, 0o600), os.Rename(at+".part", at+".csv")); err != nil {
			return n, err
		}
	}
	return n, nil
}

// collectionsAgree holds the debts that app says went to collections against what
// the collections part has, and against what the collector was handed.
func (r *Run) collectionsAgree(ctx context.Context) (reader, error) {
	out := reader{name: "Every debt an approver sent to collections is there, for the amount in the books"}
	type debt struct {
		status string
		cents  int64
		why    string
	}
	want, got := map[string]int64{}, map[string]debt{}
	c, err := pgx.Connect(ctx, r.DSN["app"])
	if err != nil {
		return out, err
	}
	defer c.Close(ctx)
	for _, a := range r.World.Set.Agencies {
		err := pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", a.AgencyID); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, "SELECT trip_id, sum(cents)::bigint FROM app.entries WHERE agency_id=$1 AND account='collections' GROUP BY 1 HAVING sum(cents) <> 0", a.AgencyID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var t string
				var n int64
				if err := rows.Scan(&t, &n); err != nil {
					return err
				}
				want[a.AgencyID+"/"+t] = n
			}
			return rows.Err()
		})
		if err != nil {
			return out, err
		}
	}
	look := func() error {
		got = map[string]debt{}
		for _, a := range r.World.Set.Agencies {
			var in struct {
				Accounts []struct {
					Trip    string `json:"trip_id"`
					Status  string `json:"status"`
					Owed    int64  `json:"owed_cents"`
					Reasons []struct {
						Code string `json:"code"`
						Soon bool   `json:"passes_by_itself"`
					} `json:"reasons"`
				} `json:"accounts"`
			}
			if err := get(r.Collections+"/v1/accounts?agency_id="+a.AgencyID, &in); err != nil {
				return err
			}
			for _, x := range in.Accounts {
				if x.Status == "closed" {
					continue // it came back
				}
				d := debt{x.Status, x.Owed, ""}
				for _, y := range x.Reasons {
					d.why += " " + y.Code
				}
				if x.Status == "ready" {
					return fmt.Errorf("%s has not gone yet", x.Trip)
				}
				got[a.AgencyID+"/"+x.Trip] = d
			}
		}
		if len(got) < len(want) {
			return fmt.Errorf("%d of %d debts are there", len(got), len(want))
		}
		return nil
	}
	late := again(ctx, look)
	if _, err := r.collectors(r.time().Format(time.DateOnly)); err != nil { // the last files
		return out, err
	}
	held := map[string]int{}
	placed := 0
	for k, n := range want {
		d, ok := got[k]
		switch {
		case !ok:
			out.wrong = append(out.wrong, k+" is in collections in the books, and the collections part never heard of it")
		case d.cents != n:
			out.wrong = append(out.wrong, fmt.Sprintf("%s: %s in the books, %s in collections", k, money(n), money(d.cents)))
		case d.status == "held":
			held[d.why]++
		default:
			placed++
		}
	}
	for k, d := range got {
		if _, ok := want[k]; !ok {
			out.wrong = append(out.wrong, fmt.Sprintf("%s is with collections (%s), and the books do not say so", k, d.status))
		}
	}
	for a, c := range r.Collectors {
		for _, w := range c.Wrong {
			out.wrong = append(out.wrong, a+"'s collector: "+w)
		}
	}
	if late != nil && len(out.wrong) == 0 {
		out.wrong = append(out.wrong, late.Error())
	}
	sort.Strings(out.wrong)
	words, _ := json.Marshal(held)
	out.good = fmt.Sprintf("%d debts, %d placed, held back: %s", len(want), placed, words)
	return out, nil
}
