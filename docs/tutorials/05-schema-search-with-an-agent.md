# 5. Grounding a model in schema.org

In this tutorial you pin the meaning of a small model's objects and
fields to [schema.org](https://schema.org), the shared vocabulary search
engines and many APIs use: an `Event` object becomes `schema:Event`, its
`startsAt` field `schema:startDate`. You install the schema.org database
and the embedding server that semantic search needs, explore the
vocabulary, choose each object's type and each field's property with
`schema suggest`, write them with `schema map`, mark what has no match as
custom, and see what `validate` and the generated schemas do with the
mappings. Then a coding agent does the same work over MCP, driven by a
small model running on your own machine, and you review its choices.

## Prerequisites

- DomainForge on your `PATH`, and the conventions of these tutorials: see
  [the tutorials' index](README.md). The blocks marked `sh db` need the
  database from section 1.
- For section 1, read access to the DomainForge repository's releases (a
  GitHub token, or `gh` signed in), or a database file someone gives you.
- For semantic search (section 2), llama-server from
  [llama.cpp](https://github.com/ggml-org/llama.cpp); without it every
  search here still works, on keywords only.
- For sections 9 to 13, git, and an agent that speaks MCP. This tutorial
  uses [Crush](https://github.com/charmbracelet/crush) with a local
  model; any MCP client works.

You do not need tutorials 1 to 4: this one stands alone. Every command was
run as shown and every output block is pasted from that run (trimmed
where it says so, with your home directory shown as `/home/you`); scores
from semantic search depend on the embedding server, so yours may differ
in the last digit.

## 1. Install the schema.org database

Searching schema.org and mapping to it need a local copy of the
vocabulary: a SQLite database of every type, property and enumeration of
one schema.org release, with an embedding vector for each. Nothing else in
DomainForge needs it. It is published as an asset of the repository's
`db-v1` release; point `db.url` at the repository and pull it:

```sh norun
domainforge config set db.url github://SandwichLabs/domainforge
domainforge db pull
```

```text
Created /home/you/.config/domainforge/config.yaml with db.url = github://SandwichLabs/domainforge.
downloading the schema.org database (9.4 MB) from github://SandwichLabs/domainforge (release db-v1, schemaorg-30.1-bd4b3e51d810.db.zst)
installed schema.org 30.1 database at /home/you/.local/share/domainforge/db/v1/schemaorg-30.1.db
active: "30.1"
dir: /home/you/.local/share/domainforge/db/v1
installed:
  - built_at: "2026-11-17T14:20:59Z"
    bytes: 14274560
    dims: 768
    model_id: ggml-org/embeddinggemma-2-GGUF:Q8_0
    path: /home/you/.local/share/domainforge/db/v1/schemaorg-30.1.db
    schemaorg_version: "30.1"
```

The repository is private, so the download needs a token that can read
it: DomainForge takes `GH_TOKEN`, then `GITHUB_TOKEN`, then `gh auth
token` when the GitHub CLI is signed in. A 401 or 404 is
`db.unauthorized` (exit 4), with a hint that says which of those to fix
([schema-db.md, From a GitHub
release](../schema-db.md#from-a-github-release)). If someone hands you the
file instead, install it with `domainforge db pull --from
schemaorg-30.1.db`. Either way, `db status` shows what is installed:

```sh db
domainforge db status
```

```text
active: "30.1"
dir: /home/you/.local/share/domainforge/db/v1
installed:
  - built_at: "2026-11-17T14:20:59Z"
    bytes: 14274560
    dims: 768
    model_id: ggml-org/embeddinggemma-2-GGUF:Q8_0
    path: /home/you/.local/share/domainforge/db/v1/schemaorg-30.1.db
    schemaorg_version: "30.1"
```

`model_id` names the embedding model the database's vectors were made
with. Semantic search needs a server running that same model.

## 2. Semantic search: the embedding server

Without an embedding server, search matches words: it finds
`schema:EventVenue` for "event venue", but for "a hall where talks are
held" its first answer is `archiveHeld`, for the word *held*. With one,
DomainForge embeds your query, compares it with every term's stored
vector, and fuses the two rankings
([contract.md, Schema search](../contract.md#schema-search)). DomainForge
links no model runtime: it talks to any OpenAI-compatible embeddings
server. `embed pull` downloads the exact model file the database names
(310 MB) into your data directory, and checks its SHA-256:

```sh norun
domainforge embed pull
```

Then serve it with llama-server, on a port of your choice, and point
DomainForge at it:

```sh norun
llama-server --embeddings -m ~/.local/share/domainforge/models/embeddinggemma-2-Q8_0.gguf --port 8095 &
export DOMAINFORGE_EMBED_URL=http://127.0.0.1:8095/v1
domainforge embed status
```

```text
bytes: 309855456
check: ok
dims: 768
id: ggml-org/embeddinggemma-2-GGUF:Q8_0
installed: true
path: /home/you/.local/share/domainforge/models/embeddinggemma-2-Q8_0.gguf
provider: openai
server: http://127.0.0.1:8095
similarity: 0.9998371
```

`check: ok` is the line that matters. Before trusting a server,
DomainForge embeds three stored terms and compares the vectors with the
database's; a server running another model fails the check, and search
falls back to keywords rather than rank with vectors that do not match.
To keep the setting, `domainforge config set embed.url
http://127.0.0.1:8095/v1` writes it to your user config instead of the
environment.

Without a server, or with one that fails the check, every command here
still works. Searches say `keyword` where they would say `hybrid`, and
warn once:

```text
warning: semantic search is off, showing keyword results: no embedding server is configured (embed.url)
  fix: run an OpenAI-compatible embeddings server and set embed.url, e.g. llama-server --embeddings -m <model> with http://127.0.0.1:8080/v1
```

Keyword results are good when your names are schema.org's words
(`startDate`, `postalCode`) and weaker when they are not (`town` for
`addressLocality`). The `sh db` blocks below run without a server, so
their output is keyword output; the blocks that show semantic results are
marked `sh norun`.

## 3. A model to ground

The model is a society's programme of evening events: the events, the
venues they are held in, a venue's postal address, and members' bookings.
Create the project and write the model as one document:

```sh
mkdir events && cd events
domainforge init Events --namespace org.example.events --quiet
cat > model.yaml <<'EOF'
contexts:
  - name: Programme
    description: The events a society runs, where they happen and who comes.
    objects:
      - name: Event
        kind: aggregate
        description: A talk or workshop the society runs on one evening.
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: title, type: string, required: true}
          - {name: startsAt, type: datetime, required: true}
          - {name: endsAt, type: datetime}
          - {name: venue, type: ref Venue, required: true}
          - {name: capacity, type: integer}
      - name: Venue
        kind: aggregate
        description: A hall or room where events happen.
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: name, type: string, required: true}
          - {name: address, type: Address, required: true}
      - name: Address
        kind: value_object
        description: Where a venue is, as a postal address.
        fields:
          - {name: street, type: string, required: true}
          - {name: town, type: string, required: true}
          - {name: postcode, type: string}
      - name: Booking
        kind: aggregate
        description: A member's place at an event, with the code they show at the door.
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: event, type: ref Event, required: true}
          - {name: bookedAt, type: datetime, required: true}
          - name: places
            type: integer
            required: true
            description: How many seats the booking holds.
          - name: doorCode
            type: string
            description: The short code the door team checks off; internal to the society.
EOF
domainforge apply -f model.yaml --quiet
```

```text
Created the project Events (namespace org.example.events, schema.org 30.1).
Wrote 3 files:
  create  domainforge.yaml   +6 -0
  create  glossary.yaml      +1 -0
  create  requirements.yaml  +1 -0
Created 22 elements, updated 0.
  + context Programme
  + object Programme.Event
  + field Programme.Event.id
  + field Programme.Event.title
  + field Programme.Event.startsAt
  + field Programme.Event.endsAt
  + field Programme.Event.venue
  + field Programme.Event.capacity
  + object Programme.Venue
  + field Programme.Venue.id
  + field Programme.Venue.name
  + field Programme.Venue.address
  + object Programme.Address
  + field Programme.Address.street
  + field Programme.Address.town
  + field Programme.Address.postcode
  + object Programme.Booking
  + field Programme.Booking.id
  + field Programme.Booking.event
  + field Programme.Booking.bookedAt
  + field Programme.Booking.places
  + field Programme.Booking.doorCode
Wrote 5 files:
  create  contexts/programme/context.yaml          +4 -0
  create  contexts/programme/objects/address.yaml  +18 -0
  create  contexts/programme/objects/booking.yaml  +30 -0
  create  contexts/programme/objects/event.yaml    +31 -0
  create  contexts/programme/objects/venue.yaml    +21 -0
```

`init` pinned the project to schema.org 30.1 (`schemaorg_version` in
`domainforge.yaml`): every mapping is checked against that release.
Nothing is mapped yet. A mapping is one `schema:` line in an object's or
field's YAML, and it changes nothing about the model's own checks: it
records what the element means in a vocabulary others share, so a reader
(or a consumer of the generated API) need not guess whether `town` is a
locality or a district.

## 4. Explore schema.org

`schema search` ranks types and properties for a phrase. `--mode keyword`
asks for the keyword search alone, which is what you get without an
embedding server:

```sh db
domainforge schema search "event venue" --mode keyword -n 5
```

```text
ID                              KIND      SCORE  SIGNALS
schema:EventVenue               type      1.000  exact,keyword
schema:MusicVenue               type      0.984  keyword
schema:VenueMap                 member    0.968  keyword
schema:maximumAttendeeCapacity  property  0.953  keyword
schema:event                    property  0.938  keyword
```

`exact` means the query is the term's label. For a description rather
than a name, keywords match stray words, and semantic search matches the
meaning. The same query both ways, with the server from section 2:

```sh norun
domainforge schema search "a hall where talks are held" -n 5 --mode keyword
domainforge schema search "a hall where talks are held" -n 5
```

```text
ID                      KIND      SCORE  SIGNALS
schema:archiveHeld      property  1.000  keyword
schema:CityHall         type      0.984  keyword
schema:CivicStructure   type      0.968  keyword
schema:MeetingRoom      type      0.953  keyword
schema:hasHealthAspect  property  0.938  keyword
ID                      KIND      SCORE  SIGNALS
schema:MeetingRoom      type      0.996  keyword,semantic
schema:CivicStructure   type      0.968  keyword,semantic
schema:Event            type      0.894  semantic
schema:subEvent         property  0.866  semantic
schema:ExhibitionEvent  type      0.853  semantic
```

Semantic search puts rooms and buildings first, then events (talks are
events). Neither list is an answer: a search shows you where to look, and
`schema show` tells you what a term is. `--scope type` or `--scope property` keeps one kind, and `--sub
schema:Place` keeps a type, everything below it and the properties
defined on any of them. `schema show` describes one term: its
description, its parents, and every property it has, grouped by the type
that defines it:

```sh db
domainforge schema show schema:EventReservation
```

```text
schema:EventReservation  (type, core)

A reservation for an event like a concert, sporting event, or lecture.

Note: This type is for information about actual reservations, e.g. in confirmation emails or HTML pages with individual confirmations of reservations. For offers of tickets, use Offer.

Parents: Reservation

From Reservation:
  bookingTime            DateTime
  broker                 Organization, Person
  modifiedTime           DateTime
  priceCurrency          Text
  programMembershipUsed  ProgramMembership
  provider               Organization, Person
  reservationFor         Thing
  reservationId          Text
  reservationStatus      ReservationStatusType
  reservedTicket         Ticket
  totalPrice             Number, PriceSpecification, Text
  underName              Organization, Person

From Thing:
  additionalType             Text, URL
  alternateName              Text
  description                Text, TextObject
  disambiguatingDescription  Text
  identifier                 PropertyValue, Text, URL
  image                      ImageObject, URL
  mainEntityOfPage           CreativeWork, URL
  name                       Text
  owner                      Organization, Person
  potentialAction            Action
  sameAs                     URL
  subjectOf                  CreativeWork, Event
  url                        URL
```

`schema tree` places a term among its ancestors and descendants:

```sh db
domainforge schema tree schema:EventVenue
```

```text
Thing > Place > CivicStructure >
EventVenue  (type)
```

An `EventVenue` is a `Place`, so everything a place has (an `address`, a
`maximumAttendeeCapacity`) is a venue's too. Inheritance matters when you
map fields: a field may take any property of its object's type or of a
supertype.

## 5. Choose each object's type

`schema suggest` is the mapping view: for an unmapped object it ranks
types, searching for the object's name, description and field names
together ([project-format.md, schema
suggest](../project-format.md#schema-suggest)). With the embedding server:

```sh norun
domainforge schema suggest Programme.Event -n 5
domainforge schema suggest Programme.Address -n 8
```

```text
Types for Programme.Event (hybrid):
  schema:Event            0.978
  schema:DanceEvent       0.961
  schema:ScreeningEvent   0.944
  schema:ExhibitionEvent  0.918
  schema:Course           0.915
Types for Programme.Address (hybrid):
  schema:EventVenue       0.999
  schema:MusicVenue       0.955
  schema:GeoCircle        0.934
  schema:Event            0.894
  schema:VirtualLocation  0.880
  schema:PostalAddress    0.872
  schema:GeoCoordinates   0.840
  schema:ServiceChannel   0.828
```

The first list is right: an evening talk is an `Event`, and none of the
narrower types (`DanceEvent`, `ScreeningEvent`) says more about it. The
second is the lesson of this section. `Address`'s description says
"where a venue is", and the words *venue* and *where* pull venues and
places to the top; the type it is, `PostalAddress`, comes sixth. The
scores rank candidates, they do not choose: read the labels, `schema
show` the one you mean, and pick. `schema suggest --all` gives the same
list for every unmapped object at once.

Map each object to its type. Map the objects other objects hold first
(`Address` before `Venue`, `Venue` before `Event`): when a field holds a
mapped object, a property whose values take that object's type scores
higher, so the field suggestions in the next section come out better.

```sh db
domainforge schema map Programme.Address schema:PostalAddress
domainforge schema map Programme.Venue schema:EventVenue
domainforge schema map Programme.Event schema:Event
domainforge schema map Programme.Booking schema:EventReservation
```

```text
Updated object Programme.Address.
Wrote 1 file:
  update  contexts/programme/objects/address.yaml  +1 -0
Updated object Programme.Venue.
Wrote 1 file:
  update  contexts/programme/objects/venue.yaml  +1 -0
Updated object Programme.Event.
Wrote 1 file:
  update  contexts/programme/objects/event.yaml  +1 -0
Updated object Programme.Booking.
Wrote 1 file:
  update  contexts/programme/objects/booking.yaml  +1 -0
```

## 6. Choose each field's property

For a mapped object, `schema suggest` scores every property of its type,
its own and inherited, against each field: a lexical part (the field's
name and description against the property's label and description), a
semantic part when the server runs, and a bonus when the property's values
take what the field holds (its type, or the mapped type of the object it
holds). `next` proposes a field only when its best candidate scores 0.6
or more, and never an identity field:

```sh norun
domainforge schema suggest Programme.Event
domainforge schema suggest Programme.Booking
```

```text
Programme.Event as schema:Event (hybrid):
  id        uuid         schema:identifier 0.84
  title     string       schema:name 0.59, schema:description 0.57, schema:typicalAgeRange 0.53
  startsAt  datetime     schema:startDate 1.00, schema:previousStartDate 0.71, schema:doorTime 0.57
  endsAt    datetime     schema:endDate 0.96, schema:doorTime 0.52, schema:previousStartDate 0.50
  venue     ref Venue    schema:location 0.54, schema:maximumAttendeeCapacity 0.53, schema:attendee 0.50
  capacity  integer      schema:maximumAttendeeCapacity 0.82, schema:remainingAttendeeCapacity 0.82, schema:maximumVirtualAttendeeCapacity 0.77
Programme.Booking as schema:EventReservation (hybrid):
  id        uuid         schema:reservationId 0.93, schema:identifier 0.84
  event     ref Event    schema:subjectOf 0.88, schema:reservationFor 0.51, schema:underName 0.44
  bookedAt  datetime     schema:bookingTime 0.63, schema:modifiedTime 0.51, schema:reservationFor 0.47
  places    integer      schema:underName 0.44, schema:reservationFor 0.44, schema:totalPrice 0.43
  doorCode  string       schema:disambiguatingDescription 0.49, schema:reservationId 0.47, schema:name 0.46
```

Most first candidates are right: `startDate`, `endDate`,
`maximumAttendeeCapacity`, `bookingTime`, `reservationId`. Three rows
need you:

- **`venue`**: `location` and `maximumAttendeeCapacity` are a hundredth
  apart. Only one of them holds a place; `location` is the field's
  meaning. (The bonus counts only a type named in the property's values:
  `location` takes a `Place`, and `EventVenue` is a kind of place, not
  `Place` itself, so it earned nothing.)
- **`event`**: `subjectOf` scores 0.88 because its values include `Event`
  exactly, and its description ("a CreativeWork or Event about this
  Thing") shares the word. But every schema.org type has `subjectOf`: it
  says the booking is *about* an event. The booking is *for* one:
  `reservationFor`, whose values are any `Thing`, so it earns no bonus.
  `next` would map `subjectOf`; that is why `next` is a proposal, not a
  review.
- **`places`** and **`doorCode`**: nothing fits. `partySize`, the
  property you might look for, is defined on `FoodEstablishmentReservation`
  and `TaxiReservation`, not on `EventReservation`, and the door code is
  the society's own. These stay unmapped, on purpose.

`schema map` takes an object's type and its fields' properties in one
write (`--field FIELD=PROPERTY`, repeated; all or none). Dry run it
first: it shows the diff and writes nothing.

```sh db
domainforge schema map Programme.Booking schema:EventReservation --field event=schema:reservationFor --field bookedAt=schema:bookingTime --field id=schema:reservationId --dry-run
```

```text
Would update object Programme.Booking.
Would write 1 file:
  update  contexts/programme/objects/booking.yaml  +3 -0

--- a/contexts/programme/objects/booking.yaml
+++ b/contexts/programme/objects/booking.yaml
@@ -6,12 +6,15 @@
   - name: id
     type: uuid
     identity: true
+    schema: schema:reservationId
   - name: event
     type: ref Event
     required: true
+    schema: schema:reservationFor
   - name: bookedAt
     type: datetime
     required: true
+    schema: schema:bookingTime
   - name: places
     type: integer
     required: true
```

The type line is unchanged, so only the three fields move. Write it, and
the other three objects' fields the same way:

```sh db
domainforge schema map Programme.Booking schema:EventReservation --field event=schema:reservationFor --field bookedAt=schema:bookingTime --field id=schema:reservationId --quiet
domainforge schema map Programme.Event schema:Event --field title=schema:name --field startsAt=schema:startDate --field endsAt=schema:endDate --field venue=schema:location --field capacity=schema:maximumAttendeeCapacity --quiet
domainforge schema map Programme.Venue schema:EventVenue --field name=schema:name --field address=schema:address --quiet
domainforge schema map Programme.Address schema:PostalAddress --field street=schema:streetAddress --field town=schema:addressLocality --field postcode=schema:postalCode --quiet
```

```text
Updated object Programme.Booking.
Wrote 1 file:
  update  contexts/programme/objects/booking.yaml  +3 -0
Updated object Programme.Event.
Wrote 1 file:
  update  contexts/programme/objects/event.yaml  +5 -0
Updated object Programme.Venue.
Wrote 1 file:
  update  contexts/programme/objects/venue.yaml  +2 -0
Updated object Programme.Address.
Wrote 1 file:
  update  contexts/programme/objects/address.yaml  +3 -0
```

`Event.id` and `Venue.id` stay unmapped: they are the society's own keys,
and `schema:identifier` would claim they mean something outside it. A
booking's `id` is different: it is the reference a member quotes, which
is what `reservationId` means.

A field you have decided has no schema.org property is *custom*. Marking
it says the gap is deliberate, so `schema suggest --all` stops listing it
and a reviewer knows it was looked at:

```sh db
domainforge schema unmap Programme.Booking.places --custom
domainforge schema unmap Programme.Booking.doorCode --custom
domainforge schema suggest --all
```

```text
Updated field Programme.Booking.places.
Wrote 1 file:
  update  contexts/programme/objects/booking.yaml  +1 -0
Updated field Programme.Booking.doorCode.
Wrote 1 file:
  update  contexts/programme/objects/booking.yaml  +1 -0
warning: semantic matching is off, scoring by name only: no embedding server is configured (embed.url)
  fix: run an OpenAI-compatible embeddings server and set embed.url, e.g. llama-server --embeddings -m <model> with http://127.0.0.1:8080/v1
Suggestions for every object (keyword, 2 rows):
  Programme.Event.id  as schema:Event       schema:identifier 0.61
  Programme.Venue.id  as schema:EventVenue  schema:identifier 0.61
```

What is left is the two `id` fields you chose to leave. Mark them custom
too if you want the list empty.

## 7. What validate checks

Once a model has mappings, `validate` checks each one against the
database: a term the pinned release does not have is
`model.schema_unknown` (an error), and a field's property that is not
defined on its object's type or any supertype is `schema.out_of_domain`
(a warning). `schema map` checks the term before it writes, so a typo
never reaches the files:

```sh db
domainforge schema map Programme.Event.title schema:eventTitle   # exit 3
```

```text
error: schema:eventTitle is not in the schema.org database
  fix: domainforge schema search "eventTitle"
```

A real property on the wrong type gets through `schema map`, since the
term exists, and `validate` catches it. `headline` belongs to creative
works, not events:

```sh db
domainforge schema map Programme.Event.title schema:headline --quiet
domainforge validate
```

```text
Updated field Programme.Event.title.
Wrote 1 file:
  update  contexts/programme/objects/event.yaml  +1 -1
info: the aggregate Booking is not in the glossary
  at:  contexts/programme/objects/booking.yaml:1 (Booking)
  … and 2 more glossary.missing_term (--verbose lists them)
warning: Event.title is mapped to schema:headline, which schema.org defines on schema:CreativeWork, not on schema:Event or its supertypes
  at:  contexts/programme/objects/event.yaml:9 (Event.title)
  fix: domainforge schema suggest Programme.Event
OK: 8 files checked, 1 warning, 3 info.
```

Put it back:

```sh db
domainforge schema map Programme.Event.title schema:name --quiet
domainforge validate
```

```text
Updated field Programme.Event.title.
Wrote 1 file:
  update  contexts/programme/objects/event.yaml  +1 -1
info: the aggregate Booking is not in the glossary
  at:  contexts/programme/objects/booking.yaml:1 (Booking)
  … and 2 more glossary.missing_term (--verbose lists them)
OK: 8 files checked, 0 warnings, 3 info.
```

Without a database, `validate` cannot check mappings and says so once
(`model.schema_unchecked`, a warning); everything else is checked as
usual. So CI can validate a mapped model without the database, and the
check that matters runs where the database is installed.

## 8. What the mappings put into the generated output

The generators carry each mapping as `x-schema-org`, the term's IRI, on
the object's JSON Schema and on each mapped property, and the same in the
OpenAPI description's component schemas
([generation.md](../generation.md#the-json-schema-mapping)):

```sh db
domainforge gen all --quiet
cat gen/schemas/Booking.json
grep -n -m 4 "x-schema-org" gen/openapi.yaml
```

```text
Generated: 6 new, 0 changed, 0 unchanged, 0 removed.
  + gen/openapi.yaml          +777 -0
  + gen/schemas/Address.json  +28 -0
  + gen/schemas/Booking.json  +42 -0
  + gen/schemas/Event.json    +46 -0
  + gen/schemas/Venue.json    +29 -0
  + gen/.manifest             +31 -0
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://events.example.org/schemas/Booking.json",
  "$comment": "Generated by DomainForge from the model df://org.example.events. Do not edit: change the model and run `domainforge gen jsonschema`.",
  "title": "Booking",
  "description": "A member's place at an event, with the code they show at the door.",
  "type": "object",
  "x-schema-org": "https://schema.org/EventReservation",
  "properties": {
    "id": {
      "type": "string",
      "format": "uuid",
      "x-schema-org": "https://schema.org/reservationId"
    },
    "event": {
      "type": "string",
      "format": "uuid",
      "x-domainforge-ref": "Programme.Event",
      "x-schema-org": "https://schema.org/reservationFor"
    },
    "bookedAt": {
      "type": "string",
      "format": "date-time",
      "x-schema-org": "https://schema.org/bookingTime"
    },
    "places": {
      "description": "How many seats the booking holds.",
      "type": "integer"
    },
    "doorCode": {
      "description": "The short code the door team checks off; internal to the society.",
      "type": "string"
    }
  },
  "required": [
    "id",
    "event",
    "bookedAt",
    "places"
  ],
  "additionalProperties": false
}
424:      x-schema-org: "https://schema.org/PostalAddress"
428:          x-schema-org: "https://schema.org/streetAddress"
431:          x-schema-org: "https://schema.org/addressLocality"
434:          x-schema-org: "https://schema.org/postalCode"
```

`x-` keywords are annotations: validators ignore them, so a mapping never
rejects a payload. Custom fields carry nothing. A consumer that knows
schema.org can read `reservationFor` and know what `event` holds without
the model; a tool that writes JSON-LD can use the IRIs as they are.

## 9. Set up a coding agent

Choosing mappings is reading and judging, which an agent can do: it
reads the candidates, checks a term with `schema_show`, and writes with
`schema_map`, while DomainForge checks each term and `validate` checks
the result. To watch it do what you just did by hand, give it the same
model unmapped, in a project of its own beside `events`, generated as a
project that commits `gen/` would be. `git add` marks the starting point,
so `git diff` and `gen diff` show exactly what the agent changes:

```sh
cd ..
mkdir events-agent && cd events-agent
git init -q
domainforge init Events --namespace org.example.events --quiet | sed -n 1p
domainforge apply -f ../events/model.yaml --quiet | sed -n 1p
domainforge gen all --quiet | sed -n 1p
git add -A
```

```text
Created the project Events (namespace org.example.events, schema.org 30.1).
Created 22 elements, updated 0.
Generated: 6 new, 0 changed, 0 unchanged, 0 removed.
```

`agent init` writes the guidance an agent reads into `AGENTS.md`, with a
section on grounding in schema.org (the loop of sections 5 and 6, the MCP
arguments for each step, and what to check before trusting a score), and
`--skill` also writes it as a Claude Code skill
([contract.md, Agents](../contract.md#agents)). Most agents read
`AGENTS.md` by themselves; Crush and Claude Code also load the skill.
After the files, it prints the snippets that connect an MCP client,
which [tutorial 4, section 8](04-existing-codebase.md#8-work-with-a-coding-agent)
showed in full; here, the head of it:

```sh
domainforge agent init --skill --quiet | sed -n 1,3p
```

```text
Wrote 2 files:
  create  .claude/skills/domainforge/SKILL.md  +132 -0
  create  AGENTS.md                            +129 -0
```

`domainforge mcp` serves DomainForge's operations to the agent as MCP
tools. Grounding uses these: `model_get` reads the model,
`schema_suggest`, `schema_search` and `schema_show` explore,
`schema_map` and `schema_unmap` write (each takes `dry_run`), and
`validate` checks; `model_apply` adds new objects with their mappings
already on them. The server needs the database, and the embedding
server's URL in its environment if you want semantic ranking.

Register it with your client. For Claude Code, `claude mcp add` with the
snippet `agent init` printed. For Crush, a `.crush.json` in the project:

```sh norun
claude mcp add domainforge -e DOMAINFORGE_EMBED_URL=http://127.0.0.1:8095/v1 -- domainforge mcp
cat > .crush.json <<'EOF'
{
  "mcp": {
    "domainforge": {
      "type": "stdio",
      "command": "domainforge",
      "args": ["mcp"],
      "env": {"DOMAINFORGE_EMBED_URL": "http://127.0.0.1:8095/v1"}
    }
  }
}
EOF
```

## 10. A worked session with a small local model

The session below ran [Crush](https://github.com/charmbracelet/crush)
non-interactively against a local model, Qwen3.8 27B (the 4-bit
`UD-Q4_K_XL` quantisation) on llama-server, with the embedding server
from section 2 on port 8095. A model that size runs on one workstation,
slowly: each step takes it tens of seconds. It is small enough to be
cheap, and small enough to show where it needs help.

Give it one object per request, held objects first, as you did by hand.
Each request is a fresh session, so the model reads only that object's
candidates:

```sh norun
for o in Address Venue Event Booking; do
  crush run -q "Ground the object Programme.$o in schema.org with the domainforge MCP tools: pick its type, then a property for each of its fields, or mark a field custom when nothing fits. Dry run each write first, then write it, then run validate."
done
```

Here is the Booking request's session, trimmed: each tool call as the
model made it, a summary of what the result told it, and the model's own
words between them, indented. (Before these, it read the skill `agent
init` wrote.)

```text
model_get {}
  -> the model: Booking's fields; Address, Venue and Event already mapped
schema_suggest {"object": "Programme.Booking"}
  -> types: schema:EventReservation, schema:Event, schema:ExhibitionEvent, ...
schema_show {"id": "schema:EventReservation"}
  -> "A reservation for an event like a concert, sporting event, or lecture."

    `EventReservation` is the natural pick. Scoring its fields against it:

schema_suggest {"object": "Programme.Booking", "type": "schema:EventReservation"}
  -> event: subjectOf 0.88, reservationFor 0.51, ...; places: underName 0.44, ...

    Picking: `EventReservation`, with `id→identifier` (matching Event/Venue),
    `event→reservationFor`, `bookedAt→bookingTime`; `places` and `doorCode`
    have no honest fit (doorCode is internal by definition) so they go
    custom. Dry run:

schema_map {"target": "Programme.Booking", "term": "schema:EventReservation",
            "field": ["id=identifier", "event=reservationFor", "bookedAt=bookingTime"],
            "dry_run": true}
  -> the diff: four schema: lines in booking.yaml, no problems

    Diff is clean. Marking the two custom fields (dry run):

schema_unmap {"target": "Programme.Booking.places", "custom": true, "dry_run": true}
schema_unmap {"target": "Programme.Booking.doorCode", "custom": true, "dry_run": true}

    Writing for real:

schema_map {"term": "schema:EventReservation", "target": "Programme.Booking",
            "field": ["id=identifier", "event=reservationFor", "bookedAt=bookingTime"]}
schema_unmap {"target": "Programme.Booking.places", "custom": true}
schema_unmap {"target": "Programme.Booking.doorCode", "custom": true}
validate {}
  -> ok: 0 errors, 0 warnings, 3 info

    Done. `Programme.Booking` → `schema:EventReservation` (dry-run each
    write, then wrote):

    | Field    | Mapping |
    |---|---|
    | id       | `schema:identifier` |
    | event    | `schema:reservationFor` (not the top-scored `subjectOf`; the range and meaning fit) |
    | bookedAt | `schema:bookingTime` |
    | places   | custom (no seat-count property on Reservation) |
    | doorCode | custom (internal code) |
```

It passed over the top-scored `subjectOf` for the reason section 6 gave,
and found no property for `places` without being told there is none. It
wrote property names without the `schema:` prefix (`identifier`): the
tools accept both, and the files always get the prefixed form.

## 11. Reviewing the agent's choices

The agent's writes are ordinary edits to the project's YAML, so review
them as you would a colleague's. Every one went through `schema_map` or
`schema_unmap`, which check that the term exists before writing; what is
left to check is whether each one means what the field means.

```sh norun
git diff --stat
git diff contexts/programme/objects/booking.yaml
```

```text
 contexts/programme/objects/address.yaml | 4 ++++
 contexts/programme/objects/booking.yaml | 6 ++++++
 contexts/programme/objects/event.yaml   | 7 +++++++
 contexts/programme/objects/venue.yaml   | 4 ++++
 4 files changed, 21 insertions(+)
diff --git a/contexts/programme/objects/booking.yaml b/contexts/programme/objects/booking.yaml
index b667736..77d98e6 100644
--- a/contexts/programme/objects/booking.yaml
+++ b/contexts/programme/objects/booking.yaml
@@ -1,23 +1,29 @@
 name: Booking
 kind: aggregate
 description: A member's place at an event, with the code they show at the door.
+schema: schema:EventReservation
 fields:
   - name: id
     type: uuid
     identity: true
+    schema: schema:identifier
   - name: event
     type: ref Event
     required: true
+    schema: schema:reservationFor
   - name: bookedAt
     type: datetime
     required: true
+    schema: schema:bookingTime
   - name: places
     type: integer
     required: true
     description: How many seats the booking holds.
+    custom: true
   - name: doorCode
     type: string
     description: The short code the door team checks off; internal to the society.
+    custom: true
 meta: # written by DomainForge; do not edit
   uri: df://org.example.events/programme/Booking#01M8HT6D5AVYYFR0F1G8WRAWKF
   fields:
```

Twenty-one lines, one per decision. Read each against the questions of
section 6: is it the field's meaning, do its values take what the field
holds, is it defined on the type? Here every one passes. The one you
might change is a judgement the agent made differently from you: it
mapped every `id` to `schema:identifier`, where section 6 left the
society's own keys unmapped and gave the booking `reservationId`. Both
are defensible. To keep yours, `domainforge schema map
Programme.Booking.id schema:reservationId`, `domainforge schema unmap
Programme.Event.id` and `domainforge schema unmap Programme.Venue.id`
change them.

Then the checks that catch what reading misses:

```sh norun
domainforge schema suggest --all
domainforge validate
```

```text
Suggestions for every object (keyword, 0 rows):
info: the aggregate Booking is not in the glossary
  at:  contexts/programme/objects/booking.yaml:1 (Booking)
  … and 2 more glossary.missing_term (--verbose lists them)
OK: 8 files checked, 0 warnings, 3 info.
```

No rows means every object is mapped and every field is mapped or
custom; no warnings means every term is in schema.org 30.1 and every
property is defined on its object's type.

Last, what the change does to the output. `gen diff` (MCP: `generate`)
compares what generating would write with the committed `gen/`, as
diffs; here, the head of it:

```sh norun
domainforge gen diff
```

```text
Would generate: 0 new, 6 changed, 0 unchanged, 0 removed.
  ~ gen/openapi.yaml          +40 -0
  ~ gen/schemas/Address.json  +7 -3
  ~ gen/schemas/Booking.json  +7 -3
  ~ gen/schemas/Event.json    +13 -6
  ~ gen/schemas/Venue.json    +7 -3
  ~ gen/.manifest             +5 -5

--- a/gen/openapi.yaml
+++ b/gen/openapi.yaml
@@ -421,13 +421,17 @@
       title: Address
       description: Where a venue is, as a postal address.
       type: object
+      x-schema-org: "https://schema.org/PostalAddress"
       properties:
         street:
           type: string
+          x-schema-org: "https://schema.org/streetAddress"
         town:
           type: string
+          x-schema-org: "https://schema.org/addressLocality"
         postcode:
           type: string
+          x-schema-org: "https://schema.org/postalCode"
```

Every line added to the schemas is an `x-schema-org` annotation (the `-`
lines in the JSON Schemas are commas moving; `gen/.manifest` records the
files' new hashes), and nothing else in the API changed: a
mapping documents, it never changes what a payload may hold. `gen all`
writes it when you are satisfied. A wrong write is undone like any edit:
`git checkout -- contexts/`, or `schema unmap` for one mapping.

## 12. A new object, grounded as it is added

New objects can arrive with their mappings already on them, through
`model_apply`, which takes the apply document as a string:

```sh norun
crush run -q "Add an aggregate Programme.Speaker to the DomainForge model: a person who gives talks, with a name, an email address, a short biography and a website. Ground it in schema.org as you add it: find its type and its fields' properties with the domainforge tools, then add it with model_apply, dry run first, then validate."
```

This one took the model past one turn (`timeout 170`, just under three
minutes), so it ran as two
(`crush run -C "Continue where you left off."` continues the session).
Trimmed as before:

```text
model_get {}
db_status {}
schema_search {"query": "a person who gives talks at events", "scope": "type", "for": "Programme.Speaker"}
  -> error model.not_found: Programme.Speaker is not in this project
schema_search {"query": "a person who gives talks at events", "scope": "type"}
  -> schema:Event, schema:PublicationEvent, schema:OnDemandEvent, ...
schema_search {"query": "speaker, a person who presents a talk", "scope": "type"}
  -> schema:CommunicateAction, schema:SpeakableSpecification, ...
schema_show {"id": "schema:Person"}
  -> "A person (alive, dead, undead, or fictional)." and its properties
model_apply {"dry_run": true, "document": "<below>"}
  -> ok; info apply.not_in_document for the four objects it left out

    Dry run is clean. Writing now, then validating.

model_apply {"dry_run": false, "document": "<the same>"}
validate {}
  -> ok: 0 errors, 0 warnings

    Done. `Programme.Speaker` added and grounded:
    - Type: `schema:Person` (found via `schema_search`; `Person` has
      `performerIn: Event` and the right range for a talker)
    - Fields: `name` → `schema:name`, `email` → `schema:email`, `bio` →
      `schema:description`, `website` → `schema:url`; `id` marked custom
      (internal UUID)
```

The document it applied:

```yaml
contexts:
  - name: Programme
    objects:
      - name: Speaker
        kind: aggregate
        description: A person who gives talks at the society's events.
        schema: schema:Person
        fields:
          - {name: id, type: uuid, identity: true, custom: true}
          - {name: name, type: string, required: true, schema: schema:name}
          - {name: email, type: email, required: true, schema: schema:email}
          - {name: bio, type: text, schema: schema:description}
          - {name: website, type: uri, schema: schema:url}
```

Neither search found `Person`: "a person who gives talks" is about talks
as much as people, and both rankings followed the talks. The model knew
the type it wanted and confirmed it with `schema_show` instead. `schema
suggest` cannot help here, since it scores objects already in the model;
the guidance says so, and says to search and show instead, which is what
it did (its first search named the object in `for` and was refused for
the same reason). The `apply.not_in_document` infos are `apply` noting
that the patch leaves the other objects out, and keeps them.

Review it as before. A new object is a new file, which `git diff` does
not show until it is added; `git status` does:

```sh norun
git status --short contexts/
domainforge validate
```

```text
?? contexts/programme/objects/speaker.yaml
info: the aggregate Booking is not in the glossary
  at:  contexts/programme/objects/booking.yaml:1 (Booking)
  … and 3 more glossary.missing_term (--verbose lists them)
OK: 9 files checked, 0 warnings, 4 info.
```

(This ran after section 11's changes were added with `git add -A`, so
only the new file shows.) Read `speaker.yaml` as you read the diff: `bio` as
`description` and `website` as `url` are the properties a person's page
would use.

## 13. How often it worked, and what a small model needs

Each request ran several times, each time from the unmapped model with no
memory of the last. "Right" means every mapping is one a reviewer would
keep and `validate` passes; an `id` mapped to `schema:identifier` or
marked custom both count. Each turn had just under three minutes
(`timeout 170`, 170 seconds), and a request that ran past one continued in
the same session, for at most four turns. The first and third rows were
measured again after the MCP server began sending its instructions (the
loop, the grounding steps and a compact apply document) and its tool list
was cut from 149 KB to 86 KB; the other two rows are from before that,
with the same guidance from `agent init`.

| Request | Runs | Right | Tool calls per run (with reading the skill) | What went wrong |
|---|---|---|---|---|
| One object per request, four requests (above) | 3 | 3 | 33 to 38 for the four | nothing: every write came after its dry run; in each run one request needed a second turn |
| Add `Speaker` with `model_apply` | 3 | 2 | 8 to 10 | once it marked `website` custom, judging that `schema:url` does not mean a person's own site |
| The whole model in one request | 2 | 1 | 22 to 25 | once the four turns ran out with every type and most fields written but the identity fields, `places` and `doorCode` neither mapped nor marked custom (their dry runs done, the writes not), and its first write skipped its dry run |
| "Find the best schema.org type for Programme.Booking and map it. Use a dry run first." | 3 | 3 chose `EventReservation`, dry run first; 2 wrote it in one turn | 5 to 10 | it went on to map the fields too, as the guidance describes, and once ran out of its turn after the dry run |

What a model this size needs, from those runs:

- **One object per request.** Asked for the whole model at once, it
  chose well but needed all four turns: once it finished, once it ran out
  with the custom fields still to write. One object per request finished
  in one or two turns each, and the candidate lists it reads stay
  short.
- **The held objects first.** Mapping `Address` before `Venue` and
  `Venue` before `Event` means each object's field suggestions already
  know what its fields hold.
- **The guidance `agent init` writes.** It read the skill in most
  sessions, and every grounding run made after the guidance gained its
  schema.org section followed its loop: `schema_suggest`,
  then `schema_map` with `field` and `dry_run: true`, then `validate`. It also follows the
  guidance's view of identity fields, which is why some runs left the
  `id` fields custom.
- **A review.** It did not take the top-scored `subjectOf` in any run,
  because it read the candidates; a model that takes the first one
  would. It skipped a
  dry run once in about thirty writes. Neither is a reason not to use it,
  and both are why section 11 exists.

## What you learnt

- The schema.org database comes from the repository's `db-v1` release
  (`config set db.url github://…`, `db pull`), or from a file with `db
  pull --from`; semantic search needs an embedding server running the
  database's model, checked by `embed status`, and falls back to keywords
  without one.
- `schema search`, `show` and `tree` explore the vocabulary; `schema
  suggest` ranks types for an object and properties for each field.
- Map objects first, the held ones before their holders, then their
  fields in one `schema map … --field` write, dry run first; a field with
  no match is `custom`.
- Scores rank, they do not choose: read the candidates, and check that a
  property's values take what the field holds.
- `validate` checks every mapping against the pinned release
  (`model.schema_unknown`, `schema.out_of_domain`), and the generated
  schemas carry the mappings as `x-schema-org`.
- An agent does the same loop over MCP with `schema_suggest`,
  `schema_map` and `validate`; give a small model one object at a time,
  and review its writes as you would yours.

## Next

- [Tutorial 1](01-first-model.md) builds a model from nothing, and
  [tutorial 4](04-existing-codebase.md) adds one to a codebase that
  exists, with an agent writing it.
- [project-format.md, schema
  suggest](../project-format.md#schema-suggest) has the scoring in full,
  and [schema-db.md](../schema-db.md) the database, the embedding server
  and their configuration.
