// Package buildinfo reports what binary is running. The three variables are
// set at link time by the Taskfile and the release workflow:
//
//	-X github.com/SandwichLabs/domainforge/internal/buildinfo.version=v0.1.0
package buildinfo

import (
	"runtime"
	"runtime/debug"
)

// Set by -ldflags -X. Never assign these at runtime.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// Info describes the running binary.
type Info struct {
	Version   string `json:"version" jsonschema:"release version, or dev"`
	Commit    string `json:"commit" jsonschema:"git commit the binary was built from"`
	Date      string `json:"date" jsonschema:"build time, UTC RFC 3339"`
	GoVersion string `json:"go_version" jsonschema:"Go toolchain version"`
	Platform  string `json:"platform" jsonschema:"GOOS/GOARCH"`
}

// Get returns the running binary's build info. When the binary was built
// without ldflags (go run, go install), the commit falls back to the VCS
// revision Go stamps into the binary.
func Get() Info {
	c := commit
	if c == "none" {
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, s := range bi.Settings {
				if s.Key == "vcs.revision" && len(s.Value) >= 12 {
					c = s.Value[:12]
				}
			}
		}
	}
	return Info{
		Version:   version,
		Commit:    c,
		Date:      date,
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
}
