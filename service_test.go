package main

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fakePE(magic, subsystem uint16) []byte {
	b := make([]byte, 0x200)
	copy(b, "MZ")
	const pe = 0x80
	binary.LittleEndian.PutUint32(b[0x3c:], pe)
	copy(b[pe:], "PE\x00\x00")
	opt := pe + 4 + 20
	binary.LittleEndian.PutUint16(b[opt:], magic)
	binary.LittleEndian.PutUint16(b[opt+68:], subsystem)
	return b
}

func TestSetPESubsystemGUI(t *testing.T) {
	for _, magic := range []uint16{0x10b, 0x20b} {
		b := fakePE(magic, 3)
		if err := setPESubsystemGUI(b); err != nil {
			t.Fatal(err)
		}
		if got := binary.LittleEndian.Uint16(b[0x80+24+68:]); got != 2 {
			t.Fatalf("subsystem = %d, want 2", got)
		}
		before := append([]byte(nil), b...)
		if err := setPESubsystemGUI(b); err != nil || !bytes.Equal(b, before) {
			t.Fatal("patching an already-GUI binary must be a no-op")
		}
	}
	for name, b := range map[string][]byte{
		"not PE":        []byte("#!/bin/sh\n"),
		"bad signature": func() []byte { b := fakePE(0x20b, 3); copy(b[0x80:], "XX"); return b }(),
		"bad magic":     fakePE(0x999, 3),
		"other subsys":  fakePE(0x20b, 9),
	} {
		if setPESubsystemGUI(b) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestServiceInstallRejectsNonLoopback(t *testing.T) {
	isolateConfig(t)
	var out bytes.Buffer
	for _, listen := range []string{"0.0.0.0:8378", "192.168.1.5:8378", "localhost:8378", "nonsense"} {
		err := serviceCommand([]string{"install", "-listen", listen}, &out)
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("%s: got %v", listen, err)
		}
	}
}

func TestServiceUsage(t *testing.T) {
	isolateConfig(t)
	var out bytes.Buffer
	for _, args := range [][]string{nil, {"bogus"}, {"status", "extra"}, {"install", "positional"}} {
		if err := serviceCommand(args, &out); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Errorf("%v: got %v", args, err)
		}
	}
}

func TestHealthIdentifiesService(t *testing.T) {
	p := &proxy{standalone: true, managedKeys: true, maxUpload: 1 << 20}
	srv := httptest.NewServer(p.handler())
	defer srv.Close()
	v, err := healthVersion(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil || v != version {
		t.Fatalf("health: %q %v", v, err)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer other.Close()
	if _, err := healthVersion(strings.TrimPrefix(other.URL, "http://")); err == nil {
		t.Fatal("accepted a different program as codex-transcribe")
	}
}

func TestOpenLogFileTruncatesLargeLogs(t *testing.T) {
	path := t.TempDir() + "/logs/app.log"
	f, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Write(bytes.Repeat([]byte("x"), 6<<20))
	f.Close()
	f, err = openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := f.Stat()
	f.Close()
	if info.Size() != 0 {
		t.Fatalf("log not rotated: %d bytes", info.Size())
	}
}
