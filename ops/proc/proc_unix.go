//go:build !windows

package proc

import (
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// Group puts a program in a group of its own, so everything it starts can be ended with it.
func Group(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	dieWithParent(cmd.SysProcAttr)
}

func polite(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }

// Kill ends a program and everything it started, at once.
func Kill(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// Freeze makes a program hang. Only the drills use it.
func Freeze(pid int) error { return syscall.Kill(-pid, syscall.SIGSTOP) }

// CanFreeze says whether Freeze works here.
const CanFreeze = true

// Unprivileged runs a command as an ordinary user when we are root, because
// PostgreSQL refuses to run as root. It returns that user's id, or -1.
func Unprivileged(cmd *exec.Cmd) (uid, gid int) {
	uid, gid = PlainUser()
	if uid >= 0 && cmd != nil {
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	}
	return uid, gid
}

// PlainUser is the user PostgreSQL runs as when we are root, or -1 when we are not.
func PlainUser() (uid, gid int) {
	if syscall.Geteuid() != 0 {
		return -1, -1
	}
	for _, name := range []string{"postgres", "nobody"} {
		if u, err := user.Lookup(name); err == nil {
			uid, _ = strconv.Atoi(u.Uid)
			gid, _ = strconv.Atoi(u.Gid)
			return uid, gid
		}
	}
	return 65534, 65534
}
