package main

import (
	"flag"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
)

// version is the release version, stamped at build time with
//
//	go build -ldflags "-X main.version=v1.2.3" ./cmd/p2p-share
//
// Unstamped builds report "dev" plus whatever the Go toolchain
// embedded: the module version for `go install pkg@version`, and
// the VCS revision/time for builds from a checkout.
var version = "dev"

// versionInfo is the -json shape of the version command. Commit,
// BuildTime and Modified appear only when the toolchain embedded
// VCS stamps; Version falls back to the module version, then "dev".
type versionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	BuildTime string `json:"build_time,omitempty"`
	Modified  bool   `json:"modified,omitempty"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

func collectVersionInfo() versionInfo {
	info := versionInfo{
		Version:   version,
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if info.Version == "dev" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			info.Version = bi.Main.Version
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				info.Commit = s.Value
			case "vcs.time":
				info.BuildTime = s.Value
			case "vcs.modified":
				info.Modified = s.Value == "true"
			}
		}
	}
	return info
}

// cmdVersion prints what this binary is: release version (or dev),
// source commit when known, and the toolchain/platform it was built
// with — the first thing a bug report should carry.
func cmdVersion(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print version details as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: p2p-share version [-json]")
	}
	info := collectVersionInfo()
	if *asJSON {
		return writeJSON(out, info)
	}
	fmt.Fprintf(out, "p2p-share %s\n", info.Version)
	if info.Commit != "" {
		commit := info.Commit
		if len(commit) > 12 {
			commit = commit[:12]
		}
		if info.Modified {
			commit += " (modified)"
		}
		fmt.Fprintf(out, "commit: %s\n", commit)
	}
	if info.BuildTime != "" {
		fmt.Fprintf(out, "built: %s\n", info.BuildTime)
	}
	fmt.Fprintf(out, "go: %s\n", info.GoVersion)
	fmt.Fprintf(out, "platform: %s/%s\n", info.OS, info.Arch)
	return nil
}
