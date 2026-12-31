package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
)

// database is a throwaway PostgreSQL server on this computer only.
type database struct {
	bin, dir, url string
	port          int
	as            *syscall.Credential
	keep          bool // leave the files behind
}

func startDatabase(dir string) (*database, error) {
	found, _ := filepath.Glob("/usr/lib/postgresql/*/bin/initdb")
	sort.Strings(found)
	path, err := exec.LookPath("initdb")
	if err != nil && len(found) == 0 {
		return nil, fmt.Errorf("PostgreSQL is not installed here")
	}
	if err != nil {
		path = found[len(found)-1]
	}
	d := &database{bin: filepath.Dir(path), dir: dir}
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if os.Geteuid() == 0 { // PostgreSQL refuses to run as root
		u, err := user.Lookup("postgres")
		if err != nil {
			return nil, fmt.Errorf("PostgreSQL will not run as root, and there is no postgres user")
		}
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		d.as = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
		if err := os.Chown(dir, uid, gid); err != nil {
			return nil, err
		}
	}
	port, err := spare()
	if err != nil {
		return nil, err
	}
	if err := d.run("initdb", "-D", dir+"/data", "-U", "owner", "-A", "trust", "-E", "UTF8", "--no-sync"); err != nil {
		return nil, err
	}
	d.port, d.url = port, fmt.Sprintf("postgres://owner@127.0.0.1:%d/", port)
	return d, d.up("off")
}

// up starts the server. With wait on, what it called saved outlives its own
// crash. It would not outlive the computer's, and nothing here plays that.
func (d *database) up(wait string) error {
	return d.run("pg_ctl", "-D", d.dir+"/data", "-w", "-l", d.dir+"/log", "-o", fmt.Sprintf("-p %d -h 127.0.0.1 -k %s -c fsync=off -c synchronous_commit=%s -c full_page_writes=off", d.port, d.dir, wait), "start")
}

// spare is a port on this computer that nothing is using.
func spare() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (d *database) run(name string, args ...string) error {
	c := exec.Command(filepath.Join(d.bin, name), args...)
	c.Dir = d.dir
	if d.as != nil {
		c.SysProcAttr = &syscall.SysProcAttr{Credential: d.as}
	}
	if name == "pg_ctl" { // the server must not hold on to our pipes
		return c.Run()
	}
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %v: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *database) create(ctx context.Context, name string) (string, error) {
	p, err := pgxpool.New(ctx, d.url+"postgres")
	if err != nil {
		return "", err
	}
	defer p.Close()
	_, err = p.Exec(ctx, "CREATE DATABASE "+name)
	return d.url + name, err
}

func (d *database) stop() {
	d.run("pg_ctl", "-D", d.dir+"/data", "-m", "immediate", "stop")
	if !d.keep {
		os.RemoveAll(d.dir)
	}
}
