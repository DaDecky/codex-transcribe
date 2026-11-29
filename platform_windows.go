//go:build windows

package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
	procLocalFree    = kernel32.NewProc("LocalFree")
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	errorLockViolation      = syscall.Errno(33)
)

// tryLockFile takes a non-blocking exclusive lock on the first byte. It reports
// locked=false with a nil error when another process holds the lock.
func tryLockFile(f *os.File) (bool, error) {
	var ol syscall.Overlapped
	r, _, err := procLockFileEx.Call(f.Fd(), lockfileExclusiveLock|lockfileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r != 0 {
		return true, nil
	}
	if errors.Is(err, errorLockViolation) || errors.Is(err, syscall.ERROR_IO_PENDING) {
		return false, nil
	}
	return false, err
}

func unlockFile(f *os.File) {
	var ol syscall.Overlapped
	_, _, _ = procUnlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
}

// Windows reports synthetic Unix permission bits. Credential files live under
// the per-user %AppData% profile, whose ACL already limits access to the user.
func ownerOnly(fs.FileInfo) bool { return true }

func openBrowser(link string) error {
	// rundll32 hands the URL to the default browser without a shell, so the
	// query string's & characters are not interpreted.
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", link).Run()
}
