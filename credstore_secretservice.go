//go:build !darwin && !windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Linux and other Unix desktops use the Secret Service through secret-tool,
// which delegates persistence and at-rest protection to the desktop keyring.
//
// secret-tool truncates secrets read from stdin at 8192 bytes (it warns
// "password is too long" but still exits 0). Records that fit are stored as a
// single item exactly as before. Larger records are base64-encoded and split
// across "<account>.chunk.<generation>.<n>" items; the main item then holds a
// manifest with the generation, chunk count and SHA-256 of the record. New
// chunks never overwrite the chunks the current manifest points to, the
// manifest is written last, and every write is read back, so an interrupted or
// truncated write never corrupts the previous record.

const (
	secretToolLimit = 8192
	chunkSize       = 6000
	chunkManifest   = "codex-dictate-chunks:v1:"
)

func credentialStoreName() string { return "desktop keyring (Secret Service)" }

func secretTool(action, session string, input []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := []string{action}
	if action == "store" {
		args = append(args, "--label=Codex Dictate ChatGPT (experimental)")
	}
	args = append(args, "application", "codex-dictate", "session", session)
	cmd := exec.CommandContext(ctx, "secret-tool", args...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		// Exit 1 without output means no matching item for lookup and clear.
		if (action == "lookup" || action == "clear") && errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(out) == 0 && len(exitErr.Stderr) == 0 {
			return nil, errNoSession
		}
		return nil, errors.New("credential store unavailable or session missing; unlock your desktop keyring and sign in again from /accounts")
	}
	return out, nil
}

func clearItem(session string) error {
	if _, err := secretTool("clear", session, nil); err != nil && !errors.Is(err, errNoSession) {
		return err
	}
	return nil
}

func chunkSession(gen string, i int) string {
	return credentialAccount + ".chunk." + gen + "." + strconv.Itoa(i)
}

type manifest struct {
	gen    string
	count  int
	digest string
}

func parseManifest(b []byte) (manifest, bool, error) {
	if !bytes.HasPrefix(b, []byte(chunkManifest)) {
		return manifest{}, false, nil
	}
	parts := strings.Split(strings.TrimPrefix(string(b), chunkManifest), ":")
	if len(parts) != 3 {
		return manifest{}, true, errors.New("invalid Dictate credential record")
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil || n < 1 || n > 1000 || parts[0] == "" {
		return manifest{}, true, errors.New("invalid Dictate credential record")
	}
	return manifest{gen: parts[0], count: n, digest: parts[2]}, true, nil
}

// currentManifest returns the chunk manifest in the main item, if any.
func currentManifest() (manifest, bool) {
	main, err := secretTool("lookup", credentialAccount, nil)
	if err != nil {
		return manifest{}, false
	}
	m, ok, err := parseManifest(main)
	return m, ok && err == nil
}

// storeVerified writes one item and reads it back.
func storeVerified(session string, value []byte) error {
	if len(value) >= secretToolLimit {
		return errors.New("keyring item too large")
	}
	if _, err := secretTool("store", session, value); err != nil {
		return err
	}
	got, err := secretTool("lookup", session, nil)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, value) {
		return errors.New("credential store did not save the full record; it may have been truncated")
	}
	return nil
}

// clearChunks removes a generation's chunk items.
func clearChunks(gen string) error {
	for i := 0; ; i++ {
		if _, err := secretTool("lookup", chunkSession(gen, i), nil); errors.Is(err, errNoSession) {
			return nil
		} else if err != nil {
			return err
		}
		if err := clearItem(chunkSession(gen, i)); err != nil {
			return err
		}
	}
}

func nativeCredentials(action string, input []byte) ([]byte, error) {
	switch action {
	case "lookup":
		main, err := secretTool("lookup", credentialAccount, nil)
		if err != nil {
			return nil, err
		}
		m, chunked, err := parseManifest(main)
		if err != nil || !chunked {
			return main, err
		}
		var encoded []byte
		for i := 0; i < m.count; i++ {
			part, err := secretTool("lookup", chunkSession(m.gen, i), nil)
			if err != nil {
				return nil, errors.New("credential record is incomplete; sign in again from /accounts")
			}
			encoded = append(encoded, part...)
		}
		record, err := base64.StdEncoding.DecodeString(string(encoded))
		sum := sha256.Sum256(record)
		if err != nil || hex.EncodeToString(sum[:]) != m.digest {
			return nil, errors.New("credential record is corrupted; sign in again from /accounts")
		}
		return record, nil
	case "clear":
		old, hadChunks := currentManifest()
		if err := clearItem(credentialAccount); err != nil {
			return nil, err
		}
		if hadChunks {
			return nil, clearChunks(old.gen)
		}
		return nil, nil
	case "store":
		old, hadChunks := currentManifest()
		sum := sha256.Sum256(input)
		digest := hex.EncodeToString(sum[:])
		value, gen := input, ""
		if len(input) >= secretToolLimit || bytes.HasPrefix(input, []byte(chunkManifest)) {
			gen = digest[:16]
			if hadChunks && old.gen == gen {
				gen = digest[16:32] // never overwrite the chunks in use
			}
			encoded := []byte(base64.StdEncoding.EncodeToString(input))
			n := 0
			for start := 0; start < len(encoded); start += chunkSize {
				end := min(start+chunkSize, len(encoded))
				if err := storeVerified(chunkSession(gen, n), encoded[start:end]); err != nil {
					_ = clearChunks(gen)
					return nil, err
				}
				n++
			}
			value = []byte(fmt.Sprintf("%s%s:%d:%s", chunkManifest, gen, n, digest))
		}
		if err := storeVerified(credentialAccount, value); err != nil {
			if gen != "" {
				_ = clearChunks(gen)
			}
			return nil, err
		}
		if hadChunks && old.gen != gen {
			_ = clearChunks(old.gen)
		}
		return nil, nil
	default:
		return nil, errors.New("unsupported credential operation")
	}
}

func nativeProbe() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "secret-tool", "store", "--label=Codex Dictate keyring check", "application", "codex-dictate", "session", "probe")
	cmd.Stdin = strings.NewReader("keyring-check")
	if err := cmd.Run(); err != nil {
		return errors.New("desktop keyring unavailable; install secret-tool (libsecret) and unlock your keyring, or set CODEX_DICTATE_CREDENTIAL_STORE=file")
	}
	if err := clearItem("probe"); err != nil {
		return errors.New("could not remove keyring probe")
	}
	return nil
}
