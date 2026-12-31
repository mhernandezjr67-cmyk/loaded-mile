// Package backup makes encrypted backups and proves they can be restored.
// Making a backup needs only the public key. The private key opens them and
// belongs somewhere else, so a stolen server cannot read its own backups.
package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/jackc/pgx/v5"

	"loadedmile/ops/disk"
	"loadedmile/ops/pg"
)

const stamp = "20060102T150405.000Z"

// Manifest describes one backup. It holds counts and fingerprints, never data.
type Manifest struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Took      string    `json:"took"`
	Server    string    `json:"server"` // PostgreSQL version
	Roles     File      `json:"roles"`
	Databases []Dump    `json:"databases"`
	Folders   []Folder  `json:"folders,omitempty"`
	Reason    string    `json:"reason"` // schedule, before-update, by-hand
}

// File is one encrypted file.
type File struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Dump is one database.
type Dump struct {
	Database string `json:"database"`
	File
	Settings []string `json:"settings,omitempty"` // what is set on the database itself; %s stands for its name
	Contents Contents `json:"contents"`
}

// Contents is what a restore has to match.
type Contents struct {
	Tables  map[string]Table `json:"tables"`
	Objects map[string]int   `json:"objects"` // indexes, triggers, policies and so on
}

// Table is a count of rows and a fingerprint of everything in them.
type Table struct {
	Rows int64  `json:"rows"`
	Mark string `json:"mark"`
}

// Store keeps backups in a folder.
type Store struct {
	Dir  string
	Keep Keep
}

// Keep says how many to hold on to.
type Keep struct{ Recent, Daily, Weekly, Monthly int }

// DefaultKeep holds the last 8, then one a day for two weeks, one a week for two months and one a month for a year.
var DefaultKeep = Keep{Recent: 8, Daily: 14, Weekly: 8, Monthly: 12}

// NewKey makes a key pair that also stands up to future quantum computers. The
// private half goes to file, which must not exist, and the public half beside it.
func NewKey(file string) (public string, err error) {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "# Loaded Mile backup key. Anyone with this file can read the backups.\n%s\n", id); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	public = id.Recipient().String()
	return public, disk.Write(file+".pub", []byte(public+"\n"), 0o600)
}

// Public reads the public half from a private key file.
func Public(file string) (string, error) {
	ids, err := identities(file)
	if err != nil {
		return "", err
	}
	if x, ok := ids[0].(*age.HybridIdentity); ok {
		return x.Recipient().String(), nil
	}
	return "", errors.New("not a key made by this program")
}

func identities(file string) ([]age.Identity, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, fmt.Errorf("the backup key could not be opened: %w", err)
	}
	defer f.Close()
	return age.ParseIdentities(f)
}

type counter struct {
	w io.Writer
	n int64
	h hash.Hash
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	c.h.Write(p[:n])
	return n, err
}

// seal runs a program and encrypts what it prints straight to a file, so a
// database dump is never on the disk unencrypted.
func seal(ctx context.Context, path, public string, cmd *exec.Cmd) (File, error) {
	return sealWith(ctx, path, public, func(w io.Writer) error {
		var said strings.Builder
		cmd.Stdout, cmd.Stderr = w, &limited{w: &said, left: 2000}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s failed: %w: %s", filepath.Base(cmd.Path), err, firstLine(said.String()))
		}
		return nil
	})
}

