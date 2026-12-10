# cmd/stuntgres

The thin command/process adapter for [pgserver](../../pgserver/README.md).
It owns option resolution, PID/daemon/readiness controls, lifecycle signals and
terminal password prompts; pgserver owns the wire engine and its lifecycle.

## Operation

Commands (`./stuntgres --help` lists every option and long alias):

```sh
stuntgres serve|start [-l ADDR] [-d DUMPDIR] [-L LOGDIR] -u USERFILE [-p PIDFILE] [-r] [-v] [-b] [-q]
                      [--reference DB=URL]... [--reference-timeout DURATION]
stuntgres serve|start --cluster [-l ADDR] [-L LOGDIR] [-p PIDFILE] [-v] [-b] [-q]
                      [--bootstrap-user USER] [--bootstrap-password PASSWORD]
                      [--bootstrap-database DB] [--socket-dir DIR]
                      [--hba RULE]... [-c NAME=VALUE]... [--reference-cluster URL]
                      [--reference-timeout DURATION]
stuntgres postgres [-D DATADIR] [-c NAME=VALUE]... [--NAME=VALUE]... [-p PORT] [-h ADDRESSES] [-k SOCKDIR]
stuntgres dump|stop [-p PIDFILE]
stuntgres passwd -u USERFILE [--databases DB1,DB2] USER
```

- **Configuration.** Each option resolves from its flag, then the
  `STUNTGRES_<OPTION>` environment variable (uppercase with dashes changed to
  underscores; empty values are ignored), then `--config FILE`, then its
  default. YAML, TOML and JSON files use long flag names as keys, including
  `setting` for `-c`. Use arrays of strings for repeated options. `STUNTGRES_HBA`
  carries one entire rule; `STUNTGRES_SETTING` and `STUNTGRES_REFERENCE` are
  whitespace-separated. Use flags or config arrays for settings that contain
  spaces and to supply multiple HBA rules. Relative filesystem flags resolve
  against the invocation directory. Unknown keys and malformed booleans are
  errors; commands may share one config file and read only their own keys.
  `--databases` is flag-only. `start` reconstructs resolved flags without
  rereading the config file in the daemon. The resolved bootstrap password and
  cluster reference URL are passed only in the daemon's environment, not argv.

- **Userfile accounts.** `passwd` prompts twice without echo. New accounts require
  `--databases`; omitting it keeps an existing account's grants. Changes apply
  after restart. The userfile stores PBKDF2-SHA256 verifiers (600000 iterations,
  16-byte salt, 32-byte key). On Unix it must belong to the serving user with no
  group/other access (normally 0600); on Windows its DACL may grant only the
  serving user, SYSTEM and local Administrators. Each permitted account is a
  database-local `SUPERUSER LOGIN`; the userfile is the cross-database gate.
  SQL-created roles do not become network accounts.
- **Cluster accounts.** `--cluster` creates a fresh in-memory cluster with the
  `postgres` database, a bootstrap superuser (`postgres` by default), and an
  optional `--bootstrap-database` owned by that user. Network logins use SQL
  roles with `LOGIN` and, for password methods, their stored verifiers and
  expiry. A connection selects its database by name (defaults to the login
  name if omitted), including databases created through SQL. Cluster mode cannot
  be combined with `-u`, `-d`, `-r`, or `--reference`. Supply secrets through a
  protected config file (on Unix, mode 0600) or `STUNTGRES_BOOTSTRAP_PASSWORD`
  rather than `--bootstrap-password` in the launching argv. Keep credentials
  and process environments private.
- **Cluster authentication.** Use ordered `--hba 'local all all METHOD'` and
  `--hba 'host all all ADDRESS METHOD'` rules. Both name columns must be `all`;
  host addresses are `all` or an IPv4/IPv6 CIDR. The first matching rule is
  authoritative, even on failed proof. Methods: `scram-sha-256`, `md5`
  (negotiates SCRAM for a SCRAM verifier), `password` (cleartext), `trust`, and
  Linux `peer` on Unix sockets (OS username must equal the SQL role).
  Omitted rules default to SCRAM on both transports; `hba: []` or `--hba=`
  alone denies all.
- **Listeners.** Userfile mode uses TCP with cleartext password authentication
  and defaults to `127.0.0.1:5434`. Cluster mode defaults to `127.0.0.1:`; a
  `host:` address binds using the effective `port` setting (default 5432).
  A bare port binds loopback. A fixed TCP port must match any explicit
  `-c port=...`; a TCP port of `0` is chosen by the OS independently of the SQL
  and Unix port. `--socket-dir` (or `-c unix_socket_directories=DIR`) adds a
  Unix socket in an existing filesystem directory. Use `--listen=` for
  Unix-only operation. Each `-c name=value` (`--setting`) sets a cluster-wide
  startup default with source `command line`. `listen_addresses` does not
  enable TCP on its own.
  Both modes refuse inbound SSL/GSS and warn on non-loopback TCP. Keep listeners
  on loopback or protected networks; grant host `trust` only deliberately.
  Keep client passwords in a private `PGPASSFILE`, not argv.
