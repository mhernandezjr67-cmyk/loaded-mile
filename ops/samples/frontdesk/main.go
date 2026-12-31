// Command frontdesk is a stand-in for a real part. It holds made-up claims so
// that the drills have something to crash, fill, update and restore.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const tables = `
create table if not exists claims(
	claim_id text primary key, trip_id text not null, agency_id text not null,
	amount_cents bigint not null, service_date date not null, made_by text not null default '1');
create table if not exists audit(id bigint generated always as identity primary key, at timestamptz not null default now(), claim_id text not null, what text not null);
create or replace function audit_is_final() returns trigger language plpgsql as $$ begin raise exception 'the audit record cannot be changed'; end $$;
create or replace trigger audit_is_final before update or delete or truncate on audit for each statement execute function audit_is_final();
create table if not exists heartbeat(name text primary key, beats bigint not null);
`

// What each bad version does to the tables.
var changes = map[string]string{
	"breaks-old":   `alter table claims rename column amount_cents to cents`,
	"bad-tables":   `alter table claims add column paid_cents bigint not null`,
	"dies-later":   `alter table claims add column if not exists note text`,
	"breaks-later": `alter table claims rename column amount_cents to cents`,
}

func main() {
	log.SetFlags(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("frontdesk version %s starting", version)
	if fault == "crash-at-start" {
		log.Fatal("this version always crashes")
	}
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal("the database address is not valid")
	}
	defer db.Close()
	if _, err := db.Exec(ctx, tables); err != nil {
		log.Fatal("tables: ", err)
	}
	amount := "amount_cents"
	if q := changes[fault]; q != "" {
		var done bool
		_ = db.QueryRow(ctx, `select exists(select from information_schema.columns where table_name='claims' and column_name='cents')`).Scan(&done)
		if !done {
			if _, err := db.Exec(ctx, q); err != nil {
				log.Fatal("tables: ", err)
			}
		}
		if fault == "breaks-old" || fault == "breaks-later" {
			amount = "cents"
		}
	}
	live := os.Getenv("LM_TRIAL") == ""
	if (fault == "dies-later" || fault == "breaks-later") && live {
		time.AfterFunc(1500*time.Millisecond, func() { log.Fatal("this version crashes after a while") })
	}
	started := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if fault == "goes-sick" && live && time.Since(started) > time.Second {
			http.Error(w, "sick", http.StatusServiceUnavailable)
			return
		}
		var n int64
		if err := db.QueryRow(ctx, `select coalesce(max(`+amount+`),0) from claims`).Scan(&n); err != nil {
			http.Error(w, "database", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintf(w, "ok %s\n", version)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "Sample front desk, version %s. Made-up claims only.\n", version)
	})
	mux.HandleFunc("POST /claims/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		// The claim and its audit line go in together or not at all, and asking twice changes nothing.
		_, err := db.Exec(r.Context(), `with c as (insert into claims(claim_id, trip_id, agency_id, `+amount+`, service_date, made_by) values ($1, 'T-'||$1, 'MADE-UP', 115000, '2026-12-17', $2) on conflict do nothing returning claim_id)
			insert into audit(claim_id, what) select claim_id, 'received' from c`, id, version)
		if err != nil {
			log.Printf("claim_id=%s could not be saved", id)
			http.Error(w, "not saved", http.StatusServiceUnavailable)
			return
		}
		if f, err := os.OpenFile(filepath.Join(os.Getenv("DATA_DIR"), "received.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = fmt.Fprintln(f, id)
			_ = f.Close()
		}
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("GET /claims", func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.Query(r.Context(), `select claim_id from claims`)
		if err != nil {
			http.Error(w, "database", http.StatusServiceUnavailable)
			return
		}
		defer rows.Close()
		ids := []string{}
		for rows.Next() {
			var s string
			if rows.Scan(&s) == nil {
				ids = append(ids, s)
			}
		}
		_ = json.NewEncoder(w).Encode(ids)
	})
	// Doing the wrong thing on purpose, to prove the log guard catches it. All made up.
	mux.HandleFunc("POST /mistake", func(http.ResponseWriter, *http.Request) {
		fmt.Println(`could not sign in: password=zebra-9-orange user=dana`)
		fmt.Println(`{"level":"error","patient_name":"Zebediah Orangetree","dob":"1949-06-14","trip_id":"T-77"}`)
		fmt.Println(`NM1*IL*1*ORANGETREE*ZEBEDIAH****MI*0T52KN8PA16~`)
	})
	mux.HandleFunc("POST /eat", func(http.ResponseWriter, *http.Request) { // a file that unpacks to far more than anyone expected
		var held [][]byte
		for {
			b := make([]byte, 16<<20)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			held = append(held, b)
			time.Sleep(20 * time.Millisecond)
		}
	})
	mux.HandleFunc("POST /crash", func(http.ResponseWriter, *http.Request) { os.Exit(3) })
	srv := &http.Server{Addr: os.Getenv("ADDR"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	log.Printf("listening on %s", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}
