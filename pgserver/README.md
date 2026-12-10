# pgserver

An importable, standard-library-only PostgreSQL wire server. It serves either one
logical cluster with SQL role authentication or independent userfile databases.
For command-line flags, configuration precedence, password administration,
PID/daemon/signals and on-disk log records see [cmd/stuntgres](../cmd/stuntgres/README.md).

## API

```go
srv, err := pgserver.Start(ctx, pgserver.Config{
    Accounts: []pgserver.Account{{
        Username: "app", Password: "secret", Databases: []string{"app"},
    }},
})
if err != nil { return err }
defer srv.Close()
// Use srv.DialFunc() with pgx/pgconn, or choose Listen: "127.0.0.1:0".
// Shutdown's context bounds this caller's wait, not finalization ownership.
return srv.Shutdown(cleanupCtx)
```

`Start(ctx, Config) (*Server, error)` is exactly `Open` -> `Prepare` -> method
`Start`. `Open(ctx, Config)` opens logging only and snapshots configuration,
including account/grant/reference slices and the optional cluster configuration.
`Prepare()` validates and builds the selected mode and drops its owned copy of
the bootstrap or account plaintext; it does not listen. `(*Server).Start()`
binds all configured listeners, writes warnings and `server started`, then
admits connections. The CLI registers signals between Open and Prepare and
acquires PID ownership between Prepare and Start.
`Log(ctx, slog.Level, message, args...) error` preserves required operational-write
errors for that process boundary and for embedded callers.

Startup stages are sequential and execute once. Invalid/repeated transitions
return ordinary Go errors. Close every returned staged handle. Startup failures
close partial transports/files, retain their error and never publish a final dump
or `server stopped`; no goroutine starts before successful method Start.

### Configuration and ownership

- `Listen`: empty means **no TCP socket**; a literal `127.0.0.1:0` gets an
  ephemeral TCP port. `DialFunc` is available independently of listeners.
- With nil `Cluster`, `UserFile` and non-nil `Accounts` are mutually exclusive.
  Nil or empty accounts are valid and admit no network identities. `Account` has
  `Username`, plaintext `Password`, and database grant slice `Databases`.
  Prepare validates and hashes once through the shared PBKDF2 owner, then drops
  its retained plaintext copy. Userfile validation and unknown-user verification
  belong to the shared `internal/serverauth` owner.
- In userfile mode each served database owns a fresh engine and independent
  catalog and roles. An admitted account is a database-local `SUPERUSER LOGIN`;
  SQL-created roles do not become network accounts. Neither mode accepts an
  existing Driver or engine.
- `DumpDir` selects native, atomic timestamped SQL publications; `Restore` requires
  it and selects each database's newest dump, never falling back on corrupt data
  or missing owners. Dumps are 0600; directories are created 0700.
- `LogWriter` receives operational/SQL JSONL; nil is quiet `io.Discard`. `LogDir`
  opens append-only 0600 `server.log`/`error.log` in a 0700 directory, optionally
  mirrored to LogWriter. No default stdout, global logger or process state changes.
- `Verbose` admits DEBUG records. `QueryLog` enables exact command-cycle
  capture; it requires LogDir or `QueryLogWriter`. QueryLogWriter without QueryLog,
  or combined with LogDir, is an error. Directory `query.log` never mirrors to
  LogWriter. Caller writers are never closed; only server-opened files are owned.
  Shared non-thread-safe writers across separate Servers need caller synchronization.
- Cluster mode redacts role-password statements from server diagnostics and
  query logs. Authentication does not appear in command-cycle captures.
- `References` uses repeatable `DB=postgres[ql]://...` declarations, requires
  QueryLog, and must name served databases. The shared parser preserves duplicate
  rejection/redaction and libpq passfile precedence. There is no eager reference
  connection. `ReferenceTimeout` zero means 30s; negative is rejected (the CLI
  separately rejects explicit `0s`). Reference records use the CLI query-log
  contract, comparisons and failure behavior.
- Userfile authentication uses cleartext passwords. Neither mode supports
  inbound TLS. Use loopback or a protected network; non-loopback TCP logs a warning.

### Cluster configuration

Set `Config.Cluster` to a non-nil `*ClusterConfig` to serve one logical cluster.
`UserFile`, non-nil `Accounts`, `DumpDir`, `Restore` and legacy `References`
cannot be combined with it. With an empty `Cluster.DataDir`, the cluster is
ephemeral. Otherwise the server restores its saved state before listening or
initializes an empty directory using the bootstrap settings. Give each running
server exclusive ownership of its state directory for its full lifetime.

- `BootstrapUser` (default `postgres`) is the bootstrap superuser;
  `BootstrapPassword` (default no password) supplies its initial verifier.
  A fresh cluster has a `postgres` database; `BootstrapDatabase` optionally
  adds another database owned by the bootstrap user. Each connection uses
  the selected logical database, with the login name as the default. SQL-created
  databases and SQL roles participate in ordinary admission, including `LOGIN`
  and database privileges. Password methods use stored role verifiers and
  password expiration.