- **Lifecycle.** `serve` runs in the foreground; `start` (or `serve -b`)
  re-executes as a Linux daemon and waits for readiness. `-p` selects the PID file
  (default `./stuntgres.pid`). Readiness follows binding all configured
  listeners, with the TCP address if present or the Unix socket otherwise.
  `stop` waits for command cancellation, transaction rollback, connection
  closure and any final userfile dump. PID, daemon and signal controls are
  Linux-specific.
- **Dumps (userfile mode only).** `dump` (or SIGUSR1) requests an asynchronous
  dump. Each database is written atomically as a 0600
  `<database>--<UTC YYYYMMDDhhmmss>.sql` native SQL dump; earlier files are kept.
  `-r` (requires `-d`) restores the newest file for every database before
  listening. A corrupt newest file or a missing named owner fails startup; there is
  no fallback to older files.
- **Logs.** Operational `server.log` and SQL `error.log` are JSONL, mirrored to
  stdout (stdout only without `-L`). SQL records carry the query, SQLSTATE,
  message, a `SYNTAX`/`UNSUPPORTED`/`SQL` class and Bind parameters (canonical
  text, or tagged base64 for undecoded bytes); simple queries log `params:[]`.
  Authentication credentials and cancel keys are not recorded; SQL and Bind
  parameters can contain sensitive application input.
- **Query log.** `-q` (requires `-L`) appends one JSONL record per command
  cycle to `query.log` (0600, never mirrored to stdout): a simple Query, a
  FunctionCall, or extended messages through Sync, ending at ReadyForQuery.
  Fields: `connection_id`, `database`, `user`, `cycle` (per connection),
  `frontend` (message tags, e.g. `PBDES`, COPY input included), `query` (first
  SQL source), `params` (first Bind/Execute, same shape as `error.log`),
  `steps` (each frontend message with its statement/portal, SQL, params and
  base64 COPY input), `response`, `error` (first SQLSTATE), `complete` and
  `duration_us`. Each `response` entry is one backend message: `type`, `name`,
  `data` (exact body, base64; the authority) and `decoded` (readable form;
  binary or unprintable values as `{"hex":...}`, `null` if malformed). Output
  sent outside a cycle (idle notifications, a terminal error) is its own record
  with empty `frontend`; a cycle cut off by disconnect has `complete:false`.
  Startup and authentication are never captured. Cluster mode redacts
  role-password SQL, parameters and associated diagnostics from the log copies,
  including reference responses and diffs; wire traffic is unchanged.
  Each cycle is buffered whole until it ends.
- **Dual-backend mode.** Userfile `--reference DB=URL` (repeatable, one per
  served database, requires `-q`) compares DB with a reference server.
  The URL form is
  `postgres[ql]://user[:password]@host[:port][/dbname][?sslmode=disable|require|verify-full]`
  (port 5432, dbname DB and sslmode `disable` by default; `require` does not
  verify the certificate). Without a URL password the libpq password file
  (`PGPASSFILE`, else `~/.pgpass`, at most 0600) supplies it; prefer that,
  because userfile `start` passes the URL to the daemon in argv. Cluster
  `--reference-cluster URL` also requires `-q`; omit the URL's database path
  to send each connection to the reference database of the same name.
  Both forms use the URL user and credentials (not the client's login
  credentials); differing role identities can affect the comparison.
  The reference can use trust, cleartext, MD5 or SCRAM-SHA-256 and receives
  the client's startup settings and every frontend message in order;
  clients always receive stuntgres's responses, but a cycle's ReadyForQuery is
  held until the reference finished it too. Records of DB add `response_ref`
  (the reference messages, same shape as `response`), `error_ref` (its first
  SQLSTATE) and, only when they differ, `response_diff`: readable lines such as
  `#1 DataRow values[0]: stuntgres "1", reference "2"` or
  `reference only #0 ErrorResponse 42P01 ...`, at most 50 plus a count.
  Diagnostic `file`/`line`/`routine` and notification `pid` are not compared.
  A reference left in COPY FROM STDIN that the client will not feed gets a
  CopyFail. After `--reference-timeout` (default `30s`) the reference gets a
  cancel request; one more timeout closes it. A failed, lost or closed
  reference never blocks clients: `server.log` gets a warning and every later
  record of that connection ends `response_ref` with a synthesized FATAL
  ErrorResponse (`08001` login, `08006` lost or timed out). Reference output
  received while idle is written with the next idle record, or as its own
  record before the next cycle.

