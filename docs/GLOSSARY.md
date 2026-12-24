# Glossary

The engine's working vocabulary. Each term has one meaning. Use these words in
identifiers, comments, package READMEs and task descriptions, and do not use a
defined word for anything else.

PostgreSQL terms (relation, tuple, snapshot isolation, ACL, …) keep their
PostgreSQL meaning and are not repeated here. This file defines only the words
the engine adds, and the words it uses more narrowly than everyday English.

## Rules

- **One word, one meaning.** If a new concept needs a name, pick a word that is
  not listed here.
- **Qualify a homonym, do not rely on context.** Where a word is listed under
  [Words with a reserved sense](#words-with-a-reserved-sense), use the qualified
  form given there for the other sense.
- **Name things by what they are, not by how carefully they were made.** Words
  such as "genuine", "authentic", "exact" and "actual" add no information to an
  identifier or a contract; say what is compared or checked instead.

## State and commit

The engine keeps committed state in immutable structures and replaces them
atomically.

| Term | Meaning |
|---|---|
| **root** | The top pointer of one immutable structure (a catalog `State`, a relation's versions, an index, the role graph). Readers hold a root and are never affected by later writes. |
| **committed** | Reachable from the engine's current roots; visible to new statements subject to snapshot rules. |
| **private** | Built by one statement or transaction and not yet published. Nobody else can see it. |
| **capture** | An immutable record of facts taken at one moment, usually under `Engine.Mu`, so that later work can run without the lock. A capture borrows roots; it copies nothing mutable and grants no right to write. |
| **catalog read** | An immutable capture of one catalog `State` together with its catalog owner (`catalog.Read`). Every catalog lookup goes through one. Identifiers call it `catalog` or `read`, never `view`. |
| **view** (unqualified: avoid) | See [reserved senses](#words-with-a-reserved-sense). A paired catalog-and-role capture is an **authorization view** (`access.View`, `core.AuthorizationView`); a relation-version capture is a **data view** (`visibility.View`). A `catalog.Read` is a **catalog read**, not a view. |
| **stage** | The private set of changes one statement accumulates before publishing. `CatalogStage` holds catalog changes; `WriteStage` holds row changes. A stage is discarded on failure and never partially published. |
| **candidate** | One proposed replacement value inside a stage: a new descriptor, role graph or storage root, together with the predecessor it expects to replace. |
| **journal** | A transaction's ordered record of its private changes and fences, kept so that savepoints can roll back and commit can publish. |
| **publish** | Install new roots as the committed state, in one step with no failure point and no callbacks. Everything fallible happens before. In identifiers use `Publish…`; `Publication` names only the SQL object (see reserved senses). |
| **fence** | A precondition recorded while preparing a change (for example "this relation's storage root is still X") and rechecked under the lock immediately before publish. A failed fence aborts or retries; it never retargets the change. |
| **frontier** | The high-water mark of an allocator or of visibility: the next OID, the next revision, the commit sequence a snapshot reads up to. A frontier only advances, and only on successful publish. |
| **epoch** | The identity of one whole catalog. Reset and Restore start a new epoch; every reference minted in the old epoch then fails with `ErrCatalogReplaced`. |
| **revision** | The version counter of one object's definition. It changes when that object is altered. |
| **generation** | The version of a shared shape that stored expressions are tagged with: a type's representation, an enum's labels, an index layout. Changing the shape creates a new generation, and stored expressions are **retagged** to it. |
| **incarnation** | One lifetime of a named thing. Dropping and recreating a database, or rewriting a table's storage, gives a new incarnation under the same name. |
| **lineage** | The recorded ancestry of physical data across rewrites: which storage a copy was made from. Used to decide whether an earlier observation still applies. |
| **provenance** | Which engine, epoch and catalog owner a value was minted by. Two values with equal numbers but different provenance are different; provenance is checked before any other test. |
| **backing** | The immutable memory behind a value (a slice, a map, a row payload). "Shares backing" means no copy was made. |
| **retire** | End the life of an object or resource for good: its identity is never reused. Not a synonym for SQL `DROP`, which is the statement; a drop retires the objects it removes. |
| **replacement** | Swapping the whole catalog during Reset or Restore. Distinct from publishing an ordinary change. |
| **seed** | The built-in catalog contents created at engine start, before any user statement. |

## Sessions, statements and locks

| Term | Meaning |
|---|---|
| **cluster** | The databases one driver connector or server holds and the state they share: roles, locks, replication origins and slots, notifications (`core.DatabaseCluster`). Each database is one `Engine`; all of them run under the cluster's one mutex. Not the SQL `CLUSTER` statement. |
| **session** | One client connection's state: settings, temporary objects, prepared statements, transaction attachment. |
| **operation** | One client command as the session sees it, with its effective settings and output environment. A command that contains several statements is still one operation. |
| **statement scope** | The engine-side state of one executing statement (`StatementScope`): its transaction, authority, stage and results. Created at statement start and finished exactly once. |
| **command scratch** | The target, sources and lock context of the command a statement scope executes now (`commandState`). A rule action, a data-modifying CTE and a SQL routine body install their own and restore the caller's. |
| **lexical state** | The part of a statement scope that a nested SQL routine activation replaces for the body it runs and restores afterwards (`lexicalState`); it contains the command scratch. |
| **pending state** | The unpublished effects of a statement other than rows: its catalog journal, queued notifications, logical changes, AFTER trigger queue and family slots (`pendingState`). A checkpoint saves it, a rollback to the checkpoint restores it, a PL/pgSQL transaction boundary clears it. |
| **component** | A named sub-struct of a statement scope, engine or stage that holds one concern and carries that concern's methods. Not a package and not a Host. |
| **statement traits** | The facts the engine derives from one statement's syntax alone, before any name is resolved: its completion tag, the command a read-only transaction refuses, its event-trigger tag, and how Describe and the transaction gates treat it (`session.Traits`). `session.StatementTraits` declares them in one clause per parser statement type. |
| **run** | The private state one multi-phase executor accumulates while it handles one statement or one Restore (`alterTableRun`, `restoreRun`). A run lives in one function call and is never shared or published. |
| **transaction owner** | The record that holds one transaction's private rows, journal, snapshot roots and savepoints (`TransactionOwner`). |
| **admission** | The checked decision to let something proceed: a statement entering its transaction, a connection entering a database, a restore statement being accepted. Admission is granted once and released explicitly. |
| **lease** | A statement's identity token inside the session layer (`StatementLease`), compared by address. Session code uses it to tell whether the statement that reserved something is still the current one. |
| **ticket** | A transaction's registration with the lock manager. Locks are granted to tickets. |
| **lock window** | A stretch of code that runs with `Engine.Mu` held. Callbacks, waits, expression evaluation and I/O happen outside lock windows. |
| **`…Locked` suffix** | The caller holds `Engine.Mu` on entry, and the function returns with it held. It never releases the lock, directly or by calling a function whose name says it does. |
| **lock contract** | What a function's name promises about `Engine.Mu`: `…Locked`, `…AndUnlock`, `…Relock`, `…AndLock`, or no suffix (not held on entry or return; every window it opens is closed on every path). The `lockcheck` test verifies it. |
| **`…AndUnlock` suffix** | Consume: the caller holds `Engine.Mu` on entry and the function has released it on every return. |
| **`…Relock` suffix** | The caller holds `Engine.Mu` on entry and on return, but the function releases and retakes it inside. Everything read before the call is stale after it. |
| **lock bracket** | A host method through which a runtime leaf package opens or closes a lock window (`LockEngine`, `UnlockEngine` and the owner and cohort pairs). The checker treats it like `Lock` and `Unlock`. |
| **mark** | A position in a journal or lock-grant history that a rollback can return to. A SQL savepoint owns one mark; PL/pgSQL exception blocks use internal marks. |
| **checkpoint** | The saved statement state that a PL/pgSQL exception block restores on error. Not related to the SQL `CHECKPOINT` command. It holds one copy of the pending state. |
| **effect** | Work a statement queues for later in the same command or transaction: AFTER triggers, deferred constraints, notifications. |
| **slot** | A field that holds one feature's state inside a shared struct without the struct knowing its type. The feature stores and recovers it through one checked helper; nil means absent. |
| **two-phase** | `PREPARE TRANSACTION` and its commit or rollback, and every state kept for it (`TwoPhaseTransaction`, the lock manager's and the serializable registry's `TwoPhase` flags). Never called "prepared" (see reserved senses). |

## Identity and authority

| Term | Meaning |
|---|---|
| **domain** | The identity of one engine instance (`ids.Domain`), used as a pointer. All references carry their domain, so references from another engine never match. Roles have a separate `authorization.Domain`. |
| **OID** | The PostgreSQL-visible number of an object. A number alone never proves identity. |
| **address** | Class, object and sub-object numbers of a catalog object (`ObjectAddress`). |
| **ref** | An address plus provenance (`ObjectRef`). The only form of object identity that grants access to anything. |
| **principal** | A role as an identity with provenance (`PrincipalRef`), as opposed to a role name or a role OID. |
| **authority** | The right to perform an action, carried as an opaque value that only its issuer can interpret. Names, OIDs and equal-looking values never confer authority. |
| **authorization view** | An immutable paired capture of catalog and role state plus the current, session and authenticated role (`access.View`). All privilege checks consume one. |
| **object owner** | The role that owns a catalog object, in the PostgreSQL sense. |
| **catalog owner** | The identity record that every catalog read of one engine carries (`catalog.Owner`): the provenance domain, the principal domain and the registries fixed at construction. Compared by address. Identifiers of this type are named `CatalogOwner`, never a bare `Owner`. |
| **holder** | The component responsible for a resource's lifetime, when "owner" would be confused with the object owner (`remote.Holder`, `exec.ForeignScanHolder`, `expr.RandomHolder`). |
| **detached** | Not connected to a live session or transaction: a detached token identifies something for display or bookkeeping and can authorize nothing. |

## Package seams

| Term | Meaning |
|---|---|
| **layer** | A package's position in the import order. A package imports only lower layers. |
| **family** | One group of related statements and its executor package (`tablecmds`, `viewcmds`, …). |
| **leaf** | A package that implements one focused feature and imports no sibling feature. |
| **Host** | An interface a lower package declares for the services it needs from the engine, implemented in a higher layer. A Host is declared by its consumer and lists only what that consumer calls. |
| **family host** | The struct in a family package that implements the Hosts of the decisions that family runs, built per call over `core.DDLHost{E, Op, CatalogStage}` (`tablecmds.TableHost`, `viewcmds.ViewHost`, …). |
| **Runtime** | A Host for expression evaluation, declared by package `functions` (or by the executor for its own nodes) and listing only the calls of one function family. Host-backed function nodes recover it by asserting the function host; executor-owned runtimes retain their evaluation-context entry points. |
| **function host** | The value `expr.Context.FunctionHost()` returns: core's implementation of host-backed function Runtime interfaces for one statement. It is nil when an evaluation has no live statement; the node then reports its own detached error. |
| **prologue** | Statement-entry work through `expr.Context.FunctionPrologue`, including cancellation, sampling-budget and pending routine-source error checks. |
| **capability** | One narrow group of related Host methods, obtained as a unit. |
| **host routine** | A SQL routine implemented by the embedding Go application. The word "host" alone never means this. |
| **hook** | A fixed extension point filled once by composition (`Engine.Statements`, `Engine.Factory`) or an entry in the ordered Restore table. Hooks are never installed per statement. |
| **payload** | A value a lower package stores without knowing its concrete type, such as a view's stored definition inside a catalog descriptor. Its owner package recovers it through one accessor. |
| **provider** (qualify) | See reserved senses: **kind provider**, **extension provider**, **selected provider**, **definition provider**. |

## Analysis and expressions

| Term | Meaning |
|---|---|
| **binder** | The component that resolves names and types for one statement (`analyze.Binder`). Package `analyze` is binding; it is unrelated to the SQL `ANALYZE` command, which collects planner statistics. |
| **binding** | The binder's output for one statement: typed trees plus what the statement depends on. Immutable once produced. |
| **describe** | Bind a statement without running anything, to learn parameter and result types. |
| **node** | One element of a bound expression or query tree. Nodes are immutable. |
| **written syntax** | The operands of a bound node in the order and form the statement wrote them, for one syntax kind (`expr.WrittenSyntax`, `expr.WrittenKind`). Stored view definitions are rendered from it. Reading it never evaluates, rebinds or changes the node. |
| **correlation** | An outer reference that a FROM item (a function, a derived table, a sample) takes from an earlier item of the same FROM list (`plan.FunctionCorrelation`). Not called a capture. |
| **query stage** | The row-producing state of one step of query execution (`exec.Stage`): a source, a selection over it and the function that produces further rows. Inside package `exec` the bare word "stage" means this; every other package writes `QueryStage`. |
| **access path** | How a statement finds the rows of one table that its filter may accept: the index, the conjuncts that index answers and their cost, or a full scan. Chosen from definitions and estimates, before any index root is read. |
| **probe value** | The value an access path compares with an index key, computed from the operand of a conjunct that reads no column of the table. |
| **scan position** | The place of one heap row that an access path proposes to the filter. It says nothing about visibility or about a match. Not called a candidate. |
| **conjunct** | One operand of the topmost AND of a WHERE or ON condition. Conditions are placed conjunct by conjunct. |
| **join input** | A leaf of the FROM tree as the join planner sees it: a table, derived table, view, CTE reference, function, VALUES, LATERAL item, or a whole outer join. |
| **bounded input** | A join input whose kind guarantees that it returns no more rows than the tables, VALUES lists and stores that it reads hold together, such as a table. |
| **join unit** | A join input that is not bounded: a join, an operator over one, also DISTINCT and GROUP BY, a function in FROM, a recursive CTE that is read once. Short form in the join design: unit. |
| **region** | A maximal group of join inputs connected by inner joins in any syntax. Its conditions form one list, and its inputs are ordered together. |
| **join step** | The part of a region that adds one join input: its lookups, its residual conditions and its join kind. Not a query stage. |
| **prefix row** | The row of the join inputs that the steps so far have joined. |
| **gate** | A conjunct that reads no join input and is not volatile. It is evaluated once for each opening of its region, before any input is read. |
| **residual** | A conjunct that a join step tests on each candidate row, because no lookup answers it completely. |
| **lookup** | A comparison between an expression over the added join input and an expression over what is known before it, answered from a hash table, a sorted build side or an index. |
| **cover** | The alternatives of lookups derived from a condition, such that the condition can be true for a pair only if all lookups of one alternative hit. It only proposes candidates and never decides a match. |
| **build side** | The rows that a join step keeps and looks up: those of a bounded input or of an input that holds its rows anyway, such as a function in FROM, or of the side that ended first in a race. |
| **race** | How a join step adds a join unit: it reads both sides in turns until one has ended. That side is kept, the other one passes. |
| **unit budget** | How many rows of a join unit a statement may store before it knows that they are the smaller side: a multiple of the rows of the unit's tables, with a lower limit in rows and an upper one in bytes. Past it the unit is read again instead of kept. |
| **key domain** | The common set of values into which both sides of a comparison are mapped before a hash table or a sorted build side is made. Always written with "key"; the bare word "domain" is the engine instance. |
| **kept part** | A piece of a subquery or LATERAL item that is not built again when the item is opened for the next outer row, because it reads nothing that changed. |
| **lent row** | A row that a cursor hands to its reader until the next call. The reader copies what it needs for longer. |
| **kernel** | The pure computation behind a function or operator, free of engine state. |
| **lexical child** | An expression child that is evaluated in its parent's own query frame. A subquery's plan is not a lexical child. `plan.ExpressionChildren` enumerates the lexical children of any node. |
| **call node** | A node that applies one selected provider to its lexical children and implements `expr.Composite`: every node in `functions` and the engine's routine nodes in `plan`. Walkers handle call nodes in one generic branch. |
| **core node** | A `plan` node with engine semantics of its own (literal, column, comparison, CASE, cast, subquery). It does not implement `expr.Composite`; a walker names it only where its handling differs from visiting its lexical children. |
| **installed wrapper** | A call node in `plan` that pairs a `functions` kernel node with the captured procedure of an installed routine and its ref (`plan.Installed…Expr`). |
| **selected provider** | The specific implementation that analysis chose for an operator, function or aggregate call. Stored with the node so that later name changes cannot change behavior. |
| **recipe** | The complete stored description of how to compute something: selected provider, conversions, operand order and dependencies. A recipe is stored and replayed; source text alone is not a recipe. |
| **definition provider** | A catalog object that another object's stored definition was built from: the type, routine, collation or relation a default, check, index or foreign key depends on. A definition is revalidated against its definition providers before publish. |
| **occurrence** | One syntactic appearance of a table, column or expression in a statement. Two references to the same table are two occurrences. |
| **usage** | A type as used at one site (`sqltype.Usage`): the type plus modifiers and collation. |
| **demand** | What an expression needs from its environment in order to run (a snapshot, catalog text, an argument's value), reported without evaluating it. |
| **fold** | Replace an expression by its constant value before execution. An **accepted fold** has been checked and retained for a prepared statement. |
| **preflight** | Prepare an expression for execution without running it: materialize conversions, simplify, fold what may be folded. |
| **closed** | An expression is closed when it needs no row, parameter or statement state, so a DEFAULT built from it can be evaluated in isolation. |
| **intrinsic** | A property a node has by itself, excluding its children (intrinsic volatility). |
| **jumble** | Compute the statement fingerprint used by `pg_stat_statements`, as PostgreSQL does. |
| **retag** | Rewrite a stored expression to refer to new generations of the types it uses. |
| **remap** | Rewrite a stored expression or definition to refer to different objects or column slots, for example after LIKE, inheritance or Restore. |
| **reown** | Rebind stored values or definitions to equivalent identities in another catalog, during replacement. |
| **installed** | Provided by a created extension, as opposed to built in. An installed routine exists only while its extension does. |
| **stock** | Shipped with the engine and available to `CREATE EXTENSION` (a stock extension), as opposed to registered by the application. |
| **stock table** | The one list of stock extensions (`extension.Stock`): registration name, extension provider and bind family. Engine start and binding read it; no other code enumerates the stock extensions. |
| **bind family** | The function names of the `functions` registry that bind through one stock extension's installed routines (`functions.Extension`). A stock extension has at most one. |
| **installed form** | What the stored-definition renderers know about one installed wrapper besides its validator: captured procedure, ref, where the current procedure is read, and the wrapper's diagnostics (`stored.installedForm`). |

## Dump and Restore

| Term | Meaning |
|---|---|
| **dump capture** | The coherent copy of engine state that Dump takes under the lock and then renders without it. |
| **marker** | A versioned comment line in a dump script (`-- stuntgres-<kind>-vN <data>`) that carries state SQL cannot express. A marker grants nothing by itself; Restore validates it against real objects. |
| **restore stage** | The isolated private engine on which Restore replays a script before replacing the destination. |
| **replay** | Execute a dump script's statements on the restore stage. A statement runs "under replay" when Restore, not a client, issued it. |
| **directive** | A statement in a dump script that sets context for the statements after it (such as the owner of the next created object) instead of creating anything. |

## Statistics

| Term | Meaning |
|---|---|
| **planner statistics** | Facts about the contents of a relation that planning reads: `pg_statistic` and `pg_statistic_ext_data` rows and relation sizes. `ANALYZE` collects them, `pg_restore_relation_stats` and `pg_restore_attribute_stats` import them. Package `core/plannerstats`; record `storage.ColumnStatistics`. |
| **cumulative statistics** | The monitoring counters of the `pg_stat_*` views and functions. Package `statistics` and core's `stats_*.go` files. Planning never reads them. |

## Words with a reserved sense

These words are easy to overload. Each has one sense here; use the qualified
form for anything else.

| Word | Reserved sense | Say instead for other senses |
|---|---|---|
| **host** | An adapter interface (see Host). | *host routine* for application-provided routines; *client address* for `pg_hba` hosts. |
| **publication** | The SQL `PUBLICATION` object of logical replication. | *publish* (verb and `Publish…` identifiers) for installing committed roots. |
| **prepared** | A SQL prepared statement (`PREPARE`, protocol Parse). | *two-phase* for `PREPARE TRANSACTION`; *validated* for a catalog stage that passed validation and waits for publish (`ValidatedCatalogPublish`); *admitted* for a command that passed admission and waits for execution (`admittedCommand`). The verb *prepare* (do the fallible work before a publish) is not reserved. |
| **stage** | A statement's private unpublished changes, and the verb for adding to them (`StageCreateTable`). | *restore stage* for the Restore engine; *query stage* for a step of query execution (see above). An extension provider's `Stage` method stages catalog changes and is the reserved sense. |
| **view** | The SQL view object. | *authorization view*, *data view*; *catalog read* for a `catalog.Read`. |
| **owner** | The role that owns a catalog object. | *holder* for lifetime responsibility; *transaction owner* and *catalog owner* are fixed compounds. |
| **provider** | Always qualified. | *kind provider* (validation for one catalog object kind), *extension provider* (one stock extension's implementation), *selected provider* (see above), *definition provider* (an object a stored definition depends on). |
| **capture** | An immutable record of facts (see above). | *dump capture* for Dump; *written syntax* for a node's operands as written; *correlation* for an outer reference of a FROM item. Do not use for "catch" or "record a call". |
| **admission** | The checked decision to proceed (see above). | *allowed* for a purely syntactic rule about where a construct may appear (`expr.Source.SourceAllowed`). |
| **foreign** | Foreign data (FDW): foreign tables, servers, wrappers. | *foreign key* is always written out in full, never shortened to "foreign": `ForeignKeyAction`, not `ForeignAction`. |
| **checkpoint** | Saved statement state for a PL/pgSQL exception block. | *CHECKPOINT command* for the SQL statement. |
| **pending** | Unpublished statement effects (see pending state). | *queued* for an effect waiting inside a command; *deferred* for constraints. |
