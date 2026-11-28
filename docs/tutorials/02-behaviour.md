# 2. Behaviour

In [tutorial 1](01-first-model.md) you modelled the library's structure:
what a book, a copy, a member and a loan are. This tutorial models how a
loan behaves. You will give it a lifecycle (a state machine with guarded
transitions), write business rules in CEL with test cases, add field
constraints, and describe borrowing as a flow with failure paths. Along
the way you will analyse the machine, step it through events, find out
why a rule failed, and run the flow end to end, all before any code
exists.

## Prerequisites

You need the `domainforge` binary on your `PATH`; see [the tutorials'
index](README.md). Start in a new empty directory, not inside tutorial
1's `library`: section 1 recreates tutorial 1's end state there, so you
can run this tutorial on its own.

Output blocks are pasted from a real run. Identities (the codes after `#`)
differ on every run.

## 1. Start from tutorial 1's model

Section 8 of tutorial 1 showed that `apply` takes a whole model as one
document. Recreate its end state from one: make the project, then apply
the document. In practice you would keep such a file in an editor; here a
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
          - {name: isbn, type: string, required: true}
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
          - {name: position, type: integer, required: true}
  - name: Lending
    description: Members borrowing and returning copies.
    relations:
      - to: Catalogue
        kind: customer_supplier
        role: downstream
        note: Lending reads which copies exist from Catalogue.
    objects:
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
      - name: Member
        kind: aggregate
        description: A person registered to borrow.
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: name, type: string, required: true}
          - {name: email, type: email, required: true, description: Where the library sends reminders.}
