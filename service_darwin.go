//go:build darwin

package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	launchAgentLabel = "io.github.dadecky.codex-transcribe"
	serviceMarker    = "<!-- Managed by `codex-transcribe service install`. -->"
)

func launchAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"), nil
}

func serviceLayoutForUser() (serviceLayout, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return serviceLayout{}, err
	}
	plist, err := launchAgentPath()
	if err != nil {
		return serviceLayout{}, err
	}
	bin := filepath.Join(home, "Library", "Application Support", "codex-transcribe", "bin")
	exe := filepath.Join(bin, "codex-transcribe")
	return serviceLayout{
		BinDir:  bin,
		Binary:  exe,
		Runner:  exe,
		LogFile: filepath.Join(home, "Library", "Logs", "codex-transcribe.log"),
		Where:   "LaunchAgent " + plist,
	}, nil
}

func xmlText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func launchAgentPlist(l serviceLayout, listen string, compatMode bool) string {
	compatArg := "\n\t\t<string>-compat-mode=false</string>"
	if compatMode {
		compatArg = "\n\t\t<string>-compat-mode=true</string>"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
` + serviceMarker + `
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchAgentLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + xmlText(l.Runner) + `</string>
		<string>-listen</string>
		<string>` + xmlText(listen) + `</string>` + compatArg + `
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>StandardOutPath</key>
	<string>` + xmlText(l.LogFile) + `</string>
	<key>StandardErrorPath</key>
	<string>` + xmlText(l.LogFile) + `</string>
</dict>
</plist>
`
}

func launchctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "launchctl", args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("launchctl %s: %s", strings.Join(args, " "), msg)
	}
	return nil
}

func launchDomain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func launchAgentLoaded() bool {
	return launchctl("print", launchDomain()+"/"+launchAgentLabel) == nil
}

func platformServiceConflict(serviceLayout) error {
	plist, err := launchAgentPath()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(plist)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !bytes.Contains(b, []byte(serviceMarker)) {
		return fmt.Errorf("%s already exists and was not created by `codex-transcribe service install`; remove it first", plist)
	}
	return nil
}

func platformServiceInstalled(serviceLayout) bool {
	plist, err := launchAgentPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(plist)
	return err == nil
}

func platformServiceInstall(l serviceLayout, listen string, compatMode bool) error {
	plist, err := launchAgentPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plist), 0755); err != nil {
		return err
	}
	if err := writeFileAtomic(plist, []byte(launchAgentPlist(l, listen, compatMode))); err != nil {
		return err
	}
	if launchAgentLoaded() {
		_ = launchctl("bootout", launchDomain()+"/"+launchAgentLabel)
	}
	return launchctl("bootstrap", launchDomain(), plist)
}

func platformServiceUninstall(l serviceLayout) error {
	plist, err := launchAgentPath()
	if err != nil {
		return err
	}
	if launchAgentLoaded() {
		_ = launchctl("bootout", launchDomain()+"/"+launchAgentLabel)
	}
	if err := os.Remove(plist); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func platformServiceStart(serviceLayout) error {
	if launchAgentLoaded() {
		return launchctl("kickstart", "-k", launchDomain()+"/"+launchAgentLabel)
	}
	plist, err := launchAgentPath()
	if err != nil {
		return err
	}
	return launchctl("bootstrap", launchDomain(), plist)
}

func platformServiceStop(l serviceLayout) error {
	if !platformServiceInstalled(l) {
		return nil
	}
	if err := platformServiceConflict(l); err != nil {
		return err
	}
	if !launchAgentLoaded() {
		return nil
	}
	return launchctl("bootout", launchDomain()+"/"+launchAgentLabel)
}
