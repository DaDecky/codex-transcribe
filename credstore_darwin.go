//go:build darwin

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// macOS stores the credential record as a generic password in the user's login
// Keychain through /usr/bin/security. Secrets never appear in argv: writes go
// through `security -i` on stdin as hex (-X), and reads come back on stdout.
// The stored value is base64 so `find-generic-password -w` always prints it
// verbatim (it switches to hex output for non-ASCII data).

const (
	keychainService = "codex-dictate"
	keychainLabel   = "Codex Transcribe ChatGPT sessions"
	securityTool    = "/usr/bin/security"
	errItemNotFound = 44 // errSecItemNotFound as security(1)'s exit status
)

func credentialStoreName() string { return "macOS Keychain" }

func securityRun(stdin []byte, args ...string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, securityTool, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, exitErr.ExitCode(), err
	}
	return out, 0, err
}

func keychainRead(account string) ([]byte, int, error) {
	out, code, err := securityRun(nil, "find-generic-password", "-a", account, "-s", keychainService, "-w")
	if err != nil {
		return nil, code, err
	}
	plain, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(out)))
	if err != nil {
		return nil, 0, errors.New("unexpected Keychain item format")
	}
	return plain, 0, nil
}

func keychainStore(account string, secret []byte) error {
	// -U updates an existing item in place. The interactive parser reads one
	// command per line; hex keeps the value free of quoting issues.
	encoded := []byte(base64.StdEncoding.EncodeToString(secret))
	line := fmt.Sprintf("add-generic-password -U -a %s -s %s -l %q -X %s\n", account, keychainService, keychainLabel, hex.EncodeToString(encoded))
	_, _, err := securityRun([]byte(line), "-i")
	if err == nil {
		// `security -i` can exit 0 after a failed command, so verify the write.
		var got []byte
		got, _, err = keychainRead(account)
		if err == nil && !bytes.Equal(got, secret) {
			err = errors.New("mismatch")
		}
	}
	if err != nil {
		return errors.New("cannot save credentials in the macOS Keychain; unlock your login keychain and try again")
	}
	return nil
}

func keychainDelete(account string) error {
	_, code, err := securityRun(nil, "delete-generic-password", "-a", account, "-s", keychainService)
	if err != nil && code != errItemNotFound {
		return errors.New("cannot remove credentials from the macOS Keychain")
	}
	return nil
}

func nativeCredentials(action string, input []byte) ([]byte, error) {
	switch action {
	case "lookup":
		plain, code, err := keychainRead(credentialAccount)
		if code == errItemNotFound {
			return nil, errNoSession
		}
		if err != nil {
			return nil, errors.New("cannot read credentials from the macOS Keychain; unlock your login keychain and try again")
		}
		return plain, nil
	case "clear":
		return nil, keychainDelete(credentialAccount)
	case "store":
		return nil, keychainStore(credentialAccount, input)
	default:
		return nil, errors.New("unsupported credential operation")
	}
}

func nativeProbe() error {
	// keychainStore already verifies the round trip.
	if err := keychainStore("probe", []byte("keyring-check")); err != nil {
		_ = keychainDelete("probe")
		return errors.New("macOS Keychain unavailable; unlock your login keychain before signing in")
	}
	return keychainDelete("probe")
}