EOF
domainforge apply -f library.yaml > /dev/null
```

`> /dev/null` drops `apply`'s list of every element it created; any
problem still shows, on stderr. Check the result:

```sh
domainforge validate
```

```text
OK: 11 files checked, 0 warnings, 0 info.
```

The document has no `meta:` sections, so every element gets a new
identity. Any style YAML accepts reads the same: `fmt` and every write
put the files back in the canonical layout.

## 2. A lifecycle

A loan is first requested at the desk, becomes active when the copy is
handed out, may become overdue, and ends when the copy comes back. That is
a *state machine*: a set of states, one of them initial, some terminal
(the end of the line), and transitions between them. In DomainForge a
machine belongs to an object, and its current state is the value of one of
the object's text fields. Add the field and the machine:

```sh
domainforge object field add Lending.Loan status string
domainforge machine add Lending.Loan --field status --description "A loan from request to return."
```

```text
Created field Lending.Loan.status.
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +3 -0
error: Loan#lifecycle has no initial state: mark the state a new Loan starts in
  at:  contexts/lending/objects/loan.yaml (Loan#lifecycle)
  fix: domainforge machine state edit 'Lending.Loan#lifecycle/<State>' --initial
Created machine Lending.Loan#lifecycle, with 1 error to resolve (shown above).
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +7 -0
```

A machine needs exactly one initial state. Add the states, marking the
first as initial and the last as terminal:

```sh
domainforge machine state add Lending.Loan Requested --initial --description "Asked for at the desk; the copy is not yet handed out." --quiet
domainforge machine state add Lending.Loan Active --quiet
domainforge machine state add Lending.Loan Overdue --quiet
domainforge machine state add Lending.Loan Returned --terminal --quiet
```

A machine with no name is called `lifecycle`, so `Lending.Loan` here means
`Lending.Loan#lifecycle`. Each of these commands warns while the machine
is half built, since its states have no way in or out yet. `--quiet`
leaves those warnings out here (tutorial 1, section 8, says what it
hides), because `machine analyze` shows them all at once. It reports what
is still wrong, and exits 0 whatever it finds: it is a report, not a
check.

```sh
domainforge machine analyze Lending.Loan
```

```text
warning: Loan#lifecycle/Active cannot be reached from the initial state: no chain of transitions leads to it
  at:  contexts/lending/objects/loan.yaml:33 (Loan#lifecycle/Active)
  fix: domainforge machine transition add 'Lending.Loan#lifecycle' <From> Active --event <Event>
warning: Loan#lifecycle/Overdue cannot be reached from the initial state: no chain of transitions leads to it
  at:  contexts/lending/objects/loan.yaml:34 (Loan#lifecycle/Overdue)
  fix: domainforge machine transition add 'Lending.Loan#lifecycle' <From> Overdue --event <Event>
warning: Loan#lifecycle/Returned cannot be reached from the initial state: no chain of transitions leads to it
  at:  contexts/lending/objects/loan.yaml:35 (Loan#lifecycle/Returned)
  fix: domainforge machine transition add 'Lending.Loan#lifecycle' <From> Returned --event <Event>
warning: Loan#lifecycle/Requested has no way out but is not terminal: mark it terminal, or add a transition from it
  at:  contexts/lending/objects/loan.yaml:30 (Loan#lifecycle/Requested)
  fix: domainforge machine state edit 'Lending.Loan#lifecycle/Requested' --terminal, or domainforge machine transition add 'Lending.Loan#lifecycle' Requested <To> --event <Event>
warning: Loan#lifecycle/Active has no way out but is not terminal: mark it terminal, or add a transition from it
  at:  contexts/lending/objects/loan.yaml:33 (Loan#lifecycle/Active)
  fix: domainforge machine state edit 'Lending.Loan#lifecycle/Active' --terminal, or domainforge machine transition add 'Lending.Loan#lifecycle' Active <To> --event <Event>
warning: Loan#lifecycle/Overdue has no way out but is not terminal: mark it terminal, or add a transition from it
  at:  contexts/lending/objects/loan.yaml:34 (Loan#lifecycle/Overdue)
  fix: domainforge machine state edit 'Lending.Loan#lifecycle/Overdue' --terminal, or domainforge machine transition add 'Lending.Loan#lifecycle' Overdue <To> --event <Event>
dead_ends:
  - Requested
  - Active
  - Overdue
errors: 0
machine: Lending.Loan#lifecycle
states:
  - description: Asked for at the desk; the copy is not yet handed out.
    initial: true
    name: Requested
    reachable: true
    terminal: false
    uri: df://org.example.library/lending/Loan/machine:lifecycle/Requested#01M8H8PK9WYM309K0VYCC5AJ5V
  - description: ""
    initial: false
    name: Active
    reachable: false
    terminal: false
    uri: df://org.example.library/lending/Loan/machine:lifecycle/Active#01M8H8PKA4S2X87XCXBR953ZF4
  - description: ""
    initial: false
    name: Overdue
    reachable: false
    terminal: false
    uri: df://org.example.library/lending/Loan/machine:lifecycle/Overdue#01M8H8PKAEE63B4971GMN3FQJG
  - description: ""
    initial: false
    name: Returned
    reachable: false
    terminal: true
    uri: df://org.example.library/lending/Loan/machine:lifecycle/Returned#01M8H8PKAN95BVHATGB035WK5E
unreachable:
  - Active
  - Overdue
  - Returned
warnings: 6
```

The field has no `enum`, so the states define its values. Machines are
specified in [project-behaviour.md, Machines](../project-behaviour.md#machines).

## 3. Transitions, events and guards

A transition goes from one state to another when an *event* happens. An
event is an `event` object, so it has fields: its payload. A transition can
have a *guard*, a condition in [CEL](https://cel.dev) (the Common
Expression Language) that must hold for it to fire. A guard sees the
object's fields by name and the event's payload as `event`. `--command`
names the verb a client sends, which becomes an API operation in
tutorial 3. `--action` is prose for people: what the system does as the
transition fires, such as stamping the due date in the book. DomainForge
never runs it; the docs target writes it out.

Add the first transition. Its event, `CopyHandedOut`, does not exist yet:

```sh
domainforge machine transition add Lending.Loan Requested Active --event CopyHandedOut --command handOut --guard "event.handedOutOn == borrowedOn" --action "Stamp the due date in the book"
```

```text
error: the guard of Loan#lifecycle/Requested:CopyHandedOut:Active does not type-check (line 1, column 6): undefined field 'handedOutOn'
  at:  contexts/lending/objects/loan.yaml (Loan#lifecycle/Requested:CopyHandedOut:Active)
  fix: domainforge machine transition edit 'Lending.Loan#lifecycle/Requested:CopyHandedOut:Active' --guard '…'
Created transition Lending.Loan#lifecycle/Requested:CopyHandedOut:Active, with 1 error to resolve (shown above).
  also object Lending.CopyHandedOut (created)
Wrote 2 files:
  create  contexts/lending/objects/copy-handed-out.yaml  +4 -0
  update  contexts/lending/objects/loan.yaml             +11 -0
```

DomainForge created `CopyHandedOut` as an event object, but with no
fields, so the guard reads a field the event does not have. Type errors in
CEL are found when you write the expression, not when it runs. Give the
event its fields and the error goes:

```sh
domainforge object field add Lending.CopyHandedOut loan "ref Loan" --required
domainforge object field add Lending.CopyHandedOut handedOutOn date --required
domainforge object add Lending.DueDatePassed --kind event --description "The night run found the loan past its due date."
domainforge object field add Lending.DueDatePassed loan "ref Loan" --required
domainforge object field add Lending.DueDatePassed today date --required
domainforge machine transition add Lending.Loan Active Overdue --event DueDatePassed --command markOverdue --guard "event.today > dueOn"
domainforge machine transition add Lending.Loan Active Returned --event CopyReturned --command return --guard "event.returnedOn >= borrowedOn" --effect "returnedOn=event.returnedOn"
domainforge machine transition add Lending.Loan Overdue Returned --event CopyReturned --command return --action "Charge the late fee" --effect "returnedOn=event.returnedOn"
```

Each command prints what it wrote. Check the machine:

```sh
domainforge validate
```

```text
OK: 13 files checked, 0 warnings, 0 info.
```

`--effect` sets a field of the loan as the transition fires: here it
records the day the copy came back. Unlike an action, an effect is CEL,
and DomainForge runs it whenever it fires the transition: in simulations,
in the evaluator and in TLA+. Two transitions may share a command
(`return`) when they take the same event. `validate` reports no warnings
now: every state is reachable, and no state but `Returned` is a dead end.

## 4. Step the machine through events

`machine simulate` runs the machine on a sample loan, one event at a time,
and shows each guard's result. Payloads are JSON or YAML:

```sh
domainforge machine simulate Lending.Loan --object '{"borrowedOn": "2026-03-02", "dueOn": "2026-03-23"}' --event 'CopyHandedOut={"handedOutOn": "2026-03-02"}' --event 'DueDatePassed={"today": "2026-03-20"}' --event 'DueDatePassed={"today": "2026-03-24"}' --event 'CopyReturned={"returnedOn": "2026-03-25"}'
```

```text
info: DueDatePassed in Active: no guard passed
  at:  contexts/lending/objects/loan.yaml
Lending.Loan#lifecycle from Requested:
  CopyHandedOut: Requested -> Active
      guard of Requested:CopyHandedOut:Active: event.handedOutOn == borrowedOn: pass
  DueDatePassed: blocked in Active (no guard passed)
      guard of Active:DueDatePassed:Overdue: event.today > dueOn: fail
  DueDatePassed: Active -> Overdue
      guard of Active:DueDatePassed:Overdue: event.today > dueOn: pass
  CopyReturned: Overdue -> Returned (Returned is terminal)
      set returnedOn: (absent) → "2026-03-25T00:00:00Z"
Ended in Returned (terminal); not every event fired a transition.
```

The first `DueDatePassed` is blocked because its guard fails (the loan is
not due yet); the state does not change. A simulation reports and exits 0.
What a blocked, rejected or unknown event means is in
[project-behaviour.md, Analysis and
simulation](../project-behaviour.md#analysis-and-simulation).

## 5. Rules

A *rule* is something every valid loan satisfies, whatever its state.
Requirement REQ-001's acceptance criterion says a loan's due date is after
the day it was borrowed. Write it as a rule, with test cases: sample
payloads and whether the rule should pass or fail on each.

```sh
domainforge rule add Lending.Loan --expression "dueOn > borrowedOn" --message "A loan is due after the day it was borrowed." --requirement REQ-001
domainforge rule case add R-001 --name "three weeks" --expect pass --payload '{"borrowedOn": "2026-03-02", "dueOn": "2026-03-23"}'
domainforge rule case add R-001 --name "due the same day" --expect fail --payload '{"borrowedOn": "2026-03-02", "dueOn": "2026-03-02"}'
```

```text
Created rule R-001.
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +7 -0
Updated rule R-001.
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +4 -0
Updated rule R-001.
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +3 -0
```

Rules get project-wide IDs (`R-001`, `R-002`, …). A second rule: a copy
cannot come back before it was borrowed. `returnedOn` is optional, and
reading an absent field is an error in CEL, so the rule asks `has()` first.
`has()` takes a field selection (`x.f`), not a bare name, so the rule
writes `self.returnedOn`: `self` is the whole loan. Everywhere else a
bare `returnedOn` names the same field ([project-behaviour.md,
CEL](../project-behaviour.md#cel)). The second case below is written with
the wrong expectation on purpose:

```sh
domainforge rule add Lending.Loan --expression "!has(self.returnedOn) || returnedOn >= borrowedOn" --message "A copy cannot come back before it was borrowed."
domainforge rule case add R-002 --name "not back yet" --expect pass --payload '{"borrowedOn": "2026-03-02", "dueOn": "2026-03-23"}'
domainforge rule case add R-002 --name "back before borrowed" --expect pass --payload '{"borrowedOn": "2026-03-02", "dueOn": "2026-03-23", "returnedOn": "2026-03-01"}'
```

```text
Created rule R-002.
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +4 -0
Updated rule R-002.
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +4 -0
error: rule R-002: test 2 (back before borrowed) expects pass but the rule does not hold
  at:  contexts/lending/objects/loan.yaml:77 (R-002)
  fix: domainforge rule test R-002
Updated rule R-002, with 1 error to resolve (shown above).
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +3 -0
```

The last case add reports the error at once, but the write still goes
ahead, so work in progress can be saved. `validate` reports it too:

```sh
domainforge validate   # exit 1
```

```text
error: rule R-002: test 2 (back before borrowed) expects pass but the rule does not hold
  at:  contexts/lending/objects/loan.yaml:77 (R-002)
  fix: domainforge rule test R-002
```

`validate` runs every rule's cases, so a broken case fails it (exit 1).
`rule test` runs them on their own, and `--trace` shows the value of each
part of the expression:

```sh
domainforge rule test R-002 --trace   # exit 1
```

```text
error: R-002: case 2 (back before borrowed) expects pass but the rule does not hold: !has(self.returnedOn) is false (has(self.returnedOn) = true); returnedOn >= borrowedOn is false (returnedOn = 2026-03-01T00:00:00Z, borrowedOn = 2026-03-02T00:00:00Z)
R-002: !has(self.returnedOn) || returnedOn >= borrowedOn
  1 not back yet: pass (expected pass)
    why: !has(self.returnedOn) is true (has(self.returnedOn) = false)
    * !has(self.returnedOn) || returnedOn >= borrowedOn   true
    *   !has(self.returnedOn)                             true
    *     has(self.returnedOn)                            false
    -   returnedOn >= borrowedOn                          not evaluated
  2 back before borrowed: fail (expected pass)
    why: !has(self.returnedOn) is false (has(self.returnedOn) = true)
    why: returnedOn >= borrowedOn is false (returnedOn = 2026-03-01T00:00:00Z, borrowedOn = 2026-03-02T00:00:00Z)
    * !has(self.returnedOn) || returnedOn >= borrowedOn   false
    *   !has(self.returnedOn)                             false
    *     has(self.returnedOn)                            true
    *   returnedOn >= borrowedOn                          false
    *     returnedOn                                      2026-03-01T00:00:00Z
    *     borrowedOn                                      2026-03-02T00:00:00Z
1 passed, 1 failed.
```

The rule is right and the case is wrong: a copy returned on 1 March for a
loan from 2 March should fail. Fix the case's expectation (cases are named
by name or by number) and run every rule's cases:

```sh
domainforge rule case edit R-002 2 --expect fail
domainforge rule test
```

```text
Updated rule R-002.
Wrote 1 file:
  update  contexts/lending/objects/loan.yaml  +1 -1
R-001 (Lending.Loan): dueOn > borrowedOn
  1 three weeks: pass (expected pass)
  2 due the same day: fail (expected fail)
R-002 (Lending.Loan): !has(self.returnedOn) || returnedOn >= borrowedOn
  1 not back yet: pass (expected pass)
  2 back before borrowed: fail (expected fail)
2 rules: 4 passed, 0 failed.
```

The CEL functions available, the types fields have in CEL and the limits
on an expression are in [project-behaviour.md, Rules](../project-behaviour.md#rules)
and [CEL](../project-behaviour.md#cel).

## 6. Field constraints

Some rules are about one field: a pattern, a range, a length. Write those
as constraints on the field. They are checked like rules, and the
generators write them as plain JSON Schema keywords (`pattern`, `minimum`,
`maxLength`), which every validator understands, where a CEL rule is
carried as an extension only DomainForge-aware tools read.

```sh
domainforge object field edit Catalogue.Book.isbn --pattern '^(97[89])?[0-9]{9}[0-9X]$'
domainforge object field edit Catalogue.ShelfMark.position --min 1
domainforge object field edit Lending.Member.name --min-length 1 --max-length 200
```

`object check` checks one sample state against an object: required
fields, types, constraints and rules, at every level of nesting. This book
has a short ISBN and a copy with no identity on shelf position 0:

```sh
domainforge object check Catalogue.Book --payload '{"id": "0b9d2c1e-8f4a-4c3b-9e2d-1a2b3c4d5e6f", "isbn": "978030640615", "title": "A Pattern Language", "copies": [{"barcode": "C-0001", "shelf": {"section": "720", "position": 0}}]}'
```

```text
fields:
  - kind: pattern
    message: 'isbn: it does not match its pattern "^(97[89])?[0-9]{9}[0-9X]$"'
    path: isbn
  - kind: required
    message: copies[0].id is an identity field and absent
    path: copies[0].id
  - kind: min
    message: 'copies[0].shelf.position: it is below its min 1'
    path: copies[0].shelf.position
object: Catalogue.Book
ok: false
rules: []
```

`object check` reports and exits 0 (`ok: false` is the verdict). See
[project-behaviour.md, Checking an
instance](../project-behaviour.md#checking-an-instance).

## 7. A flow

A *flow* is a use case: the ordered steps an actor takes, each a command
sent to an aggregate and the event that results, with what happens when a
step goes wrong. Borrowing a copy is a flow over the loan:

```sh
domainforge flow add Lending.BorrowCopy --description "A member borrows a copy at the desk and later brings it back." --requirement REQ-001 --requirement REQ-002
domainforge flow step add Lending.BorrowCopy HandOut --actor Librarian --aggregate Loan --event CopyHandedOut --policy "When the copy is handed out, the loan runs until its due date."
domainforge flow failure add Lending.BorrowCopy/HandOut --when "The copy is handed out on another day than the loan says" --compensation "Correct the loan's borrow date and hand the copy out again"
domainforge flow step add Lending.BorrowCopy ReturnCopy --actor Member --aggregate Loan --event CopyReturned --policy "When the copy comes back, close the loan."
```

Here is the file the commands wrote:

```sh
cat contexts/lending/flows/borrow-copy.yaml
```

```text
name: BorrowCopy
description: A member borrows a copy at the desk and later brings it back.
requirements: [REQ-001, REQ-002]
steps:
  - command: HandOut
    actor: Librarian
    aggregate: Loan
    event: CopyHandedOut
    policy: When the copy is handed out, the loan runs until its due date.
    failures:
      - when: The copy is handed out on another day than the loan says
        compensation: Correct the loan's borrow date and hand the copy out again
  - command: ReturnCopy
    actor: Member
    aggregate: Loan
    event: CopyReturned
    policy: When the copy comes back, close the loan.
meta: # written by DomainForge; do not edit
  uri: df://org.example.library/lending/flow:BorrowCopy#01M8H7HYTSAHQHFEVQ9AAC6XJW
  steps:
    HandOut: df://org.example.library/lending/flow:BorrowCopy/HandOut#01M8H7HYV7SV74FT9AZWHMASXM
    ReturnCopy: df://org.example.library/lending/flow:BorrowCopy/ReturnCopy#01M8H7HYW23S0DK1D42PX6YGC7
  refs:
    Loan: df://org.example.library/lending/Loan#01M8H7HYGCVA4E5EYPM18W0E0Z
    CopyHandedOut: df://org.example.library/lending/CopyHandedOut#01M8H7HYJDFG6JX7B3KN9M6F95
    CopyReturned: df://org.example.library/lending/CopyReturned#01M8H7HYGC7N93SYG1KSE2QEFQ
    REQ-001: df://org.example.library/requirements/REQ-001
    REQ-002: df://org.example.library/requirements/REQ-002
```

A step's command (`HandOut`, `ReturnCopy`) names the step. It need not
match the `--command` of a transition (`handOut`, `return`): those name
the API operations, and a flow does not look at them. What ties a step
to the lifecycle is its event. Each step's event is delivered to the
loan's lifecycle, and the step succeeds when the machine takes it (a
transition from the current state on that event whose guard holds).
Otherwise it is *blocked*: the flow then takes one of the step's failure
paths and ends `failed`, or, with none, ends `stuck`. Flows have their own page: [project-behaviour.md,
Flows](../project-behaviour.md#flows), and the exact semantics in [What a
flow means](../project-behaviour.md#what-a-flow-means).

## 8. Run the flow

`flow simulate` runs the flow once with concrete payloads. `--object`
gives the loan's starting fields and `--payload` each step's event:

```sh
domainforge flow simulate BorrowCopy --object 'Loan={"borrowedOn": "2026-03-02", "dueOn": "2026-03-23"}' --payload 'HandOut={"handedOutOn": "2026-03-02"}' --payload 'ReturnCopy={"returnedOn": "2026-03-20"}'
```

```text
Lending.BorrowCopy:
  Lending.Loan (implicit) starts lifecycle Requested
  1 HandOut: CopyHandedOut to Lending.Loan: fired
      lifecycle: Requested -> Active
          guard of Requested:CopyHandedOut:Active: event.handedOutOn == borrowedOn: pass
  2 ReturnCopy: CopyReturned to Lending.Loan: fired (lifecycle: Returned is terminal)
      lifecycle: Active -> Returned
          guard of Active:CopyReturned:Returned: event.returnedOn >= borrowedOn: pass
      set returnedOn: (absent) → "2026-03-20T00:00:00Z"
      rule R-002 holds again (A copy cannot come back before it was borrowed.)
Ended done.
  Lending.Loan: lifecycle Returned (terminal) {"borrowedOn":"2026-03-02T00:00:00Z","dueOn":"2026-03-23T00:00:00Z","returnedOn":"2026-03-20T00:00:00Z","status":"Returned"}
```

The run ended `done`, and the effect set `returnedOn`. R-002 reads
`returnedOn`, so it was not checked until the effect set the field; from
then on it holds. A rule that reads a field the object leaves out is
reported as not checked, even when it asks `has()` first. That is how
DomainForge behaves today, and it is a known issue ([#110](https://github.com/SandwichLabs/domainforge/issues/110)), not a mistake in your
rule. Now the failure path: the copy is handed out on another day, so the
guard blocks `HandOut`. `--expect` turns a run into a check that exits 1 when the run
ends any other way, so each path can be a line in CI:

```sh
domainforge flow simulate BorrowCopy --object 'Loan={"borrowedOn": "2026-03-02", "dueOn": "2026-03-23"}' --payload 'HandOut={"handedOutOn": "2026-03-03"}' --expect failed@HandOut
```

```text
info: step 1 (HandOut) is blocked: lifecycle blocked in Requested: no guard passed; it takes the failure path 'The copy is handed out on another day than the loan says'
  at:  contexts/lending/flows/borrow-copy.yaml
info: the instance Lending.Loan: 1 rule not checked (R-002): the object leaves out returnedOn; give them in its object
  at:  contexts/lending/flows/borrow-copy.yaml
Lending.BorrowCopy:
  Lending.Loan (implicit) starts lifecycle Requested
  1 HandOut: CopyHandedOut to Lending.Loan: blocked (lifecycle blocked in Requested: no guard passed)
      lifecycle: blocked in Requested
          guard of Requested:CopyHandedOut:Active: event.handedOutOn == borrowedOn: fail
      failure path 1: The copy is handed out on another day than the loan says (Correct the loan's borrow date and hand the copy out again)
Ended failed at step 1 (HandOut).
  Lending.Loan: lifecycle Requested {"borrowedOn":"2026-03-02T00:00:00Z","dueOn":"2026-03-23T00:00:00Z","status":"Requested"}
      rule R-002 not checked: the object leaves out returnedOn
```

What if a return is dated before the loan began? The guard on
`Active → Returned` blocks it, and `ReturnCopy` has no failure path:

```sh
domainforge flow simulate BorrowCopy --object 'Loan={"borrowedOn": "2026-03-02", "dueOn": "2026-03-23"}' --payload 'HandOut={"handedOutOn": "2026-03-02"}' --payload 'ReturnCopy={"returnedOn": "2026-03-01"}' --expect done   # exit 1
```

```text
error: flow Lending.BorrowCopy ended stuck at step 2 (ReturnCopy), not done
  at:  contexts/lending/flows/borrow-copy.yaml
  fix: domainforge flow show Lending.BorrowCopy
info: step 2 (ReturnCopy) is blocked: lifecycle blocked in Active: no guard passed; the flow is stuck
  at:  contexts/lending/flows/borrow-copy.yaml
info: the instance Lending.Loan: 1 rule not checked (R-002): the object leaves out returnedOn; give them in its object
  at:  contexts/lending/flows/borrow-copy.yaml
Lending.BorrowCopy:
  Lending.Loan (implicit) starts lifecycle Requested
  1 HandOut: CopyHandedOut to Lending.Loan: fired
      lifecycle: Requested -> Active
          guard of Requested:CopyHandedOut:Active: event.handedOutOn == borrowedOn: pass
  2 ReturnCopy: CopyReturned to Lending.Loan: blocked (lifecycle blocked in Active: no guard passed)
      lifecycle: blocked in Active
          guard of Active:CopyReturned:Returned: event.returnedOn >= borrowedOn: fail
Ended stuck at step 2 (ReturnCopy).
  Lending.Loan: lifecycle Active {"borrowedOn":"2026-03-02T00:00:00Z","dueOn":"2026-03-23T00:00:00Z","status":"Active"}
      rule R-002 not checked: the object leaves out returnedOn
```

A `stuck` flow is a dead end a real run can reach: the system would leave
the loan active with no next step. Say what happens instead, with a failure
path, and the same run ends `failed`:

```sh
domainforge flow failure add Lending.BorrowCopy/ReturnCopy --when "The return is dated before the loan began" --compensation "Check the date stamp and record the return again"
domainforge flow simulate BorrowCopy --object 'Loan={"borrowedOn": "2026-03-02", "dueOn": "2026-03-23"}' --payload 'HandOut={"handedOutOn": "2026-03-02"}' --payload 'ReturnCopy={"returnedOn": "2026-03-01"}' --expect failed@ReturnCopy
```

```text
Updated step Lending.BorrowCopy/ReturnCopy.
Wrote 1 file:
  update  contexts/lending/flows/borrow-copy.yaml  +3 -0
info: step 2 (ReturnCopy) is blocked: lifecycle blocked in Active: no guard passed; it takes the failure path 'The return is dated before the loan began'
  at:  contexts/lending/flows/borrow-copy.yaml
info: the instance Lending.Loan: 1 rule not checked (R-002): the object leaves out returnedOn; give them in its object
  at:  contexts/lending/flows/borrow-copy.yaml
Lending.BorrowCopy:
  Lending.Loan (implicit) starts lifecycle Requested
  1 HandOut: CopyHandedOut to Lending.Loan: fired
      lifecycle: Requested -> Active
          guard of Requested:CopyHandedOut:Active: event.handedOutOn == borrowedOn: pass
  2 ReturnCopy: CopyReturned to Lending.Loan: blocked (lifecycle blocked in Active: no guard passed)
      lifecycle: blocked in Active
          guard of Active:CopyReturned:Returned: event.returnedOn >= borrowedOn: fail
      failure path 1: The return is dated before the loan began (Check the date stamp and record the return again)
Ended failed at step 2 (ReturnCopy).
  Lending.Loan: lifecycle Active {"borrowedOn":"2026-03-02T00:00:00Z","dueOn":"2026-03-23T00:00:00Z","status":"Active"}
      rule R-002 not checked: the object leaves out returnedOn
```

One simulated run shows one path. Tutorial 3's `gen check` explores every
path within bounds and would have found the stuck run without being given
a payload for it.

## 9. What validate checks now

```sh
domainforge validate
```

```text
OK: 14 files checked, 0 warnings, 0 info.
```

With behaviour in the model, `validate` checks much more than names and
types:

- each machine has one initial state, its transitions name its states and
  real event objects, every state is reachable and no non-terminal state
  is a dead end, and no two transitions from one state on one event can
  provably both fire;
- every guard, effect and rule type-checks against the fields it reads;
- every rule's test cases give their expected result;
- each flow's steps name real aggregates and events, and a failure path
  no guard can ever take is flagged.

The full list, with each problem's code, is in [project-format.md,
validate](../project-format.md#validate) and [project-behaviour.md,
Analysis and simulation](../project-behaviour.md#analysis-and-simulation).

## What you learnt

- A lifecycle is a state machine on one of an aggregate's text fields:
  one initial state, terminal states, and transitions fired by events.
- An event is an object; its fields are the payload a guard reads as
  `event`. A guard is CEL, type-checked when you write it.
- Effects, in CEL, set the object's fields as a transition fires;
  actions are prose for people, and nothing runs them.
- `machine analyze` finds unreachable states and dead ends;
  `machine simulate` steps through events and shows each guard's result.
- Rules are CEL expressions every valid object satisfies, each with test
  cases that `validate` and `rule test` run; `--trace` shows why a case
  failed.
- Field constraints (`pattern`, `min`, `max`, `min_length`,
  `max_length`) are the rules JSON Schema can express; `object check`
  checks a sample state against all of them.
- A flow is a use case of ordered steps; a blocked step takes a failure
  path or leaves the flow `stuck`. `flow simulate --expect` makes a run a
  check.

## Next

[Tutorial 3, Generating and using the output](03-generate.md), turns
this model into OpenAPI, JSON Schema, an evaluator for TypeScript and Go,
TLA+ that model-checks the lifecycle and the flow, and Markdown docs.
