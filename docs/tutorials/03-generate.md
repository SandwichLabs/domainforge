# 3. Generating and using the output

In tutorials [1](01-first-model.md) and [2](02-behaviour.md) you built a
model of a library's lending, with a loan lifecycle, rules and a borrowing
flow. This tutorial generates everything DomainForge can from it: the
OpenAPI description and JSON Schemas, an evaluator your TypeScript or Go
code can call to check a loan exactly as DomainForge does, TLA+ modules
that model-check the lifecycle and the flow, and Markdown docs. You will
also see how to review a change to the output before writing it, trace a
generated line back to the model, change a generator's settings, and turn
all of it into checks for CI.

## Prerequisites

You need the `domainforge` binary on your `PATH`; see [the tutorials'
index](README.md). Section 7 also uses Node.js 22.18 or later (22.6 to
22.17 with `--experimental-strip-types`) and Go; you can read it without
them. Start in a new empty directory, not inside tutorial 2's `library`:
section 1 recreates tutorial 2's end state there, so you can run this
tutorial on its own.

Output blocks are pasted from a real run. Identities (the codes after `#`)
differ on every run; generated files never contain them, so yours match.

## 1. Start from tutorial 2's model

Recreate tutorial 2's end state from one document, as tutorial 2 did for
tutorial 1's. You would normally keep this file in your editor; here a
heredoc writes it.

```sh
mkdir library && cd library
domainforge init Library --namespace org.example.library
cat > library.yaml <<'EOF'
project: {name: Library, namespace: org.example.library, schemaorg_version: "30.1"}
glossary:
  - name: Book
    definition: 'A work the library holds, such as a novel or an atlas: the title, not a physical item.'
  - name: Copy
    definition: One physical item of a book that a member can borrow.
    synonyms: [Item]
  - name: Member
    definition: A person registered with the library who may borrow copies.
    forbidden: [User]
  - name: Loan
    definition: One copy lent to one member, from the day it is borrowed until it comes back.
    synonyms: [Borrowing]
requirements:
  - id: REQ-001
    title: Lend a copy
    status: accepted
    body: When a member borrows a copy, the system shall record a loan with a due date.
    acceptance: [A loan's due date is after the day it was borrowed.]
  - id: REQ-002
    title: Return a copy
    status: draft
    body: When a copy comes back, the system shall close its loan.
contexts:
  - name: Catalogue
    description: The books the library holds and their copies.
    objects:
      - name: Book
        kind: aggregate
        description: A title the library holds.
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: isbn, type: string, required: true, pattern: '^(97[89])?[0-9]{9}[0-9X]$'}
          - {name: title, type: string, required: true}
          - {name: authors, type: list string}
          - {name: copies, type: list Copy}
      - name: Copy
        kind: entity
        aggregate: Book
        description: One physical item of a book.
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: barcode, type: string, required: true}
          - {name: shelf, type: ShelfMark}
      - name: ShelfMark
        kind: value_object
        description: Where a copy lives on the shelves.
        fields:
          - {name: section, type: string, required: true}
          - {name: position, type: integer, required: true, min: 1}
  - name: Lending
    description: Members borrowing and returning copies.
    relations:
      - to: Catalogue
        kind: customer_supplier
        role: downstream
        note: Lending reads which copies exist from Catalogue.
    objects:
      - name: CopyHandedOut
        kind: event
        fields:
          - {name: loan, type: ref Loan, required: true}
          - {name: handedOutOn, type: date, required: true}
      - name: DueDatePassed
        kind: event
        description: The night run found the loan past its due date.
        fields:
          - {name: loan, type: ref Loan, required: true}
          - {name: today, type: date, required: true}
      - name: CopyReturned
        kind: event
        description: A borrowed copy came back to the desk.
        fields:
          - {name: loan, type: ref Loan, required: true}
          - {name: returnedOn, type: date, required: true}
      - name: Loan
        kind: aggregate
        description: One copy lent to one member.
        requirements: [REQ-001]
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: copy, type: ref Catalogue.Copy, required: true}
          - {name: member, type: ref Member, required: true}
          - {name: borrowedOn, type: date, required: true}
          - {name: dueOn, type: date, required: true}
          - {name: returnedOn, type: date}
          - {name: status, type: string}
        machines:
          - name: lifecycle
            field: status
            description: A loan from request to return.
            states:
              - {name: Requested, initial: true, description: Asked for at the desk; the copy is not yet handed out.}
              - {name: Active}
              - {name: Overdue}
              - {name: Returned, terminal: true}
            transitions:
              - {from: Requested, to: Active, event: CopyHandedOut, command: handOut, guard: event.handedOutOn == borrowedOn, actions: [Stamp the due date in the book]}
              - {from: Active, to: Overdue, event: DueDatePassed, command: markOverdue, guard: event.today > dueOn}
              - {from: Active, to: Returned, event: CopyReturned, command: return, guard: event.returnedOn >= borrowedOn, effects: {returnedOn: event.returnedOn}}
              - {from: Overdue, to: Returned, event: CopyReturned, command: return, effects: {returnedOn: event.returnedOn}, actions: [Charge the late fee]}
        rules:
          - id: R-001
            expression: dueOn > borrowedOn
            message: A loan is due after the day it was borrowed.
            requirements: [REQ-001]
            tests:
              - {name: three weeks, expect: pass, payload: {borrowedOn: "2026-03-02", dueOn: "2026-03-23"}}
              - {name: due the same day, expect: fail, payload: {borrowedOn: "2026-03-02", dueOn: "2026-03-02"}}
          - id: R-002
            expression: '!has(self.returnedOn) || returnedOn >= borrowedOn'
            message: A copy cannot come back before it was borrowed.
            tests:
              - {name: not back yet, expect: pass, payload: {borrowedOn: "2026-03-02", dueOn: "2026-03-23"}}
              - {name: back before borrowed, expect: fail, payload: {borrowedOn: "2026-03-02", dueOn: "2026-03-23", returnedOn: "2026-03-01"}}
      - name: Member
        kind: aggregate
        description: A person registered to borrow.
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: name, type: string, required: true, min_length: 1, max_length: 200}
          - {name: email, type: email, required: true, description: Where the library sends reminders.}
    flows:
      - name: BorrowCopy
        description: A member borrows a copy at the desk and later brings it back.
        requirements: [REQ-001, REQ-002]
        steps:
          - command: HandOut
            actor: Librarian
            aggregate: Loan
            event: CopyHandedOut
            policy: When the copy is handed out, the loan runs until its due date.
            failures:
              - {when: The copy is handed out on another day than the loan says, compensation: Correct the loan's borrow date and hand the copy out again}
          - command: ReturnCopy
            actor: Member
            aggregate: Loan
            event: CopyReturned
            policy: When the copy comes back, close the loan.
            failures:
              - {when: The return is dated before the loan began, compensation: Check the date stamp and record the return again}
EOF
domainforge apply -f library.yaml > /dev/null
```

