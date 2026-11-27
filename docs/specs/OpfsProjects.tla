---------------------------- MODULE OpfsProjects ----------------------------
(***************************************************************************)
(* The browser playground's OPFS projects across tabs (web/worker.js,      *)
(* web/opfs.js): each tab's worker handles its requests one at a time      *)
(* (worker.js onmessage's queue), and each await inside a handler is one  *)
(* step here, so another tab, the lock manager, this tab's own wait()      *)
(* callback (worker-lock.js wait(), outside the queue) and a tab          *)
(* closing interleave at every await. A tab closing (a crash) drops its    *)
(* handler where it was, lets go of its locks, and its queued lock request *)
(* goes; the tab is then a fresh one (a new tab on the same origin).       *)
(*                                                                         *)
(* Abstractions (each is an assumption, stated so a reader can weigh it):  *)
(* - A directory is an existence bit, domainforge.yaml, the import marker  *)
(*   (.domainforge-import: "import", "removing" or "renamed"), "the other  *)
(*   files" (none, all), the project identity it holds (a number for the  *)
(*   meta URIs: a rename's copy keeps it, an import or create mints one)   *)
(*   and a write counter (ver) for torn reads.                             *)
(* - Every OPFS call is atomic, except a recursive removeEntry (opfs.js     *)
(*   remove), which removes its entries one at a time in an order          *)
(*   RemoveOrder says: "any" (what one recursive removeEntry call gives:   *)
(*   Chrome's backend deletes the children in enumeration order) or        *)
(*   "markerLast" (the entries first, then the marker alone, then the      *)
(*   empty directory). A write run's sentinel (.domainforge-writing) is an *)
(*   entry too (wr).                                                       *)
(* - Web Locks: an exclusive lock per name (domainforge:project:NAME); a   *)
(*   request ifAvailable is granted only when the lock is free and no      *)
(*   request is queued; queued requests are granted in order.              *)
(* - The directory's signature (opfs.js signature) changes with every      *)
(*   OPFS write (ver, never reset: a directory made again has new times);  *)
(*   two writes with the same paths, sizes and last-modified times (ms) are *)
(*   not told apart in the code, which is not modelled.                    *)
(* - sweep's temp files and leftovers, the                                 *)
(*   held-lock query of list and the 100 ms wait are not modelled, except  *)
(*   that a broadcast may arrive during the wait (BroadcastChannel         *)
(*   messages are delayed arbitrarily, and lost when a tab closes).        *)
(* - Assumed, not modelled: no OPFS call outlives its lock (a closed tab's *)
(*   call in flight never lands after another tab took the lock: Chrome    *)
(*   ends a closed tab's worker before its locks go); init's write is one  *)
(*   step; a lock let go is let go at once (the grant is a step of its     *)
(*   own); a rename's own tab keeps the record of its new name.            *)
(* - The form's identity (sameIdent): the hash of domainforge.yaml and the *)
(*   file count, captured when the rename starts (a form opened at once),  *)
(*   the marker and the write sentinel left out.                           *)
(* - Duplicate's directory protocol is import's (claim, marker first,      *)
(*   removed last, removed on failure); its source read is Export's        *)
(*   consistent read.                                                      *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
    Tabs,         \* the tabs (model values)
    Names,        \* project directory names (strings)
    NoTab,        \* "no tab holds the lock" (a model value)
    MaxOps,       \* requests started, over all tabs
    MaxCrashes,   \* tabs closed
    MaxTries,     \* consistent(): signature attempts (5 in the code)
    RemoveOrder,  \* "any" or "markerLast"
    MarkCanFail,  \* the rename's write of the old marker may fail
    FixRelook,    \* rename and consistent look at the kind again under the lock (V1's fix)
    FixNames,     \* a name that is a project again drops its rename record (worker-lock.js announce's names)
    RemoveCanFail,\* a delete's remove may throw part way (a held file, an I/O error)
    FixRemoveOpen,\* a failed remove of the open project closes it (V1 review)
    FixSentinel,  \* a write run marks its project (.domainforge-writing) for readers (V1 review)
    FixNoticeId,  \* a rename record names the renamed project (its yaml hash), used only for it (V1 review)
    Ops           \* the requests tabs make in this run

NoName == ""
MaxIds == MaxOps
Markers == {"", "import", "removing", "renamed"}
Kinds == {"none", "importing", "complete", "empty", "incomplete"}
OpNames == {"open", "create", "import", "delete", "rename", "list", "close", "write", "export"}
Steps == {"idle", "check", "take", "kind", "relook", "mkdir", "adopt", "init", "marker",
          "files", "commit", "release", "rm", "closeDone", "takeOld", "claimTake",
          "claimKind", "copy", "markOld", "w1", "w2", "readA", "readB", "sigBefore",
          "sigAfter", "fail", "ident", "rmFailed", "s0", "s3"}

NoRec == [to |-> "", id |-> 0]
Closed == [proj |-> "", writable |-> FALSE, oid |-> 0]
NoDir == [ex |-> FALSE, yaml |-> FALSE, marker |-> "", files |-> FALSE, wr |-> FALSE, id |-> 0, ver |-> 0]

VARIABLES
    dir,    \* name -> the directory
    lock,   \* name -> [holder, queue]
    tab,    \* tab -> [proj, writable]: worker.js state.project, state.writable
    cb,     \* tab -> name -> the wait() callback: "none", "granted", "looking", "msgs", "sweeping"
    h,      \* tab -> its handler in flight
    rmap,   \* tab -> name -> [to, id]: worker-lock.js renamed (from BroadcastChannel), with the project's identity
    msgs,   \* tab -> the BroadcastChannel messages on their way to it, in order: [from, new]
    g       \* ghost: counters and what the invariants look at

vars == <<dir, lock, tab, cb, h, rmap, msgs, g>>

IdleH == [op |-> "close", st |-> "idle", n |-> NoName, m |-> NoName, rel |-> FALSE,
          open |-> FALSE, ret |-> "idle", id |-> 0, a |-> 0, b |-> 0, before |-> <<>>,
          tries |-> 0, locked |-> FALSE, mid |-> FALSE, unfinished |-> FALSE, idn |-> <<>>]

Kind(n) ==
    LET d == dir[n] IN
    IF ~d.ex THEN "none"
    ELSE IF d.marker # "" THEN "importing"
    ELSE IF d.yaml THEN "complete"
    ELSE IF ~d.files THEN "empty"
    ELSE "incomplete"

\* Every OPFS write changes the signature (ver); counted only when a run
\* reads (export), so other runs do not tell states apart by it.
Bump == IF "export" \in Ops THEN 1 ELSE 0

Free(n) == lock[n].holder = NoTab /\ lock[n].queue = <<>>

\* A directory written by tab t: the write is legal only while t holds the
\* name's lock (badWrite records one that is not).
Mut(t, n, d) ==
    /\ dir' = [dir EXCEPT ![n] = [d EXCEPT !.ver = dir[n].ver + Bump]]
    /\ g' = [g EXCEPT !.badWrite = @ \/ lock[n].holder # t]

\* close(t) (worker-lock.js close) on locks L: state.release lets go of the
\* open project's lock (only when writable), and state.waiting.abort()
\* drops a queued request (a granted one runs its callback, which sees the
\* switch and lets go).
LocksAfterClose(t, L) ==
    LET p == tab[t].proj IN
    IF p = NoName THEN L
    ELSE [L EXCEPT ![p] = [holder |-> IF tab[t].writable /\ L[p].holder = t THEN NoTab ELSE L[p].holder,
                           queue |-> SelectSeq(L[p].queue, LAMBDA x : x # t)]]

\* adopt(t, n, withLock) (worker-lock.js adopt): close, then n is open, with
\* the lock the caller holds, or read-only with a request queued (wait).
Adopt(t, n, withLock, L) ==
    LET L1 == LocksAfterClose(t, L) IN
    /\ lock' = IF withLock THEN L1
               ELSE [L1 EXCEPT ![n].queue = Append(@, t)]
    /\ tab' = [tab EXCEPT ![t] = [proj |-> n, writable |-> withLock, oid |-> dir[n].id]]

Done(t) == h' = [h EXCEPT ![t] = IdleH]
Go(t, st) == h' = [h EXCEPT ![t].st = st]
Rel(L, n) == [L EXCEPT ![n].holder = NoTab]
Hold(L, n, t) == [L EXCEPT ![n].holder = t]

\* badOpen records a tab turning writable on a directory that is not a
\* finished project; create alone opens its own new, empty directory.
OpenCheck(n, ok) == g' = [g EXCEPT !.badOpen = @ \/ Kind(n) \notin ok]

\* A broadcast to every other tab: a channel delivers one poster's messages
\* in the order posted (with two tabs, one queue per receiver is exact).
Post(t, m) == [u \in Tabs |-> IF u = t THEN msgs[u] ELSE Append(msgs[u], m)]

\* announce({names: [n]}) (worker-lock.js announce): n is a project now, so this
\* tab drops its rename record for n and tells the others to (worker-lock.js:40-43).
Ann(t, n) ==
    /\ rmap' = IF FixNames THEN [rmap EXCEPT ![t][n] = NoRec] ELSE rmap
    /\ msgs' = IF FixNames THEN Post(t, [from |-> n, new |-> NoName, id |-> 0]) ELSE msgs

TypeOK ==
    /\ dir \in [Names -> [ex : BOOLEAN, yaml : BOOLEAN, marker : Markers, files : BOOLEAN, wr : BOOLEAN, id : 0..MaxIds, ver : Nat]]
    /\ \A n \in Names : lock[n].holder \in Tabs \cup {NoTab} /\ lock[n].queue \in Seq(Tabs)
    /\ tab \in [Tabs -> [proj : Names \cup {NoName}, writable : BOOLEAN, oid : 0..MaxIds]]
    /\ cb \in [Tabs -> [Names -> {"none", "granted", "looking", "msgs", "sweeping"}]]
    /\ \A t \in Tabs : h[t].op \in OpNames /\ h[t].st \in Steps

Init ==
    /\ dir = [n \in Names |-> NoDir]
    /\ lock = [n \in Names |-> [holder |-> NoTab, queue |-> <<>>]]
    /\ tab = [t \in Tabs |-> Closed]
    /\ cb = [t \in Tabs |-> [n \in Names |-> "none"]]
    /\ h = [t \in Tabs |-> IdleH]
    /\ rmap = [t \in Tabs |-> [n \in Names |-> NoRec]]
    /\ msgs = [t \in Tabs |-> <<>>]
    /\ g = [ops |-> 0, crashes |-> 0, nextId |-> 1, live |-> {}, deleted |-> {},
            badWrite |-> FALSE, badOpen |-> FALSE, torn |-> FALSE, mid |-> FALSE,
            renames |-> 0, granted |-> FALSE, renamedTo |-> [n \in Names |-> NoName],
            wrongNotice |-> FALSE, renamedNotice |-> FALSE, unfinished |-> FALSE,
            copiedMarked |-> FALSE]

-----------------------------------------------------------------------------
(* Starting a request: worker.js onmessage, one at a time per tab.           *)

Start(t, op, n, m) ==
    /\ op \in Ops
    /\ op = "rename" \/ m = n
    /\ h[t].st = "idle"
    /\ g.ops < MaxOps
    \* A rename's form captured the project's identity when it opened
    \* (worker-lock.js ident: domainforge.yaml's hash and the file count; the
    \* marker is left out).
    /\ h' = [h EXCEPT ![t] = [IdleH EXCEPT !.op = op, !.st = "check", !.n = n, !.m = m,
                                          !.idn = IF op = "rename" THEN <<dir[n].yaml, dir[n].files>> ELSE <<>>]]
    /\ g' = [g EXCEPT !.ops = @ + 1]
    /\ UNCHANGED <<dir, lock, tab, cb, rmap, msgs>>

-----------------------------------------------------------------------------
(* The recursive remove of dfProjects.remove (opfs.js:452-477): the marker *)
(* first unless one is there, then the entries, then the directory; then  *)
(* the handler goes on at ret.                                             *)

RmTarget(t) == IF h[t].op = "rename" /\ h[t].ret \in {"claimKind", "fail"} THEN h[t].m ELSE h[t].n

Rm(t) ==
    LET n == RmTarget(t)
        d == dir[n] IN
    /\ h[t].st = "rm"
    /\ CASE ~d.ex ->
              \* nothing (left) to remove: the handler goes on
              (Go(t, h[t].ret) /\ UNCHANGED <<dir, g>>)
         [] d.marker = "" /\ (d.yaml \/ d.files \/ d.wr) ->
              (Mut(t, n, [d EXCEPT !.marker = "removing"]) /\ UNCHANGED h)
         [] OTHER ->
              \/ (d.files /\ Mut(t, n, [d EXCEPT !.files = FALSE]) /\ UNCHANGED h)
              \/ (d.wr /\ Mut(t, n, [d EXCEPT !.wr = FALSE]) /\ UNCHANGED h)
              \/ \* the remove throws part way (a held file, an I/O error): the
                 \* handler's catch; a delete of the open project goes to rmFailed
                 (/\ RemoveCanFail /\ h[t].op = "delete"
                  /\ Go(t, IF h[t].ret = "closeDone" THEN "rmFailed" ELSE h[t].ret)
                  /\ UNCHANGED <<dir, g>>)
              \/ (d.yaml /\ Mut(t, n, [d EXCEPT !.yaml = FALSE]) /\ UNCHANGED h)
              \/ (/\ d.marker # ""
                  /\ (RemoveOrder = "any" \/ ~(d.yaml \/ d.files \/ d.wr))
                  /\ Mut(t, n, [d EXCEPT !.marker = ""])
                  /\ UNCHANGED h)
              \/ (/\ ~d.yaml /\ ~d.files /\ ~d.wr /\ d.marker = ""
                  /\ Mut(t, n, NoDir)
                  /\ Go(t, h[t].ret))
    /\ UNCHANGED <<lock, tab, cb, rmap, msgs>>

-----------------------------------------------------------------------------
(* open (worker.js handlers.open, worker-lock.js open()).                *)

OpenStep(t) ==
    LET n == h[t].n IN
    /\ h[t].op = "open"
    /\ \/ /\ h[t].st = "check"   \* worker.js:407-415, worker-lock.js:243-245: refused unless a finished project (or open already)
          /\ IF n = tab[t].proj \/ Kind(n) # "complete" THEN Done(t) ELSE Go(t, "take")
          /\ UNCHANGED <<lock, tab, g, rmap, msgs, dir>>
       \/ /\ h[t].st = "take"    \* worker-lock.js:246: take() ifAvailable; none: read-only, a request queued (wait, worker-lock.js:82-84)
          /\ IF Free(n) THEN /\ lock' = Hold(lock, n, t)
                             /\ Go(t, "relook")
                             /\ UNCHANGED <<tab, rmap, msgs>>
                        ELSE /\ Adopt(t, n, FALSE, lock)
                             /\ Ann(t, n)   \* worker-lock.js:264
                             /\ Done(t)
          /\ UNCHANGED <<g, dir>>
       \/ /\ h[t].st = "relook"  \* worker-lock.js:254-259: looked at again under the lock, then adopted; 265: swept
          /\ IF Kind(n) # "complete"
                THEN /\ lock' = Rel(lock, n) /\ UNCHANGED <<tab, g, rmap, msgs, dir>>
                ELSE /\ Adopt(t, n, TRUE, lock) /\ Ann(t, n)
                     /\ dir' = [dir EXCEPT ![n].wr = FALSE]   \* sweep: a crashed run's sentinel
                     /\ g' = [g EXCEPT !.badOpen = @ \/ Kind(n) # "complete"]
          /\ Done(t)
    /\ UNCHANGED cb

-----------------------------------------------------------------------------
(* claim (worker-lock.js claim) as the first steps of create, import and *)
(* rename's target: the name's lock taken first, then the kind under it;  *)
(* an unfinished import is removed and the kind looked at again.          *)

ClaimTake(t, n, next) ==
    /\ IF n = tab[t].proj \/ ~Free(n)
          THEN /\ IF h[t].op = "rename" THEN Go(t, "fail") ELSE Done(t)
               /\ UNCHANGED lock
          ELSE /\ lock' = Hold(lock, n, t)
               /\ h' = [h EXCEPT ![t].st = next, ![t].locked = TRUE]
    /\ UNCHANGED <<dir, tab, g>>

ClaimKind(t, n, next, failTo) ==
    /\ CASE Kind(n) = "importing" -> h' = [h EXCEPT ![t].st = "rm", ![t].ret = h[t].st]
         [] Kind(n) \in {"none", "empty"} -> Go(t, next)
         [] OTHER -> Go(t, failTo)
    /\ UNCHANGED <<dir, lock, tab, g>>

-----------------------------------------------------------------------------
(* create (worker.js handlers.create) and the page's init run that follows it.     *)

CreateStep(t) ==
    LET n == h[t].n IN
    /\ h[t].op = "create"
    /\ \/ /\ h[t].st = "check"
          /\ ClaimTake(t, n, "kind")
          /\ UNCHANGED <<rmap, msgs>>
       \/ /\ h[t].st = "kind"
          /\ ClaimKind(t, n, "mkdir", "release")
          /\ UNCHANGED <<rmap, msgs>>
       \/ /\ h[t].st = "mkdir"   \* worker.js:394
          /\ Mut(t, n, [dir[n] EXCEPT !.ex = TRUE])
          /\ Go(t, "adopt")
          /\ UNCHANGED <<lock, tab, rmap, msgs>>
       \/ /\ h[t].st = "adopt"   \* worker.js:399-400: the one writable open of a directory that is no project yet
          /\ Adopt(t, n, TRUE, lock)
          /\ Ann(t, n)
          /\ OpenCheck(n, {"complete", "empty"})
          /\ Go(t, "init")
          /\ UNCHANGED dir
       \/ /\ h[t].st = "init"    \* the init run (run): domainforge.yaml written (assumed atomic)
          /\ tab[t].proj = n /\ tab[t].writable
          /\ dir' = [dir EXCEPT ![n] = [@ EXCEPT !.yaml = TRUE, !.files = TRUE, !.id = g.nextId, !.ver = @ + Bump]]
          /\ g' = [g EXCEPT !.badWrite = @ \/ lock[n].holder # t, !.nextId = @ + 1, !.live = @ \cup {g.nextId},
                            !.renamedTo[n] = NoName]
          /\ Done(t)
          /\ UNCHANGED <<lock, tab, rmap, msgs>>
       \/ /\ h[t].st = "release"
          /\ lock' = Rel(lock, n)
          /\ Done(t)
          /\ UNCHANGED <<dir, tab, g, rmap, msgs>>
    /\ UNCHANGED cb

-----------------------------------------------------------------------------
(* import (worker.js handlers.import); duplicate's directory protocol too.         *)

ImportStep(t) ==
    LET n == h[t].n IN
    /\ h[t].op = "import"
    /\ \/ /\ h[t].st = "check"
          /\ ClaimTake(t, n, "kind")
          /\ UNCHANGED <<rmap, msgs>>
       \/ /\ h[t].st = "kind"
          /\ ClaimKind(t, n, "mkdir", "release")
          /\ UNCHANGED <<rmap, msgs>>
       \/ /\ h[t].st = "mkdir"   \* worker.js:278
          /\ Mut(t, n, [dir[n] EXCEPT !.ex = TRUE])
          /\ Go(t, "marker")
          /\ UNCHANGED <<lock, tab, rmap, msgs>>
       \/ /\ h[t].st = "marker"  \* worker.js:282: the marker first
          /\ Mut(t, n, [dir[n] EXCEPT !.marker = "import"])
          /\ Go(t, "files")
          /\ UNCHANGED <<lock, tab, rmap, msgs>>
       \/ /\ h[t].st = "files"   \* worker.js:286-306: the files, or a failure: the directory goes (316)
          /\ \/ /\ dir' = [dir EXCEPT ![n] = [@ EXCEPT !.yaml = TRUE, !.files = TRUE, !.id = g.nextId, !.ver = @ + Bump]]
                /\ g' = [g EXCEPT !.badWrite = @ \/ lock[n].holder # t, !.nextId = @ + 1]
                /\ h' = [h EXCEPT ![t].st = "commit", ![t].id = g.nextId]
             \/ /\ h' = [h EXCEPT ![t].st = "rm", ![t].ret = "release"]
                /\ UNCHANGED <<dir, g>>
          /\ UNCHANGED <<lock, tab, rmap, msgs>>
       \/ /\ h[t].st = "commit"  \* worker.js:308: the marker removed last, the commit point
          /\ dir' = [dir EXCEPT ![n].marker = "", ![n].ver = @ + Bump]
          /\ g' = [g EXCEPT !.badWrite = @ \/ lock[n].holder # t, !.live = @ \cup {h[t].id}, !.renamedTo[n] = NoName]
          /\ Go(t, "adopt")
          /\ UNCHANGED <<lock, tab, rmap, msgs>>
       \/ /\ h[t].st = "adopt"   \* worker.js:309-311
          /\ Adopt(t, n, TRUE, lock)
          /\ Ann(t, n)
          /\ OpenCheck(n, {"complete"})
          /\ Done(t)
          /\ UNCHANGED dir
       \/ /\ h[t].st = "release" \* worker.js:319
          /\ lock' = Rel(lock, n)
          /\ Done(t)
          /\ UNCHANGED <<dir, tab, g, rmap, msgs>>
    /\ UNCHANGED cb

-----------------------------------------------------------------------------
(* remove (worker.js handlers.remove): this tab's lock, or one no tab holds.       *)

DeleteStep(t) ==
    LET n == h[t].n IN
    /\ h[t].op = "delete"
    /\ \/ /\ h[t].st = "check"
          /\ IF tab[t].proj = n
                THEN IF ~tab[t].writable THEN (Done(t) /\ UNCHANGED g)   \* worker.js:429
                     ELSE /\ h' = [h EXCEPT ![t].st = "rm", ![t].ret = "closeDone"]
                          /\ g' = [g EXCEPT !.deleted = @ \cup {dir[n].id}]
                ELSE /\ IF Kind(n) = "none" THEN Done(t) ELSE Go(t, "take")  \* worker.js:451
                     /\ UNCHANGED g
          /\ UNCHANGED <<lock, tab>>
       \/ /\ h[t].st = "take"    \* worker.js:452-453
          /\ IF Free(n)
                THEN /\ lock' = Hold(lock, n, t)
                     /\ h' = [h EXCEPT ![t].st = "rm", ![t].ret = "release"]
                     /\ g' = [g EXCEPT !.deleted = @ \cup {dir[n].id}]
                ELSE /\ Done(t) /\ UNCHANGED <<lock, g>>
          /\ UNCHANGED tab
       \/ /\ h[t].st = "rmFailed"  \* V1 review: the remove of the open project threw part way (worker.js:433-445)
          /\ IF FixRemoveOpen /\ Kind(n) # "complete"
                THEN /\ lock' = LocksAfterClose(t, lock)
                     /\ tab' = [tab EXCEPT ![t] = Closed]
                ELSE UNCHANGED <<lock, tab>>
          /\ Done(t)
          /\ UNCHANGED g
       \/ /\ h[t].st = "closeDone" \* worker.js:447-448
          /\ lock' = LocksAfterClose(t, lock)
          /\ tab' = [tab EXCEPT ![t] = Closed]
          /\ Done(t)
          /\ UNCHANGED g
       \/ /\ h[t].st = "release"
          /\ lock' = Rel(lock, n)
          /\ Done(t)
          /\ UNCHANGED <<tab, g>>
    /\ UNCHANGED <<dir, cb, rmap, msgs>>

-----------------------------------------------------------------------------
(* rename (worker.js handlers.rename): n to m, a copy then a remove.               *)

RenameStep(t) ==
    LET n == h[t].n
        m == h[t].m IN
    /\ h[t].op = "rename"
    /\ \/ /\ h[t].st = "check"   \* worker.js:571-578
          /\ IF Kind(n) # "complete" \/ m = n \/ (n = tab[t].proj /\ ~tab[t].writable)
                THEN Done(t)
                ELSE h' = [h EXCEPT ![t].open = (n = tab[t].proj),
                                    ![t].st = IF n = tab[t].proj THEN "ident" ELSE "takeOld"]
          /\ UNCHANGED <<dir, lock, tab, g, msgs>>
       \/ /\ h[t].st = "takeOld" \* worker.js:579-580
          /\ IF Free(n)
                THEN /\ lock' = Hold(lock, n, t)
                     /\ h' = [h EXCEPT ![t].rel = TRUE, ![t].st = IF FixRelook THEN "relook" ELSE "ident"]
                ELSE /\ Done(t) /\ UNCHANGED lock
          /\ UNCHANGED <<dir, tab, g, msgs>>
       \/ /\ h[t].st = "relook"  \* worker.js:587-590: the kind looked at again under the old lock
          /\ IF Kind(n) = "complete"
                THEN /\ Go(t, "ident") /\ UNCHANGED lock
                ELSE /\ lock' = Rel(lock, n) /\ Done(t)
          /\ UNCHANGED <<dir, tab, g, msgs>>
       \/ /\ h[t].st = "ident"   \* worker.js:591: sameIdent, the identity the form captured (the marker left out)
          /\ IF <<dir[n].yaml, dir[n].files>> = h[t].idn
                THEN /\ Go(t, "claimTake") /\ UNCHANGED lock
                ELSE /\ lock' = (IF h[t].rel THEN Rel(lock, n) ELSE lock)
                     /\ Done(t)
          /\ UNCHANGED <<dir, tab, g, msgs>>
       \/ /\ h[t].st = "claimTake" \* worker.js:592: claim(to)
          /\ ClaimTake(t, m, "claimKind")
          /\ UNCHANGED msgs
       \/ /\ h[t].st = "claimKind"
          /\ ClaimKind(t, m, "mkdir", "fail")
          /\ UNCHANGED msgs
       \/ /\ h[t].st = "fail"    \* claim threw: the finally lets go of what is held (worker.js:631-637)
          /\ lock' = LET L1 == IF h[t].locked THEN Rel(lock, m) ELSE lock
                     IN IF h[t].rel THEN Rel(L1, n) ELSE L1
          /\ Done(t)
          /\ UNCHANGED <<dir, tab, g, msgs>>
       \/ /\ h[t].st = "mkdir"   \* worker.js:597
          /\ Mut(t, m, [dir[m] EXCEPT !.ex = TRUE])
          /\ Go(t, "marker")
          /\ UNCHANGED <<lock, tab, msgs>>
       \/ /\ h[t].st = "marker"  \* worker.js:598
          /\ Mut(t, m, [dir[m] EXCEPT !.marker = "import"])
          /\ Go(t, "copy")
          /\ UNCHANGED <<lock, tab, msgs>>
       \/ /\ h[t].st = "copy"    \* worker.js:599: every file as bytes; the identities with them
          /\ IF dir[n].ex
                THEN /\ dir' = [dir EXCEPT ![m] = [@ EXCEPT !.yaml = dir[n].yaml, !.files = dir[n].files, !.id = dir[n].id, !.ver = @ + Bump]]
                     /\ g' = [g EXCEPT !.badWrite = @ \/ lock[m].holder # t, !.copiedMarked = @ \/ dir[n].marker # ""]
                     /\ Go(t, "commit")
                ELSE \* the source is gone: the copy throws, the finally removes the copy (worker.js:632-634)
                     /\ h' = [h EXCEPT ![t].st = "rm", ![t].ret = "fail"]
                     /\ UNCHANGED <<dir, g>>
          /\ UNCHANGED <<lock, tab, msgs>>
       \/ /\ h[t].st = "commit"  \* worker.js:600-604: the commit point, and the broadcast (renamed: [n, m])
          /\ dir' = [dir EXCEPT ![m].marker = "", ![m].ver = @ + Bump]
          /\ g' = [g EXCEPT !.badWrite = @ \/ lock[m].holder # t, !.renamedTo[n] = m, !.renamedTo[m] = NoName]
          /\ msgs' = Post(t, [from |-> n, new |-> m, id |-> dir[n].id])
          /\ Go(t, "markOld")
          /\ UNCHANGED <<lock, tab>>
       \/ /\ h[t].st = "markOld" \* worker.js:611: the old directory marked; a failure is a warning (619-625)
          /\ \/ /\ dir[n].ex   \* a write into a directory that is gone fails
                /\ Mut(t, n, [dir[n] EXCEPT !.marker = "renamed"])
                /\ h' = [h EXCEPT ![t].st = "rm", ![t].ret = "adopt"]
             \/ /\ MarkCanFail \/ ~dir[n].ex
                /\ Go(t, "adopt")
                /\ UNCHANGED <<dir, g>>
          /\ UNCHANGED <<lock, tab, msgs>>
       \/ /\ h[t].st = "adopt"   \* worker.js:626-637: the open project adopts m (its old lock goes), else both go
          /\ IF h[t].open
                THEN /\ Adopt(t, m, TRUE, lock) /\ OpenCheck(m, {"complete"})
                ELSE /\ lock' = Rel(Rel(lock, m), n) /\ UNCHANGED tab
                     /\ g' = g
          /\ Done(t)
          /\ UNCHANGED <<dir, msgs>>
    /\ UNCHANGED <<cb, rmap>>

\* After a rename, what the waiting tab is told needs the count.
RenameDone(t) ==
    /\ h[t].op = "rename" /\ h[t].st = "adopt"

-----------------------------------------------------------------------------
(* list's cleanup (worker.js handlers.list): an unfinished import no tab holds  *)
(* is removed under its lock.                                              *)

ListStep(t) ==
    LET n == h[t].n IN
    /\ h[t].op = "list"
    /\ \/ /\ h[t].st = "check"   \* worker.js:354-355
          /\ IF n = tab[t].proj \/ (Kind(n) # "importing" /\ ~dir[n].wr) THEN Done(t) ELSE Go(t, "take")
          /\ UNCHANGED <<lock, dir, g>>
       \/ /\ h[t].st = "take"    \* worker.js:356-357
          /\ IF Free(n) THEN /\ lock' = Hold(lock, n, t) /\ Go(t, "kind")
                        ELSE /\ Done(t) /\ UNCHANGED lock
          /\ UNCHANGED <<dir, g>>
       \/ /\ h[t].st = "kind"    \* worker.js:359; and a crashed run's sentinel cleared under the lock (366-375, V1 review)
          /\ IF Kind(n) = "importing" THEN (h' = [h EXCEPT ![t].st = "rm", ![t].ret = "release"] /\ UNCHANGED <<dir, g>>)
             ELSE IF dir[n].wr THEN (Mut(t, n, [dir[n] EXCEPT !.wr = FALSE]) /\ Go(t, "release"))
             ELSE (Go(t, "release") /\ UNCHANGED <<dir, g>>)
          /\ UNCHANGED lock
       \/ /\ h[t].st = "release" \* worker.js:361
          /\ lock' = Rel(lock, n)
          /\ Done(t)
          /\ UNCHANGED <<dir, g>>
    /\ UNCHANGED <<tab, cb, rmap, msgs>>

-----------------------------------------------------------------------------
(* close (worker.js handlers.close).                                              *)

CloseStep(t) ==
    /\ h[t].op = "close" /\ h[t].st = "check"
    /\ lock' = LocksAfterClose(t, lock)
    /\ tab' = [tab EXCEPT ![t] = Closed]
    /\ Done(t)
    /\ UNCHANGED <<dir, cb, rmap, msgs, g>>

-----------------------------------------------------------------------------
(* A write run of the open project (worker.js handlers.run): a model      *)
(* write is several OPFS calls (a context rename writes the new files,    *)
(* then removes the old ones); two steps here.                             *)

WriteStep(t) ==
    LET n == tab[t].proj IN
    /\ h[t].op = "write"
    /\ \/ /\ h[t].st = "check"
          /\ IF n = NoName \/ ~tab[t].writable THEN Done(t)
             ELSE h' = [h EXCEPT ![t].st = IF FixSentinel THEN "s0" ELSE "w1", ![t].n = n]
          /\ UNCHANGED <<dir, g>>
       \/ /\ h[t].st = "s0"   \* the sentinel before the first write (opfs.js writingMark)
          /\ Mut(t, h[t].n, [dir[h[t].n] EXCEPT !.wr = TRUE])
          /\ Go(t, "w1")
       \/ /\ h[t].st = "w1"
          /\ Mut(t, h[t].n, dir[h[t].n])
          /\ Go(t, "w2")
       \/ /\ h[t].st = "w2"
          /\ Mut(t, h[t].n, dir[h[t].n])
          /\ IF FixSentinel THEN Go(t, "s3") ELSE Done(t)
       \/ /\ h[t].st = "s3"   \* the run is over: the sentinel goes (run's finally)
          /\ Mut(t, h[t].n, [dir[h[t].n] EXCEPT !.wr = FALSE])
          /\ Done(t)
    /\ UNCHANGED <<lock, tab, cb, rmap, msgs>>

\* A tab is part way through a write of n (between its two steps).
MidWrite(n) == \E u \in Tabs : h[u].op = "write" /\ h[u].st = "w2" /\ h[u].n = n

-----------------------------------------------------------------------------
(* export of a project (worker.js handlers.export) through consistent:  *)
(* this tab's own lock (its writes are this worker's), else the lock      *)
(* ifAvailable, else the signature before and after the read must agree.  *)
(* A read is two steps (a and b: two files, or two parts of the walk).    *)

Accept(t) ==
    g' = [g EXCEPT !.torn = @ \/ h[t].a # h[t].b, !.mid = @ \/ h[t].mid, !.unfinished = @ \/ h[t].unfinished]

\* The signature (opfs.js signature): every entry with its size and time;
\* here the write counter and which entries are there.
Sig(n) == <<dir[n].ex, dir[n].ver, dir[n].wr>>

ExportStep(t) ==
    LET n == h[t].n IN
    /\ h[t].op = "export"
    /\ \/ /\ h[t].st = "check"   \* worker.js:239-243, worker-lock.js:297
          /\ IF Kind(n) # "complete" THEN Done(t)
             ELSE IF n = tab[t].proj /\ tab[t].writable THEN Done(t)  \* its own: no write of another tab
             ELSE Go(t, "take")
          /\ UNCHANGED <<lock, g>>
       \/ /\ h[t].st = "take"    \* worker-lock.js:298-310
          /\ IF Free(n)
                THEN /\ lock' = Hold(lock, n, t)
                     /\ h' = [h EXCEPT ![t].locked = TRUE, ![t].st = IF FixRelook THEN "relook" ELSE "readA"]
                ELSE /\ Go(t, "sigBefore") /\ UNCHANGED lock
          /\ UNCHANGED g
       \/ /\ h[t].st = "relook"  \* worker-lock.js:305: under the lock, a finished project still (V1)
          /\ IF Kind(n) = "complete" THEN (Go(t, "readA") /\ UNCHANGED lock)
                                     ELSE (lock' = Rel(lock, n) /\ Done(t))
          /\ UNCHANGED g
       \/ /\ h[t].st = "sigBefore" \* worker-lock.js:314, then (V1, 317-324) a finished project still, the signature covering the marker
          /\ IF FixRelook /\ Kind(n) # "complete" THEN Done(t)
             ELSE IF FixSentinel /\ dir[n].wr   \* a write run in flight (its sentinel): tried again
                  THEN IF h[t].tries + 1 < MaxTries THEN h' = [h EXCEPT ![t].tries = @ + 1] ELSE Done(t)
             ELSE h' = [h EXCEPT ![t].before = Sig(n), ![t].st = "readA"]
          /\ UNCHANGED <<lock, g>>
       \/ /\ h[t].st = "readA"
          /\ h' = [h EXCEPT ![t].a = dir[n].ver, ![t].mid = MidWrite(n), ![t].st = "readB",
                             ![t].unfinished = Kind(n) # "complete"]
          /\ UNCHANGED <<lock, g>>
       \/ /\ h[t].st = "readB"
          /\ IF h[t].locked
                THEN /\ lock' = Rel(lock, n)
                     /\ g' = [g EXCEPT !.torn = @ \/ h[t].a # dir[n].ver, !.mid = @ \/ h[t].mid,
                                       !.unfinished = @ \/ h[t].unfinished]
                     /\ Done(t)
                ELSE /\ h' = [h EXCEPT ![t].b = dir[n].ver, ![t].st = "sigAfter"]
                     /\ UNCHANGED <<lock, g>>
       \/ /\ h[t].st = "sigAfter" \* worker-lock.js:326-330
          /\ IF Sig(n) = h[t].before /\ ~(FixSentinel /\ dir[n].wr)
                THEN /\ Accept(t) /\ Done(t)
                ELSE /\ IF h[t].tries + 1 < MaxTries
                           THEN h' = [h EXCEPT ![t].tries = @ + 1, ![t].st = "sigBefore"]
                           ELSE Done(t)
                     /\ UNCHANGED g
          /\ UNCHANGED lock
    /\ UNCHANGED <<dir, tab, cb, rmap, msgs>>

-----------------------------------------------------------------------------
(* The lock manager grants the head of a name's queue once it is free.    *)

Grant(n) ==
    /\ lock[n].holder = NoTab /\ lock[n].queue # <<>>
    /\ LET t == Head(lock[n].queue) IN
       /\ lock' = [lock EXCEPT ![n] = [holder |-> t, queue |-> Tail(@.queue)]]
       /\ cb' = [cb EXCEPT ![t][n] = "granted"]
    /\ UNCHANGED <<dir, tab, h, rmap, msgs, g>>

\* The wait() callback (worker-lock.js wait), outside the request queue.
LetGo(t, n) ==
    /\ lock' = [lock EXCEPT ![n].holder = IF @ = t THEN NoTab ELSE @]
    /\ cb' = [cb EXCEPT ![t][n] = "none"]

Stale(t, n) == tab[t].proj # n \/ tab[t].writable

\* worker-lock.js:98-121: closed with a notice; the lock goes with the callback's return.
\* "renamed to X" from a record (used once) or the old directory's marker.
Notice(t, n) ==
    LET rec == rmap[t][n]
        to == IF rec.to # NoName /\ (~FixNoticeId \/ rec.id = tab[t].oid) THEN rec.to
              ELSE IF dir[n].ex /\ dir[n].marker = "renamed" THEN g.renamedTo[n] ELSE NoName
        said == IF to # NoName /\ Kind(to) = "complete" THEN to ELSE NoName IN
    /\ LetGo(t, n)
    /\ tab' = [tab EXCEPT ![t] = Closed]
    /\ rmap' = [rmap EXCEPT ![t][n] = NoRec]
    /\ g' = [g EXCEPT !.wrongNotice = @ \/ (said # NoName /\ said # g.renamedTo[n]),
                      !.renamedNotice = @ \/ (g.renamedTo[n] # NoName /\ said = NoName)]

Callback(t, n) ==
    /\ \/ /\ cb[t][n] = "granted"   \* worker-lock.js:84-85
          /\ IF Stale(t, n) THEN LetGo(t, n) ELSE /\ cb' = [cb EXCEPT ![t][n] = "looking"] /\ UNCHANGED lock
          /\ UNCHANGED <<tab, g, rmap>>
       \/ /\ cb[t][n] = "looking"   \* worker-lock.js:88-97: the kind under the granted lock
          /\ IF Stale(t, n) THEN /\ LetGo(t, n) /\ UNCHANGED <<tab, g, rmap>>
             ELSE IF Kind(n) = "complete" THEN /\ cb' = [cb EXCEPT ![t][n] = "sweeping"]
                                               /\ UNCHANGED <<lock, tab, g, rmap>>
             ELSE IF Kind(n) = "none" /\ rmap[t][n].to = NoName
                  THEN /\ cb' = [cb EXCEPT ![t][n] = "msgs"]   \* worker-lock.js:102: up to 100 ms for the message
                       /\ UNCHANGED <<lock, tab, g, rmap>>
             ELSE Notice(t, n)
       \/ /\ cb[t][n] = "msgs"      \* worker-lock.js:103-121: closed, with the notice
          /\ IF Stale(t, n) THEN /\ LetGo(t, n) /\ UNCHANGED <<tab, g, rmap>> ELSE Notice(t, n)
       \/ /\ cb[t][n] = "sweeping"  \* worker-lock.js:123-130: writable, keeping the lock
          /\ IF Stale(t, n) THEN /\ LetGo(t, n) /\ UNCHANGED <<tab, g>>
             ELSE /\ tab' = [tab EXCEPT ![t].writable = TRUE]
                  /\ cb' = [cb EXCEPT ![t][n] = "none"]
                  /\ g' = [g EXCEPT !.badOpen = @ \/ Kind(n) # "complete", !.granted = TRUE]
                  /\ UNCHANGED lock
          /\ UNCHANGED rmap
    /\ UNCHANGED <<dir, h, msgs>>   \* sweep's clearing of a crashed run's sentinel (worker-lock.js:123) is not modelled here

\* A broadcast arrives (worker-lock.js projectsChannel.onmessage): names (new = NoName) drop the
\* records for those names (worker-lock.js:30); renamed sets old -> new, and drops the
\* new name's own record (worker-lock.js:32-33, the defence FixNames turns on).
Deliver(u) ==
    /\ msgs[u] # <<>>
    /\ LET msg == Head(msgs[u]) IN
       /\ msgs' = [msgs EXCEPT ![u] = Tail(@)]
       /\ rmap' = IF msg.new = NoName THEN [rmap EXCEPT ![u][msg.from] = NoRec]
                  ELSE IF FixNames THEN [[rmap EXCEPT ![u][msg.new] = NoRec] EXCEPT ![u][msg.from] = [to |-> msg.new, id |-> msg.id]]
                  ELSE [rmap EXCEPT ![u][msg.from] = [to |-> msg.new, id |-> msg.id]]
    /\ UNCHANGED <<dir, lock, tab, cb, h, g>>

-----------------------------------------------------------------------------
(* A tab closes (or crashes) at any step: its handler and callbacks stop, *)
(* its locks go, its queued requests go, its undelivered messages to it   *)
(* go; what comes next is a fresh tab.                                     *)

Crash(t) ==
    /\ g.crashes < MaxCrashes
    /\ lock' = [n \in Names |-> [holder |-> IF lock[n].holder = t THEN NoTab ELSE lock[n].holder,
                                 queue |-> SelectSeq(lock[n].queue, LAMBDA x : x # t)]]
    /\ tab' = [tab EXCEPT ![t] = Closed]
    /\ cb' = [cb EXCEPT ![t] = [n \in Names |-> "none"]]
    /\ h' = [h EXCEPT ![t] = IdleH]
    /\ rmap' = [rmap EXCEPT ![t] = [n \in Names |-> NoRec]]
    /\ msgs' = [msgs EXCEPT ![t] = <<>>]
    /\ g' = [g EXCEPT !.crashes = @ + 1]
    /\ UNCHANGED dir

-----------------------------------------------------------------------------

Next ==
    \/ \E t \in Tabs :
          \/ \E op \in OpNames, n, m \in Names : Start(t, op, n, m)
          \/ Rm(t) \/ OpenStep(t) \/ CreateStep(t) \/ ImportStep(t) \/ DeleteStep(t)
          \/ RenameStep(t) \/ ListStep(t) \/ CloseStep(t) \/ WriteStep(t) \/ ExportStep(t)
          \/ \E n \in Names : Callback(t, n)
          \/ Crash(t)
    \/ \E n \in Names : Grant(n)
    \/ \E u \in Tabs : Deliver(u)

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
(* Invariants (REQ-038).                                                   *)

\* At most one tab writes a directory, and only while it holds its lock.
NoWriteWithoutLock == ~g.badWrite
WritableHoldsLock == \A t \in Tabs : tab[t].writable => lock[tab[t].proj].holder = t

\* A tab never opens writable a directory that is importing, incomplete or
\* marked (create's own new, empty directory excepted).
NeverWritableUnfinished == ~g.badOpen

\* A directory that reads as a finished project has all its files: a
\* remove cut short never leaves a project with files missing.
NoTornProject == \A n \in Names : Kind(n) = "complete" => dir[n].files

\* No complete project is lost except by delete: every identity that was
\* committed and not deleted is held by a finished project. (Always at
\* least one complete project across a rename.)
NoProjectLost ==
    \A id \in g.live \ g.deleted : \E n \in Names : Kind(n) = "complete" /\ dir[n].id = id

\* At most one finished project holds an identity (always exactly one
\* complete project across a rename): violated, accepted, see below.
OneCompletePerIdentity ==
    \A n1, n2 \in Names : (n1 # n2 /\ Kind(n1) = "complete" /\ Kind(n2) = "complete") => dir[n1].id # dir[n2].id

\* A rename never copies a directory that is marked (a remove or a rename
\* cut short): the form's identity leaves the marker out, so only the look
\* under the lock refuses a marker-only cut.
NoRenameOfMarked == ~g.copiedMarked

\* A tab holds a project writable, between its requests, only while the
\* directory is a finished project (or create's own new, empty one): a
\* remove that failed part way does not leave it writable on a marked one.
WritableOnlyOnProjects ==
    \A t \in Tabs : (tab[t].writable /\ h[t].st = "idle") => Kind(tab[t].proj) \in {"complete", "empty"}

\* An export or duplicate's read is one state of the project, never a mix.
NoTornRead == ~g.torn
\* ... nor of a directory that is no finished project (a remove cut short).
NoUnfinishedRead == ~g.unfinished
\* ... nor a state a write in flight in another tab is part way through.
NoMidWriteRead == ~g.mid

\* A waiting tab's notice never names a rename that did not happen; and a
\* waiting tab is told a rename was one (cosmetic).
NoWrongNotice == ~g.wrongNotice
RenameNoticed == ~g.renamedNotice

\* Witnesses: violated when the run reaches what it names.
Witness_RenameDone == ~(\E t \in Tabs : RenameDone(t))
Witness_WaiterWritable == ~g.granted
Witness_Export == ~(\E t \in Tabs : h[t].op = "export" /\ h[t].st = "sigAfter")
Witness_TwoWaiters == ~(\E n \in Names : Len(lock[n].queue) >= 2)
Witness_TwoTabsOneName == ~(\E t, u \in Tabs : t # u /\ tab[t].proj # NoName /\ tab[t].proj = tab[u].proj)

=============================================================================
