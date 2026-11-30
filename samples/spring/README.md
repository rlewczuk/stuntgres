# Spring JDBC sample

A small Spring Boot shop written for **PostgreSQL** with plain Spring JDBC (`JdbcClient`)
and Flyway, tested against **stuntgres**: an in-process PostgreSQL 18 simulator. Tests need
no server, container or port. Flyway runs as one database user, the application as
another, and tests check that the application user cannot do more than it should.

## Run it

```sh
make sample-spring           # from the repository root
```

This builds the JDBC driver, installs it into the local Maven repository and runs the
tests. By hand:

```sh
make jdbc-install            # org.stuntgres:stuntgres-jdbc:0.1.0 into ~/.m2
cd samples/spring && mvn test
```

Use `make jdbc-install`, not `mvn install`: the jar must contain the native libraries of
your platform (Linux, glibc). Java 17 or newer is required.

## Files

| File | Purpose |
|---|---|
| `pom.xml` | `org.postgresql` for production, `stuntgres-jdbc` with scope `test` |
| `src/main/resources/application.yml` | Production configuration; the tests use it too |
| `db/bootstrap.sql` | Creates the two roles; run once by an administrator |
| `src/main/resources/db/migration/` | Flyway migrations: `V1` tables, `V2` grants |
| `*Repository.java`, `OrderService.java` | Application code; knows nothing about stuntgres |
| `DemoRunner.java` | Places one order when `shop.demo=true` |
| `src/test/java/.../DatabaseTest.java` | The only test setup stuntgres needs |
| `RepositoryTest`, `OrderServiceTest`, `PrivilegesTest` | The tests |

## Two database users

| Role | Used for | Configured by |
|---|---|---|
| `shop_owner` | Flyway; owns schema `public` and the tables | `spring.flyway.user` |
| `shop_app` | The application's connection pool | `spring.datasource.username` |

Roles are not created by migrations, because the migrating user should not be able to
create users. `db/bootstrap.sql` is run by an administrator: a DBA in production, the
test setup here. `V2__grants.sql` lists exactly what `shop_app` may do. It may not create
tables, delete orders or touch Flyway's history table. Identity columns need no grants on
sequences. No `spring.flyway.url` is set: Flyway takes the URL and driver from the
datasource and only changes the user.

## How it works

`DatabaseTest` is the base class of every Spring test. Its `@DynamicPropertySource` method
runs once for each test context, before the context starts:

1. `IsolatedCluster.create("shop")` makes a private in-process database cluster.
2. It connects as the superuser `postgres` and runs `db/bootstrap.sql`.
3. It sets the datasource URL and the driver class `org.stuntgres.Driver`. Spring Boot
   cannot guess the driver from a `jdbc:stuntgres:` URL.
4. It supplies password values, since the production configuration reads them from
   environment variables. stuntgres does not check them.

Spring Boot then starts as in production: Flyway migrates as `shop_owner`, the pool
connects as `shop_app`. User names come from `application.yml`, so the tests exercise the
real configuration.

**The order matters.** stuntgres creates an unknown user as a superuser when it first
connects. If the application connected before `bootstrap.sql` ran, the privilege tests
would prove nothing. `PrivilegesTest.applicationIsNotSuperuser` guards against that.

**Isolation.** Tests with the same configuration share one context and one database.
`RepositoryTest` is `@Transactional`, so Spring rolls each test back. `OrderServiceTest`
tests real commits and rollbacks, so it uses different data in each test. The cluster is
not closed: the cached context uses it until the JVM ends.

**Privilege tests.** `PrivilegesTest` checks that creating a table, deleting orders and
reading the migration history each fail with SQLSTATE `42501`. It looks at the root cause
rather than at Spring's exception class, which depends on the API used.

## Production: normal PostgreSQL

```sh
psql "$ADMIN_DATABASE_URL" -f db/bootstrap.sql      # once; change the passwords first
mvn package
SHOP_DB_URL=jdbc:postgresql://host/shop SHOP_APP_PASSWORD=shop_app \
SHOP_OWNER_PASSWORD=shop_owner java -jar target/shop-spring-0.1.0.jar --shop.demo=true
```

The packaged jar contains `org.postgresql` and no stuntgres. Test-scope dependencies must
still be resolvable to build it, so the build machine needs `make jdbc-install`.

## Using stuntgres in your own project

1. Run `make jdbc-install` and add `org.stuntgres:stuntgres-jdbc:0.1.0` with scope `test`.
   Keep `org.postgresql:postgresql` as it is.
2. Copy `DatabaseTest.java` and point it at your bootstrap script. If you have one user
   only, remove the script and the Flyway properties, and set
   `spring.datasource.username` to `postgres`.
3. Let your Spring tests extend `DatabaseTest`.
4. Copy `PrivilegesTest.java` and list the statements your application must not run.

## Pitfalls

- Do not set `spring.flyway.url`: Flyway chooses the database type by URL prefix and does
  not know `jdbc:stuntgres:`. With a datasource it uses the product name, `PostgreSQL`.
- `flyway-database-postgresql` must be a dependency, as in production.
- A migration with `COPY ... FROM STDIN` needs classes of `org.postgresql` and fails.
- Do not close the cluster while the pool is open; it fails with SQLSTATE `55006`.
- Data lives in one JVM: Surefire forks do not share it.
- The server version is reported as 18.0.

The driver contract is [docs/JDBC.md](../../docs/JDBC.md).
