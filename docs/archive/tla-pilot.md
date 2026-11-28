# The tla target's pilot, and a rejected design

History, moved from [tla.md](../tla.md): kept for the record, not required
reading. What the target does today is in tla.md ([Narrowing's
caps](../tla.md#narrowings-caps), [The over-cap
fallback](../tla.md#the-over-cap-fallback)).

## The pilot

The pilot (issue #59; reduced copies in `internal/gen/testdata/tla/`,
`condo.yaml` and `condo-relocation.yaml`, statute text cut to citations).
`CondominiumProject` as the pilot first wrote it, five rules over one
record, now checks in 10,262 states (`TestTLA_CondoPilot`, and
`tla:check`). `RelocationClaim`, three rules over one record, stays past
the cap: R-008 multiplies incomes (`householdIncomeDollars * 100 <=
pmsaMedianIncomeDollars * 120`) and R-010 subtracts rent from the fee, so
the money fields' classes are wide, and its one group (`isQualifiedTenant`
and `grossFeeDollars` join the rules) still ranges over 8.2 × 10^10
records (from 1.5 × 10^12 as one product): every check of it is a
`tla.check_fail` in `gen check`. That is the measurement the over-cap
fallback waits for; the pilot's split into child entities remains the way
to check it today.

## Rejected: per-field places

Rejected, for the record: per-field places (each field at its own
units) would make every comparison between fields of different scales a
rescaling, hence wide for narrowing; one module scale keeps them
narrowable at the cost of a finer grid for the coarser fields, which their
multiples restore.
