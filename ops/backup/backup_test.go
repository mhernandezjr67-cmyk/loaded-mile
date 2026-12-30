package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/ops/pg"
)

func server(t *testing.T) *pg.Server {
	t.Helper()
	bin, err := pg.FindBin()
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	dir, err := os.MkdirTemp("", "lm-test-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	port, err := pg.FreePort(0)
	if err != nil {
		t.Fatal(err)
	}
	s, err := pg.Local(bin, filepath.Join(dir, "pg"), port)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(); os.RemoveAll(dir) })
	return s
}

// The awkward things real parts use: separated agencies, a record nobody can
// edit, odd names, generated columns, and a role that owns nothing.
const schema = `
create schema "Odd Name";
create table claims(claim_id text primary key, trip_id text not null, agency_id text not null, amount_cents bigint not null, service_date date not null, note text, paid numeric, seen timestamptz default now(), body jsonb, raw bytea, half bigint generated always as (amount_cents/2) stored);
create table "Odd Name"."Mixed Case"("a b" int);
insert into "Odd Name"."Mixed Case" select generate_series(1,50);
insert into claims(claim_id,trip_id,agency_id,amount_cents,service_date,note,paid,body,raw) select 'LM'||g,'T'||g, case when g%2=0 then 'BAY' else 'NLM' end, g*100, date '2026-12-01'+(g%28), 'Made-up zebra-marker '||chr(10)||g, g/7.0, jsonb_build_object('n',g), decode(md5(g::text),'hex') from generate_series(1,2000) g;
create table audit(id bigint generated always as identity, what text);
insert into audit(what) values ('first'),('second');
create function no_edit() returns trigger language plpgsql as $$ begin raise exception 'the record cannot be changed'; end $$;
create trigger keep before update or delete or truncate on audit for each statement execute function no_edit();
alter table claims enable row level security;
alter table claims force row level security;
create policy one_agency on claims using (agency_id = current_setting('app.agency_id', true));
create role lm_reader_test;
grant select on claims to lm_reader_test;
create index on claims(agency_id);
`

