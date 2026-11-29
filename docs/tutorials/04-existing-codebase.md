# 4. Adding DomainForge to an existing codebase

In this tutorial you add DomainForge to a small support-ticket service
that already exists, written in TypeScript. You put the model in a
subdirectory of the repository, write down what the code already does
(the types, the status values and the checks in its functions), link each
model element back to the line of code it describes, and then check the
code against the model: with sample payloads, with a ticket exported from
the service's data, and with the evaluator DomainForge generates, imported
into the service's own tests. You finish by gating the model in CI and by
setting the repository up for a coding agent. DomainForge has no importer
that reads code: you, or an agent, write the model, and DomainForge checks
it.

## Prerequisites

- DomainForge on your `PATH`, and the conventions of these tutorials: see
  [the tutorials' index](README.md).
- Node for section 6 ([the versions](../../CONTRIBUTING.md#requirements)),
  and git.
- No schema.org database and no network.

You do not need tutorials 1 to 3: this one stands alone, and explains each
idea when it first appears.

## 1. The service you start with

The service is a helpdesk. A customer raises a ticket; an agent takes it,
resolves it, and the customer may reopen it, at most twice; a resolved
ticket is closed. All of that lives in one file. Create the repository
and its code (in a real project these files already exist):

```sh
mkdir helpdesk && cd helpdesk
git init -q
cat > package.json <<'EOF'
{ "name": "helpdesk", "private": true, "type": "module" }
EOF
mkdir src
cat > src/ticket.ts <<'EOF'
// The helpdesk's ticket: what it holds and how its status moves.
export type TicketStatus = "open" | "in_progress" | "resolved" | "closed";

export interface Ticket {
  id: string;
  customerId: string;
  subject: string;
  priority: number; // 1 (urgent) to 4 (low)
  status: TicketStatus;
  assignee: string; // "" until an agent takes the ticket
  reopenCount: number;
}

export function validate(t: Ticket): string[] {
  const errors: string[] = [];
  if (t.subject.length < 1 || t.subject.length > 120) errors.push("subject must be 1 to 120 characters");
  if (t.priority < 1 || t.priority > 4) errors.push("priority must be 1 to 4");
  if ((t.status === "in_progress" || t.status === "resolved") && t.assignee === "") {
    errors.push("a ticket being worked on has an assignee");
  }
  return errors;
}

export function assign(t: Ticket, agent: string): Ticket {
  if (t.status !== "open") throw new Error(`cannot assign a ${t.status} ticket`);
  return { ...t, status: "in_progress", assignee: agent };
}

export function resolve(t: Ticket): Ticket {
  if (t.status !== "in_progress") throw new Error(`cannot resolve a ${t.status} ticket`);
  return { ...t, status: "resolved" };
}

export function reopen(t: Ticket): Ticket {
  if (t.status !== "resolved") throw new Error(`cannot reopen a ${t.status} ticket`);
  if (t.reopenCount >= 2) throw new Error("a ticket is reopened at most twice");
  return { ...t, status: "open", reopenCount: t.reopenCount + 1 };
}

export function close(t: Ticket): Ticket {
  if (t.status !== "resolved") throw new Error(`cannot close a ${t.status} ticket`);
  return { ...t, status: "closed" };
}
EOF
cat > src/customer.ts <<'EOF'
export interface Customer {
  id: string;
  email: string;
  name: string;
}
EOF
```

`git init` matters later: code locations in the model may point anywhere
inside the git work tree that holds it, and without one, nowhere outside
the model's own directory (section 5).

## 2. A project in a subdirectory

A DomainForge *project* is a directory of YAML files with a
`domainforge.yaml` at its root ([project-format.md,
Layout](../project-format.md#layout)). In an existing repository, keep it
in a subdirectory of its own, so the model's files do not mix with the
code's. Create it in `domain/` with `init`, giving the *namespace*, the
reverse-DNS name every element's identity starts with:

```sh
domainforge init Helpdesk --project domain --namespace com.example.helpdesk
```

```text
Created the project Helpdesk (namespace com.example.helpdesk, schema.org 30.1).
Wrote 3 files:
  create  domainforge.yaml   +6 -0
  create  glossary.yaml      +1 -0
  create  requirements.yaml  +1 -0
```

`--project DIR` is a flag every command takes. Without it, DomainForge
looks for `domainforge.yaml` the way git looks for `.git`: in the current
directory, then in each parent up to the repository's root, and uses the
nearest project it finds ([project-format.md, Finding the
project](../project-format.md#finding-the-project)). It looks up, never
down, so from the repository root there is no project, and the error says
where one is:

```sh
domainforge validate # exit 3
```

```text
error: not a DomainForge project: there is no domainforge.yaml here or above (the search stopped at /home/you/helpdesk, the git work tree's root); domain/ holds one
  fix: domainforge validate --project domain
```

Either pass `--project domain` to every command, or work from inside
`domain/` or any directory below it. This tutorial does the second, and
goes back to the repository root for the code:

```sh
cd domain
domainforge validate
```

```text
OK: 3 files checked, 0 warnings, 0 info.
```

`domainforge.yaml` is both the project's settings and a layer of
configuration. Settings resolve flag first, then environment variable
(`DOMAINFORGE_*`), then the project's `domainforge.yaml`, then your user
config file, then the default. `config path` says which files are in play:

```sh
domainforge config path
```

```text
user     /home/you/.config/domainforge/config.yaml   (default, missing)
project  /home/you/helpdesk/domain/domainforge.yaml  (exists)
```

(`/home/you` stands for your home directory.) [contract.md, Configuration
commands](../contract.md#configuration-commands) lists the keys and which
of them only a user file may set.

One setting you add by hand: the *source base*, the directory that code
paths in the model are relative to. The code is one level up from the
project, so append it to `domainforge.yaml` in your editor, or:

```sh
cat >> domainforge.yaml <<'EOF'
sources:
  base: ..
EOF
```

## 3. Write down what the code already has

You describe the domain in DDD terms. A *bounded context* is a part of the
system with its own language (here, one: `Support`). An *aggregate* is an
object with its own identity and lifecycle that the rest of the system
refers to by ID (`Ticket`, `Customer`); a field typed `ref Customer` holds
a customer's ID, as `customerId` does in the code. The *glossary* holds the
terms. [project-format.md, Objects](../project-format.md#objects) lists
every kind and field type.

The quickest way to write a model down is as one *apply document*: YAML in
the same shape `domainforge export` prints ([project-format.md, apply and
export](../project-format.md#apply-and-export)). `apply` adds and updates
elements and never deletes. Read `src/ticket.ts` and `src/customer.ts` and
write `model.yaml`:

```sh
cat > model.yaml <<'EOF'
glossary:
  - name: Ticket
    definition: A customer's request for help, from when it is raised until it is closed.
  - name: Customer
    definition: Someone who raises tickets.
contexts:
  - name: Support
    description: Customers' tickets and the agents who work them.
    objects:
      - name: Customer
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: email, type: email, required: true}
          - {name: name, type: string, required: true}
      - name: Ticket
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: customerId, type: ref Customer, required: true}
          - {name: subject, type: string, required: true, min_length: 1, max_length: 120}
          - {name: priority, type: integer, required: true, min: 1, max: 4}
          - {name: status, type: string, required: true, enum: [open, in_progress, resolved, closed]}
          - {name: assignee, type: string, required: true}
          - {name: reopenCount, type: integer, required: true, min: 0}
EOF
```

Each check in `validate()` that concerns one field became a *field
constraint* (`min_length`, `max`, …), and the `TicketStatus` union became
the `status` field's `enum`. Every field is `required`, because the
TypeScript interface has no optional members. See what applying it would
do first, with `--dry-run`:

```sh
domainforge apply -f model.yaml --dry-run
```

```text
Would create 15 elements and update 0.
  + term Ticket
  + term Customer
  + context Support
  + object Support.Customer
  + field Support.Customer.id
  + field Support.Customer.email
  + field Support.Customer.name
  + object Support.Ticket
  + field Support.Ticket.id
  + field Support.Ticket.customerId
  + field Support.Ticket.subject
  + field Support.Ticket.priority
  + field Support.Ticket.status
  + field Support.Ticket.assignee
  + field Support.Ticket.reopenCount
Would write 4 files:
  create  contexts/support/context.yaml           +4 -0
  create  contexts/support/objects/customer.yaml  +18 -0
  create  contexts/support/objects/ticket.yaml    +42 -0
  update  glossary.yaml                           +9 -1

--- /dev/null
+++ b/contexts/support/context.yaml
@@ -0,0 +1,4 @@
+name: Support
+description: Customers' tickets and the agents who work them.
+meta: # written by DomainForge; do not edit
+  uri: df://com.example.helpdesk/support#01M8H7BT46QXCSGYD4DA9NAB36
…
```

A unified diff of each file follows (cut here). Nothing is written. Apply
it, and validate:

```sh
domainforge apply -f model.yaml
domainforge validate
```

```text
Created 15 elements, updated 0.
  + term Ticket
  + term Customer
…
Wrote 4 files:
  create  contexts/support/context.yaml           +4 -0
  create  contexts/support/objects/customer.yaml  +18 -0
  create  contexts/support/objects/ticket.yaml    +42 -0
  update  glossary.yaml                           +9 -1
OK: 6 files checked, 0 warnings, 0 info.
```

The files are under `contexts/support/`, one object a file. Each ends in a
`meta:` section that DomainForge writes: the identities that let a rename
keep its references ([project-format.md, System
metadata](../project-format.md#system-metadata-meta)). Leave it alone.

## 4. The lifecycle and the rule

The status moves in four functions, each with a check that throws. In the
model that is a *state machine* on the `status` field
([project-behaviour.md, Machines](../project-behaviour.md#machines)):
states, and *transitions* between them, each fired by an *event* (an
object of kind `event`). A transition can have a `guard`, a
[CEL](https://cel.dev) expression that must hold for it to fire, and
`effects`, fields it sets as it fires. `command` names the verb the code
calls.

What `validate()` checks across two fields (an assignee when the ticket is
being worked on) is a *rule*: a CEL expression with a message and test
cases, sample payloads that should pass or fail
([project-behaviour.md, Rules](../project-behaviour.md#rules)).

A partial document is a patch, so write the behaviour as a second
document that names only what it adds:

```sh
cat > lifecycle.yaml <<'EOF'
contexts:
  - name: Support
    objects:
      - name: TicketAssigned
        kind: event
        fields:
          - {name: agent, type: string, required: true}
      - {name: TicketResolved, kind: event}
      - {name: TicketReopened, kind: event}
      - {name: TicketClosed, kind: event}
      - name: Ticket
        machines:
          - name: lifecycle
            field: status
            states:
              - {name: Open, initial: true}
              - {name: InProgress}
              - {name: Resolved}
              - {name: Closed, terminal: true}
            transitions:
              - from: Open
                to: InProgress
                event: TicketAssigned
                command: assign
                effects:
                  assignee: event.agent
              - {from: InProgress, to: Resolved, event: TicketResolved, command: resolve}
              - from: Resolved
                to: Open
                event: TicketReopened
                command: reopen
                guard: reopenCount < 2
                effects:
                  reopenCount: reopenCount + 1
              - {from: Resolved, to: Closed, event: TicketClosed, command: close}
        rules:
          - id: R-001
            expression: "!(status in ['in_progress', 'resolved']) || assignee != ''"
            message: A ticket being worked on has an assignee.
            tests:
              - name: assigned and in progress
                expect: pass
                payload: {status: in_progress, assignee: sam}
              - name: in progress with nobody on it
                expect: fail
                payload: {status: in_progress, assignee: ""}
              - name: open and unassigned
                expect: pass
                payload: {status: open, assignee: ""}
EOF
domainforge apply -f lifecycle.yaml
```

```text
info: object Support.Customer (df://com.example.helpdesk/support/Customer#01M8H7BT4BNV05AKV1XMGV44DC) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object rm Support.Customer)
  at:  contexts/support/objects/customer.yaml:1 (Customer)
Created 15 elements, updated 0.
  + object Support.TicketAssigned
  + field Support.TicketAssigned.agent
  + object Support.TicketResolved
  + object Support.TicketReopened
  + object Support.TicketClosed
  + machine Support.Ticket#lifecycle
  + state Support.Ticket#lifecycle/Open
  + state Support.Ticket#lifecycle/InProgress
  + state Support.Ticket#lifecycle/Resolved
  + state Support.Ticket#lifecycle/Closed
  + transition Support.Ticket#lifecycle/Open:TicketAssigned:InProgress
  + transition Support.Ticket#lifecycle/InProgress:TicketResolved:Resolved
  + transition Support.Ticket#lifecycle/Resolved:TicketReopened:Open
  + transition Support.Ticket#lifecycle/Resolved:TicketClosed:Closed
  + rule R-001
Wrote 5 files:
  create  contexts/support/objects/ticket-assigned.yaml  +10 -0
  create  contexts/support/objects/ticket-closed.yaml    +4 -0
  create  contexts/support/objects/ticket-reopened.yaml  +4 -0
  create  contexts/support/objects/ticket-resolved.yaml  +4 -0
  update  contexts/support/objects/ticket.yaml           +65 -0
```

The state names (`InProgress`) match the enum's values (`in_progress`)
ignoring case, `_` and `-`, and a simulation writes the enum's spelling
into `status`. The info line is `apply` being careful: `lifecycle.yaml` lists
the context's `objects:` without `Customer`, so `apply` reports that the
document leaves it out, in case you meant to remove it (with `rm`). It
keeps it.

`validate` runs every rule's test cases and analyses the machine
(unreachable states, dead ends, guards that overlap):

```sh
domainforge validate
```

```text
OK: 10 files checked, 0 warnings, 0 info.
```

Why `assignee` is `""` rather than absent: that is what this codebase
stores for "nobody". If your code leaves the field out instead, write the
rule with `has()`: `!(status in ['in_progress', 'resolved']) ||
has(self.assignee)`. `object check`, a simulation and the generated
evaluator evaluate it on a state that leaves `assignee` out (`has()` is
false there, so a resolved ticket with nobody fails). A rule is
*unchecked*, and does not fail the check, only when evaluating it needs a
field the state leaves out, as `assignee != ''` does on a resolved ticket without one
([project-behaviour.md, A rule on an
object](../project-behaviour.md#a-rule-on-an-object-evalrule)).

## 5. Link the model to the code

Each element can carry *sources*: where it comes from, as a citation
(`ref`), a URL, or a place in the code (`path`, `line`, `symbol`, `note`)
([project-format.md, Sources](../project-format.md#sources-citations-and-code-locations)).
A `path` is relative to the source base you set in section 2, so it reads
as it does in the repository. DomainForge never opens it. `source add`
appends one:

```sh
domainforge source add Support.Ticket --source '{path: src/ticket.ts, line: 4, symbol: Ticket}'
domainforge source add 'Support.Ticket#lifecycle' --source '{path: src/ticket.ts, line: 2, symbol: TicketStatus}'
domainforge source add 'Support.Ticket#lifecycle/Resolved:TicketReopened:Open' --source '{path: src/ticket.ts, line: 34, symbol: reopen, note: the limit of two is checked in reopen()}'
domainforge source add R-001 --source '{path: src/ticket.ts, line: 18, symbol: validate}'
```

```text
Updated object Support.Ticket.
Wrote 1 file:
  update  contexts/support/objects/ticket.yaml  +4 -0
Updated machine Support.Ticket#lifecycle.
Wrote 1 file:
  update  contexts/support/objects/ticket.yaml  +4 -0
Updated transition Support.Ticket#lifecycle/Resolved:TicketReopened:Open.
Wrote 1 file:
  update  contexts/support/objects/ticket.yaml  +5 -0
Updated rule R-001.
Wrote 1 file:
  update  contexts/support/objects/ticket.yaml  +4 -0
```

The references name elements as everywhere in DomainForge: `Context.Object`,
`#machine` after an object, `/From:Event:To` for a transition, a rule by
its ID. `source set` replaces an element's list and `source clear` empties
it. `source list` answers the reverse question, which elements cite a
file; `--path` takes a path on your machine, relative to the current
directory:

```sh
domainforge source list --path ../src/ticket.ts --within 'Support.Ticket#lifecycle'
```

```text
base: ..
sources:
  - element:
      kind: machine
      label: machine Support.Ticket#lifecycle
      paths:
        - contexts/support/objects/ticket.yaml
      uri: df://com.example.helpdesk/support/Ticket/machine:lifecycle#01M8H7BT4K74V8VASAWKPDNBDV
    index: 1
    source:
      line: 2
      path: src/ticket.ts
      symbol: TicketStatus
  - element:
      kind: transition
      label: transition Support.Ticket#lifecycle/Resolved:TicketReopened:Open
      paths:
        - contexts/support/objects/ticket.yaml
      uri: df://com.example.helpdesk/support/Ticket/machine:lifecycle/Resolved:TicketReopened:Open#01M8H7BT4K552ECWJYVCXK9FF7
    index: 1
    source:
      line: 34
      note: the limit of two is checked in reopen()
      path: src/ticket.ts
      symbol: reopen
```

Sources go into the generated output too, as `x-domainforge-sources`
([generation.md, Sources](../generation.md#sources)). By default only a
source's `ref` and `url` are written, because a published API document
should not carry your file layout. To keep the code locations in the JSON
Schema, widen `source_keys`, then generate. *Generating* writes OpenAPI and
one JSON Schema per object into `gen/`:

```sh
domainforge gen set jsonschema source_keys ref,path,line,symbol,url
domainforge gen all
sed -n '/"x-domainforge-sources"/,/]/p' gen/schemas/Ticket.json
```

```text
Updated setting jsonschema.source_keys.
Wrote 1 file:
  update  domainforge.yaml  +4 -0
info: rule R-001 is a CEL expression: the schemas carry it as x-domainforge-rules, which JSON Schema validators ignore; only aware tools enforce it
  at:  contexts/support/objects/ticket.yaml:77 (R-001)
  … and 1 more gen.rule_extension (--verbose lists them)
info: 4 sources are left out of openapi by default (published documents carry ref and url only)
  at:  domainforge.yaml
Generated: 8 new, 0 changed, 0 unchanged, 0 removed.
  + gen/openapi.yaml                 +753 -0
  + gen/schemas/Customer.json        +26 -0
  + gen/schemas/Ticket.json          +145 -0
  + gen/schemas/TicketAssigned.json  +16 -0
  + gen/schemas/TicketClosed.json    +9 -0
  + gen/schemas/TicketReopened.json  +9 -0
  + gen/schemas/TicketResolved.json  +9 -0
  + gen/.manifest                    +41 -0
  "x-domainforge-sources": [
    {
      "path": "src/ticket.ts",
      "line": 4,
      "symbol": "Ticket"
    }
  ]
```

## 6. Check that the code agrees with the model

The model is a claim about the code. Test it with real data, then from
the code's own tests.

**A real payload.** Here is a ticket exported from the service's
database, from before `validate()` was written:

```sh
mkdir -p ../fixtures
cat > ../fixtures/ticket-1042.json <<'EOF'
{
  "id": "0b5d3f0e-8f4b-4c1a-9a7e-3c2d1e0f9a88",
  "customerId": "5e7c2a10-1b9d-4f3e-8c6a-2d4b6f8e0a13",
  "subject": "Invoice shows the wrong VAT number",
  "priority": 5,
  "status": "resolved",
  "assignee": "",
  "reopenCount": 0
}
EOF
```

`object check` checks a state against an object: each field's presence,
type, enum and constraints, then the object's rules
([project-behaviour.md, Checking an
instance](../project-behaviour.md#checking-an-instance)). `--payload` takes
the JSON as text, or `@FILE` to read it from a file (`-` for stdin):

```sh
domainforge object check Support.Ticket --payload @../fixtures/ticket-1042.json
```

```text
fields:
  - kind: max
    message: 'priority: it is above its max 4'
    path: priority
object: Support.Ticket
ok: false
rules:
  - id: R-001
    message: A ticket being worked on has an assignee.
    requirements: []
    result: fail
    severity: error
```

It reports and exits 0 whatever it finds; add `--json` and read `ok` to
act on the verdict.

**Rule cases from real data.** A payload that showed a rule's edge is
worth keeping as a test case. `rule case add` stores it on the rule, and
from then on `validate` and `rule test` run it:

```sh
domainforge rule case add R-001 --name "ticket 1042, resolved by nobody" --expect fail --payload @../fixtures/ticket-1042.json
domainforge rule test R-001
```

```text
Updated rule R-001.
Wrote 1 file:
  update  contexts/support/objects/ticket.yaml  +10 -0
R-001: !(status in ['in_progress', 'resolved']) || assignee != ''
  1 assigned and in progress: pass (expected pass)
  2 in progress with nobody on it: fail (expected fail)
  3 open and unassigned: pass (expected pass)
  4 ticket 1042, resolved by nobody: fail (expected fail)
4 passed, 0 failed.
```

**The lifecycle.** `machine simulate` steps the machine through events,
from the initial state or the one `--from` names, with an object's fields
(`--object`) and each event's payload (`--event Name=PAYLOAD`)
([project-behaviour.md, Analysis and
simulation](../project-behaviour.md#analysis-and-simulation)). A ticket
reopened once may be reopened once more, and then no more, as `reopen()`
says:

```sh
domainforge machine simulate 'Support.Ticket#lifecycle' --from Resolved --object '{subject: Printer on fire, priority: 1, assignee: sam, reopenCount: 1}' --event TicketReopened --event 'TicketAssigned={agent: kim}' --event TicketResolved --event TicketReopened
```

```text
info: TicketReopened in Resolved: no guard passed
  at:  contexts/support/objects/ticket.yaml
Support.Ticket#lifecycle from Resolved:
  TicketReopened: Resolved -> Open
      guard of Resolved:TicketReopened:Open: reopenCount < 2: pass
      set reopenCount: 1 → 2
  TicketAssigned: Open -> InProgress
      set assignee: "sam" → "kim"
  TicketResolved: InProgress -> Resolved
  TicketReopened: blocked in Resolved (no guard passed)
      guard of Resolved:TicketReopened:Open: reopenCount < 2: fail
Ended in Resolved; not every event fired a transition.
```

The second reopen is `blocked`: the guard fails, as `reopen()` throws.
Each step also shows what the transition's effects changed. A simulation
reports and exits 0 whatever happens, so it is a tool for you, not a CI
gate.

**Inside the service's own tests.** The `eval` *target* generates an
evaluator: the model's field constraints, rules and machines as a
TypeScript module (and a Go package) that runs with no DomainForge and no
dependencies, giving DomainForge's own answers ([eval.md](../eval.md)). It
is off until you enable it. Enable it, keeping TypeScript only:

```sh
domainforge gen enable eval
domainforge gen set eval languages ts
domainforge gen all
```

```text
Updated target eval.
Wrote 1 file:
  update  domainforge.yaml  +2 -0
Updated setting eval.languages.
Wrote 1 file:
  update  domainforge.yaml  +2 -0
info: rule R-001 is a CEL expression: the schemas carry it as x-domainforge-rules, which JSON Schema validators ignore; only aware tools enforce it
  at:  contexts/support/objects/ticket.yaml:77 (R-001)
  … and 1 more gen.rule_extension (--verbose lists them)
info: 4 sources are left out of openapi by default (published documents carry ref and url only)
  at:  domainforge.yaml
Generated: 16 new, 1 changed, 7 unchanged, 0 removed.
  + gen/eval/bundle.json             +8 -0
  + gen/eval/ts/bundle.ts            +13 -0
  + gen/eval/ts/eval.test.ts         +92 -0
  + gen/eval/ts/index.ts             +165 -0
  + gen/eval/ts/runtime/brand.ts     +71 -0
  + gen/eval/ts/runtime/decimal.ts   +178 -0
  + gen/eval/ts/runtime/document.ts  +1096 -0
  + gen/eval/ts/runtime/expr.ts      +635 -0
  + gen/eval/ts/runtime/json.ts      +458 -0
  + gen/eval/ts/runtime/machine.ts   +765 -0
  + gen/eval/ts/runtime/object.ts    +428 -0
  + gen/eval/ts/runtime/parts.ts     +71 -0
  + gen/eval/ts/runtime/payload.ts   +423 -0
  + gen/eval/ts/runtime/standard.ts  +188 -0
  + gen/eval/ts/runtime/text.ts      +181 -0
  + gen/eval/ts/runtime/value.ts     +366 -0
  ~ gen/.manifest                    +80 -0
```

`gen/eval/ts/index.ts` exports `checkObject` (what `object check` does),
`step` and `simulate` (what `machine simulate` does), `testRule`, and
`schemas`: a [Standard Schema](https://standardschema.dev) validator for
each object, the interface Zod, Valibot and ArkType implement and tRPC,
TanStack Form and Hono's validators accept ([eval.md, Standard
Schema](../eval.md#standard-schema)). Objects are keyed by qualified
name, `Support.Ticket`. Write a test that puts the same tickets through
the code and the model and fails where they disagree:

```sh
cd ..
cat > src/agrees.test.ts <<'EOF'
import { test } from "node:test";
import assert from "node:assert/strict";
import { assign, reopen, validate, type Ticket } from "./ticket.ts";
import { checkObject, schemas, step } from "../domain/gen/eval/ts/index.ts";

const ticket: Ticket = {
  id: "7f0c9a52-3c1e-4d55-9a57-0d6f1c2b8e41",
  customerId: "5e7c2a10-1b9d-4f3e-8c6a-2d4b6f8e0a13",
  subject: "Printer on fire",
  priority: 1,
  status: "resolved",
  assignee: "sam",
  reopenCount: 0,
};

test("a valid ticket is valid to both", () => {
  assert.deepEqual(validate(ticket), []);
  assert.equal(checkObject("Support.Ticket", ticket).ok, true);
});

test("both refuse what the other refuses", () => {
  for (const bad of [{ ...ticket, priority: 9 }, { ...ticket, subject: "" }, { ...ticket, assignee: "" }]) {
    const r = schemas["Support.Ticket"]["~standard"].validate(bad);
    assert.equal(validate(bad).length > 0, r.issues !== undefined, JSON.stringify(bad));
  }
});

test("reopen allows what the lifecycle allows", () => {
  for (const reopenCount of [0, 1, 2]) {
    const t = { ...ticket, reopenCount };
    let allowed = true;
    try { reopen(t); } catch { allowed = false; }
    assert.equal(step("Support.Ticket", t, "TicketReopened").outcome === "fired", allowed, `reopenCount ${reopenCount}`);
  }
});

test("assign sets what the transition's effect sets", () => {
  const open: Ticket = { ...ticket, status: "open", assignee: "" };
  assert.deepEqual(step("Support.Ticket", open, "TicketAssigned", { agent: "kim" }).state, assign(open, "kim"));
});
EOF
node --test --test-reporter=spec src/agrees.test.ts
```

```text
✔ a valid ticket is valid to both (1.934136ms)
✔ both refuse what the other refuses (0.59581ms)
✔ reopen allows what the lifecycle allows (1.587515ms)
✔ assign sets what the transition's effect sets (0.363253ms)
ℹ tests 4
ℹ suites 0
ℹ pass 4
ℹ fail 0
ℹ cancelled 0
ℹ skipped 0
ℹ todo 0
ℹ duration_ms 98.580415
```

`step` reads the current state from the `status` field and returns the
new object, effects applied, in `state`. In Go the same evaluator is a
package with `CheckObject`, `TestRule` and `Simulate` (`gen set eval
languages ts,go`; [eval.md, The Go API](../eval.md#the-go-api)).

## 7. Keep the model and the code in sync in CI

The model and the code drift apart the day someone changes one and not
the other. Four commands turn that into a failing build; each exits 1
when its check does not pass ([contract.md, Checks](../contract.md#checks)):

- `validate --check`: the model has no errors, and every rule case passes.
- `rule test`: every rule's cases pass (on its own, so a failure is easy to read).
- `gen diff --check`: the committed `gen/` is what the model generates.
- `apply -f FILE --check`: the model already holds what a committed
  document says. It is one-way: what the document leaves out is not
  checked.

Run them from the repository root, the way a CI job does. The first three
pass:

```sh
domainforge --project domain validate --check
domainforge --project domain rule test
domainforge --project domain gen diff --check
```

```text
OK: 10 files checked, 0 warnings, 0 info.
R-001 (Support.Ticket): !(status in ['in_progress', 'resolved']) || assignee != ''
  1 assigned and in progress: pass (expected pass)
  2 in progress with nobody on it: fail (expected fail)
  3 open and unassigned: pass (expected pass)
  4 ticket 1042, resolved by nobody: fail (expected fail)
1 rule: 4 passed, 0 failed.
info: rule R-001 is a CEL expression: the schemas carry it as x-domainforge-rules, which JSON Schema validators ignore; only aware tools enforce it
  at:  contexts/support/objects/ticket.yaml:77 (R-001)
  … and 1 more gen.rule_extension (--verbose lists them)
info: 4 sources are left out of openapi by default (published documents carry ref and url only)
  at:  domainforge.yaml
Would generate: 0 new, 0 changed, 24 unchanged, 0 removed.
```

The fourth passes on `model.yaml`, with an info line for each event object
it does not list (`apply` keeps what a document leaves out, as in section
4), and fails on `lifecycle.yaml`:

```sh
domainforge --project domain apply -f domain/model.yaml --check
domainforge --project domain apply -f domain/lifecycle.yaml --check # exit 1
```

```text
info: object Support.TicketAssigned (df://com.example.helpdesk/support/TicketAssigned#01M8H8SR0FP4QSYAYQK192F0FR) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object rm Support.TicketAssigned)
  at:  contexts/support/objects/ticket-assigned.yaml:1 (TicketAssigned)
info: object Support.TicketClosed (df://com.example.helpdesk/support/TicketClosed#01M8H8SR0FSC5QW3NSTMH4PHEP) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object rm Support.TicketClosed)
  at:  contexts/support/objects/ticket-closed.yaml:1 (TicketClosed)
info: object Support.TicketReopened (df://com.example.helpdesk/support/TicketReopened#01M8H8SR0FFYW9A61A4CEWDG0D) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object rm Support.TicketReopened)
  at:  contexts/support/objects/ticket-reopened.yaml:1 (TicketReopened)
info: object Support.TicketResolved (df://com.example.helpdesk/support/TicketResolved#01M8H8SR0F53N3W91X5ATTYRPA) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object rm Support.TicketResolved)
  at:  contexts/support/objects/ticket-resolved.yaml:1 (TicketResolved)
Would create 0 elements and update 0.
No files to change.
error: the document would update rule R-001
error: contexts/support/objects/ticket.yaml would change (+0 -10)
  at:  contexts/support/objects/ticket.yaml
info: object Support.Customer (df://com.example.helpdesk/support/Customer#01M8H8SR06DWXXEFFCC399E4ZH) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object rm Support.Customer)
  at:  contexts/support/objects/customer.yaml:1 (Customer)
Would create 0 elements and update 1.
  ~ rule R-001
Would write 1 file:
  update  contexts/support/objects/ticket.yaml  +0 -10

--- a/contexts/support/objects/ticket.yaml
+++ b/contexts/support/objects/ticket.yaml
@@ -91,16 +91,6 @@
       - name: open and unassigned
         expect: pass
         payload: {assignee: "", status: open}
-      - name: ticket 1042, resolved by nobody
-        expect: fail
-        payload:
-          assignee: ""
-          customerId: 5e7c2a10-1b9d-4f3e-8c6a-2d4b6f8e0a13
-          id: 0b5d3f0e-8f4b-4c1a-9a7e-3c2d1e0f9a88
-          priority: 5
-          reopenCount: 0
-          status: resolved
-          subject: Invoice shows the wrong VAT number
 meta: # written by DomainForge; do not edit
…
```

`apply -f` reads its file relative to where you run the command, not the
project. The check found real drift: in section 6 you added a test case
with `rule case add`, and `lifecycle.yaml` still lists R-001's old cases.
A rule's `tests` are one value, so applying the document would remove the
new case. That is the trade-off of writing the model two ways. Pick one
source: here, now that the model is in place, make the committed document
an export of the whole model and drop the hand-written ones. From then on
a change goes into the files (through a command, an `apply` or an agent),
and the export is refreshed with it:

```sh
domainforge --project domain export > domain/model.yaml
rm domain/lifecycle.yaml
domainforge --project domain apply -f domain/model.yaml --check
```

```text
Would create 0 elements and update 0.
No files to change.
```

Now suppose a developer raises the subject limit to 200 in the code and
in `model.yaml`, and forgets to apply it:

```sh
sed -i.bak 's/max_length: 120/max_length: 200/' domain/model.yaml
domainforge --project domain apply -f domain/model.yaml --check # exit 1
```

```text
error: the document would update field Support.Ticket.subject
error: contexts/support/objects/ticket.yaml would change (+1 -1)
  at:  contexts/support/objects/ticket.yaml
Would create 0 elements and update 1.
  ~ field Support.Ticket.subject
Would write 1 file:
  update  contexts/support/objects/ticket.yaml  +1 -1

--- a/contexts/support/objects/ticket.yaml
+++ b/contexts/support/objects/ticket.yaml
@@ -15,7 +15,7 @@
     type: string
     required: true
     min_length: 1
-    max_length: 120
+    max_length: 200
   - name: priority
     type: integer
     required: true
```

Put the document back as it was before you go on:

```sh
mv domain/model.yaml.bak domain/model.yaml
```

The job itself, for GitHub Actions, is in [contract.md, Using DomainForge
in CI](../contract.md#using-domainforge-in-ci); in this repository each
step gains `--project domain`, and the node test from section 6 runs
beside them.

**Commit `gen/` or not.** Commit it when code imports it, as the
service's test imports `gen/eval/ts/index.ts`: then a fresh clone builds
without DomainForge, a review shows how a model change changes the API,
and `gen diff --check` keeps it honest. Leave it out (and out of git)
when nothing reads it but a later build step; then run `domainforge gen
all` in CI before that step instead of `gen diff --check`. `gen/` is
read-only: a file edited by hand is not replaced without `--yes`
([generation.md, Files edited by
hand](../generation.md#files-edited-by-hand)).

## 8. Work with a coding agent

A coding agent is good at the step DomainForge leaves to you: reading the
code and writing the apply document. DomainForge then checks the
agent's work as it checks yours.

`agent init` writes guidance for agents into `AGENTS.md`, between markers
so that it can update its own section and leave the rest of the file
alone; `--skill` also writes a Claude Code skill
([contract.md, Agents](../contract.md#agents)). Agents start at the
repository root, so that is where it writes, whichever project you name:
the root of the git work tree holding the project. With the project in
`domain/`, the guidance says so (`--project domain`), and so do the MCP
snippets it prints:

```sh
domainforge agent init --skill --project domain
```

```text
Wrote 2 files:
  create  .claude/skills/domainforge/SKILL.md  +134 -0
  create  AGENTS.md                            +131 -0

Connect an MCP client:
  Claude Code:
    claude mcp add domainforge -- domainforge mcp --project domain
  mcpServers JSON (Claude Desktop, Cursor, Windsurf, and others) (the client's MCP config, e.g. .cursor/mcp.json; give --project as an absolute path to a client that starts the server elsewhere, as Claude Desktop does):
    {
      "mcpServers": {
        "domainforge": {
          "command": "domainforge",
          "args": ["mcp", "--project", "domain"]
        }
      }
    }
  VS Code (.vscode/mcp.json):
    {
      "servers": {
        "domainforge": {
          "type": "stdio",
          "command": "domainforge",
          "args": ["mcp", "--project", "domain"]
        }
      }
    }
  Codex (~/.codex/config.toml; global, so --project is the project's absolute path):
    [mcp_servers.domainforge]
    command = "domainforge"
    args = ["mcp", "--project", "/home/you/helpdesk/domain"]
```

Codex reads one config for every directory, so its snippet names the
project by its real path (yours in place of `/home/you/helpdesk`).

The guidance points the agent at `agent describe`, which returns every
command with its flags, its input and output JSON Schemas and the exit
codes, generated from the same table as the commands. `--op` narrows it to
one:

```sh
domainforge agent describe --op model_apply
```

```text
domainforge apply [flags]
  Add and update model elements from one YAML or JSON document; never deletes
  MCP tool: model_apply

Flags:
  -f, --file         string  read the YAML or JSON document to apply: the shape export returns (contexts[].objects[].fields[], glossary, requirements), holding only what changes; elements match by meta: identity, else by name; e.g. {contexts: [{name: Ordering, objects: [{name: Order, fields: [{name: notes, type: text}]}]}]} from this file (- for stdin)
  --dry-run          bool    report the changes and problems without writing
  --check            bool    a gate: fail (exit 1, apply.would_change per element and file) if applying the document would change anything; always a dry run
  --check-unchanged  bool    the old name of check (deprecated)

Output: ApplyOut (--json for the schemas)
```

`domainforge mcp` serves the same operations to an agent over MCP, the
protocol agents use for tools ([contract.md, MCP](../contract.md#mcp)). The
tool list is kept small on purpose: an agent reads the model with
`model_get`, adds and changes anything with `model_apply` (the apply
document, as a string), and removes and renames with `model_rm` and
`model_rename`; `validate`, `rule_test`, `machine_simulate` and `generate`
check its work. The fine-grained edit commands, `object check` and
`source add` are CLI only. Register the server with your client from the
repository root, with the snippet `agent init` printed for it; each
carries `--project domain`, since a server started at the root would not
find the project below it:

```sh norun
claude mcp add domainforge -- domainforge mcp --project domain
```

Then a request like this one, in the agent, does sections 3 to 5 for a
part of the code you have not modelled yet:

> Read `src/`. For each type, status union and check that is not in the
> DomainForge model yet, write an apply document that adds it, with a
> rule test case for every check and a source pointing at the line. Dry
> run it with `model_apply`, fix every problem, then apply it and run
> `validate` and `rule_test`.

Review what it wrote as you would any change: the dry run's diffs are
small YAML files, one per object, and `validate` and the node test from
section 6 say whether the model and the code still agree. Then refresh
the committed export, as in section 7, so that CI checks the new model.

## What you learnt

- A DomainForge project can live in any subdirectory: pass `--project` or
  run from inside it; nothing searches upwards.
- You write down a codebase that exists as an apply document, the shape
  `export` prints; `--dry-run` shows the diffs first, and `apply` never
  deletes.
- The code's status union is a state machine with guards and effects, and
  its validation is field constraints plus CEL rules with test cases.
- Sources link each element to the code it describes, `source list`
  finds what cites a file, and `source_keys` decides what generated
  output carries.
- `object check`, `rule case add` and `machine simulate` test the model
  against real data, and the `eval` target puts the same checks into the
  code's own tests.
- `validate --check`, `rule test`, `gen diff --check` and `apply --check`
  gate the model in CI.
- `agent init`, `agent describe` and `domainforge mcp` set a coding agent
  up to write the model, with `model_apply` doing the writing.

## Next

- [Tutorial 2](02-behaviour.md) goes further into machines, rules and
  flows: traces of why a rule failed, and a flow with failure paths,
  simulated end to end.
- [Tutorial 3](03-generate.md) covers the rest of the generated output:
  OpenAPI, tracing a generated line back to the model, TLA+ model checking
  and the docs target.
- [project-format.md](../project-format.md) and
  [project-behaviour.md](../project-behaviour.md) are the reference for
  everything in the files.
