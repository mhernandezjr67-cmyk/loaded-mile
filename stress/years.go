package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Lists that stay the same size as the years go by.
var steady = []string{"agencies", "agency", "staff", "people", "users", "user", "api_keys", "keys", "places", "place", "payers", "payer", "vehicles", "rates", "sessions", "services", "settings", "counters", "routes", "cursors", "shift_patterns", "repeat_rides", "seals", "log_end", "names", "grants", "roles", "program", "programs", "prices", "skills"}

// Old work is finished work. This is said for parts where copies of open work would not be real.
var finished = map[string]string{
	"dispatch": `update trips set status = case when shift_id is null then 'cancelled' else 'completed' end, cancel_reason = case when shift_id is null then 'old' else '' end, completed_at = pickup_at + interval '1 hour' where trip_id like '%~%'`,
}

type slow struct {
	route         string
	before, after time.Duration
	bytes         int
}

// years gives every part years of old work and asks for its pages again. A page
// that shows today should not care how long the software has been in use.
func years(ctx context.Context, root, page, data string, rows int, seed uint64, only []string) error {
	s, err := look(ctx, page)
	if err != nil {
		return fmt.Errorf("start everything first, with ops up: %w", err)
	}
	if data == "" {
		return errors.New("say where ops keeps its data, with -data. This fills it with copies, so use one made for this")
	}
	pass, err1 := os.ReadFile(filepath.Join(data, "postgres", "admin.secret"))
	pid, err2 := os.ReadFile(filepath.Join(data, "postgres", "data", "postmaster.pid"))
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	lines := strings.Split(string(pid), "\n")
	if len(lines) < 4 {
		return errors.New("the database is not running")
	}
	bad := 0
	for _, p := range s.Parts {
		e, ok := entries[p.Name]
		if two, has := sides[p.Name]; has {
			e, ok = two[0], true
		}
		if p.Name == "intake" {
			ok = true
		}
		if !ok || len(only) > 0 && !slices.Contains(only, p.Name) {
			continue
		}
		folder := filepath.Join(root, p.Name)
		d := newDoor(p.Name, p.Page, folder, p.Pid, e, seed)
		if err := d.enter(ctx); err != nil {
			return fmt.Errorf("%s: %w", p.Name, err)
		}
		list := routes(folder, d.prefix)
		db, err := pgx.Connect(ctx, fmt.Sprintf("postgres://lm_admin:%s@127.0.0.1:%s/lm_%s?sslmode=disable", strings.TrimSpace(string(pass)), strings.TrimSpace(lines[3]), p.Name))
		if err != nil {
			fmt.Printf("%-10s has no database of its own\n", p.Name)
			continue
		}
		d.work(ctx, list)
		d.frozen = true
		before := d.time(ctx, list)
		grown, err := grow(ctx, db, rows)
		if err == nil && finished[p.Name] != "" {
			_, err = db.Exec(ctx, finished[p.Name])
		}
		if err == nil {
			_, err = db.Exec(ctx, `vacuum analyze`)
		}
		if err != nil {
			db.Close(ctx) //nolint:errcheck // it has failed already
			return fmt.Errorf("%s: %w", p.Name, err)
		}
		fmt.Printf("%-10s %s\n", p.Name, grown)
		reads := func() map[string]int64 {
			m := map[string]int64{}
			r, err := db.Query(ctx, `select schemaname||'.'||relname, seq_tup_read from pg_stat_user_tables where n_live_tup > 5000`)
			if err != nil {
				return m
			}
			defer r.Close()
			for r.Next() {
				var n string
				var c int64
				if r.Scan(&n, &c) == nil {
					m[n] = c
				}
			}
			return m
		}
		time.Sleep(time.Second)
		had := reads()
		after := d.time(ctx, list)
		time.Sleep(time.Second)
		for _, a := range after {
			i := slices.IndexFunc(before, func(b slow) bool { return b.route == a.route })
			if i < 0 || a.after == 0 {
				continue
			}
			mark := " "
			if was := before[i].after; a.after > 5*was && a.after > 100*time.Millisecond || a.after > 2*time.Second {
				mark, bad = "!", bad+1
			}
			fmt.Printf("  %s %-60s %8.1f ms, then %8.1f ms  %d KB\n", mark, a.route, float64(before[i].after.Microseconds())/1000, float64(a.after.Microseconds())/1000, a.bytes>>10)
		}
		type whole struct {
			name string
			n    int64
		}
		var all []whole
		for n, c := range reads() {
			if c-had[n] > 50_000 {
				all = append(all, whole{n, c - had[n]})
			}
		}
		slices.SortFunc(all, func(a, b whole) int { return cmp.Compare(b.n, a.n) })
		for _, w := range all {
			fmt.Printf("    %s was read from end to end: %d rows\n", w.name, w.n)
		}
		db.Close(ctx) //nolint:errcheck // done with it
	}
	if bad > 0 {
		return fmt.Errorf("%d pages get much slower with the years", bad)
	}
	return nil
}

// time asks for every page this part really has, three times each.
func (d *door) time(ctx context.Context, list []route) (out []slow) {
	for _, r := range list {
		if r.method != "GET" || strings.Contains(r.path, "sign") {
			continue
		}
		path, ok := d.real(r.path, 0)
		if !ok {
			continue
		}
		var took []time.Duration
		var b []byte
		code := 0
		for range 3 {
			t := time.Now()
			code, b = d.send(ctx, ask{route: r.String(), method: "GET", path: path, signed: true, what: "a page"})
			took = append(took, time.Since(t))
		}
		slices.Sort(took)
		if code == 200 || code == 0 {
			out = append(out, slow{route: r.path, after: took[1], bytes: len(b)})
		}
	}
	return
}