func TestBackupAndRestore(t *testing.T) {
	ctx := t.Context()
	srv := server(t)
	addr, err := srv.Ensure(ctx, "lm_core", strings.Repeat("ab", 24))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Ensure(ctx, "lm_core", strings.Repeat("ab", 24)); err != nil {
		t.Fatal("a second start must be harmless:", err)
	}
	c, err := pgx.Connect(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, schema); err != nil {
		t.Fatal(err)
	}
	c.Close(ctx)
	if err := srv.Exec(ctx, "postgres", `alter database lm_core set app.greeting='it''s 100% on'`, `alter role lm_core in database lm_core set search_path to "Odd Name", public`, `revoke connect on database lm_core from public`, `grant connect on database lm_core to lm_reader_test`); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	key := filepath.Join(dir, "keys", "backup.key")
	public, err := NewKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewKey(key); err == nil {
		t.Fatal("an existing key must never be overwritten")
	}
	if p, _ := Public(key); p != public {
		t.Fatal("public key differs")
	}
	st := Store{Dir: filepath.Join(dir, "backups")}
	data := filepath.Join(dir, "data")
	stop := liveSQLite(t, filepath.Join(data, "charting", "charts.db"))
	if err := os.WriteFile(filepath.Join(data, "charting", "scan.txt"), []byte("made-up zebra document"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := st.Make(ctx, srv, data, public, "by-hand")
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if len(m.Folders) != 1 || m.Folders[0].Rows["charts.db: event"] < 100 || len(m.Folders[0].Files) != 2 {
		t.Fatalf("the part's own files: %+v", m.Folders)
	}
	if n := m.Databases[0].Contents.Tables["public.claims"].Rows; n != 2000 {
		t.Fatalf("counted %d claims: separated agencies must not hide rows from a backup", n)
	}
	// Nothing readable on disk.
	_ = filepath.Walk(st.Dir, func(p string, i os.FileInfo, _ error) error {
		if i.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), "zebra") || strings.Contains(string(b), "PGDMP") || strings.Contains(string(b), "CREATE ROLE") {
				t.Errorf("%s is readable", p)
			}
		}
		return nil
	})

	res := st.Rehearse(ctx, m, key, srv.Bin, dirFor(t), func(s *pg.Server) error {
		if err := s.Exec(ctx, "lm_core", `delete from audit`); err == nil {
			t.Error("the record can be edited after a restore")
		}
		return nil
	})
	if !res.OK || res.Rows != 2052+m.Folders[0].Rows["charts.db: event"] || res.Files != 2 {
		t.Fatalf("restore test: %+v", res)
	}

	t.Run("a changed value is caught", func(t *testing.T) {
		bad := m
		bad.Databases = []Dump{m.Databases[0]}
		c := Contents{Tables: map[string]Table{}, Objects: m.Databases[0].Contents.Objects}
		for k, v := range m.Databases[0].Contents.Tables {
			c.Tables[k] = v
		}
		if err := srv.Exec(ctx, "lm_core", `update claims set amount_cents=amount_cents+1 where claim_id='LM7'`); err != nil {
			t.Fatal(err)
		}
		live, err := Measure(ctx, srv, "lm_core")
		if err != nil {
			t.Fatal(err)
		}
		if d := Compare(c, live); len(d) != 1 || !strings.Contains(d[0], "claims has different contents") {
			t.Errorf("one cent off should show: %v", d)
		}
	})
	t.Run("replace keeps the old one", func(t *testing.T) {
		kept, err := st.Replace(ctx, m, "lm_core", key, srv, "before")
		if err != nil || kept == "" {
			t.Fatal(kept, err)
		}
		live, _ := Measure(ctx, srv, "lm_core")
		if d := Compare(m.Databases[0].Contents, live); len(d) > 0 {
			t.Error(d)
		}
		old, err := Measure(ctx, srv, kept)
		if err != nil || len(Compare(m.Databases[0].Contents, old)) != 1 {
			t.Error("the set-aside copy should hold the changed cent", err)
		}
		c, err := pgx.Connect(ctx, addr)
		if err != nil {
			t.Fatal("the part can no longer sign in:", err)
		}
		defer c.Close(ctx)
		if _, err := c.Exec(ctx, `create table after_restore(x int); set app.agency_id='BAY'`); err != nil {
			t.Error(err)
		}
		var hi, path string
		var may bool
		if err := c.QueryRow(ctx, `select current_setting('app.greeting'), current_setting('search_path'), has_database_privilege('lm_reader_test','lm_core','connect') and not has_database_privilege('public','lm_core','connect')`).Scan(&hi, &path, &may); err != nil || hi != "it's 100% on" || path != `"Odd Name", public` || !may {
			t.Errorf("database settings lost: %q %q %v %v", hi, path, may, err)
		}
		var n int
		if err := c.QueryRow(ctx, `select count(*) from public.claims`).Scan(&n); err != nil || n != 1000 {
			t.Errorf("agencies are no longer separated: %d %v", n, err)
		}
		if dbs, _ := srv.Databases(ctx); len(dbs) != 1 {
			t.Errorf("set-aside copies should not be backed up: %v", dbs)
		}
	})
	t.Run("damage is caught", func(t *testing.T) {
		p := filepath.Join(st.Dir, m.ID, m.Databases[0].Name)
		b, _ := os.ReadFile(p)
		b[len(b)/2] ^= 1
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if r := st.Rehearse(ctx, m, key, srv.Bin, dirFor(t), nil); r.OK || !strings.Contains(r.Error, "damaged") {
			t.Errorf("%+v", r)
		}
		b[len(b)/2] ^= 1
		_ = os.WriteFile(p, b, 0o600)
	})
	t.Run("another key is refused", func(t *testing.T) {
		other := filepath.Join(dir, "other.key")
		if _, err := NewKey(other); err != nil {
			t.Fatal(err)
		}
		if r := st.Rehearse(ctx, m, other, srv.Bin, dirFor(t), nil); r.OK || !strings.Contains(r.Error, "key") {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a damaged document is caught", func(t *testing.T) {
		bad := m
		f := m.Folders[0]
		f.Files = map[string]string{"scan.txt": f.Files["scan.txt"], "charts.db": "0000"}
		bad.Folders = []Folder{f}
		if r := st.Rehearse(ctx, bad, key, srv.Bin, dirFor(t), nil); r.OK || !strings.Contains(r.Error, "charts.db is not the same") {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a stopped backup leaves nothing", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		defer cancel()
		if _, err := st.Make(ctx, srv, data, public, "by-hand"); err == nil {
			t.Skip("finished before it could be stopped")
		}
		ents, _ := os.ReadDir(st.Dir)
		if len(ents) != 1 {
			t.Errorf("left behind: %v", ents)
		}
	})
}

// liveSQLite writes to a SQLite file without pause, as a busy part would.
func liveSQLite(t *testing.T, path string) (stop func()) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(path, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`pragma journal_mode=wal; create table event(n integer primary key, body text)`); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if _, err := db.Exec(`insert into event(body) values ('made-up zebra chart')`); err != nil {
			t.Fatal(err)
		}
	}
	end, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-end:
				return
			default:
				_, _ = db.Exec(`insert into event(body) values ('made-up zebra chart')`)
			}
		}
	}()
	return func() { close(end); <-done; db.Close() }
}