func sealWith(ctx context.Context, path, public string, write func(io.Writer) error) (File, error) {
	to, err := age.ParseHybridRecipient(strings.TrimSpace(public))
	if err != nil {
		return File{}, fmt.Errorf("the backup public key is not valid: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	c := &counter{w: f, h: sha256.New()}
	enc, err := age.Encrypt(c, to)
	if err != nil {
		return File{}, err
	}
	if err := write(enc); err != nil {
		return File{}, err
	}
	if err := ctx.Err(); err != nil {
		return File{}, err
	}
	if err := enc.Close(); err != nil {
		return File{}, err
	}
	if err := f.Sync(); err != nil {
		return File{}, err
	}
	return File{Name: filepath.Base(path), Bytes: c.n, SHA256: hex.EncodeToString(c.h.Sum(nil))}, f.Close()
}

type limited struct {
	w    io.Writer
	left int
}

func (l *limited) Write(p []byte) (int, error) {
	n := min(len(p), l.left)
	l.left -= n
	_, err := l.w.Write(p[:n])
	return len(p), err
}

func firstLine(s string) string { s, _, _ = strings.Cut(strings.TrimSpace(s), "\n"); return s }

// tool prepares a PostgreSQL program without putting the password on the command line.
func tool(ctx context.Context, bin, name, addr string, args ...string) (*exec.Cmd, error) {
	c, err := pgx.ParseConfig(addr)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(bin, name), args...)
	cmd.Env = append(os.Environ(), "PGHOST="+c.Host, fmt.Sprintf("PGPORT=%d", c.Port), "PGUSER="+c.User, "PGPASSWORD="+c.Password, "PGDATABASE="+c.Database, "PGCONNECT_TIMEOUT=10", "PGAPPNAME=lm-backup")
	if c.TLSConfig == nil {
		cmd.Env = append(cmd.Env, "PGSSLMODE=disable")
	} else {
		cmd.Env = append(cmd.Env, "PGSSLMODE=verify-full", "PGSSLROOTCERT=system")
	}
	return cmd, nil
}

// Make backs up every database and every part's own files under data. A half-made backup is never left looking whole.
func (s Store) Make(ctx context.Context, srv *pg.Server, data, public, reason string) (m Manifest, err error) {
	start := time.Now()
	m = Manifest{ID: start.UTC().Format(stamp), At: start.UTC(), Reason: reason}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return m, err
	}
	s.sweep()
	dbs, err := srv.Databases(ctx)
	if err != nil {
		return m, err
	}
	tmp, err := os.MkdirTemp(s.Dir, "partial-")
	if err != nil {
		return m, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(tmp)
		}
	}()
	cmd, err := tool(ctx, srv.Bin, "pg_dumpall", srv.Admin, "--roles-only", "--no-role-passwords")
	if err != nil {
		return m, err
	}
	if m.Roles, err = seal(ctx, filepath.Join(tmp, "roles.sql.age"), public, cmd); err != nil {
		return m, err
	}
	for _, db := range dbs {
		d, v, e := one(ctx, srv, tmp, db, public)
		if e != nil {
			return m, fmt.Errorf("database %s: %w", db, e)
		}
		m.Server = v
		m.Databases = append(m.Databases, d)
	}
	if m.Folders, err = folders(ctx, data, tmp, public); err != nil {
		return m, err
	}
	if len(m.Databases)+len(m.Folders) == 0 {
		err = errors.New("there is nothing to back up yet")
		return m, err
	}
	m.Took = time.Since(start).Round(time.Millisecond).String()
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return m, err
	}
	if err = disk.Write(filepath.Join(tmp, "manifest.json"), b, 0o600); err != nil {
		return m, err
	}
	if err = disk.Rename(tmp, filepath.Join(s.Dir, m.ID)); err != nil {
		return m, err
	}
	disk.SyncDir(s.Dir)
	s.prune(s.Keep)
	return m, nil
}

// one dumps a database and measures it from the same instant, so the counts
// match even while people are working.
func one(ctx context.Context, srv *pg.Server, dir, db, public string) (Dump, string, error) {
	c, err := pgx.Connect(ctx, srv.DB(db))
	if err != nil {
		return Dump{}, "", err
	}
	defer c.Close(context.WithoutCancel(ctx)) //nolint:errcheck // only read
	tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Dump{}, "", err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // only read
	var snap, version string
	if err := tx.QueryRow(ctx, `select pg_export_snapshot(), current_setting('server_version')`).Scan(&snap, &version); err != nil {
		return Dump{}, "", err
	}
	cmd, err := tool(ctx, srv.Bin, "pg_dump", srv.DB(db), "--format=custom", "--compress=6", "--snapshot="+snap)
	if err != nil {
		return Dump{}, "", err
	}
	f, err := seal(ctx, filepath.Join(dir, db+".dump.age"), public, cmd)
	if err != nil {
		return Dump{}, "", err
	}
	set, err := settings(ctx, tx)
	if err != nil {
		return Dump{}, "", err
	}
	got, err := measure(ctx, tx)
	return Dump{Database: db, File: f, Settings: set, Contents: got}, version, err
}

