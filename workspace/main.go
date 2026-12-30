// Workspace is the screen an ambulance biller works in all day, and the small
// server behind it.
//
//	workspace serve  [-addr 127.0.0.1:8790] [-state state] [-trips 100000 | -book file]
//	workspace export [-trips 100000] file
//	workspace health [-addr 127.0.0.1:8790]
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"loadedmile/workspace/api"
	"loadedmile/workspace/desk"
	"loadedmile/workspace/records"
	"loadedmile/workspace/sample"
)

//go:embed web
var web embed.FS

func main() {
	log.SetFlags(log.LstdFlags)
	cmd, args := "serve", os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	err := fmt.Errorf("there is no command %q: use serve, export or health", cmd)
	switch cmd {
	case "serve":
		err = serve(args)
	case "export":
		err = export(args)
	case "health":
		err = health(args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	f := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := f.String("addr", "127.0.0.1:8790", "address to listen on")
	state := f.String("state", "state", "folder for the journal of what people did")
	trips := f.Int("trips", 100_000, "how many made-up trips to show")
	book := f.String("book", "", "a book file to show instead of made-up trips")
	host := f.String("host", "", "another name this server may be called by")
	f.Parse(args)

	var src records.Source = sample.Book{N: *trips}
	name := fmt.Sprintf("sample-%d", *trips)
	var file *records.Book
	if *book != "" {
		var err error
		if file, err = records.OpenBook(*book); err != nil {
			return err
		}
		src, name = file, strings.TrimSuffix(filepath.Base(*book), filepath.Ext(*book))
	}
	begin := time.Now()
	d, err := desk.Open(src, filepath.Join(*state, name+".jsonl"))
	if err != nil {
		return err
	}
	defer d.Close()
	log.Printf("ready in %v", time.Since(begin).Round(time.Millisecond))

	pages, err := fs.Sub(web, "web")
	if err != nil {
		return err
	}
	hosts := []string{}
	if *host != "" {
		hosts = append(hosts, *host)
	}
	s := &http.Server{Addr: *addr, Handler: api.Handler(d, pages, hosts...), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if file != nil {
		go watch(ctx, file, d)
	}
	go func() {
		<-ctx.Done()
		late, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.Shutdown(late)
	}()
	log.Printf("open http://%s in a browser", *addr)
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// watch picks up a book file that another part wrote again.
func watch(ctx context.Context, b *records.Book, d *desk.Desk) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		changed, err := b.Refresh()
		if err == nil && changed {
			err = d.Reload()
		}
		if err != nil {
			log.Printf("kept the last good book: %v", err)
		} else if changed {
			log.Print("read the new book")
		}
	}
}

func export(args []string) error {
	f := flag.NewFlagSet("export", flag.ExitOnError)
	trips := f.Int("trips", 100_000, "how many made-up trips")
	f.Parse(args)
	if f.NArg() != 1 {
		return errors.New("name the file to write")
	}
	tmp := f.Arg(0) + ".part"
	h, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err = records.Write(h, sample.Book{N: *trips}); err == nil {
		err = h.Sync()
	}
	if e := h.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, f.Arg(0))
}

func health(args []string) error {
	f := flag.NewFlagSet("health", flag.ExitOnError)
	addr := f.String("addr", "127.0.0.1:8790", "address of the server")
	f.Parse(args)
	c := http.Client{Timeout: 3 * time.Second}
	r, err := c.Get("http://" + *addr + "/healthz")
	if err != nil {
		return err
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("the server answered %s", r.Status)
	}
	fmt.Println("ok")
	return nil
}
