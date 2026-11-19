# stuntgres for Python

This directory holds the PEP 249 driver for the embedded stuntgres engine, built
on [libspq](../../docs/LIBSPQ.md) with `ctypes`. It uses only the standard library,
requires CPython 3.10 or newer, and is under construction.

## Testing

```sh
python3 bindings/cpython/tools/runtests.py --mode <unit|oracle|server|native> [selector ...]
```

| Mode | Needs | Runs |
|---|---|---|
| `unit` | nothing | Tests whose class needs no native library. |
| `oracle` | Docker, the pinned image | Every test: real libpq 18.6 against PostgreSQL 18.6 in a container (9.4). |
| `server` | Go, and Docker once (9.3) | Every test: real libpq 18.6 against `cmd/stuntgres` (9.5). |
| `native` | `build/libspq/lib/libspq.so` | Every test: libspq (9.7). Exists after CPYTHON-TEST-03-NATIVE. |
