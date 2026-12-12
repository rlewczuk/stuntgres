# internal/engine/remote

Host-supplied external SQL connections for physical sessions. It imports
lower catalog/execution/session contracts, never core, the driver or a network
library. Public standard-value records live in catalog; gateways own registration
and current FDW/caller authority.

`Holder` attaches before Open and tracks connection/pending membership. Open
requires an authentic provider token and exact live operation callback context;
a stale, sibling or canceled operation cannot publish. Every nonnil provider
return transfers cleanup responsibility, even alongside an error. Publication
validates under Session.Mu without application callbacks beneath it.

Holder.mu protects membership/generations; session locking precedes it. A
connection's command exclusion serializes commands and close, while its leaf
mutex protects cancellation/closing state, never I/O. Close cancels active work,
joins command/cancel completion, then closes/removes once. Explicit cancellation
does not fabricate context cancellation or SQLSTATE.

Already-owned commands may outlive a statement, never the physical session.
Terminal cleanup uses exact-session authority, closes/joins handles before End
completion and remains idempotent through later participant release. Results
carry owned text descriptors/cells; ordinary codecs own SQL conversion. No
handle, queue or context is catalog/Dump state.

Dblink and postgres_fdw reuse this Holder, not parallel resource registries.
Raw dblink links do not enlist in FDW transaction coordination. Reusable mapping
keys retain actual database/provider/mapping identity, not names or caller OIDs.
Core admits each caller, including reuse, and fences current metadata after
unlocked transport. Pending opens check the Holder generation. An operation-owned
link remains pending through command and close without entering the published
indices. Detached cleanup cancels it and joins its managed close before joining
the invocation; an Open returning after detachment cannot execute.
A lost persistent transport closes, but its handle keeps its index entry until
disconnect, replacement or detachment, so no query falls through to another.
Named dblink links also own a single-flight async state (`idle -> running -> ready -> sentinel -> idle`)
under `connection.mu`: the async worker inherits `connection.command`, drops interrupted
partial tuple batches before a terminal SQL error, and is joined via `connection.command`
and `cancels.Wait()` inside `closeWire` before `raw.Close`. Overlapping async sends and
synchronous `Execute` calls reject immediately while a flight is active or undrained, and
local context cancellation in `GetResult` aborts only the local wait without disturbing
the remote flight or closing the wire. Each persistent dblink connection also tracks its
libpq-formatted `lastError` under `connection.mu` (never serialized on Dump, cleared on
idle sync/async command start): async errors stay in `async.pendingError` until `IsBusy`
observes not-busy with no queued tuple results or `GetResult` drains the error, while
`ErrorMessage` reads `lastError` non-destructively under `connection.mu` without wire I/O.

Invalidation detaches reusable entries and marks active ones for retirement.
Replacement selects the authoritative connection membership, including detached
active links, and cancels/joins only after all Engine/Session/Holder/replacement
locks release. Failed prepublication controls preserve resources; another
database's links retain their own lifetime.

Connection-string parsing is syntax/credential precheck only: it never consults
network, files or environment. Host-reported actual authentication facts remain
independent of supplied password presence. Network/TLS/authentication belongs to
the application's transport, not this standard-value runtime.

## Testing

Pure registration/result/parser units exercise local contracts. Real transport,
authentication and composed ownership scenarios live in `reference/fixture` and
`reference/tables` with the pinned oracle; quick mode does not substitute a fake
remote source. Core tests cover publication and physical-session cleanup.