// settings reads what belongs to the database itself, which a dump leaves out:
// options set on it, and who may connect.
func settings(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `select format('alter %s set %I = %s', case when r.rolname is null then 'database %1$s' else format('role %I in database ', r.rolname) || '%1$s' end, k, case when k = 'search_path' then v else quote_literal(v) end)
		from pg_db_role_setting s left join pg_roles r on r.oid=s.setrole, unnest(s.setconfig) c, lateral (select split_part(c,'=',1) k, substr(c, strpos(c,'=')+1) v) x
		where s.setdatabase=(select oid from pg_database where datname=current_database())
		union all select 'revoke all on database %1$s from public' from pg_database where datname=current_database() and datacl is not null
		union all select format('grant %s on database ', a.privilege_type) || '%1$s' || format(' to %s', case when a.grantee=0 then 'public' else quote_ident(g.rolname) end)
		from pg_database d, lateral aclexplode(d.datacl) a left join pg_roles g on g.oid=a.grantee where d.datname=current_database()`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func applySettings(ctx context.Context, srv *pg.Server, db string, set []string) error {
	var stmts []string
	for _, s := range set {
		stmts = append(stmts, strings.ReplaceAll(s, "%1$s", pgx.Identifier{db}.Sanitize()))
	}
	return srv.Exec(ctx, "postgres", stmts...)
}

func measure(ctx context.Context, tx pgx.Tx) (Contents, error) {
	out := Contents{Tables: map[string]Table{}, Objects: map[string]int{}}
	// The same settings on both sides, so equal rows always read the same.
	if _, err := tx.Exec(ctx, `set local timezone='UTC'; set local datestyle='ISO,YMD'; set local intervalstyle='postgres'; set local extra_float_digits=3; set local bytea_output='hex'; set local search_path=''; set local row_security=on`); err != nil {
		return out, err
	}
	rows, err := tx.Query(ctx, `select format('%I.%I', n.nspname, c.relname) from pg_class c join pg_namespace n on n.oid=c.relnamespace
		where c.relkind in ('r','m') and n.nspname !~ '^pg_' and n.nspname <> 'information_schema' order by 1`)
	if err != nil {
		return out, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return out, err
	}
	for _, t := range names {
		var r Table
		// The sum does not depend on the order of the rows. The names come from the catalog, already quoted.
		q := `select count(*), coalesce(sum(hashtextextended(x::text, 0)::numeric), 0)::text || ':' || coalesce(sum(hashtextextended(x::text, 1)::numeric), 0)::text from only ` + t + ` x`
		if err := tx.QueryRow(ctx, q).Scan(&r.Rows, &r.Mark); err != nil {
			return out, fmt.Errorf("%s: %w", t, err)
		}
		out.Tables[t] = r
	}
	rows, err = tx.Query(ctx, `with s as (select oid from pg_namespace where nspname !~ '^pg_' and nspname <> 'information_schema')
		select 'indexes', count(*) from pg_class where relkind in ('i','I') and relnamespace in (select oid from s)
		union all select 'views', count(*) from pg_class where relkind='v' and relnamespace in (select oid from s)
		union all select 'sequences', count(*) from pg_class where relkind='S' and relnamespace in (select oid from s)
		union all select 'triggers', count(*) from pg_trigger g join pg_class c on c.oid=g.tgrelid where not tgisinternal and relnamespace in (select oid from s)
		union all select 'policies', count(*) from pg_policy p join pg_class c on c.oid=p.polrelid where relnamespace in (select oid from s)
		union all select 'row security', count(*) from pg_class where relrowsecurity and relnamespace in (select oid from s)
		union all select 'functions', count(*) from pg_proc where pronamespace in (select oid from s)
		union all select 'constraints', count(*) from pg_constraint where connamespace in (select oid from s) and contype <> 'n'
		union all select 'table permissions', coalesce(sum(cardinality(relacl)),0) from pg_class where relnamespace in (select oid from s)`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return out, err
		}
		out.Objects[k] = n
	}
	return out, rows.Err()
}

