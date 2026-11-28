package evalrt

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The runtime cannot import model (it is copied into generated packages),
// so it restates DomainForge's limits: each must equal the one it mirrors.
func TestCaps_MirrorDomainForges(t *testing.T) {
	for _, c := range []struct {
		name      string
		got, want int64
	}{
		{"MaxPayloadBytes", MaxPayloadBytes, model.MaxPayloadBytes},
		{"MaxPayloadItems", MaxPayloadItems, model.MaxPayloadItems},
		{"maxPayloadDepth", maxPayloadDepth, model.MaxPayloadDepth},
		{"MaxSimEvents", MaxSimEvents, model.MaxSimEvents},
		{"maxSimValue", maxSimValue, model.MaxSimValue},
		{"maxEffects", maxEffects, model.MaxEffects},
		{"MaxIssues", MaxIssues, model.MaxInstanceIssues},
		{"maxIssueMessage", maxIssueMessage, model.MaxIssueMessage},
		{"maxUnixTime", maxUnixTime, model.MaxUnixTime},
		{"maxFlowTargets", maxFlowTargets, model.MaxTargets},
		{"maxEqualDepth", maxEqualDepth, expr.MaxEqualDepth},
	} {
		assert.Equal(t, c.want, c.got, c.name)
	}
}
