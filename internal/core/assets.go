package core

import (
	"context"
	"fmt"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Assets installs and reports what schema search needs on disk: the
// schema.org database and, for a local embeddings server, the model file.
// Natively it is the cache under the data directory.
type Assets interface {
	DBStatus(ctx context.Context) (DBInfo, error)
	DBPull(ctx context.Context, q DBPullQuery) (DBInfo, error)
	ModelStatus(ctx context.Context) (ModelInfo, error)
	ModelPull(ctx context.Context) (ModelInfo, error)
}

// DBInstall is one installed database file.
type DBInstall struct {
	SchemaOrgVersion string `json:"schemaorg_version" jsonschema:"schema.org release, e.g. 30.1"`
	Path             string `json:"path" jsonschema:"file on disk"`
	Bytes            int64  `json:"bytes" jsonschema:"file size"`
	ModelID          string `json:"model_id" jsonschema:"embedding model the vectors were built with; empty for keyword-only"`
	Dims             int    `json:"dims" jsonschema:"vector dimensions; 0 for keyword-only"`
	BuiltAt          string `json:"built_at" jsonschema:"build time, RFC 3339"`
}

// DBInfo reports installed databases.
type DBInfo struct {
	Dir       string      `json:"dir" jsonschema:"database cache directory"`
	Active    string      `json:"active" jsonschema:"schema.org version schema commands use; empty when none is installed"`
	Installed []DBInstall `json:"installed" jsonschema:"installed databases, newest first"`
}

// DBPullQuery is what the Assets seam receives for db.pull.
type DBPullQuery struct {
	From    string
	Version string
}

// DBPullIn is the input to db.pull.
type DBPullIn struct {
	From    string `json:"from,omitempty" flag:"from" jsonschema:"install from this .db or .db.zst file or URL instead of the manifest"`
	Version string `json:"version,omitempty" flag:"version" jsonschema:"schema.org version to install (default: the manifest's latest)"`
}

// ModelInfo reports the embedding model and the server that runs it.
type ModelInfo struct {
	Provider   string  `json:"provider" jsonschema:"embed.provider: openai or none"`
	Server     string  `json:"server" jsonschema:"scheme and host of embed.url (the path and any credentials are not shown); empty means keyword search only"`
	Check      string  `json:"check" jsonschema:"whether the server's vectors match the database: ok, or why semantic search is off"`
	Similarity float32 `json:"similarity" jsonschema:"cosine similarity of the server's vector for a stored term to the database's; 0.95 or more passes"`
	ID         string  `json:"id" jsonschema:"model the active database needs; empty when no database is installed"`
	Dims       int     `json:"dims" jsonschema:"vector dimensions"`
	Path       string  `json:"path" jsonschema:"where embed pull saves the GGUF, for a local server to load"`
	Installed  bool    `json:"installed" jsonschema:"the model file is present and verified"`
	Bytes      int64   `json:"bytes" jsonschema:"model file size, or download size when not installed"`
}

// EmptyIn is the input of operations that take no arguments.
type EmptyIn struct{}

// needAssets reports platforms that cannot install anything (the browser)
// as unavailable, not as a bug.
func needAssets(d Deps, _ string) error {
	if d.Assets == nil {
		return contract.Fail(contract.ExitUnavailable, CodeAssetsUnavailable,
			"databases and models cannot be installed here", "use the domainforge CLI")
	}
	return nil
}

// SchemaStatus is implemented by a SchemaDB that can say which database it
// serves where nothing is installed locally (the playground's schema API):
// with Assets nil, db status and init's default release ask it instead.
type SchemaStatus interface {
	DBStatus(ctx context.Context) (DBInfo, error)
}

// dbStatus asks Assets, else a SchemaDB that reports its status, else
// fails with assets.unavailable.
func dbStatus(ctx context.Context, d Deps) (DBInfo, error) {
	if d.Assets != nil {
		return d.Assets.DBStatus(ctx)
	}
	if s, ok := d.Schema.(SchemaStatus); ok {
		return s.DBStatus(ctx)
	}
	return DBInfo{}, needAssets(d, "db.status")
}

// DBStatus reports installed schema.org databases.
func DBStatus() Op[EmptyIn, DBInfo] {
	return Op[EmptyIn, DBInfo]{
		Meta: Meta{Name: "db.status", Path: []string{"db", "status"}, Tool: "db_status",
			Summary: "Show installed schema.org databases", ReadOnly: true},
		Run: func(ctx context.Context, d Deps, _ EmptyIn) (Result[DBInfo], error) {
			st, err := dbStatus(ctx, d)
			if err != nil {
				return Result[DBInfo]{}, fmt.Errorf("db.status: %w", err)
			}
			next := []string{}
			if st.Active == "" {
				next = append(next, "domainforge db pull")
			}
			return Result[DBInfo]{Data: st, Next: next}, nil
		},
	}
}

// DBPull installs a schema.org database.
func DBPull() Op[DBPullIn, DBInfo] {
	return Op[DBPullIn, DBInfo]{
		Meta: Meta{Name: "db.pull", Path: []string{"db", "pull"}, Tool: "db_pull",
			Summary: "Download, verify and install the schema.org database"},
		Run: func(ctx context.Context, d Deps, in DBPullIn) (Result[DBInfo], error) {
			if err := needAssets(d, "db.pull"); err != nil {
				return Result[DBInfo]{}, err
			}
			st, err := d.Assets.DBPull(ctx, DBPullQuery(in))
			if err != nil {
				return Result[DBInfo]{}, fmt.Errorf("db.pull: %w", err)
			}
			return Result[DBInfo]{Data: st, Next: []string{"domainforge embed pull", `domainforge schema search "customer order"`}}, nil
		},
	}
}

// EmbedStatus reports the embedding model and checks the server.
func EmbedStatus() Op[EmptyIn, ModelInfo] {
	return Op[EmptyIn, ModelInfo]{
		Meta: Meta{Name: "embed.status", Path: []string{"embed", "status"}, Tool: "embed_status",
			Summary: "Show the embedding model semantic search uses", ReadOnly: true},
		Run: func(ctx context.Context, d Deps, _ EmptyIn) (Result[ModelInfo], error) {
			if err := needAssets(d, "embed.status"); err != nil {
				return Result[ModelInfo]{}, err
			}
			st, err := d.Assets.ModelStatus(ctx)
			if err != nil {
				return Result[ModelInfo]{}, fmt.Errorf("embed.status: %w", err)
			}
			next := []string{}
			if st.ID != "" && st.Check != "ok" && !st.Installed {
				next = append(next, "domainforge embed pull")
			}
			return Result[ModelInfo]{Data: st, Next: next}, nil
		},
	}
}

// EmbedPull downloads the embedding model for a local server.
func EmbedPull() Op[EmptyIn, ModelInfo] {
	return Op[EmptyIn, ModelInfo]{
		Meta: Meta{Name: "embed.pull", Path: []string{"embed", "pull"}, Tool: "embed_pull",
			Summary: "Download the embedding model for a local embeddings server"},
		Run: func(ctx context.Context, d Deps, _ EmptyIn) (Result[ModelInfo], error) {
			if err := needAssets(d, "embed.pull"); err != nil {
				return Result[ModelInfo]{}, err
			}
			st, err := d.Assets.ModelPull(ctx)
			if err != nil {
				return Result[ModelInfo]{}, fmt.Errorf("embed.pull: %w", err)
			}
			return Result[ModelInfo]{Data: st, Next: []string{
				fmt.Sprintf("llama-server --embeddings -m %q --port 8080", st.Path),
				"set embed.url to http://127.0.0.1:8080/v1 (user config or DOMAINFORGE_EMBED_URL)",
				"domainforge embed status",
			}}, nil
		},
	}
}
