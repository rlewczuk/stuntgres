# Native fixture controls

Three package functions clear, save and replace a database's contents, so a test
fixture can be built once and reused:

```go
func Reset(ctx context.Context, db *sql.DB) error
func Dump(ctx context.Context, db *sql.DB, dst io.Writer) error
func Restore(ctx context.Context, db *sql.DB, src io.Reader) error
```

```go
var seed bytes.Buffer
if err := stuntgres.Dump(ctx, templateDB, &seed); err != nil {
    t.Fatal(err)
}
// Later, for each test database (same or another Driver):
if err := stuntgres.Restore(ctx, db, bytes.NewReader(seed.Bytes())); err != nil {
    t.Fatal(err)
}
```

## Common rules

- `db` must be a native stuntgres pool (from `sql.OpenDB` on a stuntgres connector
  or `sql.Open("stuntgres", ...)`). Foreign and middleware-wrapped pools are
  rejected. The controls are host-authorized: they do not depend on the role of
  any borrowed connection.
- No engine lock is held during reader or writer I/O. Rows already returned to
  callers stay valid after Reset or Restore.
- Dump never includes private transaction comments. Successful Reset/Restore
  fence stale transaction commit and savepoint recovery, so private local or
  role text cannot reappear over the replacement.
- The controls refuse to run while prepared transactions (`PREPARE TRANSACTION`)
  exist; finish them first.
- These are logical snapshots of one in-memory database, not `pg_dump` archives,
  WAL or crash durability.
- Committed materialized WITH HOLD cursor output and returned Rows retain their
  owned values and schema across replacement. Fetch held output from a fresh
  transaction; old live transactions remain catalog-epoch fenced for execution
  and commit. Replacement never reopens a cursor's original producer.

## Reset

Atomically replaces the catalog with a freshly initialized one: user objects and
data are removed and the built-in `pg_catalog`, `pg_toast`, `public` and
`information_schema` namespaces are recreated. Database identity and attachment
owner/ACL and admission policy, roles and their committed shared comments and role/database
defaults, live sessions and their captured settings, existing pools and
non-reusable counters (such as transaction IDs) are kept.
Shared memberships, their stable row OIDs and the nonreusable membership
reservation frontier are retained by both Reset and Restore. Restore's private
staging capture preserves these values without replacing destination shared
authority; Dump never serializes membership identities or GRANT commands.
Persisted defaults remain destination cluster authority during Restore; private
replay does not apply or import them.
Parameter ACL authority is cluster-shared: Reset clears it in every attached
database, including future attachments. Local data in other databases survives.
Pending parameter writes cannot cross replacement, including a first grant
whose parameter was absent before and after replacement. Unrelated peer-local
work retains its ordinary transaction lifecycle.
Standalone replication-origin registrations and progress are replaced cluster-wide;
only the selected database's subscription registrations/progress are replaced.
Peer subscriptions and their current progress survive, including transaction-private
and savepoint-retained peer slots. Pending peer claims retain their allocation
exclusions and immutable database scope; no foreign journal inspection is required.

Simulated SELinux labels follow the selected-database snapshot scope. Dump
includes the selected database's label and persistent local object labels, with
the required registered policy identity/version, but no peer database label SQL.
Reset and Restore retain the destination's current peer database associations,
including absence, and peer-local data. Restore preserves explicit selected/local
labels from the image; Reset uses the configured startup labeling profile.
Neither control serializes or imports a live session subject or policy rules.

## Dump

Captures a consistent committed snapshot before writing, then emits PostgreSQL SQL:
owner-switching `SET SESSION AUTHORIZATION` directives, `CREATE` statements in
dependency order, `INSERT`s with canonical literals, represented database-local
comments, and sequence state. The output can also be replayed on PostgreSQL.

BRIN snapshots retain effective range width separately from configured options.
Native width comments are validated against actual staged BRIN definitions;
PostgreSQL ignores those comments and accepts the accompanying canonical typed
desummarize statements. Unknown coverage is translated through the exact emitted
row order: any unknown retained contributor leaves its destination range unknown.
Ranges with no emitted rows disappear. Restore repairs typed destination summaries
before remint and preserves retained source results and destination TEMP objects.


