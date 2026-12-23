# Ordinary B-tree indexes

## Bounded SQL and authority

Support ordinary nonunique `CREATE INDEX [name] ON [schema.]table [USING btree]
(column [ASC|DESC] [NULLS FIRST|LAST], ...)`, including `IF NOT EXISTS name`,
1–32 simple or scalar expression keys and repeated keys. Expression syntax and
immutability are described below. Defaults are ASC NULLS LAST and DESC NULLS
FIRST. INDEX retains its unreserved keyword category. An index is a real
`pg_class` relation of kind `i`, in the parent schema with the parent owner and
real key count; it shares the table/sequence/view relation-name namespace.

Execution resolves the current target through existing search_path/USAGE
rules, checks table ownership before waiting, and obtains the existing ordinary
Share relation grant. Readers, ROW SHARE and other Share grants remain
compatible; writers and stronger conflicting utilities wait. Grant-time authority
and exact incarnation/epoch are revalidated. Namespace CREATE belongs to the
initiating authority, not a substitute index catalog. Prepare describes an empty
utility result without binding the table or keys; every Execute binds afresh.
This syntax-only preparation also applies inside active writable/read-only
transactions; read-only and execution authority checks belong to Execute.
Other utilities retain their existing central preparation policy.

Ordinary CREATE INDEX, including UNIQUE and shipped methods/options, participates
in explicit writable transactions on committed or transaction-private parents.
Names, descriptors, dependencies and real logical roots remain owner-private;
combined DDL/DML commit publishes them together. Full rollback discards them,
and savepoints restore the existing journal and lock checkpoint. Own writes are
not duplicated into the immutable physical baseline: their captured index
outputs participate once in enforcement and publication. Share grants survive
successful Execute until transaction end; rollback-to releases only postmark
acquisitions. Prepared handles recapture current role, path and exact parent
authority at execution/readmission, never retargeting a replacement after wait.

Unnamed ordinary creation avoids other owners' already-granted private relation
names as well as the owner's current catalog, matching PostgreSQL's dirty-snapshot
generated-name selection. The engine captures owned name keys from the existing
lock manager outside engine/session mutexes; it does not publish private metadata
or maintain another reservation registry. Named explicit creation that races
after its initial absence check retains the catalog uniqueness error 23505,
including IF NOT EXISTS. A name already present at initial execution still gives
42P07 or the conditional notice. Existing autocommit conflict recovery remains
feature-owned. Conditional recovery rechecks current owner/namespace CREATE
after a wait even when the competing name rolled back.

Read-only execution returns 25006 before target resolution or relation locks;
an aborted block retains 25P02. CONCURRENTLY remains prohibited in a transaction
with 25001. Standalone DROP/ALTER INDEX and REINDEX keep their existing utility
boundaries. SQL PREPARE AS CREATE INDEX is not the extended database/sql surface.

## Representation

A relation descriptor owns an immutable definition: parent ObjectAddress and
ordered stable attribute IDs with direction and resolved NULL placement. This is
separate from the descriptor's existing column-name-to-slot `index` map.

The engine owns immutable logical roots keyed by index ObjectAddress. A root is
a sorted vector of key tuples and RowID/VersionID pairs, one entry per currently
committed live parent row. Duplicates remain separate identities; NULLs remain
members. Comparisons reuse bound sqltype ordering providers and explicit NULL
placement. Row/version identity breaks internal ties deterministically, but does
not establish portable SQL ordering among equal keys. Cancellable error-returning
merge sort checks even NULL and tie paths; no swallowed comparator errors.
Physical tree pages, disk/WAL/vacuum algorithms and cost optimization are not
represented or claimed.

## Publication and maintenance

CatalogStage privately evolves dependent definitions for parent schema/owner/key
usage changes and removes indices whose parent or indexed attribute disappears.
Catalog publication captures immutable row heads/end roots and scalar generation
observations, builds new or row-shape-rebuilt roots before final locking, and
atomically installs names/descriptors/storage/roots after catalog, storage,
authorization, epoch and cancellation fences.

