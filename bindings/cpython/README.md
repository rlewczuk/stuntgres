# stuntgres for Python

`stuntgres` is a PEP 249 (DB-API 2.0) driver for the process-local stuntgres engine.
The [consumer contract](../../docs/CPYTHON.md) describes the public API. The package
uses standard-library Python over `ctypes` and [libspq](../../docs/LIBSPQ.md), on
Linux with glibc (amd64, arm64). Its compatibility metadata declares CPython
>=3.10; that floor is not a tested-interpreter matrix.

```python
import stuntgres
from stuntgres.testing import temp_cluster

with temp_cluster() as dsn:
    with stuntgres.connect(dsn) as conn:
        with conn.cursor() as cur:
            cur.execute("select %s::integer + 1", (41,))
            print(cur.fetchone())  # (42,)
```

The helper owns a unique cluster. Cursor and connection scopes end before cluster
cleanup; never drop or reset a cluster the caller does not own.

## Responsibilities and ownership

Public `Connection` and `Cursor` objects and their asyncio twins own the
application-facing lifecycle. Adaptation and query conversion feed sans-IO base
generators; synchronous and async wrappers drive those generators through Python
readiness waiters. `stuntgres.pq` owns ctypes declarations, native handles and the
loader. The embedded engine owns SQL behavior. Extend these seams rather than
adding alternate loaders, waiters or SQL semantics.

For operations on an established connection, the wrapper acquires its connection
lock before driving the base generator, waiter and native operation. Bases never
acquire that lock. COPY holds the same lock for its entire context lifetime; code
inside that context uses only the COPY object. Shared connection operations
serialize and share one transaction. A cursor or transaction belongs to one
thread or task at a time; an async connection belongs to one event loop.

Cancellation does not acquire the connection lock, so it can interrupt the
operation holding it. Closing cancels an active operation before waiting for that
lock. Do not nest connection locks or re-enter the same connection from a native
callback. Callback wrappers must contain Python exceptions.

Only the `pq` loader loads the native library, lazily at the first native
operation, never at import. Loader serialization publishes one native handle per
process, with signals blocked during loading. A fork descendant cannot reuse an
already-loaded runtime; separate processes own separate engines.

Use the nonblocking protocol functions and Python readiness waits; this does not
promise that every native call is incapable of briefly blocking. The connection
descriptor is readiness-only: Python must never read, write or close it, and must
remove event-loop registrations before the owning connection closes. Keep native
connections and results under their owning `pq` wrappers; borrowed native data
must not outlive its owner. Close connections before cluster cleanup.

## Maintaining the blocking wrappers

Edit `connection_async.py`, `cursor_async.py`, `server_cursor_async.py`, and
`copy_async.py` in `stuntgres/`, not their generated counterparts
`connection.py`, `cursor.py`, `server_cursor.py`, and `copy.py`. Both transaction
modules are maintained by hand.

Write shared code in the asyncio form. For a difference the generator cannot
translate, use `if True:  # ASYNC` with an indented body and a matching
indented `else:` body. The checked-in blocking module gets the `else:` body
without further translation. Marked blocks cannot nest. Runtime string and
bytes literals, including the text outside f-string fields, are not rewritten.

Regenerate and check from the repository root:

```sh
python3 -I bindings/cpython/tools/gen_sync.py
python3 -I bindings/cpython/tools/gen_sync.py --check
```

Commit the regenerated files with their sources. Builds do not regenerate
them; `--check` compares the exact bytes without writing.

## Build

From the repository root:

```sh
make cpython
python3 -m pip install build/cpython/dist/stuntgres-*.whl
```

The wheel carries `libspq.so`; installed consumers need neither external libpq nor
a Go toolchain. Building needs Go >=1.26 with cgo, a C compiler and the selected
Python interpreter. `make cpython` uses neither pip nor network; `PYTHON=` selects
the interpreter.

## Testing

Run the suite only through the runner, from the repository root:

```sh
python3 bindings/cpython/tools/runtests.py --mode <unit|oracle|server|native> [selector ...]
```

```sh
python3 bindings/cpython/tools/runtests.py --mode unit
python3 bindings/cpython/tools/runtests.py --mode oracle
python3 bindings/cpython/tools/runtests.py --mode server
python3 bindings/cpython/tools/runtests.py --mode native
```

Unit mode needs no native library. Oracle mode uses real libpq 18.6 against the
pinned PostgreSQL 18.6 Docker fixture. Server mode uses that extracted libpq
against `cmd/stuntgres` and needs Go and Docker for extraction. Native mode needs
`make libspq` and uses fixture-owned in-process clusters. Class mode and feature
gates still apply; not every test runs in every database mode.

Selectors name a module, optionally followed by a dotted class and method. For
the DB-API connection family, append `test_connection` to select its module.
Shared placement and reference policy lives in
[TESTING.md](../../docs/TESTING.md#placement-policy).

`make cpython-check` builds the wheel, unpacks it into `build/cpython/site`, and
runs installed-package unit and native suites. The native backend explicitly
overrides the library with checkout `build/libspq/lib/libspq.so`; the separate
isolated wheel smoke tests bundled-library loading. `PYTHON=` selects the
interpreter, `REFERENCE=1` adds oracle mode, and `SERVER=1` adds server mode.
These Python targets are not part of `make quickcheck`.

Never run Python with `bindings/cpython/stuntgres/` as the current or script
directory: its `types` package shadows the standard library.
