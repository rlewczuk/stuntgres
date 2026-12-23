# Agent development guide

## Where to look

- [README.md](README.md): what stuntgres is and how consumers use it.
- [PostgreSQL 18 documentation](https://www.postgresql.org/docs/18/sql.html): the
  authority for SQL syntax and behavior. Do not copy it into `docs/`.
- [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md): workflow, make targets, generation, dependencies.
- **MANDATORY for any test work:** read and follow [docs/TESTING.md](docs/TESTING.md)
  before adding, changing or migrating a test.
- [docs/DRIVER.md](docs/DRIVER.md) and [docs/FIXTURES.md](docs/FIXTURES.md): public Go API contracts.
- For C ABI or binding work, read [docs/LIBSPQ.md](docs/LIBSPQ.md): the libspq consumer contract.
- For Python-driver work, read [docs/CPYTHON.md](docs/CPYTHON.md): the consumer
  contract for `bindings/cpython`.
- For JDBC-driver work, read [docs/JDBC.md](docs/JDBC.md): the consumer contract for
  `bindings/jdbc`.
- Each package's `README.md`: its contract, layer, imports and `## Testing` instructions.
- [docs/GLOSSARY.md](docs/GLOSSARY.md): the engine's vocabulary; use its terms.
- `docs/design/`: design notes; `.cswd/`: catalog-part workflow.
- [docs/GRIND.md](docs/GRIND.md): grind-testing external Go applications against
  stuntgres (safety review, `docker/grind-sandbox/`, modes, differences, repros).

## Package map

- `docker/`: PostgreSQL-compatible image packaging and smoke.
  See [container mode](docs/GRIND.md#container-mode) for builds and image swaps.
- Root `stuntgres`: `database/sql` driver/connector, Go APIs (settings, notices,
  COPY, FDW registration, Reset/Dump/Restore). Internal packages never import it.
- `internal/parser`: AST, lexer, keywords and goyacc grammar. Edit `grammar.y`, run
  `make generate`; never hand-edit `grammar_gen.go`.
- `internal/engine`: the composition; `core` is the runtime (transactions, settings,
  publication). Its subpackages (`ids`, `expr`, `functions`, `tsdict`, `catalog`, `storage`,
  `lock`, `visibility`, `plan`, `exec`, `analyze`, `session`, `dml`, `ddl`, `schemadef`, `table`,
  `index`, `view`, ...) are layered; each README states its contract. Put new code
  in the lowest package that can own it (new builtins: the `functions` registry).
  Subpackages never import the root engine.
- `internal/sqltype`: type descriptors, I/O codecs, coercion and comparison. Reuse
  it instead of adding adapter-local conversions.
- `internal/fts`: immutable FTS scalar values and algebra, without engine authority;
  read its [contract](internal/fts/README.md) for FTS library work.
- `internal/util`: SQL-independent data structures (e.g. `PersistentMap`); stdlib only.
- `internal/sqlstate`: shared SQL errors; root `Error` aliases it. Tests assert the
  SQLState interface, not `*pq.Error`.
- `internal/pgsession`: transport-neutral protocol sessions; read its [contract](internal/pgsession/README.md) for protocol orchestration work.
- `pgserver`: importable wire server; read its [API and lifecycle contract](pgserver/README.md)
  for TCP/pipe transport, admission, cancellation, logging and shutdown work.
- `bindings/libspq`: tagged Linux cgo package `main` over ordinary pure-Go
  `bindings/libspq/spq`; see [consumer contract](docs/LIBSPQ.md). Build/native tests:
  `make libspq` / `make libspq-check`; client tests run with ordinary Go tests.
- `bindings/cpython`: the Python DB-API driver, package `stuntgres`: pure Python over
  `ctypes` and libspq, standard library only. Not Go code or part of `make quickcheck`;
  built by `make cpython`, tested by `make cpython-check` and
  `python3 bindings/cpython/tools/runtests.py --mode <unit|oracle|server|native>`.
  Read its [README](bindings/cpython/README.md) before editing it.
- `bindings/jdbc`: the JDBC driver over libspq: Java 17, Maven under `make`, five test
  modes. Not Go code or part of `make quickcheck`; built by `make jdbc`, tested by
  `make jdbc-check` and `make -C bindings/jdbc check MODE=<...>`. Read its
  [README](bindings/jdbc/README.md) before editing it.
- `samples/`: example projects that use stuntgres in their tests (own Go modules, pytest,
  Maven); outside root dependencies and `make quickcheck`. See
  [samples/README.md](samples/README.md).
- `cmd/stuntgres`: thin CLI/process/PID/TTY adapter over `pgserver`.
- `internal/serverauth` and `internal/serverref`: shared account/userfile and
  reference-option owners used by the embedded server and CLI.
- `dual`: `database/sql` connector mirroring every call to a caller-supplied
  reference connector and logging JSONL differences; stdlib only.
- `reference/`: public SQL/API tests, one shared body run natively (quick mode) and
  against pinned real PostgreSQL 18. `reference/fixture` is the shared fixture.
- Root and internal `*_test.go`: non-SQL adapter and package unit tests only.
  `smoke/`: legacy; do not add tests there.

Production dependencies: standard library and this module only; `cmd/stuntgres`
may also use cobra and viper (with their dependencies). goyacc is generation-only; pq, pgx, sqlmw and testcontainers are test-only. Reuse existing
seams, binders and storage paths; do not build parallel implementations.

## Development rules

- **Plan first:** affected seams, PostgreSQL evidence, invariants, verification.
  Keep scope explicit.
- **Test first:** every PostgreSQL feature or compatibility bug gets new or changed
  dual-mode reference coverage. Run it against real PostgreSQL first and record the
  oracle's results as expectations. Then watch quick mode fail, implement the
  smallest correct change, and refactor with tests passing (details in TESTING.md).
- **Reference tests are the golden standard.** Never loosen, disable or skip them to
  make a change pass; only test bugfixes and additions are allowed. Resolve
  conflicting requirements by real PostgreSQL 18 behavior.
- **Assert outcomes.** Assert consumer-visible results, errors, atomicity and
  lifecycle against independently specified expectations, never source text, call
  counts or mock echoes. Cover direct and prepared paths. Keep test output quiet.
- **Code shape.** Write clear, focused functions and short files split by
  responsibility. Reference test files have a hard 750-line limit; the shared
  fixture and generated files are exempt.
- **Concurrency.** Document lock ownership and order. Never acquire recursively, and
  never run callbacks or external I/O under a lock. Release resources on every exit.
  Publish immutable snapshots atomically. Synchronize deterministically, never with
  sleeps.
- **Parser.** State and options are per call; keep source positions and parameter
  indices in the AST; consume the entire input. Never execute a valid prefix and
  ignore the suffix.
- **Behavior changes.** Update callers and any affected reusable documentation
  contracts, and remove obsolete paths instead of adding shims.
- **Prepared values.** Retain only owned immutable typed artifacts, never graphs,
  frames, borrowed scratch or authority. Preserve separate analysis and complete
  fold-planning publications; dependency purposes must not suppress analysis.
  Equal immutable outputs alone do not prove retention: pair a distinguishing
  public lifetime scenario with private owner/generation/backing-state assertions.
- **Simulated but query compatible** Retain full query compatibility, but certain
  non-functional aspects of original postgres may be loosened, for example there is
  no need to maintain components that work on physical files or related metrics.
  For query compatibility, settings and statistics provided by missing components 
  should also be simulated, returned values do not have to be accurate, can be 
  approximate or mocked up. Other non-functional aspects like remote database links
  should also be simulated.

## Documentation rules

- Change information belongs in Git commit messages. Do not maintain `CHANGELOG.md`,
  `CHANGES.md` or change-history entries in any other file. Creating or editing
  documentation solely to record changes is forbidden.
- Keep the established commit subject, including the part ID and one-line
  description for catalog work. Follow it with a blank line and a few `-` bullet
  points describing the concrete changes made. Use this format for checkpoints
  and the final squash commit; summarize actual changes, not planned work.
- `README.md` is consumer-facing only: what the project is, usage, server, building.
  Never add notes about individual statements, functions or system views to it.
- Package `README.md` files contain only highly reusable contracts: public seams,
  responsibility, layering, ownership, crucial design decisions, invariants and
  lock order. Omit feature inventories, individual SQL cases, implementation
  trivia and historical notes. `## Testing` covers package-specific helpers and
  one reusable selector per test family, never per-feature smoke or proof lists.
  Shared test policy belongs only in TESTING.md.
- Do not restate PostgreSQL documentation or list differences from PostgreSQL; a
  difference is a bug to fix, not a documented limit.
- Edit the owning document in place only when its reusable contract needs updating;
  a code change alone does not require a documentation edit.

## Commands

Run from the repository root (Go ≥ 1.26; `REFERENCE=1` also needs Docker):

```sh
make generate                     # regenerate parser and Unicode tables
make build                        # compile production packages
make libspq                       # C shared library, static archive and headers
make libspq-check                 # native C ABI checks and C++ suite
make cpython                      # Python wheel with libspq.so; CPython >= 3.10
make cpython-check                # Python unit/native + wheel smoke; REFERENCE=1, SERVER=1 add modes
make jdbc                         # JDBC jar with libspq.so and the JNI library
make jdbc-check                   # JDBC unit/native suites + jar smoke; REFERENCE=1, SERVER=1 add modes
make jdbc-install                 # JDBC jar into the local Maven repository (MAVEN_REPO=<dir>)
make samples-check                # tests of all samples (network); make sample-<name> runs one
make samples-postgres-check       # sample entry points on PostgreSQL 18.6 (Docker, network)
make check RUN='^TestName$'       # selected tests only; RACE=1, REFERENCE=1 optional
make quickcheck                   # full Docker-free suite (~5 min unloaded); use the locked+scoped invocation below
make racecheck                    # full quick suite with -race
make finalcheck                   # generate, startup benchmark, deps
make bench                        # BenchmarkOpenDatabase, 5 runs with allocations
make deps                         # non-standard library and cmd dependencies
```

The full Quickcheck invocation for each worktree holds the shared verification
lock and memory scope of
[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md#make-targets): `16G`, with 6 cores and 6
packages at a time. The target also fails when the test binary of one package needs
more than 4 GiB; fix what holds the memory, do not raise the limit. Bare
`make quickcheck` does not hold the lock and is not the timed full-suite command:

```sh
common=$(git rev-parse --path-format=absolute --git-common-dir)
flock "$common/verification.lock" \
  env GOMAXPROCS=6 QUICKCHECK_P=6 timeout -k 10s 1800s systemd-run --user --scope \
  -p MemoryMax=16G -p MemorySwapMax=0 make quickcheck
```

- **Deadlines.** Agents set external deadlines: 900 s for `check`, `racecheck` and
  `bench`; 1800 s for `quickcheck` and `finalcheck`. Targets impose none. The
  ~5-minute Quickcheck budget measures the full `make` execution (generation,
  build/start overhead and tests) under that lock and memory scope
  on an unloaded host: pre-run 1-minute load `<= 4` and no other Go test process
  running (including a selected `make check`); acquire the lock before timing,
  record lock wait separately from the `make` run, and record `uptime` before and
  after. A run started without the held lock or overlapping another Go test process
  is invalid timing evidence: discard it and rerun under the lock rather than
  capturing it as over-budget. Verification and Recheck reports record the pre-run
  `uptime`/load and any overlapping Go test process. A `quickcheck:slow` Issue is
  captured only from a recorded run whose pre-run 1-minute load was `<= 4`
  (measured idle before the suite starts, since the suite's own tests raise load)
  with no overlapping Go test process; without a recorded pre-run load `<= 4` an
  over-budget run is not capturable as `quickcheck:slow` and is reported as
  loaded-host contention. A loaded host can make the same suite ~2x slower (455 s
  vs 211.7 s for the same change), so a run at higher load (for example the 377 s
  Recheck at load 69→54) is loaded-host contention, reported as such, not an
  over-budget failure, and must never be answered by changing tests, coverage or
  the package set. Fix slow or hanging tests; do not raise deadlines or drop
  coverage.
- **Targets agents must not run.** `make refcheck` is human-only. Run `make race`
  only when explicitly asked.
- **Reference checks.** Every changed or new reference test must pass both
  `make check RUN='...'` and `make check REFERENCE=1 RUN='...'` before review.
  `RUN` must select individual tests or a small set.
- **Before review or merge.** Run `make quickcheck` after implementation and after
  rebases. Commit post-merge remedies separately. Report observed results and any
  blocked checks.
- **Oracle and dependencies.** The pinned PostgreSQL 18.6 image (UTF8, C locale) is
  documented in [reference/fixture/README.md](reference/fixture/README.md#postgresql-oracle-policy-and-provenance).
  `make deps` library output may contain only this module's paths. The startup benchmark
  target is under 1 ms per fresh engine (Ping and Close).
