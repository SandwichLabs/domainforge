---------------------------- MODULE SessionSwitch ----------------------------
(***************************************************************************)
(* The TUI's session switch (internal/tui): Bubble Tea's Update loop takes *)
(* one message at a time; commands run concurrently once Update returns    *)
(* (each a goroutine here); the user types keys; switchTo (projects.go:    *)
(* 491-547) rebuilds the model on another project's session.               *)
(*                                                                         *)
(* What is modelled:                                                       *)
(* - keys: "w" starts a write (runOp, data.go:271-331: busy++, the         *)
(*   executor's write lock), "r" a read of the project (readOp, data.go:   *)
(*   345-371: the read lock, the context checked once the lock is held,    *)
(*   cancelled by the switch), "e" $EDITOR (runEditor, model.go:1050-1060: *)
(*   the terminal handed over, editorMsg back, whose callback starts a     *)
(*   write), "f" $EDITOR on a file (EditFile: no callback, a reload of    *)
(*   what it wrote), "o" an open in Projects (switchTo at once), "c" a new *)
(*   project                                                               *)
(*   (createProject: init, then switchTo from its then, projects.go:753,   *)
(*   inside onOpDone), "n" any other key;                                  *)
(* - the poll timer (pollTickMsg, a session timer that survives a switch)  *)
(*   starting pollCmd (data.go:516-526), and the snapshot load after a     *)
(*   write or a switch (loadCmd, data.go:529-538): reads with no context;  *)
(* - held input (input.go: onInput 16-21, mustHold 132, gated 148, hold    *)
(*   170, replay 200-209): a key is held while gated or while keys are     *)
(*   held before it, and a replay dispatches held keys until one gates;    *)
(* - results tagged with their session's epoch, dropped when stale         *)
(*   (model.go:442-464); editorMsg carries its own (onEditor, 631-657).    *)
(* - switchTo: reads cancelled (rctx), epoch + 1, the keys held so far     *)
(*   kept, input held until the new snapshot (reloadW), the old files      *)
(*   released under the old executor's write lock (release,                *)
(*   projects.go:524-527, executor.close).                                 *)
(* Not modelled: reads of the schema database (no lock: they run on the    *)
(* old Deps.Schema, whose Close, when the new project's configuration      *)
(* builds another, is database/sql's: queries in flight finish); a switch  *)
(* that fails to open (no switch, an error shown); the palette and mouse   *)
(* (they reach the same dispatch).                                         *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
    MaxKeys,     \* keys the user types
    MaxSwitches, \* "o" keys among them
    MaxTicks,    \* poll timer ticks
    FixEditor,   \* the editor gates input until its result (V1: Model.editing)
    FixClosed    \* a closed session's executor runs no read (V1: executor.closed)

Keys == {"w", "r", "e", "f", "o", "c", "n"}
Kinds == {"write", "create", "read", "load", "poll", "release", "editor", "editfile"}
SwitchKeys == {"o", "c"}

VARIABLES
    inbox,    \* the messages Update has yet to take, in order
    epoch,    \* Model.epoch
    busy,     \* Model.busy
    reloadW,  \* Model.reloadW
    editing,  \* Model.editing (only with FixEditor)
    keybuf,   \* Model.keybuf: held keys
    inUpdate, \* Update is replaying held keys (one dispatch per step)
    cmds,     \* commands in flight: [id, kind, ep, st]
    exec,     \* epoch -> [readers, writer, closed]: the session's executor
    cancelled,\* epochs whose reads were cancelled (rctx)
    term,     \* "tui", or "editor" while $EDITOR has the terminal
    g         \* ghost: counters and what the invariants look at

vars == <<inbox, epoch, busy, reloadW, editing, keybuf, inUpdate, cmds, exec, cancelled, term, g>>

Epochs == 0..MaxSwitches
NewExec == [readers |-> 0, writer |-> FALSE, closed |-> FALSE]

Gated == busy > 0 \/ reloadW \/ (FixEditor /\ (editing \/ g.editLoad))

TypeOK ==
    /\ epoch \in Epochs /\ busy \in Nat /\ reloadW \in BOOLEAN /\ editing \in BOOLEAN
    /\ \A c \in cmds : c.kind \in Kinds /\ c.ep \in Epochs
    /\ term \in {"tui", "editor"}

Init ==
    /\ inbox = <<>>
    /\ epoch = 0 /\ busy = 0 /\ reloadW = FALSE /\ editing = FALSE
    /\ keybuf = <<>> /\ inUpdate = FALSE
    /\ cmds = {}
    /\ exec = [e \in Epochs |-> NewExec]
    /\ cancelled = {}
    /\ term = "tui"
    /\ g = [id |-> 0, typed |-> 0, switches |-> 0, ticks |-> 0,
            crossApply |-> FALSE, writeSpan |-> FALSE, misplaced |-> FALSE,
            readAfterClose |-> FALSE, writeAfterClose |-> FALSE,
            dropped |-> FALSE, heldAcross |-> FALSE,
            lgen |-> 0, editLoad |-> FALSE, pendingReload |-> FALSE, staleKey |-> FALSE]

\* A new command of kind k on session e (it runs once Update returns).
Cmd(k, e, id) == [id |-> id, kind |-> k, ep |-> e, st |-> "new", gen |-> 0]
\* A snapshot load, numbered (Model.gen): onSnapshot takes only the latest.
LoadCmd(e, id, n) == [Cmd("load", e, id) EXCEPT !.gen = n]

-----------------------------------------------------------------------------
(* The user types a key (while the terminal is the TUI's). Each key       *)
(* records how many switch keys were typed before it: the session it is   *)
(* aimed at.                                                               *)

Type(k) ==
    /\ term = "tui"
    /\ g.typed < MaxKeys
    /\ k \in SwitchKeys => g.switches < MaxSwitches
    /\ inbox' = Append(inbox, [type |-> "key", k |-> k, sw |-> g.switches, ep |-> 0])
    /\ g' = [g EXCEPT !.typed = @ + 1, !.switches = IF k \in SwitchKeys THEN @ + 1 ELSE @]
    /\ UNCHANGED <<epoch, busy, reloadW, editing, keybuf, inUpdate, cmds, exec, cancelled, term>>

\* The poll timer fires (model.go:596-597): a session timer, never stale.
Tick ==
    /\ g.ticks < MaxTicks
    /\ inbox' = Append(inbox, [type |-> "tick", k |-> "n", sw |-> 0, ep |-> 0])
    /\ g' = [g EXCEPT !.ticks = @ + 1]
    /\ UNCHANGED <<epoch, busy, reloadW, editing, keybuf, inUpdate, cmds, exec, cancelled, term>>

-----------------------------------------------------------------------------
(* Dispatching one key (Model.dispatch), as Update does: the effects on   *)
(* the model and the commands it returns. Written as the new values of   *)
(* epoch, busy, reloadW, editing, cmds, cancelled, g given a key k.       *)

\* switchTo (projects.go) with g1 the ghost so far, b the busy count then
\* C the commands so far and Q the messages still to come: a write of this
\* session in flight would span it.
DoSwitch(g1, b, C, Q) ==
    /\ g' = [g1 EXCEPT !.id = @ + 2, !.lgen = @ + 1,
             !.writeSpan = @ \/ b > 0 \/ (\E c \in C : c.kind \in {"write", "create"} /\ c.ep = epoch)
                             \/ (\E i \in DOMAIN Q : Q[i].type = "done" /\ Q[i].ep = epoch)]
    /\ cancelled' = cancelled \cup {epoch}
    /\ epoch' = epoch + 1
    /\ busy' = 0 /\ editing' = FALSE   \* fresh := New(o): the model starts again
    /\ reloadW' = TRUE
    /\ cmds' = C \cup {Cmd("release", epoch, g1.id + 1), LoadCmd(epoch + 1, g1.id + 2, g1.lgen + 1)}
    /\ UNCHANGED exec

Dispatch(key) ==
    LET k == key.k
        id == g.id + 1
        g1 == [g EXCEPT !.id = id, !.misplaced = @ \/ key.sw # epoch, !.staleKey = @ \/ g.pendingReload,
                        !.heldAcross = @ \/ (key.held /\ key.sw > 0)] IN
    CASE k = "w" ->
            /\ busy' = busy + 1 /\ cmds' = cmds \cup {Cmd("write", epoch, id)}
            /\ g' = g1 /\ UNCHANGED <<epoch, reloadW, editing, cancelled, exec>>
      [] k = "r" ->
            /\ cmds' = cmds \cup {Cmd("read", epoch, id)}
            /\ g' = g1 /\ UNCHANGED <<epoch, busy, reloadW, editing, cancelled, exec>>
      [] k = "f" ->   \* $EDITOR on a file (EditFile: the Source tab's E): it writes the file itself
            /\ editing' = TRUE /\ cmds' = cmds \cup {Cmd("editfile", epoch, id)}
            /\ g' = g1 /\ UNCHANGED <<epoch, busy, reloadW, cancelled, exec>>
      [] k = "e" ->
            /\ editing' = TRUE /\ cmds' = cmds \cup {Cmd("editor", epoch, id)}
            /\ g' = g1 /\ UNCHANGED <<epoch, busy, reloadW, cancelled, exec>>
      [] k = "o" ->   \* an open in Projects (openProject): switchTo at once
            DoSwitch(g1, busy, cmds, inbox)
      [] k = "c" ->   \* a new project (createProject): init, then switchTo from its then
            /\ busy' = busy + 1 /\ cmds' = cmds \cup {Cmd("create", epoch, id)}
            /\ g' = g1 /\ UNCHANGED <<epoch, reloadW, editing, cancelled, exec>>
      [] OTHER ->
            /\ g' = g1 /\ UNCHANGED <<epoch, busy, reloadW, editing, cancelled, exec, cmds>>

-----------------------------------------------------------------------------
(* Update takes the next message (model.go:551-626).                       *)

Stale(m) == m.type \in {"done", "snapshot", "read", "stamp"} /\ m.ep # epoch

Take ==
    /\ term = "tui" /\ ~inUpdate /\ inbox # <<>>
    /\ LET m == Head(inbox) IN
       /\ inbox' = Tail(inbox)
       /\ IF Stale(m) THEN
             /\ g' = [g EXCEPT !.dropped = TRUE]
             /\ UNCHANGED <<epoch, busy, reloadW, editing, keybuf, inUpdate, cmds, exec, cancelled>>
          ELSE CASE m.type = "key" ->
                      \* onInput (input.go:16-21): held, or dispatched now
                      IF Gated \/ keybuf # <<>>
                         THEN /\ keybuf' = Append(keybuf, m)
                              /\ UNCHANGED <<epoch, busy, reloadW, editing, inUpdate, cmds, exec, cancelled, g>>
                         ELSE /\ Dispatch([k |-> m.k, sw |-> m.sw, held |-> FALSE])
                              /\ UNCHANGED <<keybuf, inUpdate>>
                 [] m.type = "tick" ->   \* pollCmd on the session of now
                      /\ cmds' = cmds \cup {Cmd("poll", epoch, g.id + 1)}
                      /\ g' = [g EXCEPT !.id = @ + 1]
                      /\ UNCHANGED <<epoch, busy, reloadW, editing, keybuf, inUpdate, exec, cancelled>>
                 [] m.type = "done" /\ m.k = "c" -> \* onOpDone (model.go:714-762): busy - 1, then its then: switchTo
                      /\ DoSwitch(g, busy - 1, cmds, Tail(inbox))
                      /\ UNCHANGED <<keybuf, inUpdate>>
                 [] m.type = "done" ->   \* onOpDone: a reload follows; no replay
                      /\ busy' = busy - 1 /\ reloadW' = TRUE
                      /\ cmds' = cmds \cup {LoadCmd(epoch, g.id + 1, g.lgen + 1)}
                      /\ g' = [g EXCEPT !.id = @ + 1, !.lgen = @ + 1]
                      /\ UNCHANGED <<epoch, editing, keybuf, inUpdate, exec, cancelled>>
                 [] m.type = "snapshot" /\ m.sw # g.lgen -> \* a newer load is on its way: dropped
                      UNCHANGED <<epoch, busy, reloadW, editing, keybuf, inUpdate, cmds, exec, cancelled, g>>
                 [] m.type = "snapshot" -> \* onSnapshot (model.go:660-696): reloadW and editLoad off, replay
                      /\ reloadW' = FALSE /\ inUpdate' = TRUE
                      /\ g' = [g EXCEPT !.editLoad = FALSE, !.pendingReload = FALSE]
                      /\ UNCHANGED <<epoch, busy, editing, keybuf, cmds, exec, cancelled>>
                 [] m.type = "read" ->   \* the readMsg case (data.go:582-589): replay
                      /\ inUpdate' = TRUE
                      /\ UNCHANGED <<epoch, busy, reloadW, editing, keybuf, cmds, exec, cancelled, g>>
                 [] m.type = "stamp" ->
                      UNCHANGED <<epoch, busy, reloadW, editing, keybuf, inUpdate, cmds, exec, cancelled, g>>
                 [] m.type = "editor" /\ FixEditor /\ m.ep # epoch -> \* V1: a stale editorMsg only cleans up
                      UNCHANGED <<epoch, busy, reloadW, editing, keybuf, inUpdate, cmds, exec, cancelled, g>>
                 [] m.type = "editor" /\ m.k = "f" -> \* EditFile's: a reload of what it wrote; V1 holds input until it lands
                      /\ editing' = FALSE
                      /\ cmds' = cmds \cup {LoadCmd(epoch, g.id + 1, g.lgen + 1)}
                      /\ g' = [g EXCEPT !.id = @ + 1, !.lgen = @ + 1, !.editLoad = FixEditor, !.pendingReload = TRUE,
                                       !.crossApply = @ \/ m.ep # epoch]
                      /\ inUpdate' = ~FixEditor  \* before V1: replayed at once
                      /\ UNCHANGED <<epoch, busy, reloadW, keybuf, exec, cancelled>>
                 [] m.type = "editor" -> \* the editorMsg case (onEditor, model.go:631-657): its callback starts a write
                      /\ editing' = FALSE
                      /\ busy' = busy + 1
                      /\ cmds' = cmds \cup {Cmd("write", epoch, g.id + 1)}
                      /\ g' = [g EXCEPT !.id = @ + 1, !.crossApply = @ \/ m.ep # epoch]
                      /\ inUpdate' = FixEditor  \* V1: the editor's result replays the held input
                      /\ UNCHANGED <<epoch, reloadW, keybuf, exec, cancelled>>
    /\ UNCHANGED term

\* One step of a replay (input.go:200-209), inside the same Update.
Replay ==
    /\ inUpdate
    /\ IF ~Gated /\ keybuf # <<>>
          THEN /\ Dispatch([k |-> Head(keybuf).k, sw |-> Head(keybuf).sw, held |-> TRUE])
               /\ keybuf' = Tail(keybuf)
               /\ UNCHANGED inUpdate
          ELSE /\ inUpdate' = FALSE
               /\ UNCHANGED <<epoch, busy, reloadW, editing, keybuf, cmds, exec, cancelled, g>>
    /\ UNCHANGED <<inbox, term>>

-----------------------------------------------------------------------------
(* Commands run once Update has returned.                                  *)

Ready(c) == c.st = "new" /\ ~inUpdate
Upd(c, st) == cmds' = (cmds \ {c}) \cup {[c EXCEPT !.st = st]}

\* Taking a lock of session e's executor.
CanRead(e) == ~exec[e].writer
CanWrite(e) == ~exec[e].writer /\ exec[e].readers = 0

Run(c) ==
    LET e == c.ep IN
    \/ \* runOp: under the write lock, the result tagged with its epoch
       /\ c.kind \in {"write", "create"} /\ Ready(c) /\ CanWrite(e)
       /\ exec' = [exec EXCEPT ![e].writer = TRUE]
       /\ g' = [g EXCEPT !.writeAfterClose = @ \/ exec[e].closed]
       /\ Upd(c, "locked")
       /\ UNCHANGED inbox
    \/ /\ c.kind \in {"write", "create"} /\ c.st = "locked"
       /\ exec' = [exec EXCEPT ![e].writer = FALSE]
       /\ cmds' = cmds \ {c}
       /\ inbox' = Append(inbox, [type |-> "done", k |-> IF c.kind = "create" THEN "c" ELSE "n", sw |-> 0, ep |-> e])
       /\ UNCHANGED g
    \/ \* readOp: the read lock, then the context; loadCmd and pollCmd: no context
       /\ c.kind \in {"read", "load", "poll"} /\ Ready(c) /\ CanRead(e)
       /\ exec' = [exec EXCEPT ![e].readers = @ + 1]
       /\ LET runs == ~(c.kind = "read" /\ e \in cancelled) /\ ~(FixClosed /\ exec[e].closed) IN
          g' = [g EXCEPT !.readAfterClose = @ \/ (runs /\ exec[e].closed)]
       /\ Upd(c, "locked")
       /\ UNCHANGED inbox
    \/ /\ c.kind \in {"read", "load", "poll"} /\ c.st = "locked"
       /\ exec' = [exec EXCEPT ![e].readers = @ - 1]
       /\ cmds' = cmds \ {c}
       /\ inbox' = Append(inbox, [type |-> CASE c.kind = "read" -> "read"
                                             [] c.kind = "load" -> "snapshot"
                                             [] OTHER -> "stamp",
                                  k |-> "n", sw |-> c.gen, ep |-> e])
       /\ UNCHANGED g
    \/ \* release: the old files closed under the write lock
       /\ c.kind = "release" /\ Ready(c) /\ CanWrite(e)
       /\ exec' = [exec EXCEPT ![e].closed = TRUE]
       /\ cmds' = cmds \ {c}
       /\ UNCHANGED <<inbox, g>>
    \/ \* $EDITOR: Bubble Tea hands the terminal over; Update waits
       /\ c.kind \in {"editor", "editfile"} /\ Ready(c) /\ term = "tui"
       /\ term' = "editor"
       /\ Upd(c, "running")
       /\ UNCHANGED <<exec, inbox, g>>
    \/ /\ c.kind \in {"editor", "editfile"} /\ c.st = "running"
       /\ term' = "tui"
       /\ cmds' = cmds \ {c}
       /\ inbox' = Append(inbox, [type |-> "editor", k |-> IF c.kind = "editfile" THEN "f" ELSE "n", sw |-> 0, ep |-> e])
       /\ UNCHANGED <<exec, g>>

Step(c) ==
    /\ Run(c)
    /\ UNCHANGED <<epoch, busy, reloadW, editing, keybuf, inUpdate, cancelled>>
    /\ (c.kind \in {"editor", "editfile"} \/ UNCHANGED term)

Next ==
    \/ \E k \in Keys : Type(k)
    \/ Tick
    \/ Take
    \/ Replay
    \/ \E c \in cmds : Step(c)

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
(* Invariants (REQ-038).                                                   *)

\* No result of an old session is applied: stamped results are dropped by
\* epoch; one without (editorMsg) must never cross a switch.
NoOldResultApplied == ~g.crossApply

\* No write spans a switch: when switchTo runs, no write of the session is
\* in flight (busy, a write running, or its result not yet taken).
NoWriteSpansSwitch == ~g.writeSpan

\* Held input never replays into the old session (nor typed-after input
\* into it): every key is dispatched in the session it was typed for,
\* the one after every switch key typed before it, in order.
KeysLandWhereTyped == ~g.misplaced

\* No read of a session's project runs once its files are closed; no write
\* either.
NoReadAfterClose == ~g.readAfterClose

\* A key held behind $EDITOR on a file is dispatched only after the reload
\* of what the editor wrote: it acts on the edited model.
KeysSeeTheEditorsFile == ~g.staleKey
NoWriteAfterClose == ~g.writeAfterClose

\* Witnesses: violated when the run reaches what they name.
Witness_Switched == epoch = 0
Witness_StaleDropped == ~g.dropped
Witness_HeldAcrossSwitch == ~g.heldAcross

=============================================================================
