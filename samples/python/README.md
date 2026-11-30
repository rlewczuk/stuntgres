# Python sample

A small shop written for **PostgreSQL through psycopg 3**, tested against **stuntgres**:
an in-process PostgreSQL 18 simulator. No server, container or port is involved, and
every test gets its own empty database in a few milliseconds.

## Run it

From the repository root:

```sh
make sample-python
```

This builds the wheel, creates a virtual environment in `.cswd/venv/samples-python`
(ignored by git), installs pytest and the wheel there, and runs the tests. By hand:

```sh
make cpython                                            # build/cpython/dist/stuntgres-*.whl
python3 -m venv .cswd/venv/samples-python
.cswd/venv/samples-python/bin/pip install -r samples/python/requirements-dev.txt
.cswd/venv/samples-python/bin/pip install --force-reinstall --no-index build/cpython/dist/stuntgres-*.whl
cd samples/python && ../../.cswd/venv/samples-python/bin/python -m pytest
```

`--force-reinstall` matters after rebuilding: the version number stays `0.1.0`, so pip
would otherwise keep the old wheel.

## Files

| File | Purpose |
|---|---|
| `schema.sql` | The tables; the same file is used in production and in tests |
| `shop/store.py` | Application code; imports no database driver |
| `shop/__main__.py` | Production entry point; the only place that imports psycopg |
| `tests/conftest.py` | The fixtures; the only setup stuntgres needs |
| `tests/test_store.py` | The tests |
| `requirements.txt`, `requirements-dev.txt` | Production and test dependencies, kept apart |

## How it works

**The application receives its connection.** `Store(conn)` never opens one, so nothing
in it depends on where the connection comes from. The stuntgres driver follows the
psycopg 3 API (`execute`, `%s` parameters, `transaction()`, `fetchone()`), so one `Store`
works with both.

**The fixtures build the database.** `tests/conftest.py` has three small layers:

1. `conninfo` calls `stuntgres.testing.temp_cluster()`, which names a new in-process
   cluster. Nothing exists before the first connection, and the cluster is dropped when
   the test ends.
2. `conn` connects and runs `schema.sql`. `execute()` without parameters accepts a whole
   script.
3. `store` wraps the connection in the application's class.

Pytest runs these again for every test, so tests never see each other's data and need no
clean-up. Two connections with the same `conninfo` do share data;
`test_connections_to_one_conninfo_share_data` shows this.

**The database enforces the rules.** Constraints, locks and transactions are executed by
stuntgres, not mocked. Failures are raised as PostgreSQL errors with the same SQLSTATE
and constraint name a server would report (`test_duplicate_sku_is_rejected_by_the_database`).

## Production: normal PostgreSQL

```sh
pip install -r requirements.txt
psql "$DATABASE_URL" -f schema.sql
DATABASE_URL=postgresql://user:password@host/shop python -m shop
```

Run this in `samples/python`. stuntgres is not installed or imported here.

## Using stuntgres in your own project

1. Build the wheel and install it next to your test tools, never in your production
   requirements. It needs Linux with glibc and CPython 3.10 or newer.
2. Pass connections into your code instead of opening them deep inside it.
3. Copy `tests/conftest.py` and replace the schema path.
4. Catch database errors by `exc.sqlstate` in application code. The exception classes
   of the two drivers are separate, so `except psycopg.errors.UniqueViolation` does not
   catch a stuntgres error.

## Pitfalls

- `with stuntgres.connect(...) as conn` **closes** the connection at the end, as in
  psycopg. Inside application code use `conn.transaction()`.
- Close every connection before a test ends, or dropping the cluster fails.
- Passwords are accepted and not checked. A user that does not exist is created as a
  superuser. See [samples/gorm](../gorm/README.md) for testing restricted users.
- Data lives in one process: each `pytest-xdist` worker has its own databases. Do not
  fork after the first connection.
- If loading a large schema is slow, load it once, keep `conn.dump()`, and call
  `conn.restore(...)` in each test.

The full driver contract is [docs/CPYTHON.md](../../docs/CPYTHON.md).