func dirFor(t *testing.T) string {
	d, err := os.MkdirTemp("", "lm-rehearse-")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(d, 0o755)
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestKeep(t *testing.T) {
	var l []Manifest
	start := time.Date(2026, 12, 18, 23, 0, 0, 0, time.UTC)
	for h := 0; h < 24*400; h += 6 {
		at := start.Add(-time.Duration(h) * time.Hour)
		l = append(l, Manifest{ID: at.Format(stamp), At: at})
	}
	gone := map[string]bool{}
	for _, m := range drop(l, DefaultKeep) {
		gone[m.ID] = true
	}
	kept := len(l) - len(gone)
	if gone[l[0].ID] || gone[l[7].ID] || kept < 25 || kept > 42 {
		t.Errorf("kept %d of %d", kept, len(l))
	}
	if drop(l[:1], Keep{Recent: 1}) != nil {
		t.Error("the only backup must never be dropped")
	}
}

// A cloud provider runs the database and gives us an administrator who is not
// all-powerful: it can make users and databases, and little else.
func TestLimitedAdministrator(t *testing.T) {
	ctx := t.Context()
	own := server(t)
	if err := own.Exec(ctx, "postgres", `create role cloud_admin login createrole createdb bypassrls password 'made-up'`, `grant pg_signal_backend, pg_monitor to cloud_admin`); err != nil {
		t.Fatal(err)
	}
	srv := pg.Remote(own.Bin, strings.Replace(own.Admin, pg.Admin+":", "cloud_admin:", 1))
	c, err := pgx.ParseConfig(own.Admin)
	if err != nil {
		t.Fatal(err)
	}
	srv.Admin = pg.Address("127.0.0.1", int(c.Port), "cloud_admin", "made-up", "postgres")
	addr, err := srv.Ensure(ctx, "lm_core", strings.Repeat("ab", 24))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, strings.ReplaceAll(schema, "lm_reader_test", "lm_limited_reader")); err != nil {
		t.Fatal(err)
	}
	conn.Close(ctx)
	dir := t.TempDir()
	key := filepath.Join(dir, "k")
	public, err := NewKey(key)
	if err != nil {
		t.Fatal(err)
	}
	st := Store{Dir: filepath.Join(dir, "backups")}
	m, err := st.Make(ctx, srv, "", public, "by-hand")
	if err != nil {
		t.Fatal(err)
	}
	if n := m.Databases[0].Contents.Tables["public.claims"].Rows; n != 2000 {
		t.Fatalf("counted %d claims", n)
	}
	if r := st.Rehearse(ctx, m, key, srv.Bin, dirFor(t), nil); !r.OK {
		t.Fatal(r.Error)
	}
	if err := Freeze(ctx, srv, "lm_core", "lm_core_before_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Swap(ctx, srv, "lm_core", "lm_core_before_1", "lm_core_failed_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Replace(ctx, m, "lm_core", key, srv, "replaced"); err != nil {
		t.Fatal(err)
	}
	if conn, err = pgx.Connect(ctx, addr); err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `create table after_all(x int)`); err != nil {
		t.Error(err)
	}
}

// Two parts that make a role with the same name must both work, and still not
// see each other's data.
func TestSharedRole(t *testing.T) {
	ctx := t.Context()
	srv := server(t)
	const setup = `do $$ begin create role lm_shared_test nologin; exception when duplicate_object then null; end $$;
do $$ begin execute format('grant lm_shared_test to %I', current_user); end $$;
create table if not exists t(x int); grant select on t to lm_shared_test;`
	var addr []string
	for i, db := range []string{"lm_first", "lm_second"} {
		a, err := srv.Ensure(ctx, db, strings.Repeat("cd", 24))
		if err != nil {
			t.Fatal(err)
		}
		c, err := pgx.Connect(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx)
		_, err = c.Exec(ctx, setup)
		if i == 1 {
			if err == nil {
				t.Fatal("the second part was expected to be shut out before sharing")
			}
			if err := srv.Share(ctx, db); err != nil {
				t.Fatal(err)
			}
			_, err = c.Exec(ctx, setup)
		}
		if err != nil {
			t.Fatal(err)
		}
		addr = append(addr, a)
	}
	if c, err := pgx.Connect(ctx, strings.Replace(addr[1], "/lm_second", "/lm_first", 1)); err == nil {
		c.Close(ctx)
		t.Fatal("one part opened another's database")
	}
}
