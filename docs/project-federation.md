# Federation: imports

A large domain (a city's municipal code: hundreds of chapters that cite one
another) is many projects, each reviewable on its own, that share terms,
types and requirements. A project **imports** another, read-only: it can
name the other's terms, value objects, objects held by `ref` and
requirements, qualified by the import's name, and nothing else. Natively,
and in the playground for a project on disk (`domainforge serve
--project`), which reads its imports through serve under the same rules;
the TUI and the playground show imports, the imported names a project
uses and a loaded import's terms read-only (below), and a project in the
browser's own storage reads none.

Part of the [project format](project-format.md); what the generators do
with imported names is in [generation.md](generation.md#imports).

- [The entry](#the-entry)
- [Who allows the read (the trust model)](#who-allows-the-read-the-trust-model)
- [What is imported, and where names may stand](#what-is-imported-and-where-names-may-stand)
  - [Qualified names](#qualified-names)
  - [References to an unloaded import](#references-to-an-unloaded-import)
  - [No transitive imports](#no-transitive-imports)
  - [Expressions over imported fields](#expressions-over-imported-fields)
  - [`meta.refs`](#metarefs)
  - [An entry whose import is declared but not loaded](#an-entry-whose-import-is-declared-but-not-loaded)
  - [Local terms holding a colon](#local-terms-holding-a-colon)
- [Read-only, always](#read-only-always)
- [Loading, fingerprints and caps](#loading-fingerprints-and-caps)
- [Validate and generation](#validate-and-generation)
  - [Generation of imports](#generation-of-imports)
  - [What is published](#what-is-published)
  - [Later: an external `$ref`](#later-an-external-ref)
  - [The browser](#the-browser)
  - [The TUI and the playground](#the-tui-and-the-playground)

## The entry

```yaml
# domainforge.yaml
project: {name: Condominiums, namespace: gov.chicago.mcc.condominiums}
imports:
  - name: RLTO                       # the qualifier
    path: ../landlord-tenant         # where the project is, from this one
    namespace: gov.chicago.mcc.rlto  # must be the imported project's
    pin: sha256:3f9a…                # optional: the imported model's fingerprint
```

- **`imports:`** is model data, read strictly like `layout:` and
  `sources:` (an unknown key in an entry is a `model.parse_error`), a list
  of at most 64 entries (more: `model.too_large`, structural). Keys, in
  order: `name`, `path`, `namespace`, `pin`. The import commands and
  `apply` write it (right after `meta:` when it is new; removed when the
  last import goes); every other write keeps it as it is.
- **`name`**: an identifier (an ASCII letter, then letters, digits,
  underscores; at most 128 bytes; else `model.bad_name`), unique among
  the imports ignoring case (`model.duplicate_name`). These are reserved
  in any case (`model.reserved_name`): `df`, `rule`, `flow`, `machine`
  (prefixes of references on the command line), `schema` (a mapping's
  prefix), `term`, `req`, `object`, `context`, `import`, `http`, `https`,
  `urn`, `file`. All structural.
- **`path`**: the imported project's directory, relative to this
  project's, with `/` separators: zero or more `..` segments, then names
  (`../landlord-tenant`, `../../title-5/rlto`, `vendor/rlto`), clean
  otherwise, at most 1024 bytes, not empty and not `.`, and a name every
  disk can hold: no `:` anywhere (a drive or stream on Windows), no
  Windows device name (`con`, `nul`, `com1`, … with any extension), no
  name ending in a dot or a space, no control or format character.
  Anything else is `model.invalid` (structural). A path is relative to
  the project, so it means the same in every clone.
- **`namespace`**: required, a namespace's shape (`model.invalid`
  otherwise). The imported project's `project.namespace` must be it
  (`import.namespace_mismatch`, error), so a path that now points at
  another project fails rather than resolving to the wrong types. It is
  the authority of the imported elements' URIs.
- **`pin`**: optional, `sha256:` and 64 lower-case hex digits
  (`model.invalid` otherwise): the imported model's fingerprint (below).
- **Later**: `project: NAME` instead of `path` (a name in the user's list
  of projects, a locator only, still gated as a path is), and a
  `package:` source (a published, hash-named bundle pinned in an
  `imports.lock`, fetched only as the database is: from a user-only URL,
  verified, never on a check).

## Who allows the read (the trust model)

A project file comes with whatever repository was cloned, so it must not
choose what DomainForge reads on the user's machine (the spirit of
`config.UserOnlyKeys`). **Only the user's `import_roots` allow a read**:
no directory is readable because it is the project's own repository, a
neighbour, or in the user's list of projects.

- **`import_roots`** is a user-only key (in `config.UserOnlyKeys`: flags,
  `DOMAINFORGE_IMPORT_ROOTS`, the user config; a project file that sets
  it is a config error, exit 2). Its value is absolute directories joined
  by the OS's list separator (`:`, `;` on Windows), in every layer
  (`config set import_roots /srv/mcc:/srv/shared`); at most 64, each at
  most 1024 bytes; a relative entry, the home directory and a volume's
  root (`/`, `C:\`) are refused (config error, exit 2: they would allow
  reading everything). Each is canonicalised once (links resolved); one
  that does not resolve, or that resolves to a volume's root or the home
  directory (a link to `/`), allows nothing. CI sets the variable.
- **The check**, in this order, before anything at the import's path is
  touched (`internal/store`'s `Imports.Open`):
  1. The entry's path must have its shape (above).
  2. Join it to the project's canonical directory (links resolved) and
     clean it lexically: since the base has no links, each `..` is the
     real parent.
  3. Compare it, by whole segments and exactly (bytes, no case folding:
     a case variant fails closed), with each root. Under none:
     `import.not_allowed` (error, semantic), and the path is **never
     opened, listed or stat'd**, so the message and the exit are the same
     whether it exists ("import RLTO: import path ../x is outside the
     directories import_roots allows"; hint `domainforge config set
     import_roots <dir>`).
  4. Open the root (an `os.Root`) and walk the rest with
     `model.LinkAlong`: a symbolic link at or along the path, even one
     that stays under the root, is `import.not_allowed` ("passes a
     symbolic link"); a failure to tell (an unreadable directory, two
     names that match ignoring case) refuses the same way, never taken
     for "no link". A missing directory, or one with no `domainforge.yaml`
     and its `project:`, is `import.not_found` (error, semantic).
  5. Open the directory as its own root and read only through it,
     read-only, and only what `model.Load` reads: `domainforge.yaml`'s
     model sections (`project:`, `meta:`, `layout:`, `sources:`; never
     its tool config, its `gen:` or its `imports:`), the glossary and
     requirements (file or shards) and `contexts/`. Each file is opened
     only when neither it nor a directory along it is a link, and only a
     regular file or a directory (a FIFO or a device is refused, never
     opened; the project's own files too); a link, a
     file that does not parse or an imported model with a structural
     problem is `import.unreadable` (error, semantic), naming the import,
     the file and the problem's code, never the file's contents beyond
     the parse error's own words. The imported project's semantic
     problems are its own (`validate` there), but those of what this
     project inlines (below).
  6. Then: this project itself (the same directory by `os.SameFile` on
     the opened roots, or the same namespace) is `import.self`; another
     import's directory or namespace is `import.duplicate` (both errors,
     semantic, the later entry unloaded). A copied project shares its
     source's ULIDs, so this is what keeps lookups unambiguous: an
     imported element is looked up only in the import whose namespace its
     URI carries, never by fragment alone, and never enters this
     project's identity logic (`meta.duplicate_id`, `ReleaseCopiedIDs`).
- **Races.** A directory swapped for a link after the walk can only lead
  somewhere under the same root: `os.Root` never leaves it.
- **The seam.** Core reads imports only through `Deps.Imports` (an
  `ImportOpener`: `Open(projectDir, path)`), natively the store's over the
  resolved `import_roots`; **nil is unavailable** (the browser, tests that
  do not set it): every import is then unloaded with one
  `import.unavailable` warning. So a clone reads, at most, the model files
  of DomainForge projects under a directory the user named. In the
  playground a disk project's opener is `store.HTTPImports`, a client of
  serve, which runs this same check (`store.Imports`) from the served
  directory over the serving user's `import_roots` ([The browser](#the-browser)).

## What is imported, and where names may stand

An imported project is loaded and resolved on its own (its context-local
names, its own `meta.refs`) into a separate `model.Project` beside this
one (`Import.Project`), never merged into it: no imported element is in
this project's `claims`, `Plan`, `Commit`, `Locate`, `ReferencesTo`,
`project delete`'s scan or `fmt`. Nothing writes an imported project, by
construction, and the commands refuse to try (`import.read_only`).

### Qualified names

Qualified names take the import's name and a colon:
`RLTO:Leasing.RentalAgreement` (an object, always `Context.Object`: a bare
`RLTO:RentalAgreement` is not an object's name), `RLTO:Leasing` (a
context, on the command line), `RLTO:Tenant` (a term: everything after the
first colon is its name, exactly), `RLTO:REQ-012` (a requirement). The
import's name matches exactly; one that matches only ignoring case is
unknown, with a hint naming the import. A colon cannot appear in an
identifier, a `Context.Name` or a `REQ-nnn`, so `RLTO.RentalAgreement`
keeps meaning a context's object and nothing local reads as an import;
the one overlap is a local term holding a colon (below).

| Where a name is written | A qualified name |
|---|---|
| a field's embedded type (`type: RLTO:Leasing.Money`, `list RLTO:Leasing.Money`) | accepted when the imported object is a `value_object`; another kind is `import.not_importable` (hold it by `ref`) |
| a field's `ref` (`ref RLTO:Leasing.RentalAgreement`, `list ref …`) | accepted, any kind |
| `requirements:` on an object, rule or flow (`RLTO:REQ-012`; `req link RLTO:REQ-012 Units.Unit`) | accepted; `RLTO:Tenant` (no requirement ID) is `import.not_importable` |
| the glossary checks | an imported term or synonym satisfies `glossary.missing_term`, and only that: an imported term's `forbidden` words are not applied here |
| an entity's `aggregate:`, a transition's event, a step's aggregate and events, a failure's or interruption's event, an instance's object, a relation's `to:` | `import.not_importable`: behaviour and aggregates stay in the project that owns them. Every command, `apply` included, refuses to write one anew (`import.not_importable`, exit 2; some refuse it earlier, as `machine.bad_event`); one written by hand is never resolved to the imported element. A context map across projects (relations) is later |
| machines, states, transitions, rules, flows, steps | not importable: nothing can name them |

`import.not_importable` is an error, semantic. A qualifier that names no
declared import is `import.unknown` (error, semantic). A qualified name
into a loaded import that holds no such element is the usual problem
(`model.unknown_type`, `req.unknown`).

### References to an unloaded import

References to an unloaded import (any of its load problems,
`import.unavailable` included) are not reported one by one: the import's
own problem stands for them, as `model.schema_unchecked` does for schema
mappings, and expressions that read into its types are typed `dyn` (not
checked) until it loads.

### No transitive imports

An imported project's own `imports:` are never
followed (so A importing B importing A is fine: each reads only the
other's own elements, and there is no loop to detect). What this project
**inlines** (the imported value objects it embeds, and what they embed
within their own project) must resolve there, or its schema would accept
anything: a field there that names one of the import's own imports is
`import.transitive` (an error), and one whose type does not parse or
resolve is `import.broken` (an error), both at the local field that embeds
it. An import whose project declares imports of its own, none of them
needed here, is one `import.transitive` warning. A source whose URL has a
credential-like query parameter is `source.url_token` (warning) here too
when this project's generated files carry it: a source of an inlined
element, or of an imported requirement an inlined object links or a local
object links (`RLTO:REQ-012`).

### Expressions over imported fields

Expressions read an embedded imported value object's fields like a
local one's: rules, guards and effects type-check against them (an
expression type named `RLTO:Leasing.Money`), `rule test` and the
simulations bind payloads to them. Imported rules never run here.

### `meta.refs`

`meta.refs` records a qualified name's element by its own URI
(`RLTO:Leasing.Money: df://gov.chicago.mcc.rlto/leasing/Money#01JD…`;
`RLTO:REQ-012: df://gov.chicago.mcc.rlto/requirements/REQ-012`), keyed by
the name as written. Its fragment is looked up only in that import: a
rename there still resolves here and warns `meta.stale_name` (`fmt` and
`apply` rewrite the local reference, as for a hand rename); a fragment
that is not there is `meta.dangling`, and the name resolves by name.
### An entry whose import is declared but not loaded

An entry whose import is declared but not loaded is kept as it is on
every write, so a write on a machine (or in a browser) that cannot read
the import never strips identities; an entry for an import no longer
declared goes, as for any name that does not resolve.

### Local terms holding a colon

`term.reserved_colon` is an **error,
semantic**, when the part before the term's first colon is an import's
name, ignoring case (`RLTO:Tenant` in a project that imports `RLTO`), and
a warning otherwise. Semantic, so it never blocks writes, but no command
creates such a term or renames one to it (`term.reserved_colon`, exit 2;
`apply` included). On the command line `RLTO:Tenant` names the local term
when the import does not hold `Tenant` (so a hand-written one can be
renamed away), the imported one when only it does, and is ambiguous
(exit 2) when both do. A write command that has not loaded the import
(nothing in the model names it) takes the local term.

## Read-only, always

- **The read commands** resolve qualified names (`refs.go`'s
  `resolveRead`): `object show`, `term show`, `req show` and `context show`
  show an imported element, marked `import: RLTO` (read from its own
  project; no problems or source: its project's `validate` has them), and
  `export --import RLTO` (`model_get` with `import`) returns the imported
  project's own export, read-only, for an agent to see what it may name.
  A reference into an import that does not load fails with that import's
  problem (exit 3); one into a loaded import that holds nothing of the
  name is `model.not_found` (exit 3); one that is both a local and an
  imported element is `model.ambiguous` (exit 2).
- **Every other command** refuses an imported element: `rm`, `rename`,
  the edit commands, `source add|set|clear`, `schema map|unmap`
  (`import.read_only`, exit 2, before anything is written).
- **Writing a qualified name** as a value (`object field add Units.Unit
  rent RLTO:Leasing.Money`, `req link RLTO:REQ-012 Units.Unit`, an apply
  document) is an ordinary local edit, but never unchecked: a name not
  there before into an import the project does not declare is refused
  (`import.unknown`, exit 3), and one into an import that does not load
  here is refused with its problem (`import.unavailable`, exit 3). A name
  into a loaded import that holds no such element is written, as an
  unknown local type is (validation reports it). `req unlink` of an
  imported link needs no load.
- **Removing or renaming local elements** never touches imports, and a
  local element never shadows an imported one: their names differ by the
  qualifier.
- **The import commands** (CLI only; MCP has no new tool, by the tool
  policy: `model_apply` sets `imports:`, `model_get` reads them and an
  import's project):
  - `import list` (read-only): each import with its path, namespace, pin,
    current fingerprint and state (`loaded`, `changed`, or the code of
    the problem that keeps it from loading), its `status` for the front
    ends and its `uses` (*The TUI and the playground*, below); it loads
    every import.
  - `import add NAME --path P --namespace N [--pin] [--if-not-exists]`
    adds one (a load problem comes back as a problem; the entry is
    written); `--pin` needs it to load.
  - `import rm NAME [--yes]` (destructive): the elements that still name
    the import are listed in `also_refs` as `broken`, and without `--yes`
    it is `confirm.required` (exit 2) when there are any; after it, they
    are `import.unknown`.
  - `import pin NAME|--all` writes the current fingerprints; an import
    that does not load is refused with its problem (exit 3).
  All four write only `domainforge.yaml`'s `imports:`, through `edit`.
- **`apply` and `export`.** `export` writes `imports:` as written, after
  `meta:`, and never imported elements (the document names them by
  qualified name, as the files do). In an apply document `imports:` is
  matched by name: absent or null keeps the project's; a present entry
  adds an import (it needs `path` and `namespace`) or updates that entry
  (a changed path or namespace drops what was loaded); an import the list
  leaves out is kept, with an `apply.not_in_document` info problem (removing
  one is `import rm`, which confirms). A structural fault refuses the
  apply. So export → init → apply reproduces the imports, and a second
  apply changes nothing.
- **`project duplicate`** copies `imports:` as written (a relative path
  from the copy's directory may now name another place, which the checks
  report); `init --template` writes none; a zip export carries `imports:`
  as written and none of the imported files. **`project delete`** removes
  `imports:` with the other model sections and never anything of an
  import.

## Loading, fingerprints and caps

- **When.** Every operation that loads the project loads the imports its
  model names (field types, requirement links, `meta.refs` keys), once,
  shared by `edit`'s before and after validation; an edit that writes a
  name into another import loads that one too. The read commands load
  the import a reference names, even one nothing names yet; `import list`
  loads every entry and `import add` the new one, so each can be checked;
  `validate` and the other commands load only the imports the model names
  (an entry's shape is always checked). An import nothing names is not
  read (its terms then do not count for `glossary.missing_term`, and its
  load problem shows in `import list`, not in `validate`). A failure to load one never fails an
  operation: it is that import's problem, and its references stay
  unresolved. Nothing is cached across operations (a long-lived session,
  the TUI or MCP, may later keep an import keyed by its directory and a
  listing stamp).
- **Caps.** All the imports one operation reads together (across its
  loads), each file or directory counted once (listed or opened): at most
  10 000 files and directories and 256 MiB (the playground's caps for one
  project); the import that crosses them is `import.too_large` (error,
  semantic) and stays unloaded. Each file is parsed with the project
  files' limits (no collection aliases, sizes).
- **The fingerprint** (`model.ImportFingerprint`) covers what this project
  reads of the import: SHA-256 over one line per input, sorted by name
  (bytes), `<name>` NUL `<hex SHA-256 of its bytes>` LF, where the inputs
  are each model file read but `domainforge.yaml` (by its slash path:
  `glossary.yaml`, `contexts/leasing/objects/money.yaml`) and one entry
  `domainforge.yaml#model`, whose bytes are the lines `project.name=`,
  `project.namespace=`, `project.schemaorg_version=`, `meta.uri=`,
  `layout.glossary=`, `layout.requirements=`, `sources.base=`, each with
  its value quoted as Go's `%q` writes it, and LF. Its `imports:`, `gen:`
  and tool config are not in it, so two projects that import each other
  can both pin, and the import's generator settings never change it. It
  is not `bundle.Fingerprint` (which hashes every file, `gen/`
  included). Written `sha256:<64 hex>`.
- **Stale pins.** When `pin` is given and the fingerprint differs,
  the edits and `validate --report` warn `import.changed` with both fingerprints
  (hint `domainforge import pin NAME`) and go on with the files as they
  are; `validate` makes it an error (exit 1), and a real `gen`
  run, `gen run --check` and `gen check` refuse with `gen.blocked`
  (below). Without `pin` the import follows its files.

## Validate and generation

The codes; a load problem is at the import's entry in `domainforge.yaml`
(its line, `import NAME`), a reference's at the element that writes it:

| Code | Severity | Kind | Check |
|---|---|---|---|
| `import.not_allowed` | error | semantic | the path is outside every `import_roots` directory, passes a symbolic link, or cannot be checked for one |
| `import.not_found` | error | semantic | no directory at the path, or no `domainforge.yaml` with a `project:` in it |
| `import.unreadable` | error | semantic | a model file of the import is a link or does not parse, or the imported model has a structural problem |
| `import.namespace_mismatch` | error | semantic | the imported project's namespace is not the entry's |
| `import.self` | error | semantic | the import is this project (its directory, or its namespace) |
| `import.duplicate` | error | semantic | two imports of one directory or one namespace |
| `import.too_large` | error | semantic | the imports one operation reads are over their caps |
| `import.unknown` | error | semantic | a qualifier names no declared import |
| `import.not_importable` | error | semantic | a qualified name where it may not stand, or an embedded imported object that is not a value object |
| `import.broken` | error | semantic | an imported object this project inlines has a field whose type does not parse or resolve in its project |
| `import.transitive` | error / warning | semantic | an object this project inlines names one of its project's own imports (error); an import whose project has imports of its own, none needed here (warning) |
| `import.changed` | warning | | the import's fingerprint is not its `pin` (an error under `validate`, a warning under `validate --report`) |
| `import.unavailable` | warning | | imports cannot be read here (no `Deps.Imports`: the browser) |
| `import.read_only` | (command) | | exit 2: a command would change an imported element |

### Generation of imports

Generation ([generation.md](generation.md#imports)) inlines what this
project embeds, in both schema targets, with **this project's settings**
(`decimal`, `ids`, `strict_responses`, `source_keys`): a JSON Schema file
carries each imported value object it embeds (and their closure) under
`$defs` (`"$ref": "#/$defs/RLTOMoney"`); OpenAPI puts them in
`components.schemas` after the project's own (`RLTOMoney`,
`RLTOMoneyPatch`); each is marked `x-domainforge-import` (the import's
name and namespace, the object, the fingerprint). A `ref` to an imported
object is the imported identity field's own type (never this project's
`ids` format) with `x-domainforge-ref: RLTO:Leasing.RentalAgreement`.
TLA+ reads an embedded imported object's fields like a local one's
(`D_RLTO_Leasing_Money`); the docs target names imported elements as text.
Nothing of the imported project is regenerated. A real run, `gen diff
--check` and `gen check` refuse with `gen.blocked` while an import named
here does not load (`import.unavailable` included) or is not its pin
(`import.changed`); when any error blocking it is an `import.*` one, the check reports
`gen.blocked` alone (naming it), never `gen.out_of_date` for output a
machine without the import would give.
`gen/.manifest` records the fingerprint of each import the run read.

### What is published

Inlining copies the imported value objects'
descriptions, constraints, rules (as `x-domainforge-rules`, their
requirement links qualified), lifecycles and sources (by this project's
`source_keys`, paths rebased to this project's source base or left out)
into this project's generated files. Import only what may be published
with this project's API documents.

### Later: an external `$ref`

An opt-in external `$ref` to the imported project's published
schema by its `$id` (it would read and fingerprint the import's
`jsonschema` `base_uri`, `decimal` and `ids` settings and refuse a
mismatch with this project's, so the two documents never disagree on a
type).

### The browser

A project in the browser's own storage (OPFS) has no `Deps.Imports`:
every import is unloaded with `import.unavailable`, references to it are
not errors, `meta.refs` entries are kept, writes of new qualified names
are refused and real generation refuses. A project on disk served by
`domainforge serve --project` reads its imports as natively: the page
sends only the entry's path, and serve answers only a path that an
`imports:` entry of the served project's own `domainforge.yaml` (read from
disk at the call) names exactly as written, so the page can never choose
a directory of its own; serve resolves it from the served directory
with `store.Imports` under the serving user's `import_roots` (as
`config.Load` resolved them when serve started; a served project's
`domainforge.yaml` that sets it is a config error there, as natively, and
never widens them), and returns the import's model files only
(`domainforge.yaml`, the glossary and requirements, `contexts/`) through
the files API's walk: no link followed, dot entries never read. Pin drift
is `import.changed` as natively; imported terms, refs and embedded types
resolve as natively. The differences: a dot file in an
import is never read; one import's tree has the disk project's caps
(10 000 entries, 64 MiB, 16 MiB a file; `import.too_large` over them)
rather than a share of 256 MiB; and `import add` (or `apply`) of a new
entry, which loads it before it is written, sees it `import.not_allowed`
for that one command ([playground.md, Imports](playground.md#a-disk-projects-imports)). Later, an import there may name only a
sibling OPFS project, `path: ../<name>` with one `..` and a valid project
name (all OPFS projects on the origin are the user's own), read
consistently (`consistent` in `worker-lock.js`) without taking its lock, under
the same caps; any other path is `import.not_allowed`.

### The TUI and the playground

Both front ends show imports read-only, from `import list`, whose
result carries for each import a `status` for them (`ok`, `changed`: not
its pin, `not_allowed`, `missing`: `import.not_found`, `unloaded`:
`import.unavailable`, or `error` for any other problem, `state` naming
its code) and its `uses`: the imported names this project writes (a
field's type, embedded or by `ref`, and requirement links), each with the
local element that writes it. The TUI's is Projects' Imports tab for the
open project ([tui.md](tui.md#projects)); the playground's is Projects'
Imports tab and the Simplified More sheet ([playground.md](playground.md#imports)),
where an OPFS project's imports are unloaded and a disk project's load. Each shows the entry's path as written,
never a resolved one. Both mark imported names (`⇲` and the import) where
they draw them (field types, requirement links), syntactically from the
snapshot, and no verb acts on an imported element; `import add|rm|pin`
stay on the command line. `import list` carries each loaded import's
terms (`terms`: name, qualified name, definition and synonyms, the first
500 by name; `term_count` the total), and both front ends list them in
the Language panel below the local terms, marked `⇲ NAME`, read-only and
never rows (no cursor, no verb): the TUI's from the session's `import
list` read (`Model.imp`, read once per snapshot while Domain shows and
Deps can read imports), the playground's for a disk project
([playground.md, Marks](playground.md#imports)). The local glossary never
holds them; they are the ones that satisfy `glossary.missing_term`.