The existing row publication owner covers VALUES, INSERT SELECT, defaults,
identity/CHECK inserts, UPDATE, DELETE and explicit commits. It captures the
current catalog/index set and root predecessors with parent heads; candidates
are built outside the final mutex. It extracts/sorts only newly live key tuples,
removes exact ended row/version identities and batch-merges survivors/additions
once into a fresh vector. Unchanged tuples are shared, not copied per VALUES row.
Rows, end markers, private TYPE/drop metadata and index roots cross the same
no-allocation/no-callback/no-failure installation boundary. Catalog changes
(including concurrent ordinary index creation) force preparation to retry, so
DML cannot miss a newly published definition. Rollback/savepoint discard private
changes; no private write publishes an index entry before commit.

Without published indexes, row publication skips index-store capture, catalog
root preparation and membership merging. It still fences the captured catalog
set, so concurrent first-index creation forces a retry. Index construction polls
cancellation during actual work; a generic root-map preparation step adds no
extra context callback. The owning publisher's final cancellation observation
immediately precedes irreversible installation. Replacement prepares reminted
roots before that final observation. No later context check may retract a
successful installation or its committed result.

An index root holds the entries of the current committed rows. SELECT, UPDATE
without FROM and DELETE without USING use the root of a B-tree index to find rows
by equality, lists of values and `IS NULL` on a prefix of its keys, columns or
expressions, then a range or row comparison on the next key
([PG18-ARCH-INDEX-ACCESS](PG18-ARCH-INDEX-ACCESS.md)). A partial index serves only
filters that imply its predicate. The root only proposes
rows: the MVCC view decides which are visible, the transaction's own rows are
tested against the same conditions, and the whole filter is evaluated again. A snapshot that does
not match the root, such as an older RR snapshot, reads the whole table. The
result and its order are those of the full scan; no other order is guaranteed.
UPDATE and DELETE propose their rows once, before the first row wait, and recheck
only those.

## Lifecycle and native controls

Renames retain stable parent/key IDs and the index's own name. DROP COLUMN removes
only indices involving the dropped stable attribute and remaps surviving keys;
TYPE rebinds comparison usages and rebuilds from the final candidate row shape.
Table/schema removal leaves no names or root orphans. SET SCHEMA moves the table,
indices and owned sequences as one collision-checked group. Ordinary nonunique
indices do not strengthen UPDATE's NO KEY UPDATE row-lock classification.

Dump captures actual definitions, renders current quoted schema/table/key names
and every direction/NULL option, and emits parent definitions/data before indices
under named owner directives. It emits no logical entry contents/history. Restore
replays only the supported CREATE INDEX surface in its isolated import engine,
then atomically replaces persistent state. Existing trusted import destination
authority handles independent schema/table owners; ordinary SQL ACLs are not
weakened or grants synthesized. Replacement privately remints rows/version IDs,
rebuilds destination roots, and advances allocator/epoch frontiers only after
candidate comparisons/cancellation succeed. Reset removes persistent indices;
retained eager Rows retain their established immutable ownership.
Retained TEMP identities may collide with imported relation addresses. The
existing collision mapper detaches affected index definitions and remaps their
parents alongside table/storage addresses, leaving stable key attributes and
the source definitions/roots immutable. Destination roots rebuild from the
remapped parent storage; subsequent DML and parent-drop closure use that same
destination authority.

Dependency evolution skips indexes whose parent is neither replaced nor removed
before binding ordering, avoiding unrelated per-index allocation under the
engine mutex. A permanent zero-allocation evolution witness covers this path.

## Exclusions and evidence

