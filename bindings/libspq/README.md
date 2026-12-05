# libspq

The C binding of the embedded engine: a shared library and static archive that expose
a subset of the libpq API under `SPQ…` / `spg_…` names. The consumer contract is
[docs/LIBSPQ.md](../../docs/LIBSPQ.md); the design of this directory is
[docs/design/LIBSPQ-CABI.md](../../docs/design/LIBSPQ-CABI.md).

## Layers

- `include/`: the public headers. `libspq-fe.h` is the libpq subset, `libspq-ext.h` the
  `SPQX` extensions, `libspq-compat.h` optional macros for the libpq names.
- C files: every public function, the immutable result blocks and their accessors, the
  wait loops, the fork guard, cancel, and callback delivery.
- Go files of this directory (package `main`): the Linux cgo shim, marshalling
  between C and package `spq` through hidden `spqgo_*` exports. Production files
  require `libspq && cgo && linux`; ordinary `go build ./...` and `go test ./...`
  exclude the shim and do not need a C compiler for it.
- `spq/`: the ordinary pure-Go client that implements the protocol behavior
  ([docs/design/LIBSPQ-CLIENT.md](../../docs/design/LIBSPQ-CLIENT.md)); it is included
  in ordinary Go builds and tests.

## Invariants

- The shared library exports only `SPQ*` and `spg_*` symbols (`exports.map`).
- A result is immutable C memory: its accessors and `SPQclear` never enter Go.
- No application thread waits inside Go, except `SPQputCopyData` for queue space.
- Nothing enters Go in a process forked after the library was loaded.
- `SPQcancel` is async-signal-safe C.
- Notice callbacks run in C on the calling thread after the Go call has returned.
- Files are organized by function-family ownership, not a one-to-one C/Go/test
  triplet: C-only families, shared helpers and test-tagged Go bridges also exist.
  `spq_int.h` is the shared private header.

## Building

Both standalone targets below need Linux, cgo and a C11 compiler; `libspq-check`
also needs `g++` with C++17 support. Neither is part of `make quickcheck`.

## Testing

```sh
make libspq         # build/libspq/lib/libspq.so, libspq.a, build/libspq/include/*.h
make libspq-check   # the same, then the symbol check and the C and C++ tests
```

The C++ tests in `tests/` use the vendored doctest header (`tests/third_party/`)
to exercise the C ABI. See [test placement policy](../../docs/TESTING.md#placement-policy)
for the boundary with SQL reference coverage. Select a test family with:

```sh
build/libspq/spq_tests --test-case='build:*'
```

Package `spq` has ordinary Go tests: `make check RUN='^TestSPQ'`.

The pure-Go tests in `tests/abiparity/` compare `libspq-compat.h`, the CPython
`pq/_ffi.py` and `pq/_enums.py` declarations, and the JDBC `sjni.h` shim
against `libspq-fe.h` and `libspq-ext.h`. The guard checks ABI values and types
as well as binding symbol lookup, optionality, and owned escaping results.
Run `go test ./bindings/libspq/tests/abiparity` to select the guard.
`go test ./bindings/libspq/...` and `make quickcheck` discover it without cgo.
