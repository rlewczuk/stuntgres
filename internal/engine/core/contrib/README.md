# internal/engine/core/contrib

Installed contrib runtime bodies below core. Pure function recipes remain in
`functions`, providers in `extension`, and typed values in `sqltype`/storage
owners. This package never imports core or calls the root engine.

## Contract

`Runtime[A, H]` carries the statement host into the bodies behind
`exec.ContribRuntime` and `functions.ContribRuntime`, which are its methods.
Core returns it from `functionHost.Contrib` and, embedded in `contribRuntime`
with the contrib bodies that stay in core, from `statementHost.Contrib`. With H
a pointer type it is one pointer wide, so neither accessor allocates. Core's
`functionHost` implements the installed plan wrappers' declared validation
interfaces; they enter functions that take the statement host first.
Declaration validators authenticate current owner, epoch, provider,
formal/result generations and routine authority at the defined demand boundary.
Public names and extension membership alone never select executable capability.
Captured metadata does not retain an invocation or provider handle.

Logical models consume actual immutable captured roots and return detached owned
values. They do not claim physical PostgreSQL pages, WAL or OS activity. Nested
SQL uses `exec.NestedSQL` within the caller's admitted operation.

## Host and authority

`Host[A]` supplies current operation, I/O environments, private catalog/storage,
routine/write authority, scoped relation admission, owner cohorts, nested SQL and
dblink's caller authority, routine-environment entry and external-SQL holder.
Core implements it on `statementHost`. `Authority` is a value containing the
captured `access.View` and its `Environment`; the generic seam avoids per-row
boxing and does not transfer engine ownership.

## Locks

Calls enter with nothing held. `LockEngine`/`UnlockEngine` delimit
metadata windows; owner/engine capture takes the transaction owner first.
Inside a locked window use the already-locked projection, never an API that
recursively takes `Engine.Mu`.

Multi-owner capture acquires a stable sorted owner cohort before `Engine.Mu`.
Lock waits, nested SQL, maintenance-owner checks and model computation run
unlocked. Each scoped relation contribution is released on every exit, and
post-wait readmission rechecks original target/storage/provider authority.

## Testing

Pure value/model units live here; engine-host and admission/lifecycle tests
live in core and its `enginetests`. Public extension SQL belongs to the owning
reference package.
