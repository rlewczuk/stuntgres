# stuntgres JDBC driver

`bindings/jdbc` is the JDBC driver of stuntgres: Maven artifact
`org.stuntgres:stuntgres-jdbc`, Java 17, no runtime dependencies. It runs the engine
inside the JVM through the C library libspq ([docs/LIBSPQ.md](../../docs/LIBSPQ.md))
and a small JNI shim.

**Status.** The driver is being built by the `JDBC-*` catalog parts. The design of
this directory is [docs/design/JDBC-NATIVE.md](../../docs/design/JDBC-NATIVE.md).

## Layout

| Path | Content |
|---|---|
| `pom.xml`, `Makefile` | The build. Always go through the Makefile. |
| `src/main/java/org/stuntgres/pq` | Java face of the shim; the only package with native methods. |
| `src/main/c` | The JNI shim `libstuntgres_jni.so`: one C file per function family, one private header. |
| `src/test/java`, `src/test/c` | JUnit 5 tests and the stand-in libraries of the loader tests. |
| `tools` | Scripts the Makefile runs: JDK check, JNI check, test modes. |
| `target` | All build output; ignored by Git. |

## Testing

```sh
make -C bindings/jdbc check MODE=<unit|reference|oracle|server|native> [TEST=<selector>]
```

`MODE` defaults to `unit`. `reference` and `oracle` need Docker, `server` needs Go and
(once) Docker, `native` needs `build/libspq/lib/libspq.so`. `TEST` is a Surefire
selector: a class (`SkeletonTest`), a method (`SkeletonTest#modeIsPassed`) or a pattern
(`Pq*Test`). The JDK is `JAVA_HOME`, or the JDK of the `java` on `PATH`; it must be 17
or newer. The last line of a run is
`stuntgres-jdbc: mode=<mode> tests=<n> failures=<n> errors=<n> skipped=<n>`.
