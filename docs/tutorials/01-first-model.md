# 1. Your first model

In this tutorial you start a DomainForge project from an empty directory
and model a small library: the books it holds and the copies members
borrow. You will learn the parts of a model as you need them: the
glossary, requirements, bounded contexts, objects and their fields,
references between objects, and the identities DomainForge keeps for
each of them. You will change the model three ways (one command at a
time, as one document with `apply`, and by editing a file by hand), check
it with `validate`, and generate a first OpenAPI description from it. The
next two tutorials build on the same project.

## Prerequisites

You need the `domainforge` binary on your `PATH`; see [the tutorials'
index](README.md) for how to build or install it. You do not need the
schema.org database: section 10 explains what it adds.

Every command here was run as shown, and every output block is pasted from
that run. Identities (the 26-character codes after `#`) are new on every
run, so yours will differ.

## 1. Create a project

A DomainForge project is a directory of YAML files that you keep in git.
Make one and initialise it:

```sh
mkdir library && cd library
domainforge init Library --namespace org.example.library
```

```text
Created the project Library (namespace org.example.library, schema.org 30.1).
Wrote 3 files:
  create  domainforge.yaml   +6 -0
  create  glossary.yaml      +1 -0
  create  requirements.yaml  +1 -0
```

The namespace is a reverse-DNS name that starts every identity in the
project. Without `--namespace`, `init` picks `com.example.library` and
says so. `init` wrote three files:

```sh
cat domainforge.yaml
```

```text
project:
  name: Library
  namespace: org.example.library
  schemaorg_version: "30.1"
meta: # written by DomainForge; do not edit
  uri: df://org.example.library#01M8H7CW5YR1VJ6TAJTY98FN5S
```

