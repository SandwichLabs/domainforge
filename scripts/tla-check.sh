#!/bin/sh
# task tla:check: tools/tlarun (its doc comment; docs/tla-checking.md), built into dist/ and run with these arguments and the TLA_* environment.
ROOT=$(cd "$(dirname "$0")/.." && pwd) && CGO_ENABLED=0 go build -C "$ROOT" -o dist/tlarun ./tools/tlarun || exit 1
exec "$ROOT/dist/tlarun" -root "$ROOT" "$@"
