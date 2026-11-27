----------------------------- MODULE PageSwitch -----------------------------
(***************************************************************************)
(* The browser's session switch, between the page (web/session.js,         *)
(* web/app.js, web/projects.js) and its worker (web/worker.js). The worker *)
(* handles requests one at a time in arrival order (worker.js onmessage's  *)
(* queue) and refuses a run or export sent for another project than the    *)
(* one open when its turn comes (expect: worker.js stale, switchedReply);  *)
(* replies and statuses reach the page in the order they are posted. Two   *)
(* things are not requests: the callback (worker-lock.js wait, waitDisk),  *)
(* which closes a read-only tab's project another tab removed (or serve no *)
(* longer serves) and posts the status while a request is part way (a run  *)
(* awaits its reads), and the page's own switch (open), which the page     *)
(* sends only when no switch or write is in flight (projects.js            *)
(* switching()).                                                           *)
(*                                                                         *)
(* A snapshot load (session.js loadOnce) sends export with expect, then    *)
(* applies its reply. Guard: loadOnce drops a reply when the open project  *)
(* changed or the session reset while it waited (V1; reset bumps S.gen).   *)
(*                                                                         *)
(* A disk project's stamp check (slice B; session.js checkDisk, worker.js  *)
(* onmessage's "stamp"): the page asks for the stamp of the project it has *)
(* open (on focus, on visibilitychange, after each command); the worker    *)
(* answers outside its queue (a fetch), so the reply can reach the page    *)
(* before or after any queued reply or status; the page then reloads the   *)
(* snapshot (another cause of Reload) and says "changed on disk;           *)
(* reloaded". Stamps are abstracted: every reply says "changed" (the       *)
(* worst case). StampGuard: the page drops a reply for a project no longer *)
(* open (checkDisk: page.project, S.gen). The worker's own check (a        *)
(* request for a project not open is answered stale) is left out, as      *)
(* without the page's guard it does not help: the switch can land after    *)
(* the fetch started.                                                      *)
(***************************************************************************)
EXTENDS Naturals, Sequences

CONSTANTS Projects, MaxLoads, MaxOpens, Guard, MaxChecks, StampGuard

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
    chk,     \* the stamp check in flight: the project it was asked for, or None
    sreply,  \* its reply on its way to the page (outside toPage's order), or None
    g

vars == <<pproj, loading, snap, wq, wproj, run, toPage, switching, chk, sreply, g>>

Init ==
    /\ pproj = "p" /\ wproj = "p"
    /\ loading = None /\ snap = "p"
    /\ wq = <<>> /\ run = Idle /\ toPage = <<>> /\ switching = FALSE
    /\ chk = None /\ sreply = None
    /\ g = [loads |-> 0, opens |-> 0, closed |-> FALSE, bad |-> FALSE, dropped |-> FALSE,
            checks |-> 0, sbad |-> FALSE, sdropped |-> FALSE, noticed |-> FALSE]

\* The page reloads its snapshot (a ping, the lock, a write's reload).
Reload ==
    /\ loading = None /\ pproj # None /\ g.loads < MaxLoads
    /\ loading' = pproj
    /\ wq' = Append(wq, [type |-> "run", expect |-> pproj, to |-> None])
    /\ g' = [g EXCEPT !.loads = @ + 1]
    /\ UNCHANGED <<pproj, snap, wproj, run, toPage, switching, chk, sreply>>

\* The page opens a project (the switch): only with no switch in flight.
Open(q) ==
    /\ ~switching /\ g.opens < MaxOpens
    /\ switching' = TRUE
    /\ wq' = Append(wq, [type |-> "open", expect |-> None, to |-> q])
    /\ g' = [g EXCEPT !.opens = @ + 1]
    /\ UNCHANGED <<pproj, loading, snap, wproj, run, toPage, chk, sreply>>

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
    /\ UNCHANGED <<pproj, loading, snap, switching, chk, sreply, g>>

\* The run finishes: its reply, with what it read.
Finish ==
    /\ run.active
    /\ toPage' = Append(toPage, [type |-> "reply", proj |-> run.on, open |-> FALSE])
    /\ run' = Idle
    /\ UNCHANGED <<pproj, loading, snap, wq, wproj, switching, chk, sreply, g>>

\* The wait() callback closes the read-only tab's project another tab
\* removed (worker-lock.js wait, waitDisk), whatever request is part way.
Callback ==
    /\ wproj # None /\ ~g.closed
    /\ wproj' = None
    /\ toPage' = Append(toPage, [type |-> "status", proj |-> None, open |-> FALSE])
    /\ g' = [g EXCEPT !.closed = TRUE]
    /\ UNCHANGED <<pproj, loading, snap, wq, run, switching, chk, sreply>>

\* The page asks for the open disk project's stamp (checkDisk), one at a
\* time (latest wins: a newer ask replaces the one in flight, so one is
\* enough to model).
AskStamp ==
    /\ pproj # None /\ chk = None /\ g.checks < MaxChecks
    /\ chk' = pproj
    /\ g' = [g EXCEPT !.checks = @ + 1]
    /\ UNCHANGED <<pproj, loading, snap, wq, wproj, run, toPage, switching, sreply>>

\* The worker fetches it outside its queue and posts the reply: at any
\* point between any two of the queued steps.
StampFetched ==
    /\ chk # None /\ sreply = None
    /\ sreply' = chk
    /\ UNCHANGED <<pproj, loading, snap, wq, wproj, run, toPage, switching, chk, g>>

\* The page takes the stamp reply: dropped for a project no longer open
\* (StampGuard), else (changed) a reload of the open project, coalesced
\* with a load in flight, and the notice, which names the project it was
\* asked for.
StampReceived ==
    /\ sreply # None
    /\ chk' = None /\ sreply' = None
    /\ IF StampGuard /\ sreply # pproj
          THEN /\ g' = [g EXCEPT !.sdropped = TRUE]
               /\ UNCHANGED <<loading, wq>>
          ELSE /\ g' = [g EXCEPT !.sbad = @ \/ sreply # pproj, !.noticed = TRUE]
               /\ IF loading = None /\ pproj # None
                     THEN /\ loading' = pproj
                          /\ wq' = Append(wq, [type |-> "run", expect |-> pproj, to |-> None])
                     ELSE UNCHANGED <<loading, wq>>
    /\ UNCHANGED <<pproj, snap, wproj, run, toPage, switching>>

\* The page takes the next message (app.js showStatus; session.js
\* loadOnce).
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
    /\ UNCHANGED <<wq, wproj, run, chk, sreply>>

Next == Reload \/ (\E q \in Projects : Open(q)) \/ Take \/ Finish \/ Callback \/ Receive
        \/ AskStamp \/ StampFetched \/ StampReceived

Spec == Init /\ [][Next]_vars

TypeOK ==
    /\ pproj \in Projects \cup {None} /\ wproj \in Projects \cup {None}
    /\ snap \in Projects \cup {None} /\ switching \in BOOLEAN
    /\ chk \in Projects \cup {None} /\ sreply \in Projects \cup {None}

\* No snapshot of a project that is not the open one is applied: the
\* page never shows a project another tab removed, or the one it left.
NoOtherProjectSnapshot == ~g.bad
\* The page and the worker agree on the open project once nothing is on
\* its way.
Agree == (wq = <<>> /\ ~run.active /\ toPage = <<>>) => pproj = wproj
\* A stamp reply never reloads, or says "changed on disk" of, a project
\* other than the one it was asked for (the page left it, or it closed).
NoStampOfOtherProject == ~g.sbad

Witness_Dropped == ~g.dropped
Witness_Closed == ~g.closed
Witness_StampDropped == ~g.sdropped
Witness_StampNoticed == ~g.noticed

=============================================================================
