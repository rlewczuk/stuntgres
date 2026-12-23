# Development and verification

Package layout and the core rules are in [AGENTS.md](../AGENTS.md); test placement,
fixtures and the oracle-first workflow are in [TESTING.md](TESTING.md).

## Workflow

1. **Plan.** Identify the owning package (the lowest one that can own the change),
   the affected seams and invariants, the PostgreSQL 18 behavior to match, and how
   you will verify it. Read the owning package README first.
2. **Write the failing test.** Add or change a dual-mode reference test, run it
   against the pinned PostgreSQL 18 oracle, and record the oracle's results as
   expectations. Then confirm it fails in quick mode. Package-internal unit tests
   may supplement it.
3. **Implement** the smallest correct change by extending existing seams (binders,
   catalogs, storage, codecs); do not add parallel paths or compatibility shims.
4. **Refactor** with the tests passing. Update the owning document only if its
   reusable contract changed. Put change details in the commit body, following
   [AGENTS.md](../AGENTS.md#documentation-rules), not in documentation entries.
5. **Verify.** Run the selected tests in both modes, then `make quickcheck`. Rebase
   on the current integration tip and rerun if the tip advanced while you verified.

## Make targets

Targets impose no deadline (`-timeout=0`) and keep output quiet; test and generation
targets regenerate the parser and Unicode tables first. Agents set external
deadlines: 900 s for `check`, `racecheck` and `bench`; 1800 s for `quickcheck` and
`finalcheck`. Fix slow or hanging tests rather than exempting them.

| Target | Purpose |
| --- | --- |
| `make generate` | Regenerate `internal/parser/grammar_gen.go` and `internal/sqltype/unicode16` tables. |
| `make build` | Compile all packages. |
| `make libspq` | Build the C shared library, static archive and public headers under `build/libspq/`. |
| `make libspq-check` | Build libspq, validate exports and C11 headers, check libpq-name coexistence, and run the C++ ABI suite. |
| `make cpython` | Build `build/cpython/dist/stuntgres-<version>-py3-none-manylinux_<glibc>_<arch>.whl` from `bindings/cpython/stuntgres` plus `libspq.so`. Depends on `make libspq`; needs Linux/glibc, Go >=1.26 with cgo, a C compiler and Python (declared CPython >=3.10 compatibility), no pip or network. `PYTHON=` selects the interpreter. |
| `make cpython-check` | Build the wheel, unpack it into `build/cpython/site`, run installed Python unit/native suites, then a separate isolated bundled-library smoke test. The native backend overrides `STUNTGRES_LIBSPQ` with checkout `build/libspq/lib/libspq.so`. `REFERENCE=1` adds oracle mode (Docker), `SERVER=1` adds server mode (builds `cmd/stuntgres`). Not part of `quickcheck`. Callers set an external deadline of 1800 s, plus 900 s per added mode; the target enforces no deadline. |
| `make jdbc` | Build `build/jdbc/stuntgres-jdbc-0.1.0.jar` from `bindings/jdbc` with `libspq.so` and the JNI library, then check the jar layout. Depends on `make libspq`; needs JDK 17 or newer (`JAVA_HOME`), Maven with the pinned plugins in the local repository (the build runs `mvn -o`), a C compiler and Go with cgo. Not part of `quickcheck`. |
| `make jdbc-check` | Build the jar, run the unit and native suites, then a smoke test of the jar alone; `REFERENCE=1` adds reference and oracle mode (Docker), `SERVER=1` adds server mode (Go; libpq 18.6 from the pinned image through Docker once). Modes run through `make -C bindings/jdbc check MODE=<mode>`. Not part of `quickcheck`; callers set an external deadline of 900 s per mode and the 16G memory scope for server and native. |
| `make jdbc-install` | Build the jar and install it into the local Maven repository with `install:install-file` (`MAVEN_REPO=<dir>` names another repository). A plain `mvn install` in `bindings/jdbc` would install a jar without the native libraries. |
| `make samples-check` | Run the tests of every project under `samples/`; `make sample-simple`, `sample-gorm`, `sample-python`, `sample-spring` and `sample-spring-jpa` run one. They build and install the wheel or jar they need (the Spring ones run `jdbc-install`), download third-party dependencies and are not part of `quickcheck`. Callers set an external deadline of 1800 s. |
| `make samples-postgres-check` | Run the production entry point of every sample against PostgreSQL 18.6 in Docker. Not part of `samples-check`. |
| `make fmtcheck` | Check existing tracked production Go formatting (Python 3), excluding tests and files under `reference/` or `smoke/`; deleted files are skipped, inventory and formatter errors fail. |
| `make check RUN='...'` | Selected tests only (`RUN` required). `RACE=1` adds `-race`; `REFERENCE=1` also runs the pinned PostgreSQL backend. |
| `make quickcheck` | Full Docker-free suite; run after implementation and rebases, before review or merge. The target does not acquire the verification lock; run it through the locked+scoped invocation below. Timed as the full `make` execution (generation, compile/start overhead and tests) under the lock and 16G memory scope on an unloaded host (Performance tools). |
| `make racecheck` | Full Docker-free suite with `-race`. |
| `make bench` | `BenchmarkOpenDatabase`: fresh engine, connector, pool, Ping and Close; five runs with allocations. Target: under 1 ms/op. |
| `make finalcheck` | Generation, the startup benchmark and the dependency list. |
| `make deps` | Non-standard library dependencies (`. ./dual ./pgserver/... ./internal/... ./bindings/...`), a separate `-tags libspq ./bindings/...` listing, and third-party dependencies of `./cmd/...`. |
| `make race` | Very slow full race suite with `noservertests`. Run only when explicitly asked. |
| `make refcheck` | Complete real-PostgreSQL suite. **Human-only; agents never run it.** |

The standalone `libspq` targets need Linux, cgo and a C11 compiler;
`libspq-check` also needs `g++` with C++17 support. Neither target is part of
`quickcheck`; the ordinary Go client tests are. Artifacts stay under the
git-ignored `build/libspq/` directory.

Full Go suites on one shared host need a single verification admission slot across
worktrees. Acquire it before starting the external deadline and before timing;
waiting for another suite is not test execution, so record lock wait separately
from the timed `make` run. The lock belongs to the shared Git directory, not a
worktree or the integration lifecycle lock:

```sh
common=$(git rev-parse --path-format=absolute --git-common-dir)
flock "$common/verification.lock" \
  env GOMAXPROCS=6 QUICKCHECK_P=6 timeout -k 10s 1800s systemd-run --user --scope \
  -p MemoryMax=16G -p MemorySwapMax=0 make quickcheck
```

The Makefile does not acquire this lock; bare `make quickcheck` runs without it. The
suite must fit in 16G with six packages at a time; keep the exact locked invocation.
`scripts/test_memory` fails a package whose test binary needs more than 4 GiB
(Performance tools). A run started without the held lock or overlapping another
Go test process (including a selected `make check`) is invalid timing evidence:
discard it and rerun under the lock rather than capturing it as over-budget.
Verification and Recheck reports record the pre-run `uptime`/load and any
overlapping Go test process. A `quickcheck:slow` Issue is only captured from a
recorded run whose pre-run 1-minute load was `<= 4` (measured idle before the suite
starts, since the suite's own tests raise load) with no overlapping Go test
process; without a recorded pre-run load `<= 4` an over-budget run is not capturable
as `quickcheck:slow` and is reported as loaded-host contention. A run at higher
load (for example the 377 s Recheck at load 69→54) is loaded-host contention,
reported as such and never answered by changing tests, coverage or the package set.

Use the same lock for other full Go verification runs, with their required
deadlines. Release it when the command returns; never remove the lock file, which
could give waiting callers different lock inodes. Admission only coordinates
participating callers; do not stop other sessions' processes or containers.

The invocation gives the suite 6 cores and 6 packages at a time. For other commands
leave Go's host-aware concurrency defaults intact unless an actual CPU allocation
requires a limit: exporting `GOMAXPROCS` also limits `go test`'s default package
concurrency (`-p`), not just each test binary. Timings still depend on unrelated host
load: check `uptime`
and compare allocation counts before attributing a timing change to code; report
measurements, never assert timings in tests.

## Generated code and data

- **Parser.** `go generate ./internal/parser` runs `internal/parser/generate.sh`,
  which runs pinned `goyacc@v0.50.0` (`-l -p sql -o grammar_gen.go -v /dev/null
  grammar.y`) on a private copy of `grammar.y` and atomically renames the result
  over `grammar_gen.go`. Edit only `grammar.y`; never hand-edit `grammar_gen.go`.
  Grammar actions must never publish or retain addresses of goyacc semantic cells
  (`&$n`): copy the value to an owned local or allocate a fresh node.
- **Unicode.** Unicode 16.0.0 inputs live in `internal/sqltype/unicode16/data`;
  `make generate` rebuilds the checked-in tables.
- **Encodings.** Conversion tables are generated offline from PostgreSQL REL_18_0
  sources by the generator in `internal/sqltype/pgencoding18/`; keep the upstream
  licenses and notices when regenerating.
- **Time zones.** Embedded tzdata provenance is in `internal/sqltype/tzdata/README.md`.

## Dependencies

- Library code (`.`, `dual`, `pgserver/...`, `internal/...` and `bindings/...`)
  may depend only on the standard library (including `runtime/cgo`) and
  `stuntgres/...` packages. `make deps` lists these first without build tags,
  then separately lists `-tags libspq ./bindings/...` to include the cgo shim.
  `cmd/stuntgres` may also use cobra and viper with their dependencies in the
  command dependency list; library packages never import them. goyacc is a
  generation tool.
- lib/pq, pgx, sqlmw and testcontainers are test-only. `reference/fixture` is test
  support and must never be imported by production code.
- The vendored doctest header at `bindings/libspq/tests/third_party/doctest.h`
  is test-only C++; its MIT licence is beside it in `LICENSE.doctest.txt`.
- `bindings/cpython` runtime Python, tests and build tools use only the CPython
  standard library (declared compatibility >=3.10) and are outside Go `make deps`.
  The runtime also needs the wheel-bundled native library; building it needs the
  native prerequisites listed above. The one vendored public-domain compliance
  file, `bindings/cpython/tests/third_party/dbapi20.py`, is test-only and never
  edited. Oracle/server modes extract libpq 18.6 and its native dependencies from
  the pinned PostgreSQL 18.6 image, not third-party Python packages; the extracted
  libraries are not installed system-wide or committed.
- `bindings/jdbc` builds with a JDK 17 or newer named by `JAVA_HOME` (the driver is
  compiled with `--release 17`), Maven with every plugin version pinned and its
  artifacts in the local repository (the build runs `mvn -o`), and a C compiler for
  the JNI shim. `make jdbc` also needs Go with cgo for `libspq`. Reference and oracle
  mode need Docker; server mode needs Go (it builds `cmd/stuntgres`) and Docker once
  for the libpq 18.6 extraction. Java and Maven artifacts are outside Go `make deps`.

## Code statistics

`scripts/code_stats [repository-root]` reports tracked source files, physical lines
and nonblank code lines split into production, tests and totals (Python 3 and Git;
read-only). Tests are `*_test.go`, Python test files and sources under
`reference/`, `smoke/` or `tests/`; documentation and data are excluded.

## Performance tools

Tools for finding what makes the quick suite slow; each script's header
documents its arguments. Run Go-building steps on the test host (for example
through the remote-run skill); `python3 -m unittest scripts/tests/test_perf_tools.py
scripts/tests/test_test_memory.py` tests the Python tools.

- `scripts/perf_profile_suite OUT [PKG...]` runs the suite (default `./...`) with a
  CPU profile, wall/CPU/RSS and start time per test binary and merges the profiles.
- `scripts/perf_suite_report OUT [PKG_SUFFIX...]` prints packages by wall time with
  CPU and start/end, the latest-ending binaries (the tail), total CPU and, for the
  named packages, per-test times. On a saturated host the suite takes about total
  CPU / cores; a long serial package at the end can dominate instead.
- `scripts/perf_ab BASE NEW OUT ROUNDS PKG...` compares the CPU of two trees' test
  binaries, base and new side by side per round. Single quickcheck timings follow
  host load; prove a change with alternating runs of unchanged tests.
- `scripts/test_memory` runs one test binary as `go test -exec` and fails when its peak
  resident set exceeds 4 GiB (`TEST_MEMORY_LIMIT_MB`); `make quickcheck` uses it for
  every package. `TEST_MEMORY_LOG=<file>` collects the peak of each package. When it
  fails, look for memory that outlives its test: compare the live heap of
  `GODEBUG=gctrace=1` with the number of finished tests.
- `scripts/perf_steplog install|remove|subset|same` installs a temporary
  `fixture.RunStep`/SQL logger (never commit it) and proves that a test dedupe
  keeps every step (`subset`) or that a refactor changes none (`same`).

`make quickcheck` lists the slowest packages first (`QUICKCHECK_FIRST` in the
`Makefile`) and then `./...`, so heavy packages late in the alphabet do not start
last and form the tail; every package still runs once. After packages change,
refresh the list from `perf_suite_report` (largest CPU first). It links throwaway
test binaries with `-ldflags=-w` (no DWARF; pclntab keeps stack traces and pprof)
and takes its package concurrency from `QUICKCHECK_P`. Slow runs mostly come from
other full suites on the shared
host, not from the code: take the verification lock above first. A run started
without the held lock or overlapping another Go test process (including a selected
`make check`) is invalid timing evidence: discard it and rerun under the lock rather
than capturing it as over-budget. The ~5-minute budget measures the full `make`
execution (generation, compile/start overhead and tests) under that lock and
memory scope on an unloaded host: pre-run 1-minute load `<= 4` and no other
Go test process running (including a selected `make check`); acquire the lock
before timing, record lock wait separately from the `make` run, and record `uptime`
before and after. Verification and Recheck reports record the pre-run `uptime`/load
and any overlapping Go test process. A `quickcheck:slow` Issue is only captured
from a recorded run whose pre-run 1-minute load was `<= 4` (measured idle before the
suite starts, since the suite's own tests raise load) with no overlapping Go test
process; without a recorded pre-run load `<= 4` an over-budget run is not capturable
as `quickcheck:slow` and is reported as loaded-host contention. A loaded host can
make the same suite ~2x slower (455 s vs 211.7 s for the same change under load
72–103), so a run at higher load (for example the 377 s Recheck at load 69→54) is
loaded-host contention, reported as such, not an over-budget failure, and must never
be answered by changing tests, coverage or the package set. Only unloaded-host
timings attribute a timing change to the code.
