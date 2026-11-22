----------------------------- MODULE PageSwitch -----------------------------
(***************************************************************************)
(* The browser's session switch, between the page (web/session.js,         *)
(* web/app.js, web/projects.js) and its worker (web/worker.js). The worker *)
(* handles requests one at a time in arrival order (worker.js:907-926) and *)
(* refuses a run or export sent for another project than the one open     *)
(* when its turn comes (expect, worker.js:85-86, 430, 468); replies and    *)
(* statuses reach the page in the order they are posted. Two things are    *)
(* not requests: the wait() callback (worker.js:200-251), which closes a   *)
(* read-only tab's project another tab removed and posts the status while  *)
(* a request is part way (a run awaits its OPFS reads), and the page's own *)
(* switch (open), which the page sends only when no switch or write is in  *)
(* flight (projects.js switching(), 115-120).                              *)
(*                                                                         *)
(* A snapshot load (loadOnce, session.js:240) sends export with expect,   *)
(* then applies its reply. Guard: loadOnce drops a reply when the open     *)
(* project changed or the session reset while it waited (V1, session.js:  *)
(* 264; reset bumps S.gen, 549).                                           *)
(***************************************************************************)
EXTENDS Naturals, Sequences

CONSTANTS Projects, MaxLoads, MaxOpens, Guard

None == ""
Idle == [active |-> FALSE, expect |-> None, on |-> None]

VARIABLES
    pproj,   \* page.project
    loading, \* the load in flight: the project it was sent for, or None
    snap,    \* the project whose snapshot the page shows (None: none)
    wq,      \* requests the worker has yet to take
    wproj,   \* the worker's state.project
    run,     \* the run in flight in the worker: [active, expect, on]
    toPage,  \* replies and statuses on their way to the page, in order
    switching, \* a page switch (open) in flight
    g

vars == <<pproj, loading, snap, wq, wproj, run, toPage, switching, g>>

Init ==
    /\ pproj = "p" /\ wproj = "p"
    /\ loading = None /\ snap = "p"
    /\ wq = <<>> /\ run = Idle /\ toPage = <<>> /\ switching = FALSE
    /\ g = [loads |-> 0, opens |-> 0, closed |-> FALSE, bad |-> FALSE, dropped |-> FALSE]

\* The page reloads its snapshot (a ping, the lock, a write's reload).
Reload ==
    /\ loading = None /\ pproj # None /\ g.loads < MaxLoads
    /\ loading' = pproj
    /\ wq' = Append(wq, [type |-> "run", expect |-> pproj, to |-> None])
    /\ g' = [g EXCEPT !.loads = @ + 1]
    /\ UNCHANGED <<pproj, snap, wproj, run, toPage, switching>>

\* The page opens a project (the switch): only with no switch in flight.
Open(q) ==
    /\ ~switching /\ g.opens < MaxOpens
    /\ switching' = TRUE
    /\ wq' = Append(wq, [type |-> "open", expect |-> None, to |-> q])
    /\ g' = [g EXCEPT !.opens = @ + 1]
    /\ UNCHANGED <<pproj, loading, snap, wproj, run, toPage>>

\* The worker takes its next request (none in flight).
Take ==
    /\ ~run.active /\ wq # <<>>
    /\ LET r == Head(wq) IN
       /\ wq' = Tail(wq)
       /\ IF r.type = "open"
             THEN /\ wproj' = r.to
                  /\ toPage' = Append(toPage, [type |-> "status", proj |-> r.to, open |-> TRUE])
                  /\ UNCHANGED run
             ELSE IF r.expect # wproj
                  THEN /\ toPage' = Append(toPage, [type |-> "refused", proj |-> None, open |-> FALSE])
                       /\ UNCHANGED <<run, wproj>>
                  ELSE /\ run' = [active |-> TRUE, expect |-> r.expect, on |-> wproj]  \* its files loaded now
                       /\ UNCHANGED <<toPage, wproj>>
    /\ UNCHANGED <<pproj, loading, snap, switching, g>>

\* The run finishes: its reply, with what it read.
Finish ==
    /\ run.active
    /\ toPage' = Append(toPage, [type |-> "reply", proj |-> run.on, open |-> FALSE])
    /\ run' = Idle
    /\ UNCHANGED <<pproj, loading, snap, wq, wproj, switching, g>>

\* The wait() callback closes the read-only tab's project another tab
\* removed (worker.js:231-239), whatever request is part way.
Callback ==
    /\ wproj # None /\ ~g.closed
    /\ wproj' = None
    /\ toPage' = Append(toPage, [type |-> "status", proj |-> None, open |-> FALSE])
    /\ g' = [g EXCEPT !.closed = TRUE]
    /\ UNCHANGED <<pproj, loading, snap, wq, run, switching>>

\* The page takes the next message (app.js status handling, 108-140;
\* session.js loadOnce).
Receive ==
    /\ toPage # <<>>
    /\ LET m == Head(toPage) IN
       /\ toPage' = Tail(toPage)
       /\ CASE m.type = "status" ->
                 \* another project: session.reset(), nothing carries over
                 /\ pproj' = m.proj
                 /\ snap' = IF m.proj # pproj THEN None ELSE snap
                 /\ switching' = IF m.open THEN FALSE ELSE switching
                 /\ UNCHANGED <<loading, g>>
            [] m.type = "reply" ->
                 /\ loading' = None
                 /\ IF Guard /\ pproj # loading
                       THEN /\ g' = [g EXCEPT !.dropped = TRUE] /\ UNCHANGED snap
                       ELSE /\ snap' = m.proj
                            /\ g' = [g EXCEPT !.bad = @ \/ m.proj # pproj]
                 /\ UNCHANGED <<pproj, switching>>
            [] OTHER ->  \* refused (project.switched): nothing shown
                 /\ loading' = None
                 /\ UNCHANGED <<pproj, snap, switching, g>>
    /\ UNCHANGED <<wq, wproj, run>>

Next == Reload \/ (\E q \in Projects : Open(q)) \/ Take \/ Finish \/ Callback \/ Receive

Spec == Init /\ [][Next]_vars

TypeOK ==
    /\ pproj \in Projects \cup {None} /\ wproj \in Projects \cup {None}
    /\ snap \in Projects \cup {None} /\ switching \in BOOLEAN

\* No snapshot of a project that is not the open one is applied: the
\* page never shows a project another tab removed, or the one it left.
NoOtherProjectSnapshot == ~g.bad
\* The page and the worker agree on the open project once nothing is on
\* its way.
Agree == (wq = <<>> /\ ~run.active /\ toPage = <<>>) => pproj = wproj

Witness_Dropped == ~g.dropped
Witness_Closed == ~g.closed

=============================================================================
