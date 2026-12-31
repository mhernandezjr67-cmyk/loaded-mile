package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Collect takes in the files waiting in a drop folder. Each agency has a folder
// named by its agency_id, where its product or a file server puts exports. A file
// is touched only after it has been still for a minute, so half a file is never
// read. It then goes to "done" or "problems" beside it, with its receipt.
func (d *Desk) Collect(ctx context.Context, folder string) error {
	all, err := d.Agencies(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range all {
		dir := filepath.Join(folder, a.AgencyID)
		list, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range list {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() || strings.HasPrefix(e.Name(), ".") || d.Now().Sub(info.ModTime()) < time.Minute {
				continue
			}
			if err := d.collect(ctx, a.AgencyID, dir, e.Name(), info.Size()); err != nil {
				errs = append(errs, fmt.Errorf("%s/%s: %w", a.AgencyID, e.Name(), err))
			}
		}
	}
	return errors.Join(errs...)
}

func (d *Desk) collect(ctx context.Context, agency, dir, name string, size int64) error {
	put := func(where string, note any) error {
		to := filepath.Join(dir, where)
		if err := os.MkdirAll(to, 0o700); err != nil {
			return err
		}
		stamp := d.Now().UTC().Format("20060102-150405.000-")
		b, err := json.MarshalIndent(note, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(to, stamp+name+".receipt.json"), b, 0o600); err != nil {
			return err
		}
		return os.Rename(filepath.Join(dir, name), filepath.Join(to, stamp+name))
	}
	if size > MaxFile {
		return put("problems", map[string]string{"error": "The file is larger than 64 MB."})
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	files, err := Files(name, b)
	if err != nil {
		return put("problems", map[string]string{"error": err.Error()})
	}
	names := keys(files)
	slices.Sort(names)
	out, where := []*Receipt{}, "done"
	for _, n := range names {
		// The file stays where it is when the database fails, and is tried again.
		r, err := d.Receive(ctx, Incoming{Channel: "folder", Sender: "folder", Name: n, Agency: agency, Body: files[n]})
		if err != nil {
			return err
		}
		if !slices.Contains([]string{"ok", "repeated"}, r.Code) {
			where = "problems"
		}
		for _, o := range r.Reports {
			if o.Result == "refused" {
				where = "problems"
			}
		}
		out = append(out, r)
	}
	if where == "problems" {
		slog.Warn("a file in the drop folder could not be used in full", "agency_id", agency, "file", name)
	}
	return put(where, out)
}
