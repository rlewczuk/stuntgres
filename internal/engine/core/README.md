# internal/engine/core

Core is the engine runtime: `Engine`, `Engine.Mu`, catalog/storage ownership,
statement admission and scopes, transaction lifecycle, sessions and TEMP,
prepared SQL, cursors, query/DML orchestration, procedural runtime and protocol.
It imports lower packages, never the root or a statement family. Family executors
call its exported API; the root composes them.

## Hooks

`NewEngine` seeds stores, settings, visibility, locks, roles, providers and builtin
catalog state. Feature-owned providers register before builtin providers.
Composition installs two fixed hooks:

- `Engine.Statements` dispatches family statements. `Execute` is entered with
  nothing held. `ExecuteLocked` is a lock-domain continuation entered with
  `Engine.Mu` held and releases it on every handled return.
- `Engine.Factory` constructs composed private template seeds and Restore stages.

Cross-family orchestration belongs here; feature decisions remain in their
owners. Core runtime leaves (`catalogrt`, `contrib`, `explain`, `inquiry`,
`nativetrig`, `stats`, `tsearch`) own focused implementations behind core hosts.

## Cluster and logical database ownership

A Driver DSN owns one pointer-stable `DatabaseCluster`: shared metadata mutex,
role authority and database registry. Local engines share those cluster inputs
but own independent catalog domains, storage, visibility, replacement gates and
session resources. Equal local numbers never authorize cross-database use.
The shared publish step prepares every affected immutable root before installation.

Physical startup reserves an exact database/principal admission before callbacks;
private maintenance/Restore sessions have distinct ownership and are not public
connections. Database retirement drains exact-incarnation resources before its
terminal publish step. Template copying and native replacement remint local
ownership rather than importing sessions, handles or runtime monitoring history.

The sparse resident buffer cache is a leaf below the cluster mutex. Autoprewarm
publishes detached coordinates under that mutex; database replacement and
retirement discard only the affected incarnation's coordinates. The recurring
timer refers to the cluster weakly, not through a connection or catalog root.

## Hosts

- `BindingHost`: `analyze.Host`.
- `DDLHost`: `ddl.Host`, `schemadef.ConfigurationHost`, `ddl.Allocator`,
  `ddl.CommandRecorder`, `table.TypedResolver`, `index.KeyHost`,
  `extension.DictionaryCompiler`.
- `plHost`: `proc.PLHost`.
- `sessionHost`: `session.Host`.
- `statementHost`: `exec.Host`, `exec.NestedSQL`, `dml.Host`, `dml.FinishHost`,
  `index.WriteHost`, `index.MaintenanceHost`, `partition.RecipeHost`, `table.CheckRecipeHost`,
  `regobj.NoticeHost`, `fdw.WriteRuntime`, `explain.Host`, `index.UtilitySnapshotHost`, `analyze.AcceptedDefaultHost`, `inquiry.CatalogHost`,
  `inquiry.SessionHost`, `contrib.Host[AuthorizationView]`,
  `nativetrig.Host[AuthorizationView]`, `plannerstats.Host[AuthorizationView]`,
  `tsearch.Host[AuthorizationView]`, and the executor's per-family contrib
  Runtimes (`exec.PgstattupleRuntime`, `exec.DblinkRuntime`, …; checked in
  `contrib_statement_host.go`).
- `functionHost`: `functions.FunctionHost`, the host-backed function Runtimes
  and the capability accessors that hand out leaf runtimes (`inquiry`,
  `contrib.Runtime`, `tsearch.Runtime`).
- `statisticsSnapshotHost`: `plannerstats.SnapshotHost`.
- `statisticsSnapshotBindingHost`: `analyze.Host`.

`catalogRuntime` implements `catalogrt.Host` for a `catalogrt.Runtime` capture.
Implementations use subpackage types directly.

Family-owned stage slots are typed (`CatalogStage.Slots.Extension` is
`extension.Stage`); core does not inspect the extension slot, and its owner
recovers the concrete host through one checked helper that reports nil, foreign
or mismatched slots as errors. Statement slots on `StatementScope` are typed.

## Utility admission

A command from any route, top level or nested, passes `utilityEligibility`
(25006, then 25001) before event triggers, name lookup and locks. It is checked
once, so its own event triggers cannot make it fail; `executeStatement` checks a
nested command only when its route did not. `Traits.OutsideBlock` lists the
commands refused there with 25001. The others (VACUUM, bare CLUSTER, DISCARD ALL,
REINDEX, DETACH CONCURRENTLY, subscriptions) call `PreventInTransactionBlock`
where their options or targets are known. Only `CompleteClusterTarget` and the
two-phase controls build this refusal themselves.

