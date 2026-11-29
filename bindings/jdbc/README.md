# stuntgres JDBC driver

`bindings/jdbc` is the JDBC driver of stuntgres: Maven artifact
`org.stuntgres:stuntgres-jdbc:0.1.0`, Java 17, no runtime dependencies. It runs the
engine inside the JVM through the C library libspq ([docs/LIBSPQ.md](../../docs/LIBSPQ.md))
and a small JNI shim. Towards the application it behaves as pgjdbc 42.7 behaves against
PostgreSQL 18.

The consumer contract is [docs/JDBC.md](../../docs/JDBC.md). Internal design is in
[docs/design/JDBC-NATIVE.md](../../docs/design/JDBC-NATIVE.md) (build, native layer, test
harness), [JDBC-TYPES.md](../../docs/design/JDBC-TYPES.md) (SQL text and type conversion),
[JDBC-CORE.md](../../docs/design/JDBC-CORE.md) (driver, connection, statements, result
sets), [JDBC-METADATA.md](../../docs/design/JDBC-METADATA.md) (`DatabaseMetaData`) and
[JDBC-FEATURES.md](../../docs/design/JDBC-FEATURES.md).

## Getting the jar

From the repository root:

```sh
make jdbc    # build/libspq, the shim and build/jdbc/stuntgres-jdbc-0.1.0.jar
```

The target depends on `make libspq`. It needs a JDK 17 or newer (`JAVA_HOME`), Maven with
the pinned plugins in the local repository (the build runs `mvn -o`), a C compiler, and Go
with cgo. The jar is not published to a repository.

## Usage

`IsolatedCluster.create()` owns a private cluster name, and `cluster.url()` is
`jdbc:stuntgres://<cluster-name>:5432/test`. The driver is registered through
`META-INF/services/java.sql.Driver`, so `Class.forName` is not needed.

```java
try (IsolatedCluster cluster = IsolatedCluster.create();
     Connection connection = DriverManager.getConnection(cluster.url());
     ResultSet rows = connection.createStatement().executeQuery("select 1 as n")) {
    rows.next();                       // rows.getInt("n") == 1
}                                      // the cluster is dropped when the block ends
```

## Layout

| Path | Responsibility |
|---|---|
| `pom.xml`, `Makefile` | The build. Always go through the Makefile. |
| `src/main/java/org/stuntgres` | The driver, `IsolatedCluster`, the mirrored `PG*` API and its packages (`core`, `jdbc`, `ds`, `xa`, `copy`, `largeobject`, `geometric`, `xml`, `util`); `pq` is the native-method face. |
| `src/main/c` | The JNI shim `libstuntgres_jni.so`: one C file per function family and two private headers; it `dlopen`s libspq. |
| `src/main/resources`, `src/main/resources-filtered` | The service file and version properties. |
| `src/test/java`, `src/test/c` | JUnit 5 tests and the stand-in libraries. |
| `tools` | JDK, JNI and jar checks, the mode scripts and the jar smoke. |
| `target` | All build output; ignored by Git. |

## Testing

```sh
make -C bindings/jdbc check MODE=<unit|reference|oracle|server|native> [TEST=<selector>]
```

`MODE` defaults to `unit`. `reference` and `oracle` need Docker, `server` needs Go and
(once) Docker for the libpq 18.6 extraction, `native` needs
`build/libspq/lib/libspq.so`. `TEST` is a Surefire selector: a class (`SkeletonTest`), a
method (`SkeletonTest#modeIsPassed`) or a pattern (`Pq*Test`). The JDK is `JAVA_HOME`, or
the JDK of the `java` on `PATH`; it must be 17 or newer. The last line of a run is
`stuntgres-jdbc: mode=<mode> tests=<n> failures=<n> errors=<n> skipped=<n>`.

`make jdbc-check` from the repository root builds the jar and runs the unit and native
suites plus a smoke test of the jar alone; `REFERENCE=1` adds reference and oracle mode,
`SERVER=1` adds server mode. Shared test policy is in
[docs/TESTING.md](../../docs/TESTING.md#placement-policy).
