// Package oa moves files to and from Office Ally by SFTP, following its 837P
// companion guide: claim files go in "inbound", every reply comes from
// "outbound", and the file name must carry 837P, plus OATEST for a test.
//
// It will not reach any computer but this one unless allow_live is set.
package oa

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Config is the connector's settings file. The password itself is never in it.
type Config struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	PasswordEnv    string `json:"password_env,omitempty"`
	KeyFile        string `json:"key_file,omitempty"`
	HostKey        string `json:"host_key"`
	Inbound        string `json:"inbound"`
	Outbound       string `json:"outbound"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Test           bool   `json:"test"`
	AllowLive      bool   `json:"allow_live"`
}

// Published connection details, for the day someone goes live on purpose.
const (
	OfficeAllyHost = "ftp10.officeally.com"
	OfficeAllyPort = 22
)

var (
	// ErrLive stops any connection to another computer.
	ErrLive = errors.New("this connection would leave this computer, and allow_live is not set")
	// ErrUnsure means the file may or may not have arrived. Never send it again without asking.
	ErrUnsure = errors.New("the connection failed during the upload, so the file may or may not have arrived")
)

func (c Config) local() bool {
	if strings.EqualFold(c.Host, "localhost") {
		return true
	}
	ip := net.ParseIP(c.Host)
	return ip != nil && ip.IsLoopback()
}

// Check looks for mistakes before anything is dialled.
func (c Config) Check() error {
	switch {
	case c.Host == "" || c.Port < 1 || c.Port > 65535:
		return fmt.Errorf("the connector needs a host and a port")
	case !c.local() && !c.AllowLive:
		return fmt.Errorf("%w: %s", ErrLive, c.Host)
	case c.Username == "" || c.Inbound == "" || c.Outbound == "":
		return fmt.Errorf("the connector needs a username, an inbound folder and an outbound folder")
	case (c.PasswordEnv == "") == (c.KeyFile == ""):
		return fmt.Errorf("the connector needs either password_env or key_file, not both")
	case strings.TrimSpace(c.HostKey) == "":
		return fmt.Errorf("the connector needs the server's host_key, so it cannot be fooled by another server")
	}
	return nil
}

// Remote is one file waiting in the outbound folder.
type Remote struct {
	Name string
	Size int64
}

// Box is an open connection.
type Box struct {
	c    Config
	line *line
	ssh  *ssh.Client
	sftp *sftp.Client
}

// Open connects and checks that the server is the one we expect.
func Open(c Config) (*Box, error) {
	if err := c.Check(); err != nil {
		return nil, err
	}
	want, _, _, _, err := ssh.ParseAuthorizedKey([]byte(c.HostKey))
	if err != nil {
		return nil, fmt.Errorf("host_key is not a usable SSH public key: %w", err)
	}
	var auth ssh.AuthMethod
	if c.KeyFile != "" {
		pem, err := os.ReadFile(c.KeyFile)
		if err != nil {
			return nil, err
		}
		k, err := ssh.ParsePrivateKey(pem)
		if err != nil {
			return nil, fmt.Errorf("key_file is not a usable private key: %w", err)
		}
		auth = ssh.PublicKeys(k)
	} else {
		pw := os.Getenv(c.PasswordEnv)
		if pw == "" {
			return nil, fmt.Errorf("the environment variable %s is empty", c.PasswordEnv)
		}
		auth = ssh.Password(pw)
	}
	wait := time.Duration(c.TimeoutSeconds) * time.Second
	if wait <= 0 {
		wait = 30 * time.Second
	}
	host := c.Host
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1" // never trust a name lookup to stay on this computer
	}
	addr := net.JoinHostPort(host, strconv.Itoa(c.Port))
	tcp, err := net.DialTimeout("tcp", addr, wait)
	if err != nil {
		return nil, fmt.Errorf("could not reach the clearinghouse: %w", err)
	}
	conn := &line{Conn: tcp, wait: wait}
	defer conn.watch()()
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{User: c.Username, Auth: []ssh.AuthMethod{auth}, HostKeyCallback: ssh.FixedHostKey(want), HostKeyAlgorithms: algorithms(want), Timeout: wait})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("could not sign in to the clearinghouse: %w", err)
	}
	// From here on a pause may mean work, such as a virus scan at the end of an upload.
	conn.patient(3 * wait)
	client := ssh.NewClient(sc, chans, reqs)
	f, err := sftp.NewClient(client)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("the server does not offer SFTP: %w", err)
	}
	return &Box{c, conn, client, f}, nil
}

func algorithms(k ssh.PublicKey) []string {
	if k.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{k.Type()}
}

func (b *Box) Close() error {
	defer b.line.watch()()
	b.sftp.Close()
	return b.ssh.Close()
}

// line drops a connection on which nothing moves any more while something is being
// done. Without it, a server that stays connected and says nothing would hold this
// program, and the lock on its state, for ever. A slow server that goes on is fine.
type line struct {
	net.Conn
	wait time.Duration
	mu   sync.Mutex
	busy bool
}

// watch starts the clock and gives back what stops it.
func (l *line) watch() (rest func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.busy = true
	l.SetDeadline(time.Now().Add(l.wait))
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.busy = false
		l.SetDeadline(time.Time{})
	}
}

// patient changes how long the line may be quiet.
func (l *line) patient(wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.wait = wait
	if l.busy {
		l.SetDeadline(time.Now().Add(wait))
	}
}

func (l *line) moved(n int, err error) (int, error) {
	if l.mu.Lock(); n > 0 && l.busy {
		l.SetDeadline(time.Now().Add(l.wait))
	}
	l.mu.Unlock()
	return n, err
}

func (l *line) Read(p []byte) (int, error)  { return l.moved(l.Conn.Read(p)) }
func (l *line) Write(p []byte) (int, error) { return l.moved(l.Conn.Write(p)) }

var plainName = regexp.MustCompile(`^[A-Za-z0-9._ -]{1,150}$`)

// ClaimFileName builds a name Office Ally accepts. Without OATEST in the name it
// would treat a test as real, whatever the file itself says.
func ClaimFileName(submitterID, control string, test, institutional bool) string {
	kind := "837P"
	if institutional {
		kind = "837I"
	}
	if test {
		kind = "OATEST_" + kind
	}
	return fmt.Sprintf("%s_%s_%s.837", submitterID, kind, control)
}

func (b *Box) checkName(name string) error {
	if !plainName.MatchString(name) || !(strings.Contains(name, "837P") || strings.Contains(name, "837I")) || !strings.HasSuffix(name, ".837") {
		return fmt.Errorf("%q is not a claim file name Office Ally accepts", name)
	}
	if strings.Contains(name, "OATEST") != b.c.Test {
		return fmt.Errorf("%q does not match the connector's test setting", name)
	}
	return nil
}

// Put uploads one claim file. A plain error means nothing arrived and it is safe
// to try again. ErrUnsure means nobody knows, so nothing may be sent again.
func (b *Box) Put(name string, body []byte) error {
	if err := b.checkName(name); err != nil {
		return err
	}
	if b.c.Test != bytes.Contains(body[:min(len(body), 106)], []byte("*T*")) {
		return fmt.Errorf("the file's own test mark does not match the connector's test setting")
	}
	defer b.line.watch()()
	p := path.Join(b.c.Inbound, name)
	if _, err := b.sftp.Stat(p); err == nil {
		return fmt.Errorf("%w: a file called %s is already there", ErrUnsure, name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not look in the inbound folder: %w", err)
	}
	f, err := b.sftp.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrExist) {
			return fmt.Errorf("the server refused the upload: %w", err)
		}
		return fmt.Errorf("%w: %v", ErrUnsure, err)
	}
	if _, err = io.Copy(f, bytes.NewReader(body)); err != nil {
		f.Close()
		return fmt.Errorf("%w: %v", ErrUnsure, err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("%w: %v", ErrUnsure, err)
	}
	// Office Ally may collect the file at once, so a missing file is good news.
	if st, err := b.sftp.Stat(p); err == nil && st.Size() != int64(len(body)) {
		return fmt.Errorf("%w: the server has %d of %d bytes", ErrUnsure, st.Size(), len(body))
	}
	return nil
}

// List names the replies that are waiting. It never deletes any.
func (b *Box) List() ([]Remote, error) {
	defer b.line.watch()()
	fs, err := b.sftp.ReadDir(b.c.Outbound)
	if err != nil {
		return nil, fmt.Errorf("could not list the outbound folder: %w", err)
	}
	out := []Remote{}
	for _, f := range fs {
		if !f.IsDir() {
			out = append(out, Remote{f.Name(), f.Size()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// MaxReply keeps one huge file from filling this computer's memory.
const MaxReply = 100 << 20

// Get downloads one reply and makes sure all of it came.
func (b *Box) Get(r Remote) ([]byte, error) {
	if r.Name != path.Base(r.Name) || strings.ContainsAny(r.Name, `/\`) {
		return nil, fmt.Errorf("%q is not a plain file name", r.Name)
	}
	if r.Size > MaxReply {
		return nil, fmt.Errorf("%s is too large to read", r.Name)
	}
	defer b.line.watch()()
	f, err := b.sftp.Open(path.Join(b.c.Outbound, r.Name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, MaxReply))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) != r.Size {
		return nil, fmt.Errorf("%s changed size while it was being read; it will be read again next time", r.Name)
	}
	return body, nil
}
