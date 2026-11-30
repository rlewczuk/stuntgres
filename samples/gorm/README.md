# GORM sample

A small shop written with **GORM for PostgreSQL**, with plain SQL migrations run by
[goose](https://github.com/pressly/goose), tested against **stuntgres**: an in-process
PostgreSQL 18 simulator. It also separates the user that migrates from the user the
application runs as, and tests that the application user cannot do more than it should.

## Run it

```sh
make sample-gorm                             # from the repository root
cd samples/gorm && go test ./...             # the same by hand
```

The sample is its own Go module, so GORM, goose and pgx stay out of the root module.

## Files

| File | Purpose |
|---|---|
| `bootstrap.sql` | Creates the two roles; run once by an administrator |
| `migrations/*.sql` | Tables, then grants; plain SQL with goose `Up`/`Down` markers |
| `migrate.go` | Runs the embedded migrations on a given pool |
| `models.go`, `store.go` | Application code over `*gorm.DB`; imports no driver |
| `cmd/shop/main.go` | Production entry point: migrates, then places one order |
| `fixture_test.go` | The fixture; the only place that imports stuntgres |
| `store_test.go`, `migrate_test.go`, `privileges_test.go` | The tests |

## Two database users

| Role | Used for | Rights |
|---|---|---|
| `shop_owner` | Migrations | Owns schema `public` and every table it creates |
| `shop_app` | The application | Only what `migrations/00003_grants.sql` grants |

Roles are not part of the migrations: the migrating user should not be able to create
users. `bootstrap.sql` is run by an administrator, a DBA in production and the fixture in
tests. The passwords in it are examples. `shop_app` may not create tables, may not delete
orders, and gets nothing on goose's history table. Identity columns need no sequence
grants.

## How it works

`newTestDB` in `fixture_test.go` repeats the production sequence for every test:

1. `stuntgres.NewDriver()` creates a private in-memory cluster, including its roles.
2. `OpenConnector("shop")` connects as the superuser `postgres` and runs `bootstrap.sql`.
3. `OpenConnectorAs("shop", "shop_owner")` connects to the same database as the owner, and
   `Migrate` runs goose on that pool.
4. `OpenConnectorAs("shop", "shop_app")` gives the pool the application uses.
   `postgres.Config{Conn: pool}` hands it to GORM in place of a DSN.

`OpenConnectorAs` needs no password, but the role must exist and have `LOGIN`. From then
on its privileges are enforced as on a server.

**Privilege tests.** `privileges_test.go` first makes sure the test is meaningful: the
connected role is `shop_app` and is not a superuser. It then checks that creating a table,
deleting orders and reading `goose_db_version` each fail with SQLSTATE `42501`
(insufficient privilege), and that a denied statement rolls its transaction back. If
somebody widens `00003_grants.sql`, these tests fail.

**Migration test.** `migrate_test.go` runs all migrations up, down and up again as
`shop_owner`, so the `Down` sections and the owner's rights are tested too.

## Production: normal PostgreSQL

```sh
psql "$ADMIN_DATABASE_URL" -f bootstrap.sql          # once; change the passwords first
MIGRATION_DATABASE_URL=postgres://shop_owner:owner-secret@host/shop \
DATABASE_URL=postgres://shop_app:app-secret@host/shop \
go run ./cmd/shop
```

Run this in `samples/gorm`. The entry point uses pgx for goose and GORM's ordinary
`postgres.Open(dsn)`; stuntgres is not in its dependencies.

## Using stuntgres in your own project

1. Add stuntgres from a checkout (see [samples/simple](../simple/README.md)).
2. Accept a `*gorm.DB` in your code, and a `*sql.DB` in your migration function.
3. Copy `fixture_test.go`; replace the role names, `bootstrap.sql` and migrations.
4. Copy `privileges_test.go` and list the statements your application must not run.

Another migration tool works the same way if it accepts a `*sql.DB`.

## Pitfalls

- Run `bootstrap.sql` before the first `OpenConnectorAs` connection.
- Do not use GORM's `TranslateError` if you read SQLSTATE: GORM then hides errors that do
  not come from pgx.
- GORM's `AutoMigrate` on an existing table and `Migrator().ColumnTypes` fail with a pool
  that is not pgx. Use SQL migrations, as here.
- Let the database fill timestamps (`autoCreateTime:false;default:now()` in `models.go`),
  otherwise GORM writes the client's clock.
- Use a fresh variable for `First`: if its ID is already set, GORM adds it to the filter.
- A migration tool run as a role without rights may retry for seconds before it fails.
- If migrations get slow, migrate once and `Dump`/`Restore` per test. Create the roles
  first, they are not part of a dump; see [docs/FIXTURES.md](../../docs/FIXTURES.md).