Historical `pg_init_privs` ACLs are preserved separately from current ACLs.
When the dump-visible history differs from the canonical fresh bootstrap
inventory, Dump emits a versioned native metadata comment containing the complete
inventory, including absence relative to bootstrap state. Extension snapshots
and removed or rewritten bootstrap records therefore retain their exact history.
If history exactly equals the canonical seed, the comment is omitted, preserving
the SQL-only canonical output for pristine catalogs and ordinary objects.
Restore resolves logical object addresses and principal names against the staged
destination before atomic publication; malformed metadata, missing identities,
I/O failures and cancellation leave the published destination unchanged. Roles
remain destination authority and must already exist. A plain SQL restore without
the metadata uses normal bootstrap and extension privilege recording. PostgreSQL
ignores the native comment rather than importing its historical catalog state.

- XML literals replay the exact accepted original spelling with explicit
  XMLPARSE DOCUMENT or CONTENT, preserving the originally requested mode.
  They do not use typed transport output, so declaration normalization and
  output warnings cannot change the dump. Restore is independent of the
  destination `xmloption`; a failed XML input leaves the old catalog intact.
  XML array leaves use the same recipe inside per-element ARRAY constructors;
  table cells keep exact lower bounds through subscripted INSERT targets.
- Not dumped: roles or their shared comments, passwords, memberships, settings,
  TEMP objects, uncommitted or prepared work, sequence `currval`/`lastval` session
  state, and commit timestamp history.
- Row-identity modes FULL/NOTHING and explicit USING INDEX replay after all
  indexes, including constraint-backed indexes, exist. DEFAULT is canonical
  without a record. Live index mode with no selected index after DROP has no
  ordinary SQL representation and is not an exact replay state; no temporary
  index or replication stream is fabricated to reconstruct it.
- Text-search template declarations preserve optional INIT, mandatory LEXIZE and
  actual callback dependencies before dictionary declarations. Seed and installed
  template relabels replay without duplicate CREATE or invented ownership.
  Restore remaps template/dictionary links together and recompiles admitted real
  dictionary resources rather than copying initialized execution state.
  Installed and ordinary xsyn dictionaries retain their genuine callback cohort,
  ordered Boolean/rules options and absence-sensitive rule source; destination
  compilation uses bundled rule bytes, never serialized runtime state.
  Thesaurus logical normalizers precede their consumers as replay-only edges,
  without changing SQL dependency or DROP behavior. Dump resolves qualified
  Dictionary options in its committed snapshot; an unqualified option uses its
  accepted initialization namespace as host-control replay provenance, never an
  arbitrary borrowed session's path. Emitted options qualify the current same-name
  target, including a recreated identity, without mutating source catalog text.
  Restore recompiles destination-owned resources and private matcher state.
  Replay provenance survives producer-session retirement and does not redirect
  runtime caller lookup. Imported dictionaries initialize under destination
  session permissions; source session initialization success is never imported.
- Native collected extended statistics retain their stale construction state,
  including joint MCV population/marginal counts and true NULL markers, in strict
  typed comments. Restore remints current type, enum-member and nested array
  identities without collecting restored rows; records without built MCV remain
  absent. Structural-tree dictionaries use a private retained-statistics
  constructor, not SQL input authority or PostgreSQL node syntax. Genuine
  destination TEMP statistics survive replacement under existing TEMP retention;
  malformed or canceled reconstruction cannot publish a partial replacement.
- Dump fails before writing anything when it cannot serialize faithfully, for
  example invalid indexes, invalid raw ACL authority or cyclic view
  dependencies (`stuntgres: cyclic view dump dependencies`).
