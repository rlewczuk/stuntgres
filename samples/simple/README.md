# Plain Go sample

A small shop written against **PostgreSQL through `database/sql`**, tested against
**stuntgres**: an in-process PostgreSQL 18 simulator. No server, container or port is
involved, and every test gets its own empty database in a few milliseconds.

## Run it

```sh
make sample-simple                           # from the repository root
cd samples/simple && go test ./...           # the same by hand
```

The sample is its own Go module, so its dependencies (pgx) stay out of the root module.

## Files

| File | Purpose |
|---|---|
| `schema.sql` | The tables; the same file is used in production and in tests |
| `store.go` | Application code over `*sql.DB`; imports no driver |
| `cmd/shop/main.go` | Production entry point; the only place that imports pgx |
| `fixture_test.go` | The fixture; the only place that imports stuntgres |
| `store_test.go` | The tests |

## How it works

**The application receives its pool.** `NewStore(db *sql.DB)` does not know which driver
is behind the pool. Both drivers use PostgreSQL's `$1` placeholders, so the SQL is the
same.

**The fixture is five lines of work.** `newTestStore` in `fixture_test.go`:

1. `stuntgres.NewDriver()` creates a driver. Its databases exist only in this driver, in
   memory, and are collected with it.
2. `OpenConnector("shop")` names a database. The name is an arbitrary key: the same key on
   the same driver is the same data, another key or driver shares nothing.
3. `sql.OpenDB(connector)` gives an ordinary `*sql.DB`.
4. `ExecContext` without arguments runs the whole `schema.sql` script.
5. `t.Cleanup` closes the pool.

Every test has its own driver, so all of them call `t.Parallel()` and none cleans up data.

**The database enforces the rules.** `TestAddProductRejectsNegativePrice` and
`TestPlaceOrderRollsBackWhenOutOfStock` depend on CHECK constraints and on a real
transaction rollback, not on mocks.

**Errors are read by SQLSTATE.** `sqlState` in `store.go` uses
`errors.As(err, &e)` with `interface{ SQLState() string }`. Both pgx and stuntgres errors
have that method, so the same code recognizes a unique violation (`23505`) with either.

## Production: normal PostgreSQL

```sh
psql "$DATABASE_URL" -f schema.sql
DATABASE_URL=postgres://user:password@host/shop go run ./cmd/shop
```

Run this in `samples/simple`. `go list -deps ./cmd/shop` does not contain stuntgres.

## Using stuntgres in your own project

1. stuntgres is not published yet. Add it from a checkout:

   ```sh
   go mod edit -require=stuntgres@v0.0.0 -replace=stuntgres=../path/to/stuntgres
   go mod tidy
   ```

2. Accept a `*sql.DB` (or an interface) in your code instead of opening it inside.
3. Copy `fixture_test.go` and replace the schema file with yours.
4. Import stuntgres only from `_test.go` files, so it never reaches your binary.

## Pitfalls

- Compare times with `Equal`: stuntgres returns UTC, pgx the local zone.
- Assert SQLSTATE rather than message text; the drivers prefix messages differently.
- Use `RETURNING id`; like other PostgreSQL drivers, `LastInsertId` is not supported.
- Text sorts by the C collation; a server may use another one.
- A test binary has its own memory: data is not shared between packages or processes.
- If creating a schema is slow, build it once and `Dump`/`Restore` it per test; see
  [docs/FIXTURES.md](../../docs/FIXTURES.md).

To test several database users, see [samples/gorm](../gorm/README.md). The driver contract
is [docs/DRIVER.md](../../docs/DRIVER.md).
