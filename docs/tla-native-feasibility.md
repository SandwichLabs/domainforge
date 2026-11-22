# Checking TLA+ without the JVM: a feasibility study

Status: study, 2026-11-22. Nothing here is built yet.

**Question.** `task tla:check` and the CI `tla` job run TLC from `tla2tools.jar` (v1.8.0) on Java 11 or later. Users
who enable the `tla` target are told to run the same jar (generation.md, *Running TLC*). Can DomainForge check its
TLA+ in Go (preferred: static, `CGO_ENABLED=0`, builds for `js`) or Rust (acceptable as a second binary), with no
JVM anywhere?

**Answer.** Yes, and on two timescales:

- **Short term.** Two pure-Go TLC reimplementations now exist (tla-go, tlago). Both build here with
  `CGO_ENABLED=0`. Both are weeks old and say they do not yet match TLC.
- **Long term.** We can afford to write our own checker. DomainForge needs a small, fixed piece of TLA+, plus one
  liveness property that reduces to a graph search. Our own checker for that piece is roughly 10–12k lines of Go
  (tests included) and 8–12 engineer-weeks.

Recommendation: try the existing Go checkers against our suite (a few days), and in parallel build our own
`internal/tlacheck`, limited to that piece of TLA+. Rust gives us nothing Go doesn't here; see the options below.

## 1. What we check today

The generated modules come from `scripts/tla-check.sh` and the hand-written ones from `docs/specs/`.
`scripts/tla-expect.txt` lists 260 checks. TLC runs each one on its own:

| Project | Source | Checks (violated / holds) | Notes |
|---|---|---|---|
| checkout | `examples/checkout`, tla enabled | 18 / 9 | must equal `internal/gen/testdata/tla/checkout` byte for byte |
| hostile | `internal/gen/testdata/tla/hostile.yaml` | 58 / 24 | names TLA+ reserves, every way a flow can end |
| spec | `spec/` (dogfood) | 58 / 26 | |
| differential | `internal/gen/testdata/tla/differential` | 2 / 1 | CEL's own results as `ASSUME`s; written by a Go test |
| specs | `docs/specs/*.tla` (OPFS projects, TUI and page session switch) | 24 / 40 | hand-written; millions of states; `-workers auto` |

A full run of `tla:check` in this container took **about 17 minutes** on 4 cores (baseline below). Nearly all of
the time is the hand-written specs. The generated modules finish in seconds each, and most of that is JVM start-up.

**`tla-expect.txt` already works as an oracle without Java.** It records TLC's verdict for every check, so any
replacement checker can be validated against it without running Java again. Recording TLC's distinct-state count for
each run too, once, would make the oracle much stronger: a checker that reaches the right verdict over the wrong
state space would then fail.

## 2. The TLA+ we actually need

The generator's output is deliberately narrow (CLAUDE.md, *The `tla` target*; generation.md, *TLA+*). I took an
inventory of `internal/gen/tla*.go`, the generated goldens and `docs/specs/*.tla`.

**G, the generated modules:**

- **Modules:** `EXTENDS Integers, Sequences, FiniteSets, TLC`, and one user module extending another
  (`FlowSplit EXTENDS S_Split`). From `TLC`, the generator only reserves names such as `Print`; it calls nothing.
- **Constants:** `CONSTANTS` replaced in the `.cfg` (`IntMin <- Default_IntMin`), and `ASSUME`.
- **Values:** integers (the generator keeps literals within ±2^31−1), strings, `BOOLEAN`, records, sequences, and
  functions on `1..n`.
- **Sets:** `..`, `\cup`, `\notin`, `\subseteq`, set filters `{x \in S : P}`, set maps `{e : x \in S}`, `UNION`,
  record sets `[f : S]`, function sets `[1..n -> S]`, and `Cardinality`.
- **Expressions:** `IF`, `LET`, `LAMBDA` (with `SelectSeq`), `\E`, `\A`, `DOMAIN`, `Len`, `Head`, `Tail`, `\o`,
  `\div`, and `RECURSIVE` (`SumSeq`).
- **Actions:** primed variables, `UNCHANGED`, `\E ev \in D : …` over event payloads, and the unknown booleans
  `\E u_N \in BOOLEAN`.