PK/FK and unowned methods/providers,
storage parameters/tablespaces, physical index-only scans and broad
pg_index/pg_indexes catalogs remain excluded. Existing pg_get_indexdef is supported.
PG18-INDEX-UNIQUE admits standalone simple/composite-key uniqueness through the
existing real roots, immediate checker and transaction-key lock graph. Policy is
separate from optional genuine constraint attachment; no fake pg_constraint row
is added. Standalone unique attachment is not admitted.
Ordinary hash roots and narrow equality lookup supersede the historical
non-btree-method exclusion; see [PG18-INDEX-HASH](PG18-INDEX-HASH.md).
Ordinary DROP/rename/REINDEX are owned by
[PG18-INDEX-MAINTENANCE](PG18-INDEX-MAINTENANCE.md), not excluded utilities.
[PG18-INDEX-CLAUSES](PG18-INDEX-CLAUSES.md)
Concurrent creation and ordinary DROP/ALTER/REINDEX supersede their historical
exclusions; see [concurrent publication](PG18-INDEX-CONCURRENT.md) and
[maintenance](PG18-INDEX-MAINTENANCE.md). The clause design above
supersedes this part's historical COLLATE/class/INCLUDE exclusions: owned providers
and simple INCLUDE payload are now admitted, with the 32 limit counting both roles.
Expression support supersedes the original expression exclusion: the shared
expression-index reference family retains spaced/Unicode syntax and quiet
prepared admission, full semantic diagnostics and atomic no-leakage witnesses.
Partial-index support supersedes the historical WHERE exclusion. Original and
simplified predicate trees share binder/provider authority and retain original
dependencies. Build, merge and private preflight include only TRUE, before keys;
NULL/FALSE exclude. Predicate-only TYPE/drop/remapping join existing lifecycle
owners. Exact immutable conjunction proof can attach an immutable row/version
membership rejection mask to a sole direct nonlocking committed SELECT; the
complete WHERE and sorting remain authoritative. Mask capture rejects the effective
occurrence row mark (including inherited view marks) and any active query-lock
context. Private/historical/stale source captures fall back to scanning. This
supplies no key traversal/cost optimizer.
Both predicate trees join type-only descriptor-generation detection and reownership,
including associated-array name displacement. Current rows and predicate usages
retag together without changing ObjectRefs or dependencies; unchanged consumers
reuse their descriptors. Prior catalogs, rows, roots, masks and eager cursor
metadata remain immutable.
Partial UNIQUE composes this membership contract with the existing unique owner:
candidate/old-row reservations and private/staged/prefix comparisons qualify
membership first. Rebuild-only and merged roots share index.NewLogicalIndexRoot;
immutable predicate pointer identity fences root reuse and afterwait admission.
Combined publication validates rebuilt predecessor uniqueness before applying
delta, in both validation-only and materialized modes. Only the latter creates
roots and exact membership maps. Analyzed standalone BOOL TRUE becomes nil
predicate; retained execution-folded TRUE definitions remain partial.
Valid remaining excluded syntax fails explicitly instead of dropping meaning;
unknown methods report 42704 at execution. Exclusion contracts retain full
diagnostics, character positions where applicable, prepared admission and no
descriptor/data/Dump leakage. Valid unowned PostgreSQL definitions have successful
PostgreSQL controls beside truthful native capability failures, not fictitious
shared rejection. Semantic clause errors follow PostgreSQL18.0 absence fields;
the later class-option phase respects duplicate-name/IF NOT EXISTS precedence.

The release oracle is PostgreSQL18.0 UTF8/C from the pinned external fixture;
local20devel and the currently18.6 manual are research aids, not runtime evidence.
Release18.0 missing-simple-key diagnostics have no Position. Public native,
external reference, parser and engine tests independently prescribe results;
engine units inspect actual roots to rule out metadata-only success. Feature
smokes now share the dual-mode `TestReferenceBtreeIndexRegression`,
`TestReferenceBtreeIndexControls` and `TestReferenceBtreeIndexLifecycle` bodies.
Verification and parser generation are root-owned;
this design record itself does not claim exercised checks.

