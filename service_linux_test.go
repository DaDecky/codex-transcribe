//go:build linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystemdUnitQuoting(t *testing.T) {
	l := serviceLayout{Runner: `/home/a b/100%/"x"/codex-transcribe`}
	unit := systemdUnit(l, "127.0.0.1:8378", false)
	if !strings.HasPrefix(unit, serviceMarker) {
		t.Fatal("unit lacks ownership marker")
	}
	wantPrefix := `ExecStart="/home/a b/100%%/\"x\"/codex-transcribe" -listen "127.0.0.1:8378"`
	if !strings.Contains(unit, wantPrefix+" -compat-mode=false") {
		t.Fatalf("ExecStart not quoted or missing -compat-mode=false:\n%s", unit)
	}
	unitCompat := systemdUnit(l, "127.0.0.1:8378", true)
	if !strings.Contains(unitCompat, wantPrefix+" -compat-mode=true") {
		t.Fatalf("compat flag missing from unit:\n%s", unitCompat)
	}
}

func TestServiceRefusesForeignUnit(t *testing.T) {
	dir := isolateConfig(t)
	unit := filepath.Join(dir, "systemd", "user", systemdUnitName)
	if err := os.MkdirAll(filepath.Dir(unit), 0755); err != nil {
		t.Fatal(err)
	}
	foreign := []byte("[Service]\nExecStart=/somewhere/else\n")
	if err := os.WriteFile(unit, foreign, 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, args := range [][]string{{"install"}, {"uninstall"}, {"stop"}} {
		err := serviceCommand(args, &out)
		if err == nil || !strings.Contains(err.Error(), "not created by") {
			t.Fatalf("%v: got %v", args, err)
		}
	}
	out.Reset()
	if err := serviceCommand([]string{"status"}, &out); err != nil || !strings.Contains(out.String(), "Not installed by this command") {
		t.Fatalf("status misreported a foreign unit: %v %q", err, out.String())
	}
	if b, _ := os.ReadFile(unit); !bytes.Equal(b, foreign) {
		t.Fatal("foreign unit was modified")
	}
}