- SQL routine declarations preserve OUT/INOUT order, TABLE mode and SETOF
  cardinality, with actual quoted or checked standard bodies. Named result and
  formal child types precede their routines; anonymous output records are
  reconstructed from formals, never emitted as independent named types.
  Source-only quoted SQL and PL retain exact source even when malformed; replay
  does not turn them into checked programs. Their real parsing, compilation and
  result checks remain invocation-owned. Checked PL replay leases, standard-body
  analysis and hard defaults retain their independent admission checks.
  Replacement maps each original record occurrence through the same context as
  stored calls/views, preserving immutable old rows and current child ownership.
  Volatility, strictness, security mode, parallel/cost/rows metadata and ordered
  routine-local configuration are declaration state and survive replacement.
  FROM CURRENT is saved as its captured value, not recaptured during replay.
  Identifier-list settings such as `search_path` replay as separate SQL SET
  arguments, preserving commas and quotes within each member rather than
  turning the entire canonical list into one schema name.
  Invocation identities, SAVE frames and live session settings are never dumped;
  restored definer calls resolve the current mapped owner and EXECUTE authority.
  Supported PL trigger/event-trigger functions restore this same declaration
  state; firing installs the current mapped body owner and local configuration
  without inventing a new firing-time EXECUTE check. Native intrinsic providers
  cannot import ignored security/configuration state through catalog validation.
  Declaration normalization uses the ordinary lock-safe callback handoff during
  replay too; invocation frames and callback results are not persistent authority.
  Accepted intrinsic-provider parallel/cost/rows patches use the existing
  provider identity replay, preserving real input signatures and owner ordering.
  Compatible live native installation headers and matching sealed procedure
  roots retain their destination identities. Fresh destinations resolve the
  symbolic declarations independently; ordinary SQL objects acquire no general
  OID-stability guarantee.
  Generated constructor metadata follows its actual type declaration; seeded
  handlers and installed providers retain their existing installation prerequisites.
  Fresh native destinations require matching genuine foreign registrations;
  replay does not fabricate native callbacks or serialize execution authority.
- Text-search dictionaries preserve their real template, ordered options, owner
  and stored regdictionary relationships. Ispell resources are explicit host
  startup data, never dump payload. Fresh destinations must register matching
  names independently; Restore compiles against destination bytes and rejects
  missing/malformed resources without publishing any replacement. Reset retains
  startup resources, and already returned typed Rows retain their values.
  Dictionary comments are descriptor state. Ordinary declarations replay their
  text; installed and detached declarations explicitly replay NULL when users
  removed a released default comment.
- Parameter ACLs roundtrip by canonical name through strict typed catalog repairs,
  preserving explicit empty arrays, ordered grantors and grant options. Restore
  replaces shared parameter authority across all destination database attachments,
  allocating identities beyond destination cluster frontiers without importing
  source OIDs. Dump excludes private grants and session setting values. Destination
  database identity/owner/ACLs/admission policy, roles and peer-local data survive replacement.
  Invalid/cancelled input or a Parameter-authority change racing the retained
  input predecessor changes no shared roots or replacement-reserved frontier.
  Unrelated subscription/statistics/local-object edits during reader I/O retain
  the ordinary replacement behavior; existing principal and live-TEMP validation
  errors keep their precedence.
- Replication origins replay exact names and logical positions, including allocated
  zero-progress slots. IDs are reminted against peer/pending registrations.
  Subscription canonical names resolve from final replay subscription identity;
  independently dropped canonical origins stay absent. Ordinary subscription-only
  dumps remain unchanged. Standalone registration and standalone/selected-database
  progress writes racing the pre-input replacement predecessor reject publication;
  peer subscription progress writes remain allowed and are preserved. No durable
  WAL state or physical flush promise is imported.
  Final preparation merges current retained peer slots (published and pending) with
  remapped imports and counts allocated zero against destination capacity before
  publishing anything. An overfull union returns `53400`,
  `could not replace replication origin progress: replacement requires R active replication state slots, but "max_active_replication_origins" is C`,
  with hint `Increase "max_active_replication_origins" and try again.` and no
  position or object fields. All catalog, data, progress, claims and frontiers remain
  unchanged on rejection; an exact-capacity union installs atomically.
  Physical origin selection, PID and configured LSN/timestamp are never replayed.
  Successful replacement clears contexts for standalone/selected-database origins
  atomically with slot replacement, before numeric IDs can be reused. Retained
  peer subscription contexts keep their selection and exclusive ownership,
  including private origins whose creation rolled back: active orphan IDs remain
  excluded from remint and their existing zero/nonzero slots count against the
  final capacity union. Unowned orphans keep ordinary replacement behavior.
  Failed controls change neither physical ownership nor slots.
  `pg_replication_origin_status` observes those real slots: create-only origins
  stay absent, allocated zero stays a row, and reminted IDs resolve current names.
  Its eager rows and captured descriptors remain usable across replacement.
  View/column SELECT and backing EXECUTE replay independently; neither physical
  local WAL positions nor timestamps are synthesized by the status projection.
