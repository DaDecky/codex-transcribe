package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// `codex-transcribe service ...` runs the proxy as a per-user background
// service that starts at login: a systemd user unit on Linux, a LaunchAgent on
// macOS, and a Run-key entry on Windows. It is per-user on purpose: sign-in and
// the credential store (Secret Service, Keychain, DPAPI) belong to the user.

const serviceUsage = `usage: codex-transcribe service <command>

Commands:
  install [-listen 127.0.0.1:8378] [-compat-mode]  copy this binary, start it now and at every login
  status                                           show whether the service is installed and running
  start | stop                                     start or stop the installed service
  uninstall                                        stop and remove the service and its binary copy
                                                   (accounts, API keys and the dashboard password are kept)`

// serviceState is written next to the installed binary so status and start
// know how the service was configured.
type serviceState struct {
	Listen     string `json:"listen"`
	CompatMode bool   `json:"compat_mode,omitempty"`
	Version    string `json:"version"`
}

// serviceLayout describes where a platform keeps the service's files.
type serviceLayout struct {
	BinDir  string // directory owned by the installer
	Binary  string // installed console binary (codex-transcribe[.exe])
	Runner  string // binary the service manager starts (Windows: windowless copy)
	LogFile string // empty when the platform logs elsewhere (journald)
	Where   string // human description of the service definition
}

func (l serviceLayout) statePath() string { return filepath.Join(l.BinDir, "service.json") }

func readServiceState(l serviceLayout) (serviceState, error) {
	b, err := os.ReadFile(l.statePath())
	if err != nil {
		return serviceState{}, err
	}
	var s serviceState
	if json.Unmarshal(b, &s) != nil || s.Listen == "" {
		return serviceState{}, errors.New("invalid service state file")
	}
	return s, nil
}

func serviceCommand(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(serviceUsage)
	}
	layout, err := serviceLayoutForUser()
	if err != nil {
		return err
	}
	switch args[0] {
	case "install":
		flags := flag.NewFlagSet("service install", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		listen := flags.String("listen", "127.0.0.1:8378", "HTTP listen address (loopback only)")
		// Reinstalling upgrades the binary. Keep the saved choice unless explicitly overridden.
		previous, _ := readServiceState(layout)
		compatMode := flags.Bool("compat-mode", previous.CompatMode, "enable OpenAI compatibility mode on the installed service")
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
			return errors.New(serviceUsage)
		}
		return serviceInstall(layout, *listen, *compatMode, stdout)
	case "uninstall", "status", "start", "stop":
		if len(args) != 1 {
			return errors.New(serviceUsage)
		}
	default:
		return errors.New(serviceUsage)
	}
	switch args[0] {
	case "uninstall":
		return serviceUninstall(layout, stdout)
	case "start":
		state, err := readServiceState(layout)
		if err != nil {
			return errors.New("the service is not installed; run `codex-transcribe service install`")
		}
		if err := platformServiceStart(layout); err != nil {
			return err
		}
		if err := waitHealthy(state.Listen, 20*time.Second); err != nil {
			return fmt.Errorf("service started but is not answering on %s: %w%s", state.Listen, err, logHint(layout))
		}
		fmt.Fprintf(stdout, "Running at http://%s/accounts\n", state.Listen)
		return nil
	case "stop":
		if err := platformServiceStop(layout); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Stopped. It starts again at your next login; run `codex-transcribe service uninstall` to remove it.")
		return nil
	}
	return serviceStatus(layout, stdout)
}

func serviceInstall(layout serviceLayout, listen string, compatMode bool, stdout io.Writer) error {
	host, _, err := net.SplitHostPort(listen)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return errors.New("service install only supports loopback addresses such as 127.0.0.1:8378; use Docker for network deployments")
	}
	if err := platformServiceConflict(layout); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return fmt.Errorf("cannot locate this executable: %w", err)
	}
	if err := os.MkdirAll(layout.BinDir, 0700); err != nil {
		return err
	}
	// Replacing a running binary fails on Windows and races elsewhere.
	_ = platformServiceStop(layout)
	if err := waitPortFree(listen, 10*time.Second); err != nil {
		return fmt.Errorf("%s is already in use by another program; stop it or choose another address with -listen", listen)
	}
	if err := installBinary(exe, layout.Binary, false); err != nil {
		return fmt.Errorf("cannot copy the binary to %s: %w", layout.Binary, err)
	}
	if layout.Runner != layout.Binary {
		if err := installBinary(exe, layout.Runner, true); err != nil {
			return fmt.Errorf("cannot write the background binary: %w", err)
		}
	}
	if layout.LogFile != "" {
		if err := os.MkdirAll(filepath.Dir(layout.LogFile), 0700); err != nil {
			return err
		}
	}
	state, _ := json.MarshalIndent(serviceState{Listen: listen, CompatMode: compatMode, Version: version}, "", "  ")
	if err := writeFileAtomic(layout.statePath(), append(state, '\n')); err != nil {
		return err
	}
	if err := platformServiceInstall(layout, listen, compatMode); err != nil {
		return err
	}
	if err := waitHealthy(listen, 20*time.Second); err != nil {
		return fmt.Errorf("installed, but the service is not answering on %s: %w%s", listen, err, logHint(layout))
	}
	fmt.Fprintf(stdout, "Installed %s\nService: %s\nRunning at http://%s/accounts — it starts automatically when you log in.\n", layout.Binary, layout.Where, listen)
	return nil
}

