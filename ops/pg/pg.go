// Package pg runs a private PostgreSQL for testing and finds the PostgreSQL tools.
package pg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/ops/disk"
	"loadedmile/ops/proc"
)

// Admin is the name of the administrator of our own server.
const Admin = "lm_admin"

// ErrMissing explains how to get PostgreSQL.
var ErrMissing = errors.New("PostgreSQL 14 or newer was not found. Install it (Windows: winget install PostgreSQL.PostgreSQL.17, Mac: brew install postgresql@17, Ubuntu: sudo apt install postgresql), or set LM_PG_BIN to the folder that holds pg_ctl")

func exe() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func complete(dir string) bool {
	for _, n := range []string{"initdb", "pg_ctl", "pg_dump", "pg_restore", "pg_dumpall"} {
		if _, err := os.Stat(filepath.Join(dir, n+exe())); err != nil {
			return false
		}
	}
	return true
}

// installed lists the folders that hold the PostgreSQL programs, newest first.
func installed() []string {
	var dirs []string
	for _, g := range []string{"/usr/lib/postgresql/*/bin", "/usr/pgsql-*/bin", "/opt/homebrew/opt/postgresql@*/bin", "/usr/local/opt/postgresql@*/bin", `C:\Program Files\PostgreSQL\*\bin`} {
		m, _ := filepath.Glob(g)
		dirs = append(dirs, m...)
	}
	slices.SortFunc(dirs, func(a, b string) int { return version(b) - version(a) })
	if p, err := exec.LookPath("pg_ctl"); err == nil {
		dirs = append(dirs, filepath.Dir(p))
	}
	if d := os.Getenv("PGBIN"); d != "" {
		dirs = append(dirs, d)
	}
	return slices.DeleteFunc(dirs, func(d string) bool { v := version(d); return !complete(d) || v != 0 && v < 14 })
}

// FindBin finds the newest PostgreSQL programs.
func FindBin() (string, error) {
	if d := os.Getenv("LM_PG_BIN"); d != "" {
		if !complete(d) {
			return "", fmt.Errorf("LM_PG_BIN is %s, but the PostgreSQL programs are not all there", d)
		}
		return d, nil
	}
	if dirs := installed(); len(dirs) > 0 {
		return dirs[0], nil
	}
	return "", ErrMissing
}

// BinFor finds the programs for a server that has been used before. PostgreSQL
// 17 cannot open what 16 wrote, and an ordinary system update can put 17 beside
// 16, so the version that made the data goes before the newest one.
func BinFor(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "data", "PG_VERSION"))
	if err != nil {
		return FindBin() // nothing is there yet
	}
	return pick(strings.TrimSpace(string(b)), os.Getenv("LM_PG_BIN"), installed())
}

func pick(made, set string, dirs []string) (string, error) {
	want, err := strconv.Atoi(made)
	if err != nil {
		return "", fmt.Errorf("the database files say they were made by PostgreSQL %q", made)
	}
	if set != "" {
		dirs = []string{set}
	}
	for _, d := range dirs {
		if version(d) == want {
			return d, nil
		}
	}
	return "", fmt.Errorf("the data was written by PostgreSQL %d, and that version is not installed here any more. Install it again. RUNBOOK.md says how to move to a newer one", want)
}

// version is the main version of the programs in a folder, or 0 when they do not say.
func version(dir string) int {
	digits := func(s string) int {
		n, _ := strconv.Atoi(strings.TrimFunc(s, func(r rune) bool { return r < '0' || r > '9' }))
		return n
	}
	if n := digits(filepath.Base(filepath.Dir(dir))); n >= 9 {
		return n
	}
	out, err := exec.Command(filepath.Join(dir, "pg_ctl"+exe()), "--version").Output()
	if err != nil {
		return 0
	}
	for _, w := range strings.Fields(string(out)) { // pg_ctl (PostgreSQL) 16.10
		if n := digits(strings.SplitN(w, ".", 2)[0]); n >= 9 {
			return n
		}
	}
	return 0
}

