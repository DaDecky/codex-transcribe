//go:build darwin

package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// macOS keeps a random 256-bit key in the user's login Keychain and the
// credential record in a file encrypted with that key (AES-256-GCM). The
// record can grow with every account, while `security -i` limits the length
// of a single command line, so only the small key goes through the Keychain.
// Secrets never appear in argv: the key is written through `security -i` on
// stdin (hex, -X) and read back on stdout.

const (
	keychainService = "codex-dictate"
	keychainLabel   = "Codex Transcribe credential key"
	securityTool    = "/usr/bin/security"
	errItemNotFound = 44 // errSecItemNotFound as security(1)'s exit status
)

var recordAAD = []byte("codex-dictate credential record v1")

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
	value, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(out)))
	if err != nil {
		return nil, 0, errors.New("unexpected Keychain item format")
	}
	return value, 0, nil
}

// keychainStore writes a small value (base64, so -w always prints it verbatim)
// and verifies it, because `security -i` can exit 0 after a failed command.
func keychainStore(account string, value []byte) error {
	encoded := base64.StdEncoding.EncodeToString(value)
	line := fmt.Sprintf("add-generic-password -U -a %s -s %s -l %q -X %s\n", account, keychainService, keychainLabel, hex.EncodeToString([]byte(encoded)))
	_, _, err := securityRun([]byte(line), "-i")
	if err == nil {
		var got []byte
		got, _, err = keychainRead(account)
		if err == nil && !bytes.Equal(got, value) {
			err = errors.New("mismatch")
		}
	}
	if err != nil {
		return errors.New("cannot save to the macOS Keychain; unlock your login keychain and try again")
	}
	return nil
}

func keychainDelete(account string) error {
	_, code, err := securityRun(nil, "delete-generic-password", "-a", account, "-s", keychainService)
	if err != nil && code != errItemNotFound {
		return errors.New("cannot remove the key from the macOS Keychain")
	}
	return nil
}

func encryptedRecordPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "codex-dictate")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	name := "credentials.enc"
	if credentialAccount != "chatgpt" {
		name = "credentials-" + credentialAccount + ".enc"
	}
	return filepath.Join(dir, name), nil
}

func recordKey(create bool) ([]byte, error) {
	key, code, err := keychainRead(credentialAccount)
	if err == nil && len(key) == 32 {
		return key, nil
	}
	if err != nil && code != errItemNotFound {
		return nil, errors.New("cannot read the credential key from the macOS Keychain; unlock your login keychain and try again")
	}
	if !create {
		return nil, errNoSession
	}
	key = make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, keychainStore(credentialAccount, key)
}

func recordCipher(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealRecord(key, plain []byte) ([]byte, error) {
	gcm, err := recordCipher(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, recordAAD), nil
}

func openRecord(key, sealed []byte) ([]byte, error) {
	gcm, err := recordCipher(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("short record")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], recordAAD)
}

func nativeCredentials(action string, input []byte) ([]byte, error) {
	path, err := encryptedRecordPath()
	if err != nil {
		return nil, errors.New("credential directory unavailable")
	}
	switch action {
	case "lookup":
		sealed, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, errNoSession
		}
		if err != nil {
			return nil, errors.New("cannot read credential file")
		}
		key, err := recordKey(false)
		if errors.Is(err, errNoSession) {
			return nil, errors.New("the credential key is missing from the macOS Keychain; sign in again from /accounts")
		}
		if err != nil {
			return nil, err
		}
		plain, err := openRecord(key, sealed)
		if err != nil {
			return nil, errors.New("cannot decrypt credentials; sign in again from /accounts")
		}
		return plain, nil
	case "clear":
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("cannot remove credential file")
		}
		return nil, keychainDelete(credentialAccount)
	case "store":
		key, err := recordKey(true)
		if err != nil {
			return nil, err
		}
		sealed, err := sealRecord(key, input)
		if err != nil {
			return nil, errors.New("cannot encrypt credentials")
		}
		if err := writeFileAtomic(path, sealed); err != nil {
			return nil, errors.New("cannot save credential file")
		}
		return nil, nil
	default:
		return nil, errors.New("unsupported credential operation")
	}
}

func nativeProbe() error {
	// keychainStore verifies the round trip.
	if err := keychainStore("probe", []byte("keyring-check")); err != nil {
		_ = keychainDelete("probe")
		return errors.New("macOS Keychain unavailable; unlock your login keychain before signing in")
	}
	return keychainDelete("probe")
}
