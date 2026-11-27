package gen

// A timestamp getter's zone, read at generation as cel-go's inTimeZone
// reads it (common/stdlib/standard.go): docs/project-behaviour.md,
// Timestamps and durations, Getters.

import (
	"fmt"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
)

// evalZoneArg reads a zoned getter's zone argument (args[1]): a string
// literal, or why the call is refused.
func evalZoneArg(ov []string, args []ast.Expr) (*evalrt.Zone, string) {
	if len(ov) != 1 || len(args) != 2 {
		return nil, "a timestamp getter whose zone is chosen at run time"
	}
	s, ok := args[1].AsLiteral().(types.String)
	if args[1].Kind() != ast.LiteralKind || !ok {
		return nil, "a timestamp getter whose zone is not a string literal"
	}
	return evalZone(string(s))
}

// evalZone is cel-go's reading of a zone: an offset when it has a ':',
// else a zone name, of which only UTC ("UTC" and "") is exact.
func evalZone(z string) (*evalrt.Zone, string) {
	ind := strings.Index(z, ":")
	if ind == -1 {
		if z == "" || z == "UTC" {
			return &evalrt.Zone{}, ""
		}
		return nil, fmt.Sprintf("a timestamp getter with the zone name %q (its answer depends on the host's tz database or zone)", clipZone(z))
	}
	fail := func(err error) (*evalrt.Zone, string) { return &evalrt.Zone{Err: err.Error()}, "" }
	hr, err := strconv.Atoi(z[:ind])
	if err != nil {
		return fail(err)
	}
	minute, err := strconv.Atoi(z[ind+1:])
	if err != nil {
		return fail(err)
	}
	if hr < -23 || hr > 23 {
		return fail(fmt.Errorf("timezone offset hours out of range [-23, 23]: %s", clipZone(z)))
	}
	if minute < 0 || minute > 59 {
		return fail(fmt.Errorf("timezone offset minutes out of range [0, 59]: %s", clipZone(z)))
	}
	offset := hr*60 + minute
	if z[0] == '-' {
		offset = hr*60 - minute
	}
	return &evalrt.Zone{Off: offset * 60}, ""
}

func clipZone(z string) string {
	if len(z) > 64 {
		return z[:64] + "…"
	}
	return z
}
