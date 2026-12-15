//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// Windows starts the service at login through a per-user Run registry value,
// which needs no administrator rights. Task Scheduler logon tasks often do,
// and a Windows Service would run as another account that cannot decrypt the
// user's DPAPI credentials. The Run value starts a copy of the binary marked
// as a GUI program so no console window opens; logs go to a file instead.

const (
	runKey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName = "Codex Transcribe"
	runnerName   = "codex-transcribe-background.exe"
)

var (
	advapi32               = syscall.NewLazyDLL("advapi32.dll")
	procRegSetKeyValueW    = advapi32.NewProc("RegSetKeyValueW")
	procRegDeleteKeyValueW = advapi32.NewProc("RegDeleteKeyValueW")
	procRegGetValueW       = advapi32.NewProc("RegGetValueW")
)

const (
	regSZ       = 1
	rrfRtRegSZ  = 0x00000002
	errNotFound = 2 // ERROR_FILE_NOT_FOUND
)

func serviceLayoutForUser() (serviceLayout, error) {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		dir, err := os.UserCacheDir() // %LocalAppData% on Windows
		if err != nil {
			return serviceLayout{}, err
		}
		local = dir
	}
	bin := filepath.Join(local, "Programs", "codex-transcribe")
	return serviceLayout{
		BinDir:  bin,
		Binary:  filepath.Join(bin, "codex-transcribe.exe"),
		Runner:  filepath.Join(bin, runnerName),
		LogFile: filepath.Join(local, "codex-transcribe", "logs", "codex-transcribe.log"),
		Where:   `starts at login (HKCU\` + runKey + `\` + runValueName + `)`,
	}, nil
}

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func compatModeFlag(compatMode bool) string {
	if compatMode {
		return "-compat-mode=true"
	}
	return "-compat-mode=false"
}

func runCommandLine(l serviceLayout, listen string, compatMode bool) string {
	return strings.Join([]string{
		syscall.EscapeArg(l.Runner),
		"-listen", syscall.EscapeArg(listen),
		compatModeFlag(compatMode),
		"-log-file", syscall.EscapeArg(l.LogFile),
	}, " ")
}

func setRunValue(value string) error {
	data, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	r, _, _ := procRegSetKeyValueW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(utf16Ptr(runKey))),
		uintptr(unsafe.Pointer(utf16Ptr(runValueName))),
		regSZ,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)*2),
	)
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func getRunValue() (string, bool) {
	buf := make([]uint16, 2048)
	size := uint32(len(buf) * 2)
	r, _, _ := procRegGetValueW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(utf16Ptr(runKey))),
		uintptr(unsafe.Pointer(utf16Ptr(runValueName))),
		rrfRtRegSZ,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r != 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

func deleteRunValue() error {
	r, _, _ := procRegDeleteKeyValueW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(utf16Ptr(runKey))),
		uintptr(unsafe.Pointer(utf16Ptr(runValueName))),
	)
	if r != 0 && r != errNotFound {
		return syscall.Errno(r)
	}
	return nil
}

func platformServiceConflict(serviceLayout) error { return nil }

func platformServiceInstalled(l serviceLayout) bool {
	value, ok := getRunValue()
	return ok && strings.Contains(strings.ToLower(value), strings.ToLower(l.Runner))
}

func platformServiceInstall(l serviceLayout, listen string, compatMode bool) error {
	if err := setRunValue(runCommandLine(l, listen, compatMode)); err != nil {
		return errors.New("cannot register the login entry in the Windows registry: " + err.Error())
	}
	return startRunner(l, listen, compatMode)
}

func platformServiceUninstall(l serviceLayout) error {
	_ = platformServiceStop(l)
	return deleteRunValue()
}

func startRunner(l serviceLayout, listen string, compatMode bool) error {
	const detachedProcess, createNewProcessGroup = 0x00000008, 0x00000200
	args := []string{"-listen", listen, compatModeFlag(compatMode), "-log-file", l.LogFile}
	cmd := exec.Command(l.Runner, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func platformServiceStart(l serviceLayout) error {
	state, err := readServiceState(l)
	if err != nil {
		return err
	}
	return startRunner(l, state.Listen, state.CompatMode)
}

func platformServiceStop(serviceLayout) error {
	// Only the service uses this image name. Exit code 128 means none running.
	err := exec.Command("taskkill", "/F", "/IM", runnerName).Run()
	var exitErr *exec.ExitError
	if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 128) {
		return errors.New("cannot stop the running service: " + err.Error())
	}
	return nil
}
