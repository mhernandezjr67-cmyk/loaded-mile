package parts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"loadedmile/agencies/ojson"
	"loadedmile/agencies/profile"
)

func fmtBps(n int64) string { return fmt.Sprintf("%d.%02d", n/100, n%100) }
func money(c int64) string  { return fmt.Sprintf("$%d.%02d", c/100, c%100) }

// Target is where one part is found: its file, or its address and key.
type Target struct {
	Spec
	File string
	URL  string
	Pass string
	Now  func() time.Time
	HTTP *http.Client
}

// ErrAway means the part is not set up here. That is not a fault.
var ErrAway = errors.New("this part is not set up here")

// Broken is a file or an answer of another part that we cannot read. A person has to look.
type Broken struct{ Why string }

func (b *Broken) Error() string { return b.Why }

// Difference is one value that is not what the profile says.
type Difference struct {
	Field string `json:"field"`
	Has   string `json:"has"`
	Want  string `json:"want"`
}

func root(id string) string { return "agencies[agency_id=" + id + "]" }

func words(v ojson.Value, ok bool) string {
	if !ok || v == nil {
		return ""
	}
	if s, is := v.(string); is {
		return s
	}
	return strings.Join(strings.Fields(string(ojson.Bytes(v))), " ")
}

// same treats a missing field, null and an empty text or list alike when the profile wants nothing there.
func same(have ojson.Value, ok bool, want any) bool {
	if want == nil {
		return !ok || have == nil
	}
	return ok && ojson.Same(have, ojson.From(want))
}

// diff compares an agency as a part has it with the profile.
func (t *Target) diff(have ojson.Value, p *profile.Profile) (out []Difference) {
	out = []Difference{}
	for _, x := range t.Must(p) {
		v, ok := ojson.Get(have, x.Path)
		if !same(v, ok, x.Val) {
			w := ""
			if x.Val != nil {
				w = words(ojson.From(x.Val), true)
			}
			out = append(out, Difference{x.Path, words(v, ok), w})
		}
	}
	return out
}

// fill puts the profile's values into an agency. fresh is an agency that is new there.
func (t *Target) fill(at ojson.Value, p *profile.Profile, fresh bool) error {
	if fresh && t.Once != nil {
		for _, x := range t.Once(p) {
			if err := ojson.Put(at, x.Path, ojson.From(x.Val)); err != nil {
				return &Broken{err.Error()}
			}
		}
	}
	for _, x := range t.Must(p) {
		if x.Val == nil {
			drop(at, x.Path)
			continue
		}
		if v, ok := ojson.Get(at, x.Path); ok && ojson.Same(v, ojson.From(x.Val)) {
			continue
		}
		if err := ojson.Put(at, x.Path, ojson.From(x.Val)); err != nil {
			return &Broken{err.Error()}
		}
	}
	return nil
}

func drop(at ojson.Value, path string) {
	parent, field := "", path
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		parent, field = path[:i], path[i+1:]
	}
	if parent != "" {
		v, ok := ojson.Get(at, parent)
		if !ok {
			return
		}
		at = v
	}
	if o, ok := at.(*ojson.Object); ok {
		if _, there := o.Vals[field]; there {
			delete(o.Vals, field)
			o.Keys = slices.DeleteFunc(o.Keys, func(k string) bool { return k == field })
		}
	}
}

// Look reads the agency from the part. found is false when the part does not know it yet.
func (t *Target) Look(ctx context.Context, p *profile.Profile) (found bool, diffs []Difference, err error) {
	var have ojson.Value
	if t.Web {
		have, found, err = t.get(ctx, p.AgencyID)
	} else {
		var file ojson.Value
		if file, _, err = t.read(); err == nil {
			have, found = ojson.Get(file, root(p.AgencyID))
		}
	}
	if err != nil || !found {
		return false, nil, err
	}
	return true, t.diff(have, p), nil
}

// Write makes the part say what the profile says. Writing again changes nothing.
func (t *Target) Write(ctx context.Context, p *profile.Profile) (changed bool, err error) {
	if t.Web {
		return t.put(ctx, p)
	}
	for range 5 {
		file, raw, err := t.read()
		if err != nil {
			return false, err
		}
		top, ok := file.(*ojson.Object)
		if !ok {
			return false, &Broken{"The file does not hold an object."}
		}
		if v, there := top.Vals["agencies"]; !there || v == nil {
			top.Set("agencies", &ojson.List{})
		}
		at, found := ojson.Get(file, root(p.AgencyID))
		if !found {
			l, ok := top.Vals["agencies"].(*ojson.List)
			if !ok {
				return false, &Broken{"The agencies in this file are not a list."}
			}
			o := ojson.New()
			o.Set("agency_id", p.AgencyID)
			l.Items = append(l.Items, o)
			at = o
		}
		if err := t.fill(at, p, !found); err != nil {
			return false, err
		}
		before, _ := ojson.Parse(raw) // it was read a moment ago
		if ojson.Same(before, file) {
			return false, nil
		}
		done, err := t.swap(raw, ojson.Bytes(file))
		if err != nil || done {
			return done, err
		}
	}
	return false, errors.New("somebody else keeps changing this file")
}