- **Invariants:** state predicates, plus `ENABLED Next` (in `NoDeadEnd`).
- **Temporal:** only `Spec == Init /\ [][Next]_vars /\ WF_vars(Next)` and one property shape,
  `AlwaysTerminates == <>(P)`.
- **`.cfg` directives:** `CONSTANTS`/`<-`, `SPECIFICATION`, `INVARIANT`, `PROPERTY`, `CHECK_DEADLOCK FALSE`.

**H, the hand-written specs (adds to G):** heavy use of `EXCEPT` (over 100 uses), `CASE`, `Append`, `SelectSeq`,
`Naturals`, function constructors `[t \in Tabs |-> …]`, model values (`Tabs = {t1, t2}`, `NoTab = NoTab`),
membership in `Seq(S)` (an infinite set, so it can only be tested, never enumerated), and invariants only (no
`PROPERTY`). Their state spaces are millions of states, so speed and parallel search matter here.

**Never needed:** real numbers, `\EE`/`\AA`, `SF_`, `~>`, `[]<>`, arbitrary temporal formulas, `SYMMETRY`, `VIEW`,
`CONSTRAINT`, `ALIAS`, `CHOOSE`, `SUBSET`, `INSTANCE … WITH`, PlusCal and TLAPS proofs.

**The liveness check needs no tableau.** Under `WF_vars(Next)`, a behaviour can stutter forever only in a state
where no step that changes `vars` is enabled. So `<>P` is violated exactly when some state is reachable from `Init`
along a path that stays in ¬P states, and from that state the ¬P states either contain a cycle of `vars`-changing
steps or reach a state with no such step. That is an SCC pass (Tarjan) over the ¬P subgraph: linear time, with a
counterexample as a prefix and a loop. TLC's general liveness machinery is its hardest part (it has shipped
multi-worker unsoundness bugs, #971); this check never needs it. Every other temporal shape is refused with an
error, so nothing is ever checked against the wrong semantics.

## 3. What exists (November 2026)

This is from web research, with repository metadata fetched the same day. The numbers the projects claim are their
own, not reproduced. Line counts and builds marked as checked were done here.

