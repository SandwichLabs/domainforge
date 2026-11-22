---- MODULE FlowSplit ----
EXTENDS S_Split
\* Violated: a failure's compensation moves life and leaves side (each machine's own unknown).
Witness_FailedLifeOnly == ~((pc = "failed") /\ (p_life = "B") /\ (p_side = "A"))
\* Violated: an interruption's compensation does the same.
Witness_InterruptedLifeOnly == ~((pc = "interrupted") /\ (p_life = "B") /\ (p_side = "A"))
\* Holds: one interruption delivers one event, one payload, to o1 and o2.
OnePayload == (pc = "interrupted") => (o1_lifecycle = o2_lifecycle)
====
