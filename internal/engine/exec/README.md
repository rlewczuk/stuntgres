# internal/engine/exec

Query executor runtime and concrete evaluation context. It opens immutable bound
[`plan`](../plan/README.md) trees over captured sources, produces rows, handles
row-lock rechecks and evaluates expressions. Core owns admission, capture and
the publish step; this package never imports core or the root.

## What it owns

- `Source` describes captured relation/composite input. `State` owns one query
  invocation, `Stage` its producer state, and `Context` its current evaluation.
- Openers, nested/CTE row owners, stored-view producers and cursor-motion helpers
  retain exact source/frame membership and release resources at their own exits.
- Expression preflight builds private typed plans/folds before execution. Accepted
  artifacts carry source/occurrence provenance; a supplied expression
  cannot mint DEFAULT or fold authority.
- Routine frames/arguments and row-policy programs are invocation-owned. Selected
  routine identity and defining manifests are distinct from current admission.
  The checks that a captured routine descriptor still is the current declaration
  belong to [`routine`](../routine/README.md).
- Aggregate/window kernels own per-occurrence state and borrowed current-context
  finalization, never mutable state on a shared provider or definition.

## The host

`Host` is implemented by core's `statementHost`. Every method is called without
`Engine.Mu` held; host bodies own lock windows and return values, not engine
structs. Records store a host once, never per row. `FunctionHost` returns a
pointer-converted function host without allocating; `Context.FunctionHost`
resolves it through `LiveHost` and returns nil when detached. Host-backed function
nodes, including contrib function nodes, assert that value to their declared
Runtime and report their own detached error. Installed plan wrappers assert
their declared validation interfaces on the function host before opening their
function kernels. Executor-owned runtimes, including Sequence, retain executor
entry points; installed contrib evaluators assert their family's Runtime,
declared beside them, on the live host. They keep their own detached error;
core's `statementHost` implements each such Runtime. The installed extension evaluators are methods of `installedRuntime`
(a one-pointer view of `Context`), which `Context.Installed` returns as
`plan.InstalledRuntime`; its capability and family accessors return the same
value as their interfaces, and the evaluators are not methods of `Context`. `Context.FunctionPrologue` performs statement-entry work separately;
host lookup does not run it. `NestedSQL` lends the caller's
admitted statement and balanced lexical scope to SQL-executing functions.

A new builtin using this statement-state seam declares its Runtime in `functions`
and implements it on core's `functionHost`; it adds no forwarding method to
`Host` or `Context`.

Runtime contexts belong to current pulls/evaluations. Workload/pause activation
is granted by known-unlocked owners, not inherited from a retained definition.
Detaching or transferring a producer clears old scoped context/authority and
readmits the current request through the live host.

## Preparation

`Preparation` supports scope-free domain/generated/index/partition evaluation.
It is installed explicitly; absence is an error, not a default live authority.
`AcceptedDefaultSet` belongs to an accepted binding and authenticates the
canonical source-bound recipe before invocation. Planning and executable
admission remain separate from the publish step for accepted immutable folds.

## Expression preflight

Preflight recursively preserves lexical/formal demand, typed inputs, conditional
planning and selected provider identity. Strict-NULL simplification applies only
through each node's explicit contract; it cannot infer set cardinality or erase
independent current-authority checks. Execution-demand barriers prevent enclosing
planning from evaluating runtime-only work.

## Invariants

- A `Source` has one `Kind`, set where its payload is set. Only `Close` and a producer that materializes its own output change it. `Count` and `Row` switch on it and do not inspect payload fields to choose a case.
- No package-owned mutex. Host bodies and the lock manager own locks/waits;
  manager mutexes never nest under `Engine.Mu`.
- Captured snapshots/catalogs and published trees are immutable. Stable isolation
  retains roots/frontier; RC captures execution roots after relation admission.
  Cursors retain the producer's pair when borrowing a fresh operation host.
- Finite public results finalize before completion. Projection, sort, close,
  cancellation or publish step failure exposes no successful prefix. Result reads
  do not resume SQL, acquire grants or publish writes. Nested streaming SQL owns
  an active lexical scope and closes stages, CTEs and pins before restoration.
- Rowmarks follow admitted physical contributors after waits, without discovering
  new matches or resorting. Source occurrence/frame identity remains exact.
- Cancellation is polled at bounded work points. Close is idempotent and every
  terminal releases sources, imported state, memberships and pins.
- Retained admission slots borrow immutable values, never cache permissions.
- Parallel workers own private state/counters; the leader joins all work before
  shared cleanup or the publish step. Async requests are bounded and canceled/joined
  before scans end; pending control is never an expression error or EOF.
- Optimized candidate/index paths still evaluate the full semantic predicate and
  preserve ordinary order/errors. Unsupported proofs fall back to ordinary work.
  Served system-catalog sources attach a `CatalogRootSet` (`Source.CatalogRoots`)
  probed for safe same-usage equality conjuncts with deterministic collations in
  ascending row order; NULL probes yield empty selections, probe errors fall back
  to the full scan except root-build uniqueness (`23505`) and context errors.
- A simple FROM subquery or view publishes computed fields as deferred cells. Only
  the frame's column read resolves one; code that reads a produced row any other
  way settles its slots first, and no cell crosses a finalized boundary.
- Host/preparation interfaces are stored once, not allocated per row.

## Row-policy runtime

`RLSProgram` owns conjoined command groups. `EvaluateRowSecurity` is the shared
true-only evaluator; selection metadata and action capability gates are separate.
Statement Finish disposes programs outside `Engine.Mu`; the cursor/portal publish step
transfers them to the real producer owner.

## What stays in the engine

Statement dispatch, live authority, source/visibility capture, relation admission,
write staging, runtime callbacks, transaction completion and the final publish step.

## Testing

Pure preparation, source, cursor, preflight and aggregate ownership units live
here. Core tests cover real admission, transfer and the publish step. Worker tests
use joined deterministic controls and assert actual state rather than timing;
public SQL remains in reference packages under
[docs/TESTING.md](../../../docs/TESTING.md).
