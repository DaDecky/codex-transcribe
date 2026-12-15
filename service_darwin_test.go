//go:build darwin

package main

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestLaunchAgentPlistIsValidXML(t *testing.T) {
	l := serviceLayout{Runner: "/Users/a & b/<bin>/codex-transcribe", LogFile: "/Users/a & b/Library/Logs/codex-transcribe.log"}
	plist := launchAgentPlist(l, "127.0.0.1:8378", false)
	if !strings.Contains(plist, serviceMarker) || !strings.Contains(plist, "/Users/a &amp; b/&lt;bin&gt;/codex-transcribe") {
		t.Fatalf("plist not escaped:\n%s", plist)
	}
	if !strings.Contains(plist, "<string>-compat-mode=false</string>") {
		t.Fatalf("missing -compat-mode=false in default plist:\n%s", plist)
	}
	plistCompat := launchAgentPlist(l, "127.0.0.1:8378", true)
	if !strings.Contains(plistCompat, "<string>-compat-mode=true</string>") {
		t.Fatalf("compat flag missing in compat plist:\n%s", plistCompat)
	}
	for _, candidate := range []string{plist, plistCompat} {
		dec := xml.NewDecoder(strings.NewReader(candidate))
		dec.Strict = false
		for {
			if _, err := dec.Token(); err != nil {
				if err.Error() == "EOF" {
					break
				}
				t.Fatalf("invalid XML: %v", err)
			}
		}
	}
}
