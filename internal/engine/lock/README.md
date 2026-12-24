# internal/engine/lock

Heavyweight lock manager below catalog/runtime layers. It depends on identity,
scalar and diagnostic facilities, never core, catalog or sessions.

## What it owns

`Manager` owns registered transaction/session tickets, typed resources/modes,
holder/wait queues, deadlock detection, grant journals/checkpoints, unique-key
claims, tuple/MultiXact state and immutable inspection snapshots.

`StartAcquire` atomically grants or enqueues a request; waiting and terminal
completion belong to that exact request generation. Savepoint checkpoints restore
ticket contributions, not a second engine undo journal. Scoped relation
contributions are independent of transaction-wide holds and release only their
own grant. Domain retirement is terminal lifetime, distinct from epoch fencing.

## What outlives a ticket

A ticket leads to its transaction owner and session, so only live transactions,
prepared ones included, may refer to it. Records that stay after the end refer to
the ticket's `Outcome`: its full XID, completion and whether its ownership has
ended. `End` drops the resources and row contributions of the ticket.

Row records (raw xmax, MultiXact members) are kept in one table for each relation,
by row and version. A record may be forgotten when all of these hold:

- a: the ownership of every member has ended;
- b: the ownership of the transaction that created the version has ended;
- c: the version is in no root of the installed heap, read after the record was listed;
- d: the transaction that took the version from the heap has ended;
- e: no snapshot, safe-snapshot builder or export can still read the old heap.

`EndedRowRecords` and `ForgetRowRecords` check a and b under `mu`, the second again
at removal. The engine checks c to e (`core/row_record_retirement.go`). Code that
takes versions from a heap must note the relation with `NoteRowRecordsLocked`,
and pass the `Outcome` of its own ticket: rule d depends on it, and at a rollback
the visibility registry has already forgotten the transaction.
VACUUM makes up for a missed note, but not for a relation that is not installed.
So one that has row records always has a note, or the ticket that made the first
of them still runs (`FirstRecords`). Three places keep that rule:

- the end of that ticket notes the relation if it is not installed;
- `replaceRelationsLocked`, which installs the relations, notes each that vanishes;
- a note of a relation that is not installed is used up only when no record is
  left. Records can still have a running member or creator then: a transaction
  that rolled back to a savepoint keeps them without a lock on the relation, so
  another session can drop it. `RowRecordOwners` returns those transactions, and
  the note goes back and waits for them.

There is one note for each relation, which waits for all its noting transactions
and snapshots. One ending transaction claims a ready note under `Engine.Mu` and
settles it alone. If the relation has been noted again by the time the heap is
read, it leaves all records to the new note, so that c and e hold together.

## Mutex ownership and lock order

`Manager.mu` guards manager maps, queues, journals and counters. Clients use
methods rather than touching state. No method runs a callback under it.
The manager mutex is innermost and never acquired under `Engine.Mu` or a session/
settings/registry mutex. Metadata capture and post-wait readmission are separate
engine windows; manager waits run outside all metadata locks.

Surrounding runtime order takes replacement/transaction-owner locks before
Engine, then Session/settings/local registry locks. Multi-owner capture discovers
pointers under the registry lock, releases it, then locks distinct owners in stable
order before Engine and revalidates the cohort. It never waits for peer admission
or completion while retaining the cohort.

Ticket atomics expose assigned XID/completion state without manager locking;
their engine-side updates still follow the owning publish protocol.

## Queues and waits

Conflicting acquisitions wait in arrival order, except for same-owner reentry
and compatible queue repairs. Already eligible, NOWAIT and try-lock requests
do not arm a wait timer. A queued request uses one timer for its lock deadline
and its one-shot deadlock check; the statement deadline and caller cancellation
continue to come from the operation's context.

Requests become terminal exactly once under `mu`: grant, deadline/cancel,
deadlock victim, ticket end or replacement fence. Retirement stops the timer and
cancellation registration; neither can affect a later request. Teardown
releases actual owned contributions and wakes waiters through the same queues.
Cancellation and fatal diagnostics retain their designated owner; SQLSTATE text
is not evidence of a manager event.

## Deadlock detection

An enqueue can repair a soft dependency cycle without aborting a waiter.
For timed SQL waits, the manager can abort a request only after its captured
`deadlock_timeout` has elapsed and the live wait graph still contains an
unavoidable cycle through that request. Eligible grants, cancellation and
expired deadlines are settled before selecting a victim. The check is not a
timeout on acyclic waits. A zero-delay manager policy checks immediately.

## Diagnostics

Inspection is a deliberate owned-value seam for tests/tooling. Snapshots borrow
no mutable manager maps or request state and never acquire engine authority.
Blocking/wait projection consumes actual registrations and queues, not inferred
SQL text or process state.

## What stays in the engine

Catalog-qualified relation/type/object admission, statement scopes, transaction
completion, visibility and `pg_locks` projection. The manager arbitrates resources;
it does not validate catalog authority or execute SQL.

## Testing

Pure fixtures mint tickets/resources from an `ids.Domain` without an engine.
Tests observe the exact queued request and use deterministic deadline/virtual-time
controls rather than sleeps. Join every worker and assert on the test goroutine.
Core tests cover real scope/admission/publish integration; public SQL remains
in reference locking/session packages.
