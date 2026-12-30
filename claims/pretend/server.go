// Package pretend is a make-believe clearinghouse for tests and demos. It runs an
// SFTP server on this computer only, reads the claim files it is given, and
// answers with the same kinds of files Office Ally sends. It knows nobody real.
package pretend

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Server is one pretend clearinghouse with its own folder.
type Server struct {
	House   *House
	HostKey string // what a connector must be told to expect
	Port    int

	root     *os.Root
	listener net.Listener
	conf     *ssh.ServerConfig

	mu       sync.Mutex
	finished map[string]bool // uploads that were closed properly
	conns    map[net.Conn]bool

	// CutUploadsAfter drops the connection after this many bytes. Zero means never.
	CutUploadsAfter atomic.Int64
}

// Start listens on a free port of 127.0.0.1. It cannot listen anywhere else.
func Start(dir, user, password string, h *House) (*Server, error) {
	return StartAt(dir, user, password, h, 0)
}

// StartAt is Start on a chosen port.
func StartAt(dir, user, password string, h *House, port int) (*Server, error) {
	if password == "" {
		return nil, fmt.Errorf("the pretend clearinghouse needs a password")
	}
	for _, d := range []string{"inbound", "outbound"} {
		if err := os.MkdirAll(dir+"/"+d, 0o700); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, err
	}
	s := &Server{House: h, root: root, finished: map[string]bool{}, conns: map[net.Conn]bool{}, HostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))}
	s.conf = &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if c.User() == user && subtle.ConstantTimeCompare(pw, []byte(password)) == 1 {
			return nil, nil
		}
		return nil, errors.New("wrong name or password")
	}}
	s.conf.AddHostKey(signer)
	if s.listener, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		return nil, err
	}
	s.Port = s.listener.Addr().(*net.TCPAddr).Port
	go s.accept()
	return s, nil
}

// Close stops the server and drops every connection.
func (s *Server) Close() {
	s.listener.Close()
	s.mu.Lock()
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	s.root.Close()
}

func (s *Server) accept() {
	for {
		c, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[c] = true
		s.mu.Unlock()
		go func() {
			s.serve(c)
			c.Close()
			s.mu.Lock()
			delete(s.conns, c)
			s.mu.Unlock()
		}()
	}
}

func (s *Server) serve(c net.Conn) {
	c.SetDeadline(time.Now().Add(30 * time.Second))
	sc, chans, reqs, err := ssh.NewServerConn(c, s.conf)
	if err != nil {
		return
	}
	c.SetDeadline(time.Time{})
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for n := range chans {
		if n.ChannelType() != "session" {
			n.Reject(ssh.UnknownChannelType, "files only")
			continue
		}
		ch, rs, err := n.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range rs {
				ok := r.Type == "subsystem" && len(r.Payload) > 4 && string(r.Payload[4:]) == "sftp"
				r.Reply(ok, nil)
				if ok {
					go func() {
						h := &files{s, c}
						srv := sftp.NewRequestServer(ch, sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h})
						srv.Serve()
						srv.Close()
						ch.Close()
					}()
				}
			}
		}()
	}
}

// files answers SFTP requests inside the server's own folder and nowhere else.
type files struct {
	s    *Server
	conn net.Conn
}

func inside(p string) string {
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	if p == "" {
		return "."
	}
	return p
}

func (h *files) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	return h.s.root.Open(inside(r.Filepath))
}

func (h *files) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	p := inside(r.Filepath)
	if path.Dir(p) != "inbound" {
		return nil, os.ErrPermission
	}
	f, err := h.s.root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return &upload{f, h, p, 0}, nil
}

func (h *files) Filecmd(r *sftp.Request) error {
	if r.Method == "Setstat" {
		return nil
	}
	return os.ErrPermission // no deleting, renaming or making folders
}

type listing []os.FileInfo

func (l listing) ListAt(out []os.FileInfo, at int64) (int, error) {
	if at >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(out, l[at:])
	if n < len(out) {
		return n, io.EOF
	}
	return n, nil
}

func (h *files) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	p := inside(r.Filepath)
	if r.Method == "Stat" {
		st, err := h.s.root.Stat(p)
		if err != nil {
			return nil, err
		}
		return listing{st}, nil
	}
	if r.Method != "List" {
		return nil, os.ErrPermission
	}
	d, err := h.s.root.Open(p)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	l, err := d.Readdir(-1)
	return listing(l), err
}

type upload struct {
	f     *os.File
	h     *files
	name  string
	bytes int64
}

func (u *upload) WriteAt(b []byte, at int64) (int, error) {
	n, err := u.f.WriteAt(b, at)
	u.h.s.mu.Lock()
	u.bytes += int64(n)
	cut := u.h.s.CutUploadsAfter.Load() > 0 && u.bytes >= u.h.s.CutUploadsAfter.Load()
	u.h.s.mu.Unlock()
	if cut {
		u.h.conn.Close()
	}
	return n, err
}

func (u *upload) Close() error {
	u.h.s.mu.Lock()
	if u.h.s.CutUploadsAfter.Load() == 0 {
		u.h.s.finished[u.name] = true
	}
	u.h.s.mu.Unlock()
	return u.f.Close()
}

// Work reads every finished upload, answers it, and returns the reply names.
func (s *Server) Work() ([]string, error) {
	s.mu.Lock()
	names := []string{}
	for n := range s.finished {
		names = append(names, n)
	}
	s.finished = map[string]bool{}
	s.mu.Unlock()
	sort.Strings(names)
	made := []string{}
	for _, n := range names {
		body, err := s.root.ReadFile(n)
		if err != nil {
			return made, err
		}
		if err := s.root.Remove(n); err != nil { // collected, as a real one would
			return made, err
		}
		for _, r := range s.House.Answer(path.Base(n), body) {
			if err := s.root.WriteFile("outbound/"+r.Name, r.Body, 0o600); err != nil {
				return made, err
			}
			made = append(made, r.Name)
		}
	}
	return made, nil
}

// Drop puts a file straight into the outbound folder, for tests of odd replies.
func (s *Server) Drop(name string, body []byte) error {
	return s.root.WriteFile("outbound/"+name, body, 0o600)
}
