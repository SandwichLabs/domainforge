package core

import (
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Shards and external IDs on the term and req commands
// (docs/project-format.md, Sharded glossary and requirements; External
// IDs).

// checkShardFlag refuses a --shard that is not a shard name, or is given
// for a kind the project keeps in one file.
func checkShardFlag(p *model.Project, dir string, shard *string) error {
	if shard == nil {
		return nil
	}
	inDir := (dir == model.GlossaryDir && p.GlossaryInDir()) || (dir == model.RequirementsDir && p.RequirementsInDir())
	if !inDir {
		return usage(model.CodeBadValue, fmt.Sprintf("this project keeps its %s in one file; a shard needs layout: {%s: dir} in %s", kindWord(dir), dir, model.ProjectFile), "")
	}
	if !model.IsShardName(*shard) {
		return usage(model.CodeBadValue, fmt.Sprintf("%q is not a shard name: lower-case letters, digits and hyphens, at most %d", model.Clip(*shard), model.MaxShardName), "")
	}
	return nil
}

func kindWord(dir string) string {
	if dir == model.GlossaryDir {
		return "terms"
	}
	return "requirements"
}

// placeNew gives a new element of a dir-layout kind its shard: the one
// named, else the fallback, with the model.shard_default info.
func placeNew(p *model.Project, dir, label string, shard *string, dst *string) []contract.Problem {
	inDir := (dir == model.GlossaryDir && p.GlossaryInDir()) || (dir == model.RequirementsDir && p.RequirementsInDir())
	if !inDir {
		return nil
	}
	if shard != nil {
		*dst = *shard
		return nil
	}
	shards := model.ProjectShards(p, dir)
	*dst = model.FallbackShard(shards)
	return []contract.Problem{model.ShardDefaultProblem(label, dir, *dst, shards, model.ShardFile(dir, *dst))}
}

// checkExternalID refuses an external ID of the wrong shape (exit 2) or
// one another requirement has (exit 5).
func checkExternalID(p *model.Project, id string, q *model.Requirement) error {
	if why := model.ExternalIDFault(id); why != "" {
		return usage(model.CodeBadValue, fmt.Sprintf("the external ID %q %s", model.Clip(id), why), "")
	}
	if id == "" {
		return nil
	}
	if other := model.ExternalIDOwner(p, id, q); other != nil {
		return exists("the external ID "+id+" ("+other.ID+")", "domainforge req show "+other.ID)
	}
	return nil
}

// externalIDRequirement finds a requirement by its external ID (ignoring
// case), for a reference that is neither a REQ-nnn ID nor a meta URI; two
// with one external ID are ambiguous.
func externalIDRequirement(p *model.Project, ref string) (*model.Requirement, error, bool) {
	if model.IsRequirementID(ref) || strings.HasPrefix(ref, "df:") || ref == "" {
		return nil, nil, false
	}
	var found []*model.Requirement
	for _, q := range p.Requirements {
		if q.ExternalID != "" && model.FoldExternalID(q.ExternalID) == model.FoldExternalID(ref) {
			found = append(found, q)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil, false
	case 1:
		return found[0], nil, true
	}
	ids := make([]string, len(found))
	for i, q := range found {
		ids[i] = q.ID
	}
	return nil, usage(CodeAmbiguous, fmt.Sprintf("the external ID %s names %s; give the REQ-nnn ID", ref, strings.Join(ids, " and ")), ""), true
}

// setReqLabels sets a requirement's external ID and shard when given.
func setReqLabels(p *model.Project, q *model.Requirement, externalID, shard *string) error {
	if externalID != nil {
		if err := checkExternalID(p, *externalID, q); err != nil {
			return err
		}
		q.ExternalID = *externalID
	}
	if err := checkShardFlag(p, model.RequirementsDir, shard); err != nil {
		return err
	}
	if shard != nil {
		q.Shard = *shard
	}
	return nil
}
