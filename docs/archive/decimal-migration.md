# Migration to exact decimals

History, moved from [project-behaviour.md](../project-behaviour.md#migration-to-exact-decimals): kept for the
record, not required reading.

The semantics change is deliberate, with this note; there
is no legacy-double setting.

- **Results that can change**: a rule, guard or effect that computes with
  decimals and compares for equality, or near a threshold, now gets the
  exact answer (`price * 3 == 0.3` with a price of `0.1` becomes true; a
  sum of cents equals its total). A tolerance (`math.abs(a - b) < 0.0001`)
  still works.
- **Expressions that stop type-checking** (`rule.type_error` for a rule
  or a guard, `machine.effect_type` for an effect: semantic errors, so writes
  go ahead; the message names the rewrite): equality between a decimal and
  a double or an int (`double(level) == d` becomes `decimal(level) == d`;
  `d in [1, 2]` becomes `d in [1.0, 2.0]`), and `/` or `%` with a decimal
  operand, a literal-only one beside a decimal included (`d > 2.0 / 3.0`:
  `decimals.divide(2, 3, 4)`). Nothing in `spec/`, the checkout example or
  the templates does either (checked by a grep of their expressions);
  hostile's R-045 and R-046 did (`double(level) == d`) and are rewritten.
- **A run-time error where there was a value**: a decimal under `dyn`
  compared with a double (above). A decimal field set past its scale by an
  effect now stops the event.
- **Expectations that changed, with their reason**: the type error message
  says `decimal` where it said `double` (`behaviour_rule_add_type_error`,
  `behaviour_rule_report_type_error`); simulations write decimals as
  strings (`behaviour_flow_simulate*`, `behaviour_machine_simulate*`, core's
  `TestWith_Ops`, `TestFlowSimulate_EffectsAndInstances`); `Money.amount`'s
  `scale: 2` changes the example's schemas (the pattern), its export, its
  file lines and the generation diffs that show them (`project_export*`,
  `project_delete_dry_run`, `project_validate_errors`, `gen_targets`,
  `gen_trace_file`, `check_gen_diff_stale`, `crud_object_mv_dry_run`,
  `crud_object_rm_needs_yes`, `project_edit_namespace_dry_run`, the TUI's
  `generate_blocked` frame); the tla target's checkout rules module is
  exact and trustworthy (`check_gen_check`, tla.md, *What changed in the
  fixtures*, as measured); the differential rows `d + 0.1 == 0.3` and `d *
  3.0 == 0.6` (`d` at scale 1, 0.2) flip from false to true in CEL and are
  exact in TLA+, the `double(n) == d` rows are `decimal(n) == d`, and the
  rules-domain fuzzer's corpus and seeds (`decimal(level) == d`) ran
  unchanged otherwise; `TestFieldExprType` (`decimal` is its own kind,
  `date` a midnight); payloads hold `decimal.Decimal`, not `float64`
  (`TestBehaviour_SavesAndLoadsBack`, `TestBehaviour_PayloadsReadStrictly`).
