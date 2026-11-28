package core

import (
	"context"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
)

// VersionIn takes no input.
type VersionIn struct{}

// Version reports the running binary's build info. It is also an MCP tool:
// the one schema operation that succeeds with no database installed.
func Version() Op[VersionIn, buildinfo.Info] {
	return Op[VersionIn, buildinfo.Info]{
		Meta: Meta{
			Name:       "version",
			Path:       []string{"version"},
			Tool:       "version",
			Summary:    "Print version and build information",
			ReadOnly:   true,
			NoDiscover: true,
		},
		Run: func(_ context.Context, d Deps, _ VersionIn) (Result[buildinfo.Info], error) {
			return Result[buildinfo.Info]{Data: d.Build}, nil
		},
	}
}
