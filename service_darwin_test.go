//go:build darwin

package main

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestLaunchAgentPlistIsValidXML(t *testing.T) {
	l := serviceLayout{Runner: "/Users/a & b/<bin>/codex-transcribe", LogFile: "/Users/a & b/Library/Logs/codex-transcribe.log"}
	plist := launchAgentPlist(l, "127.0.0.1:8378")
	if !strings.Contains(plist, serviceMarker) || !strings.Contains(plist, "/Users/a &amp; b/&lt;bin&gt;/codex-transcribe") {
		t.Fatalf("plist not escaped:\n%s", plist)
	}
	dec := xml.NewDecoder(strings.NewReader(plist))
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