// Server is one PostgreSQL server: ours, or one that already runs elsewhere.
type Server struct {
	Bin   string // folder with the tools
	Dir   string // empty when the server is not ours to start
	Admin string // address for the administrator
	port  int
	pass  string
}

// Local prepares a private server under dir. It listens on this computer only.
func Local(bin, dir string, port int) (*Server, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Server{Bin: bin, Dir: dir, port: port}
	secret, err := Secret(filepath.Join(dir, "admin.secret"))
	if err != nil {
		return nil, err
	}
	s.pass = secret
	s.Admin = Address("127.0.0.1", port, Admin, secret, "postgres")
	return s, nil
}

// Remote uses a server that somebody else runs.
func Remote(bin, admin string) *Server { return &Server{Bin: bin, Admin: admin} }

// Address builds a database address.
func Address(host string, port int, user, pass, db string) string {
	u := url.URL{Scheme: "postgres", User: url.UserPassword(user, pass), Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/" + db, RawQuery: "sslmode=disable"}
	return u.String()
}

// Secret reads a random secret from a file, making it the first time.
func Secret(file string) (string, error) {
	if b, err := os.ReadFile(file); err == nil && len(b) >= 32 {
		return strings.TrimSpace(string(b)), nil
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	s := hex.EncodeToString(b)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return "", err
	}
	return s, disk.Write(file, []byte(s+"\n"), 0o600)
}

func (s *Server) data() string { return filepath.Join(s.Dir, "data") }

func (s *Server) run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, filepath.Join(s.Bin, name), args...)
	proc.Unprivileged(cmd)
	cmd.Dir = s.Dir
	// pg_ctl leaves the server running with our output handles, so a pipe would
	// never close. A file avoids the wait.
	f, err := os.CreateTemp("", "lm-pg-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // a leftover temporary file is harmless
	defer f.Close()
	cmd.Stdout, cmd.Stderr = f, f
	err = cmd.Run()
	b, _ := os.ReadFile(f.Name())
	return strings.TrimSpace(string(b)), err
}