- Legacy command parsing (cobra) and option resolution (viper) build fresh
  instances per invocation; `parseCLI` resolves them and `runCLI` acts.

## PostgreSQL-style foreground server

On Linux, `stuntgres postgres` runs a cluster with PostgreSQL-style arguments,
text lifecycle logs on stderr, a `postmaster.pid` readiness record and
durable PGDATA. It does not use the `serve`/`start` config or `dump`/`stop`
controls. `--help` and `-V` do not require a data directory.

- **Configuration.** `-D` takes precedence over `PGDATA`. The command reads
  `postgresql.conf` there when present, or an explicitly selected
  `-c config_file=FILE` (required to exist). `data_directory` can select
  separate storage. File and data paths resolve relative to the invocation
  directory. The config supports one assignment per line, optional `=`,
  single-quoted values and `#` comments; it does not follow include directives.
  Last assignment wins within each source; command-line settings override the
  file. Both `-c NAME=VALUE` and `--NAME=VALUE` accept hyphens in place of
  underscores in parameter names. `-h` selects the TCP addresses (default
  `localhost`), `-p` the port (default `PGPORT` or `5432`), and `-k` an
  existing Unix socket directory (default `/tmp`). Use `-h ''` for Unix-only
  startup. If some requested TCP addresses cannot bind but others succeed,
  startup reports the failures as warnings before readiness.
- **Bootstrap and authentication.** An uninitialized data directory gets a
  superuser (`postgres` by default) and a database (same name by default).
  `--username`/`--bootstrap-user`, `--pwfile`/`--bootstrap-password`, and
  `--bootstrap-database` take precedence over nonempty `STUNTGRES_BOOTSTRAP_*`,
  which take precedence over `POSTGRES_USER`, `POSTGRES_PASSWORD` or
  `POSTGRES_PASSWORD_FILE`, and `POSTGRES_DB`. The last alias for a bootstrap
  value wins. The two password environment forms are mutually exclusive when
  used. Prefer a private password file; only its first line is used. Restart
  restores roles, passwords and databases
  from PGDATA instead of applying bootstrap inputs again. The default auth rules
  trust local and loopback connections and require SCRAM on other TCP addresses.
  Ordered `--hba` rules or one `STUNTGRES_HBA` rule replace the defaults; flags
  win over the environment. Use `--hba=` alone to deny all. This command does
  not read HBA or ident files.
- **Lifecycle and durability.** The server takes exclusive ownership of the
  serving user's mode-0700 data directory. Saving stays in that directory
  even if the configured path is redirected during the run. `postmaster.pid`
  gives the real PID, endpoints and readiness status. SIGTERM stops admitting
  sessions and waits for existing sessions to close. SIGINT aborts transactions and ends
  sessions. Both save the cluster before removing the PID record. SIGQUIT
  stops without a final save. SIGHUP rereads the original config; reloadable
  settings can change without rebinding listeners. Lifecycle text is on
  stderr; `-L LOGDIR` also writes the regular JSONL logs to files.
- **Two-phase startup.** Start Unix-only to run initialization scripts, send
  SIGINT and wait for exit, then start with TCP enabled on the same PGDATA.
  Both launches emit one ready line. `PG_VERSION` identifies an initialized
  directory, but the data is a native logical cluster image, not PostgreSQL
  physical storage or WAL. An invalid or missing image in an initialized
  directory fails startup. The PID record format is compatible with PostgreSQL
  process observers; this is not support for stock `initdb`, `pg_ctl`,
  replication startup, or single-user mode.

## Testing

Follow [docs/TESTING.md](../../docs/TESTING.md). Public SQL, wire-client and
server-lifecycle scenarios live in [reference/sessions](../../reference/sessions/README.md).
Byte/log/persistence units live in [pgserver](../../pgserver/README.md#testing);
verifier/security/atomic-userfile units in `internal/serverauth`, and reference
URL grammar units in `internal/serverref`.

Process tests use real TCP/subprocess entry points with bounded readiness and
owned kill/join cleanup. The `linux && !noservertests` build constraint keeps
platform-specific process tests separate. Fixture subprocess builds use the
`stuntgres_reduced_kdf` tag; production retains the full password-verification
cost.

Reusable CLI/process selector:
`make check RUN='^TestServer(CLI.*|PID|StartupFailure|StartupOrdering|PIDSocketLifecycle|PostgresCommand(Smoke)?)$'`.
Reference option units use `RUN='^TestServerReferenceOptions$'`; password/terminal
ownership uses `RUN='^TestServerUsers(PasswordPrompts|TTYSignals)$'`.
