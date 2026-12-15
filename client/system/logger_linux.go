//go:build !windows

package system

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func redirectStderr(f *os.File) {
	fd := int(f.Fd())
	if fd != int(syscall.Stderr) {
		_ = unix.Dup2(fd, int(syscall.Stderr))
	}
	if fd != int(syscall.Stdout) {
		_ = unix.Dup2(fd, int(syscall.Stdout))
	}
}