A block-only command that stays in one transaction ends with
`CommitAfterExecute`, so another one can follow in the same extended cycle.

## Owner environment of maintenance commands

Code that a relation's owner supplied never runs as the role of the maintenance
command. `StatementScope.EnterMaintenanceOwner` (or its `WithMaintenanceOwner`
wrappers) switches to the owner, sets `search_path` to `pg_catalog, pg_temp` and
detaches the settings. Every evaluation enters it, not every command: index
builds and predicates, the comparison of amcheck, expressions of extended
statistics, the population of materialized views. Merges of rows that a
statement wrote stay with its role. Inside, `op.Restricted` refuses SET ROLE and
SET SESSION AUTHORIZATION, temporary relations, deferred constraint events and
session-level commands such as PREPARE, DISCARD and WITH HOLD cursors. Defer
`leave` at once: it restores everything on success, error, cancellation and
panic, and cannot fail. Take `Engine.Mu` and capture authority again after
entering, and publish after leaving.

`Engine.AuthorizationLocked` answers as the innermost frame: the actor of a
running referential action (`ForeignKeyActionAuth`, the referencing table's
owner), else the definer or maintenance owner, else the session's role. Entering
a definer function, a maintenance owner or the XML mapping of a schema or
database, and firing an event without an actor, clears an enclosing actor. That
goes through `replaceActor`, never by assignment. `RoutineAuth`
and the visibility capture outlive an action and use `invokerAuthorizationLocked`,
which leaves the actor out. `CaptureCommentSnapshotLocked` captures the actor's
rights and path, so an action has its own `Inquiry`, spellings and catalog input
resolvers at every isolation level (`BeginForeignKeyActionSnapshot`).

`localUserChange` decides whether the session's identity may change: not under a
definer function or an actor, nor in maintenance that started under one. An
AFTER event of an action whose owner already acts is fired without an actor, as
PostgreSQL fires it without a local user change, so SET ROLE stays allowed there.
What such an event, or a frame that cleared the actor, queues keeps the role
that queued it (`ownEventQueuer`). If another role acts when it fires, it runs
under a local user change to the queuer (`enterQueuer`), not under an actor: an
actor admits only the action's own writes.

## Statement scope layout

- `StatementScope` directly embeds the lifetime containers `lexicalState` and
  `pendingState`; `lexicalState` embeds `commandState`. Command scratch swaps
  per command (`ruleScratch`/`installRuleScratch`), lexical state per SQL
  routine activation. `sqlRoutineScratch` saves one `lexicalState` value and
  slot-derived values, plus a transaction reference compared after the
  body, never installed. `BeginPLException` saves pending state through
  `checkpointPending`; `EndPLException` restores it on rollback and
  `resetPLSegment` clears it at a transaction boundary.
- `plpgsql_template.go`, `plpgsql_retained.go` and `plpgsql_direct.go` reuse the
  analysis of simple PL expressions; the contract is in
  [PG18-ARCH-ROUTINE-EXECUTION §5.1](../../../docs/design/PG18-ARCH-ROUTINE-EXECUTION.md).
- A field belongs to a container exactly when its operations apply to all of it.
  Add a field to `lexicalState` only if a nested routine body must not see the
  caller's value, and to `pendingState` only if exception rollback must undo it
  and a transaction boundary must clear it. `checkpointPending` isolates mutable
  references by cloning or capacity-fencing them; `BeginPLException` separately
  makes the live journal copy-on-write. Later appends and mutations must not
  alter the saved prefix or its retained state. Rollback preserves the identity
  of live slots where their restoration contract requires it.
- Pending catalog changes live in two journals: the running statement's own and
  its transaction's. Both fields are unexported behind types of `session`; only
  these methods of `StatementScope` choose between them (`statement_catalog.go`):

  | Method | Use |
  | --- | --- |
  | `PendingCatalog()` | Read. The statement's own journal, else the transaction's. Clone it to prepare a change that may fail. |
  | `InstallCatalog(j)` | Make a finished candidate the statement's own journal. |
  | `CandidateCatalog()` | A journal to change: the own one, else an uninstalled clone. Install it once the change succeeded. |
  | `EditCatalog()` | The own journal, for changes in place; installs a clone on first use. Nothing else may change a journal in place. |
  | `StatementChangesCatalog()` | Whether the statement has changes that its transaction lacks. |
  | `StatementCatalog()` | The own journal or nil. Only to ask whether there is one, and to settle or undo the statement. |

  An operation without a scope at hand uses `OperationCatalog` and
  `installOperationCatalog`. A statement's changes reach the transaction's journal
  only when it finishes or its PL transaction segment ends. While it runs, that
  journal is replaced only without a change of content, through
  `RebaseJournalRoles` and `ProjectJournal`, or by physical GIN cleanup. Code that
  means the transaction itself says so with `Owner.Journal()`. Never compare
  journal pointers to learn whether the catalog changed: a role rebase replaces the
  pointer; compare `OverlayIdentity`.
