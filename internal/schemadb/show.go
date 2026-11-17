//go:build !js

package schemadb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

// Lookup implements core.SchemaDB: which of ids the database has.
func (db *DB) Lookup(ctx context.Context, ids []string) (core.TermSet, error) {
	out := core.TermSet{Version: db.meta[MetaSchemaOrg], Found: map[string]bool{}, Kinds: map[string]string{},
		Domains: map[string][]string{}, Ancestors: map[string][]string{}}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		q := `SELECT id, kind FROM terms WHERE id IN (?` + strings.Repeat(",?", len(chunk)-1) + `)`
		rows, err := db.sql.QueryContext(ctx, q, args...)
		if err != nil {
			return core.TermSet{}, fmt.Errorf("look up terms: %w", err)
		}
		for rows.Next() {
			var id, kind string
			if err := rows.Scan(&id, &kind); err != nil {
				_ = rows.Close()
				return core.TermSet{}, fmt.Errorf("look up terms: %w", err)
			}
			out.Found[id], out.Kinds[id] = true, kind
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return core.TermSet{}, fmt.Errorf("look up terms: %w", err)
		}
	}
	if err := db.lookupStructure(ctx, &out); err != nil {
		return core.TermSet{}, err
	}
	return out, nil
}

// lookupStructure fills a TermSet's Domains (for its properties) and
// Ancestors (for its types). Both come from local tables.
func (db *DB) lookupStructure(ctx context.Context, out *core.TermSet) error {
	for id, kind := range out.Kinds {
		var err error
		switch kind {
		case "property":
			rows, qerr := db.sql.QueryContext(ctx, `SELECT type FROM domains WHERE property = ? ORDER BY type`, id)
			if qerr != nil {
				return fmt.Errorf("look up domains: %w", qerr)
			}
			out.Domains[id], err = scanIDs(rows)
		case "type", "enumeration", "datatype":
			rows, qerr := db.sql.QueryContext(ctx, `
				WITH RECURSIVE anc(id) AS (SELECT ? UNION SELECT p.parent FROM parents p JOIN anc ON p.child = anc.id)
				SELECT id FROM anc ORDER BY id`, id)
			if qerr != nil {
				return fmt.Errorf("look up supertypes: %w", qerr)
			}
			out.Ancestors[id], err = scanIDs(rows)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Show implements core.SchemaDB.
func (db *DB) Show(ctx context.Context, id string) (core.SchemaTerm, error) {
	t := core.SchemaTerm{
		Parents: []core.TermRef{}, Properties: []core.PropertyRef{}, Inherited: []core.InheritedProperties{},
		Members: []core.TermRef{}, Domain: []core.TermRef{}, Range: []core.TermRef{},
	}
	t.ID = id
	err := db.sql.QueryRowContext(ctx,
		`SELECT kind, label, comment, section, superseded_by FROM terms WHERE id = ?`, id).
		Scan(&t.Kind, &t.Label, &t.Description, &t.Section, &t.SupersededBy)
	if errors.Is(err, sql.ErrNoRows) {
		return t, core.TermNotFound(id)
	}
	if err != nil {
		return t, fmt.Errorf("read %s: %w", id, err)
	}
	if t.Parents, err = db.refs(ctx, `SELECT parent FROM parents WHERE child = ?`, id); err != nil {
		return t, err
	}

	switch t.Kind {
	case schemaorg.KindProperty:
		if t.Domain, err = db.refs(ctx, `SELECT type FROM domains WHERE property = ?`, id); err != nil {
			return t, err
		}
		if t.Range, err = db.refs(ctx, `SELECT type FROM ranges WHERE property = ?`, id); err != nil {
			return t, err
		}
	case schemaorg.KindMember:
	default: // types, enumerations and data types have properties
		if t.Properties, err = db.properties(ctx, id); err != nil {
			return t, err
		}
		if t.Inherited, err = db.inherited(ctx, id); err != nil {
			return t, err
		}
		if t.Kind == schemaorg.KindEnumeration {
			t.Members, err = db.refs(ctx,
				`SELECT child FROM parents p JOIN terms m ON m.id = p.child WHERE p.parent = ? AND m.kind = 'member'`, id)
			if err != nil {
				return t, err
			}
		}
	}
	return t, nil
}

// properties are those whose domain includes the type directly, current
// ones only.
func (db *DB) properties(ctx context.Context, typeID string) ([]core.PropertyRef, error) {
	rows, err := db.sql.QueryContext(ctx, `
		SELECT p.id, p.label, COALESCE(group_concat(r.type, ' '), '')
		FROM domains d
		JOIN terms p ON p.id = d.property AND p.superseded_by = ''
		LEFT JOIN ranges r ON r.property = p.id
		WHERE d.type = ?
		GROUP BY p.id ORDER BY p.label COLLATE NOCASE`, typeID)
	if err != nil {
		return nil, fmt.Errorf("read properties of %s: %w", typeID, err)
	}
	defer func() { _ = rows.Close() }()
	out := []core.PropertyRef{}
	for rows.Next() {
		var p core.PropertyRef
		var ranges string
		if err := rows.Scan(&p.ID, &p.Label, &ranges); err != nil {
			return nil, fmt.Errorf("read properties of %s: %w", typeID, err)
		}
		p.Range = strings.Fields(ranges)
		slices.Sort(p.Range)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read properties of %s: %w", typeID, err)
	}
	return out, nil
}

// inherited walks ancestors breadth first, nearest first, and lists each
// one's own properties.
func (db *DB) inherited(ctx context.Context, id string) ([]core.InheritedProperties, error) {
	out := []core.InheritedProperties{}
	seen := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		parents, err := db.refs(ctx, `SELECT parent FROM parents WHERE child = ?`, cur)
		if err != nil {
			return nil, err
		}
		for _, p := range parents {
			if seen[p.ID] {
				continue
			}
			seen[p.ID] = true
			queue = append(queue, p.ID)
			props, err := db.properties(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			if len(props) > 0 {
				out = append(out, core.InheritedProperties{From: p, Properties: props})
			}
		}
	}
	return out, nil
}

// Tree implements core.SchemaDB.
func (db *DB) Tree(ctx context.Context, q core.TreeQuery) (core.SchemaTreeOut, error) {
	ref, err := db.ref(ctx, q.ID)
	if err != nil {
		return core.SchemaTreeOut{}, err
	}
	out := core.SchemaTreeOut{Term: ref, Ancestors: [][]core.TermRef{}}
	paths, err := db.ancestorPaths(ctx, ref, map[string]bool{})
	if err != nil {
		return out, err
	}
	for _, p := range paths {
		if len(p) > 1 { // drop the term itself from the end of each path
			out.Ancestors = append(out.Ancestors, p[:len(p)-1])
		}
	}
	out.Descendants = []core.Descendant{}
	if err := db.descendants(ctx, q.ID, 1, q.Depth, &out.Descendants); err != nil {
		return out, err
	}
	return out, nil
}

// ancestorPaths returns every root-first path ending at ref.
func (db *DB) ancestorPaths(ctx context.Context, ref core.TermRef, visiting map[string]bool) ([][]core.TermRef, error) {
	if visiting[ref.ID] {
		return nil, nil // a cycle; schema.org has none, but do not loop on bad data
	}
	visiting[ref.ID] = true
	defer delete(visiting, ref.ID)
	parents, err := db.refs(ctx, `SELECT parent FROM parents WHERE child = ?`, ref.ID)
	if err != nil {
		return nil, err
	}
	if len(parents) == 0 {
		return [][]core.TermRef{{ref}}, nil
	}
	var paths [][]core.TermRef
	for _, p := range parents {
		sub, err := db.ancestorPaths(ctx, p, visiting)
		if err != nil {
			return nil, err
		}
		for _, s := range sub {
			paths = append(paths, append(slices.Clone(s), ref))
		}
	}
	return paths, nil
}

func (db *DB) descendants(ctx context.Context, id string, depth, maxDepth int, out *[]core.Descendant) error {
	if depth > maxDepth {
		return nil
	}
	kids, err := db.refs(ctx, `SELECT child FROM parents WHERE parent = ?`, id)
	if err != nil {
		return err
	}
	for _, k := range kids {
		*out = append(*out, core.Descendant{TermRef: k, Parent: id, Depth: depth})
		if err := db.descendants(ctx, k.ID, depth+1, maxDepth, out); err != nil {
			return err
		}
	}
	return nil
}
