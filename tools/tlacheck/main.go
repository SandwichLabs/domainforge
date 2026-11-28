// Command tlacheck checks a TLA+ module of DomainForge's subset with
// internal/tlacheck, the Go model checker, and prints one line of JSON
// (docs/tla-checking.md, The Go checker):
//
//	tlacheck -config FILE.cfg [-workers N|auto] [-timeout D] [-max-states N] [-max-memory BYTES] [-trace]
//	         [-cpuprofile FILE] [-memprofile FILE] FILE.tla
//
//	{"result":"holds","check":"TypeOK","distinct_states":864,"depth":null,"generated":2268,"workers":1,"memory_bytes":1066232,"collision_probability":0}
//	{"result":"violated","check":"Reachable_Paid","distinct_states":433,"depth":3,...}
//	{"result":"error","problem":"tla.unsupported","message":"..."}
//
// The exit code is 0 for holds, 1 for violated and 2 for an error.
// collision_probability is always 0: the seen-set confirms every
// fingerprint match by comparing the states' encodings (TLC instead prints
// the chance two distinct states shared a 64-bit fingerprint). A
// violation's trace goes to stderr (and into the JSON with -trace). The
// modules a module EXTENDS are read from its directory.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

type verdictLine struct {
	Result   string `json:"result"`
	Check    string `json:"check"`
	Distinct *int64 `json:"distinct_states"`
	Depth    *int   `json:"depth"`
	// Statistics (named so none ends in a field above, so an adapter may
	// read them with sed; tools/tlarun parses the JSON).
	Generated int64           `json:"generated"`
	Workers   int             `json:"workers"`
	Memory    int64           `json:"memory_bytes"`
	Collision float64         `json:"collision_probability"`
	Trace     []tlacheck.Step `json:"trace,omitempty"`
	Loop      *int            `json:"loop,omitempty"`
	Stutter   bool            `json:"stutter,omitempty"`
}

type errorLine struct {
	Result  string `json:"result"`
	Problem string `json:"problem"`
	Message string `json:"message"`
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tlacheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "the TLC configuration file (default: FILE.cfg)")
	workers := fs.String("workers", "1", "1, N or auto (every CPU): the goroutines expanding each BFS level; the results do not depend on it")
	timeout := fs.Duration("timeout", 30*time.Minute, "the run's time cap (0: none)")
	maxStates := fs.Int64("max-states", 0, "the cap on distinct states (0: the default, 50000000)")
	maxMemory := fs.String("max-memory", "", "the cap on the states' memory, in bytes, or with a K, M or G suffix (default 8G)")
	trace := fs.Bool("trace", false, "add the counterexample to the JSON")
	cpuProfile := fs.String("cpuprofile", "", "write a CPU profile (pprof) of the run to this file")
	memProfile := fs.String("memprofile", "", "write a heap profile (pprof, allocations) at the end of the run to this file")
	if err := fs.Parse(args); err != nil {
		return emitError(stdout, "usage", err.Error())
	}
	if fs.NArg() != 1 {
		return emitError(stdout, "usage", "usage: tlacheck -config FILE.cfg [-workers N] FILE.tla")
	}
	nworkers := runtime.NumCPU()
	if *workers != "auto" {
		n, err := strconv.Atoi(*workers)
		if err != nil || n < 1 || n > 1024 {
			return emitError(stdout, "usage", "-workers is a number from 1 to 1024, or auto")
		}
		nworkers = n
	}
	lim := tlacheck.DefaultLimits()
	lim.MaxTime = *timeout
	if *maxStates > 0 {
		lim.MaxStates = min(*maxStates, 1<<31-1) // state ids are int32
	}
	if *maxMemory != "" {
		n, err := parseBytes(*maxMemory)
		if err != nil {
			return emitError(stdout, "usage", err.Error())
		}
		lim.MaxMemory = n
	}
	tla := fs.Arg(0)
	dir := filepath.Dir(tla)
	main := strings.TrimSuffix(filepath.Base(tla), ".tla")
	if *cfgPath == "" {
		*cfgPath = filepath.Join(dir, main+".cfg")
	}
	read := func(name string) ([]byte, error) {
		return readCapped(filepath.Join(dir, name+".tla"), int64(lim.MaxSourceBytes))
	}
	sp, err := tlacheck.Load(main, read, lim)
	if err != nil {
		return emitErr(stdout, err)
	}
	cfgText, err := readCapped(*cfgPath, int64(lim.MaxConfigBytes))
	if err != nil {
		return emitError(stdout, tlacheck.CodeConfig, err.Error())
	}
	cfg, err := tlacheck.ParseConfig(filepath.Base(*cfgPath), cfgText, lim)
	if err != nil {
		return emitErr(stdout, err)
	}
	stop, err := startProfile(*cpuProfile)
	if err != nil {
		return emitError(stdout, "usage", err.Error())
	}
	defer stop()
	res, err := tlacheck.Check(sp, cfg, tlacheck.Options{Limits: lim, Workers: nworkers})
	writeHeapProfile(*memProfile)
	if err != nil {
		return emitErr(stdout, err)
	}
	line := verdictLine{Result: string(res.Verdict), Check: res.Check, Generated: res.Generated, Workers: res.Workers, Memory: res.Memory}
	if !res.Initial {
		d := res.Distinct
		line.Distinct = &d
	}
	if res.Verdict == tlacheck.Violated && res.Kind == "invariant" {
		d := res.Depth
		line.Depth = &d
	}
	if res.Verdict == tlacheck.Violated {
		printTrace(stderr, res)
		if *trace {
			line.Trace = res.Trace
			if res.Kind == "property" {
				l := res.Loop
				line.Loop = &l
				line.Stutter = res.Stutter
			}
		}
	}
	emit(stdout, line)
	if res.Verdict == tlacheck.Violated {
		return 1
	}
	return 0
}

