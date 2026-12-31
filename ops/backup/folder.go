package backup

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // reads the database files some parts keep for themselves

	"loadedmile/ops/disk"
)

// Folder is the files a part keeps outside PostgreSQL, such as charts and documents.
type Folder struct {
	Part string `json:"part"`
	File
	Files map[string]string `json:"files"`          // path to fingerprint
	Rows  map[string]int64  `json:"rows,omitempty"` // file and table to row count, for SQLite files
}

const sqliteHeader = "SQLite format 3\x00"

func isSQLite(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(sqliteHeader))
	_, err = io.ReadFull(f, b)
	return err == nil && string(b) == sqliteHeader
}

func openSQLite(path, mode string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=" + mode + "&_pragma=busy_timeout(15000)"}
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path // C:/data becomes /C:/data
	}
	db, err := sql.Open("sqlite", u.String())
	if err == nil {
		db.SetMaxOpenConns(1)
	}
	return db, err
}

// CopyFolder copies a part's files while the part may be using them. SQLite
// files are copied by SQLite itself, because a plain copy of one that is in use
// can be unreadable.
func CopyFolder(ctx context.Context, from, to string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed while we looked
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		for _, side := range []string{"-wal", "-shm", "-journal"} {
			if base, ok := strings.CutSuffix(path, side); ok && isSQLite(base) {
				return nil // part of the copy SQLite makes
			}
		}
		if isSQLite(path) {
			db, err := openSQLite(path, "rw")
			if err != nil {
				return err
			}
			defer db.Close()
			if _, err := db.ExecContext(ctx, `vacuum into ?`, dst); err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			return os.Chmod(dst, 0o600)
		}
		in, err := os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			// Windows lets nobody read a file that a program holds a lock on. An empty
			// one is only the lock itself, so an empty copy is a true copy. The open file
			// is asked for its size, because the folder still shows an old one.
			if st, e := in.Stat(); e != nil || st.Size() > 0 || !heldByOther(err) {
				out.Close()
				return fmt.Errorf("%s: %w", rel, err)
			}
		}
		return out.Close()
	})
}

// survey fingerprints every file and counts the rows of every SQLite table.
func survey(ctx context.Context, dir string) (files map[string]string, rows map[string]int64, err error) {
	files, rows = map[string]string{}, map[string]int64{}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		files[rel] = hex.EncodeToString(h.Sum(nil))
		if isSQLite(path) {
			return countSQLite(ctx, path, rel, rows)
		}
		return nil
	})
	return files, rows, err
}

func countSQLite(ctx context.Context, path, rel string, rows map[string]int64) error {
	db, err := openSQLite(path, "ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var ok string
	if err := db.QueryRowContext(ctx, `pragma integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		return fmt.Errorf("%s is damaged", rel)
	}
	r, err := db.QueryContext(ctx, `select name from sqlite_master where type='table' and name not like 'sqlite_%' and sql not like 'create virtual%' order by 1`)
	if err != nil {
		return err
	}
	var names []string
	for r.Next() {
		var n string
		if err := r.Scan(&n); err != nil {
			r.Close()
			return err
		}
		names = append(names, n)
	}
	r.Close()
	for _, n := range names {
		var c int64
		if err := db.QueryRowContext(ctx, `select count(*) from "`+strings.ReplaceAll(n, `"`, `""`)+`"`).Scan(&c); err != nil {
			return err
		}
		rows[rel+": "+n] = c
	}
	return nil
}

// folders backs up each part's folder under data.
func folders(ctx context.Context, data, tmp, public string) ([]Folder, error) {
	ents, err := os.ReadDir(data)
	if errors.Is(err, fs.ErrNotExist) || data == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Folder
	for _, e := range ents {
		src := filepath.Join(data, e.Name())
		if inside, err := os.ReadDir(src); !e.IsDir() || err != nil || len(inside) == 0 {
			continue
		}
		f, err := folder(ctx, src, tmp, e.Name(), public)
		if err != nil {
			return nil, fmt.Errorf("the files of %s: %w", e.Name(), err)
		}
		out = append(out, f)
	}
	return out, nil
}

func folder(ctx context.Context, src, tmp, part, public string) (Folder, error) {
	still, err := os.MkdirTemp(tmp, "still-")
	if err != nil {
		return Folder{}, err
	}
	defer os.RemoveAll(still)
	if err := CopyFolder(ctx, src, still); err != nil {
		return Folder{}, err
	}
	out := Folder{Part: part}
	if out.Files, out.Rows, err = survey(ctx, still); err != nil {
		return Folder{}, err
	}
	out.File, err = sealWith(ctx, filepath.Join(tmp, "files-"+part+".tar.age"), public, func(w io.Writer) error {
		t := tar.NewWriter(w)
		if err := t.AddFS(os.DirFS(still)); err != nil {
			return err
		}
		return t.Close()
	})
	return out, err
}

// Unpack puts a part's files into a new folder and checks each one.
func (s Store) Unpack(ctx context.Context, m Manifest, f Folder, key, to string) error {
	r, err := s.open(m, f.File, key)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	t := tar.NewReader(r)
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(h.Name)
		if !filepath.IsLocal(name) {
			return errors.New("the backup holds a file that would land outside its folder")
		}
		dst := filepath.Join(to, name)
		if h.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(dst, 0o700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		o, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(o, t); err != nil { //nolint:gosec // our own backup, already checked against its checksum
			o.Close()
			return err
		}
		if err := o.Close(); err != nil {
			return err
		}
	}
	files, rows, err := survey(ctx, to)
	if err != nil {
		return err
	}
	var diff []string
	for p, h := range f.Files {
		if files[p] != h {
			diff = append(diff, p+" is not the same")
		}
	}
	for p := range files {
		if _, ok := f.Files[p]; !ok {
			diff = append(diff, p+" should not be there")
		}
	}
	for k, n := range f.Rows {
		if rows[k] != n {
			diff = append(diff, fmt.Sprintf("%s has %d rows, not %d", k, rows[k], n))
		}
	}
	if len(diff) > 0 {
		slices.Sort(diff)
		return errors.New(strings.Join(diff[:min(len(diff), 5)], "; "))
	}
	return nil
}

// SwapFolder puts folder incoming in place of live and keeps the old one in aside.
func SwapFolder(live, incoming, aside string) (kept string, err error) {
	if err := os.MkdirAll(aside, 0o700); err != nil {
		return "", err
	}
	if _, err := os.Stat(live); err == nil {
		kept = filepath.Join(aside, fmt.Sprintf("%s-%d", filepath.Base(live), time.Now().UnixMilli()))
		if err := disk.Rename(live, kept); err != nil {
			return "", err
		}
	}
	if err := disk.Rename(incoming, live); err != nil {
		if kept != "" {
			_ = disk.Rename(kept, live)
		}
		return "", err
	}
	return kept, nil
}