- Logical publication definitions replay after referenced schemas, columns,
  final indexes and replica identities. Dump preserves options, owners, explicit
  ONLY memberships, schema edges, stable column lists and retained normal
  filters. Reset removes them; Restore remaps their real catalog references
  atomically without transporting data or contacting a publisher.
- Event triggers replay in the final DDL section, after saved data/defaults and
  attribute metadata, initially disabled and activated only after all definitions.
  Owner, function references, ordered TAG filters and O/D states survive logical
  replacement without running callbacks over the replay prefix. An event-trigger
  owner demoted from superuser is unrepresentable unchanged portable SQL; Dump
  rejects that state before writing, without changing the live role or trigger.
- Retained partition row triggers beneath a statement-level parent replay as real
  child CREATE TRIGGER statements. A paired `stuntgres-trigger-clone-v1` comment
  restores their historical parent link only in native Restore; PostgreSQL
  ignores the comment and recreates independent child triggers with the same
  firing behavior, not the native drop/detach dependency link.
- User trigger enable modes replay after every trigger definition, using ONLY to
  retain independently stored partition-clone modes. Complete four-slot
  `stuntgres-fk-trigger-mode-v2` records form a deterministic native footer with
  logical owning constraint/slot identities and a SHA256 seal of the exact SQL
  bytes preceding it; no allocated RI name or OID enters the footer. Native
  Restore applies modes after all FK declaration paths have completed. Only a
  complete snapshot whose seal matches the entire SQL stream receives its
  per-constraint data-retention waiver, preserving saved replica/disabled-trigger
  orphan rows. Edited or appended SQL loses that waiver and undergoes ordinary FK
  validation with its normal diagnostics; NOT VALID state remains unchanged.
  Valid edited SQL can restore successfully without a matching seal. Marker-looking
  text within SQL literals is ordinary data, never a decoded footer record or a
  byte range excluded from hashing.
  The seal is deterministic provenance, not cryptographic authentication.
  Malformed, incomplete, duplicate or unresolved metadata rejects the isolated
  restore without changing target data, modes or held prepared handles.
- Pending partition detachments reconstruct their attached SQL graph and saved
  executable bound CHECK, followed by one
  `-- stuntgres-partition-detach-pending-v1 <base64>` line per immediate edge.
  Standard padded base64 carries UTF-8 JSON with exactly five nonempty string
  fields, in order: `parent_schema`, `parent_table`, `child_schema`,
  `child_table`, `strategy` (`r`, `l`, or `h`). Export orders decoded name
  components, not OIDs or flattened names; records precede the sealed FK footer.
  Only genuine parser line comments are decoded. Reserved-prefix bad versions,
  malformed base64/JSON, unknown/duplicate/missing fields, wrong types and
  trailing tokens fail native Restore. Literal marker text remains ordinary data.
  The last isolated restore hook validates imported owners, exact reciprocal
  membership, strategy, absence of DEFAULT/other pending edges, and an existing
  valid enforced bound-implying RANGE/LIST CHECK before one checked publication.
  Stronger CHECKs qualify; HASH needs no replacement CHECK. No CHECK is created
  by repair. Duplicate/unresolved/invalid records, cancellation and I/O failure
  leave the destination and held handles untouched. PostgreSQL ignores the
  comment and receives attached reconstruction. Transient snapshots, cohorts,
  lock tickets and admission-proof pointers are never serialized.