// Start makes the database files if needed and starts the server.
func (s *Server) Start(ctx context.Context) error {
	if s.Dir == "" {
		return s.Ping(ctx)
	}
	if uid, gid := proc.PlainUser(); uid >= 0 {
		if err := os.Chown(s.Dir, uid, gid); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(s.data(), "PG_VERSION")); err != nil {
		// Made beside its place and moved there whole. If the power goes in the
		// middle of the first start, the next one begins again.
		half := s.data() + ".new"
		if err := os.RemoveAll(half); err != nil {
			return err
		}
		pw := filepath.Join(s.Dir, "init.secret")
		if err := os.WriteFile(pw, []byte(s.pass), 0o600); err != nil {
			return err
		}
		defer os.Remove(pw) //nolint:errcheck // removed again on the next first start
		if uid, gid := proc.PlainUser(); uid >= 0 {
			if err := os.Chown(pw, uid, gid); err != nil {
				return err
			}
		}
		var out string
		for _, letters := range alphabets(version(s.Bin)) {
			if out, err = s.run(ctx, "initdb", append([]string{"-D", half, "-U", Admin, "--pwfile", pw, "-A", "scram-sha-256", "-E", "UTF8", "--data-checksums"}, letters...)...); err == nil {
				break
			}
			if e := os.RemoveAll(half); e != nil { // it leaves nothing behind when it fails, but make sure
				return e
			}
		}
		if err != nil {
			return fmt.Errorf("could not create the database files: %w: %s", err, out)
		}
		// Error text can quote the row that failed, so the server logs only its own health.
		conf := `
listen_addresses = '127.0.0.1'
unix_socket_directories = ''
log_min_messages = log
log_min_error_statement = panic
log_error_verbosity = terse
log_statement = none
log_parameter_max_length = 0
log_parameter_max_length_on_error = 0
`
		f, err := os.OpenFile(filepath.Join(half, "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if _, err := f.WriteString(conf); err != nil {
			f.Close()
			return err
		}
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
		if err := disk.Rename(half, s.data()); err != nil {
			return err
		}
		disk.SyncDir(s.Dir)
	}
	s.unlock()
	if s.Running(ctx) && s.Ping(ctx) == nil {
		return nil
	}
	// Every part keeps some connections of its own, more on a larger computer, so
	// the usual 100 run out with two dozen parts. An idle one costs almost nothing.
	out, err := s.run(ctx, "pg_ctl", "start", "-D", s.data(), "-w", "-t", "60", "-l", filepath.Join(s.Dir, "server.log"), "-o", fmt.Sprintf("-p %d -c max_connections=%d -c shared_buffers=%dMB", s.port, Connections, cache(proc.AllMemory())))
	if err != nil && s.Ping(ctx) != nil {
		return fmt.Errorf("PostgreSQL did not start: %w: %s", err, out)
	}
	return s.Ping(ctx)
}

// alphabets lists ways to make a database that sorts the same on every computer
// and knows that É is the capital of é, best first. With the plain "C" setting it
// would not, and somebody who types "nuñez" would not find NUÑEZ.
func alphabets(version int) [][]string {
	var ways [][]string
	if version >= 17 {
		ways = append(ways, []string{"--locale-provider=builtin", "--builtin-locale=C.UTF-8", "--locale=C"})
	}
	switch runtime.GOOS {
	case "windows":
		ways = append(ways, []string{"--lc-collate=C", "--lc-ctype=English_United States.1252", "--lc-messages=C", "--lc-monetary=C", "--lc-numeric=C", "--lc-time=C"})
	case "darwin":
		ways = append(ways, []string{"--locale=C", "--lc-ctype=UTF-8"}, []string{"--locale=C", "--lc-ctype=en_US.UTF-8"})
	default:
		ways = append(ways, []string{"--locale=C.UTF-8"}, []string{"--locale=C", "--lc-ctype=en_US.UTF-8"})
	}
	return append(ways, []string{"--locale=C"})
}

// Connections is how many our own server takes at once.
const Connections = 400

// cache is the memory, in MB, that the server keeps rows in: an eighth of the computer's.
func cache(all int64) int64 { return min(max(all>>23, 128), 2048) }

// Crowd says how many connections are open and how many there may be.
func (s *Server) Crowd(ctx context.Context) (open, most int, err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := pgx.Connect(ctx, s.Admin)
	if err != nil {
		return 0, 0, err
	}
	defer c.Close(ctx) //nolint:errcheck // nothing was written
	err = c.QueryRow(ctx, `select count(*) filter (where backend_type = 'client backend'), current_setting('max_connections')::int from pg_stat_activity`).Scan(&open, &most)
	return open, most, err
}

// Running says whether the server process is there.
func (s *Server) Running(ctx context.Context) bool {
	_, err := s.run(ctx, "pg_ctl", "status", "-D", s.data())
	return err == nil
}

// unlock removes the lock file of a server that ended without a word, when its
// process number belongs to another program now. PostgreSQL would take that one
// for itself and refuse to start. It still checks its shared memory after this.
func (s *Server) unlock() {
	if pid := s.Pid(); pid > 0 && !proc.Is(pid, "postgres") {
		_ = os.Remove(filepath.Join(s.data(), "postmaster.pid"))
	}
}

// Pid is the server's main process, or 0.
func (s *Server) Pid() int {
	b, err := os.ReadFile(filepath.Join(s.data(), "postmaster.pid"))
	if err != nil {
		return 0
	}
	first, _, _ := strings.Cut(string(b), "\n")
	n, _ := strconv.Atoi(strings.TrimSpace(first))
	return n
}

// Stop shuts our server down cleanly.
func (s *Server) Stop() error {
	if s.Dir == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if !s.Running(ctx) {
		return nil
	}
	if out, err := s.run(ctx, "pg_ctl", "stop", "-D", s.data(), "-m", "fast", "-w", "-t", "60"); err != nil {
		return fmt.Errorf("PostgreSQL did not stop: %w: %s", err, out)
	}
	return nil
}

// Kick restarts a server that is there but does not answer.
func (s *Server) Kick(ctx context.Context) error {
	if s.Dir == "" {
		return errors.New("the database server is run elsewhere")
	}
	if s.Running(ctx) {
		if _, err := s.run(ctx, "pg_ctl", "stop", "-D", s.data(), "-m", "immediate", "-w", "-t", "20"); err != nil && s.Running(ctx) {
			return err
		}
	}
	return s.Start(ctx)
}

// Ping asks the server a question and waits for the answer.
func (s *Server) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := pgx.Connect(ctx, s.Admin)
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // nothing was written
	return c.Ping(ctx)
}

