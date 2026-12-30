// Command nightjob is a stand-in for a background worker. It counts, so the
// drills can see that it is really working and not only running.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	log.SetFlags(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal("the database address is not valid")
	}
	defer db.Close()
	log.Print("nightjob started")
	ok := true
	for ctx.Err() == nil {
		_, err := db.Exec(ctx, `insert into heartbeat values ('nightjob', 1) on conflict (name) do update set beats = heartbeat.beats + 1`)
		if (err == nil) != ok && ctx.Err() == nil {
			ok = err == nil
			log.Printf("database reachable: %v", ok)
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}