func (t *Target) read() (ojson.Value, []byte, error) {
	if t.File == "" {
		return nil, nil, ErrAway
	}
	raw, err := os.ReadFile(t.File)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, ErrAway
	}
	if err != nil {
		return nil, nil, err
	}
	v, err := ojson.Parse(raw)
	if err != nil {
		return nil, nil, &Broken{"The file is not JSON that can be read: " + err.Error()}
	}
	return v, raw, nil
}

// Copies is how many old files are kept beside the new one.
const Copies = 20

// swap puts a new file in the place of the old one in a single step, after keeping a copy.
// It does nothing when the file is no longer the one that was read.
func (t *Target) swap(old, now []byte) (bool, error) {
	info, err := os.Stat(t.File)
	if err != nil {
		return false, err
	}
	stamp := t.Now().UTC().Format("20060102T150405.000000000")
	if err := save(t.File+".before-"+stamp, old, info.Mode().Perm()); err != nil {
		return false, err
	}
	tmp := t.File + ".new-" + stamp
	halves, _ := filepath.Glob(t.File + ".new-*")
	for _, h := range halves {
		os.Remove(h) //nolint:errcheck // left behind when the program was stopped in the middle
	}
	if err := save(tmp, now, info.Mode().Perm()); err != nil {
		return false, err
	}
	defer os.Remove(tmp) //nolint:errcheck // gone already when all went well
	if raw, err := os.ReadFile(t.File); err != nil || !bytes.Equal(raw, old) {
		os.Remove(t.File + ".before-" + stamp) //nolint:errcheck // only a copy
		return false, err
	}
	if err := os.Rename(tmp, t.File); err != nil {
		return false, err
	}
	if d, err := os.Open(filepath.Dir(t.File)); err == nil {
		d.Sync()  //nolint:errcheck // not every system can
		d.Close() //nolint:errcheck // only read
	}
	olds, _ := filepath.Glob(t.File + ".before-*")
	slices.Sort(olds)
	for len(olds) > Copies {
		os.Remove(olds[0]) //nolint:errcheck // an old copy
		olds = olds[1:]
	}
	return true, nil
}

func save(path string, b []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

func (t *Target) ask(ctx context.Context, method, id string, body []byte) (int, []byte, error) {
	if t.URL == "" || t.Pass == "" {
		return 0, nil, ErrAway
	}
	q, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(t.URL, "/")+"/v1/agencies/"+url.PathEscape(id), bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	q.Header.Set("Authorization", "Bearer "+t.Pass)
	q.Header.Set("Content-Type", "application/json")
	r, err := t.HTTP.Do(q)
	if err != nil {
		return 0, nil, fmt.Errorf("it does not answer: %w", err)
	}
	defer r.Body.Close() //nolint:errcheck // read below
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	return r.StatusCode, b, err
}

func (t *Target) get(ctx context.Context, id string) (ojson.Value, bool, error) {
	code, b, err := t.ask(ctx, http.MethodGet, id, nil)
	switch {
	case err != nil:
		return nil, false, err
	case code == http.StatusNotFound:
		m := struct{ Code string }{}
		if json.Unmarshal(b, &m) != nil || m.Code != "not_found" {
			return nil, false, &Broken{"It has no address for agencies. It may be an older version."}
		}
		return nil, false, nil
	case code != http.StatusOK:
		return nil, false, answered(code, b)
	}
	v, err := ojson.Parse(b)
	if err != nil {
		return nil, false, &Broken{"It answered with something that is not JSON."}
	}
	return v, true, nil
}

func answered(code int, b []byte) error {
	m := struct{ Message string }{}
	if json.Unmarshal(b, &m) != nil || m.Message == "" {
		m.Message = fmt.Sprintf("It answered with status %d.", code)
	}
	if code >= 500 {
		return errors.New(m.Message)
	}
	return &Broken{m.Message}
}

func (t *Target) put(ctx context.Context, p *profile.Profile) (bool, error) {
	have, found, err := t.get(ctx, p.AgencyID)
	if err != nil {
		return false, err
	}
	if found && len(t.diff(have, p)) == 0 {
		return false, nil
	}
	if !found {
		o := ojson.New()
		o.Set("agency_id", p.AgencyID)
		have = o
	}
	if err := t.fill(have, p, !found); err != nil {
		return false, err
	}
	code, b, err := t.ask(ctx, http.MethodPut, p.AgencyID, ojson.Bytes(have))
	if err != nil {
		return false, err
	}
	if code != http.StatusOK {
		return false, answered(code, b)
	}
	v, err := ojson.Parse(b)
	if err != nil || len(t.diff(v, p)) > 0 {
		return false, &Broken{"It said yes, and kept something else."}
	}
	return true, nil
}