// Compare lists every difference between what was backed up and what came back.
func Compare(want, got Contents) []string {
	var out []string
	for t, w := range want.Tables {
		g, ok := got.Tables[t]
		switch {
		case !ok:
			out = append(out, t+" is missing")
		case g.Rows != w.Rows:
			out = append(out, fmt.Sprintf("%s has %d rows, not %d", t, g.Rows, w.Rows))
		case g.Mark != w.Mark:
			out = append(out, t+" has different contents")
		}
	}
	for t := range got.Tables {
		if _, ok := want.Tables[t]; !ok {
			out = append(out, t+" should not be there")
		}
	}
	for k, w := range want.Objects {
		if got.Objects[k] != w {
			out = append(out, fmt.Sprintf("%d %s, not %d", got.Objects[k], k, w))
		}
	}
	slices.Sort(out)
	return out
}

// List gives every whole backup, newest first.
func (s Store) List() ([]Manifest, error) {
	ents, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Manifest
	for _, e := range ents {
		if _, err := time.Parse(stamp, e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.Dir, e.Name(), "manifest.json"))
		var m Manifest
		if err != nil || json.Unmarshal(b, &m) != nil || m.ID != e.Name() {
			continue
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Manifest) int { return strings.Compare(b.ID, a.ID) })
	return out, nil
}

// Get finds one backup. An empty id means the newest.
func (s Store) Get(id string) (Manifest, error) {
	l, err := s.List()
	if err != nil {
		return Manifest{}, err
	}
	for _, m := range l {
		if id == "" || m.ID == id {
			return m, nil
		}
	}
	if id == "" {
		return Manifest{}, errors.New("there is no backup yet")
	}
	return Manifest{}, fmt.Errorf("there is no backup %s", id)
}

// sweep removes what a crash left half-made more than a day ago, or an hour for a partial one.
func (s Store) sweep() {
	ents, _ := os.ReadDir(s.Dir)
	for _, e := range ents {
		if st, err := e.Info(); err == nil && strings.HasPrefix(e.Name(), "partial-") && time.Since(st.ModTime()) > time.Hour {
			_ = os.RemoveAll(filepath.Join(s.Dir, e.Name()))
		}
	}
}

func (s Store) prune(k Keep) {
	if k == (Keep{}) {
		return
	}
	l, err := s.List()
	if err != nil {
		return
	}
	for _, m := range drop(l, k) {
		_ = os.RemoveAll(filepath.Join(s.Dir, m.ID))
	}
}

// Shrink keeps only the newest few, to free space. It returns the bytes freed.
func (s Store) Shrink(keep int) int64 {
	before := disk.Size(s.Dir)
	s.prune(Keep{Recent: max(1, keep)})
	return before - disk.Size(s.Dir)
}

// drop picks the backups that no rule wants to keep. l is newest first.
func drop(l []Manifest, k Keep) []Manifest {
	keep := map[string]bool{}
	for _, m := range l[:min(len(l), k.Recent)] {
		keep[m.ID] = true
	}
	for _, r := range []struct {
		n    int
		name func(time.Time) string
	}{
		{k.Daily, func(t time.Time) string { return t.Format("2006-01-02") }},
		{k.Weekly, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprint(y, "-", w) }},
		{k.Monthly, func(t time.Time) string { return t.Format("2006-01") }},
	} {
		seen := map[string]bool{}
		for _, m := range l {
			if p := r.name(m.At); !seen[p] && len(seen) < r.n {
				seen[p] = true
				keep[m.ID] = true
			}
		}
	}
	var out []Manifest
	for _, m := range l {
		if !keep[m.ID] {
			out = append(out, m)
		}
	}
	return out
}