| Project | Lang | Does | Exhaustive | Maturity | License |
|---|---|---|---|---|---|
| [tla-go](https://github.com/upamune/tla-go) | Go | Reimplements TLC and the PlusCal translator: BFS, simulation, liveness, symmetry | yes | created 2026-10-30, about 1★, no release; README: "a successful check does not yet guarantee the same result as Java TLC". **132k lines of Go; builds with `CGO_ENABLED=0` (Go 1.27): checked** | MIT |
| [tlago](https://github.com/glycerine/tlago) | Go | Port of SANY and TLC: liveness, traces, distributed mode, CommunityModules embedded | yes | created 2026-10-18, 3★; "full Java TLC parity is still being reconciled". **310k lines of Go; builds with `CGO_ENABLED=0`: checked** (only its test vectors use cgo) | MIT |
| [prudence](https://github.com/jwriteclub/prudence) | Go | Port of SANY only (parse plus semantic and level checks), as a library with an injected resolver and no filesystem access | n/a | created 2026-11-10; claims agreement with SANY on 9,425 modules | Apache-2.0 |
| [tla-rs](https://github.com/fabracht/tla-rs) | Rust | Checker, TUI, parameter sweeps; library builds to WASM | yes | the most adopted (about 83★, v0.24.x); describes itself as a "practical subset" | Apache-2.0 / MIT (sources disagree) |
| [tlx](https://github.com/tlaplus-x/tlx) | Rust | Interpreter plus a JIT (Cranelift) or C tier | yes | created 2026-10, v0.1.0; needs a C compiler to build | MIT |
| [tlaplusplus](https://github.com/zoratu/tlaplusplus) | Rust | Parallel checker | yes | v1.2.x; 174 of 182 tlaplus/Examples checked | **GPL-3.0** |
| tla-mc, bbcvc/tla-rs | Rust | More checkers claiming TLC parity | yes | weeks old, 2–3★ each | MIT |
| [Spectacle](https://github.com/will62794/spectacle) | JS | Interpreter and explorer in the browser | small models | about 227★ | MIT |
| [tree-sitter-tlaplus](https://github.com/tlaplus-community/tree-sitter-tlaplus) | C (Go/Rust bindings) | Syntax only | n/a | mature | MIT; **the Go binding needs cgo** |
| [Quint](https://github.com/quint-co/quint) | TS, plus a Rust evaluator | The Quint language | Rust evaluator simulates only; `quint verify` uses Apalache or TLC (both **JVM**) | active, its own company since 2026-04 | Apache-2.0 |
| [Apalache](https://github.com/apalache-mc/apalache) | Scala/JVM + Z3 | Symbolic bounded checking | bounded | active, v0.63; JVM only | Apache-2.0 |
| [Stateright](https://github.com/stateright/stateright) | Rust | Checker for models written in Rust | yes | mature but quiet since 2025-07; not TLA+ | MIT |

What this means for us:

- 2026 brought a wave of native, AI-assisted TLC rewrites: at least five in Rust and two in Go. None is older than
  about 9 months, none has a 1.0, none is endorsed by the TLA+ Foundation, and each has one maintainer. Their parity
  claims are their own tests.
- No SMT route stays pure Go: every Z3 or cvc5 binding needs cgo. An Apalache-style symbolic checker is out without
  giving up `CGO_ENABLED=0`.
- The only work on TLC itself is a GraalVM native-image target (TLA+ Foundation, May 2025). That is still TLC's Java
  code, and nobody ships it.

## 4. Options

### A. Run a third-party Go checker as an external, pinned binary

`scripts/tla-check.sh` would call `tla-go` or `tlago`, built from a pinned commit, in place of `java … tlc2.TLC`.
Its output would have to be parsed. Both copy TLC's messages and exit codes, but our parser is strict, so an
adapter is likely.

- **Effort:** days.
- **Pass condition:** all 260 verdicts in `tla-expect.txt`, and (once recorded) the same distinct-state counts.
- **Risk:** correctness rests on a weeks-old codebase of 130–310k lines that we haven't reviewed. Fine as CI tooling
  checked against the oracle. Not something to ship to users as "the checker".
- **Not done in this session:** building both was allowed, but running the freshly downloaded binaries on our
  modules was blocked by the session's permission check. This is the first thing to run, with your approval.

### B. Link a third-party Go checker as a library

This gives `domainforge` an in-process check. But it would add 130–310k lines of fast-moving code, with an
unknown API and unknown filesystem behaviour, to a binary that has to stay static and build for `js`. Not
recommended until one of them stabilises. prudence (SANY only, no filesystem access) is the exception worth
watching, as a parser.

### C. Build our own: `internal/tlacheck` (plain Go), for G then H

The piece of TLA+ is ours: the generator decides what it emits, and `docs/specs` can be held to a stated subset.
A strict checker that refuses anything outside the subset by name can never silently check the wrong thing.

| Component | What it involves | Size (Go) | Effort |
|---|---|---|---|
| Lexer and parser | TLA+ precedence; **aligned `/\`/`\/` bullet lists** (indentation-sensitive, the classic trap); `LET`, `CASE`, `LAMBDA`, `RECURSIVE`, `EXTENDS` of user modules; size/depth/count caps, and a fuzz target | ~2.5k | 2 wk |
| `.cfg` parser | `CONSTANT(S)` `=` / `<-`, model values, `SPECIFICATION`, `INVARIANT`, `PROPERTY`, `CHECK_DEADLOCK` | ~0.3k | 2 d |
| Standard modules, in Go | Integers, Naturals, Sequences, FiniteSets; TLC only as needed (nothing today) | ~0.6k | 3 d |
| Values | TLC's equality rules: a record and a sequence are functions (`<<>>` = `[x \in {} \|-> …]`); canonical set ordering; 32-bit integers with TLC's overflow error; model values; **lazy sets** (`Seq(S)`, `[S -> T]`, `[f : S]`) so that membership never enumerates; 64-bit fingerprints of a canonical encoding | ~2k | 1.5 wk |
| Evaluator | Expressions; actions as TLC does them: conjuncts left to right, the first `x' = e` assigns, `x' \in S` branches, `UNCHANGED`, `\E` enumerates, every variable must be assigned; `ENABLED` as "has a successor" | ~3k | 2–3 wk |
| Explorer | BFS with a fingerprint set and parent links (shortest traces, like TLC with one worker); `ASSUME`; initial-state errors; state, memory and time caps (`tla.too_large`-style problems); parallel workers for H | ~1.5k | 1.5 wk |
| Liveness | `<>P` under `WF_vars(Next)` only, by the SCC argument in §2; refuse anything else | ~0.4k | 3 d |
| Traces and reports | Steps named by action (generation.md, *Reading a counterexample*), the variables' values, JSON for the envelope | ~0.5k | 3 d |
| Tests | Differential against `tla-expect.txt` and the recorded state counts; parser fuzzing; bomb cases; a test that every generated module stays inside the subset | ~3k | ongoing |

Totals: about 10–12k lines including tests, roughly **5–7 engineer-weeks for G** (every generated check) and
**8–12 for G+H** (TLC retired from CI). These are rough. The evaluator's action semantics and the bullet-list
parser are where estimates usually slip.

What it buys beyond dropping Java:

- **A check inside the binary.** A `domainforge gen check` operation in core: CLI only under the MCP tool policy,
  or folded into an existing tool. Results would be the usual envelope, with traces as structured data instead of
  TLC's text, which `tla-check.sh` parses with `sed` today.
- **Checks in the browser.** `internal/tlacheck` is plain Go, so it builds for `js`, and the playground's worker can
  check a flow, capped by memory. TLC can never do that.
- **One semantics to keep.** The generator and the checker sit in one repo, and the differential module
  (`TestTLA_DifferentialGolden`) can grow to run in `go test` with no external tool at all.

**Risks.**

1. TLA+ semantics are subtle: value equality across functions, records and sequences, the assignment rule for
   actions, and `ENABLED`. The oracle catches mistakes only where our 260 checks reach. Mitigation: record state
   counts, and add the tlaplus/Examples models that fit the subset as extra differential cases.
2. Speed on H. TLC is a well-tuned JVM program. A plain Go BFS with 8-byte fingerprints should land in the same
   ballpark for millions of states, but that is a guess to measure on `OpfsProjects` early, not a promise.
3. Scope creep: each new construct in `docs/specs` becomes checker work. Write the subset down (in this doc's
   successor, or in `docs/specs/README.md`) and let the checker's refusal enforce it.

### D. A Rust second binary

Adopt tla-rs (the most adopted, Apache/MIT) or write a checker in Rust. This adds a second toolchain to CI and to
the native release matrix, a sidecar to ship and find on `PATH`, and a separate wasm module for the playground.
Rust's speed edge doesn't matter at our state counts, and a Rust library cannot be linked into a
`CGO_ENABLED=0` Go binary. Worth it only to adopt a mature Rust checker wholesale, and none is mature yet.

### E. Keep TLC without a system Java

A jlink-trimmed JRE (about 50 MB) or Graal native-image. That is still the JVM, so ruled out. Listed only for
completeness.

## 5. Recommended plan

1. **Phase 0: measure the Go candidates (days).** With your approval, run `tla-go` and `tlago`, built from pinned
   commits, over the five projects. Compare verdicts with `tla-expect.txt` and with TLC's distinct-state counts,
   recorded in one last Java run. If one matches all 260, CI's `tla` job can switch to it and drop
   `actions/setup-java` straight away (option A), while phase 1 proceeds.
2. **Phase 1: `internal/tlacheck` for G (5–7 weeks).**
   - The parser and `.cfg` first, plus a test that every generated golden parses.
   - Then values, the evaluator, BFS and invariants (most of the 260 checks); then `ENABLED` and the
     `AlwaysTerminates` SCC check.
   - Then a core operation to run it, and the playground.
   - Exit: `tla:check` passes for checkout, hostile, spec and differential with no Java.
3. **Phase 2: H (3–5 weeks).** `EXCEPT`, `CASE`, model values, lazy `Seq(S)`, parallel BFS, and speed on
   `OpfsProjects`. Exit: TLC leaves CI. generation.md's *Running TLC* becomes "run `domainforge gen check`; TLC
   still works on the same files".
4. **Throughout:** the generator's output stays plain TLA+ that TLC accepts unchanged. Users who trust TLC can still
   run it, and the 260 recorded verdicts stay the contract both checkers answer to.

## Baseline

`scripts/tla-check.sh` with TLC 1.8.0 on 4 cores, 2026-11-22:

- Result: `160 checks violated and 100 holding as listed, over 261 TLC runs` (the 261st run is the script's
  self-test).
- Time: 16 min 55 s wall clock, 50 min 11 s user CPU. The `specs` runs use `-workers auto`; all the others use one
  worker.

This is the time and verdict set a replacement has to match or beat.
