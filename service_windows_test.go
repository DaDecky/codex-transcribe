//go:build windows

package main

import (
	"strings"
	"testing"
)

func TestRunCommandLineQuotesPaths(t *testing.T) {
	l := serviceLayout{Runner: `C:\Users\A B\AppData\Local\Programs\codex-transcribe\` + runnerName, LogFile: `C:\Users\A B\log.txt`}
	got := runCommandLine(l, "127.0.0.1:8378", false)
	want := `"C:\Users\A B\AppData\Local\Programs\codex-transcribe\codex-transcribe-background.exe" -listen 127.0.0.1:8378 -compat-mode=false -log-file "C:\Users\A B\log.txt"`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if !strings.Contains(strings.ToLower(got), strings.ToLower(l.Runner)) {
		t.Fatal("installed check would not match")
	}
	gotCompat := runCommandLine(l, "127.0.0.1:8378", true)
	wantCompat := `"C:\Users\A B\AppData\Local\Programs\codex-transcribe\codex-transcribe-background.exe" -listen 127.0.0.1:8378 -compat-mode=true -log-file "C:\Users\A B\log.txt"`
	if gotCompat != wantCompat {
		t.Fatalf("got compat %s\nwant %s", gotCompat, wantCompat)
	}
}