// open checks a file against its manifest and returns the decrypted contents.
func (s Store) open(m Manifest, f File, key string) (io.ReadCloser, error) {
	path := filepath.Join(s.Dir, m.ID, filepath.Base(f.Name))
	r, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err == nil && (n != f.Bytes || hex.EncodeToString(h.Sum(nil)) != f.SHA256) {
		err = fmt.Errorf("%s is damaged: it does not match its checksum", f.Name)
	}
	if err == nil {
		_, err = r.Seek(0, io.SeekStart)
	}
	if err != nil {
		r.Close()
		return nil, err
	}
	ids, err := identities(key)
	if err != nil {
		r.Close()
		return nil, err
	}
	dec, err := age.Decrypt(r, ids...)
	if err != nil {
		r.Close()
		return nil, fmt.Errorf("%s could not be opened with this key: %w", f.Name, err)
	}
	return struct {
		io.Reader
		io.Closer
	}{dec, r}, nil
}

// Roles puts the database users back. Users that are already there are left alone.
func (s Store) Roles(ctx context.Context, m Manifest, key string, to *pg.Server) error {
	r, err := s.open(m, m.Roles, key)
	if err != nil {
		return err
	}
	defer r.Close()
	cmd, err := tool(ctx, to.Bin, "psql", to.Admin, "-X", "-q", "-f", "-")
	if err != nil {
		return err
	}
	var said strings.Builder
	cmd.Stdin, cmd.Stderr, cmd.Stdout = r, &said, io.Discard
	if err := cmd.Run(); err != nil {
		return err
	}
	for line := range strings.Lines(said.String()) {
		// At a cloud provider we may not change the provider's own users. If one
		// of ours were missing, restoring the tables would stop with an error.
		if strings.Contains(line, "ERROR") && !strings.Contains(line, "already exists") && !strings.Contains(line, "permission denied") {
			return errors.New(strings.TrimSpace(line))
		}
	}
	return nil
}

// Into restores one database into a new, empty one and checks every row.
func (s Store) Into(ctx context.Context, m Manifest, d Dump, key string, to *pg.Server, name string) error {
	r, err := s.open(m, d.File, key)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := empty(ctx, to, name, d.Database); err != nil {
		return err
	}
	cmd, err := tool(ctx, to.Bin, "pg_restore", to.DB(name), "--exit-on-error", "--dbname="+name)
	if err != nil {
		return err
	}
	var said strings.Builder
	cmd.Stdin, cmd.Stderr = r, &limited{w: &said, left: 2000}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pg_restore failed: %w: %s", err, firstLine(said.String()))
	}
	if err := applySettings(ctx, to, name, d.Settings); err != nil {
		return err
	}
	got, err := Measure(ctx, to, name)
	if err != nil {
		return err
	}
	if diff := Compare(d.Contents, got); len(diff) > 0 {
		return fmt.Errorf("the restored copy is not the same: %s", strings.Join(diff[:min(len(diff), 5)], "; "))
	}
	return nil
}

// empty makes a database to restore into, owned by the part it belongs to.
func empty(ctx context.Context, srv *pg.Server, name, owner string) error {
	stmts := []string{`create database ` + pgx.Identifier{name}.Sanitize() + ` template template0`}
	c, err := pgx.Connect(ctx, srv.Admin)
	if err != nil {
		return err
	}
	var there bool
	err = c.QueryRow(ctx, `select exists(select from pg_roles where rolname=$1)`, owner).Scan(&there)
	c.Close(ctx)
	if err != nil {
		return err
	}
	if there {
		stmts = append(stmts, `alter database `+pgx.Identifier{name}.Sanitize()+` owner to `+pgx.Identifier{owner}.Sanitize())
	}
	return srv.Exec(ctx, "postgres", stmts...)
}

