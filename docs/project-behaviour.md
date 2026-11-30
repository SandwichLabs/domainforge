# Machines, rules and flows

DomainForge models behaviour beside the structure: an aggregate's lifecycle
(a state machine), business rules, field constraints, and flows (use cases).
All of it is plain YAML in the project files, round-trips through `export`
and `apply` like the rest, and is checked by `validate`.

Part of the [project format](project-format.md): the files, identity and
references in general, `apply` and `export`, the commands and validation
are there; how the tla target translates what is here is in
[tla.md](tla.md).

- [Where things live, and why](#where-things-live-and-why)
- [Machines](#machines)
  - [Effects](#effects)
- [Rules](#rules)
  - [Formats](#formats)
  - [CEL](#cel)
  - [Why a rule failed: traces](#why-a-rule-failed-traces)
- [Exact decimals](#exact-decimals)
  - [The decimal type](#the-decimal-type)
  - [`scale:`](#scale)
  - [Decision table](#decision-table)
  - [How decimals are checked](#how-decimals-are-checked)
  - [Decimal payloads](#decimal-payloads)
  - [Decimal results](#decimal-results)
  - [Migration to exact decimals](#migration-to-exact-decimals)
  - [Dates](#dates)
- [Rule kinds](#rule-kinds)
  - [Enforcement](#enforcement)
- [Flows](#flows)
  - [Instances and interruptions](#instances-and-interruptions)
  - [Locks: `holds:` and `releases:`](#locks-holds-and-releases)
- [What a flow means](#what-a-flow-means)
  - [A failure path no guard can take](#a-failure-path-no-guard-can-take)
- [Identity, URIs and references](#identity-uris-and-references)
  - [Removal and renames](#removal-and-renames)
- [Analysis and simulation](#analysis-and-simulation)
  - [Every machine of the object takes the event](#every-machine-of-the-object-takes-the-event)
  - [Effects in a simulation](#effects-in-a-simulation)
  - [A rule on an object: `evalRule`](#a-rule-on-an-object-evalrule)
  - [Rules in a simulation](#rules-in-a-simulation)
  - [Simulating in a flow](#simulating-in-a-flow)
  - [Running a flow](#running-a-flow)
- [Evaluating outside DomainForge](#evaluating-outside-domainforge)
  - [Checking an instance](#checking-an-instance)

## Where things live, and why

- **Machines and rules are part of their object** and are written in its
  file (`machines:`, `rules:`). A lifecycle is bound to one of the object's
  fields and a rule reads its fields, so they change with it: renaming or
  moving the object moves them with no reference to rewrite, removing it
  removes them, and a diff of the aggregate shows its behaviour beside its
  structure.
- **Flows are a context's, one file each** (`contexts/<ctx>/flows/<flow>.yaml`,
  kebab-case like objects). A flow is large, crosses objects and often
  contexts, and has no single owning object; one per file keeps diffs
  small, and the context directory carries it through a context rename or
  removal.
- **Field constraints are on the field** (`min`, `max`, …): they are the
  rules JSON Schema already expresses.

## Machines

```yaml
# contexts/ordering/objects/order.yaml (after fields:)
machines:
  - name: lifecycle                    # an identifier; lifecycle by default
    field: status                      # the object's field that holds the state
    description: An order from checkout to delivery.
    states:
      - {name: Draft, initial: true}   # exactly one initial state
      - {name: Placed}
      - {name: Paid}
      - {name: Delivered, terminal: true}
    transitions:
      - from: Placed
        to: Paid
        event: PaymentReceived         # an event object: Name, or Context.Name
        guard: event.amount == total   # CEL, optional
        actions: [Mark the order paid] # optional prose
```

- **Keys:** a machine has `name`, `field`, `description`, `sources`,
  `states`, `transitions`; a state `name`, `initial`, `terminal`,
  `description`; a transition `from`, `to`, `event`, `command`, `guard`,
  `effects`, `actions`, `description`, `sources`.
- **`command`** (optional) is the verb that asks for the transition
  (`cancel`, `pay`): an identifier, which names the generated action
  operation (`POST /orders/{id}/cancel`). Transitions with one command must
  fire one event (`Draft → Cancelled` and `Placed → Cancelled` on
  `OrderCancelled` may both be `cancel`); otherwise, or when it is not an
  identifier, it is `machine.bad_command` (error, semantic).
  (`event`, not `on`: YAML 1.1 readers take `on` for a boolean.)
- **A transition is named `From:Event:To`** (`Placed:PaymentReceived:Paid`):
  that is its key in `meta.machines.<name>.transitions` and in references.
  Two transitions with one name are a `model.duplicate_name`; join their
  guards with `||`.
- **Events are object references** of the object file: they resolve and
  follow renames and moves like field types (they are in `meta.refs`). An
  event of the machine's own context is written bare: `machine transition
  add|edit`, `apply` and `fmt` write `Ordering.PaymentReceived` as
  `PaymentReceived` in Ordering, so one transition has one name; two
  transitions with the same states whose events are one object, however
  spelt, are `model.duplicate_name`.
  `machine transition add` creates an unqualified event that does not exist
  yet, as an `event` object in the machine's context.
- **The status field's `enum`, when it has one, names the states**,
  compared ignoring case, `_` and `-` (`placed` is `Placed`);
  `machine.state_mismatch` warns when they differ (its fix keeps the
  enum's spellings) or when two states are one value (`OnHold`,
  `On_Hold`). Without an enum the states define the values. The status
  field should be text (`machine.field_type`, a warning otherwise), and
  two machines of one object should not share it (`machine.shared_field`).
- **Renaming the status field rebinds the machine; renaming a state
  rewrites its machine's transitions.**

### Effects

A transition may set fields of its object as it fires:

```yaml
transitions:
  - from: Submitted
    to: Submitted
    event: AttemptRejected
    guard: attempts < 3
    effects:                           # field: CEL expression
      attempts: attempts + 1
      lastReason: event.reason
```

- **`effects`** maps a field name of the machine's object (a top-level
  field: `total`, never `total.amount`) to a CEL expression over the
  same variables as the transition's guard: the object's fields, `self`
  and `event`. Keys are written sorted; their order means nothing. A key
  must be an identifier (a field name): any other (`a=b`, a space, `a.b`,
  a newline, an empty one) is `model.invalid` (structural), so `apply`
  and every write refuse it; the editors show such a row read-only. A
  null value in a file is a key left out (absent), as null is elsewhere
  in the files.
- **Assignment is simultaneous.** When the transition fires, every
  effect is evaluated against the object as it was **before** the
  transition (the status field still holds `from`), then all the fields
  are set at once, then the status field is set to `to`. So `{a: b, b: a}`
  swaps two fields. Guards and effects of later transitions, later steps
  of a flow and the object's rules read the new values.
- **Targets.** The target must be a field of the object (an error,
  `machine.effect_unknown_field`, otherwise), not the status field of any
  of the object's machines (`machine.effect_status`: the transition sets
  its own; another machine's status moves only by its own transitions),
  and not an identity field (`machine.effect_identity`).
- **Types.** The expression's CEL type must be assignable to the field's
  ([the table below](#rules)): the same type; an `int` where a `double`
  or a `decimal` is declared, a decimal into a `number` and a double into a
  `decimal` (converted, as payloads are; a value past the field's `scale`
  errs when it is evaluated); for an
  embedded object, that object's type or a map (`{'amount': 1,
  'currency': 'EUR'}`, checked field by field when it is evaluated, or
  at validate when it reads nothing, below); for
  a list, a list whose elements are assignable; `dyn` (checked when it is
  evaluated). A literal that the field cannot hold is a type error too: a
  string outside the field's `enum`, or a value that reads nothing (a
  number, list or map literal, `7`, `['a', 'b']`, `{'amount': 1}`) that
  is not a valid value of the field: [Checking an
  instance](#checking-an-instance)'s per-field check, as for a flow
  instance's `with:` value (`enum` by value, `min`, `max`, lengths and
  `pattern`, every level; so a map literal on an embedded `Money` that
  leaves out its required `currency` is refused). Anything else, and an expression that does not parse or
  type-check, is `machine.effect_type` (error, semantic). There is no
  `null`: setting an optional field makes it present, and nothing
  removes one.
- **Two machines of one object** may both take one event (they move
  together, [What a flow means](#what-a-flow-means)); two of their transitions on
  that event must not set the same field (`machine.effect_conflict`,
  error, semantic), so the order they apply in never matters.
- **Limits** are a guard's: each expression at most 4096 bytes
  (`model.too_large` from the commands, `machine.effect_type` in a file),
  the same CEL cost and time limits, and at most 64 effects per
  transition (more is one `model.invalid` per transition in a file or an
  apply document, structural: a write refuses it, and the type checks of
  that transition's effects are skipped; `model.too_large`, exit 2, from
  the commands). After
  the effects of a transition are applied the object is checked against
  the payload limits (64 KiB, 1024 items, depth 32): an object an effect
  would grow past them is an error of that effect.
- **An effect that errs** when evaluated (it reads a field the object
  leaves out, a cost overrun, a value that does not fit the field, a
  value that is or holds a NaN or an infinity, which no payload can
  carry) stops
  the event as an erring guard does: the transition does not fire, nor
  any after it. A rule that the new values break is no error of the
  effect: rules are checked by `validate` on their test cases, and
  `machine simulate` reports the rules that fail after each transition
  (below).
- **Renames and removals.** Renaming a field renames the effect keys that
  target it (on its object's transitions) and the `with:` keys of the
  instances of its object (below); the expressions are text and are not
  rewritten (like a guard: `machine.effect_type` reports them, and `rm`
  and `rename` list the transition among `also`). Removing a field leaves
  its effects, which become `machine.effect_unknown_field`, and lists
  each transition with one (`broken`).

## Rules

```yaml
# contexts/ordering/objects/order.yaml (after machines:)
rules:
  - id: R-001                          # R-nnn, unique in the project
    severity: warning                  # error (the default), warning or info
    expression: total.amount == lines.map(l, l.price.amount * double(l.quantity)).sum()
    message: The order total equals the sum of its lines.
    requirements: [REQ-001]
    tests:                             # sample payloads: the object's fields
      - name: lines add up
        expect: pass                   # pass or fail
        payload:
          lines:
            - price: {amount: 10, currency: EUR}
              quantity: 2
          total: {amount: 20, currency: EUR}
```

- **A rule's `id` is how people quote it; its identity is a ULID** in
  `meta.rules` (keyed by ID), like a field's. Rule IDs are project-wide:
  `rule add` takes the next free `R-nnn`, and `rule add --id`, `rename` and
  `apply` refuse an ID another object's rule has (`model.exists`, exit 5
  from `rule add`, exit 1 from `apply`). Two rules of one object with one ID
  are `model.duplicate_name` (structural: the meta key). The same ID on two
  objects can still come from a copied file: that is `rule.duplicate_id`, an
  error that does not block writes. The rule that keeps the ID is the one
  whose own meta URI names it with that ID (the oldest such, as ULIDs sort
  by time); every other gets the error, each with its own next free ID as
  its fix (or `domainforge fmt` first, while a copy still shares the
  original's identity). A bare `R-001` naming two rules is ambiguous, and
  the message names each one's object and meta URI.
- **A rule without an `expression` is prose** (enforcement `docs`).
- **A test case is named by its `name`, else by its number** (1 is the
  first): `rule case edit|rm R-001 2`. A name is matched first, so a name
  that is all digits would hide the case of that number: `rule case add`
  and `rule case edit --name` refuse one (`model.bad_name`, exit 2), and
  `validate` warns of one written by hand (`model.bad_name`, a warning,
  so the project still loads) with the rename as its hint. `rule case add
  --case '{"name": …, "expect": …, "payload": {…}}'` (repeatable, at most
  64) adds several cases in one write: all or none.
  A reference is matched as a name exactly first, then trimmed of white
  space, then against the names trimmed, and only then as a number, so a
  name with space around it (written by hand: `validate` warns,
  `rule.case_space`) is the case it names, never a sibling. `rule case
  add` and `rule case edit --name` refuse a name another case of the rule
  has, or has once trimmed (`core.exists`, exit 5).
- **The word is "case".** The file's key is `tests:` (it stays: the
  format does not change), but every message, from `validate` as from
  the commands, calls one a case and names it as `rule case` does: `case
  2 (lines add up) of R-001 expects "maybe"; a case expects pass or fail`,
  never `test 2`. `rule test` keeps its name: it tests the cases.
- **Payloads are plain YAML values.** Mapping keys are written sorted, small
  mappings of plain values inline, and a whole number is an integer however
  it was written (`25.0` is `25`), so YAML and JSON documents read the same.
  A payload's values are converted to the declared types before evaluation
  (an integer where a decimal is declared), so the notation never matters.
- **Field constraints:** `min` and `max` bound `integer`, `number` and
  `decimal`; `min_length` and `max_length` bound text (`string`, `text`,
  `uuid`, `uri`, `email`) and lists; `pattern` (RE2 syntax) and `format` (a
  JSON Schema format: `email`, `uri`, `date-time`, `uuid`, …) apply to text.
  Values of the ten [formats](#formats) DomainForge defines are checked against them.
  A constraint on the wrong type, a `min` above `max`, or a pattern that
  does not compile is `rule.bad_constraint` (error); an unknown format is a
  warning, as is an `enum` value that is not a value of the field's type
  (`high` on an `integer`, `yes` on a `boolean`, `2024-03-01T10:00:00Z`
  on a `date`: generators would write it
  as a string, which no valid instance can be). A pattern over 4 KiB or a format over 128 bytes is
  `model.invalid` (structural: a write refuses it, before compiling it).
  Constraints cannot be cleared through `apply` (a number has no
  empty value); use `object field edit … --min ''`.

### Formats

A text value is checked against its format at run time, as it is against
its `pattern`. The check is on by default and has no off switch: a value
that read as valid before can now be refused ([CHANGELOG.md](../CHANGELOG.md)).

- **Ten formats are defined**, of the JSON Schema formats a field may name
  ([Field constraints](#rules)); each is one RE2 expression over the whole value:

  | Format | A valid value is | Longest |
  |---|---|---|
  | `uuid` | 8-4-4-4-12 hexadecimal digits, upper or lower case or mixed, any version and variant, the nil UUID (`00000000-0000-0000-0000-000000000000`) included; no braces, no `urn:uuid:` | 36 (its grammar) |
  | `email` | the WHATWG HTML standard's "valid email address" (the `input type=email` grammar): an ASCII local part of letters, digits and ``.!#$%&'*+/=?^_`{|}~-``, then `@`, then dot-separated labels of 1 to 63 letters, digits and hyphens, none starting or ending with a hyphen. No quoted local part, no comments, no address literal, no Unicode (`idn-email` is another format) | 254 |
  | `uri` | an RFC 3986 `URI`: a scheme, `:`, a hierarchical part (`//` authority and path, or a path with no `//`), an optional `?query` and an optional `#fragment`, every character as the grammar allows it (a space, a non-ASCII letter or a bad `%` escape is refused). The scheme is required, so `//a/b` and `/a/b` are `uri-reference`s, not `uri`s | 8192 |
  | `date` | an RFC 3339 `full-date`, `YYYY-MM-DD`: a year 0001 to 9999, a month 01 to 12 and a day the month has (29 February only in a leap year: divisible by 4, but not by 100 unless by 400). Year 0000 is refused, as the `date` type does (years 1 to 9999) | 10 (its grammar) |
  | `date-time` | an RFC 3339 `date-time`: a `date`, an upper-case `T`, then a `time`. A zone is required, so `2024-01-15T10:30:00` and `2024-01-15` are not: the `datetime` type takes both, the format does not. Lower-case `t` and `z`, a space for the `T` and `:60` seconds are refused too | 64 |
  | `time` | an RFC 3339 `full-time`: `hh:mm:ss`, an optional fraction (`.` and one or more digits), then `Z` or an offset `+hh:mm` or `-hh:mm`; the offset is required (JSON Schema 2020-12's `time` asks for it), hours 00 to 23, minutes and seconds 00 to 59 | 53 |
  | `ipv4` | four decimal numbers 0 to 255 joined by dots, with no leading zero (`01` is refused, as JSON Schema 2020-12 does: `01.2.3.4` is read as octal by some parsers) | 15 (its grammar) |
  | `ipv6` | an RFC 4291 text form: eight 16-bit groups of 1 to 4 hexadecimal digits, with at most one `::`, and the last 32 bits may be a dotted `ipv4` (`::ffff:192.0.2.1`). No zone id (`%eth0`), no brackets, no prefix length | 45 (its grammar) |
  | `hostname` | an RFC 1123 hostname: dot-separated labels of 1 to 63 letters, digits and hyphens, none starting or ending with a hyphen (a label may be all digits: `1.2.3.4` is a hostname too, as RFC 1123 cannot tell). No trailing dot, no underscore, no Unicode (`idn-hostname` is another format); one label (`localhost`) is enough | 253 |
  | `uri-reference` | an RFC 3986 `URI-reference`: a `uri`, or a relative reference (an authority and path, a path, or only a `?query` and `#fragment`). The empty string is one (add `min_length: 1` to refuse it). The first segment of a relative path has no `:` (`a:b` is a `uri`; `1a:b` is neither) | 8192 |

- **The expressions**, exact (the table in `internal/model` holds these
  strings, and a test holds this document to it). Each is RE2 with no flags,
  and is also a valid JavaScript `RegExp` with no flags or with `u` (not
  `v`, which wants `|` and `{` in a class escaped):

  ```text
  uuid  ^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$
  email ^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~\-]+@[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?)*$
  ```

  ```text
  uri   ^[A-Za-z][A-Za-z0-9+.\-]*:(?://(?:(?:[A-Za-z0-9\-._~!$&'()*+,;=:]|%[0-9A-Fa-f]{2})*@)?(?:\[(?:(?:(?:[0-9A-Fa-f]{1,4}:){6}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|::(?:[0-9A-Fa-f]{1,4}:){5}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){4}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,1}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){3}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,2}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){2}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,3}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}:(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,4}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,5}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}|(?:(?:[0-9A-Fa-f]{1,4}:){0,6}[0-9A-Fa-f]{1,4})?::)|[vV][0-9A-Fa-f]+\.[A-Za-z0-9\-._~!$&'()*+,;=:]+)\]|(?:[A-Za-z0-9\-._~!$&'()*+,;=]|%[0-9A-Fa-f]{2})*)(?::[0-9]*)?(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*|(?:/(?:(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)?|(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)?)(?:\?(?:[A-Za-z0-9\-._~!$&'()*+,;=:@/?]|%[0-9A-Fa-f]{2})*)?(?:#(?:[A-Za-z0-9\-._~!$&'()*+,;=:@/?]|%[0-9A-Fa-f]{2})*)?$
  ```

  ```text
  date          ^(?:(?:000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12][0-9]|3[01])|(?:0[469]|11)-(?:0[1-9]|[12][0-9]|30)|02-(?:0[1-9]|1[0-9]|2[0-8]))|(?:[0-9]{2}(?:0[48]|[2468][048]|[13579][26])|(?:0[48]|[2468][048]|[13579][26])00)-02-29)$
  date-time     ^(?:(?:000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12][0-9]|3[01])|(?:0[469]|11)-(?:0[1-9]|[12][0-9]|30)|02-(?:0[1-9]|1[0-9]|2[0-8]))|(?:[0-9]{2}(?:0[48]|[2468][048]|[13579][26])|(?:0[48]|[2468][048]|[13579][26])00)-02-29)T(?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](?:\.[0-9]+)?(?:Z|[+\-](?:[01][0-9]|2[0-3]):[0-5][0-9])$
  time          ^(?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](?:\.[0-9]+)?(?:Z|[+\-](?:[01][0-9]|2[0-3]):[0-5][0-9])$
  ipv4          ^(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3}$
  ipv6          ^(?:(?:[0-9A-Fa-f]{1,4}:){6}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|::(?:[0-9A-Fa-f]{1,4}:){5}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){4}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,1}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){3}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,2}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){2}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,3}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}:(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,4}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,5}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}|(?:(?:[0-9A-Fa-f]{1,4}:){0,6}[0-9A-Fa-f]{1,4})?::)$
  hostname      ^[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?)*$
  uri-reference ^(?:(?:[A-Za-z][A-Za-z0-9+.\-]*:)?(?://(?:(?:[A-Za-z0-9\-._~!$&'()*+,;=:]|%[0-9A-Fa-f]{2})*@)?(?:\[(?:(?:(?:[0-9A-Fa-f]{1,4}:){6}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|::(?:[0-9A-Fa-f]{1,4}:){5}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){4}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,1}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){3}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,2}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){2}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,3}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}:(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,4}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,5}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}|(?:(?:[0-9A-Fa-f]{1,4}:){0,6}[0-9A-Fa-f]{1,4})?::)|[vV][0-9A-Fa-f]+\.[A-Za-z0-9\-._~!$&'()*+,;=:]+)\]|(?:[A-Za-z0-9\-._~!$&'()*+,;=]|%[0-9A-Fa-f]{2})*)(?::[0-9]*)?(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*|/(?:(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)?|(?:[A-Za-z0-9\-._~!$&'()*+,;=@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)?|[A-Za-z][A-Za-z0-9+.\-]*:(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)(?:\?(?:[A-Za-z0-9\-._~!$&'()*+,;=:@/?]|%[0-9A-Fa-f]{2})*)?(?:#(?:[A-Za-z0-9\-._~!$&'()*+,;=:@/?]|%[0-9A-Fa-f]{2})*)?$
  ```

  The seven are built from shared parts, so the pieces agree: `date`'s calendar
  (months of 31, 30 and 28 days, then `02-29` after a leap year) is a regular
  language, written out: no code step, no new CEL function. `date-time` is `date`,
  `T` and `time`; `ipv6` is the one the `uri` expression holds for `[...]`,
  `ipv4`'s octet is the `uri`'s, `hostname`'s label is `email`'s, and
  `uri-reference` is the `uri` expression with the scheme optional and a
  relative path's first segment without `:`. A format that cannot be written as one
  bounded expression is not added: the length (`hostname`'s 253) is the cap, not code.
- **Written so the dialect cannot matter.** Classes are explicit ASCII
  ranges: no `\d`, `\w`, `\s`, `\p{..}` and no `(?i)`, whose Unicode
  tables and case folding differ between engines (`(?i)k` matches U+212A
  KELVIN SIGN in Go). The whole value is anchored with `^` and `$` and no `m`
  flag: `$` is the end of the text, not before a final newline, in Go's
  `regexp`, the evaluators' Pike VM ([eval.md, Regular
  expressions](eval.md#regular-expressions)) and a JS `RegExp` alike. So a
  value with a leading or trailing space, tab or newline fails: nothing is
  trimmed. The programs are 40 (uuid), 259 (email), 1092 (uri), 90 (date), 117 (date-time),
  30 (time), 67 (ipv4), 1001 (ipv6), 256 (hostname) and 1111 (uri-reference)
  instructions, under the evaluators' cap of 4096 (rune ranges: at most 1186, of 16384).
- **The length cap comes first.** A value of more characters (code points) than
  its cap (a uuid's 36, a date's 10, an ipv4's 15 and an ipv6's 45 are what the grammars
  already imply; `date-time` 64 and `time` 53 bound a fraction of 38 digits, which
  RFC 3339 leaves unbounded; `hostname`'s 253 is RFC 1123's total, which an expression
  cannot count) is a `format`
  issue without running the expression, in core and in both evaluators, written
  as the check `size(v) <= CAP && v.matches(EXPRESSION)` (so a 60000-character
  value is that issue, never `constraint_error`, though the same text is "too
  costly" as a plain pattern). An expression cannot bound the whole (labels are
  unlimited), and the cap bounds the work: a test pins the Pike VM's worst case
  at the cap (155,835 visits for a uri of 8192 characters, 155,870 for a uri-reference: `//` then 8190 `!`) below the
  evaluators' budget of 1M visits.

  The budget is one evaluation's and each value is its own run (the
  evaluators start afresh per value, `formatOne`; core checks natively with no
  budget), so a format check never ends in `constraint_error`, however many
  worst-case uris a payload holds (seven fit in 64 KiB: no issue, or seven
  `format` issues; `TestEval_FormatsSevenWorstCaseUrisNeverErr`), as a costly
  pattern can.

  The cap is not `max_length`: a field's `max_length` may be lower and has its
  own issue. A value over the cap gets the message of a value that does not
  match (below), which names the cap.
- **Which fields.** A field of type `uuid`, `uri` or `email` (so `list uuid`
  too: each element, at its own path, `ids[2]`), and a text field with `format:`
  any of the ten (`format` applies to text, so not to a list: as today).
  - A type and a `format` both apply, the type's format first: a value failing
    both has two `format` issues at the one path, in that order, one failing a
    single one has one. Agreeing ones (`type: uuid, format: uuid`) are one check.
  - A `format` that is a known superset of the type's own is dropped: the type's
    check implies it, so only that one runs and `validate` is silent
    (`type: uri, format: uri-reference`).
  - Any other disagreement (`type: uuid, format: email`) is the warning
    `rule.bad_constraint`: "Customer.id is a uuid, but its format is email: a
    value must be valid in both".
  - The supersets are a table of the types' own formats: `uri` in `uri-reference`,
    `uuid` in `hostname` and in `uri-reference`. (No other format can be a type's:
    `date`, `ipv4` and `hostname` values are hostnames too, but only a
    `uuid`, `uri` or `email` field has a type format to compare.) A test holds it:
    every value the narrower accepts passes the wider, and a pair not listed is a
    warning even if it is one in fact. `email` is not in `uri-reference` (`{` and `|`
    are not URI characters).
  - A `format` with no definition (`iri`) beside a `uuid` type is the info below
    and the type's check. (The JSON Schema target lets `format` replace the type's
    format, `schema.go`'s `identity`, except when the type's implies it: a
    `uuid` with `format: hostname` is written `format: uuid`, as that is the check.
    A disagreement is a model error either way, so the checks do not follow it.)
- **The `date` and `datetime` types, and `format` on other types.**
  - `format` applies to the text types only (`string`, `text`, `uuid`, `uri`,
    `email`; not their lists). On a `date`, `datetime`, `duration`, number or
    boolean field, or a list, it is `rule.bad_constraint` (an error: "a format
    applies to text"), so `type: date, format: date-time` is that error, and no
    format here is checked on a typed timestamp.
  - The types read their own text when a payload is converted (`ParseTime`): a
    `datetime` takes an RFC 3339 text with a zone, the same without one (UTC),
    or a date; a `date` takes a date or a UTC-midnight `datetime`. Years are
    1 to 9999 and seconds 00 to 59 (Go's `time.Parse` refuses `:60`, and
    lower-case `t` and `z`).
  - `date-time` is that zoned shape and nothing else: every `date-time` text is
    a `datetime` value, except a text whose instant, with the offset applied,
    falls outside years 1 to 9999 (`0001-01-01T00:00:00+01:00`): the format
    checks the text, not the instant, and a fraction of more than 38 digits (43 with `Z`) is
    refused by the cap (the type takes any length). `date` is the `date` type's own date shape.
  - ajv (`ajv-formats`) is looser than DomainForge here: it takes lower-case `t`
    and `z`, a space for the `T` and `23:59:60`, and year 0000. DomainForge
    refuses them, the safe direction: a value it accepts passes ajv, never the reverse.
  - So `type: string, format: date-time` keeps an RFC 3339 text as text, and
    `type: datetime` holds an instant and takes the looser input. The generated
    schemas write `format: date` and `date-time` for the types already, so a
    zoneless `datetime` payload passes the evaluator and fails Zod's `date-time`
    ([eval.md](eval.md)).
- **The issue.** A value that fails is one issue, kind `format`, at the
  field's path, listed after `pattern` (the order is `min`, `max`,
  `min_length`, `max_length`, `pattern`, `format`; both a broken `pattern` and
  a broken `format` are listed). It is checked on a value that converted, as
  a pattern is, and it never quotes the value (it may be as long as the
  payload cap allows). The messages, with the path in front as every field issue
  has it (`id: it is not a valid uuid (...)`):
  - `it is not a valid uuid (8-4-4-4-12 hexadecimal digits, 36 characters)`
  - `it is not a valid email (the HTML standard's grammar, at most 254 characters)`
  - `it is not a valid uri (RFC 3986 with a scheme, at most 8192 characters)`
  - `it is not a valid date (YYYY-MM-DD, a real day of years 0001 to 9999)`
  - `it is not a valid date-time (RFC 3339 with a T and an offset or Z, at most 64 characters)`
  - `it is not a valid time (hh:mm:ss with an offset or Z, at most 53 characters)`
  - `it is not a valid ipv4 (four numbers 0 to 255, no leading zeros, at most 15 characters)`
  - `it is not a valid ipv6 (RFC 4291 text form, no zone, at most 45 characters)`
  - `it is not a valid hostname (RFC 1123 labels, at most 253 characters)`
  - `it is not a valid uri-reference (RFC 3986 URI or relative reference, at most 8192 characters)`
  - a `ref`'s value, with the target: `it is not a valid uuid, the format of
    Customer's identity (8-4-4-4-12 hexadecimal digits, 36 characters)`.
- **`enum` values** are checked too: an enum value of a field with a defined
  format that is not valid in it (`not-a-uuid` on a `uuid` field) is the
  `rule.bad_constraint` warning of an enum value that is not of the field's type
  (above), not an error: no instance can hold it, as with `high` on an
  `integer`. The enum is still compared as text exactly.
- **A `with:` value and a literal effect** are checked by the per-field check
  ([Checking an instance](#checking-an-instance)), so a format issue is
  `flow.with_value` (an error) and, in a literal effect, `machine.effect_type`.
  An effect's CEL is not evaluated, so it is not checked.
- **Other formats.** A name from JSON Schema's list with no definition here
  (`duration`, `idn-email`, `idn-hostname`, `iri`, `iri-reference`, `uri-template`,
  `json-pointer`, `relative-json-pointer`, `regex`) is not checked: `validate`
  gives one info problem per field, `model.format_unchecked` ("Customer.home: the
  format iri is not checked: DomainForge checks uuid, email, uri, date, date-time,
  time, ipv4, ipv6, hostname, uri-reference only, so its values are not tested
  against it"), however many values it meets. A name that is not on the list is
  the existing `rule.bad_constraint` warning.
- **`ref X`.** A ref's value is a string, the identity of an X, and is checked
  with the format of X's identity field: its type (`uuid`, `uri`, `email`) or its
  `format`, as for any field. The identity is found as the JSON Schema target
  finds it, the first field with `identity: true`: with two (composite
  identity is not modelled: `validate` warns, `ddd.multiple_identity`) the first
  decides and the second is not used; with none, or an identity of another type (an `integer` id: the
  value stays a string, as in CEL) or a format that is not defined, nothing is
  checked. An imported X is resolved through its import, as every ref is
  (`Billing:Invoicing.Invoice`), and its identity field's format applies;
  one whose import is not loaded does not resolve, so nothing is checked
  and `validate` already says so. `list ref X` checks each element.
- **Where it runs.**
  - In `CheckInstance`'s per-field check: `object check` and `checkObject` in
    both evaluators (the playground's `object check` is the same core in the
    browser), flow `with:` values and literal effects in `validate`. Without
    an expression engine (a write's structural validation) it is not run, as
    no constraint is.
  - The constraint is written into each evaluator's bundle beside the field's
    pattern (a `format` entry with the expression, its program and its message),
    from the one table, so Go, TypeScript and DomainForge agree (random
    strings, Go against TypeScript, are tested).
  - `rule scaffold` samples a value valid in the format (a fixed UUID,
    `user@example.com`, `https://example.com/` (a `uri-reference` too), `2026-01-01`,
    `2026-01-01T00:00:00Z`, `12:00:00Z`, `192.0.2.1`, `2001:db8::1`,
    `example.com`; a ref's, in its target's identity format).
  - A field's row in `rule list` (a field with a constraint or a `format:`)
    shows its format check in the expression, as `size(f) <= CAP &&
    f.matches("...")` (`f.all(item, ...)` on a list), and `rule test` on that
    field runs it, as it runs `pattern`; a field with only a type (a bare
    `uuid`) has no row, and is still checked by `object check`.
  - A rule case's payload and a simulated object or event payload are
    converted, not constraint-checked, as for `pattern`, and CEL in rules is
    unchanged. The tla target is unchanged: a text value is an opaque string
    there. The JSON Schema and OpenAPI targets already write `format`.
- **The `ids` setting.** With `ids: ulid` or `opaque` the published schema
  gives an identity (and a `ref`) a ULID pattern or a plain string, while the
  checks above use the model's identity field: a uuid identity refuses a ULID
  that the generated schema accepts. `ids: model` agrees with them (`ids: uuid`
  too, for a uuid identity); use it to keep the two the same.

### CEL

Rules and guards are [CEL](https://cel.dev) expressions
(`cel.dev/cel-go`), type-checked against the model:

| Field type | CEL type |
|---|---|
| `string`, `text`, `uuid`, `uri`, `email` | `string` |
| `integer` | `int` |
| `number` | `double` |
| `decimal` | `decimal`, exact ([Exact decimals](#exact-decimals)) |
| `boolean` | `bool` |
| `date`, `datetime` | `google.protobuf.Timestamp` (payloads: strict RFC 3339, `2006-01-02T15:04:05` or `2006-01-02`, in years 1 to 9999: [Payload values](eval.md#payload-values)) |
| `duration` | `google.protobuf.Duration` (payloads: `1h30m`) |
| `ref X` | `string` (the identity) |
| an embedded object `X` | the struct type `Context.X`, with `X`'s fields (a map at run time) |
| `list T` | `list(T)` |
| a type that does not resolve | `dyn` |

(`decimal` is CEL's exact `decimal`, not a double, and fractional literals
are decimals unless they meet a double: [Exact decimals](#exact-decimals).
`number` stays `double`.)

- **Variables:** a rule sees its object's fields by name and the whole
  object as `self`; a guard sees the same, plus `event`, the event's payload
  (typed as the event object). A field called `self` or `event` wins.
- **Functions:** the CEL standard library, the `strings`, `math` and `lists`
  extensions, and `<list>.sum()` for lists of `int` or `double`. Struct
  literals (`Ordering.Money{…}`) cannot be built; use maps.
- **Mixed numbers compare** (`quantity > 1.5`); arithmetic does not mix
  them (`double(quantity)`).
- **Limits.** Memory and time stay bounded whatever an expression or a
  payload says:
  - an expression is at most 4096 characters and 64 levels deep;
  - `replace`, `join`, `format` and `lists.range` cannot be used: they build
    values far larger than their input, and the cost limit is only checked
    after each operation (one call could allocate gigabytes first). Such an
    expression is a `rule.type_error`;
  - one evaluation has a CEL cost limit of 1,000,000 and two seconds; over
    either is an error ("too costly", "took too long"), never a hang;
  - a whole validation's rule cases have 30 seconds. Once that budget is
    spent the cases not yet run are not run (nor the one it cut short), and
    `validate` warns once: `rule.not_run`, "N rule cases not run: the
    validation time budget ran out", its count also `data.not_run`. They are not failures, so which
    cases a slow machine reached never shows as a problem. Each distinct
    case (payload with its value types, so `2` is not `2.0`; expression;
    the types it sees) runs once per validation, and an edit's "before"
    and "after" validations share the outcomes of the cases that ran: an
    unchanged case runs once, and "after" runs only the cases "before" did
    not reach, within its own budget. A validation its caller cancels says
    "N rule cases not run: the validation was cancelled";
  - a sample payload (a rule case, `rule test --payload`, a simulated
    object or event) is at most 64 KiB (counting strings and keys, 8 bytes
    per other value), 1024 items per list or mapping and 32 levels deep. A
    stored case over it fails (`rule.test_failed`); a payload given on the
    command line or over MCP is `model.too_large` (exit 2).
- **An expression must be a `bool`.** One that does not parse or type-check
  is `rule.type_error` ("rule R-001 does not type-check (line 1, column 6):
  …", CEL's own words after ours): a semantic error, so the write goes ahead
  (work in progress can be saved) and `validate` exits 1.
- **Payload values are converted in the model, not the engine**
  (`model.Check.Bind`): the payload is bounded, then each value converted
  to its declared type, so any engine behind the seam sees the same
  well-typed values. A case key the object does not declare (a typo, a
  renamed field) is `model.unknown_payload_key` (warning).
- **Every rule's tests run in `validate`.** A test whose result is not its
  `expect`, or that cannot be evaluated (a field the payload lacks, a value
  of the wrong shape), is `rule.test_failed` (error, semantic).
- **`rule test RULE --payload P` without `--expect` checks nothing**: it
  reports what the rule makes of the payload. A result that could be
  evaluated (`pass` or `fail`) exits 0; `error` exits 1
  (`rule.test_failed`, "R-002: the payload: …"), as before. In the JSON
  the result has no `expect` and its `ok` is true when it could be
  evaluated; it counts in `evaluated` (an int, new), never in `passed`:
  `passed` and `failed` count only results with an expectation, except
  that an `error` without one counts in `failed` (it is the
  `rule.test_failed` that exits 1). So `--payload P` alone gives
  `evaluated: 1, passed: 0, failed: 0` for a `pass` or a `fail`, and
  `evaluated: 0, failed: 1` for an `error`; with `--expect`, and for a
  rule's cases, `evaluated` is 0. `results[0].result` is the answer.
  The text summary does not count, since nothing was expected: it says
  what the rule gave, and how to make it a check:

  ```
  No expectation: it holds (--expect pass or fail makes it a check).
  No expectation: it does not hold (--expect pass or fail makes it a check).
  ```

  (`it` is whatever was evaluated: a rule, a field's constraints, a guard
  or an ad-hoc expression.) With `--expect`, and for a rule's cases, the
  summary is the count, as before: `1 passed, 0 failed.`
- The checker sits behind `model.Options.Expressions` (`core.Deps.Expressions`,
  default `internal/expr`), so a front end can swap it. Without one,
  `validate` warns once (`rule.unchecked`: no expression was checked).
  `rule.unchecked` means only that; cases a budget did not reach are
  `rule.not_run`, and a rule whose evaluation needed an absent field is the
  result `unchecked` ([A rule on an object](#a-rule-on-an-object-evalrule)).

### Why a rule failed: traces

`rule test RULE --payload P --trace`, `rule test RULE --trace` (its cases), `rule test --trace` (every rule)
and `rule test --report --trace` (`rule_test` with `trace: true`; there is no other tool) add a trace to each result:
the expression's sub-expressions, each with the value it had, as a flat list in source order (`id` from 1 in
pre-order, `parent` 0 for the root, `depth` 0 at the root; MCP output schemas cannot nest). Without the flag the
output is byte for byte what it was.

```json
{"name": "small order", "expect": "pass", "result": "fail", "ok": false,
 "trace": {"source": "order.total >= 10.0 && order.items.size() > 0",
  "nodes": [
   {"id": 1, "parent": 0, "depth": 0, "start": 0, "end": 45, "text": "order.total >= 10.0 && order.items.size() > 0", "op": "&&", "state": "value", "value": false, "decided": true},
   {"id": 2, "parent": 1, "depth": 1, "start": 0, "end": 19, "text": "order.total >= 10.0", "op": ">=", "state": "value", "value": false, "decided": true},
   {"id": 3, "parent": 2, "depth": 2, "start": 0, "end": 11, "text": "order.total", "state": "value", "value": "7.5", "decided": true},
   {"id": 4, "parent": 2, "depth": 2, "start": 15, "end": 19, "text": "10.0", "op": "literal", "state": "value", "value": "10", "decided": true},
   {"id": 5, "parent": 1, "depth": 1, "start": 23, "end": 45, "text": "order.items.size() > 0", "op": ">", "state": "skipped", "decided": false}],
  "why": ["order.total >= 10.0 is false (order.total = 7.5)"]}}
```

- **A trace never changes a result.** The result comes from the evaluation every other command runs; the
  trace is a second evaluation by a program of its own (the same checks and options, the same cost limit and
  two seconds, plus recording each value), run after every verdict. A trace whose root gives another class of
  result (pass, fail, error) than the verdict is left out (`omitted`: "the trace's run disagreed with the
  result"): a comprehension over a map can depend on the map's order. The traces have a time budget of their
  own, the rule budget again (30 seconds), so `--trace` can at worst double `rule test`'s wall time (60
  seconds), and never leaves a case not run or changes `not_run`, `--report` or an exit code.
- **Each node** gives its span (`start` and `end`, half-open, in code points of `source`, the unit `rule
  check`'s columns use; built from CEL's token anchors and a CEL token scanner, so strings, comments and
  brackets are read as CEL reads them), its `text` (at most 120 code points: a longer one keeps its first 59
  and last 60 with `…` between, `text_cut`), the operator or function as written (`op`: `&&`, `>=` even where
  an exact decimal runs it, `size`, `math.greatest`, `all`, `has`, `in`, `[]`, `?:`, `list`, `object`,
  `literal`; absent for a field read), its `state` (`value`, `error` with `error`, or `skipped`) and whether
  it `decided` the result. `source` is the expression evaluated: for a field's constraints, the checked text
  `!has(self.f) || (…)`, which differs from the reported `expression`.
- **Short-circuits are kept.** `&&`, `||` and `?:` evaluate as they always do (never exhaustively), so a
  branch that was not needed is `skipped`, listed once with its span and nothing under it, and an error in it
  stays hidden, as it is without the trace. A chain `a && b && c` (the parser balances it) is one node with
  its operands in source order. A read CEL fuses into one step (`order` in `order.total`, `10` in
  `items[10]`) is part of its parent's text, not a node of its own; so is an argument a strict call's error
  left unevaluated.
- **`decided`** follows the values, top down from the root: a false `&&` is decided by its false operands
  (an error beside a false operand is listed, but CEL absorbs it), and by its errors when none is false; a
  true `&&` by all; `||` is the mirror image; `?:` by its condition and the branch taken; a node that erred by
  the operands that erred; anything else by all its operands.
- **A comprehension (`all`, `exists`, `exists_one`, `map`, `filter`, and `sortBy`) is one node**: its result
  and the list or map it ranges over. Its inside is not listed: which element was last evaluated is not well
  defined (a map's order is not fixed). A list a comprehension builds over a map (`m.map(k, k)`) is shown
  sorted, for the same reason. `has(x.f)` is one node.
- **`why`** words what decided the result in at most three one-line clauses of at most 160 code points, in
  source order, walking the decided nodes from the root: a comparison (`==`, `!=`, `<`, `<=`, `>`, `>=`,
  `in`) with none decided under it is `TEXT is VALUE (OPERAND = VALUE, …)`, constants (literals, calls on
  literals) left out, and a `!` over one `!(n == 2) is false (n == 2 is true, n = 2)`; a node whose decided
  children are all reads or constants is worded the same; any other node names the reads that decided it
  (`a || n > 5 is false (a = false)`), then each other decided child gets its own clause (`n > 5 is false (n =
  2)`), so a deciding operand is never dropped for not being a comparison; an error nearest the leaves is `TEXT
  could not be evaluated: ERROR`. Text is put on one line by collapsing whitespace and comments' line breaks
  outside string literals only; inside one nothing is collapsed and a line break reads `\n`, so strings that
  differ only in their spaces never read alike (values are JSON, quoted as written).
- **Values** are written as payloads write them (a decimal or a timestamp as text, a duration as `1h30m0s`,
  map keys sorted), a timestamp by its node's type ([Dates](#dates)): a node that reads a `date` field is
  `2026-03-02`, any other timestamp RFC 3339. One over 256 bytes of JSON is cut, as text ending `… (truncated: over 256 bytes)`, with
  `truncated: true`; the writer stops at that budget, so a large value is never written whole. A double that
  is not a number is the text `NaN`, `+Inf` or `-Inf`; a value with no payload form (bytes, a type) is
  `<bytes>` or `<type>` with `opaque: true`. A CEL `null` is `"value": null`.
- **Caps:** 256 nodes and 32 KiB (text, values and errors) per trace, the decided nodes kept first (a
  connected tree from the root), then the others in source order (`truncated`: `nodes` or `bytes`; the why
  survives any cut); 256 KiB per output, counting each trace's JSON and the why a failing case's message
  repeats, the results that are not as expected traced first (in model order, then case order), so passing
  cases never spend it before a failure. Past it each result has only the fixed stub `{"omitted": "the
  output's trace budget is spent"}`, so an output's traces and whys are at most 256 KiB plus that stub per
  result. A result past the time budget, or whose payload does not bind, has `trace: {"omitted": "…"}` with
  the reason.
- **Determinism.** Tracing twice gives the same output, except where CEL's own values depend on a map's
  order (an error that depends on which key a comprehension met first).
- **A failing gate** (a case not as expected, or a payload that cannot be evaluated: data is null) ends each
  `rule.test_failed` message with the why: "R-001: case 1 (small order) expects pass but the rule does not
  hold: order.total >= 10.0 is false (order.total = 7.5)". For MCP, which gets no data then, that why is the
  trace; for an error it names the sub-expression that erred. In text mode the CLI also prints the traces on
  stdout, as a check failure's report. `rule test --report --trace` (exit 0) gives every trace as data.

In text mode each result is followed by its why and its nodes, indented by depth, literals left out (their
text is their value), `*` for a decided node, `-` for a skipped one, `!` for an error, values in one column,
text and values cut to fit 100 columns (the JSON has them whole):

```
R-002: lines.all(l, l.price.currency == total.currency)
  1: fail
    why: lines.all(l, l.price.currency == total.currency) is false (lines = [{"price":{"amount":"5","currency":"USD"},"quantity":1}])
    * lines.all(l, l.price.currency == total.currency)   false
    *   lines                                            [{"price":{"amount":"5","currency":"USD"},…
No expectation: it does not hold (--expect pass or fail makes it a check).
```

## Exact decimals

Issue #59, items 4 and 5: **exact decimals everywhere**. A `decimal` value
means its decimal text, so `rule test`, `machine simulate`, `flow
simulate` and the TLA+ target (tla.md, *Exact decimals and time
ticks*) give one answer, and money never rounds unless the
expression says where.

### The decimal type

A `decimal` field (a `Money`'s `amount` too: a value
object's field is a field like any other) is a CEL value of the type
`decimal` (`internal/decimal`, plain Go on `math/big`, so it builds for
`GOOS=js` and the playground evaluates the same way): an exact number `c ×
10^-s`, at most 38 significant digits and 38 places. Its value is the
number, not the text: `1.50 == 1.5`. `number` stays a CEL `double`
(binary floating point, as JSON Schema's `number` is read by most tools);
`validate` suggests `decimal` where a rule or guard compares a double
with `==` or `!=` (`rule.number_equality`, info: `0.1 + 0.2` is not `0.3`
in doubles).

### `scale:`

`scale:` (a field option, `decimal` only, 0 to 18; written after
`max`): the most digits after the point the field holds. A payload value
with more places is refused (the mismatch error a value of the wrong
type is), an effect that would set one **errs** (it stops the event, as an
erring guard does), and nothing is ever rounded to fit: `decimals.round`
says where. Without `scale:` a decimal holds any places up to 38, and an
exact result past that errs ("decimal overflow"). `min`, `max` or an
`enum` value with more places than the scale, or a scale on anything but
a decimal or past 18, is `rule.bad_constraint`. `object field add|edit
--scale N` sets it (`--scale ''` clears); `apply` and `export` carry it;
JSON Schema and OpenAPI write it (generation.md: the decimal's pattern
takes at most N places, `multipleOf: 0.01` with `decimal: number`). The
checkout example's `Money.amount` has `scale: 2`, as the `commerce` and
`event-sourced` templates' money fields do.

### Decision table

`d`, `e` are decimals, `i` an int, `x` a double (a
`number` field, `double(…)`, a `math` result), `v` a `dyn` holding a value.

| Expression | Type checks? | Result |
|---|---|---|
| a fractional literal (`1.25`, `-0.5`, `1e3`, `2.0`) | yes | a `decimal`, read from **its source text** (not the parser's double); **except** where it meets a double, where it is the nearest double, as before. "Meets" is expected-type propagation: an operand of an operator whose other operand is a double, an element of a list (or the right of `in`) beside doubles, a branch of `?:` whose other branch is a double, an argument of a function with a double argument or with no decimal overload (`math.sqrt`, `math.greatest(x, 0.5)`). A subexpression of literals only (`2.0 / 3.0`, `0.1 + 0.2`) is typed as a whole: `ratio >= 2.0 / 3.0`, `x == 0.1 + 0.2`, `x in [0.5, 1.5]`, `b ? 0.5 : x` keep their `number` meaning |
| `0.1 + 0.2 == 0.3`, `1.00 == 1.0`, `1.5 in [1.50, 2.0]` | yes | `true` |
| `d + e`, `d - e`, `d * e`, `-d` | yes | exact; past 38 digits or places an error, never a rounding |
| `d + i`, `i * d`, `d < i`, `i >= d` | yes | `i` exactly (`decimal(i)`) |
| `d * x`, `x - d`, `d < x` | yes | `x` becomes `decimal(x)`, its shortest text: so checkout's `l.price.amount * double(l.quantity)` is exact |
| `d == i`, `d == x`, `d in [1, 2]`, `d in xs` (`xs` doubles) | **no** | CEL's `==` takes one type on both sides (`1 == 1.0` is refused too): `d == decimal(i)`, `d == 2.0`, `d in [1.0, 2.0]` |
| `dyn(d) == x`, `dyn(d) == dyn(x)` | **no** | refused where the checker sees a decimal under `dyn` beside a double |
| `v == x`, `v in xs` with `v` a decimal at run time | yes | an **error** ("a decimal compares only with a decimal, not a double"), never a silent `false`; `v == 2` (an int) compares exactly |
| `d / e`, `d % e`, `10.0 / 3.0` | **no** | division rounds, so it says how: the message names `decimals.divide` |
| `decimals.divide(a, b, n[, mode])` | `a`, `b` decimal or int, `n` an int literal 0 to 18, `mode` a string literal | the exact quotient rounded to `n` places; `b` zero errs. `decimals.divide(10.0, 3.0, 4)` is `3.3333`, `decimals.divide(1, 8, 2)` `0.13`, with `'half_even'` `0.12` |
| `decimals.round(d, n[, mode])` | as above | `2.345` → `2.35` (`half_even`: `2.34`), `-2.5` at 0 → `-3` (`half_even`: `-2`) |
| rounding modes | | `half_up` (the default: half away from zero, as `math.round`), `half_even` |
| `int(d)` | yes | truncated toward zero (`int(-2.7)` is `-2`); past int64 errs |
| `double(d)`, `string(d)` | yes | the nearest double; the canonical text (`"1.5"`, `"20"`) |
| `decimal(i)`, `decimal("1.25")`, `decimal(x)` | yes | exact; a bad string errs; `x`'s shortest text (`decimal(0.1)` is `0.1`), NaN and ±Inf err |
| `<list(decimal)>.sum()`, `math.abs(d)`, `math.sign(d)` | yes | exact (`math.greatest`/`least` take no decimal) |
| a decimal into a `number` field, a double into a `decimal` field (an effect) | yes | `double(d)`, `decimal(x)` |

### How decimals are checked

CEL's operators dispatch on their first operand
at run time (`int + decimal` would reach `Int.Add`), and an overload of
`==` across types collides with CEL's own `_==_(A, A)`, so the decimal
overloads of `+`, `-`, `*`, unary `-` and the comparisons (these also take
a `uint`: `uint(n) > 0.5`, exactly) are declarations for the type checker
only. **An expression in which no decimal appears and that reads a
double** (a `number` field, `double(…)`, a `math` result, a comprehension
variable over doubles) is checked as it was before this type, every
literal a double, whatever its shape (`xs.map(a, a * 2.0).sum() == 4.0`,
`math.abs(x - 0.25) == 0.25`, `(b ? 0.5 : x) == 0.5`), so a rule on
numbers keeps its meaning (one that reads a `dyn` value, which may hold a
decimal, does not: `v == 0.5 && x > 0.25` follows the decimal rule); there a literal-only part is a double too (`x >
0.25 && 0.1 + 0.2 == 0.3` is false, as before). Any other is checked in two
passes (`internal/expr`, `checkDecimals`): the first collapses each
literal-only subtree with a fractional literal into a placeholder, checks,
and reads each one's expected type (above), looking through what the
placeholder's `dyn` hides (a `?:` branch, a map's body, a comprehension's
variable, `math.abs`, `sum()`, list `+`); the second rewrites the decimal
ones' literals in place, from their source text (by code points, a folded
minus with any space or comment after it included; text that cannot be
read is an error, never the double's rounding), and checks again. When the
first pass fails, its errors are the expression's own (an undeclared name,
not the literal typing) and are the ones reported. Then every operator call
a decimal or a `dyn` reaches is rewritten into a private bound function
(`@dec.add`, `@dec.eq`, …: names an expression cannot write) that handles
every pair of operand types, and decimal literals are folded into
constants. A decimal operation costs one CEL cost unit, as an int one
does (a value is at most 38 digits, so each is bounded work); `sum()`,
`in` and `==` over lists and maps of them cost one per item they walk, so
the cost limit stops a nested one; the limits are unchanged. Equality of
lists and maps compares element by element, and a decimal element beside
a double is the error a decimal beside a double is, in either order
(`[d] == dyn(xs)`), never a silent `true` or `false`.

### Decimal payloads

A `decimal` field's payload value is a number read from
**its text** exactly (YAML scalars, and JSON, which every payload input
decodes keeping numbers as text: `0.1` is `0.1`, a whole number past
int64 is kept as decimal text), or a string of the wire format (`"10.50"`,
the pattern OpenAPI and JSON Schema write by default). A payload's
fractional numbers are exact decimals in the model too (a `number` field
converts them to the nearest double), so a number the type cannot hold
(more than 38 significant digits or places: `1e-400`, 45 places) is
refused where the payload is read (`model.bad_payload`, exit 2, on the
command line and over MCP; a load problem in a file), never rounded. Files are formatted as before: a
whole number is an integer however written (`25.0` is `25`), any other
written with its digits (`10.50` is `10.5`: the value is the number).
`2` and `2.0` in a decimal field are one rule case, as they are one value.

### Decimal results

`machine simulate` and `flow simulate` write a decimal value
(an object's field, a change's before and after) as a **string** of its
exact text (`"10.5"`, `"20"`), on the CLI and over MCP alike (a JSON
number loses digits in JavaScript); a decimal field accepts that string
back as a payload.

### Migration to exact decimals

History, kept in [archive/decimal-migration.md](archive/decimal-migration.md).

### Dates

A `date` field holds a UTC midnight only (`2024-02-29`): a
payload value with a time of day is refused, and an effect that would set
one errs. `datetime` is any instant; both are CEL timestamps, as before.

**Written as a day.** Wherever DomainForge writes a `date` field's value
(a simulation's object and changes, a flow run's objects, a trace node
that reads the field, text and JSON alike, over the CLI and MCP, and the
`eval` target's runtimes), it is `YYYY-MM-DD`, the UTC calendar day:
`2026-03-02`, never `2026-03-02T00:00:00Z`. A `datetime` stays UTC RFC
3339 with nanoseconds as needed. The writer goes by the declared type at
the value's path, so a `list date`'s elements and an embedded object's
`date` fields are days too; a timestamp with no declared type (an
undeclared key, a `dyn` field, an intermediate value such as
`borrowedOn + duration('504h')`) is written as a `datetime`. CEL is not
changed: both are timestamps in an expression, and a rule compares them
as before.

**Read as before.** A `date` payload value may still be written in any
of the three shapes a timestamp payload takes, when it is a UTC midnight,
so every value DomainForge writes reads back as the same value. What
measures a value's text measures the written form (the 256-byte cut of a
change, the payload limits on the object after the effects), in core and
both runtimes alike ([contract.md, Dates and other
values](contract.md#dates-and-other-values)).


## Rule kinds

`rule list` reports every rule with a kind, computed, not
stored:

| Kind | What |
|---|---|
| `field` | a field's constraints, or an expression that reads one field |
| `cross_field` | an expression over several plain fields (`endDate > startDate`) |
| `invariant` | an expression that reaches into a list or an embedded object (a comprehension, `total.amount`); an aggregate's rule that does not type-check |
| `guard` | a transition's guard |

### Enforcement

Enforcement says how the generators can enforce a rule:

| Enforcement | Which rules | What a generator does |
|---|---|---|
| `native` | field constraints (with `enum` and `required`, which are already field options) | JSON Schema / OpenAPI keywords: `minimum`, `maximum`, `minLength`/`minItems`, `maxLength`/`maxItems`, `pattern`, `format` |
| `extension` | rules and guards with an expression | an `x-domainforge-rules` (or `x-domainforge-lifecycle`) extension carrying the CEL; only aware tools honour it |
| `docs` | rules in prose (no expression) | the message, as documentation; code must implement it |

The classification is a fixed table by what a rule is, not an analysis of
its expression: a CEL rule that happens to say `quantity >= 1` is still an
extension (write it as a field constraint to make it native).

## Flows

```yaml
# contexts/ordering/flows/place-order.yaml
name: PlaceOrder                       # an identifier; it names the file
description: A customer checks out and pays for the order.
requirements: [REQ-001, REQ-002]
steps:
  - command: PlaceOrder                # an identifier; it names the step
    actor: Customer                    # prose
    aggregate: Order                   # an object: Name, or Context.Name
    event: OrderPlaced                 # the event that results
    policy: When an order is placed, request payment for its total.
    failures:
      - when: The card is declined
        event: OrderCancelled          # optional event raised
        compensation: Cancel the order
meta:
  uri: df://com.example.checkout/ordering/flow:PlaceOrder#01JD…
  steps:
    PlaceOrder: df://com.example.checkout/ordering/flow:PlaceOrder/PlaceOrder#01JD…
  refs:
    Order: df://com.example.checkout/ordering/Order#01JD…
```

- **Steps reference real objects**: `aggregate`, `event` and failure
  `event`s resolve like field types (bare in the flow's context, else
  `Context.Name`), through `meta.refs`, and follow renames and moves. One
  that does not resolve is `flow.unknown_object` (error); one of the wrong
  kind (an event that is not an `event`) is `flow.wrong_kind` (warning).
- **A step is named by its command**; two steps with one command are
  `model.duplicate_name`. A step's `failures` are values, not elements.

### Instances and interruptions

A flow may name the instances its steps
drive, and what may cut it short at any step:

```yaml
# contexts/tooling/flows/rename-project.yaml
name: RenameProject
instances:
  - name: old                          # an identifier, unique in the flow
    aggregate: ProjectDirectory        # an object, like a step's aggregate
    start: Complete                    # optional: a state of its machine
    shared: true                       # optional: one aggregate every run drives
  - name: new
    aggregate: ProjectDirectory        # start left out: the initial state
    with: {conflicts: 0}               # optional: field values it starts with
  - name: rename
    aggregate: ProjectRename
steps:
  - command: MarkOld
    instances: [old, rename]           # instead of aggregate: (instance: for one)
    event: OldDirectoryMarked
    failures:
      - when: The old directory changed
        event: RenameAbandoned
        instance: rename               # optional: where its event goes
interruptions:
  - when: The tab closes               # what happens; it names the interruption
    event: TabClosed                   # optional: delivered as compensation
    instances: [old, new, rename]      # optional: where (default every instance)
    compensation: What is left is listed as incomplete
```

- **`instances`** is a list of `{name, aggregate, start, with, shared}`. `name` is an
  identifier unique in the flow (`model.bad_name`,
  `model.duplicate_name`: structural); `aggregate` is an object reference
  resolved like a step's (bare in the flow's context, else
  `Context.Name`, through `meta.refs`, following renames and moves:
  `flow.unknown_object`, `flow.wrong_kind` as for a step); `start`, when
  given, is a state of the aggregate's machine (`flow.unknown_state`,
  error, when it names none). When the aggregate has several machines,
  `start` is `Machine/State` (a bare state name is then
  `flow.unknown_state`); with one machine either form works, and a
  renamed state or machine rewrites it (apply too, for a machine or
  state the document renames by fragment); `machine add` of a second
  machine rewrites each bare `start` to `First/State` first (listed as
  `rewritten`). The other machines of that aggregate start in their
  initial states.
- **`with`** (optional) maps fields of the instance's aggregate to the
  values it starts with: plain YAML values, like a rule case's payload
  (keys written sorted). A key the object does not have is
  `flow.with_unknown_field`; the status field of one of its machines is
  `flow.with_status` (`start` says where it starts); a value that is not
  a valid value of its field, by the per-field check of
  [Checking an instance](#checking-an-instance) on that one key (its type,
  converted as payloads are: `25` is fine for a `decimal`; `scale`; `enum`
  by value, per element on a list; `min`, `max`, `min_length`,
  `max_length` and `pattern` as their CEL, its `format` ([Formats](#formats)),
  exactly for an integer or a
  decimal; and inside an embedded value or a list element, every level,
  required and identity fields included), or a `with:` over the payload
  limits, is `flow.with_value`, one problem per key naming its first issue
  (and how many more: "N or more" past the 1000 issues one key lists).
  A key is never required: the fields `with:` leaves out start as any
  value of their type. But a value it gives is whole: a `Money` without
  its `currency` is no `Money`. Null is no value at any level. A
  constraint of a field that validate already reports as
  `rule.bad_constraint` (error: `min` on text, a pattern that is not RE2)
  is that problem's, not the value's: its `constraint` and
  `constraint_error` issues are left out. On a field with no such problem
  (an imported object's field, which this project's validate does not
  check), a constraint that does not compile, or that cannot be evaluated
  on the value (past CEL's cost limit), is `flow.with_value`. Without an
  expression checker (a write's structural validation) the constraints
  are not evaluated; the rest is. The constraints of every `with:` value
  in one validation are evaluated within one time budget of 30 s (the
  rule cases' `ValidateTimeout`, on its own clock, started at the first
  `with:` value). It fails closed: a value whose check the budget did not
  finish is a `flow.with_value` error, "its constraints were not checked:
  the validation time budget ran out", so `validate` and `gen`
  stop on it as on a value that does not fit. A value checked to the end
  is remembered with the rule cases' outcomes (an edit's before and after
  validations check it once and agree), and the unchecked error of one
  key is a problem of its own, so an edit reports it as new when it is.
  A literal effect is never cut by the budget (CEL's cost limit bounds
  it). A literal effect (one that reads nothing) is
  checked the same way (`machine.effect_type`,
  [Effects](#effects)). All three are errors (semantic). A key inside a
  value that its type does not declare (`{amout: 1}` in a `Money`) is
  `model.unknown_payload_key` (warning), as in a rule case, reported only
  for a key with no other issue. `machine simulate --flow --instance`
  starts from these values (`--object` overrides them key by key, at the
  top level: a field given there replaces the instance's whole value),
  and the `tla` target's flow module starts the instance's record there.
  Changing an instance's aggregate (`flow instance edit --aggregate`)
  drops the `with:` values that are not fields of the new one (or are its
  status fields), and `also_refs` says which (`changed`).
- **`shared`** (optional, `true`; absent is false) says the instance is
  one aggregate for every run of the flow when several runs are checked
  together (the `tla` target's `runs` setting, [What a flow
  means](#what-a-flow-means)): two tabs on one project directory. An unshared
  instance is each run's own. With one run (`flow simulate`, `machine
  simulate`, validate, and `runs: 1`) it changes nothing.
- **A step names its target by `aggregate:`, by `instance:` (one declared
  instance) or by `instances:` (a list of them)**, exactly one: two of
  them is `flow.bad_step` (error); none is `flow.bad_step` (warning: the
  step just completes, as before). A name `instances:` repeats is
  `flow.bad_step` (error); an empty `instances: []` is as if absent. A
  name that is no instance of the flow is `flow.unknown_instance` (error,
  at the field: `instance`, or `instances/<i>`). `instances: [x]` means
  what `instance: x` means; each is written as given (the commands write
  `instance:` for one name and `instances:` for several). A step,
  failure path or interruption names at most 64 instances, each name
  at most as long as any name (more is `model.bad_name`,
  structural: a write refuses it). A step with
  `aggregate:` only drives the **implicit instance** of that object: one
  per object (two steps naming the same aggregate, in any spelling that
  resolves to it, share it), starting in its machines' initial states.
  An implicit instance is never one of the declared ones, even one with
  the same name: a step that writes `aggregate: X` in a flow that declares
  instances of `X` drives a third `X` of its own, which is
  `flow.bad_step` (warning).
- **`interruptions`** is a list of `{when, event, instance, instances,
  compensation}`, the shape of a failure path, named by `when`
  (`flow.failure_space` warns of white space around it, as for a
  failure; `flow interruption add` refuses an empty or repeated one).
  Its `event` resolves like a failure's (`flow.unknown_object`,
  `flow.wrong_kind`).
- **Compensation targets.** A failure path and an interruption may name
  where their event goes: `instance:` (one declared instance) or
  `instances:` (several). Left out, a failure path's event goes to its
  step's instance (each of them, for a step with `instances:`; the
  implicit instance for a step with `aggregate:`) and an interruption's
  to every instance, as before. Both `instance:` and `instances:`, or a
  name repeated, is `flow.bad_target` (error); a name that is no instance
  of the flow is `flow.unknown_instance` (error, at
  `failures/<i>/instance`, `failures/<i>/instances/<j>`, or
  `interruptions/<i>/…` on the flow). Only declared instances can be
  named: to compensate an implicit one, declare it. A target with no
  event delivers nothing.
- **Instances and interruptions are values of the flow**, like a step's
  failures: they have no meta identity, are matched by `name` and `when`,
  and a present list in an apply document replaces the whole list.
  A flow that declares neither is written exactly as before. A step's
  `instances` in an apply document is like its `instance`: absent or
  null keeps it (null is absent, as everywhere in a document), `[]`
  clears it, a list replaces it (the document says
  every target field it means: naming two is `flow.bad_step`). Removing
  an instance (`flow instance rm`) leaves every step, failure path and
  interruption that names it (`flow.unknown_instance`) and lists them.

### Locks: `holds:` and `releases:`

Locks: `holds:` and `releases:` (REQ-044). A step may take the lock
of a `shared` instance for its run, as a tab takes a project's Web Lock:
while one run holds it, no other run's step, failure path or interruption
reaches that instance.

```yaml
# contexts/tooling/flows/rename-project.yaml
steps:
  - command: TakeLocks
    instances: [rename, old]
    holds: [old]                       # this run holds old's lock from here
    event: LocksTaken
    failures:
      - when: Another tab holds the old lock, the name is taken or the project changed
        event: RenameRefused
        instance: rename
  - command: RemoveOld
    instances: [old, rename]
    event: DirectoryRemoved
    # releases: [old] would let it go here; left out, it goes when the run ends
```

- **`holds`** and **`releases`** (optional) are lists of declared
  instances' names on a step, written only when present (`holds: [old]`,
  never a single-name form), after `instances`. A held instance need not
  be one of the step's targets: a step may take a lock and deliver
  elsewhere, or drive nothing at all (no `flow.bad_step` warning for a
  step that only names locks). They are values of the step, like
  `instances`: in an apply document absent or null keeps them, `[]`
  clears, a list replaces; at most 64 names, each at most as long as any
  name (`model.bad_name`, structural); renaming an instance rewrites
  them (the step is listed as rewritten), and `flow instance rm` leaves
  them (`flow.unknown_instance`, the step listed). The commands are `flow
  step add|edit --holds old,new --releases old` (comma-separated; `''`
  clears; a name twice is `flow.bad_lock`, exit 2), CLI only (agents use
  `model_apply`). `flow show` lists them per step; the TUI's and the
  playground's Flows show them read-only on the step's row and card.
- **A held instance** is one some step of the flow `holds` and that is
  `shared`. Only these have a lock; every other instance, and every flow
  without `holds`, means exactly what it meant before.
- **Who is refused.** A run's step that names a held instance (as a
  target, in `holds` or in `releases`) while another run holds its lock
  is **blocked**, whether or not the step itself says `holds`: it takes a
  failure path (any) and ends `failed`, else the run is `stuck`. A step
  that just completes (no event, no machine, no target) is no exception:
  it still tests the lock, and takes what it holds. It never waits (a
  lock asked for `ifAvailable`). The lock test and the machines' taking
  of the event are one, all or none: a step that holds takes its locks
  only when it succeeds, and a blocked one takes nothing. A lock that is
  free or this run's own refuses nothing, so holding and releasing an
  instance the step does not target says "this step needs it free".
- **What reaches a held instance.** A failure path's or an interruption's
  compensation (its named targets or its defaults) is delivered to a held
  instance only when the lock is free or this run's: while another run
  holds it, that target is skipped, as a machine that cannot take the
  event stays where it is. A tab that closes without the lock leaves the
  other tab's directory alone. **This is the one rule that removes
  behaviour**: declaring `holds` asserts that every writer of that
  instance respects the lock. It is an assumption the model makes (the
  worker's OPFS writes all run under the lock), not a fact any check
  proves, and the generated module's header says so.
- **Release.** A step's `releases` lets go after the step succeeds.
  Every lock a run holds goes when the run ends: `done`, `failed` (after
  its compensation is delivered) and `interrupted` (after the
  interruption's compensation is delivered, which reaches what the run
  held). A `stuck` run keeps its locks: a hung tab keeps holding, and
  what that blocks in another run is part of the finding. No run ever
  releases another run's lock.
- **No deadlock.** Two locks taken in opposite orders cannot deadlock:
  nothing waits, so each run that finds a lock held fails (its failure
  path) or is stuck, and either is what the check reports. A waiting hold
  (a queued request, the worker's `wait()`) is not modelled (backlog).
- **One run** (`flow simulate`, `machine simulate --flow`, validate,
  `runs: 1`): a lock is never contended, so `holds` changes no outcome;
  `flow simulate --held INSTANCE` ([below](#analysis-and-simulation))
  stands in for the other run.

spec/'s `RenameProject` and `DeleteProject` use them: `TakeLocks` says
`holds: [old]` (`LocksTaken` lost `oldLockFree`; the rename's guard is
`event.nameFree && event.sameIdent`), and `StartRemoval` says `holds:
[dir]` (`RemovalStarted` lost `lockHeld`). While a tab holds `old`, only
its own `MarkOld` moves it out of `Complete` (the other tab's steps on
it are refused, its `TabClosed` skips it), so the holder's `MarkOld` and
`RemoveOld` find it `Complete` and then `RenamedAway`, and a second tab
is refused at `TakeLocks`, by the lock or, once the first has ended,
because `old` is no longer `Complete`. This is the worker's rename
(web/worker.js `rename`, docs/specs/OpfsProjects.tla `RenameStep`): the
old lock is taken `ifAvailable` (`take`, `takeOld`) and refused without a
write when another tab holds it, held to the `finally` (`adopt`), and a
closing tab lets go of only its own locks (`Crash`). What the model
leaves out: a tab that has the project open writable holds the lock
before the rename starts (the model takes it at `TakeLocks`, a superset
of the orders); the new name's lock (`claim`) stays in `nameFree`, since
`new` is each run's own, so two tabs renaming to the same new name are
out of scope; and the old marker's failed write (`MarkCanFail`, a
warning in the worker, which leaves `old` `Complete` for a second tab)
has no path, so "two tabs never both rename" is the model's, not the
worker's.

## What a flow means

A flow is one run of a use case over its
instances: each declared instance, and one implicit instance of each
object its steps name as `aggregate` (every step that names `Order` names
the same order). The rules below are what generated specifications (the
`tla` target, [tla.md](tla.md)), `flow simulate` (one
run of them with concrete payloads, [below](#analysis-and-simulation)),
`machine simulate --flow` and validate's `flow.failure_unreachable` read;
validate checks nothing else of a flow against machines.

- **Steps run in declared order, one at a time.** Each instance starts
  in its `start` state, or, without one (and always for an implicit
  instance), in its machines' initial state (each one of them, when a
  machine has several: every start is explored).
- **A step's `event` is delivered to the machines of the step's
  instance, and only to those**: no other instance's machine reacts, even
  one of the same object, nor any other object's, even one with a
  transition on that event. When the instance's aggregate has no machine
  or does not resolve, the instance is unknown, or the step has no event
  or one that does not resolve, the step just completes.
- **A step with `instances:` delivers one event, with one payload, to
  each of them at once**: each instance takes it by the rules below from
  the values before the step (an instance's guards and effects read only
  its own fields and the event, so no order among them could matter),
  and the step succeeds only when every one of them takes it, all or
  none, as the machines of one instance do: if any is blocked, none
  moves and the step is blocked. An instance among them whose aggregate
  has no machine or does not resolve, or that is unknown, is left out;
  when every one is, the step just completes.
- **The step succeeds when the aggregate's machine takes the event**: some
  transition of that machine from its current state on that event whose
  guard holds; the machine moves to that transition's `to`. Any such
  transition may fire (generated specifications explore each one; `machine
  simulate` fires the first, and `validate` warns when two can fire
  together, `machine.overlapping_guards`). **A guard that errs** (it reads
  a field the value leaves out, say) stops the whole event, as in `machine
  simulate`: neither its transition nor any after it in declaration order
  fires, so when no earlier one fired the step is blocked. An effect of a
  transition whose guard holds that errs does the same. An aggregate with several
  machines: each machine that has a transition on the event anywhere must
  take it now, and they move together; a machine with no transition on the
  event ignores it. When none of its machines has a transition on the
  event at all, the step is blocked.
- **Otherwise the step is blocked.** With failure paths, the flow takes one
  of them (any: each is explored) and ends `failed`. A failure path that
  names an `event` delivers it, as compensation, to its targets: the
  instances it names (`instance:`, `instances:`), else the step's own
  (every one of a step with `instances:`). One payload goes to all of
  them, and each machine of each target moves on its own, by the rule
  above; a machine that cannot take it stays where it is. With no failure
  path, the flow is `stuck`: a dead end that can be reached.
- **An interruption may happen at any point before the flow ends**
  (before any step, between two, or instead of the next): while the flow
  has not ended `done`, `failed`, `stuck` or `interrupted`, any of its
  interruptions may happen in place of the next step. Its `event`, if
  any, is delivered as compensation to the instances it names, else to
  every instance: one payload, and each machine that can take it moves
  on its own (by the rules above), one that cannot stays where it is.
  The flow then ends `interrupted`. So a tab closing at any step is one
  interruption, not a guard on every event and a failure path on every
  step.
- **The flow ends `done` after its last step succeeds.** A flow without
  steps is `done` at once.
- **Payloads are unconstrained**: an event's fields, and the aggregate's
  own fields that guards and effects read, may hold any value of their
  type (within the bounds a check is run with) when the flow starts,
  except those the instance's `with:` sets. A transition changes its
  machine's state and the fields its `effects` set (per instance: an
  effect on one instance's transition never changes another instance's
  fields), evaluated on the values before it fires; every other field
  keeps its value for the rest of the flow, so a later step's guards read
  what earlier effects wrote. When several machines of the instance take
  the event, each one's fired transition applies its effects, all from
  the values before the event. An effect that errs stops the event like
  an erring guard (below).
- **A field that is not `required` (nor an identity) may be absent** from
  an event's payload or an object. Reading an absent field is an error in
  CEL: a guard that errs stops the event (above), and a rule that errs
  fails, as in `machine simulate` and `rule test`. A check that cannot
  know whether the field is there treats the read as every outcome: true,
  false or an error. Once an effect has set it (or `with:` started it),
  it is there for the rest of the flow (nothing removes a field).
- **Several runs** (the `tla` target's `runs` setting, [tla.md](tla.md);
  one run everywhere else): N runs of the flow at once, interleaved one
  step at a time. Each run has its own place in the steps and its own
  copy of every instance that is not `shared` (declared or implicit,
  starting where the flow starts it); a `shared` instance is one
  aggregate every run's steps, failure paths and interruptions drive (two
  tabs on one directory: what one run's step changes, the other's next
  step reads). At each point any run that has not ended may take its next
  step, or one of its interruptions may happen, by the rules above for
  that run alone; an interruption of a run delivers to that run's
  instances (its own copies and the shared ones, or the ones it names).
  Each run ends on its own (`done`, `failed`, `stuck`, `interrupted`);
  `stuck` in any run is the dead end the check looks for. Runs are copies
  of one another, so whatever one run can do another can.
- **Locks** (`holds:`, [above](#locks-holds-and-releases)): each held
  instance's lock is free or one run's. A run's step that names it while
  another run holds it is blocked; a compensation skips it while another
  run holds it; a step that holds takes it when it succeeds; a run's
  `releases`, and its end (`done`, `failed`, `interrupted`, never
  `stuck`), let go of the run's own locks only.

### A failure path no guard can take

A failure path no guard can take (`flow.failure_unreachable`,
warning, at the step's URI). A step's failure paths are taken only when
its delivery is blocked; validate warns when it provably never is, so a
failure path that is prose, which no generated check ever explores,
shows. It warns only when every part of this holds, and stays silent
whenever any part cannot be settled exactly:

1. the step has failure paths, and its instance (declared or implicit)
   and its aggregate resolve, as does its event when it has one;
2. the step just completes (the aggregate has no machine, or the step no
   event), or:
3. no transition that takes the step's event (from any state of the
   instance's machines) has a guard or effects (an effect can err), and
   at least one of its machines has a transition on the event; and
4. every combination of states the instance's machines can be in when
   the step runs has, for each machine with a transition on the event, a
   transition from its state on the event. The combinations are worked
   out from the instance's start (its `start`, else its machines'
   initial states; a machine with no initial state, or a `start` that
   names no state of it, such as a bare `start` on an object with two
   machines, settles nothing)
   through each earlier step on the same instance, firing only the
   transitions that take that step's event (each one that can, when
   several can: all of them are explored): if any of those has a guard
   or effects,
   or the combinations pass 4096 (checked as each machine's moves are
   added, never after), nothing is settled; a step after which no step
   on the same instance has failure paths moves nothing. A combination an earlier
   step cannot take from is dropped (the flow ends there and never
   reaches this step); when none is left, the step is never reached and
   nothing is said.

A step with `instances:` warns only when each of its instances whose
aggregate has a machine passes 1 to 4 on its own (any one that could be
blocked blocks the step); each instance's combinations follow every
step that names it, alone or in a list. A name that is no instance of
the flow, or a step that names two targets, settles nothing; nor does a
step that names a `shared` instance (another run may move it between
any two steps), nor one that names a held instance in `holds` or
`releases` (another run's lock may block it), even one that just
completes.
Interruptions, compensations and other instances' steps never change an
instance's state before a step in one run (an interruption or a failure
ends the flow), so they play no part; another run can change a shared
instance's, which is why a step on one settles nothing. The warning is about the model as written: a failure that names a
real condition no guard expresses (a declined card the model has no
field for) warns, and the fix is a guard that says when the step is
blocked, or a field the guard can read.

The checkout example's `PlaceOrder` flow, read this way: it declares
two instances, `order` (an `Order`) and `payment` (a
`Payments.Payment`). `PlaceOrder`, on `order`, delivers `OrderPlaced`,
which takes the order from `Draft` to `Placed` only when `size(lines) >
0`, so its failure path ("The order has no lines") is taken when the
guard fails. `CapturePayment`, on `instances: [payment, order]`,
delivers one `PaymentReceived` to both: the payment is captured
(`Pending` to `Captured`) only when `event.amount == amount` and the
order paid (`Placed` to `Paid`) only when `event.amount == total`, all
or none, so one payment is what both see. When either does not hold the
step is blocked and its failure path ("The amount received is not the
payment's amount or the order's total") delivers
`Payments.PaymentDeclined` to `instances: [order, payment]`: the payment
moves to `Declined` and the order to `Cancelled`, and the flow ends
`failed`. Every failure path can be taken, so the example validates
with no `flow.failure_unreachable`.

## Identity, URIs and references

Machines, states, transitions, rules, flows and steps have ULIDs like every
other element. Their URIs mark their kind so no path is mistaken for a
field's or an object's (identifiers cannot hold `:`):

```
df://ns/ordering/Order/machine:lifecycle#ULID                  a machine
df://ns/ordering/Order/machine:lifecycle/Draft#ULID            a state
df://ns/ordering/Order/machine:lifecycle/Draft:OrderPlaced:Placed#ULID
                                                               a transition
df://ns/ordering/Order/rule:R-001#ULID                         a rule
df://ns/ordering/flow:PlaceOrder#ULID                          a flow
df://ns/ordering/flow:PlaceOrder/PlaceOrder#ULID               a step
```

On the command line and over MCP (`rm`, `rename` and the commands below):

| Reference | Names |
|---|---|
| `Ordering.Order#lifecycle`, `machine:Ordering.Order#lifecycle` | a machine; `machine:Ordering.Order` and, in the machine commands, a bare `Ordering.Order` mean `#lifecycle` |
| `Ordering.Order#lifecycle/Draft` | a state |
| `Ordering.Order#lifecycle/Draft:OrderPlaced:Placed` | a transition; `Draft:Placed` or `Draft:OrderPlaced` when that is unique |
| `R-001`, `rule:R-001` | a rule |
| `Ordering.PlaceOrder`, `flow:Ordering.PlaceOrder`, a bare `PlaceOrder` if unique | a flow |
| `Ordering.PlaceOrder/PlaceOrder` | a step |

`#` needs no quoting mid-word in a POSIX shell; `:` none at all.

### Removal and renames

Removal and renames follow the general rules: removing a state leaves
the transitions that name it (`machine.unknown_state`) and the instances
that start in it (`flow.unknown_state`), removing an event or aggregate
object leaves the transitions, steps, instances and interruptions that
name it (`machine.unknown_event`, `flow.unknown_object`), and `also`
lists them. Renaming a state or a machine rewrites the `start` of every
instance of its object that names it.
Renaming or removing a field does not rewrite rule or guard expressions
(CEL text is kept as written): they are reported (`rule.type_error`) and
listed in `also`, wherever they are: the field's own object, objects that
embed it (`Order`'s rules read `total.amount`, a `Money` field), and guards
of transitions its object fires (`event.amount`). Removing a machine's
status field lists the machine too. A transition has no name of its own: change its states or
event instead.

## Analysis and simulation

`machine analyze` (and `validate`) check each machine:

- exactly one initial state (`machine.no_initial`, `machine.multiple_initial`: errors);
- every transition names states of the machine (`machine.unknown_state`:
  error) and an event object (`machine.unknown_event`: error;
  `machine.not_an_event`: warning; the edit commands refuse both, and a
  name that is not an identifier or `Context.Event`, before writing:
  docs/contract.md, Problems (Machines, rules, flows); `apply` refuses only the
  malformed name and reports the others: apply and export above);
- the machine is bound to a field the object has (`machine.unknown_field`:
  error) whose enum matches the states (`machine.state_mismatch`: warning);
- every state is reachable from the initial one (`machine.unreachable_state`:
  warning), every non-terminal state has a way out to another state
  (`machine.dead_end`: warning; a transition back to itself is not one) and
  no terminal one does (`machine.terminal_exit`: warning);
- no two transitions from one state on one event can both fire
  (`machine.overlapping_guards`: warning). Only provable overlap is
  reported: one of them has no guard, or both have the same guard (ignoring
  only surrounding space: inside a string literal space matters). Guards
  that might overlap are not, since deciding that is undecidable in
  general;
- a machine on something other than an aggregate or entity is
  `machine.wrong_kind` (warning).

Structural problems that are not errors are warnings because a lifecycle is
built up a state at a time; the errors are what a generator could not emit.

`machine analyze` reports and exits 0 (`errors: 2` is a count, not a
verdict). `machine analyze --check` is the gate ([contract.md,
Checks](contract.md#checks)): exit 1 when the machine has an error
finding (those above, and a guard that does not type-check), the errors
first, then the warnings; warnings alone pass, since a lifecycle under
construction has them. The errors are the ones `validate` reports for
the machine, so a project's `validate` fails on them too: the
machine's gate is for a job or an agent that checks one machine.

`machine simulate` steps a machine through events: from `--from` (default
the initial state), with the object's payload (`--object`, whose status
field is set to each state as it goes) and each event's payload
(`--event Name=PAYLOAD`): each `--event` carries its own, so the same
event given twice is evaluated on each payload in turn (a short payment
blocked, then the full one taken). Each event's payload, and the
interruption's, converts to its event's fields before anything runs (a
value that does not is `model.bad_value`, exit 2; a key the event does
not declare, `model.unknown_payload_key`, a warning). For each event every transition from the current
state on it is a candidate, in order, with its guard's result (`pass`,
`fail`, or `error` when it cannot be evaluated); the first that passes
fires. A guard that cannot be evaluated stops the event there (`blocked`:
a later transition firing in its place would hide the fault). An event no
transition takes from the state is `rejected`; one that is no event
object and fires no transition at all is `unknown`; one whose guards all
fail is `blocked`. None of these change the state; each is an info problem
(`machine.event_rejected`, `machine.event_unknown`,
`machine.event_blocked`). A simulation takes at most 1000 events and ten
seconds in all (`model.too_large`, exit 2); the object's payload is
converted once, then changes from step to step: its status field is set
to each state, and a fired transition's effects set their fields.

### Every machine of the object takes the event

As in a flow ([What a
flow means](#what-a-flow-means)), an event is delivered to every machine of the
object, each starting in its initial state (or, with `--flow --instance`,
the instance's `start` for it): each machine with a transition on the
event must take it, and they move together; when one of them cannot (no
transition from its state, no guard passed, an error), none moves and the
step is `blocked`, its note naming that machine. The output follows the
machine asked for; a step's `others` lists what each other machine with a
transition on the event did. Effects of every fired transition are
evaluated on the object before the event and set at once
(`machine.effect_conflict` keeps two machines from setting one field).

### Effects in a simulation

The candidate that fires has its effects
evaluated on the object before the event (its guard passed on the same
values), and the step lists what its effects changed, in `changes`: each
value that differs, by path, with its value before and after
(`total.amount: 10 → 15` for an embedded object's field; a list or a
scalar is one change), in field order. Values are written as payloads are
(a `date` as `2026-03-02`, any other timestamp RFC 3339, a `1h30m` duration: [Dates](#dates)), so the final object can be
given back as `--object`. A value whose JSON is over 256 bytes is cut and
shown as text ending `… (truncated: N bytes)`, marked `truncated`; once a
run's changes pass 64 KiB no more are listed and the output says so
(`changes_cut`, `note`), in the CLI and over MCP alike. An effect that
errs makes the candidate's result `error` (`error` says which effect and
why) and the step `blocked`, like a guard that cannot be evaluated:
nothing changes and no later transition is tried; an object the effects
would grow past the payload limits blocks the step too.

### A rule on an object: `evalRule`

`evalRule` is how a rule's result on an object is decided wherever the
object may leave fields out: `object check` (and the `eval` target's
`checkObject`), `machine simulate`, `flow simulate` (and the target's
`step`, `simulate` and `runFlow`). Its results are `pass`, `fail`,
`error` and `unchecked`. **A rule is evaluated, always; it is
`unchecked` only when evaluating it needed a field the object leaves
out.** In order:

1. **A rule that does not type-check is `error`** ("it does not
   type-check"), without evaluating anything.
2. **`object check` only: a rule that reads a field dropped for a `type`
   or `scale` issue is `unchecked`**, without evaluating it, with
   `missing` the dropped fields it reads (by `Fields()`, the syntactic
   reads below; sorted). Such a field is present with a value the rule
   cannot be given: treating it as absent would make
   `!has(self.f) || …` hold on a value that is not valid, so the rule is
   not evaluated at all ([Checking an instance](#checking-an-instance)).
   A simulation has no such fields: a value that does not convert fails
   the whole call (`model.bad_value`).
3. **Otherwise it is evaluated** on the object as bound (the declared
   top-level fields it has, converted; each by name, and the whole object
   as `self`), as `rule test` evaluates a payload, with the same cost
   limit (1,000,000) and time limit. `true` is `pass`, `false` is
   `fail`. An error is `unchecked` when it is an **absent-field error**
   (below), else `error` with the error (the cost or time limit
   included: that is `error`, marked as the engine's limit, as before).

**An absent-field error** is the error the evaluation ended in, when it
arose reading a **declared top-level field the object leaves out**: the
field by name (`f`, which then has no binding: cel-go's "no such
attribute(s): f"), or as `self.f` (the bound object has no key `f`:
"no such key: f"), including when that read is the operand of a longer
read (`total.amount`, `self.total.amount` and `has(self.total.amount)`
with `total` absent are all absent-field errors on `total`). Where the
error arose decides, not its message or kind: the read's root must be
the variable of a declared field (not a comprehension's variable that
shadows one, which is always bound: an identifier is a comprehension's
variable when an enclosing comprehension of the checked AST binds its
name as its iteration or accumulator variable, as `evalrt`'s `readsVar`
scopes them) or `self` with its first selection a declared field, and
that field must be absent from the bound object. cel-go fuses a chain of
selections and indexes (`self.f.g`, `xs[0]`, `m['k']`, `xs[i].q`) into
one attribute whose error is labelled at the chain's outermost node, with
the same message whether its root or a deeper key is missing; so the
chain is what is classified, and it is an absent-field error exactly
when its root field is absent (`xs[0] > 0` with `xs` absent is
`unchecked`, missing `xs`). cel-go fuses a conditional (`c ? a : b`) the
same way, labelled at the `?:` whichever part erred: its condition's
roots are candidates, and a branch's only when the condition took that
branch (its value, `true` or `false`, read from a second, state-tracking
run of the same program, made only for such an error); among the
candidates left, the error is an absent-field error on the absent root
cel-go's message names ("no such attribute(s): f", or "no such key: f"
for `self.f`). So `(x > 0 ? y : 1 / zero) > 0` with `x: 0`, `zero: 0`
and `y` absent is `error` (the division, in the branch taken), and
`(has(self.shipping) ? shipping.country : self.country) == 'US'` with
`shipping: {}` and `country` absent is `error` (no such key: country, in
`shipping`), not `unchecked`.
Everything else that errs stays `error`, as it does today:

- a field of an embedded object the value leaves out (`total.amount`
  with `total: {}`: "no such key: amount"), and a key a map or list
  lacks when the map or list is present (`m['k']`, `xs[3]`);
- anything on a null: a field present with the value `null` is present
  (`has(self.f)` is true), so `f > 0` with `f: null` is `error` (no such
  overload), and `total.amount` with `total: null` is `error`, not
  `unchecked`;
- a read through anything but a field's variable or `self` (`dyn(self).f`,
  `[self][0].f`); and, on an object with a field named `self`, `self.f`
  (it selects that field's value).

**`has()` on an absent field is `false`**, never an error and never
`unchecked`: `has(self.f)` reads the key's presence, not the value.
`has(self.f.g)` with `f` absent reads `f` and is an absent-field error
on `f`; with `f` present and lacking `g`, or `f: null`, it is `false`.

**Errors are values until something decides the result** ([eval.md,
Errors are values](eval.md#errors-are-values)): `||` is `true` at a
`true` term and `&&` `false` at a `false` one whatever the other terms
gave, `?:` evaluates only the branch taken, and otherwise the error is
the one cel-go's evaluation gives: the first term's in `&&`/`||`, the
first argument's in a call, and in a comprehension what its expansion
gives ([eval.md, Comprehensions](eval.md#comprehensions)): `all` and
`exists` keep the first error, but `filter`, `exists_one` and the
three-argument `map` step `p ? … : @result`, so a later element's error
replaces the accumulator and the last error wins. So an absent
read a short circuit, `has()` or the untaken branch keeps from deciding
the result does not make the rule `unchecked`:

| Rule | Object | Result |
|---|---|---|
| `!has(self.returnedOn) \|\| returnedOn >= borrowedOn` | `returnedOn` absent | `pass` |
| `returnedOn >= borrowedOn \|\| !has(self.returnedOn)` | `returnedOn` absent | `pass` (the error is absorbed) |
| `!(status in ['in_progress', 'resolved']) \|\| has(self.assignee)` | `status: open`, `assignee` absent | `pass` |
| the same | `status: resolved`, `assignee` absent | `fail` (`has()` is `false`) |
| `status != 'resolved' \|\| resolution > 0` | `status: resolved`, `resolution` absent | `unchecked`, missing `resolution` |
| `x > 0 && y > 0` | both absent | `unchecked`, missing `x` (the first error) |
| `1 / zero > 0 \|\| x > 0` | `zero: 0`, `x` absent | `error` (division by zero came first) |
| `d > 1.5` (`d` a decimal) | `d` absent | `unchecked`, missing `d` |
| `d > 1.5` | `d: null` | `error` |
| `total.amount > 1.0` | `total` absent | `unchecked`, missing `total` |
| `total.amount > 1.0` | `total: {}` | `error` (no such key: amount) |
| `xs[0] > 0` | `xs` absent | `unchecked`, missing `xs` |
| `xs[0] > 0` | `xs: []` | `error` (index out of range) |
| `xs.filter(x, x > a).size() > 0` | `xs: [1, 2]`, `a` absent | `unchecked`, missing `a` (the last element's error) |

**`missing` is the one field whose absent read the result is**, a list of
one (step 2's list aside); other absent fields the rule would need may
appear once that one is given. It is never a field a short circuit or
`has()` kept the evaluation from needing.

**The engine says it.** `internal/expr` returns an absent-field error as
a typed error naming the field (`model.AbsentFieldError`, read with
`errors.As`) across the `model.Expressions` seam. An engine behind the
seam that does not return it gives `error` for such a rule, never
`unchecked`: no other error is read as one.

What a rule reads (`Fields()`, syntactic: every identifier naming a
declared field and every `self.f`, `has(self.f)` included) no longer
decides `unchecked` (except step 2's dropped fields); a simulation still
uses it to decide which rules to evaluate again after a step (a rule's
result can only change when a field it reads does). `rule test` is
unchanged: it has no `unchecked`, and a payload whose evaluation needs a
field it leaves out is `error` ("the payload does not set a value it
reads"), so a stored case that leaves out what its rule needs fails
`validate`. A guard or an effect that needs an absent field errs and
blocks its event, as before.

### Rules in a simulation

The object's rules with an expression are
evaluated (`evalRule`, above) on the starting object first: those that
fail or cannot be evaluated there are `start_rules`, the baseline. After
each step that changes a field a rule reads, it is evaluated again, and
the step's `rules` lists only the rules whose result changed, with `was`,
its last result (`pass`, `fail`, `error` or `unchecked`; never empty: the
baseline gave every rule one), and `missing` when the result is
`unchecked`. A step compares results only: a rule `unchecked` before and
after it, missing another field (`x`, then `y`), is not listed; the run's
`unchecked` names the field it missed last. On the wire this changes two things: `was` was empty (left
out) after an unchecked evaluation and is now `unchecked`, and a step's
rules now include a rule that became `unchecked` (it was skipped), with
its `missing`. Unchecked rules are evaluated, so they spend the run's time and, in the `eval` target, its step budget. In text a step says:

- `pass` after `fail` or `error`: "rule R-002 holds again";
- `pass` after `unchecked`: "rule R-002 now holds" (it was never known
  to fail);
- `fail`: "rule R-002 fails", `error`: "rule R-002 cannot be evaluated:
  …" (whatever `was` is);
- `unchecked`, with `missing`: "rule R-002 is not checked: the object
  leaves out resolution". A rule can become `unchecked` after it passed
  or failed: a step that moves `status` to `resolved` makes `status !=
  'resolved' || resolution > 0` need `resolution`. That is a change and
  is listed, never dropped silently.

Each rule that comes to fail or err is said once as an info problem
(`machine.rule_failed`): a report, never a stop. The rules whose last
evaluation was `unchecked` at the end of the run are listed in
`unchecked` with their `missing`, and one info problem says how many
(`machine.rule_unchecked`, "N rules not checked (R-002): the object
leaves out returnedOn; give them in the object's payload"; its text is
unchanged). The output's `object` is the object at the end (the status
fields included). In a flow with `--instance`, the instance's `with:` values are
the starting object, under the `--object` payload, which wins key by key
at the top level (a `total` given in `--object` replaces the instance's
whole `total`).

### Simulating in a flow

In a flow (`--flow FLOW`): the machine starts where that flow starts
it, unless `--from` says otherwise: in the `start` of the instance
`--instance NAME` names (it must be an instance of the machine's object;
a `start` naming another machine of it leaves this one in its initial
state), or, without `--instance`, in the initial state (the implicit
instance). `--interrupt WHEN` (it needs `--flow`) then names one of the
flow's interruptions (by its `when`: exact first, then trimmed, then its
number): after the events, its event, if any, is delivered as
compensation by the same rules (output `interruption`: its `when`, its
event and that step; a machine that cannot take it stays), and the run
ends interrupted (`interrupted: true`). An interruption without an event
changes no state, and neither does one that names other instances
(`instance:`, `instances:`; the implicit instance is never one): its
`note` says so, and `--interrupt-payload` is then `model.bad_value`. Without `--flow` the output is as before. The flow
gives only the instance's start and the interruption: the events are the
`--event`s given, never the flow's steps (a run that does not follow the
steps is not refused). `flow simulate` follows them.

### Running a flow

Running a flow (`flow simulate FLOW`; over MCP, `machine_simulate`
with `flow` and no `machine`, its output in `run`): one run of the flow by
[What a flow means](#what-a-flow-means), with concrete payloads, through the
simulator `machine simulate` uses (so an event does the same in both:
the instance's machines take it together, the first transition whose
guard passes fires, a guard or effect that errs stops the event (an effect giving a NaN or an infinity errs, in a step and in a compensation alike), effects
apply at once from the values before, rules are reported as they
change). Read-only.

- **Instances.** The run drives the flow's declared instances, in order,
  then one implicit instance per object its steps name as `aggregate`,
  named by the object's qualified name (`Ordering.Order`, which no
  declared instance can be called). Each starts where the flow starts it
  (its `start`, else its machines' initial states; a machine with no
  initial state never moves) with its `with:` values. `--instance-payload
  INSTANCE=PAYLOAD` (repeatable; JSON or YAML) gives an instance's
  starting object, over its `with:` values key by key at the top level
  (as `machine simulate --instance`); `INSTANCE` is a declared instance's
  name, else an object a step names as `aggregate` (as the step spells
  it, or `Context.Name`) for its implicit instance; `Context.Name` always
  means the implicit instance, so a declared instance named like an
  object never hides it (the TUI and the playground use that key). A key
  that names no instance of the run is `model.not_found` (exit 3, listing
  them). Fields
  left out are absent: a guard that reads one errs, which blocks.
- **Steps run in order.** `--payload STEP=PAYLOAD` (repeatable; `STEP` the
  step's command, or its number, 1 the first) is the step's event payload
  (empty when not given). Every payload (a step's, a failure path's, the
  interruption's) is converted to its event's field types before anything
  runs: a value that does not convert is `model.bad_value` (exit 2), and
  a key the event does not declare is `model.unknown_payload_key` (a
  warning), as for an object. A step's event goes to its instance's machines,
  spelt as the instance's object reads it (`PaymentReceived` in Ordering
  is `Ordering.PaymentReceived` to `Payments.Payment`): the step is
  `fired` when they take it, `completed` when it drives nothing (no
  instance, an aggregate with no machine or that does not resolve, no
  event, an event that does not resolve) and `blocked` otherwise
  (no machine of the instance has a transition on the event, a guard
  failed or erred, one machine cannot take it while another could). A
  step with `instances:` delivers its one payload to each of them, from
  the objects before the step, and fires only when every one takes it:
  its `instances` lists each instance's `machines`, `changes`, `rules`
  and `note` in the step's order (a step with one instance has none),
  and its own `instance`, `machines`, `changes` and `rules` are the
  first's; when
  one is blocked none of them moves (each one that could have taken it
  is reported `blocked`, its note naming the instance that could not).
- **A blocked step** takes a failure path and the flow ends `failed`:
  its first, or the one `--failure STEP=WHEN` names (its `when`, exact
  first then trimmed, else its number). Its event, if any, goes as
  compensation to the failure path's targets (`instance:`,
  `instances:`, in the order named), else to the step's instances, with
  the payload `--failure-payload STEP=PAYLOAD` gives (empty when not
  given; a failure path with no event takes none, `model.bad_value`):
  each machine that can take it moves on its own, one that cannot stays
  (a guard that reads a field the payload leaves out errs, so its
  machine stays). With several targets, the failure's `deliveries` list
  what it did to each (`delivery` is the first, as with one). A blocked step with no
  failure path ends the flow `stuck`.
- **Locks.** With one run a lock is never contended: each step reports
  the instances the run holds after it (`holding`, absent when none),
  and the run's end lets go of them. `--held INSTANCE` (repeatable; over
  MCP `held`) says another run holds that lock throughout: a step that
  names it is `blocked` (`locked` names the instance, the note says the
  lock is another run's) and takes a failure path as above, whose
  compensation, like an interruption's, skips that instance (its
  delivery says `skipped: locked`, with no machines; an interruption
  lists it only when a machine of the instance has a transition on the
  event, as it lists an unlocked delivery). A name that is no
  declared instance is `model.not_found` (exit 3, listing them); a
  declared one with no lock (no step holds it, or it is not shared) is
  `model.bad_value` (exit 2). So the refusal a lock causes can be run and
  `--expect`ed (`--held old --expect failed@TakeLocks`).
- **An interruption** (`--interrupt WHEN`, matched as `machine simulate`
  matches it, with `--interrupt-at STEP`, the step whose place it takes:
  its command or number, 1 before the first step; and `--interrupt-payload`
  for its event) happens instead of that step: its event, if any, goes to
  the instances it names, else every instance, as compensation (each
  machine on its own), and the flow ends `interrupted`. A run that ends before that step (failed or stuck)
  never reaches it, and its `note` says so. A flow ends `done` after its
  last step, so no interruption follows it.
- **Output**: `instances` (each with its machines' start states and the
  rules that fail on its starting object), `steps` (each with its
  `outcome`, the `machines` that have a transition on its event with
  their candidates and guards, its `changes` and `rules`, a `note`, and
  for a blocked step the `failure` path taken with what its event did),
  the `interruption`, `end` (`done`, `failed`, `stuck` or
  `interrupted`), `at` and `at_step` (the step it ended at), and `final`:
  each instance's machines' states, object and unchecked rules (an
  instance whose aggregate does not resolve has no `object`; once the
  final objects pass 64 KiB in all, each later one is cut like a change's
  value, marked `truncated`, and `note` says so). Info problems:
  `flow.step_blocked` per blocked step, `machine.rule_failed` once per
  instance and rule, `machine.rule_unchecked` per instance, and
  `flow.input_ignored` per input the run did not use (an object for an
  instance whose aggregate does not resolve, a payload for a step that
  just completes, a failure path or its payload for a step that was not
  blocked).
- **One run.** A run is one run of the flow: `shared` changes nothing
  in it, and runs interleaved together are the `tla` target's (`runs`),
  which explores every interleaving rather than one.
- **A run reports; `--check` or `--expect` makes it a check.** It exits 0 whatever
  its end, as `machine simulate` does. `--check` alone expects `done`; `--expect END` (`done`, `failed`,
  `stuck` or `interrupted`), or `END@STEP` (`failed@2`,
  `stuck@CapturePayment`) for the step it ends at (given but blank is
  `model.bad_value`, never "no check"), fails with
  `flow.unexpected_end` (exit 1) when the run ends otherwise (docs/contract.md,
  Checks): a scenario test for CI, one line per path.
- **Limits** are `machine simulate`'s: each payload and object 64 KiB,
  1024 items, 32 levels (`model.too_large`, exit 2); at most 1000 of each
  repeatable input; a flow of more than 1000 steps or 1000 declared
  instances is not run (`model.too_large`); ten seconds and 64 KiB of listed changes for the
  whole run, across its instances, compensations included (a deadline
  that passes delivering one is `model.too_large` too; a run its caller
  cancels is `run.cancelled`, as any command). A payload or object given twice for
  one step or instance, a payload for a step with no event, or a value
  that does not convert to its field's type is `model.bad_value` (exit
  2).

The checkout example, one run per end (`examples/checkout`; the
`scripts/checkout.sh` gate runs them):

```sh
O='order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}'
P='payment={"amount": {"amount": 10, "currency": "EUR"}}'
TEN='{"amount": {"amount": 10, "currency": "EUR"}}'
NINE='{"amount": {"amount": 9, "currency": "EUR"}}'
domainforge flow simulate PlaceOrder --instance-payload "$O" --instance-payload "$P" --payload "CapturePayment=$TEN" --expect done
domainforge flow simulate PlaceOrder --instance-payload 'order={"lines": []}' --expect failed@PlaceOrder
domainforge flow simulate PlaceOrder --instance-payload "$O" --instance-payload "$P" --payload "CapturePayment=$NINE" --expect failed@CapturePayment
domainforge flow simulate PlaceOrder --instance-payload "$O" --instance-payload 'payment={"amount": {"amount": 9, "currency": "EUR"}}' --payload "CapturePayment=$TEN" --expect failed@CapturePayment
```

## Evaluating outside DomainForge

The contract the `eval` target's two runtimes implement is in
[eval.md, Evaluating outside DomainForge](eval.md#evaluating-outside-domainforge):
[Payload values](eval.md#payload-values), [Expressions](eval.md#expressions),
[Effects outside DomainForge](eval.md#effects-outside-domainforge),
[Machines outside DomainForge](eval.md#machines-outside-domainforge),
[Flows outside DomainForge](eval.md#flows-outside-domainforge), [Limits and
errors](eval.md#limits-and-errors) and [What the evaluator's results
add](eval.md#what-the-evaluators-results-add). Checking an instance (the
`fields` half of its `checkObject`, and `object check`) is model behaviour
and stays here.

### Checking an instance

`model.CheckInstance` (the `fields` half of `checkObject`, and `object
check OBJECT --payload P`) says whether a state is a valid instance of an
object: present where it must be, of its types, within its constraints. It
reports every problem it finds, each as an issue `{path, kind, message}`,
and never stops at the first.

1. **The limits first.** A payload over the payload limits is
   `model.too_large` (exit 2), and one that is not a mapping
   `model.bad_payload` (exit 2), `null` (or YAML's `~`) included: it is no
   state (`{}` is the empty one). No issues are listed.
2. **Each declared field** of the object, in declaration order, then (for
   an embedded value) each embedded object's fields in its own order, and
   a list's elements by index. A path is the field name, `.` and the field
   for an embedded object's field, and `[i]` (0 the first) for an element:
   `lines[0].price.amount`.
   - **`required`**: a field with `required: true` or `identity: true`
     must be present (a key of the mapping), at every level: the
     instance's own fields and those of each embedded object (an embedded
     entity's identity too), in a list too. Absent, it is one issue, kind
     `required`. This is the tla target's rule (`tla_expr.go`, `required`),
     not the JSON Schema read shape's, which requires identity and status
     fields only at an aggregate's root. A status field is required only
     when it says so (the machine sets it). A field that is not required
     may be absent: nothing else is checked for it.
   - **`null`**: a field present with the value null is one issue, kind
     `null` ("null is no value; leave the field out"), required or not; so
     is a null element of a list. Nothing else is checked for it.
   - **`type`**: a value that does not convert to its field's type (the
     table in [Payload values](eval.md#payload-values)) is one issue, kind
     `type`, with the conversion's message, except a decimal past its
     `scale`, which is kind `scale`. Nothing else is checked for that
     value; its siblings are. A list or embedded value is checked inside,
     element by element and field by field; its own constraints (a list's
     `min_length` and `max_length`) are checked only when everything inside
     it converts (a null inside converts). So one element that does not
     convert, however deep (a `scale` issue at `lines[1].price.amount`),
     hides a breach of the list's `min_length` or `max_length`: the
     result lists the element's issue and not the length's, and a fixed
     element can uncover a length issue. This holds past the 1000-issue
     cap too: a value that does not convert counts even when its issue is
     not listed.
   - **`enum`**: a value that converts is compared, by value in its
     field's type, with each enum value read as that type, by the parsers
     `EnumValueFits` uses: text exactly (code point for code point, no case
     folding, no trimming); an integer by `strconv.ParseInt(v, 10, 64)`; a
     number by `strconv.ParseFloat(v, 64)`, compared as doubles (a value
     that is no finite number, `NaN` or `+Inf`, does not fit and matches
     nothing, as `EnumValueFits` says); a decimal
     by `ParseFloat` too (so its enum value must also read as a decimal,
     `decimal.Parse`), compared as decimals (`1.50` is the enum value
     `1.5`); a boolean by `strconv.ParseBool` (`"1"`, `"t"`, `"T"`,
     `"TRUE"`, `"true"`, `"True"` are true, and their counterparts false);
     a `date` or `datetime` as an instant (read as a payload string is; a
     `date`'s only at a UTC midnight, as a date payload is), a `duration`
     as a duration. An enum value that does not read as the
     type matches nothing (validate warns of it, `rule.bad_constraint`).
     A value equal to none is one issue, kind `enum`; its message names the
     value by its type (`the decimal 0.05`, `the date 2024-03-01`) and at
     most the enum's first five values, each clipped, then how many more. On a list field the
     enum applies to each element (as the JSON Schema target writes it).
     A status field's enum is compared so too: the ignoring of case, `_`
     and `-` that relates states to enum values is the machine's, not a
     field check. A field with no enum has no enum check, a status field
     included (the JSON Schema target gives such a status field its states'
     names as an enum; CheckInstance does not).
   - **`min`, `max`, `min_length`, `max_length`, `pattern`**: each is
     the CEL that `rule list` shows for the field, one constraint at a
     time, over the variables of the field's own object (the embedded
     value's object for an embedded object's field, each element's for a
     list of objects), evaluated on the present, converted value. `rule
     test` runs the same CEL as `!has(self.f) || (CONSTRAINT)`; the guard
     only makes an absent field hold, and no absent field is evaluated
     here, so CheckInstance compiles the bare constraint (a field named
     `self` would otherwise shadow `self` and break every constraint of
     the object). The constraints: `f >= MIN`, `f <= MAX` (a bound is a float64 in the
     model, written into the CEL by `ConstraintExpression`: an integer
     field's whole bound as an int literal, any other with `formatFloat`'s
     shortest text, which for a decimal field the decimal rules then read
     as an exact decimal; so a decimal bound is the decimal of the
     float64's shortest text, not of what the file says), `size(f) >= MIN_LENGTH`
     and `size(f) <= MAX_LENGTH` (code points for text, elements for a
     list), and `f.matches(PATTERN)` (RE2, unanchored). Each that is
     `false` is one issue of its kind, in that order. An evaluation can
     still err on a value that converted: past the cost limit (a long
     literal `pattern` on a long string is "too costly"). Such a
     constraint is neither held nor broken: it is one issue of kind
     `constraint_error`, with the error, and like `too_costly` it is not
     an authoritative answer (the field may or may not be within it; `ok`
     is false, as for an error-severity rule that errs). A field's
     constraints hold exactly when `rule test` on the field passes, and
     `rule test` errs exactly where there is a `constraint_error`; on an
     object with a field named `self`, `rule test` cannot compile the
     field's check, and CheckInstance is the definition. A constraint
     whose CEL does not compile (`min` on text, `pattern` on a list:
     validate's `rule.bad_constraint` errors; a pattern past its length
     cap, `model.invalid`, can be past CEL's expression size too) is not
     evaluated: it is one issue of kind `constraint` per such constraint,
     on each value it would apply to, naming it, with the compile error
     clipped. A pattern that is not RE2 (also `rule.bad_constraint`)
     compiles as CEL and errs when it runs, since cel-go compiles the
     pattern at each evaluation: one `constraint_error` on each value
     (`TestEval_PatternsNotRE2OrPastTheCaps`).
   - **`format`**: a value of a field with a defined [format](#formats)
     (the ten, by type or `format:`, or by the identity a `ref` holds) that is
     not valid in it is one issue, kind `format`, after `pattern`'s; the rest
     of the formats are not checked.
   - A flow instance's `with:` values are checked by this section's
     per-field check, key by key, less the top level's `required` (a
     `with:` is a partial start): every other issue is `flow.with_value`,
     but a `constraint` or `constraint_error` issue on a field validate
     reports as `rule.bad_constraint` is left to that problem
     ([Instances and interruptions](#instances-and-interruptions)). A
     literal effect is checked the same way, as `machine.effect_type`. A
     top-level status field is never a `with:` key (`flow.with_status`),
     though a payload may carry one.
   - Keys the object does not declare are not issues (`object check`
     warns of them, `model.unknown_payload_key`).
3. **At most 1000 issues** are listed; past that the result says
   `truncated` (a payload within the limits holds fewer than 8192 values,
   so the cap bounds the output, not the work). Each message is at most
   1024 bytes, and the model text it quotes (an enum, a pattern, an error)
   is clipped, so the output is bounded too.

`object check` also reports the object's rules, as `checkObject` does:
each rule of the object, in order, with its `id`, `severity`, `message`,
`requirements` and `result`: `pass`, `fail`, `error` (with `error`, why),
`unchecked` (with `missing`), or `prose` for a rule with no expression,
by [`evalRule`](#a-rule-on-an-object-evalrule), evaluated on the state as bound for the
simulator, less every top-level field that had a `type` or `scale` issue
anywhere in it: a rule that reads one (by `Fields()`) is `unchecked`
without being evaluated, missing those fields (sorted); any other rule is
evaluated, and is `unchecked` only when its evaluation needed a field the
state leaves out (missing that one field). A
null field stays in, as it does in a simulation. Only the object's own
rules run, not those of embedded objects. `ok` is true when there is no
issue and no rule of severity `error` is `fail` or `error`; `unchecked`,
`prose` and a warning's or info's failure leave it true. `object check
--report` reports: it exits 0 whatever it finds, with the gate's findings
(below) as its problems.

`object check` is a gate by its name ([contract.md,
Checks](contract.md#checks)): it fails, exit 1, exactly when `ok` is
false, so a fixture can gate CI. Its findings are the report's, as
problems, in the report's order: an `object.bad_field` error per field
issue (the payload path and the message, at the top-level field the path
starts in: `Problem.Field` is that field), one more when the
list was truncated, then an `object.rule_failed` error per rule of
severity `error` that is `fail` or `error`, then the warnings (an
unknown key). An `unchecked` rule is not a finding: a state that leaves
out an optional field the rule reads is a valid state the rule does not
judge, which is not a check left unrun (the reason `rule test` fails on
cases its budget did not reach). In text mode the report prints too, as
without the check. The state can come from a file (`--payload
@fixture.json`, or `-` for stdin: [contract.md, Payloads from a
file](contract.md#payloads-from-a-file)), so `object check Support.Ticket
--payload @fixtures/ticket-1042.json` replaces `--payload "$(cat
…)"`.