// DB is the administrator's address for one database.
func (s *Server) DB(name string) string {
	u, err := url.Parse(s.Admin)
	if err != nil {
		return ""
	}
	u.Path = "/" + name
	return u.String()
}

// Exec runs statements as the administrator.
func (s *Server) Exec(ctx context.Context, db string, stmts ...string) error {
	c, err := pgx.Connect(ctx, s.DB(db))
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // each statement has already been answered
	for _, q := range stmts {
		if _, err := c.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// Databases lists every database that holds our data. Copies set aside by an
// update or a restore are left out.
func (s *Server) Databases(ctx context.Context) ([]string, error) {
	all, err := s.Everything(ctx)
	return slices.DeleteFunc(all, setAside.MatchString), err
}

var setAside = regexp.MustCompile(`_(before|failed|incoming|replaced)_[0-9]+$`)

// Everything lists our databases, the set-aside copies included.
func (s *Server) Everything(ctx context.Context) ([]string, error) {
	c, err := pgx.Connect(ctx, s.Admin)
	if err != nil {
		return nil, err
	}
	defer c.Close(ctx) //nolint:errcheck // only read
	rows, err := c.Query(ctx, `select datname from pg_database where not datistemplate and datname not in ('postgres','rdsadmin','azure_maintenance','azure_sys','cloudsqladmin') order by 1`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Share lets a part use the group roles other parts have made. Such roles belong
// to the whole server, so two parts that make a role with the same name would
// otherwise shut each other out. A part still cannot open another's database.
func (s *Server) Share(ctx context.Context, login string) error {
	c, err := pgx.Connect(ctx, s.Admin)
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // each statement has already been answered
	rows, err := c.Query(ctx, `select rolname from pg_roles where not (rolcanlogin or rolsuper or rolcreaterole or rolcreatedb or rolreplication or rolbypassrls) and rolname not like 'pg\_%' order by 1`)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var bad error
	for _, n := range names {
		if _, err := c.Exec(ctx, `grant `+pgx.Identifier{n}.Sanitize()+` to `+pgx.Identifier{login}.Sanitize()+` with admin option`); err != nil {
			bad = errors.Join(bad, err)
		}
	}
	return bad
}

// Ensure makes a database with an owner of its own and returns the owner's
// address. Tables belong to that owner, so another part cannot read them.
func (s *Server) Ensure(ctx context.Context, db, pass string) (string, error) {
	c, err := pgx.Connect(ctx, s.Admin)
	if err != nil {
		return "", err
	}
	defer c.Close(ctx) //nolint:errcheck // each statement has already been answered
	id := pgx.Identifier{db}.Sanitize()
	var role, base bool
	if err := c.QueryRow(ctx, `select exists(select from pg_roles where rolname=$1), exists(select from pg_database where datname=$1)`, db).Scan(&role, &base); err != nil {
		return "", err
	}
	verb := "alter"
	if !role {
		verb = "create"
	}
	// Secrets are made of hexadecimal digits only, so they are safe inside the quotes.
	if _, err := hex.DecodeString(pass); err != nil {
		return "", errors.New("the database secret is damaged")
	}
	stmts := []string{fmt.Sprintf(`%s role %s login createrole password '%s'`, verb, id, pass)}
	var all bool
	if err := c.QueryRow(ctx, `select rolsuper from pg_roles where rolname=current_user`).Scan(&all); err != nil {
		return "", err
	}
	if !all { // at a cloud provider we have to be a member of a role to act for it
		stmts = append(stmts, `grant `+id+` to current_user`)
	}
	if !base {
		stmts = append(stmts, `create database `+id+` owner `+id)
	}
	stmts = append(stmts, `revoke connect, temporary on database `+id+` from public`)
	for _, q := range stmts {
		if _, err := c.Exec(ctx, q); err != nil {
			return "", fmt.Errorf("could not prepare database %s: %w", db, err)
		}
	}
	u, err := url.Parse(s.DB(db))
	if err != nil {
		return "", err
	}
	u.User = url.UserPassword(db, pass)
	return u.String(), nil
}

// Reader makes a login that can read everything in one database and change
// nothing, for a part that reports on another part's work.
func (s *Server) Reader(ctx context.Context, db, reader, pass string) (string, error) {
	c, err := pgx.Connect(ctx, s.Admin)
	if err != nil {
		return "", err
	}
	defer c.Close(ctx) //nolint:errcheck // each statement has already been answered
	if _, err := hex.DecodeString(pass); err != nil {
		return "", errors.New("the database secret is damaged")
	}
	id := pgx.Identifier{reader}.Sanitize()
	verb := "create"
	var role bool
	if err := c.QueryRow(ctx, `select exists(select from pg_roles where rolname=$1)`, reader).Scan(&role); err != nil {
		return "", err
	}
	if role {
		verb = "alter"
	}
	for _, q := range []string{
		fmt.Sprintf(`%s role %s login nocreatedb nocreaterole password '%s'`, verb, id, pass),
		`alter role ` + id + ` set default_transaction_read_only = on`,
		`grant pg_read_all_data to ` + id,
		`grant connect on database ` + pgx.Identifier{db}.Sanitize() + ` to ` + id,
	} {
		if _, err := c.Exec(ctx, q); err != nil {
			return "", fmt.Errorf("could not prepare a reader of database %s: %w", db, err)
		}
	}
	u, err := url.Parse(s.DB(db))
	if err != nil {
		return "", err
	}
	u.User = url.UserPassword(reader, pass)
	return u.String(), nil
}

// FreePort finds a port nothing is using, trying want first.
func FreePort(want int) (int, error) {
	for _, p := range []int{want, 0} {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			defer l.Close()
			return l.Addr().(*net.TCPAddr).Port, nil
		}
	}
	return 0, errors.New("no free port")
}

// End stops a server that nobody watches any more, and says whether there was one. dir is the folder it was made in.
func End(ctx context.Context, bin, dir string) bool {
	s := &Server{Bin: bin, Dir: dir}
	s.unlock()
	if !s.Running(ctx) {
		return false
	}
	_, err := s.run(ctx, "pg_ctl", "stop", "-D", s.data(), "-m", "immediate", "-w", "-t", "20")
	return err == nil
}

// Open lets people into every database again that was closed while it was copied or renamed.
func (s *Server) Open(ctx context.Context) error {
	c, err := pgx.Connect(ctx, s.Admin)
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // each statement has already been answered
	rows, err := c.Query(ctx, `select datname from pg_database where not datistemplate and not datallowconn`)
	if err != nil {
		return err
	}
	shut, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, db := range shut {
		if _, err := c.Exec(ctx, `alter database `+pgx.Identifier{db}.Sanitize()+` allow_connections true`); err != nil {
			return err
		}
	}
	return nil
}