- User-mapping options are written as stored, including credentials.
- Materialized view contents are carried in `-- stuntgres-matview-v1 <base64>`
  comments (JSON fields `schema`, `name`, `populated`, `rows`). Native Restore
  reloads them; PostgreSQL ignores them, leaving views unpopulated until
  `REFRESH`.
- Installed ISN scalars replay through their shared extension installation before
  consumers. Independent type names, schemas, base/array owners and codec owners
  survive replacement through validated member roles rather than labels.
  Ordinary TYPE OWNER and FUNCTION OWNER statements preserve named owners in
  native Restore and PostgreSQL replay; native owner metadata comments provide
  additional validated member-role reconciliation during native Restore.
- Installed routine EXECUTE ACLs are preserved by ordinary owner/grant SQL and
  validated declaration-identity owner metadata during native Restore, including
  owner-only defaults, named/PUBLIC grants, grant options and explicit-empty ACLs.
  PostgreSQL ignores native metadata comments but applies the ordinary ACL SQL.
- Supported SQL routines/procedures/aggregates, retained languages, foreign
  wrappers/servers, schemas, types, retained tablespaces, relations and columns
  preserve raw ACLs, named grantors/grantees, grant options and absent versus
  explicit-empty/default-equivalent arrays. Generated type companions retain
  their own raw ACLs independently of effective type-USAGE delegation.
  Exact captured schema/tablespace authority is installed before object recipes;
  type ACLs follow their identity's declaration and precede dependent consumers.
  Final bounded administrative catalog UPDATE repairs reconcile owner moves.
  Routine/type/relation locators use destination-resolved qualified
  regprocedure/regtype/regclass identities and exact column names, never
  allocated source OIDs or dense column offsets. Retained language, namespace
  and tablespace owner changes use named regrole repairs.
  Provision every named role before Restore. These generated repairs also work
  under administrative PostgreSQL replay; ordinary native UPDATE remains
  unsupported for these catalogs.
  Empty ACL repairs use a fixed lossless empty-ACL constructor rather than an
  ordinary `'{}'::aclitem[]` literal, whose zero-dimensional shape is not valid
  for PostgreSQL privilege checks. Empty remains distinct from absent NULL.
  Database registrations and destination attachment owners/ACLs are never
  serialized or changed by Restore/Reset; provision destination authority
  independently.
- Tablespace snapshots retain the two real builtin OIDs (1663/1664), their live
  names, owners and raw ACLs, not physical directories. Dump emits deterministic
  quoted forward `ALTER TABLESPACE` renames from the canonical seed names before
  initial owner/ACL repairs and dependent definitions; final repairs remain in
  place. Restore uses ordinary rename execution in its isolated staging engine,
  then atomically replaces the shared image in existing attached databases.
  Newly attached databases inherit current committed tablespace authority, not
  stale template names. Reset intentionally reseeds `pg_default`/`pg_global`;
  it does not retain renamed destination tablespaces over the replacement.
  Provision named owners/grantors/grantees before Restore. Failed or canceled
  Restore leaves current and peer authority unchanged; actual retained Rows
  continue to hold their earlier immutable image.
  No physical CREATE, placement, relocation, dependency inventory or deletion is
  serialized. Ordinary native tablespaces are unavailable, so native pinned DROP
  rejection is not proof of ordinary dependency/nonempty validation. Reference
  builtin mutations on PostgreSQL run under final ROLLBACK (DROP there is
  `25001`); committed renamed/ordinary-owner pinning and controls are native-only.
  PostgreSQL-only ordinary physical scenarios use real tablespaces and explicit
  cluster cleanup to prove dependency `2BP01`, nonempty `55000` and empty removal.
- Relation replay preserves physical attribute numbers, dropped gaps and the
  next-column highwater. Inert generated INT4 or policy-bearing TEXT declarations
  are paired with ordinary drops; inheritance layouts can use staged CREATE/ADD/DROP statements
  without renumbering surviving columns. Erased inheritance provenance uses
  ordinary generated helper tables that are detached and removed before rows.
  Restore admits only complete fresh-constructor/retirement/teardown pairs and
  publishes no helper objects. Column ACL locators remain exact live names.
  Typed tables and partitions retain ordinary pre-attachment attribute gaps
  through their existing attachment paths, with captured keys, bounds and routing.
