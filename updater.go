package main

import (
	"context"
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"loadedmile/demo/internal/update"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// updates.json holds the public address and public key. While either is empty
// the app never goes online.
//
//go:embed updates.json
var updatesJSON []byte

// Test builds point these at a server on the same computer.
var updateURL, updateKey string

// Status is what the page shows.
type Status struct {
	State   string   `json:"state"` // off, checking, current, offline, downloading, ready, installing, blocked, failed
	Current string   `json:"current"`
	Version string   `json:"version"`
	Notes   []string `json:"notes"`
	Message string   `json:"message"`
	Percent int      `json:"percent"`
}

// Updater is the only part of the app that goes online. The page can call its
// four exported methods and nothing else in Windows.
type Updater struct {
	ctx     context.Context
	client  *update.Client
	dir     string
	version string
	once    sync.Once

	mu   sync.Mutex
	st   Status
	busy bool
	next *update.Manifest
	path string
}

func newUpdater(version, dir string) *Updater {
	u := &Updater{version: version, dir: dir, st: Status{State: "off", Current: version}}
	var cfg struct{ URL, PublicKey string }
	json.Unmarshal(updatesJSON, &cfg)
	if updateURL != "" {
		cfg.URL, cfg.PublicKey = updateURL, updateKey
	}
	if cfg.URL == "" || cfg.PublicKey == "" {
		return u
	}
	key, _ := base64.StdEncoding.DecodeString(cfg.PublicKey)
	c, err := update.NewClient(cfg.URL, ed25519.PublicKey(key), version, dir)
	if err != nil {
		u.st.Message = err.Error()
		return u
	}
	u.client = c
	u.st.State = "checking"
	return u
}

func (u *Updater) set(change func(*Status)) {
	u.mu.Lock()
	change(&u.st)
	st := u.st
	u.mu.Unlock()
	runtime.EventsEmit(u.ctx, "update", st)
}

// Status is read once when the page opens. After that, events carry changes.
func (u *Updater) Status() Status { u.mu.Lock(); defer u.mu.Unlock(); return u.st }

// Ready is called when the first screen is drawn. Only then does the app look
// for updates, so a slow or missing connection never delays opening.
func (u *Updater) Ready() {
	u.once.Do(func() {
		update.Healthy(u.dir, u.version)
		go func() {
			time.Sleep(3 * time.Second)
			if r := update.LastFailure(u.dir); r != nil {
				u.set(func(s *Status) {
					s.State, s.Version, s.Message = "failed", r.Version, "Version "+r.Version+" was not installed because "+r.Reason+". You are still on "+u.version+" and nothing was lost."
				})
				update.Tidy(u.dir)
				return
			}
			update.Tidy(u.dir)
			u.look(false)
		}()
	})
}

// Check is the "Check now" button.
func (u *Updater) Check() { go func() { update.Forget(u.dir); u.look(true) }() }

func (u *Updater) look(asked bool) {
	u.mu.Lock()
	if u.client == nil || u.busy || u.st.State == "ready" {
		u.mu.Unlock()
		return
	}
	u.busy = true
	u.mu.Unlock()
	defer func() { u.mu.Lock(); u.busy = false; u.mu.Unlock() }()

	u.set(func(s *Status) { s.State, s.Message, s.Version, s.Percent = "checking", "", "", 0 })
	m, err := u.client.Check(u.ctx)
	if err == nil && m == nil || err == nil && !asked && m.Version == update.Skipped(u.dir) {
		u.set(func(s *Status) { s.State = "current" })
		return
	}
	if err == nil {
		u.set(func(s *Status) { s.State, s.Version, s.Notes = "downloading", m.Version, m.Notes })
		var path string
		path, err = u.client.Download(u.ctx, m, func(p int) { u.set(func(s *Status) { s.Percent = p }) })
		if err == nil {
			u.mu.Lock()
			u.next, u.path = m, path
			u.mu.Unlock()
			u.set(func(s *Status) { s.State, s.Percent = "ready", 100 })
			return
		}
	}
	if errors.Is(err, update.ErrUntrusted) {
		u.set(func(s *Status) {
			s.State, s.Message = "blocked", "An update was offered but it failed the safety check, so it was not installed. Nothing on this computer changed."
		})
		return
	}
	u.set(func(s *Status) { s.State = "offline" })
}

// Install is the "Restart and update" button.
func (u *Updater) Install() {
	u.mu.Lock()
	m, path, ok := u.next, u.path, u.st.State == "ready"
	if ok {
		u.st.State = "installing"
	}
	u.mu.Unlock()
	if !ok {
		return
	}
	exe, err := os.Executable()
	if err == nil {
		if real, e := filepath.EvalSymlinks(exe); e == nil {
			exe = real
		}
		if insideTemp(exe) {
			err = update.ErrFolder
		} else {
			err = update.Install(exe, u.version, u.dir, m, path)
		}
	}
	if err != nil {
		msg := "The update could not start. You are still on " + u.version + "."
		if errors.Is(err, update.ErrFolder) {
			msg = "The app cannot update itself in this folder. Take it out of the zip file, put it on the Desktop or in Documents, open it there and try again."
		} else if errors.Is(err, update.ErrUntrusted) {
			msg = "The download changed after it was checked, so it was not installed."
		}
		u.set(func(s *Status) { s.State, s.Message = "failed", msg })
		return
	}
	u.set(func(s *Status) {})
	runtime.Quit(u.ctx)
}

// Opening the app from inside the zip runs a throwaway copy in the Temp folder.
func insideTemp(exe string) bool {
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		tmp = os.TempDir()
	}
	rel, err := filepath.Rel(tmp, exe)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