// Measure counts and fingerprints a live database.
func Measure(ctx context.Context, srv *pg.Server, db string) (Contents, error) {
	c, err := pgx.Connect(ctx, srv.DB(db))
	if err != nil {
		return Contents{}, err
	}
	defer c.Close(ctx) //nolint:errcheck // only read
	tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Contents{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // only read
	return measure(ctx, tx)
}

// Result is the outcome of a restore test.
type Result struct {
	At     time.Time `json:"at"`
	Backup string    `json:"backup"`
	OK     bool      `json:"ok"`
	Took   string    `json:"took"`
	Rows   int64     `json:"rows"`
	Tables int       `json:"tables"`
	Files  int       `json:"files"`
	Error  string    `json:"error,omitempty"`
}

// Rehearse restores a backup on a brand-new, empty server, as if the old one had
// burned down, and compares every row. The live server is never touched.
func (s Store) Rehearse(ctx context.Context, m Manifest, key, bin, dir string, use func(*pg.Server) error) (res Result) {
	start := time.Now()
	res = Result{At: start.UTC(), Backup: m.ID}
	fail := func(err error) Result {
		res.Error, res.Took = err.Error(), time.Since(start).Round(time.Millisecond).String()
		return res
	}
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return fail(err)
	}
	tmp, err := os.MkdirTemp(dir, "rehearsal-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o711); err != nil { //nolint:gosec // the database user has to pass through; the files inside stay private
		return fail(err)
	}
	port, err := pg.FreePort(0)
	if err != nil {
		return fail(err)
	}
	srv, err := pg.Local(bin, filepath.Join(tmp, "pg"), port)
	if err != nil {
		return fail(err)
	}
	if err := srv.Start(ctx); err != nil {
		return fail(err)
	}
	defer srv.Stop() //nolint:errcheck // the folder is deleted next
	if err := s.Roles(ctx, m, key, srv); err != nil {
		return fail(fmt.Errorf("users: %w", err))
	}
	for _, d := range m.Databases {
		if err := s.Into(ctx, m, d, key, srv, d.Database); err != nil {
			return fail(fmt.Errorf("database %s: %w", d.Database, err))
		}
		for _, t := range d.Contents.Tables {
			res.Rows += t.Rows
			res.Tables++
		}
	}
	for _, f := range m.Folders {
		if err := s.Unpack(ctx, m, f, key, filepath.Join(tmp, "files", f.Part)); err != nil {
			return fail(fmt.Errorf("the files of %s: %w", f.Part, err))
		}
		res.Files += len(f.Files)
		for _, n := range f.Rows {
			res.Rows += n
			res.Tables++
		}
	}
	if use != nil {
		if err := use(srv); err != nil {
			return fail(err)
		}
	}
	res.OK, res.Took = true, time.Since(start).Round(time.Millisecond).String()
	return res
}

// Replace puts a backup in place of a live database. The old one is renamed and
// kept, never deleted. Nothing may be connected while it runs.
func (s Store) Replace(ctx context.Context, m Manifest, db, key string, srv *pg.Server, why string) (kept string, err error) {
	i := slices.IndexFunc(m.Databases, func(d Dump) bool { return d.Database == db })
	if i < 0 {
		return "", fmt.Errorf("backup %s does not hold database %s", m.ID, db)
	}
	tag := fmt.Sprint(time.Now().UnixMilli())
	incoming, kept := db+"_incoming_"+tag, db+"_"+why+"_"+tag
	q := func(n string) string { return pgx.Identifier{n}.Sanitize() }
	if err := s.Roles(ctx, m, key, srv); err != nil {
		return "", err
	}
	if err := s.Into(ctx, m, m.Databases[i], key, srv, incoming); err != nil {
		_ = srv.Exec(context.WithoutCancel(ctx), "postgres", `drop database if exists `+q(incoming)+` with (force)`)
		return "", err
	}
	return Swap(ctx, srv, db, incoming, kept)
}

// Swap puts database incoming in place of db. The old one stays under the name
// kept, which comes back empty when there was no old one.
func Swap(ctx context.Context, srv *pg.Server, db, incoming, kept string) (string, error) {
	q := func(n string) string { return pgx.Identifier{n}.Sanitize() }
	live, err := srv.Databases(ctx)
	if err != nil {
		return "", err
	}
	// All in one step. If the power goes between two renames, there would be no
	// database of that name, and the next start would make an empty one.
	steps := []string{`begin`}
	if !slices.Contains(live, db) {
		kept = ""
	} else {
		if err := lock(ctx, srv, db); err != nil {
			return "", err
		}
		steps = append(steps, `alter database `+q(db)+` rename to `+q(kept), `alter database `+q(kept)+` allow_connections true`)
	}
	steps = append(steps, `alter database `+q(incoming)+` rename to `+q(db), `alter database `+q(db)+` owner to `+q(db), `commit`)
	if err := srv.Exec(ctx, "postgres", steps...); err != nil {
		if kept != "" {
			_ = srv.Exec(context.WithoutCancel(ctx), "postgres", `alter database `+q(db)+` allow_connections true`)
		}
		return "", err
	}
	return kept, nil
}