- Column storage/compression policies replay through qualified `ALTER TABLE ONLY`
  completions. Differing duplicate index attributes and pre-rename index labels
  use late authenticated `pg_attribute` repairs with the storage/compression
  literal pair, optionally followed by a literal name, or a single literal name.
  Each repair selects one live index attribute by qualified regclass/positive
  attribute number; temporary labels avoid name collisions during SQL replay.
  These preserve logical metadata, not physical TOAST representation, and grant
  no ordinary catalog UPDATE access.
- Custom range declarations include their selected subtype class, collation,
  optional diff and generated multirange name. Restore rebuilds destination-owned
  family descriptors and endpoint values rather than retaining source captures.
  Their type-owned constructors are recreated by the type declaration, not
  independently dumped as functions. Recursive constructor SQL preserves exact
  FLOAT4 payloads and symbolic catalog-reference endpoints through the existing
  raw32 cast bootstrap and reference remappers.
  Restore syntax admission recognizes these emitted two-part constructor names
  in the current staged catalog only. Ordinary overload resolution must still
  select a validated type-owned constructor; SQL overloads and forged namespaces
  gain no replay execution authority. Recursive parameter rejection precedes
  strict-NULL evaluation, and failed admission leaves the target unchanged.
  Static recipe shapes remain independently admitted: constructor names such as
  `left` and `right` supplement, rather than shadow, those shape checks.
  The constructor-only selected-winner restriction applies to supplemental
  written replay values, not incumbent stored/default/SQL/PL body calls.
- Custom range families include the range, multirange and both array types.
  Multirange USAGE follows its owning range after array delegation; independent
  companion GRANT/REVOKE is rejected. Ownership changes move all four types, not
  the bootstrap-owned generated functions. Dropping either family schema follows
  the same canonical family dependency closure, including external columns.
  Generated range-to-multirange casts have three INTERNAL dependencies and are
  reconstructed by CREATE TYPE, never emitted as independent CREATE CAST.
  A range owner need not own or have CREATE in either family schema. As with
  domains, the dump records the captured owner, creates under privileged replay
  authority, then transfers the exact fresh range through ordinary ALTER TYPE
  OWNER. Restore admits only the immediate same-kind/name/namespace/target-owner
  pair; it does not grant schema privileges or admit arbitrary owner changes.
- Colliding imports retain target TEMP identities. Actual alias-range bound and
  member constraints activate only genuinely affected endpoint components;
  unrelated uncollided identities retain their originals. Endpoint choices and
  ordinary collisions share one complete, demand-driven capacity plan. It stops
  acquiring allocator outputs as soon as a complete assignment exists, without
  consuming speculative high identities or exhausting future ordinary DDL.
  Replacement reservations use an operation-local cursor of the same central
  allocator. Failed/canceled candidate planning or validation does not issue
  those identities or exhaust the live target. The cursor publishes with the
  catalog only after final fences, including intervening ordinary OID issuance;
  no live allocator is rewound or recycled.
  Stored companion recipes preserve their actual per-datum interval topology,
  independent of written member order; separate carrier elements do not acquire
  cross-element order. Destination subtype providers certify bounds and
  normalization outside the catalog lock before publication. Only genuinely
  unsatisfiable endpoint/ordinary capacity constraints reject atomically:
  dangling numeric identities stay fixed and target TEMP objects never move.

## Restore

Replays a Dump stream into a private catalog, then atomically **replaces** the
target's contents; it never merges. Empty input clears all user relations.

- It accepts only the statements Dump produces (declarations, data, represented
  database-local comments, owner directives, sequence state); it is not a general
  SQL script runner, and parameters are rejected.
- Roles referenced by owner directives and `regrole` values must already exist in
  the target engine (`regrole` is dumped by name). Provision them before restoring
  into another Driver.
