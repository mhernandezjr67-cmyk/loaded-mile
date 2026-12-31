package oa

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Step is one thing Try looked at.
type Step struct {
	Step   string `json:"step"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Trial is what Try found.
type Trial struct {
	OK        bool   `json:"ok"`
	Steps     []Step `json:"steps"`
	ServerKey string `json:"server_key,omitempty"` // the key the server showed, for host_key
	Print     string `json:"key_fingerprint,omitempty"`
}

var errSeen = errors.New("seen")

// Try goes through the connection step by step and changes nothing on the server:
// it uploads nothing, downloads nothing and deletes nothing. Without a host_key it
// only asks the server for its key and leaves before any password is sent.
func Try(c Config) *Trial {
	t := &Trial{Steps: []Step{}}
	add := func(step string, err error, good string) bool {
		s := Step{step, err == nil, good}
		if err != nil {
			s.Detail = err.Error()
		}
		t.Steps = append(t.Steps, s)
		return err == nil
	}
	asked := c
	if strings.TrimSpace(c.HostKey) == "" {
		asked.HostKey = "unknown"
	}
	if !add("settings", asked.Check(), "The settings are complete.") {
		return t
	}
	key, err := serverKey(c)
	if !add("reach the server", err, "The server at "+c.Host+" answered.") {
		return t
	}
	t.ServerKey, t.Print = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), ssh.FingerprintSHA256(key)
	if strings.TrimSpace(c.HostKey) == "" {
		add("server key", fmt.Errorf("no host_key is set. The server showed the key below. Ask Office Ally for its key by phone, compare the two, and only then put it in the settings. No password was sent"), "")
		return t
	}
	b, err := Open(c)
	if !add("sign in", err, "The server's key is the expected one, and the sign-in worked.") {
		return t
	}
	defer b.Close()
	rest := b.line.watch()
	st, err := b.sftp.Stat(c.Inbound)
	rest()
	if err == nil && !st.IsDir() {
		err = fmt.Errorf("%s is not a folder", c.Inbound)
	}
	in := add("inbound folder", err, "Claim files can go to "+c.Inbound+". Nothing was uploaded.")
	list, err := b.List()
	out := add("outbound folder", err, fmt.Sprintf("%d files are waiting in %s. None was read.", len(list), c.Outbound))
	t.OK = in && out
	return t
}

// serverKey asks for the server's key and hangs up.
func serverKey(c Config) (ssh.PublicKey, error) {
	wait := time.Duration(c.TimeoutSeconds) * time.Second
	if wait <= 0 {
		wait = 30 * time.Second
	}
	host := c.Host
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(c.Port))
	conn, err := net.DialTimeout("tcp", addr, wait)
	if err != nil {
		return nil, fmt.Errorf("could not reach the clearinghouse: %w", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(wait))
	conf := &ssh.ClientConfig{User: c.Username, Timeout: wait}
	if want, _, _, _, err := ssh.ParseAuthorizedKey([]byte(c.HostKey)); err == nil {
		conf.HostKeyAlgorithms = algorithms(want) // servers have several keys. Ask for the one we know
	}
	var seen ssh.PublicKey
	conf.HostKeyCallback = func(_ string, _ net.Addr, k ssh.PublicKey) error { seen = k; return errSeen }
	_, _, _, err = ssh.NewClientConn(conn, addr, conf)
	if seen == nil {
		return nil, fmt.Errorf("the server did not show a key: %w", err)
	}
	return seen, nil
}
