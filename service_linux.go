//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	systemdUnitName = "codex-transcribe.service"
	serviceMarker   = "# Managed by `codex-transcribe service install`."
)

func xdgDir(env, fallback string) (string, error) {
	if dir := os.Getenv(env); dir != "" && filepath.IsAbs(dir) {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, fallback), nil
}

func systemdUnitPath() (string, error) {
	config, err := xdgDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(config, "systemd", "user", systemdUnitName), nil
}

func serviceLayoutForUser() (serviceLayout, error) {
	data, err := xdgDir("XDG_DATA_HOME", filepath.Join(".local", "share"))
	if err != nil {
		return serviceLayout{}, err
	}
	unit, err := systemdUnitPath()
	if err != nil {
		return serviceLayout{}, err
	}
	bin := filepath.Join(data, "codex-transcribe", "bin")
	exe := filepath.Join(bin, "codex-transcribe")
	return serviceLayout{BinDir: bin, Binary: exe, Runner: exe, Where: "systemd user unit " + unit}, nil
}

// systemdQuote quotes one ExecStart word; systemd expands % specifiers even
// inside quotes.
func systemdQuote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s)
	return `"` + s + `"`
}

func systemdUnit(l serviceLayout, listen string, compatMode bool) string {
	compatFlag := "-compat-mode=false"
	if compatMode {
		compatFlag = "-compat-mode=true"
	}
	execStart := systemdQuote(l.Runner) + ` -listen ` + systemdQuote(listen) + ` ` + compatFlag
	return serviceMarker + `
[Unit]
Description=Codex Transcribe (Whisper-compatible API on your ChatGPT account)
Documentation=https://github.com/DaDecky/codex-transcribe

[Service]
Type=simple
ExecStart=` + execStart + `
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`
}

func systemctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("systemctl --user %s: %s", strings.Join(args, " "), msg)
	}
	return nil
}

// platformServiceConflict refuses to touch a unit with the same name that this
// command did not create, such as the one from scripts/install-voxtype.py.
func platformServiceConflict(serviceLayout) error {
	unit, err := systemdUnitPath()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(unit)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(b, []byte(serviceMarker)) {
		return fmt.Errorf("%s already exists and was not created by `codex-transcribe service install` (it may come from scripts/install-voxtype.py); remove it first or keep using it", unit)
	}
	return nil
}

func platformServiceInstalled(serviceLayout) bool {
	unit, err := systemdUnitPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(unit)
	return err == nil
}

func platformServiceInstall(l serviceLayout, listen string, compatMode bool) error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemctl not found; service install needs systemd. Run codex-transcribe directly or use Docker instead")
	}
	unit, err := systemdUnitPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(unit), 0755); err != nil {
		return err
	}
	if err := writeFileAtomic(unit, []byte(systemdUnit(l, listen, compatMode))); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	if err := systemctl("enable", systemdUnitName); err != nil {
		return err
	}
	return systemctl("restart", systemdUnitName)
}

func platformServiceUninstall(serviceLayout) error {
	unit, err := systemdUnitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(unit); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	_ = systemctl("disable", "--now", systemdUnitName)
	if err := os.Remove(unit); err != nil {
		return err
	}
	return systemctl("daemon-reload")
}

func platformServiceStart(serviceLayout) error { return systemctl("start", systemdUnitName) }

func platformServiceStop(l serviceLayout) error {
	if !platformServiceInstalled(l) {
		return nil
	}
	if err := platformServiceConflict(l); err != nil {
		return err
	}
	return systemctl("stop", systemdUnitName)
}
