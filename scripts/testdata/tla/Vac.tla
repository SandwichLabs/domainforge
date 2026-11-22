------------------------------- MODULE Vac -------------------------------
(* scripts/tla-check.sh's self-test: x never changes, so Holds holds and   *)
(* Breaks is violated by the initial state. A one-check run of Holds that *)
(* also checks Breaks stops on Breaks, and must not read as "holds".       *)
EXTENDS Naturals
VARIABLE x
Init == x = 0
Next == UNCHANGED x
Spec == Init /\ [][Next]_x
Holds == x = 0
Breaks == x /= 0
==========================================================================
