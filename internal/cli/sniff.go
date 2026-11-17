package cli

import (
	"strings"

	"github.com/SandwichLabs/domainforge/internal/config"
)

// sniffOutput guesses the output format from raw args and the environment,
// before Cobra parses flags. Run uses it only to render errors that happen
// before configuration loads (unknown commands, bad flags), so an agent that
// asked for --json still gets an envelope.
func sniffOutput(args []string) string {
	out := config.OutputFromEnv()
	for i, a := range args {
		switch {
		case a == "--":
			return out
		case a == "--json":
			out = config.OutputJSON
		case a == "-o" || a == "--output":
			if i+1 < len(args) {
				out = args[i+1]
			}
		case strings.HasPrefix(a, "--output="):
			out = strings.TrimPrefix(a, "--output=")
		case strings.HasPrefix(a, "-o") && len(a) > 2:
			out = strings.TrimPrefix(strings.TrimPrefix(a, "-o"), "=")
		}
	}
	return out
}
