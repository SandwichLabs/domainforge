//go:build !js

// Package kronk embeds text in-process with Kronk (llama.cpp through yzma,
// no cgo). Kronk does not compile for js, so this package is native only.
//
// It needs two things on disk: the llama.cpp shared libraries, which Install
// fetches, and the GGUF model file. New never downloads; callers decide when
// a download is allowed (embed.auto_pull, --offline).
package kronk

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/ardanlabs/kronk/sdk/kronk"
	"github.com/ardanlabs/kronk/sdk/kronk/model"
	"github.com/ardanlabs/kronk/sdk/tools/libs"
	"github.com/hybridgroup/yzma/pkg/download"

	"github.com/SandwichLabs/domainforge/internal/embed"
)

// ErrLibsNotInstalled means the llama.cpp libraries are not in LibDir yet.
var ErrLibsNotInstalled = errors.New("llama.cpp libraries are not installed")

// Options configure the provider.
type Options struct {
	LibDir    string // where the llama.cpp libraries live
	ModelPath string // the GGUF file
	// Processor is the llama.cpp backend: "cpu", "metal", "cuda", "vulkan",
	// "rocm"; "" or "auto" lets Kronk detect it.
	Processor string
	// LibVersion overrides the llama.cpp build Kronk pins (e.g. "b12283");
	// empty keeps the pin.
	LibVersion string
	// Model is reported by Model(); its Dims is requested from the model.
	Model embed.Model
	// Log receives Kronk's progress messages; nil discards them.
	Log func(msg string, args ...any)
}

func (o Options) libs() (*libs.Libs, error) {
	opts := []libs.Option{libs.WithBasePath(o.LibDir)}
	if o.LibVersion != "" {
		opts = append(opts, libs.WithVersion(o.LibVersion))
	}
	if o.Processor != "" && o.Processor != "auto" {
		p, err := download.ParseProcessor(o.Processor)
		if err != nil {
			return nil, fmt.Errorf("embed device: %w", err)
		}
		opts = append(opts, libs.WithProcessor(p))
	}
	l, err := libs.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("llama.cpp libraries: %w", err)
	}
	return l, nil
}

func (o Options) logger() libs.Logger {
	return func(_ context.Context, msg string, args ...any) {
		if o.Log != nil {
			o.Log(msg, args...)
		}
	}
}

// Installed reports the installed llama.cpp library version, if any.
func Installed(o Options) (string, bool) {
	l, err := o.libs()
	if err != nil {
		return "", false
	}
	tag, err := l.InstalledVersion()
	if err != nil || tag.Version == "" {
		return "", false
	}
	return tag.Version + "/" + l.Processor(), true
}

// Install downloads the llama.cpp libraries Kronk pins, if they are missing.
func Install(ctx context.Context, o Options) (string, error) {
	l, err := o.libs()
	if err != nil {
		return "", err
	}
	tag, err := l.Download(ctx, o.logger())
	if err != nil {
		return "", fmt.Errorf("download llama.cpp libraries: %w", err)
	}
	return tag.Version + "/" + l.Processor(), nil
}

// kronk.Init loads the shared libraries into the process and can only run
// once, so which path was loaded is process state. This is the one exception
// to "no package-level mutable state": it mirrors a process-wide fact.
var (
	initMu   sync.Mutex
	initPath string
)

func initLibs(path string) error {
	initMu.Lock()
	defer initMu.Unlock()
	if initPath != "" {
		if initPath != path {
			return fmt.Errorf("llama.cpp already loaded from %s", initPath)
		}
		return nil
	}
	if err := kronk.Init(kronk.WithLibPath(path)); err != nil {
		return fmt.Errorf("load llama.cpp libraries: %w", err)
	}
	initPath = path
	return nil
}

// Embedder is a loaded embedding model.
type Embedder struct {
	krn   *kronk.Kronk
	model embed.Model
}

// New loads the libraries and the model. It returns ErrLibsNotInstalled when
// Install has not run.
func New(_ context.Context, o Options) (*Embedder, error) {
	if o.Model.Dims <= 0 {
		return nil, fmt.Errorf("kronk: model dimensions not set")
	}
	l, err := o.libs()
	if err != nil {
		return nil, err
	}
	if tag, err := l.InstalledVersion(); err != nil || tag.Version == "" {
		return nil, ErrLibsNotInstalled
	}
	if err := initLibs(l.LibsPath()); err != nil {
		return nil, err
	}
	krn, err := kronk.New(model.WithModelFiles([]string{o.ModelPath}))
	if err != nil {
		return nil, fmt.Errorf("load embedding model %s: %w", o.ModelPath, err)
	}
	if !krn.ModelInfo().IsEmbedModel {
		_ = krn.Unload(context.Background())
		return nil, fmt.Errorf("%s is not an embedding model", o.ModelPath)
	}
	return &Embedder{krn: krn, model: o.Model}, nil
}

// Embed implements embed.Embedder. Vectors are returned normalized.
func (e *Embedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	resp, err := e.krn.Embeddings(ctx, model.D{"input": texts, "dimensions": e.model.Dims})
	if err != nil {
		return nil, fmt.Errorf("embed: %w", err)
	}
	if len(resp.Data) != len(texts) {
		return nil, fmt.Errorf("embed: got %d vectors for %d texts", len(resp.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for _, d := range resp.Data {
		if d.Index < 0 || d.Index >= len(out) {
			return nil, fmt.Errorf("embed: vector index %d out of range", d.Index)
		}
		if len(d.Embedding) != e.model.Dims {
			return nil, fmt.Errorf("embed: got %d dimensions, want %d", len(d.Embedding), e.model.Dims)
		}
		v := append([]float32(nil), d.Embedding...)
		embed.Normalize(v)
		out[d.Index] = v
	}
	return out, nil
}

// Model implements embed.Embedder.
func (e *Embedder) Model() embed.Model { return e.model }

// Close unloads the model.
func (e *Embedder) Close() error {
	if err := e.krn.Unload(context.Background()); err != nil {
		return fmt.Errorf("unload embedding model: %w", err)
	}
	return nil
}

var _ embed.Embedder = (*Embedder)(nil)
