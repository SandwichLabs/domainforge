---------------------------- MODULE DiskProjects ----------------------------
(***************************************************************************)
(* Disk projects in the playground (REQ-053; docs/playground.md, Disk      *)
(* projects): domainforge serve --project DIR answers /api/files for one   *)
(* project directory, the page's engine reads and writes it through        *)
(* store.HTTPBackend, and other writers (the CLI, the TUI, an editor, git) *)
(* write the same directory with no lock. Written before the code; the     *)
(* code's actions: Load is filesapi's tree (handler.go, lockFree in        *)
(* lease.go) and store.HTTPBackend.LoadTree; Begin is filesapi's begin     *)
(* and HTTPBackend.writable; WriteTemp is write; Rename is rename (to_if_  *)
(* match / to_if_absent: FixTarget); End is end and HTTPBackend.Close (the *)
(* bridge's Run exit); Expire is Project.live / the lease's timer          *)
(* (lease.go); FixCache is DiskSession.drop.                               *)
(*                                                                         *)
(* Where the code is finer than the model, always on the safe side:       *)
(* - HTTPBackend drops the kept tree at begin, before its first write is  *)
(*   sent, not at its first rename: earlier, so a full Load follows even  *)
(*   when the command stops between begin and its first rename.           *)
(* - End, like Expire, removes the lease's temps that still hold its      *)
(*   bytes (here tmp is NoVal at End already), and the directories it     *)
(*   made that are left empty (the model has no directories).             *)
(* - A command that holds the lease may Load again (a second open in one  *)
(*   command): it carries the lease and does not wait for it. Here a tab  *)
(*   holding the lease never Loads; that read sees its own writes, so it  *)
(*   is no torn read of another command's.                                *)
(* - A call that waited for the mutex past its deadline is refused, never *)
(*   done late: each step here is atomic and never late.                  *)
(*                                                                         *)
(* A page command is one bridge Run: Load (GET tree, or a 304 that reuses  *)
(* the tree the backend kept), then, if it writes, begin (the stamp of     *)
(* what it loaded, verified under the server's mutex, a lease back), then  *)
(* for each file it changes a write of a temp file (create-exclusive) and  *)
(* a rename of the temp over the target, then end. Each command here      *)
(* changes both files (a context rename: the new file written, the old one *)
(* removed, is the same shape), so a tree taken between its two renames is *)
(* torn. A command may also only read (validate, a snapshot's export).     *)
(*                                                                         *)
(* Abstractions (each an assumption, stated so a reader can weigh it):     *)
(* - The project is two files, each holding one of a few contents (Vals);  *)
(*   a stamp hashes contents, so it is the tree itself here, and a write   *)
(*   back of the same bytes (ABA) reads as no change, as the server's      *)
(*   hashes do. The real stamp is finer than the model's: it also hashes   *)
(*   names, kinds, link targets and a dot file's size and time (its bytes  *)
(*   are never read), so it tells apart trees the model calls equal; a     *)
(*   finer stamp only refuses more (begin, a 304), the safe direction.     *)
(* - Every /api/files call is one atomic step: the server holds the        *)
(*   project's mutex for the call. The external writer does not take that *)
(*   mutex (nothing locks against the CLI), and its write of one file is   *)
(*   one step (it renames a temp over the file, as model/apply.go does).   *)
(*   So a server call's precondition check and its rename are one step     *)
(*   here; in the code they are an Lstat and hash, then os.Root.Rename,    *)
(*   and an external write landing between those two is not caught (a      *)
(*   window of one syscall, not modelled).                                 *)
(* - The temp file is one per tab, created and renamed by that tab alone;  *)
(*   the tree leaves temps out. Its name, the random suffix and the         *)
(*   failure cleanup (Remove of the temp) are one step with the failure.    *)
(* - A lease's TTL (30 s, renewed by each call) is not timed: Expire may   *)
(*   take the lease from a holder between any two of its calls (a tab      *)
(*   frozen or closed, a long pause), and removes the temp that lease made. *)
(*   A command whose lease expired, or that a per-call precondition stops  *)
(*   part way (an external write after begin), leaves the files it already *)
(*   renamed, as a native write that fails part way does: NoTornRead is    *)
(*   about trees taken while a lease is live, never about that state.      *)
(* - A tree (Load) waits while another command holds the lease (bounded    *)
(*   in the code: files.busy after its wait; here it just waits).          *)
(* - Web Locks (domainforge:disk:ID) are the page's UX only (a second tab  *)
(*   opens read-only) and are not modelled: two profiles or two browsers   *)
(*   have none, so both tabs here may write.                               *)
(* - The conditional tree: the backend keeps the last full tree with the   *)
(*   stamp that reply carried, sends it as If-None-Match, and on a 304     *)
(*   reuses the kept tree. FixCache: a write of its own drops the kept      *)
(*   tree (the next Load is a full one); without it, it patches its own     *)
(*   writes into the kept tree and keeps end's stamp, which hides an       *)
(*   external write made during the lease.                                 *)
(*                                                                         *)
(* Not modelled: the external writer only rewrites the two files. It never *)
(* creates a file a command then creates (write's exclusive create, a      *)
(* rename's to_if_absent), never removes one a command removes (remove's   *)
(* if_match) and makes no directory; those preconditions are the same      *)
(* check as to_if_match on another state, and are filesapi's tests. Links, *)
(* case folding, caps and skipped entries are store tests.                 *)
(*                                                                         *)
(* Switches: FixTarget (rename's precondition names the target too:       *)
(* to_if_match / to_if_absent from Load's hashes; without it only the      *)
(* source, the command's temp, is checked), FixLease (begin, the lease and *)
(* a tree waiting for it; without it a mutex per call only), FixCache.     *)
(***************************************************************************)
EXTENDS Naturals

CONSTANTS
    Tabs,       \* the tabs (model values): two pages, possibly two browsers
    NoTab,      \* no tab holds the lease (a model value)
    Vals,       \* the contents a file can hold (numbers)
    MaxCmds,    \* commands each tab runs
    MaxExt,     \* writes by the external writer
    MaxExpire,  \* leases taken by expiry
    FixTarget,
    FixLease,
    FixCache

Files == {"a", "b"}
FileAt(i) == IF i = 1 THEN "a" ELSE "b"
NoVal == 99                          \* no temp file
NoTree == [f \in Files |-> NoVal]    \* no kept tree
Trees == [Files -> Vals]

VARIABLES
    disk,    \* file -> its contents on disk
    tmp,     \* tab -> its temp file's contents, or NoVal
    pc,      \* tab -> "idle", "loaded", "w" (write the temp), "r" (rename it), "end"
    at,      \* tab -> the file its write is on (1, 2)
    base,    \* tab -> the tree its command loaded, with its own renames applied (HTTPBackend's hashes)
    cache,   \* tab -> the tree the backend kept, or NoTree
    cstamp,  \* tab -> the stamp it sends as If-None-Match (a tree), or NoTree
    lease,   \* [holder, id]: the project's write lease
    mine,    \* tab -> the id of the lease its command holds (0: none)
    n,       \* tab -> commands started
    g        \* ghost: counters and what the invariants look at

vars == <<disk, tmp, pc, at, base, cache, cstamp, lease, mine, n, g>>

Init ==
    /\ disk = [f \in Files |-> 0]
    /\ tmp = [t \in Tabs |-> NoVal]
    /\ pc = [t \in Tabs |-> "idle"]
    /\ at = [t \in Tabs |-> 1]
    /\ base = [t \in Tabs |-> [f \in Files |-> 0]]
    /\ cache = [t \in Tabs |-> NoTree]
    /\ cstamp = [t \in Tabs |-> NoTree]
    /\ lease = [holder |-> NoTab, id |-> 0]
    /\ mine = [t \in Tabs |-> 0]
    /\ n = [t \in Tabs |-> 0]
    /\ g = [ext |-> 0, expires |-> 0, done |-> 0, lost |-> FALSE, torn |-> FALSE,
            stale |-> FALSE, conflict |-> FALSE, midConflict |-> FALSE, busy |-> FALSE,
            expired |-> FALSE, midExpired |-> FALSE, nm |-> FALSE]

\* t's command holds the project's live lease (always, without leases).
Live(t) == FixLease => (lease.holder = t /\ lease.id = mine[t])

\* u's command has renamed its first file and not its second, under a live
\* lease (without leases: at all).
MidWrite(u) == pc[u] \in {"w", "r"} /\ at[u] = 2 /\ (FixLease => lease.holder = u)

\* A call refused: the command stops, its temp removed, its lease let go
\* (end) if it is still its own.
Stop(t) ==
    /\ pc' = [pc EXCEPT ![t] = "idle"]
    /\ tmp' = [tmp EXCEPT ![t] = NoVal]
    /\ lease' = IF lease.holder = t /\ lease.id = mine[t]
                   THEN [lease EXCEPT !.holder = NoTab] ELSE lease
    /\ mine' = [mine EXCEPT ![t] = 0]

\* GET tree (If-None-Match: the kept stamp). It waits while a lease is held.
Load(t) ==
    /\ pc[t] = "idle" /\ n[t] < MaxCmds
    /\ lease.holder = NoTab
    /\ LET hit == cstamp[t] = disk
           view == IF hit THEN cache[t] ELSE disk
       IN /\ base' = [base EXCEPT ![t] = view]
          /\ cache' = [cache EXCEPT ![t] = view]
          /\ cstamp' = [cstamp EXCEPT ![t] = disk]
          /\ g' = [g EXCEPT !.torn = @ \/ \E u \in Tabs \ {t} : MidWrite(u),
                            !.stale = @ \/ view # disk,
                            !.nm = @ \/ hit]
    /\ pc' = [pc EXCEPT ![t] = "loaded"]
    /\ n' = [n EXCEPT ![t] = @ + 1]
    /\ UNCHANGED <<disk, tmp, at, lease, mine>>

\* A command that only reads ends after its Load.
ReadOnly(t) ==
    /\ pc[t] = "loaded"
    /\ pc' = [pc EXCEPT ![t] = "idle"]
    /\ UNCHANGED <<disk, tmp, at, base, cache, cstamp, lease, mine, n, g>>

\* POST begin {stamp}: refused files.busy while another lease is live, and
\* files.changed (model.conflict) when the tree is not the one loaded.
Begin(t) ==
    /\ pc[t] = "loaded"
    /\ IF ~FixLease
          THEN /\ pc' = [pc EXCEPT ![t] = "w"]
               /\ at' = [at EXCEPT ![t] = 1]
               /\ UNCHANGED <<tmp, lease, mine, g>>
          ELSE IF lease.holder # NoTab
          THEN /\ Stop(t)
               /\ g' = [g EXCEPT !.busy = TRUE]
               /\ UNCHANGED at
          ELSE IF disk # base[t]
          THEN /\ Stop(t)
               /\ g' = [g EXCEPT !.conflict = TRUE]
               /\ UNCHANGED at
          ELSE /\ lease' = [holder |-> t, id |-> lease.id + 1]
               /\ mine' = [mine EXCEPT ![t] = lease.id + 1]
               /\ pc' = [pc EXCEPT ![t] = "w"]
               /\ at' = [at EXCEPT ![t] = 1]
               /\ UNCHANGED <<tmp, g>>
    /\ UNCHANGED <<disk, base, cache, cstamp, n>>

\* POST write {path: the temp, data, lease}: create-exclusive.
WriteTemp(t) ==
    /\ pc[t] = "w"
    /\ IF ~Live(t)
          THEN /\ Stop(t)
               /\ g' = [g EXCEPT !.expired = TRUE]
          ELSE /\ \E v \in Vals : tmp' = [tmp EXCEPT ![t] = v]
               /\ pc' = [pc EXCEPT ![t] = "r"]
               /\ UNCHANGED <<lease, mine, g>>
    /\ UNCHANGED <<disk, at, base, cache, cstamp, n>>

\* POST rename {from: the temp, to, if_match (the temp's), to_if_match
\* (Load's hash of the target), lease}.
Rename(t) ==
    /\ pc[t] = "r"
    /\ LET f == FileAt(at[t]) IN
       CASE ~Live(t) ->
                 /\ Stop(t)
                 /\ g' = [g EXCEPT !.expired = TRUE]
                 /\ UNCHANGED <<disk, at, base, cache, cstamp>>
         [] tmp[t] = NoVal ->
                 /\ Stop(t)
                 /\ g' = [g EXCEPT !.conflict = TRUE]
                 /\ UNCHANGED <<disk, at, base, cache, cstamp>>
         [] FixTarget /\ disk[f] # base[t][f] ->
                 /\ Stop(t)
                 /\ g' = [g EXCEPT !.conflict = TRUE, !.midConflict = @ \/ at[t] = 2]
                 /\ UNCHANGED <<disk, at, base, cache, cstamp>>
         [] OTHER ->
                 /\ disk' = [disk EXCEPT ![f] = tmp[t]]
                 /\ g' = [g EXCEPT !.lost = @ \/ disk[f] # base[t][f]]
                 /\ base' = [base EXCEPT ![t][f] = tmp[t]]
                 /\ tmp' = [tmp EXCEPT ![t] = NoVal]
                 /\ IF FixCache
                       THEN /\ cache' = [cache EXCEPT ![t] = NoTree]
                            /\ cstamp' = [cstamp EXCEPT ![t] = NoTree]
                       ELSE /\ cache' = IF cache[t] = NoTree THEN cache
                                        ELSE [cache EXCEPT ![t][f] = tmp[t]]
                            /\ UNCHANGED cstamp
                 /\ at' = [at EXCEPT ![t] = @ + 1]
                 /\ pc' = [pc EXCEPT ![t] = IF at[t] = 2 THEN "end" ELSE "w"]
                 /\ UNCHANGED <<lease, mine>>
    /\ UNCHANGED n

\* POST end {lease}: lets the lease go (a lease already gone: nothing).
\* Without FixCache the backend keeps the stamp end returns.
End(t) ==
    /\ pc[t] = "end"
    /\ pc' = [pc EXCEPT ![t] = "idle"]
    /\ lease' = IF lease.holder = t /\ lease.id = mine[t]
                   THEN [lease EXCEPT !.holder = NoTab] ELSE lease
    /\ mine' = [mine EXCEPT ![t] = 0]
    /\ cstamp' = IF FixCache \/ cache[t] = NoTree THEN cstamp
                 ELSE [cstamp EXCEPT ![t] = disk]
    /\ g' = [g EXCEPT !.done = @ + 1]
    /\ UNCHANGED <<disk, tmp, at, base, cache, n>>

\* The lease's TTL runs out between two of its holder's calls; the server
\* removes the temp file that lease created.
Expire ==
    /\ FixLease /\ lease.holder # NoTab /\ g.expires < MaxExpire
    /\ pc[lease.holder] \in {"w", "r", "end"}
    /\ tmp' = [tmp EXCEPT ![lease.holder] = NoVal]
    /\ lease' = [lease EXCEPT !.holder = NoTab]
    /\ g' = [g EXCEPT !.expires = @ + 1, !.midExpired = @ \/ at[lease.holder] = 2]
    /\ UNCHANGED <<disk, pc, at, base, cache, cstamp, mine, n>>

\* The CLI, the TUI, an editor or git writes a file (no lock, no lease).
External ==
    /\ g.ext < MaxExt
    /\ \E f \in Files, v \in Vals :
          /\ v # disk[f]
          /\ disk' = [disk EXCEPT ![f] = v]
    /\ g' = [g EXCEPT !.ext = @ + 1]
    /\ UNCHANGED <<tmp, pc, at, base, cache, cstamp, lease, mine, n>>

Next ==
    \/ \E t \in Tabs : Load(t) \/ ReadOnly(t) \/ Begin(t) \/ WriteTemp(t) \/ Rename(t) \/ End(t)
    \/ Expire
    \/ External

Spec == Init /\ [][Next]_vars

TypeOK ==
    /\ disk \in Trees
    /\ \A t \in Tabs :
          /\ tmp[t] \in Vals \cup {NoVal}
          /\ pc[t] \in {"idle", "loaded", "w", "r", "end"}
          /\ at[t] \in {1, 2, 3}
          /\ base[t] \in Trees
          /\ cache[t] \in Trees \cup {NoTree}
          /\ cstamp[t] \in Trees \cup {NoTree}
    /\ lease.holder \in Tabs \cup {NoTab}

\* No rename lands over contents its command did not read (Load's, or its
\* own earlier write): another tab's or an external write is never lost.
NoLostUpdate == ~g.lost
\* No tree (a command's Load, a snapshot, an export) holds one file of a
\* command's write and not the other while that command's lease is live.
NoTornRead == ~g.torn
\* A Load sees the files as they are, whether it read the tree or a 304
\* let it reuse the kept one.
LoadSeesDisk == ~g.stale

Witness_Done == g.done < 2
Witness_Conflict == ~g.conflict
Witness_MidConflict == ~g.midConflict
Witness_Busy == ~g.busy
Witness_Expired == ~g.expired
Witness_MidExpired == ~g.midExpired
Witness_NotModified == ~g.nm

=============================================================================