`domainforge.yaml` holds the project's settings. `glossary.yaml` and
`requirements.yaml` are empty lists for now. The `meta:` section at the end
of a file is DomainForge's: leave it alone (section 7 explains it). The
layout of a project is in [project-format.md,
Layout](../project-format.md#layout).

## 2. The glossary

Domain-driven design starts with a *ubiquitous language*: the words the
people who know the domain use, each with one meaning, used the same way in
conversation, in the model and in the code. The glossary is where you write
them down. Add the four words this tutorial needs:

```sh
domainforge term add Book --definition "A work the library holds, such as a novel or an atlas: the title, not a physical item."
domainforge term add Copy --definition "One physical item of a book that a member can borrow." --synonym Item
domainforge term add Member --definition "A person registered with the library who may borrow copies." --forbidden User
domainforge term add Loan --definition "One copy lent to one member, from the day it is borrowed until it comes back." --synonym Borrowing
```

Each command says what it wrote. List the glossary:

```sh
domainforge term list
```

```text
TERM    DEFINITION
Book    A work the library holds, such as a novel or an atlas: the title, not a physical item.
Copy    One physical item of a book that a member can borrow.
Member  A person registered with the library who may borrow copies.
Loan    One copy lent to one member, from the day it is borrowed until it comes back.
```

A synonym is another word people use for the same thing. A forbidden word
is one the team has agreed not to use: `validate` warns when an object or
field is named with it, as you will see in section 9. The file's format is
in [project-format.md, glossary.yaml](../project-format.md#glossaryyaml).

## 3. Requirements

Requirements say what the system must do. Each gets a `REQ-nnn` ID, which
people quote in tickets and reviews, and which objects, rules and flows can
link to:

```sh
domainforge req add --title "Lend a copy" --status accepted --body "When a member borrows a copy, the system shall record a loan with a due date." --acceptance "A loan's due date is after the day it was borrowed."
domainforge req add --title "Return a copy" --body "When a copy comes back, the system shall close its loan."
```

```sh
domainforge req list
```

```text
ID       STATUS    TITLE
REQ-001  accepted  Lend a copy
REQ-002  draft     Return a copy
```

A new requirement is a `draft` unless you give a status. The other statuses
are `accepted`, `done` and `dropped` ([project-format.md,
requirements.yaml](../project-format.md#requirementsyaml)).

## 4. Bounded contexts

A large domain does not have one model. The word "copy" means one thing to
the cataloguers who buy and shelve books and something slightly different
to the desk that lends them. A *bounded context* is the boundary inside
which one model, and one meaning of each word, holds. The library has two:

```sh
domainforge context add Catalogue --description "The books the library holds and their copies."
domainforge context add Lending --description "Members borrowing and returning copies."
```

Contexts depend on each other, and DDD names the kinds of relationship. Here
Lending needs to know which copies exist, and Catalogue decides that:
Catalogue is *upstream* (the supplier) and Lending *downstream* (the
customer).

```sh
domainforge context relate Lending Catalogue --kind customer_supplier --role downstream --note "Lending reads which copies exist from Catalogue."
```

The relation is written in Lending's context file:

```sh
cat contexts/lending/context.yaml
```

```text
name: Lending
description: Members borrowing and returning copies.
relations:
  - to: Catalogue
    kind: customer_supplier
    role: downstream
    note: Lending reads which copies exist from Catalogue.
meta: # written by DomainForge; do not edit
  uri: df://org.example.library/lending#01M8H7CW778SSTMYKBRHWYKQF1
  refs:
    Catalogue: df://org.example.library/catalogue#01M8H7CW7268529Z45QRTK3NW8
```

Each context is a directory under `contexts/`, named in kebab-case. The
other relationship kinds (`conformist`, `anticorruption_layer`,
`shared_kernel` and more) are listed in [project-format.md,
context.yaml](../project-format.md#contextyaml).

## 5. Objects and fields

Inside a context the model is made of objects. Each has a *kind*:

- an **aggregate** is a cluster of objects that changes as one unit, with
  one object at its root that the rest of the system refers to by its
  identity. A book with its copies is one.
- an **entity** has an identity of its own but lives inside an aggregate:
  a copy is told apart from other copies of the same book, but it is
  bought, shelved and withdrawn as part of the book.
- a **value object** has no identity: it is just its values, like a shelf
  mark (section 720, position 14). Two equal shelf marks are the same.
- an **event** records that something happened (a copy was returned).
- a **service** is an operation that belongs to no object.

Add the Catalogue's book. Fields are `name type`, where the type is a
primitive (`string`, `integer`, `date`, `uuid`, `email` and others), another
object, `ref X` or `list T`:

```sh
domainforge object add Catalogue.Book --kind aggregate --description "A title the library holds."
domainforge object field add Catalogue.Book id uuid --identity
domainforge object field add Catalogue.Book isbn string --required
domainforge object field add Catalogue.Book title string --required
domainforge object field add Catalogue.Book authors "list string"
```

`--identity` marks the field that identifies a book; `--required` marks a
field every book must have. Now give the book its copies. `Copy` does not
exist yet, so DomainForge writes the field and reports the type it cannot
resolve:

```sh
domainforge object field add Catalogue.Book copies "list Copy"
```

```text
error: Book.copies: type list Copy is neither a primitive nor an object in Catalogue
  at:  contexts/catalogue/objects/book.yaml (Book.copies)
  fix: domainforge object add Catalogue.Copy --kind <kind>; the type resolves once it exists
Created field Catalogue.Book.copies; 1 error to resolve.
Wrote 1 file:
  update  contexts/catalogue/objects/book.yaml  +3 -0
```

This kind of error does not block a write, so you can build a model in any
order. Follow the fix: add the copy, an entity of the `Book` aggregate,
with a shelf mark embedded as a value object:

```sh
domainforge object add Catalogue.Copy --kind entity --aggregate Book --description "One physical item of a book."
domainforge object field add Catalogue.Copy id uuid --identity
domainforge object field add Catalogue.Copy barcode string --required
domainforge object add Catalogue.ShelfMark --kind value_object --description "Where a copy lives on the shelves."
domainforge object field add Catalogue.ShelfMark section string --required
domainforge object field add Catalogue.ShelfMark position integer --required
domainforge object field add Catalogue.Copy shelf ShelfMark
```

A field typed with an object's name (`ShelfMark`) embeds a copy of it.
A field typed `ref X` holds only X's identity: use it to point at another
aggregate, which changes on its own. Lending's loan points at a member in
its own context and at a copy in Catalogue, so that reference is
qualified with the context's name. (Strict DDD would point only at the
`Book` aggregate's root; the desk scans a copy's barcode, so the loan
keeps the copy's identity, and DomainForge allows a `ref` to an entity.)

```sh
domainforge object add Lending.Member --kind aggregate --description "A person registered to borrow."
domainforge object field add Lending.Member id uuid --identity
domainforge object field add Lending.Member name string --required
domainforge object field add Lending.Member email email --required
domainforge object add Lending.Loan --kind aggregate --description "One copy lent to one member."
domainforge object field add Lending.Loan id uuid --identity
domainforge object field add Lending.Loan copy "ref Catalogue.Copy" --required
domainforge object field add Lending.Loan member "ref Member" --required
domainforge object field add Lending.Loan borrowedOn date --required
domainforge object field add Lending.Loan dueOn date --required
domainforge object field add Lending.Loan returnedOn date
domainforge req link REQ-001 Lending.Loan
```

The last line links the loan to the requirement it serves. Every field
type, kind and option is in [project-format.md,
Objects](../project-format.md#objects).

## 6. Check the model

`validate` checks the whole project: names resolve, kinds are used as DDD
expects, and (later) lifecycles and rules hold together.

```sh
domainforge validate
domainforge object list
```

```text
OK: 10 files checked, 0 warnings, 0 info.
OBJECT               KIND          FIELDS  SCHEMA
Catalogue.Book       aggregate     5       
Catalogue.Copy       entity        3       
Catalogue.ShelfMark  value_object  2       
Lending.Loan         aggregate     6       
Lending.Member       aggregate     3       
```

`validate` exits 1 when there are errors, so it works as a check in CI.
Each object is one file, and the file is the model:

```sh
cat contexts/lending/objects/loan.yaml
```

```text
name: Loan
kind: aggregate
description: One copy lent to one member.
requirements: [REQ-001]
fields:
  - name: id
    type: uuid
    identity: true
  - name: copy
    type: ref Catalogue.Copy
    required: true
  - name: member
    type: ref Member
    required: true
  - name: borrowedOn
    type: date
    required: true
  - name: dueOn
    type: date
    required: true
  - name: returnedOn
    type: date
meta: # written by DomainForge; do not edit
  uri: df://org.example.library/lending/Loan#01M8H7CWANAZQ2SN2AYY4R8H5V
  fields:
    id: df://org.example.library/lending/Loan/id#01M8H7CWAXNAT7CE8MN2HQ627K
    copy: df://org.example.library/lending/Loan/copy#01M8H7CWB3V5N84GFGHXXF0KCG
    member: df://org.example.library/lending/Loan/member#01M8H7CWBBFZE9SX011HBHRTJP
    borrowedOn: df://org.example.library/lending/Loan/borrowedOn#01M8H7CWBJSXBFRS5NPBQ96VS1
    dueOn: df://org.example.library/lending/Loan/dueOn#01M8H7CWBT4ZVE01RYVY4E77ZG
    returnedOn: df://org.example.library/lending/Loan/returnedOn#01M8H7CWC183JGMYZTVWAPYB02
  refs:
    Catalogue.Copy: df://org.example.library/catalogue/Copy#01M8H7CW8H90JWCSZXF0XMV77X
    Member: df://org.example.library/lending/Member#01M8H7CW9TMZQ3P83ZBAX375HG
    REQ-001: df://org.example.library/requirements/REQ-001
```

`object show` gives the same object with what DomainForge worked out about
it: what it references and what references it. Add `--json` for the
machine-readable form every command has ([contract.md,
Output](../contract.md#output)).

```sh
domainforge object show Lending.Member
```

```text
aggregate: ""
context: Lending
description: A person registered to borrow.
fields:
  - custom: false
    description: ""
    enum: []
    identity: true
    name: id
    required: false
    schema: ""
    type: uuid
    uri: df://org.example.library/lending/Member/id#01M8H7CWA18VX680XKMHS9DDPN
  - custom: false
    description: ""
    enum: []
    identity: false
    name: name
    required: true
    schema: ""
    type: string
    uri: df://org.example.library/lending/Member/name#01M8H7CWA8Q2N0S29S26CN45YW
  - custom: false
    description: ""
    enum: []
    identity: false
    name: email
    required: true
    schema: ""
    type: email
    uri: df://org.example.library/lending/Member/email#01M8H7CWAE8MFMKXYKWPG2S2M2
file: contexts/lending/objects/member.yaml
kind: aggregate
machines: []
name: Member
referenced_by:
  - from: field Lending.Loan.member
    text: ref Member
    to: object Lending.Member
    uri: df://org.example.library/lending/Loan/member#01M8H7CWBBFZE9SX011HBHRTJP
references: []
requirements: []
rules: []
schema: ""
uri: df://org.example.library/lending/Member#01M8H7CW9TMZQ3P83ZBAX375HG
```

## 7. Identities

Every element has a *meta URI*, which you have seen in the `meta:`
sections and in `object show`. Loan's `dueOn` field is
`df://org.example.library/lending/Loan/dueOn#01M8H7CWBT4ZVE01RYVY4E77ZG`:
the namespace, the context's directory, the object, the field, and after
`#` a [ULID](https://github.com/ulid/spec).

The part after `#` is the identity. It is minted once and never changes.
The path before it is the name as last written: a label for people reading
diffs. DomainForge resolves references by identity, so renaming an
element (section 9) keeps every reference to it. Requirements are the
exception: their `REQ-nnn` ID is their identity. You can name an element
by its URI wherever a command takes a name. The full rules are in
[project-format.md, System metadata](../project-format.md#system-metadata-meta).

## 8. The model as one document

Commands change one element at a time. `export` prints the whole model as
one YAML document, and `apply` merges a document back in. This is how you
make many changes at once, and how agents edit the model.

You could save what `export` prints, change it in an editor and apply it;
the end of this section does that. A document can also be a patch:
anything it leaves out is kept. Here you would write a small one by hand
in an editor; the heredoc below does the same. It describes Member's email
and adds the event for a returned copy:

```sh
cat > patch.yaml <<'EOF'
contexts:
  - name: Lending
    objects:
      - name: Member
        fields:
          - name: email
            description: Where the library sends reminders.
      - name: CopyReturned
        kind: event
        description: A borrowed copy came back to the desk.
        fields:
          - name: loan
            type: ref Loan
            required: true
          - name: returnedOn
            type: date
            required: true
EOF
domainforge apply -f patch.yaml --dry-run
```

```text
info: field Lending.Member.id (df://org.example.library/lending/Member/id#01M8H7CWA18VX680XKMHS9DDPN) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object field rm Lending.Member.id)
  at:  contexts/lending/objects/member.yaml:5 (Member.id)
info: field Lending.Member.name (df://org.example.library/lending/Member/name#01M8H7CWA8Q2N0S29S26CN45YW) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object field rm Lending.Member.name)
  at:  contexts/lending/objects/member.yaml:8 (Member.name)
info: object Lending.Loan (df://org.example.library/lending/Loan#01M8H7CWANAZQ2SN2AYY4R8H5V) is not in the document; apply keeps it (list it in the document, or remove it with domainforge object rm Lending.Loan)
  at:  contexts/lending/objects/loan.yaml:1 (Loan)
Would create 3 elements and update 1.
  + object Lending.CopyReturned
  + field Lending.CopyReturned.loan
  + field Lending.CopyReturned.returnedOn
  ~ field Lending.Member.email
Would write 2 files:
  create  contexts/lending/objects/copy-returned.yaml  +17 -0
  update  contexts/lending/objects/member.yaml         +1 -0

--- /dev/null
+++ b/contexts/lending/objects/copy-returned.yaml
@@ -0,0 +1,17 @@
+name: CopyReturned
+kind: event
+description: A borrowed copy came back to the desk.
+fields:
+  - name: loan
+    type: ref Loan
+    required: true
+  - name: returnedOn
+    type: date
+    required: true
+meta: # written by DomainForge; do not edit
+  uri: df://org.example.library/lending/CopyReturned#01M8H7CWD483JN4KBS8WQCR7XX
+  fields:
+    loan: df://org.example.library/lending/CopyReturned/loan#01M8H7CWD4MHYKA5H3DWMEGSE5
+    returnedOn: df://org.example.library/lending/CopyReturned/returnedOn#01M8H7CWD43EVZ68K45Y54X8XY
+  refs:
+    Loan: df://org.example.library/lending/Loan#01M8H7CWANAZQ2SN2AYY4R8H5V

--- a/contexts/lending/objects/member.yaml
+++ b/contexts/lending/objects/member.yaml
@@ -11,6 +11,7 @@
   - name: email
     type: email
     required: true
+    description: Where the library sends reminders.
 meta: # written by DomainForge; do not edit
   uri: df://org.example.library/lending/Member#01M8H7CW9TMZQ3P83ZBAX375HG
   fields:
```

A dry run shows every file it would write, as a diff, and writes nothing.
The info lines are worth reading once. `apply` never deletes: the patch lists
Lending's objects and Member's fields, so `apply` points out the ones it
left out, keeps them, and shows how you would remove them if you meant to.
Here you did not, so apply it, twice. You have read them, so
`--quiet` (`-q`) leaves them out. It hides warnings, info and progress
lines, never an error, and never the result: what was written, or a
diff.

```sh
domainforge apply -f patch.yaml --quiet
domainforge apply -f patch.yaml --quiet
```

```text
Created 3 elements, updated 1.
  + object Lending.CopyReturned
  + field Lending.CopyReturned.loan
  + field Lending.CopyReturned.returnedOn
  ~ field Lending.Member.email
Wrote 2 files:
  create  contexts/lending/objects/copy-returned.yaml  +17 -0
  update  contexts/lending/objects/member.yaml         +1 -0
Created 0 elements, updated 0.
No files to change.
```

Applying the same document twice changes nothing. So does applying what
`export` printed: `--check` fails (exit 1) if a document would change the
project, which makes it a CI gate for "the model is what this document
says".

```sh
domainforge export > model.yaml
domainforge apply -f model.yaml --check
```

```text
Would create 0 elements and update 0.
No files to change.
```

Matching, renames and what `apply` keeps are in [project-format.md, apply
and export](../project-format.md#apply-and-export).

## 9. Hand edits, renames and removal

The files are meant to be read and edited. Suppose a colleague adds an
address in an editor, in a file they write from scratch, and calls it
`User`:

```sh
cat > contexts/lending/objects/user.yaml <<'EOF'
name: User
kind: value_object
description: Where a member lives.
fields:
  - {name: street, type: string, required: true}
  - {name: town, type: string, required: true}
  - {name: postcode, type: string}
EOF
domainforge validate
```

```text
warning: the object User uses a forbidden synonym of Member; the glossary says to say Member
  at:  contexts/lending/objects/user.yaml:1 (User)
OK: 12 files checked, 1 warning, 0 info.
```

The glossary caught the forbidden word. The file reads fine without a
`meta:` section; `fmt` gives it identities and writes it in the canonical
form every DomainForge write uses (block style, fixed key order,
`meta:` last), so diffs stay small:

```sh
domainforge fmt
domainforge object field add Lending.Member address User
```

```text
Wrote 1 file:
  update  contexts/lending/objects/user.yaml  +14 -3
Created field Lending.Member.address.
Wrote 1 file:
  update  contexts/lending/objects/member.yaml  +5 -0
```

Now rename the object. `rename` keeps the identity, rewrites every
reference to the old name and moves the file:

```sh
domainforge rename Lending.User Address
```

```text
Renamed object Lending.Address.
  also field Lending.Member.address (rewritten)
Wrote 2 files:
  move    contexts/lending/objects/address.yaml (from contexts/lending/objects/user.yaml)  +5 -5
  update  contexts/lending/objects/member.yaml                                             +2 -2
```

The team then decides that Lending only needs an email. Removal is
explicit and needs `--yes`. Without it, `rm` says what the removal would
break and stops (exit 2):

```sh
domainforge rm Lending.Address   # exit 2
```

```text
error: removing object Lending.Address needs confirmation: confirm the removal to go ahead; it would leave 1 problem, listed after this one (--yes)
  fix: domainforge rm Lending.Address --yes
error: Member.address: type Address is neither a primitive nor an object in Lending
  at:  contexts/lending/objects/member.yaml:15 (Member.address)
  fix: domainforge object field edit Lending.Member.address --type <type>, or domainforge object field rm Lending.Member.address
```

Unlike a rename, a removal does not rewrite references: `Member.address`
would be left naming nothing. Remove the field first, then the object:

```sh
domainforge rm Lending.Member.address --yes
domainforge rm Lending.Address --yes
domainforge validate
```

```text
Removed field Lending.Member.address.
Wrote 1 file:
  update  contexts/lending/objects/member.yaml  +0 -5
Removed object Lending.Address.
Wrote 1 file:
  delete  contexts/lending/objects/address.yaml  +0 -18
OK: 11 files checked, 0 warnings, 0 info.
```

How writes keep your work safe (temporary files, refusing to overwrite a
file changed since it was read) is in [project-format.md,
Formatting](../project-format.md#formatting).

## 10. Grounding in schema.org (optional)

Each object and field can be mapped to a [schema.org](https://schema.org)
type or property, so its meaning is pinned to a shared vocabulary
(`Book` to `schema:Book`, `isbn` to `schema:isbn`). The generated schemas
carry the mappings (`x-schema-org`). Finding and checking them needs the
schema.org database, which has no public download yet, so these commands
are shown, not run:

```sh norun
domainforge schema suggest Catalogue.Book
domainforge schema map Catalogue.Book schema:Book --field isbn=schema:isbn --field title=schema:name
```

Without the database `schema suggest` fails with "the schema.org database
is not installed". `schema map` still writes the mapping, and from then on
`validate` warns that it could not check it (this output is from a copy of
the project where the mapping was made):

```text
warning: schema.org mappings were not checked: no schema database is installed
  fix: domainforge db pull
```

The warning is harmless: everything else is checked. [Tutorial
5](05-schema-search-with-an-agent.md) installs the database and maps a
model in full; see also [project-format.md, schema
suggest](../project-format.md#schema-suggest) and
[schema-db.md](../schema-db.md).

## 11. A first generation

The model is enough to generate an API description. `gen all` runs every
enabled target; OpenAPI and JSON Schema are on by default:

```sh
domainforge gen all
```

```text
Generated: 8 new, 0 changed, 0 unchanged, 0 removed.
  + gen/openapi.yaml               +751 -0
  + gen/schemas/Book.json          +38 -0
  + gen/schemas/Copy.json          +24 -0
  + gen/schemas/CopyReturned.json  +24 -0
  + gen/schemas/Loan.json          +44 -0
  + gen/schemas/Member.json        +28 -0
  + gen/schemas/ShelfMark.json     +21 -0
  + gen/.manifest                  +41 -0
```

Every aggregate root gets a collection and an item path. Copy is an entity
and ShelfMark a value object, so they have schemas but no paths of their
own:

```sh
grep '^  /' gen/openapi.yaml
```

```text
  /books:
  /books/{id}:
  /loans:
  /loans/{id}:
  /members:
  /members/{id}:
```

A reference is the referenced object's identity, with an extension naming
what it points at:

```sh
sed -n '/^    Loan:/,/x-domainforge-ref: Lending.Member/p' gen/openapi.yaml
```

```text
    Loan:
      title: Loan
      description: One copy lent to one member.
      type: object
      properties:
        id:
          type: string
          format: uuid
        copy:
          type: string
          format: uuid
          x-domainforge-ref: Catalogue.Copy
        member:
          type: string
          format: uuid
          x-domainforge-ref: Lending.Member
```

Generated files carry no identities or timestamps, so the same model always
generates the same bytes and `gen/` can be committed. Do not edit them:
change the model, or the generator's settings (tutorial 3), instead. The mapping
from model to OpenAPI is in [generation.md, The OpenAPI
mapping](../generation.md#the-openapi-mapping).

## What you learnt

- A project is YAML in git: `domainforge.yaml`, the glossary, the
  requirements, and a directory per bounded context with a file per object.
- The glossary holds the ubiquitous language; forbidden words are flagged.
- Objects have kinds (aggregate, entity, value object, event, service).
  An object's name as a type embeds it, `ref X` points at it by identity,
  and `list T` holds several.
- Unresolved references are errors that do not block a write; `validate`
  lists them and exits 1.
- Every element has a meta URI whose ULID is its identity, so renames keep
  references.
- `export` and `apply` work on the whole model as one document; `apply`
  adds and updates, never deletes, and `--dry-run` shows the diff first.
- `fmt` gives hand-written files identities and the canonical layout.
- `rename` rewrites references; `rm` needs `--yes` and leaves references
  for you to fix.
- `gen all` writes OpenAPI and JSON Schema into `gen/`.

## Next

[Tutorial 2, Behaviour](02-behaviour.md), gives the loan a lifecycle, rules
with test cases and a borrowing flow.
