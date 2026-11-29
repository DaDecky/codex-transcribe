//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Windows stores the credential record in a file encrypted with DPAPI for the
// current user. Credential Manager is not used because its 2.5 KB blob limit is
// too small for several accounts' tokens. Only the same Windows user on the
// same machine can decrypt the file.

var (
	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
)

const cryptprotectUIForbidden = 0x1

// Scopes the ciphertext to this application; not a secret.
var dpapiEntropy = []byte("codex-dictate credential store v1")

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func newBlob(b []byte) *dataBlob {
	if len(b) == 0 {
		return &dataBlob{}
	}
	return &dataBlob{cbData: uint32(len(b)), pbData: &b[0]}
}

func (b *dataBlob) bytes() []byte {
	if b.pbData == nil || b.cbData == 0 {
		return nil
	}
	out := make([]byte, b.cbData)
	copy(out, unsafe.Slice(b.pbData, b.cbData))
	return out
}

func dpapi(proc *syscall.LazyProc, in []byte) ([]byte, error) {
	var out dataBlob
	r, _, err := proc.Call(
		uintptr(unsafe.Pointer(newBlob(in))),
		0,
		uintptr(unsafe.Pointer(newBlob(dpapiEntropy))),
		0,
		0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, err
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	return out.bytes(), nil
}

func credentialStoreName() string { return "Windows user profile (DPAPI-encrypted)" }

func dpapiPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "codex-dictate")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "credentials.dpapi"), nil
}

func nativeCredentials(action string, input []byte) ([]byte, error) {
	path, err := dpapiPath()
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
		plain, err := dpapi(procCryptUnprotectData, sealed)
		if err != nil {
			return nil, errors.New("cannot decrypt credentials; they belong to another Windows user or machine. Sign in again from /accounts")
		}
		return plain, nil
	case "clear":
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("cannot remove credential file")
		}
		return nil, nil
	case "store":
		sealed, err := dpapi(procCryptProtectData, input)
		if err != nil {
			return nil, errors.New("cannot encrypt credentials with DPAPI")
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
	path, err := dpapiPath()
	if err != nil {
		return errors.New("credential directory unavailable")
	}
	sealed, err := dpapi(procCryptProtectData, []byte("keyring-check"))
	if err != nil {
		return errors.New("Windows DPAPI is unavailable for this user")
	}
	plain, err := dpapi(procCryptUnprotectData, sealed)
	if err != nil || string(plain) != "keyring-check" {
		return errors.New("Windows DPAPI round trip failed")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".credential-probe-*")
	if err != nil {
		return errors.New("credential directory is not writable")
	}
	name := f.Name()
	return errors.Join(f.Close(), os.Remove(name))
}

func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".credentials-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