- `HBA []HBARule` applies the first matching rule without fallthrough on failed
  authentication. Each `HBARule` has `Type`, `Address` and `Method`. Use `local`
  with an empty address for Unix, or `host` with `all` or an IPv4/IPv6 CIDR for
  TCP. Methods are `trust`, `password`, `md5`, `scram-sha-256` and Linux-only
  `peer` on Unix (`local`), requiring an exact OS username match. Nil HBA
  selects SCRAM on both transports; an explicit empty slice denies all.
  A `DialFunc` pipe is neither TCP nor Unix: only `host all` rules using a
  password method can match it.
- `Settings []string` supplies ordered startup `name=value` settings; the
  last assignment wins. `FileSettings` supplies lower-priority assignments
  with source file and line information. `Reload` takes a complete replacement
  set of file settings and applies values that can change while running.
  `SocketDir` adds a Unix listener in an existing filesystem directory.
  An explicit `unix_socket_directories` setting can supply that directory or
  must agree with `SocketDir`. Outside Postgres mode, a nonempty `Listen`
  with its port omitted uses the effective cluster port; a fixed TCP port
  supplies that setting and cannot conflict with an explicit one. `Listen`
  with port `0` chooses the TCP port independently. Unix filenames use the
  effective cluster port (default 5432); the server owns and cleans up its
  `.s.PGSQL.<port>` socket and lock, not the directory. `listen_addresses`
  changes SQL settings, not the selection of TCP interfaces.
  With `Config.Postgres` (which requires a cluster), startup settings select
  listeners instead of `Listen`. `listen_addresses` is a comma-separated
  list of host names, IP addresses, or `*`; an empty value disables TCP.
  The server binds each distinct address it can use, trying IPv4 and IPv6
  separately for `*`. A nonempty TCP list must yield at least one listener.
  Socket publication needs a filesystem that supports hard links to Unix
  sockets and, on Linux, `/proc/self/fd`. On other supported Unix systems the
  directory must be owned by the server's effective user or root; directories
  writable by group or others must have the sticky bit.
  Stale recovery is limited to this server's lock format; it leaves foreign
  lock records and their sockets untouched.
- `Reference` is one `postgres[ql]://` URL with no database path. Each connection
  goes to the same-named reference database using the URL user and credentials,
  with password-file lookup when the URL has no password. This uses the same
  QueryLog, reference timeout and comparison contract as legacy `References`.

### Connections and cancellation

`Addrs() []net.Addr` returns a defensive snapshot of actual bound addresses,
TCP first. `Addr() net.Addr` returns the first TCP address, or nil without TCP;
`UnixAddr() net.Addr` returns the Unix listener address, or nil without Unix.
The addresses remain readable after shutdown, as does `ListenWarnings() []string`,
which returns a defensive snapshot of partial TCP binding diagnostics in Postgres
mode. `DSN(user, password, database)
(string, error)` constructs an escaped PostgreSQL URL for the first TCP address
with `sslmode=disable`; it errors without a bound TCP address. Passwords
for DSN construction are explicit, never retained.

`DialFunc() func(context.Context, string, string) (net.Conn, error)` creates an
owned in-memory pipe and uses the same dispatcher as network clients. It ignores
**all** supplied network/address strings, including pgconn's second CancelRequest
dial using `pipe,pipe`. The returned connection retains its real pipe addresses;
its lifetime after success is not tied to the dialing context. A canceled dial
or closed admission cannot leave an untracked endpoint/client.