`> /dev/null` drops `apply`'s list of every element it created; any
problem still shows, on stderr. Check the result:

```sh
domainforge validate
```

```text
OK: 14 files checked, 0 warnings, 0 info.
```

## 2. Targets and a first run

Each kind of output is a *target*. `gen targets` lists them, whether each
is enabled and whether its files are up to date:

```sh
domainforge gen targets
```

```text
TARGET      ENABLED  OUTPUT            FILES  STATE
openapi     true     gen/openapi.yaml  1      never
jsonschema  true     gen/schemas       8      never
tla         false    gen/tla           0      never
docs        false    gen/docs          0      never
eval        false    gen/eval          0      never
```

`openapi` and `jsonschema` are on by default; `tla`, `docs` and `eval` are
off until you enable them, so a project's output never changes until it
asks. `gen all` runs every enabled target:

```sh
domainforge gen all
```

```text
info: rule R-001 is a CEL expression: the schemas carry it as x-domainforge-rules, which JSON Schema validators ignore; only aware tools enforce it
  at:  contexts/lending/objects/loan.yaml:66 (R-001)
info: rule R-002 is a CEL expression: the schemas carry it as x-domainforge-rules, which JSON Schema validators ignore; only aware tools enforce it
  at:  contexts/lending/objects/loan.yaml:77 (R-002)
info: the guard of Requested:CopyHandedOut:Active is a CEL expression: it is carried in x-domainforge-lifecycle, which only aware tools enforce
  at:  contexts/lending/objects/loan.yaml:38 (Lending.Loan#lifecycle/Requested:CopyHandedOut:Active)
info: the guard of Active:DueDatePassed:Overdue is a CEL expression: it is carried in x-domainforge-lifecycle, which only aware tools enforce
  at:  contexts/lending/objects/loan.yaml:45 (Lending.Loan#lifecycle/Active:DueDatePassed:Overdue)
info: the guard of Active:CopyReturned:Returned is a CEL expression: it is carried in x-domainforge-lifecycle, which only aware tools enforce
  at:  contexts/lending/objects/loan.yaml:50 (Lending.Loan#lifecycle/Active:CopyReturned:Returned)
Generated: 10 new, 0 changed, 0 unchanged, 0 removed.
  + gen/openapi.yaml                +995 -0
  + gen/schemas/Book.json           +39 -0
  + gen/schemas/Copy.json           +24 -0
  + gen/schemas/CopyHandedOut.json  +23 -0
  + gen/schemas/CopyReturned.json   +24 -0
  + gen/schemas/DueDatePassed.json  +24 -0
  + gen/schemas/Loan.json           +129 -0
  + gen/schemas/Member.json         +30 -0
  + gen/schemas/ShelfMark.json      +22 -0
  + gen/.manifest                   +51 -0
```