// grow copies the work in a database many times over, a week further back each
// time, until the largest table has the wanted number of rows. IDs made by the
// copied tables get a tail, in every table that uses them.
func grow(ctx context.Context, db *pgx.Conn, want int) (string, error) {
	type table struct {
		name    string // quoted, with its schema
		short   string
		n       int64
		columns [][3]string // name, type, "yes" when the database fills it in
		keys    []string
	}
	r, err := db.Query(ctx, `select format('%I.%I', n.nspname, c.relname), c.relname,
			array(select array[a.attname::text, format_type(a.atttypid, null), case when a.attidentity <> '' or a.attgenerated <> '' or pg_get_expr(d.adbin, d.adrelid) like 'nextval%' then 'yes' else '' end]
				from pg_attribute a left join pg_attrdef d on d.adrelid = a.attrelid and d.adnum = a.attnum where a.attrelid = c.oid and a.attnum > 0 and not a.attisdropped order by a.attnum),
			array(select a.attname::text from pg_index i join pg_attribute a on a.attrelid = c.oid and a.attnum = any(i.indkey) where i.indrelid = c.oid and i.indisprimary)
		from pg_class c join pg_namespace n on n.oid = c.relnamespace where c.relkind = 'r' and n.nspname not in ('pg_catalog', 'information_schema') order by 1`)
	if err != nil {
		return "", err
	}
	var all []*table
	for r.Next() {
		t := &table{}
		var cols [][]string
		if err := r.Scan(&t.name, &t.short, &cols, &t.keys); err != nil {
			return "", err
		}
		for _, c := range cols {
			t.columns = append(t.columns, [3]string{c[0], c[1], c[2]})
		}
		if len(t.keys) > 0 && !slices.Contains(steady, t.short) {
			all = append(all, t)
		}
	}
	if err := r.Err(); err != nil {
		return "", err
	}
	most := int64(0)
	own := map[string]bool{}
	for _, t := range all {
		if err := db.QueryRow(ctx, `select count(*) from `+t.name).Scan(&t.n); err != nil {
			return "", err
		}
		most = max(most, t.n)
		if t.n > 0 {
			for _, k := range t.keys {
				own[k] = true
			}
		}
	}
	for _, k := range []string{"agency_id", "staff_id", "user_id", "vehicle_id", "place_id", "payer_id", "part", "name", "kind", "day", "month"} {
		delete(own, k)
	}
	if most == 0 {
		return "has no work to copy", nil
	}
	times := int64(want) / most
	if times < 1 {
		return fmt.Sprintf("already has %d rows in its largest table", most), nil
	}
	if _, err := db.Exec(ctx, `set session_replication_role = replica`); err != nil { // no triggers, and no order to keep
		return "", err
	}
	said := []string{}
	for _, t := range all {
		if t.n == 0 {
			continue
		}
		var names, values []string
		changed := false
		for _, c := range t.columns {
			id, key := pgx.Identifier{c[0]}.Sanitize(), slices.Contains(t.keys, c[0])
			if c[2] == "yes" {
				changed = changed || key
				continue
			}
			v := id
			switch {
			case own[c[0]] && (c[1] == "text" || c[1] == "character varying"):
				v, changed = id+`||'~'||g`, changed || key
			case own[c[0]] && c[1] == "uuid":
				v, changed = `md5(`+id+`::text||g)::uuid`, changed || key
			case key && (c[1] == "bigint" || c[1] == "integer") && len(t.keys) == 1:
				v, changed = `row_number() over () + (select max(`+id+`) from `+t.name+`)`, true
			case c[1] == "date":
				v, changed = id+` - (g * 7)::int`, changed || key
			case strings.HasPrefix(c[1], "timestamp"):
				v, changed = id+` - make_interval(days => g::int * 7)`, changed || key
			}
			names, values = append(names, id), append(values, v)
		}
		if !changed {
			continue // its key would be the same again
		}
		tag, err := db.Exec(ctx, fmt.Sprintf(`insert into %s (%s) select %s from %s, generate_series(1, %d) g on conflict do nothing`, t.name, strings.Join(names, ", "), strings.Join(values, ", "), t.name, times))
		if err != nil {
			said = append(said, t.short+" could not be copied ("+err.Error()+")")
			continue
		}
		if tag.RowsAffected() > 0 {
			said = append(said, t.short+" "+strconv.FormatInt(t.n+tag.RowsAffected(), 10))
		}
	}
	_, err = db.Exec(ctx, `set session_replication_role = origin`)
	return fmt.Sprintf("%d weeks further back: %s", times, strings.Join(said, ", ")), err
}

func newDoor(name, page, folder string, pid int, e entry, seed uint64) *door {
	d := &door{name: name, base: strings.TrimSuffix(page, "/"), folder: folder, pid: pid, entry: e, r: newRand(seed), seen: map[string][]string{}, faults: map[string]*Fault{}, open: map[string]int{}, deep: map[string]int{}, codes: map[int]int{},
		c: &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 64}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if a := e.ids["agency"]; a != "" {
		d.seen["agency_id"], d.seen["agency"] = []string{a}, []string{a}
	}
	return d
}
