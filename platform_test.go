package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// isolateConfig points os.UserConfigDir and os.UserHomeDir at a temporary
// directory on every OS (XDG on Linux, HOME on macOS, AppData on Windows).
func isolateConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("APPDATA", dir)
	if got, err := os.UserConfigDir(); err != nil || !strings.HasPrefix(got, dir) {
		t.Fatalf("config dir not isolated: %q %v", got, err)
	}
	return dir
}

func TestFileLockExcludesOtherHandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.lock")
	open := func() *os.File {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	first, second := open(), open()
	if ok, err := tryLockFile(first); !ok || err != nil {
		t.Fatalf("first lock failed: %v %v", ok, err)
	}
	if ok, err := tryLockFile(second); ok || err != nil {
		t.Fatalf("second handle should see contention, got locked=%v err=%v", ok, err)
	}
	unlockFile(first)
	if ok, err := tryLockFile(second); !ok || err != nil {
		t.Fatalf("lock not released: %v %v", ok, err)
	}
	unlockFile(second)
}

func TestSessionLockIsReentrantAfterUnlock(t *testing.T) {
	isolateConfig(t)
	for i := 0; i < 3; i++ {
		unlock, err := sessionLock()
		if err != nil {
			t.Fatal(err)
		}
		unlock()
	}
}

// Exercises the real OS credential store (macOS Keychain, Windows DPAPI, Linux
// Secret Service). Opt-in because it writes to the user's keychain; CI sets it.
func TestNativeCredentialStoreRoundTrip(t *testing.T) {
	if os.Getenv("CODEX_TRANSCRIBE_NATIVE_STORE_TEST") != "1" {
		t.Skip("set CODEX_TRANSCRIBE_NATIVE_STORE_TEST=1 to exercise the OS credential store")
	}
	realHome := os.Getenv("HOME")
	isolateConfig(t)
	if runtime.GOOS == "darwin" {
		// The login Keychain is located through HOME; the test still uses its
		// own throwaway account name below.
		t.Setenv("HOME", realHome)
	}
	t.Setenv("CODEX_DICTATE_CREDENTIAL_STORE", "")
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	previous := credentialAccount
	credentialAccount = "test-" + hex.EncodeToString(suffix)
	t.Cleanup(func() {
		_, _ = keyring("clear", nil)
		credentialAccount = previous
	})
	t.Logf("store: %s", credentialStoreName())
	if _, err := keyringProbe(); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring("lookup", nil); !errors.Is(err, errNoSession) {
		t.Fatalf("empty store lookup: %v", err)
	}
	// Large, non-ASCII payload: several accounts' worth of tokens plus a
	// renamed label must survive byte for byte.
	record := []byte(`{"active":"a","accounts":[{"id":"a","label":"Équipe 日本 🎙","session":{"access_token":"` + strings.Repeat("x", 12000) + `"}}]}`)
	if _, err := keyring("store", record); err != nil {
		t.Fatal(err)
	}
	got, err := keyring("lookup", nil)
	if err != nil || string(got) != string(record) {
		t.Fatalf("round trip mismatch: err=%v len=%d want=%d", err, len(got), len(record))
	}
	// Replace a large record with another large record, then shrink it.
	record2 := []byte(strings.Replace(string(record), "x", "z", -1))
	if _, err := keyring("store", record2); err != nil {
		t.Fatal(err)
	}
	if got, err := keyring("lookup", nil); err != nil || string(got) != string(record2) {
		t.Fatalf("large replacement failed: %v", err)
	}
	if _, err := keyring("store", []byte(`{"active":"","accounts":[]}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ := keyring("lookup", nil); string(got) != `{"active":"","accounts":[]}` {
		t.Fatal("update in place failed")
	}
	if _, err := keyring("clear", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring("lookup", nil); !errors.Is(err, errNoSession) {
		t.Fatalf("clear did not remove record: %v", err)
	}
	if _, err := keyring("clear", nil); err != nil {
		t.Fatalf("clearing an empty store must succeed: %v", err)
	}
}