- Native declaration and row-literal type lookup uses authenticated privileged
  authority only inside the isolated restore stage. Captured owners need not
  retain schema USAGE to replay explicitly typed composite cells, including NULLs.
  Named owners, schema ACLs and destination-resolved type identities remain intact.
  Row-literal lookup authority ends at routine invocation: lazy routine bodies
  and dynamic source SQL use ordinary caller namespace permissions. An ambient
  insertion marker outside the isolated stage grants no lookup authority.
- Any read, parse, execution or cancellation error leaves the target unchanged.
- Stored expressions and routines execute through the ordinary staged engine.
  Installed ltree array expressions remap their selected routine/operator roles
  and exact scalar/companion generations recursively, including typed NULL array
  elements. Stored rank and NULL-element values remain legal data; invocation
  validation failures during staged execution abort replacement normally.
  Foreign scans, writes and schema imports are rejected before capability
  invocation with SQLSTATE `0A000`,
  `restore cannot stage non-retractable effects` (existing more-specific
  admission errors remain intact). Database-local staged effects, including
  routine writes, sequences and large objects, remain allowed. Advisory operations
  and settings changes use the private stage's manager/session and are discarded
  with it; they neither import nor release target-session state.
- This boundary is not a sandbox for registered Go code. Authentic destination
  FDW option validators remain trusted declaration callbacks: they run normally,
  and their original errors abort publication. Their own external effects cannot
  be rolled back. Foreign definitions carry no remote rows, sampled statistics,
  private plans or callback state. Restore requires authentic destination provider
  registration; later EXPLAIN/ANALYZE uses that destination implementation.
  Composite selected query paths and effective row-mark/identity requests are
  invocation-local planning products as well: replay never discovers paths,
  negotiates marks, explains a plan, enlists or begins a foreign scan.
  External-bound handlers additionally carry a strict native prerequisite for
  original handler registration, provider name and version. Missing, mismatched,
  malformed or duplicate prerequisites fail atomically; a same-name unbound
  handler is not an authentic substitute. Replay binds destination registrations,
  never source callback pointers, and neither Dump nor Restore opens an external
  connection. Mapping credential bytes remain sensitive host output.
  Live remote sockets, PIDs, notifications, results and transactions are not
  persistent data; later restored queries open actual destination-owned sessions
  and see the external source's current data. Existing physical sessions survive
  catalog replacement; obsolete cursor/transaction resources retire through
  ordinary invalidation, and physical Close joins remaining external cleanup.
  Imported persistent identities need fresh ANALYZE. Failed/canceled replacement
  preserves existing statistics and saved results; genuine retained destination
  TEMP identities keep only their compatible existing metadata backing.
- Live target sessions and their settings survive replacement; session settings
  are not imported. Routine-body validation deferral and authenticated comparison
  replay windows are operation-local exceptions, not general SET admission.
  The SQL-body directive preserves quoted SQL source even when its soft names
  no longer bind. Complete syntax, closed formals, declarations and persistent
  structure still validate; checked standard bodies and hard declaration
  defaults retain validated, remapped identities. Catalog-dependent quoted
  analysis and result checks belong to genuine invocation, including defaults
  reached by replay INSERTs. Such execution errors abort replacement normally.
  Empty or comment-only non-VOID bodies are storable in that window but fail
  when invoked, including by replay data; empty VOID bodies remain valid.
