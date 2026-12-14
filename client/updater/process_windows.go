//go:build windows

package updater

import (
	"os"
	"os/exec"
	"syscall"
)

const (
	winProcessQueryLimitedInformation = 0x1000
	winStillActive                    = 259
	winCreateNoWindow                 = 0x08000000
)

func isProcessRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(winProcessQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)

	var exitCode uint32
	if err := syscall.GetExitCodeProcess(h, &exitCode); err != nil {
		return false
	}
	return exitCode == winStillActive
}

func detachProcess(cmd *exec.Cmd, hideWindow bool) {
	flags := uint32(syscall.CREATE_NEW_PROCESS_GROUP)
	if hideWindow {
		flags |= winCreateNoWindow
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: flags,
	}
}

func removeHiddenFile(path string) error {
	if p, err := syscall.UTF16PtrFromString(path); err == nil {
		_ = syscall.SetFileAttributes(p, syscall.FILE_ATTRIBUTE_NORMAL)
	}
	return os.Remove(path)
}
