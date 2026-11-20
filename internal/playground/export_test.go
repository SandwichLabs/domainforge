//go:build !js

package playground

import "net/http"

// Handler is the playground's routes with the Host check unless
// o.AllowRemote, as Serve gives them on a loopback address.
func Handler(o Options) http.Handler { return handler(o, !o.AllowRemote) }
