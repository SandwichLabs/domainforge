# Project format

The spec of a DomainForge project: the files and their sections, identity
and references, `apply` and `export`, the commands and what every edit
guarantees ([Edits](#edits)), and validation. Two parts have their own
pages: machines, rules, exact decimals and flows
([project-behaviour.md](project-behaviour.md)), and imports of other
projects ([project-federation.md](project-federation.md)).
`internal/model` implements it (its internals:
[model-internals.md](model-internals.md)); generation from it is specified in
[generation.md](generation.md). `examples/checkout/` is a project in this
layout. Identity and references live in a reserved `meta:` section as URIs
that carry the name (below), `apply` adds and updates, noting the
elements a whole document would delete (info), and model files are machine-formatted (see
[Formatting](#formatting)).

A DomainForge project is a plain directory of YAML files that diffs cleanly in
git. The CLI, MCP server, TUI and browser playground all read and write the
same files through `core.Files`: `os.Root` natively, OPFS in the browser. The
parser is plain Go and builds for `js`.

- [Layout](#layout)
- [System metadata (`meta:`)](#system-metadata-meta)
- [domainforge.yaml](#domainforgeyaml)
- [context.yaml](#contextyaml)
- [Objects](#objects)
- [Machines, rules and flows](#machines-rules-and-flows)
- [glossary.yaml](#glossaryyaml)
- [requirements.yaml](#requirementsyaml)
- [Sharded glossary and requirements](#sharded-glossary-and-requirements)
- [Sources (citations and code locations)](#sources-citations-and-code-locations)
- [Federation: imports](#federation-imports)
- [Formatting](#formatting)
- [apply and export](#apply-and-export)
- [Finding the project](#finding-the-project)
- [Commands](#commands)
  - [Templates](#templates)
  - [Write results](#write-results)
- [Edit commands](#edit-commands)
  - [One spelling per action](#one-spelling-per-action)
  - [Edits](#edits)
  - [schema suggest](#schema-suggest)
- [validate](#validate)
  - [Hints](#hints)
- [Generation](#generation)
- [The checkout example](#the-checkout-example)

## Layout

```
spec/                          the project root (any directory)
  domainforge.yaml             project settings, plus optional tool config
  glossary.yaml                ubiquitous language: every term
  requirements.yaml            every requirement
  contexts/
    ordering/
      context.yaml             the bounded context and its relationships
      objects/
        order.yaml             one object per file, with its machines and rules
        order-line.yaml
        money.yaml
      flows/
        place-order.yaml       one flow per file
    payments/
      context.yaml
      objects/…
  gen/                         generated, read-only (see Generation)
    openapi.yaml
    schemas/Order.json …
    .manifest
```

- **One object per file**, so a change to one object is a change to one file.
  An object's state machines and rules are part of it and live in its file;
  a context's flows live one per file under `flows/`. Terms and
  requirements are short, so each kind lives in one file by default
  (`glossary.yaml`, `requirements.yaml`); a large project may declare
  either kind a directory of files instead (`glossary/`, `requirements/`:
  [Sharded glossary and requirements](#sharded-glossary-and-requirements)).
- **Directory and file names come from names**, in kebab-case (`OrderLine`
  becomes `order-line.yaml`). Renaming an object renames its file.
- **Contexts and objects are read in directory order** (sorted file names),
  so the order of contexts and of objects within one is alphabetical by
  file, not the order they were written in an `apply` document.
- **`glossary` and `requirements` are reserved.** They are URI path
  segments, so no context may be named either (in any case, after
  kebab-casing): reading or creating one is a `model.reserved_name` error.
  At the project root, `glossary/` and `requirements/` are reserved too,
  for the directory layout: no `gen:` output may lie in them.
- **Context, object and field names are identifiers**: an ASCII letter,
  then ASCII letters, digits or underscores. They appear in field types,
  become JSON property names and give file names (kebab-case is ASCII-only).
  A write refuses any other name (`model.bad_name`). Objects may not be
  named after a primitive type, `ref` or `list` (`model.reserved_name`).
  Term names are free text.
- **Names are at most 128 bytes**: every context, object, field, machine,
  state, flow and step name, glossary term, rule and requirement ID, and
  each dot-separated part of a name that refers to one (a transition's
  states, event and command, a relation, an aggregate, a step's aggregate
  and events). Names give file names, kebab-cased (up to 5/3 as
  long) with `.yaml` and a temporary write's suffix, and file systems cap a
  file name at 255 bytes. A longer name is `model.bad_name`; a write
  refuses it before any other work.
- **What people write is names only.** Types, references, relations and
  aggregates name things (`ref Customer`). Identity is kept out of the way, in
  the reserved `meta:` section at the end of each file (see
  [System metadata](#system-metadata-meta)).

## System metadata (`meta:`)

"The next write" below means a write of the file concerned: `fmt` and
`apply` write every file that needs it; an edit command writes only the
files its own change touches and leaves the rest to `fmt`
(`model.pending_fmt`; see [Edit commands](#edit-commands)).

Every file except the requirements file (`requirements.yaml`, or each
file of `requirements/`) ends with a `meta:` section that
DomainForge writes and people leave alone. It holds a URI for each element in the file and for each element
the file refers to.

```
df://<namespace>/<context>/<Object>[/<field>]#<ULID>
df://com.example.checkout/ordering/Order#01JDZK4N8P6Y0QH3W2V7XRMB5C
df://com.example.checkout/ordering/Order/customer#01JDZK4N8QF2M1C9T6B0S5HJXA
df://com.example.checkout/glossary/Order#01JDZK4NA1…
df://com.example.checkout/requirements/REQ-001
```

- **The context segment is the directory name** (`ordering` for
  `Ordering`); object, field and term segments are names as written,
  percent-escaped where needed (`glossary/Line%20Item`).
- **The fragment is the identity.** It is a ULID, generated by `init`, the
  add commands, and `apply` for anything new. Requirements use their
  `REQ-nnn` ID instead, because people quote them.
- **The path is the name, as last written.** It makes the URI readable in
  diffs and logs, but it is a label: lookups go by the fragment.
- **`refs:` records what each name resolved to** when DomainForge last wrote
  the file. Keys are the names exactly as written (`Ordering.Order`), in the
  order they appear: an entity's `aggregate:`, then field types in field
  order, then `requirements:`. Names that did not resolve have no entry.
- **Object files also key `meta.machines` (each with its `uri`, `states`
  and `transitions`) and `meta.rules` by name**, and flow files `meta.steps`
  (see [Machines, rules and flows](#machines-rules-and-flows)).
- **`meta.fields` and `meta.terms` are keyed by name.** A field or term
  renamed by hand in an editor therefore gets a new ULID; a context or
  object keeps its ULID, because its own `meta.uri` is in its own file.
  Rename fields with `object field rename` to keep their identity.
- **The requirements file has no `meta:`** (nor does any file of
  `requirements/`). A requirement's `REQ-nnn` ID is already its identity,
  and its URI is derived from it.
- **A copied file keeps its source's fragments** until the next write:
  `validate` warns `meta.duplicate_id` on the copy (naming the element
  that keeps the identity, and both files), and the next write gives it
  (and its fields, machines and rules) new ULIDs. The original is the
  element whose own `meta.uri` path still names it (`invoice.yaml` still
  says `…/Order#…`), so it keeps its identity whatever the copy's file is
  called; when neither does (the original was renamed by hand too), it is
  the one still in the file that path names (`order.yaml` for `…/Order`),
  since a copy is a new file. When that does not decide it either, the
  first in directory order keeps it. This is a guess from the files, so
  whenever the two are in different files the warning's hint says how to
  choose the other (remove the `meta:` block from the file that kept it).
  File names match the URI whatever their case (`Order.yaml`). `validate`,
  `fmt` and every edit pick the same one.
- **A fragment that is not a ULID** (edited by hand) counts as no identity:
  `validate` warns `meta.bad_id` and the next write mints a new one.

```yaml
# contexts/ordering/objects/order.yaml
name: Order
kind: aggregate
fields:
  - name: customer
    type: ref Customer
  - name: lines
    type: list OrderLine
meta:                                   # written by DomainForge; do not edit
  uri: df://com.example.checkout/ordering/Order#01JDZK4N8P…
  fields:
    id: df://com.example.checkout/ordering/Order/id#01JDZK4N8Q…
    customer: df://com.example.checkout/ordering/Order/customer#01JDZK4N8Q…
    lines: df://com.example.checkout/ordering/Order/lines#01JDZK4N8R…
  refs:
    Customer: df://com.example.checkout/ordering/Customer#01JDZK4N9A…
    OrderLine: df://com.example.checkout/ordering/OrderLine#01JDZK4N9B…
```

**Renames.**
- `object rename` and `object field rename` (and `rename`) keep the ULID. They rewrite the name
  everywhere it appears, both in references and in the paths of `meta:`
  URIs.
- A rename made by hand in an editor still resolves. Suppose a person renames
  `Customer` to `Client` in `customer.yaml`. `order.yaml` still says
  `ref Customer`, but its `meta.refs.Customer` fragment is Client's ULID, so
  the reference resolves to Client.
- In that case `validate` warns `meta.stale_name` and offers the fix, and
  `apply` or `fmt` rewrites `ref Customer` to `ref Client`
  (`model.RewriteStaleNames`). A plain save does not rewrite names; it
  refreshes `meta:` and moves a renamed object's file.
- A `meta.refs` fragment that matches no element is `meta.dangling`; the
  name is resolved instead.
- A name with no `meta:` entry, such as a field typed by hand, is resolved by
  name and gets a new ULID on the next write.

**Merges.** Two branches that each add an element produce two different
ULIDs, so their `meta:` lines never collide. A conflict in `meta:` means both
branches changed the same element.

## domainforge.yaml

```yaml
project:
  name: Checkout
  namespace: com.example.checkout     # the URI authority; used by generators
  schemaorg_version: "30.1"           # pins the database used for mapping
meta:
  uri: df://com.example.checkout#01JD…
# Optional tool config (embed.url and so on) can follow, as today.
```

Only `project:`, `meta:`, `gen:` (the generators' settings; see
[Generation](#generation)), `layout:`, `sources:` and `imports:`
([Federation](#federation-imports)) are model data. Other keys are the existing
config layer (`config.Load` already reads this file). Changing
`namespace` rewrites every URI's authority; the fragments stay.

DomainForge edits this file in place, through its YAML node tree. It
changes only the values under `project:` and `meta:` (inserting `meta:`
right after `project:` when it is missing) and a `gen:` target's
`enabled` (`gen enable`, `gen disable`), `output` and `settings` keys
(`gen set`, `gen unset`), adding `gen:`, the target's entry and its
`settings:` when missing and removing a `settings:`, entry or `gen:` that
an unset leaves empty (an entry holding only an `enabled` equal to the
target's default counts as empty, after any of the four commands:
[generation.md, Output and settings](generation.md#output-and-settings)); it keeps every other key and comment, including
comments on the values it changes, and the comments of a key it removes
(above it, on its line, after it, and those that end the file after it)
move to the next key, else to the end of the key before it. When nothing has
changed, the file is not written at all; when one has, the rest of the file
is re-encoded, so blank lines and odd indentation are normalised, CRLF
line endings become LF and a byte order mark is dropped (any write of
this file, `gen enable` and `gen set` included). Unknown
keys under `project:`, `meta:` or a `gen:` target are a
`model.parse_error`; other top-level keys are not the model's business.

## context.yaml

```yaml
name: Ordering
description: Taking and tracking customer orders.
relations:
  - to: Payments                       # a context name
    kind: customer_supplier            # see below
    role: downstream                   # this context's side
    note: Ordering asks Payments to charge an order.
meta:
  uri: df://com.example.checkout/ordering#01JD…
  refs:
    Payments: df://com.example.checkout/payments#01JD…
```

Relationship kinds: `customer_supplier`, `conformist`,
`anticorruption_layer`, `shared_kernel`, `open_host`, `published_language`,
`partnership`, `separate_ways`. `role` is optional, `upstream` or
`downstream`, and is this context's side: in `customer_supplier` the
downstream side is the customer. Symmetric kinds (`shared_kernel`,
`partnership`, `separate_ways`) need none. Declaring the relation on the
other context too is optional; when both do, the kinds must agree and the
roles be complementary (`model.relation_mismatch` otherwise).

## Objects

```yaml
name: Order
kind: aggregate          # aggregate | entity | value_object | event | service
description: A customer's purchase of one or more products.
schema: schema:Order     # optional schema.org mapping
requirements: [REQ-001]
fields:
  - name: id
    type: uuid
    identity: true
  - name: customer
    type: ref Customer             # holds a Customer's identity, not a copy
    schema: schema:customer
  - name: lines
    type: list OrderLine           # entities or value objects it owns
    required: true
  - name: total
    type: Money
    custom: true                   # deliberately unmapped (see Mappings)
  - name: placedAt
    type: datetime
meta:
  uri: df://com.example.checkout/ordering/Order#01JD…
  fields: {id: …, customer: …, lines: …, total: …, placedAt: …}
  refs: {Customer: …, OrderLine: …, Money: …, REQ-001: …}
```

- **Keys, in the order they are written:** `name`, `kind`, `aggregate`,
  `description`, `schema`, `requirements`, `sources`, `fields`, `machines`,
  `rules`, `meta`. Each field: `name`, `type`, `required`, `identity`,
  `description`, `schema`, `custom`, `enum`, `min`, `max`, `scale`,
  `min_length`, `max_length`, `pattern`, `format`, `sources`. False booleans and empty
  values are left out (`sources`: [Sources](#sources-citations-and-code-locations)).
- **Kinds:** `aggregate` (root), `entity` (needs `aggregate: <name>`, the
  aggregate it belongs to, in the same context), `value_object`, `event`
  and `service`.
- **Field types:**
  - primitives: `string`, `text`, `integer`, `number`, `decimal`, `boolean`,
    `date`, `datetime`, `duration`, `uuid`, `uri`, `email`;
  - another object by name, which embeds it (value objects, or the
    aggregate's own entities);
  - `ref X`, which holds X by ID;
  - `list T`, for a list of any of these (`list ref Order` too, but not
    `ref list Order`).
- **Field options:** `required`, `identity`, `description`, `schema` (a
  schema.org property), `custom: true` (deliberately unmapped), `enum: [..]`,
  `scale` (a decimal's places, [Exact decimals](project-behaviour.md#exact-decimals)), and the
  constraints `min`, `max`, `min_length`, `max_length`, `pattern`
  and `format` (see [Rules](project-behaviour.md#rules)); values of the ten defined
  [formats](project-behaviour.md#formats) (`uuid`, `uri`, `email`, `date`, ...) are checked against them.
- **Enum items are strings.** An `enum:` item is a YAML string:
  - A bare integer or float is read as its text (`enum: [1, 2.50]` is `"1"`
    and `"2.50"`, written back quoted). `yes`, `no`, `on` and `off` are
    strings already.
  - `null` (or `~`), a bool (`true`, `false`) and a list or mapping are
    refused at load, in an `apply` document and in an MCP `model_apply`, as
    `model.bad_value` naming the file, the line, the field and the item's
    place in the list, with a hint to quote it (`"null"`); an explicit
    `!!bool` tag is told to be removed, since quoting does not help. The
    exit code is 1, as for any problem found in a document.
  - An empty value (`""`) and a duplicate are `model.invalid` (structural):
    the project still loads, so it can be repaired, and `validate` reports
    each. Every write is refused while one is present, whatever it
    changes (`BlocksWrite` counts the existing problem), not only an enum
    write. The repairs that work: `object field edit --enum a,b` with a
    clean list, `apply` (MCP `model_apply`) with a new list, `object field rm`,
    or the playground's Enum box. `--enum ''` still clears the list: that is
    the flag, not a value.
  - A duplicate is compared by the value the field's type reads it as, not
    its text: `1.0` and `1.00` on a `decimal`, `7` and `07` on an `integer`,
    one instant written two ways on a `datetime`. A value that does not read
    as the type (its own `rule.bad_constraint` warning) is compared as text.
  - The null rule holds for every other list of strings the files read:
    `synonyms`, `forbidden`, `acceptance`, `requirements`, a transition's
    `actions`, a flow's `instances`, `holds` and `releases`, and the same
    lists in a document. A null item is `model.bad_value` there too, since a
    blank name or reference is never meant. Only an enum also refuses a bool,
    because only its items are values a payload is compared with; elsewhere
    `true` is the text `true`.
- **Unmapped fields are fine.** `validate` never flags them.

References are written as names and resolved through `meta.refs` (see
[System metadata](#system-metadata-meta)). An unqualified name resolves in
the object's own context only; cross-context references use `Context.Name`
(`ref Payments.Payment`). Because an unqualified name is context-local, a
`meta.refs` fragment that points into another context does not override it:
if the name exists in the object's own context, that element wins (this is
what a copied context looks like) and the next write corrects the entry.
Only when the name does not exist locally does the fragment decide (a hand
rename). An entity's `aggregate:` must name an aggregate in its own context;
anything else is `ddd.entity_without_aggregate`.

## Machines, rules and flows

Behaviour beside the structure (machines, rules, exact decimals, flows and
their simulation) has its own page,
[project-behaviour.md](project-behaviour.md): [Where things live, and
why](project-behaviour.md#where-things-live-and-why),
[Machines](project-behaviour.md#machines) (and their
[Effects](project-behaviour.md#effects)),
[Rules](project-behaviour.md#rules), [Exact
decimals](project-behaviour.md#exact-decimals), [Rule
kinds](project-behaviour.md#rule-kinds),
[Flows](project-behaviour.md#flows) ([Instances and
interruptions](project-behaviour.md#instances-and-interruptions),
[Locks](project-behaviour.md#locks-holds-and-releases)), [What a flow
means](project-behaviour.md#what-a-flow-means), [Identity, URIs and
references](project-behaviour.md#identity-uris-and-references) of
behaviour elements, and [Analysis and
simulation](project-behaviour.md#analysis-and-simulation).

## glossary.yaml

```yaml
terms:
  - name: Order
    definition: A customer's request to buy one or more products.
    synonyms: [Purchase]
    forbidden: [Basket]       # flagged when used as an object or field name
    sources:                  # optional: where the term comes from
      - ref: MCC § 13-72-010
        url: https://example.org/mcc/13-72-010
meta:
  terms:
    Order: df://com.example.checkout/glossary/Order#01JD…
```

A term's keys, in order: `name`, `definition`, `synonyms`, `forbidden`,
`sources`. (The URL is illustrative.)

## requirements.yaml

```yaml
requirements:
  - id: REQ-001               # human IDs; `req add` takes the next number
    external_id: MCC-13-72-065-A   # optional: the ID another system quotes
    title: Place an order
    status: accepted          # draft | accepted | done | dropped
    body: When a customer checks out, the system shall create an order …
    acceptance:
      - The order total equals the sum of its lines.
    sources:
      - ref: MCC § 13-72-065(A)
```

Requirements use `REQ-nnn` IDs (three or more digits) instead of ULIDs,
because people quote them. The file has no `meta:` section. A
requirement's keys, in order: `id`, `external_id`, `title`, `status`,
`body`, `acceptance`, `sources`.

**External IDs.** A requirement may carry an `external_id`: the
identifier a tracker, a statute or a standard gives it (`MCC-13-72-065-A`,
`JIRA-1234`, `ISO27001:2022-A.9`), so people and tools that quote that
system find it. It is a label, not the identity:

- **`REQ-nnn` stays mandatory and stays the identity.** The URI
  (`/requirements/REQ-001`), `meta.refs` entries and every link
  (`requirements:` on objects, rules and flows) use the `REQ-nnn` ID; a
  link written as an external ID is `req.unknown`, as any unknown ID is.
  A configurable prefix (`MCC-nnn` instead of `REQ-nnn`) is not offered:
  the ID's shape is what URIs, `req add`'s numbering and reference
  resolution key on, and `external_id` already carries the outside name.
- **Shape.** Optional text, 1 to 128 bytes, one line: no control
  characters, line breaks or Unicode format characters
  (`model.HiddenRune`), no white space at either end, not starting with
  `-` (it would read as a flag). It may not have the shape of a `REQ-nnn`
  ID (any case: `req-012` too), of a rule ID (`R-nnn`, any case), of an
  identifier, a colon and a `REQ-nnn` ID (`RLTO:REQ-012`, an
  imported requirement: [Federation](#federation-imports)),
  or start with `df:`, so a reference never means two things. Other
  colons are fine. Any of these is `model.invalid` (structural: a write
  refuses it; from the commands, `model.bad_value`, exit 2). Absent and
  empty are the same (no external ID).
- **Unique in the project, ignoring case** (across every shard), compared
  by `strings.ToLower` (`model.FoldExternalID`) in validate, the commands
  and the lookup alike: not Unicode case folding, so `ſ1` is not `s1`. `req add --external-id` and `req edit
  --external-id` refuse one another requirement has (`model.exists`,
  exit 5). `apply` checks the model it would write, after every change of
  the document (two requirements may swap their external IDs in one
  document), and refuses only a duplicate the document makes (exit 1,
  `model.exists`): a duplicate the project already has and the document
  leaves as it is is never refused. Two requirements with one external ID
  in the files (a hand edit, a merge) are `req.duplicate_external_id`
  (error, semantic: writes go ahead, so the edit that fixes it can be
  made), on each but the first.
- **On the command line** the requirement commands (`req
  show|edit|link|unlink|rm`, `rule link|unlink`) accept an external ID
  where they take a requirement. A reference is read in this order: the
  `REQ-nnn` shape, then a meta URI (`df://…`), then an external ID
  (ignoring case); the shapes above keep these apart. A command that
  writes a link always writes the `REQ-nnn` ID it resolved. The root `rm`
  and `rename`, which take any kind, do not (a name there could be an
  object, a term and an external ID at once): they take the `REQ-nnn` ID
  or the meta URI.
- **Output.** `req list` and `req show` include `external_id` (left out of
  JSON when empty); `export`, `apply` and `model_get` carry it like
  `title`. Over MCP there is no new tool: `model_apply` sets it and
  `model_get` returns it. `--if-not-exists` on `req add` still matches by
  title.
- **Generated output**: `x-domainforge-requirements`
  ([generation.md](generation.md#sources)) carries it for requirements an
  emitted object or rule links; a rule's `requirements` stay `REQ-nnn`
  strings.

## Sharded glossary and requirements

A project keeps its terms either in `glossary.yaml` (the default, what
`init` writes) or in a `glossary/` directory of files, and its
requirements either in `requirements.yaml` or in `requirements/`. **The
layout is declared, never inferred**, in `domainforge.yaml`:

```yaml
layout:
  glossary: dir            # dir | file (default file)
  requirements: file
```

`layout:` is model data read strictly (an unknown key, or a value other
than `dir` or `file`, is a `model.parse_error`), not a user-only key: a
project file says how its own files are laid out. DomainForge never
writes it; you change it by hand. With `file` only the single file is
read and the directory is never read; with `dir` only the directory is
read and the single file is never read (another tool's `requirements/`
directory beside `requirements.yaml` stays harmless). The two kinds
choose independently. Each file of a directory is a **shard**, with
exactly the shape of the single file (`terms:` and `meta.terms`;
`requirements:`, no `meta:`), so the migration is: move the file into the
directory, then declare `dir`.

```
spec/
  glossary/
    condominiums.yaml          terms:, meta.terms (the shape of glossary.yaml)
    landlord-tenant.yaml
```

- **What is a shard.** A file directly in the directory whose name is
  lower-case ASCII letters, digits and hyphens, starting with a letter or
  digit, at most 64 bytes before `.yaml` (`condominiums.yaml`), and not a
  Windows device name (`con`, `prn`, `aux`, `nul`, `com1`–`com9`,
  `lpt1`–`lpt9`: such a file cannot exist on Windows). Its name
  is that base name (`condominiums`). How files are assigned is the
  project's choice (per context, per chapter, per team): DomainForge gives
  a shard no meaning beyond holding its elements. A file there that ends
  in `.yaml` or `.yml` in any case but is not a shard name (`Condos.yaml`,
  `terms.yml`, `X.YAML`) is `model.layout_bad_name` (error: it is not
  read, so its contents are not in the model; rename it). Any other entry
  (a `README.md`, a subdirectory, a name starting with `.`) is
  `model.layout_ignored` (info) and not read. At most 1024 shards per
  directory: more is `model.too_large` (structural: the project does not
  load), counted from the listing before any is read.
- **Links.** A shard that is a symbolic link, and a shard directory that
  is one, is `model.invalid` (structural: a write refuses it), checked
  through `model.Lstat` and `model.LinkAlong`; DomainForge never writes
  through a link here.
- **Merging.** The kind's elements are the shards' in name order, then
  each shard's in file order: that is the order everywhere (`term list`,
  `export`). Two terms with one name, or two requirements with one ID, in
  one shard or two, are `model.duplicate_name` (structural), located at
  each file; `req add` takes one more than the highest `REQ-nnn` in any
  shard. `meta.terms` is merged across the shards: a term's URI is its own
  shard's entry for its name, else another shard's, so a term moved to
  another shard by hand without its `meta:` line keeps its identity.
- **Where elements are written.** Each element stays in the shard it was
  read from: a save, `fmt` and every edit write it back there, and never
  move an element between shards on their own. A removed element leaves
  its shard, and a shard left with no elements stays, written as `terms:
  []` (or `requirements: []`): only a person removes a file. A new element
  goes to the shard it names (`term add --shard NAME`, `req add --shard
  NAME`, `shard:` on the element in an `apply` document), else the
  document's top-level `shard:` (the default for its new terms and
  requirements), else the first shard by name; with no shard at all it
  goes to `default`, created. Each element placed by that fallback is
  reported once with `model.shard_default` (info), which names the shard
  chosen and lists every shard (empty ones too). A shard named is created
  when missing. In the `file` layout a `--shard` is `model.bad_value`
  (exit 2), and an apply document's `shard:` keys are `apply.shard_ignored`
  (warning, once per kind).
- **Moving between shards** is explicit: `term edit NAME --shard OTHER`,
  `req edit ID --shard OTHER`, or a present `shard:` on a matched element
  in an `apply` document. The element keeps its identity.
- **The write rules hold per file.** Each shard is a model file: written
  only when its bytes change, through a temporary file and a rename, and
  compared with the bytes it was loaded from: a shard changed or deleted
  since load is `model.conflict` (exit 5), and so is a shard a write would
  create that has appeared since (hand-added, copied, a `git pull`).
  Shard names are lower case, so a case-insensitive disk never holds two
  spellings of one.
- **No command splits or joins** for now. To split, move `glossary.yaml`
  to `glossary/<name>.yaml`, declare `layout: {glossary: dir}`, then move
  terms with `term edit --shard` (or one `apply` document with `shard:` on
  each). To join, move every term into one shard, move that file back to
  `glossary.yaml` and declare `file`.
- **Everything that knows the file names follows**: `element_ref.paths`
  and every problem's location name the shard; `project restore` accepts
  shard files only of a kind `domainforge.yaml` declares `dir` (on disk,
  and in the restore's own `domainforge.yaml` when it carries one), and
  never one at or under a symbolic link (`model.invalid`, exit 2); `project delete` removes the shards it loaded and then the
  directory when empty, and refuses (`project.foreign_files`) on any other
  file in a declared shard directory; `init` is unchanged (it writes the
  `file` layout); `project duplicate` copies `layout:` with `gen:`; `gen`
  refuses an output in `glossary/` or `requirements/` (`gen.bad_config`),
  while `gen/.manifest`'s own check is unchanged, so a manifest that lists
  a file there from before still reads (move that output with `gen set`
  before adopting the directory layout). The TUI's and the playground's
  forms get the shard field in part B.
- **`apply` and `export`.** In the `dir` layout `export` writes each term's
  and requirement's `shard: <name>` (after its other keys, before `meta:`)
  and, at the top, `shards: {glossary: [...], requirements: [...]}`: every
  shard name of each `dir` kind, empty ones too (a document's `shards:` is
  informational: `apply` reads and ignores it, but one that is not a
  mapping of `glossary` and `requirements` to lists of shard names is
  `model.bad_value`, exit 2, not a parse error). The `file` layout writes
  neither, so its documents are as before. In a document, `shard` on a new
  element names its shard (the rules above); on a matched element, a
  present `shard` moves it and an absent or null one keeps it; a `shard`
  that is not a shard name, on an element or at the top (even when no
  new element uses it), is `model.bad_value` (exit 2, nothing written). `init` then `apply` of an export reproduces a `dir` project's
  files once `layout:` is declared in the new project (`project duplicate`
  copies it), except shards that hold nothing.

## Sources (citations and code locations)

A model element may say where it comes from: a statute, a standard, a
ticket, a page of documentation, or a place in the code it was
reverse-engineered from. `sources:` is an optional list on:

| Element | Why |
|---|---|
| requirement | the clause or ticket it restates (`MCC § 13-72-065(A)`) |
| glossary term | where the definition comes from (a statute's definitions section) |
| context | the module, package, chapter or service it models |
| object | the class, table or document it models |
| field | the property, column or form field |
| machine | the status enum or workflow it models |
| transition | the handler, endpoint or clause that allows the move; the guard's origin |
| rule | the clause or the validation code it states |
| flow | the use case, runbook or procedure |
| step | the handler or clause behind one step |

Not on states (a state is a name in a machine: cite the machine or the
transitions into it), relations, rule cases, failure paths, instances or
interruptions (values without identity: cite their flow or step), nor the
project itself. Each can be added later without changing these files.

```yaml
rules:
  - id: R-003
    expression: daysAfterVacationPaid <= 7
    message: Relocation fees are paid within seven days of vacating.
    sources:
      - ref: MCC § 13-72-130(B)
        url: https://example.org/mcc/13-72-130
      - path: app/src/relocation/payout.service.ts
        line: 42
        symbol: PayoutService.schedule
        note: the seven-day check is in the scheduler, not the form
```

(The citations, URLs and paths in these examples are illustrative.)

- **Where the key goes** in each element's fixed key order: a context
  `name`, `description`, `sources`, `relations`; an object after
  `requirements`, before `fields`; a field last (after `format`); a
  machine after `description`, before `states`; a transition last (after
  `description`); a rule `id`, `severity`, `expression`, `message`,
  `requirements`, `sources`, `tests`; a flow `name`, `description`,
  `requirements`, `sources`, `instances`, `steps`, `interruptions`; a step
  `command`, `actor`, `aggregate`, `instance`, `instances`, `event`,
  `policy`, `sources`, `failures`; a term last; a requirement last (after
  `acceptance`). An empty list is not written, so a model without sources
  has the files it had.
- **A source** is a block mapping with `ref`, `path`, `line`, `symbol`,
  `url` and `note`, written in that order, empty values left out; at
  least one of `ref`, `path` and `url` (`source.empty`, error, semantic,
  otherwise):
  - `ref`: the citation as people quote it (`RFC 9457 §3.1`,
    `MCC § 13-72-065(A)`, `JIRA-1234`). One line, at most 512 bytes.
  - `path`: a file in a code base, relative to the project's **source
    base** (below), with `/` separators (`app/src/payout.service.ts`): a
    clean relative path (`model.CleanRelPath`: not absolute, no
    backslash, no empty, `.` or `..` segment), at most 1024 bytes;
    anything else is `source.bad_path` (error, semantic). DomainForge never
    opens, resolves or checks it against the disk: it is text that tools
    and `source list` compare.
  - `line`: an integer from 1 to 2^31−1, the line in `path`. Zero, a
    negative number, more, or a `line` without a `path` is
    `source.bad_line` (error, semantic); a value that is not an integer is
    a `model.parse_error`.
  - `symbol`: a name in the code (`PayoutService.schedule`), one line, at
    most 512 bytes; with or without a `path`.
  - `url`: an absolute `https` or `http` URL with a host, at most 2048
    bytes, no user information (`user:pass@`), no white space, control or
    format characters; anything else (`javascript:`, `file:`, `mailto:`,
    a relative URL) is `source.bad_url` (error, semantic). Only the two
    schemes, because sources are rendered as links (the TUI, the
    playground, generated documentation, every tool that reads
    `x-domainforge-sources`), and a link to another scheme can run code
    or open local files there; `http` stays because many official legal
    and government sites still serve it. **A URL is never fetched** by
    DomainForge. A query parameter whose name looks like a credential
    (`token`, `key`, `secret`, `signature`, `sig`, `password`, `auth`,
    `access_token`, `private_token`, ignoring case; read from the raw
    query split on `&` and `;`, so one that does not parse is scanned too)
    is `source.url_token`
    (warning): such a URL would carry the secret into the repository and
    every generated file.
  - `note`: prose, at most 4096 bytes; it may span lines, like a
    description.
  - `ref`, `path`, `symbol` and `url` may hold no control character, line
    break or format character (`model.HiddenRune`), `note` no control
    character but line breaks and tabs, and no field may be longer than
    its limit: either is `model.invalid` (structural: a write refuses it;
    from the commands, `model.too_large` or `model.bad_value`, exit 2), as
    an effect over its limits is. An unknown key in a source is a
    `model.parse_error` (reading is strict); a null value is the key left
    out. A source that is not a mapping (`sources: [MCC 13-72]`) is a
    `model.parse_error`: there is no shorthand.
- **At most 64 sources per element**: more is one `model.invalid`
  (structural) per element, and `model.too_large` (exit 2) from the
  commands.
- **The source base.** `path`s are relative to one directory, declared in
  `domainforge.yaml`:

  ```yaml
  sources:
    base: ..                 # default .: the project directory
  ```

  `base` is relative to the project directory, with `/` separators, made
  of `..` segments followed by names (`..`, `../..`, `../app`), clean
  otherwise, at most 1024 bytes; anything else (absolute, a backslash,
  `..` after a name, an empty or `.` segment) is `model.invalid`
  (structural). Natively, `source list` also refuses a base that leaves
  the git work tree holding the project (the nearest directory above it
  with a `.git`; the project directory itself when there is none):
  `source.bad_base` (exit 2). With no work tree at all, its message says
  that is why, and that the base must then be inside the project
  directory, or the project in a work tree that also holds the base
  ([contract.md, Project model](contract.md#project-model)); there is no
  hint. Nothing is ever read at the base; it says
  how to read the paths. `sources:` is model data read strictly (an
  unknown key is a `model.parse_error`), written only by hand, and copied
  by `project duplicate`.
- **Order and sameness.** A list in the order written, kept as written
  (no sorting). Two sources of one element equal in `ref`, `path`,
  `line`, `symbol` and `url` (compared exactly; `note` aside) are
  `source.duplicate` (warning), on the second; nothing removes either on
  its own.
- **Values, not elements.** Sources have no identity, no `meta:` entry and
  no URI of their own, like a rule's cases: their problems sit at their
  element's URI with `Problem.Field` `sources/<i>` (`sources/<i>/url`,
  `sources/<i>/path`, `sources/<i>/line`). They go with their element:
  renaming or moving it (an object to another context, a term to another
  shard) keeps them, removing it removes them (they are not listed in
  `also`), copying a file copies them. Nothing rewrites them: a `path`
  whose file moved in the code is the person's to change.
- **`apply` and `export`.** `export` writes them as they are in the files;
  an element without sources has no `sources` key. In a document,
  `sources` is a value of its element, like a rule's `tests`: absent or
  null keeps the element's, a present list replaces the whole list,
  `sources: []` clears it. Changing them updates the element. Over the
  limits is `model.invalid` and refuses the apply. A source the document
  writes or changes (on a new element, or a list that differs from the
  element's) that is `source.empty`, `source.bad_url`, `source.bad_path`
  or `source.bad_line` refuses it too (exit 2, nothing written, each at
  its `document:line`), as `machine.bad_event` does for the event names a
  document writes, because no command can write one; a list the document
  gives unchanged is not refused. In a file those codes are semantic:
  `validate` reports them and other writes go ahead. So every state the
  commands can write round-trips; a hand-written bad source exports, and
  applying that export elsewhere is refused until it is fixed.
- **Commands** (CLI only; over MCP there is no new tool: `model_apply`
  sets sources and `model_get` returns them). `REF` is any element that
  carries sources, named as `rm` names it (`Ordering.Order`,
  `Ordering.Order.total`, `R-001`, `REQ-001`, a term, `Ordering.Order#lifecycle`,
  a transition, `Ordering.PlaceOrder`, a step, a context, a meta URI;
  `--kind` narrows as for `rm`); another kind is `model.bad_value` (exit
  2). `SOURCE` is a JSON or YAML mapping (`'{ref: "MCC § 13-72-065(A)",
  url: "https://…"}'`), read as a payload is (64 KiB, depth 32).
  - `source add REF --source SOURCE…` appends (repeatable; at most 64 in
    all on the element); with `--if-not-exists` it skips each source the
    element already has (equal but for its note), and is `unchanged` when
    all are there;
  - `source set REF --source SOURCE…` replaces the whole list;
  - `source clear REF` removes them all (a value change, like
    `--acceptance ''`: no `--yes`);
  - `source list [--path P] [--url PREFIX] [--ref TEXT] [--within REF]`
    (read-only): every source in model order, each with its element's
    `element_ref` and its position. `--path P` takes P as a path on this
    machine (relative to the current directory, or absolute), rebases it
    to the source base, and keeps the sources whose `path` is P or lies
    under it, by whole segments (`src/a` is not `src/ab`), so
    `domainforge source list --path ../app/src/relocation` from the
    project directory finds what cites that directory; a P outside the
    base matches nothing (`source list` says so in a `note`). `--url`
    keeps the sources whose `url` starts with PREFIX, `--ref` those whose
    `ref` contains TEXT (ignoring case), `--within REF` those on the
    element or inside it (a context's objects and flows and theirs, an
    object's fields, machines, transitions and rules, a flow's steps).
    Filters combine with AND.

  A source that is empty, a bad URL, path or line, or over its limits is
  refused before anything is written (`model.bad_value` or
  `model.too_large`, exit 2); a `--source` that does not read or is not a
  mapping is `model.bad_payload` (exit 2).
- **Shown** in each element's `show` (CLI, JSON), and in part B in the
  TUI and the playground, where each `url` is a link and the rest is text.
- **Generated output** carries them as `x-domainforge-sources` and in TLA+
  comments ([generation.md](generation.md#sources)). A model without
  sources generates exactly the bytes it did before, in every target.

## Federation: imports

A project can import another, read-only, and name its terms, value
objects, objects held by `ref` and requirements; that has its own page,
[project-federation.md](project-federation.md): [The
entry](project-federation.md#the-entry), [Who allows the read (the trust
model)](project-federation.md#who-allows-the-read-the-trust-model), [What
is imported, and where names may
stand](project-federation.md#what-is-imported-and-where-names-may-stand),
[Read-only, always](project-federation.md#read-only-always), [Loading,
fingerprints and caps](project-federation.md#loading-fingerprints-and-caps)
and [Validate and generation](project-federation.md#validate-and-generation).

## Formatting

Model files are machine-formatted. Every DomainForge write produces the same
bytes for the same model: keys in the fixed orders above, lists in model
order, `meta:` last (its key carries the comment `# written by DomainForge;
do not edit`), two-space indentation, no line wrapping, no timestamps.
Strings that YAML would read as another type (`"30.1"`, `"true"`, and
`yes`, `no`, `on`, `off`, `y`, `n`, which YAML 1.1 readers take as
booleans) are quoted; text with tabs, carriage returns, other control
characters or Unicode line breaks, or multi-line text starting with a space
or tab, is written double-quoted with escapes. Every file is parsed back and
compared with the model before anything is written; a mismatch is
`model.render_mismatch` (exit 70, a bug) and nothing is written.

A write changes only what it must, and never loses work:

- **Only changed files are written**, each to a temporary file in the same
  directory, with a random name created exclusively (`.order.yaml.3f9a….tmp`,
  so a link planted at a temporary name is never written through), that is then renamed over the real one, so a
  crash leaves the old file or the new one. All writes happen before any
  removal The replacement keeps the old file's permissions, and a symbolic link
  (a `domainforge.yaml` shared between projects) is written through in
  place, so it stays a link.
- **A failed write can be retried.** Files written before the failure count
  as loaded, so running the same command again finishes the job.
- **A renamed context or object moves**: its new file is written, then its
  old file is removed, then any directory that leaves empty.
- **Only files the project was loaded from are removed.** A write compares
  each file it would replace or remove with the bytes it was loaded from, and
  stops with `model.conflict` (exit 5, nothing written) when one changed or
  was deleted since, when it would overwrite a file it never loaded, or when
  a context or object file it never loaded has appeared in a context it
  writes to. A model built in memory (`init`) has loaded nothing: it may
  create files but not overwrite them. `domainforge.yaml` is merged into
  rather than overwritten, unless it already holds another `project:`.
- **Case-insensitive disks** (macOS): when `contexts/ordering/…` is found as
  `contexts/Ordering/…`, files there are updated and created in place; the
  directory keeps its case and is never removed and re-created.

- **Comments in model files are not kept.** `context.yaml`, object files,
  `glossary.yaml` and `requirements.yaml` are rewritten from the model, so
  a comment written there by hand disappears on the next DomainForge write.
  Put prose in `description:`, `note:`, `definition:` or `body:`.
  `domainforge.yaml` is the exception (above).
- **Reading is strict.** An unknown key (a typo such as `requried:`), a
  repeated key, a value of the wrong shape, invalid UTF-8, or a second YAML
  document in the file (`---` followed by content; a bare trailing `---`
  is fine) is a `model.parse_error` with a `file:line`
  location, because a write would otherwise drop it silently. Every broken
  file is reported at once, and nothing is written until all of them read.
  A file that exists but cannot be read is `project.unreadable` (exit 4).
- **Only `.yaml` files directly in `objects/` are objects**, and in
  `flows/` flows. A `.yml` file or a directory there is reported as
  `model.ignored_file` (info).
- **Hand edits are welcome otherwise.** Inline (flow) and block styles, any
  key order and missing `meta:` sections all read; the next write
  normalises them.

## apply and export

`export` returns the whole model as one document: the same shapes as above,
nested as `contexts[].objects[]`, plus `glossary` and `requirements`.
`apply -f model.yaml` reads one, YAML or JSON (JSON is read as YAML).

```yaml
project: {name: Checkout, namespace: com.example.checkout, schemaorg_version: "30.1"}
meta:
  uri: df://com.example.checkout#01JD…
glossary:
  - name: Order
    definition: A customer's request to buy one or more products.
    meta:
      uri: df://com.example.checkout/glossary/Order#01JD…
requirements:
  - {id: REQ-001, title: Place an order, status: accepted}
contexts:
  - name: Ordering
    relations: [{to: Payments, kind: customer_supplier, role: downstream}]
    objects:
      - name: Order
        kind: aggregate
        fields:
          - name: customer
            type: ref Customer
            meta:
              uri: df://com.example.checkout/ordering/Order/customer#01JD…
        meta:
          uri: df://com.example.checkout/ordering/Order#01JD…
    meta:
      uri: df://com.example.checkout/ordering#01JD…
```

- **The document carries `meta:` too.** `export` writes each element's URI
  in a `meta:` with one key, `uri:`, beside it and last: the project's at
  the top level next to `project:` (as in `domainforge.yaml`), and one on
  each context, object, field and term. Requirements have none (their ID is
  their identity). `meta.refs` is not exported: it is derived on every
  write. Documents written by hand or by an agent can leave `meta:` out.
- **Getting the document.** In text mode (the default) `domainforge export`
  prints just the document as YAML, in the files' style, so
  `domainforge export > model.yaml` is ready for `apply -f`. With `--json`
  or `-o yaml`, or over MCP (`model_get`), the document is the envelope's
  `data`; that value, re-encoded on its own, is an apply document too
  (key order never matters to `apply`).
- **Giving the document.** The CLI reads `-f FILE`, or `-f -` for stdin;
  MCP (`model_apply`) takes the text in its `document` argument. Core never
  reads files: the generated command reads the file and passes its content.
  A document over 16 MiB is `apply.too_large` (exit 2); the CLI stops
  reading one byte past the limit.
- **YAML or JSON.** A document whose first character is `{` is read as JSON
  (every JSON escape works, surrogate pairs included), or as YAML when it
  is not valid JSON (a flow mapping such as `{contexts: [...]}`); anything
  else as YAML. Both are read as strictly as project files, with
  `document:line` locations. YAML aliases (`*name`) may stand only for a
  plain value: an alias of a list or mapping is a `model.parse_error`, in
  apply documents and project files alike, because expanding nested ones
  can make a few kilobytes enormous.
- **Matching:** an element matches by its `meta` URI fragment when present,
  otherwise by name within its parent; requirements match by ID and
  relations by `to:`. A fragment that belongs to some other element (an
  object of another context, or one the document already used) is warned
  about (`apply.id_in_use`) and ignored; the element then matches by name.
  Matching is within the parent: `apply` does not move an object between
  contexts. The top-level `meta:` gives the project its identity only when
  the project has none yet or is still empty (no contexts, terms or
  requirements: just `init`ed); otherwise the project keeps its own and
  `apply.id_in_use` says so.
- **Renames come first.** A fragment match under a different name is a
  rename, done as `object rename` and friends do it before anything else
  is applied: the element keeps its identity and every reference to it in
  the project follows, whether or not it had a `meta.refs` entry. The
  references the document itself writes (field types, `aggregate:`,
  relation `to:`) are then resolved against the renamed model. A name that
  no longer exists but is the old name of an element the document renames
  (its name in the project, or the name in its meta URI path) means that
  element. So a document that renames `Customer` to `Client` may say
  `ref Client` or still `ref Customer`, and applying it a second time
  changes nothing. A relation to a renamed context is the same relation, not
  a second one. All of a document's renames are made together (through
  temporary names), so swaps (`A` and `B` exchanging names) and chains
  (`A` to `B` while `B` becomes `C`) work in any order; a final name that
  is already taken is `model.duplicate_name`.
- **Unmatched elements are created**, appended after their siblings (on
  disk, contexts and objects are then in file order). A created element
  keeps the document's fragment as its identity when no element has it, so
  an exported document applied to an empty project reproduces its
  identities; otherwise it gets a new ULID.
- **Absent keeps, present sets.** For a matched element, a key the document
  leaves out keeps the project's value; a key that is present sets it, even
  to empty (`description: ""`, `enum: []`, `required: false`). A null
  value (`description:`, `description: null`, `fields: ~`) is the same as
  leaving the key out, everywhere, so it neither clears anything nor counts
  as a list of children. A partial
  document is therefore a patch: listing a context to reach one of its
  objects does not clear the context's description. New fields are
  appended; `apply` does not reorder existing ones.
- **Machines, rules and flows** match like the rest: by meta fragment,
  else a machine, state or flow by name, a transition by `From:Event:To`
  (with the document's state names read after its renames, so an old state
  name still works), a rule by `id` and a step by `command`. A fragment
  match under another name renames (states rewrite their transitions; a
  rule takes the new ID). A rule's `tests`, a step's `failures`, a
  flow's `instances` and `interruptions` and a transition's `actions` are
  values: a present list replaces the whole list (`tests: []` clears
  it); an instance's `start` is read after the document's state renames,
  like a transition's states. A transition's `effects` are a value too: a
  present mapping replaces the whole mapping (`effects: {}` clears it),
  absent or null keeps it, and a null value inside one (`effects:
  {attempts: null}`) is a key left out. An instance's `with` is part of
  its instance, so it goes with the list (an instance written without
  `with` has none; a null value inside it is a key left out). They are flagged `apply.not_in_document`
  when their parent lists that kind (`machines:`, `states:`,
  `transitions:`, `rules:`, `flows:`, `steps:`) or the document is a whole
  model.
- **Sources, external IDs and shards**: an element's
  `sources` is a value like a rule's `tests` (a present list replaces it,
  `[]` clears, absent or null keeps; [Sources](#sources-citations-and-code-locations)),
  a requirement's `external_id` is text like its `title`, and a term's or
  requirement's `shard` places or moves it ([Sharded glossary and
  requirements](#sharded-glossary-and-requirements)).
- **Event names.** Each event name the document writes or changes (a new
  transition or one whose event changed, a step's `event:`, a new
  failure's or interruption's `event:`) must be one a command can write: an identifier or
  `Context.Event`. Anything else is `machine.bad_event` and refuses the
  whole apply (exit 2, nothing written, each at its `document:line`);
  `init --template` and `project duplicate` refuse it the same way. An
  event that names nothing (an unknown context, a qualified or bare name
  that names no object) or an object that is not an event is a dangling
  reference like any other: apply never creates the event (unlike
  `machine transition add`) and never refuses (unlike the edit commands),
  it reports `machine.unknown_event` or `machine.not_an_event` with
  `ok: true`, as `validate` does. The commands write such states (`rm`
  never rewrites references; `object edit --kind` and `object mv` change
  what a name means), and states the commands can write round-trip:
  export then apply reproduces them, into the same project (a no-op) or
  into an empty one.
- **Add and update only.** `apply` never deletes. Elements missing from the
  document are kept, so a partial document is a safe patch.
- **Delete candidates are info.** For each element the document leaves
  out, `apply` reports `apply.not_in_document`, an info problem that names the element's URI and says it is
  kept, so `--quiet` hides it and it never reads as something to fix. The
  exit code stays 0. It has no hint: nothing needs fixing when the document is a patch, and a `fix:`
  line naming `rm` in a passing CI log invites deleting what was left out
  on purpose. The message says how to remove it if that was meant:
  `object Lending.Copy (df://…) is not in the document; apply keeps it
  (list it in the document, or remove it with domainforge object rm
  Lending.Copy)`; a relation's names `domainforge context unrelate`. Both
  places that report it (`missing` and the relations' loop in
  `document_apply.go`) say the same.
  - Children are flagged only when their parent is in the document and
    lists that kind of child (`objects:`, `fields:`, `relations:`), or the
    document is a whole model. A document that lists the Ordering context
    with two of its five objects flags the other three, but says nothing
    about Payments; one that lists Ordering only to change its
    description flags nothing.
  - Contexts, terms and requirements are flagged only when the document has
    a `project:` section, which marks it as a whole model.
  - Removal stays explicit: the `rm` commands, or a later `--prune` behind
    `--yes`.
- **Validated before writing.** After merging in memory, `apply` validates
  the whole model (with the schema database when one is installed). A
  structural error refuses the write (exit 1, see [validate](#validate));
  semantic errors come back with the result and the write goes ahead. A
  document that cannot be applied at all (unparseable, an element with no
  name, two elements that match the same one, a rename to a taken name) is
  exit 1 and changes nothing.
- **Round trip:** `export` then `apply` of its output changes nothing and
  reports no problems (beyond what `validate` already reports for the
  project: without a schema database, that is one
  `model.schema_unchecked` warning). The checkout example's tests rely on it, so writes are
  deterministic: fixed key order, lists in file order, `meta:` last, and no
  timestamps in model files. Applying the same document twice is a no-op.
- **`--dry-run`** returns the same data and problems without writing (see
  [Write results](#write-results)). A dry run that would fail fails the
  same way: with errors there is no data, as for every command.
- **`--check`** (`check`) is a dry run that fails
  (exit 1, `apply.would_change` per element it would create or update and
  per file it would write) unless applying the document would change
  nothing: the CI gate "the committed model is what this document says".
  It is one-directional, like the document: elements the document leaves
  out stay `apply.not_in_document` info and never fail it
  ([contract.md](contract.md#checks)).

## Finding the project

Without `--project`, a command looks for the project the way git looks
for its repository: in the current directory, then in each parent, and
uses the nearest one it finds. Reads and writes then act on that project
exactly as if `--project` had named it: the rest of this page, the config
layer, imports and every path in the output follow from that one rule.
There is no variable or config key to turn the search off: `--project .`
pins the current directory (as any `--project` pins its directory). How
it is built and tested is in [model-internals.md, The project
search](model-internals.md#the-project-search).

- **Where it looks.** The search starts at the current directory's real
  path (symbolic links resolved), so it walks the physical parents, never
  back through a link (`cd link/sub` searches `sub`'s real parents, as git
  does). The start directory is always looked at. Parents are looked at
  upwards until one of these, whichever comes first:
  - the root of the git work tree holding the start: the nearest
    directory, the start included, that has a *trusted* (below) `.git`
    entry (a directory, or a file as in a linked worktree or a
    submodule). It is looked at, and the search stops after it, so a
    project never comes from outside the repository it is run in. A
    `.git` that is not trusted marks nothing: the walk goes on as if the
    directory had none (and so, past it, as outside any work tree);
  - the home directory, compared as a directory, not a name (on a disk
    that folds case, `cd /users/zac/p` still reaches `/Users/zac` as
    home), which is never looked at unless it is the start, even when it
    is the work tree's root (a dotfiles `~/.git`): the search stops
    there;
  - a volume's root (`/`, `C:\`), never looked at either;
  - 64 levels, the cap `sources.base` already uses.
  Without a git work tree the search therefore stops below the home
  directory, or below the volume's root for a start outside it.
- **Trusted.** On a platform with file owners, an entry (a `.git`, a
  parent's `domainforge.yaml`) is trusted when its owner is the current
  user, root, or the owner of the start directory (read through a link,
  since the start may be a logical `$PWD`): a container running as root
  over a bind-mounted checkout owned by someone else still finds its
  project (git's `safe.directory` trouble). A `.git`'s owner is its own,
  never a link's target. A file planted in a shared directory
  (`/tmp/.git` with `/tmp/domainforge.yaml`) must never choose where
  writes go: an untrusted `domainforge.yaml` in a parent ends the search
  with nothing found, and the not-found message names it. Windows has no
  owners here: everything is trusted, and the home and volume stops are
  its boundary. The start directory's file is never checked (the user
  chose it).
- **One look decides.** A parent's `domainforge.yaml` is judged and read
  through one open that refuses a symbolic link and never waits on a
  FIFO or a device; the owner and that it is a regular file are checked
  on what that open gave, and at most 1 MiB is read. So a parent that
  others may write (group-writable, no sticky bit) cannot swap in new
  content, a link or a FIFO between the check and the read.
- **What counts in a parent.** The file is the one loading there would
  find (the exact name, else the one entry matching it ignoring case on a
  disk that folds case). In this order:
  1. a symbolic link, or not trusted: the search ends, nothing found;
  2. not a regular file (a FIFO, a device, a directory), two entries
     matching ignoring case, or a file that does not read or is over
     1 MiB: the search ends, nothing found;
  3. a mapping whose top level sets a user-only key (`embed.url`,
     `db.url`, …) or a value config refuses (`output: xml`, a bad
     `tui.theme`, a value not of its key's type, a bad `import_roots`):
     the search ends, nothing found, and the message names the key.
     Using it would fail every command below it with `config.invalid`,
     `db status` and `schema search` included; a cloned repository must
     not do that to commands run anywhere under it;
  4. a mapping with `project:` at its top level: the project;
  5. a mapping without `project:` (tool config only, as `init` allows):
     passed over, the search goes on upwards;
  6. anything else (not YAML, several documents, not a mapping, a
     collection alias): the search ends, nothing found.
  So a parent is chosen only for a trusted regular file that parses with
  `project:` and no user-only key; anything else wrong with it is a
  reason to stop, never to load it. Only the file's top-level keys are
  read, and aliases are never expanded, so a 1 MiB alias bomb costs
  nothing.
- **The start directory** is used whatever its `domainforge.yaml` is (a
  broken one is the project you are in, and loading reports it): the
  search reads it only to see whether to go on (rule 5); any other
  outcome stops there and uses it.
- **What was judged is what is read.** For a project found in a parent,
  the bytes the search judged are what the config layer and the model's
  first load read; nothing opens that file by its path again. Every later
  read of it in the same process (a long-lived MCP server or TUI, a
  write's check that it has not changed since the load, the config
  commands' second resolution) goes through the same checked open, so a
  swap after the search is new content (a write refuses it: "changed
  since the project was loaded") or a link or a FIFO (refused: "is not a
  regular file"), never a file read through a link or a read that
  blocks.
- **Config reads the file as the model does.** The config layer reads
  the project's `domainforge.yaml` through the same files the model's
  load uses: a regular file of at most 1 MiB. A missing file is no layer.
  In the start directory (or `--project`'s), a file that is not regular
  (a FIFO, a device), a link leaving the project, or a file over 1 MiB is
  `config.invalid` naming the file (a warning for the config commands,
  which run anyway); a link inside the project reads as the model reads
  it.
- **Nesting.** The nearest wins: inside a project nested in another, the
  inner one; anywhere else in the outer one, the outer one. `init` looks
  for an outer project with the same search, started at the new
  directory's parent:
  - inside the outer project's model or output it refuses,
    `project.nested` (exit 2, nothing made; its dry run too): the new
    directory is, or is below, the outer's `contexts/`, its `gen/`, an
    output its `domainforge.yaml` sets (`gen.<target>.output`: the
    directory, or a file output's directory), or a directory holding a
    file its `gen/.manifest` lists (which covers a past `gen …
    --output`). The outer project is read for that only: its
    `domainforge.yaml`'s `gen:` and its manifest (with the caps above);
    one that does not read leaves `contexts/` and `gen/` as the
    refusals;
  - anywhere else inside it, a warning, `init.inside_project`, naming the
    outer one relative to the new one, and init goes ahead.
- **Which commands search.** Every command but these, which use the
  current directory: `init` (CLI; it creates where it is told, and
  `project_init` over MCP inits the server's directory, which the server
  found at its start), `version`, and `serve` (whose `--project` is its
  own flag, naming what it serves; it never serves a directory it was not
  given). Commands that never open the project (`schema search`, `db
  status`, `config get`) still search, cheaply, so the config layer they
  report is the project's they would act on.
- **It never fails a command.** The search only looks: any failure to
  list or read a directory on the way ends it with nothing found, and the
  command runs in the current directory (so `version`, `db status` and
  the rest work outside any project).
- **Its form.** When the project found is the start, the project's
  directory is the current directory as given; when it is a parent, that
  parent's real path.
- **Shown.** When the project found is not the current directory, the CLI
  writes one line on stderr when the project's files are first opened
  (commands that never open them say nothing): `using the project in
  ../.. (found above the current directory)`, the directory relative to
  the current one. It is a progress line: `--quiet` hides it, it is never
  in the envelope, and the TUI never shows it. `project show` and `config
  path` name the project's directory, for scripts and agents that must
  know.
- **Paths.** Paths in output stay relative to the project, as with
  `--project` (`at: contexts/lending/objects/loan.yaml`), and so do the
  paths that name a place in the project: `gen … --output`,
  `sources.base`, a target's `output`. Paths of the user's files given on
  the command line (`apply -f FILE`, `source list --path P`) stay
  relative to the current directory.
- **The config layer** is the found project's `domainforge.yaml`
  (flag > env > that file > user config > default). A tool-config-only
  `domainforge.yaml` passed over on the way up is not read as config:
  config comes from the project the command acts on. `import_roots` is
  user-only and unchanged; a project's imports resolve from the found
  project's directory, as from `--project`'s.
- **Nothing found.** The command runs in the current directory, and a
  command that needs a project fails, `project.not_found` (exit 3), with
  a message that says where it looked, why it stopped (an untrusted or
  unreadable file, a user-only key) and what is nearby. For that message
  only, once nothing was found, the search also looks one level down: the
  start's subdirectories (at most 256 entries listed, dot directories and
  symbolic links skipped, at most 16 `domainforge.yaml` files read and
  4 MiB in all; past a cap it stops looking) holding a file that passes
  rules 1 to 4, and the projects in the list of projects inside the
  start; at most three, nearest (then by name) first. The CLI and MCP get
  the same message and hint (the parity rule holds): `not a DomainForge
  project: there is no domainforge.yaml here or above (the search stopped
  at /repo, the git work tree's root); domain/ holds one`.
- **The hint** is the whole command that ran, its arguments and flags
  rendered from the operation's input, with `--project` added, so it runs
  as given: with one nearby, `domainforge object show Ordering.Order
  --project domain`; with more, `… --project <dir>`; with none,
  `domainforge init <name>, or domainforge validate --project <dir> for a
  project elsewhere`. Global flags (`--json`, `-q`) are not input and are
  left out; a file flag reads `--file -`. Over MCP it says what the
  server's `--project` should be. `--project` given turns the search, and
  the look down, off.
- **The MCP server and the TUI** search once, when they start, like any
  command; the project is then fixed for the session (the TUI's Projects
  workspace still opens others). The TUI's command log logs commands
  without `--project` for the found project (run from the same directory
  they find it again). A server started at the repository root does not
  find a project in `domain/` (the search goes up, never down), which is
  why [`agent init`](contract.md#agents) puts `--project` in the snippets
  it prints, and why the not-found hint names it.
- **The browser** never searches: the playground passes the open
  project.

## Commands

| CLI | MCP tool | What it does |
|---|---|---|
| `init <name>` | `project_init` | Create a project in the project directory (`--project`, default the current one: init never [searches](#finding-the-project)) |
| `validate` | `validate` | Check the model: a gate, exit 1 on errors, a stale import pin among them; `--report` (`report: true`) the same at exit 0, a stale pin a warning |
| `export` | `model_get` | The whole model as one document (`--import NAME`: an import's project, read-only) |
| `apply -f FILE` | `model_apply` | Merge a document into the model; `--check`: exit 1 if it would change anything |
| `fmt` | `model_fmt` | Rewrite stale names, give elements without an identity one, and write every file in canonical form |
| `rm <ref>` | `model_rm` | Remove any element; needs `--yes` ([Edit commands](#edit-commands); each noun's `rm` is this narrowed to the noun, [One spelling per action](#one-spelling-per-action)) |
| `rename <ref> <new>` | `model_rename` | Rename any element, or move an object (`Context.Name`) |
| `schema map <target> <term>`, `schema unmap <target>` | `schema_map`, `schema_unmap` | Map an object to a type (`--field F=P`: and fields of it, one write) or a field to a property; unmap |
| `schema suggest <object>`, `schema suggest --all \| --context C` | `schema_suggest` | Rank mappings for an object and its fields; a batch: every unmapped object and field |
| `rule test [rule]` | `rule_test` | Run a rule's cases, or evaluate a rule, field constraint, guard or ad-hoc expression on a payload; with no rule, every rule's cases (`--object`, `--context` narrow them); a gate, exit 1 on a failing case, and `--report` (`report: true`) the same run as data at exit 0; `--trace` (`trace: true`) adds why each result is what it is ([Why a rule failed: traces](project-behaviour.md#why-a-rule-failed-traces)) |
| `object check <object> --payload P` | (CLI only) | Check a state against an object: required fields, types, enums, constraints and its rules ([Checking an instance](project-behaviour.md#checking-an-instance)); a gate, exit 1 when it is not a valid instance, `--report` the same at exit 0 |
| `machine simulate <machine>` | `machine_simulate` | Step a lifecycle through events with sample payloads (`--flow`: in a flow, starting where it starts the machine); a flow run is `flow simulate` ([contract.md, MCP-only inputs](contract.md#mcp-only-inputs)) |
| `flow simulate <flow>` | `machine_simulate` with `flow` and no `machine` | Run a flow's steps end to end ([Running a flow](project-behaviour.md#analysis-and-simulation)); `--expect END[@STEP]`: exit 1 on another end |
| `machine`, `flow`, `rule` … | (CLI only) | Add, list, show, edit, remove, analyze; see [Edit commands](#edit-commands) |
| `context`, `object`, `object field`, `term`, `req` … | (CLI only) | Add, list, show, edit, rename, move and remove one element at a time |
| `source add\|set\|clear REF`, `source list [--path P] [--url U] [--ref T] [--within REF]` | (CLI only) | Change an element's sources; list every element's sources, filtered: which elements cite a file, a URL or a citation ([Sources](#sources-citations-and-code-locations)) |
| `import list\|add\|rm\|pin` | (CLI only: `model_apply` sets `imports:`, `model_get` with `import` reads an import's project) | Import other projects read-only ([Federation](#federation-imports)) |
| `gen run`, `gen trace` | `generate`, `trace` | Generate every enabled target, or `--target`'s (a dry run unless `--write`), and trace output to the model; `gen openapi\|jsonschema\|tla\|docs\|eval\|all`, `gen check`, `gen targets`, `gen settings` and `gen set\|unset\|enable\|disable` are CLI only ([Generation](#generation)) |

**init** writes `domainforge.yaml` (name, namespace, `schemaorg_version`,
the project's `meta:`), `glossary.yaml` (`terms: []`) and
`requirements.yaml` (`requirements: []`).
- `--namespace` defaults to `com.example.<name in kebab-case>`, with an
  `init.default_namespace` info problem saying so. A name with no ASCII
  letters or digits needs `--namespace`.
- `--schemaorg-version` defaults to the installed database's release, else
  `30.1`.
- `--template` takes `blank` (the default), `crud`, `commerce`, `booking` or
  `event-sourced` ([Templates](#templates)); anything else is
  `init.bad_template` (exit 2) listing them.
- A `domainforge.yaml` that already has `project:` is `project.exists`
  (exit 5). One that holds only tool config gets `project:` and `meta:`
  added, keeping the rest. Any other model file already there is
  `model.conflict` (exit 5).
- init makes the directory and its missing parents, as `project duplicate`
  does ([contract.md, Projects](contract.md#projects)). A model file already under `contexts/` is
  `model.conflict` too: init does not adopt files it did not write.
- The name may not be empty, contain control characters or line breaks
  (U+2028 and U+2029 too; format characters such as a zero-width joiner
  are allowed), or be longer than 128 bytes (`project.bad_name`); the namespace is
  reverse-DNS (`project.bad_namespace`); `--schemaorg-version` is digits
  and dots (`project.bad_version`). `project edit` and `project duplicate`
  check the same way with the same codes.

### Templates

A template is an apply document embedded in the binary. `init --template`
applies it to the new project in memory before anything is written, so the
template's files are part of init's one plan (a dry run lists them all)
and its elements get identities like any other. The document has no
`project:` section that counts: the project keeps the name, namespace and
release init was given. Every template validates with no errors and
generates cleanly (`TestTemplates_ValidateAndGenerate`).

| Template | What it starts with |
|---|---|
| `blank` | Nothing: `domainforge.yaml`, an empty glossary and no requirements |
| `crud` | Context `Catalog` with the aggregate `Item` (`id`, `name`, `description`, `createdAt`), its glossary term and requirement `REQ-001` |
| `commerce` | The checkout example (`examples/checkout/model.yaml`, byte for byte: `internal/core/templates/commerce.yaml` must stay a copy, which a test checks) |
| `booking` | Context `Booking`: aggregates `Resource` and `Booking`, a lifecycle `Requested → Confirmed → Cancelled / Completed` whose confirm is guarded (`event.confirmedAt < startsAt`), rule `R-001` (a booking ends after it starts) with test cases, its events and a requirement |
| `event-sourced` | Context `Accounts`: aggregate `Account` with six domain events, a lifecycle (`Open`, `Frozen`, `Closed`) driven by them with a guarded withdrawal, rule `R-001` with test cases, and the flow `WithdrawMoney` |

**validate** returns a summary (`files` checked, and counts of `errors`,
`warnings` and `info`) with the problems. With errors it exits 1, and data
is `null`, as for any failure. Schema mappings are checked against the
installed database. When there is none (or it cannot be opened), one
`model.schema_unchecked` warning says so, with the hint `domainforge db
pull`.

**fmt** reports how many stale names it rewrote (`renamed`) and the files it
wrote.

### Write results

`init`, `apply` and `fmt` report the files a write touches, in path order:

```json
{"op": "update", "path": "contexts/ordering/objects/order.yaml",
 "added": 2, "removed": 2, "diff": "--- a/contexts/…\n+++ b/contexts/…\n@@ -8,7 +8,7 @@\n…"}
```

- `op` is `create`, `update`, `move` (a renamed context or object: `from`
  is removed and `path` written) or `delete`.
- `added` and `removed` count lines exactly, except where two versions of a
  file differ in more than 2000 lines between two lines they share
  uniquely; that part is then counted as replaced whole.
- `diff` is present on dry runs only. It is a unified diff with three lines
  of context: `a/` is the old file and `b/` the new one, `/dev/null` stands
  for none, and `\ No newline at end of file` is marked. `git apply` and
  `patch -p1` read the diffs of creates, updates and deletes; a move's diff
  compares the old file with the new one but carries no rename header.
- Identities minted on a dry run are placeholders: the real run mints its
  own.

`apply` also lists the document's elements it `created` and `updated`
(`object Ordering.Order`, `field Ordering.Order.total`, `term Order`,
`requirement REQ-001`, `project`; a relation change counts as its
context's). A repeated apply reports both empty and no files.

## Edit commands

The edit commands change one element at a time, through the same load,
validate and write path as `apply` (`internal/core/edit.go`; see
[Edits](#edits) below: `--dry-run`, `--if-not-exists`, `--yes`, and
problems that are the ones the change introduces).

| Noun | Commands |
|---|---|
| `context` | `add NAME [--description]`, `list`, `show NAME`, `rename OLD NEW`, `rm NAME`, `relate FROM TO --kind K [--role] [--note]`, `unrelate FROM TO` |
| `object` | `add Ctx.Name --kind K [--aggregate] [--description] [--schema]`, `list [--context] [--kind]`, `show REF`, `edit REF [--kind] [--aggregate] [--description] [--schema]`, `rename REF NEW`, `mv REF CONTEXT`, `rm REF` |
| `object field` | `add OBJ NAME TYPE [--required] [--identity] [--description] [--schema] [--custom] [--enum a,b]`, `edit REF …`, `rename REF NEW`, `reorder REF --before\|--after FIELD`, `rm REF` |
| `term` | `add NAME [--definition] [--synonym …] [--forbidden …] [--shard S]`, `list`, `show NAME`, `edit NAME …`, `rename OLD NEW`, `rm NAME` |
| `req` | `add --title T [--body] [--status] [--acceptance …] [--external-id X] [--shard S]`, `list [--status]`, `show ID`, `edit ID …`, `link ID OBJ`, `unlink ID OBJ`, `rm ID` |
| `schema` | `map TARGET TERM`, `unmap TARGET [--custom]`, `suggest OBJ [--type T] [-n N]`, `suggest --all\|--context C [-n N]` |
| `machine` | `add OBJ[#name] [--field] [--description]`, `list [--context] [--object]`, `show M`, `edit M [--field] [--description]`, `rm M`, `analyze M`, `simulate M [--from S] [--event E[=PAYLOAD]]… [--object PAYLOAD] [--flow FLOW [--instance NAME] [--interrupt WHEN [--interrupt-payload P]]]` |
| `machine state` | `add M NAME [--initial] [--terminal] [--description]`, `edit M/STATE [--initial] [--terminal] [--description]`, `rm M/STATE` |
| `machine transition` | `add M FROM TO --event E [--command VERB] [--guard CEL] [--effect FIELD=CEL …] [--action …] [--description]`, `edit M/FROM:EVENT:TO [--event] [--command] [--guard] [--effect FIELD=CEL …] [--effects-clear] [--action …] [--description]`, `rm M/FROM:EVENT:TO` (`--effect` repeats and splits at the first `=`; `FIELD=` with nothing after removes that effect; `--effects-clear` removes them all first, so `--effects-clear --effect a=1` replaces them) |
| `flow` | `add Ctx.Name [--description] [--requirement …]`, `list [--context]`, `show FLOW`, `rm FLOW` |
| `flow step`, `flow failure` | `step add FLOW COMMAND [--actor] [--aggregate \| --instance \| --instances A,B] [--event] [--policy]`, `step edit FLOW/COMMAND [--actor] [--aggregate] [--instance] [--instances A,B] [--event] [--policy]`, `step rm FLOW/COMMAND` (setting one of `--aggregate`, `--instance` and `--instances` to a value clears the others; `--instances` with one name writes `instance:`), `failure add FLOW/COMMAND --when T [--event] [--instance \| --instances A,B] [--compensation]`, `failure edit FLOW/COMMAND WHEN [--when] [--event] [--instance] [--instances A,B] [--compensation]` (an empty value clears; setting `--instance` or `--instances` clears the other), `failure rm FLOW/COMMAND WHEN` (its text or number) |
| `flow instance` | `add FLOW NAME --aggregate OBJ [--start STATE] [--with FIELD=VALUE …] [--shared]`, `edit FLOW NAME [--name NEW] [--aggregate] [--start] [--with FIELD=VALUE …] [--with-clear] [--shared=true\|false]` (`--name` renames it: every step's, failure path's and interruption's `instance:`/`instances:` that names it follows, listed as rewritten) (`--start ''` clears; `--with` repeats, splits at the first `=`, reads VALUE as a YAML or JSON value, `FIELD=` removes it; `--with-clear` removes them all first), `rm FLOW NAME` (lists the steps, failure paths and interruptions that name it, which become `flow.unknown_instance`) |
| `flow interruption` | `add FLOW --when T [--event] [--instance \| --instances A,B] [--compensation]`, `edit FLOW WHEN [--when] [--event] [--instance] [--instances A,B] [--compensation]` (as `failure edit`), `rm FLOW WHEN` (its text or number) |
| `rule` | `add OBJ [--expression CEL] [--message] [--severity] [--requirement …] [--id]`, `list [--context] [--object] [--kind] [--enforcement]`, `show R`, `edit R …`, `rm R`, `test [R] [--payload] [--expect] [--expression] [--object O\|--context C] [--report] [--trace]`, `typecheck --object OBJ --expression CEL [--event E] [--new-event] [--field F] [--check]`, `scaffold R` |
| `rule case` | `add R [--payload P] --expect pass\|fail [--name]` (no payload: `{}`), `edit R CASE [--payload] [--expect] [--name]`, `rm R CASE` (CASE: its name or number) |
| `object field` (constraints) | `add`/`edit … [--min N] [--max N] [--min-length N] [--max-length N] [--pattern RE] [--format F]` (on edit, `''` clears) |
| (root) | `rm REF [--kind K]`, `rename REF NEW [--kind K]` |

**References.** Objects are `Context.Object`; a bare `Object` works when
only one context has it, else it is `model.ambiguous` (exit 2) listing the
candidates. Fields are `Context.Object.field` (or `Object.field`), terms
their full name, requirements `REQ-nnn`, relations `From -> To`, and machines, states,
transitions, rules, flows and steps as in
[Identity, URIs and references](project-behaviour.md#identity-uris-and-references). Any
element can also be named by its meta URI (the `uri` problems carry): the
fragment finds it, and the URI must carry the project's namespace and the
path shape of its kind. A term whose name holds `->` is read as a relation
unless `--kind term` says otherwise. `object field reorder`'s `--before` and
`--after` take a bare field name or a qualified one of the same object. `rm` and `rename` take any kind, and `--kind` narrows a
name that is, say, both a term and an object (`Order`).

(`--shard` on `term add|edit` and `req add|edit`, `--external-id` on `req
add|edit`; requirement references accept an external ID; `source
add|set|clear|list`. See [Sources](#sources-citations-and-code-locations),
[External IDs](#requirementsyaml) and [Sharded glossary and
requirements](#sharded-glossary-and-requirements).)

**Edit options are patches.** `edit` applies only the options given; an
empty value clears (`--description ''`, `--enum ''`), and booleans take
`--required=false`. `--synonym`, `--forbidden` and `--acceptance` repeat and
are never split, so text may hold commas; on `edit` they replace the whole
list. `--enum` is comma-separated. The one exception to "empty clears" is
the per-field patches `--effect FIELD=EXPR` (`machine transition add|edit`)
and `--with FIELD=VALUE` (`flow instance add|edit`): each names a field, so
`FIELD=` removes that one, and `--effects-clear` or `--with-clear` removes
them all first (with the flag repeated after it: replaces them). A bare
empty value has no field and is `model.bad_value`.

**Removal** (`rm` and the per-noun `rm`) removes the element and what it
contains: a context with its objects, an object with its fields. References
to it are not rewritten or removed; they stay as written and validation
reports them (`model.unknown_type`, `model.unknown_context`,
`ddd.entity_without_aggregate`), so nothing a person wrote disappears
silently. Without `--yes` those are exactly the problems listed. The
`meta.refs` entries that pointed at the removed elements are dropped, so the
names report as unknown rather than `meta.dangling`. A requirement is the
exception: its links (`requirements:` on objects) go with it and are listed
in `also`. Removing a relation (`context unrelate`, or `rm 'A -> B'`) or a
link (`req unlink`) breaks nothing and needs no `--yes`. `also` also lists
the references a removal breaks, and those a rename or move rewrites.

**Renames and moves** keep identity (see [Renames](#system-metadata-meta)).
A rename or move onto a taken name is `model.duplicate_name`, exit 5 here
(a conflict with the project) and exit 1 from `apply` (a bad document).
`object mv Ctx.Obj Other` (or `rename Ctx.Obj Other.Name`) moves the file
and rewrites every reference to the object and every reference it makes in
the form its new place needs: bare within a context, `Context.Name` across
contexts. An entity moved away from its aggregate keeps its `aggregate:`,
now qualified, and validation warns (`ddd.entity_without_aggregate`).

**Requirements.** `req add` takes one more than the highest `REQ-nnn` in
use (at least three digits); removing the highest frees its number.
`--if-not-exists` matches by title. `--status` defaults to `draft`.

**Glossary terms are linked by name.** The format has no link from a term
to an object, and none is added: an object or field named like a term or
one of its synonyms (ignoring case, spaces and underscores) is that term
(`term show` lists them as `used_by`, and forbidden words as
`forbidden_uses`). So `term link` (an early design's) is not a command; renaming the
object or the term is how the two are kept together.

**Mappings.** `schema map OBJ TYPE --field FIELD=PROPERTY …` maps the
object and the named fields of it in one write, all or none (a field
that is not there, `model.not_found`, exit 3, or a term that does not
check writes nothing; a mapped field is no longer custom; with no database one `model.schema_unchecked` warning names every term not checked); the
playground's Map N to Object is that one write. `schema map` (and
`--schema` on `object add|edit` and `object field add|edit`) checks the term against the installed database through
the same lookup as validation, which never downloads one:
- an object maps to a type or enumeration, a field to a property
  (`schema.wrong_kind`, exit 2, otherwise);
- a term the database does not have is `schema.not_found` (exit 3), unless
  the database is another release than the project pins: then it is
  allowed and validation warns;
- with no database the mapping is written with a `model.schema_unchecked`
  warning;
- a field mapped to a property that is not defined on its object's mapped
  type or any of its supertypes is a `schema.out_of_domain` warning (from
  `validate` too). The checkout example therefore leaves `Order.total`,
  `OrderLine.sku` and `Payment.method` unmapped (`custom: true`): schema.org
  defines `totalPaymentDue` on `Invoice`, `sku` on `Product` and `Offer`, and
  `paymentMethod` on `Order` and `Invoice`, not on `PayAction`.

A field is mapped or custom, not both: mapping a field clears `custom`,
`--custom` (on `field edit` or `schema unmap --custom`) clears its mapping.

### One spelling per action

Before the first release names change outright, with no aliases ([CHANGELOG.md](../CHANGELOG.md)),
and each action has one spelling per noun. The exceptions are the generic `rm` and `rename`, kept
beside the noun forms for the reason below, and the global `--json` (`-o json`'s short form).

- **Removal.** Every kind of element has a `rm` under its noun: `context`, `object`, `object
  field`, `term`, `req`, `machine`, `machine state`, `machine transition`, `rule`, `flow` and
  `flow step`; the values that live inside a flow or rule have theirs (`flow instance`, `flow
  interruption`, `flow failure`, `rule case`), and `import rm` removes an import. A relation's
  is `context unrelate` (a relation has no noun of its own).
- **Renaming.** `context rename`, `object rename`, `object field rename` and `term rename` stay,
  each taking a bare new name; every other kind (a machine, a state, a rule's ID, a flow, a step's
  command) is renamed with the generic `rename`. Moving an object to another context is `object
  mv`, and an object `rename` given `Context.Name` is refused with the hint `domainforge object mv
  …`, as today.
- **The generic forms.** `rm <ref> [--kind K]` and `rename <ref> <new> [--kind K]` take any
  reference, a meta URI from a problem's `uri` included, without knowing its kind first, and are
  `model_rm` and `model_rename`'s CLI forms, which the parity test runs. `rename` alone also moves
  an object (`Context.Name`), since `model_rename` is the only way an agent can. Removing a
  relation is `rm 'A -> B'` there.
- **How they are built.** A noun's `rm` is a core operation like `object rm` today: the generic
  `remove` (`element_ops.go`) with the kind fixed, CLI only (`Tool: ""`), with its own
  three-field input so its argument has the noun's name in `--help`. A test fails when a kind in
  `ElementKinds()` but `relation` has no noun `rm`. A noun `rm`'s hints name the noun form; the
  generic one's name `rm`.
- **Help.** Each group's summary lists its verbs, `rm` included (`machine`: "Add, show, change,
  remove, analyze and simulate state machines (lifecycles)"), and the root help says, in one
  sentence, that `rm` and `rename` take any element and each noun's `rm` is `rm` narrowed to that
  noun.

Spellings and short flags, as they were and as they are:

| Was | Is |
|---|---|
| `machine analyze`, summarised "Analyse a state machine", and "analyse" in the `machine` group's summary | "Analyze" in both: a word that names a command is spelled as the command. Other prose keeps the docs' British spelling (behaviour, `cancelled`) |
| `-y` on the `rm` family's `--yes` only, not on `gen all`, `gen diff` (now `gen run`), `gen <target>`, `project delete` or `project restore` | `-y` on every `--yes` |
| `short:` tags chosen field by field (`-n` on `--limit`, `-d` on `--depth`, `-f` on `-f FILE`) | a closed table in opgen, by flag name: `-y` `--yes`, `-n` `--limit` (as `head -n`), `-d` `--depth`, `-f` `--file`; every flag of that name has it and no other flag has one, beside the global `-o`, `-q`, `-v` and `-h`. There is no `short` tag |
| `(repeat the flag)` and `comma-separated` in the tags' text, so on MCP too | appended by opgen to the CLI's usage only ([contract.md, Help and usage errors](contract.md#help-and-usage-errors)) |
| field names in summaries and descriptions (`unless dry_run is false`, `the step interrupt_at names`) | `{{dry_run}}`, rendered `--dry-run` on the CLI and `dry_run` on MCP ([contract.md, Tool descriptions](contract.md#tool-descriptions)) |
| `--object` as a filter (`Context.Object` on `machine list`, `rule list`, `rule report`, `rule check`, now `rule test --report` and `rule typecheck`), a payload (`machine simulate`) and an `INSTANCE=PAYLOAD` list (`flow simulate`, and `machine_simulate`'s `instance_object` over MCP) | the filter and the payload stay; the list is `flow simulate --instance-payload` and `machine_simulate`'s `instance_payload`, beside `payload`, `failure_payload` and `interrupt_payload` (`instances` already means a list of instance names on `flow step`, `flow failure` and `flow interruption`) |
| `--event`: an event object (one, on the edit commands and `rule check`) or the events to apply (repeatable, `machine simulate`) | kept: both name events, and the type shows in help |
| `--field`: the state field (`machine add`, `machine edit`), the field an effect sets (`rule check`), and `FIELD=PROPERTY` pairs (`schema map`, repeatable) | kept: each names fields of the object the command is about |
| `--name`: a new name (`project edit`, `rule case edit`, and `flow instance edit`, whose input field is `new_name`) or a name to give (`project duplicate`, `rule case add`) | kept: each sets the name of the thing the command is about |
| `--payload`: the object's fields (`object check`, `rule test`, `rule case`) or `STEP=PAYLOAD` pairs (`flow simulate`, repeatable) | kept: the type shows in help, and `machine simulate` no longer has the second |
| `--source`: a boolean (`object show`: also return the file) or sources to add (`source add`, `source set`, repeatable) | kept: `object show --source` reads as "with its source" |
| `--strict`, `--check-unchanged`, `rule check --expr` (hidden old names) | gone, with the `deprecated` tag (S6): `validate` is a gate by default, `apply --check`, `rule typecheck --expression`; a usage error names what replaced each |

`object field mv` (which reorders), `gen diff`, `rule check` and `rule report` changed names in
S6: `object field reorder`, `gen run`, `rule typecheck` and `rule test --report`; their entries are
in [CHANGELOG.md](../CHANGELOG.md), and a usage error names the new command.

### Edits

The edit commands share one write path (`internal/core/edit.go`), so they
behave alike:

- **`--dry-run`** (`dry_run`) returns the same data, with unified diffs,
  and writes nothing.
- **An edit writes only the files its own change touches** when what else
  is pending is content only. The project is first normalised in memory
  (identities for elements without one, meta URIs refreshed) and planned.
  If that plan only updates files in place, each file keeping its element
  (a comment written by hand, a field with no identity yet, a reference to
  an element renamed by hand whose file was renamed too), only files whose outcome differs between it
  and the plan after the change are written (and any file that newly
  writes an identity a written file refers to); the rest is left for `fmt`
  and reported once as `model.pending_fmt` (info, hint `domainforge fmt`).
  If it creates, deletes or moves a file, or moves an identity between
  files (a rename or swap by hand, a copied or added file), the edit writes
  the whole normalisation with its change, as `fmt` would, and reports
  `model.normalised` (info) listing the extra files. If the project has a
  structural problem (a reserved or invalid name, two files for one name),
  the edit that fixes it writes the whole changed model, gated as usual on
  the result; an unrelated edit is refused until it is fixed.
  Stale names in references are left for `fmt` either way.
- **Safety net.** Before writing, an edit loads its planned result in
  memory. It is refused with `model.conflict` (exit 5, hint `domainforge
  fmt`) and nothing is written if an element the files held would be lost
  though the change kept it, an element the change removed would remain, or
  the files would gain a structural problem (a duplicate name or identity,
  a file that does not read) they do not have now. `apply` and `fmt` get
  the same check without the removal case: no element on disk may
  disappear and no structural problem may appear.
- **`action`** says whether the change altered the model: `unchanged` when
  it did not (an add with `--if-not-exists` of an existing element, an edit
  to the current values), whatever else is pending.
- **Gating.** A change that would leave a structural error is refused
  (exit 1, every problem listed); semantic problems (an unknown type, say)
  come back with `ok: true`, as for `apply`. A conflict with the disk
  (`model.conflict`, exit 5) is found before any confirmation.
- **Problems are what the change introduces**: those validation finds after
  it, on the normalised project, that it did not find before, matched by
  code, element URI and message. For a rename or move, the renamed
  element's old and new names are blanked out of messages before matching,
  so a problem that only changes its wording is not new; problems about
  its name itself (`glossary.*`, `model.bad_name`) are always reported.
  `validate` reports everything; `totals` counts it (below). `apply` and
  `fmt` go through the same path without normalising first, write every
  file that differs and report every problem, as before.
- **Confirmation.** Removals (`rm`, `context rm`, `object rm`, `object
  field rm`, `term rm`, `req rm`) need `yes` (`--yes`). Without it nothing
  is written, and the error (exit 2) is a `confirm.required` problem
  followed by every problem the removal would leave, so an agent can see
  what breaks before confirming; its hint is the command with `--yes`. A
  dry run needs no `yes`, nor does removing a relation (`rm 'A -> B'`,
  `context unrelate`) or a link (`req unlink`): nothing refers to those. On
  a terminal (stdin and stderr), without `--no-input` and in text mode, the
  CLI asks instead: what needs confirming in a few words, what it would
  break, then `Go ahead? [y/N]`. `project delete` is never asked: it needs
  the name typed too (`--confirm-name`). Messages name no CLI flags; the
  text renderer appends the flags that confirm to a `confirm.required`
  message, keyed on the code and the command's input: `(--yes)`, or
  `(--yes --confirm-name NAME)` for `project delete`.
  - **A removal's problems never hint to undo it.** A problem the removal
    would leave (listed after `confirm.required`, and reported with the
    result under `--yes`) that is there because a referrer still names
    what is removed gets the referrer's fix, never the command that
    re-creates the removed element: a field typed with a removed object
    (`model.unknown_type`), `domainforge object field edit
    Lending.Loan.copy --type <type>, or domainforge object field rm
    Lending.Loan.copy`; a transition fired by a removed event
    (`machine.unknown_event`), `domainforge machine transition edit
    'T' --event <Event>, or domainforge rm 'T'`; a flow's step, instance or
    failure naming a removed object (`flow.unknown_object`), `domainforge
    flow show F` (the flow commands then fix it). Core rewrites the hints
    of the problems the removal introduced (the edit path's new-problem
    diff already knows them), matching each to a removed element by the
    referrer's URI and the name it holds, never by message text. A
    forward reference that was never there (`type: Invoice` before
    `Invoice` exists) keeps `object add`'s hint.
- **Idempotency.** Adds fail with `model.exists` (exit 5) unless
  `--if-not-exists`, which then changes nothing (`action: unchanged`). A
  context or object whose name differs only in case or underscores
  (`Order_Line`, `orderline`) counts as the same. Linking, relating,
  mapping and editing to the current values change nothing too.
- **The result** (`EditOut`) has the `action` (`created`, `updated`,
  `renamed`, `moved`, `removed`, `unchanged`), the `element` as it is named
  now and its `uri`, with `element_ref` (`kind`, `label`, `uri`, `paths`:
  the files that hold it) for programs; `also` and `also_refs`: elements
  removed with it (a context's objects and flows, a machine's states and
  transitions, a flow's steps, a requirement's links) and
  references it broke (`rm`) or rewrote (`rename`, `object mv`); each
  `also_refs` entry says which in `relation`: `removed`, `broken` (kept,
  now pointing at a missing element), `rewritten`, `created` (a
  transition's new event), `changed` (another state no longer initial),
  `linked` or `unlinked` (`req link`, `req unlink`, `rule link`, `rule
  unlink`); text output prints it
  after the element, `also object Payments.Payment (removed)`; `files`;
  and `totals` (`errors`, `warnings`, `info`): every problem in the model
  after the write, so a front end can update its summary without
  validating again. They count the model as written plus the pending
  normalisation (identities, refreshed URIs); when `model.pending_fmt` is
  reported, `validate` on the files may differ by the `meta.*` warnings
  that normalisation would clear.
- **Reads and downloads.** Edits, `schema map` and `validate` never
  download the schema database: they check through the installed one or
  report `model.schema_unchecked`. `schema search` and `schema suggest`
  may install it first when `db.auto_pull` and `db.url` are set, as the
  first search always could.
- **`context edit`** changes a context's description (`--description`;
  empty clears). **`object show --source`** (`source`) also returns the
  object's file as it is on disk, for front ends that show it (an
  unreadable file is `file.unreadable`, exit 4). **`term list --usage`**
  adds `usage`: per term, in glossary order, the objects and fields named
  like it or a synonym (`used_by`) and like a forbidden word
  (`forbidden_uses`), in one read (`term show` per term gives the same).
- **References** by meta URI must carry the project's namespace and the
  path shape of the element's kind (`df://ns/ctx`, `/ctx/Object`,
  `/ctx/Object/field`, `/glossary/Term`, `/requirements/REQ-nnn`); others
  are `model.not_found`.

### schema suggest

`schema suggest Ctx.Obj` is the mapping view. It reads the project and the
database and writes nothing.

- **Without `--type`, for an unmapped object**, it ranks schema.org types:
  a hybrid search for the object's name (split into words), description and
  field names, keeping types and enumerations (`types`, default 10).
- **With `--type`, or for a mapped object** (its mapping is the type), it
  scores every property of the type, its own and inherited, against each
  field (`fields[].candidates`, default 3 per field, best first). Each
  candidate has `score`, its `name` part, its `semantic` part, `from` (the
  type that defines it) and `range`; each field shows its current `schema`
  and `custom`.

For a field f and a property p:

```
name     = max(cover, levsim)
cover    = (shared words / f's words) · (shared words / p's label words)
levsim   = 1 - editdistance / longer length when above 0.7, else 0
desc     = share of f's words (its name and description, and the name and
           mapped type of the object it holds) found in p's label or description
lexical  = 0.85·name + 0.15·desc
semantic = clamp((cos(f, p) - 0.25) / 0.5, 0, 1)
score    = 0.5·lexical + 0.5·semantic      (lexical alone without embeddings)
         + 0.3 if p's range holds the mapped type of the object f holds
         + 0.1 if p's range holds f's primitive as a schema.org data type
           (datetime is DateTime, string Text, integer Integer, ...)
           (a range bonus only when lexical or semantic is above 0)
score    capped at 1, rounded to 3 places; candidates under 0.2 are left out
```

`cover` makes one shared word weak when either side has more (`id` in
`paymentMethodId` is a third of the label). An identity field gets only
identifier properties, with a name part of at least 0.6: `identifier`,
`sku`, or a label ending in `id`, `number` or `code` whose other words name
the object or its type (`orderNumber` for an `Order`), never another
thing's ID (`taxID`, `paymentMethodId`). `next` proposes mapping a field
only when its best candidate scores 0.6 or more, and never an identity
field (often an internal key: its candidates are listed, the choice is
left to you).

**A batch** (`schema suggest --all`, or `--context C` for one context's
objects; MCP `all: true` or `context`) gives one row per target in one
envelope, `data.targets` (a flat list, model order; `data.batch` is true,
`types` and `fields` empty, `for` the context or empty): each unmapped
object (`kind: object`, its `types` ranked as above) and each unmapped,
non-custom field of a mapped object (`kind: field`, its `candidates`
against the object's mapping, `type`). An unmapped object's fields are not
rows: there is no type to score them against until it is mapped. Each row
is exactly what single suggest gives that object or field (`-n` applies per
row), with its own `mode`; the batch's `mode` is `hybrid` only when every
row's is. A batch takes no `--type`, and an object with a batch flag is a
usage error (`model.bad_value`), as is no object and no batch flag.

- The rows are counted before the database is read: more than 200 is
  `schema.suggest.too_large` (exit 2, nothing read; narrow it to a context
  or one object).
- Mapped objects of one type share one property match (one embedding
  call; 200 rows stay under the hosted API's 1024 texts); each unmapped
  object is one type search (the seam has no batch search, so a batch
  makes at most 200). A search that fails (no database, a cancel) fails
  the batch, as it does single suggest.
- A 30-second budget bounds the calls, as a deadline on their context
  (so one slow call cannot overrun it) and between them: past it the rows
  not reached are left out and one `schema.suggest.unfinished` warning
  counts them (exit 0). The caller's cancel still fails the batch.
- A mapping the database does not have, or that is not a type, is a
  warning on each object mapped to it (its code, `schema.not_found` or
  `schema.wrong_kind`), and its fields get no rows; the other rows still
  come. Any other error (a failed auto-pull, the hosted API's
  `api.too_large` or `api.bad_request`, a mapping that is not a schema.org
  id) fails the batch with single suggest's exit, at the first call.
  `search.semantic_disabled` is said once.
- `next` proposes up to 10 mappings in row order: an object's best type,
  a field's best candidate under the same rule as single suggest.

Words split names at case changes, digits and underscores, in lower case
with a plural `s` and a past `-ed` dropped (`orderedItems` is `order
item`); descriptions lose stopwords. `cos` compares the field's text (`placed at: when it was
placed`, embedded as a query) with the property's stored vector, through
the same embedding server and parity check as search; without one, `mode`
is `keyword` and a `search.semantic_disabled` warning says why. The
weights are a first guess, checked against a subset of the real schema.org
30.1 vocabulary (`internal/schemadb/schemadbtest/testdata/checkout-30.1.jsonld`, the
terms the checkout example touches; `TestSchemaSuggest_RealVocabulary`)
keyword-only and with the fake embedder; they are untested with a real
embedding server, and a labelled set should retune them.

## validate

`validate` returns problems in the usual envelope. It is a gate
([contract.md, Checks](contract.md#checks)): errors, a stale import pin
(`import.changed`) among them, make it exit 1; warnings do not. With
`--report` it exits 0 whatever it finds (a stale pin is then a warning). A project that does not load at
all fails as any command on it does: there is no report to make. Each problem's location is `file:line (Element.field)`
(`contexts/ordering/objects/order.yaml:10 (Order.customer)`); elements not
yet written have no line. A problem about an element that has an identity
also carries its meta URI in `uri`, so a front end can find the element by
fragment whatever its line is now. The checks:

| Code | Severity | Kind | Check |
|---|---|---|---|
| `model.duplicate_name` | error | structural | two objects, contexts, fields of one object, terms, requirement IDs, machines of one object, states of one machine, transitions of one machine (`From:Event:To`), rules of one object, flows of one context, steps of one flow or instances of one flow share a name in one scope (terms and requirement IDs across shards too), or two names map to the same file (`OrderLine`, `Order_Line`) |
| `model.duplicate_relation` | error | structural | a context has two relations to the same context |
| `model.bad_name` | error | structural | a context, object, field, machine, state, flow, step (command) or flow instance name is empty or not an identifier, or a rule has no ID; any name, ID, glossary term or part of a name reference is over 128 bytes A warning (not structural) for a rule test case named by a number |
| `model.reserved_name` | error | structural | a context is named `glossary` or `requirements`, or an object is named after a primitive, `ref` or `list` |
| `model.invalid` | error | structural | more than 64 effects on one transition, or an effect key that is not an identifier; a value outside its vocabulary: object kind, relation kind or role, requirement ID or status, rule ID (`R-nnn`), severity or test expectation; a missing project name; a namespace that is not reverse-DNS style (two or more dot-separated labels of letters, digits and hyphens: `com.example.checkout`); text that is not UTF-8 (a field's pattern and format included); a pattern over 4 KiB or a format over 128 bytes; an empty enum value or a duplicate one ([Objects](#objects), Enum items). More than 64 sources on an element, a source field over its limit or holding a hidden rune or line break ([Sources](#sources-citations-and-code-locations)); an `external_id` over 128 bytes, not one line, with space at an end, starting with `-`, or shaped like `REQ-nnn`, `R-nnn`, `Name:REQ-nnn` or `df:`; a shard or shard directory that is a symbolic link; a `sources.base` that is not `..` segments then a clean path |
| `model.bad_type` | error | structural | a field type does not parse (`list<`, `ref uuid`, `ref list X`) |
| `model.unknown_type` | error | semantic | a field type is neither a primitive nor a known object |
| `model.unknown_context` | error | semantic | a relation or a qualified reference names a missing context |
| `model.schema_unknown` | error | semantic | a `schema:` mapping is not in the pinned schema.org database (a warning when the installed database is another release; see below) |
| `req.unknown` | error | semantic | an object links a requirement that does not exist |
| `req.duplicate_external_id` | error | semantic | two requirements have one `external_id` (ignoring case) |
| `model.too_large` | error | structural | more than 1024 shards in a shard directory |
| `model.layout_bad_name` | error | semantic | a file in a shard directory ends in `.yaml` or `.yml` (any case) but is not a shard name; it is not read |
| `model.layout_ignored` | info | | another entry in a shard directory (a subdirectory, a dot file, another extension) is not read |
| `model.shard_default` | info | | a new term or requirement went to the fallback shard; lists every shard |
| `term.reserved_colon` | warning / error | semantic | a term's name holds `:`, which imports use as their qualifier (`RLTO:Tenant`): an error when the part before the first colon is an import's name ([Federation](#federation-imports)), a warning otherwise |
| `import.*` | | | the imports' checks: their load problems, qualified names, the inlined closure and stale pins ([Validate and generation](project-federation.md#validate-and-generation)) |
| `source.empty` | error | semantic | a source with none of `ref`, `path` and `url` |
| `source.bad_url` | error | semantic | a source's `url` is not an absolute `http` or `https` URL with a host, or carries user information or white space |
| `source.bad_path` | error | semantic | a source's `path` is not a clean relative path |
| `source.bad_line` | error | semantic | a source's `line` is not 1 to 2^31−1, or it has a `line` without a `path` |
| `source.url_token` | warning | | a source's `url` has a query parameter named like a credential (`token`, `key`, `secret`, …) |
| `source.duplicate` | warning | | two sources of one element are equal but for `note` |
| `schema.out_of_domain` | warning | | a field is mapped to a property schema.org does not define on its object's mapped type or any supertype (`totalPaymentDue` on an `Order`); checked only with a database of the pinned release |
| `model.schema_unchecked` | warning | | the mappings could not be checked (no database installed, or it failed); reported once |
| `model.format_unchecked` | info | | a field's `format` is a JSON Schema format with no definition in DomainForge yet, so its values are not checked (`uuid`, `uri`, `email`, `date`, `date-time`, `time`, `ipv4`, `ipv6`, `hostname` and `uri-reference` are: [Formats](project-behaviour.md#formats)); one per field |
| `model.schema_version_mismatch` | warning | | the installed database is not the release `schemaorg_version` pins |
| `ddd.entity_without_aggregate` | warning | | an entity with no owning aggregate, or whose `aggregate:` names a missing object, an object in another context, or one that is not an aggregate |
| `model.relation_mismatch` | warning | | both contexts declare their relation, with different kinds, or both on the same side (two upstreams or two downstreams) of a kind with sides; declaring the other side is optional |
| `ddd.aggregate_by_value` | warning | | an aggregate embeds another aggregate instead of `ref` (other kinds may embed one) |
| `ddd.value_object_identity` | warning | | a value object has an `identity` field |
| `ddd.multiple_identity` | warning | | an object has two or more `identity` fields: composite identity is not modelled, and a `ref` to it holds the first ([Formats](project-behaviour.md#formats)) |
| `glossary.forbidden_synonym` | warning | | an object or field name is a forbidden synonym |
| `glossary.missing_term` | info | | an aggregate's name is not in the glossary |
| `meta.stale_name` | warning | | a name in a reference or URI path no longer matches the element its fragment points to (a hand rename); the fix rewrites the name |
| `meta.dangling` | warning | | a `meta` fragment points to an element that no longer exists; the name is resolved instead |
| `meta.duplicate_id` | warning | | two elements carry the same fragment (a copied file); the copy gets a new ULID on the next write |
| `meta.bad_id` | warning | | a `meta` fragment is not a ULID; the element gets a new one on the next write |
| `model.ignored_file` | info | | a `.yml` file or a directory in `objects/` is not read |
| `machine.no_initial`, `machine.multiple_initial` | error | semantic | a machine has no initial state, or more than one |
| `machine.unknown_state` | error | semantic | a transition names a state its machine does not have (or none) |
| `machine.unknown_event` | error | semantic | a transition has no event, or names an object that does not exist |
| `machine.bad_command` | error | semantic | a transition's command is not an identifier, or one command names two events in a machine |
| `machine.unknown_field` | error | semantic | a machine is bound to no field, or to one its object does not have |
| `machine.not_an_event` | warning | | a transition's event is not an `event` object |
| `machine.state_mismatch` | warning | | the status field's enum and the machine's states differ |
| `machine.unreachable_state` | warning | | no chain of transitions reaches a state from the initial one |
| `machine.dead_end` | warning | | a state that is not terminal has no way out |
| `machine.terminal_exit` | warning | | a terminal state has a transition out |
| `machine.overlapping_guards` | warning | | two transitions from one state on one event can both fire (one unguarded, or the same guard) |
| `machine.wrong_kind` | warning | | a machine on an object that is not an aggregate or entity |
| `machine.field_type` | warning | | a machine's status field is not text |
| `machine.shared_field` | warning | | two machines of one object are bound to one field |
| `machine.effect_unknown_field` | error | semantic | a transition's effect sets a field its object does not have |
| `machine.effect_status` | error | semantic | an effect sets the status field of one of its object's machines |
| `machine.effect_identity` | error | semantic | an effect sets an identity field |
| `machine.effect_type` | error | semantic | an effect's expression does not parse or type-check, or its type is not assignable to the field's (a string literal outside the field's enum included), or a literal that reads nothing (a number, list or map) is not a valid value of the field, as a `with:` value is checked (`{'amount': 1}` on a `Money` whose `currency` is required) |
| `machine.effect_conflict` | error | semantic | two machines of one object set the same field on transitions of one event |
| `model.unknown_payload_key` | warning | | a rule case's payload sets a key its object does not declare |
| `rule.type_error` | error | semantic | a rule or guard does not parse, type-check, or give a bool |
| `rule.test_failed` | error | semantic | a rule's test case is not what it expects, or cannot be evaluated |
| `rule.duplicate_id` | error | semantic | two objects have a rule with one ID (a copied file) |
| `rule.bad_constraint` | error (warning for an unknown format, or an enum value not of the field's type) | semantic | a field constraint does not suit the field's type, or min > max, or a pattern does not compile |
| `rule.number_equality` | info | | a rule or guard compares a `number` (a binary double) with `==` or `!=`: `0.1 + 0.2` is not `0.3` in doubles; a `decimal` field compares exactly ([Exact decimals](project-behaviour.md#exact-decimals)) |
| `rule.unchecked` | warning | | expressions were not checked: no checker (library callers), or it could not be built; reported once |
| `rule.not_run` | warning | | N rule cases were not run because the validation's 30-second budget ran out (or it was cancelled), the count also `data.not_run`; reported once, and an edit reports it only when the budget ran out after the change and not before (compared by the code, never the message). A flow instance's `with:` value the budget did not finish is not this warning but a `flow.with_value` error ("its constraints were not checked"): it fails closed |
| `flow.unknown_object` | error | semantic | a step's or an instance's aggregate, a step's event, or a failure's or interruption's event, is not an object |
| `flow.wrong_kind` | warning | | a step's or instance's aggregate is not an aggregate or entity, or an event not an `event` |
| `flow.unknown_instance` | error | semantic | a step's, failure path's or interruption's `instance:` or `instances:` (or a step's `holds` or `releases`) names no instance of its flow |
| `flow.unknown_state` | error | semantic | an instance's `start` is not a state of its aggregate's machine (or, with several machines, not `Machine/State`) |
| `flow.bad_step` | error (warning when it names neither, or names by `aggregate:` an object the flow declares instances of) | semantic | a step names two of `aggregate`, `instance` and `instances`, or repeats a name in `instances` |
| `flow.bad_target` | error | semantic | a failure path or interruption names both `instance` and `instances`, or repeats a name in `instances` |
| `flow.duplicate_failure` | warning | | two failure paths of one step have one `when` (compared trimmed): `flow failure edit\|rm` refuse that text as ambiguous (exit 2, listing their numbers) and take the number; the TUI and the playground send the number then |
| `flow.failure_unreachable` | warning | | a step has failure paths but its delivery can never be blocked ([the definition](project-behaviour.md#what-a-flow-means)) |
| `flow.bad_lock` | error | semantic | a step repeats a name in `holds` or in `releases` |
| `flow.lock_unshared` | warning | | a step `holds` an instance that is not `shared`: each run has its own, so no other run can contend and no lock is made |
| `flow.lock_not_held` | warning | | a step `releases` an instance its run does not hold there (no earlier step holds it since the last release, in declared order): nothing is released |
| `flow.lock_redundant` | warning | | a step `holds` an instance its run already holds there, or holds and releases one of its own targets (it keeps nothing, and naming it as a target already refuses another run's lock); holding and releasing an instance it does not target is how a step says it needs it free, and is not warned of |
| `flow.with_unknown_field` | error | semantic | an instance's `with:` sets a field its aggregate does not have |
| `flow.with_value` | error | semantic | an instance's `with:` value is not a valid value of its field (project-behaviour.md, Checking an instance, less top-level required): its type, scale, `enum`, `min`/`max`, lengths, `pattern` or `format`, at any level, a required field inside it absent, or null anywhere; a constraint already `rule.bad_constraint` is left to that problem; or its constraints were not checked because the validation's 30-second budget for `with:` values ran out (fail closed) |
| `flow.with_status` | error | semantic | an instance's `with:` sets the status field of one of its aggregate's machines |
| `rule.case_space` | warning | | a rule case's name has white space around it (`unicode.IsSpace`): `rule case edit` and `rm` name a case by its name (exact first, then trimmed, then its number) |
| `flow.failure_space` | warning | | a failure's or interruption's `when` has white space around it (`unicode.IsSpace`, U+0085 included): `flow failure rm` and `flow interruption rm` name one by that text |
| `apply.not_in_document` | info | | `apply`: an element the document leaves out, kept (see [apply and export](#apply-and-export)) |
| `apply.id_in_use` | warning | | `apply`: a document element's fragment is another element's identity; it is matched by name instead |
| `apply.shard_ignored` | warning | | `apply`: the document's `shard:` keys are ignored, because the project keeps that kind in one file (`layout:`) |

**Structural and semantic errors.** A structural error (and
`model.parse_error`) leaves the model unsavable or ambiguous: files that
would collide or not read back, names that are not names, values outside
their vocabulary. Every write (`apply`, `fmt` and the edit commands)
refuses a model with one: exit 1, nothing written. A semantic error says the
model is incomplete or inconsistent (a field typed `ref Invoice` before
`Invoice` exists). Writes report semantic errors with their result but go
ahead (`ok: true`, exit 0), so a model can be built up one step at a time;
`validate` still exits 1 on any error.

**Schema checks never download.** `validate` and `apply` look up every
mapping in one query against the installed database. With none installed
they report `model.schema_unchecked` (hint `domainforge db pull`, or with
no `db.url` the one in [Hints](#hints)), even when
`db.auto_pull` would install one for `schema search`. When the installed
database is another release than `schemaorg_version` pins, unknown terms
are warnings and `model.schema_version_mismatch` says why (hint `domainforge
db pull --version <pinned>`).

Reading a project can fail before validation with `model.parse_error`
(exit 1, above; at most 100 are listed, then one "and N more"),
`model.reserved_name`, `project.unreadable` (exit 4), or `project.not_found`
(exit 3: no `domainforge.yaml`, or one without `project:`). Writes can also
fail with `model.conflict` (exit 5, above), `project.write_failed` (exit 4),
and, for library callers, `model.missing_id` or `model.render_mismatch`
(exit 70).

### Hints

A hint is the command
that fixes the problem (contract.md, Problems); these are the rules for
the hints that led newcomers astray.

- **A type that is almost a name.** `model.unknown_type` on a field whose
  type is close to a primitive or an object suggests it instead of
  creating an object of that name: `Loan.title: type strin is neither a
  primitive nor an object in Lending (did you mean string?)`, hint
  `domainforge object field edit Lending.Loan.title --type string`.
  - Candidates: the primitives (`model.Primitives()`, in that order),
    then the objects of the context the type names (the field's own when
    it is bare), by name. A `ref X` considers objects only; `list` and
    `ref` are kept in the suggestion (`list strin` → `list string`).
  - Distance: Levenshtein over the names compared ignoring case (so
    `String` suggests `string` at 0); a suggestion needs distance at most
    1 for a name of up to 4 runes, at most 2 above that, and the name at
    most 64 bytes (longer are never compared). The smallest distance
    wins; a tie goes to a primitive, then to the earlier candidate. One
    function, `model.Nearest`, shared with `schema suggest` (its
    `levenshtein` moves from core to model).
  - The existing rule comes first: a bare name that is an object of
    another context still suggests `Context.Name`. With no candidate near
    enough the hint stays `domainforge object add Ctx.Name --kind
    <kind>; the type resolves once it exists` (a forward reference).
- **A status field built before its states.** `machine.state_mismatch`
  gives one hint that never removes what was written:
  - the machine has no states yet: no `state_mismatch` at all (nothing to
    compare). `machine.no_initial`'s hint then adds the first enum value
    as the initial state: `domainforge machine state add
    'Lending.Loan#lifecycle' Requested --initial` (the state named from
    the value: `requested` → `Requested`, `in_progress` → `InProgress`;
    a value that makes no identifier keeps today's `<State>` hint);
  - only enum values with no state (the machine is being built state by
    state): the message says which values have no state yet and the hint
    adds the next one, `domainforge machine state add
    'Lending.Loan#lifecycle' Returned`;
  - only states missing from the enum: the hint sets the enum to the
    enum as written plus the missing values, in the states' order
    (`--enum requested,active,returned`), never a subset;
  - both: the hint sets the enum to the states' values (today's
    `stateEnum`), which is never empty since there are states.
- **A guard that reads a field its event lacks.** A guard or effect type
  error on `event.F`, where the transition's event is an object of this
  project without the field `F`, hints `domainforge object field add
  Ctx.Event F <type>` instead of editing the guard. The field comes from
  CEL's parsed AST (the `event.F` select at the error's offset), never
  from the message text, the same reading `rule typecheck --new-event` makes.
  `machine transition add` that creates the event also says so in its
  result, `also object Lending.HandOut (created, no fields)`, and its
  problems carry that hint: the guard fails to type-check until the
  field is added, which is expected while building. `model.ExprIssue`
  carries only a message and a position today, so the Expressions seam
  gains the select's field name (`ExprIssue.EventField`, filled by
  `internal/expr` from the checked AST when the undefined field is a
  select on `event`); `rule typecheck --new-event` reports the same type
  error before the add, and gets the same hint.
- **No schema database.** The hint of every "the database is not
  installed" problem (`db.unavailable`, `model.schema_unchecked`, `schema
  map`'s) is the Schema seam's: core copies it from the seam's exit-4
  error instead of writing `domainforge db pull` itself, since only the
  seam knows `db.url`. model's `checkSchema` writes the hint today with
  a nil lookup; `model.Options` gains `SchemaHint`, which core's
  `validateWith` fills from `schemaLookup`'s error. With `db.url` set it is `domainforge db pull`; with
  it empty, `domainforge config set db.url github://SandwichLabs/domainforge,
  then domainforge db pull` (the published source:
  [schema-db.md](schema-db.md#from-a-github-release)), which `db.no_source`
  uses too (no longer `OWNER/REPO`). The TUI's Schema workspace shows the
  same text.

- **A reference that names nothing.** `model.not_found` (exit 3) for a reference hints the list
  of the nearest thing that does exist, never `domainforge export`, and says which name was
  probably meant.
  - The kind: `--kind` when given (a noun command gives its own), else read from the reference's
    shape, the way `resolve` reads it. `#` makes a machine, then `/State` a state and
    `/From:Event:To` a transition; `R-nnn` or `rule:` a rule; `REQ-` a requirement; `A -> B` a
    relation; `flow:`, or a `/` after `Context.Name`, a flow or step; `A.B.c` a field; `A.B`
    an object or a flow; a bare name a context, object or term.
  - The hint lists the parent: the longest prefix of the reference that resolves. A field under
    an object that exists hints `domainforge object show 'A.B'`; a state or transition under a
    machine, `domainforge machine show 'A.B#m'`; a step, `domainforge flow show A.F`; an
    object, flow or machine in a context that exists, `domainforge context show A`; anything
    whose context does not exist, `domainforge context list`. Otherwise the kind's list, as
    today (`domainforge rule list`, `domainforge req list`, `domainforge term list`). A meta URI
    keeps `domainforge export`, the only command that prints every URI.
  - The name meant: `model.Nearest` (the distances above) over the names of that kind under the
    same parent (a bare name: contexts, then objects, then terms, so a tie goes to the context).
    Only the kind asked is offered, so following the name resolves: `flow rm Ordering.Ordr` gets
    no `Ordering.Order` (an object), `object show Ordering.PlaceOrdr` no flow; `A.B` with no
    kind given offers either. A machine, state or transition reference without its `#` gets
    none, but `machine rm A.B` for an object with one machine gets `A.B#lifecycle` (hint
    `domainforge machine list --object A.B`). A rule's or a requirement's ID gets none: `R-009`
    is not a typo of `R-001`.
    The message ends `(did you mean Lending.Loan?)`, as for types; the hint stays the list, which
    runs whatever was meant. `rename Lending.User Address` in a project whose `Lending` holds
    `Loan` and `Copy` is `Lending.User is not in this project`, hint `domainforge context show
    Lending` (no name is near), and `rename Lending.Lon Loan2` there gains `(did you mean
    Lending.Loan?)`.
- **A hint is the next step that works.** Following a hint as printed must not end in a second
  error the first could have named.
  - A command checks what exists before what is missing from its input, when the missing part's
    hint would repeat the command: `object add Sales.Order` in a project with no `Sales` is
    `model.not_found` for the context, hint `domainforge context add Sales`, never the kind
    hint that would then fail on the context.
  - A hint that repeats the command with a fix (`--kind aggregate` added, `--yes` added) is
    rendered from the whole input, so it keeps every flag given (`--description` too). Core
    cannot import `internal/cliform` (which imports core), so the front end hands core the
    renderer, `Deps.CommandLine` (cliform's `Args`, the seam the project-not-found hint uses),
    wired where the CLI builds its Deps, which `mcp`, the bridge and the TUI share. With none, or
    when cliform refuses the input (one with an MCP-only input set), core writes the short form
    it writes today.
  - A placeholder in a hint is `<Name>` in the reference's own casing (`<State>`,
    `<Context.Object.field>`), and stands only for a value only the user knows. A hint about one
    field names it when core knows it: `rule.number_equality` names the compared field from
    the checked AST (a select on the object), else `<Context.Object.field>`, never
    `CONTEXT.OBJECT.FIELD`.
  - `init` where a project already is (`project.exists`) hints `domainforge project show`, which
    shows it, not `domainforge validate`.
  - A test follows the hints: a table of failing commands (these cases and the usage errors of
    [contract.md, Help and usage errors](contract.md#help-and-usage-errors)) runs each one's
    hint and fails when it exits 2 or 3. Each case runs in a fresh copy of its project, with a
    temporary `XDG_CONFIG_HOME` and data directory, `--offline` and `--no-input`; a `<Placeholder>`
    in a hint is replaced by the case's value for it, or the case says the hint is not run.

## Generation

`gen` generates OpenAPI 3.1 and JSON Schema 2020-12 (and, when enabled,
TLA+ for the TLC model checker and Markdown + Mermaid documentation) from the model into `gen/`, recording what it wrote in `gen/.manifest`; `gen trace` maps a
generated line back to its element. The commands, the `gen:` settings in
`domainforge.yaml`, the mappings and the trace are specified in
[generation.md](generation.md).

## The checkout example

`examples/checkout/` is the reference project, in this layout with its
`meta:` sections: the exit script, `scripts/checkout.sh` (`task
example`; `TestCheckoutScript_BuildsTheExample` runs the same commands
in-process), builds it end to end from an empty directory with the edit
commands only and checks that validate finds no errors, that applying
`model.yaml` would change nothing, and that `export | apply` is a no-op. The
playground's New from example and `init --template commerce` start from it. A test loads it, validates it
with no errors, and saves it into a fresh directory byte for byte.
It has the Order lifecycle (Draft → Placed → Paid → Shipped →
Delivered, Cancelled from Draft or Placed, Refunded from Paid, with the
guard `event.amount == total` on Placed → Paid, an event object per
transition and the commands place, pay, ship, deliver, cancel and refund), the rules R-001 (the total is the sum of the lines; an
invariant) and R-002 (one currency) with passing and failing cases, the
constraint `OrderLine.quantity` 1–99, and the `PlaceOrder` flow; the script
builds those with `machine`, `rule` and `flow` commands too, and validate
finds no unreachable state, dead end or failing case in them.
Its generated output is committed, `examples/checkout/gen/`: the
script ends with `gen all`, checks the result is that directory byte for
byte and that a second run changes nothing, and a Go test regenerates it in
memory (`go test ./internal/gen -update` rewrites it).
`examples/checkout/model.yaml` is the same model as one `apply` document,
without `meta:`; the loader ignores it. A CLI test runs `init Checkout`
then `apply -f examples/checkout/model.yaml` and gets the example's model
(identities aside), validating clean.