// lock turns everyone away from a database and ends the sessions that are open.
func lock(ctx context.Context, srv *pg.Server, db string) error {
	return srv.Exec(ctx, "postgres", `alter database `+pgx.Identifier{db}.Sanitize()+` allow_connections false`,
		`select pg_terminate_backend(pid, 5000) from pg_stat_activity where datname='`+strings.ReplaceAll(db, "'", "''")+`'`)
}

// Freeze makes a quick copy of a database on the same server, to go back to if
// an update fails. The parts must be stopped, so nothing is written meanwhile.
func Freeze(ctx context.Context, srv *pg.Server, db, as string) error {
	c, err := pgx.Connect(ctx, srv.DB(db))
	if err != nil {
		return err
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		c.Close(ctx)
		return err
	}
	set, err := settings(ctx, tx)
	c.Close(ctx)
	if err != nil {
		return err
	}
	if err := lock(ctx, srv, db); err != nil {
		return err
	}
	q := func(n string) string { return pgx.Identifier{n}.Sanitize() }
	err = srv.Exec(ctx, "postgres", `create database `+q(as)+` template `+q(db))
	if e := srv.Exec(context.WithoutCancel(ctx), "postgres", `alter database `+q(db)+` allow_connections true`); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return applySettings(ctx, srv, as, set)
}

// Copy fills another server with this one's users and databases, straight from
// one to the other. Updates are tried on such a copy.
func Copy(ctx context.Context, from, to *pg.Server, dbs []string) error {
	if err := pipe(ctx, from, to, "postgres", "postgres", "pg_dumpall", []string{"--roles-only", "--no-role-passwords"}, "psql", []string{"-X", "-q", "-f", "-"}); err != nil {
		return err
	}
	for _, db := range dbs {
		if err := empty(ctx, to, db, db); err != nil {
			return err
		}
		if err := pipe(ctx, from, to, db, db, "pg_dump", []string{"--format=custom", "--compress=0"}, "pg_restore", []string{"--exit-on-error", "--dbname=" + db}); err != nil {
			return fmt.Errorf("copying %s: %w", db, err)
		}
		c, err := pgx.Connect(ctx, from.DB(db))
		if err != nil {
			return err
		}
		tx, err := c.Begin(ctx)
		if err == nil {
			var set []string
			if set, err = settings(ctx, tx); err == nil {
				err = applySettings(ctx, to, db, set)
			}
		}
		c.Close(ctx)
		if err != nil {
			return err
		}
	}
	return nil
}

func pipe(ctx context.Context, from, to *pg.Server, fromDB, toDB, out string, outArgs []string, in string, inArgs []string) error {
	a, err := tool(ctx, from.Bin, out, from.DB(fromDB), outArgs...)
	if err != nil {
		return err
	}
	b, err := tool(ctx, to.Bin, in, to.DB(toDB), inArgs...)
	if err != nil {
		return err
	}
	var saidA, saidB strings.Builder
	a.Stderr, b.Stderr = &limited{w: &saidA, left: 2000}, &limited{w: &saidB, left: 2000}
	// A real pipe, with our own ends closed: if one side dies, the other notices.
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	a.Stdout, b.Stdin = w, r
	errB := b.Start()
	r.Close()
	if errB != nil {
		w.Close()
		return errB
	}
	errA := a.Start()
	w.Close()
	if errA == nil {
		errA = a.Wait()
	}
	errB = b.Wait()
	if errB != nil {
		return fmt.Errorf("%s: %w: %s", in, errB, firstLine(saidB.String()))
	}
	if errA != nil {
		return fmt.Errorf("%s: %w: %s", out, errA, firstLine(saidA.String()))
	}
	return nil
}
