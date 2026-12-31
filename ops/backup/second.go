package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"loadedmile/ops/disk"
)

// CopyMark is a small file that says a folder is meant for second copies. An
// unplugged drive often leaves an empty folder behind, and copies written there
// would sit on the very disk they are meant to outlive.
const CopyMark = "loaded-mile-copies.txt"

// ErrNoMark means the second place does not look like the one used before.
var ErrNoMark = errors.New("the second place for backups is empty or not connected. If it is a new one, put an empty file named " + CopyMark + " in it")

// CopyAway copies every backup the second place lacks, checks each file after
// writing it, and keeps the same number of old ones there. Backups are already
// locked with the public key, so the second place cannot read them. first says
// that no copy was ever made, so the folder may be marked now.
func (s Store) CopyAway(ctx context.Context, to string, first bool) (copied int, err error) {
	if st, err := os.Stat(to); err != nil || !st.IsDir() {
		return 0, fmt.Errorf("the second place for backups is not there: %s", to)
	}
	mark := filepath.Join(to, CopyMark)
	if _, err := os.Stat(mark); errors.Is(err, fs.ErrNotExist) {
		if !first {
			return 0, ErrNoMark
		}
		if err := os.WriteFile(mark, []byte("Second copies of the Loaded Mile backups. They are locked and need the private key.\n"), 0o600); err != nil {
			return 0, err
		}
	} else if err != nil {
		return 0, err
	}
	there := Store{Dir: to, Keep: s.Keep}
	there.sweep()
	have, err := there.List()
	if err != nil {
		return 0, err
	}
	mine, err := s.List()
	if err != nil {
		return 0, err
	}
	// Leave out what the second place would throw away at once.
	all := slices.Clone(have)
	for _, m := range mine {
		if !slices.ContainsFunc(have, func(h Manifest) bool { return h.ID == m.ID }) {
			all = append(all, m)
		}
	}
	slices.SortFunc(all, func(a, b Manifest) int { return b.At.Compare(a.At) })
	old := map[string]bool{}
	if s.Keep != (Keep{}) {
		for _, m := range drop(all, s.Keep) {
			old[m.ID] = true
		}
	}
	var bad error
	for _, m := range mine { // newest first, so the one that matters most goes before any trouble
		if old[m.ID] || slices.ContainsFunc(have, func(h Manifest) bool { return h.ID == m.ID }) {
			continue
		}
		if err := s.copyOne(ctx, m, to); err != nil {
			if ctx.Err() != nil {
				return copied, ctx.Err()
			}
			bad = errors.Join(bad, fmt.Errorf("backup %s: %w", m.ID, err))
			continue
		}
		copied++
	}
	if bad == nil {
		there.prune(s.Keep)
	}
	return copied, bad
}

func (s Store) copyOne(ctx context.Context, m Manifest, to string) (err error) {
	tmp, err := os.MkdirTemp(to, "partial-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(tmp)
		}
	}()
	files := []File{m.Roles}
	for _, d := range m.Databases {
		files = append(files, d.File)
	}
	for _, f := range m.Folders {
		files = append(files, f.File)
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := copyChecked(filepath.Join(s.Dir, m.ID, filepath.Base(f.Name)), filepath.Join(tmp, filepath.Base(f.Name)), f); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(m, "", " ") // last, because it is what makes a backup whole
	if err != nil {
		return err
	}
	if err := disk.Write(filepath.Join(tmp, "manifest.json"), b, 0o600); err != nil {
		return err
	}
	return disk.Rename(tmp, filepath.Join(to, m.ID))
}

// copyChecked copies a file and reads the copy back, because a bad drive can
// take a file without complaint.
func copyChecked(from, to string, want File) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	back, err := os.Open(to)
	if err != nil {
		return err
	}
	defer back.Close()
	h := sha256.New()
	n, err := io.Copy(h, back)
	if err != nil {
		return err
	}
	if n != want.Bytes || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return fmt.Errorf("the copy of %s does not match its checksum", want.Name)
	}
	return nil
}
