//go:build unix

package webman

import "syscall"

// detachProcAttr starts a background master in its own session (daemon mode).
func detachProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// childProcAttr puts a worker in its own process group so terminal Ctrl+C only
// reaches the master, which then stops workers gracefully via the control port.
func childProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