func serviceUninstall(layout serviceLayout, stdout io.Writer) error {
	if err := platformServiceConflict(layout); err != nil {
		return err
	}
	if err := platformServiceUninstall(layout); err != nil {
		return err
	}
	for _, path := range []string{layout.Runner, layout.Binary, layout.statePath()} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot remove %s: %w", path, err)
		}
	}
	_ = os.Remove(layout.BinDir) // only succeeds when empty
	fmt.Fprintln(stdout, "Service removed. Your accounts, API keys and dashboard password were kept.")
	return nil
}

func serviceStatus(layout serviceLayout, stdout io.Writer) error {
	if err := platformServiceConflict(layout); err != nil {
		fmt.Fprintf(stdout, "Not installed by this command. Another service with the same name exists:\n%v\n", err)
		return nil
	}
	state, err := readServiceState(layout)
	installed := platformServiceInstalled(layout)
	if err != nil && !installed {
		fmt.Fprintln(stdout, "Not installed. Run `codex-transcribe service install`.")
		return nil
	}
	fmt.Fprintf(stdout, "Installed: %s (%s)\n", layout.Binary, layout.Where)
	if err != nil {
		return errors.New("service definition exists but its state file is missing; run `codex-transcribe service install` again")
	}
	fmt.Fprintf(stdout, "Compatibility mode: %t\n", state.CompatMode)
	if !installed {
		fmt.Fprintln(stdout, "Service definition missing; run `codex-transcribe service install` again.")
	}
	if v, err := healthVersion(state.Listen); err == nil {
		fmt.Fprintf(stdout, "Running: yes, version %s at http://%s/accounts\n", v, state.Listen)
	} else {
		fmt.Fprintf(stdout, "Running: no (nothing answering on %s)%s\n", state.Listen, logHint(layout))
	}
	return nil
}

func logHint(l serviceLayout) string {
	if l.LogFile != "" {
		return "\nLog: " + l.LogFile
	}
	return "\nLog: journalctl --user -u codex-transcribe.service"
}

// installBinary copies src to dst via a temporary file. With windowless set,
// the copy's PE subsystem is switched to GUI so Windows opens no console.
func installBinary(src, dst string, windowless bool) error {
	if !windowless {
		if same, _ := sameFile(src, dst); same {
			return nil
		}
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if windowless {
		if err := setPESubsystemGUI(data); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".install-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(0755)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// Windows may hold the old file briefly after the service process exits.
	for attempt := 0; ; attempt++ {
		err = os.Rename(f.Name(), dst)
		if err == nil || attempt == 20 {
			return err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func sameFile(a, b string) (bool, error) {
	ia, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ia, ib), nil
}

// setPESubsystemGUI changes a Windows executable's optional-header Subsystem
// from console (3) to GUI (2). Go binaries are otherwise identical either way.
func setPESubsystemGUI(b []byte) error {
	const (
		subsystemOffset = 68 // within the optional header, PE32 and PE32+
		consoleCUI      = 3
		windowsGUI      = 2
	)
	if len(b) < 0x40 || string(b[:2]) != "MZ" {
		return errors.New("not a Windows executable")
	}
	pe := int(binary.LittleEndian.Uint32(b[0x3c:]))
	opt := pe + 4 + 20
	if pe <= 0 || opt+subsystemOffset+2 > len(b) || string(b[pe:pe+4]) != "PE\x00\x00" {
		return errors.New("malformed PE header")
	}
	if magic := binary.LittleEndian.Uint16(b[opt:]); magic != 0x10b && magic != 0x20b {
		return errors.New("unknown PE optional header")
	}
	switch binary.LittleEndian.Uint16(b[opt+subsystemOffset:]) {
	case windowsGUI:
		return nil
	case consoleCUI:
		binary.LittleEndian.PutUint16(b[opt+subsystemOffset:], windowsGUI)
		return nil
	default:
		return errors.New("unexpected PE subsystem")
	}
}

var healthClient = &http.Client{Timeout: 2 * time.Second}

// healthVersion returns the version reported by a codex-transcribe server on
// listen, or an error if nothing (or something else) answers there.
func healthVersion(listen string) (string, error) {
	resp, err := healthClient.Get("http://" + listen + "/healthz")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var body struct {
		Status  string `json:"status"`
		Service string `json:"service"`
		Version string `json:"version"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body) != nil || body.Status != "ok" {
		return "", errors.New("unexpected health response")
	}
	if body.Service != "codex-transcribe" {
		return "", errors.New("another program is answering on this address")
	}
	return body.Version, nil
}

func waitHealthy(listen string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		_, err := healthVersion(listen)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func waitPortFree(listen string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		l, err := net.Listen("tcp", listen)
		if err == nil {
			return l.Close()
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// quoteArgs renders arguments for messages and service definitions that use
// shell-like quoting.
func quoteArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\"'\\") {
			a = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}