For pgx/pgconn use ParseConfig with a numeric `127.0.0.1` host and
`sslmode=disable`, set `DialFunc = srv.DialFunc()`, then ConnectConfig. pgxpool uses
`poolCfg.ConnConfig.DialFunc` and NewWithConfig. DNS resolution precedes DialFunc;
a fictional host is not a DNS bypass. Alternatively start ephemeral TCP and pass
srv.DSN to pgx.Connect or lib/pq. See [embedded recipes](../docs/GRIND.md#embedded-mode).

Each Server has its own accounts, engines, log owner, IDs and backend registry.
Independent Servers may both allocate PID2; cancellation PID+secret cannot cross
instances. Cancellation is the real protocol request on a second connection,
not context/SQL emulation. Owned pipe-close notifications observe disconnect even
when the two-buffer reader is backpressured, without consuming protocol bytes.

### Persistence and termination

- `Dump(ctx) error` synchronously reports its serialized cycle's result. Without
  DumpDir it is a no-op while running. Cancellation bounds queued admission,
  waiting and active engine work; buffered results cannot strand abandoned callers.
  A publication failure is logged, but only required-log/core failure is fatal.
- `Shutdown(ctx) error` closes admission immediately, cancels every current command
  before any session rollback, joins transports/sessions, publishes configured
  state, emits `server stopped`, and closes owned logs. In Postgres mode it uses
  `PostgresFast`; other modes retain fast cancellation/rollback without a
  PostgreSQL shutdown response. A timed-out caller can wait again; required cleanup
  uses an independent context. Parent cancellation and core/accept/log failures
  trigger the same owned finalization path.
- In Postgres mode, `PostgresShutdown(ctx, mode)` can escalate from
  `PostgresSmart` to `PostgresFast` to `PostgresImmediate`. Smart keeps admitted
  sessions usable until they disconnect. While draining, new startups receive
  `57P03`; CancelRequest still works. Fast cancels all current commands, then
  terminates sessions with FATAL `57P01` on writable connections. Smart and fast
  save configured cluster state after cleanup. Immediate closes transports and
  skips or cancels that save if publication has not been selected; otherwise it
  joins the already-selected publication.
  `ctx` bounds the caller's wait, not cleanup.
- `Close() error` is immediate abort: cancel commands/sockets and active persistence,
  skip an unstarted final dump, join all ownership and close logs. It may supersede
  incomplete Shutdown; already atomically published files are not undone. Abort
  emits no new stopped record. Close after completed Shutdown is harmless.
  The graceful stopped record is selected atomically after persistence; Close
  arriving after that selection joins the already-committed graceful finalization.
- `Done() <-chan struct{}` closes exactly once after finalization and owned closure.
  `Err() error` is nil until completion, then the stable joined failure result.
  Healthy Shutdown/Close and normal parent cancellation are not error causes.
  Actual I/O/cleanup failures remain visible; calls after log closure return
  `os.ErrClosed`. Caller I/O callbacks must eventually return: Go cannot terminate
  an arbitrary blocked writer.

## Ownership and lock order

The public lifecycle mutex owns stages, terminal selection, the dump request queue,
active dump cancellation and stable completion publication. One lifecycle worker
serializes explicit dumps and terminal finalization; it does not hold that mutex
over engine work, hashing, file/network/log I/O or user callbacks.

Private `server.mu` owns physical clients, authenticated backend registrations,
identity allocation and the admission gates. During smart drain, registration is
fenced while the acceptors still process startup rejections and CancelRequest.
The physical gate then fences every `workers.Add` before joining all acceptors
and workers. Lifecycle may acquire `server.mu` to select a fence; the core
never acquires the lifecycle mutex. Command registration and cancellation take
the per-command `CommandSlot` leaf mutex under `server.mu`. Only context
cancellation runs under the slot mutex, with no engine or socket work.
Completion belongs to the serial owner and runs exactly once before the next
command. Fast fences new commands and cancels all current slots before invoking
native session termination without state locks. Release state locks before
reference cancellation or other socket work.

The log mutex serializes complete records across operational/SQL/query sinks and
owned file closure. It is a leaf relative to lifecycle/core/reference state locks:
no state lock is held when invoking a writer. The reference-forwarder mutex is a
leaf with no I/O/logging/other lock under it. Client finish joins reader, passive
watcher, end watcher, reference reader and native session cleanup; the public owner
also joins accept, parent/core watcher and lifecycle completion before Done.

## Protocol and execution boundaries

- Protocol 3.0, 3.1 and 3.2 share one session authority; newer 3.x minors
  negotiate 3.2. Cancel keys are opaque and instance-local; cancellation targets
  an active command, never a later one.
- One physical dispatcher owns serialized output; Session owns
  normal/extended/COPY/recovery state. The reader has bounded reusable buffering;
  announced message lengths never cause body-sized allocations.
- See the [pgsession contract](../internal/pgsession/README.md) for command-local
  operations, COPY/notification timing, encoding authority and retained SQL context.
- CancelRequest and SQL cancellation share the engine's cancellation cause.
  Physical termination independently wakes frontend/COPY waits before lease
  cleanup. Only the serial writer emits terminal frames; partial/failed writes
  remain terminal and are never retried or followed by fabricated output.
  A published writable protocol failure interrupts active output and requests
  canonical native end, including held COPY decoding. The serial writer retains
  the published primary independently of that cleanup. Every terminal
  attempt is latched before deadline installation, logging or frame output and
  uses the existing bounded write budget; failed attempts are never repeated.
- Dual-backend forwarding has one dispatcher-owned write side and one reference
  reader per connection. Failures close the reference so late responses cannot
  be attributed to a later cycle.
- Monitoring records an accepted disconnect cause before generic cleanup.
  Decoded normal termination and protocol decisions take precedence over
  provisional transport observations; output failure cannot overwrite an
  already accepted fatal/administrative cause.

Database admission and monitoring use the connection's selected logical database
in cluster mode. In userfile mode, each database has its own engine and roles.

## Testing

Follow [docs/TESTING.md](../docs/TESTING.md). Private byte/codec/log/persistence,
startup/transport and lifecycle ownership units live here. Public native-client
SQL/lifecycle observations are dual-mode tests in
[reference/sessions](../reference/sessions/README.md).

Reusable selectors: `RUN='^TestServer'` for wire/adapter units and
`RUN='^TestEmbeddedServer'` for embedded configuration/lifecycle units. Use
`RACE=1` for lifecycle and pipe ownership. Public embedded-client scenarios use
the dual-mode `RUN='^TestReferenceEmbeddedServer'` family.