// startProfile starts a CPU profile into path ("": none); stop ends it.
func startProfile(path string) (stop func(), err error) {
	if path == "" {
		return func() {}, nil
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { pprof.StopCPUProfile(); f.Close() }, nil
}

// writeHeapProfile writes the allocations profile to path ("": none).
func writeHeapProfile(path string) {
	if path == "" {
		return
	}
	if f, err := os.Create(path); err == nil {
		_ = pprof.Lookup("allocs").WriteTo(f, 0)
		f.Close()
	}
}

// readCapped reads a file, refusing one over max bytes before reading it
// all.
func readCapped(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, &tlacheck.Error{Code: tlacheck.CodeTooLarge, Message: fmt.Sprintf("%s is over %d bytes", path, max)}
	}
	return data, nil
}

func parseBytes(s string) (int64, error) {
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "K"):
		mult, s = 1<<10, strings.TrimSuffix(s, "K")
	case strings.HasSuffix(s, "M"):
		mult, s = 1<<20, strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "G"):
		mult, s = 1<<30, strings.TrimSuffix(s, "G")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || n > (1<<62)/mult {
		return 0, fmt.Errorf("-max-memory %q is not a positive size", s)
	}
	return n * mult, nil
}

func printTrace(w io.Writer, res *tlacheck.Result) {
	fmt.Fprintf(w, "%s %s is violated; the behaviour up to this point is:\n", res.Kind, res.Check)
	for i, s := range res.Trace {
		if res.Kind == "property" && i == res.Loop && !res.Stutter {
			fmt.Fprintln(w, "(the cycle starts here)")
		}
		act := s.Action
		if act == "" {
			act = "Initial predicate"
		} else if s.Line > 0 {
			act = fmt.Sprintf("%s line %d", act, s.Line)
		}
		fmt.Fprintf(w, "State %d: <%s>\n", i+1, act)
		for _, v := range s.State {
			fmt.Fprintf(w, "/\\ %s = %s\n", v.Name, v.Value)
		}
	}
	if res.Kind == "property" {
		if res.Stutter {
			fmt.Fprintln(w, "Stuttering forever from the last state.")
		} else {
			fmt.Fprintf(w, "Back to state %d.\n", res.Loop+1)
		}
	}
}

func emit(w io.Writer, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		data = []byte(`{"result":"error","problem":"internal","message":"cannot encode the result"}`)
	}
	fmt.Fprintln(w, string(data))
}

func emitErr(w io.Writer, err error) int {
	if e, ok := errors.AsType[*tlacheck.Error](err); ok {
		return emitError(w, e.Code, e.Error())
	}
	return emitError(w, "internal", err.Error())
}

func emitError(w io.Writer, code, msg string) int {
	emit(w, errorLine{Result: "error", Problem: code, Message: msg})
	return 2
}
