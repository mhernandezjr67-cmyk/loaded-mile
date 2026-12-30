package proc

import "syscall"

// If the watchdog itself is killed, its programs stop too, so a new watchdog never finds strays.
func dieWithParent(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGKILL }
