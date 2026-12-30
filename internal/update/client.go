package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Client talks to the update host. It sends nothing but plain file requests.
type Client struct {
	Base    string // folder address, ending in a slash
	Key     ed25519.PublicKey
	Current string
	Dir     string // where downloads wait
	HTTP    *http.Client
}

// secure allows https, or plain http to this same computer for tests.
func secure(u *url.URL) bool {
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "http" && ip != nil && ip.IsLoopback()
}

// NewClient refuses an address that is not https.
func NewClient(base string, key ed25519.PublicKey, current, dir string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || !secure(u) {
		return nil, fmt.Errorf("update address %q must start with https://", base)
	}
	if len(key) != ed25519.PublicKeySize {
		return nil, errors.New("the update key is missing or the wrong length")
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 15 * time.Second
	return &Client{Base: base, Key: key, Current: current, Dir: dir, HTTP: &http.Client{
		Transport: t,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 5 || !secure(r.URL) {
				return errors.New("refused redirect")
			}
			return nil
		},
	}}, nil
}

func (c *Client) get(ctx context.Context, name string) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+name, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "LoadedMileDemo/"+c.Current)
	r.Header.Set("Cache-Control", "no-cache")
	res, err := c.HTTP.Do(r)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("the update address answered %s", res.Status)
	}
	return res, nil
}

// Check returns the newer version, or nil when this copy is already current.
// Older versions are ignored, so nobody can walk an app back to an old flaw.
func (c *Client) Check(ctx context.Context) (*Manifest, error) {
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	res, err := c.get(ctx, ManifestName)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxManifest+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxManifest {
		return nil, errors.New("the update file is too large")
	}
	m, err := Open(c.Key, data)
	if err != nil {
		return nil, err
	}
	if !Newer(m.Version, c.Current) {
		return nil, nil
	}
	return &m, nil
}

// Download saves the program and returns its path only if every byte matches
// what was signed. Anything else is deleted.
func (c *Client) Download(ctx context.Context, m *Manifest, progress func(percent int)) (string, error) {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(c.Dir, m.File)
	if Matches(path, m.Size, m.SHA256) == nil {
		return path, nil
	}
	ctx, stop := context.WithTimeout(ctx, 20*time.Minute)
	defer stop()
	res, err := c.get(ctx, m.File)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	part := path + ".part"
	defer os.Remove(part)
	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return "", err
	}
	w := &meter{f: f, total: m.Size, tell: progress}
	_, err = io.Copy(w, io.LimitReader(res.Body, m.Size+1))
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	if w.n < m.Size {
		return "", errors.New("the download was cut short")
	}
	if err := Matches(part, m.Size, m.SHA256); err != nil {
		return "", err
	}
	return path, os.Rename(part, path)
}

type meter struct {
	f        *os.File
	n, total int64
	last     int
	tell     func(int)
}

func (m *meter) Write(p []byte) (int, error) {
	n, err := m.f.Write(p)
	m.n += int64(n)
	if pc := int(min(m.n, m.total) * 100 / m.total); m.tell != nil && pc >= m.last+5 {
		m.last = pc
		m.tell(pc)
	}
	return n, err
}

// Matches reads the file back from disk and compares size and SHA-256.
func Matches(path string, size int64, sum string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if n != size || subtle.ConstantTimeCompare([]byte(hex.EncodeToString(h.Sum(nil))), []byte(strings.ToLower(sum))) != 1 {
		return fmt.Errorf("%w: the download does not match what was signed", ErrUntrusted)
	}
	return nil
}
