package main

import (
	"bytes"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func TestVersionHuman(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"-version"}, {"--version"}} {
		var out bytes.Buffer
		if err := run(args, &out); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
		s := out.String()
		if !strings.HasPrefix(s, "p2p-share ") {
			t.Errorf("run(%v) = %q, want p2p-share banner", args, s)
		}
		if !strings.Contains(s, "go: "+runtime.Version()) {
			t.Errorf("run(%v) missing go version:\n%s", args, s)
		}
		if !strings.Contains(s, "platform: "+runtime.GOOS+"/"+runtime.GOARCH) {
			t.Errorf("run(%v) missing platform:\n%s", args, s)
		}
	}
}

func TestVersionJSON(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"version", "-json"}, &out); err != nil {
		t.Fatal(err)
	}
	// Exactly one JSON document, per the -json contract.
	dec := json.NewDecoder(&out)
	var info versionInfo
	if err := dec.Decode(&info); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if dec.More() {
		t.Fatal("more than one JSON document on stdout")
	}
	if info.Version == "" {
		t.Error("empty version")
	}
	if info.GoVersion != runtime.Version() || info.OS != runtime.GOOS || info.Arch != runtime.GOARCH {
		t.Errorf("info = %+v, want go %s on %s/%s",
			info, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	}
}

func TestVersionRejectsArgs(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"version", "extra"}, &out); err == nil {
		t.Fatal("version with a positional arg should fail")
	}
}
