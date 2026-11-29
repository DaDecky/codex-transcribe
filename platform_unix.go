//go:build !windows

package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

// tryLockFile takes a non-blocking exclusive lock. It reports locked=false with
// a nil error when another process holds the lock.
func tryLockFile(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, err
}

func unlockFile(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// ownerOnly reports whether a credential file is private to its owner.
func ownerOnly(info fs.FileInfo) bool { return info.Mode().Perm()&0077 == 0 }

func openBrowser(link string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", link).Run()
	}
	return exec.Command("xdg-open", link).Run()
}
