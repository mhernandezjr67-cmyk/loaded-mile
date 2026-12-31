package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"loadedmile/ops/disk"
)

// NewKeys gives every part a new database password, and new keys for the calls
// between parts. The old ones open nothing afterwards. The parts stand still
// for some seconds.
func (r *Runner) NewKeys(ctx context.Context) error {
	defer r.begin("making new passwords and keys")()
	dir := r.path("secrets")
	old, err := os.MkdirTemp(dir, oldKeys)
	if err != nil {
		return err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	r.say("Stopping the parts to give them new passwords and keys")
	r.stopParts(r.live())
	var moved []string
	for _, e := range ents {
		// Settings a person wrote (.env) stay, and so does the key that commands like this one use now.
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".secret") || e.Name() == "control.secret" {
			continue
		}
		if err = disk.Rename(filepath.Join(dir, e.Name()), filepath.Join(old, e.Name())); err != nil {
			break
		}
		moved = append(moved, e.Name())
	}
	if err == nil {
		if err = r.again(ctx); err == nil {
			err = settle(ctx, r.live(), r.StartMax)
		}
	}
	if err != nil { // every start sets the passwords from the files, so putting them back is enough
		r.say("The new passwords and keys did not work: %s. Going back to the old ones", plain(err))
		r.stopParts(r.live())
		for _, n := range moved {
			if e := disk.Rename(filepath.Join(old, n), filepath.Join(dir, n)); e != nil {
				return errors.Join(err, e)
			}
		}
		_ = os.RemoveAll(old)
		return errors.Join(err, r.again(ctx))
	}
	r.mu.Lock()
	r.st.KeysAt = time.Now().UTC()
	r.mu.Unlock()
	r.say("Every part has a new password and new keys. The old ones open nothing")
	return errors.Join(os.RemoveAll(old), r.save())
}

// oldKeys begins the name of the folder with passwords that are being replaced.
const oldKeys = "old-"
