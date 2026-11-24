//go:build !js

package tui

import (
	"slices"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// Shards and external IDs in Domain's term and requirement forms
// (docs/project-format.md, Sharded glossary and requirements; External
// IDs). The layout is the snapshot's: export lists every shard of a kind
// the project declares dir (doc.Shards), never inferred from the files.

// shardsOf is the shards of dir (model.GlossaryDir or
// model.RequirementsDir) and whether the project keeps that kind in a
// directory. A dir layout with no shard at all lists none, as export
// does: its forms have no shard field and a new element goes to the
// default shard core creates.
func (m *Model) shardsOf(dir string) ([]string, bool) {
	sh := m.snap.doc.Shards
	if sh == nil {
		return nil, false
	}
	var names []string
	if dir == model.GlossaryDir {
		names = sh.Glossary
	} else {
		names = sh.Requirements
	}
	return names, len(names) > 0
}

// shardField is a picker over the shards that can make a new one: its
// "+ create new shard" row must be chosen explicitly. It starts on cur
// (an element's own shard, or the fallback core would use).
func shardField(shards []string, cur string) *formField {
	f := &formField{label: "Shard", choices: shards, create: "shard"}
	f.choice = max(slices.Index(shards, cur), 0)
	return f
}

// shardCheck is why a shard field's value cannot be sent, or "": a new
// shard's name must be one (lower-case letters, digits and hyphens).
func shardCheck(f *formField) string {
	if !f.creating() || model.IsShardName(f.value()) {
		return ""
	}
	return "Shard: " + oneLine(f.value()) + " is not a shard name: lower-case letters, digits and hyphens, at most 64, not a device name (con, nul, com1…)"
}

// defaultShard is the shard a new element's form starts on: the selected
// element's when it has one, else the one core falls back to.
func defaultShard(shards []string, sel string) string {
	if sel != "" && slices.Contains(shards, sel) {
		return sel
	}
	return model.FallbackShard(shards)
}

// refuseInline keeps the open form with why as its error, nothing sent.
func (m *Model) refuseInline(why string) {
	if m.form != nil {
		m.form.busy, m.form.err = false, why
	}
}
