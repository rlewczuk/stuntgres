# Driver API

The public Go contract of package `stuntgres`. SQL behavior follows
[PostgreSQL 18](https://www.postgresql.org/docs/18/sql.html); native snapshot
controls are in [FIXTURES.md](FIXTURES.md).

Type inquiry expressions publish ordinary typed metadata: `format_type` returns
TEXT and `pg_typeof`/`pg_basetype` return REGTYPE (OID 2206), not display text
masquerading as an OID alias. Native REGTYPE scan values are strings formatted
from the result's captured catalog/path; retained rows keep that spelling across
later catalog replacement. Typed NULL operands still carry logical identity.

## Opening databases

- `stuntgres.NewDriver()` returns a Driver that owns independent in-memory
  clusters. `NewDriverWithConfig(DriverConfig{TrackCommitTimestamp: true})` fixes
  startup settings for every database on that Driver (the zero value leaves commit
  timestamps off; `SET track_commit_timestamp` fails with 55P02). `LogicalWAL: true`
  starts every cluster with `wal_level=logical` (source `command line`, boot value
  `replica`), which logical replication slots require.
- `d.OpenConnector(name)` opens a cluster's default database by an **exact opaque
  key** (not a connection string). Identical keys on one Driver share the cluster;
  different keys or Drivers are isolated. Clusters live as long as the Driver,
  even after every pool closes; nothing persists across process exit.
  Use `sql.OpenDB(connector)`.
- Importing the package registers one default Driver as `sql.Open("stuntgres", name)`.
  It cannot be configured, so use `NewDriver` when registering settings, foreign
  data wrappers, compiled host routine languages or text-search files, or when
  tests need isolation.
- `OpenConnector` connects as the bootstrap superuser `postgres`.
  `d.OpenConnectorAs(name, role)` asserts an existing role by exact name: a trusted
  host assertion, not password authentication. Each physical connect checks
  LOGIN and database admission before initializing defaults; role connection
  limits remain cluster-wide. Stored passwords and `VALID UNTIL` do not affect
  native admission.
- Configuration (`RegisterPasswordCheck`, `RegisterSetting`, `RegisterForeignDataWrapper`,
  `RegisterForeignValidator`, `RegisterHostLanguage`, `RegisterTextSearchFile`,
  `ConfigureIdentFile`)
  must happen before the Driver's first successful connector construction; the
  registry then freezes.
  `RegisterTextSearchFile(TextSearchFile{Name: "words.dict", Data: data})`
  registers explicit Driver-local startup bytes. Names are nonempty lowercase
  ASCII letters, digits and underscores followed by `.dict`, `.affix` or `.stop`,
  never filesystem paths. Registration rejects duplicate names and copies Data;
  nil and empty Data both supply a genuinely empty file. Content parsing belongs
  to SQL dictionary initialization, not registration.
  Ispell dictionary initialization selects these explicit `.dict`/`.affix` bytes
  by SQL basename; optional `.stop` bytes filter normalized lexemes. Explicit
  stop files override the embedded English list for ispell, even when empty.
  The immutable capability is shared across a Driver's exact-DSN engines,
  logical databases and template seed, and survives native Reset. Dump records
  dictionary definitions, never resource bytes; Restore initializes against
  destination resources and fails atomically when they are missing or malformed.
  Missing names fail; no filesystem paths, loader callbacks or sample language
  data are synthesized.

### Password-strength startup registration

Call `d.RegisterPasswordCheck()` before `OpenConnector` to enable the stock
passwordcheck policy. It is off by default; a zero-value Driver is supported.
Duplicate or late registration returns an ordinary Go error without SQLSTATE
and changes nothing. First connector construction freezes registration without
requiring Ping. Every exact-DSN cluster and logical database on that Driver
inherits the immutable capability; independent Drivers remain isolated.

The registered `passwordcheck.min_password_length` integer has byte units,
default 8 and range 0..2147483647. Its superuser context uses genuine parameter
SET grants, including effective-role membership and revocation. Single RESET
requires current SET authority; RESET ALL restores previously set values even
after grant revocation. Public `RegisterSetting` cannot replace the reserved
passwordcheck prefix. Runtime unknown-name reservation uses the original
case-sensitive prefix spelling; known-setting lookup is case-insensitive.

CREATE/ALTER ROLE and USER run the hook before clearing or encrypting supplied
nonnull passwords. Plaintext checks byte length, case-sensitive username
inclusion, then ASCII-letter/nonletter variety. Prehashed MD5/SCRAM input only
rejects an exact username password; it cannot establish general strength.
NULL clears without checking; omission preserves an existing credential.
Rejected changes publish neither accompanying role attributes nor membership.

Registration replaces server-start preload activation, not the password effects.
There is no CREATE EXTENSION package, extension membership or native C handle.
Dump omits activation and shared role credentials; Reset/Restore retain
destination startup configuration, applicable session settings and shared roles.
PostgreSQL shared-object ABI/hook chaining, postmaster/backend processes,
OS loader resources and optional CrackLib/custom-source builds are external
mechanisms. Native trusted-host admission is not password authentication.

### Simulated HBA diagnostics

`Driver.SetHBARules` replaces the eleven-column `pg_catalog.pg_hba_file_rules`
facts before or after opening connectors. It returns no error and performs no
validation, normalization, numbering or sorting. For example:

```go
d := stuntgres.NewDriver()
number, line := int32(1), int32(7)
label, kind, method := "unit-test rules", "local", "peer"
d.SetHBARules([]stuntgres.HBARule{{
    RuleNumber: &number, FileName: &label, LineNumber: &line,
    Type: &kind, Database: []string{"all"}, UserName: []string{"all"},
    AuthMethod: &method, Options: []string{"map=unit"},
}})
// Replacement is allowed at any time, including on existing pools/statements.
d.SetHBARules(nil) // clear all diagnostic rows
```

All fields are independent diagnostic facts. Nil scalar pointers mean SQL NULL;
nonnull pointers preserve zero and empty strings. Nil arrays mean SQL NULL,
nonnull empty slices mean `{}`, and `[]string{""}` means one empty element.
Supplied sequence, duplicate rows, labels, line/rule numbers, options and errors
are preserved verbatim, including parsed fields alongside an error. An Error
field is a text cell, not a raised SQL exception. Arbitrary simulated combinations
need not correspond to a PostgreSQL file-parser result.

Set copies the whole batch, every scalar pointee and every array once before
publishing an immutable snapshot. Callers may mutate inputs after return, but
not concurrently with Set. Each execution captures one complete current batch;
Prepare and metadata never freeze facts. Retained Rows own their old values,
arrays and metadata across replacement, clear, controls and pool closure.
Unconfigured and cleared state give typed zero rows with the full schema.

Current view/used-column SELECT and backing routine 3401 EXECUTE remain separate
owner-only initial grants, rechecked on every direct/held/prepared execution
before capturing facts. Secrets are not redacted. Statistics/monitor/settings
roles have no implicit access. The backing routine provides metadata/ACL
authority, not a separately callable native SRF.

A stable holder is shared by every exact DSN and current/future logical database
on this Driver, including a zero Driver; independent Drivers isolate state.
Reset and Restore retain the destination holder and latest facts, never a source
Driver's facts. Dump excludes rules, labels and secrets while replaying modified
view/column/routine ACLs symbolically. Failed/cancelled Restore preserves data,
ACLs, facts and retained Rows.

This API does no file access, parsing, DNS, authentication, network connection or
reload. FileName is a diagnostic label, not a path capability; `SHOW hba_file`
remains an unrelated simulated setting. Trusted-host role admission is unchanged.

### Native identity-file inspection

```go
d := stuntgres.NewDriver()
if err := d.ConfigureIdentFile("/absolute/path/pg_ident.conf"); err != nil {
    return err
}
connector, err := d.OpenConnector("application")
if err != nil {
    return err
}
db := sql.OpenDB(connector)
defer db.Close()
```

`ConfigureIdentFile` attaches exactly one cleaned absolute path before the first
successful connector. Empty, relative, NUL-containing, duplicate and late
registrations return ordinary host errors, without SQLSTATE. Registration,
connector construction, Prepare and metadata inquiry do not open the file.

**Security boundary:** this trusted native capability reads the file and its
entire PostgreSQL include graph under the process's OS permissions. It is not a
directory sandbox: absolute paths, `..` and symlinks may escape its directory.
Do not attach untrusted files to a process with broader filesystem authority.
The attachment is independent of the simulated `SHOW ident_file` label; it does
not configure or simulate authentication.
Absolute include and `@file` spellings are preserved, including `.`/`..` and
symlink traversal, unlike the separately cleaned startup attachment. Relative
include names are resolved and canonicalized against their containing file.

Authorized `pg_catalog.pg_ident_file_mappings` queries read current bytes,
including `include`, `include_if_exists`, sorted `.conf` directory inclusion and
`@file` field expansion. Quotes, comments, physical-line continuations and
PostgreSQL ARE validation preserve actual filename/starting-line provenance.
Valid mappings receive consecutive numbers; invalid rows have NULL mapping
fields and an English `error` cell. Patterns and role/backreference text are
validated where appropriate but never matched, substituted or resolved.
Every physical append strips all trailing CR/LF from the accumulated logical
line before continuation processing. Outside quotes, CR separates authentication
fields like space/tab; inside quotes it remains literal. Directory inclusion
retains successful rows and accumulates the last file-open diagnostic after each
selected file, including successful opens, matching PostgreSQL's retained error
state. Consequently its newline-separated directive diagnostic may repeat an
earlier failure. `include_if_exists` suppresses ENOENT only, not permission or
nesting depth failures.

Without an attachment the view returns zero rows. An attached empty file or
missing optional include likewise produces no rules. An explicitly attached
missing top file fails with `58P01`, not a fabricated empty result. View SELECT
and independent backing-function EXECUTE are checked before file access on
every execution, including retained statements. Both are owner-only initially;
`pg_read_all_stats`/`pg_monitor` membership alone is insufficient. Explicit table,
column and routine grants retain ordinary SQL meaning. The routine descriptor
supplies view metadata/ACL authority, not a separate native callable SRF.

Each execution materializes owned rows: file edits/removal, Reset and Restore do
not change already-open results. New executions reread current files without
reload. All exact-DSN engines, logical databases and template seeds on one Driver
share its immutable attachment; independent Drivers remain isolated. Pool return,
reconnection and closing pools do not clear it. Reset retains the attachment and
reinstalls default ACLs. Restore retains the **destination** attachment and
replays symbolic view/column/routine grants; failure preserves destination state.
Dump never reads or serializes file paths, bytes or parsed rules.

### Application-supplied routine languages and SQL transforms

`d.RegisterHostLanguage(HostLanguageDefinition)` registers compiled application
code before opening a connector. It copies declaration slices, checks shape and
duplicates atomically, and runs no application callback. Independent Drivers have
independent registrations. This is a native Go callback ABI, not Go source
interpretation, PL/Python, PL/Perl, PostgreSQL's C ABI or a shared-library loader.

A definition supplies a stable `Provider`/`ABIVersion`, decoded language `Name`,
exact `HostName{Schema, Name}` handler name, `Trusted` security decision and a
non-nil `HostHandlerFunc`. Its handler receives the already-resolved immutable
`HostProgramFunc` and actually invokes supplied compiled code. Program definitions
carry exact `ID`, `Version`, ordered input/result `HostType`s and non-nil
executable functions. SQL `AS 'program-id'` selects that registered program;
arbitrary source and symbol/library forms do not manufacture execution.
Functions support ordinary scalar IN arguments/results. Procedures support
ordinary scalar IN arguments and exactly one scalar OUT or INOUT matching the
Program result; CALL returns the shared output record, including a NULL member.
Void, multiple-output and general composite host ABIs remain unavailable.
Existing SQL/PLpgSQL and absent external-runtime boundaries remain separate.

`HostType` supports `HostBool`, `HostInt4`, `HostInt8`, `HostText` and the genuine
extension-owned `HostHstore`. Registration does **not** install hstore. Explicit
`CREATE EXTENSION hstore` supplies its actual type generation and materializes
independent registered converter procedures and bootstrap associations, not extra
released extension members. `HostConversionDefinition.Bootstrap` designates at
most one actual pair per logical type in a language. Other conversion definitions
may supply real defaults without creating pair rows.

`CREATE FUNCTION` and `CREATE PROCEDURE ... TRANSFORM FOR TYPE hstore` opt that
routine into its actual type/language pair. A globally registered bootstrap pair
does not opt other routines in. Omission uses genuine registered language defaults;
one-direction pairs fall back only to the missing direction's actual default,
never an implicit identity/text conversion. Program definitions have no conversion
selector fields: SQL association is the sole selection authority.
The ordered list preserves duplicate normalized type IDs and normal dependency
edges, even for types absent from the signature. Array/domain-over-array list
entries select their element pair; scalar domains retain their own identity.
This list normalization does not add array/domain host carriers.
Missing type/language pairs fail with SQLSTATE 42704. List-only types do not add
type-USAGE or callback-EXECUTE requirements; signature types, language authority,
schema creation and replacement ownership retain their ordinary checks.
`ALTER FUNCTION/PROCEDURE ... TRANSFORM` is invalid syntax. Use CREATE OR REPLACE;
omitting the clause removes the old association without changing routine identity.

SQL `CREATE [OR REPLACE] TRANSFORM FOR type LANGUAGE language (...)` and
`DROP TRANSFORM [IF EXISTS] FOR type LANGUAGE language [RESTRICT|CASCADE]`
manage actual catalog definitions. FROM SQL and TO SQL independently name normal
scalar one-INTERNAL-argument functions: FROM returns INTERNAL; TO returns the
transform type. At least one direction is required; replacement clears omitted
directions and preserves the pair OID. CREATE checks type ownership/USAGE,
language USAGE, and each callback's ownership/EXECUTE. DROP checks type ownership,
not language ownership. Pseudo-types and domains cannot define transform pairs.
Pairs have normal type/language/callback dependencies but no owner, ACL or
invented extension membership. RESTRICT and CASCADE use the ordinary dependency
graph, including associated routines and their actual dependent objects.

Registered callbacks remain VOLATILE by default. An owner who can truthfully
promise purity may explicitly `ALTER FUNCTION callback(internal) STABLE` or
`IMMUTABLE` before CREATE TRANSFORM. A current VOLATILE function is rejected at
CREATE even when an existing pair lawfully survives a later ALTER VOLATILE.
This exception admits volatility only for genuine registered directional
callbacks; STRICT, security and unrelated provider restrictions are unchanged.
Different genuine conversion IDs may supply the two directions. A declared
non-host callback can be honest metadata, but cannot acquire a native callback
ABI: a nonzero unavailable direction errors instead of using a default.
Replacement atomically refreshes associated declarations, captured defaults and
bodies, and later held-call admissions without mutating older accepted artifacts.

Callbacks use only context and plain Go carriers:

- `HostSQLValue` contains a logical type, SQL-null flag and one matching
  Bool/Int64/Text/Hstore payload. Integer range, text and returned-carrier checks
  precede publication into SQL values.
- `HostHstoreEntry{Key, Value, Null}` is an owned pair projection.
  `HostHstoreMap map[string]HostHstoreValue` distinguishes a missing key, a null
  entry and a textual value; `HostHstoreValue{Text, Null}` allocates no per-value
  string pointer. A genuine map converter traverses the owned entries into a
  map, and its reverse validates/projects the returned map into entries.
- `HostObject{Null, Value}` distinguishes top-level SQL NULL from language objects.
  A map ABI must reject a nil nonnull map; an allocated empty map is nonnull.
  STRICT calls retain the shared SQL invocation-demand and typed-null rules.

FROM SQL, handler/program and TO SQL callbacks run synchronously outside engine,
replacement-reservation, session and settings mutexes. Context cancellation is
cooperative: arbitrary application Go code cannot safely be killed. Close any
application-owned resources in the supplied callback's own defers. A separate
connection may be used for reentry; recursively using the same busy physical
connection is not promised. Balanced current operation/epoch/capability and
EXECUTE readmission surrounds each individual callback, including the program
invoked inside a handler, before another capability or returned carrier is used.
The program capability lent to the handler is detached on unwind: retaining it
cannot retain a live SQL frame/authority or execute it after invocation ends.
The common routine environment owns settings/security unwind and statement
rollback. Native callback/registration/capability errors are not fabricated
Python diagnostics.

Input carriers never expose immutable SQL backing. Returned storage must not be
mutated concurrently during transfer; mutation after the SQL invocation completes
cannot alter detached SQL results. Applications remain responsible for their own
callback data races. Stable provider/ABI/program versions are application promises
of compatible semantics and object representation, not function-pointer equality.
Native logical replay requires explicit matching destination registration and
never serializes executable closures or claims that a Go-host stream runs as
Python SQL on PostgreSQL.
Native replay rebinds to the destination's immutable registered capabilities and
fresh catalog/type/pair generations. It preserves dropped/renamed providers and
real surviving directions rather than re-installing them from names. The strict
`stuntgres-host-runtime-v2` prerequisite envelope intentionally rejects old v1
streams after removal of Program selector fields; no legacy interpretation or
compatibility shim is provided. The unchanged versioned absence boundary
preserves missing pairs before declarations consume them. Logical transform SQL
then restores surviving explicit direction selections after callback/language
identity and owner replay. Genuine final-VOLATILE callbacks needed by explicit
pair replay receive a bounded private STABLE annotation around those declarations,
then return to VOLATILE before consumers or publication; no callback runs between.
Strict destination registration and owner import remain required. This API never
loads external libraries or persists runtime objects.


### Selecting a logical database

SQL `CREATE DATABASE` registers a database in the selected cluster. Roles,
database owner/ACL metadata and configuration-parameter identities/ACLs are
shared; ordinary objects, data and physical-session setting values belong to
their database/session. Existing and future attachments consume the same
committed parameter authority; transaction-private grants remain private until
commit. Default connectors retain the original
attachment and its UTF8-validated, DSN-derived NAME (at most 63 complete UTF8
bytes); clipped display-name collisions never merge distinct opaque keys.

`d.OpenDatabaseConnector(key, database)` selects an existing database as the
bootstrap principal. To combine selection with a trusted role or notice handler,
copy an existing connector:

```go
base, err := d.OpenConnectorAs("opaque cluster key", "app_owner")
if err != nil {
    return err
}
selected := base.(*stuntgres.Connector).WithDatabase("app_database")
db := sql.OpenDB(selected)
defer db.Close()
```

`WithDatabase` preserves role and notice configuration without retargeting the
original connector or live sessions. Every physical Connect resolves the selector
and atomically checks ALLOW_CONNECTIONS, CONNECT, then the database connection
limit before defaults callbacks. Disabled databases reject everyone (FATAL 55000);
superusers bypass CONNECT and limit rejection but occupy counted physical slots.
Database limits count reservations, initialization, live sessions and terminal
cleanup, not borrowers. Returning a borrower does not free a slot; physical close
does so only after cleanup drains. Cluster-wide role limits count the same retained
physical admissions and are fenced again at session publication. Names are exact decoded names, not SQL-quoted, URL-decoded or trimmed.
Explicit empty is not the default: it fails with FATAL 3D000 even when the opaque
DSN itself is empty and its original attachment has an empty catalog name. An
unselected connector still reaches that original attachment. Other missing names
also fail with FATAL 3D000 and are never created by connecting.
CONNECT denial is FATAL 42501; an applicable full
database limit is FATAL 53300. Revocation after reservation affects the next
physical admission, not the retained admission; SET ROLE never re-admits.

Database rename changes explicit name lookup only at commit. Old explicit
connectors then fail; new-name connectors reach the same data and OID. Default
connectors follow the original stable target across rename. A public physical
reservation, live session or prepared transaction prevents rename; returning a
pool borrower is not physical disconnection.

`DROP DATABASE [IF EXISTS] name`, with optional `[WITH] (FORCE [, ...])`, retires the exact selected
database incarnation. Ordinary DROP refuses physical reservations, initializing,
live and ending sessions and detached prepared transactions. FORCE first checks
every authenticated victim's termination privileges, then cancels and joins real
session/resource teardown; it never rolls back prepared transactions. Active
logical slots and every subscription, including disabled slot-NONE declarations,
refuse before termination. Inactive database-owned logical slots are retired.
Existing slots remain accessible from peer databases while victims drain; final
retirement rechecks actual slot ownership before removing inactive target slots.
Database-owned definitions, backing, defaults and labels disappear atomically;
peers and cluster roles, ACLs, parameters, tablespaces and standalone origins remain.

The original default target remains a nonselectable shared-authority holder
after DROP. Default Connect fails with FATAL 3D000 naming its last attached
name, including a rename. It never falls back to a peer, bootstraps a replacement
cluster or adopts a recreated database of the same name. Explicit selectors can
reach the fresh incarnation. Exact opaque Driver keys and independent Driver
isolation are unchanged; explicit peer login and shared activity/statistics/reset
authority remain usable after default retirement.


Reset/Dump/Restore and InspectIndex capture the selected database before releasing
the borrower. Controls require an unwrapped native pool. Local data replacement
affects only that database, preserving registrations, owners/ACLs, template and
admission flags, limits, logical placement, recorded collation metadata, shared
roles and other targets. Parameter ACL authority is the shared exception: Reset
clears it cluster-wide and Restore replaces it cluster-wide with valid destination
identities. Session setting values are not shared or imported. Dump excludes
cluster registration and roles; see [FIXTURES.md](FIXTURES.md).
Capture and final publication require the same live database incarnation.
A captured Reset/Restore cannot publish after DROP/recreation, and a stale
InspectIndex or uncaptured Dump fails ordinarily rather than panicking or
retargeting by name. The ordinary native error is
`stuntgres: database retired before control publication`. A fully detached Dump
capture may finish writer I/O after retirement; retained committed Rows and
statistics cuts remain immutable. No database lock is retained across external I/O.


Builtin tablespace names retain their supported Reset/Restore image. Without an
explicit repair, replacement preserves latest destination tablespace OWNER/ACL,
including changes after a dump was captured. An alias-bearing dump retains its
rename and exact canonical OWNER/ACL repairs. Deliberately supplied canonical
native repairs change only their touched fields, with pre-reader predecessor
fences and atomic selected-data/all-target authority publication.
Replay starts with canonical builtin names. Input addressing an alias must first
establish it through supported rename SQL; repair never uses a hidden alternate
destination spelling.

### Pending relation block statistics

`pg_stat_get_xact_blocks_fetched(oid)` and `pg_stat_get_xact_blocks_hit(oid)` return
nullable INT8 scalars through direct and prepared SQL. Their arguments identify
tables or indexes, not backend PIDs. NULL returns NULL; an unknown OID or an
identity with no own pending requests returns zero. Ordinary routine EXECUTE
admission applies to surviving calls, without a target SELECT or monitoring-role
requirement. Shared strict planning may erase a constant/custom-bound NULL call
before execution; a runtime column-NULL call still requires EXECUTE.

Native accounting estimates one resident logical-page request per actually
reached nonempty source invocation, adding one to both fetched and hit. Fetched
includes hits; the figures are request estimates, not rows, physical disk reads
or cache occupancy. Private and TEMP reads count independently of shared-buffer
eligibility. Prepare, EXPLAIN-only, pruned sources and unchosen indexes do not
manufacture requests.

These getters read the physical connection's live unflushed pending pair,
independently of none/cache/snapshot consistency. They neither create a snapshot
timestamp nor flush; clearing a snapshot leaves the pair intact. track_counts
suppresses new collection without hiding prior pending values. Timing/activity
tracking does not gate these requests. Performed existing-object reads survive
statement/savepoint rollback. Pending retires after successful publication and
may survive COMMIT/ROLLBACK when normal publication is throttled; it is not
transferred to a prepared-transaction finisher. Native replacement and actual
object retirement retain the ordinary generation and identity fences.

### Recovery prefetch monitoring

`pg_catalog.pg_stat_recovery_prefetch` (also unqualified on the ordinary catalog
path) is a read-only singleton, including outside recovery. Its ten nullable
attributes, in order, are `stats_reset timestamptz`, `prefetch bigint`,
`hit bigint`, `skip_init bigint`, `skip_new bigint`, `skip_fpw bigint`,
`skip_rep bigint`, `wal_distance integer`, `block_distance integer`,
`io_depth integer`. Native metadata reports known nullable=true, including for
empty results; the final three gauges are INT4, not bigint.

The technical model is deterministic: the six counters project published genuine
prefetch events in declaration order, and the three gauges project current
published WAL distance, block distance and I/O depth. With no corresponding
physical recovery-prefetch facility or event, all nine values are exactly zero.
They are technical estimates, not physical WAL or worker measurements. Ordinary
SQL, settings, pool churn and monitoring reads do not manufacture such events.

Successful engine construction records initial `stats_reset` once, in UTC at
microsecond precision. Reads and preparation never initialize or advance it;
genuinely absent reset metadata projects typed NULL. Every execution reads
current provider state, independently of none/cache/snapshot consistency, without
constructing a cumulative snapshot timestamp. Returned Rows retain their own cut;
a retained prepared statement obtains a fresh cut on its next execution.

`pg_stat_reset_shared('recovery_prefetch')` and its NULL/no-argument all-family
forms record genuine reset metadata and zero the six counters while preserving
current gauges. Reset is immediate and survives transaction rollback; resetting
another family leaves this row unchanged. Successful native Reset/Restore clears
all nine values at accepted installation and replaces the reset timestamp.
Failed or canceled controls leave the row unchanged; Dump excludes this history.

PUBLIC SELECT uses ordinary current relation/column ACLs, with no field redaction
for ordinary or monitoring roles. Reset EXECUTE is separate: monitoring membership
alone does not grant it, and explicit grant/revoke affects retained statements.
INSERT/UPDATE/DELETE reject with 55000 and the non-updatable-view Detail and
INSTEAD OF trigger-or-rule Hint, including WHERE FALSE. TRUNCATE rejects with
42809 (`"pg_stat_recovery_prefetch" is not a table`); COPY FROM rejects with 42809
(`cannot copy to view "pg_stat_recovery_prefetch"`) and its INSTEAD OF INSERT Hint.
There is no portable row order without ORDER BY.

### SLRU monitoring

`pg_catalog.pg_stat_slru` (also unqualified through the ordinary catalog path)
has nine nullable attributes in order: `name text`, `blks_zeroed bigint`,
`blks_hit bigint`, `blks_read bigint`, `blks_written bigint`, `blks_exists bigint`,
`flushes bigint`, `truncates bigint`, `stats_reset timestamptz`. Typed metadata
survives empty results and held prepared reexecution. Exactly eight cluster-wide
category rows exist: commit_timestamp, multixact_member, multixact_offset, notify,
serializable, subtransaction, transaction and other. No order is portable without
ORDER BY; other aggregates otherwise unlisted SLRU caches, not extension rows.

Names are genuine fixed metadata. Reset timestamps come from successful engine
initialization, explicit reset or accepted native replacement, in UTC microseconds;
reads/Prepare never create reset events. Each technical counter is the sum of
admitted corresponding provider events. No physical SLRU facility exists in the
embedded engine, so all seven are deterministic **zero technical estimates**, not
physical measurements; ordinary SQL, settings and transactions invent no activity.
An explicitly uninitialized provider retains NULL reset metadata.

The existing session reader supplies one atomic family per execution in none
mode; cache retains the whole family on its first access, while snapshot shares
the first cumulative all-family cut and snapshot timestamp. Peer resets leave
cache/snapshot unchanged until clear, transaction end or settings-generation
transition. Preparing alone does not fetch. Returned Rows retain their own cut;
held statements execute against current authority and the applicable reader cut.

`pg_stat_reset_slru(name)` zeros the named published entry; unknown, case/space
mismatches and empty names select other. NULL/no argument resets all eight.
`pg_stat_reset_shared('slru')` and shared NULL/no-argument forms also reset all;
database-local `pg_stat_reset()` does not. Resets record genuine event times,
survive rollback and preserve pending reports and retained reader snapshots.
Default reset EXECUTE requires superuser; explicit grants work independently of
monitoring membership. Native Reset/Restore clears all counters and records new
reset times while retaining already returned Rows; failed/canceled controls and
Dump do not change or serialize monitoring history.

PUBLIC SELECT exposes all eight rows/fields without privilege masking. Current
view/used-column SELECT and backing `pg_stat_get_slru` EXECUTE ACLs apply on every
execution, including held statements; no callable getter is added. INSERT, UPDATE
and DELETE reject with 55000, exact non-updatable-view Detail and operation-specific
INSTEAD OF trigger/rule Hint, even with WHERE FALSE. TRUNCATE rejects with 42809
(`"pg_stat_slru" is not a table`); COPY FROM rejects with 42809
(`cannot copy to view "pg_stat_slru"`) and the INSTEAD OF INSERT trigger Hint.

### Replication slot inventory

`pg_catalog.pg_replication_slots` exposes the released 21 nullable typed fields,
including NAME slot/plugin/database identities, OID database identity, XID
horizons, PG_LSN retention/confirmation positions and TIMESTAMPTZ inactivity.
Empty direct and prepared results preserve the full descriptors. Rows are the
cluster's actual logical slots (see [Logical replication slots](#logical-replication-slots-and-decoding))
in creation order, including a slot still waiting for its consistent point
(NULL `confirmed_flush_lsn`); no physical slot exists. Dump/Reset/Restore
preserve user-view recipes and edited metadata ACLs; Dump never carries slots.

PUBLIC SELECT exposes metadata without creator/database/monitor-role filtering.
Current view/column SELECT and backing `pg_get_replication_slots` EXECUTE remain
independent checks on every held execution; LIMIT0 still initializes the backing
function, while a proven false input can avoid that initialization. The backing
declaration grants no callable API. The released database LEFT JOIN is preserved
in view definitions; ordinary read-only view and COPY diagnostics apply.

### Logical replication slot monitoring

`pg_catalog.pg_stat_replication_slots` (also unqualified on the ordinary catalog
path) is read-only with ten nullable columns: `slot_name text`, `spill_txns`,
`spill_count`, `spill_bytes`, `stream_txns`, `stream_count`, `stream_bytes`,
`total_txns`, `total_bytes` (all bigint), and `stats_reset timestamptz`.
Empty results retain these descriptors, including held prepared executions.

Each actual logical slot has one row from its creation; physical slots and
orphan statistics facts are not inventory. Decoding counters are not collected
and read zero. `pg_stat_reset_replication_slot(name)` sets `stats_reset` of an
existing slot (22023 for an absent one); NULL resets every slot. Reading or
preparing the view neither changes provider facts nor initializes cumulative
statistics snapshots.

PUBLIC SELECT uses current ordinary relation/column ACLs, without role-dependent
field masking. INSERT/UPDATE/DELETE, including zero-match mutations, reject with
55000 and the standard non-updatable-view Detail and operation-specific
INSTEAD OF trigger-or-rule Hint. TRUNCATE rejects with 42809
(`"pg_stat_replication_slots" is not a table`); COPY FROM rejects with 42809
(`cannot copy to view "pg_stat_replication_slots"`) and its INSTEAD OF INSERT Hint.
There is no portable row order without ORDER BY.

### IO capability monitoring

`pg_catalog.pg_stat_io` is PUBLIC-selectable, without row filtering or field
redaction. Its twenty nullable columns preserve PostgreSQL 18 order and types:
`backend_type text`, `object text`, `context text`, `reads bigint`,
`read_bytes numeric`, `read_time double precision`, `writes bigint`,
`write_bytes numeric`, `write_time double precision`, `writebacks bigint`,
`writeback_time double precision`, `extends bigint`, `extend_bytes numeric`,
`extend_time double precision`, `hits bigint`, `evictions bigint`, `reuses bigint`,
`fsyncs bigint`, `fsync_time double precision`, `stats_reset timestamptz`.
Byte totals are unconstrained exact numeric values; times are milliseconds.

The 79 backend/object/context combinations describe static IO capabilities,
including relation/init, not actual embedded workers or observed physical IO.
Unsupported operations and all their companion fields are NULL. Supported
operations use a declared deterministic absent-facility technical estimate:
the physical PostgreSQL IO event set is empty, so counts, summed bytes and
summed durations are typed zero. Logical table and sequence activity never
invents physical IO, and timing settings do not change capability NULL masks.

One existing transaction-owned statistics reader supplies the common SharedIO
reset timestamp to every row, including `object='wal'`. IO/all-shared resets
update it; a WAL-only reset does not. Reset does not clear a retained cache or
snapshot and survives rollback; clear/end releases the retained cut.
The existing reset function retains its EXECUTE ACL. Read-only INSERT, UPDATE
and DELETE use 55000 with the common view Detail and operation-specific Hint,
even with false predicates; TRUNCATE and COPY FROM use 42809.
Prepared and empty results retain ordinary metadata. Use ORDER BY when order
matters; no implicit row order is portable.

### Session activity monitoring

The callable backend-current functions use ordinary computed result metadata:
expanded fixed OUT fields preserve names/types and typmod -1, with unknown
nullability and no table/attribute origin. A target-list call has one RECORD
column; activity/IO are sets, backend WAL is scalar. Strict NULL/unknown IO is
empty with complete metadata; whole-NULL backend WAL expands to one five-NULL
row. Prepare/Describe retains no target, activity/cumulative cut or privilege
decision. Execution shares the view's raw activity lifetime and current mask;
backend metrics additionally require a still-live owning session, and cache
both IO and WAL together. Clear/end releases captures without flushing/resetting
the provider. Returned native Rows remain detached across later resets or
accepted native catalog replacement; monitoring history is not Dump state.

The legacy identity family takes backend **slots**, not PIDs:
`pg_stat_get_backend_idset()` returns an unordered SETOF INT4 of zero-based live
slots. `pg_stat_get_backend_pid`, `pg_stat_get_backend_dbid`,
`pg_stat_get_backend_userid`, `pg_stat_get_backend_start`,
`pg_stat_get_backend_client_addr` and `pg_stat_get_backend_client_port` each take
one unnamed integer and return INT4, OID, OID, TIMESTAMPTZ, INET and INT4,
respectively. Slots remain stable for a physical attachment and may be recycled
after retirement; removing another backend never renumbers survivors. PID,
database and immutable login OIDs are public. Start/address/port require current
inherited target-login or `pg_read_all_stats` authority, including superuser.
Native endpoints are typed NULL, never loopback or Unix-socket port -1.
The seven calls share the unmasked activity cut independently of cumulative mode:
retired identities stay readable in a retained cut until clear/end; a fresh
unrepresented slot returns typed NULL for every scalar. A genuinely reused slot
instead identifies its new physical owner. NULL input gives one typed NULL
scalar row, including scalar FROM. Computed metadata has unknown nullability;
native integer/OID, timestamp and INET scan types are int64, time.Time and string.
Prepare retains only typed recipes; each Execute rechecks current authority.
Cumulative resets and native Reset/Restore preserve surviving slot/PID/login/
database/birth; monitoring identities and history are not serialized by Dump.

The six scalar `pg_stat_get_backend_{activity,activity_start,xact_start,
wait_event,wait_event_type,subxact}(integer)` inquiries use those same slots.
Activity is the original most-recent SQL source; the two times are TIMESTAMPTZ.
Waits are current actual wait name/type over the retained physical incarnation,
not cached lock state. Native idle has no socket wait. Current inherited
authority masks activity and both waits with `<insufficient privilege>` and
times with NULL. Missing slots instead return `<backend information not available>`
for text and NULL times; an empty stored query returns
`<command string not enabled>`. Subxact is an unredacted scalar RECORD with
`subxact_count INT4, subxact_overflowed BOOL`, counting actually assigned cached
child XIDs, not savepoint depth. RELEASE retains children; subtree abort removes
cached members without refilling from uncached survivors; overflow stays sticky
until top completion. The cache holds 64 children. NULL input is whole SQL NULL;
a missing slot is a nonnull record with two NULL attributes. FROM always yields
one scalar row. Native TEXT/RECORD scan as string, finite TIMESTAMPTZ as time.Time;
record expansion uses int64/bool. Prepare retains only the typed recipe and
fixed OUT metadata; query/times/count share the activity cut until clear/end,
while current privileges and genuine waits are resolved on each Execute.
Held statements retain their builtin-only OUT contract across native Reset/
Restore and rebind execution to the replacement catalog; already returned Rows
keep their pre-replacement descriptors and values.

`pg_catalog.pg_stat_activity` (also unqualified on the ordinary catalog path) is
one read-only system view with exactly 22 nullable columns, in release order:
`datid oid`, `datname name`, `pid integer`, `leader_pid integer`, `usesysid oid`,
`usename name`, `application_name text`, `client_addr inet`, `client_hostname text`,
`client_port integer`, `backend_start timestamptz`, `xact_start timestamptz`,
`query_start timestamptz`, `state_change timestamptz`, `wait_event_type text`,
`wait_event text`, `state text`, `backend_xid xid`, `backend_xmin xid`,
`query_id bigint`, `query text`, `backend_type text`. Native driver metadata
reports known nullable=true for every column, even normally populated identities.
Prepared projections, parameters and empty results retain these ordinary types.

Rows describe actual physical logical sessions across databases in this Driver's
cluster, not OS processes or threads. `pid` is the same identity as
`pg_backend_pid()`, `backend_type` is `client backend`, and backend birth survives
pool return/reborrow, transactions and native catalog replacement. No background
process rows are fabricated. Native client address/hostname/port and an absent
real parallel leader are NULL; an idle native session has no invented ClientRead.
There is no portable row order without ORDER BY.

The public fields are `datid`, `datname`, `pid`, `usesysid`, `usename`,
`application_name`, **`backend_xid` and `backend_xmin`**. Protected fields require
inherited privileges of the logged-in target role or `pg_read_all_stats`, using
the observer's current_user (including superuser). Mere non-INHERIT, SET-only or
ADMIN-only membership does not suffice. Target SET ROLE never changes login
identity: `usesysid` remains the authenticated principal's OID. `usename` is its
current role-catalog joined name, not a connection-time or activity-cut spelling;
a rename is visible even through a retained prepared activity cut. If the target
physically retires and its role is dropped, a retained row keeps its public OID
and captured facts with typed NAME NULL for `usename`. The missing target grants
no ordinary target-role privilege; valid superusers and inherited stats readers
retain their authority. Malformed principal provenance and invalid current
observers still fail normally. Every other field is NULL for an unauthorized
observer, except `query`,
which is exactly `<insufficient privilege>`. Authorization is reapplied to each
execution, including retained prepared SELECTs and cached activity cuts.
Reference grant/revoke witnesses first receive committed catalog authority through
a directly parsed pg_roles read and independently assert pg_auth_members and
pg_has_role, then execute the same retained SELECT against the same activity cut.
They do not confuse queued PostgreSQL catalog invalidations with activity caching.

The first activity or SSL access retains one unmasked detached transaction cut,
including membership, query/state/clocks and canonical sampled XID/xmin,
independently of cumulative none/cache/snapshot mode. Either view sees that same
cut until `pg_stat_clear_snapshot()` or transaction end releases it. Activity/SSL
access alone does not construct or replace a cumulative snapshot timestamp.
Waits are live on every execution: a cached active row can lose its wait after
cancellation, or retain old membership after termination until clear/end.
Returned Rows itself is detached. Actual blocking locks report Lock/relation,
Lock/advisory or the admitted dependency type; actual sleep reports Timeout/PgSleep.
Blockers belong to pg_blocking_pids/pg_locks, never leader_pid.

Query text is the real top-level source, including comments/placeholders, clipped
to at most 1023 UTF8 bytes without splitting a character; current_query() keeps
its separate full-source contract. Idle retains the last query/start/ID.
Source-less native driver BeginTx/Commit/Rollback change real state/transaction
clocks but retain the last actual SQL source/start/ID; they invent no SQL, and
before the first actual SQL those query fields remain NULL.
Top-level abort clears xact_start even in an aborted SQL block; a live parent
savepoint transaction retains its start. Application name follows actual
SET/RESET/LOCAL/rollback values, including the empty string.

XID is assigned canonical low32 only, never allocated by monitoring; xmin is the
accepted advertised public snapshot horizon, not writer order. Missing values
are NULL. Query ID is NULL when no genuine computing path is active. The existing
native startup-active pg_stat_statements module computes analyzed top-level IDs
under its actual tracking policy; SQL installation does not activate it. No raw
text hash or neighboring compute_query_id implementation fills missing IDs.
With track_activities=off, state is disabled, query is empty, query/transaction/
state timestamps and query ID are NULL; genuine identity/application/backend
birth remain. Actual live waits are independent of that tracking switch:
disabled native commands still expose their real lock/sleep waits, while native
idle has no socket wait. The TCP oracle can report Client/ClientRead even while
disabled. Reenable resumes source/timestamps at a real command.

INSERT/UPDATE/DELETE reject with 55000 and the released non-updatable-view
Detail/INSTEAD OF trigger-or-rule Hint, even for zero matching rows. TRUNCATE
rejects with 42809 (`"pg_stat_activity" is not a table`); COPY FROM rejects with
42809 (`cannot copy to view "pg_stat_activity"`) and its INSTEAD OF INSERT Hint.

`pg_catalog.pg_stat_ssl` is the read-only, eight-column transport projection of
that same physical-session cut: `pid integer`, `ssl boolean`, `version text`,
`cipher text`, `bits integer`, `client_dn text`, `client_serial numeric`,
`issuer_dn text`. All eight descriptors are nullable, including empty/prepared
results; unconstrained NUMERIC has no declared precision/scale. Embedded physical
sessions performed no TLS, so authorized rows contain their actual PID, false,
and six genuine NULLs. Native endpoint columns stay NULL; no artificial port is
needed to represent authorized physical sessions.

Unlike activity's field redaction, unauthorized SSL peers are absent. Current
inherited privileges of the target's immutable login or `pg_read_all_stats`
(including superuser) authorize a row; mere noninheriting/SET-only/ADMIN-only
membership does not. Authorized SET ROLE and current grants/revokes are reapplied
on each held prepared execution, not cached with membership. Target SET ROLE
does not change its authenticated login owner. `track_activities=off` preserves
transport rows and their false/NULL values.

A borrowed `sql.Conn.Close` returns to the pool, not necessarily a physical
retirement. Drained physical close removes its row from the next fresh/cleared
shared activity cut; retained transaction cuts and already returned results keep
their captured identities. No portable row order exists without ORDER BY.
INSERT/UPDATE/DELETE reject with 55000 and the common non-updatable-view
Detail/operation-specific INSTEAD OF Hint even with WHERE FALSE. TRUNCATE rejects
with 42809 (`"pg_stat_ssl" is not a table`), and COPY FROM with 42809
(`cannot copy to view "pg_stat_ssl"`) and the INSTEAD OF INSERT trigger Hint.

The native built-in logical pg_stat_statements module is available at cluster
startup; `CREATE EXTENSION ... VERSION '1.12'` installs its genuine functions and
ordinary views in the selected database. Histories are bounded and shared across
that Driver cluster's databases, independent of per-database SQL installation.
Reset or successful Restore clears only the replaced database's runtime entries,
not peer history or already owned results; failure leaves history intact.
Dump serializes provider/view definitions and SQL state, never collected runtime
history or live executors. Altered/moved/detached script views use the ordinary
view/owner/membership codecs. Planning counts are actual accepted native builds,
not PostgreSQL generic-plan cache invocation counts. RSR-MI technical estimates
use actual nonempty source requests and the existing shared-cache outcome;
TEMP/private retained sources contribute resident-source hits. Accepted native
mutation images use storage's header/bitmap/type-slot allocation, rounded per
event to 8192-byte dirtied equivalents; ordinary logged user heaps contribute
one logical WAL record and image bytes (UPDATE old+new). Actual native worker
launch facts are retained. Writeback, spill, physical I/O times, FPI/WAL-buffer
and JIT producers are absent, not inferred from CPU time or rows. Exact
identity/info/privileges are not approximated. This logical module does not load
PostgreSQL C libraries, preload shared memory or persist shutdown/text files.

`CREATE EXTENSION pg_buffercache VERSION '1.6'` installs ordinary nine-column
`pg_buffercache` and three-column `pg_buffercache_numa` views, backed by the
zero-argument anonymous-record `pg_buffercache_pages()` and
`pg_buffercache_numa_pages()` functions, plus declared-OUT
`pg_buffercache_summary()` / `pg_buffercache_usage_counts()`.
The views and each inquiry have independent SELECT/EXECUTE ACLs granting
pg_monitor and revoking PUBLIC; ordinary explicit grants admit other roles
without a superuser body gate or heap/pages/view access. Summary is one scalar
record (also one FROM row); usage counts is SETOF record with six buckets, 0–5,
including empty buckets. Bucket buffers sum to used plus unused capacity.
Only an empty summary's average is NULL. Pinned counts buffers with any active
owners, not the number of owning sessions. Caller-defined function columns,
declared OUT types, current privileges and installed identities use the same
exact SQL/prepared/control lifecycles as other stored objects.

The native cluster owns a deterministic logical read cache: actual reached native
storage reads heat one representative main-fork block, usage saturates at five,
and pages' pinning_backends counts distinct active source-owning sessions.
Summary and usage buckets aggregate that same shared owner without heating it.
Identity and SQL effects are exact; physical occupancy, block, dirtiness, usage
and pin metrics alone are technical approximations, not PostgreSQL shared memory,
writeback, C ABI or backend resources. The logical read cache has no dirty entries.
Unused ordinary cache slots have only bufferid populated. NUMA inspection instead
enumerates every genuine capacity ID `i` as `(i, i-1, 0)`: a supported virtual
single-node topology with one virtual OS page per logical buffer, without host
NUMA inspection. The three declared fields remain nullable. Preparing, inspecting
or canceling NUMA observations does not heat buffers or acquire pins.
Dump retains installed SQL/data/ACLs, not live cache or cursor state; successful
target Reset/Restore starts its cache cold while preserving other databases and
already detached results. Cold NUMA observations still enumerate full capacity.

`CREATE EXTENSION pg_prewarm VERSION '1.2'` includes the invoker-rights,
non-STRICT volatile `pg_prewarm(regclass, mode text DEFAULT 'buffer',
fork text DEFAULT 'main', first_block bigint DEFAULT NULL,
last_block bigint DEFAULT NULL) RETURNS bigint`. Ordinary EXECUTE and full
relation SELECT apply (index access checks its parent); pg_monitor is not a
bypass. All three modes explicitly preload the same native logical cache using
actual fork/block coordinates, immediately releasing their session pins.
The inclusive independently validated endpoints count already resident blocks;
NULL endpoints select actual extent defaults, and a reversed valid range is empty.
Only main sizing consumes checked compact live-row payload, actual index
allocation or genuine catalog producer data; sequences have one main block.
Variable text remains native inline storage, not a separate physical TOAST
relation. Catalog ranges are processed without inventing a shared-cache locator.
Auxiliary presence/extents use captured successful-maintenance facts, and init
uses actual unlogged persistence, without scanning main storage. Every fork
retains currentness and authority checks, including empty/reversed success.
Dump/Restore preserves scalar fork provenance and installed
SQL/ACLs, never cache occupancy.

`autoprewarm_dump_now()` captures currently resident logical coordinates for
the cluster and returns their count. `autoprewarm_start_worker()` starts one
logical collector per cluster; it survives the initiating connection.
`Driver.ConfigurePgPrewarm` can start the collector automatically or disable
it before the first connector. Without configuration the interval is 300
seconds and startup is manual; an explicit zero disables periodic collection,
not manual dumps. Collection is in memory only: Dump/Restore does not
serialize it, and it does not write `autoprewarm.blocks` or replay a saved
cache after restart.

Installed pg_surgery 1.0 provides genuine freeze and kill routines with independent
EXECUTE grants and current schema/owner checks. Kill acts on exact heap versions
without DELETE triggers, FK actions or index maintenance. Completed groups survive
rollback; later scans recapture irreversible headers even under retained MVCC
snapshots, while already detached results retain their original values.
Native Dump/Restore preserves survivors, installed origins, owners, ACLs and
stored consumers, reminting tuple identities and rebuilding indexes. Its existing
authenticated complete FK snapshots also preserve kill-created orphans with
enforced metadata; later new invalid writes still fail. Editing emitted SQL
invalidates that seal, requires ordinary historical FK validation and atomically
rejects invalid replay. No killed TID authority, private/prepared writes, GIDs,
locks, waiters or executable handles are serialized.

`pg_catalog.pg_statio_all_tables`, `pg_catalog.pg_statio_sys_tables` and
`pg_catalog.pg_statio_user_tables` are PUBLIC-readable, read-only PostgreSQL
18.6 eleven-column views: `relid oid`, `schemaname name`, `relname name`, then
`heap_blks_read`, `heap_blks_hit`, `idx_blks_read`, `idx_blks_hit`,
`toast_blks_read`, `toast_blks_hit`, `tidx_blks_read`, `tidx_blks_hit` (all bigint).
All attributes have nullable metadata; actual identities and heap counters are
non-NULL. Rows are actual represented r/t/m relations, including materialized,
unlogged, ordinary partition leaves and other-session TEMP objects. Partitioned
parents, indexes, foreign tables, views, sequences and standalone composites are
excluded. No underlying-table ACL, RLS, schema-USAGE or owner filter/redaction
applies; the view's own SELECT ACL remains effective on every execution.
I/U/D reject with 55000 and full non-updatable-view DETAIL/HINT; TRUNCATE and
streamed COPY FROM reject with 42809. No portable row order without ORDER BY.

These block counts are **simulated logical requests**, not physical bytes/pages:
with published relation fetched/hit facts F/H, heap is `(F-H,H)`. Each actual
reached nonempty source Open currently adds `(F,H)=(1,1)`, so N such requests
give `(heap_read,heap_hit)=(0,N)`, independent of tuple width or row count.
Prepare, metadata/statistics inspection and empty unreached storage add nothing.
Index counters sum the existing per-index representative-page read/hit facts
over each actual SQLIndex parent relationship once, using the same transaction
Reader as `pg_statio_all_indexes`. No index gives SQL NULL/NULL (empty SUM);
existing unused indexes contribute numeric zero. There is no native TOAST
facility: absent direct toast counters and empty tidx sums are SQL NULL. The
released left join passes a NULL TOAST identity to strict statistics functions;
zero denotes missing statistics for a valid relation, not a missing relation.
Large strings do not manufacture TOAST objects or derive counters from parent storage.

The shared writer publication, track_counts gate, none/cache/snapshot Reader,
clear-snapshot and qualified retirement remain unchanged; reads never force a
flush or disclose pending private batches. Timing switches do not gate counts.
Rename/schema movement preserves history, drop/recreate does not, and native
Dump/Reset/Restore does not serialize monitoring history. SYS selects actual
ALL identities in exact `pg_catalog`, exact `information_schema`, or namespaces
with case-sensitive prefix `pg_toast`; all eleven cells share the same Reader
and NULL semantics. USER selects the exact case-sensitive complement:
`schemaname NOT IN ('pg_catalog','information_schema') AND schemaname !~ '^pg_toast'`.
It includes quoted `PG_TOAST`/`Pg_Catalog`, `information_schema_extra`,
`xpg_toast` and TEMP namespaces, but excludes every lowercase `pg_toast` prefix.
Named ALL/USER rows agree in all eleven cells under one snapshot, and SYS
excludes the same user identities. Both wrappers' I/U/D errors name underlying
`pg_statio_all_tables`; TRUNCATE/COPY name the selected SYS or USER view.
Public proof uses `make check RUN='^TestReferencePGStatio(All|Sys|User)Tables'`
(also `REFERENCE=1` for the pinned PostgreSQL 18.6 fixture). The executable quiet
USER smoke is `make check RUN='^TestReferencePGStatioUserTablesFeatureSmoke$'`
in both modes.

`pg_catalog.pg_statio_all_indexes` exposes exactly seven PostgreSQL 18.6 columns:
`relid oid`, `indexrelid oid`, `schemaname name`, `relname name`,
`indexrelname name`, `idx_blks_read bigint`, and `idx_blks_hit bigint`.
It joins actual represented index descriptors to ordinary, TOAST or materialized
parents; partitioned roots are excluded and ordinary partition leaves included.
Leaf membership uses explicit represented leaf indexes; this view does not add
partitioned-index DDL support.
It does not manufacture bootstrap indexes or TOAST storage. Missing cumulative
facts are `0,0`, not NULL; these seven columns have no activity-field redaction.
Underlying table SELECT/schema USAGE does not filter rows. The view's own SELECT
ACL still applies (PUBLIC by default), including prepared execution; I/U/D and
TRUNCATE reject normally. No order is promised without ORDER BY.

The two counters are explicitly **logical simulations**, not physical page I/O:
each actual eligible index read-lease Open touches one representative main-fork
page. Resident-before-access adds `(read,hit)=(0,1)`; nonresident adds `(1,0)`,
even when zero capacity or all-pinned occupancy prevents admission. Residency
and outcome are decided atomically in the existing deterministic cache. Every
actual Open counts, without duplicating an already-open pin; rewind of the same
stage, preparation, planning, catalog/statistics reads and unused indexes add
nothing. Usage saturation at five does not cap cumulative hits. Counts follow
effective `track_counts` at the event, independently of timing settings.
Disabling counts does not disable actual cache touches: an eligible cold access
with counts off warms the page without a delta; the next counts-on access is a
hit. A B-tree lookup touches its index once for each search, also in an
explicit transaction. Native hash/bloom candidate capture currently requires an
implicit statement with no private catalog; in explicit transactions these methods
use their existing heap fallback, even with `enable_seqscan=off`. A fallback does
not touch an unused index.
TEMP/private-created/private-rewritten, virtual and storageless sources remain
excluded from shared-cache collection, not from represented catalog membership:
new excluded indexes report zero, and excluded rewrites retain historical facts.
After successful publication a newly eligible incarnation starts cold.

Counters use the existing session writer's idle/throttle/drain publication and
transaction Reader's none/cache/snapshot/clear semantics; reads never force a
flush. Rename/move/ACL changes retain identity/history; committed drop retires
the exact key, while rolled-back drops preserve it. Native controls do not dump
runtime history. `pg_statio_sys_indexes` and `pg_statio_user_indexes` share these
seven columns, real index identities and the same transaction Reader/provider with
ALL. Their parent-schema filter partitions ALL on `pg_catalog`, `information_schema`
and the case-sensitive prefix `pg_toast` before Reader demand: SYS includes those
system schemas and USER excludes them, so ordinary TEMP namespaces and `PG_TOAST`
remain user. Each view's own PUBLIC SELECT ACL is checked live; parent ACLs do not
redact rows. Nullable attributes still yield non-NULL zero counters for absent
activity, without changing NULLs in other statistics views. SYS and USER I/U/D
diagnostics name the underlying non-updatable ALL view; COPY/TRUNCATE name the
targeted view.

Installed pgstattuple 1.5 provides the two pgstatindex text/regclass overloads
and regclass-only pgstathashindex and pgstatginindex members.
Their real function ACLs, fixed RECORD shapes and selected identities survive
native controls; EXECUTE is checked even for NULL, independently of parent
SELECT/ownership. Actual logical index membership remains exact. B-tree
page/byte/tree/density and hash layout metrics use deterministic compact models.
GIN returns exactly `version,pending_pages,pending_tuples` as the deterministic
physical approximation `(2,0,0)`; it has no logical live/dead output fields.
This model is independent of genuine native main/pending inversion and cleanup:
pending token-posting incidences and cleanup estimates are not PostgreSQL pending
heap-tuple/page counts. PostgreSQL fastupdate counters can therefore differ.
See [the index owner contract](../internal/engine/index/README.md);
none of these physical metrics inspect PostgreSQL pages.
Installed amcheck members share one portable nine-member installation:
`verify_heapam` retains its record-set result; the seven B-tree overloads and
`gin_index_check(regclass)` return scalar VOID. Native controls
preserve current installed routine ACLs, including PUBLIC entries, grant options
and grantor provenance, atomically with member identities. Held calls still
recheck current EXECUTE authority; a captured persistent regclass literal is not
retargeted across Reset/Restore.

`pg_catalog.pg_init_privs` exposes historical initial ACLs for represented
bootstrap objects and supported extension privilege events. Ordinary grants,
revokes and owner changes do not refresh these snapshots. Extension ADD captures
explicit object and column ACLs; DROP membership removes them. Inventory rows
are public, subject to normal SELECT/column privileges on the catalog itself;
reading history never grants access to the represented object.
Historical ACL references participate in role dependencies. REASSIGN OWNED
rewrites those references explicitly. DROP OWNED revokes the selected grantee's
historical grants made by the object's current owner, with RESTRICT semantics:
old-owner grants can remain after an owner change, and dependent onward grants
can reject cleanup. DROP ROLE remains blocked while historical references remain.
Native Dump/Restore preserves initial and current ACLs independently, including
historical role references and deleted bootstrap records, remapping both object
and role identities into the destination. Reset restores the fresh bootstrap
inventory. Existing exported rows retain their captured values.

`pg_catalog.pg_shseclabel` (3592, rowtype4066) exposes exactly four nonnullable
columns `(objoid oid, classoid oid, provider text, label text)`. It is a shared,
PUBLIC-readable ordinary catalog, subject to current SELECT ACLs on every
prepared execution. `classoid` is the target catalog (role1260/database1262/
tablespace1213/subscription6100); `(objoid,classoid,provider)` is the logical
unique key (released primary index3593). The native catalog reports index
presence without inventing physical index descriptors. Database-local
`pg_seclabel` (3596) additionally has signed `objsubid`; it remains a separate
five-column catalog. Both project actual immutable catalog associations,
including held execution; supported shared database labels originate only in
`pg_shseclabel`, never in the local raw source.
Without registration the catalogs are genuinely empty and SECURITY LABEL
accepts omitted/identifier/string providers but returns 22023 (no providers
loaded, or named provider not loaded) before target/owner lookup, including
NULL removal. PostgreSQL's native C provider ABI/loading and host SELinux/MAC
enforcement remain unavailable; the explicit simulation described below does
not claim those mechanisms or fabricate unsupported shared object labels.

`pg_catalog.pg_seclabels` is the registered, read-only presentation **view** with
eight columns: `(objoid oid, classoid oid, objsubid int4, objtype text,
objnamespace oid, objname text, provider text, label text)`. All eight view
attributes are nullable; native result descriptors know this, while lib/pq
cannot report nullable metadata. `objtype` uses default collation and the final
three text columns use C collation. Native initialized identities
12099/12101/12100 (view/rowtype/array) and genuine `_RETURN` rule12361 are not
portable PostgreSQL OIDs. The single installed source validates exact catalog
pointer/domain/epoch authority, eight columns and attribute facts, owned full
type Usage, names, nullability, dimensions, collations and paired roles/database
owner before projecting actual immutable labels. Without registration the real
inventory is empty without per-call row allocation; configured simulation
supplies persistent label rows, signed column associations and supported object
type/namespace/visibility-qualified names. Rename preserves label identity,
NULL removes the association and drop retires it; held rows retain their cut.
Its full thirteen-branch local/shared UNION ALL definition follows PostgreSQL,
including dependency-sensitive names and default/pretty display.
PUBLIC SELECT and owner defaults are explicit; current relation/column SELECT
ACLs govern every execution, including empty and held queries. Revocation
returns 42501, never empty success. Backing catalogs are owner-authorized:
neither represented-object privileges nor loaded-provider names filter rows.
Privileged writes return 55000 with the UNION-specific Detail and the
operation-specific INSTEAD OF trigger/rule Hint, even for zero-match writes.

With simulation registered, ROLE uses the current SQL actor: SUPERUSER admits;
a SUPERUSER target otherwise fails first; other targets require the actor's own
CREATEROLE attribute and actual ADMIN traversal. Self identity or ordinary
membership is not ADMIN. Roles remain an unsupported label class with no
synthetic catalog address, target lock or label storage. DOMAIN requires the
selected type itself to be a domain before ordinary ownership; written decoded
qualification, builtin spelling and array suffixes are preserved in wrong-kind
diagnostics. A domain over an array qualifies; an array of domains does not.
Genuine types/domains retain their real type locks and postwait currentness
fences. COLUMN uses the selected whole relation's ordinary lock and fresh
ownership before generic relation-kind integrity, then provider admission.
Sequence/index columns fail with 42809 and released relation-kind details;
sequence generators are not consulted or changed. View/materialized/composite/
foreign columns pass generic integrity but retain unsupported provider classes.
These generic checks precede context validation even for NULL/empty/invalid
labels and add no successful label class or host-security claim.

`Driver.RegisterSepgsqlSimulation` registers one immutable, default-deny
**simulated** SELinux policy before the first connector. The provider name is
`selinux`, not `sepgsql`; this does not load a native module or provide operating
system security. `SepgsqlSimulationConfig.InstallSQL` independently controls
initial installation of the five actual `pg_catalog.sepgsql_*` C declarations.
There is no `CREATE EXTENSION sepgsql`. Only the known `$libdir/sepgsql` symbols
are admitted by ordinary CREATE FUNCTION; arbitrary C libraries remain unsupported.
`Connector.WithSepgsqlContext` selects a physical-session subject independently
of SQL users and roles. An omitted context uses the registered initial context;
an explicit empty or unknown context fails connection initialization.
This registration is an embedding API. The shipped `cmd/stuntgres` server
constructs its own engines without it; a SQL GUC or `LOAD` cannot activate a
policy there or manufacture a physical subject for an unregistered engine.
Active in-engine parameter, row, FunctionCall and COPY codecs borrow their actual
statement evaluator. Encoded output, including finalized simple-query RETURNING,
modifying-CTE and utility stored rows, revalidates captured authority after encoding
and before its external sink; this is an admission frontier, not a lock held across
external I/O.

Policy classes, context membership, allow/deny rules, create/trusted transitions,
virtual restorecon profiles and optional one-to-one translations are validated
and copied during registration. Empty grants deny, explicit denies win, and SQL
ACLs remain independently necessary. Permissive mode records denied permissions
without making them policy grants. `sepgsql.debug_audit` changes audit selection,
not permission decisions. Host Audit records are detached from decision storage.
An operation's completion winner delivers its queued batch once, after releasing
its lease and engine/session locks. Repeated or concurrent completion neither
redelivers the batch nor waits for an in-flight host callback. Client LOG
filtering remains independent.
Virtual restorecon profiles never read host files. No kernel SELinux, libselinux,
policy daemon, or arbitrary loader compatibility is claimed.
Profiles use first-match class/pattern rules with fnmatch-style `*`, `?`, bracket
classes and backslash escapes; `*` spans name separators. Within brackets an
escaped hyphen is literal: `[a\-z]` matches `a`, `-`, or `z`, not `b`, whereas
`[a-z]` remains a range. Negated classes retain the corresponding complement.

The four context declarations use the ordinary resolver, coercions and routine
admission: `sepgsql_getcon() RETURNS text`, `sepgsql_setcon(text) RETURNS boolean`,
and STRICT `sepgsql_mcstrans_in(text)` / `sepgsql_mcstrans_out(text) RETURNS text`.
All are scalar, VOLATILE and PARALLEL UNSAFE. `getcon` returns the physical
session's effective configured subject, including a trusted-body override; it is
not an authenticated host label. `setcon` is nonstrict: NULL requests the
connection's original subject, not its most recent subject. Every request,
including NULL and the current subject, requires both `process:setcurrent` on
the effective subject and `process:dyntransition` to the requested subject.
SQL superuser does not bypass those decisions. Non-NULL inputs require exact
registered context membership, including in permissive mode. Invalid inputs
reject with 42602, policy denials with 42501, and failed or canceled transitions
preserve the subject. Successful transitions return BOOL true; transaction abort
and savepoint rollback restore the corresponding earlier subject, while commit
retains the pending subject. Trusted bodies mask pending changes until return.
SQL role changes and catalog Reset/Restore do not replace physical subjects.

Translation uses the copied exact raw/display pairs in `Translations`: `in`
maps display to raw and `out` maps raw to display. Both return typed TEXT NULL
for NULL, and return unmatched strings unchanged, including empty and whitespace
strings; translation does not validate subject-context membership. These pairs
are configured simulation data, not host-policy names or daemon observations.
Ordinary EXECUTE ACL and MAC admission still apply to runtime-NULL calls before
STRICT body suppression. Renamed genuine declarations retain their original
provider identity; Dump/Restore preserves declarations and stored expressions,
not host registration or physical-session subjects.

Public `sepgsql_restorecon(text)` is nonstrict: NULL selects the default profile;
every non-NULL string (including empty) names an exact registered profile, never
a host filename. It first checks the current SQL superuser, then the profile.
One atomic publication follows five phases: all shared databases (each using
its own quoted name), current-database namespaces, supported relations, table
attributes, then routines. Attributes include the six system columns and genuine
dropped-column tombstones at their original positive attribute numbers; dropped
names remain unavailable to ordinary SQL column resolution. Routine matching
keys omit argument signatures without collapsing their distinct identities.
Matched objects require old-label `setattr|relabelfrom` and new-label `relabelto`;
SQL superuser does not bypass policy. Unmatched objects warn and retain their
exact association, including absence. Warnings survive catalog rollback, while
labels obey transactions/savepoints and failed invocations publish no partial
changes. Peer databases' local objects are not traversed; private startup labeling
retains its selected-database scope.

Enforcing simulation rejects `LOAD`. Permissive simulation still requires
ordinary SQL library authorization: the registered `$libdir/sepgsql` selection
does not install declarations or activate pg_overexplain. Genuine supported
pg_overexplain aliases retain their own physical-session activation and isolation.
Neither route enables an arbitrary native loader.

Labels are transaction/savepoint-aware catalog state, not COMMENT data or a
mutable side map. NULL removes an association; missing labels use the configured
UnlabeledContext. Dump carries the selected database's real label SQL and a policy
ID/version requirement; it does not export peer databases' shared labels or local
objects. Genuine dropped-column labels use narrow typed requirement records
(schema, relation, positive attribute number, label), not impossible dropped-name
SQL. Restore resolves those records only after genuine attribute-history replay,
rejecting malformed, duplicate, live, missing or incompatible targets/contexts.
Ordinary SQL comments cannot import labels. Destination transfer consent checks
both sides of every participating tombstone, including an absent association's
effective UnlabeledContext. Restore requires a compatible registration and
preserves explicit imported labels for the selected database. Reset reconstructs
configured bootstrap labels without reviving dropped SQL declarations. Both
controls retain destination peer database labels (including absence) and
peer-local data, and retain the admitted target physical session's simulated
subject without holding a borrowed connection across I/O.

With simulation installed, isolated Restore initialization records ordinary SQL
admission against its real private stage and one bound replay session, not a live
client MAC decision. Inactive private maintenance has no simulation construction
origin and supports distinct genuine sessions. Remapped repair keeps its original
authenticated stage epoch/runtime/session; only its detached evaluation clone
uses that lifetime, not the separately prepared destination image.
The command's source, routine identity, SQL EXECUTE and cancellation checks remain;
metadata defaults are not invoked merely to install them. Import completion
cannot authorize public SQL, destination replacement or closed-worker execution.
Destination control consent still checks actual old `setattr|relabelfrom` and new
`relabelto` targets, not replayed client CREATE MAC. Missing associations use
UnlabeledContext; current catalog/role/policy fences remain separate. This is
query-compatible simulation, not kernel or host-policy security.

Generically supported event-trigger, publication, subscription, large-object,
type/domain and tablespace label targets retain real existence, locking and
current SQL ownership checks before the provider rejects their unsupported label
class. Subscription lookup is current-database-specific; the existing large-object
compatibility setting changes ownership admission only, never existence checks
or label support. Existing shared tablespace descriptors are queryable targets;
this does not enable physical tablespace creation.

For example, register an administrative setup subject and a separate read-only
test subject, with explicit grants rather than implicit SQL-superuser bypass:

```go
d := stuntgres.NewDriver()
err := d.RegisterSepgsqlSimulation(stuntgres.SepgsqlSimulationConfig{
    InstallSQL: true,
    Policy: stuntgres.SepgsqlPolicy{
        ID: "application-tests", Version: "1",
        Contexts: []string{"admin", "reader", "public", "unlabeled"},
        InitialContext: "admin", UnlabeledContext: "unlabeled",
        Rules: []stuntgres.SepgsqlRule{
            {Source: "admin", Target: "*", Class: "*", Allow: []string{"*"}},
            {Source: "reader", Target: "public", Class: "db_database", Allow: []string{"access"}},
            {Source: "reader", Target: "public", Class: "db_schema", Allow: []string{"search"}},
            {Source: "reader", Target: "public", Class: "db_table", Allow: []string{"select"}},
            {Source: "reader", Target: "public", Class: "db_column", Allow: []string{"select"}},
            {Source: "reader", Target: "public", Class: "db_procedure", Allow: []string{"execute"}},
        },
        DefaultSpec: "db_database * public\ndb_schema * public\n" +
            "db_table * public\ndb_column * public\ndb_procedure * public\n",
    },
})
if err != nil {
    return err
}
connector, err := d.OpenConnector("application-tests")
if err != nil {
    return err
}
setup := sql.OpenDB(connector)
reader := sql.OpenDB(connector.(*stuntgres.Connector).WithSepgsqlContext("reader"))
defer setup.Close()
defer reader.Close()
```

Context strings are exact declared test identities, not parsed SELinux policy
syntax. `*` selects a rule source/target/class or permission; it is not a context.
Creation inherits its parent's label unless a matching create transition changes
it. Initial virtual profiles and later `sepgsql_restorecon` use the registered
first-match class/pattern specification, not create-transition rules. A trusted
transition selects the actual body's subject; it does not grant execute.

Explicit `CREATE SEQUENCE` checks ordinary namespace CREATE and valid options
before its real postcreate hook: namespace `add_name`, then `db_sequence:create`
under the current physical subject and name-selected transition. Successful
creation records exactly one whole-sequence label, never labels for its three
generator columns. Initial or concurrent `IF NOT EXISTS` skips do not create a
label or sequence-create event; the ordinary existing-relation NOTICE remains.
Postcreate denial precedes later `OWNED BY` resolution; either failure publishes
no descriptor, label, generator or ownership link. SERIAL and CREATE/ADD identity
use the same sequence semantics through their existing catalog-stage owner.
Transactions, savepoints and TEMP cleanup keep these associations with their real
objects. Dump/Reset/Restore retains persistent explicit/relabeled labels, absent
NULL associations, options, owners, ACLs, generator values and owned dependencies;
trusted isolated replay does not recompute missing sequence labels. Destination
transfer consent and policy identity still apply independently of public SQL
CREATE permission, and TEMP remains session-owned.

Routine execute checks belong to the retained expression's initialization,
before argument evaluation. Trusted body entry occurs after arguments and
STRICT handling and restores the lexical caller on success and failure.
Direct dictionary, codec and support callbacks are not fictional SQL calls:
their actual eligible bodies may transition without an extra SQL execute grant.
Dictionary initialization is real cold physical-session work; a warm dictionary
survives subject/relabel-only changes, while definition replacement becomes cold.
Value-per-call sources enter around actual consumed work and restore before a
row is yielded, not around an unused source or after eager materialization.
This includes `pg_buffercache_pages`, `pg_buffercache_numa_pages`, visibility-map
row sources and the visibility check functions: the first consumed call captures
their logical snapshot or scalar capacity and produces its first row, while later
calls produce a row or finish.
Visibility truncation and heap-surgery routines instead enter once around
their actual scalar operation, retaining their existing effects and diagnostics.
Earth, pageinspect and freespace SQL adapters run their genuine selected nested
helper kernels under borrowed invocation authority. Demand-selected EarthBox
NULL-center expansion suppresses outer/cube body entry but still executes the
demanded `gc_to_sec` helper. Freespace retains relation/series/value slots, not
borrowed session authority, between yields.
Freespace's retained NULL demand follows its admitted custom/generic command
policy. Active runtime SQL aggregate supports use their genuine serial owner
when child initialization cannot be sealed; native/arithmetic graphs retain
parallel execution.

Neither native support-kernel callback counts nor PostgreSQL custom-plan,
constant-folding or AVC/audit multiplicities are compatibility promises.
Provider-independent reference phases use stock PostgreSQL; simulated active
policy outcomes are independently specified native behavior, not evidence of
real SELinux enforcement. Physical subjects, trusted frames, initialization
receipts, dictionary memos, audit history and registered policy bytes never
become portable snapshot state. Public replacement controls keep the original
detached subject across I/O and still reject stale catalog/role authority.
Restore admits explicit `FOR selinux` label statements only after compatible
simulation metadata; without that provenance, the ordinary statement allow-list
still rejects label replay before executing or publishing a script prefix.

DROP and DROP OWNED prepare the actual selected roots, dependency/constraint
cohort and owned-sequence phases while their source labels and namespaces are
still live. Ordinary dependency and privilege failures precede MAC decisions.
Effects retain the existing raw-root removal → typed role/ACL cleanup →
captured dependency and owned-phase order. A late denial publishes neither an
earlier root removal nor cleanup/default-ACL/initial-privilege changes; consumed
command-local decisions are not reinterpreted using an already removed parent
or the unlabeled context.

Registered foreign handler factories use their genuine SQL procedure identity
when producing a consumed native method table and restore the caller before
the returned planning/scan/modify/import/analyze methods execute. Those Go
methods are not additional pg_proc functions and do not receive invented SQL
execute checks. Detached sources retain immutable selected associations, not a
physical session, request evaluator or trusted subject. TABLESAMPLE
`system_rows` and `system_time` obtain their actual sampler before evaluating
the row-count or duration argument, restore the caller before that argument,
and reuse the returned method table on reset. Metadata resolution and
per-row sampling do not fabricate additional handler invocations.

`pg_catalog.pg_shdepend` is the cluster-wide seven-column inventory
`(dbid, classid, objid, objsubid, refclassid, refobjid, deptype)`.
OID columns use the ordinary unsigned OID carrier, `objsubid` is INT4 and
`deptype` is internal CHAR. Owner (`o`), current object/column/default ACL (`a`),
historical initial ACL (`i`), and policy-target (`r`) rows use real object
addresses. Membership rows depend on their grantor, not their member or role
endpoints. Database and other shared dependent classes use dbid zero and appear
once; local identities include their registered database OID.

An admitted SELECT sees supported dependencies in every registered database,
without filtering by privileges on dependent objects. Current transaction-private
authority is visible locally; peers contribute only committed persistent roots.
All occurrences in a statement share the same catalog/role/registered-database
inquiry frontier; later peer publication is visible only to a fresh execution.
Authentic bootstrap/predefined referenced roles are pinned and omitted; PUBLIC
is not a role dependency. Current ACLs exclude the current owner, whereas initial
ACLs retain historical owners. Source-backed ACL grants on system relations
remain visible when they reference nonpinned roles. Repeated explicit non-PUBLIC
policy targets keep their multiplicity. A target list containing PUBLIC is
normalized by policy commands to PUBLIC alone and has no role dependency.
ACL mentions deduplicate per full address and role.

Role/database/DDL commands own mutations; no dependency rows are serialized.
Reset/Restore rebuild the selected database's derived inventory while preserving
peer/shared authority. Returned Rows and metadata retain their original capture.
Native default-ACL records retain the existing control boundary: Dump rejects
them before writing and Restore does not admit ALTER DEFAULT PRIVILEGES.
Failures preserve their dependency rows; Reset and pristine replacement clear
selected-database defaults while preserving defaults in peer databases.
Tablespace flavor `t` requires actual non-storage placement on a nonpinned
tablespace; builtin/default logical placement supplies no such authority.
No physical cluster files, custom nonpinned tablespaces, unregistered/external
databases, backend-internal objects or unrepresented extension declarations are
invented by this inventory.

Logged and unlogged tables retain their SQL identity in `pg_class` and native
Dump/Restore. Table persistence changes publish transactionally with all surviving
owned sequences; failed action lists, cancellation and rollback publish none.
Both kinds retain committed values for the Driver's process-local lifetime,
including pool close/reopen. These logical controls do not provide WAL, crash
truncation, disk durability, standby replication or recovery across process exit.

The installed `xml2` scalars retain exact INTERNAL/C declarations, typed
TEXT/FLOAT4/BOOL results and ordinary current schema/EXECUTE checks in direct,
prepared and stored consumers. Their immutable folded values retain original
callable dependencies, not cached permissions; `xml_valid` reads the executing
connection's XML mode and delivers genuine input warnings.

Current extension membership does not select a provider implementation. Native
controls recreate genuine released declarations and dependencies, then restore
final membership, symbolic identities, owners and ACLs, including detached
survivors and stock `plpgsql` deltas. Ownership directives use the strict v3
logical format; obsolete or malformed directives cannot publish a replacement.
Lawful membership changes do not alter released `tablefunc`, `pageinspect` or
`hstore` declarations, including record/SRF output and nullable library metadata.
Stored consumers retain genuine selected identities and recheck current access;
removing an extension link never removes the object's ordinary dependencies.
Native replay preserves current routine parallel/cost/rows settings separately
from immutable released implementation identity.
The installed `moddatetime` trigger keeps those bindings through routine rename,
extension relocation and native controls. Its transaction-derived timestamp
values retain full microseconds even in precision-limited columns; replay
restores the saved values without firing a new clock or requiring a surviving
helper. Ordinary SQL assignment still applies the column's declared precision.
Ordinary helper calls remain evaluation-time protocol errors under the genuine
current name. Held SQL is reparsed after catalog changes: a vacated old spelling
is undefined, and an ordinary decoy at that spelling does not retarget the
stored trigger binding.
Ordinary text-search parsers may be extension members without acquiring an owner,
ACL or installed-provider provenance. Their genuine callback declarations and
dependent nonmember configurations survive membership changes and relocation;
native replay creates the parser before its configurations and final membership.
Membership ADD/DROP requires superuser authority after extension ownership;
actual extension relocation also retains the lower ownerless parser gate.
The pinned default parser may acquire or detach membership, but actual DROP
remains prohibited by its database-system pin, including while it is a member.
Snowball's intrinsic helpers, template, and all twenty-six released Snowball
dictionary/configuration seeds, including Finnish, retain their bootstrap identities
independently of current extension membership.
Their current memberships may differ or be absent without changing callback
capability. Native replay reuses those seeds through ordinary ALTER operations,
preserving current names, placement, owners, ACLs, dictionary options and mappings;
ordinary Snowball dictionaries still replay as genuine CREATE declarations.
Database-system pins remain independent of membership and prohibit fixed simple/parser
seed DROP. Allocated Snowball identities instead retain ordinary dependencies.
Installed xsyn helpers/template/dictionary retain genuine released identity
through rename, relocation, detachment and native replay. Ordered settings,
absence of rules, dictionary comments and stored REGDICTIONARY references
survive replacement; initialization recompiles the destination's bundled `.rules`
bytes. These resources replace PostgreSQL's share-file acquisition only: no OS
path, shared-library handle or new host registration API is involved.

The engine core owns the [database and template contract](../internal/engine/core/README.md#cluster-and-logical-database-ownership).

## Physical sessions and pooling

Settings, `SET ROLE`/session authorization, SQL `BEGIN` blocks, SQL `PREPARE`
names, cursors, `LISTEN` subscriptions, TEMP objects, advisory locks, sequence
`currval` memory and the `random()`/`setseed` stream belong to one physical
connection. A `*sql.DB` may use any connection, so pin a `*sql.Conn` (or `*sql.Tx`)
for session-scoped work.

`pg_backend_pid()` identifies that physical owner throughout identity switches
and logical Reset/Restore. IDs are positive, monotonically allocated within one
Driver cluster, never operating-system process IDs; other Drivers have independent
ID domains. SQL session signaling resolves owners across that cluster's databases.
Cancellation interrupts the current SQL command with `57014` without canceling
the application context or poisoning a later command. Roll back an aborted
explicit transaction before reusing its connection.

Administrative termination retires the physical owner and releases its transaction
and session resources. A zero/omitted timeout acknowledges delivery; a positive
timeout waits for completed cleanup and unregister. The first pinned API use
reports the physical `57P01` fatal without replay; later use is a bad connection
and the pool can replace it. Pending wire COPY receives the terminal diagnostic
without requiring more frontend input. The effective caller's current privileges
are checked against the target's authenticated login, not its assumed SQL identity.

Persisted role/database defaults are shared cluster authority, captured once for
the login role and selected database when a physical connection opens. Existing
sessions, pool reuse and identity switches retain their captured reset baseline;
new connections see committed changes. Role rename preserves the principal and
its defaults. Configured notice handlers also receive startup diagnostics before
Connect returns, without running under engine lifecycle locks.
`ALTER DATABASE ... SET`, `SET FROM CURRENT`, `RESET` and `RESET ALL` change
the selected database's committed defaults, not the issuing physical session.
They share storage with `ALTER ROLE ALL IN DATABASE`; role-specific defaults
take precedence at startup. The exact opaque DSN and `WithDatabase` selector
still choose the engine/database independently of settings. Native Reset and
Restore preserve destination defaults; Dump does not export them.

Returning a connection to the pool keeps all of that state: `ResetSession` is a
health check only, never an implicit `DISCARD` or rollback. Run `DISCARD ALL` on
the pinned connection before `Conn.Close` to clean it. Canceled statements and
ordinary SQL errors leave the connection reusable.

`gin_clean_pending_list(regclass)` returns one nullable INT8 scalar (`int64`, or
nil for NULL) through direct and prepared calls. GIN fastupdate writes stage real
deferred typed postings; disabling fastupdate leaves prior work available for
cleanup. Native counts approximate removed pages as ceil(U/128), where U is actual
deduplicated pending token-posting work across columns, including category tokens;
they are not physical 8KiB pages or indexed-row counts. Index ownership and
ordinary routine EXECUTE admission are separate. Successful representation
transfer survives SQL rollback/savepoint/downstream runtime failure and is allowed
in read-only SELECT, while private row visibility and eventual commit/abort remain
ordinary. Native Dump/Restore persists both portions with destination-owned keys;
ordinary PostgreSQL SQL replay does not promise equal physical page counts.


### Cooperative execution pauses

`NewExecutionPause(point)` creates a one-shot host backpressure request.
`WithExecutionPause(ctx, pause)` scopes it to that request and its descendants;
`pause.Wait(ctx)` observes entry into matching detached execution, and
`pause.Resume()` idempotently releases all matching workers, including future
arrivals. Always defer Resume before starting work. Resume before entry makes
Wait return an ordinary error, never a false admission. Canceling Wait's context
does not resume work; cancellation of the effective SQL operation does release
its worker with that operation's original error and cause.

Attachment is not permission to block metadata capture: description, binding
and stored-definition constant evaluation remain unsuspended. Runtime admission
enables pauses only after releasing metadata locks; nested binding removes that
permission while retaining the request for subsequent detached execution.
Statement deadlines, session termination, operation release and COPY input
cancellation ownership are unchanged. No callback runs at a pause, and an
unconfigured request allocates no pause state or polling goroutine.

Supported stable work points are:

- JSON: `json.each.open`, `json.each.next`, `json.record.open`,
  `json.strip_nulls`, `json.array_length`.
- JSONB: `jsonb.containment`, `jsonb.elements.next`, `jsonb.exists`,
  `jsonb.path_delete`, `jsonb.pretty`, `jsonb.populate_record`
  (both record and recordset conversion).
- Transformations: `array.transform`, `datetime.add_interval`,
  `encoding.convert`, `text.like.match`, `text.like.escape`,
  `text_search.vector`, `text_search.headline.select`,
  `text_search.headline.render`.
- Query/crypto work: `query.aggregate`, `query.aggregate.sort`,
  `query.recursive`, `crypto.bcrypt`, `crypto.sha`.
- Ordinary VACUUM: `vacuum.inspect`, after a completed 128-version inspection
  prefix or final nonempty short prefix, after progress publication returns.
  It holds genuine detached storage inspection with metadata/capture locks
  released. Empty tables, skipped/denied work and nonexecuting preparation or
  progress observations do not admit this point.
- GIN representation work: `gin.maintenance.prepared` after all cohort/root COW
  replacements are prepared, `gin.publication.prepared` after index publication
  preparation, `gin.statement.validated` before a checked private stage transfers,
  and `gin.restore.prepared` before isolated native split installation. These
  points hold no engine/owner metadata mutex. They coordinate native work only,
  not PostgreSQL physical phases.

`text_search.headline.select` suspends after the first chosen fragment has been
marked in invocation-owned scratch. It requires actual fragment selection
(`MaxFragments > 0`); no-match fallback and non-fragment HighlightAll work do not
admit it.
`text_search.headline.render` suspends after the first nonempty output emission,
including a one-word document, before the result-publication fence. An invocation
that emits no bytes does not admit it. Each point is reached at most once
per headline invocation, outside runtime locks. These are native host controls;
PostgreSQL activity observations do not establish either internal stage.

`query.aggregate.sort` retains a successful real aggregate ordered-input tuple
comparison before its ordering result returns. Unlike the earlier
`query.aggregate` initialization point, it does not admit input generation or a
child query's sort. Empty/singleton inputs, terminal aggregate decisions and
failed comparisons need not reach it. This is a native host control, not a
PostgreSQL server pause or a promise about PostgreSQL's current sort phase.

A point names cooperative work, not a SQL admission guarantee: NULL, unused,
folded or otherwise undemanded work need not reach it. Unknown points never
admit. A nested WithExecutionPause replaces the inherited request; nil removes
it. Pauses neither own a connection nor permit concurrent use of its busy
physical owner; use an independent connection for other work.

Use separate request-scoped pauses to retain independent VACUUM workers.
Progress and stack snapshots observe admission but do not reserve worker
lifetime. Canceling one operation does not release another request's hold;
Resume permits normal completion through unchanged cancellation/publication
fences. This host control has no PostgreSQL API counterpart.


## Transactions

- `BeginTx` supports `sql.LevelReadCommitted`, `LevelReadUncommitted`,
  `LevelRepeatableRead` and `LevelSerializable`; `ReadOnly` maps to the access mode.
  Deferrability uses the session default (`sql.TxOptions` has no field for it).
- Constraint timing is independent of transaction READ DEFERRABLE. SQL and Go
  commits check deferred UNIQUE/PK/EX/FK obligations before publication; a failed
  commit rolls back the transaction's private rows and definitions. SET
  CONSTRAINTS checks pending work retroactively when made IMMEDIATE; preparing
  that command has no timing effects. Savepoints restore modes and obligations.
  Native Dump/Restore preserves committed definition defaults and data, not
  active SET overrides, pending events or private rows. These remain logical,
  process-local controls, not PostgreSQL physical durability or pg_dump.
- SQL transaction controls and `BeginTx` share transactional relation/schema/type
  DDL: permanent CREATE/DROP TABLE, CTAS/SELECT INTO, CREATE/ALTER/DROP SCHEMA,
  supported ALTER TABLE forms, ALTER/DROP TRIGGER, ordinary DROP INDEX and
  ALTER INDEX rename/SET/RESET, CREATE/OR REPLACE/ALTER/DROP VIEW,
  CREATE/ALTER/DROP MATERIALIZED VIEW, CREATE DOMAIN/composite TYPE, domain
  rule changes, composite attribute evolution, type/domain rename, schema move
  and DROP, CREATE/OR REPLACE, ALTER RENAME and DROP RULE, shipped function
  creation/replacement and aggregate creation, routine identity ALTER/DROP,
  bounded CREATE/ENABLE/DISABLE/DROP EVENT TRIGGER, operator CREATE/ALTER/DROP,
  CREATE/ALTER/DROP COLLATION and CONVERSION, and CREATE/DROP CAST see earlier
  successful own changes. Direct and held prepared commands use the same transaction; subsequent
  owner consumers use private definitions without exposing them to peers.
  Ordinary and concurrent REFRESH consume earlier own source writes and keep
  stored rows, indexes and population private until commit. Peers see complete
  definitions, constraints, consuming rows and logical keys only after commit.
  Eligible transactional DDL starts event callbacks before target resolution;
  callback rows and DDL stay private through end callbacks and one Finish.
  Callback failure rolls back the statement, including autocommit DDL. Shared
  objects and event-trigger DDL do not recursively fire command callbacks.
  Rollback/savepoints restore definitions, dependencies, row layouts and data
  together; sequence counters are not rewound. Autocommit and retained simple-query
  messages use the same supported forms. Feature-specific collation and conversion
  OWNER is included; procedure creation and language lifecycle keep their separate
  admission policies. Native collation/conversion ALTER retains its original
  target across lock waits rather than adopting a search-path fallback.
  `ErrCatalogReplaced` is an ordinary native error without SQLSTATE and clears
  explicit-transaction savepoints: fully roll back and begin a fresh transaction
  on the same connection before qualified recovery.
- `ALTER EXTENSION` UPDATE, SET SCHEMA and member ADD/DROP share SQL and Go
  transactions and retained messages. Schema relocation checks destination CREATE
  before extension ownership, including same-target requests, and retains the
  actual member-class authority. Recursive membership and mechanical relocation
  publish atomically with ordinary dependencies; neither operation changes
  executable provider origin, effective ownership or ACLs.
- CREATE/DROP ACCESS METHOD and CREATE/ALTER/DROP OPERATOR FAMILY and OPERATOR
  CLASS also share autocommit, SQL transaction controls, Go `BeginTx` and retained
  messages. Later owner commands consume private methods, classes and members;
  peers see the complete group only after commit. Savepoints and rollback restore
  identities, names, dependencies and providers together. Distinct concurrently
  created DEFAULT classes can coexist: multiple exact defaults make implicit
  selection report 42710; nonunique compatible defaults leave no selection and
  report 42704. Explicit classes and existing indexes retain their selected identities.
- ALTER OWNER for tables, types, domains and databases, feature-specific view/
  materialized-view OWNER, REASSIGN OWNED and DROP OWNED share autocommit, SQL
  transaction controls and Go `BeginTx`. They see earlier successful own changes;
  ownership, dependencies, ACLs, policies, default privileges and supported
  membership cleanup remain private until commit and restore at savepoints or
  rollback. Held execution checks current authority rather than retaining the
  preparer's privileges. Ownership transfer preserves object identities and data.
  Database-owner changes publish shared metadata coherently and change implicit
  `pg_database_owner` authority without creating membership rows. Bulk relation/
  type/schema changes do not cross database boundaries; shared metadata uses
  cluster publication, and objects in other databases still prevent role
  retirement. Other utility exclusions remain independent.
- `GRANT`/`REVOKE` on supported objects (including table columns) and
  `ALTER DEFAULT PRIVILEGES` participate in SQL and Go transactions and retained
  messages. Later owner operations see private ACLs and creation-time defaults;
  peers see them only after commit. Savepoints and rollback restore ACLs,
  defaults, created definitions, dependencies and rows together. Defaults apply
  only to future objects of the actual creator, never retroactively or through
  inherited creator roles. Sequence generator advancement is not rolled back.
  These ACL/default directives do not widen existing role lifecycle/membership
  or ownership policies, enable `ALTER SYSTEM`, or admit SQL `PREPARE` of these
  utilities.
- A Go transaction handle outlived by a SQL `COMMIT`/`ROLLBACK`/`AND CHAIN` boundary
  returns `stuntgres: stale transaction reference` instead of ending newer work.
- Under `SERIALIZABLE`, retry the whole transaction on SQLSTATE 40001.
- `PREPARE TRANSACTION` GIDs are case-sensitive, at most 199 bytes, and shared by
  all sessions of one database. Reset/Restore refuse to run while prepared
  transactions exist.
- `pg_catalog.pg_prepared_xacts` projects only successfully prepared transactions:
  typed XID, exact GID, preparation time, owner and database. Its metadata is
  PUBLIC-readable; reading another user's row does not grant permission to finish
  it. Each execution, including a held SELECT, observes current prepared state;
  commit or rollback prepared removes the corresponding row.

## Statements and results

- **Parameters** use PostgreSQL `$n` placeholders. A parameter's type comes from its
  SQL context, never from the Go argument type; an untypeable parameter fails with
  42P18. Prepared statements keep their parameter and result signatures: an
  incompatible catalog change fails with 0A000 `cached plan must not change result
  type` rather than changing shape.
- A held persistent `regclass` literal retains its catalog lifetime. Native
  Reset/Restore retires that capture with the ordinary error
  `stuntgres: catalog replaced before publication`, without SQLSTATE; reprepare
  it against the current catalog. A held checker taking `$1::regclass` can accept
  a freshly resolved target after replacement. Stored-view queries reanalyze the
  restored definition rather than adopting an old caller literal.
- Relation/schema/type and object/default-privilege utility Prepare/Describe is
  effect-free; execution performs
  current authority and identity checks. CTAS/SELECT INTO and materialized-view
  creation still analyze their query source during preparation. Ordinary view
  creation analyzes its body at execution. Actual held statements use these
  same paths.
- **Results are eager.** A statement finishes executing before `Query` returns, so
  `Rows.Next` never runs SQL and late errors never expose a partial result.
  Rows stay valid across later writes, commits and Reset/Restore. Returned byte
  slices are detached copies.
- `RowsAffected` counts rows actually inserted, updated, deleted or merged.
  CREATE MATERIALIZED VIEW WITH DATA reports the produced row count; WITH NO
  DATA reports zero without running the producer. `LastInsertId` is not supported.
- **BEFORE statement triggers.** Logical INSERT/UPDATE/DELETE boundaries execute
  before source and row effects, including zero-row commands. Statement frames
  have no OLD/NEW row images, and PL composite returns cannot suppress or modify
  rows or counts. Name ordering, WHEN, UPDATE OF and trigger modes use current
  firing authority. Writable CTEs share query-owned relation/event firing state;
  nested routine commands own independent boundaries. Conflict UPDATE announces
  INSERT then UPDATE; MERGE announces its declared action kinds. Parent-targeted
  DML does not emit leaf statement events. BEFORE TRUNCATE runs for every selected
  relation before any truncation or identity restart. Errors and cancellation
  roll back outer and trigger writes without replay.
- **AFTER triggers.** INSERT, UPDATE and DELETE row triggers run at query
  completion with completed row images, before statement triggers. Statement
  triggers also fire for zero-row commands. Returned values do not change the
  affected rows or results; errors roll back the command and its trigger writes
  before eager results are exposed. TRUNCATE has statement triggers only, fired
  after all selected tables and identity restarts are staged. Native Dump/Restore
  preserves definitions and data without replay-time firing; information-schema
  trigger metadata reports timing, orientation and per-kind action ordering.
  Direct and held prepared commands share these firing boundaries.
- **Procedures.** Standalone `CALL` returns one row of declared OUT/INOUT columns,
  including a sole composite-valued output as one column. A procedure without
  outputs has no row descriptor. CALL reports zero affected rows, independently
  of body DML. OUT actuals are required and implicitly typechecked (including
  protocol parameter input conversion), but never evaluated or folded.
  Named/default/variadic input assembly shares function overload resolution;
  routine kind is checked after selecting the winner. SQL and PL bodies borrow
  the same statement transaction, with no separate commit or result lifetime.
  SQL-body calls with outputs are rejected rather than inventing copyback.
- **Routine execution context.** Runtime calls check current EXECUTE authority
  before strict NULL suppression; constant-NULL simplification can avoid a call.
  A variadic array is one input value, independently of its NULL elements.
  SECURITY DEFINER uses the current routine owner for the body, without changing
  the authenticated session identity. Routine-local settings nest with the call:
  LOCAL changes remain confined, while ordinary SET can survive successful return
  and remains subject to transaction rollback. SQL and PL bodies share this
  context and restore it on errors and cancellation. Volatility governs body
  command admission and snapshots; parallel, cost and rows attributes are
  declaration metadata, not a promise of worker scheduling.
  Supported PL DML-trigger and event-trigger bodies install the same live
  owner/configuration/volatility environment. Firing retains its own admission
  rules; it does not add an ordinary-call EXECUTE check. ALTER attributes and
  owner changes affect subsequent firings, including held outer commands.
  Non-SQL intrinsic/native providers reject execution-attribute clauses (including
  semantic no-ops) with `0A000` before publication; they do not acquire an
  invented SQL/PL invocation wrapper. Their admitted parallel/cost/rows patches
  are real SQL-visible declaration metadata, separate from execution behavior.
  The narrow genuine HostConversion volatility exception described above does
  not supply such a wrapper or relax any other provider attribute.
  ROWS changes the estimate, not intrinsic set capability or returned rows;
  defaults remain provider-owned until explicitly changed. Declaration-time
  setting normalization is non-installing; native injected callbacks run outside
  publication locks, and stale or unauthorized candidates cannot publish after
  callback reentry.
- **Multi-statement strings.** A parameterless `ExecContext`/`QueryContext` may
  contain several statements. The whole string is parsed first, then commands run
  in order and stop at the first error. `Exec` reports the last command's count;
  `Query` returns one result set per row-producing command (`Rows.NextResultSet`).
  Calls with arguments and prepared statements accept exactly one statement.
- **SQL `PREPARE`/`EXECUTE`** names and cursors are session objects, independent of
  Go `Stmt` handles; closing a `Stmt` or `Rows` neither deallocates a name nor moves
  a cursor.
  `pg_catalog.pg_prepared_statements` observes the current physical session's
  named definitions with eight columns: name, original statement, prepare_time,
  parameter_types, result_types, from_sql, generic_plans and custom_plans.
  SQL definitions retain the complete original PREPARE source; named wire Parse
  definitions retain their Parse source and have from_sql=false. Unnamed Parse
  and in-process Go handles do not introduce named rows. Creation time is the
  admitted command-start instant, unchanged by execution or observation. Formal
  and result identities are regtype arrays; a zero-column result has an empty
  result array, while a command without results has NULL. Both bigint planner
  statistics are typed NULL: this runtime has no generic/custom plan chooser.
  DEALLOCATE, DISCARD ALL and physical-session termination remove definitions;
  DISCARD PLANS, pool ResetSession and native Reset/Restore retain names and
  original provenance. Native catalog replacement gives newly observed values
  current type descriptors without mutating earlier eager rows.
- **Backend memory inquiry.** `pg_backend_memory_contexts` and callable
  `pg_get_backend_memory_contexts()` capture the executing physical session.
  `TopMemoryContext`, `PreparedStatements` and `PreparedDefinitions` identify
  selected ownership groups: the combined session allocation, registry struct,
  and distinct installed SQL/named-or-unnamed wire definition structs.
  `total_bytes` and `used_bytes` are their own Go object-layout bytes, including
  padding, not inclusive subtree totals or complete heap/allocator occupancy.
  Embedded owners are charged only through their enclosing allocation; referenced
  strings, maps, slices, plans, descriptors, bindings, cursors and shared state
  are excluded. `total_nblocks`, `free_bytes` and `free_chunks` are typed NULL;
  `type` is `GoObjectLayout` and `ident` is NULL.
  Definition ownership follows the session lifetime above, not Go `Stmt` handles
  or a claim of immediate garbage collection. Captured rows remain detached.
  View SELECT and routine EXECUTE are independent current grants, initially
  owner plus `pg_read_all_stats`; reading the view requires both.
  Whole-view-row values retain the builtin named row type (12144) and its array
  (12143), including after native Reset/Restore. Their destination-owned member
  descriptors do not retag earlier eager values; callable SRF results remain
  anonymous RECORD values.
  Populated TEMP columns of this named row or its array survive native
  Reset/Restore with their exact live destination codec/member generations;
  stored captures and earlier eager results are unchanged. TEMP observations
  are not serialized, and fresh inquiries still measure the executing session.
- Parameterless prepared definitions retain immutable typed constant results,
  not executable graphs or permission decisions. The first execution (wire
  Bind) computes demanded folds; Prepare/Parse/Describe do not. Current binding,
  casts and authority still run on reuse. Relevant executable dependencies,
  effective namespace/private context, DISCARD PLANS and native replacement
  retire the affected fold lifetime. Incidental operand-name reanalysis alone
  need not discard an otherwise valid typed result. Parameterized definitions
  keep their computed values operation-local. Wire Describe preserves the
  shared definition owner. Bind plans supported CALL, INSERT/UPDATE/DELETE/MERGE
  and modifying-CTE SELECT without applying their effects. Those portals keep an
  independent immutable Bind generation; Execute uses fresh canonical binding,
  current authority and data without publishing back to the definition. Closing
  or replacing the statement, DISCARD PLANS, or a later path change cannot replace
  that accepted portal generation or its selected relation occurrences. Creating
  the same transaction's private catalog journal after Bind is not portal
  replacement: current binding still checks exact identities and current rights,
  and unlocked planning is fenced against its accepted catalog context.
  Native/type/provider incompatibility still rejects use.
  Relation-kind restriction is rechecked during native retained-AST reanalysis
  and current handler admission. Fresh restricted view preparation fails; foreign
  preparation remains metadata-only and execution acquires the guarded handler.
  This retains the existing lifetime contract rather than introducing an executable
  plan cache: PostgreSQL can reuse an earlier rewritten view or already-planned
  foreign read after SET; warm ANALYZE and capability inquiries can reuse a cached
  foreign handler immediately after unrestricted warming. No cached-handler
  lifetime is promised across intervening catalog work or failed statements.
  Native held handles and handler inquiries recheck the current policy.
  Already returned Rows and their owned metadata remain unchanged.
  Native schema moves retain their existing refusal of system-schema destinations;
  relation-kind admission uses canonical SQL kind and OID, not schema spelling.
  Plain SELECT portals retain their existing private producer graphs. The
  accepted binding owns the actual graph/resource association and immutable
  typed group independently of the named definition; session end closes every
  remaining binding through the normal terminal cleanup path.


Access-method, family and class definition utilities have no parameter or row
signature and report zero affected rows. Go Prepare and wire Parse/Describe/Bind
do not apply their effects; Execute checks current role, schema and provider
authority. Held handles participate in the executing owner's transaction and can
be reused after savepoint recovery. SQL `PREPARE` retains its own syntax policy.

`CREATE EXTENSION bloom` registers the stock integer/text signature index method.
Bloom equality candidates are lossy; queries always recheck the original
predicate on captured visible rows, retaining duplicates and SQL NULL behavior.
`length` and `col1`…`col32` are validated at CREATE and ALTER; native Dump/Restore
preserves their lexical values, explicit classes, expressions and predicates
while rebuilding signatures against destination identities. The implementation
uses process-local logical roots, not PostgreSQL shared-library loading, physical
index files/WAL or a durable AM ABI.

Routine identity and attribute DDL has no parameter/result signature; Prepare stays
effect-free and Execute owns authorization and read-only/transaction admission.
Affected original Go/SQL prepared source reanalyzes: an old spelling may fail
42883, and recreating it legitimately binds the replacement. Hard stored calls
instead retain checked callee identity with current owner/EXECUTE checks.
Returned Rows retain captured values/metadata across these changes. See the
[routine contract](../internal/engine/routine/README.md)
and [query-family testing guide](../reference/query_core/README.md#testing).

### Go values

| SQL type | Non-NULL Go value |
| --- | --- |
| `smallint`, `integer`, `bigint`, `oid` | `int64` |
| `boolean` | `bool` |
| `real`, `double precision` | `float64` |
| `text`, `varchar`, `char`, `name` | `string` |
| `numeric`, `money` | `string` (exact text) |
| `time`, `timetz`, `interval` | `string` |
| finite `date` | `time.Time` at UTC midnight (astronomical year 0 for 1 BC) |
| finite `timestamp`, `timestamptz` | `time.Time` |
| `±infinity` dates and timestamps, `bytea` | `[]byte` (owned copy) |
| `xid`, `cid`, `xid8` | `[]byte` (decimal text) |
| `pg_snapshot`, `txid_snapshot` | `[]byte` (owned canonical snapshot text; byte-slice scan type) |
| `pg_lsn` | canonical uppercase slash-hex `string` (string scan type) |
| `json` | `[]byte` (owned exact input text) |
| `jsonb` | `[]byte` (owned canonical normalized text) |
| `xml` | transport-normalized `string` (string scan type; OID 142) |
| `uuid`, network, geometric, bit strings, text search | canonical `string` |
| `int2vector`, `oidvector` | canonical space-separated `string` |
| arrays, composites, ranges, multiranges, enums | canonical `string` |
| installed `ean13`, `isbn`, `isbn13`, `ismn`, `ismn13`, `issn`, `issn13`, `upc` | canonical `string`, including retained invalid marker |
| installed `hstore` | canonical key/value-pair `string` |
| installed `lquery` | canonical query-syntax `string` |
| installed `ltree` | exact path-text `string`, including the empty path |
| installed `ltxtquery` | canonical Boolean label-query `string` |
| installed `seg` | canonical interval `string` |
| `reg*` types | symbolic `string` |

Scalar `date`, `json` and `jsonb` result carriers deliberately match lib/pq
instead of returning strings. Native `ColumnType.ScanType` is `time.Time` for
`date` and `[]byte` for `json` and `jsonb`; the same carriers apply to domains
over these types. DATE's scan type does not change for infinite or NULL values.
The finite DATE value is independent of `DateStyle` and the session time zone.
Use `date_column::text` for SQL spelling instead of scanning a `time.Time` into
`*string`. The JSON bytes still scan into `*string` through `database/sql`, and
also support `*json.RawMessage` and byte-only scanners such as Coder's
`database.StringMap`. JSON `null` is a non-nil `[]byte("null")`, unlike SQL NULL.
Parameters, SQL text output and textual container results are unchanged.

NULL is `nil`. A `nil` interface argument binds SQL NULL. For `bytea` and domains
over it, string and `[]byte` arguments supply raw octets. Both a typed-nil
`[]byte` and a non-nil empty slice bind an empty, non-NULL value, subject to any
domain constraints. This matches the Coder lib/pq fork; upstream lib/pq v1.12.3,
used by the PostgreSQL reference fixture, binds a typed-nil slice as SQL NULL.

For array parameters, typed-nil bytes still follow SQL NULL validation, while
non-nil empty bytes are empty array text and fail the array input syntax check.
Non-nil byte buffers acquire immutable ownership before parameter input runs.
Time zone and Unicode data are embedded; no host locale is consulted.

Native SQL source, identifiers, Go string/typed parameters and returned text
remain Unicode regardless of `client_encoding`, including characters that the
selected network encoding cannot represent. This setting governs the server
wire boundary and byte-stream COPY, not a reinterpretation of native Go values.

Connection endpoint inquiries on in-process connections return SQL NULL. Address
columns retain `INET` with string scan types and port columns `INT4` with int64
scan types, including empty results; raw values are actual `nil` interfaces.
Direct, prepared and stored-view calls use the same typed result path. Native
Dump/Reset/Restore preserves stored calls symbolically, not as endpoint values.

XML string and non-nil byte arguments use text input; bytes are copied before
execution and are not binary protocol parameters. XML nil/typed-nil bytes are
SQL NULL, distinct from empty CONTENT. Session `xmloption` is captured for each
execution's XML parameters and concrete text casts. Accepted typed XML literals
retain their prepare-time value without reparsing or replaying input warnings.
XMLPARSE and XMLSERIALIZE have their own explicit modes. Ordinary XML casts to
TEXT/VARCHAR/BPCHAR preserve raw spelling even under `xmloption=document`;
XMLSERIALIZE DOCUMENT instead requires document qualification. XMLSERIALIZE
CONTENT NO INDENT also preserves original spelling; typed output and binary send
apply their transport declaration and encoding rules.

Typed BYTEA values in XML element content, attributes and forests use `xmlbinary`:
the default `base64` or uppercase, unprefixed `hex`, independently of ordinary
`bytea_output`. NULL content and attributes are omitted, and an all-NULL forest
is SQL NULL. Non-NULL empty BYTEA instead supplies present empty content, an
empty attribute or an empty forest element.

Vector columns report `INT2VECTOR`/`OIDVECTOR` and string scan types. Text or
non-nil byte arguments may carry empty vectors, distinct from SQL NULL; typed-nil
byte arguments are NULL. Their canonical values and declared types survive native
Dump/Reset/Restore through the ordinary type-owned codecs.

Ordinary `tsvector[]` columns use the shared array text transport and canonical
`tsvector` text for nonnull elements. Empty arrays, NULL elements and whole-column
SQL NULL remain distinct. Results report `_TSVECTOR` with a string scan type.
Wire metadata uses the builtin companion OID 3643, column origin, and length and
typmod `-1`, including for empty results and prepared statement Describe.
Native Dump/Restore replays these declarations and canonical values.

After `CREATE EXTENSION intarray`, native support-key columns report
`INTBIG_GKEY` and their concrete arrays report `_INTBIG_GKEY`, both with string
scan types even for empty or NULL-only results. Scalar nil and typed-nil byte
arguments retain typed SQL NULL; nonnull scalar input invokes the genuine
rejecting support codec. Empty and NULL-only arrays use the ordinary array
transport. Installation does not replace existing integer-array values, bounds
or NULL-element transport.

After `CREATE EXTENSION hstore`, hstore columns accept literal and bound text or
non-nil bytes. Empty input is an empty nonnull value; nil and typed-nil bytes are
SQL NULL. A present NULL-valued key and quoted text `NULL` remain distinct.
Results report `HSTORE`, string scan types and declaration-based nullability,
including empty results. Native Dump/Reset/Restore preserves canonical values,
NULLs and installed type identities through destination-authorized remapping.
Held literal assignments retain their values across type rename/schema movement.
Consumer teardown/recreation binds original SQL literals under current types;
it does not revive retired type authority.

Ordinary columns declared as `hstore[]` use the installed scalar's generated
companion and the ordinary array text transport. Empty arrays, SQL NULL
elements and whole-column SQL NULL remain distinct from a NULL-valued hstore
key and quoted text `NULL`. Wire metadata uses the live companion OID,
column origin, and length and typmod `-1`, even for empty results and prepared
statement Describe. Native Dump/Restore replays these declarations and
canonical values using the destination installation's companion.

`hstore_to_json` and `hstore_to_json_loose` return JSON with byte-slice scan types:
strict conversion quotes nonnull values; loose conversion recognizes complete
JSON numbers and lowercase `t`/`f`, preserving numeric spelling. Member NULL
becomes JSON null while SQL NULL remains SQL NULL.
`hstore_to_jsonb` and `hstore_to_jsonb_loose` return JSONB with byte-slice scan
types through the same installed-call hooks. Loose JSONB numbers are normalized
exact numerics and subject to numeric range checks. Explicit `hstore::jsonb` uses
strict conversion; the installed cast does not authorize implicit or assignment
coercion.
Stored JSON and JSONB calls keep installed routine identity across presentation
changes and native restoration.
`hstore(record)` uses live field names and each field's text output; a known
named NULL record produces present NULL-valued keys. `populate_record(base,hstore)`
and `base #= hstore` return the base's composite type, replacing exact matching
field names through destination input codecs and declared typmods. Unknown keys
are ignored, absent fields stay intact, and NULL-valued keys set fields NULL.
An oversized varchar replacement fails rather than truncating. SQL NULL hstore
leaves the base unchanged; an empty nonnull hstore with a NULL named base makes
a nonnull all-NULL tuple. These scalar composites expand through ordinary FROM
projection. Stored calls preserve installed identity through native controls.

After `CREATE EXTENSION ltree`, ltree, lquery and ltxtquery columns accept literal and bound
text or non-nil bytes; nil and typed-nil bytes are SQL NULL. Typed literal syntax
such as `ltree 'a.b'` or `public.lquery 'a*'` uses ordinary type resolution in
direct and prepared queries. Ltree preserves exact path spelling and accepts an
empty nonnull path, while lquery emits canonical query
syntax and rejects empty input. Ltxtquery stores canonical Boolean label-query text,
with suffix modifiers and precedence; empty input is invalid. Results report
`LTREE`/`LQUERY`/`LTXTQUERY`, string scan types
and stored column nullability even for empty results. Native Dump/Reset/Restore
preserves values and typed NULLs with destination-owned scalar and codec identities.
Scalar `@>` and `<@` return BOOL for inclusive ancestor/descendant relationships
over complete case-sensitive labels. Equal paths match in both directions;
the empty path is every path's ancestor. Either SQL NULL operand produces NULL.
The genuine `ltree_isparent` and `ltree_risparent` backing routines use the same
installed identity and caller privileges. Stored scalar predicates and projections
retain destination-owned identities through native controls.
Ltree and lquery companion arrays use the shared rectangular array input/output,
bound-value and stored-value contracts. Installed array predicates return BOOL;
first-ancestor/descendant and first-lquery/ltxtquery-match (`?~`/`?@`) extraction
returns LTREE or NULL in physical entry order, independent of array lower bounds.
Whole NULL operands are distinct from empty arrays and NULL elements:
visited arrays reject multidimensional or NULL-containing values at invocation,
not at storage. Native controls preserve arrays, lower bounds and restored
selected expressions with destination-owned generations.

After `CREATE EXTENSION seg`, seg columns accept literal and bound text or
non-nil bytes; nil and typed-nil bytes are SQL NULL. Results expose `SEG`, string
scan types and stored-column nullability, including empty results. Length and
decimal precision metadata remain unknown. Native Dump/Reset/Restore preserves
the exact binary32 endpoint words, significant-digit counts and annotations
under destination-owned identities; ordinary emitted SQL carries canonical text.
Derived infinity and inverted endpoints retain their canonical spelling through
native controls: `3.4e38(+-)3.4e38` yields `0.0 .. Infinity`, and `0(+-)-1`
yields `1 .. -1`. Negative overflow is spelled `-Infinity`. Stock seg text input
rejects these canonical outputs; SQL recreation must reinsert the original valid
spellings. Ordinary SQL replay is a canonical-text round trip only for
reinputtable values; native records retain all these representations exactly.
The installed `<<`, `>>`, `&<`, `&>`, `=`, `&&`, `@>` and `<@` roles return
strict BOOL results through ordinary expressions, including stored views,
CHECKs and defaults. Geometric predicates compare endpoints; equality also
compares precision and annotation metadata, but treats signed zeros equally.
Thus equal canonical text need not imply equality: native replay preserves
hidden precision that canonical SQL reinput can lose.

After `CREATE EXTENSION isn`, EAN13, ISBN, ISBN13, ISMN, ISMN13, ISSN, ISSN13 and UPC columns
accept textual literals and bound strings or bytes, including NULL. Results
expose the corresponding uppercase database type name and string scan type.
ISBN13, ISMN13 and ISSN13 format the long thirteen-digit value, including expanded
short input and any retained `!` marker. ISBN retains its short-output convention;
ISMN accepts M-prefixed or modern 9790 input and returns hyphenated M notation.
ISSN accepts short or 977-prefixed input, keeps its invalid marker in short output,
and uses long output when nonzero issue digits cannot fit in the short form.
An already-typed text expression requires an explicit conversion to its installed
scalar type. UPC emits twelve compact digits plus a retained `!`; typed UPC
assigns to EAN13, and EAN13 converts explicitly to UPC after a subset check.
The driver does not add implicit conversions between other installed
families. Native Reset/Dump/Restore preserves full values, validity flags, issue
digits, NULLs and independent type identities.

## Cooperative work admission

`WithWorkAdmission(ctx, admission)` attaches a request-scoped native embedding
policy. `WorkAdmission` is `func(context.Context, WorkClass) error`; a nil policy
disables control. Pass the returned context to ordinary direct or prepared
`database/sql` operations. Attaching the policy does not alter context values,
deadlines, cancellation or causes. It is inert during binding and locked codecs;
only actual runtime work at supported unlocked provider frontiers invokes it.
Completed requests and retained statements, values and plans retain no policy.
Without a policy the provider admission path allocates nothing.

Each successful invocation consumes one application-defined credit for one
semantic quantum of its class. Applications can share credits across requests,
replenish a bounded channel to resume work, or return an ordinary refusal error.
These are consumptive credits, not permits held across nested work. A callback
must be concurrency-safe, honor the supplied effective context, and return
`ctx.Err()` when its wait is canceled. It must not reenter the busy connection;
an independent connection remains usable. The engine invokes admission without
holding its engine/session/store mutexes. Statement-owned SQL resource locks
remain held while waiting, just as for other statement work.

```go
credits := make(chan struct{}, 32)
ctx = stuntgres.WithWorkAdmission(ctx, func(ctx context.Context, class stuntgres.WorkClass) error {
    if class != stuntgres.WorkEncodingConvert {
        return nil
    }
    select {
    case <-credits:
        return nil
    case <-ctx.Done():
        return ctx.Err()
    }
})
// A workload scheduler supplies credits; the request waits until granted.
rows, err := db.QueryContext(ctx, "SELECT convert_to(v,'LATIN1') FROM messages")
```

The supplied context is the effective operation child, including statement
timeout and session termination, not merely the original caller context.
Cancellation is checked before admission and again after a successful grant,
so a callback cannot publish success after cancellation. Ordinary policy errors
preserve identity and do not acquire a synthetic SQLSTATE. Existing parent
cancellation, deadline, cancellation-cause and SQL timeout/FATAL error mappings
remain authoritative. A nil nested policy disables an inherited policy.

Supported `WorkClass` quanta:

| Class | One semantic quantum |
| --- | --- |
| `WorkPatternNormalize` | At most 4096 escape-normalization iterations; an iteration may consume an escaped pair. |
| `WorkPatternMatch` | At most 4096 LIKE matching iterations, distinct from normalization. |
| `WorkJSONArrayCount` | One token-state step after validation of the array root. |
| `WorkJSONObjectExpand` | One JSON object-expansion token-state step. |
| `WorkJSONRecordExpand` | One JSON record-expansion token-state step. |
| `WorkJSONStripNulls` | One JSON token-state step or at most 4096 copied source bytes; for JSONB, one decoded node/container traversal frame step (including child skips and container unwind), or a prefix-copy chunk of at most the kernel's `jsonbWorkChunk` existing entries. |
| `WorkJSONBContainment` | One containment traversal frame step. |
| `WorkJSONBObjectExpand` | One present object member, not NULL or EOF. |
| `WorkJSONBArrayExpand` | One present array element, not NULL or EOF. |
| `WorkJSONBExistence` | One object-search, array or scalar-string candidate step. |
| `WorkJSONBPathDelete` | One delete path or bounded copied-entry chunk; unrelated set/insert work is not charged. |
| `WorkJSONBPretty` | One node/frame step or at most 64 indentation bytes. |
| `WorkJSONBRecordPopulate` | One record-field, domain or array-frame step. |
| `WorkArrayTransform` | One `array_to_string` input element examined, including skipped NULLs, after child operands, strict NULL handling and separator/replacement conversion; no element-output byte bound. |
| `WorkCalendarArithmetic` | One nonzero month/day adjustment stage, after interval-negation and infinity precedence. |
| `WorkEncodingConvert` | At most 4096 source bytes on character boundaries in either sizing or emission pass; validation and identity conversions are not charged. |
| `WorkPasswordBcrypt` | One fixed bcrypt round containing two Blowfish expansions. |
| `WorkPasswordSHA` | At most 4096 password-specific copied/hash bytes or 64 repeated bytes, not an arbitrary password round. |
| `WorkAggregateInput` | One aggregate support/input initialization before the child opens or drains, absent precomputed partials; not input draining or sorting. |
| `WorkRecursiveUnion` | One producer loop step advancing a row or opening/completing a round, possibly encountering EOF or discarding a duplicate. |
| `WorkTSVectorConvert` | One text-search document/token conversion step after unlocked configuration capture. |

These quanta are cooperative scheduling boundaries, not universal CPU, memory,
wall-clock or query-wide accounting. JSON expansion uses an explicit operation
class; raw input scans, classification and extraction do not spend its credits.
Long scalar scans and comparisons retain their ordinary cancellation checks;
a structural step does not promise a scalar byte bound. Cached immutable work
need not execute again and therefore need not consume credit. SQL NULL, lazy
operand evaluation and original error precedence are unchanged.

## Errors

SQL errors satisfy `errors.As(err, &e)` for `interface{ SQLState() string }` and
are `stuntgres.Error` values carrying PostgreSQL severity, Code, Message, Detail,
Hint, Position (1-based characters), InternalQuery/InternalPosition, Context and
the optional Schema/Table/Column/DataType/Constraint fields. They are not
`*pq.Error`; assert the interface. Context cancellation, I/O and closed-object
errors are ordinary Go errors.

Transaction, idle-in-transaction and idle-session timeouts end the physical session
and report FATAL 25P04, 25P03 or 57P05 on the next use. They are never
`driver.ErrBadConn`, so `database/sql` does not replay work; the pool then discards
that connection.

## Notices and notifications

```go
base, err := stuntgres.NewDriver().OpenConnector("example")
if err != nil {
    return err
}
connector := base.(*stuntgres.Connector).WithNoticeHandler(func(n stuntgres.Error) {
    log.Println(n.Severity, n.Code, n.Message)
})
db := sql.OpenDB(connector)
```

`WithNoticeHandler` returns a configured copy that affects new physical connections
only; plain connectors deliver no notices. Handlers run synchronously, in order,
after engine locks and the request lease are released. Input notices arrive
before the command returns; typed XML output notices arrive during `Rows.Next`,
with each result set's captured `client_min_messages` filter. Metadata, NULL,
EOF, Close and incidental diagnostic/dump formatting emit no output notices.
A warning produced before a later field conversion fails is still delivered.
Handlers may use an independent connection; do not re-enter the same `*sql.Conn`.

`client_min_messages` is a session USERSET threshold, defaulting to `notice`;
ordinary users can SET and RESET it without parameter grants. The existing
transaction and savepoint settings path restores both its visible value and
notice filtering on rollback; SET LOCAL lasts only until transaction completion.
Filtering never suppresses returned SQL errors, and INFO notices always reach
the handler.

On a pinned physical connection, authorized `LOAD 'auto_explain'` installs the
embedded execution hook; it creates no SQL extension object. For example, set
`auto_explain.log_min_duration=0`, `auto_explain.sample_rate=1`,
`auto_explain.log_analyze=on`, `auto_explain.log_timing=off`,
`auto_explain.log_format=json` and `auto_explain.log_level=notice` to receive
actual completed plans through this handler without changing ordinary results.
The default LOG level requires `client_min_messages=log` for client delivery.
Completed-plan diagnostics retain the selected severity: WARNING uses SQLSTATE
`01000`; the lower non-error log levels use `00000`.
All twelve module settings use typed privileged SET/parameter-grant admission.
Loading is physical-session lifetime: pool reuse retains it, Dump/Restore never
transports it, and physical teardown releases it. Sampling/thresholds observe
actual executor work, not a second EXPLAIN execution or retained transport time.
Buffer/WAL flags expose explicitly named Logical Tuple Accesses/Writes for the
embedded model, never invented disk/cache/WAL counters. OS dynamic linking,
shared-preload configuration, restart and process/filesystem log routing are
external mechanisms; this bounded LOAD dispatch does not simulate them.


`stuntgres.WaitForNotification(ctx, conn)` waits on a pinned, unwrapped native
`*sql.Conn` for the next committed `NOTIFY` on a channel it `LISTEN`s to and returns
`Notification{PID, Channel, Payload}` (`PID` is the sender's session identity, not an
OS process). Notifications are not delivered while the receiver is inside a
transaction. Other SQL on the same `*sql.Conn` waits until the call returns, so
cancel its context before closing the connection.

`pg_listening_channels()` returns the pinned physical connection's committed
subscriptions as TEXT rows. `pg_notification_queue_usage()` returns a FLOAT8
fraction shared by the logical databases of that Driver/DSN cluster. Busy
registered listeners retain pending pages even for unmatched or foreign-database
traffic; payload delivery remains database-local. Idle processing at publication
and outer transaction boundaries releases those holds, independently of client
receipt. A within-page hold can report zero.

Both inquiries work directly and through held prepared statements. Native
Reset/Restore retain live subscriptions, pending holds and client-ready events;
Dump serializes none of them, and an independent restored Driver starts empty.

## Logical publication definitions

Publication commands retain database-local definitions, explicit table and schema
memberships, column lists, normal Boolean row filters and publish options in the
ordinary transaction journal. Catalog readers and membership inquiries consume
current definitions; held statements recheck current authority at Execute.
Replica-identity restrictions apply to relevant UPDATE/DELETE capabilities,
including empty targets. Publication filters do not restrict local reads or
writes. Dump/Reset/Restore preserve or atomically replace this logical metadata;
there is no WAL streaming, network replication or data-transport API.

## Replication origin state

The five `pg_replication_origin_create/drop/oid/advance/progress` functions use
ordinary typed scalar results and mutable routine EXECUTE grants. Registrations
are cluster-global and transactional, including subscription-created canonical
origins. Exact unsigned logical progress is immediate shared state: backward and
zero assignments survive rollback, and rolling back a drop restores identity but
not cleared progress. `progress(name,false)` reads logical state; `flush=true`
explicitly rejects with `0A000` because embedded execution has no durable WAL
flush mechanism. A zero position reads as typed PG_LSN NULL without freeing its
active slot. Native controls capture/replay logical state without transporting
source IDs, physical WAL or durability guarantees.
The six session/transaction-context functions use the same typed invocation and
live EXECUTE admission. Selection belongs to the physical connection, not a
`database/sql` borrower or transaction: returning a `sql.Conn` to its pool does
not release it. Explicit session reset or actual physical close releases
exclusive ownership; DISCARD and rollback retain configured context changes.
Assigned-XID commit, abort and child abort advance logical progress monotonically;
aborted rows remain invisible and receive no committed timestamp. Commit history
uses the configured origin and backend-global timestamp. Ordinary assigned
commits store their local stop stamp even without an origin; later selection
preserves it. Selected commits retain that stamp, obtaining a local fallback only
when it is unset, until explicit reset or overwrite. PREPARE retains physical
ownership; prepared completion uses
the finishing connection's context. Session progress reads accumulated positions,
not pending configuration, and `flush=true` has the same explicit durable-WAL
boundary. Native replacement clears replaced selections without disturbing
retained peer subscription owners.

`pg_catalog.pg_replication_origin_status` captures actual allocated progress slots,
not merely registered names. Create-only registrations are absent; allocated
zero progress is a non-NULL `0/0`, and an orphan slot has NULL `external_id`.
The four typed fields are `local_id` (oid), `external_id` (text), `remote_lsn`
and `local_lsn` (pg_lsn). Remote positions retain all unsigned 64 bits. Local WAL
position stays exactly invalid/unset `0/0`; no position or timestamp is inferred
from logical progress. Current view/column SELECT and backing
`pg_show_replication_origin_status()` EXECUTE are independent owner-only defaults,
rechecked on held execution. Captured rows own detached progress and catalog
facts; later origin changes or native replacement do not rewrite retained rows.


## Panics in callbacks

A panic in application code that a statement calls (a host language function, a
foreign-data wrapper, a COPY reader or writer) reaches the caller of that
statement, COPY or `Commit` with its original value. Before that the statement
fails like any other: it stores nothing, an explicit transaction is aborted until
`ROLLBACK` or `ROLLBACK TO`, a panic during `COMMIT` rolls the transaction back,
and an open cursor that panicked cannot be run again. No provider callback is
repeated; a foreign transaction gets at most one rollback. The driver connection
remains reusable unless its session independently ended.

What happens to it then depends on the `database/sql` call that panicked:

- `Exec` of `*sql.DB`, `*sql.Conn` and `*sql.Tx` keeps the connection.
- `Conn.Raw` closes the `*sql.Conn` with `driver.ErrBadConn`: its session, open
  transaction and temporary tables are lost. A callback that recovers the panic
  itself keeps them. `CopyFrom` and `CopyTo` do this for you.
- `Query`, `Exec` of a `*sql.Stmt`, `Tx.Commit` and `Tx.Rollback` never return the
  connection to the pool, and `Conn.Close` waits for ever.

## COPY

`stuntgres.CopyFrom(ctx, conn, "COPY t FROM STDIN ...", reader)` and
`stuntgres.CopyTo(ctx, conn, "COPY ... TO STDOUT ...", writer)` stream text, CSV or
binary COPY data over a pinned native `*sql.Conn` and return
`CopyResult{Count, CommandTag}` on success. Streams stay caller-owned and are never
closed. `COPY FROM` publishes nothing on failure; `COPY TO` may have written a prefix
but reports no result. Read/Write callbacks must not use the same `*sql.Conn`.
Ordinary `Exec`/`Query` of COPY fails with 0A000, and file/program endpoints are
not available.

A panic in a callback fails COPY as it fails every statement: see
[Panics in callbacks](#panics-in-callbacks).

Text/CSV reader and writer bytes use `client_encoding` unless an explicit
`ENCODING` selects a separate file encoding; the SQL statement itself remains
Unicode. Input converts incrementally before line framing and escape handling.
Output converts attributes before escaping, including multibyte trail bytes.
Binary COPY preserves its framing and raw numeric/bytea payloads; type-defined
textual leaves use the session client encoding even with a file override.

`pg_catalog.pg_stat_progress_copy` exposes real admitted COPY commands to an
independent connection, including workers in other databases of the same cluster.
Both reader and writer callbacks must use a separate connection for observation;
neither can reenter the pinned worker. Rows end with the command, even inside an
open transaction, and disappear after success, cancellation, failure or panic.
The active row includes genuinely queued AFTER-trigger execution and terminal
foreign insertion callbacks. Terminal provider cleanup uses a detached context:
canceling COPY does not interrupt an already-entered callback. Progress remains
while it is held; cancellation still requires failed command completion afterward.
`relid` is the table OID, or zero for query output; supported endpoints are `PIPE`
and their unknown `bytes_total` is zero, not NULL or an inferred reader length.

Counters describe completed work, not committed rows. `bytes_processed` sums raw
bytes obtained from input before conversion, or encoded payload bytes accepted
by output writes, including headers and framing but excluding wire envelopes.
Tuple counts follow validated row admission, genuine buffered insertion flushes
and accepted foreign results; HEADER and binary framing are not tuples.
WHERE false/NULL rows are excluded; IGNORE conversion discards are skipped.
No physical byte estimate or cross-backend read-ahead equality is implied.
Superusers, inherited members of the worker's authenticated role and
`pg_read_all_stats` (including `pg_monitor`) see the full row. Other observers see
only `pid`, `datid`, `datname`; the remaining eight fields are SQL NULL.
Observer effective-role changes apply to each fresh read. Row order is unspecified.

## Custom settings

```go
d := stuntgres.NewDriver()
err := d.RegisterSetting(stuntgres.SettingDefinition{
    Name: "demo.memory", Description: "Session memory budget",
    Type: stuntgres.SettingInteger, Unit: stuntgres.SettingKilobytes,
    Default: "1024", IntegerMin: 0, IntegerMax: 2147483647,
})
```

Names must be dotted custom names. Types: `SettingBoolean`, `SettingString`,
`SettingInteger`, `SettingFloating`, `SettingEnum` (`EnumValues`). Access:
`SettingSession`, `SettingReadOnly`, deny-only `SettingPrivileged`. Units:
`SettingUnitNone`, `SettingBytes`, `SettingKilobytes`, `SettingMegabytes`,
`SettingMilliseconds`, `SettingSeconds`, `SettingMinutes`. Bounds are inclusive
(zero bounds mean exactly zero); the default is validated like any later value.
Registered settings appear in `SHOW ALL` and `pg_settings`.

The builtin file-location settings `config_file`, `data_directory`,
`external_pid_file`, `hba_file` and `ident_file` expose simulated startup values,
not host paths in use by the engine. The four path labels are respectively
`/stuntgres/simulated/postgresql.conf`, `/stuntgres/simulated/data`,
`/stuntgres/simulated/pg_hba.conf` and `/stuntgres/simulated/pg_ident.conf`;
the external PID value is empty. All five have NULL `pg_settings.boot_val`;
the PID `reset_val` is also NULL, while the other reset values equal their labels.
Source `override` denotes the four simulated initial assignments, not file loading.

SHOW/current_setting require the effective superuser or INHERIT-effective
`pg_read_all_settings` privileges; SHOW ALL and `pg_settings` omit these rows
otherwise. Held prepared readers recheck current privileges. Every individual
SET/RESET/set_config assignment fails with startup-context SQLSTATE `55P02`,
including same values and DEFAULT. RESET ALL leaves their values unchanged.
These settings do not load configuration/HBA/ident files, select a data directory,
create PID files, reload or restart. The separate explicit native identity-file
attachment above does not change these labels or configure authentication.

`pg_catalog.pg_file_settings` is a read-only, seven-column diagnostic view
(`sourcefile`, `sourceline`, `seqno`, `name`, `setting`, `applied`, `error`).
Because this runtime has no parsed GUC-file source, it returns zero rows, not a
simulated path, default, assignment or error row. Registered settings, native
session-default providers, SET/RESET and CLI Viper option files are not GUC-file
input. SELECT on the view and EXECUTE on its metadata-only backing function
`pg_catalog.pg_show_all_file_settings()` are independently required, even for
empty results. Both are owner-only initially; `pg_read_all_stats`/`pg_monitor`
membership does not grant access. Explicit GRANT/REVOKE is honored on every
execution, including held prepared statements.

For a real file source, [PostgreSQL's file-settings contract](https://www.postgresql.org/docs/18/view-pg-file-settings.html)
reports current file contents without applying them. File/line provenance and
sequence identify assignments; a later duplicate can supersede an earlier row
with `applied=false,error=NULL`. Syntax/unknown-parameter failures prevent all
entries from applying; other value failures can affect individual entries.
Syntax diagnostics can have NULL name/setting and `error='syntax error'`;
unknown ordinary parameters use `unrecognized configuration parameter`, and
failed value application can use `setting could not be applied`. These are row
strings, not full server log diagnostics or query SQLSTATE errors. No native
invalid-file diagnostics are claimed without an actual file source.

`ALTER SYSTEM SET name TO/= value` (including lists and DEFAULT), `RESET name`
and `RESET ALL` prepare without effects, then fail at execution with SQLSTATE
`0A000`, `ALTER SYSTEM is not allowed in this environment`. Transaction blocks
(including internal exception subtransactions and read-only blocks) take `25001`
precedence over the nested-routine context restriction. These commands are not session
SET/LOCAL/RESET: no live setting changes and no auto file is opened or created.
The absent mechanism is data-directory `postgresql.auto.conf` merge/removal,
`AutoFileLock`, `.tmp` write/sync/rename, and postmaster/backend reload (or restart
for startup-only settings). RESET ALL would remove auto-file entries, not reset
sessions or necessarily delete the file. Simulated paths and `allow_alter_system`
do not enable persistence; logical Dump/Restore never serialize these commands.

The builtin connection/authentication family also exposes stored, typed
simulations through the same SQL registry. Startup-only and sighup parameters
reject individual live changes with 55P02; the eight user-context settings retain
ordinary SET/LOCAL, rollback/savepoint and captured-default semantics. Restricted
reads use the same effective-user authority and aggregate omission described
above. The [settings owner contract](../internal/engine/settings/README.md)
describes registry ownership and metadata/presentation boundaries.

These values do not configure listeners, connection admission, kernel sockets,
TLS/SSL, authentication timers, password hashing/storage, MD5 warnings,
OAuth/Kerberos/GSS loaders, files, passphrase commands or Bonjour advertisement.
In particular, native TCP values retain requested numeric settings, with zero
defaults and no OS probes. Existing trusted connectors, real role/database
admission checks and password/warning behavior are unchanged. Returning a
connection retains its settings; replacement captures fresh defaults.
Reset/Dump/Restore remain logical controls and do not reset or serialize live
connection settings.

## Replication settings

The [replication family](../internal/engine/settings/README.md)
uses the same typed SQL registry. `wal_sender_timeout` is user-settable and
`output_plugin_libraries` requires effective superuser or parameter SET authority.
The other 24 settings reject individual live changes with55P02 according to
postmaster/sighup context, including same-value assignments and resets.
Only `primary_conninfo` and `output_plugin_libraries` restrict examination;
SET permission does not grant read permission. Unauthorized aggregate readers
omit those rows. SQL SET reconstructs the plugin identifier list with quoting;
set_config stores its supplied text verbatim without loading libraries, but also
requires examination permission for its returned value. If that read is denied,
the statement fails and preserves the previous setting/source; SQL SET alone
does not require examination permission.

Immutable defaults accept only normalized-equivalent provider answers.
Mutable defaults are captured at physical connection creation; RESET/default
restores that capture, not a new provider answer. LOCAL, transactions and
savepoints use ordinary setting semantics. Same-physical pool reuse retains
overrides; replacement captures fresh defaults. Logical Reset/Dump/Restore
does not reset or serialize live settings or authorization.

These values do not activate physical WAL, replication slots/origins/workers,
receiver connections, feedback, replay delays, synchronous waiting, timeout
termination, restart or plugin-loading effects. Logical data and constraints
remain active. `DriverConfig.TrackCommitTimestamp` and its genuine native
commit-timestamp tracking remain unchanged.

## Full vacuum

`VACUUM FULL` performs a logical heap-incarnation rewrite under an actual
AccessExclusive relation lock, preserving values and logical table/index
identities. It compacts safely obsolete versions, preserves retained visibility
obligations and rebuilds attached indexes under restricted relation-owner
authority. Heap and index `pg_class.relfilenode` values identify current logical
incarnations; they do not name disk files. File shrinking, physical paths, pages
and WAL are external mechanisms, not native rewrite effects.

Actual superseded UPDATE versions remain in the existing immutable retained
header store while the canonical snapshot gate prohibits retirement. FULL
transfers that exact protected root, or removes its safely obsolete prefix on
quiescent work, without mutating old links, headers, end/XID facts or payloads.
Copied live plus retained-dead versions contribute to the class estimate and
native VERBOSE facts; cumulative DML/live/dead and ordinary vacuum history remain
unchanged. This physical-version storage is not a chain of FULL heap incarnations
and does not grant read-routing or publication authority.

Each target publishes atomically; cancellation/error before publication leaves
that target's heap/index/locator set unchanged, without retracting earlier
targets. FULL ANALYZE publishes each rewrite before analyzing that occurrence's
selected columns. Explicit-column ANALYZE preserves the modification counter;
no-list ANALYZE resets it after successful collection. FULL does not count as
ordinary VACUUM or reset its insert counter. Effective FULL false retains ordinary
VACUUM behavior. Snapshots acquired before or between alternating FULL/concurrent
materialized refreshes retain actual old visibility through later DML, without
predecessor heap chains. Genuine TRUNCATE preserves its distinct policy across
later FULL: old snapshots read the current incarnation through their original
birth frontier, never resurrecting pre-TRUNCATE rows. Nonconcurrent refresh,
destructive shape rewrites and database replacement/import remain fenced.
New stable reads resolve the current name and check current privileges before
selecting their already-owned rows. Valid rename/owner changes around FULL
preserve retained values only when object identity, actual row shape, View
definition, row type, table method and grounded family/equal boundary still match.
Equal-valued layout backing alone is not a structural change. Current SQL schema
and privilege admission remains independent; revoking SELECT yields ordinary
permission denial, not retained access. Already-captured queries and publication
keep their stricter defining-authority fences independently of this new binding.

`pg_catalog.pg_stat_progress_cluster` reports actual admitted FULL workers only.
Its nullable columns are `pid integer`, `datid oid`, `datname name`, `relid oid`,
`command text`, `phase text`, `cluster_index_relid oid`, followed by bigint
`heap_tuples_scanned`, `heap_tuples_written`, `heap_blks_total`,
`heap_blks_scanned`, `index_rebuild_count`. Native heap counters count completed
copy prefixes and rebuilt indexes; block counters and cluster index are zero.
Phases describe entered native work, including detached index rebuild before
the atomic swap. Authenticated-role/statistics-reader redaction follows ordinary
vacuum progress. Queued requests have no row; success, error, cancellation,
session end and database replacement remove actual progress. FULL never appears
as an ordinary vacuum-progress worker.

## VACUUM progress

`pg_catalog.pg_stat_progress_vacuum` is a read-only, unordered view of actual
admitted VACUUM work. Its 15 nullable columns, in order, are `pid integer`,
`datid oid`, `datname name`, `relid oid`, `phase text`, then bigint
`heap_blks_total`, `heap_blks_scanned`, `heap_blks_vacuumed`,
`index_vacuum_count`, `max_dead_tuple_bytes`, `dead_tuple_bytes`,
`num_dead_item_ids`, `indexes_total`, `indexes_processed`, and
`delay_time double precision`.

PID/database/relation identify the real worker and its current target, not the
observer. Superusers, inherited members of the worker's authenticated role, and
inherited `pg_read_all_stats` members see details. Other observers retain only
pid/datid/datname; all other twelve cells are typed NULL. Table privileges and
the worker's current SET ROLE alone do not grant visibility. Each execution,
including a held prepared SELECT, uses current observer privileges. Authorized
numeric fields are zero when not populated or inapplicable, never unknown NULL.

Native blocks are deterministic logical estimates, not PostgreSQL physical
pages: for first-capture version count N0, total is ceil(N0/128), fixed at scan
entry. Completed inspect/materialize prefixes use floor(prefix/128), except the
complete N0 prefix reports the total. Prefixes are capped at N0 and retain their
high-water values across real recaptures, including discarded detached work.
An empty extent reports zero; no materialization means zero vacuumed blocks.
Updates are batched at 128-version boundaries and flush the final prefix.
The current collection's exact retirement-eligible dead-version count is
`num_dead_item_ids`; `dead_tuple_bytes` estimates eight bytes per identifier,
and `max_dead_tuple_bytes` is eight times the current capture's version count.
Retirement-blocked versions do not enter that collection. Native `delay_time`
is always floating-point zero: there is no cost-delay scheduler or wall-time
substitution.

Phases follow actual native work: initializing, scanning heap, optional
vacuuming heap, optional vacuuming indexes, then performing final cleanup.
Materialization precedes index remapping; no synthetic phases are emitted.
Index gauges are zero outside an actual root-maintenance loop; inside it,
total counts only roots needing work and processed counts successful roots.
`index_vacuum_count` counts completed nonempty loops, not individual indexes,
including real freeze-only hash/BRIN work and completed recapture attempts.
Dead-item gauges reset when consumed or when a new collection starts; index
gauges reset on leaving index work. Only heap high-water estimates and completed
cycles are target-global monotone; phase/collection gauges may reset.

Rows start after admission and bound-storage checks, never during a pre-work
lock wait. They disappear on success, cancellation, failure, session end or
catalog replacement; late work cannot resurrect removed rows. Multi-target
commands expose their current target only. Retained results remain immutable;
progress is not persisted by Dump/Restore. Cancellation does not install a
candidate or record maintenance completion. INSERT/UPDATE/DELETE, direct or
prepared and even with a false predicate, reject with SQLSTATE55000 and the
standard non-automatically-updatable-view detail and matching trigger/rule hint.

## GSSAPI session monitoring

`pg_catalog.pg_stat_gssapi` is a read-only view with five nullable columns in
order: `pid integer`, `gss_authenticated boolean`, `principal text`,
`encrypted boolean`, and `credentials_delegated boolean`. Each authorized real
physical embedded client contributes its actual `pg_backend_pid()` identity,
three false flags and a NULL principal. Embedded sessions have performed no GSS
authentication, encryption or credential delegation. Turning `track_activities`
off does not remove a session or invent transport attributes.

The default PUBLIC SELECT grant permits querying the view, not inspecting every
peer. Superusers, inherited `pg_read_all_stats` members (including `pg_monitor`)
and roles inheriting the target's startup login identity can see its row.
Unauthorized peer rows are absent, never a visible PID with masked fields.
SET-only or ADMIN-only membership is insufficient; target SET ROLE does not
change the recorded login. Current observer privileges are rechecked for every
execution, including held prepared statements over transaction-cached membership.

Membership is captured once per transaction, independently of cumulative
`stats_fetch_consistency` and its snapshot timestamp. A cached capture may retain
a retired peer or omit a newcomer until `pg_stat_clear_snapshot()` or transaction
end. Already returned rows remain immutable. Closing a borrowed `sql.Conn` may
only return its physical connection to the idle pool; actual physical teardown
removes the backend from fresh observations. Native Reset/Restore preserve live
session identities and serialize no monitoring history. Use ORDER BY for any
required row order.

INSERT, UPDATE and DELETE reject with `55000`, the standard
non-automatically-updatable-view detail and matching trigger/rule hint, even
when no rows match. TRUNCATE and COPY FROM reject with `42809`.

## Physical base-backup progress

`pg_catalog.pg_stat_progress_basebackup` (also available unqualified on the
default path) is a read-only view with these nullable columns, in order:
`pid integer`, `phase text`, `backup_total bigint`, `backup_streamed bigint`,
`tablespaces_total bigint`, `tablespaces_streamed bigint`. It has PUBLIC SELECT
and genuinely returns zero rows: this engine has no physical `BASE_BACKUP`
WAL-sender workers. There is no all-NULL/zero placeholder and no row-order
promise. Ordinary SQL `BASE_BACKUP` rejects with syntax error 42601; it is a
replication-protocol command, not a logical SQL backup command. INSERT, UPDATE
and DELETE reject with 55000; TRUNCATE rejects with 42809.

Native logical `Dump` never publishes progress here, including while its output
writer is blocked, after completion, or after cancellation/failure. This view
adds no physical streaming, worker registry, estimates or approximated counters.
Its displayed PostgreSQL 18 definition describes the released physical view,
not an executable native backup worker or backing progress function.

For an actual PostgreSQL worker, superusers and roles with the privileges of
`pg_read_all_stats` or the worker's authenticated role can read its details.
Other observers retain its `pid`; the other five fields are NULL, not zero,
and the row is not removed. Native observers of every role see no rows because
there is no worker. Upstream phases are `initializing`, `waiting for checkpoint
to finish`, `estimating backup size`, `streaming database files`, `waiting for wal
archiving to finish`, and `transferring wal files`. Unknown `backup_total`, before
estimation or with `--no-estimate-size`, is NULL (the internal -1 is not exposed).
An estimate becomes available when file streaming starts and follows streamed
bytes if exceeded. `backup_streamed` counts file/WAL-transfer bytes and
`tablespaces_streamed` counts streamed tablespaces; zero is a real counter,
never an unknown/redacted sentinel. No native physical-work formula is used.


## Resource settings

The [44 resource settings](../internal/engine/settings/README.md)
share typed SHOW/current_setting, pg_settings and ordinary session actions.
All roles can read them. Postmaster and sighup settings reject individual changes
with55P02 before parsing, even with parameter SET permission:
`SET shared_buffers='bogus'` requires restart; `SET file_extend_method='write_zeros'`
cannot be changed now. RESET ALL skips these immutable settings.
max_stack_depth and temp_file_limit require effective superuser or inherited SET
permission; read-all-settings membership does not grant SET.

For mutable settings, `SET work_mem='1024kB'` yields SHOW/current_setting `1MB`,
pg_settings.setting `1024`, unit `kB`, source `session`. RESET/default restores the
physical session's captured default, without provider reentry. Transactions,
LOCAL, savepoints and peer isolation use the existing settings store. Returned
Rows remain snapshots; held statements observe current values and authority.

The native profile is explicitly simulated64-bit Linux/8kB blocks: the automatic
commit/subtransaction/transaction buffer counts are current/reset32 with boot0;
io_max_concurrency is64 with boot-1; max_stack_depth is2MB with boot100kB and a
simulated7680kB ceiling, independent of the host's stack limit. Native
max_prepared_transactions metadata is0; the PostgreSQL18.6 fixture is configured
to100. Actual native logical PREPARE TRANSACTION remains operative. The existing
max_parallel_workers_per_gather logical executor consumer is likewise preserved;
max_parallel_workers/max_worker_processes do not add a pool cap, and
parallel_leader_participation does not introduce executor policy.

Successful owned logical TEMP table data access captures temp_buffers once.
Creating/preparing a TEMP table, using TEMP sequences and failed foreign TEMP
attempts do not initialize it. After SET2048 and TEMP INSERT, explicit SET1024
fails22023; RESET still restores1024, explicit SET2048 still succeeds, and explicit
SET1024 still fails. This is a sticky initialized count, not a comparison against
the current setting. DEFAULT, NULL reset, RESET ALL and transaction/savepoint
restoration bypass that check. DROP/recreate, DISCARD TEMP, pool reuse and logical
Reset/Restore do not uninitialize it; a replacement physical session does.
**Physical page/cache initialization timing is not simulated.**

These values do not allocate memory, enforce spill/file/notify budgets, copy or
extend files, flush writes, prefetch, spawn AIO/autovacuum/background workers,
configure IPC/huge pages, tune byte stacks or enforce2PC capacity. SQL-routine
active-body safety remains separate. Settings are not physical-effect claims.
Logical Reset/Dump/Restore neither clear nor serialize live resource settings.

## WAL settings

The [40 WAL settings](../internal/engine/settings/README.md) expose
typed session configuration and exact catalog metadata to every role. The
seven mutable settings are `commit_delay`, `commit_siblings`,
`synchronous_commit`, `wal_compression`, `wal_init_zero`, `wal_recycle` and
`wal_skip_threshold`; the first, fourth, fifth and sixth require effective
superuser or parameter SET authority. Read-all-settings and ALTER SYSTEM do not
grant SET. The other 33 refuse live changes with PostgreSQL context errors,
including same values, DEFAULT, RESET and NULL `set_config`; grants cannot
unlock them. RESET ALL skips immutable settings and clears mutable overrides
even after their SET grant is revoked.

These are explicit setting-only physical simulations, not durability,
replication acknowledgements, commit delays, WAL generation/compression,
checkpoints, flushes, archive commands/libraries, restore/recovery or summary
workers. Logical data, constraints, transactions and ACLs remain active.
External startup relationships (archive command versus library and mutually
exclusive recovery targets) do not establish a native startup API; `wal_level`
starts as `logical` only through `DriverConfig.LogicalWAL`.

`CHECKPOINT` accepts no operands or options. Preparation has no physical effect
and defers authority checks to execution: the effective current user must be a
superuser or inherit privileges of `pg_checkpoint` (SET and ADMIN alone do not
grant execution). Active read-write and read-only transactions reach this check;
an already failed transaction instead reports `25P02`, after complete syntax
parsing. Authorized native execution reports `0A000`:
`CHECKPOINT physical WAL and fsync operations are unsupported in embedded mode`.
It never flushes data, publishes private writes, erases committed rows, returns
a successful completion tag, or increments physical checkpoint statistics.
The error follows ordinary transaction failure and savepoint recovery rules.

The initialized Linux profile presents `archive_command` as `(disabled)` with
empty boot/reset, and `wal_buffers` as 4MB/raw512 with boot -1 and reset512.
`checkpoint_flush_after` is 256kB/raw32 and `wal_summary_keep_time` is 10d/raw14400.
Compression `on` is canonical `pglz`; enum availability is a fixed configuration
profile, not host probing. No native sourcefile/sourceline is invented.
Session SET/LOCAL, rollback, savepoints and prepared authority rechecks use the
ordinary settings store. Providers capture typed defaults once; immutable
providers accept equivalent values only. Returning the same physical connection
retains overrides, replacement captures defaults, and logical Dump/Reset/Restore
never serializes or clears these session settings.

## Preset options

The [20 preset settings](../internal/engine/settings/README.md)
share the ordinary registry, SHOW/current_setting and typed `pg_settings`
projection. All roles can read them. Their context is `internal`: SET, SET
DEFAULT, RESET and `set_config` (including NULL reset and LOCAL) fail with
`55P02`, `parameter "name" cannot be changed`, before parsing the supplied
value or consulting SET privileges. RESET ALL skips them while resetting mutable
settings. Transaction/savepoint error and rollback semantics remain ordinary.

Native session-default providers cannot change a preset's effective value.
Equivalent normalized answers (such as `segment_size=1GB` or directory mode
`448`/`0700`) are accepted; differing parsed answers produce the ordinary
`stuntgres: default provider cannot change NAME` error. Invalid answers retain
their typed parse errors. This builtin-only restriction does not change custom
read-only provider defaults or the public provider API. Equivalent provider
answers retain native `source=client`; this is provider provenance, not a
PostgreSQL physical-startup facility. Without a provider, preset source is
`default`, including initialized UTF8 encoding and huge-pages `off`.

`server_version=18.0`, `server_version_num=180000` and startup ParameterStatus
agree with native's truthful 18.0-compatible embedded banner. The reference
fixture independently runs PostgreSQL 18.6 (180006); its vendor banner is not
native identity. Logical Reset/Dump/Restore neither serialize nor reset live
preset values, and restoring tables cannot allocate their simulated resources.

## Logical replication slots and decoding

The six create/drop/copy/advance families expose all nine PostgreSQL declarations
through ordinary typed SQL, including create defaults, copy overloads, NAME/PG_LSN
record fields and VOID drop results. Strict NULLs bypass internal replication
checks but not ordinary EXECUTE admission; FROM returns one NULL-fields row.
Non-NULL calls require the current effective actor's own superuser or REPLICATION
attribute, not inherited role membership. Physical creation rejects unavailable
WAL reservation with 0A000, so no physical slot exists.

Logical slots require `wal_level=logical` (`DriverConfig.LogicalWAL`); otherwise
create, copy and get/peek fail with 55000. Stock `test_decoding` is available
without CREATE EXTENSION. Output plugins are embedded composition providers, not
shared libraries; an allowed name without a provider still fails with 58P01.
The exact `output_plugin_libraries` allow-list remains authoritative. Creation
checks, in order, the name, temporary/failover, duplicates
(42710), `max_replication_slots` (53400), a transaction holding an XID (25001), the
allow-list (42501) and the plugin, then waits, cancellably and under
`lock_timeout`, for every transaction of the cluster holding an XID, prepared ones
included. Those transactions are never decoded; the returned position is the
slot's `confirmed_flush_lsn`. A failed or cancelled creation or copy leaves no
slot. Slot changes are not transactional: ROLLBACK does not undo them.

A slot decodes the committed changes of its own database's permanent user
tables: INSERT, UPDATE and DELETE from every route (prepared statements, COPY,
MERGE, conflict handling, triggers, rules, cascades, partition moves as DELETE
plus INSERT, CREATE TABLE AS rows), and TRUNCATE once with its logged relations
and CASCADE/RESTART IDENTITY. Temporary, unlogged, catalog and foreign relations
are not decoded; a transaction with only catalog writes decodes as an empty
transaction. Ordinary decoding excludes rolled-back statements, savepoints and
exception blocks. Streaming retains their genuine staging and child-abort
evidence, without exposing private tuples to ordinary readers. Old values follow
capture-time replica identity; relation, column and type names are historic.
`include-rewrites` selects actual transformed destination rows from destructive
SQL rewrites, not metadata-only ALTERs or a get-time table scan. Positions are
`pg_lsn` values on one cluster-wide event stream, not physical WAL
(`pg_current_wal_lsn` stays 0A000).

Get and peek check limits after complete records: ordinary transactions remain
whole, but a streaming call can stop after a complete block. NULL/zero limits
are unlimited. Successful eager materialization consumes even on early Rows
close; startup, callback, formatting and cancellation failures never confirm.
Get advances to the reached position, never backward; peek leaves it. A decoder holds its slot:
other get, peek, advance and drop calls fail with 55006 (`replication slot "%s"
is active for PID %d`); copy reads the source without acquiring it and creates a
non-two-phase, non-failover slot at the source's positions. A slot of another
database fails get/peek with 55000 but may be dropped. Advance clamps to the
stream end and rejects positions before the confirmed one (55000). Two-phase
slots decode prepared transactions at PREPARE and report COMMIT/ROLLBACK
PREPARED separately; other slots decode them at COMMIT PREPARED. Plugins with
stream callbacks can decode in-progress transactions according to the decoding
session's `logical_decoding_work_mem` and `debug_logical_replication_streaming`.
Every call has fresh reorder state reconstructed from restart; confirmed flush
gates new stream triggers, not historical queued rows. Stable peeks repeat,
while later commit-only or new-DML calls may replay the retained prefix
differently. Stock options control XIDs, timestamps, empty transactions, local
origins, rewrites, streaming and binary output, with exact startup diagnostics.

Temporary slots belong to their session: active for it and busy for others,
dropped when it ends and at any top-level error (an error caught inside the
session's own PL/pgSQL exception block is not one). Persistent slots outlive
connection pools within the Driver cluster; nothing survives process exit. A
database retains prefixes needed by lagging slots and open/prepared transactions,
including anchors preceding already-confirmed in-progress output.

Dump never serializes slots or positions. Reset and Restore replace a database's
contents, so they drop that database's slots and history atomically; an active
slot (decoding, or temporary) makes them fail with 55006 and nothing changes.

## Logical WAL messages and slot synchronization boundary

`pg_logical_emit_message(transactional boolean, prefix text, message text,
flush boolean DEFAULT false)` and its bytea-message overload return PG_LSN.
Named calls use `message`, not the manual's explanatory `content` label. The
transactional/flush flags are independent valid booleans; transactional true with
flush true is not an option conflict. All supplied expressions are analyzed and
evaluated before runtime strictness: a supplied NULL produces one typed PG_LSN
NULL, including in scalar FROM, while omitted flush means false. Zero-row
projections expose PG_LSN without physical demand. EXECUTE follows each overload's
ordinary mutable ACL (default PUBLIC); emission imposes no REPLICATION, slot,
plugin, prefix or WAL-level gate.

After those checks, embedded non-NULL emission rejects with 0A000:
`pg_logical_emit_message logical WAL publication is unsupported in embedded mode`.
It never publishes WAL, flushes a record or invents a successful LSN. Stock
PostgreSQL instead publishes the real message bytes and returns a genuine WAL
position; that disk-backed operation is not simulated by the logical engine.

`pg_sync_replication_slots()` has zero inputs and scalar VOID metadata. Ordinary
EXECUTE admission precedes its live current-role superuser/REPLICATION check;
membership alone does not confer the attribute. Unauthorized use reports 42501
`permission denied to use replication slots`, with detail
`Only roles with the REPLICATION attribute may use replication slots.`
Authorized embedded demand rejects with 0A000:
`pg_sync_replication_slots physical replication slot synchronization is unsupported in embedded mode`.
It creates no slots and never reports successful VOID synchronization. Stock
PostgreSQL checks its physical standby/configuration/provider state instead;
on the fixture primary it reports 55000
`replication slots can only be synchronized to a standby server`.
Prepared calls retain typed identity, not authority: role/attribute/ACL changes
are checked live. Logical Dump/Reset/Restore preserves named view recipes and
ordinary routine ACLs, never physical WAL or synchronized slots.

## Server file access boundary

The typed SQL surface includes `pg_ls_dir(text)` and
`pg_ls_dir(text, boolean, boolean)`, plus `pg_ls_logdir()`, `pg_ls_waldir()`,
`pg_ls_logicalmapdir()`, `pg_ls_logicalsnapdir()`, `pg_ls_replslotdir(text)`,
`pg_ls_summariesdir()` and `pg_ls_archive_statusdir()`. Record sources expose
`name TEXT`, `size INT8` and `modification TIMESTAMPTZ`; ordinary aliases and
ordinality preserve this metadata even for zero rows.

EXECUTE is an ordinary mutable procedure privilege: the dirname overloads start
owner-only and the seven record routines also grant `pg_monitor`. An admitted
strict NULL call yields zero rows, not a NULL row; denied NULL calls still fail
with `42501`. Dirname authorization canonicalizes Linux-style logical paths,
allows relative paths staying below the logical data root and component-contained
absolute data/log roots, and respects current inherited `pg_read_server_files`
privileges without treating that role as an EXECUTE grant.

Every authorized non-NULL physical request then fails with SQLSTATE `0A000` and
`<function_name> physical directory listing is unsupported in embedded mode`.
No host directory is inspected, including for superusers, `missing_ok=true` or
non-NULL slot names. Stock PostgreSQL instead operates on real server storage:
missing directories may fail or be tolerated by the selected function/flags,
ordinary files are not directories, and absent replication slots fail `42704`.
Those stock filesystem/slot outcomes are not simulated native directory state.
Native Dump/Restore preserves procedure ACL edits, not physical listings or
session settings.

The same typed boundary includes all four overloads each of `pg_read_file`
and `pg_read_binary_file`, both `pg_stat_file` overloads and both
`pg_ls_tmpdir` overloads. Read results are TEXT and BYTEA respectively; stat
exposes `size INT8`, four TIMESTAMPTZ fields (`access`, `modification`, `change`,
`creation`) and `isdir BOOL`. NULL stat in FROM yields one all-NULL row;
NULL tmpdir yields no rows with the listing shape above. Scalar read calls
with planning-constant NULL can erase before EXECUTE admission, even though
volatile; retained runtime calls, RECORD and SRF calls still require EXECUTE.
Prepared scalar NULL handling uses each imported typed parameter frame, not a
PostgreSQL cost-based custom/generic plan heuristic: repeated native NULL
executions still erase the call. Stock PostgreSQL can instead retain the
parameterized call in a generic plan and require EXECUTE even for NULL.

Read/stat seeds are owner-only; tmpdir additionally grants `pg_monitor`.
Path-role membership does not grant EXECUTE. Non-NULL read validation orders
negative explicit length, lexical path authorization, then excessive length
(above 1073741819). Every INT8 offset is a valid pure input. Tmpdir validates
the logical tablespace OID (default 1663), reporting `42704` for missing OIDs
before the physical boundary.

Authorized reads fail `0A000` with
`<function_name> physical file reading is unsupported in embedded mode`;
stat uses `pg_stat_file physical file metadata is unsupported in embedded mode`;
tmpdir uses `pg_ls_tmpdir physical directory listing is unsupported in embedded mode`.
Length zero and both `missing_ok` values still require physical access and
therefore reject, never returning invented empty content or missing-file NULL.
Stock PostgreSQL instead reads bytes, checks text encoding after reading and
returns actual file metadata. On-disk encoding validation is unreachable
natively; ordinary typed text/argument validation remains enforced. No host
files, timestamps, directory entries or physical state enter Dump/Restore.

## Pure WAL filename calculations

`pg_walfile_name(pg_lsn)` returns TEXT; `pg_walfile_name_offset(pg_lsn)` returns
a scalar RECORD with TEXT/INT4 fields, and `pg_split_walfile_name(text)` returns
NUMERIC/INT8 fields. They use immutable startup segment-size/timeline metadata,
not physical WAL access. Exact boundaries select the new segment with offset
zero. Strict NULL records expand in FROM to one all-NULL row. Native TEXT,
NUMERIC and scalar RECORD values scan as strings; INT4/INT8 scan as int64.
Prepared parameters infer the released pg_lsn/pg_lsn/text formals. Stored
consumer recipes replay against destination metadata through ordinary
Dump/Restore, with no serialized builtin state.

## Control-file information boundary

`pg_control_checkpoint()`, `pg_control_system()`, `pg_control_init()` and
`pg_control_recovery()` are zero-input scalar RECORD functions. Their PostgreSQL
18 OUT shapes flow through ordinary typed scalar, field, expansion and FROM
paths; `LIMIT 0` exposes metadata without reading physical state.
Computed members have unknown nullability. Unconstrained TEXT members report
`ColumnType.Length()` as `(1<<63-1, true)`; the other control-file output types
report `(0, false)`. None of these output types reports decimal precision/scale.
Native `ColumnType.ScanType()` follows the existing type codecs: XID is `[]byte`,
OID/INT4/INT8 are `int64`, TEXT/PG_LSN/RECORD are `string`, BOOL is `bool`, and
TIMESTAMPTZ is `time.Time`. These Go carriers do not change the SQL output types.

All four start with ordinary PUBLIC EXECUTE. Mutable routine ACLs are checked
live, including held prepared statements: revoked execution fails `42501`,
before an authorized physical demand fails `0A000` with
`<function_name> physical control-file access is unsupported in embedded mode`.
No cluster control file exists in the embedded engine, so no system identifier,
checkpoint LSN, recovery endpoint, initialization value or timestamp is invented.
Stock PostgreSQL instead reads its real cluster control file and returns a row.
Native Dump/Restore preserves stored view definitions and procedure ACL edits
through the existing logical catalog; stateless builtins need no separate
serialization, and no physical control-file state is dumped.

## External configuration and log signals

`pg_reload_conf()`, `pg_rotate_logfile()` and
`pg_log_backend_memory_contexts(integer)` are strict volatile scalar BOOL
functions, with released fixed identities and ordinary typed direct/prepared,
scalar FROM and nested expression paths. They initially have owner-only EXECUTE;
GRANT/REVOKE, PUBLIC and inherited membership use live routine ACL admission,
including held prepared statements. Owning a target session or membership in
`pg_signal_backend` does not itself grant EXECUTE.

Name/signature/coercion errors precede live EXECUTE checks. Constant NULL may
eliminate a strict call, even when execution is denied; a retained runtime-column
NULL first needs EXECUTE. Prepared imported NULL is likewise eliminable under
`plan_cache_mode=force_custom_plan`; `force_generic_plan` preserves invocation
demand and therefore checks EXECUTE before returning NULL. Preparation does not
request a physical operation or look up a PID.

For an authorized memory request, a nonpositive, absent, closed or terminal
session ID returns false and WARNING `01000`,
`PID <pid> is not a PostgreSQL server process`. Live sessions in every database
attached to the same cluster are recognized, irrespective of target role;
independent Drivers/clusters are invisible. IDs are session identities, not OS
process IDs. `client_min_messages=error` suppresses warning delivery, not false.
NULL emits no warning and performs no lookup. Unauthorized requests fail
`42501` without revealing whether the PID exists.

Authorized physical requests fail ERROR `0A000` with these native diagnostics:

- `pg_reload_conf configuration-file reload is unsupported in embedded mode`
- `pg_rotate_logfile log-file rotation is unsupported in embedded mode`
- `pg_log_backend_memory_contexts backend memory-context logging is unsupported in embedded mode`

The engine has no postmaster/configuration-file reload or logging-collector/file
lifecycle, or PostgreSQL memory-context logging mechanism. Calls neither signal
nor cancel sessions, reload settings, change `pg_conf_load_time()`, rotate files,
nor fabricate memory-context output. Caller-context cancellation remains separate.
Stock PostgreSQL instead sends real asynchronous requests: reload returns true
when its signal is sent, rotation with an inactive collector returns false and
warns, and live backend memory requests normally return true. Memory contexts
are never client output, even in stock PostgreSQL.

Native Dump/Restore preserves mutable routine ACL state, including raw NULL
(ordinary default PUBLIC EXECUTE) and explicit empty ACLs; historical
`pg_init_privs` remains the released owner-only seed. Requests are stateless and
have no dump representation. Errors retain ordinary transaction-abort/savepoint
semantics, without changing committed logical data.
Raw catalog ACL repair statements are accepted only inside native Restore, not
ordinary SQL catalog UPDATE; use normal GRANT/REVOKE for live ACL changes.




## Foreign data wrappers

Register a handler and validator implemented in Go, then create the SQL objects:

```go
d := stuntgres.NewDriver()
err := d.RegisterForeignDataWrapper(stuntgres.ForeignDataWrapperDefinition{
    HandlerName: stuntgres.ForeignFunctionName{Schema: "public", Name: "sql_source_handler"},
    Wrapper:     source, // a stuntgres.ForeignDataWrapper
})
// handle err
err = d.RegisterForeignValidator(stuntgres.ForeignValidatorDefinition{
    Name:     stuntgres.ForeignFunctionName{Schema: "public", Name: "sql_source_validator"},
    Validate: validate, // func(ctx, stuntgres.ForeignObjectKind, []stuntgres.ForeignOption) error
})
```

`CREATE FOREIGN DATA WRAPPER ... HANDLER sql_source_handler VALIDATOR
sql_source_validator` then binds these registrations; SQL options are passed to
the provider uninterpreted. See `reference/tables/fdw_reader_test.go` and
`fdw_writer_test.go` for complete in-process providers.

SQL-defined validators with inputs `(text[], oid)` can also be selected by
`VALIDATOR`. They execute in the current SQL statement; their non-NULL return
value is ignored, while NULL results or routine errors abort the definition or
option change together with transactional validator writes. This does not supply
a foreign handler: remote reads and writes still require a genuine compatible
registered provider.

Stock `CREATE EXTENSION file_fdw` needs no Driver registration. It installs the
handler, validator and wrapper, and validates the selected filename/program,
format, header, delimiter, quote, escape, null, encoding and column force options.
File/program authority follows the effective role's inherited privileges on
every validation, including retained prepared calls and table-option ALTER.
Configuration is persistent metadata: successful declaration does not read a
file or execute a command. Server filesystem/process execution is an external
mechanism; a demanded native scan returns `0A000`,
`file_fdw server filesystem and program execution are not supported by the embedded engine`.
No user mapping or synthetic data hides that boundary. The stock handler does
not support IMPORT FOREIGN SCHEMA. Native Dump/Restore preserves authentic
installed identities, renamed helpers/wrapper, owners and ordered foreign
metadata alongside local data, never foreign rows or live external handles.

Stock `CREATE EXTENSION postgres_fdw` installs authentic C declarations and
the wrapper. Declaration and option validation perform no connection I/O.
To access PostgreSQL, register a host-owned external SQL provider and call
`Driver.BindPostgresFDWExternalSQLProvider(name)` before the first connector.
Binding is Driver-local, immutable after connector creation, and independent
of SQL names/options or the opaque Driver DSN. A demanded operation without
its external transport returns an ordinary `ExternalSQLUnavailableError`.
Data modification requires a host connection that implements
`ExternalSQLParameterizedConnection`; a text-only transport remains usable
for reads.

`IMPORT FOREIGN SCHEMA` uses the caller's selected mapping to discover definitions
from the remote catalogs. It creates the selected foreign tables atomically in
the local schema, without reading or copying their rows. Server `USAGE` and
destination `CREATE` are checked locally; the mapped user's remote table rights
are checked when a scan reads the table.

Scans use presence-aware schema/table/column mappings, actual remote cursors and
the effective table-over-server fetch size. Each fetched batch is converted
before any row in it is returned. Local declared types govern input: BYTEA is
decoded once, local domain and type modifiers apply once, and local TEXT
preserves the remote text representation regardless of the remote type OID.
Local input failures retain the selected local column/table aliases (including
retained stored-query layouts) and original SQL diagnostic fields; they do not
acquire a synthetic remote query context.
NULL and non-NULL empty octets remain distinct. Remote initialization sets pg_catalog
search_path, GMT, ISO date format (preserving startup date order), postgres
interval format and extra_float_digits 3. Scans send mapped projections;
predicates and joins use local evaluation, including local collations.

The existing physical-session owner caches by database incarnation and selected
mapping identity. Exact mappings precede PUBLIC; PUBLIC callers share one remote
transaction through the existing FDW coordinator. `keep_connections=false`
closes at transaction settlement; otherwise healthy connections remain reusable.
Successful server/mapping changes invalidate the issuer at its private statement
boundary and peers at committed publication. Ordinary in-use invalidation defers
close until settlement. Replacement and physical session end instead cancel/join
all matching owned stock resources, including active entries already detached
from the reusable cache; later settlement cannot close the physical wire twice.
Other databases' resources survive selected-database replacement.

Non-superusers require explicit credentials and genuine host-reported password
use unless a superuser authorized `password_required=false`. Options alone do
not prove incoming SCRAM keys or delegated GSS credentials. Stock connection
errors project only attested host-establishment or genuine authentication
failures; arbitrary callback, context, Execute and Close errors remain ordinary.
Native controls preserve installed origins, options, ACLs and local data, with
canonical destination provider Name/Version requirements, never remote rows or
live connections. Dump output containing mapping credentials is sensitive.
Transport networking, TLS and supported remote server versions remain host
responsibilities; option admission does not install optional FDW callbacks.


### Host-owned external SQL

`Driver.RegisterExternalSQLProvider(ExternalSQLProviderDefinition{Name, Version,
Provider})` registers an actual host transport without opening it. Registrations
are Driver-local, reject invalid/typed-nil/duplicate definitions and freeze at the
first successful connector. Set `ForeignDataWrapperDefinition.ExternalProvider`
to bind a handler to that authentic registration. Missing bindings fail connector
initialization atomically with `*ExternalSQLUnavailableError`, an ordinary error
without SQLSTATE. SQL names/options cannot supply executable provider authority.

Only execution callbacks receive `ForeignRequest.ExternalSQL`; planning and
Describe receive nil. Its `Open(ctx, ExternalSQLConnectRequest)` requires the
supplied callback context or a derivative and the exact still-live operation.
Another physical session's callback context or a retained completed opener fails
before transport I/O. Trusted host code can explicitly delegate an original live
bearer context; this API is not a sandbox. Caller role/server/mapping identities
come from captured SQL authority, never callback-supplied identity fields.
Set `ConninfoPresent=true` for original remote `Conninfo`, including explicitly
empty text. Otherwise the request uses captured ordered server/mapping options.
Present conninfo and options are mutually exclusive; nonempty text without
presence is rejected. The host interprets transport parameters and authenticates;
opaque root Driver DSNs never become conninfo. Requests are sensitive.

`ExternalSQLConnection.Execute` materializes actual command/tuple results, owned
column names/OIDs/typmods/text formats and flat row-major `ExternalSQLCell` values.
NULL is independent of empty text; empty tuple results retain their descriptors.
`RowCount * len(Columns)` must equal cell count, including zero-width tuples.
`DateStyle` and `IntervalStyle` optionally convey the remote receiver's
ParameterStatus values at the first row of each tuple result. Do not guess
these values by examining the SQL or use a later status for an earlier result.
A result with no tuple, command tag, or affected rows denotes a PostgreSQL
EmptyQueryResponse, not a successful SQL command.
The provider transfers owned results/diagnostics; subsequent commands and Close
must not mutate them. Ordinary FDW import supplies native type coercion.
Alongside a terminal remote `*Error`, Execute may return owned results already
received, including rows from an interrupted final tuple. Dblink consumes that
prefix in protocol order; ordinary managed FDW Execute still returns no results
on error. Ordinary Go errors do not carry usable results.

The optional `ExternalSQLParameterizedConnection.ExecuteParams` binds one SQL
command with ordered text-format cells. SQL NULL and non-NULL empty text are
distinct; the endpoint infers parameter types. The host must not mutate or
retain the borrowed parameters. It returns owned results under the same
serialization, cancellation and diagnostic contract as `Execute`.
`Info` reports actual remote PID/user/database, registered provider version and
truthful credential evidence (`unknown` is allowed, not inferred from a password).

Stock connection inspection uses the PID captured by `Info`. A host may also
implement `ExternalSQLConnectionStatus.CheckClosed() (closed, known bool)`.
The optional callback must be an immediate, passive observation of transport
closure: no SQL, socket reads or writes, protocol consumption, or state changes.
The engine serializes it with connection commands and Close. A missing or
unsupported observation is SQL NULL, not proof of a healthy connection. A host
may also implement `ExternalSQLTransactionStatus.TransactionStatus() (status byte, known bool)`
to report the last genuine ReadyForQuery indicator (`'I'`, `'T'`, or `'E'`) at
drained command boundaries without transport I/O or mutation; absent or unknown
status returns `*ExternalSQLUnavailableError` for ownership-sensitive cursor
operations rather than assuming idle.

Cancel may run concurrently with Execute. Successful dispatch does not imply
cancellation: consume/join the original result and preserve its genuine error.
Remote logical diagnostic fields survive unchanged; stock SQL consumers may
apply their own projection. `ErrBadConn`/`ErrSkip` cannot trigger native replay.
Remote notifications carry their actual sender int4 PID and have a separate
consuming queue from native `Notification`/`WaitForNotification`.

Open publishes only after authentication and owner revalidation. A nonnil return
transfers cleanup even alongside an error. Commands serialize per connection;
Close cancels/joins active work, is sticky/idempotent and releases membership.
The physical session owns remaining handles. Its Close joins transaction/cursor
cleanup and then external resource cleanup outside runtime locks. Existing FDW
transaction/savepoint participants coordinate their actual remote transaction;
raw external BEGIN/COMMIT/ROLLBACK are not silently enlisted. No transport,
socket, result, listener or live PID is serialized by native controls.

The genuine pgconn-backed host fixture in `reference/fixture/external_sql_provider.go`
is shared by `reference/tables` and `reference/dblink`. It is test-only.
Production remains standard-library/module-only; libpq-compatible
network/TLS/authentication mechanics remain the host's responsibility.

#### Dblink

Installed dblink functions share the same Driver binding and physical-session
owner. A query without a connection argument uses the default handle. An
explicit argument first selects a named handle; otherwise it opens a temporary
connection from a foreign-server alias or conninfo. A temporary handle is
never published and closes before the call returns, including on error.
Canceling a persistent query requests cancellation on that transport and
drains the original command before admitting another. A recoverable
cancellation keeps the same endpoint session; failed transport does not
silently reconnect or replay the query. A lost session keeps its handle until
it is disconnected or replaced, and later queries on it fail.
`dblink_get_notify` drains the selected established handle through the bound
provider's notification API, preserving the endpoint sender PID, channel and
payload. It does not open a transport or consume local session notifications.
Execution consumes the available batch once; abandoning rows or rolling back the
local transaction does not requeue it.

Before constructing any connector, register a genuine `ExternalSQLProvider` and
call `Driver.BindDblinkExternalSQLProvider(name)` to select it for direct conninfo.
Binding rejects empty/unregistered names, a second binding and frozen registries;
registration/binding performs no Open. SQL options, foreign-server names and
opaque Driver DSNs cannot select or borrow an unbound provider. Foreign-server
aliases instead require their own authentic registered handler binding and use
the effective role's mapping before PUBLIC, with mapping lookup before USAGE.

The engine's bounded parser checks keyword quoting/backslash escapes, repeated
last-key-wins values and PostgreSQL URI percent encoding (literal `+` is not
form-space), without ambient resolution or network I/O. Original direct text,
including explicit empty text, reaches the selected host unchanged. Host support
for individual libpq options, service files, multi-host transport, sockets and TLS
is independent; unsupported transport is never replaced with embedded success.

Connections belong to the physical session: named names are case-sensitive,
empty names are valid, names clip at 63 UTF8-safe bytes, and the default connection
is excluded from the unordered named list (NULL when no names exist). Duplicate
names do not open again; failed default replacement preserves the old transport;
disconnect/replacement/physical teardown join actual close. Local transaction
rollback does not undo remote handle acquisition or enlist raw remote transactions.

Queries execute SQL on the authenticated endpoint. Their local declared record
determines column names and text input types, independently of remote column
names and OIDs. A remote SQL error supplies the SQLSTATE and message; the
optional `false` flag reports it as a NOTICE instead. The flag does not
suppress connection, caller admission or local row input failures.

`dblink_exec` uses the default connection when no target is supplied. With a
target, it first matches a named connection; otherwise it opens a connection
for the call and closes it on success or failure. The endpoint returns the
command status and controls its own transaction. A final row-producing result
is rejected. `fail_on_error=false` converts an endpoint SQL error to a notice
and the status `ERROR`; it does not suppress connection or caller admission
errors.

Normal restricted-role connect requires a nonempty password parsed from original
conninfo before Open, then actual `password`, `md5` or `scram-sha-256` evidence
afterward. Ambient/service/passfile secrets cannot satisfy the precheck; supplied
password over `none` or `unknown` authentication fails the postcheck and closes
the new backend without replacing the old default. Ordinary password SCRAM is
not delegated GSS or SCRAM pass-through; those capabilities are not supplied.
For restricted roles the credential precheck precedes duplicate admission;
for effective superusers a duplicate name precedes malformed conninfo diagnostics.
The password precheck is syntax-only: an explicit password with a nonnumeric
port still reaches duplicate admission. Numeric option validation follows that
admission for both role branches, without reparsing or retaining credentials.

Both `connect_u` overloads initially revoke PUBLIC EXECUTE; granting one does not
grant the other. SECURITY DEFINER uses the actual current owner and routine
configuration, not a bypass by spelling. Strict constant-NULL elimination can
avoid invocation/EXECUTE entirely; surviving runtime NULL/nonNULL calls still
require caller admission before strictness and owner entry. Held original SQL
can re-resolve a shadow after DDL invalidation; stored dependencies retain the
authentic installed identity. Prefer `options=-csearch_path=` for untrusted remote
databases.

Grant `connect_u` only to trusted roles: owner-authorized ambient host credentials
can expose the server account's remote identity.

Native controls preserve installed identities, owners/ACLs, symbolic stored
recipes and local committed data, not live names, PIDs, transactions or runtime
conninfo. Dump performs no transport operations and leaves source handles alive.
Every persistent dblink installation emits a canonical replay prerequisite:
bound sources require independently registered and explicitly bound matching
Name/Version on the destination; an explicit both-empty identity records an
unbound source without requiring a capability. Missing, malformed, duplicate or
incompatible prerequisites fail before publication. Editable replay SQL is not
an authenticated transport manifest.

Successful Reset/Restore detaches names/default/pending Opens in the affected
database's same physical Owner generation. After Engine/Session/Owner and
Replacement locks release, it cancels children, joins late-return cleanup and
closes detached handles before returning. FDW resources and existing TEMP/settings
contracts remain separate. Failed/canceled prepublication replacement preserves
live and pending resources. A postpublication cleanup error reports the published
outcome rather than rollback or retry.

`ExternalSQLConnectError{Err: cause}` is an explicit host attestation of genuine
transport establishment failure, with Error/Unwrap and no SQLSTATE. Only dblink
Open projects that marker or a genuine SQL response to `08001` / `could not
establish connection` with real Detail. Unmarked Go/context/I/O/callback errors
remain ordinary; Execute/Close are not connection-failure projection sites.
Externally variable address/port/FATAL-envelope Detail is a comparison boundary;
deterministic parser Detail and remaining logical diagnostic fields are exact.

### Registered foreign callbacks

- **Scans.** `ForeignDataWrapper` mirrors PostgreSQL's FDW callbacks
  (`GetForeignRelSize`, `GetForeignPaths`, `GetForeignPlan`, `BeginForeignScan`), and
  `ForeignScan` provides `IterateForeignScan`, `ReScanForeignScan` and
  `EndForeignScan`. A `ForeignRow` is `[]driver.Value` in the plan's attribute order
  (nil is NULL; the separate Boolean distinguishes a row from EOF). Keep returned
  buffers valid until the next callback. Base scan quals are rechecked locally.
  A non-nil `BeginForeignScan` result is always ended exactly once.
  
- **Join and upper paths.** Optional `ForeignJoinPathProvider` and
  `ForeignUpperPathProvider` discover alternatives for typed bound subtrees;
  `ForeignQueryScanProvider.BeginForeignQueryScan` executes a selected alternative
  using the same `ForeignScan` lifecycle and value codecs. Discovery receives
  copied occurrence, expression, type, collation and full output-slot metadata,
  not query text or a synthetic table. Slot IDs are distinct from base attribute
  numbers; hidden ordering and nonnull presence cells do not alter public metadata.
  Unrequested base attributes remain typed-NULL frame padding (`Unused`), never
  additional remote column reads. Required local recheck inputs are still read.
  Empty paths or absent interfaces retain local execution. Every advertised
  layout must match exactly and costs must be finite and nonnegative.
  `ForeignQueryCompatibility` promises exact expression/collation equivalence and
  a common statement-visible snapshot, including applicable read-your-writes.
  These are trusted per-request provider promises, not overrides of engine
  authority, mapping, volatility, RLS or identity barriers. Unsupported expressions
  and boundaries remain local; unsafe outer ON predicates cannot become
  post-join WHERE rechecks. A selected subtree is evaluated remotely exactly once.
  Errors after selection propagate without local retry. Discovery owns no handles;
  Begin resources join the existing statement/cursor owner, including nonnil
  scans returned with an error. Plans and `Private` data must be immutable and
  contain no live resources; neither is serialized by Dump.
- **Plain EXPLAIN.** Optional `ForeignExplainScanProvider` and
  `ForeignExplainModifyProvider` return ordered single-line `ForeignExplainProperty`
  values. Base scan requests carry the actual relation estimate, first least-total-cost
  path and immutable selected plan. For selected join/upper pushdown, `Query`
  carries an owned `ForeignExplainQueryPlan` with the genuine complete request and
  selected `Path.Plan`; base `Size`/`Path`/`Plan` are unused zero values. The
  embedded request anchors the first real source; all occurrences are in
  `Query.Request.Sources`. Composite costs are genuine, not invented base rows or
  width. Selection precedes replaced-child planning, exactly as in execution.
  Eligibility also preserves execution's contextual outer/invocation/identity
  barriers: an uncorrelated scalar subquery is not automatically a top-level
  pushdown candidate. Presence-only bound leaves retain an empty required
  projection (and composite Unused slots), not nil/full-column demand.
  Row-marked graphs negotiate the same effective mark, complete declared tuple
  and non-COPY identity before base planning, including zero-strength sibling
  COPY/REFERENCE marks. No refetch, recheck or remote tuple locking occurs.
  Modification requests carry the genuine operation/identity/plan.
  Effective `Verbose`/`Costs` options are forwarded.
  Missing interfaces omit properties, not ordinary planning. Prepare is
  metadata-only; execution plans without Begin, iteration, transaction enlistment
  or modification callbacks. Never format opaque private plans or mapping secrets.
- **ANALYZE.** Optional `ForeignAnalyzeProvider.AnalyzeForeignTable` negotiates
  capability with owned relation metadata and owner identity, but empty mapping
  fields and no transaction. It must not perform mapping-dependent I/O.
  Unsupported direct capability emits the ordinary warning without a mapping;
  inherited collection silently excludes that contributor but still traverses
  its descendants. Supported ForeignAnalyzeInfo supplies a nonnil sampler and
  finite nonnegative TotalPages allocation weight from provider-owned metadata.
  Zero means zero inherited allocation, not a default or inferred row count.
  Acquisition receives each table owner's exact-then-PUBLIC mapping, not the
  root owner's or MAINTAIN actor's. Direct ANALYZE still acquires at zero weight;
  inherited zero/rounded-zero visits need neither acquisition nor a mapping.
  Return at most the requested genuine sample rows in required-attribute order,
  plus finite nonnegative TotalRows, TotalDeadRows and TotalPages estimates.
  Returned pages are independent of negotiation weight. Close all external
  resources before returning, including on cancellation/error. No scan fallback,
  repeated rows or padding supplies absent samples. Supported direct targets
  import their genuine acquired rows once, finalize scalar facts, then build
  eligible noninherited ndistinct/dependencies/MCV/expression definitions from
  those same owned typed values. Each whole definition is accepted separately
  before final authority-checked canonical/Journal publication; no second sample
  or repeated expression evaluation supplies completion. Mixed inheritance uses
  one bounded proportionate native/foreign sample for scalar and eligible
  extended facts; full-native passes remain full captures. Both direct and mixed
  budgets include only eligible enabled scalar/object targets and the fixed100
  expression target. Disabled required scalar keys skip extended rebuilding with
  WARNING42P17 and retain compatible old payload. With no selected enabled scalar,
  all extended payload is retained, including expression summaries. Empty samples
  and zero returned population likewise retain direct extended payload.
  Counts/fractions describe actual accepted records; separate fractional
  population estimates are not heap
  counters. A completed local pass's existing-object maintenance/count/time
  survives later inherited failure, while all typed facts remain transactional
  and no unfinished inherited population publishes. Failed local collection or
  its authority gate preserves the prior local maintenance as well.
- **Writes.** Optional interfaces enable each command: `ForeignInserter`,
  `ForeignUpdater`, `ForeignDeleter`, `ForeignTruncater`, batching
  (`ForeignBatchSizer` + `ForeignBatchInserter`), and row identity for UPDATE/DELETE
  (`ForeignUpdateTargetProvider` + `ForeignIdentityScan`). Every writer must also
  implement `ForeignTransactionProvider` with statement and transaction rollback;
  savepoints need `ForeignTransactionSavepoints`. Commit is remote-first in
  enlistment order and local last: **not two-phase commit**, so a late failure can
  leave earlier remote commits in place.
- **Parallel scans.** Optional `ForeignParallelScanProvider`
  (`IsForeignScanParallelSafe`, `BeginForeignParallelScan(ctx, req, plan, max)`)
  returns a `ForeignParallelScan` that splits the scan into `PartitionCount()`
  disjoint, exhaustive partitions (count in `[1, max]`), each read through
  `BeginPartitionForeignScan`; `EndForeignParallelScan` ends the shared state.
  Only simple top-level eager SELECTs are eligible; partition `Iterate` calls run
  concurrently, everything else runs on the leader, and results stay eager.
- **Asynchronous scans.** Optional `ForeignAsyncScanProvider` checks the selected
  path with `IsForeignPathAsyncCapable`. When admitted under compatible UNION ALL
  arms, its scan must implement `ForeignAsyncScan.RequestForeignScan`, returning
  a `ForeignAsyncRequest`. `Ready` is a stable channel closed when one row,
  error or EOF is available; pending is not EOF. The leader calls `Complete`
  once after readiness and imports cells before `Close`; cells must remain stable
  until then. At most one request is outstanding per scan. `Cancel` is idempotent
  and nonblocking; `Close` is idempotent and joins all request work. A nonnil
  request returned with an error still transfers cleanup ownership. The engine
  cancels all outstanding requests before joining any, then Ends scans with an
  uncanceled cleanup context. At a successful finite FETCH/MOVE it settles and
  closes requests, retaining at most one imported source row per scan; the next
  motion uses its own admitted context. `enable_async_append` defaults on and is
  captured at statement/DECLARE admission. Provider options, including any
  `async_capable` policy, remain provider-owned. Absent/false capability uses the
  synchronous protocol; async admission does not also start parallel partitions.
  Expression subqueries and repeatedly opened correlated inputs use ordinary
  reusable scans; safe enclosing producers and top-level cursors remain eligible.
- **Import.** `ForeignSchemaImporter` implements genuine source discovery for
  `IMPORT FOREIGN SCHEMA`, returning owned `ForeignTableDefinition` values.
  `ForeignImportRequest.MappingPresent` distinguishes no user mapping from a
  selected zero-option mapping; `MappingOptions` is an owned copy selected for
  the current user before PUBLIC. The importer decides whether it requires a
  mapping and must reject absence before mapping-dependent I/O. This does not
  relax scan/write mapping admission. Import `Options` retain order and duplicates
  for provider policy. Prepare performs no discovery; execution constructs selected
  definitions sequentially in one private statement, publishing none on failure.
  Ordinary server USAGE, local-schema CREATE and handler metadata errors retain
  precedence. Execution consumes and unwinds the genuine handler factory before
  checking optional import support: simulated trusted-entry denial returns
  `42501`; an allowed factory without an importer returns `HV00P` naming the
  actual SQL wrapper, not its registered handler. Neither branch calls an
  importer or publishes definitions. Direct factory entry adds no SQL procedure
  EXECUTE requirement.
- **Contract.** Callbacks run outside engine locks, may run concurrently, and must
  use the context of each call. Never return `driver.ErrBadConn` or `driver.ErrSkip`
  (they are converted to ordinary errors). Native Dump includes user-mapping
  options, including credentials: protect dump output.

### Foreign row marks and actual locks

Foreign row locking is a provider capability, not a lock on a synthetic local
heap row. The optional `ForeignRowMarkProvider.GetForeignRowMarkType` selects a
`ForeignRowMarkPlan{Type, Identity}` for each relevant foreign occurrence:

| Selected type | Meaning |
| --- | --- |
| `ForeignRowMarkCopy` (default without the optional interface) | Retain the captured tuple for local concurrent-update rechecks; **no remote lock is promised**. This is a row-mark strategy, unrelated to SQL `COPY`. |
| `ForeignRowMarkReference` | Capture an opaque identity and refetch without locking when local concurrent-update rechecking needs that occurrence. |
| `ForeignRowMarkKeyShare`, `ForeignRowMarkShare`, `ForeignRowMarkNoKeyUpdate`, `ForeignRowMarkUpdate` | Refetch and acquire the corresponding genuine provider row lock in the enlisted transaction. |

`ForeignRowMarkRequest` embeds `ForeignRequest` and carries SQL `Strength`
(`ForeignLockNone`, `ForeignLockKeyShare`, `ForeignLockShare`,
`ForeignLockNoKeyUpdate`, `ForeignLockUpdate`) separately from the selected mark
strategy. `WaitPolicy` is `ForeignLockBlock`, `ForeignLockNoWait` or
`ForeignLockSkipLocked`. Unlocked sibling occurrences can be needed for a join
recheck; `ForeignLockNone` must not be turned into a locking mark. Selection is
resource-free. REFERENCE and locking marks require a valid `Identity` descriptor,
`ForeignIdentityScan` and `ForeignRowRefetcher`; actual locking additionally
requires `ForeignTransactionProvider` with truthful rollback capabilities.
SELECT locking does not require UPDATE/DELETE callbacks. Missing required
capabilities fail with `0A000`, rather than inventing local remote locks.

The execution-only `ForeignRequest.RowMark` carries the selected descriptor.
`ForeignRowRefetcher.RefetchForeignRow(ctx, req, identity)` receives the original
`ForeignRowIdentity` and the same `req.Transaction` used by the scan. Its
`ForeignRefetchResult` contains a full declared `Row` plus separate `Present`
and `Updated` flags. `Present=false` means missing, no longer identifiable, or
skipped because of a lock conflict; a present empty or all-NULL tuple is not
absence. An error vetoes every returned field. `Updated=true` requests
requalification against the replacement tuple; an uncertain version comparison
must conservatively return true. The normal codecs, typmods and domains still
apply. Optional `ForeignScanRechecker.RecheckForeignScan` can reject that actual
tuple or return an error; it supplements, never replaces, local WHERE, join,
projection and row-security rechecks.

Identity is separate from visible result columns and must identify the original
logical row throughout the execution, not a replacement that recycled a mutable
key. Providers must retain enough genuine source identity/version information to
detect intervening changes. A mutable key alone is insufficient. Identity cells
must satisfy the declared arity and driver-value/comparability contract; byte
cells are copied by the engine. Keep returned row/identity buffers valid until
the next callback. Scan close or rescan must not invalidate already captured
identities. Prepared statements retain no live identities, scans or transaction
handles, and expose no hidden identity columns. Identity-dependent scans use the
serial scan path; join/upper pushdown, async and parallel capabilities do not
bypass this boundary.

### Foreign transaction characteristics and lifetime

Execution requests carry
`Characteristics *ForeignTransactionCharacteristics{Isolation, ReadOnly,
Deferrable}` captured from the sole local transaction owner. Planning requests
have no live transaction or characteristics. `Isolation` is the resolved local
string (`read uncommitted`, `read committed`, `repeatable read`, `serializable`),
not a claim that the source uses that exact isolation. Providers must explicitly
apply or reject the requested access/deferrability characteristics and document
their remote isolation policy. Later statements reuse the enlisted participant;
they do not silently start or reconfigure another remote transaction.

For PostgreSQL's `postgres_fdw`, the source transaction uses REPEATABLE READ
unless the local transaction is SERIALIZABLE. It does not propagate local READ
ONLY or DEFERRABLE: those source characteristics follow source/session defaults
(both off in the reference fixture). The native SQL fixture deliberately applies
owner ReadOnly through transaction options and Deferrable through actual SQL;
this is not postgres_fdw parity. Its separate late-locking policy can support
READ COMMITTED refetch: a concurrent change can then produce a replacement tuple
that no longer qualifies, rather than a successful stale row.
Under a repeatable source snapshot, concurrent changes can instead raise
serialization failure (`40001`). Do not infer source isolation merely from the
local setting or callback request.

PostgreSQL 18 `postgres_fdw` locks early and can use stronger source modes:
KEY SHARE becomes SHARE and NO KEY UPDATE becomes UPDATE. It does not propagate
NOWAIT or SKIP LOCKED to source SQL, so those clauses can still wait on the
source. A native late-locking provider honoring `ForeignLockNoWait` can return
`55P03` immediately, and `ForeignLockSkipLocked` can omit just the conflicting
row. These are distinct provider policies, not interchangeable expected results.
See PostgreSQL's [FDW row locking](https://www.postgresql.org/docs/18/fdw-row-locking.html)
and [postgres_fdw transaction management](https://www.postgresql.org/docs/18/postgres-fdw.html#POSTGRES-FDW-TRANSACTION-MANAGEMENT).

In an explicit transaction, closing `Rows`, a prepared statement or a foreign
scan does **not** release source locks. Successful `EndStatement(true)` releases
the statement savepoint, not its locks: they survive later reads until actual
COMMIT/ROLLBACK. An implicit eager query settles its transaction at statement
completion; retaining its buffered `Rows` does not retain implicit locks.
Savepoint rollback releases the genuine source suffix according to the provider's
transaction implementation; earlier successful effects/locks remain owned until
their enclosing transaction ends.

Stock `postgres_fdw` settles transactions and subtransactions in parallel
across independent connections whose servers opt in. The server options
`parallel_commit` and `parallel_abort` are independent and default to false.
Commit and savepoint release use the commit option; rollback, including
discarding a rolled-back subtransaction's mark, uses the abort option.
Commands on any one connection remain serial. The owner waits for every
started command before returning or starting fallback cleanup. Registered GO
wrappers keep serial callbacks and do not inherit these options.

Stock settlement requires the matching command tag from the remote
PostgreSQL result. A missing or unexpected tag does not confirm the command,
and an unconfirmed transition makes the connection ineligible for reuse.
Even confirmed transaction completion retains the connection only if its
server permits `keep_connections` and the connection was not invalidated.

Stock connection inspection and disconnect operate on the current physical
session's own retained handles, not a Driver, pool or role-wide cache. Inspection
neither opens a connection nor repairs one. Catalog invalidation and transport
closure are independent: an invalidated enlisted handle remains visible until
settlement, and a closed remote endpoint can still have a retained local handle.
Disconnect removes idle matching handles; it warns and leaves enlisted ones
untouched.

If an enlisted stock connection is discarded before transaction settlement,
`ROLLBACK TO` can still restore local state, but the affected mapping cannot be
used again in that transaction and COMMIT cannot publish local changes. Both
report `08000` (`connection to server "NAME" cannot be used due to abort cleanup
failure`). The operation that lost the connection still reports its original
error. Only a new transaction can open a replacement for that mapping.

Blocked operations use the current call's context. Scan termination and
transaction rollback use cancellation-detached cleanup so cancellation cannot
abandon locks. Refetch, recheck, conversion, projection or terminal callback
failure prevents a successful result/count and rolls back the statement suffix;
the explicit owner's ordinary abort policy still applies. SQL-origin errors
preserve their diagnostic fields, while ordinary Go context/I/O errors remain
ordinary errors. No automatic retry or conversion of errors to missing rows is
performed.

`PREPARE TRANSACTION` after stock participation fails with `0A000`,
`cannot PREPARE a transaction that has operated on postgres_fdw foreign tables`.
For other foreign participants the message is
`cannot PREPARE a transaction that has operated on foreign tables`.
No remote prepare or prepared GID is published. This is not distributed
commit: a confirmed remote commit cannot be undone if another provider or
local publication fails. A failed remote commit can have unknown outcome and
is never retried or compensated.

Logical Dump/Restore persists foreign declarations/options and stored SQL locking
clauses, never live identities, tuple buffers, scans, transactions or locks.
Dump does not release the source owner's locks. A destination needs compatible
registered providers, and subsequent execution acquires a fresh participant and
real locks there; restoring metadata cannot transfer lock ownership.

## Index state

`stuntgres.InspectIndex(ctx, db, schema, name)` reports an index's publication
state as `IndexState{Ready, Valid, Live, WaitingForOlderSnapshots,
WaitingForWriters}`, for observing the phases of concurrent index builds. Ready
permits write maintenance, Valid permits query use and Live permits use at all.
It needs the unwrapped native pool and exact (unquoted, case-sensitive)
names; missing objects return ordinary `stuntgres:` errors.
