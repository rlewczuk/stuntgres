# Spring JPA sample

The shop of [samples/spring](../spring/README.md) with Spring Data JPA and Hibernate
instead of plain JDBC. It is written for **PostgreSQL** and tested against **stuntgres**,
an in-process PostgreSQL 18 simulator. Flyway owns the schema; Hibernate never creates or
changes it.

## Run it

```sh
make sample-spring-jpa       # from the repository root
```

By hand: `make jdbc-install` once, then `cd samples/spring-jpa && mvn test`. See
[samples/spring](../spring/README.md#run-it) for what the install does.

## Files

| File | Purpose |
|---|---|
| `pom.xml` | `org.postgresql` for production, `stuntgres-jdbc` with scope `test` |
| `src/main/resources/application.yml` | Production configuration; the tests use it too |
| `db/bootstrap.sql` | Creates the two roles; run once by an administrator |
| `src/main/resources/db/migration/` | Flyway migrations: `V1` tables, `V2` grants |
| `Customer`, `Product`, `Order`, `OrderLine` | Entities mapped to the migrated tables |
| `*Repository.java`, `OrderService.java` | Spring Data repositories and the service |
| `DemoRunner.java` | Places one order when `shop.demo=true` |
| `src/test/java/.../DatabaseTest.java` | The only test setup stuntgres needs |
| `RepositoryTest`, `OrderServiceTest`, `PrivilegesTest` | The tests |

## Two database users

| Role | Used for | Configured by |
|---|---|---|
| `shop_owner` | Flyway; owns schema `public` and the tables | `spring.flyway.user` |
| `shop_app` | Hibernate and the connection pool | `spring.datasource.username` |

`db/bootstrap.sql` creates both and is run by an administrator: a DBA in production, the
test setup here. `V2__grants.sql` lists exactly what `shop_app` may do. It may not create
tables, delete orders or touch Flyway's history table, so Hibernate's automatic schema
creation could not work even if somebody switched it on.

## How it works

`DatabaseTest` creates a private in-process cluster for each test context with
`IsolatedCluster.create("shop")`, runs `db/bootstrap.sql` as `postgres`, and sets the
datasource URL, driver class and passwords through `@DynamicPropertySource`. The start
order is then the one of production:

1. Flyway migrates as `shop_owner`.
2. Hibernate starts as `shop_app` with `spring.jpa.hibernate.ddl-auto=validate`. It compares
   the entities with the migrated tables and fails on a difference. So every test run
   checks that migrations and entities agree.
3. Repositories and services work on the pool of `shop_app`.

`bootstrap.sql` has to run first, because stuntgres creates an unknown user as a superuser
when it first connects. `PrivilegesTest.applicationIsNotSuperuser` guards against that.

**What the mapping relies on.** Identity columns (`GenerationType.IDENTITY`), a composite
key as an embedded record (`OrderLine.Key` with `@MapsId`), a timestamp filled by the
database (`@Generated` on `Order.createdAt`), a pessimistic lock (`ProductRepository.lock`
is `SELECT ... FOR UPDATE`) and a JPQL aggregate (`OrderRepository.summaries`).

**Tests.** `RepositoryTest` is `@Transactional`, so each test is rolled back. It clears the
`EntityManager` before reading back; otherwise Hibernate would answer from its cache and
the database would not be tested. `OrderServiceTest` is not transactional, because it
tests the service's own commit and rollback. `PrivilegesTest` checks that creating a table,
deleting orders and reading the migration history fail with SQLSTATE `42501`, and that
`shop_owner` ran the migrations.

## Production: normal PostgreSQL

```sh
psql "$ADMIN_DATABASE_URL" -f db/bootstrap.sql      # once; change the passwords first
mvn package
SHOP_DB_URL=jdbc:postgresql://host/shop SHOP_APP_PASSWORD=shop_app \
SHOP_OWNER_PASSWORD=shop_owner java -jar target/shop-spring-jpa-0.1.0.jar --shop.demo=true
```

The packaged jar contains `org.postgresql` and no stuntgres.

## Using stuntgres in your own project

1. Run `make jdbc-install` and add `org.stuntgres:stuntgres-jdbc:0.1.0` with scope `test`.
2. Copy `DatabaseTest.java` and `db/bootstrap.sql`; let your Spring tests extend the class.
3. Keep `ddl-auto: validate` (or `none`) in the main configuration and do not override it in
   tests.
4. Nothing in the entities changes: Hibernate recognizes stuntgres as PostgreSQL and uses
   its PostgreSQL dialect.

## Pitfalls

- Assert the root `SQLException` and its SQLSTATE. A denied statement surfaces as
  `BadSqlGrammarException`, Hibernate's `AuthException` or `JpaSystemException`, depending
  on the API used.
- A duplicate key is a `DataIntegrityViolationException` here, and a
  `DuplicateKeyException` with plain JDBC.
- The pitfalls of [samples/spring](../spring/README.md#pitfalls) apply as well.

The driver contract is [docs/JDBC.md](../../docs/JDBC.md).