Sources: [CREATE INDEX](https://www.postgresql.org/docs/18/sql-createindex.html),
[B-tree](https://www.postgresql.org/docs/18/indexes-types.html#INDEXES-TYPES-BTREE),
[ordering](https://www.postgresql.org/docs/18/indexes-ordering.html),
[locking](https://www.postgresql.org/docs/18/explicit-locking.html),
[REL18.0 indexcmds.c](https://github.com/postgres/postgres/blob/REL_18_0/src/backend/commands/indexcmds.c).

## Independent parent publication

Root preparation shares unaffected immutable roots. The final commit fences
the storage generations of roots it actually changes, then retains any newer
unchanged sibling roots from the live map. Independent DML on two indexed
parents therefore cannot overwrite the other parent's newly committed entries
or acquire a needless cross-parent storage conflict. The catalog-set fence still
applies to ordinary DML, including when it has no private catalog changes, so a
concurrent index creation cannot be missed.

Only unnamed definitions construct a name addition. Its unique internal
attribute labels are appended whole, with underscores, until the byte length
first reaches 64; `ddl.GeneratedRelationName` then performs the release's balanced
UTF8 clipping. No preliminary 63-byte clipping or spare-byte redistribution is
performed. Repeated-key labels remain separate from stable parent attributes.

Trusted native Restore gives CREATE INDEX the existing statement-local
bootstrap lookup authority, only after the importer/authenticated-superuser
marker is validated. It stamps the index with its actual parent's owner and
namespace, never with the temporary bootstrap lookup actor. Ordinary commands
retain schema USAGE/CREATE and parent-owner checks; replay does not manufacture
grants or change target session identity.

## Expression keys — change note

Ordinary nonunique indexes accept parenthesized shared scalar expressions and
bare supported function calls alongside simple columns. Binding exposes only
the parent relation, with existing authorization, scalar providers and result
usage/orderability checks. Aggregates and subqueries fail semantically at Execute;
syntax-only utility Prepare remains quiet. Real constraint-backed UNIQUE keys
remain valid simple slots, and ordinary standalone UNIQUE/NND creation preserves
its bounded simple-key/provider policy. Computed standalone indexes created
concurrently or reconstructed by authenticated Restore use the same substantive
tuple grouping and claim paths; expression keys are not constraint attachments.

Each derived key retains its original analyzed definition and dependencies plus
the shared simplified execution tree. Immutability is checked after simplification,
including concrete coercion/output-provider dependence and surviving children;
dead CASE/COALESCE branches do not contribute volatility. Explicit timestamp and
timestamptz AT TIME ZONE text/interval overloads, and interval-zone timetz, are
immutable. AT LOCAL and text-zone timetz remain stable. Planned inspection uses
the retained node's concrete provider classification and surviving children, not
a separate index function allowlist. Original analyzed metadata stays conservative
(Stable) for existing consumers, including DEFAULT; simplification does not rewrite
that metadata.

Build and batch maintenance evaluate those execution trees before publishing new
logical tuples. Explicit-transaction statement Finish also evaluates completed
candidate live derived rows before private installation, outside the engine mutex;
it neither allocates full tuples nor sorts/rebuilds roots. The existing operation,
catalog/authority, epoch and cancellation preflights still gate installation.
Late evaluation errors fail the statement, abort private work and permit existing
savepoint recovery rather than waiting for COMMIT.

DROP remaps surviving dense slots in both trees while retaining stable attribute
dependencies. TYPE captures the full pre-change PostgreSQL-style CREATE INDEX
buffer through pgRenderer, including all earlier keys, quoted/Unicode identifiers
and nondefault direction/NULL options. Rebinding that exact saved buffer against
the final parent preserves generated diagnostic Position. Dump renders current
original expressions; Restore/replacement remaps dependencies and rebuilds fresh
destination tuples without mutating source trees, rows or roots.

The shared ExplicitInsertAtomicity, TimeZoneVolatility and TypeReparsePositions
reference definitions prescribe transaction phases, concrete timezone results
and mixed/quoted/Unicode TYPE diagnostics independently. Engine SQLLifecycleRoots
and SQLErrorAndForeignReplacementRoots witnesses inspect all tuple components,
real live row/version membership, DROP compaction, TYPE usages, retained roots and
a proven retained TEMP address collision. Root-owned dual-mode checks and feature
smoke remain the verification authority; this document does not claim checks.
