// Command hospital takes in what hospitals say about patients, keeps what is about ours, and
// ties it to the right trip.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	_ "time/tzdata" // Windows and small servers have no time zones of their own

	"loadedmile/hospital/demo"
	"loadedmile/hospital/fhir"
	"loadedmile/hospital/hl7"
	"loadedmile/hospital/listen"
	"loadedmile/hospital/pass"
	"loadedmile/hospital/store"
	"loadedmile/hospital/web"
)

const help = `hospital: what hospitals say about our patients

  hospital serve -addr 127.0.0.1:8360 -hl7 127.0.0.1:2575
  hospital load FILE...                  take in files with HL7 messages
  hospital demo                          fill an empty database with made-up hospitals

Settings
  HOSPITAL_DB        the database, such as postgres://user@127.0.0.1:5432/hospital
  HOSPITAL_KEY       64 hex digits that seal the messages. Without it a key file is made in DATA_DIR
  DATA_DIR           where the keys are kept; ./data when empty
  HL7_CERT, HL7_CERT_KEY, HL7_CLIENTS
                     certificate and key for the HL7 socket, and the certificates hospitals show
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "hospital:", err)
		os.Exit(1)
	}
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// next is the port after the one of the screen, for whoever hands out two in a row.
func next(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(port)
	return net.JoinHostPort(host, strconv.Itoa(n+1)), err
}

// socket opens the door for HL7. Off this computer it has to be encrypted, and the hospital
// has to show who it is.
func socket(addr string) (net.Listener, error) {
	cert, key, clients := os.Getenv("HL7_CERT"), os.Getenv("HL7_CERT_KEY"), os.Getenv("HL7_CLIENTS")
	if cert == "" {
		name, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip := net.ParseIP(name); name != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, errors.New("the HL7 socket only listens on this computer without HL7_CERT, HL7_CERT_KEY and HL7_CLIENTS, because messages would cross the network open for all to read. Behind a tunnel to the hospital, let the tunnel end on this computer")
		}
		return net.Listen("tcp", addr)
	}
	c, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(clients)
	if err != nil {
		return nil, fmt.Errorf("HL7_CLIENTS: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) {
		return nil, errors.New("HL7_CLIENTS holds no certificate")
	}
	return tls.Listen("tcp", addr, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{c}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool})
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(help)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	addr := f.String("addr", or(os.Getenv("ADDR"), "127.0.0.1:8360"), "address for the other parts and the screen")
	line := f.String("hl7", or(os.Getenv("HL7_ADDR"), "127.0.0.1:2575"), "address hospitals send HL7 to, next for the port after -addr, or off")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] != "serve" && args[0] != "demo" && args[0] != "load" {
		fmt.Print(help)
		return fmt.Errorf("there is no command %q", args[0])
	}
	dsn := or(os.Getenv("HOSPITAL_DB"), os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return errors.New("HOSPITAL_DB is not set. Name a PostgreSQL database, such as postgres://user@127.0.0.1:5432/hospital")
	}
	dir := or(os.Getenv("DATA_DIR"), "data")
	var seal *store.Seal
	var err error
	if k := os.Getenv("HOSPITAL_KEY"); k != "" {
		seal, err = store.ParseKey(k, "HOSPITAL_KEY")
	} else {
		seal, err = store.KeyFile(filepath.Join(dir, "hospital.key"))
	}
	if err != nil {
		return err
	}
	s, err := store.Open(ctx, dsn, seal)
	if err != nil {
		return err
	}
	defer s.Close()
	switch args[0] {
	case "demo":
		have, err := s.Agencies(ctx)
		if err != nil {
			return err
		}
		if len(have) > 0 {
			return errors.New("this database already has trips. Use an empty one")
		}
		return demo.Demo(ctx, s)
	case "load":
		return load(ctx, s, f.Args())
	}
	return serve(ctx, s, *addr, *line, dir)
}

// load takes in files, for hospitals that send a file every night.
func load(ctx context.Context, s *store.Store, files []string) error {
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		n := map[string]int{}
		for _, one := range hl7.Split(b) {
			a, err := listen.Answer(ctx, s, one)
			if err != nil {
				return err
			}
			m, err := hl7.Parse(a)
			if err != nil {
				return err
			}
			n[m.First("MSA").Get(1)]++
		}
		fmt.Printf("%s: %d taken in, %d with a fault, %d from a sender nobody set up\n", name, n[hl7.Accept], n[hl7.Error], n[hl7.Reject])
	}
	return nil
}

func serve(ctx context.Context, s *store.Store, addr, line, dir string) error {
	key, err := fhir.KeyFile(filepath.Join(dir, "fhir.pem"))
	if err != nil {
		return err
	}
	keys := pass.FromEnv("hospital")
	h := &http.Server{Addr: addr, Handler: (&web.Server{Store: s, Keys: keys, Programs: web.ProgramKey("LM_HOSPITAL_KEY"), Key: key}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	fault := make(chan error, 2)
	in := &listen.Server{Store: s}
	if line == "next" {
		if line, err = next(addr); err != nil {
			return err
		}
	}
	if line != "off" {
		l, err := socket(line)
		if err != nil {
			return err
		}
		defer in.Close(l)
		go func() {
			if err := in.Serve(l); err != nil {
				fault <- err
			}
		}()
	}
	go func() { fault <- h.ListenAndServe() }()
	go work(ctx, s, fhir.New(key))
	slog.Info("hospital is listening", "address", addr, "hl7", line, "sign_in", keys != nil)
	select {
	case err := <-fault:
		return err
	case <-ctx.Done():
	}
	c, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	return h.Shutdown(c)
}

// work throws away what is not ours in time, and asks the hospitals that take questions.
func work(ctx context.Context, s *store.Store, ask *fhir.Client) {
	rest := map[string]time.Time{}
	var cleaned time.Time
	for {
		if time.Since(cleaned) > 10*time.Minute {
			if n, err := s.Clean(ctx); err != nil && ctx.Err() == nil {
				slog.Error("old messages could not be thrown away", "error", err)
			} else if cleaned = time.Now(); n > 0 {
				slog.Info("messages about people we did not carry were thrown away", "messages", n)
			}
		}
		if _, err := s.Question(ctx, ask, rest); err != nil && ctx.Err() == nil {
			slog.Error("asking hospitals failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Second):
		}
	}
}