The `info` lines are worth reading once. JSON Schema has keywords for a
field's constraints (the ISBN's `pattern`, the shelf position's
`minimum`), so those are enforced by any validator. It has none for a CEL
rule or a guard, so those are carried as `x-domainforge-*` extensions,
which only DomainForge-aware tools (such as the evaluator in section 7)
enforce. [generation.md](../generation.md) has the whole
[JSON Schema mapping](../generation.md#the-json-schema-mapping).

## 3. What the OpenAPI says

Since tutorial 1 the loan gained a lifecycle. Each transition's
`--command` became an operation, a `POST` on the loan:

```sh
grep '^  /' gen/openapi.yaml
```

```text
  /books:
  /books/{id}:
  /loans:
  /loans/{id}:
  /loans/{id}/hand-out:
  /loans/{id}/mark-overdue:
  /loans/{id}/return:
  /members:
  /members/{id}:
```

```sh
sed -n '\|^  /loans/{id}/return:|,\|^      tags:|p' gen/openapi.yaml
```

```text
  /loans/{id}/return:
    parameters:
      - name: id
        in: path
        required: true
        description: The loan's identity.
        schema:
          type: string
          format: uuid
    post:
      operationId: returnLoan
      summary: Return a loan (CopyReturned)
      description: "Records the event CopyReturned on a loan, which fires its lifecycle: Active → Returned when event.returnedOn >= borrowedOn; Overdue → Returned. From any other state, or when no guard holds, it is a 409. The path's id names the loan."
      tags:
```

The description says what the lifecycle does. Further down, the
request body is the event without its `loan` field, which the path gives,
and `x-domainforge-transitions` carries the transitions themselves, guards
and effects included. The status field is left out of the create and update
bodies: a loan changes state only through these operations. The full
mapping is in [generation.md, The OpenAPI
mapping](../generation.md#the-openapi-mapping).

## 4. Review a change before writing it

Generated files are committed, so a change to the model shows up as a
change to `gen/` in review. Give members a library card number:

```sh
domainforge object field add Lending.Member cardNumber string --required --pattern '^[0-9]{8}$' --description "The number on the member's library card."
domainforge gen diff --check --quiet   # exit 1
```

```text
Created field Lending.Member.cardNumber.
Wrote 1 file:
  update  contexts/lending/objects/member.yaml  +6 -0
error: gen/openapi.yaml is out of date: generating would replace it (+14 -0)
  at:  gen/openapi.yaml
  fix: domainforge gen all
error: gen/schemas/Member.json is out of date: generating would replace it (+7 -1)
  at:  gen/schemas/Member.json
  fix: domainforge gen all
error: gen/.manifest is out of date: generating would replace it (+2 -2)
  at:  gen/.manifest
  fix: domainforge gen all
info: rule R-001 is a CEL expression: the schemas carry it as x-domainforge-rules, which JSON Schema validators ignore; only aware tools enforce it
  at:  contexts/lending/objects/loan.yaml:66 (R-001)
info: rule R-002 is a CEL expression: the schemas carry it as x-domainforge-rules, which JSON Schema validators ignore; only aware tools enforce it
  at:  contexts/lending/objects/loan.yaml:77 (R-002)
info: the guard of Requested:CopyHandedOut:Active is a CEL expression: it is carried in x-domainforge-lifecycle, which only aware tools enforce
  at:  contexts/lending/objects/loan.yaml:38 (Lending.Loan#lifecycle/Requested:CopyHandedOut:Active)
info: the guard of Active:DueDatePassed:Overdue is a CEL expression: it is carried in x-domainforge-lifecycle, which only aware tools enforce
  at:  contexts/lending/objects/loan.yaml:45 (Lending.Loan#lifecycle/Active:DueDatePassed:Overdue)
info: the guard of Active:CopyReturned:Returned is a CEL expression: it is carried in x-domainforge-lifecycle, which only aware tools enforce
  at:  contexts/lending/objects/loan.yaml:50 (Lending.Loan#lifecycle/Active:CopyReturned:Returned)
```

`gen diff --check` is the CI gate: it fails (exit 1) when the committed
output is not what the model generates. A failed check prints its errors
and then the report it checked, here every file's diff; `--quiet` leaves
the report out (the errors and info still show, as the check failed).
`gen diff` without `--check` is a dry run that prints each file's diff;
`--target` keeps it to one target. This run succeeds, so `--quiet` hides
the five info lines you have just read:

```sh
domainforge gen diff --target jsonschema --quiet
```

```text
Would generate: 0 new, 2 changed, 7 unchanged, 0 removed.
  = gen/schemas/Book.json           +0 -0
  = gen/schemas/Copy.json           +0 -0
  = gen/schemas/CopyHandedOut.json  +0 -0
  = gen/schemas/CopyReturned.json   +0 -0
  = gen/schemas/DueDatePassed.json  +0 -0
  = gen/schemas/Loan.json           +0 -0
  ~ gen/schemas/Member.json         +7 -1
  = gen/schemas/ShelfMark.json      +0 -0
  ~ gen/.manifest                   +1 -1

--- a/gen/schemas/Member.json
+++ b/gen/schemas/Member.json
@@ -19,12 +19,18 @@
       "description": "Where the library sends reminders.",
       "type": "string",
       "format": "email"
+    },
+    "cardNumber": {
+      "description": "The number on the member's library card.",
+      "type": "string",
+      "pattern": "^[0-9]{8}$"
     }
   },
   "required": [
     "id",
     "name",
-    "email"
+    "email",
+    "cardNumber"
   ],
   "additionalProperties": false
 }

--- a/gen/.manifest
+++ b/gen/.manifest
@@ -40,7 +40,7 @@
     {
       "path": "gen/schemas/Member.json",
       "target": "jsonschema",
-      "sha256": "479612c71bdcd40f254e67a42b0858862f0dc01b63c02be70b3787492d0ff244"
+      "sha256": "fd20967a382c88e60b4fa23d984b9138dc4f7aa78d01a9476864a4c2a2757a18"
     },
     {
       "path": "gen/schemas/ShelfMark.json",
```

The `.manifest` records every generated file with its hash, so DomainForge
notices a generated file edited by hand and will not overwrite it without
`--yes` ([generation.md, Files edited by
hand](../generation.md#files-edited-by-hand)). Write the change:

```sh
domainforge gen all --quiet
```

```text
Generated: 0 new, 3 changed, 7 unchanged, 0 removed.
  ~ gen/openapi.yaml                +14 -0
  = gen/schemas/Book.json           +0 -0
  = gen/schemas/Copy.json           +0 -0
  = gen/schemas/CopyHandedOut.json  +0 -0
  = gen/schemas/CopyReturned.json   +0 -0
  = gen/schemas/DueDatePassed.json  +0 -0
  = gen/schemas/Loan.json           +0 -0
  ~ gen/schemas/Member.json         +7 -1
  = gen/schemas/ShelfMark.json      +0 -0
  ~ gen/.manifest                   +2 -2
```

## 5. Settings

Each target has settings. `gen settings` lists every one with its default
(a long list); `gen set` changes one, in `domainforge.yaml`. Page the
collections with offsets instead of cursors, and version the API:

```sh
domainforge gen set openapi pagination offset
domainforge gen set openapi api_version 1.0.0
sed -n '/^gen:/,$p' domainforge.yaml
domainforge gen all --quiet
```

```text
Updated setting openapi.pagination.
Wrote 1 file:
  update  domainforge.yaml  +4 -0
Updated setting openapi.api_version.
Wrote 1 file:
  update  domainforge.yaml  +1 -0
gen:
  openapi:
    settings:
      pagination: offset
      api_version: 1.0.0
Generated: 0 new, 2 changed, 8 unchanged, 0 removed.
  ~ gen/openapi.yaml                +49 -17
  = gen/schemas/Book.json           +0 -0
  = gen/schemas/Copy.json           +0 -0
  = gen/schemas/CopyHandedOut.json  +0 -0
  = gen/schemas/CopyReturned.json   +0 -0
  = gen/schemas/DueDatePassed.json  +0 -0
  = gen/schemas/Loan.json           +0 -0
  = gen/schemas/Member.json         +0 -0
  = gen/schemas/ShelfMark.json      +0 -0
  ~ gen/.manifest                   +1 -1
```

`gen unset` returns a setting to its default. Every target's settings are
in [generation.md, Output and
settings](../generation.md#output-and-settings).

## 6. From a generated line to the model, and back

`gen trace` names the model element a generated line comes from, and where
it is written. Line 650 of the OpenAPI is one of the values of the loan's
status:

```sh
sed -n 650p gen/openapi.yaml
domainforge gen trace gen/openapi.yaml:650
```

```text
            - Active
gen/openapi.yaml:650  - Active
  field Lending.Loan.status  contexts/lending/objects/loan.yaml:23
    object Lending.Loan  contexts/lending/objects/loan.yaml:1
      context Lending  contexts/lending/context.yaml:1
        project Library  domainforge.yaml:2
```

`gen locate` goes the other way: every generated line an element is the
source of. Rule R-001 is carried in two places:

```sh
domainforge gen locate R-001
```

```text
element:
  kind: rule
  label: rule R-001
  paths:
    - contexts/lending/objects/loan.yaml
  uri: df://org.example.library/lending/Loan/rule:R-001#01M8H7ZSS9CAWD9XPT0QSPZ3FR
locations:
  - direct: true
    file: gen/openapi.yaml
    from: 661
    kind: rule
    label: rule R-001
    pointer: /components/schemas/Loan/x-domainforge-rules/0/id
    target: openapi
    text: '        - id: R-001'
    to: 666
  - direct: true
    file: gen/schemas/Loan.json
    from: 55
    kind: rule
    label: rule R-001
    pointer: /x-domainforge-rules/0
    target: jsonschema
    text: '    {'
    to: 63
```

See [generation.md, Trace](../generation.md#trace).

## 7. The evaluator

The `eval` target writes an *evaluator*: the model's field constraints,
rules, lifecycle and flow as one JSON document, with a TypeScript and a Go
runtime that read it. Your service checks a loan, steps its lifecycle or
runs the flow and gets the same answer `object check`, `machine simulate`
and `flow simulate` give, with no CEL library and no DomainForge at run
time. `json_schema` also writes every object's JSON Schema as one
document for the TypeScript side.

```sh
domainforge gen enable eval
domainforge gen set eval json_schema true
domainforge gen all --quiet | sed -n 1p
ls gen/eval gen/eval/ts
```

```text
Updated target eval.
Wrote 1 file:
  update  domainforge.yaml  +2 -0
Updated setting eval.json_schema.
Wrote 1 file:
  update  domainforge.yaml  +2 -0
Generated: 38 new, 1 changed, 9 unchanged, 0 removed.
gen/eval:
bundle.json
go
ts

gen/eval/ts:
bundle.ts
eval.test.ts
index.ts
runtime
schemas.json
```

`gen/eval/ts` is plain TypeScript with no dependencies and no
`package.json`; Node.js 22.18 and later runs it as it is (22.6 to 22.17
need `--experimental-strip-types`), and any bundler or `tsc` reads it.
Write a small script in the project directory:

```sh
cat > check-loan.ts <<'EOF'
import { checkObject, testRule, schemas, runFlow } from "./gen/eval/ts/index.ts";

// A loan due on the day it was borrowed breaks R-001.
const loan = { id: "5f0c3a52-8a8e-4f7a-9d4e-2b1f6c0e9a11", copy: "c1", member: "m1",
  borrowedOn: "2026-03-02", dueOn: "2026-03-02", status: "Active" };

const check = checkObject("Lending.Loan", loan);
console.log("ok:", check.ok);
for (const r of check.rules) console.log(r.id, r.result);

console.log("R-001 on three weeks:", testRule("R-001", { borrowedOn: "2026-03-02", dueOn: "2026-03-23" }).result);

// The same check as a Standard Schema validator (Zod, tRPC, TanStack Form, Hono ...).
const result = schemas["Lending.Loan"]["~standard"].validate(loan);
console.log("issues" in result ? result.issues : "valid");

const run = runFlow({ flow: "Lending.BorrowCopy",
  objects: { "Lending.Loan": { borrowedOn: "2026-03-02", dueOn: "2026-03-23" } },
  payloads: { HandOut: { handedOutOn: "2026-03-02" }, ReturnCopy: { returnedOn: "2026-03-01" } } });
console.log("flow:", run.status, "at", run.at_step);
EOF
```

```sh
node check-loan.ts
```

```text
ok: false
R-001 fail
R-002 unchecked
R-001 on three weeks: pass
[ { message: 'A loan is due after the day it was borrowed.' } ]
flow: failed at ReturnCopy
```

`R-002 unchecked` is the evaluator agreeing with tutorial 2's simulation:
the loan leaves out `returnedOn`, which R-002 reads, so R-002 is not
evaluated even though it asks `has()` first. That is current behaviour
and a known issue ([#110](https://github.com/SandwichLabs/domainforge/issues/110)), as tutorial 2 says. `schemas` holds a
[Standard Schema](https://standardschema.dev) validator per object, so any
library that takes one can use the model's checks unchanged. The Go
package has the same API (`CheckObject`, `TestRule`, `Simulate`,
`RunFlow`) and only the standard library:

```sh
mkdir -p cmd/checkloan
cat > cmd/checkloan/main.go <<'EOF'
package main

import (
	"fmt"
	"log"

	domaineval "example.org/library/gen/eval/go"
)

func main() {
	ev, err := domaineval.New()
	if err != nil {
		log.Fatal(err)
	}
	check, err := ev.CheckObject(domaineval.ObjectLendingLoan, map[string]any{
		"id": "5f0c3a52-8a8e-4f7a-9d4e-2b1f6c0e9a11", "copy": "c1", "member": "m1",
		"borrowedOn": "2026-03-02", "dueOn": "2026-03-02", "status": "Active",
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("ok:", check.OK)
	for _, r := range check.Rules {
		fmt.Println(r.ID, r.Result)
	}
}
EOF
```

```sh
go mod init example.org/library
go run ./cmd/checkloan
```

```text
go: creating new go.mod: module example.org/library
go: to add module requirements and sums:
	go mod tidy
ok: false
R-001 fail
R-002 unchecked
```

The target also writes tests of every rule case, machine example and flow
example for both runtimes (`node --test gen/eval/ts/eval.test.ts`,
`go test ./gen/eval/go`), so you can check that the generated code agrees
with the model in your own CI. The APIs are in [eval.md, The TypeScript
API](../eval.md#the-typescript-api) and [The Go API](../eval.md#the-go-api),
and the Standard Schema export in [Standard
Schema](../eval.md#standard-schema).

## 8. Model-check the behaviour with TLA+

A simulation runs one path. The `tla` target writes
[TLA+](https://lamport.azurewebsites.net/tla/tla.html) modules that
describe every path, and `gen check` explores all of them within small
bounds with DomainForge's built-in model checker (no Java needed). Dates
are not modelled unless you say how; `time_ticks day` models them as
whole days:

```sh
domainforge gen enable tla
domainforge gen set tla time_ticks day
domainforge gen tla
```

```text
Updated target tla.
Wrote 1 file:
  update  domainforge.yaml  +2 -0
Updated setting tla.time_ticks.
Wrote 1 file:
  update  domainforge.yaml  +2 -0
warning: rule R-002 reads a field that is not required (or asks has() of one): a value may leave it out, and reading it then is an error, so the tla target checks that part as an unknown boolean
  at:  contexts/lending/objects/loan.yaml:77 (R-002)
Generated: 9 new, 1 changed, 0 unchanged, 0 removed.
  + gen/tla/Lending_BorrowCopy.cfg              +16 -0
  + gen/tla/Lending_BorrowCopy.tla              +106 -0
  + gen/tla/Lending_BorrowCopy.witness.cfg      +18 -0
  + gen/tla/Lending_Loan_lifecycle.cfg          +18 -0
  + gen/tla/Lending_Loan_lifecycle.tla          +104 -0
  + gen/tla/Lending_Loan_lifecycle.witness.cfg  +18 -0
  + gen/tla/Lending_Loan_rules.cfg              +18 -0
  + gen/tla/Lending_Loan_rules.tla              +78 -0
  + gen/tla/Lending_Loan_rules.witness.cfg      +19 -0
  ~ gen/.manifest                               +45 -0
```

`gen tla` runs this one target; `gen all` now runs it too. The warning
says that the tla target cannot translate R-002 exactly,
because it reads an optional field; it checks that part as an unknown
value instead. Now run the checks:

```sh
domainforge gen check
```

```text
Passed: 18 checks in 3 modules: 7 hold, 11 witnesses reached, 0 violated, 0 unreached, 0 not finished.
MODULE                  CHECK                      EXPECT    VERDICT   STATES  DEPTH  TRUST
Lending_BorrowCopy      TypeOK                     holds     holds     159     -      trustworthy
Lending_BorrowCopy      NeverStuck                 holds     holds     159     -      trustworthy
Lending_BorrowCopy      StepDelivers_HandOut       violated  violated  37      2      trustworthy
Lending_BorrowCopy      StepDelivers_ReturnCopy    violated  violated  109     3      trustworthy
Lending_BorrowCopy      Reachable_done             violated  violated  109     3      trustworthy
Lending_BorrowCopy      Reachable_failed           violated  violated  38      2      trustworthy
Lending_Loan_lifecycle  TypeOK                     holds     holds     813     -      trustworthy
Lending_Loan_lifecycle  NoDeadEnd                  holds     holds     813     -      trustworthy
Lending_Loan_lifecycle  NoTrap                     holds     holds     813     -      trustworthy
Lending_Loan_lifecycle  AlwaysTerminates           holds     holds     813     -      trustworthy
Lending_Loan_lifecycle  Reachable_Requested        violated  violated  1       1      trustworthy
Lending_Loan_lifecycle  Reachable_Active           violated  violated  217     2      trustworthy
Lending_Loan_lifecycle  Reachable_Overdue          violated  violated  433     3      trustworthy
Lending_Loan_lifecycle  Reachable_Returned         violated  violated  434     3      trustworthy
Lending_Loan_rules      TypeOK                     holds     holds     5       -      optimistic
Lending_Loan_rules      Satisfiable_R001           violated  violated  2       1      optimistic
Lending_Loan_rules      Satisfiable_R002           violated  violated  5       1      optimistic
Lending_Loan_rules      Satisfiable_All (derived)  violated  violated  7       2      optimistic
```

Each row is one check. Those expected to hold are properties: `NoDeadEnd`
(the lifecycle never stops in a non-terminal state), `AlwaysTerminates`
(every loan reaches `Returned`, as long as events keep arriving), and `NeverStuck` (no run of the flow gets
stuck). The others are *witnesses*, expected to be violated: a
`Reachable_Overdue` that is violated means the checker found a path to
`Overdue`, so the state is really reachable. `TRUST` says whether a
result can be believed: `trustworthy` when the module translates
everything exactly, `optimistic` when it has unknowns, like R-002's in
the rules module.

To see a finding, take away the failure path you added at the end of
tutorial 2:

```sh
domainforge flow failure rm Lending.BorrowCopy/ReturnCopy 1 --yes
domainforge gen check --module Lending_BorrowCopy   # exit 1
```

```text
Updated step Lending.BorrowCopy/ReturnCopy.
Wrote 1 file:
  update  contexts/lending/flows/borrow-copy.yaml  +0 -3
error: NeverStuck of Lending_BorrowCopy is violated at depth 3: Init -> Step_HandOut -> Step_ReturnCopy
  at:  gen/tla/Lending_BorrowCopy.cfg
  fix: domainforge gen check --module Lending_BorrowCopy --report
warning: gen/tla is not what the model generates now: what it generates was checked
  at:  gen/tla
  fix: domainforge gen tla
Failed: 6 checks in 1 module: 1 holds, 4 witnesses reached, 1 violated, 0 unreached, 0 not finished.
(gen/tla on disk is not what the model generates now: what it generates was checked.)
MODULE              CHECK                    EXPECT    VERDICT      STATES  DEPTH  TRUST
Lending_BorrowCopy  TypeOK                   holds     holds        159     -      trustworthy
Lending_BorrowCopy  NeverStuck               holds     violated  !  115     3      trustworthy
Lending_BorrowCopy  StepDelivers_HandOut     violated  violated     37      2      trustworthy
Lending_BorrowCopy  StepDelivers_ReturnCopy  violated  violated     109     3      trustworthy
Lending_BorrowCopy  Reachable_done           violated  violated     109     3      trustworthy
Lending_BorrowCopy  Reachable_failed         violated  violated     38      2      trustworthy

NeverStuck of Lending_BorrowCopy (flow Lending.BorrowCopy) is violated, trustworthy:
  1. Init
       pc = "HandOut"
       Loan_lifecycle = "Requested"
       Loan = [borrowedOn |-> -1, returnedOn |-> -2]
  2. Step_HandOut (line 66)
       pc = "ReturnCopy"
       Loan_lifecycle = "Active"
  3. Step_ReturnCopy (line 81)
       pc = "stuck"
```

`gen check` found the stuck run without being given a payload. The trace
is the path: a loan borrowed on day `-1` (dates are whole days counted
from 2000-01-01 here) is handed out, and then the `ReturnCopy` step
blocks. The checker tried every return date within its bounds, and one
before the borrow date takes no transition. It exits 1, so it can gate
CI. Put the failure path back:

```sh
domainforge flow failure add Lending.BorrowCopy/ReturnCopy --when "The return is dated before the loan began" --compensation "Check the date stamp and record the return again"
domainforge gen check --quiet | sed -n 1p
```

```text
Updated step Lending.BorrowCopy/ReturnCopy.
Wrote 1 file:
  update  contexts/lending/flows/borrow-copy.yaml  +3 -0
Passed: 18 checks in 3 modules: 7 hold, 11 witnesses reached, 0 violated, 0 unreached, 0 not finished.
```

What each module contains and the rules of the translation are in
[tla.md](../tla.md); how the checks run, the bounds and the trust rule in
[tla-checking.md](../tla-checking.md).

## 9. Docs

The `docs` target writes Markdown: an index, a page per context with each
object's fields, constraints, lifecycle diagram (Mermaid) and rules, and
pages for the glossary and the requirements, all linked.

```sh
domainforge gen enable docs
domainforge gen all --quiet | sed -n 1p
ls gen/docs
sed -n '/^## Contexts/,$p' gen/docs/README.md
```

```text
Updated target docs.
Wrote 1 file:
  update  domainforge.yaml  +2 -0
Generated: 5 new, 1 changed, 56 unchanged, 0 removed.
catalogue.md
glossary.md
lending.md
README.md
requirements.md
## Contexts

| Context | Objects | Machines | Rules | Flows | Description |
|---|---|---|---|---|---|
| [Catalogue](<catalogue.md>) | 3 | 0 | 0 | 0 | The books the library holds and their copies. |
| [Lending](<lending.md>) | 5 | 1 | 2 | 1 | Members borrowing and returning copies. |

## Also

- [Glossary](<glossary.md>): 4 terms
- [Requirements](<requirements.md>): 2 requirements

```

See [generation.md, The docs target](../generation.md#the-docs-target).

## 10. Checks for CI

Everything in these tutorials that can fail is a command with an exit
code, and a CI job needs only those. For this project (the reports go to
`/dev/null` and `--quiet` drops the info lines, to keep the page short;
in CI you would keep both, and an error would still show):

```sh
domainforge validate --check --offline > /dev/null
domainforge rule test --offline --quiet > /dev/null
domainforge gen diff --check --offline --quiet > /dev/null
domainforge gen check --offline --quiet > /dev/null
domainforge flow simulate BorrowCopy --object 'Loan={"borrowedOn": "2026-03-02", "dueOn": "2026-03-23"}' --payload 'HandOut={"handedOutOn": "2026-03-02"}' --payload 'ReturnCopy={"returnedOn": "2026-03-20"}' --expect done --offline --quiet > /dev/null
echo "every check passed"
```

```text
every check passed
```

- `validate --check` fails on any error in the model, as plain `validate`
  does. It also fails on a stale import pin: a project this one imports
  that has changed since it was pinned, which plain `validate` only warns
  about ([project-federation.md](../project-federation.md); this project
  imports nothing);
- `rule test` fails when a rule's case does not give its expected result;
- `gen diff --check` fails when the committed `gen/` is not what the model
  generates, which catches both a model changed without regenerating and
  a generated file edited by hand;
- `gen check` fails when a property is violated;
- `flow simulate --expect` fails when a scenario ends another way: one
  line per path you care about.

`--offline` keeps every step off the network: DomainForge then never
downloads anything, such as the schema.org database. None of these
commands needs the network, and in CI `--offline` makes sure none tries.
A complete GitHub Actions job is in [contract.md, Using DomainForge in
CI](../contract.md#using-domainforge-in-ci), and how each check reports in
[Checks](../contract.md#checks).

## What you learnt

- A target is one kind of output; `openapi` and `jsonschema` are on by
  default, `eval`, `tla` and `docs` off until `gen enable`.
- `gen all` writes every enabled target; `gen diff` shows the change
  first, and `gen diff --check` is the CI gate for a stale `gen/`.
- Field constraints become JSON Schema keywords; rules and guards are
  carried as extensions that the evaluator enforces.
- Lifecycle commands become `POST` operations on the aggregate.
- `gen trace` and `gen locate` link generated lines and model elements.
- `gen set` changes a target's settings in `domainforge.yaml`.
- The evaluator gives TypeScript and Go the model's own checks, with a
  Standard Schema validator per object.
- `gen check` model-checks lifecycles, flows and rules within bounds, and
  `TRUST` says how far to believe it.
- `validate --check`, `rule test`, `gen diff --check`, `gen check` and
  `flow simulate --expect` together make the model a CI gate.

## Next

You have used the whole path from an empty directory to checked, generated
output. [Tutorial 4, Adding DomainForge to an existing
codebase](04-existing-codebase.md), does the same for a system whose code
already exists. [project-format.md](../project-format.md) and
[project-behaviour.md](../project-behaviour.md) are the reference for
everything a project can say.
