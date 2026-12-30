package proc

import (
	"errors"
	"os/exec"
	"strconv"
	"syscall"
)

// Group gives a program its own group, so a Ctrl+C in this window does not reach it first.
func Group(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// Windows has no polite signal for programs without a window, so a stop is a kill.
// The parts have to survive a crash anyway.
func polite(cmd *exec.Cmd) error { Kill(cmd); return nil }

// Kill ends a program and everything it started.
func Kill(cmd *exec.Cmd) {
	if exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run() != nil {
		_ = cmd.Process.Kill()
	}
}

// Freeze is not available on Windows.
func Freeze(int) error { return errors.New("not available on Windows") }

// CanFreeze says whether Freeze works here.
const CanFreeze = false

// Unprivileged does nothing: pg_ctl drops extra rights by itself on Windows.
func Unprivileged(*exec.Cmd) (uid, gid int) { return -1, -1 }

// PlainUser does not apply on Windows.
func PlainUser() (uid, gid int) { return -1, -1 }