- Foreign data wrappers referenced by the dump need matching registrations on the
  target Driver (see [DRIVER.md](DRIVER.md#foreign-data-wrappers)).
  Foreign row marks add no persistent execution state: stored locking clauses
  replay as SQL definitions, but identities/version buffers, scans, provider
  transactions and real source locks are never serialized. Dump does not release
  an existing owner's locks. Executing a restored locking query obtains a fresh
  destination provider transaction and real locks; it does not inherit the source
  owner's lock authority. Restore itself does not execute foreign locking scans.
- Commit timestamp history is cleared by Reset and Restore; the startup
  `track_commit_timestamp` mode is kept.

## Routine identity replay

Routine and aggregate rename/schema/owner changes preserve hard captured
identities. Owned SQL declarations and aggregate definitions render current
qualified names and owners, actual body/support forms and checked dependencies,
never evaluated results, frames or granted authority.
SQL and PL procedure definitions retain all formal modes, input defaults,
variadic arrays, actual language and declared output tuple types. A sole
procedure OUT remains a RECORD declaration; functions keep scalar-one-OUT
policy. Replacement shares one original-occurrence type/collation remap memo
between formals, output tuples and retained calls, never remapping an already
mapped result or serializing invocation values.
Moving aggregate definitions retain separate moving state types, forward,
inverse and final identities, external seeds and option flags. Native replacement
remaps user-defined moving states along with stored window views and frozen
routine calls; executor frames and progress are never serialized.
Quoted source remains soft/original; standard bodies retain checked identities.
The private SQL-body window does not bind quoted source merely to reconstruct
its declaration or finish replay. Lawful rename/drop/type changes can leave that
source unusable until current names/types are repaired. Direct, fresh-prepared
and held consumers use ordinary invocation checks; failed analysis does not
publish a reusable successful binding or authority.
Changed released/installed providers emit genuine ALTER FUNCTION after required
schema/extension creation and before dependent definitions. Free destination
keys move first; cycles or blocked intermediate keys may need a checked
temporary name. Stable extension slots plus validated current schema/name/signature
identify owner records, not a mutable member name in the extension target schema.

XML2's four scalar consumers use this same provider-before-consumer replay.
Renamed and detached functions keep sealed installation-slot authority while
their current names, owners and ACLs are restored normally; no parser tree,
decoder scratch, XPath frame or validation-mode snapshot enters the stream.

Provider-only streams need no SQL-body replay directive. Restore rebuilds
canonical destination providers before changes, remaps checked captures and
retains destination-configured foreign capabilities. Unchanged provider streams
remain unchanged. Roles are destination prerequisites; Reset preserves them.
Replaying emitted SQL on PostgreSQL also requires destination schema USAGE for
the owner to resolve declared support routines; fixture schema recreation does
not imply the bootstrap public-schema grants.
SQL-routine and aggregate ACLs roundtrip exactly rather than dropping grants.
Unrelated relation/column/type/namespace/default-privilege restrictions remain.
Read errors, cancellation or late invalid identity/owner/ACL replay publish
nothing; writer failures remain ordinary I/O failures.

The shared routine ALTER scenarios in `reference/query_core` check repeated
native replay, a fresh independent Driver, retained results and actual emitted
SQL on pinned PostgreSQL; see the [family testing guide](../reference/query_core/README.md#testing).
These controls are native logical replacement, not PostgreSQL physical persistence.

## Simulated database recovery conflicts

```go
type DatabaseRecoveryConflicts struct {
	Tablespace        int64
	Lock              int64
	Snapshot          int64
	BufferPin         int64
	Deadlock          int64
	ActiveLogicalSlot int64
}

func SetDatabaseRecoveryConflicts(ctx context.Context, db *sql.DB, database string, conflicts DatabaseRecoveryConflicts) error
```

- `SetDatabaseRecoveryConflicts` uses the same native unwrapped-pool and
  host-authority rules as `Reset`, `Dump` and `Restore`. It does not depend on
  the borrowed SQL role and grants no SQL `SELECT` or `EXECUTE` privileges.
- `database` is an exact decoded catalog database name (including inactive or
  `ALLOW_CONNECTIONS = false` databases) without borrowing a connection into
  that database. Unknown names, negative fields, sums overflowing `int64`, or
  pre-cancelled contexts reject atomically with ordinary Go errors.
- Publication atomically replaces the six published recovery-conflict counters
  backing `pg_stat_database_conflicts` and the derived `pg_stat_database.conflicts`
  total without resetting unrelated counters, `stats_reset`, provider generation,
  pending writer deltas, or existing session `Reader` snapshots. Passing an
  all-zero vector clears only these six counters.
- Monitoring history is runtime-only: `Dump` never serializes conflict counters,
  and successful `Reset` or `Restore` clears the replaced database's conflict
  history while leaving peer databases untouched.