- Containers are data only. They declare no methods: `statementHost` and
  `functionHost` are defined types over `StatementScope` and would receive
  promoted methods.
- A concern with more than one field is a component: a named field of an
  unexported struct type declared in `statement_scope_state.go`, whose methods
  have the component as receiver. Named groups within a lifetime container
  follow that container's lifetime. Independent components outside containers
  are not saved or restored as a whole by lexical activation or a checkpoint;
  their own resets and explicit partial restoration still apply. If the whole
  concern needs either container's operations, it belongs in that container.
- A method whose body does not use its receiver is a package function. A method of `StatementScope` or `Engine` whose only use of the receiver is one component is a method of that component's type, and callers name the component (`s.stmtStats.recordStatementCounters(v)`).
- Feature state that one family or leaf package owns is a slot (see
  [Hosts](#hosts)), not an independent component.
- Because the module language version is below Go 1.27, a composite literal
  cannot set a promoted field: inside core write
  `StatementScope{lexicalState: lexicalState{Input: in}}`; outside core assign
  after the literal (`scope.Input = in`).

## Lock order

`replacementMu` and `TransactionOwner.Mu` precede `Engine.Mu`, which precedes
`Session.Mu`, `SettingsStore.Mu`, `Engine.sess.mu` and `index.CatalogCell.mu`
(leaf; never acquired while holding `Engine.Mu` or held across builds,
comparisons or waits). Lock-manager mutexes are
never acquired under `Engine.Mu`. Callbacks, external I/O, waits and detached
expression work run outside metadata locks; see
[`lock`](../lock/README.md#mutex-ownership-and-lock-order).

Multi-owner capture discovers pointers under `sess.mu`, releases it, acquires
distinct owner mutexes in stable session order, then takes `Engine.Mu` and
revalidates the cohort. It never acquires peer admission or waits for completion
while holding those locks. Cluster `Admission.Mu` protects reservation/count state
only and is released before startup, cleanup or other lock domains.

Database retirement marks its complete captured victim cohort terminal under
`Engine.Mu`, taking one `Session.Mu` at a time, before releasing the publication
fence. Releasing one victim's locks cannot let another captured victim publish a
transaction before its termination is marked. Completion joins remain outside
both locks.

Workload policies and cooperative-pause requests attach inertly to contexts.
Known-unlocked runtime owners activate the current invocation's local child after
capture, never the retained operation or definition. Callback readmission still
checks live operation, immutable transaction reference, inputs and catalog epoch.
Retained cursors/portals use each current request's context and release scoped
contexts between pulls; workers own private state and are joined before cleanup.

Code that holds `TransactionOwner.Mu` calls a provider only through
`TransactionOwner.Unlocked`, which takes the mutex again when the callback panics.

Each function's name declares its `Engine.Mu` contract (see `…Locked`, `…AndUnlock`, `…Relock` and lock bracket in the glossary). `internal/engine/lockcheck` verifies every function under `internal/engine` path by path against its own contract; its `legacy` table lists the names that are not yet honest and may only shrink. A new function that releases a lock it was entered with needs the suffix, not a table entry.

## Row mutation

Binding and capture produce immutable statement inputs. Detached executors use
real admitted physical identities; post-wait acceptance rechecks exact version,
storage, header and catalog authority. Stable attributes, RowID, VersionID and
lock resources are separate identities. Position hints never grant authority.

`WriteStage` and catalog journals carry accepted rows, descriptor changes and
index roots together. Finish is the statement publish/abort owner; explicit
transactions, savepoints, procedural checkpoints and PREPARE retain/transfer the
same immutable roots. Failure installs no partial state. Sequence effects and
explicit nontransactional maintenance retain their separate owner semantics.

Constraint/effect queues belong to the actual command/transaction. Nested command
completion settles its causal work without replaying completed actions; outer
completion drains remaining work. Trigger body entry shares balanced routine,
effective-user/settings and invocation-depth ownership. Exceptions restore the
actual stage/effect checkpoint, not a parallel undo journal.

## Prepared statements

`Description` owns fixed parameter/result signatures and immutable analysis.
Reanalysis and signature validation precede parameter import; the accepted analysis
publish step is independent of importer success. Ordinary dependency validity and
executable fold lifetime are separate checks.

Definitions, accepted typed folds and portals have distinct owners. Reanalysis
builds private candidates and publishes only after current identity, path,
dependency, type and provenance checks succeed. Current data and ACLs remain
fresh; no retained artifact caches a permission or live host. A failed publish step
preserves accepted generations and backing, and old detached rows remain valid.
Portals retain only their accepted execution artifacts and release producer/frame
resources at their own terminal boundary.

## Immutable settings registry

`Engine.Settings` is built before provider registration and its image is never
mutated. A reloadable cluster keeps the separate live publication in
`Engine.settingsLive`: `Engine.SettingsImage` returns the current immutable image
and `Engine.ReloadSettings` replaces its file layer, while reloadable session
stores borrow the holder. [`session`](../session/README.md) owns typed session
values and journal actions; [`settings`](../settings/README.md) owns pure
definitions/parsing. Effective routine environments are balanced on success,
failure and cancellation.

## System catalog producer contract

[`pgcatalog`](../pgcatalog/README.md) owns producers, relation specifications and
OID lookup. Core selects the source's coherent catalog/role/presentation capture,
checks current source/backing routine authority and hands detached values to the
producer. Captured rows and prepared definitions never retain a live session,
provider or permission token.

Frontier lookup runs under `Engine.Mu` against `Engine.CatalogIndexes` for the
published `(State, RoleRecord)` pair or the journal memo for a transaction-private
pair; historical or foreign views are never memoized. Cell row capture runs under
`Engine.Mu` (except `pg_shdepend`, which classifies off-lock); root construction
and probes run off-lock. `PrepareCatalogIndexRebuild` -> `Validate` ->
`Install`/`Discard` is the single-use rebuild seam on the published frontier:
it captures fresh canonical rows and builds every declared root off-lock without
inspecting any predecessor root, fences exact published `(State, RoleRecord)` and
extra peer/statistics keys under `Engine.Mu`, returns `ids.ErrCatalogReplaced` on
mismatch without mutating state, and installs atomically with no failure or
cancellation check after the fence.
Capture-policy `…Locked` arms retain `Engine.Mu` throughout and return a
`captureFinish`; `openCatalogSourceAndUnlock` owns completion and unlocking.

## Catalog writes and built-in seed

Private stages prepare complete descriptor/storage/index candidates; shared and
local roots install in one callback-free region. Allocation frontiers commit only
with successful installation. Replacement performs unlocked fallible repair,
then checks the original destination predecessors before publishing; it never
silently adopts a newer destination. Destination TEMP and physical resources
remain with their retention owners.

A statement executor begins its stage with `BeginAuthorizedCatalogStage`, discards it with `DiscardCatalogStage` on every path, gives up replacement admission with `StatementScope.ReleaseReplacementRead` before work that may replace the catalog, and finishes with `ValidateAndPublishCatalogStage`. An executor's lock window that can fail is a `…Locked` function that returns what the unlocked tail needs; the executor takes and releases `Engine.Mu` around that one call.

## Function runtimes

`functions` owns immutable recipes and argument demand; core runtime bodies own
live authority, lexical environments, resources and the publish step. The
pointer-converted `functionHost` implements host-backed function Runtime
interfaces; its methods are entry points into leaf packages or statement code
with the statement host. Host-backed function nodes obtain it through the current evaluation rather
than retaining statement authority in recipes. Nested SQL
borrows the admitted statement and restores query/parameter/snapshot scratch on
all exits. Runtime leaves expose focused capabilities rather than engine state.

## Server protocol and timeouts

Wire messages reuse session, transaction, prepared-analysis and typed-frame owners.
Each message acquires its current command context; protocol cycles retain work,
not admission locks. Portals/cursors own producer lifetime across demand, and
COPY releases admission around I/O while preserving final cancellation fences.
Terminal constraint evaluation joins the private segment before its one
transaction publisher. Successful terminal completion disposes evaluator resources
and admission without settling the ended incarnation as another statement.
Physical session cleanup joins outstanding work outside engine/session locks.

## Testing

Core tests cover private runtime contracts; public SQL belongs in `reference/`
under [docs/TESTING.md](../../../docs/TESTING.md). Lower-package engine fixtures
live in `core/enginetests/<area>`; family tests live beside family executors.
Use [`enginetest`](../enginetest/README.md) for common admitted fixtures.

Tests are external except pure units and area-owned `export_<area>_test.go`
accessors. Keep test-only accessors with their declaring owner; family tests
assert through exported APIs rather than core-private accessors. Composed tests
retain accepted artifacts to check identity/backing and rejected
publish steps independently of SQL result equality.

Fixtures acquire actual statement `Gate` admission before relation waits or
runtime capabilities. Never recursively enter `Engine.Execute` while holding
admission. Lock tests observe the exact queued request, use deterministic deadline
controls and join workers; workers return outcomes for assertions on the test
goroutine. Runtime fixtures use real descriptor/provider authority, not fabricated
names, numeric identities or empty authorization.
