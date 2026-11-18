# libspq

The C binding of the embedded engine: a shared library and static archive that expose
a subset of the libpq API under `SPQ…` / `spg_…` names. The consumer contract is
[docs/LIBSPQ.md](../../docs/LIBSPQ.md); the design of this directory is
[docs/design/LIBSPQ-CABI.md](../../docs/design/LIBSPQ-CABI.md).

This skeleton implements only the three version functions. The layers and invariants
below are the architectural contract for the remaining binding families.

## Layers

- `include/`: the public headers. `libspq-fe.h` is the libpq subset, `libspq-ext.h` the
  `SPQX` extensions, `libspq-compat.h` optional macros for the libpq names.
- C files: every public function, the immutable result blocks and their accessors, the
  wait loops, the fork guard, cancel, and callback delivery.
- Go files of this directory (package `main`): marshalling between C and package `spq`
  through hidden `spqgo_*` exports. They carry the build tag `libspq`, so `go build ./...`
  and `go test ./...` never compile this directory and never need a C compiler.
- `spq/`: the pure-Go client that implements the behavior
  ([docs/design/LIBSPQ-CLIENT.md](../../docs/design/LIBSPQ-CLIENT.md)).

## Invariants

- The shared library exports only `SPQ*` and `spg_*` symbols (`exports.map`).
- A result is immutable C memory: its accessors and `SPQclear` never enter Go.
- No application thread waits inside Go, except `SPQputCopyData` for queue space.
- Nothing enters Go in a process forked after the library was loaded.
- `SPQcancel` is async-signal-safe C.
- Notice callbacks run in C on the calling thread after the Go call has returned.
- One C file, one Go file and one test file per function family; `spq_int.h` is the
  only shared private header.

## Building

Both standalone targets below need Linux, cgo and a C11 compiler; `libspq-check`
also needs `g++` with C++17 support. Neither is part of `make quickcheck`.

## Testing

```sh
make libspq         # build/libspq/lib/libspq.so, libspq.a, build/libspq/include/*.h
make libspq-check   # the same, then the symbol check and the C and C++ tests
```

The C++ tests in `tests/` use the vendored doctest header (`tests/third_party/`). They
check the C API, not SQL features. The skeleton checks the three version functions;
later families cover states, ownership, ordering, error reporting, descriptors,
threads and fork. Select the implemented build family with:

```sh
build/libspq/spq_tests --test-case='build:*'
```

Package `spq` has ordinary Go tests: `make check RUN='^TestSPQ'`.
