# What changed in the tla fixtures

History, moved from [tla.md](../tla.md#what-changed-in-the-fixtures): kept for the
record, not required reading.

What changed in the fixtures (`scripts/tla-expect.txt`; TLC and the Go
checker agreeing):

- **checkout** (`Money.amount` has `scale: 2`): R-001 is exact, so
  `Money.amount` is back in the rules module's record, R-001 joins R-002's
  group, `Part_None` is gone and the module has no unknowns: `TypeOK`
  holds over 15,996 states (from 15), `Satisfiable_R001`, `_R002` and the
  module's own `Satisfiable_All` are reached at depth 1, trustworthy (`gen
  check`: 28 checks, 17 reached, as before). The machine and flow modules
  are unchanged. With `decimal_scale` off, every checkout guard and rule
  translates now (no `gen.tla_untranslated`).
- **hostile**: R-045 and R-046 read `decimal(level) == d` (equality across
  types no longer type-checks), verdicts and counts unchanged; its
  decimals are undeclared, so the rest is as before (loose).
- **differential**: the new rows above.
- **plain pins**: checkout's plain rules module re-pinned (the
  translation changed); Oracle 2 still compares verdicts.
- **condo, effects, spec/**: unchanged (integers; no decimals; `number`
  fields only). **condo-relocation**: the over-cap fallback (above).
