# JDBC-NATIVE: foundation of the JDBC driver

Design for catalog part JDBC-DESIGN-NATIVE. It specifies everything below the JDBC
classes of the stuntgres JDBC driver in `bindings/jdbc`: the build, the C JNI shim, the
Java package `org.stuntgres.pq`, the native loader and the JUnit 5 test harness with its
four modes. [docs/LIBSPQ.md](../LIBSPQ.md) is the contract of the C library the driver
runs on; [LIBSPQ-CABI.md](LIBSPQ-CABI.md) fixes its names, values and prototypes. Where
this document says "CABI n.n" it means that section of LIBSPQ-CABI.md.

Statements marked **(measured)** were observed in scratch code on 2026-11-11 on the tree
at commit `0c704a82ce` with JDK 17.0.13 and 21.0.6 (Temurin), gcc 13.3, go 1.27.1,
Maven 3.9.9, PostgreSQL 18.6 from the pinned image and pgjdbc 42.7.13 (section 12).
Unchanged complete-file blocks are the files that ran in those experiments unless
their introduction says "not run". **JDBC-PQ-00-JNI-ERROR-CONTRACT** subsequently
corrects the failure contracts and complete templates in sections 4–7 and 9, the
caller in 11.3 and the affected owning instructions. Those corrected templates are
design/prototype source, not production implementations or the source measured on
2026-11-11. Original measured observations and section 12 provenance remain historical;
this repair's separate candidate proof does not retroactively certify them. JNI 17
[Functions, chapter 4](https://docs.oracle.com/en/java/javase/17/docs/specs/jni/functions.html)
permits applicable NULL returns without an exception; no spontaneous VM failure was
observed. Completed DESIGN-NATIVE and HEADER statuses/history are not reopened.

The owner's decisions J1 to J12 and the architecture points B1 to B15 of the approved
plan are fixed and are not repeated here. The code, the scripts and the tests of this
document were written for it; pgjdbc and OpenJDK were read and run only to learn
observable behavior.

## 1. Purpose, layering, layout

```
org.stuntgres.Driver, org.stuntgres.jdbc.*, org.stuntgres.core.*      later design parts
        │ PqConnection, PqResult, PqCancel, PqNotice, PqNotification, PqException
org.stuntgres.pq                     the only package with native methods (section 9)
        │ JNI: 35 native methods (section 5)
libstuntgres_jni.so                  the shim, C11, src/main/c (sections 4 to 7)
        │ dlopen + dlsym with a symbol prefix; no link-time dependency
libspq.so ("SPQ")      |      libpq.so.5 of PostgreSQL 18 ("PQ", tests only)
```

### 1.1 Fixed points and what the experiments did to them

| # | Fixed point | Result |
|---|---|---|
| F1 | **Coexistence.** A Go c-shared library and HotSpot work in one process. | Confirmed on both JDKs with no remedy (section 2). |
| F2 | **Layout.** `bindings/jdbc` holds `README.md`, `pom.xml`, `Makefile`, `.gitignore`, `src/main/java`, `src/main/c`, `src/main/resources`, `src/test/java`, `src/test/resources`, `tools`; no Go file; all output under `bindings/jdbc/target`. | Kept. Added: `src/main/resources-filtered` (the one filtered resource) and `src/test/c` (stand-in libraries of the loader tests). Directories without a file yet (`src/main/resources`, `src/test/resources`) are created by the first part that puts a file there; nothing depends on their existence **(measured: Maven skips a missing resource directory)**. |
| F3 | **pom.xml** written once, completely. | Kept; one finding changed its content: the JDK that compiles and runs the tests is named by the property `stuntgres.jdk.home`, because the `mvn` launcher of a host may pin its own JDK (3.3). No later part edits `pom.xml`. |
| F4 | **Makefile** written once, completely, targets `shim`, `compile`, `check`, `clean`. | Kept; added target `jar` (the jar with the native files, used later by `make jdbc`) and the internal targets `jdk` and `test-natives`. No later part edits it. |
| F5 | **Shim loading** by `dlopen` and `dlsym` with a prefix, signals blocked, one selected target identity per cooperative process. | The original experiments measured sequential loading and same-name refusal, not concurrent or renamed-copy exclusion. Section 4.2 defines binding-owned single-flight admission across compatible classloaders, with all external work physically unlocked. Flags remain `RTLD_NOW` and `RTLD_LOCAL`; dependencies may be opened first. Only one prefix is passed: the shim binds no `spg_` function. |
| F6 | **JNI surface**: blocking functions only, no critical regions, no upcalls except constructors. | Kept. **Redesigned:** connect uses `connectStart`, installs the notice receiver, then drives `connectPoll` itself (7.1, experiment 10): with the blocking connect function a notice raised while the session starts is printed to `stderr`. **Extended:** parameters carry a format (text or binary) and a length, because pgjdbc's observable answer to a NUL character in a string parameter can only be reproduced with a binary-format value (5.6, experiment 7). |
| F7 | **Result copy**: one native call, one Java object, `clear` on every path. | Confirmed: 0.6 ms for 100,000 values against 3.9 to 5.1 ms with a JNI call per value (section 6). |
| F8 | **Notices** queued in C, drained by Java. | Kept; the receiver is installed before the session starts (see F6). |
| F9 | **Handles**: a `long` in one wrapper, idempotent close, a `Cleaner` as fallback. | Kept; every method that passes a handle to native code ends with `Reference.reachabilityFence(this)` (9.1). |
| F10 | **One exception type** for failures of the boundary. | Kept: `PqException` with a kind. **Extended** by three kinds: `CALL_FAILED` (a library function reported failure without a result), `CONNECT_FAILED` and `UNSUPPORTED` (9.3). |
| F11 | **Loader**: system property, else resources extracted to a private directory. | Kept (section 8). The directory is named after the checksums of the files; a second class loader gets a private copy of the shim; `libspq.so` is mapped once. |
| F12 | **Harness**: four modes through `make -C bindings/jdbc check MODE=...`. | Kept (section 10). A script starts and removes the PostgreSQL container; the test JVM starts the stuntgres server processes, and the script removes whatever is left. Isolation: a database per test class in every mode but native. |
| F13 | **JDK 17 and 21.** | The scratch suite passes on both; a run uses the JDK of `JAVA_HOME`. |
| F14 | **Parallelism**: one C file, one Java file, one test file per family and part. | Kept: the connection class is a chain of abstract classes, one file per part, with stub files (11.2). |

### 1.2 Files of this foundation

Paths are relative to `bindings/jdbc`. "Owner" is the part that creates the file; a file
marked *stub* is created by one part and replaced as a whole by its owner (11.2).

| File | Responsibility | Owner |
|---|---|---|
| `README.md` | Contract of the directory. | BUILD-01 |
| `.gitignore` | The single line `/target/`. | BUILD-01 |
| `pom.xml` | Maven build (3.1). | BUILD-01 |
| `Makefile` | Entry point of every build and test run (3.2). | BUILD-01 |
| `tools/check_jdk.sh` | Fails unless `JAVA_HOME` is a JDK 17 or newer. | BUILD-01 |
| `tools/check_jni.sh` | Native declarations and exported C functions agree. | BUILD-01 |
| `tools/stage_natives.sh` | Stages the native files of `make jar`. | BUILD-01 |
| `src/main/java/org/stuntgres/pq/package-info.java` | Package documentation. | BUILD-01 |
| `src/main/resources-filtered/org/stuntgres/version.properties` | `version=${project.version}`. | BUILD-01 |
| `tools/run_mode.sh` | Runs Maven for one mode; starts and stops the mode's backend. | BUILD-02 |
| `src/test/java/org/stuntgres/testing/UnitTest.java`, `Mode.java`, `Waits.java`, `ChildJvm.java` | Tag of unit tests, the mode, bounded waits, child JVMs. | BUILD-02 |
| `src/test/java/org/stuntgres/testing/SkeletonTest.java`, `WaitsTest.java`, `ChildJvmTest.java` | Tests of the above. | BUILD-02 |
| `src/main/java/org/stuntgres/pq/ConnStatus.java`, `ExecStatus.java`, `TransactionStatus.java`, `DiagField.java`, `Feature.java` | Constants (9.2). | PQ-01A |
| `src/main/java/org/stuntgres/pq/PqException.java`, `PqText.java`, `Conninfo.java`, `PqNotice.java`, `PqNotification.java` | Exception, text helpers, value classes (9.3). | PQ-01B |
| `src/main/c/sjni.h` | The private header, complete (4.1). | PQ-02A |
| `src/main/c/sjni_check.c` | Compile-time ties between the header and the Java constants. | PQ-02A |
| `src/main/c/sjni_util.c` | Helpers of every C file; defines the function table. | PQ-02B |
| `src/test/c/fakepq.c`, `tools/build_test_natives.sh` | Stand-in target libraries of the unit tests. | PQ-02B |
| `src/main/c/sjni_load.c`, `sjni_load_broker.c`, private `sjni_load_broker.h`, `src/main/java/org/stuntgres/pq/PqLibrary.java` | Cooperative target admission and per-shim immutable publication (4.2,9.4); four-file owner cap1114. | PQ-02C |
| `src/main/java/org/stuntgres/pq/NativeLoader.java` | The loader (section 8). | PQ-03A |
| `src/main/java/org/stuntgres/pq/NativeExtractor.java` | Extraction of the native files of the class path. | *stub* PQ-03A, PQ-03B |
| `src/test/resources/org/stuntgres/pq/loader-fault-agent.c`, `loader-version-fixture.c` | Readable fault-agent/typed-version test sources; copied only into owned temporary compiler directories (11.3), counted as code. | PQ-03A |
| `src/test/java/org/stuntgres/testing/DatabaseTest.java`, `ReferenceToo.java`, `NativeOnly.java`, `DatabaseExtension.java`, `Backend.java`, `Props.java`, `TestDatabase.java` | Support API of database tests (10.6). | TEST-01A |
| `src/test/java/org/stuntgres/testing/Modes.java`, `RequiresFeature.java`, `GateCondition.java` | The two gates (10.7). | TEST-01G |
| `tools/oracle-image.txt`, `tools/oracle_container.sh`, `tools/libpq18.sh`, `tools/mode_reference.sh`, `tools/mode_oracle.sh`, `src/test/java/org/stuntgres/testing/ContainerBackend.java` | Reference and oracle mode (10.3, 10.4). | TEST-01B |
| `tools/mode_server.sh`, `src/test/java/org/stuntgres/testing/ServerBackend.java`, `src/test/java/org/stuntgres/testing/ServerModeTest.java` | Server mode (10.5, 11.3); exact code597/tests81, tmp proof1019, TOTAL1697 not doubled; sole SHA-bound nonshipping769 cap (11.3). | TEST-01C |
| `src/main/c/sjni_conn.c`, `src/main/java/org/stuntgres/pq/ConnBase.java` | Connect, finish, status, error message. | PQ-04A |
| `src/main/java/org/stuntgres/pq/HandleRelease.java` | Release of a handle; with a `Cleaner` after PQ-13. | *stub* PQ-04A, PQ-13 |
| `src/main/c/sjni_notice.c` | Notice receiver and queue. | *stub* PQ-04A, PQ-08 |
| `src/main/c/sjni_session.c`, `src/main/java/org/stuntgres/pq/ConnSession.java`, `PqConnection.java` | Session accessors; the public connection class. | PQ-04B |
| `src/main/java/org/stuntgres/pq/ConnNotices.java` | `takeNotices`. | *stub* PQ-04B, PQ-08 |
| `src/main/java/org/stuntgres/pq/ConnExec.java`, `src/main/c/sjni_exec.c` | Simple execution. | *stub* PQ-04B (Java), PQ-06A |
| `src/main/java/org/stuntgres/pq/ConnParams.java`, `src/main/c/sjni_params.c` | Parameterized execution. | *stub* PQ-04B (Java), PQ-06B |
| `src/main/java/org/stuntgres/pq/ConnPrepared.java`, `src/main/c/sjni_prepared.c` | Prepared statements. | *stub* PQ-04B (Java), PQ-07 |
| `src/main/java/org/stuntgres/pq/ConnNotify.java`, `src/main/c/sjni_notify.c` | Notifications. | *stub* PQ-04B (Java), PQ-10 |
| `src/main/java/org/stuntgres/pq/ConnCopy.java`, `src/main/c/sjni_copy.c` | COPY. | *stub* PQ-04B (Java), PQ-11 |
| `src/main/java/org/stuntgres/pq/ConnEscape.java`, `src/main/c/sjni_escape.c` | Escaping, client encoding. | *stub* PQ-04B (Java), PQ-12 |
| `src/main/java/org/stuntgres/pq/PqResult.java` | The result object (6.1). | PQ-05A |
| `src/main/c/sjni_result.c`, `src/main/java/org/stuntgres/pq/ResultCopy.java` | The result copy (6.2). | PQ-05B |
| `src/main/c/sjni_cancel.c`, `src/main/java/org/stuntgres/pq/PqCancel.java` | The cancel handle. | PQ-09 |
| `src/main/c/sjni_cluster.c`, `src/main/java/org/stuntgres/pq/PqCluster.java`, `src/test/c/fake_cluster.c` | `SPQXversion`, `SPQXclusterDrop`. | PQ-14A |
| `tools/mode_native.sh`, `src/test/java/org/stuntgres/testing/NativeBackend.java` | Native mode (10.8). | TEST-02 |
| `src/main/c/sjni_ext.c`, `src/main/java/org/stuntgres/pq/PqExt.java` | `SPQXreset`, `SPQXdump`, `SPQXrestore`. | PQ-14B |
| `src/test/java/org/stuntgres/pq/*Test.java`, `*Probe.java`; `src/test/java/org/stuntgres/testing/*Test.java` | One test file per part, named in 11.3. | the part |

The directory contains no Go file, so `go build ./...`, `go vet ./...` and
`go test ./...` never see it **(measured: `go list ./...` in the worktree prints no path
under `bindings`; the directory does not exist before BUILD-01 and gets only the file
types listed above)**. Build output: Maven's and the shim's output is
`bindings/jdbc/target`, ignored by `bindings/jdbc/.gitignore`. These families edit no
root file: the root `Makefile` and the root `.gitignore` belong to JDBC-DESIGN-FEATURES.

Server mode builds `cmd/stuntgres` into `bindings/jdbc/target/stuntgres`, and the
extracted libpq 18 lives in `bindings/jdbc/target/libpq18`; both are inside the ignored
directory.


## 2. Coexistence of the JVM and the engine's runtime

libspq contains a Go runtime. When it is loaded into a running JVM the Go runtime
replaces HotSpot's handlers for SIGSEGV, SIGBUS, SIGFPE and SIGPIPE and adds
`SA_ONSTACK` to the JVM's other handlers; HotSpot depends on those signals for implicit
null checks, safepoint polls, division by zero and `StackOverflowError`. Whether that
works was the gate of this design. It does.

### 2.1 What was measured

Two Go c-shared libraries built with go 1.27.1 were loaded through a scratch JNI shim
that does what section 4.2 prescribes (`pthread_sigmask` to block every signal, `dlopen`,
restore the mask, `dlsym`):

- **slice**: the validation slice of the libspq design (`.cswd/tmp/LIBSPQ/cabi/`), 2.2 MB,
  whose `SPQexec` waits 20 ms in C `poll()`;
- **engine**: a cgo package that embeds the real engine through the root `database/sql`
  driver (94.7 MB, flags `STATIC_TLS` and `NODELETE`) and exports C functions to open a
  session, run a statement in Go, run a statement on a goroutine while the caller waits
  in C `poll()` (the way libspq waits, CABI F4), and block in `poll()` until another
  thread wakes it. Eight goroutines ran statements and allocated inside Go for the whole
  run (220 to 245 Go garbage collections per 60 s run).

Every run lasted 60 seconds. Eight Java threads were inside native calls of the library
all the time. Each stress case ran on two groups of threads: threads that call into the
library between batches, and threads that never do. Every exception was counted and
compared with the number expected, and every native result was compared with a literal.
A calibration with `strace` showed that with `-XX:TieredStopAtLevel=1` each implicit
`NullPointerException` is one SIGSEGV, each integer division by zero one SIGFPE and each
`StackOverflowError` one SIGSEGV; the null-check and division cases therefore ran with
that flag, all others with the default compiler tiers.

Results, identical for both libraries **(measured; 86 runs of the matrix and 6 with libjsig, log.txt experiment 1; the numbers are those of the engine library)**:

| Case | JDK 17.0.13 | JDK 21.0.6 |
|---|---|---|
| implicit `NullPointerException` in compiled code, one signal each | 11.7 million (engine), all caught, none lost | 22.9 million |
| `StackOverflowError`, caught and repeated, on both groups of threads | 29,054 | 42,925 |
| integer division by zero, one signal each | 12.8 million | 24.8 million |
| allocation pressure on 32 threads with two `System.gc()` loops | 17.1 million allocations checked, 6,435 collections | 13.8 million, 6,773 |
| thread dump by SIGQUIT and by `jcmd Thread.print`, every 5 s under full load | 11 of each, native threads shown `RUNNABLE` in the native method | 11 of each |
| JFR recording (`settings=profile`), which samples with the suspend signal | 10,491 execution samples and 2,424 native-method samples, run correct | 10,022 and 2,446 |
| collectors G1, Parallel, Serial, ZGC, generational ZGC (21), Shenandoah | all correct | all correct |
| `-Xcheck:jni` | correct; warnings below | correct; warnings below |
| `-Xrs` | correct | correct |
| return from `main`, `System.exit(7)`, SIGTERM, each with open sessions and a thread blocked in the library | exit 0, 7, 143; the shutdown hook ran | the same |
| all of the above without blocking signals around `dlopen` (central cases) | correct | correct |
| `LD_PRELOAD` of the JDK's `libjsig.so` (not needed; tried to see what it does) | correct; no `-Xcheck:jni` warning | the same |

No run crashed, hung, lost an exception or returned a wrong value. No remedy was needed,
so the list of remedies of the part record (libjsig, a JVM flag, a different way of
loading) was not exercised as a remedy.

**Signal masks of the Go runtime's threads** (`SigBlk` in `/proc/<pid>/task/*/status`)
**(measured)**:

| Loading | `SigBlk` of every Go thread | Meaning |
|---|---|---|
| all signals blocked around `dlopen` | `fffffffc7bba7a27` | Everything is blocked except the synchronous signals (SIGILL, SIGTRAP, SIGBUS, SIGFPE, SIGSEGV), SIGURG, SIGPROF and the signals that cannot be blocked. SIGTERM, SIGINT, SIGHUP, SIGQUIT and SIGUSR2 are never delivered to a Go thread. |
| no blocking | `0000000000000004` | The mask of a Java thread: only SIGQUIT is blocked. A process-directed SIGTERM can land on a Go thread; the JVM still handled it correctly in the experiment. |

The shim blocks signals as docs/LIBSPQ.md section 7 rule 4 requires; the experiment
shows that this keeps the JVM's asynchronous signals away from Go threads, and that the
JVM also survives without it.

**`-Xcheck:jni` output caused by the Go runtime** **(measured)**. The JVM compares
handler addresses and flags periodically and prints, once per signal:

```
Warning: SIGSEGV handler modified!
Signal Handlers:
   SIGSEGV: runtime.cgoSigtramp.abi0 in libgate.so, mask=11111111011111111101111111111110, flags=SA_ONSTACK|SA_RESTART|SA_SIGINFO, unblocked
  *** Handler was modified!
  *** Expected: javaSignalHandler in libjvm.so, mask=11100100110111111111111111111110, flags=SA_RESTART|SA_SIGINFO
...
Consider using jsig library.
```

JDK 17 prints `Warning: <signal> handler modified!` followed by the whole table for
SIGSEGV, SIGILL, SIGFPE, SIGBUS, SIGPIPE, SIGXFSZ and SIGUSR2 (seven times); JDK 21
prints the warning line for SIGSEGV, SIGILL, SIGFPE, SIGBUS and SIGUSR2 and the table
once. SIGSEGV, SIGBUS, SIGFPE and SIGPIPE show Go's handler; SIGILL, SIGXFSZ and SIGUSR2
keep the JVM's handler with `SA_ONSTACK` added. These are warnings; the JVM takes no
action. A real libpq causes none of them, which is why oracle and server mode run under
`-Xcheck:jni` and native mode does not (3.1).

### 2.2 Rules that follow

For the shim (section 4.2):

1. Admit one selected target identity per cooperative process, by absolute path, with
   every signal blocked on the loading thread around dependency and target `dlopen`.
   Compatible classloaders participate automatically in the broker protocol (4.2).
2. Never unload a successfully initialized target. A failed symbol check attempts
   `dlclose`; clear the selected identity only after proving actual unmapping.
   Resident or uncertain failed targets retain identity without reusing released handles.
3. Call only functions that wait in C. A thread inside a blocking call is in native
   state, does not delay a safepoint and shows up in thread dumps as `RUNNABLE` in the
   native method.

The host must not bypass compatible admission with direct engine preloads, old
uncoordinated shims or `dlmopen`, nor introduce another engine through dependencies.
Initial target/dependency pathname bindings and contents must remain stable. Arbitrary
unregistered renamed preloads are not detected: this is not an unconditional
process-wide guard against outside loading or hostile loader/memory interposition.
Constructors, audit hooks and IFUNC resolvers must not reenter admission. Java waiting
preserves interruption; external `pthread_cancel` of JVM-owned threads is unsupported,
not equivalent to `Thread.interrupt`.

For consumers (text for `docs/JDBC.md`, which JDBC-DESIGN-CORE writes):

> **JVM requirements.** The driver runs on HotSpot JDK 17 and 21 with every collector
> (G1, Parallel, Serial, ZGC, Shenandoah) and needs no JVM option. Do not pass
> `-XX:-UseSignalChaining` or `-XX:+AllowUserSignalHandlers`; they were not tested. A
> preloaded `libjsig.so` is not needed and does no harm. Under `-Xcheck:jni` the JVM
> prints `Warning: SIGSEGV handler modified!` (and the same for SIGBUS, SIGFPE, SIGILL,
> SIGUSR2 and, on JDK 17, SIGPIPE and SIGXFSZ) once after the first connection, because
> the engine's runtime installs signal handlers; the warnings are harmless. `-Xrs` works.
> Shutdown hooks run on normal exit, `System.exit` and SIGTERM while connections are
> open. A thread that waits for the database is inside a native call: it cannot be
> interrupted with `Thread.interrupt`; use `Statement.cancel` or a query timeout. A
> virtual thread that calls the driver pins its carrier thread for the duration of the
> call. On JDK 24 and later add `--enable-native-access=ALL-UNNAMED` (class path) to
> avoid the JVM's warning about native access.

Not measured, and stated as such: JDK versions other than 17.0.13 and 21.0.6; JDK 24
and later, where `System.load` is a restricted method (no such JDK is installed; the
option `--enable-native-access=ALL-UNNAMED` is accepted by JDK 17 and 21 **(measured)**
and the test JVM is always started with it, 3.1); `aarch64`; a JVM embedded in another
runtime that installs signal handlers after the library is loaded; virtual threads.


## 3. Build

Everything goes through `bindings/jdbc/Makefile`. It calls Maven three times at most:
`compile` (which also writes the JNI headers with `javac -h`), then the C compiler for
the shim, then `test` or `package`. Maven always runs offline (`-o`).

### 3.1 `pom.xml`

The complete file (BUILD-01 writes it; no later part edits it):

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!-- Build of the stuntgres JDBC driver. Run it through the Makefile next to this file
     (make check MODE=...); the Makefile builds the native shim between the compile and
     the test phase. Every plugin version is pinned; the build works offline (mvn -o). -->
<project xmlns="http://maven.apache.org/POM/4.0.0"
         xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
         xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 https://maven.apache.org/xsd/maven-4.0.0.xsd">
  <modelVersion>4.0.0</modelVersion>

  <groupId>org.stuntgres</groupId>
  <artifactId>stuntgres-jdbc</artifactId>
  <version>0.1.0</version>
  <packaging>jar</packaging>
  <name>stuntgres JDBC driver</name>
  <description>JDBC driver that runs the stuntgres engine in-process through libspq.</description>

  <properties>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
    <project.reporting.outputEncoding>UTF-8</project.reporting.outputEncoding>
    <maven.compiler.release>17</maven.compiler.release>
    <junit.version>5.12.2</junit.version>
    <pgjdbc.version>42.7.13</pgjdbc.version>
    <!-- Test mode; set by the Makefile (MODE=...). The profiles below derive the tag
         expression and the JVM arguments of the forked test JVM from it. -->
    <stuntgres.test.mode>unit</stuntgres.test.mode>
    <stuntgres.test.groups>unit</stuntgres.test.groups>
    <stuntgres.test.jvmArgs>-XX:-OmitStackTraceInFastThrow</stuntgres.test.jvmArgs>
    <!-- The JDK that compiles and runs the tests; the Makefile passes its JAVA_HOME.
         Maven itself may run on another JDK. -->
    <stuntgres.jdk.home>${java.home}</stuntgres.jdk.home>
  </properties>

  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>${junit.version}</version>
      <scope>test</scope>
    </dependency>
    <dependency>
      <groupId>org.postgresql</groupId>
      <artifactId>postgresql</artifactId>
      <version>${pgjdbc.version}</version>
      <scope>test</scope>
      <exclusions>
        <exclusion>
          <groupId>org.checkerframework</groupId>
          <artifactId>checker-qual</artifactId>
        </exclusion>
      </exclusions>
    </dependency>
  </dependencies>

  <build>
    <resources>
      <!-- Copied as they are: META-INF/services, fixed data files. -->
      <resource>
        <directory>src/main/resources</directory>
      </resource>
      <!-- Copied with ${...} replaced: files that need the project version. -->
      <resource>
        <directory>src/main/resources-filtered</directory>
        <filtering>true</filtering>
      </resource>
      <!-- Native files staged by "make jar": META-INF/native/linux-<arch>/... -->
      <resource>
        <directory>${project.build.directory}/native-resources</directory>
      </resource>
    </resources>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-resources-plugin</artifactId>
        <version>3.3.1</version>
        <configuration>
          <propertiesEncoding>UTF-8</propertiesEncoding>
        </configuration>
      </plugin>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-compiler-plugin</artifactId>
        <version>3.14.1</version>
        <configuration>
          <fork>true</fork>
          <executable>${stuntgres.jdk.home}/bin/javac</executable>
          <showWarnings>true</showWarnings>
          <proc>none</proc>
          <compilerArgs>
            <arg>-Xlint:all</arg>
            <arg>-Werror</arg>
          </compilerArgs>
        </configuration>
        <executions>
          <execution>
            <id>default-compile</id>
            <configuration>
              <compilerArgs>
                <arg>-Xlint:all</arg>
                <arg>-Werror</arg>
                <arg>-h</arg>
                <arg>${project.build.directory}/jni</arg>
              </compilerArgs>
            </configuration>
          </execution>
        </executions>
      </plugin>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-surefire-plugin</artifactId>
        <version>3.5.2</version>
        <configuration>
          <jvm>${stuntgres.jdk.home}/bin/java</jvm>
          <groups>${stuntgres.test.groups}</groups>
          <argLine>--enable-native-access=ALL-UNNAMED ${stuntgres.test.jvmArgs}</argLine>
          <forkCount>1</forkCount>
          <reuseForks>true</reuseForks>
          <trimStackTrace>false</trimStackTrace>
          <redirectTestOutputToFile>false</redirectTestOutputToFile>
          <failIfNoSpecifiedTests>true</failIfNoSpecifiedTests>
          <systemPropertyVariables>
            <stuntgres.test.basedir>${project.basedir}</stuntgres.test.basedir>
            <stuntgres.test.builddir>${project.build.directory}</stuntgres.test.builddir>
          </systemPropertyVariables>
        </configuration>
      </plugin>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-jar-plugin</artifactId>
        <version>3.4.2</version>
        <configuration>
          <archive>
            <manifestEntries>
              <Automatic-Module-Name>org.stuntgres.jdbc</Automatic-Module-Name>
              <Implementation-Title>${project.name}</Implementation-Title>
              <Implementation-Version>${project.version}</Implementation-Version>
            </manifestEntries>
          </archive>
        </configuration>
      </plugin>
    </plugins>
  </build>

  <profiles>
    <profile>
      <id>mode-reference</id>
      <activation>
        <property><name>stuntgres.test.mode</name><value>reference</value></property>
      </activation>
      <properties>
        <stuntgres.test.groups>reference</stuntgres.test.groups>
      </properties>
    </profile>
    <profile>
      <id>mode-oracle</id>
      <activation>
        <property><name>stuntgres.test.mode</name><value>oracle</value></property>
      </activation>
      <properties>
        <stuntgres.test.groups>db &amp; !native-only</stuntgres.test.groups>
        <stuntgres.test.jvmArgs>-Xcheck:jni -XX:-OmitStackTraceInFastThrow</stuntgres.test.jvmArgs>
      </properties>
    </profile>
    <profile>
      <id>mode-server</id>
      <activation>
        <property><name>stuntgres.test.mode</name><value>server</value></property>
      </activation>
      <properties>
        <stuntgres.test.groups>db &amp; !native-only</stuntgres.test.groups>
        <stuntgres.test.jvmArgs>-Xcheck:jni -XX:-OmitStackTraceInFastThrow</stuntgres.test.jvmArgs>
      </properties>
    </profile>
    <profile>
      <id>mode-native</id>
      <activation>
        <property><name>stuntgres.test.mode</name><value>native</value></property>
      </activation>
      <properties>
        <stuntgres.test.groups>db</stuntgres.test.groups>
      </properties>
    </profile>
  </profiles>
</project>
```

Points that matter to later designs:

| Topic | How the pom covers it |
|---|---|
| Version | One place: `<version>`. `org/stuntgres/version.properties` (filtered) carries it to the runtime; the jar manifest carries `Implementation-Version`. |
| Language level | `maven.compiler.release` 17; `-Xlint:all -Werror`; `<proc>none</proc>` (no annotation processing). Main and test sources use the same flags. |
| JDK | `stuntgres.jdk.home`: `javac` is forked from it and the test JVM is started from it. The Makefile sets it to its `JAVA_HOME`; without the Makefile it is the JDK that runs Maven. **(measured: `~/bin/mvn` on the design host exports `JAVA_HOME` of JDK 21 itself, so without this property a run with `JAVA_HOME` of JDK 17 tested on JDK 21; a unit test of BUILD-02 compares the two paths.)** |
| JNI headers | The `default-compile` execution passes `-h target/jni`; a class with a native method or a `@Native` constant gets `target/jni/org_stuntgres_pq_<Class>.h`. |
| Dependencies | `junit-jupiter` 5.12.2 and `org.postgresql:postgresql` 42.7.13, both test scope; pgjdbc's only transitive dependency (`checker-qual`, annotations) is excluded. Nothing at runtime. |
| Resources | `src/main/resources` as is (later: `META-INF/services/java.sql.Driver`); `src/main/resources-filtered` with `${...}` replaced; `target/native-resources`, filled only by `make jar`. |
| Test selection by mode | The profile activated by `-Dstuntgres.test.mode=<mode>` sets the JUnit tag expression: `unit` → `unit`; `reference` → `reference`; `oracle` and `server` → `db & !native-only`; `native` → `db`. |
| Test selection by name | `-Dtest=<selector>` (the Makefile's `TEST`); the tag expression still applies **(measured)**. |
| Facts for the tests | Maven passes every `-D` property of its command line to the forked test JVM **(measured)**; the mode scripts add theirs (10.2). The pom itself adds `stuntgres.test.basedir` and `stuntgres.test.builddir`. |
| Test JVM | One fork for the whole run (`forkCount` 1, `reuseForks` true). Arguments: `--enable-native-access=ALL-UNNAMED` always (accepted by JDK 17 and 21, required to silence JDK 24 and later), `-XX:-OmitStackTraceInFastThrow` in every mode (the implicit `ArrayIndexOutOfBoundsException` messages the array cells compare), and `-Xcheck:jni` in oracle and server mode. |
| Plugins | `maven-resources-plugin` 3.3.1, `maven-compiler-plugin` 3.14.1, `maven-surefire-plugin` 3.5.2 (provider `surefire-junit-platform` 3.5.2), `maven-jar-plugin` 3.4.2. All are in `~/.m2` of the design host with their dependencies **(measured: clean build with `mvn -o` on JDK 17 and 21)**. No other plugin runs in `compile`, `test` or `package`. |

What a later design part may need and how it gets it without editing the pom: a new
main or test class, a resource, a `META-INF/services` file and a filtered resource only
need a file in the directories above; a new tag needs no pom change unless a mode has to
exclude it (then the part that introduces it edits the pom and takes an ordering edge to
every pending JDBC part, which has not been necessary in this foundation); native files
in the jar are staged by `make jar`.

### 3.2 `Makefile`

The complete file (BUILD-01 writes it; no later part edits it):

```make
# Build and test the stuntgres JDBC driver (bindings/jdbc).
#
#   make -C bindings/jdbc check MODE=<unit|reference|oracle|server|native> [TEST=<selector>]
#   make -C bindings/jdbc compile | shim | jar [LIBSPQ=<path of libspq.so>] | clean
#
# This file is complete: parts add Java, C and script files, never Makefile lines.
# Sources are found by wildcard; the harness scripts under tools/ are run by name.

SHELL := /bin/bash
.SHELLFLAGS := -eu -o pipefail -c
.DELETE_ON_ERROR:

MODE ?= unit
TEST ?=
LIBSPQ ?=
MVN ?= mvn
CC ?= cc

# The JDK: JAVA_HOME when set, otherwise the one that owns the java on PATH.
ifeq ($(origin JAVA_HOME),undefined)
JAVA_HOME := $(shell j=$$(command -v java) && dirname "$$(dirname "$$(readlink -f "$$j")")")
endif
export JAVA_HOME

MVN_FLAGS := -o -B -Dstyle.color=never -Dorg.slf4j.simpleLogger.defaultLogLevel=warn \
	-Dstuntgres.jdk.home=$(JAVA_HOME)
ARCH := $(shell uname -m)
JNI_HEADERS := target/jni
SHIM := target/native/libstuntgres_jni.so
C_SOURCES := $(sort $(wildcard src/main/c/*.c))
C_HEADERS := $(wildcard src/main/c/*.h)
TEST_C_SOURCES := $(sort $(wildcard src/test/c/*.c))
JAVA_SOURCES := $(shell find src/main/java -name '*.java' 2>/dev/null)
RESOURCES := $(shell find src/main/resources src/main/resources-filtered -type f 2>/dev/null)
CFLAGS_SHIM := -std=c11 -D_GNU_SOURCE -O2 -g -Wall -Wextra -Werror -fPIC -fvisibility=hidden \
	-I$(JAVA_HOME)/include -I$(JAVA_HOME)/include/linux -I$(JNI_HEADERS) -Isrc/main/c
NATIVE_RESOURCES := target/native-resources/META-INF/native/linux-$(ARCH)

.PHONY: jdk compile shim test-natives check jar clean

# Fail early with a clear message when the JDK is missing or older than 17.
jdk:
	@tools/check_jdk.sh "$(JAVA_HOME)"

# Java classes of the driver and the JNI headers (javac -h) under target/jni.
compile: jdk target/compile.stamp

target/compile.stamp: pom.xml $(JAVA_SOURCES) $(RESOURCES)
	$(MVN) $(MVN_FLAGS) compile
	@mkdir -p $(JNI_HEADERS) && touch $@

# The shim. Without C sources (the skeleton) there is nothing to build.
shim: compile $(if $(C_SOURCES),$(SHIM))

$(SHIM): $(C_SOURCES) $(C_HEADERS) target/compile.stamp tools/check_jni.sh
	@mkdir -p $(dir $@)
	$(CC) $(CFLAGS_SHIM) -shared -Wl,--no-undefined -Wl,-soname,libstuntgres_jni.so \
		-o $@ $(C_SOURCES) -ldl -lpthread
	tools/check_jni.sh $(JNI_HEADERS) $@

# Stand-in libraries of the tests, built from src/test/c by the script that the
# owner of those sources provides.
test-natives: shim
	@if [ -n "$(TEST_C_SOURCES)" ]; then \
		CC="$(CC)" tools/build_test_natives.sh "$(ARCH)" $(TEST_C_SOURCES); fi

# Run the tests of one mode. tools/run_mode.sh starts what the mode needs, runs
# Maven with the facts as system properties and removes what it started.
check: shim test-natives
	tools/run_mode.sh "$(MODE)" "$(TEST)" -- $(MVN) $(MVN_FLAGS) test

# The jar with the native files of this platform under META-INF/native/linux-<arch>/.
# LIBSPQ names the libspq.so to include; without it the jar carries only the shim.
jar: shim
	@tools/stage_natives.sh "$(ARCH)" "$(LIBSPQ)"
	$(MVN) $(MVN_FLAGS) package -DskipTests
	@tools/stage_natives.sh --clean

clean:
	rm -rf target
```

| Target | Effect |
|---|---|
| `jdk` | `tools/check_jdk.sh`: exit 1 with one line on `stderr` unless `JAVA_HOME` holds a JDK 17 or newer with `include/jni.h`. |
| `compile` | `mvn -o compile` when a main source, a resource or `pom.xml` is newer than `target/compile.stamp`. Writes `target/classes` and `target/jni/*.h`. |
| `shim` | Compiles every `src/main/c/*.c` into `target/native/libstuntgres_jni.so` when a C file, the header or the stamp is newer; then `tools/check_jni.sh`. With no C file yet (BUILD-01, BUILD-02, PQ-01A, PQ-01B) it does nothing. |
| `test-natives` | Runs `tools/build_test_natives.sh <arch> <sources>` when `src/test/c` has C files (from PQ-02B on). |
| `check` | `shim`, `test-natives`, then `tools/run_mode.sh <MODE> <TEST> -- mvn ... test`. |
| `jar` | Stages the shim (and `LIBSPQ`, when given) under `target/native-resources/META-INF/native/linux-<arch>/` with `natives.sha256`, runs `mvn -o package -DskipTests`, removes the staged files again. Result: `target/stuntgres-jdbc-<version>.jar`. |
| `clean` | Removes `target`. |

Flags of the shim: `-std=c11 -D_GNU_SOURCE -O2 -g -Wall -Wextra -Werror -fPIC
-fvisibility=hidden`, linked `-shared -Wl,--no-undefined -Wl,-soname,libstuntgres_jni.so
-ldl -lpthread`. `--no-undefined` turns a helper that no C file defines into a link
error. `ldd` of the result shows only `libc.so.6` and the dynamic linker **(measured)**.

Maven runs with `-o -B -Dstyle.color=never -Dorg.slf4j.simpleLogger.defaultLogLevel=warn`:
warnings and errors are printed, the `[INFO]` chatter is not. **(measured: with `-q`
instead, a `-Werror` failure printed only "warnings found and -Werror specified" without
the warning itself.)** A skipped test shows as a `[WARNING] Tests run: ..., Skipped: n`
line; a passing run otherwise prints only the commands of the Makefile and the summary
line of `run_mode.sh` (10.1).

**JDK rule.** A run uses the JDK of `JAVA_HOME`; when the variable is not set, the JDK
that owns the `java` on `PATH`. Older than 17:
`bindings/jdbc: JDK 17 or newer is required; <home> is version <v>`; none:
`bindings/jdbc: no JDK found: set JAVA_HOME to a JDK 17 or newer (JAVA_HOME='<value>')`
**(measured with JDK 11.0.29 and a path that does not exist)**. The suite must pass on
JDK 17 and JDK 21; running both is left to a part of JDBC-DESIGN-FEATURES, an
implementer runs the JDK at hand.

**Keeping C and Java in step.** Three mechanisms, all part of `make shim`:

1. Every C file includes the generated header of the class whose native methods it
   defines (`#include "org_stuntgres_pq_ConnExec.h"`); a wrong parameter or return type
   is a compile error (conflicting types).
2. `tools/check_jni.sh` compares the `Java_...` names of all generated headers with the
   symbols the shim exports: a native method without a C function, and an exported
   symbol that no class declares, both fail the build.
3. `src/main/c/sjni_check.c` holds `_Static_assert`s that compare every Java constant
   marked `@Native` with the value in `sjni.h` (4.3).

**Measured times** (JDK 17, 32-core host): clean build with unit run 4.8 s; a unit run
with nothing to rebuild 1.8 s (21 tests, of which the loader tests start about 30 child
JVMs); `make shim` with nothing to do 0.06 s; reference mode 2.4 s, oracle mode 2.7 s,
server mode 1.8 s with the scratch tests (start and removal of the container or server
included); `make jar` 1.3 s.

The three scripts of BUILD-01, complete:

`tools/check_jdk.sh`:

```sh
#!/bin/bash
# check_jdk.sh JAVA_HOME: exit 0 when JAVA_HOME holds a JDK 17 or newer.
set -eu
home=${1:-}
if [ -z "$home" ] || [ ! -x "$home/bin/javac" ] || [ ! -f "$home/include/jni.h" ]; then
    echo "bindings/jdbc: no JDK found: set JAVA_HOME to a JDK 17 or newer (JAVA_HOME='$home')" >&2
    exit 1
fi
version=$("$home/bin/javac" -version 2>&1 | awk '{print $2}')
major=${version%%.*}
if ! [ "$major" -ge 17 ] 2>/dev/null; then
    echo "bindings/jdbc: JDK 17 or newer is required; $home is version $version" >&2
    exit 1
fi
```

`tools/check_jni.sh`:

```sh
#!/bin/bash
# check_jni.sh HEADER_DIR SHIM: declared JNI methods and, only with PqLibrary.load0,
# the exact private ordinary-C loader broker are the only permitted exports.
set -eu
export LC_ALL=C
headers=$1
shim=$2
declared=$(cat "$headers"/*.h 2>/dev/null | grep -oE 'JNICALL Java_[A-Za-z0-9_]+' | awk '{print $2}' | sort -u)
defined=$(nm -D --defined-only "$shim" | awk '{print $3}' | sort -u)
broker=stuntgres_jni_load_broker_v1
required=$declared
if printf '%s\n' "$declared" | grep -qx Java_org_stuntgres_pq_PqLibrary_load0; then
    required=$(printf '%s\n%s\n' "$declared" "$broker" | sort -u)
fi
missing=$(comm -23 <(echo "$required") <(echo "$defined") | grep -v '^$' || true)
extra=$(comm -13 <(printf '%s\nJNI_OnLoad\n' "$required" | sort -u) <(echo "$defined") | grep -v '^$' || true)
status=0
if [ -n "$missing" ]; then
    echo "check_jni: native methods without a C function in $shim:" >&2
    echo "$missing" | sed 's/^/  /' >&2
    status=1
fi
if [ -n "$extra" ]; then
    echo "check_jni: symbols exported by $shim that no Java class declares:" >&2
    echo "$extra" | sed 's/^/  /' >&2
    status=1
fi
if printf '%s\n' "$required" | grep -qx "$broker"; then
    kind=$(readelf --dyn-syms --wide "$shim" |
        awk -v name="$broker" '$8 == name && $7 != "UND" { print $4, $5, $6 }')
    if [ "$kind" != "FUNC GLOBAL DEFAULT" ]; then
        echo "check_jni: $broker must be one ordinary GLOBAL DEFAULT FUNC in $shim" >&2
        status=1
    fi
fi
exit $status
```

`tools/stage_natives.sh`:

```sh
#!/bin/bash
# stage_natives.sh ARCH [LIBSPQ]: put the native files of the jar under
# target/native-resources/META-INF/native/linux-ARCH/ with their checksum list.
# stage_natives.sh --clean: remove the staged files and their copies under
# target/classes, so that later test runs do not see native files on the class path.
set -eu
if [ "$1" = --clean ]; then
    rm -rf target/native-resources target/classes/META-INF/native
    exit 0
fi
arch=$1
libspq=${2:-}
dir=target/native-resources/META-INF/native/linux-$arch
mkdir -p "$dir"
find "$dir" -type f -delete
if [ -f target/native/libstuntgres_jni.so ]; then
    cp target/native/libstuntgres_jni.so "$dir/"
fi
if [ -n "$libspq" ]; then
    cp "$libspq" "$dir/libspq.so"
fi
if ls "$dir" | grep -q '\.so$'; then
    (cd "$dir" && sha256sum -- *.so > natives.sha256)
fi
```

The jar of `make jar` was checked **(measured)**: it holds `META-INF/MANIFEST.MF` with
`Automatic-Module-Name: org.stuntgres.jdbc`, `org/stuntgres/version.properties` with
`version=0.1.0`, the classes, and `META-INF/native/linux-x86_64/libstuntgres_jni.so`,
`natives.sha256` and (with `LIBSPQ=...`) `libspq.so`; a JVM with only that jar on the
class path extracted and loaded the two files (8.3).


## 4. Shim

`libstuntgres_jni.so` is built from `src/main/c/*.c`. It links against the C library
only. It reaches libspq (or, in tests, libpq 18) through function pointers that the
load native method fills with `dlsym`.

Conventions of the C code (they apply to every file of the shim):

- C11, `-Wall -Wextra -Werror`. Each file starts with a one-line comment that names the
  file and its job, includes the C library headers it needs, then `"sjni.h"`, then the
  generated header of the class whose native methods it defines.
- Visible functions are declared JNI exports and the single private ordinary-C
  `stuntgres_jni_load_broker_v1` getter of 4.2. The checker conditionally requires that
  exact GLOBAL DEFAULT FUNC only with PqLibrary.load0; weak/data/UNIQUE/IFUNC and
  unrelated exports are forbidden. Shared helpers in `sjni.h` remain hidden;
  all other definitions are static.
- A native method that takes a connection handle starts with `sjni_conn_of(env, handle)`
  and immediately unwinds when it returns NULL, whether or not reporting established
  an exception. Handle 0 attempts the original CLOSED diagnostic.
- Helper NULL/0 always means failure, independently of pending state. Preserve any
  pending throwable by identity; never clear, describe, replace or remap it. After
  failure only `ExceptionCheck` and necessary `DeleteLocalRef`/documented JNI release
  operations for already-owned resources are permitted. Native free/clear/freemem,
  finish/freeCancel, queue disposal, unlock and signal-mask restoration remain safe.
  No unsafe lookup, allocation, accessor, setter or Java call may follow failure.
- Native reporting is bounded best effort, not the correctness channel. Java observes
  the disjoint return domain before interpreting success (5.1, 9.4). Required objects
  fail with NULL; handles with 0; nonnegative/tri-state ints with -1; COPY input and
  encoding with -2; load with false. The seven Object entries use their implicit
  declaring `jclass cls` as a FAILURE token, never an added argument or allocation.
  Java compares against the exact declaring class literal before casting or treating
  null as absence/end/library outcome. No carrier, cache, mutable global/TLS error
  authority, retry or native fallback loop is introduced.
- Text arrives as a Java `byte[]` and is copied with `sjni_dup_bytes` (NUL-terminated
  `malloc` copy); text returns as a new `byte[]` made by `sjni_new_bytes`. JNI string
  functions (`NewStringUTF`, `GetStringUTFChars`) and critical regions are never used.
- The only Java code called from C: the constructors `PqException(int, byte[])`,
  `PqResult(...)` (6.1) and `PqNotification(int, byte[], byte[])`. Classes and method
  ids are looked up where they are needed, not cached.
- The shim never reads, writes or closes the descriptor a connection reports; it only
  passes it to `poll()`.
- A library function that returns an enum is declared as returning `int`; on the two
  supported ABIs both are returned the same way.

### 4.1 The private header `sjni.h`

The complete header originally owned by PQ-02A, with the narrowly attributed
JDBC-PQ-00-JNI-ERROR-CONTRACT private failure repair below:

```c
/*
 * sjni.h - private header of the stuntgres JNI shim (libstuntgres_jni.so).
 *
 * The shim has no link-time dependency on libspq or libpq and includes none of their
 * headers. The types, constants and prototypes below restate the part of the C ABI
 * the shim uses (docs/design/LIBSPQ-CABI.md sections 2 and 3). A real libpq 18 has
 * the same ABI under the symbol prefix "PQ" instead of "SPQ".
 *
 * PQ-02A supplied the complete header. JDBC-PQ-00-JNI-ERROR-CONTRACT repairs
 * only its private failure contract and adds the existing CONNECT_FAILED kind.
 * Later families implement these declarations; additional library functions are
 * resolved with sjni_symbol(), not by editing the header.
 */
#ifndef SJNI_H
#define SJNI_H

#include <stdatomic.h>
#include <stddef.h>
#include <stdint.h>

#include <jni.h>

/* ---- library types (LIBSPQ-CABI 2.1) ---- */

typedef struct sjni_pg_conn sjni_pgconn;		/* SPGconn / PGconn */
typedef struct sjni_pg_result sjni_pgresult;	/* SPGresult / PGresult */
typedef struct sjni_pg_cancel sjni_pgcancel;	/* SPGcancel / PGcancel */
typedef unsigned int sjni_oid;					/* SPQOid / Oid */

typedef struct sjni_pgnotify					/* SPGnotify / PGnotify */
{
	char	   *relname;
	int			be_pid;
	char	   *extra;
	struct sjni_pgnotify *next;
} sjni_pgnotify;

typedef void (*sjni_notice_receiver) (void *arg, const sjni_pgresult *res);

/* ---- enumerator values (LIBSPQ-CABI 2.2); sjni_check.c ties them to Java ---- */

enum
{
	SJNI_CONNECTION_OK = 0,
	SJNI_CONNECTION_BAD = 1
};

enum
{
	SJNI_POLLING_FAILED = 0,
	SJNI_POLLING_READING = 1,
	SJNI_POLLING_WRITING = 2,
	SJNI_POLLING_OK = 3
};

enum
{
	SJNI_RES_EMPTY_QUERY = 0,
	SJNI_RES_COMMAND_OK = 1,
	SJNI_RES_TUPLES_OK = 2,
	SJNI_RES_COPY_OUT = 3,
	SJNI_RES_COPY_IN = 4,
	SJNI_RES_BAD_RESPONSE = 5,
	SJNI_RES_NONFATAL_ERROR = 6,
	SJNI_RES_FATAL_ERROR = 7,
	SJNI_RES_COPY_BOTH = 8,
	SJNI_RES_SINGLE_TUPLE = 9,
	SJNI_RES_PIPELINE_SYNC = 10,
	SJNI_RES_PIPELINE_ABORTED = 11,
	SJNI_RES_TUPLES_CHUNK = 12
};

enum
{
	SJNI_TRANS_IDLE = 0,
	SJNI_TRANS_ACTIVE = 1,
	SJNI_TRANS_INTRANS = 2,
	SJNI_TRANS_INERROR = 3,
	SJNI_TRANS_UNKNOWN = 4
};

/* The 18 error field codes (LIBSPQ-CABI 2.3), in the order they are packed. */
#define SJNI_DIAG_FIELDS(X) \
	X(SEVERITY, 'S') \
	X(SEVERITY_NONLOCALIZED, 'V') \
	X(SQLSTATE, 'C') \
	X(MESSAGE_PRIMARY, 'M') \
	X(MESSAGE_DETAIL, 'D') \
	X(MESSAGE_HINT, 'H') \
	X(STATEMENT_POSITION, 'P') \
	X(INTERNAL_POSITION, 'p') \
	X(INTERNAL_QUERY, 'q') \
	X(CONTEXT, 'W') \
	X(SCHEMA_NAME, 's') \
	X(TABLE_NAME, 't') \
	X(COLUMN_NAME, 'c') \
	X(DATATYPE_NAME, 'd') \
	X(CONSTRAINT_NAME, 'n') \
	X(SOURCE_FILE, 'F') \
	X(SOURCE_LINE, 'L') \
	X(SOURCE_FUNCTION, 'R')

/* ---- function table ---- */

/*
 * X(member, return type, parameter list). The symbol is <prefix><member>:
 * SPQconnectdb in libspq, PQconnectdb in libpq. Enum results are declared int.
 */
#define SJNI_REQUIRED_FUNCTIONS(X) \
	X(connectStart, sjni_pgconn *, (const char *conninfo)) \
	X(connectPoll, int, (sjni_pgconn *conn)) \
	X(finish, void, (sjni_pgconn *conn)) \
	X(status, int, (const sjni_pgconn *conn)) \
	X(transactionStatus, int, (const sjni_pgconn *conn)) \
	X(errorMessage, char *, (const sjni_pgconn *conn)) \
	X(parameterStatus, const char *, (const sjni_pgconn *conn, const char *paramName)) \
	X(serverVersion, int, (const sjni_pgconn *conn)) \
	X(backendPID, int, (const sjni_pgconn *conn)) \
	X(socket, int, (const sjni_pgconn *conn)) \
	X(setClientEncoding, int, (sjni_pgconn *conn, const char *encoding)) \
	X(libVersion, int, (void)) \
	X(sendQuery, int, (sjni_pgconn *conn, const char *query)) \
	X(getResult, sjni_pgresult *, (sjni_pgconn *conn)) \
	X(consumeInput, int, (sjni_pgconn *conn)) \
	X(exec, sjni_pgresult *, (sjni_pgconn *conn, const char *query)) \
	X(execParams, sjni_pgresult *, (sjni_pgconn *conn, const char *command, int nParams, \
		const sjni_oid *paramTypes, const char *const *paramValues, const int *paramLengths, \
		const int *paramFormats, int resultFormat)) \
	X(prepare, sjni_pgresult *, (sjni_pgconn *conn, const char *stmtName, const char *query, \
		int nParams, const sjni_oid *paramTypes)) \
	X(execPrepared, sjni_pgresult *, (sjni_pgconn *conn, const char *stmtName, int nParams, \
		const char *const *paramValues, const int *paramLengths, const int *paramFormats, \
		int resultFormat)) \
	X(describePrepared, sjni_pgresult *, (sjni_pgconn *conn, const char *stmt)) \
	X(resultStatus, int, (const sjni_pgresult *res)) \
	X(ntuples, int, (const sjni_pgresult *res)) \
	X(nfields, int, (const sjni_pgresult *res)) \
	X(fname, char *, (const sjni_pgresult *res, int field_num)) \
	X(ftable, sjni_oid, (const sjni_pgresult *res, int field_num)) \
	X(ftablecol, int, (const sjni_pgresult *res, int field_num)) \
	X(fformat, int, (const sjni_pgresult *res, int field_num)) \
	X(ftype, sjni_oid, (const sjni_pgresult *res, int field_num)) \
	X(fsize, int, (const sjni_pgresult *res, int field_num)) \
	X(fmod, int, (const sjni_pgresult *res, int field_num)) \
	X(getvalue, char *, (const sjni_pgresult *res, int tup_num, int field_num)) \
	X(getlength, int, (const sjni_pgresult *res, int tup_num, int field_num)) \
	X(getisnull, int, (const sjni_pgresult *res, int tup_num, int field_num)) \
	X(nparams, int, (const sjni_pgresult *res)) \
	X(paramtype, sjni_oid, (const sjni_pgresult *res, int param_num)) \
	X(cmdStatus, char *, (sjni_pgresult *res)) \
	X(cmdTuples, char *, (sjni_pgresult *res)) \
	X(oidValue, sjni_oid, (const sjni_pgresult *res)) \
	X(clear, void, (sjni_pgresult *res)) \
	X(freemem, void, (void *ptr)) \
	X(resultErrorMessage, char *, (const sjni_pgresult *res)) \
	X(resultErrorField, char *, (const sjni_pgresult *res, int fieldcode)) \
	X(setNoticeReceiver, sjni_notice_receiver, (sjni_pgconn *conn, sjni_notice_receiver proc, \
		void *arg)) \
	X(escapeLiteral, char *, (sjni_pgconn *conn, const char *str, size_t len)) \
	X(escapeIdentifier, char *, (sjni_pgconn *conn, const char *str, size_t len)) \
	X(getCancel, sjni_pgcancel *, (sjni_pgconn *conn)) \
	X(cancel, int, (sjni_pgcancel *cancel, char *errbuf, int errbufsize)) \
	X(freeCancel, void, (sjni_pgcancel *cancel)) \
	X(putCopyData, int, (sjni_pgconn *conn, const char *buffer, int nbytes)) \
	X(putCopyEnd, int, (sjni_pgconn *conn, const char *errormsg)) \
	X(getCopyData, int, (sjni_pgconn *conn, char **buffer, int async)) \
	X(notifies, sjni_pgnotify *, (sjni_pgconn *conn))

/*
 * Optional functions, in feature-bit order (bit 0 first): libpq 17 and 18 additions
 * and the SPQX extensions. A missing one leaves its pointer NULL.
 */
#define SJNI_OPTIONAL_FUNCTIONS(X) \
	X(closePrepared, sjni_pgresult *, (sjni_pgconn *conn, const char *stmt)) \
	X(closePortal, sjni_pgresult *, (sjni_pgconn *conn, const char *portal)) \
	X(socketPoll, int, (int sock, int forRead, int forWrite, int64_t end_time)) \
	X(getCurrentTimeUSec, int64_t, (void)) \
	X(setChunkedRowsMode, int, (sjni_pgconn *conn, int chunkSize)) \
	X(Xversion, const char *, (void)) \
	X(XclusterDrop, int, (const char *host, const char *port, char *errbuf, int errbufsize)) \
	X(Xreset, int, (sjni_pgconn *conn)) \
	X(Xdump, int, (sjni_pgconn *conn, char **buffer, size_t *length)) \
	X(Xrestore, int, (sjni_pgconn *conn, const char *buffer, size_t length)) \
	X(XbindPortal, sjni_pgresult *, (sjni_pgconn *conn, const char *portalName, \
		const char *stmtName, int nParams, const char *const *paramValues, \
		const int *paramLengths, const int *paramFormats, int resultFormat)) \
	X(XexecutePortal, sjni_pgresult *, (sjni_pgconn *conn, const char *portalName, int maxRows)) \
	X(XresultSuspended, int, (const sjni_pgresult *res))

/* Feature bit numbers: SJNI_FEATURE_closePrepared = 0, ... in the order above. */
enum
{
#define X(name, ret, args) SJNI_FEATURE_##name,
	SJNI_OPTIONAL_FUNCTIONS(X)
#undef X
	SJNI_FEATURE_COUNT
};

struct sjni_api
{
#define X(name, ret, args) ret (*name) args;
	SJNI_REQUIRED_FUNCTIONS(X)
	SJNI_OPTIONAL_FUNCTIONS(X)
#undef X
};

/*
 * The functions of the loaded library. Defined in sjni_util.c, filled by the load
 * native method (sjni_load.c); read only after sjni_require_loaded() said yes.
 */
extern struct sjni_api sjni_pq;

/* ---- kinds of org.stuntgres.pq.PqException (tied to Java by sjni_check.c) ---- */

enum
{
	SJNI_KIND_NOT_LOADED = 1,
	SJNI_KIND_LOAD_FAILED = 2,
	SJNI_KIND_UNSUPPORTED_PLATFORM = 3,
	SJNI_KIND_OUT_OF_MEMORY = 4,
	SJNI_KIND_CLOSED = 5,
	SJNI_KIND_BAD_ARGUMENT = 6,
	SJNI_KIND_TOO_LARGE = 7,
	SJNI_KIND_CALL_FAILED = 8,
	SJNI_KIND_CONNECT_FAILED = 9
};

/* Largest Java array the shim allocates (bytes or elements). */
#define SJNI_MAX_ARRAY 0x7FFFFFF7

/* ---- connection wrapper ---- */

/* One queued notice: fields_len bytes of packed fields, then message_len bytes. */
typedef struct sjni_notice
{
	struct sjni_notice *next;
	int			fields_len;
	int			message_len;
	char		data[];
} sjni_notice;

/* What a Java connection handle points to. */
typedef struct sjni_conn
{
	sjni_pgconn *pg;			/* never NULL between connect and finish */
	sjni_notice *notice_head;	/* oldest queued notice or NULL */
	sjni_notice *notice_tail;
	int			notice_count;
	int			notice_lost;	/* notices dropped because malloc failed */
} sjni_conn;

/* ---- helpers: sjni_load.c ---- */

/* 1 when a library is loaded. */
int			sjni_is_loaded(void);

/* 1 when loaded and no exception pending; otherwise 0. Best-effort NOT_LOADED. */
int			sjni_require_loaded(JNIEnv *env);

/* dlsym of <prefix><name> in the loaded library, NULL when absent or not loaded. */
void	   *sjni_symbol(const char *name);

/* ---- helpers: sjni_util.c ---- */

/* Best-effort PqException(kind, message); preserves an existing pending throwable.
 * Reporting may fail without a pending exception: callers must return failure. */
void		sjni_throw(JNIEnv *env, int kind, const char *fmt,...)
			__attribute__((format(printf, 3, 4)));

/* Best-effort CALL_FAILED with the connection's message; preserves pending identity. */
void		sjni_throw_conn(JNIEnv *env, sjni_conn *conn, const char *what);

/* malloc (at least one byte); NULL on pending entry or failure, with or without
 * a pending exception. Allocation failure attempts OUT_OF_MEMORY reporting. */
void	   *sjni_alloc(JNIEnv *env, size_t size);

/*
 * NUL-terminated malloc copy of a Java byte[] (never NULL here); *len gets the
 * length only on success when len is not NULL. NULL means failure, with or without
 * a pending exception; a failed region copy frees the provisional copy.
 */
char	   *sjni_dup_bytes(JNIEnv *env, jbyteArray array, jsize *len);

/* New byte[] copy (empty success is nonnull); NULL means failure, with or without
 * a pending exception. Preserves pending identity; never publishes a partial copy. */
jbyteArray	sjni_new_bytes(JNIEnv *env, const char *data, size_t len);

/* Borrow the wrapper; NULL on pending entry or handle 0 (best-effort CLOSED).
 * NULL means failure even without a pending exception; never releases the handle. */
sjni_conn  *sjni_conn_of(JNIEnv *env, jlong handle);

/*
 * Pack the error fields of res: for every code of SJNI_DIAG_FIELDS that is present,
 * the code byte, the value bytes and one NUL. Returns the size; writes when out is
 * not NULL (out must have room for the size a call with NULL returned).
 */
size_t		sjni_pack_fields(const sjni_pgresult *res, char *out);

/* ---- helpers: sjni_result.c ---- */

/*
 * Own res at entry and clear every nonnull res exactly once, including pending entry.
 * NULL res attempts CALL_FAILED with the connection's message unless already pending.
 * Return a complete PqResult or NULL failure, with or without a pending exception.
 */
jobject		sjni_result_to_java(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res);

/* ---- helpers: sjni_notice.c ---- */

/* Install the notice receiver of the shim on a fresh connection. */
void		sjni_notice_install(sjni_conn *conn);

/* Free every queued notice (called by finish). */
void		sjni_notice_discard(sjni_conn *conn);

/* ---- helpers: sjni_params.c ---- */

/*
 * Parameter arrays of execParams and execPrepared. sjni_params_load fills p from
 * the Java arrays (types and formats may be NULL). It zeroes p before any failure;
 * 0 means failure with or without a pending exception. The caller must always call
 * sjni_params_free after failure; it safely releases a half-filled struct.
 */
typedef struct sjni_params
{
	int			count;
	sjni_oid   *types;			/* NULL when the Java array was null */
	const char **values;		/* count pointers; a NULL entry is SQL NULL */
	int		   *lengths;		/* count lengths in bytes */
	int		   *formats;		/* NULL (all text) when the Java array was null */
	char	   *arena;			/* backing store of the values, NUL after each */
} sjni_params;

int			sjni_params_load(JNIEnv *env, jintArray types, jobjectArray values,
							 jintArray formats, sjni_params *p);
void		sjni_params_free(sjni_params *p);

#endif							/* SJNI_H */
```

### 4.2 Loading

`PqLibrary.load0` is the cooperative binding's target-admission entry point. The host
boundary is §2.2: compatible ordinary classloaders participate automatically; direct
engine preloads, old uncoordinated shims, dlmopen, admission reentry and hostile native
interposition are unsupported. Arbitrary unregistered renamed preloads are not detected.
Initial target/dependency pathname bindings and contents remain stable. Unrelated
application-owned libpq does not claim this binding-selected slot.

The complete implementation has two C responsibilities and one private header:
`sjni_load_broker.c` owns ordinary-C discovery/election/flight bookkeeping;
`sjni_load.c` owns JNI input ownership, target work and per-shim publication.
`sjni_load_broker.h` is shared only by those files, never installed or added to sjni.h.
All eight inter-file declarations are hidden. The one new visible ordinary function
is exactly `void *stuntgres_jni_load_broker_v1(void)`; it returns hidden static storage
without allocation, locking, mutation, JNI or callbacks. The three original JNI
methods and JNI_OnLoad remain byte-compatible; the exact inventory has five exports.

1. Copy required JNI inputs outside locks. Helper NULL/0 stops with false regardless
   of pending state; preserve existing Throwable identity and unwind owned resources.
2. Count ordered object/name/PT_LOAD storage with an overflow-checked metadata-only
   callback, allocate one aligned arena outside the callback, then fill it. Require
   dlpi_subs coverage. No callback allocates, stats, invokes loader/JNI or reports.
   Truncation, exhausted capacity, invalid metadata or removal refuses admission.
3. Pin every named object with NOLOAD|LAZY|LOCAL outside callbacks. Verify pinned
   mapping/name identity. Continuously retain ALL pins and validate removal generation
   BEFORE any getter/descriptor read against copied bounds. This rejects removal/ABA,
   including a replacement with smaller mapped extents. Additions append and may be
   accepted; fill-capacity exhaustion fails rather than silently omitting an object.
4. Probe getters only after that barrier. A dependency-inherited definition is not a
   direct participant. Validate ordinary GLOBAL DEFAULT FUNC/executable provenance,
   then independently validate returned storage's defining object, alignment and
   overflow-safe readable header extent before reading it. Require exact v1/full size,
   reserved zero and readable/writable extent for the COMPLETE synchronization suffix.
   Validate removal again after complete pin/probe. Prefix-only participants reject.
5. Scan ALL participants. Incompatibility/multiple elected markers fail closed.
   Adopt one verified elected provider even when an earlier descriptor is empty;
   otherwise strong-CAS the first participant's atomic pin from NULL to its retained
   handle, acq_rel/acquire. Winner transfers one reference obligation forever; loser
   adopts the acquire-observed winner and closes its own obligation even when handle
   pointers compare equal. Never copy/clear markers. Close other pins unlocked.
6. Reserve one logical native flight under the provider mutex; predicate-loop waits
   use its condition and same mutex. Waiting releases/reacquires physically. Release
   the mutex before all external work; there is no whole-operation shim load_lock.
7. Preserve per-shim repeated textual path/prefix behavior. Validate absolute target
   path/stat, compare broker device/inode/prefix, and refuse a different identity
   before target dlopen/constructors, including renamed copies. Same identity may
   initialize another shim or recover. Retain the conservative basename guard, with
   stat outside callbacks; it is not arbitrary renamed-preload detection.
8. Stage path then prefix ownership before opens; first strdup failure skips second.
   Per-shim immutable publication owns separate staged strings. Check sigfillset and
   initial pthread_sigmask before dependency/target opens; never restore unsaved state.
9. Open dependencies in order and the target once, signals blocked. Record actual
   target residency/reference/strings in short bookkeeping before later fallible work.
   Restore an acquired mask once. Failure is false/no NEW native or Java publication,
   retaining real residency. Combined open/restore errors retain both diagnostics.
10. Capture a real mapping witness and resolve52 required/13 optional functions into
    locals, preserving missing order/count/1023-byte list. Missing symbols attempt the
    original close of THIS reference obligation; equal handle tokens do not merge
    ownership. A released handle becomes unusable. Clear identity/free metadata only
    after positively proving actual unmapping; NODELETE/uncertain residency retains
    identity and blocks different targets, but permits same-identity reopen/revalidation.
11. Stage the complete per-shim table/fields, retain broker reference ownership, then
    clear/broadcast/complete the flight and successfully release the broker BEFORE
    any NEW native loaded publication. The actual PqLibrary per-class logical flight
    remains reserved through load0/accessors, excluding supported same-shim writers;
    distinct classloaders have distinct shim/JNI associations. Publish immutable fields
    and release-store native loaded only after completion succeeds; Java publication
    is independently checked. Private-native/reflective bypass is not the supported
    PqLibrary loading route and supplies none of its reservation guarantees.
12. Every normal valid-domain post-reservation exit uses native-only completion,
    including pending JNI failure. Free/close/format/report only unlocked, and return
    false/-1 independently of exception reporting. There is no JNI monitor lookup,
    sticky error authority, retry/abort or new thread/ownership framework.

The private LP64 v1 prefix is unchanged through byte87:

| Offset | Field |
|---:|---|
|0|uint64 magic0x534A4E494C4F4144|
|8/12|uint32 ABI1/complete descriptor size|
|16|actually atomic provider pin|
|24/28|uint32 residency/reserved zero|
|32/40|uint64 normalized device/inode|
|48|target handle/reference record|
|56/64|owned diagnostic path/prefix|
|72/80|mapping bias/PT_LOAD witness|

The statically initialized process-private nonrobust NORMAL pthread mutex begins88,
followed by condition/inflight. Assertions require LP64, always-lock-free pointer
atomics, all offsets/alignment and complete suffix: x86-64 condition128/inflight176/
size184; AArch64 condition136/inflight184/size192. These calculations/assertions are
not claims that both architectures have actually compiled or run. No live mutex or
condition is copied, reset or reinitialized. Prove the identical pinned receiver,
current-thread ownership and one-acquire/one-release on CAS/ABA/condition paths.

POSIX permits spurious condition wakeups, releases/reacquires the predicate mutex,
and never returns EINTR; external pthread cancellation is unsupported, not Java
Thread.interrupt. Under the valid initialized owned NORMAL/glibc preconditions,
ordinary unlock returns0. Raw unknown-ownership nonzero release takes exceptional
STOP to JNI_FALSE without speculative reacquire, cleanup, reporting or publication;
there is NO recovery, liveness, mask-restoration or leak-free guarantee outside the
proved domain. It is not an ordinary recoverable target-load failure. Known-owned
cleanup stays checked. AFTER-real0 status perturbation, if tested, is explicitly
KNOWNRELEASED mediation; any separate proof cleanup is not production recovery.
Never infer released ownership from a raw nonzero report or certify false success.

Primary synchronization/discovery basis: glibc2.39 `elf/dl-iteratephdr.c`,
`elf/dl-object.c` (append under loader-list lock), `nptl/pthread_mutex_unlock.c`
(normal branch returns0); POSIX pthread_cond_wait/pthread_mutex_unlock; C11 strong
CAS rules. The contender argument assumes one ordinary namespace, continuous pins,
append ordering and finite nonwrapping generation counters, not generic ELF magic.

`sjni_symbol` retains its hidden ABI and resolves through published per-shim handle/
prefix. Diagnostics retain existing exact path/already-loaded/other-copy/missing
symbol messages. New LOAD_FAILED stage texts are `cannot load <path>: cannot inspect
loaded native objects: <reason>`, `incompatible native loader coordination ABI from
<shim path>`, `multiple native loader coordinators are already elected`, and `cannot
prepare/block/restore signal mask: <actual reason>`, with the same cannot-load prefix.
A combined failure appends `; cannot restore signal mask: <actual reason>`.

The complete private header and two C translation units (PQ-02C) follow. The approved
whole-owner cap1114 includes header82 + broker467 + JNI362 + PqLibrary203; each file
remains<=500. Counts and compilation/runtime results are separate evidence.

Complete `sjni_load_broker.h`:

```c
/* sjni_load_broker.h - private cooperative-admission interface, never installed. */
#ifndef SJNI_LOAD_BROKER_H
#define SJNI_LOAD_BROKER_H

#include <pthread.h>
#include <stdatomic.h>
#include <stddef.h>
#include <stdint.h>
#include <sys/stat.h>

struct broker {
    uint64_t magic;
    uint32_t abi, size;
    _Atomic(void *) provider;
    uint32_t resident, reserved;
    uint64_t dev, ino;
    void *target;
    char *path, *prefix;
    uintptr_t bias, witness;
    pthread_mutex_t mutex;
    pthread_cond_t condition;
    uint32_t inflight;
};
#define OFFSET(field, value) \
    _Static_assert(offsetof(struct broker, field) == (value), #field " offset")
_Static_assert(sizeof(void *) == 8 && sizeof(uintptr_t) == 8, "LP64 pointers");
_Static_assert(sizeof(long) == 8 && ATOMIC_POINTER_LOCK_FREE == 2, "LP64 atomic ABI");
_Static_assert(sizeof(_Atomic(void *)) == 8, "provider atomic size");
_Static_assert(_Alignof(_Atomic(void *)) == 8, "provider atomic alignment");
_Static_assert(_Alignof(struct broker) == 8, "broker alignment");
OFFSET(magic, 0);
OFFSET(abi, 8);
OFFSET(size, 12);
OFFSET(provider, 16);
OFFSET(resident, 24);
OFFSET(reserved, 28);
OFFSET(dev, 32);
OFFSET(ino, 40);
OFFSET(target, 48);
OFFSET(path, 56);
OFFSET(prefix, 64);
OFFSET(bias, 72);
OFFSET(witness, 80);
OFFSET(mutex, 88);
#if defined(__x86_64__)
_Static_assert(sizeof(pthread_mutex_t) == 40, "x86-64 mutex ABI");
OFFSET(condition, 128);
OFFSET(inflight, 176);
_Static_assert(sizeof(struct broker) == 184, "x86-64 full broker ABI");
#elif defined(__aarch64__)
_Static_assert(sizeof(pthread_mutex_t) == 48, "AArch64 mutex ABI");
OFFSET(condition, 136);
OFFSET(inflight, 184);
_Static_assert(sizeof(struct broker) == 192, "AArch64 full broker ABI");
#else
#error Unsupported broker architecture
#endif
_Static_assert(sizeof(pthread_cond_t) == 48, "condition ABI");
_Static_assert(_Alignof(pthread_mutex_t) == 8, "mutex alignment");
_Static_assert(_Alignof(pthread_cond_t) == 8, "condition alignment");
#undef OFFSET

/* STOP means unknown ownership: propagate without cleanup, reporting or retry. */
enum sjni_broker_result { SJNI_BROKER_STOP = -1, SJNI_BROKER_FAILED, SJNI_BROKER_OK };
__attribute__((visibility("hidden"))) struct broker *
sjni_broker_discover(const char *path, char *err, size_t errsize);
__attribute__((visibility("hidden"))) int
sjni_broker_reserve(struct broker *b, const char *path, char *err, size_t errsize);
__attribute__((visibility("hidden"))) int
sjni_broker_release(struct broker *b);
__attribute__((visibility("hidden"))) int
sjni_broker_complete(struct broker *b, int *failure);
__attribute__((visibility("hidden"))) int
sjni_broker_legacy_guard(const char *path, const struct stat *st, char *err, size_t errsize);
__attribute__((visibility("hidden"))) int
sjni_broker_target_witness(void *handle, uintptr_t *bias, uintptr_t *witness);
__attribute__((visibility("hidden"))) int
sjni_broker_mapping_gone(uintptr_t bias, uintptr_t witness);
__attribute__((visibility("hidden"))) const char *
sjni_broker_loader_error(void);

#endif
```

Complete `sjni_load_broker.c`:

```c
/* sjni_load_broker.c - ordinary-C discovery, election and logical-flight control. */
#include <dlfcn.h>
#include <elf.h>
#include <link.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "sjni_load_broker.h"

#define BROKER_MAGIC UINT64_C(0x534A4E494C4F4144)
#define BROKER_GETTER "stuntgres_jni_load_broker_v1"
static struct broker own_broker = {
    .magic = BROKER_MAGIC, .abi = 1, .size = sizeof(struct broker),
    .provider = ATOMIC_VAR_INIT(NULL),
    .mutex = PTHREAD_MUTEX_INITIALIZER, .condition = PTHREAD_COND_INITIALIZER
};
static _Atomic(struct broker *) broker_cache;

__attribute__((visibility("default"))) void *
stuntgres_jni_load_broker_v1(void)
{
    return &own_broker;
}

/* All record/name/segment storage is in one malloc-aligned owned arena. */
struct segment {
    uintptr_t lo, hi;
    uint32_t flags;
};
struct object {
    struct object *next;
    char *name;
    struct segment *segments;
    size_t nsegments;
    uintptr_t bias, witness;
    void *pin;
    struct link_map *map;
    struct broker *descriptor;
};
struct snapshot {
    void *arena;
    size_t capacity, used;
    struct object *first, *last;
    unsigned long long adds, subs;
    int mode, seen;
    const char *failure;
};

static int
snapshot_callback(struct dl_phdr_info *info, size_t supplied, void *data)
{
    struct snapshot *s = data;
    size_t count = 0, bytes, namesize, alignment = _Alignof(max_align_t);
    struct object *o = NULL;
    if (supplied < offsetof(struct dl_phdr_info, dlpi_subs) + sizeof info->dlpi_subs) {
        s->failure = "loaded-object metadata lacks removal generation";
        return 1;
    }
    if (!s->seen) {
        s->adds = info->dlpi_adds;
        s->subs = info->dlpi_subs;
        s->seen = 1;
    } else if (s->subs != info->dlpi_subs) {
        s->failure = "removal generation changed inside snapshot";
        return 1;
    }
    if (s->mode == 2)
        return 1;
    if (info->dlpi_name == NULL || (info->dlpi_phnum && info->dlpi_phdr == NULL)) {
        s->failure = "invalid loaded-object metadata";
        return 1;
    }
    for (size_t i = 0; i < info->dlpi_phnum; i++) {
        const ElfW(Phdr) *p = &info->dlpi_phdr[i];
        if (p->p_type != PT_LOAD)
            continue;
        if (p->p_vaddr > UINTPTR_MAX - info->dlpi_addr ||
            p->p_memsz > UINTPTR_MAX - (info->dlpi_addr + p->p_vaddr)) {
            s->failure = "loaded-object segment extent overflow";
            return 1;
        }
        count++;
    }
    namesize = strlen(info->dlpi_name);
    if (namesize == SIZE_MAX || count > (SIZE_MAX - sizeof(struct object)) /
                                              sizeof(struct segment)) {
        s->failure = "loaded-object snapshot size overflow";
        return 1;
    }
    bytes = sizeof(struct object) + count * sizeof(struct segment);
    if (++namesize > SIZE_MAX - bytes ||
        bytes + namesize > SIZE_MAX - (alignment - 1)) {
        s->failure = "loaded-object snapshot size overflow";
        return 1;
    }
    bytes = (bytes + namesize + alignment - 1) & ~(alignment - 1);
    if (bytes > SIZE_MAX - s->used ||
        (s->mode == 1 && bytes > s->capacity - s->used)) {
        s->failure = "loaded-object snapshot capacity exhausted";
        return 1;
    }
    if (s->mode == 1) {
        o = (struct object *) ((char *) s->arena + s->used);
        o->segments = (struct segment *) (o + 1);
        o->name = (char *) (o->segments + count);
        memcpy(o->name, info->dlpi_name, namesize);
        o->bias = info->dlpi_addr;
        for (size_t i = 0; i < info->dlpi_phnum; i++) {
            const ElfW(Phdr) *p = &info->dlpi_phdr[i];
            if (p->p_type == PT_LOAD) {
                struct segment *segment = &o->segments[o->nsegments++];
                segment->lo = info->dlpi_addr + p->p_vaddr;
                segment->hi = segment->lo + p->p_memsz;
                segment->flags = p->p_flags;
                if (o->nsegments == 1)
                    o->witness = segment->lo;
            }
        }
        if (s->last != NULL)
            s->last->next = o;
        else
            s->first = o;
        s->last = o;
    }
    s->used += bytes;
    return 0;
}

static int
snapshot_take(struct snapshot *s)
{
    unsigned long long subs;
    memset(s, 0, sizeof *s);
    dl_iterate_phdr(snapshot_callback, s);
    if (s->failure != NULL || !s->seen)
        return 0;
    subs = s->subs;
    s->capacity = s->used;
    s->arena = calloc(1, s->capacity ? s->capacity : 1);
    if (s->arena == NULL) {
        s->failure = "out of memory for loaded-object snapshot";
        return 0;
    }
    s->mode = 1;
    s->used = 0;
    s->seen = 0;
    dl_iterate_phdr(snapshot_callback, s);
    if (!s->seen || s->subs != subs)
        s->failure = "loaded objects were removed during snapshot";
    return s->failure == NULL;
}

static int
generation_matches(unsigned long long subs)
{
    struct snapshot generation = {.mode = 2};
    dl_iterate_phdr(snapshot_callback, &generation);
    return generation.seen && generation.failure == NULL && generation.subs == subs;
}

static int
contains(const struct object *o, uintptr_t address, size_t bytes, uint32_t flags)
{
    if (bytes > UINTPTR_MAX - address)
        return 0;
    for (size_t i = 0; i < o->nsegments; i++) {
        const struct segment *segment = &o->segments[i];
        if ((segment->flags & flags) == flags && address >= segment->lo &&
            address + bytes <= segment->hi)
            return 1;
    }
    return 0;
}

const char *
sjni_broker_loader_error(void)
{
    const char *text = dlerror();
    return text != NULL ? text : "native loader supplied no error detail";
}

/* Pin all named maps first; copied bounds are not trusted until generation validation. */
static int
pin_object(struct object *o, char *reason, size_t reason_size)
{
    o->pin = dlopen(o->name, RTLD_NOLOAD | RTLD_LAZY | RTLD_LOCAL);
    if (o->pin == NULL) {
        snprintf(reason, reason_size, "cannot pin %s: %s", o->name, sjni_broker_loader_error());
        return 0;
    }
    if (dlinfo(o->pin, RTLD_DI_LINKMAP, &o->map) != 0) {
        snprintf(reason, reason_size, "cannot identify %s: %s", o->name, sjni_broker_loader_error());
        return 0;
    }
    if (o->map == NULL || (uintptr_t) o->map->l_addr != o->bias ||
        o->map->l_name == NULL || strcmp(o->map->l_name, o->name) != 0 ||
        o->nsegments == 0) {
        snprintf(reason, reason_size, "pinned mapping differs from snapshot for %s", o->name);
        return 0;
    }
    return 1;
}

/* Every named map is now pinned and its copied bounds removal-validated. */
static int
probe_object(struct object *o)
{
    Dl_info address;
    struct link_map *defining = NULL;
    const ElfW(Sym) *symbol = NULL;
    struct broker *descriptor;
    void *entry;
    void *(*getter)(void);
    dlerror();
    entry = dlsym(o->pin, BROKER_GETTER);
    if (entry == NULL)
        return dlerror() != NULL ? 1 : 0;
    if (!dladdr1(entry, &address, (void **) &defining, RTLD_DL_LINKMAP))
        return 0;
    if (defining != o->map)
        return 1; /* Dependency-inherited getter: not this object's participant. */
    if (!contains(o, (uintptr_t) entry, 1, PF_R | PF_X) ||
        !dladdr1(entry, &address, (void **) &symbol, RTLD_DL_SYMENT) ||
        symbol == NULL || !contains(o, (uintptr_t) symbol, sizeof *symbol, PF_R))
        return -1;
    if (ELF64_ST_BIND(symbol->st_info) != STB_GLOBAL ||
        ELF64_ST_TYPE(symbol->st_info) != STT_FUNC ||
        ELF64_ST_VISIBILITY(symbol->st_other) != STV_DEFAULT ||
        symbol->st_shndx == SHN_UNDEF || address.dli_sname == NULL ||
        strcmp(address.dli_sname, BROKER_GETTER) != 0 || symbol->st_size == 0 ||
        symbol->st_value > UINTPTR_MAX - o->bias ||
        o->bias + symbol->st_value != (uintptr_t) entry ||
        !contains(o, (uintptr_t) entry, symbol->st_size, PF_R | PF_X))
        return -1;
    *(void **) &getter = entry;
    descriptor = getter();
    if (descriptor == NULL || (uintptr_t) descriptor % _Alignof(struct broker) ||
        !dladdr1(descriptor, &address, (void **) &defining, RTLD_DL_LINKMAP) ||
        defining != o->map ||
        !contains(o, (uintptr_t) descriptor, offsetof(struct broker, dev), PF_R))
        return -1;
    if (descriptor->magic != BROKER_MAGIC || descriptor->abi != 1 ||
        descriptor->size != sizeof(struct broker) ||
        !contains(o, (uintptr_t) descriptor, sizeof *descriptor, PF_R | PF_W))
        return -1;
    if (descriptor->reserved != 0)
        return -1;
    o->descriptor = descriptor;
    return 1;
}

struct broker *
sjni_broker_discover(const char *path, char *err, size_t errsize)
{
    struct snapshot s;
    struct object *first = NULL, *elected = NULL;
    struct broker *result = NULL;
    const char *reason = NULL;
    char inspection[512] = "cannot identify getter's defining object";
    if (!snapshot_take(&s)) {
        reason = s.failure != NULL ? s.failure : "empty loaded-object inspection";
        goto done;
    }
    for (struct object *o = s.first; o != NULL; o = o->next) {
        if (o->name[0] != '\0' && !pin_object(o, inspection, sizeof inspection)) {
            reason = inspection;
            goto done;
        }
    }
    /* No symbol/header/storage access may precede this ABA/removal barrier. */
    if (!generation_matches(s.subs)) {
        reason = "loaded objects removed before completed pinning";
        goto done;
    }
    for (struct object *o = s.first; o != NULL; o = o->next) {
        int status;
        void *marker;
        if (o->name[0] == '\0')
            continue;
        status = probe_object(o);
        if (status < 0) {
            snprintf(err, errsize,
                     "cannot load %s: incompatible native loader coordination ABI from %s",
                     path, o->name);
            goto done;
        }
        if (status == 0) {
            reason = inspection;
            goto done;
        }
        if (o->descriptor == NULL)
            continue;
        if (first == NULL)
            first = o;
        marker = atomic_load_explicit(&o->descriptor->provider, memory_order_acquire);
        if (marker != NULL) {
            if (marker != o->pin) {
                reason = "elected provider marker does not identify its pinned object";
                goto done;
            }
            if (elected != NULL) {
                snprintf(err, errsize,
                         "cannot load %s: multiple native loader coordinators are already elected",
                         path);
                goto done;
            }
            elected = o;
        }
    }
    if (first == NULL || !generation_matches(s.subs)) {
        reason = "participant missing or loaded objects removed before completed pinning";
        goto done;
    }
    if (elected == NULL) {
        void *expected = NULL;
        elected = first;
        if (atomic_compare_exchange_strong_explicit(&first->descriptor->provider,
                &expected, first->pin, memory_order_acq_rel, memory_order_acquire)) {
            first->pin = NULL; /* Exactly this NOLOAD reference transfers forever. */
        } else if (expected != first->pin) {
            reason = "elected provider marker changed to an invalid handle";
            goto done;
        }
        /* On loss, keep and close our temporary obligation even for equal handles. */
    }
    result = elected->descriptor;
    {
        struct broker *cached = atomic_load_explicit(&broker_cache, memory_order_acquire);
        if (cached != NULL && cached != result) {
            reason = "elected provider differs from this shim's verified provider";
            result = NULL;
            goto done;
        }
    }
    atomic_store_explicit(&broker_cache, result, memory_order_release);
 done:
    for (struct object *o = s.first; o != NULL; o = o->next)
        if (o->pin != NULL)
            dlclose(o->pin);
    free(s.arena);
    if (reason != NULL)
        snprintf(err, errsize, "cannot load %s: cannot inspect loaded native objects: %s",
                 path, reason);
    return result;
}

int
sjni_broker_legacy_guard(const char *path, const struct stat *selected, char *err, size_t errsize)
{
    struct snapshot s;
    const char *base = strrchr(path, '/') + 1;
    int ok = 0;
    if (!snapshot_take(&s)) {
        snprintf(err, errsize, "cannot load %s: cannot inspect loaded native objects: %s",
                 path, s.failure != NULL ? s.failure : "empty loaded-object inspection");
        goto done;
    }
    for (struct object *o = s.first; o != NULL; o = o->next) {
        const char *slash = strrchr(o->name, '/');
        struct stat st;
        if (o->name[0] == '\0' || strcmp(slash ? slash + 1 : o->name, base) != 0)
            continue;
        if (stat(o->name, &st) == 0 && st.st_dev == selected->st_dev &&
            st.st_ino == selected->st_ino)
            continue;
        snprintf(err, errsize,
                 "cannot load %s: another copy is already loaded in this process from %s",
                 path, o->name);
        goto done;
    }
    if (!generation_matches(s.subs)) {
        snprintf(err, errsize,
                 "cannot load %s: cannot inspect loaded native objects: removal during legacy check",
                 path);
        goto done;
    }
    ok = 1;
 done:
    free(s.arena);
    return ok;
}

/* Called unlocked while a live target reference keeps its map readable. */
int
sjni_broker_target_witness(void *handle, uintptr_t *bias, uintptr_t *witness)
{
    struct link_map *map = NULL;
    struct snapshot s;
    int found = 0;
    if (dlinfo(handle, RTLD_DI_LINKMAP, &map) != 0 || map == NULL || map->l_name == NULL)
        return 0;
    if (!snapshot_take(&s)) {
        free(s.arena);
        return 0;
    }
    for (struct object *o = s.first; o != NULL; o = o->next)
        if (o->bias == (uintptr_t) map->l_addr && strcmp(o->name, map->l_name) == 0 &&
            o->nsegments != 0) {
            *bias = o->bias;
            *witness = o->witness;
            found++;
        }
    found = found == 1 && generation_matches(s.subs);
    free(s.arena);
    return found;
}

/* Unknown/surviving mappings stay resident; no released handle is inspected. */
int
sjni_broker_mapping_gone(uintptr_t bias, uintptr_t witness)
{
    struct snapshot s;
    int gone = 1;
    if (!snapshot_take(&s)) {
        free(s.arena);
        return 0;
    }
    for (struct object *o = s.first; o != NULL; o = o->next) {
        if (o->bias == bias || contains(o, witness, 1, 0))
            gone = 0;
    }
    gone = gone && generation_matches(s.subs);
    free(s.arena);
    return gone;
}

/* A raw nonzero return proves neither held nor released; never infer ownership. */
int
sjni_broker_release(struct broker *b)
{
    return pthread_mutex_unlock(&b->mutex) == 0 ? SJNI_BROKER_OK : SJNI_BROKER_STOP;
}

int
sjni_broker_reserve(struct broker *b, const char *path, char *err, size_t errsize)
{
    int rc = pthread_mutex_lock(&b->mutex);
    if (rc != 0)
        return SJNI_BROKER_STOP;
    while (b->inflight) {
        rc = pthread_cond_wait(&b->condition, &b->mutex);
        if (rc != 0) {
            /* Conforming nonrobust wait errors leave this mutex owned. */
            if (sjni_broker_release(b) == SJNI_BROKER_STOP)
                return SJNI_BROKER_STOP;
            snprintf(err, errsize, "cannot load %s: cannot inspect loaded native objects: %s",
                     path, strerror(rc));
            return SJNI_BROKER_FAILED;
        }
    }
    b->inflight = 1;
    return sjni_broker_release(b);
}

/* Broadcast failure does not revoke established ownership: still release once. */
int
sjni_broker_complete(struct broker *b, int *failure)
{
    int rc = pthread_mutex_lock(&b->mutex);
    if (rc != 0)
        return SJNI_BROKER_STOP;
    b->inflight = 0;
    rc = pthread_cond_broadcast(&b->condition);
    if (rc != 0 && *failure == 0)
        *failure = rc;
    return sjni_broker_release(b);
}
```

Complete `sjni_load.c`:

```c
/* sjni_load.c - JNI target admission and immutable per-shim publication. */
#include <dlfcn.h>
#include <errno.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "sjni.h"
#include "sjni_load_broker.h"
#include "org_stuntgres_pq_PqLibrary.h"

static atomic_int loaded;
static void *library;
static char *loaded_path, *loaded_prefix;
static int feature_bits;

int
sjni_is_loaded(void)
{
    return atomic_load_explicit(&loaded, memory_order_acquire);
}

int
sjni_require_loaded(JNIEnv *env)
{
    if ((*env)->ExceptionCheck(env))
        return 0;
    if (sjni_is_loaded())
        return 1;
    sjni_throw(env, SJNI_KIND_NOT_LOADED, "the native library is not loaded");
    return 0;
}

static void *
lookup(void *handle, const char *prefix, const char *name)
{
    char symbol[128];
    snprintf(symbol, sizeof symbol, "%s%s", prefix, name);
    return dlsym(handle, symbol);
}

void *
sjni_symbol(const char *name)
{
    return sjni_is_loaded() ? lookup(library, loaded_prefix, name) : NULL;
}

static int
resolve(void *handle, const char *prefix, struct sjni_api *api, int *features,
        char *missing, size_t missing_size)
{
    int count = 0;
    size_t used = 0;
    missing[0] = '\0';
    *features = 0;
#define X(name, ret, args) \
    *(void **) &api->name = lookup(handle, prefix, #name); \
    if (api->name == NULL) { \
        if (used < missing_size) \
            used += (size_t) snprintf(missing + used, missing_size - used, \
                                     "%s%s%s", count ? ", " : "", prefix, #name); \
        count++; \
    }
    SJNI_REQUIRED_FUNCTIONS(X)
#undef X
#define X(name, ret, args) \
    *(void **) &api->name = lookup(handle, prefix, #name); \
    if (api->name != NULL) \
        *features |= 1 << SJNI_FEATURE_##name;
    SJNI_OPTIONAL_FUNCTIONS(X)
#undef X
    return count;
}

/* The logical flight owns mutable payload; all external work is physically unlocked. */
static int
load_flight(JNIEnv *env, struct broker *b, char **deps, int ndeps,
            const char *path, const char *prefix, char *err, size_t errsize)
{
    struct stat st;
    struct sjni_api api;
    sigset_t all, old;
    char missing[1024];
    char *path_copy = NULL, *prefix_copy = NULL;
    char *shim_path = NULL, *shim_prefix = NULL;
    char *discard_path = NULL, *discard_prefix = NULL;
    void *handle = NULL, *previous = NULL;
    uintptr_t bias = 0, witness = 0;
    int ok = 0, features = 0, nmissing, rc, have_witness = 0;
    int sync_failure = 0, publish = 0;
    if ((*env)->ExceptionCheck(env))
        goto complete;
    if (sjni_is_loaded()) {
        if (strcmp(path, loaded_path) == 0 && strcmp(prefix, loaded_prefix) == 0)
            ok = 1;
        else
            snprintf(err, errsize, "cannot load %s: the native library %s is already loaded",
                     path, loaded_path);
        goto complete;
    }
    if (path[0] != '/') {
        snprintf(err, errsize, "cannot load %s: the path is not absolute", path);
        goto complete;
    }
    if (stat(path, &st) != 0) {
        snprintf(err, errsize, "cannot load %s: no such file", path);
        goto complete;
    }
    if (b->resident && (b->dev != (uint64_t) st.st_dev ||
                       b->ino != (uint64_t) st.st_ino || strcmp(b->prefix, prefix) != 0)) {
        snprintf(err, errsize,
                 "cannot load %s: another copy is already loaded in this process from %s",
                 path, b->path);
        goto complete;
    }
    if (!sjni_broker_legacy_guard(path, &st, err, errsize))
        goto complete;
    path_copy = strdup(path);
    if (path_copy == NULL)
        goto out_of_memory;
    prefix_copy = strdup(prefix);
    if (prefix_copy == NULL)
        goto out_of_memory;
    /* Per-shim publication owns separate strings from mutable broker metadata. */
    shim_path = strdup(path);
    if (shim_path == NULL)
        goto out_of_memory;
    shim_prefix = strdup(prefix);
    if (shim_prefix == NULL)
        goto out_of_memory;
    if (sigfillset(&all) != 0) {
        snprintf(err, errsize, "cannot load %s: cannot prepare signal mask: %s",
                 path, strerror(errno));
        goto complete;
    }
    rc = pthread_sigmask(SIG_SETMASK, &all, &old);
    if (rc != 0) {
        snprintf(err, errsize, "cannot load %s: cannot block signals: %s", path, strerror(rc));
        goto complete;
    }
    for (int i = 0; i < ndeps; i++) {
        if (dlopen(deps[i], RTLD_NOW | RTLD_LOCAL) == NULL) {
            snprintf(err, errsize / 2, "cannot load %s: %s", deps[i], sjni_broker_loader_error());
            break;
        }
    }
    if (err[0] == '\0') {
        handle = dlopen(path, RTLD_NOW | RTLD_LOCAL);
        if (handle == NULL)
            snprintf(err, errsize / 2, "cannot load %s: %s", path, sjni_broker_loader_error());
        else {
            if (pthread_mutex_lock(&b->mutex) != 0)
                return SJNI_BROKER_STOP;
            previous = b->target;
            if (!b->resident) {
                b->resident = 1;
                b->dev = (uint64_t) st.st_dev;
                b->ino = (uint64_t) st.st_ino;
                b->path = path_copy;
                b->prefix = prefix_copy;
                path_copy = NULL;
                prefix_copy = NULL;
            }
            b->target = handle;
            if (sjni_broker_release(b) == SJNI_BROKER_STOP)
                return SJNI_BROKER_STOP;
        }
    }
    rc = pthread_sigmask(SIG_SETMASK, &old, NULL); /* One acquired-mask restore. */
    if (rc != 0) {
        size_t used = strlen(err);
        if (used != 0)
            snprintf(err + used, errsize - used, "; cannot restore signal mask: %s", strerror(rc));
        else
            snprintf(err, errsize, "cannot load %s: cannot restore signal mask: %s",
                     path, strerror(rc));
    }
    if (handle == NULL)
        goto complete;
    have_witness = sjni_broker_target_witness(handle, &bias, &witness);
    if (have_witness) {
        if (pthread_mutex_lock(&b->mutex) != 0)
            return SJNI_BROKER_STOP;
        b->bias = bias;
        b->witness = witness;
        if (sjni_broker_release(b) == SJNI_BROKER_STOP)
            return SJNI_BROKER_STOP;
    } else if (err[0] == '\0') {
        snprintf(err, errsize,
                 "cannot load %s: cannot inspect loaded native objects: cannot identify target mapping",
                 path);
    }
    if (err[0] != '\0')
        goto retain;
    nmissing = resolve(handle, prefix, &api, &features, missing, sizeof missing);
    if (nmissing > 0) {
        int disappeared;
        snprintf(err, errsize, "cannot use %s: %d required symbols are missing: %s",
                 path, nmissing, missing);
        /* Close our obligation once, regardless of numerical handle equality. */
        dlclose(handle);
        handle = NULL;
        disappeared = previous == NULL && have_witness && sjni_broker_mapping_gone(bias, witness);
        if (pthread_mutex_lock(&b->mutex) != 0)
            return SJNI_BROKER_STOP;
        b->target = previous;
        if (disappeared) {
            discard_path = b->path;
            discard_prefix = b->prefix;
            b->path = NULL;
            b->prefix = NULL;
            b->resident = 0;
            b->dev = b->ino = 0;
            b->bias = b->witness = 0;
        }
        if (sjni_broker_release(b) == SJNI_BROKER_STOP)
            return SJNI_BROKER_STOP;
        goto complete;
    }
    if ((*env)->ExceptionCheck(env))
        goto retain;
    /* A prior broker obligation protects the table; release only our extra one. */
    if (previous != NULL) {
        dlclose(handle);
        handle = previous;
    }
    if (pthread_mutex_lock(&b->mutex) != 0)
        return SJNI_BROKER_STOP;
    b->target = handle;
    if (sjni_broker_release(b) == SJNI_BROKER_STOP)
        return SJNI_BROKER_STOP;
    publish = 1;
    ok = 1;
    goto complete;
 retain:
    if (previous != NULL) {
        dlclose(handle);
        if (pthread_mutex_lock(&b->mutex) != 0)
            return SJNI_BROKER_STOP;
        b->target = previous;
        if (sjni_broker_release(b) == SJNI_BROKER_STOP)
            return SJNI_BROKER_STOP;
    }
    /* Otherwise broker owns handle even though neither success flag was published. */
    goto complete;
 out_of_memory:
    snprintf(err, errsize, "cannot load %s: out of memory", path);
 complete:
    if (sjni_broker_complete(b, &sync_failure) == SJNI_BROKER_STOP)
        return SJNI_BROKER_STOP;
    if (sync_failure != 0) {
        ok = 0;
        if (err[0] == '\0')
            snprintf(err, errsize,
                     "cannot load %s: cannot inspect loaded native objects: %s",
                     path, strerror(sync_failure));
    }
    if (ok && publish) {
        /* PqLibrary's per-class flight excludes another writer to this shim. */
        sjni_pq = api;
        feature_bits = features;
        library = handle; /* Borrowed from the broker's retained successful pin. */
        loaded_path = shim_path;
        loaded_prefix = shim_prefix;
        shim_path = NULL;
        shim_prefix = NULL;
        atomic_store_explicit(&loaded, 1, memory_order_release);
    }
    free(path_copy);
    free(prefix_copy);
    free(shim_path);
    free(shim_prefix);
    free(discard_path);
    free(discard_prefix);
    return ok;
}

JNIEXPORT jboolean JNICALL
Java_org_stuntgres_pq_PqLibrary_load0(JNIEnv *env, jclass cls, jobjectArray jdeps,
                                    jbyteArray jpath, jbyteArray jprefix)
{
    char err[2048] = "";
    char *path = NULL, *prefix = NULL;
    char **deps = NULL;
    int ndeps = 0, ok = 0;
    struct broker *b;
    (void) cls;
    if ((*env)->ExceptionCheck(env))
        return JNI_FALSE;
    ndeps = (*env)->GetArrayLength(env, jdeps);
    if (ndeps < 0 || (*env)->ExceptionCheck(env))
        return JNI_FALSE;
    deps = calloc((size_t) ndeps + 1, sizeof *deps);
    if (deps == NULL) {
        sjni_throw(env, SJNI_KIND_OUT_OF_MEMORY, "out of memory in the native shim");
        return JNI_FALSE;
    }
    for (int i = 0; i < ndeps; i++) {
        jbyteArray item = (jbyteArray) (*env)->GetObjectArrayElement(env, jdeps, i);
        if (item == NULL)
            goto done;
        if ((*env)->ExceptionCheck(env)) {
            (*env)->DeleteLocalRef(env, item);
            goto done;
        }
        deps[i] = sjni_dup_bytes(env, item, NULL);
        (*env)->DeleteLocalRef(env, item);
        if (deps[i] == NULL || (*env)->ExceptionCheck(env))
            goto done;
    }
    path = sjni_dup_bytes(env, jpath, NULL);
    if (path == NULL || (*env)->ExceptionCheck(env))
        goto done;
    prefix = sjni_dup_bytes(env, jprefix, NULL);
    if (prefix == NULL || (*env)->ExceptionCheck(env))
        goto done;
    b = sjni_broker_discover(path, err, sizeof err);
    if (b != NULL) {
        int reservation = sjni_broker_reserve(b, path, err, sizeof err);
        if (reservation == SJNI_BROKER_STOP)
            return JNI_FALSE;
        if (reservation == SJNI_BROKER_OK)
            ok = load_flight(env, b, deps, ndeps, path, prefix, err, sizeof err);
        if (ok == SJNI_BROKER_STOP)
            return JNI_FALSE;
    }
    if (!ok && err[0] != '\0')
        sjni_throw(env, SJNI_KIND_LOAD_FAILED, "%s", err);
 done:
    for (int i = 0; i < ndeps; i++)
        free(deps[i]);
    free(deps);
    free(path);
    free(prefix);
    return ok ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqLibrary_features0(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (!sjni_require_loaded(env))
        return -1;
    return feature_bits;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqLibrary_libVersion0(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (!sjni_require_loaded(env))
        return -1;
    return sjni_pq.libVersion();
}

JNIEXPORT jint JNICALL
JNI_OnLoad(JavaVM *vm, void *reserved)
{
    (void) vm;
    (void) reserved;
    return JNI_VERSION_1_8;
}
```
Original experiment2 observations, retained as historical provenance (both JDKs, `-Xcheck:jni`); these do not certify the new coordinator, concurrency, renamed-copy or retained-failure-residency contract:

| Case | Observation |
|---|---|
| libpq 18 with its two dependencies first, prefix `PQ` | loaded; `libVersion` 180006; all five libpq optional functions present, the five `X` extensions absent |
| libpq 18 without the dependencies | `cannot load <path>/libpq.so.5.18: libldap-2.5.so.0: cannot open shared object file: No such file or directory` |
| the host's libpq 16.15 | loaded; `libVersion` 160015; no optional function: every feature flag is false |
| a Go c-shared library with 24 of the required symbols (the libspq validation slice), prefix `SPQ` | `cannot use <path>: 32 required symbols are missing: SPQconnectStart, SPQconnectPoll, SPQtransactionStatus, ...`; the Go runtime had started and the JVM kept working |
| libpq with prefix `SPQ` | `cannot use <path>: 52 required symbols are missing: ...` |
| relative path; missing file | `cannot load libpq.so.5: the path is not absolute`; `cannot load /nonexistent/libspq.so: no such file` |
| a failed load, then a correct one in the same JVM | the second succeeds (nothing is latched by a failure) |
| `ensureLoaded` again after a success, also with the properties now naming another library | returns at once; the loaded library stays |
| `/proc/self/maps` after initializing every class of `org.stuntgres.pq` | no shim, no target library; after the first `ensureLoaded`: the shim, the target and its dependencies |

Flags: `RTLD_NOW` reports a library that cannot be bound completely at load time
instead of at the first call; `RTLD_LOCAL` keeps the target's symbols out of the global
scope, so a libpq that another native library of the application uses is not affected.
The dependencies are found without `LD_LIBRARY_PATH` because the dynamic linker
satisfies a `DT_NEEDED` entry from an object that is already loaded under the same
soname.

Two class loaders in one JVM (application servers, test runners): the JDK refuses to
load one shim file in two loaders,
`java.lang.UnsatisfiedLinkError: Native Library <path> already loaded in another
classloader` **(measured, JDK 17 and 21)**. The loader therefore gives the second class
loader a private copy of the shim file (8.2). Each copy has its own function table and
calls `dlopen` for the same target path; the dynamic linker returns the object that is
already mapped, so the target library exists once **(measured: two class loaders, both
loaded, `/proc/self/maps` shows one `libpq.so.5.18` and two shims)**. A second class
loader asking for a different file of the same name was refused by the original
algorithm's sequential basename step5 **(measured)**. Two copies of a Go library in one JVM did not crash in a20s run
**(measured)**; the check exists because docs/LIBSPQ.md section 7 rule 2 demands one
copy: a second copy would have its own clusters.

### 4.3 Helpers, the function table and the constant checks

`sjni_util.c` (PQ-02B) defines the table `sjni_pq` and the helpers every other file
uses. The complete file:

```c
/* sjni_util.c - helpers shared by every file of the shim. */
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

struct sjni_api sjni_pq;

void
sjni_throw(JNIEnv *env, int kind, const char *fmt,...)
{
	char		text[2048];
	va_list		ap;
	jclass		cls = NULL;
	jmethodID	ctor;
	jbyteArray	bytes = NULL;
	jobject		exc = NULL;
	int			n;

	if ((*env)->ExceptionCheck(env))
		return;
	va_start(ap, fmt);
	n = vsnprintf(text, sizeof text, fmt, ap);
	va_end(ap);
	if (n < 0)
		n = 0;
	if ((size_t) n >= sizeof text)
		n = (int) sizeof text - 1;
	while (n > 0 && text[n - 1] == '\n')
		n--;

	cls = (*env)->FindClass(env, "org/stuntgres/pq/PqException");
	if (cls == NULL)
		goto done;
	ctor = (*env)->GetMethodID(env, cls, "<init>", "(I[B)V");
	if (ctor == NULL)
		goto done;
	bytes = (*env)->NewByteArray(env, n);
	if (bytes == NULL)
		goto done;
	if (n > 0)
	{
		(*env)->SetByteArrayRegion(env, bytes, 0, n, (const jbyte *) text);
		if ((*env)->ExceptionCheck(env))
			goto done;
	}
	exc = (*env)->NewObject(env, cls, ctor, (jint) kind, bytes);
	if ((*env)->ExceptionCheck(env) || exc == NULL)
		goto done;
	if ((*env)->Throw(env, (jthrowable) exc) != JNI_OK)
		goto done;

done:
	if (exc != NULL)
		(*env)->DeleteLocalRef(env, exc);
	if (bytes != NULL)
		(*env)->DeleteLocalRef(env, bytes);
	if (cls != NULL)
		(*env)->DeleteLocalRef(env, cls);
}

void
sjni_throw_conn(JNIEnv *env, sjni_conn *conn, const char *what)
{
	const char *message;

	if ((*env)->ExceptionCheck(env))
		return;
	message = sjni_pq.errorMessage(conn->pg);
	if (message == NULL || message[0] == '\0')
		message = "no error message";
	sjni_throw(env, SJNI_KIND_CALL_FAILED, "%s failed: %s", what, message);
}

void *
sjni_alloc(JNIEnv *env, size_t size)
{
	void	   *p;

	if ((*env)->ExceptionCheck(env))
		return NULL;
	p = malloc(size ? size : 1);
	if (p == NULL)
		sjni_throw(env, SJNI_KIND_OUT_OF_MEMORY,
				   "out of memory in the native shim (%zu bytes)", size);
	return p;
}

char *
sjni_dup_bytes(JNIEnv *env, jbyteArray array, jsize *len)
{
	jsize		n;
	char	   *copy;

	if ((*env)->ExceptionCheck(env))
		return NULL;
	n = (*env)->GetArrayLength(env, array);
	copy = sjni_alloc(env, (size_t) n + 1);
	if (copy == NULL)
		return NULL;
	if (n > 0)
	{
		(*env)->GetByteArrayRegion(env, array, 0, n, (jbyte *) copy);
		if ((*env)->ExceptionCheck(env))
		{
			free(copy);
			return NULL;
		}
	}
	copy[n] = '\0';
	if (len != NULL)
		*len = n;
	return copy;
}

jbyteArray
sjni_new_bytes(JNIEnv *env, const char *data, size_t len)
{
	jbyteArray	array;

	if ((*env)->ExceptionCheck(env))
		return NULL;
	if (len > SJNI_MAX_ARRAY)
	{
		sjni_throw(env, SJNI_KIND_TOO_LARGE,
				   "a value of %zu bytes does not fit in a Java array", len);
		return NULL;
	}
	array = (*env)->NewByteArray(env, (jsize) len);
	if (array == NULL)
		return NULL;
	if (len > 0)
	{
		(*env)->SetByteArrayRegion(env, array, 0, (jsize) len, (const jbyte *) data);
		if ((*env)->ExceptionCheck(env))
		{
			(*env)->DeleteLocalRef(env, array);
			return NULL;
		}
	}
	return array;
}

sjni_conn *
sjni_conn_of(JNIEnv *env, jlong handle)
{
	if ((*env)->ExceptionCheck(env))
		return NULL;
	if (handle == 0)
	{
		sjni_throw(env, SJNI_KIND_CLOSED, "the connection is closed");
		return NULL;
	}
	return (sjni_conn *) (intptr_t) handle;
}

size_t
sjni_pack_fields(const sjni_pgresult *res, char *out)
{
	static const char codes[] = {
#define X(name, code) code,
		SJNI_DIAG_FIELDS(X)
#undef X
	};
	size_t		used = 0;

	for (size_t i = 0; i < sizeof codes; i++)
	{
		const char *value = sjni_pq.resultErrorField(res, codes[i]);
		size_t		n;

		if (value == NULL)
			continue;
		n = strlen(value);
		if (out != NULL)
		{
			out[used] = codes[i];
			memcpy(out + used + 1, value, n + 1);
		}
		used += n + 2;
	}
	return used;
}
```

`sjni_check.c` (PQ-02A) ties the header to the Java constants; a mismatch stops the
build. The complete file:

```c
/* sjni_check.c - compile-time ties between sjni.h and the Java constants. */
#include "sjni.h"
#include "org_stuntgres_pq_ConnStatus.h"
#include "org_stuntgres_pq_DiagField.h"
#include "org_stuntgres_pq_ExecStatus.h"
#include "org_stuntgres_pq_Feature.h"
#include "org_stuntgres_pq_PqException.h"
#include "org_stuntgres_pq_TransactionStatus.h"

#define SAME(java, c) _Static_assert((java) == (c), #java " differs from " #c)

SAME(org_stuntgres_pq_ConnStatus_OK, SJNI_CONNECTION_OK);
SAME(org_stuntgres_pq_ConnStatus_BAD, SJNI_CONNECTION_BAD);

SAME(org_stuntgres_pq_ExecStatus_EMPTY_QUERY, SJNI_RES_EMPTY_QUERY);
SAME(org_stuntgres_pq_ExecStatus_COMMAND_OK, SJNI_RES_COMMAND_OK);
SAME(org_stuntgres_pq_ExecStatus_TUPLES_OK, SJNI_RES_TUPLES_OK);
SAME(org_stuntgres_pq_ExecStatus_COPY_OUT, SJNI_RES_COPY_OUT);
SAME(org_stuntgres_pq_ExecStatus_COPY_IN, SJNI_RES_COPY_IN);
SAME(org_stuntgres_pq_ExecStatus_BAD_RESPONSE, SJNI_RES_BAD_RESPONSE);
SAME(org_stuntgres_pq_ExecStatus_NONFATAL_ERROR, SJNI_RES_NONFATAL_ERROR);
SAME(org_stuntgres_pq_ExecStatus_FATAL_ERROR, SJNI_RES_FATAL_ERROR);
SAME(org_stuntgres_pq_ExecStatus_COPY_BOTH, SJNI_RES_COPY_BOTH);
SAME(org_stuntgres_pq_ExecStatus_SINGLE_TUPLE, SJNI_RES_SINGLE_TUPLE);
SAME(org_stuntgres_pq_ExecStatus_PIPELINE_SYNC, SJNI_RES_PIPELINE_SYNC);
SAME(org_stuntgres_pq_ExecStatus_PIPELINE_ABORTED, SJNI_RES_PIPELINE_ABORTED);
SAME(org_stuntgres_pq_ExecStatus_TUPLES_CHUNK, SJNI_RES_TUPLES_CHUNK);

SAME(org_stuntgres_pq_TransactionStatus_IDLE, SJNI_TRANS_IDLE);
SAME(org_stuntgres_pq_TransactionStatus_ACTIVE, SJNI_TRANS_ACTIVE);
SAME(org_stuntgres_pq_TransactionStatus_INTRANS, SJNI_TRANS_INTRANS);
SAME(org_stuntgres_pq_TransactionStatus_INERROR, SJNI_TRANS_INERROR);
SAME(org_stuntgres_pq_TransactionStatus_UNKNOWN, SJNI_TRANS_UNKNOWN);

#define X(name, code) SAME(org_stuntgres_pq_DiagField_##name, code);
SJNI_DIAG_FIELDS(X)
#undef X

SAME(org_stuntgres_pq_Feature_CLOSE_PREPARED, SJNI_FEATURE_closePrepared);
SAME(org_stuntgres_pq_Feature_CLOSE_PORTAL, SJNI_FEATURE_closePortal);
SAME(org_stuntgres_pq_Feature_SOCKET_POLL, SJNI_FEATURE_socketPoll);
SAME(org_stuntgres_pq_Feature_CURRENT_TIME_USEC, SJNI_FEATURE_getCurrentTimeUSec);
SAME(org_stuntgres_pq_Feature_CHUNKED_ROWS, SJNI_FEATURE_setChunkedRowsMode);
SAME(org_stuntgres_pq_Feature_EXT_VERSION, SJNI_FEATURE_Xversion);
SAME(org_stuntgres_pq_Feature_EXT_CLUSTER_DROP, SJNI_FEATURE_XclusterDrop);
SAME(org_stuntgres_pq_Feature_EXT_RESET, SJNI_FEATURE_Xreset);
SAME(org_stuntgres_pq_Feature_EXT_DUMP, SJNI_FEATURE_Xdump);
SAME(org_stuntgres_pq_Feature_EXT_RESTORE, SJNI_FEATURE_Xrestore);
SAME(org_stuntgres_pq_Feature_EXT_BIND_PORTAL, SJNI_FEATURE_XbindPortal);
SAME(org_stuntgres_pq_Feature_EXT_EXECUTE_PORTAL, SJNI_FEATURE_XexecutePortal);
SAME(org_stuntgres_pq_Feature_EXT_RESULT_SUSPENDED, SJNI_FEATURE_XresultSuspended);
SAME(org_stuntgres_pq_Feature_COUNT, SJNI_FEATURE_COUNT);

SAME(org_stuntgres_pq_PqException_NOT_LOADED, SJNI_KIND_NOT_LOADED);
SAME(org_stuntgres_pq_PqException_LOAD_FAILED, SJNI_KIND_LOAD_FAILED);
SAME(org_stuntgres_pq_PqException_UNSUPPORTED_PLATFORM, SJNI_KIND_UNSUPPORTED_PLATFORM);
SAME(org_stuntgres_pq_PqException_OUT_OF_MEMORY, SJNI_KIND_OUT_OF_MEMORY);
SAME(org_stuntgres_pq_PqException_CLOSED, SJNI_KIND_CLOSED);
SAME(org_stuntgres_pq_PqException_BAD_ARGUMENT, SJNI_KIND_BAD_ARGUMENT);
SAME(org_stuntgres_pq_PqException_TOO_LARGE, SJNI_KIND_TOO_LARGE);
SAME(org_stuntgres_pq_PqException_CALL_FAILED, SJNI_KIND_CALL_FAILED);
```

**Function table.** 52 required and 13 optional members; the symbol is the prefix
followed by the member name.

| Family | Required members |
|---|---|
| Connect | `connectStart`, `connectPoll`, `finish` |
| Status | `status`, `transactionStatus`, `errorMessage`, `parameterStatus`, `serverVersion`, `backendPID`, `socket`, `setClientEncoding`, `libVersion` |
| Execution | `sendQuery`, `getResult`, `consumeInput`, `exec`, `execParams`, `prepare`, `execPrepared`, `describePrepared` |
| Results | `resultStatus`, `ntuples`, `nfields`, `fname`, `ftable`, `ftablecol`, `fformat`, `ftype`, `fsize`, `fmod`, `getvalue`, `getlength`, `getisnull`, `nparams`, `paramtype`, `cmdStatus`, `cmdTuples`, `oidValue`, `clear`, `freemem` |
| Errors and notices | `resultErrorMessage`, `resultErrorField`, `setNoticeReceiver` |
| Escaping | `escapeLiteral`, `escapeIdentifier` |
| Cancel | `getCancel`, `cancel`, `freeCancel` |
| COPY | `putCopyData`, `putCopyEnd`, `getCopyData` |
| Notifications | `notifies` |

| Feature bit | Optional member | `Feature` constant | In libpq 18 | In libspq | Native method that uses it |
|---|---|---|---|---|---|
| 0 | `closePrepared` | `CLOSE_PREPARED` | yes (since 17) | yes | `ConnPrepared.closePrepared0` |
| 1 | `closePortal` | `CLOSE_PORTAL` | yes (since 17) | yes | `ConnPrepared.closePortal0` |
| 2 | `socketPoll` | `SOCKET_POLL` | yes (since 17) | yes | none: the shim polls the descriptor itself |
| 3 | `getCurrentTimeUSec` | `CURRENT_TIME_USEC` | yes (since 18) | yes | none |
| 4 | `setChunkedRowsMode` | `CHUNKED_ROWS` | yes (since 17) | yes | none: no Java binding enables chunked rows |
| 5 | `Xversion` | `EXT_VERSION` | no | yes | `PqCluster.version0` |
| 6 | `XclusterDrop` | `EXT_CLUSTER_DROP` | no | yes | `PqCluster.clusterDrop0` |
| 7 | `Xreset` | `EXT_RESET` | no | yes | `PqExt.reset0` |
| 8 | `Xdump` | `EXT_DUMP` | no | yes | `PqExt.dump0` |
| 9 | `Xrestore` | `EXT_RESTORE` | no | yes | `PqExt.restore0` |
| 10 | `XbindPortal` | `EXT_BIND_PORTAL` | no | yes | `ConnPrepared.bindPortal0` |
| 11 | `XexecutePortal` | `EXT_EXECUTE_PORTAL` | no | yes | `ConnPrepared.executePortal0` |
| 12 | `XresultSuspended` | `EXT_RESULT_SUSPENDED` | no | yes | every result conversion via the `PqResult` constructor |

Java never asks which library is loaded and never looks at `libVersion` to decide
anything; it asks `PqLibrary.hasFeature(Feature.X)`. The three optional members without a
native method (`socketPoll`, `getCurrentTimeUSec`, `setChunkedRowsMode`) are resolved so
that their flags exist and a later family can call them through `sjni_pq` without a
header change.

The functions of docs/LIBSPQ.md section 3 that are not in the table are listed with
the reasons in 5.9.


## 5. Native methods

There are 35 native methods, all `private static native` in classes of
`org.stuntgres.pq`. Package callers use checked Java seams, not bypassable natives. Their names
end in `0`. The C function of `Class.method0` is `Java_org_stuntgres_pq_Class_method0`
with the parameters `(JNIEnv *env, jclass cls, ...)`. The implicit declaring class
`cls` is the allocation-free FAILURE token in the seven Object entries; otherwise
it is unused. No additional marker parameter is passed.

Rules that hold for every row of the tables below:

- **Arguments.** A `byte[]` argument stays owned by Java; C copies it (`sjni_dup_bytes`,
  `GetByteArrayRegion`). Text arguments are UTF-8 without a zero byte (Java checks,
  9.3). `long handle` is the address of the shim's `sjni_conn` (7.1); `long cancel` is
  the library's cancel object.
- **Results.** Every successful payload object or array is new and owned by the caller;
  the immutable declaring-class failure token is not a payload. Memory
  obtained from the library is released before the function returns, on every path
  (`clear` for results, `freemem` for buffers).
- **Handle 0.** `sjni_conn_of` attempts `PqException` CLOSED, text
  `the connection is closed`, and the function returns its failure value. Java never
  passes 0 (`ConnBase.handle()` raises the same exception first); the C check is the
  second line of defence.
- **Library not loaded.** Functions without a handle call `sjni_require_loaded`, which
  attempts `PqException` NOT_LOADED, text `the native library is not loaded`. A handle
  cannot exist without a loaded library.
- **Bad connection** (the session was lost or ended). The library function fails. A
  function that returns a result then gets `NULL` and raises CALL_FAILED with the
  connection's message (`sjni_result_to_java`, 6.2); a function that returns an `int`
  passes the library's failure value on and the Java method raises CALL_FAILED (9.5).
  **(measured after `pg_terminate_backend`: the first `exec` returned a FATAL_ERROR
  result without fields and the message `server closed the connection unexpectedly` ...,
  status became BAD; the second raised CALL_FAILED `the command failed: no connection to
  the server`; `sendQuery` raised CALL_FAILED `sending the statement failed: no
  connection to the server`.)**
- **Exceptions.** Pending throwable identity wins; after failure only the narrow
  cleanup operations of section 4 are allowed. Reporting can fail without pending
  exception. Every failure therefore returns its disjoint sentinel, which Java checks
  before any public return, dereference, cast or success interpretation. The exact
  residual is `PqException(CALL_FAILED, "the native shim failed without an exception")`
  (9.4); Java allocation of that exception may itself complete abruptly, never normally.
  Successful JNI lookup/array allocation returns need no redundant pending check;
  constructors and void array accessors require explicit checks before continuing.
- **Threads.** A connection handle is used by one thread at a time; `PqCancel.cancel0`
  is the only function that may run while another call on the same connection is in
  progress (it touches only the cancel object).

### 5.1 The table

`conn` below stands for the `sjni_pgconn *` of the handle.

| # | Java declaration | Library functions | Returns | Failure value; exceptions |
|---|---|---|---|---|
| 1 | `PqLibrary`: `private static native boolean load0(byte[][] dependencies, byte[] path, byte[] prefix) throws PqException` | `dlopen`, `dlsym` (4.2) | true | false; LOAD_FAILED, OUT_OF_MEMORY |
| 2 | `PqLibrary`: `private static native int features0() throws PqException` | none | the feature bits (4.3) | -1; NOT_LOADED |
| 3 | `PqLibrary`: `private static native int libVersion0() throws PqException` | `libVersion` | its value | -1; NOT_LOADED |
| 4 | `ConnBase`: `private static native long connect0(byte[] conninfo, long timeoutMillis) throws PqException` | `connectStart`, `setNoticeReceiver`, `status`, `connectPoll`, `socket`, `finish` | a handle; the connection may have status BAD (Java checks) | 0; NOT_LOADED, OUT_OF_MEMORY, CONNECT_FAILED `timeout expired` or `connection poll failed` |
| 5 | `ConnBase`: `private static native void finish0(long handle)` | `finish` | nothing; frees the queue and the wrapper; handle 0 is ignored | none |
| 6 | `ConnBase`: `private static native int status0(long handle) throws PqException` | `status` | `ConnStatus` value | -1; CLOSED |
| 7 | `ConnBase`: `private static native byte[] errorMessage0(long handle) throws PqException` | `errorMessage` | the message bytes, possibly empty | null; CLOSED |
| 8 | `ConnSession`: `private static native int transactionStatus0(long handle) throws PqException` | `transactionStatus` | `TransactionStatus` value | -1; CLOSED |
| 9 | `ConnSession`: `private static native Object parameterStatus0(long handle, byte[] name) throws PqException` | `parameterStatus` | the value bytes, or null when the server reports no such parameter | ConnSession.class token; CLOSED |
| 10 | `ConnSession`: `private static native int serverVersion0(long handle) throws PqException` | `serverVersion` | for example 180006 | -1; CLOSED |
| 11 | `ConnSession`: `private static native int backendPid0(long handle) throws PqException` | `backendPID` | the pid | -1; CLOSED |
| 12 | `ResultCopy`: `private static native PqResult exec0(long handle, byte[] sql) throws PqException` | `exec`, the result accessors, `clear` | the last result of the string (6.2) | null; CLOSED, CALL_FAILED, TOO_LARGE, OUT_OF_MEMORY |
| 13 | `ConnExec`: `private static native int sendQuery0(long handle, byte[] sql) throws PqException` | `sendQuery` | 1 accepted, 0 library refusal | -1; CLOSED |
| 14 | `ConnExec`: `private static native Object getResult0(long handle) throws PqException` | `getResult`, the result accessors, `clear` | the next result, or null when the command is complete | ConnExec.class token; CLOSED, TOO_LARGE, OUT_OF_MEMORY |
| 15 | `ConnParams`: `private static native PqResult execParams0(long handle, byte[] sql, int[] paramTypes, byte[][] paramValues, int[] paramFormats) throws PqException` | `execParams` (result format 0), accessors, `clear` | the result | as 12 |
| 16 | `ConnPrepared`: `private static native PqResult prepare0(long handle, byte[] name, byte[] sql, int[] paramTypes) throws PqException` | `prepare`, accessors, `clear` | COMMAND_OK or an error result | as 12 |
| 17 | `ConnPrepared`: `private static native PqResult execPrepared0(long handle, byte[] name, byte[][] paramValues, int[] paramFormats) throws PqException` | `execPrepared` (result format 0), accessors, `clear` | the result | as 12 |
| 18 | `ConnPrepared`: `private static native PqResult describePrepared0(long handle, byte[] name) throws PqException` | `describePrepared`, accessors, `clear` | a result with fields and parameter types, no rows | as 12 |
| 19 | `ConnPrepared`: `private static native PqResult closePrepared0(long handle, byte[] name) throws PqException` | `closePrepared` (optional), accessors, `clear` | COMMAND_OK | as 12; CALL_FAILED `the loaded library has no closePrepared` (Java checks the feature first) |
| 20 | `ConnNotices`: `private static native Object drainNotices0(long handle) throws PqException` | none (reads the queue of 7.2) | null when the queue is empty; else an array of 2n elements: packed fields and message of each notice, oldest first | ConnNotices.class token; CLOSED |
| 21 | `PqCancel`: `private static native long getCancel0(long connection) throws PqException` | `getCancel` | the cancel object | 0; CLOSED, CALL_FAILED |
| 22 | `PqCancel`: `private static native Object cancel0(long cancel)` | `cancel` | null on success; else the bytes of the library's error buffer | PqCancel.class token |
| 23 | `PqCancel`: `private static native void freeCancel0(long cancel)` | `freeCancel` | nothing; 0 is ignored | none |
| 24 | `ConnNotify`: `private static native PqNotification[] notifies0(long handle, long timeoutMillis) throws PqException` | `consumeInput`, `notifies`, `socket`, `freemem` | the notifications that arrived, possibly an empty array | null; CLOSED, CALL_FAILED |
| 25 | `ConnCopy`: `private static native int putCopyData0(long handle, byte[] buffer, int offset, int length) throws PqException` | `putCopyData` | the library's value: 1 queued, -1 error | -2; CLOSED, OUT_OF_MEMORY |
| 26 | `ConnCopy`: `private static native int putCopyEnd0(long handle, byte[] errorMessage) throws PqException` | `putCopyEnd` | 1 or -1; `errorMessage` null completes the copy | -2; CLOSED |
| 27 | `ConnCopy`: `private static native Object getCopyData0(long handle) throws PqException` | `getCopyData` (blocking), `freemem` | one row; null when the copy is done | ConnCopy.class token; CLOSED, CALL_FAILED |
| 28 | `ConnEscape`: `private static native byte[] escapeLiteral0(long handle, byte[] text) throws PqException` | `escapeLiteral`, `freemem` | the literal with quotes | null; CLOSED, CALL_FAILED |
| 29 | `ConnEscape`: `private static native byte[] escapeIdentifier0(long handle, byte[] text) throws PqException` | `escapeIdentifier`, `freemem` | the identifier with quotes | null; CLOSED, CALL_FAILED |
| 30 | `ConnEscape`: `private static native int setClientEncoding0(long handle, byte[] name) throws PqException` | `setClientEncoding` | 0 on success, -1 on failure | -2; CLOSED |
| 31 | `PqCluster`: `private static native byte[] version0() throws PqException` | `Xversion` | the version bytes | null; NOT_LOADED |
| 32 | `PqCluster`: `private static native Object clusterDrop0(byte[] host, byte[] port) throws PqException` | `XclusterDrop` | null on success; else the error text | PqCluster.class token; NOT_LOADED |
| 33 | `PqExt`: `private static native int reset0(long handle) throws PqException` | `Xreset` | 1 library true, 0 library false | -1; CLOSED |
| 34 | `PqExt`: `private static native Object dump0(long handle) throws PqException` | `Xdump`, `freemem` | the dump (possibly empty); null on library failure | PqExt.class token; CLOSED, TOO_LARGE |
| 35 | `PqExt`: `private static native int restore0(long handle, byte[] dump) throws PqException` | `Xrestore` | 1 library true, 0 library false | -1; CLOSED |

Rows 31 to 35 call optional functions without a C-side check: their Java callers call
`PqLibrary.require(feature)` first (9.4), which raises UNSUPPORTED.

The C prototypes are those `javac -h` writes; for example row 15:

```c
JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnParams_execParams0(JNIEnv *env, jclass cls, jlong handle,
                                             jbyteArray jsql, jintArray jtypes,
                                             jobjectArray jvalues, jintArray jformats);
```

Type mapping: `long` → `jlong`, `int` → `jint`, `boolean` → `jboolean`, `byte[]` →
`jbyteArray`, `int[]` → `jintArray`, `byte[][]` and `PqNotification[]` → `jobjectArray`,
`PqResult` and `Object` → `jobject`. Each complete C file below shows the exact prototypes.
The seven Object rows (9, 14, 20, 22, 27, 32, 34) return `(jobject) cls` on shim
failure; Java uses ConnSession.class, ConnExec.class, ConnNotices.class, PqCancel.class,
ConnCopy.class, PqCluster.class and PqExt.class respectively, before any cast/null test.
All typed required objects use checkedRequired; nonnegative scalars and tri-state ints
use checkedNonnegative; -2-coded integers use checkedCode; handles use checkedHandle
(9.4). Legitimate library NULL/0/false meanings and public signatures are unchanged.

### 5.2 Connect, finish, status (`sjni_conn.c`, PQ-04A)

`connect0(conninfo, timeoutMillis)`:

1. `sjni_require_loaded`; copy `conninfo`; allocate a zeroed `sjni_conn`.
2. `conn->pg = connectStart(conninfo)`; free the copied conninfo. `NULL`: free the
   wrapper, raise OUT_OF_MEMORY `out of memory: the library returned no connection object`.
3. `sjni_notice_install(conn)`: the receiver is in place before any message of the
   server is read.
4. If `status(conn->pg)` is not BAD, drive the connection (`finish_connect`). For a
   positive `timeoutMillis`, take one monotonic start sample after `connectStart`;
   for zero or negative, use an unlimited `poll()` interval (`-1`) and do not read the
   clock. Before each wait, including the first, subtract elapsed time from that one
   budget. Normalize elapsed seconds and nanoseconds; bound the seconds against the
   budget before scaling, floor the elapsed milliseconds (rounding the remaining
   wait up), and cap each positive interval at `INT_MAX`. An exhausted budget gives
   `timeout expired`. Begin by waiting for writes; re-read `socket(conn->pg)` on every
   wait and request the last `connectPoll` direction thereafter. Retry only a zero
   result from `poll()` or `-1` with `EINTR`, using the original start when limited.
   A failed clock read, negative descriptor, other `poll()` failure, `POLLNVAL` (even
   with ready bits), or positive result without the requested bit, `POLLERR` or
   `POLLHUP` gives `connection poll failed`; none advances libpq. A valid result
   advances `connectPoll` exactly once without another clock read: libpq owns the
   transport diagnosis on error/hangup. The shim does not read, write or close the
   borrowed descriptor. `SJNI_POLLING_OK` and `SJNI_POLLING_FAILED` end polling;
   `SJNI_POLLING_READING` and `SJNI_POLLING_WRITING` select the next wait; any other
   state gives `connection poll failed`.
5. On expiry or polling infrastructure failure, `finish`, discard the notice queue,
   and free the wrapper, once and before handoff. Attempt CONNECT_FAILED (=9) with the
   exact failure message above and return 0. The reporter preserves any pending
   throwable by identity. If reporting leaves no exception, Java's `checkedHandle`
   rejects 0 with the residual CALL_FAILED (9.4); there is no Java catch/remap.
6. On initial BAD or a terminal library result, return the wrapper's address. Java
   checks status and, if not OK, checks and trims the original library message and
   raises CONNECT_FAILED. It runs `finish0` once on any failed observation (9.5).

The budget covers only the polling phase. A valid wait result may be processed after
the budget would otherwise expire because of poll granularity or scheduling; a
terminal library result is not discarded on that account. The shim cannot preempt
already-blocking library work. With libpq the manual's nonblocking restrictions still
apply (e.g. use `hostaddr` to avoid DNS); `connect_timeout` does not govern this loop.
With libspq `connectStart` completes the connection synchronously before the budget
starts; for a non-BAD connection the descriptor is writable and `connectPoll` reports
OK at once (docs/LIBSPQ.md 5.1 and 5.3).

`finish0(handle)`: ignore 0; `finish(conn->pg)`; `sjni_notice_discard(conn)`; free the
wrapper. `status0`, `errorMessage0`: one accessor call each; a `NULL` message becomes an
empty array.

The complete file:

```c
/* sjni_conn.c - connect, finish and the session accessors. */
#include <errno.h>
#include <limits.h>
#include <poll.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnBase.h"

/* NULL means library terminal; otherwise return the native failure diagnostic. */
static const char *
finish_connect(sjni_conn *conn, jlong timeout_ms)
{
	const char *poll_failed = "connection poll failed";
	struct timespec start;
	int			state = SJNI_POLLING_WRITING;

	if (timeout_ms > 0 && clock_gettime(CLOCK_MONOTONIC, &start) != 0)
		return poll_failed;

	for (;;)
	{
		struct pollfd p;
		int			wait_ms = -1;
		int			rc;

		if (timeout_ms > 0)
		{
			struct timespec now;
			uintmax_t	seconds;
			long		nanos;
			long		millis;
			jlong		left;

			if (clock_gettime(CLOCK_MONOTONIC, &now) != 0)
				return poll_failed;
			/* Ordered samples: unsigned subtraction avoids signed overflow. */
			seconds = (uintmax_t) now.tv_sec - (uintmax_t) start.tv_sec;
			nanos = now.tv_nsec - start.tv_nsec;
			if (nanos < 0)
			{
				seconds--;
				nanos += 1000000000L;
			}
			if (seconds > (uintmax_t) (timeout_ms / 1000))
				return "timeout expired";
			left = timeout_ms - (jlong) seconds * 1000;
			millis = nanos / 1000000;
			if (left <= millis)
				return "timeout expired";
			left -= millis;
			wait_ms = left > INT_MAX ? INT_MAX : (int) left;
		}
		p.fd = sjni_pq.socket(conn->pg);
		if (p.fd < 0)
			return poll_failed;
		p.events = state == SJNI_POLLING_READING ? POLLIN : POLLOUT;
		p.revents = 0;
		rc = poll(&p, 1, wait_ms);
		if (rc == 0 || (rc < 0 && errno == EINTR))
			continue;
		if (rc < 0 || (p.revents & POLLNVAL) ||
			!(p.revents & (p.events | POLLERR | POLLHUP)))
			return poll_failed;
		state = sjni_pq.connectPoll(conn->pg);
		if (state == SJNI_POLLING_OK || state == SJNI_POLLING_FAILED)
			return NULL;
		if (state != SJNI_POLLING_READING && state != SJNI_POLLING_WRITING)
			return poll_failed;
	}
}

JNIEXPORT jlong JNICALL
Java_org_stuntgres_pq_ConnBase_connect0(JNIEnv *env, jclass cls, jbyteArray jconninfo,
										jlong timeout_ms)
{
	char	   *conninfo;
	sjni_conn  *conn;
	const char *failure = NULL;

	(void) cls;
	if (!sjni_require_loaded(env))
		return 0;
	if ((conninfo = sjni_dup_bytes(env, jconninfo, NULL)) == NULL)
		return 0;
	conn = sjni_alloc(env, sizeof *conn);
	if (conn == NULL)
	{
		free(conninfo);
		return 0;
	}
	memset(conn, 0, sizeof *conn);
	conn->pg = sjni_pq.connectStart(conninfo);
	free(conninfo);
	if (conn->pg == NULL)
	{
		free(conn);
		sjni_throw(env, SJNI_KIND_OUT_OF_MEMORY,
				   "out of memory: the library returned no connection object");
		return 0;
	}
	sjni_notice_install(conn);
	if (sjni_pq.status(conn->pg) != SJNI_CONNECTION_BAD)
		failure = finish_connect(conn, timeout_ms);
	if (failure != NULL)
	{
		sjni_pq.finish(conn->pg);
		sjni_notice_discard(conn);
		free(conn);
		sjni_throw(env, SJNI_KIND_CONNECT_FAILED, "%s", failure);
		return 0;
	}
	return (jlong) (intptr_t) conn;
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_ConnBase_finish0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = (sjni_conn *) (intptr_t) handle;

	(void) env;
	(void) cls;
	if (conn == NULL)
		return;
	sjni_pq.finish(conn->pg);
	sjni_notice_discard(conn);
	free(conn);
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnBase_status0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	return conn == NULL ? -1 : sjni_pq.status(conn->pg);
}

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_ConnBase_errorMessage0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	const char *message;

	(void) cls;
	if (conn == NULL)
		return NULL;
	message = sjni_pq.errorMessage(conn->pg);
	if (message == NULL)
		message = "";
	return sjni_new_bytes(env, message, strlen(message));
}
```

### 5.3 Session accessors (`sjni_session.c`, PQ-04B)

`transactionStatus0`, `serverVersion0`, `backendPid0`: `sjni_conn_of`, one accessor
call. `parameterStatus0(handle, name)`: copy `name`; `value = parameterStatus(conn,
name)`; free the copy; `NULL` → return null; else a new array with `strlen(value)`
bytes. The complete file:

```c
/* sjni_session.c - facts about the session: transaction status, parameters, ids. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnSession.h"

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnSession_transactionStatus0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	return conn == NULL ? -1 : sjni_pq.transactionStatus(conn->pg);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnSession_parameterStatus0(JNIEnv *env, jclass cls, jlong handle,
												jbyteArray jname)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *name;
	const char *value;
	jbyteArray out;

	if (conn == NULL)
		return (jobject) cls;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return (jobject) cls;
	value = sjni_pq.parameterStatus(conn->pg, name);
	free(name);
	if (value == NULL)
		return NULL;
	out = sjni_new_bytes(env, value, strlen(value));
	return out == NULL ? (jobject) cls : (jobject) out;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnSession_serverVersion0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	return conn == NULL ? -1 : sjni_pq.serverVersion(conn->pg);
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnSession_backendPid0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	return conn == NULL ? -1 : sjni_pq.backendPID(conn->pg);
}
```

### 5.4 Simple execution (`sjni_exec.c`, PQ-06A)

`sendQuery0(handle, sql)`: copy `sql`; `ok = sendQuery(conn, sql)`; free; return it as
an int (1 accepted, 0 library refusal; -1 shim failure). `getResult0(handle)`: `res = getResult(conn)` (blocks until the next result
is complete); `NULL` → return null (the command is complete; this is not an error);
else convert with `sjni_result_to_java`, mapping a failed NULL conversion to cls.
A failed handle check also returns cls, not normal end. The loop over the results of a statement
string and its stop rule for COPY are in Java (`ConnExec.execAll`, 9.5). `exec0` (the
blocking form that returns the last result) is in `sjni_result.c` (6.2). The complete
file:

```c
/* sjni_exec.c - sending a statement string and collecting each of its results. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnExec.h"

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnExec_sendQuery0(JNIEnv *env, jclass cls, jlong handle, jbyteArray jsql)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *sql;
	int			ok;

	(void) cls;
	if (conn == NULL)
		return -1;
	if ((sql = sjni_dup_bytes(env, jsql, NULL)) == NULL)
		return -1;
	ok = sjni_pq.sendQuery(conn->pg, sql);
	free(sql);
	return ok;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnExec_getResult0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgresult *res;
	jobject		out;

	if (conn == NULL)
		return (jobject) cls;
	res = sjni_pq.getResult(conn->pg);
	if (res == NULL)
		return NULL;
	out = sjni_result_to_java(env, conn, res);
	return out == NULL ? (jobject) cls : out;
}
```

### 5.5 Parameter arrays (`sjni_params.c`, PQ-06B)

`sjni_params_load(env, types, values, formats, p)`, used by rows 15 and 17:

1. Zero `*p` before checking for a pending exception. Get `count = length(values)`;
   with 0 parameters return 1 (all pointers stay `NULL`, which the library accepts
   for `nParams` 0).
2. Allocate `values[count]` and `lengths[count]`. Before allocating any vector,
   require its `count * sizeof(element)` to fit in `size_t`.
3. First pass: acquire each slot once. A NULL retrieval must pass the pending
   exception check before staging `-1` in `lengths[i]` for SQL NULL. Otherwise
   measure the acquired array, delete its local reference, and stage its length.
   `total` is the sum of `length + 1` for staged nonnull slots; require
   `length < SIZE_MAX - total` before each addition, including the terminator.
4. Allocate the arena with logical capacity `total`, even if the allocator
   reserves a courtesy byte when `total` is zero. In the second pass, `used`
   starts at zero and counts the bytes consumed by matching slots. After
   checking for a pending exception, a NULL retrieval must match staged `-1`;
   publish a NULL pointer and length zero without consuming any bytes. For a
   nonnull slot, require a nonnegative staged length equal to the length of the
   same local that will be copied. Require `used <= total` before subtracting,
   then `length < total - used` before forming the destination. This bounds
   both the payload and its terminator and leaves the next cursor at most
   `total`. A successful second pass consumes exactly `total` bytes; it never
   forms a destination at the end of the arena.
5. Copy positive lengths once with `GetByteArrayRegion`. Delete the local
   reference before the pending check, even on a region fault; keep the check
   for empty arrays too. Only if clean, write the terminator at `used + length`,
   publish the slice pointer, and advance `used` by `length + 1`. The stored
   length excludes that byte, and an empty array publishes a nonnull pointer.
   Each pass holds at most one element local. These checks rely on the immutable
   length of an acquired array, not on a stable outer array or a snapshot of
   byte contents.
6. When supplied, allocate and copy `count` OIDs, then `count` formats; check
   for a pending exception immediately after each region copy. Absent vectors
   stay `NULL`.
7. Unrepresentable sizes attempt `TOO_LARGE`; a shape or capacity disagreement
   retires any acquired element local and attempts `CALL_FAILED`. Allocation
   refusal retains the allocator's own reporting. All failures return 0 even
   if reporting leaves no exception pending. The caller frees all acquired
   inputs and never dispatches with partial vectors; pending exceptions are
   preserved, and clean native NULL is handled by `checkedRequired` (§9.5).

`execParams0(handle, sql, types, values, formats)` borrows the connection, copies
`sql` once, and loads the parameters. On load failure it frees the partial params
and then the SQL copy, and returns NULL without dispatch or conversion. On
success it calls `execParams(conn, sql, count, types, values, lengths, formats, 0)`
once, frees params and then SQL, and hands the result to `sjni_result_to_java`,
which consumes and clears each nonnull result even if conversion fails. The
lengths are always passed: the library ignores them for text-format values and
needs them for binary ones. Results are always requested in text format (plan B6).
Row 17 uses the same load gate before dispatch.

In both cases, `sjni_params_free` retires any allocated `types`, `values`,
`lengths`, `formats`, and `arena`, in that order, and zeroes the struct.

Why formats exist at this level **(measured, experiment 7)**: through pgjdbc a
`setString` value with a NUL character gives the server error SQLSTATE `22021`,
`invalid byte sequence for encoding "UTF8": 0x00`, context `unnamed portal parameter
$1`. A text-format value is a C string and cannot carry the byte; the same value sent in
binary format (type 0, 25 or 1043) gives exactly that error with that context. Whether
the driver does so is decided by JDBC-DESIGN-TYPES; this layer makes it possible.

The complete file:

```c
/* sjni_params.c - parameter arrays and parameterized execution. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnParams.h"

int
sjni_params_load(JNIEnv *env, jintArray types, jobjectArray values, jintArray formats,
				 sjni_params *p)
{
	size_t		total = 0;
	size_t		used = 0;
	int			count;

	memset(p, 0, sizeof *p);
	if ((*env)->ExceptionCheck(env))
		return 0;
	count = (*env)->GetArrayLength(env, values);
	p->count = count;
	if (count == 0)
		return 1;
	if ((size_t) count > SIZE_MAX / sizeof *p->values ||
		(size_t) count > SIZE_MAX / sizeof *p->lengths)
		goto too_large;
	p->values = sjni_alloc(env, (size_t) count * sizeof *p->values);
	if (p->values == NULL)
		return 0;
	p->lengths = sjni_alloc(env, (size_t) count * sizeof *p->lengths);
	if (p->lengths == NULL)
		return 0;
	for (int i = 0; i < count; i++)
	{
		jbyteArray	item = (jbyteArray) (*env)->GetObjectArrayElement(env, values, i);
		jsize		length;

		if (item == NULL)
		{
			if ((*env)->ExceptionCheck(env))
				return 0;
			p->lengths[i] = -1;
			continue;
		}
		length = (*env)->GetArrayLength(env, item);
		(*env)->DeleteLocalRef(env, item);
		p->lengths[i] = length;
		if ((size_t) length >= SIZE_MAX - total)
			goto too_large;
		total += (size_t) length + 1;
	}
	p->arena = sjni_alloc(env, total);
	if (p->arena == NULL)
		return 0;
	for (int i = 0; i < count; i++)
	{
		jbyteArray	item = (jbyteArray) (*env)->GetObjectArrayElement(env, values, i);
		jsize		length;
		char	   *dest;

		if (item == NULL)
		{
			if ((*env)->ExceptionCheck(env))
				return 0;
			if (p->lengths[i] != -1)
				goto shape_mismatch;
			p->values[i] = NULL;
			p->lengths[i] = 0;
			continue;
		}
		length = (*env)->GetArrayLength(env, item);
		if (p->lengths[i] < 0 || p->lengths[i] != length ||
			used > total || (size_t) length >= total - used)
		{
			(*env)->DeleteLocalRef(env, item);
			goto shape_mismatch;
		}
		dest = p->arena + used;
		if (length > 0)
			(*env)->GetByteArrayRegion(env, item, 0, length, (jbyte *) dest);
		(*env)->DeleteLocalRef(env, item);
		if ((*env)->ExceptionCheck(env))
			return 0;
		dest[length] = '\0';
		p->values[i] = dest;
		used += (size_t) length + 1;
	}
	if (types != NULL)
	{
		if ((size_t) count > SIZE_MAX / sizeof *p->types)
			goto too_large;
		p->types = sjni_alloc(env, (size_t) count * sizeof *p->types);
		if (p->types == NULL)
			return 0;
		(*env)->GetIntArrayRegion(env, types, 0, count, (jint *) p->types);
		if ((*env)->ExceptionCheck(env))
			return 0;
	}
	if (formats != NULL)
	{
		if ((size_t) count > SIZE_MAX / sizeof *p->formats)
			goto too_large;
		p->formats = sjni_alloc(env, (size_t) count * sizeof *p->formats);
		if (p->formats == NULL)
			return 0;
		(*env)->GetIntArrayRegion(env, formats, 0, count, (jint *) p->formats);
		if ((*env)->ExceptionCheck(env))
			return 0;
	}
	return 1;

too_large:
	sjni_throw(env, SJNI_KIND_TOO_LARGE, "the parameter arrays are too large");
	return 0;

shape_mismatch:
	sjni_throw(env, SJNI_KIND_CALL_FAILED,
			   "parameter shape or arena capacity disagrees with measurement");
	return 0;
}

void
sjni_params_free(sjni_params *p)
{
	free(p->types);
	free((void *) p->values);
	free(p->lengths);
	free(p->formats);
	free(p->arena);
	memset(p, 0, sizeof *p);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnParams_execParams0(JNIEnv *env, jclass cls, jlong handle,
										   jbyteArray jsql, jintArray jtypes,
										   jobjectArray jvalues, jintArray jformats)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_params params;
	sjni_pgresult *res;
	char	   *sql;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((sql = sjni_dup_bytes(env, jsql, NULL)) == NULL)
		return NULL;
	if (!sjni_params_load(env, jtypes, jvalues, jformats, &params))
	{
		sjni_params_free(&params);
		free(sql);
		return NULL;
	}
	res = sjni_pq.execParams(conn->pg, sql, params.count, params.types, params.values,
							 params.lengths, params.formats, 0);
	sjni_params_free(&params);
	free(sql);
	return sjni_result_to_java(env, conn, res);
}
```

### 5.6 Prepared statements (`sjni_prepared.c`, PQ-07)

All four functions copy their text arguments, call one library function and return
`sjni_result_to_java`. `prepare0`: `paramTypes` null or empty means 0 declared types.
`execPrepared0`: parameters as in 5.5 without types. `closePrepared0`: when the optional
function is absent raise CALL_FAILED `the loaded library has no closePrepared` (not
reached through `ConnPrepared.closePrepared`, which checks the feature). The complete
file:

```c
/* sjni_prepared.c - prepare, execute prepared, describe, close. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnPrepared.h"

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_prepare0(JNIEnv *env, jclass cls, jlong handle,
											jbyteArray jname, jbyteArray jsql, jintArray jtypes)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *name = NULL;
	char	   *sql = NULL;
	sjni_oid   *types = NULL;
	int			count = 0;
	sjni_pgresult *res;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return NULL;
	if ((sql = sjni_dup_bytes(env, jsql, NULL)) == NULL)
		goto fail;
	if (jtypes != NULL && (count = (*env)->GetArrayLength(env, jtypes)) > 0)
	{
		if ((types = sjni_alloc(env, (size_t) count * sizeof *types)) == NULL)
			goto fail;
		(*env)->GetIntArrayRegion(env, jtypes, 0, count, (jint *) types);
		if ((*env)->ExceptionCheck(env))
			goto fail;
	}
	res = sjni_pq.prepare(conn->pg, name, sql, count, types);
	free(name);
	free(sql);
	free(types);
	return sjni_result_to_java(env, conn, res);

fail:
	free(types);
	free(name);
	free(sql);
	return NULL;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_execPrepared0(JNIEnv *env, jclass cls, jlong handle,
												 jbyteArray jname, jobjectArray jvalues,
												 jintArray jformats)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_params params;
	sjni_pgresult *res;
	char	   *name;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return NULL;
	if (!sjni_params_load(env, NULL, jvalues, jformats, &params))
	{
		sjni_params_free(&params);
		free(name);
		return NULL;
	}
	res = sjni_pq.execPrepared(conn->pg, name, params.count, params.values, params.lengths,
							   params.formats, 0);
	sjni_params_free(&params);
	free(name);
	return sjni_result_to_java(env, conn, res);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_describePrepared0(JNIEnv *env, jclass cls, jlong handle,
													 jbyteArray jname)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgresult *res;
	char	   *name;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return NULL;
	res = sjni_pq.describePrepared(conn->pg, name);
	free(name);
	return sjni_result_to_java(env, conn, res);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_closePrepared0(JNIEnv *env, jclass cls, jlong handle,
												  jbyteArray jname)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgresult *res;
	char	   *name;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if (sjni_pq.closePrepared == NULL)
	{
		sjni_throw(env, SJNI_KIND_CALL_FAILED, "the loaded library has no closePrepared");
		return NULL;
	}
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return NULL;
	res = sjni_pq.closePrepared(conn->pg, name);
	free(name);
	return sjni_result_to_java(env, conn, res);
}
```

### 5.7 Escaping and client encoding (`sjni_escape.c`, PQ-12)

`escapeLiteral0` / `escapeIdentifier0(handle, text)`: copy `text` with its length;
`escaped = escapeLiteral(conn, text, length)` (or `escapeIdentifier`); free the copy;
`NULL` → CALL_FAILED `escaping a literal failed: <message>` (or `an identifier`); else
copy `strlen(escaped)` bytes to a new array and `freemem(escaped)`.
`setClientEncoding0(handle, name)`: copy, call, free, return the library's value. The
complete file:

```c
/* sjni_escape.c - literal and identifier escaping, client encoding. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnEscape.h"

static jbyteArray
escape(JNIEnv *env, jlong handle, jbyteArray jtext, int identifier)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	jbyteArray	out;
	char	   *text;
	char	   *escaped;
	jsize		len;

	if (conn == NULL)
		return NULL;
	if ((text = sjni_dup_bytes(env, jtext, &len)) == NULL)
		return NULL;
	escaped = identifier
		? sjni_pq.escapeIdentifier(conn->pg, text, (size_t) len)
		: sjni_pq.escapeLiteral(conn->pg, text, (size_t) len);
	free(text);
	if (escaped == NULL)
	{
		sjni_throw_conn(env, conn, identifier ? "escaping an identifier" : "escaping a literal");
		return NULL;
	}
	out = sjni_new_bytes(env, escaped, strlen(escaped));
	sjni_pq.freemem(escaped);
	return out;
}

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_ConnEscape_escapeLiteral0(JNIEnv *env, jclass cls, jlong handle,
												jbyteArray jtext)
{
	(void) cls;
	return escape(env, handle, jtext, 0);
}

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_ConnEscape_escapeIdentifier0(JNIEnv *env, jclass cls, jlong handle,
												   jbyteArray jtext)
{
	(void) cls;
	return escape(env, handle, jtext, 1);
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnEscape_setClientEncoding0(JNIEnv *env, jclass cls, jlong handle,
													jbyteArray jname)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *name;
	int			rc;

	(void) cls;
	if (conn == NULL)
		return -2;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return -2;
	rc = sjni_pq.setClientEncoding(conn->pg, name);
	free(name);
	return rc;
}
```

### 5.8 Extensions (`sjni_cluster.c`, PQ-14A; `sjni_ext.c`, PQ-14B)

`version0()`: `sjni_require_loaded`; a new array with the bytes of `Xversion()`.
`clusterDrop0(host, port)`: copy both; `errbuf[1024]`; `ok = XclusterDrop(host, port,
errbuf, 1024)`; free; return null when `ok`, else the bytes of `errbuf`. The complete
file `sjni_cluster.c` (corrected design/prototype; its pre-repair version ran against
the stand-in library of 10.9, not against libspq). Drop uses cls on copy/conversion
failure and preserves null only for library success:

```c
/* sjni_cluster.c - the SPQX extensions without a connection: version, cluster drop. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_PqCluster.h"

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_PqCluster_version0(JNIEnv *env, jclass cls)
{
	const char *version;

	(void) cls;
	if (!sjni_require_loaded(env))
		return NULL;
	version = sjni_pq.Xversion();
	return sjni_new_bytes(env, version, strlen(version));
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_PqCluster_clusterDrop0(JNIEnv *env, jclass cls, jbyteArray jhost,
										 jbyteArray jport)
{
	char		errbuf[1024];
	char	   *host;
	char	   *port;
	int			ok;
	jbyteArray out;

	if (!sjni_require_loaded(env))
		return (jobject) cls;
	if ((host = sjni_dup_bytes(env, jhost, NULL)) == NULL)
		return (jobject) cls;
	if ((port = sjni_dup_bytes(env, jport, NULL)) == NULL)
	{
		free(host);
		return (jobject) cls;
	}
	errbuf[0] = '\0';
	ok = sjni_pq.XclusterDrop(host, port, errbuf, (int) sizeof errbuf);
	free(host);
	free(port);
	if (ok)
		return NULL;
	out = sjni_new_bytes(env, errbuf, strlen(errbuf));
	return out == NULL ? (jobject) cls : (jobject) out;
}
```

`reset0(handle)`: `Xreset(conn)` as int 1/0 (library true/false), -1 for shim failure. `dump0(handle)`: `Xdump(conn, &buffer,
&length)`; 0 → return null; else a new array of `length` bytes and `freemem(buffer)`.
`restore0(handle, dump)`: copy the array with its length; `Xrestore(conn, copy,
length)`; free; return 1/0 library outcome, -1 shim failure. Dump returns Object:
null remains library failure; cls is helper/conversion failure, never a dump.
The complete corrected file `sjni_ext.c` (**not run** against libspq; the original
pre-repair version compiled and linked in the historical scratch shim):

```c
/* sjni_ext.c - the SPQX extensions on a connection: reset, dump, restore. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_PqExt.h"

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqExt_reset0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	if (conn == NULL)
		return -1;
	return sjni_pq.Xreset(conn->pg) ? 1 : 0;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_PqExt_dump0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *buffer = NULL;
	size_t		length = 0;
	jbyteArray	out;

	if (conn == NULL)
		return (jobject) cls;
	if (!sjni_pq.Xdump(conn->pg, &buffer, &length))
		return NULL;
	out = sjni_new_bytes(env, buffer, length);
	sjni_pq.freemem(buffer);
	return out == NULL ? (jobject) cls : (jobject) out;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqExt_restore0(JNIEnv *env, jclass cls, jlong handle, jbyteArray jdump)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *dump;
	jsize		length;
	int			ok;

	(void) cls;
	if (conn == NULL)
		return -1;
	if ((dump = sjni_dup_bytes(env, jdump, &length)) == NULL)
		return -1;
	ok = sjni_pq.Xrestore(conn->pg, dump, (size_t) length);
	free(dump);
	return ok ? 1 : 0;
}
```

### 5.9 Functions of docs/LIBSPQ.md section 3 that the shim does not bind

docs/LIBSPQ.md section 3 lists 104 functions of the libpq subset and 5 extensions. The
shim binds 65 functions (4.3), 62 of them from that list. The other 47:

| Functions | Reason |
|---|---|
| `SPQconnectdb`, `SPQconnectdbParams`, `SPQconnectStartParams` | One way to connect: `SPQconnectStart` with a conninfo string, so that the notice receiver is in place before the session starts (7.1). The driver builds the string with `Conninfo` (9.3). |
| `SPQreset` | The driver opens a new connection instead; a JDBC connection is never revived. |
| `SPQping`, `SPQpingParams` | JDBC has no ping without a connection; `Connection.isValid` runs a statement. |
| `SPQconninfoParse`, `SPQconndefaults`, `SPQconninfo`, `SPQconninfoFree` | The driver parses JDBC URLs, not conninfo strings, and passes every value explicitly. |
| `SPQdb`, `SPQuser`, `SPQpass`, `SPQhost`, `SPQport`, `SPQoptions` | The driver keeps the values it passed. |
| `SPQprotocolVersion` | Always 3. |
| `SPQclientEncoding`, `spg_encoding_to_char`, `spg_char_to_encoding` | The encoding name comes from `parameterStatus("client_encoding")`. No `spg_` function is bound, so the shim needs one prefix only. |
| `SPQisthreadsafe` | Always 1. |
| `SPQsendQueryParams`, `SPQsendPrepare`, `SPQsendQueryPrepared`, `SPQsendDescribePrepared`, `SPQsendDescribePortal`, `SPQsendClosePrepared`, `SPQsendClosePortal` | The blocking forms are used; only a statement string can yield several results, and that is `SPQsendQuery`. |
| `SPQisBusy`, `SPQflush`, `SPQsetnonblocking`, `SPQisnonblocking` | Blocking use only (plan B3). |
| `SPQsetSingleRowMode` | Results are fetched completely (plan J11). |
| `SPQdescribePortal` | The driver uses no named portal. |
| `SPQresStatus` | Java has the names (`ExecStatus.name`). |
| `SPQbinaryTuples` | The per-column format (`fformat`) is copied instead. |
| `SPQfnumber` | Column lookup by name is done in Java, with JDBC's own matching rules. |
| `SPQresultMemorySize` | Not needed: the result is copied and cleared in one call. |
| `SPQresultVerboseErrorMessage`, `SPQsetErrorVerbosity`, `SPQsetErrorContextVisibility` | The driver builds its messages from the error fields, which are always copied in full. |
| `SPQsetNoticeProcessor` | The receiver (all fields) is used, not the processor (text only). |
| `SPQescapeStringConn`, `SPQescapeString`, `SPQescapeByteaConn`, `SPQescapeBytea`, `SPQunescapeBytea` | `escapeLiteral` and `escapeIdentifier` cover text; bytea text is produced and parsed by the Java codecs (JDBC-DESIGN-TYPES). |

The planned extensions of CABI 3.2 (`SPQXsendBindPortal`, `SPQXsendExecutePortal`,
`SPQXsetNoticeQueue`, `SPQXnextNotice`) are not part of docs/LIBSPQ.md section 3 and are
not bound.


## 6. Result copy

One native call turns one library result into one `PqResult` and clears the library
result before it returns. A `PqResult` holds no native memory; it is immutable and may
be read by any thread, kept as long as wanted and never needs closing.

### 6.1 The result object

`org.stuntgres.pq.PqResult`, field by field. The constructor is package-private and is
called from C with the JNI signature `(I[B[BIII[B[I[B[I[I[B[B)V`; the arguments arrive
in the order of this table.

| # | Field | Type | Content |
|---|---|---|---|
| 1 | `status` | `int` | `resultStatus`: a value of `ExecStatus` (9.2). |
| 2 | `commandStatus` | `byte[]` | `cmdStatus`: the command tag, for example `INSERT 0 2`, `SELECT 2`, `CREATE TABLE`; empty when the result has none (errors, a describe or prepare result, `COPY` start). |
| 3 | `commandTuples` | `byte[]` | `cmdTuples`: the affected-row count as decimal text (`2`), empty for commands without one. |
| 4 | `oidValue` | `int` | `oidValue`: OID bits, 0 when none. The accessor returns it unsigned as `long`. |
| 5 | `columnCount` | `int` | `nfields`. |
| 6 | `rowCount` | `int` | `ntuples`. |
| 7 | `fieldNames` | `byte[]` | The column names, concatenated without separators. |
| 8 | `fieldMeta` | `int[]` | Seven ints per column `c` at index `7 * c`: `[0]` end offset of the name in `fieldNames` (the name starts where the previous one ends, at 0 for the first), `[1]` table OID (`ftable`), `[2]` attribute number in the table (`ftablecol`), `[3]` type OID (`ftype`), `[4]` type size (`fsize`), `[5]` type modifier (`fmod`), `[6]` format (`fformat`: 0 text, 1 binary). |
| 9 | `data` | `byte[]` | Every non-NULL value, row by row, column by column, without separators or terminators. |
| 10 | `ends` | `int[]` | One int per value, index `row * columnCount + column`: the offset in `data` at which the value ends; for SQL NULL the bitwise complement (`~end`) of the offset the value would end at, which is negative. A value starts where the previous one ends (decode a negative entry with `~`), the first at 0. Length = end − start; NULL has length 0. |
| 11 | `paramTypes` | `int[]` | `paramtype` for each of `nparams` parameters: filled for a describe result, otherwise empty. |
| 12 | `errorFields` | `byte[]` | The error or notice fields, packed: for each present field its code byte (9.2), its value, one zero byte, in the order `S V C M D H P p q W s t c d n F L R`. Empty when the result is not an error. |
| 13 | `errorMessage` | `byte[]` | `resultErrorMessage`: the message as the library formats it, with its trailing line feed; empty when there is none. |

No array is ever null. Accessors (complete signatures in the file below): `status()`,
`commandStatus()`, `commandTuples()`, `oidValue()`, `columnCount()`, `rowCount()`,
`fieldName(int)`, `fieldIndex(String)`, `tableOid(int)`, `tableColumn(int)`,
`typeOid(int)`, `typeSize(int)`, `typeModifier(int)`, `format(int)`, `isNull(int, int)`,
`offset(int, int)`, `length(int, int)`, `data()`, `bytes(int, int)`, `string(int, int)`,
`parameterCount()`, `parameterType(int)`, `errorField(int)`, `sqlState()`,
`errorMessage()`. A row or column out of range raises `IndexOutOfBoundsException`
(`Objects.checkIndex`). `data()` returns the array itself for callers that parse values
in place (`offset` and `length` say where); they must not modify it. Text accessors
decode UTF-8; a malformed sequence becomes U+FFFD (9.3).

Things to know about library results **(measured)**:

- The columns of a `COPY_IN` or `COPY_OUT` result have no name (the library returns a
  null pointer); the copy stores an empty name, type 0, size 0, modifier 0.
- A connection-level failure arrives as a FATAL_ERROR result without any field:
  `sqlState()` is null and `errorMessage()` carries the text.
- An empty statement string gives one result with status EMPTY_QUERY.
- `describePrepared` gives COMMAND_OK with columns, parameter types and no rows.
- The stuntgres server does not send the fields `F`, `L` and `R` (source file, line and
  function of the PostgreSQL server); no test asserts them.

The complete file `PqResult.java` (PQ-05A):

```java
package org.stuntgres.pq;

import java.util.Objects;

/**
 * One result of a command, copied out of native memory: status, command tag, field
 * descriptions, all values, parameter types of a describe result and error fields.
 * Immutable; any thread may read it.
 */
public final class PqResult {
    private static final int META = 7;

    private final int status;
    private final byte[] commandStatus;
    private final byte[] commandTuples;
    private final int oidValue;
    private final int columnCount;
    private final int rowCount;
    private final byte[] fieldNames;
    private final int[] fieldMeta;
    private final byte[] data;
    private final int[] ends;
    private final int[] paramTypes;
    private final byte[] errorFields;
    private final byte[] errorMessage;

    /**
     * Called by the shim (sjni_result.c) and by tests; the arrays are owned by the new
     * object and never modified afterwards.
     */
    PqResult(int status, byte[] commandStatus, byte[] commandTuples, int oidValue,
            int columnCount, int rowCount, byte[] fieldNames, int[] fieldMeta, byte[] data,
            int[] ends, int[] paramTypes, byte[] errorFields, byte[] errorMessage) {
        this.status = status;
        this.commandStatus = commandStatus;
        this.commandTuples = commandTuples;
        this.oidValue = oidValue;
        this.columnCount = columnCount;
        this.rowCount = rowCount;
        this.fieldNames = fieldNames;
        this.fieldMeta = fieldMeta;
        this.data = data;
        this.ends = ends;
        this.paramTypes = paramTypes;
        this.errorFields = errorFields;
        this.errorMessage = errorMessage;
    }

    /**
     * Returns the result status.
     *
     * @return a constant of {@link ExecStatus}
     */
    public int status() {
        return status;
    }

    /**
     * Returns the command tag.
     *
     * @return for example {@code "INSERT 0 1"}; empty when there is none
     */
    public String commandStatus() {
        return PqText.decode(commandStatus, 0, commandStatus.length);
    }

    /**
     * Returns the number of rows the command affected, as the library reports it.
     *
     * @return decimal digits, or an empty string for commands without a row count
     */
    public String commandTuples() {
        return PqText.decode(commandTuples, 0, commandTuples.length);
    }

    /**
     * Returns the OID of the inserted row.
     *
     * @return the OID as an unsigned value; 0 when there is none
     */
    public long oidValue() {
        return oidValue & 0xFFFFFFFFL;
    }

    /**
     * Returns the number of columns.
     *
     * @return the number of fields
     */
    public int columnCount() {
        return columnCount;
    }

    /**
     * Returns the number of rows.
     *
     * @return the number of tuples
     */
    public int rowCount() {
        return rowCount;
    }

    private int meta(int column, int item) {
        Objects.checkIndex(column, columnCount);
        return fieldMeta[column * META + item];
    }

    /**
     * Returns a column name.
     *
     * @param column the column number, from 0
     * @return the name
     */
    public String fieldName(int column) {
        int end = meta(column, 0);
        int start = column == 0 ? 0 : fieldMeta[(column - 1) * META];
        return PqText.decode(fieldNames, start, end - start);
    }

    /**
     * Finds the first column with a name; the comparison is exact.
     *
     * @param name the column name
     * @return the column number, or -1
     */
    public int fieldIndex(String name) {
        for (int column = 0; column < columnCount; column++) {
            if (fieldName(column).equals(name)) {
                return column;
            }
        }
        return -1;
    }

    /**
     * Returns the OID of the table a column comes from.
     *
     * @param column the column number, from 0
     * @return the OID bits; 0 when the column is not a table column
     */
    public int tableOid(int column) {
        return meta(column, 1);
    }

    /**
     * Returns the attribute number of a column within its table.
     *
     * @param column the column number, from 0
     * @return the number from 1; 0 when the column is not a table column
     */
    public int tableColumn(int column) {
        return meta(column, 2);
    }

    /**
     * Returns the type OID of a column.
     *
     * @param column the column number, from 0
     * @return the OID bits
     */
    public int typeOid(int column) {
        return meta(column, 3);
    }

    /**
     * Returns the type size of a column.
     *
     * @param column the column number, from 0
     * @return the size in bytes; negative for a variable-length type
     */
    public int typeSize(int column) {
        return meta(column, 4);
    }

    /**
     * Returns the type modifier of a column.
     *
     * @param column the column number, from 0
     * @return the modifier; -1 when there is none
     */
    public int typeModifier(int column) {
        return meta(column, 5);
    }

    /**
     * Returns the format of a column.
     *
     * @param column the column number, from 0
     * @return 0 for text, 1 for binary
     */
    public int format(int column) {
        return meta(column, 6);
    }

    private int cell(int row, int column) {
        Objects.checkIndex(row, rowCount);
        Objects.checkIndex(column, columnCount);
        return row * columnCount + column;
    }

    private static int end(int mark) {
        return mark < 0 ? ~mark : mark;
    }

    /**
     * Tells whether a value is SQL NULL.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return true for NULL
     */
    public boolean isNull(int row, int column) {
        return ends[cell(row, column)] < 0;
    }

    /**
     * Returns the position of a value inside {@link #data()}.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return the offset of its first byte
     */
    public int offset(int row, int column) {
        int cell = cell(row, column);
        return cell == 0 ? 0 : end(ends[cell - 1]);
    }

    /**
     * Returns the length of a value in bytes.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return the length; 0 for NULL
     */
    public int length(int row, int column) {
        int cell = cell(row, column);
        return end(ends[cell]) - (cell == 0 ? 0 : end(ends[cell - 1]));
    }

    /**
     * Returns the buffer that holds every value. Callers must not modify it.
     *
     * @return the buffer
     */
    public byte[] data() {
        return data;
    }

    /**
     * Returns a copy of a value.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return the bytes, or null for NULL
     */
    public byte[] bytes(int row, int column) {
        if (isNull(row, column)) {
            return null;
        }
        int start = offset(row, column);
        byte[] copy = new byte[length(row, column)];
        System.arraycopy(data, start, copy, 0, copy.length);
        return copy;
    }

    /**
     * Returns a value decoded as UTF-8.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return the text, or null for NULL
     */
    public String string(int row, int column) {
        if (isNull(row, column)) {
            return null;
        }
        return PqText.decode(data, offset(row, column), length(row, column));
    }

    /**
     * Returns the number of parameters of a described statement.
     *
     * @return the count; 0 for other results
     */
    public int parameterCount() {
        return paramTypes.length;
    }

    /**
     * Returns the type of a parameter of a described statement.
     *
     * @param index the parameter number, from 0
     * @return the OID bits
     */
    public int parameterType(int index) {
        return paramTypes[index];
    }

    /**
     * Returns a field of the error or notice this result carries.
     *
     * @param code a constant of {@link DiagField}
     * @return the value, or null when the field is absent
     */
    public String errorField(int code) {
        return PqText.field(errorFields, code);
    }

    /**
     * Returns the SQLSTATE of an error result.
     *
     * @return the five-character code, or null when the result is not an error
     */
    public String sqlState() {
        return errorField(DiagField.SQLSTATE);
    }

    /**
     * Returns the error message as the library formats it.
     *
     * @return the message without trailing line feeds; empty when there is no error
     */
    public String errorMessage() {
        return PqText.trimNewlines(PqText.decode(errorMessage, 0, errorMessage.length));
    }
}
```

### 6.2 The copy (`sjni_result.c`, PQ-05B)

`jobject sjni_result_to_java(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res)`:

1. Own res at entry. If already pending, skip assembly/reporting and go directly to
   cleanup. Otherwise NULL res attempts CALL_FAILED `the command failed:
   <errorMessage of the connection>` and returns NULL.
2. `result = build(env, res)`; clear every owned nonnull res exactly once, even on
   pending entry or assembly failure. NULL always means helper failure, even without
   pending exception; callers must return their own failure domain.

`build`:

1. `rows = ntuples`, `cols = nfields`, `nparams = nparams`. If `rows * cols` (64-bit)
   exceeds `SJNI_MAX_ARRAY` (`0x7FFFFFF7`), raise TOO_LARGE `the result has <rows> rows
   of <cols> columns: too many values for a Java array`.
2. First pass over all cells: `total` (64-bit) = sum of `getlength` of the cells that
   are not NULL (`getisnull`). If it exceeds `SJNI_MAX_ARRAY`, raise TOO_LARGE `the
   result holds <total> bytes of values: too large for a Java array`.
3. `EnsureLocalCapacity(16)`. Make `commandStatus` and `commandTuples` (a null pointer
   from the library counts as an empty string everywhere in this file).
4. Fields (`copy_fields`): sum the name lengths; allocate one C buffer for the names
   and one for `7 * cols` ints; fill both in one loop; make `fieldNames` and `fieldMeta`
   with one `NewByteArray`/`NewIntArray` and one region copy each; free the C buffers.
5. `data = NewByteArray(total)`, `ends = NewIntArray(rows * cols)`.
6. Values (`copy_cells`): allocate a staging buffer of 65536 bytes and a C index of
   `rows * cols` ints. For each cell in row-major order: NULL → index entry
   `~(bytes so far)`; otherwise, if the value does not fit in the free part of the
   staging buffer, flush the buffer to `data` with `SetByteArrayRegion`; a value longer
   than the whole buffer is then written to `data` directly from the library's memory
   with one `SetByteArrayRegion`; any other value is appended to the staging buffer with
   `memcpy`; index entry = bytes so far including this value. At the end flush the
   buffer and write the index with one `SetIntArrayRegion`. So the number of JNI calls
   is about `total / 65536` plus one per value above 64 KiB plus one for the index, and
   no C memory proportional to `total` is needed.
7. `paramTypes = NewIntArray(nparams)`, one `SetIntArrayRegion` per parameter.
8. Error fields: `sjni_pack_fields(res, NULL)` gives the size; allocate, pack, make the
   array, free. `errorMessage` from `resultErrorMessage`.
9. `FindClass("org/stuntgres/pq/PqResult")`, `GetMethodID("<init>", ...)`, `NewObject`
   with the thirteen arguments.
10. Check each lookup/allocation for NULL, each constructor for NULL and pending,
    and every byte/int region write for pending before continuing. A non-error JNI
    lookup/array-allocation return needs no redundant pending check. Failed local
    capacity is failure even without pending. Free native stage/index/name/meta/packed
    storage on all exits, return NULL (never a partial object). Locals remain bounded
    by the enclosing native frame and `EnsureLocalCapacity(16)`; no marker allocation
    or additional marker local is needed. Native failure need not have pending exception.

Private `ResultCopy.exec0(handle, sql)`: copy `sql`; `res = exec(conn, sql)`; free;
return `sjni_result_to_java`. Package callers, including the direct tests, use only
`ResultCopy.exec`, which applies checkedRequired. `ConnExec.exec` retains the caller
fence for the borrowed handle; the static seam needs no extra fence object.

The complete files `sjni_result.c` and `ResultCopy.java`:

```c
/* sjni_result.c - one library result becomes one org.stuntgres.pq.PqResult. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ResultCopy.h"

#define STAGE_BYTES 65536		/* staging buffer of the value copy */
#define META_INTS 7				/* ints per field in fieldMeta */

/* Library strings may be NULL (the column names of a COPY result are). */
static const char *
text(const char *s)
{
	return s ? s : "";
}

/* Copy every value into data and every cell's end offset into ends. */
static int
copy_cells(JNIEnv *env, const sjni_pgresult *res, int rows, int cols,
		   jbyteArray data, jintArray ends)
{
	char	   *stage = sjni_alloc(env, STAGE_BYTES);
	jint	   *index;
	size_t		ncells = (size_t) rows * (size_t) cols;
	size_t		cell = 0;
	jsize		flushed = 0;	/* bytes already in data */
	jsize		staged = 0;		/* bytes waiting in stage */

	if (stage == NULL)
		return 0;
	index = sjni_alloc(env, (ncells ? ncells : 1) * sizeof *index);
	if (index == NULL)
	{
		free(stage);
		return 0;
	}
	for (int r = 0; r < rows; r++)
	{
		for (int c = 0; c < cols; c++, cell++)
		{
			int			len;

			if (sjni_pq.getisnull(res, r, c))
			{
				index[cell] = ~(flushed + staged);
				continue;
			}
			len = sjni_pq.getlength(res, r, c);
			if (len > STAGE_BYTES - staged)
			{
				if (staged > 0)
				{
					(*env)->SetByteArrayRegion(env, data, flushed, staged, (const jbyte *) stage);
					if ((*env)->ExceptionCheck(env))
						goto fail;
					flushed += staged;
					staged = 0;
				}
				if (len > STAGE_BYTES)
				{
					(*env)->SetByteArrayRegion(env, data, flushed, len,
											   (const jbyte *) sjni_pq.getvalue(res, r, c));
					if ((*env)->ExceptionCheck(env))
						goto fail;
					flushed += len;
					len = 0;
				}
			}
			if (len > 0)
			{
				memcpy(stage + staged, sjni_pq.getvalue(res, r, c), (size_t) len);
				staged += len;
			}
			index[cell] = flushed + staged;
		}
	}
	if (staged > 0)
	{
		(*env)->SetByteArrayRegion(env, data, flushed, staged, (const jbyte *) stage);
		if ((*env)->ExceptionCheck(env))
			goto fail;
	}
	if (ncells > 0)
	{
		(*env)->SetIntArrayRegion(env, ends, 0, (jsize) ncells, index);
		if ((*env)->ExceptionCheck(env))
			goto fail;
	}
	free(stage);
	free(index);
	return 1;

fail:
	free(stage);
	free(index);
	return 0;
}

/* Build the field arrays: names concatenated, META_INTS ints per field. */
static int
copy_fields(JNIEnv *env, const sjni_pgresult *res, int cols,
			jbyteArray *names_out, jintArray *meta_out)
{
	size_t		total = 0;
	char	   *names;
	jint	   *meta;
	size_t		used = 0;
	int			ok = 0;

	for (int c = 0; c < cols; c++)
		total += strlen(text(sjni_pq.fname(res, c)));
	names = sjni_alloc(env, total);
	if (names == NULL)
		return 0;
	meta = sjni_alloc(env, (size_t) (cols ? cols : 1) * META_INTS * sizeof *meta);
	if (meta == NULL)
	{
		free(names);
		return 0;
	}
	for (int c = 0; c < cols; c++)
	{
		const char *name = text(sjni_pq.fname(res, c));
		size_t		n = strlen(name);
		jint	   *m = meta + (size_t) c * META_INTS;

		memcpy(names + used, name, n);
		used += n;
		m[0] = (jint) used;
		m[1] = (jint) sjni_pq.ftable(res, c);
		m[2] = sjni_pq.ftablecol(res, c);
		m[3] = (jint) sjni_pq.ftype(res, c);
		m[4] = sjni_pq.fsize(res, c);
		m[5] = sjni_pq.fmod(res, c);
		m[6] = sjni_pq.fformat(res, c);
	}
	*names_out = sjni_new_bytes(env, names, total);
	if (*names_out == NULL)
		goto done;
	*meta_out = (*env)->NewIntArray(env, cols * META_INTS);
	if (*meta_out == NULL)
		goto done;
	if (cols > 0)
	{
		(*env)->SetIntArrayRegion(env, *meta_out, 0, cols * META_INTS, meta);
		if ((*env)->ExceptionCheck(env))
			goto done;
	}
	ok = 1;
done:
	free(names);
	free(meta);
	return ok;
}

static jobject
build(JNIEnv *env, sjni_pgresult *res)
{
	int			rows = sjni_pq.ntuples(res);
	int			cols = sjni_pq.nfields(res);
	int			nparams = sjni_pq.nparams(res);
	uint64_t	ncells = (uint64_t) rows * (uint64_t) cols;
	uint64_t	total = 0;
	const char *str;
	char	   *packed;
	size_t		packed_len;
	jclass		cls;
	jmethodID	ctor;
	jobject		result;
	jbyteArray	command_status,
				command_tuples,
				names = NULL,
				data,
				error_fields,
				error_message;
	jintArray	meta = NULL,
				ends,
				param_types;

	if (ncells > SJNI_MAX_ARRAY)
	{
		sjni_throw(env, SJNI_KIND_TOO_LARGE,
				   "the result has %d rows of %d columns: too many values for a Java array",
				   rows, cols);
		return NULL;
	}
	for (int r = 0; r < rows; r++)
		for (int c = 0; c < cols; c++)
			if (!sjni_pq.getisnull(res, r, c))
				total += (uint64_t) sjni_pq.getlength(res, r, c);
	if (total > SJNI_MAX_ARRAY)
	{
		sjni_throw(env, SJNI_KIND_TOO_LARGE,
				   "the result holds %llu bytes of values: too large for a Java array",
				   (unsigned long long) total);
		return NULL;
	}

	if ((*env)->EnsureLocalCapacity(env, 16) != 0)
		return NULL;
	str = text(sjni_pq.cmdStatus(res));
	if ((command_status = sjni_new_bytes(env, str, strlen(str))) == NULL)
		return NULL;
	str = text(sjni_pq.cmdTuples(res));
	if ((command_tuples = sjni_new_bytes(env, str, strlen(str))) == NULL)
		return NULL;
	if (!copy_fields(env, res, cols, &names, &meta))
		return NULL;
	if ((data = (*env)->NewByteArray(env, (jsize) total)) == NULL)
		return NULL;
	if ((ends = (*env)->NewIntArray(env, (jsize) ncells)) == NULL)
		return NULL;
	if (!copy_cells(env, res, rows, cols, data, ends))
		return NULL;

	if ((param_types = (*env)->NewIntArray(env, nparams)) == NULL)
		return NULL;
	for (int i = 0; i < nparams; i++)
	{
		jint		oid = (jint) sjni_pq.paramtype(res, i);

		(*env)->SetIntArrayRegion(env, param_types, i, 1, &oid);
		if ((*env)->ExceptionCheck(env))
			return NULL;
	}

	packed_len = sjni_pack_fields(res, NULL);
	if ((packed = sjni_alloc(env, packed_len)) == NULL)
		return NULL;
	sjni_pack_fields(res, packed);
	error_fields = sjni_new_bytes(env, packed, packed_len);
	free(packed);
	if (error_fields == NULL)
		return NULL;
	str = text(sjni_pq.resultErrorMessage(res));
	if ((error_message = sjni_new_bytes(env, str, strlen(str))) == NULL)
		return NULL;

	if ((cls = (*env)->FindClass(env, "org/stuntgres/pq/PqResult")) == NULL)
		return NULL;
	ctor = (*env)->GetMethodID(env, cls, "<init>", "(I[B[BIII[B[I[B[I[I[B[B)V");
	if (ctor == NULL)
		return NULL;
	result = (*env)->NewObject(env, cls, ctor,
							 (jint) sjni_pq.resultStatus(res), command_status, command_tuples,
							 (jint) sjni_pq.oidValue(res), (jint) cols, (jint) rows,
							 names, meta, data, ends, param_types, error_fields, error_message);
	if ((*env)->ExceptionCheck(env))
		return NULL;
	return result;
}

jobject
sjni_result_to_java(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res)
{
	jobject		result = NULL;

	if ((*env)->ExceptionCheck(env))
		goto done;
	if (res == NULL)
	{
		sjni_throw_conn(env, conn, "the command");
		return NULL;
	}
	result = build(env, res);
done:
	if (res != NULL)
		sjni_pq.clear(res);
	return result;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ResultCopy_exec0(JNIEnv *env, jclass cls, jlong handle, jbyteArray jsql)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *sql;
	sjni_pgresult *res;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((sql = sjni_dup_bytes(env, jsql, NULL)) == NULL)
		return NULL;
	res = sjni_pq.exec(conn->pg, sql);
	free(sql);
	return sjni_result_to_java(env, conn, res);
}
```

```java
package org.stuntgres.pq;

/** The native entry that runs a statement string and copies its last result. */
final class ResultCopy {
    private ResultCopy() {
    }

    /**
     * Runs a statement string as {@code PQexec} does and returns the copied result.
     *
     * @param handle a connection handle, not 0
     * @param sql the UTF-8 statement text without a zero byte
     * @return the last result, or the first error result
     * @throws PqException kind TOO_LARGE, OUT_OF_MEMORY or CALL_FAILED
     */
    static PqResult exec(long handle, byte[] sql) throws PqException {
        return PqLibrary.checkedRequired(exec0(handle, sql));
    }

    private static native PqResult exec0(long handle, byte[] sql) throws PqException;
}
```

### 6.3 Limits

| Limit | Value | What happens |
|---|---|---|
| values of one result | 2,147,483,639 bytes (`SJNI_MAX_ARRAY`) | `PqException` TOO_LARGE (text in 6.2); the result is cleared; the connection stays usable. |
| cells of one result | 2,147,483,639 | the same, with the other text. |
| one value | the same as all values | follows from the first row. |
| Java heap too small for the arrays | — | allocation failure; preserve the JVM's throwable if present, otherwise Java observes NULL and throws the residual CALL_FAILED; result cleared. |

Not exercised: a result beyond 2 GiB (the checks are plain 64-bit comparisons before
any allocation). Exercised **(measured)**: a 10 MiB value in a result (30 ms on
PostgreSQL, 107 ms on the stuntgres server, read back byte for byte, the column after it
intact) and a 10 MiB parameter round trip (52 ms and 125 ms).

### 6.4 Cost against a call per value

**(measured, experiment 6)** 10,000 rows of 10 columns (int, text, md5, int8, bool, a
column that is NULL in every third row, timestamptz, numeric, a string of 0 to 49
characters, an int array): 1,450,610 bytes. Median of 30 rounds after warm-up, oracle
mode, without `-Xcheck:jni`:

| | JDK 17.0.13 | JDK 21.0.6 |
|---|---|---|
| `PQexec` and `PQclear` alone | 11.76 ms | 11.98 ms |
| the designed call (`exec`, copy, `clear`) | 12.34 ms: the copy costs 0.58 ms | 12.54 ms: 0.56 ms |
| one JNI call per value returning a `byte[]` | 4.05 ms | 3.87 ms |
| three JNI calls per value (is null, length, value) | 5.11 ms | 5.00 ms |
| decoding all values to `String` afterwards | 1.44 ms from the copy, 1.49 ms from single arrays | 1.48 ms, 1.43 ms |

The single copy is seven to nine times cheaper than calls per value and leaves one
object graph of five arrays instead of 100,000 small ones. The fixed point stands.


## 7. Connection wrapper, notices, cancel, notifications, COPY

### 7.1 The C wrapper of a connection

A Java connection handle is the address of an `sjni_conn` (declared in `sjni.h`): the
library's connection pointer and the notice queue. `connect0` owns the wrapper until
it returns a nonzero handle. It retires any acquired connection on pre-handoff
failure (library `finish`, notice discard, wrapper free). After handoff `finish0`
alone retires it, on failed Java observation or normal release. The wrapper has no
lock: one thread at a time uses a connection (docs/LIBSPQ.md section 7 rule 5), and
Java guarantees it (9.1).

### 7.2 Notices (`sjni_notice.c`: stub in PQ-04A, final in PQ-08)

The library reports a notice or warning by calling the receiver of the connection, on
the thread that is inside a library call for that connection, never on another thread
(docs/LIBSPQ.md 5.6). The shim's receiver does not call into Java. It copies the notice
and appends it to the queue of the `sjni_conn`; Java empties the queue with
`drainNotices0` after a call.

Receiver `receive(void *arg, const sjni_pgresult *res)`:

1. `conn = arg`; `message = resultErrorMessage(res)`; `fields_len =
   sjni_pack_fields(res, NULL)`; `message_len = strlen(message)` (0 for a null pointer).
2. `malloc` one `sjni_notice` with `fields_len + message_len` bytes of data. On failure
   increment `conn->notice_lost` and return (the notice is dropped; nothing else can be
   done inside a callback).
3. Pack the fields into the data, copy the message behind them, append the node to the
   tail of the queue, increment `conn->notice_count`.

`sjni_notice_install(conn)`: `setNoticeReceiver(conn->pg, receive, conn)`.
`sjni_notice_discard(conn)`: free every node, reset head, tail and count.

`drainNotices0(handle)`:

1. `sjni_conn_of`; an empty queue returns null (the common case costs one JNI call and
   no allocation).
2. `FindClass("[B")`; `NewObjectArray(2 * count, ...)`.
3. For each node from the head: make a `byte[]` of the packed fields and one of the
   message, store them at `2i` and `2i + 1`, delete the two local references, unlink
   and free the node only after both stores succeed. Check each store before the
   next JNI operation. Any helper/lookup/allocation/store failure returns cls; the
   current/unprocessed remainder stays queued, earlier committed nodes stay consumed.
   No partial list is published and no transactional replay is promised.
4. Return the array. `ConnNotices.takeNotices` turns each pair into a `PqNotice`.

The queue is not bounded: a caller that never drains keeps every notice until the
connection is closed. The JDBC layer drains after every execution (JDBC-DESIGN-CORE).

**Notices while the session starts** **(measured, experiment 10)**. With a blocking
connect a receiver can only be installed after the connection exists, and a notice the
server sends during session start goes to the library's default hook, which prints it:
on PostgreSQL 18.6 a role setting that is invalid at session start
(`ALTER ROLE ... SET default_text_search_config = 'no_such_config'`) made `PQconnectdb`
write `WARNING:  invalid value for parameter "default_text_search_config":
"no_such_config"` to `stderr`, and `options='-c client_min_messages=debug5'` produced a
`DEBUG:` line there. With the design of 5.2 (`connectStart`, receiver, `connectPoll`)
`stderr` stayed empty in both cases and the notice was the first element of
`takeNotices()` after the connect. pgjdbc reports the same warning through
`Connection.getWarnings()` (SQLSTATE `22023`), so the JDBC layer can do the same. The
stuntgres server sent no notice at session start in these cases.

What remains: libspq completes the connection inside `SPQconnectStart` (docs/LIBSPQ.md
5.1), so a notice that libspq raises while a session starts is delivered through the
default hook, to `stderr`, before the shim can install its receiver. The binding cannot
prevent that; it needs a change in libspq (for example: keep such notices queued until
the first `SPQconnectPoll`). It is reported with this design, not worked around.

The stub of PQ-04A (notices are received and dropped, so nothing is printed) is in
11.2. The complete final file:

```c
/* sjni_notice.c - the notice queue of a connection. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnNotices.h"

/* Called by the library on the thread that is inside a call for this connection. */
static void
receive(void *arg, const sjni_pgresult *res)
{
	sjni_conn  *conn = arg;
	const char *message = sjni_pq.resultErrorMessage(res);
	size_t		fields_len = sjni_pack_fields(res, NULL);
	size_t		message_len = message ? strlen(message) : 0;
	sjni_notice *notice = malloc(sizeof *notice + fields_len + message_len);

	if (notice == NULL)
	{
		conn->notice_lost++;
		return;
	}
	notice->next = NULL;
	notice->fields_len = (int) fields_len;
	notice->message_len = (int) message_len;
	sjni_pack_fields(res, notice->data);
	if (message_len > 0)
		memcpy(notice->data + fields_len, message, message_len);
	if (conn->notice_tail != NULL)
		conn->notice_tail->next = notice;
	else
		conn->notice_head = notice;
	conn->notice_tail = notice;
	conn->notice_count++;
}

void
sjni_notice_install(sjni_conn *conn)
{
	sjni_pq.setNoticeReceiver(conn->pg, receive, conn);
}

void
sjni_notice_discard(sjni_conn *conn)
{
	while (conn->notice_head != NULL)
	{
		sjni_notice *next = conn->notice_head->next;

		free(conn->notice_head);
		conn->notice_head = next;
	}
	conn->notice_tail = NULL;
	conn->notice_count = 0;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnNotices_drainNotices0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	jobjectArray out;
	jclass		bytes_class;
	int			count;

	if (conn == NULL)
		return (jobject) cls;
	if (conn->notice_count == 0)
		return NULL;
	count = conn->notice_count;
	if ((bytes_class = (*env)->FindClass(env, "[B")) == NULL)
		return (jobject) cls;
	if ((out = (*env)->NewObjectArray(env, 2 * count, bytes_class, NULL)) == NULL)
		return (jobject) cls;
	for (int i = 0; i < count; i++)
	{
		sjni_notice *notice = conn->notice_head;
		jbyteArray	fields = sjni_new_bytes(env, notice->data, (size_t) notice->fields_len);
		jbyteArray	message = NULL;

		if (fields == NULL)
			return (jobject) cls;
		message = sjni_new_bytes(env, notice->data + notice->fields_len,
								 (size_t) notice->message_len);
		if (message == NULL)
			goto item_fail;
		(*env)->SetObjectArrayElement(env, out, 2 * i, fields);
		if ((*env)->ExceptionCheck(env))
			goto item_fail;
		(*env)->SetObjectArrayElement(env, out, 2 * i + 1, message);
		if ((*env)->ExceptionCheck(env))
			goto item_fail;
		(*env)->DeleteLocalRef(env, fields);
		(*env)->DeleteLocalRef(env, message);
		conn->notice_head = notice->next;
		if (conn->notice_head == NULL)
			conn->notice_tail = NULL;
		conn->notice_count--;
		free(notice);
		continue;

item_fail:
		(*env)->DeleteLocalRef(env, fields);
		if (message != NULL)
			(*env)->DeleteLocalRef(env, message);
		return (jobject) cls;
	}
	return out;
}
```

### 7.3 Cancel (`sjni_cancel.c`, PQ-09)

`getCancel0(connection)`: `getCancel(conn)`; a null pointer raises CALL_FAILED
`creating the cancel handle failed: <message>`. `cancel0(cancel)`: `errbuf[256]`;
`cancel(cancel, errbuf, 256)` returns 1 → return null; else return the bytes of
`errbuf`. It takes no connection handle and is the one function that may
run while another thread is inside a call for the same connection. `freeCancel0`: ignore
0, else `freeCancel`. Pending entry returns cls before the library call; failed error
conversion also returns cls. Java checks this before null-success interpretation.

Behavior **(measured in oracle and server mode)**: a cancel sent while `SELECT
pg_sleep(30)` runs ends that statement with a FATAL_ERROR result, SQLSTATE `57014`,
message `canceling statement due to user request`; the connection is idle and usable
afterwards (`TransactionStatus.IDLE`). A cancel that arrives before the statement
started or when nothing runs has no effect, so a test repeats it until the statement
returns. With a real libpq `cancel` opens a second connection to the server and takes
about a millisecond; with libspq it never blocks. The cancel object outlives its
connection. The complete file:

```c
/* sjni_cancel.c - the cancel handle. */
#include "sjni.h"
#include "org_stuntgres_pq_PqCancel.h"

JNIEXPORT jlong JNICALL
Java_org_stuntgres_pq_PqCancel_getCancel0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgcancel *cancel;

	(void) cls;
	if (conn == NULL)
		return 0;
	cancel = sjni_pq.getCancel(conn->pg);
	if (cancel == NULL)
		sjni_throw_conn(env, conn, "creating the cancel handle");
	return (jlong) (intptr_t) cancel;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_PqCancel_cancel0(JNIEnv *env, jclass cls, jlong cancel)
{
	char		errbuf[256];
	size_t		n = 0;
	jbyteArray out;

	if ((*env)->ExceptionCheck(env))
		return (jobject) cls;
	errbuf[0] = '\0';
	if (sjni_pq.cancel((sjni_pgcancel *) (intptr_t) cancel, errbuf, (int) sizeof errbuf))
		return NULL;
	while (errbuf[n] != '\0')
		n++;
	out = sjni_new_bytes(env, errbuf, n);
	return out == NULL ? (jobject) cls : (jobject) out;
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_PqCancel_freeCancel0(JNIEnv *env, jclass cls, jlong cancel)
{
	(void) env;
	(void) cls;
	if (cancel != 0)
		sjni_pq.freeCancel((sjni_pgcancel *) (intptr_t) cancel);
}
```

### 7.4 Notifications (`sjni_notify.c`, PQ-10)

`notifies0(handle, timeoutMillis)` consumes and drains once before considering a
wait. Zero returns that batch (possibly empty) immediately. A positive value budgets
waiting for the first notification starting just after the initial empty intake; any
negative value, including `Long.MIN_VALUE`, waits without limit.

1. After validating the borrowed handle, call `consumeInput(conn)`; 0 → CALL_FAILED
   `reading notifications failed: <provider message>`. Then take every pending
   notification with `notifies(conn)` and chain them FIFO using the struct's own `next`.
2. If the list is not empty or the timeout is zero, convert immediately, with no
   clock sample or descriptor lookup. Otherwise, for a positive timeout, take one
   checked `CLOCK_MONOTONIC` start sample. Before each prospective poll, subtract
   that original start from a checked current sample, normalizing the nanosecond
   difference before flooring elapsed milliseconds. Compare unsigned elapsed seconds
   before scaling, so even `Long.MAX_VALUE` is safe. Round the remaining interval
   up to whole milliseconds and cap it at `INT_MAX`; at expiry do not poll or
   perform another intake. A negative timeout always passes `-1` without sampling
   the clock.
3. Wait for `POLLIN` on the provider's existing SQL-readable descriptor from
   `socket(conn)`. A zero poll result or `EINTR` retries without intake or another
   descriptor lookup, checking the same budget. A nonempty readiness mask containing
   only `POLLIN`, `POLLERR`, and/or `POLLHUP` goes immediately back to step 1, without
   checking the clock first. If that intake succeeds but finds no notification, wait
   again using the original start, fetching the descriptor again only if still
   waiting. Thus unrelated or partial input does not end the wait. A valid event
   already returned by `poll` is processed even if the budget has since elapsed.
   Clock and syscall granularity and the final intake and conversion mean this is
   not a hard method-duration ceiling.

   Wait infrastructure failures report CALL_FAILED `waiting for notifications failed:
   <detail>` and return required NULL. The suffix is `monotonic clock failed` for
   either clock sample, `invalid socket descriptor` for a negative descriptor, or
   the saved `strerror(errno)` for a poll syscall failure other than `EINTR`. For a
   positive poll result `POLLNVAL` takes precedence (`poll reported POLLNVAL`);
   an empty mask or any unexpected bit, even mixed with an allowed bit, is
   `unexpected poll events`. Valid `POLLERR`/`POLLHUP` do not supply the diagnostic:
   if the provider's subsequent consume fails, step 1 reports the reading error.
4. Build a `PqNotification[]`: for each list element `new PqNotification(be_pid,
   bytes(relname), bytes(extra))` (constructor signature `(I[B[B)V`).
5. Check each constructor and object-array store before any subsequent JNI operation.
   Never return a partial array. On every path free each detached list element with
   `freemem`; failure returns required NULL, empty success a real zero-length array.

The shim uses the existing descriptor only with `poll`, not `socketPoll`; it never
reads, writes or closes the descriptor directly. Do not use the same connection
concurrently to interrupt the wait; another owned session can wake it by delivering
a notification. Historical behavior **(measured)**:
`LISTEN ch`, then `NOTIFY ch, 'p1'; NOTIFY ch` on the same connection: `notifies(0)`
returns two notifications, channel `ch`, payloads `p1` and the empty string, pid equal
to `backendPid()`; `notifies(200)` with nothing pending returns an empty list after at
least 200 ms; a `NOTIFY` from a second connection is returned by `notifies(10000)` with
the other connection's pid. The complete file:

```c
/* sjni_notify.c - notifications with a timed wait. */
#include <errno.h>
#include <limits.h>
#include <poll.h>
#include <stdint.h>
#include <string.h>
#include <time.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnNotify.h"

/* Return 1 for eligible readiness, 0 for expiry, -1 with a waiting diagnostic. */
static int
wait_notification(sjni_conn *conn, jlong timeout_ms, const struct timespec *start,
				  const char **failure)
{
	struct pollfd p = {-1, POLLIN, 0};

	for (;;)
	{
		int			wait_ms = -1;
		int			rc;

		if (timeout_ms > 0)
		{
			struct timespec now;
			uintmax_t	seconds;
			long		nanos;
			long		millis;
			jlong		left;

			if (clock_gettime(CLOCK_MONOTONIC, &now) != 0)
			{
				*failure = "monotonic clock failed";
				return -1;
			}
			/* Ordered samples: unsigned subtraction avoids signed overflow. */
			seconds = (uintmax_t) now.tv_sec - (uintmax_t) start->tv_sec;
			nanos = now.tv_nsec - start->tv_nsec;
			if (nanos < 0)
			{
				seconds--;
				nanos += 1000000000L;
			}
			if (seconds > (uintmax_t) (timeout_ms / 1000))
				return 0;
			left = timeout_ms - (jlong) seconds * 1000;
			millis = nanos / 1000000;
			if (left <= millis)
				return 0;
			/* Subtract the elapsed floor to round the remainder up. */
			left -= millis;
			wait_ms = left > INT_MAX ? INT_MAX : (int) left;
		}
		if (p.fd < 0)
		{
			p.fd = sjni_pq.socket(conn->pg);
			if (p.fd < 0)
			{
				*failure = "invalid socket descriptor";
				return -1;
			}
		}
		p.revents = 0;
		rc = poll(&p, 1, wait_ms);
		if (rc < 0)
		{
			int			saved_errno = errno;

			if (saved_errno == EINTR)
				continue;
			*failure = strerror(saved_errno);
			return -1;
		}
		if (rc == 0)
			continue;
		if (p.revents & POLLNVAL)
		{
			*failure = "poll reported POLLNVAL";
			return -1;
		}
		if (p.revents == 0 || (p.revents & ~(POLLIN | POLLERR | POLLHUP)))
		{
			*failure = "unexpected poll events";
			return -1;
		}
		return 1;
	}
}

JNIEXPORT jobjectArray JNICALL
Java_org_stuntgres_pq_ConnNotify_notifies0(JNIEnv *env, jclass cls, jlong handle,
										   jlong timeout_ms)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgnotify *first = NULL;
	sjni_pgnotify *last = NULL;
	sjni_pgnotify *n;
	jobjectArray out = NULL;
	jclass		ncls;
	jmethodID	ctor;
	int			count = 0;
	struct timespec start;
	int			started = 0;
	const char *wait_failure = NULL;

	(void) cls;
	if (conn == NULL)
		return NULL;
	for (;;)
	{
		if (!sjni_pq.consumeInput(conn->pg))
		{
			sjni_throw_conn(env, conn, "reading notifications");
			goto done;
		}
		while ((n = sjni_pq.notifies(conn->pg)) != NULL)
		{
			n->next = NULL;
			if (last != NULL)
				last->next = n;
			else
				first = n;
			last = n;
			count++;
		}
		if (count > 0 || timeout_ms == 0)
			break;
		if (timeout_ms > 0 && !started)
		{
			if (clock_gettime(CLOCK_MONOTONIC, &start) != 0)
			{
				wait_failure = "monotonic clock failed";
				break;
			}
			started = 1;
		}
		if (wait_notification(conn, timeout_ms, &start, &wait_failure) <= 0)
			break;
	}
	if (wait_failure != NULL)
	{
		sjni_throw(env, SJNI_KIND_CALL_FAILED, "waiting for notifications failed: %s",
				   wait_failure);
		goto done;
	}
	if ((ncls = (*env)->FindClass(env, "org/stuntgres/pq/PqNotification")) == NULL)
		goto done;
	if ((ctor = (*env)->GetMethodID(env, ncls, "<init>", "(I[B[B)V")) == NULL)
		goto done;
	if ((out = (*env)->NewObjectArray(env, count, ncls, NULL)) == NULL)
		goto done;
	n = first;
	for (int i = 0; i < count; i++, n = n->next)
	{
		jbyteArray	channel = sjni_new_bytes(env, n->relname, strlen(n->relname));
		jbyteArray	payload = NULL;
		jobject		item = NULL;

		if (channel == NULL)
			goto fail;
		if ((payload = sjni_new_bytes(env, n->extra, strlen(n->extra))) == NULL)
			goto item_fail;
		item = (*env)->NewObject(env, ncls, ctor, (jint) n->be_pid, channel, payload);
		if ((*env)->ExceptionCheck(env) || item == NULL)
			goto item_fail;
		(*env)->SetObjectArrayElement(env, out, i, item);
		if ((*env)->ExceptionCheck(env))
			goto item_fail;
		(*env)->DeleteLocalRef(env, channel);
		(*env)->DeleteLocalRef(env, payload);
		(*env)->DeleteLocalRef(env, item);
		continue;

item_fail:
		(*env)->DeleteLocalRef(env, channel);
		if (payload != NULL)
			(*env)->DeleteLocalRef(env, payload);
		if (item != NULL)
			(*env)->DeleteLocalRef(env, item);
		goto fail;
	}
	goto done;

fail:
	out = NULL;
done:
	while (first != NULL)
	{
		n = first->next;
		sjni_pq.freemem(first);
		first = n;
	}
	return out;
}
```

### 7.5 COPY (`sjni_copy.c`, PQ-11)

`putCopyData0(handle, buffer, offset, length)`: allocate `length` bytes, copy the region
(an index outside the array leaves `ArrayIndexOutOfBoundsException` pending: free and
return -2), `putCopyData(conn, copy, length)`, free, return the library's value.
Shim failures use -2; original library values including -1 remain verbatim.
`putCopyEnd0(handle, errorMessage)`: copy the text unless it is null,
`putCopyEnd(conn, text or NULL)`, free, return the value. `getCopyData0(handle)`:
`n = getCopyData(conn, &buffer, 0)` (blocking); -1 → return null (the copy is done);
-2 or a null buffer → best-effort CALL_FAILED `reading COPY data failed: <message>`
then cls; else a new array of `n` bytes and `freemem(buffer)` exactly once, mapping
failed conversion to cls. Only the genuine EOF branch returns ordinary null.

The sequence at this level **(measured)**:

- `COPY t FROM STDIN`: `execAll` returns one result with status COPY_IN (two nameless
  columns for a two-column table) and stops; `putCopyData` any number of times;
  `putCopyEnd(null)`; `getResult()` returns COMMAND_OK with tag `COPY 2`, then null.
  `putCopyEnd("stop it")` instead gives a FATAL_ERROR result, SQLSTATE `57014`, message
  `COPY from stdin failed: stop it`, context `COPY t, line 1`.
- `COPY (SELECT ...) TO STDOUT`: `execAll` returns one COPY_OUT result; `getCopyData()`
  returns one row per call including its line feed (`1\tone\n`, NULL as `\N`), then
  null; `getResult()` returns COMMAND_OK with tag `COPY 4`, then null.

The complete file:

```c
/* sjni_copy.c - the three COPY calls. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnCopy.h"

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnCopy_putCopyData0(JNIEnv *env, jclass cls, jlong handle,
											jbyteArray jbuffer, jint offset, jint length)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *buffer;
	int			rc;

	(void) cls;
	if (conn == NULL)
		return -2;
	if ((buffer = sjni_alloc(env, (size_t) length)) == NULL)
		return -2;
	(*env)->GetByteArrayRegion(env, jbuffer, offset, length, (jbyte *) buffer);
	if ((*env)->ExceptionCheck(env))
	{
		free(buffer);
		return -2;
	}
	rc = sjni_pq.putCopyData(conn->pg, buffer, length);
	free(buffer);
	return rc;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnCopy_putCopyEnd0(JNIEnv *env, jclass cls, jlong handle,
										   jbyteArray jerror)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *error = NULL;
	int			rc;

	(void) cls;
	if (conn == NULL)
		return -2;
	if (jerror != NULL && (error = sjni_dup_bytes(env, jerror, NULL)) == NULL)
		return -2;
	rc = sjni_pq.putCopyEnd(conn->pg, error);
	free(error);
	return rc;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnCopy_getCopyData0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *buffer = NULL;
	jbyteArray	row;
	int			n;

	if (conn == NULL)
		return (jobject) cls;
	n = sjni_pq.getCopyData(conn->pg, &buffer, 0);
	if (n == -1)
		return NULL;
	if (n < 0 || buffer == NULL)
	{
		sjni_throw_conn(env, conn, "reading COPY data");
		return (jobject) cls;
	}
	row = sjni_new_bytes(env, buffer, (size_t) n);
	sjni_pq.freemem(buffer);
	return row == NULL ? (jobject) cls : (jobject) row;
}
```


## 8. Loader

`org.stuntgres.pq.NativeLoader` finds the two native files and loads them: the shim with
`System.load`, the target library through the shim (4.2). It is the only class that
calls `System.load`. Nothing is loaded while a class is initialized: the first
`PqConnection.connect` (and `PqCluster`, `GateCondition`) calls
`NativeLoader.ensureLoaded()` **(measured: after initializing every class of the package
`/proc/self/maps` shows neither file)**.

### 8.1 Properties

| System property | Kind | Meaning |
|---|---|---|
| `stuntgres.native.dir` | consumer contract | Absolute path of a directory that holds `libstuntgres_jni.so` and `libspq.so`. When set, the class path is not searched. |
| `stuntgres.native.cache` | consumer contract | Directory under which files found on the class path are extracted. Default: 8.3. |
| `stuntgres.test.native.shim` | private test seam | Absolute path of the shim file. When set, the two properties above are ignored and the next two are read. |
| `stuntgres.test.native.library` | private test seam | Absolute paths separated by `:`; all but the last are opened first as dependencies, the last is the target library. |
| `stuntgres.test.native.prefix` | private test seam | Symbol prefix, default `SPQ`. The harness sets `PQ` for a real libpq. |

The three `stuntgres.test.*` properties are not part of the consumer contract and are
not documented outside this file. Native mode of the harness uses them too (10.8).

### 8.2 `ensureLoaded()`

1. If `PqLibrary.isLoaded()`, return without consulting properties. Otherwise reserve
   this class's flight under its own short metadata monitor. Predicate-loop waiting
   releases that monitor; remember interruptions and restore status outside monitors
   on every exit. Same-thread reentry refuses outside the monitor without clearing
   the outer reservation. This defensive refusal does not support constructor,
   audit or IFUNC admission reentry.
2. Outside every binding-owned monitor, recheck `PqLibrary.isLoaded()`, then run
   `platform()`: Linux (case-insensitive prefix), amd64/x86_64 or aarch64/arm64 only;
   reject a mapped ld-musl-/libc.musl- file. Unreadable maps count as glibc. Preserve
   the exact UNSUPPORTED_PLATFORM texts in the complete file below.
3. Choose files outside the monitor, retaining the 8.1 property precedence and
   exact diagnostics: private test seam, otherwise absolute complete native.dir,
   otherwise the unchanged NativeExtractor stub (11.2; extraction belongs to 03B).
4. If the shim has not been loaded, run `loadShim(shim)` unlocked. Its two
   `System.load` sites remain the only production loading route: first the selected
   file, then only on the existing another-classloader diagnostic a temporary copy.
   Commit `shimLoaded` in a short metadata section immediately after success,
   independently of the target outcome. Never forget a successfully loaded shim.
5. Call `PqLibrary.load(dependencies, library, prefix)` unlocked. Its existing
   throwable passes through unchanged. Finally release only this invocation's
   reservation and notify waiters under the monitor; restore any remembered
   interruption after leaving it, including return and failure paths.

Every LOAD_FAILED text raised by the loader itself starts with `cannot load the
stuntgres native libraries: `. A failed target attempt permits another call using
current properties, but a previously successful shim load stays remembered. No
loading occurs during class initialization. Logical flights serialize work; no
binding-owned physical monitor spans platform/property/file/extraction work,
System.load, target loading, checked observations or exception construction.

The complete file `NativeLoader.java` (PQ-03A):

```java
package org.stuntgres.pq;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.nio.file.StandardCopyOption;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Locale;

/**
 * Finds and loads the two native files: the shim {@code libstuntgres_jni.so} and the
 * target library {@code libspq.so}. The only class that calls {@code System.load}.
 * Nothing is loaded while a class is initialized: the first connection attempt calls
 * {@link #ensureLoaded()}.
 */
public final class NativeLoader {
    /** System property: a directory that holds both native files. */
    public static final String DIR_PROPERTY = "stuntgres.native.dir";
    /** System property: the directory extracted native files are kept in. */
    public static final String CACHE_PROPERTY = "stuntgres.native.cache";

    /** File name of the shim. */
    static final String SHIM_NAME = "libstuntgres_jni.so";
    /** File name of the target library. */
    static final String LIBRARY_NAME = "libspq.so";
    /** Resource that lists the checksums of the native files of one platform. */
    static final String INDEX_NAME = "natives.sha256";

    // Test seam, not part of the consumer contract.
    static final String TEST_SHIM_PROPERTY = "stuntgres.test.native.shim";
    static final String TEST_LIBRARY_PROPERTY = "stuntgres.test.native.library";
    static final String TEST_PREFIX_PROPERTY = "stuntgres.test.native.prefix";

    private static final Object LOCK = new Object();
    private static boolean shimLoaded;
    private static Thread flightOwner;

    private NativeLoader() {
    }

    /**
     * Loads the native files unless they are loaded already.
     *
     * @throws PqException kind UNSUPPORTED_PLATFORM or LOAD_FAILED
     */
    public static void ensureLoaded() throws PqException {
        if (PqLibrary.isLoaded()) {
            return;
        }
        Thread current = Thread.currentThread();
        boolean interrupted = false;
        boolean ownsFlight = false;
        boolean reentry = false;
        try {
            synchronized (LOCK) {
                while (flightOwner != null) {
                    if (flightOwner == current) {
                        reentry = true;
                        break;
                    }
                    try {
                        LOCK.wait();
                    } catch (InterruptedException e) {
                        interrupted = true;
                    }
                }
                if (!reentry) {
                    flightOwner = current;
                    ownsFlight = true;
                }
            }
            if (reentry) {
                throw failed("recursive native library loading");
            }
            if (PqLibrary.isLoaded()) {
                return;
            }
            String arch = platform();
            String testShim = System.getProperty(TEST_SHIM_PROPERTY);
            String dir = System.getProperty(DIR_PROPERTY);
            Path shim;
            List<String> libraries;
            String prefix = "SPQ";
            if (testShim != null) {
                String list = System.getProperty(TEST_LIBRARY_PROPERTY, "");
                if (list.isEmpty()) {
                    throw failed(TEST_LIBRARY_PROPERTY + " is not set");
                }
                shim = Paths.get(testShim);
                libraries = Arrays.asList(list.split(":"));
                prefix = System.getProperty(TEST_PREFIX_PROPERTY, "SPQ");
            } else if (dir != null) {
                Path base = Paths.get(dir);
                if (!base.isAbsolute()) {
                    throw failed(DIR_PROPERTY + "=" + dir + ": the path is not absolute");
                }
                shim = base.resolve(SHIM_NAME);
                Path library = base.resolve(LIBRARY_NAME);
                for (Path file : new Path[] {shim, library}) {
                    if (!Files.isRegularFile(file)) {
                        throw failed(DIR_PROPERTY + "=" + dir + ": " + file.getFileName()
                            + " not found");
                    }
                }
                libraries = Collections.singletonList(library.toString());
            } else {
                Path base = NativeExtractor.extract(arch);
                shim = base.resolve(SHIM_NAME);
                libraries = Collections.singletonList(base.resolve(LIBRARY_NAME).toString());
            }
            if (!shimLoaded) {
                loadShim(shim);
                synchronized (LOCK) {
                    shimLoaded = true;
                }
            }
            int last = libraries.size() - 1;
            PqLibrary.load(libraries.subList(0, last), libraries.get(last), prefix);
        } finally {
            if (ownsFlight) {
                synchronized (LOCK) {
                    flightOwner = null;
                    LOCK.notifyAll();
                }
            }
            if (interrupted) {
                current.interrupt();
            }
        }
    }

    static PqException failed(String reason) {
        return new PqException(PqException.LOAD_FAILED,
            "cannot load the stuntgres native libraries: " + reason);
    }

    /**
     * Checks the platform.
     *
     * @return the architecture name used in resource paths: x86_64 or aarch64
     */
    static String platform() throws PqException {
        String os = System.getProperty("os.name", "");
        String cpu = System.getProperty("os.arch", "");
        String arch = null;
        if (cpu.equals("amd64") || cpu.equals("x86_64")) {
            arch = "x86_64";
        } else if (cpu.equals("aarch64") || cpu.equals("arm64")) {
            arch = "aarch64";
        }
        if (!os.toLowerCase(Locale.ROOT).startsWith("linux") || arch == null) {
            throw new PqException(PqException.UNSUPPORTED_PLATFORM,
                "stuntgres supports Linux with glibc on x86_64 and aarch64 only; this JVM"
                    + " runs on " + os + " " + cpu);
        }
        if (usesMusl(Paths.get("/proc/self/maps"))) {
            throw new PqException(PqException.UNSUPPORTED_PLATFORM,
                "stuntgres supports Linux with glibc on x86_64 and aarch64 only; this JVM"
                    + " runs on musl libc");
        }
        return arch;
    }

    /** True when the memory map of the process shows the musl C library. */
    static boolean usesMusl(Path maps) {
        try {
            for (String line : Files.readAllLines(maps, StandardCharsets.ISO_8859_1)) {
                int slash = line.lastIndexOf('/');
                String file = slash < 0 ? "" : line.substring(slash + 1);
                if (file.startsWith("ld-musl-") || file.startsWith("libc.musl-")) {
                    return true;
                }
            }
        } catch (IOException e) {
            return false;
        }
        return false;
    }

    /**
     * Calls System.load for the shim. A second class loader of the same JVM cannot
     * load the same file, so it loads a private copy and deletes it at once.
     */
    private static void loadShim(Path shim) throws PqException {
        try {
            System.load(shim.toString());
        } catch (UnsatisfiedLinkError e) {
            String message = String.valueOf(e.getMessage());
            if (!message.contains("already loaded in another classloader")) {
                throw new PqException(PqException.LOAD_FAILED,
                    "cannot load the stuntgres native libraries: " + message, e);
            }
            Path copy = null;
            try {
                copy = Files.createTempFile("stuntgres-jni-", ".so");
                Files.copy(shim, copy, StandardCopyOption.REPLACE_EXISTING);
                System.load(copy.toString());
            } catch (IOException | UnsatisfiedLinkError e2) {
                throw new PqException(PqException.LOAD_FAILED,
                    "cannot load the stuntgres native libraries: " + e2.getMessage(), e2);
            } finally {
                if (copy != null) {
                    try {
                        Files.deleteIfExists(copy);
                    } catch (IOException ignored) {
                        // The copy stays in the temporary directory.
                    }
                }
            }
        }
    }
}
```

### 8.3 Extraction from the class path (`NativeExtractor`, PQ-03B)

A jar that carries native files has them under `META-INF/native/linux-<arch>/`
(`<arch>` is `x86_64` or `aarch64`): `libstuntgres_jni.so`, `libspq.so` and
`natives.sha256`, the output of `sha256sum` for the two files (64 hexadecimal digits,
two spaces or a space and `*`, the file name; one line per file). `make jar` writes the
directory (3.2). In this foundation no jar contains a real `libspq.so`; the tests use
the stand-in of 10.9, and JDBC-DESIGN-FEATURES builds the real jar.

`extract(arch)`:

1. Read `/META-INF/native/linux-<arch>/natives.sha256` with
   `NativeExtractor.class.getResourceAsStream`. Absent: LOAD_FAILED `... no native files
   for linux-<arch> on the class path (META-INF/native/linux-<arch>/natives.sha256) and
   stuntgres.native.dir is not set`. A file name it does not list: `... natives.sha256
   does not list <name>`.
2. Choose the base directory, the first of these that can be created (mode `rwx------`)
   and is a private, writable directory of this user (owner equal to `user.name`, no
   write permission for group or others):
   `stuntgres.native.cache` when set (then only that); else `$XDG_CACHE_HOME/stuntgres-jdbc`
   when the variable is an absolute path; `${user.home}/.cache/stuntgres-jdbc`;
   `${java.io.tmpdir}/stuntgres-jdbc-${user.name}`. None: LOAD_FAILED `... no directory
   to extract them to (<last reason>); set stuntgres.native.cache or
   stuntgres.native.dir`.
3. The directory of this version is `<base>/<first 32 hexadecimal digits of the SHA-256
   of the bytes of natives.sha256>`: a name derived from the content of both files.
4. Reuse each existing regular final file without opening its resource, changing its
   permissions or replacing its inode. For each missing final, create a same-directory
   temporary and immediately register it in one two-slot `AutoCloseable` owner. Stage
   the resource once with a bounded 64KiB buffer, computing SHA-256 from those same
   bytes. A mismatch: LOAD_FAILED `... META-INF/native/linux-<arch>/<name> does not match
   its checksum`. Compare inside the stream try-with-resources body, close the streams,
   then set the temporary's mode `r-x------`. Only after **all** needed resources pass
   these steps, publish each staged file using `Files.createLink` under its final name.
   This never replaces a file; losing `FileAlreadyExistsException` to another thread
   or JVM is success and preserves that peer's inode. On every exit the owner attempts
   deletion of both owned temporaries, even if the first deletion fails. Keep the first
   cleanup failure and suppress later ones; try-with-resources preserves a body failure
   as primary. IOException translation retains the cause and its suppressed failures.
5. Set the directory's modification time to now. When the directory was created by this
   call, remove sibling directories whose modification time is older than 30 days (their
   files first); errors while removing are ignored.
6. Return the directory.

Why a link and never a replace: all class loaders of one JVM must open the same inode of
`libspq.so`, otherwise the process would hold two copies of the engine (4.2 step 5
would refuse the second).

Checksum rejection of any resource this invocation needs to extract occurs before
it publishes any new final native name. With ordinary successful filesystem cleanup,
no owned temporary remains. Already cached files and concurrent peer publications
are not this invocation's new publication and are never removed or replaced.
Deletion errors remain observable, with every owned path attempted; the OS cannot
be required to delete a path it refuses to delete. This is not two-file atomicity
for unrelated link, timestamp or other OS failures after validation: finals already
linked remain intact. The timing table below is historical, not a measurement of
the revised staging algorithm.

Measured **(experiments 2 and 8)**:

| Case | Observation |
|---|---|
| a 94.7 MB library (39.8 MB in the jar) and the shim, cache absent | first JVM 0.43 s in total (start, extraction, checksum, `dlopen`); the directory has mode `rwx------`, the files `r-x------` |
| the same, cache filled | 0.06 s; the files are not rewritten (same inode) |
| eight JVMs extracting into an empty cache at once | all load; the directory holds exactly the two files afterwards |
| a resource whose bytes do not match the list | LOAD_FAILED with the checksum text; nothing is published |
| a cache directory that exists with group write permission | refused: `<dir> is not a private directory of this user` |
| the jar of `make jar` alone on the class path | both files extracted and loaded |
| two class loaders | section 4.2 |
| `-Dos.name="Mac OS X" -Dos.arch=aarch64`; `-Dos.arch=riscv64` | UNSUPPORTED_PLATFORM with the texts of 8.2 |

Not measured: a JVM on musl (none is installed; the detection is tested on a made-up
memory map), `aarch64`, a file system without POSIX permissions, a temporary directory
mounted `noexec` (then the private copy of step 4 of 8.2 cannot be loaded and the second
class loader gets LOAD_FAILED with the JVM's message).

The stub of PQ-03A is in 11.2. The complete final file `NativeExtractor.java`:

```java
package org.stuntgres.pq;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.DirectoryStream;
import java.nio.file.FileAlreadyExistsException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.nio.file.attribute.FileTime;
import java.nio.file.attribute.PosixFilePermission;
import java.nio.file.attribute.PosixFilePermissions;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.TimeUnit;

/**
 * Copies the native files of the class path (META-INF/native/linux-ARCH/) to a
 * private directory named after their checksums, once per version.
 */
final class NativeExtractor {
    private static final long STALE_MILLIS = TimeUnit.DAYS.toMillis(30);

    private NativeExtractor() {
    }

    /** Reads the checksum list: file name to lower-case hexadecimal SHA-256. */
    static Map<String, String> readIndex(InputStream in) throws IOException {
        Map<String, String> sums = new HashMap<>();
        String text = new String(in.readAllBytes(), StandardCharsets.US_ASCII);
        for (String line : text.split("\n")) {
            int space = line.indexOf(' ');
            if (space == 64) {
                sums.put(line.substring(space).trim().replace("*", ""), line.substring(0, 64));
            }
        }
        return sums;
    }

    /** The directory extracted files live in: user-private, created when missing. */
    static Path cacheBase() throws PqException {
        List<Path> candidates = new ArrayList<>();
        String explicit = System.getProperty(NativeLoader.CACHE_PROPERTY);
        if (explicit != null) {
            candidates.add(Paths.get(explicit));
        } else {
            String xdg = System.getenv("XDG_CACHE_HOME");
            if (xdg != null && xdg.startsWith("/")) {
                candidates.add(Paths.get(xdg, "stuntgres-jdbc"));
            }
            candidates.add(Paths.get(System.getProperty("user.home", "/"), ".cache",
                "stuntgres-jdbc"));
            candidates.add(Paths.get(System.getProperty("java.io.tmpdir", "/tmp"),
                "stuntgres-jdbc-" + System.getProperty("user.name", "user")));
        }
        String reason = "";
        for (Path dir : candidates) {
            try {
                Files.createDirectories(dir,
                    PosixFilePermissions.asFileAttribute(
                        PosixFilePermissions.fromString("rwx------")));
                Set<PosixFilePermission> perms = Files.getPosixFilePermissions(dir);
                if (perms.contains(PosixFilePermission.GROUP_WRITE)
                        || perms.contains(PosixFilePermission.OTHERS_WRITE)
                        || !Files.getOwner(dir).getName().equals(
                            System.getProperty("user.name"))) {
                    reason = dir + " is not a private directory of this user";
                    continue;
                }
                if (Files.isWritable(dir)) {
                    return dir;
                }
                reason = dir + " is not writable";
            } catch (IOException | UnsupportedOperationException e) {
                reason = dir + ": " + e;
            }
        }
        throw NativeLoader.failed("no directory to extract them to (" + reason + "); set "
            + NativeLoader.CACHE_PROPERTY + " or " + NativeLoader.DIR_PROPERTY);
    }

    /** Extracts the native files of the class path and returns their directory. */
    static Path extract(String arch) throws PqException {
        String prefix = "/META-INF/native/linux-" + arch + "/";
        Map<String, String> sums;
        byte[] index;
        try (InputStream in =
                NativeExtractor.class.getResourceAsStream(prefix + NativeLoader.INDEX_NAME)) {
            if (in == null) {
                throw NativeLoader.failed("no native files for linux-" + arch
                    + " on the class path (META-INF/native/linux-" + arch + "/"
                    + NativeLoader.INDEX_NAME + ") and " + NativeLoader.DIR_PROPERTY
                    + " is not set");
            }
            index = in.readAllBytes();
            sums = readIndex(new ByteArrayInputStream(index));
        } catch (IOException e) {
            PqException failure = NativeLoader.failed("reading " + NativeLoader.INDEX_NAME
                + ": " + e.getMessage());
            failure.initCause(e);
            throw failure;
        }
        String[] names = {NativeLoader.SHIM_NAME, NativeLoader.LIBRARY_NAME};
        for (String name : names) {
            if (!sums.containsKey(name)) {
                throw NativeLoader.failed(NativeLoader.INDEX_NAME + " does not list " + name);
            }
        }
        Path base = cacheBase();
        Path dir = base.resolve(hex(sha256().digest(index)).substring(0, 32));
        try {
            boolean fresh = !Files.isDirectory(dir);
            Files.createDirectories(dir);
            try (TemporaryFiles staged = new TemporaryFiles()) {
                for (int i = 0; i < names.length; i++) {
                    if (!Files.isRegularFile(dir.resolve(names[i]))) {
                        staged.paths[i] = Files.createTempFile(dir, names[i], ".tmp");
                        extractFile(prefix + names[i], staged.paths[i], sums.get(names[i]));
                    }
                }
                for (int i = 0; i < names.length; i++) {
                    if (staged.paths[i] != null) {
                        try {
                            Files.createLink(dir.resolve(names[i]), staged.paths[i]);
                        } catch (FileAlreadyExistsException e) {
                            // A peer's final inode wins; never replace or roll it back.
                        }
                    }
                }
            }
            Files.setLastModifiedTime(dir, FileTime.fromMillis(System.currentTimeMillis()));
            if (fresh) {
                sweep(base, dir);
            }
        } catch (IOException e) {
            PqException failure = NativeLoader.failed("extracting to " + dir + ": " + e);
            failure.initCause(e);
            throw failure;
        }
        return dir;
    }

    /** Stages and validates one resource in an already-owned temporary; never publishes. */
    private static void extractFile(String resource, Path tmp, String sum)
            throws IOException, PqException {
        MessageDigest digest = sha256();
        try (InputStream in = NativeExtractor.class.getResourceAsStream(resource);
                OutputStream out = Files.newOutputStream(tmp)) {
            if (in == null) {
                throw NativeLoader.failed(resource.substring(1)
                    + " is not on the class path");
            }
            byte[] buffer = new byte[1 << 16];
            for (int n = in.read(buffer); n > 0; n = in.read(buffer)) {
                digest.update(buffer, 0, n);
                out.write(buffer, 0, n);
            }
            if (!hex(digest.digest()).equals(sum)) {
                throw NativeLoader.failed(resource.substring(1)
                    + " does not match its checksum");
            }
        }
        Files.setPosixFilePermissions(tmp, PosixFilePermissions.fromString("r-x------"));
    }

    /** Owns at most the shim and target temporaries, in that order. */
    private static final class TemporaryFiles implements AutoCloseable {
        private final Path[] paths = new Path[2];

        /** Deletes every owned temporary, preserving the first cleanup failure. */
        @Override
        public void close() throws IOException {
            Throwable first = null;
            for (Path path : paths) {
                if (path != null) {
                    try {
                        Files.deleteIfExists(path);
                    } catch (IOException | RuntimeException | Error e) {
                        if (first == null) {
                            first = e;
                        } else {
                            first.addSuppressed(e);
                        }
                    }
                }
            }
            if (first instanceof IOException) {
                throw (IOException) first;
            }
            if (first instanceof RuntimeException) {
                throw (RuntimeException) first;
            }
            if (first != null) {
                throw (Error) first;
            }
        }
    }

    /** Removes directories of other versions that nobody used for 30 days. */
    private static void sweep(Path base, Path keep) {
        long limit = System.currentTimeMillis() - STALE_MILLIS;
        try (DirectoryStream<Path> entries = Files.newDirectoryStream(base)) {
            for (Path entry : entries) {
                if (entry.equals(keep) || !Files.isDirectory(entry)
                        || Files.getLastModifiedTime(entry).toMillis() > limit) {
                    continue;
                }
                try (DirectoryStream<Path> files = Files.newDirectoryStream(entry)) {
                    for (Path file : files) {
                        Files.deleteIfExists(file);
                    }
                }
                Files.deleteIfExists(entry);
            }
        } catch (IOException e) {
            // Old directories stay; nothing depends on their removal.
        }
    }

    private static MessageDigest sha256() {
        try {
            return MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    private static String hex(byte[] bytes) {
        StringBuilder text = new StringBuilder(bytes.length * 2);
        for (byte b : bytes) {
            text.append(Character.forDigit((b >> 4) & 15, 16));
            text.append(Character.forDigit(b & 15, 16));
        }
        return text.toString();
    }
}
```


## 9. `org.stuntgres.pq`

The Java face of the shim and the only package that declares native methods. Nothing
outside it knows which library is loaded except through `PqLibrary.hasFeature`. It is
not consumer API: the JDBC classes are built on it.

### 9.1 Conventions

- **Complete files.** Every class of the package is given below as its complete file;
  an implementation part writes exactly that file. The tables in front of the files
  summarize names and behavior.
- **One thread at a time.** The methods of a connection take no lock. The caller (the
  JDBC connection, plan B10) guarantees that at most one thread is inside a method of
  one `PqConnection`. The one exception is `PqCancel.cancel()`, on its own object, which
  may run while another thread is inside a call of the connection.
- **Handles.** A native handle is a `long` held in an `AtomicLong` by a small state
  object, which is also the release action. `close()` runs the action; the action swaps
  the handle to 0 and frees it only when it was not 0, so closing twice, closing after
  the collector did, and the collector after `close()` each free exactly once.
- **Reachability.** Every method that passes a handle to a native method has the shape

  ```java
  try {
      return nativeMethod0(handle(), ...);
  } finally {
      Reference.reachabilityFence(this);
  }
  ```

  Without the fence the JVM may treat the object as unreachable while the native call
  runs (its last use is the read of the handle) and let the cleaner free the handle
  under the call. With it the object is strongly reachable until the call has returned.
  **(measured: a statement on a connection that nothing else referred to completed
  while another thread forced more than 20 collections.)**
- **Text.** Strings cross the boundary as UTF-8 `byte[]`. `PqText.cstring` encodes: a
  U+0000 raises BAD_ARGUMENT `<what> contains a NUL character` (the library would cut
  the text there); an unpaired surrogate becomes `?`, which is what pgjdbc sends
  **(measured)**. `PqText.decode` decodes: a malformed sequence becomes U+FFFD; raw
  bytes stay available through `PqResult.bytes`. Bytes that are not UTF-8 only arrive
  when the client encoding was changed **(measured with `LATIN1`: `e9` decodes to
  U+FFFD)**; the JDBC layer keeps `client_encoding` at `UTF8` (plan B5).
- **Messages.** Library messages end with a line feed; Java strips trailing line feeds
  (`PqText.trimNewlines`) before putting them into an exception or returning them.
- **Javadoc and style** as rule R6 of the implementation parts requires; the files below
  comply (lines of at most 100 columns, Javadoc on public types and methods).
- **Lint.** The sources compile with `-Xlint:all -Werror` on JDK 17 and 21. A trap
  **(measured)**: calling `close()` explicitly on a variable of a try-with-resources
  statement is a warning (`[try] explicit call to close() on an auto-closeable
  resource`); tests of idempotent close use a plain variable.

### 9.2 Constants (PQ-01A)

Constants are `public static final int` fields marked `@Native`, so that `javac -h`
writes them into a header and `sjni_check.c` can compare them with the shim's values.

| Class | Constants |
|---|---|
| `ConnStatus` | `OK` 0, `BAD` 1; `name(int)` → `CONNECTION_OK`, `CONNECTION_BAD`, `CONNECTION_<n>` |
| `ExecStatus` | `EMPTY_QUERY` 0, `COMMAND_OK` 1, `TUPLES_OK` 2, `COPY_OUT` 3, `COPY_IN` 4, `BAD_RESPONSE` 5, `NONFATAL_ERROR` 6, `FATAL_ERROR` 7, `COPY_BOTH` 8, `SINGLE_TUPLE` 9, `PIPELINE_SYNC` 10, `PIPELINE_ABORTED` 11, `TUPLES_CHUNK` 12; `name(int)` → `PGRES_EMPTY_QUERY` ... (the strings `resStatus` returns), `PGRES_<n>` for other values |
| `TransactionStatus` | `IDLE` 0, `ACTIVE` 1, `INTRANS` 2, `INERROR` 3, `UNKNOWN` 4; `name(int)` → `PQTRANS_IDLE` ... |
| `DiagField` | `SEVERITY` 'S', `SEVERITY_NONLOCALIZED` 'V', `SQLSTATE` 'C', `MESSAGE_PRIMARY` 'M', `MESSAGE_DETAIL` 'D', `MESSAGE_HINT` 'H', `STATEMENT_POSITION` 'P', `INTERNAL_POSITION` 'p', `INTERNAL_QUERY` 'q', `CONTEXT` 'W', `SCHEMA_NAME` 's', `TABLE_NAME` 't', `COLUMN_NAME` 'c', `DATATYPE_NAME` 'd', `CONSTRAINT_NAME` 'n', `SOURCE_FILE` 'F', `SOURCE_LINE` 'L', `SOURCE_FUNCTION` 'R' |
| `Feature` | `CLOSE_PREPARED` 0, `CLOSE_PORTAL` 1, `SOCKET_POLL` 2, `CURRENT_TIME_USEC` 3, `CHUNKED_ROWS` 4, `EXT_VERSION` 5, `EXT_CLUSTER_DROP` 6, `EXT_RESET` 7, `EXT_DUMP` 8, `EXT_RESTORE` 9, `EXT_BIND_PORTAL` 10, `EXT_EXECUTE_PORTAL` 11, `EXT_RESULT_SUSPENDED` 12, `COUNT` 13; `name(int)` → the member name of 4.3 (`closePrepared`, ..., `Xrestore`, `XbindPortal`, `XexecutePortal`, `XresultSuspended`) |

The values are those of CABI 2.2 and 2.3. The complete files:

```java
package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Connection status values of the library ({@code SPQConnStatusType}). */
public final class ConnStatus {
    /** The connection is usable. */
    @Native public static final int OK = 0;
    /** The connection attempt failed or the connection was lost. */
    @Native public static final int BAD = 1;

    private ConnStatus() {
    }

    /**
     * Returns the libpq name of a status value.
     *
     * @param status a status value
     * @return {@code "CONNECTION_OK"}, {@code "CONNECTION_BAD"} or {@code "CONNECTION_<n>"}
     */
    public static String name(int status) {
        switch (status) {
            case OK:
                return "CONNECTION_OK";
            case BAD:
                return "CONNECTION_BAD";
            default:
                return "CONNECTION_" + status;
        }
    }
}
```

```java
package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Result status values of the library ({@code SPQExecStatusType}). */
public final class ExecStatus {
    /** The statement string was empty. */
    @Native public static final int EMPTY_QUERY = 0;
    /** A command that returns no rows completed. */
    @Native public static final int COMMAND_OK = 1;
    /** A command that returns rows completed. */
    @Native public static final int TUPLES_OK = 2;
    /** Copy out of the server has started. */
    @Native public static final int COPY_OUT = 3;
    /** Copy into the server has started. */
    @Native public static final int COPY_IN = 4;
    /** The server's response was not understood. */
    @Native public static final int BAD_RESPONSE = 5;
    /** A notice or warning. */
    @Native public static final int NONFATAL_ERROR = 6;
    /** The command failed. */
    @Native public static final int FATAL_ERROR = 7;
    /** Copy in both directions has started. */
    @Native public static final int COPY_BOTH = 8;
    /** One row of a result fetched in single-row mode. */
    @Native public static final int SINGLE_TUPLE = 9;
    /** Pipeline synchronization point. */
    @Native public static final int PIPELINE_SYNC = 10;
    /** A command skipped because the pipeline was aborted. */
    @Native public static final int PIPELINE_ABORTED = 11;
    /** A chunk of rows of a result fetched in chunked mode. */
    @Native public static final int TUPLES_CHUNK = 12;

    private static final String[] NAMES = {
        "PGRES_EMPTY_QUERY", "PGRES_COMMAND_OK", "PGRES_TUPLES_OK", "PGRES_COPY_OUT",
        "PGRES_COPY_IN", "PGRES_BAD_RESPONSE", "PGRES_NONFATAL_ERROR", "PGRES_FATAL_ERROR",
        "PGRES_COPY_BOTH", "PGRES_SINGLE_TUPLE", "PGRES_PIPELINE_SYNC",
        "PGRES_PIPELINE_ABORTED", "PGRES_TUPLES_CHUNK",
    };

    private ExecStatus() {
    }

    /**
     * Returns the libpq name of a status value.
     *
     * @param status a status value
     * @return for example {@code "PGRES_TUPLES_OK"}; {@code "PGRES_<n>"} for an unknown value
     */
    public static String name(int status) {
        return status >= 0 && status < NAMES.length ? NAMES[status] : "PGRES_" + status;
    }
}
```

```java
package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Transaction status values of the library ({@code SPGTransactionStatusType}). */
public final class TransactionStatus {
    /** Idle, not in a transaction block. */
    @Native public static final int IDLE = 0;
    /** A command is in progress. */
    @Native public static final int ACTIVE = 1;
    /** Idle, in a transaction block. */
    @Native public static final int INTRANS = 2;
    /** Idle, in a failed transaction block. */
    @Native public static final int INERROR = 3;
    /** The connection is bad. */
    @Native public static final int UNKNOWN = 4;

    private static final String[] NAMES = {
        "PQTRANS_IDLE", "PQTRANS_ACTIVE", "PQTRANS_INTRANS", "PQTRANS_INERROR", "PQTRANS_UNKNOWN",
    };

    private TransactionStatus() {
    }

    /**
     * Returns the libpq name of a status value.
     *
     * @param status a status value
     * @return for example {@code "PQTRANS_IDLE"}; {@code "PQTRANS_<n>"} for an unknown value
     */
    public static String name(int status) {
        return status >= 0 && status < NAMES.length ? NAMES[status] : "PQTRANS_" + status;
    }
}
```

```java
package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Error and notice field codes ({@code SPG_DIAG_*}). */
public final class DiagField {
    /** Severity, possibly localized. */
    @Native public static final int SEVERITY = 'S';
    /** Severity, never localized. */
    @Native public static final int SEVERITY_NONLOCALIZED = 'V';
    /** SQLSTATE code. */
    @Native public static final int SQLSTATE = 'C';
    /** Primary message. */
    @Native public static final int MESSAGE_PRIMARY = 'M';
    /** Detail message. */
    @Native public static final int MESSAGE_DETAIL = 'D';
    /** Hint. */
    @Native public static final int MESSAGE_HINT = 'H';
    /** Error position in the statement, counted in characters from 1. */
    @Native public static final int STATEMENT_POSITION = 'P';
    /** Error position in the internal query. */
    @Native public static final int INTERNAL_POSITION = 'p';
    /** Text of the internal query. */
    @Native public static final int INTERNAL_QUERY = 'q';
    /** Context lines. */
    @Native public static final int CONTEXT = 'W';
    /** Schema name. */
    @Native public static final int SCHEMA_NAME = 's';
    /** Table name. */
    @Native public static final int TABLE_NAME = 't';
    /** Column name. */
    @Native public static final int COLUMN_NAME = 'c';
    /** Data type name. */
    @Native public static final int DATATYPE_NAME = 'd';
    /** Constraint name. */
    @Native public static final int CONSTRAINT_NAME = 'n';
    /** Source file of the server. */
    @Native public static final int SOURCE_FILE = 'F';
    /** Source line of the server. */
    @Native public static final int SOURCE_LINE = 'L';
    /** Source function of the server. */
    @Native public static final int SOURCE_FUNCTION = 'R';

    private DiagField() {
    }
}
```

```java
package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Optional functions of the loaded library; see {@link PqLibrary#hasFeature(int)}. */
public final class Feature {
    /** {@code closePrepared}. */
    @Native public static final int CLOSE_PREPARED = 0;
    /** {@code closePortal}. */
    @Native public static final int CLOSE_PORTAL = 1;
    /** {@code socketPoll}. */
    @Native public static final int SOCKET_POLL = 2;
    /** {@code getCurrentTimeUSec}. */
    @Native public static final int CURRENT_TIME_USEC = 3;
    /** {@code setChunkedRowsMode}. */
    @Native public static final int CHUNKED_ROWS = 4;
    /** {@code SPQXversion}. */
    @Native public static final int EXT_VERSION = 5;
    /** {@code SPQXclusterDrop}. */
    @Native public static final int EXT_CLUSTER_DROP = 6;
    /** {@code SPQXreset}. */
    @Native public static final int EXT_RESET = 7;
    /** {@code SPQXdump}. */
    @Native public static final int EXT_DUMP = 8;
    /** {@code SPQXrestore}. */
    @Native public static final int EXT_RESTORE = 9;
    /** {@code SPQXbindPortal}. */
    @Native public static final int EXT_BIND_PORTAL = 10;
    /** {@code SPQXexecutePortal}. */
    @Native public static final int EXT_EXECUTE_PORTAL = 11;
    /** {@code SPQXresultSuspended}. */
    @Native public static final int EXT_RESULT_SUSPENDED = 12;
    /** Number of features. */
    @Native public static final int COUNT = 13;

    private static final String[] NAMES = {
        "closePrepared", "closePortal", "socketPoll", "getCurrentTimeUSec",
        "setChunkedRowsMode", "Xversion", "XclusterDrop", "Xreset", "Xdump", "Xrestore",
        "XbindPortal", "XexecutePortal", "XresultSuspended",
    };

    private Feature() {
    }

    /**
     * Returns the function name of a feature without the library prefix.
     *
     * @param feature a constant of this class
     * @return for example {@code "closePrepared"}
     */
    public static String name(int feature) {
        return NAMES[feature];
    }
}
```

### 9.3 Exception, text helpers and value classes (PQ-01B)

`PqException extends Exception` (checked, final): the one exception type of the
boundary. Server errors are not exceptions at this level; they are results with error
fields. It has no SQLSTATE: the JDBC layer maps kinds to SQLSTATE values.

| Kind | Value | Raised when | Message texts |
|---|---|---|---|
| `NOT_LOADED` | 1 | a native method runs before a library is loaded | `the native library is not loaded` |
| `LOAD_FAILED` | 2 | the files cannot be found, loaded or used | 4.2, 8.2, 8.3 |
| `UNSUPPORTED_PLATFORM` | 3 | not Linux, not glibc, not x86_64 or aarch64 | 8.2 |
| `OUT_OF_MEMORY` | 4 | a C allocation failed, or the library returned no connection object | `out of memory in the native shim (<n> bytes)`; `out of memory: the library returned no connection object` |
| `CLOSED` | 5 | a method is called on a closed connection or cancel handle | `the connection is closed`; `the cancel handle is closed` |
| `BAD_ARGUMENT` | 6 | an argument cannot be passed to the library | `<what> contains a NUL character`; `too many parameters: <n> (the limit is 65535)`; `got <n> parameter types for <m> values`; `got <n> parameter formats for <m> values`; `parameter $<i> has format <f> (0 or 1 expected)` |
| `TOO_LARGE` | 7 | a result or value does not fit in a Java array | 6.2; `a value of <n> bytes does not fit in a Java array` |
| `CALL_FAILED` | 8 | a library function reported failure and there is no result | `<what> failed: <library message>`, the `<what>` texts are in 9.5 to 9.7 |
| `CONNECT_FAILED` | 9 | a connection attempt failed | the library's message unchanged, for example `connection to server at "127.0.0.1", port 5432 failed: FATAL:  database "nope" does not exist`; `missing "=" after "this" in connection info string`; `timeout expired` |
| `UNSUPPORTED` | 10 | the loaded library lacks an optional function | `the loaded library does not provide <prefix><member>` |

`<what>` in the NUL text is one of: `the connection string`, `the statement`, `the
statement name`, `the parameter name`, `parameter $<i>`, `the text`, `the identifier`,
`the encoding name`, `the error message`, `the host`, `the port`, `a library path`, `the
library path`.

Kinds 1 to 8 are `@Native` (C raises them); 9 and 10 are raised by Java only. The texts
are this driver's own wording, except the library messages they pass through.

A failed connection attempt carries only the library's text: neither libpq nor libspq
exposes the SQLSTATE of a refused connection through this API. JDBC-DESIGN-CORE decides
how the JDBC layer derives one.

| Class | Members |
|---|---|
| `PqException` | `PqException(int kind, String message)`, `PqException(int kind, String message, Throwable cause)`, package-private `PqException(int kind, byte[] utf8Message)` (called from C), `int kind()` |
| `PqText` (package-private) | `static byte[] cstring(String text, String what) throws PqException`, `static void checkNoNul(byte[] value, String what) throws PqException`, `static String decode(byte[] bytes, int offset, int length)`, `static String field(byte[] packed, int code)`, `static String trimNewlines(String text)` |
| `Conninfo` | `Conninfo()`, `Conninfo add(String keyword, String value)`, `String toString()`: builds `keyword='value'` pairs separated by one space, with `'` and `\` in a value preceded by `\` |
| `PqNotice` | package-private `PqNotice(byte[] fields, byte[] message)`, `String field(int code)`, `String message()`, `String toString()` (the message) |
| `PqNotification` | package-private `PqNotification(int backendPid, byte[] channel, byte[] payload)` (called from C), `int backendPid()`, `String channel()`, `String payload()`, `String toString()` |

The complete files:

```java
package org.stuntgres.pq;

import java.lang.annotation.Native;

/**
 * A failure of the native boundary itself. Errors the server reports for a statement
 * are not exceptions at this level: they are {@link PqResult} objects with error fields.
 */
public final class PqException extends Exception {
    /** No native library is loaded. */
    @Native public static final int NOT_LOADED = 1;
    /** The native library could not be found or loaded. */
    @Native public static final int LOAD_FAILED = 2;
    /** The platform is not supported. */
    @Native public static final int UNSUPPORTED_PLATFORM = 3;
    /** Native memory is exhausted. */
    @Native public static final int OUT_OF_MEMORY = 4;
    /** The connection or handle is closed. */
    @Native public static final int CLOSED = 5;
    /** An argument cannot be passed to the library. */
    @Native public static final int BAD_ARGUMENT = 6;
    /** A value or result does not fit in a Java array. */
    @Native public static final int TOO_LARGE = 7;
    /** A library function reported failure without a result. */
    @Native public static final int CALL_FAILED = 8;
    /** The connection attempt failed. */
    public static final int CONNECT_FAILED = 9;
    /** The loaded library lacks an optional function. */
    public static final int UNSUPPORTED = 10;

    private static final long serialVersionUID = 1L;

    private final int kind;

    /**
     * Creates an exception.
     *
     * @param kind one of the constants of this class
     * @param message the message
     */
    public PqException(int kind, String message) {
        super(message);
        this.kind = kind;
    }

    /**
     * Creates an exception with a cause.
     *
     * @param kind one of the constants of this class
     * @param message the message
     * @param cause the cause
     */
    public PqException(int kind, String message, Throwable cause) {
        super(message, cause);
        this.kind = kind;
    }

    /** Called by the shim: the message arrives as UTF-8 bytes. */
    PqException(int kind, byte[] utf8Message) {
        this(kind, PqText.decode(utf8Message, 0, utf8Message.length));
    }

    /**
     * Returns the kind of failure.
     *
     * @return one of the constants of this class
     */
    public int kind() {
        return kind;
    }
}
```

```java
package org.stuntgres.pq;

import java.nio.charset.StandardCharsets;

/** Text crossing the native boundary: always UTF-8 bytes with a length. */
final class PqText {
    private static final byte[] EMPTY = new byte[0];

    private PqText() {
    }

    /**
     * Encodes text for a library argument that is a C string.
     *
     * @param text the text, not null
     * @param what names the argument in the error message
     * @return the UTF-8 bytes; an unpaired surrogate becomes {@code '?'}
     * @throws PqException kind BAD_ARGUMENT when the text contains U+0000
     */
    static byte[] cstring(String text, String what) throws PqException {
        if (text.indexOf('\0') >= 0) {
            throw new PqException(PqException.BAD_ARGUMENT,
                what + " contains a NUL character");
        }
        return text.isEmpty() ? EMPTY : text.getBytes(StandardCharsets.UTF_8);
    }

    /**
     * Checks a byte value that the library reads as a C string.
     *
     * @param value the bytes, not null
     * @param what names the argument in the error message
     * @throws PqException kind BAD_ARGUMENT when a byte is zero
     */
    static void checkNoNul(byte[] value, String what) throws PqException {
        for (byte b : value) {
            if (b == 0) {
                throw new PqException(PqException.BAD_ARGUMENT,
                    what + " contains a NUL character");
            }
        }
    }

    /**
     * Decodes UTF-8 bytes; a malformed sequence becomes U+FFFD.
     *
     * @param bytes the buffer
     * @param offset first byte
     * @param length number of bytes
     * @return the text
     */
    static String decode(byte[] bytes, int offset, int length) {
        return length == 0 ? "" : new String(bytes, offset, length, StandardCharsets.UTF_8);
    }

    /**
     * Extracts one field from the packed form the shim produces for errors and
     * notices: for every field its code byte, its UTF-8 value and one zero byte.
     *
     * @param packed the packed fields
     * @param code a field code, one of the constants of {@code DiagField}
     * @return the value, or null when the field is absent
     */
    static String field(byte[] packed, int code) {
        int i = 0;
        while (i < packed.length) {
            int end = i + 1;
            while (end < packed.length && packed[end] != 0) {
                end++;
            }
            if (packed[i] == (byte) code) {
                return decode(packed, i + 1, end - i - 1);
            }
            i = end + 1;
        }
        return null;
    }

    /** Removes trailing line feeds, as library messages end with one. */
    static String trimNewlines(String text) {
        int end = text.length();
        while (end > 0 && text.charAt(end - 1) == '\n') {
            end--;
        }
        return text.substring(0, end);
    }
}
```

```java
package org.stuntgres.pq;

/** Builds a libpq connection string of {@code keyword='value'} pairs. */
public final class Conninfo {
    private final StringBuilder text = new StringBuilder();

    /** Creates an empty connection string. */
    public Conninfo() {
    }

    /**
     * Appends a keyword with its value, quoted so that any value is taken literally.
     *
     * @param keyword a libpq keyword, for example {@code "dbname"}
     * @param value the value; may be empty
     * @return this object
     */
    public Conninfo add(String keyword, String value) {
        if (text.length() > 0) {
            text.append(' ');
        }
        text.append(keyword).append("='");
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            if (c == '\'' || c == '\\') {
                text.append('\\');
            }
            text.append(c);
        }
        text.append('\'');
        return this;
    }

    /**
     * Returns the connection string.
     *
     * @return for example {@code host='h' dbname='it\'s'}
     */
    @Override
    public String toString() {
        return text.toString();
    }
}
```

```java
package org.stuntgres.pq;

/** A notice or warning the server sent. Immutable. */
public final class PqNotice {
    private final byte[] fields;
    private final String message;

    /** Built from the packed fields and the formatted message the shim queued. */
    PqNotice(byte[] fields, byte[] message) {
        this.fields = fields;
        this.message = PqText.trimNewlines(PqText.decode(message, 0, message.length));
    }

    /**
     * Returns a field of the notice.
     *
     * @param code a constant of {@link DiagField}
     * @return the value, or null when the field is absent
     */
    public String field(int code) {
        return PqText.field(fields, code);
    }

    /**
     * Returns the notice as the library formats it.
     *
     * @return for example {@code "NOTICE:  hello"}
     */
    public String message() {
        return message;
    }

    @Override
    public String toString() {
        return message;
    }
}
```

```java
package org.stuntgres.pq;

/** A notification delivered by NOTIFY. Immutable. */
public final class PqNotification {
    private final int backendPid;
    private final String channel;
    private final String payload;

    /** Called by the shim (sjni_notify.c). */
    PqNotification(int backendPid, byte[] channel, byte[] payload) {
        this.backendPid = backendPid;
        this.channel = PqText.decode(channel, 0, channel.length);
        this.payload = PqText.decode(payload, 0, payload.length);
    }

    /**
     * Returns the process id of the notifying session.
     *
     * @return the backend pid
     */
    public int backendPid() {
        return backendPid;
    }

    /**
     * Returns the channel name.
     *
     * @return the name
     */
    public String channel() {
        return channel;
    }

    /**
     * Returns the payload.
     *
     * @return the payload; empty when none was given
     */
    public String payload() {
        return payload;
    }

    @Override
    public String toString() {
        return "PqNotification[" + backendPid + ", " + channel + ", " + payload + "]";
    }
}
```

### 9.4 `PqLibrary` (PQ-02C)

| Member | Behavior |
|---|---|
| `static void load(List<String> dependencies, String libraryPath, String symbolPrefix) throws PqException` (package-private) | Reserve a per-class logical flight using the canonical short metadata monitor; encode paths and call `load0` unlocked; on first success read checked `features0()` and `libVersion0()` once unlocked, then commit fields with volatile loaded last. Called by `NativeLoader` after `System.load` of the shim. |
| `public static boolean isLoaded()` | True after a successful `load`. |
| `public static boolean hasFeature(int feature)` | Bit `feature` of the feature mask; false when nothing is loaded. |
| `public static int libVersion()` | What the library's `libVersion` returned (180006 for libpq 18.6 and for libspq); 0 when nothing is loaded. For diagnostics only. |
| `public static String path()`, `public static String prefix()` | Path and prefix of the loaded library, null when nothing is loaded. |
| `static void require(int feature) throws PqException` (package-private) | NOT_LOADED when nothing is loaded; UNSUPPORTED `the loaded library does not provide <prefix><Feature.name(feature)>` when the bit is clear. |

The complete corrected PqLibrary template below owns the package-private observers.
They are plain comparison/return success paths: no boxing, varargs, reflection, lookup,
copy or allocation. JVM pending dispatch precedes Java observation, so these methods
never catch/remap an existing throwable. Residual Java exception construction may
itself fail abruptly (JLS 17 §15.9.4); it must not be caught to return success.
`load` checks boolean completion, then reads checked features/version into locals
before publishing any fields; valid zero features/version is retained. A failed first
load leaves all publication fields absent and permits retry; a failed different-load
attempt preserves an already-loaded state. NativeLoader.shimLoaded can remain true.

The private LOCK is the canonical literal
`org.stuntgres.pq.PqLibrary/process-target-load`, shared across supported classloaders;
flightOwner is per-class, not process state. No encoding/list access, diagnostic
construction, JNI or getter occurs inside its short sections. The reservation spans
unlocked work and both first-success checked observations. Same-thread refusal is
constructed unlocked and does not release the outer owner's flight. Waiting releases
the monitor; remembered interruption is restored outside it on every exit. Finally
clears/notifies on all owner exits, without catching/remapping any throwable. A
rejected later attempt preserves all previously published fields. The native broker,
not this Java monitor, serializes cooperative process admission (4.2).

```java
package org.stuntgres.pq;

import java.nio.charset.StandardCharsets;
import java.util.List;

/**
 * The target library behind the shim: libspq, or a real libpq in tests. One library
 * is loaded per process, by {@link NativeLoader}; this class answers questions about it.
 */
public final class PqLibrary {
    private static final Object LOCK = "org.stuntgres.pq.PqLibrary/process-target-load";
    private static Thread flightOwner;
    private static volatile boolean loaded;
    private static int features;
    private static int libVersion;
    private static String path;
    private static String prefix;

    private PqLibrary() {
    }

    /**
     * Loads the target library through the shim; the shim itself must already be loaded
     * with {@code System.load}. A repeated call with the same path and prefix does nothing.
     *
     * @param dependencies absolute paths of libraries to open first, in order
     * @param libraryPath absolute path of the target library
     * @param symbolPrefix {@code "SPQ"} for libspq, {@code "PQ"} for a real libpq
     * @throws PqException kind LOAD_FAILED with the reason
     */
    static void load(List<String> dependencies, String libraryPath, String symbolPrefix)
            throws PqException {
        Thread current = Thread.currentThread();
        boolean interrupted = false;
        boolean ownsFlight = false;
        boolean reentry = false;
        boolean publish = false;
        try {
            synchronized (LOCK) {
                while (flightOwner != null) {
                    if (flightOwner == current) {
                        reentry = true;
                        break;
                    }
                    try {
                        LOCK.wait();
                    } catch (InterruptedException e) {
                        interrupted = true;
                    }
                }
                if (!reentry) {
                    flightOwner = current;
                    ownsFlight = true;
                    publish = !loaded;
                }
            }
            if (reentry) {
                throw new PqException(PqException.LOAD_FAILED,
                    "cannot load " + libraryPath + ": recursive target library loading");
            }
            byte[][] deps = new byte[dependencies.size()][];
            for (int i = 0; i < deps.length; i++) {
                deps[i] = PqText.cstring(dependencies.get(i), "a library path");
            }
            if (!load0(deps, PqText.cstring(libraryPath, "the library path"),
                    symbolPrefix.getBytes(StandardCharsets.US_ASCII))) {
                throw nativeFailure();
            }
            if (publish) {
                int loadedFeatures = checkedNonnegative(features0());
                int loadedVersion = checkedNonnegative(libVersion0());
                synchronized (LOCK) {
                    features = loadedFeatures;
                    libVersion = loadedVersion;
                    path = libraryPath;
                    prefix = symbolPrefix;
                    loaded = true;
                }
            }
        } finally {
            if (ownsFlight) {
                synchronized (LOCK) {
                    flightOwner = null;
                    LOCK.notifyAll();
                }
            }
            if (interrupted) {
                current.interrupt();
            }
        }
    }

    /**
     * Tells whether the target library is loaded.
     *
     * @return true after a successful load
     */
    public static boolean isLoaded() {
        return loaded;
    }

    /**
     * Tells whether the loaded library has an optional function.
     *
     * @param feature a constant of {@link Feature}
     * @return true when the function exists; false when no library is loaded
     */
    public static boolean hasFeature(int feature) {
        return loaded && (features & (1 << feature)) != 0;
    }

    /**
     * Returns what the library's {@code libVersion} function reports (180006 for
     * libspq and for libpq 18.6). Never decide on features with it; use
     * {@link #hasFeature(int)}.
     *
     * @return the version number, 0 when no library is loaded
     */
    public static int libVersion() {
        return loaded ? libVersion : 0;
    }

    /**
     * Returns the absolute path of the loaded library.
     *
     * @return the path, or null when no library is loaded
     */
    public static String path() {
        return loaded ? path : null;
    }

    /**
     * Returns the symbol prefix of the loaded library.
     *
     * @return {@code "SPQ"} or {@code "PQ"}, or null when no library is loaded
     */
    public static String prefix() {
        return loaded ? prefix : null;
    }

    /**
     * Fails unless the loaded library has an optional function.
     *
     * @param feature a constant of {@link Feature}
     * @throws PqException kind NOT_LOADED or UNSUPPORTED
     */
    static void require(int feature) throws PqException {
        if (!loaded) {
            throw new PqException(PqException.NOT_LOADED, "the native library is not loaded");
        }
        if (!hasFeature(feature)) {
            throw new PqException(PqException.UNSUPPORTED,
                "the loaded library does not provide " + prefix + Feature.name(feature));
        }
    }

    static PqException nativeFailure() {
        return new PqException(PqException.CALL_FAILED,
            "the native shim failed without an exception");
    }

    static <T> T checkedRequired(T value) throws PqException {
        if (value == null) {
            throw nativeFailure();
        }
        return value;
    }

    static Object checkedNullable(Object value, Class<?> failure) throws PqException {
        if (value == failure) {
            throw nativeFailure();
        }
        return value;
    }

    static int checkedNonnegative(int value) throws PqException {
        if (value < 0) {
            throw nativeFailure();
        }
        return value;
    }

    static int checkedCode(int value) throws PqException {
        if (value == -2) {
            throw nativeFailure();
        }
        return value;
    }

    static long checkedHandle(long value) throws PqException {
        if (value == 0) {
            throw nativeFailure();
        }
        return value;
    }

    private static native boolean load0(byte[][] dependencies, byte[] path, byte[] prefix)
        throws PqException;

    private static native int features0() throws PqException;

    private static native int libVersion0() throws PqException;
}
```

### 9.5 The connection: a chain of abstract classes

`PqConnection` is the public, final class. Its methods are declared in a chain of public
abstract classes with package-private constructors, one file and one C file per family,
so that parts that work in parallel never share a file:

```
ConnBase      connect, close, status, error message                 PQ-04A  sjni_conn.c
 └ ConnSession   transaction status, parameters, version, pid       PQ-04B  sjni_session.c
  └ ConnNotices   takeNotices                                       PQ-08   sjni_notice.c
   └ ConnExec      exec, sendQuery, getResult, execAll              PQ-06A  sjni_exec.c
    └ ConnParams    execParams                                      PQ-06B  sjni_params.c
     └ ConnPrepared  prepare, execPrepared, describe, close         PQ-07   sjni_prepared.c
      └ ConnNotify    notifies                                      PQ-10   sjni_notify.c
       └ ConnCopy      putCopyData, putCopyEnd, getCopyData         PQ-11   sjni_copy.c
        └ ConnEscape    escapeLiteral, escapeIdentifier, encoding   PQ-12   sjni_escape.c
         └ PqConnection  connect(conninfo), connect(conninfo, ms)   PQ-04B
```

PQ-04B creates `ConnSession`, `PqConnection` and the seven classes between them as stubs
(11.2: a class with only its constructor); each later part replaces its own stub with
the file below. The order of the chain is fixed by this document and has no meaning
beyond letting a class call the methods above it.

| Method | Behavior | Raises |
|---|---|---|
| `PqConnection.connect(String conninfo)`; `connect(String conninfo, long timeoutMillis)` | `ConnBase.open`: `NativeLoader.ensureLoaded()`; checked nonzero `connect0`; checked status and required message inside the cleanup try/finally; when status is not OK, finish once and raise CONNECT_FAILED with trimmed message. A positive timeout limits polling after `connectStart`, not already-blocking work; 0 or negative means unlimited polling. A valid wait result may be processed after the budget because of poll granularity or scheduling. Expiry or polling failure retires the connection in `connect0`, which attempts CONNECT_FAILED (`timeout expired` or `connection poll failed`) and returns 0. Any failed observation after handoff finishes once; no Java catch/remap, and pending throwable identity is preserved. | CONNECT_FAILED, BAD_ARGUMENT, loader/shim kinds |
| `close()` | Runs the release action (9.1): `finish0` once. Never raises. | |
| `isClosed()` | True after `close()`. | |
| `status()` | `ConnStatus` value. | CLOSED |
| `errorMessage()` | The connection's last message, trailing line feeds removed; empty when none. | CLOSED |
| `transactionStatus()` | `TransactionStatus` value. | CLOSED |
| `parameterStatus(String name)` | Observe ConnSession.class before casting; the reported value or genuine absent null. | CLOSED, BAD_ARGUMENT, CALL_FAILED |
| `serverVersion()`, `backendPid()` | The library's numbers. | CLOSED |
| `takeNotices()` | Observe ConnNotices.class before null-to-empty-list interpretation; queued notices oldest first, each returned once. Failed drain retains current/remainder; already committed prefix stays consumed. | CLOSED, CALL_FAILED |
| `exec(String sql)` | `ResultCopy.exec` checked seam: the last result of the string, or the first error result. | CLOSED, BAD_ARGUMENT, TOO_LARGE, CALL_FAILED `the command failed: ...` |
| `sendQuery(String sql)` | checked nonnegative `sendQuery0`; 0 → CALL_FAILED `sending the statement failed: <errorMessage()>`. | CLOSED, BAD_ARGUMENT, CALL_FAILED |
| `getResult()` | Observe ConnExec.class before casting; next result or genuine completion null, never conversion failure as end. | CLOSED, TOO_LARGE, CALL_FAILED |
| `execAll(String sql)` | `sendQuery`, then `getResult` until null, collecting; **stop rule:** after adding a result whose status is COPY_IN, COPY_OUT or COPY_BOTH return at once (the library would return that result again and again until the copy is done); the caller performs the copy and then calls `getResult()` for the rest. | as the two above |
| `execParams(String sql, int[] paramTypes, byte[][] paramValues, int[] paramFormats)` | `checkParams` (below), `execParams0`. `paramTypes` null: the server decides every type; `paramFormats` null: all text. | CLOSED, BAD_ARGUMENT, TOO_LARGE, CALL_FAILED |
| `ConnParams.checkParams(int[] types, byte[][] values, int[] formats)` (static, package-private) | More than 65535 values; `types` or `formats` not null and of another length than `values`; a format other than 0 or 1; a zero byte in a text-format value: each BAD_ARGUMENT with the texts of 9.3. A null value is SQL NULL, an empty array the empty string. | BAD_ARGUMENT |
| `prepare(String name, String sql, int[] paramTypes)` | `prepare0`; more than 65535 types → BAD_ARGUMENT. | as `exec` |
| `execPrepared(String name, byte[][] paramValues, int[] paramFormats)` | `checkParams(null, values, formats)`, `execPrepared0`. | as `execParams` |
| `describePrepared(String name)` | `describePrepared0`. | as `exec` |
| `closePrepared(String name)` | `PqLibrary.require(Feature.CLOSE_PREPARED)`, `closePrepared0`. | UNSUPPORTED, and as `exec` |
| `notifies(long timeoutMillis)` | Consume and drain with `notifies0` (7.4). If initially empty, zero returns immediately, positive budgets the wait for the first notification, and negative waits without limit. A valid event already returned is processed; clock and syscall granularity also make the budget not a hard method-duration ceiling. Empty means an immediate miss or positive-budget expiry, not unrelated readiness or failure. | CLOSED, CALL_FAILED |
| `putCopyData(byte[] buffer, int offset, int length)` | `Objects.checkFromIndexSize`; nothing is sent for length 0; checkedCode rejects -2 first; a library value other than 1 from `putCopyData0` → CALL_FAILED `sending COPY data failed: <errorMessage()>`. | CLOSED, CALL_FAILED |
| `putCopyEnd(String errorMessage)` | checkedCode rejects -2 first; library value other than 1 → CALL_FAILED `ending COPY failed: <errorMessage()>`. | CLOSED, BAD_ARGUMENT, CALL_FAILED |
| `getCopyData()` | Observe ConnCopy.class before casting; one row or genuine EOF null (7.5). | CLOSED, CALL_FAILED `reading COPY data failed: ...` |
| `escapeLiteral(String text)`, `escapeIdentifier(String text)` | The quoted form as the library returns it (measured values below). | CLOSED, BAD_ARGUMENT, CALL_FAILED `escaping a literal failed: ...` (`escaping an identifier failed: ...`) |
| `clientEncoding()` | `parameterStatus("client_encoding")`. | CLOSED |
| `setClientEncoding(String name)` | checkedCode rejects -2 first; nonzero from the library → CALL_FAILED `setting the client encoding failed: <errorMessage()>`. | CLOSED, BAD_ARGUMENT, CALL_FAILED |

Measured values of the two escape methods (oracle and server mode agree). In Java
source notation: `escapeLiteral("it's a \\ test")` returns `" E'it''s a \\\\ test'"`
(a leading space, then `E`, the quote doubled, the backslash doubled);
`escapeLiteral("")` returns `"''"`; `escapeLiteral("\uD83D\uDE00")` returns the emoji
between single quotes; `escapeIdentifier("a\"b")` returns `"\"a\"\"b\""`.

Every native call below is observed in its disjoint domain before public return,
decode, list construction or library-failure diagnostics. Required arrays/results
use checkedRequired; scalar BAD=1, UNKNOWN=4 and version/PID zero remain legitimate.
If fetching a library diagnostic fails, that failure propagates, not invented text.
The exact residual of 9.4 is additive to the normal kinds listed in this table.
All original public signatures, finally reachability fences, checkParams validation,
the original constructor signatures with their forwarding chain, and the unlocked
single-thread-per-connection chain remain unchanged.

Each factory allocates its receiver before checked `ConnBase.open` returns an OK
handle. On entering the owner constructor the handle is its responsibility. If
construction fails before `State` is complete, finish the raw handle synchronously;
once `State` exists, run that same action so atomic zeroing prevents a competing
release even if registration had already installed the action. This covers state and
atomic allocation through release registration. Rethrow the initiating object unchanged;
do not retry or allocate to record a secondary cleanup failure. On success the existing
action owns the handle, with no early finish or extra allocation. The package-local
overload injects a prebuilt allocation error immediately before `new State` for proof.

The complete corrected files, in chain order:

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.concurrent.atomic.AtomicLong;

/**
 * A connection handle with its life cycle and status accessors. One thread at a time
 * may use a connection; the methods take no lock.
 */
public abstract class ConnBase implements AutoCloseable {
    /** Owns the native handle; shared with the release action, never with the owner. */
    private static final class State implements Runnable {
        private final AtomicLong handle;

        State(long handle) {
            this.handle = new AtomicLong(handle);
        }

        @Override
        public void run() {
            long h = handle.getAndSet(0);
            if (h != 0) {
                finish0(h);
            }
        }
    }

    private final State state;
    private final Runnable release;

    ConnBase(long handle) {
        this(handle, null);
    }

    ConnBase(long handle, OutOfMemoryError stateAllocationFailure) {
        State next = null;
        try {
            if (stateAllocationFailure != null) {
                throw stateAllocationFailure;
            }
            next = new State(handle);
            this.state = next;
            this.release = HandleRelease.register(this, next);
        } catch (Throwable failure) {
            try {
                if (next == null) {
                    finish0(handle);
                } else {
                    next.run();
                }
            } catch (Throwable ignored) {
                // An unexpected cleanup failure must not replace the initiating failure.
            }
            throw failure;
        }
    }

    /**
     * Opens a native connection and returns its handle.
     * A valid wait result may be processed after the polling budget because of poll
     * granularity or scheduling. The budget does not preempt blocking library work.
     *
     * @param conninfo the libpq connection string
     * @param timeoutMillis a positive polling budget in milliseconds after
     *        {@code connectStart}; zero or negative means no polling limit
     * @return the handle of a connection with status OK
     * @throws PqException kind CONNECT_FAILED with the library's message,
     *         {@code "timeout expired"} or {@code "connection poll failed"}; also a
     *         load failure or a shim failure. Pending throwables propagate unchanged,
     *         never remapped by kind.
     */
    static long open(String conninfo, long timeoutMillis) throws PqException {
        NativeLoader.ensureLoaded();
        long handle = PqLibrary.checkedHandle(
            connect0(PqText.cstring(conninfo, "the connection string"),
                Math.max(timeoutMillis, 0)));
        boolean ok = false;
        try {
            if (PqLibrary.checkedNonnegative(status0(handle)) != ConnStatus.OK) {
                byte[] message = PqLibrary.checkedRequired(errorMessage0(handle));
                throw new PqException(PqException.CONNECT_FAILED,
                    PqText.trimNewlines(PqText.decode(message, 0, message.length)));
            }
            ok = true;
            return handle;
        } finally {
            if (!ok) {
                finish0(handle);
            }
        }
    }

    /**
     * Returns the native handle for a call.
     *
     * @return the handle, never 0
     * @throws PqException kind CLOSED after {@link #close()}
     */
    final long handle() throws PqException {
        long h = state.handle.get();
        if (h == 0) {
            throw new PqException(PqException.CLOSED, "the connection is closed");
        }
        return h;
    }

    /**
     * Tells whether {@link #close()} was called.
     *
     * @return true when closed
     */
    public final boolean isClosed() {
        return state.handle.get() == 0;
    }

    /** Ends the session and frees the native connection. Does nothing when already closed. */
    @Override
    public final void close() {
        release.run();
    }

    /**
     * Returns the connection status.
     *
     * @return a constant of {@link ConnStatus}
     * @throws PqException kind CLOSED
     */
    public final int status() throws PqException {
        try {
            return PqLibrary.checkedNonnegative(status0(handle()));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns the message of the most recent failed operation on this connection.
     *
     * @return the message without trailing line feeds; empty when there is none
     * @throws PqException kind CLOSED
     */
    public final String errorMessage() throws PqException {
        try {
            byte[] message = PqLibrary.checkedRequired(errorMessage0(handle()));
            return PqText.trimNewlines(PqText.decode(message, 0, message.length));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native long connect0(byte[] conninfo, long timeoutMillis)
        throws PqException;

    private static native void finish0(long handle);

    private static native int status0(long handle) throws PqException;

    private static native byte[] errorMessage0(long handle) throws PqException;
}
```

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;

/** Facts about the session behind a connection. */
public abstract class ConnSession extends ConnBase {
    ConnSession(long handle) {
        super(handle);
    }

    /**
     * Returns the transaction status.
     *
     * @return a constant of {@link TransactionStatus}
     * @throws PqException kind CLOSED
     */
    public final int transactionStatus() throws PqException {
        try {
            return PqLibrary.checkedNonnegative(transactionStatus0(handle()));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns a parameter the server reports.
     *
     * @param name the parameter name, for example {@code "server_version"}
     * @return the value, or null when the server does not report that parameter
     * @throws PqException kind CLOSED or BAD_ARGUMENT
     */
    public final String parameterStatus(String name) throws PqException {
        try {
            byte[] value = (byte[]) PqLibrary.checkedNullable(
                parameterStatus0(handle(), PqText.cstring(name, "the parameter name")),
                ConnSession.class);
            return value == null ? null : PqText.decode(value, 0, value.length);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns the server version number.
     *
     * @return for example 180006
     * @throws PqException kind CLOSED
     */
    public final int serverVersion() throws PqException {
        try {
            return PqLibrary.checkedNonnegative(serverVersion0(handle()));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns the backend process id of the session.
     *
     * @return the id
     * @throws PqException kind CLOSED
     */
    public final int backendPid() throws PqException {
        try {
            return PqLibrary.checkedNonnegative(backendPid0(handle()));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native int transactionStatus0(long handle) throws PqException;

    private static native Object parameterStatus0(long handle, byte[] name) throws PqException;

    private static native int serverVersion0(long handle) throws PqException;

    private static native int backendPid0(long handle) throws PqException;
}
```

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;

/** Notices the server sent while this connection ran commands. */
public abstract class ConnNotices extends ConnSession {
    ConnNotices(long handle) {
        super(handle);
    }

    /**
     * Removes and returns the notices received since the last call, oldest first.
     * Call it after every command that can produce notices.
     *
     * @return the notices; an empty list when there are none
     * @throws PqException kind CLOSED
     */
    public final List<PqNotice> takeNotices() throws PqException {
        try {
            byte[][] raw = (byte[][]) PqLibrary.checkedNullable(
                drainNotices0(handle()), ConnNotices.class);
            if (raw == null) {
                return Collections.emptyList();
            }
            List<PqNotice> notices = new ArrayList<>(raw.length / 2);
            for (int i = 0; i < raw.length; i += 2) {
                notices.add(new PqNotice(raw[i], raw[i + 1]));
            }
            return notices;
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native Object drainNotices0(long handle) throws PqException;
}
```

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.ArrayList;
import java.util.List;

/** Simple and parameterized execution. */
public abstract class ConnExec extends ConnNotices {
    ConnExec(long handle) {
        super(handle);
    }

    /**
     * Runs a statement string and returns its last result, as {@code PQexec} does.
     *
     * @param sql one or more statements
     * @return the last result, or the first error result
     * @throws PqException kind CLOSED, BAD_ARGUMENT, TOO_LARGE or CALL_FAILED
     */
    public final PqResult exec(String sql) throws PqException {
        try {
            return ResultCopy.exec(handle(), PqText.cstring(sql, "the statement"));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Sends a statement string without waiting for results; collect them with
     * {@link #getResult()} until it returns null.
     *
     * @param sql one or more statements
     * @throws PqException kind CALL_FAILED when the library refuses the command
     */
    public final void sendQuery(String sql) throws PqException {
        try {
            long h = handle();
            if (PqLibrary.checkedNonnegative(
                    sendQuery0(h, PqText.cstring(sql, "the statement"))) == 0) {
                throw new PqException(PqException.CALL_FAILED,
                    "sending the statement failed: " + errorMessage());
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Waits for the next result of the command in progress.
     *
     * @return the result, or null when the command is complete
     * @throws PqException kind CLOSED or TOO_LARGE
     */
    public final PqResult getResult() throws PqException {
        try {
            return (PqResult) PqLibrary.checkedNullable(getResult0(handle()), ConnExec.class);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Runs a statement string and returns every result, one per statement. Collection
     * stops after a result whose status is COPY_IN, COPY_OUT or COPY_BOTH: the caller
     * then performs the copy and calls {@link #getResult()} for the remaining results.
     *
     * @param sql one or more statements
     * @return the results in order; never empty for a non-empty statement string
     * @throws PqException as {@link #sendQuery(String)} and {@link #getResult()}
     */
    public final List<PqResult> execAll(String sql) throws PqException {
        sendQuery(sql);
        List<PqResult> results = new ArrayList<>();
        for (;;) {
            PqResult result = getResult();
            if (result == null) {
                return results;
            }
            results.add(result);
            int status = result.status();
            if (status == ExecStatus.COPY_IN || status == ExecStatus.COPY_OUT
                    || status == ExecStatus.COPY_BOTH) {
                return results;
            }
        }
    }

    private static native int sendQuery0(long handle, byte[] sql) throws PqException;

    private static native Object getResult0(long handle) throws PqException;
}
```

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;

/** Execution of one statement with parameters. */
public abstract class ConnParams extends ConnExec {
    ConnParams(long handle) {
        super(handle);
    }

    /**
     * Runs one statement with parameters. Results arrive in text format.
     *
     * @param sql one statement with {@code $1}, {@code $2}, ... placeholders
     * @param paramTypes the type OID of each parameter (0 lets the server decide), or
     *        null for all zero
     * @param paramValues the bytes of each parameter; a null element is SQL NULL
     * @param paramFormats the format of each parameter (0 text, 1 binary), or null for
     *        all text
     * @return the result
     * @throws PqException kind BAD_ARGUMENT when the arrays differ in length, there are
     *         more than 65535 parameters, a format is neither 0 nor 1 or a text-format
     *         value contains a zero byte
     */
    public final PqResult execParams(String sql, int[] paramTypes, byte[][] paramValues,
            int[] paramFormats) throws PqException {
        try {
            checkParams(paramTypes, paramValues, paramFormats);
            return PqLibrary.checkedRequired(execParams0(handle(),
                PqText.cstring(sql, "the statement"), paramTypes, paramValues, paramFormats));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /** Validates parameter arrays before they cross the boundary. */
    static void checkParams(int[] paramTypes, byte[][] paramValues, int[] paramFormats)
            throws PqException {
        if (paramValues.length > 65535) {
            throw new PqException(PqException.BAD_ARGUMENT,
                "too many parameters: " + paramValues.length + " (the limit is 65535)");
        }
        if (paramTypes != null && paramTypes.length != paramValues.length) {
            throw new PqException(PqException.BAD_ARGUMENT,
                "got " + paramTypes.length + " parameter types for " + paramValues.length
                    + " values");
        }
        if (paramFormats != null && paramFormats.length != paramValues.length) {
            throw new PqException(PqException.BAD_ARGUMENT,
                "got " + paramFormats.length + " parameter formats for " + paramValues.length
                    + " values");
        }
        for (int i = 0; i < paramValues.length; i++) {
            int format = paramFormats == null ? 0 : paramFormats[i];
            if (format != 0 && format != 1) {
                throw new PqException(PqException.BAD_ARGUMENT,
                    "parameter $" + (i + 1) + " has format " + format + " (0 or 1 expected)");
            }
            if (format == 0 && paramValues[i] != null) {
                PqText.checkNoNul(paramValues[i], "parameter $" + (i + 1));
            }
        }
    }

    private static native PqResult execParams0(long handle, byte[] sql, int[] paramTypes,
        byte[][] paramValues, int[] paramFormats) throws PqException;
}
```

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;

/** Prepared statements of the session. */
public abstract class ConnPrepared extends ConnParams {
    ConnPrepared(long handle) {
        super(handle);
    }

    /**
     * Prepares a statement.
     *
     * @param name the statement name; empty for the unnamed statement
     * @param sql one statement
     * @param paramTypes parameter type OIDs, or null to let the server decide all
     * @return a COMMAND_OK result or an error result
     * @throws PqException kind CLOSED, BAD_ARGUMENT or CALL_FAILED
     */
    public final PqResult prepare(String name, String sql, int[] paramTypes) throws PqException {
        try {
            if (paramTypes != null && paramTypes.length > 65535) {
                throw new PqException(PqException.BAD_ARGUMENT,
                    "too many parameters: " + paramTypes.length + " (the limit is 65535)");
            }
            return PqLibrary.checkedRequired(prepare0(handle(),
                PqText.cstring(name, "the statement name"),
                PqText.cstring(sql, "the statement"), paramTypes));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Executes a prepared statement. Results arrive in text format.
     *
     * @param name the statement name
     * @param paramValues the bytes of each parameter; a null element is SQL NULL
     * @param paramFormats the format of each parameter (0 text, 1 binary), or null for
     *        all text
     * @return the result
     * @throws PqException kind CLOSED, BAD_ARGUMENT, TOO_LARGE or CALL_FAILED
     */
    public final PqResult execPrepared(String name, byte[][] paramValues, int[] paramFormats)
            throws PqException {
        try {
            ConnParams.checkParams(null, paramValues, paramFormats);
            return PqLibrary.checkedRequired(execPrepared0(handle(),
                PqText.cstring(name, "the statement name"), paramValues, paramFormats));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Describes a prepared statement: parameter types and result columns, no rows.
     *
     * @param name the statement name
     * @return a COMMAND_OK result with field and parameter descriptions, or an error result
     * @throws PqException kind CLOSED, BAD_ARGUMENT or CALL_FAILED
     */
    public final PqResult describePrepared(String name) throws PqException {
        try {
            return PqLibrary.checkedRequired(
                describePrepared0(handle(), PqText.cstring(name, "the statement name")));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Closes a prepared statement.
     *
     * @param name the statement name
     * @return a COMMAND_OK result (also for an unknown name) or an error result
     * @throws PqException kind UNSUPPORTED when the library lacks closePrepared
     */
    public final PqResult closePrepared(String name) throws PqException {
        try {
            PqLibrary.require(Feature.CLOSE_PREPARED);
            return PqLibrary.checkedRequired(
                closePrepared0(handle(), PqText.cstring(name, "the statement name")));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native PqResult prepare0(long handle, byte[] name, byte[] sql,
        int[] paramTypes) throws PqException;

    private static native PqResult execPrepared0(long handle, byte[] name, byte[][] paramValues,
        int[] paramFormats) throws PqException;

    private static native PqResult describePrepared0(long handle, byte[] name)
        throws PqException;

    private static native PqResult closePrepared0(long handle, byte[] name) throws PqException;
}
```

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;

/** Notifications of LISTEN and NOTIFY. */
public abstract class ConnNotify extends ConnPrepared {
    ConnNotify(long handle) {
        super(handle);
    }

    /**
     * Consumes input and returns the notifications that have arrived. If that first
     * intake finds none, waits for the first notification unless the timeout is zero.
     * The wait is subject to clock and syscall granularity. A valid readiness event
     * already returned by the wait is processed even if the budget has elapsed, so
     * the timeout is not a hard limit on the duration of this method.
     *
     * @param timeoutMillis 0 to return after the initial intake, a positive number
     *        to budget that many milliseconds after an empty initial intake, or a
     *        negative number to wait without limit
     * @return the notifications in arrival order; empty only on a zero-timeout miss
     *         or expiry of a positive wait, not on unrelated readiness or failure
     * @throws PqException kind CLOSED or CALL_FAILED
     */
    public final List<PqNotification> notifies(long timeoutMillis) throws PqException {
        try {
            PqNotification[] found = PqLibrary.checkedRequired(notifies0(handle(), timeoutMillis));
            return found.length == 0 ? Collections.emptyList() : Arrays.asList(found);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native PqNotification[] notifies0(long handle, long timeoutMillis)
        throws PqException;
}
```

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.Objects;

/** The COPY sub-protocol. */
public abstract class ConnCopy extends ConnNotify {
    ConnCopy(long handle) {
        super(handle);
    }

    /**
     * Sends data of a COPY FROM STDIN in progress.
     *
     * @param buffer the data
     * @param offset first byte
     * @param length number of bytes
     * @throws PqException kind CALL_FAILED when the library reports failure
     */
    public final void putCopyData(byte[] buffer, int offset, int length) throws PqException {
        try {
            Objects.checkFromIndexSize(offset, length, buffer.length);
            long h = handle();
            if (length > 0
                    && PqLibrary.checkedCode(putCopyData0(h, buffer, offset, length)) != 1) {
                throw new PqException(PqException.CALL_FAILED,
                    "sending COPY data failed: " + errorMessage());
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Ends a COPY FROM STDIN; afterwards collect the result with {@code getResult()}.
     *
     * @param errorMessage null to complete the copy, or a text that makes it fail
     * @throws PqException kind CALL_FAILED when the library reports failure
     */
    public final void putCopyEnd(String errorMessage) throws PqException {
        try {
            byte[] error = errorMessage == null ? null
                : PqText.cstring(errorMessage, "the error message");
            if (PqLibrary.checkedCode(putCopyEnd0(handle(), error)) != 1) {
                throw new PqException(PqException.CALL_FAILED,
                    "ending COPY failed: " + errorMessage());
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Waits for the next row of a COPY TO STDOUT in progress.
     *
     * @return the row, or null when the copy is done (then call {@code getResult()})
     * @throws PqException kind CALL_FAILED when the library reports an error
     */
    public final byte[] getCopyData() throws PqException {
        try {
            return (byte[]) PqLibrary.checkedNullable(getCopyData0(handle()), ConnCopy.class);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native int putCopyData0(long handle, byte[] buffer, int offset, int length)
        throws PqException;

    private static native int putCopyEnd0(long handle, byte[] errorMessage) throws PqException;

    private static native Object getCopyData0(long handle) throws PqException;
}
```

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;

/** Escaping and the client encoding. */
public abstract class ConnEscape extends ConnCopy {
    ConnEscape(long handle) {
        super(handle);
    }

    /**
     * Quotes text as an SQL string literal, with the surrounding quotes.
     *
     * @param text the text
     * @return the literal, for example {@code 'it''s'}
     * @throws PqException kind BAD_ARGUMENT for a NUL character, CALL_FAILED otherwise
     */
    public final String escapeLiteral(String text) throws PqException {
        try {
            byte[] out = PqLibrary.checkedRequired(
                escapeLiteral0(handle(), PqText.cstring(text, "the text")));
            return PqText.decode(out, 0, out.length);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Quotes text as an SQL identifier, with the surrounding double quotes.
     *
     * @param text the identifier
     * @return the quoted identifier, for example {@code "a""b"}
     * @throws PqException kind BAD_ARGUMENT for a NUL character, CALL_FAILED otherwise
     */
    public final String escapeIdentifier(String text) throws PqException {
        try {
            byte[] out = PqLibrary.checkedRequired(
                escapeIdentifier0(handle(), PqText.cstring(text, "the identifier")));
            return PqText.decode(out, 0, out.length);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns the client encoding the server reports.
     *
     * @return for example {@code "UTF8"}
     * @throws PqException kind CLOSED
     */
    public final String clientEncoding() throws PqException {
        return parameterStatus("client_encoding");
    }

    /**
     * Changes the client encoding of the session.
     *
     * @param name an encoding name, for example {@code "UTF8"}
     * @throws PqException kind CALL_FAILED when the server rejects the name
     */
    public final void setClientEncoding(String name) throws PqException {
        try {
            if (PqLibrary.checkedCode(
                    setClientEncoding0(handle(), PqText.cstring(name, "the encoding name"))) != 0) {
                throw new PqException(PqException.CALL_FAILED,
                    "setting the client encoding failed: " + errorMessage());
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native byte[] escapeLiteral0(long handle, byte[] text) throws PqException;

    private static native byte[] escapeIdentifier0(long handle, byte[] text) throws PqException;

    private static native int setClientEncoding0(long handle, byte[] name) throws PqException;
}
```

```java
package org.stuntgres.pq;

/**
 * One session of the target library. Its methods come from the chain of base classes
 * {@link ConnBase}, {@link ConnNotices}, {@link ConnExec}, {@link ConnPrepared},
 * {@link ConnNotify}, {@link ConnCopy} and {@link ConnEscape}.
 */
public final class PqConnection extends ConnEscape {
    private PqConnection(long handle) {
        super(handle);
    }

    /**
     * Opens a session. The native libraries are loaded by the first call.
     * There is no polling time limit.
     *
     * @param conninfo a libpq connection string
     * @return a connection with status OK
     * @throws PqException kind CONNECT_FAILED with the library's message when the
     *         attempt fails, or {@code "connection poll failed"} on a polling
     *         infrastructure failure; the kinds of {@link NativeLoader#ensureLoaded()}
     *         otherwise
     */
    public static PqConnection connect(String conninfo) throws PqException {
        return new PqConnection(ConnBase.open(conninfo, 0));
    }

    /**
     * Opens a session with an optional polling budget. A valid wait result may be
     * processed after the budget because of poll granularity or scheduling. The
     * budget does not preempt blocking library work.
     *
     * @param conninfo a libpq connection string
     * @param timeoutMillis a positive polling budget in milliseconds after
     *        {@code connectStart}; zero or negative means no polling limit
     * @return a connection with status OK
     * @throws PqException as {@link #connect(String)}; kind CONNECT_FAILED with the
     *         message {@code "timeout expired"} when the polling budget is exhausted
     */
    public static PqConnection connect(String conninfo, long timeoutMillis) throws PqException {
        return new PqConnection(ConnBase.open(conninfo, timeoutMillis));
    }
}
```

### 9.6 `HandleRelease` and `PqCancel` (PQ-13, PQ-09)

`HandleRelease.register(Object owner, Runnable action)` returns a `Runnable` that runs
`action` unless it already ran. The stub of PQ-04A returns `action` itself (11.2). The
final class registers the pair with one shared `java.lang.ref.Cleaner`: when `owner`
becomes unreachable without `close()`, the cleaner's thread runs `action`. `action` is
the state object, which holds only the `AtomicLong`; it must not refer to the owner, or
the owner would never be collected.

Why the cleaner cannot interfere with a call: it runs only when the owner is not
reachable, and the fence of 9.1 keeps the owner reachable during every native call. Why
it cannot free twice: the action swaps the handle to 0 atomically. **(measured: a
connection dropped without `close()` was finished after `System.gc()` within 10 to 22
ms, its backend gone from `pg_stat_activity`; `close()` twice is harmless.)**

A JVM that ends with open connections needs no cleanup **(measured: return from `main`
and `System.exit(0)` with three open connections, an open transaction, a cancel handle
and a daemon thread blocked in a statement: exit code 0, the shutdown hook ran, the
idle sessions were gone on the server and the transaction was rolled back)**.
PostgreSQL keeps a session that is executing `pg_sleep` until the statement ends, the
stuntgres server ends it at once; no test asserts either.

```java
package org.stuntgres.pq;

import java.lang.ref.Cleaner;

/** Runs the release action of a native handle once: on close, or when its owner is collected. */
final class HandleRelease {
    private static final Cleaner CLEANER = Cleaner.create();

    private HandleRelease() {
    }

    /**
     * Registers a release action.
     *
     * @param owner the object whose collection triggers the action
     * @param action releases the handle; must not refer to {@code owner}
     * @return a runnable that runs {@code action} now unless it already ran
     */
    static Runnable register(Object owner, Runnable action) {
        Cleaner.Cleanable cleanable = CLEANER.register(owner, action);
        return cleanable::clean;
    }
}
```

`PqCancel`:

| Member | Behavior | Raises |
|---|---|---|
| `public static PqCancel of(ConnBase connection)` | Borrows the connection only for acquisition, with a fence in `finally`. The caller excludes concurrent use or close of that connection. Preallocates empty release state; rejects zero and installs the checked handle before wrapper allocation or registration. If either completes abruptly, retires through the same state and rethrows the caught failure unchanged. | CLOSED, CALL_FAILED |
| `public synchronized void cancel()` | Handle 0 → CLOSED `the cancel handle is closed`; observe `PqCancel.class` from `cancel0` before the cast or null-success check; a non-null error payload → CALL_FAILED `the cancel request failed: <text>`. Fences the cancel object in `finally`. May be called from any thread, including while the connection is in use or after it was closed. | CLOSED, CALL_FAILED |
| `public synchronized void close()` | Runs the registered release action; repeated close does not free again. | |

`of()` allocates a `State` and its zeroed `AtomicLong` before borrowing the connection
handle. It captures the native result in a guarded primitive local, fences the
connection, then passes the result through `checkedHandle` before storing it. A zero
result cannot publish a wrapper or be freed. The next statement clears the local,
before allocation of the wrapper or registration can expose the state.

`State.retire` is the only path to `freeCancel0`. If failure leaves a nonzero local,
the state has not been shared and retirement uses that local. Otherwise retirement
atomically swaps the state handle to zero and frees only a nonzero value. This
arbitrates rollback with any Cleaner action if registration took effect before
throwing, even if no release runnable was returned. On success, explicit close and
later cleaning use that same state, which retains neither the wrapper nor the
connection.

This covers synchronous failures once Java captures the native result and can run
the cleanup route; it does not guarantee cleanup for a result lost before assignment,
arbitrary fatal or asynchronous VM failure, or failure to enter native cleanup.
Rollback rethrows the caught object unchanged even if retirement itself fails,
without retrying or claiming the free completed. Normal Java `finally` precedence
still applies if the borrowed-connection fence also throws.

`cancel()` and `close()` synchronize on the cancel object, never on the connection, so a
cancel cannot be delayed by the call it is meant to interrupt. The monitor excludes
explicit close during `cancel()` but does not protect against Cleaner release. The
receiver fence in `finally` keeps the cancel object reachable through the handle
check, native call and result processing on both normal and exceptional paths.

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.concurrent.atomic.AtomicLong;

/**
 * A cancel handle of one connection. {@link #cancel()} may be called from any thread
 * while another thread uses the connection, and after the connection was closed.
 */
public final class PqCancel implements AutoCloseable {
    private static final class State implements Runnable {
        private final AtomicLong handle = new AtomicLong();

        @Override
        public void run() {
            retire(0);
        }

        private void retire(long uninstalled) {
            // A nonzero local can reach here only before the state is shared.
            long h = uninstalled != 0 ? uninstalled : handle.getAndSet(0);
            if (h != 0) {
                freeCancel0(h);
            }
        }
    }

    private final State state;
    private final Runnable release;

    private PqCancel(State state) {
        this.state = state;
        this.release = HandleRelease.register(this, state);
    }

    /**
     * Creates the cancel handle of a connection. Like every other call on a connection
     * it must not run while another thread uses that connection.
     *
     * @param connection an open connection
     * @return the handle
     * @throws PqException kind CLOSED or CALL_FAILED
     */
    public static PqCancel of(ConnBase connection) throws PqException {
        State state = new State();
        long uninstalled = 0;
        try {
            try {
                uninstalled = getCancel0(connection.handle());
            } finally {
                Reference.reachabilityFence(connection);
            }
            state.handle.set(PqLibrary.checkedHandle(uninstalled));
            uninstalled = 0;
            return new PqCancel(state);
        } catch (Throwable failure) {
            try {
                state.retire(uninstalled);
            } catch (Throwable ignored) {
                // An unexpected cleanup failure must not replace the initiating failure.
            }
            throw failure;
        }
    }

    /**
     * Asks the server to cancel the command the connection is running. Nothing happens
     * when no command is running.
     *
     * @throws PqException kind CLOSED after {@link #close()}; kind CALL_FAILED when the
     *         request could not be sent
     */
    public synchronized void cancel() throws PqException {
        try {
            long h = state.handle.get();
            if (h == 0) {
                throw new PqException(PqException.CLOSED, "the cancel handle is closed");
            }
            byte[] error = (byte[]) PqLibrary.checkedNullable(cancel0(h), PqCancel.class);
            if (error != null) {
                throw new PqException(PqException.CALL_FAILED, "the cancel request failed: "
                    + PqText.trimNewlines(PqText.decode(error, 0, error.length)));
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /** Frees the handle. Does nothing when already closed. */
    @Override
    public synchronized void close() {
        release.run();
    }

    private static native long getCancel0(long connection) throws PqException;

    private static native Object cancel0(long cancel);

    private static native void freeCancel0(long cancel);
}
```

### 9.7 `PqCluster` and `PqExt` (PQ-14A, PQ-14B)

Both exist only for libspq; with a real libpq every method raises UNSUPPORTED.

| Method | Behavior | Raises |
|---|---|---|
| `PqCluster.version()` | `ensureLoaded`, `require(EXT_VERSION)`, checkedRequired `version0`. | UNSUPPORTED, loader kinds |
| `PqCluster.drop(String host, String port)` | `ensureLoaded`, `require(EXT_CLUSTER_DROP)`, observe PqCluster.class before null success/cast of `clusterDrop0`; an error payload → CALL_FAILED `dropping the cluster failed: <text>`. | UNSUPPORTED, BAD_ARGUMENT, CALL_FAILED |
| `PqExt.reset(ConnBase connection)` | `require(EXT_RESET)`; checkedNonnegative rejects -1; library 0 → CALL_FAILED `resetting the database failed: <errorMessage()>`. | UNSUPPORTED, CLOSED, CALL_FAILED |
| `PqExt.dump(ConnBase connection)` | `require(EXT_DUMP)`; observe PqExt.class before casting; library null → CALL_FAILED `dumping the database failed: <errorMessage()>`. | UNSUPPORTED, CLOSED, CALL_FAILED, TOO_LARGE |
| `PqExt.restore(ConnBase connection, byte[] dump)` | `require(EXT_RESTORE)`, then validate the live handle, then reject null before `restore0` with BAD_ARGUMENT `the dump is null`; a nonnull empty array is a valid zero-length input. checkedNonnegative rejects -1; library 0 → CALL_FAILED `restoring the database failed: <errorMessage()>`. | UNSUPPORTED, CLOSED, BAD_ARGUMENT, CALL_FAILED |

```java
package org.stuntgres.pq;

/** The libspq extensions that need no connection; a real libpq has none of them. */
public final class PqCluster {
    private PqCluster() {
    }

    /**
     * Returns the version of libspq.
     *
     * @return for example {@code "0.1.0"}
     * @throws PqException kind UNSUPPORTED when the loaded library is not libspq
     */
    public static String version() throws PqException {
        NativeLoader.ensureLoaded();
        PqLibrary.require(Feature.EXT_VERSION);
        byte[] text = PqLibrary.checkedRequired(version0());
        return PqText.decode(text, 0, text.length);
    }

    /**
     * Forgets a cluster with everything in it.
     *
     * @param host the cluster name
     * @param port the port part of the cluster name
     * @throws PqException kind CALL_FAILED with the library's message, for example
     *         while the cluster has open connections
     */
    public static void drop(String host, String port) throws PqException {
        NativeLoader.ensureLoaded();
        PqLibrary.require(Feature.EXT_CLUSTER_DROP);
        byte[] error = (byte[]) PqLibrary.checkedNullable(
            clusterDrop0(PqText.cstring(host, "the host"), PqText.cstring(port, "the port")),
            PqCluster.class);
        if (error != null) {
            throw new PqException(PqException.CALL_FAILED,
                "dropping the cluster failed: " + PqText.decode(error, 0, error.length));
        }
    }

    private static native byte[] version0() throws PqException;

    private static native Object clusterDrop0(byte[] host, byte[] port) throws PqException;
}
```

`PqExt.java` (complete design template):

```java
package org.stuntgres.pq;

import java.lang.ref.Reference;

/** The libspq extensions that work on a connected database; a real libpq has none of them. */
public final class PqExt {
    private PqExt() {
    }

    /**
     * Removes all persistent objects and data of the connected database.
     *
     * @param connection an open connection
     * @throws PqException kind CALL_FAILED with the connection's message
     */
    public static void reset(ConnBase connection) throws PqException {
        try {
            PqLibrary.require(Feature.EXT_RESET);
            if (PqLibrary.checkedNonnegative(reset0(connection.handle())) == 0) {
                throw new PqException(PqException.CALL_FAILED,
                    "resetting the database failed: " + connection.errorMessage());
            }
        } finally {
            Reference.reachabilityFence(connection);
        }
    }

    /**
     * Serializes the connected database.
     *
     * @param connection an open connection
     * @return the dump
     * @throws PqException kind CALL_FAILED with the connection's message
     */
    public static byte[] dump(ConnBase connection) throws PqException {
        try {
            PqLibrary.require(Feature.EXT_DUMP);
            byte[] dump = (byte[]) PqLibrary.checkedNullable(
                dump0(connection.handle()), PqExt.class);
            if (dump == null) {
                throw new PqException(PqException.CALL_FAILED,
                    "dumping the database failed: " + connection.errorMessage());
            }
            return dump;
        } finally {
            Reference.reachabilityFence(connection);
        }
    }

    /**
     * Replaces the connected database with the content of a dump.
     *
     * @param connection an open connection
     * @param dump a nonnull dump made by {@link #dump(ConnBase)}
     * @throws PqException kind BAD_ARGUMENT with {@code the dump is null} for null
     *         after feature and live handle admission
     * @throws PqException kind CALL_FAILED with the connection's message
     */
    public static void restore(ConnBase connection, byte[] dump) throws PqException {
        try {
            PqLibrary.require(Feature.EXT_RESTORE);
            long handle = connection.handle();
            if (dump == null) {
                throw new PqException(PqException.BAD_ARGUMENT, "the dump is null");
            }
            if (PqLibrary.checkedNonnegative(restore0(handle, dump)) == 0) {
                throw new PqException(PqException.CALL_FAILED,
                    "restoring the database failed: " + connection.errorMessage());
            }
        } finally {
            Reference.reachabilityFence(connection);
        }
    }

    private static native int reset0(long handle) throws PqException;

    private static native Object dump0(long handle) throws PqException;

    private static native int restore0(long handle, byte[] dump) throws PqException;
}
```


## 10. Test harness

The suite is JUnit 5 (Jupiter 5.12.2) run by Surefire. It issues SQL through a public
API in a directory other than `reference/`, which `docs/TESTING.md` ("Placement policy")
does not allow today, exactly as for the libspq C++ tests and the Python binding;
recording the binding suites as sanctioned is the job of the documentation part that
JDBC-DESIGN-FEATURES creates (plan B15). The tests check the behavior of the binding;
SQL features stay with the reference tests.

### 10.1 Command line, output, exit codes

```sh
make -C bindings/jdbc check MODE=<unit|reference|oracle|server|native> [TEST=<selector>]
```

`MODE` defaults to `unit`. `TEST` is a Surefire selector: a class (`PqResultTest`), a
method (`PqResultTest#nullAgainstEmpty`), a pattern (`Pq*Test`), a comma-separated
list. The JDK is that of `JAVA_HOME` (3.2).

The Makefile builds the shim and the stand-in libraries and then runs
`tools/run_mode.sh <MODE> <TEST> -- mvn ... test`. The script

1. removes every environment variable whose name starts with `PG` or `STUNTGRES_`, so
   that a real libpq and the loader read nothing from the caller's environment;
2. for a mode other than `unit`, sources `tools/mode_<MODE>.sh` and calls its
   `mode_start`, which starts what the mode needs and appends `-Dname=value` words to
   the array `PROPS`; a missing mode file or a failed start ends the run with exit
   status 3 and one line `run_mode: cannot start <mode> mode: <reason>`;
3. runs the command with `-Dstuntgres.test.mode=<MODE>`,
   `-Dstuntgres.test.reporoot=<repository root>`, `-Dtest=<TEST>` when given, and the
   mode's properties; Maven hands them to the test JVM as system properties;
4. prints one summary line computed from `target/surefire-reports/TEST-*.xml`:
   `stuntgres-jdbc: mode=<mode> tests=<n> failures=<n> errors=<n> skipped=<n>`;
5. calls `mode_stop` on every way out: after a pass, a failure, Ctrl-C and SIGTERM (an
   `EXIT` trap and an `INT`/`TERM` trap). The command runs in the foreground, so a
   signal sent to the process group (Ctrl-C, `timeout`) reaches Maven and the test JVM
   directly, and the shell runs its trap as soon as they have ended.

| Exit status of `run_mode.sh` | Meaning |
|---|---|
| 0 | Every selected test passed (skips allowed). Without `TEST`, zero selected tests is a pass: a mode may have no test yet. |
| 1 | Maven failed: a compile error, a failed or erroneous test, a `TEST` pattern that matches no class. |
| 2 | Wrong usage. |
| 3 | The mode could not start. |
| 4 | `TEST` was given and no test of this mode ran (the class exists but its tag is not selected in this mode): `run_mode: no test of <mode> mode matches TEST=<selector>`. |
| 130 | Interrupted: `run_mode: interrupted`. |

`make` reports a non-zero status of the script as `make: *** [Makefile:<n>: check] Error
<status>` and itself exits with 2.

**(measured, experiments 4 and 5)** A failing test: exit 2 from `make`, summary line
with `failures=1`, nothing left behind. SIGINT to the process group while a test
blocked in `pg_sleep(300)`: `run_mode: interrupted`, `make` exit 130, container removed
0.5 s later (server mode: server process and work directory gone after 0.05 s). SIGTERM
to the group: the same, exit 143. SIGKILL of everything: the container (or the server's
work directory) stays, and the next run removes it before it starts (the sweeps of 10.3
and 10.5).

The complete file `tools/run_mode.sh` (BUILD-02; no later part edits it):

```sh
#!/bin/bash
# run_mode.sh MODE SELECTOR -- COMMAND...
#
# Runs the test command (Maven) for one mode. For a database mode it sources
# tools/mode_MODE.sh, which starts what the mode needs and names the facts the tests
# read as system properties; whatever was started is removed when this script ends:
# after a pass, a failure, Ctrl-C and SIGTERM. The command runs in the foreground, so
# a signal sent to the process group reaches it directly; the shell runs its own trap
# as soon as the command has ended.
#
# A mode file defines two functions:
#   mode_start   start the backend; append "-Dname=value" words to the array PROPS;
#                on failure print the reason with fail_start
#   mode_stop    remove everything mode_start created; safe to call twice
#
# Exit status: that of the command; 2 wrong usage; 3 the mode could not start;
# 4 a selector was given and no test ran; 130 interrupted.
set -u

usage() {
    echo "usage: run_mode.sh <unit|reference|oracle|server|native> <selector> -- <command>..." >&2
    exit 2
}

[ $# -ge 4 ] || usage
MODE=$1
SELECTOR=$2
[ "$3" = "--" ] || usage
shift 3

TOOLS=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
JDBC_DIR=$(dirname "$TOOLS")
# The repository root; a caller may preset REPO_ROOT (the design's scratch runs did).
: "${REPO_ROOT:=$(cd "$JDBC_DIR/../.." && pwd)}"
TARGET_DIR=$JDBC_DIR/target
export TOOLS JDBC_DIR REPO_ROOT TARGET_DIR MODE

case $MODE in
    unit | reference | oracle | server | native) ;;
    *) usage ;;
esac

fail_start() {
    echo "run_mode: cannot start $MODE mode: $*" >&2
    exit 3
}

# A real libpq and the loader read nothing from the caller's environment.
for name in $(compgen -e); do
    case $name in
        PG* | STUNTGRES_*) unset "$name" ;;
    esac
done

PROPS=("-Dstuntgres.test.mode=$MODE" "-Dstuntgres.test.reporoot=$REPO_ROOT")
if [ -n "$SELECTOR" ]; then
    PROPS+=("-Dtest=$SELECTOR")
fi

mode_start() { :; }
mode_stop() { :; }

STOPPED=0
cleanup() {
    if [ "$STOPPED" = 0 ]; then
        STOPPED=1
        mode_stop
    fi
}
interrupted() {
    trap - INT TERM
    echo "run_mode: interrupted" >&2
    cleanup
    exit 130
}
trap cleanup EXIT
trap interrupted INT TERM

if [ "$MODE" != unit ]; then
    [ -f "$TOOLS/mode_$MODE.sh" ] || fail_start "tools/mode_$MODE.sh does not exist yet"
    mkdir -p "$TARGET_DIR"
    # shellcheck source=/dev/null
    . "$TOOLS/mode_$MODE.sh"
    mode_start
fi

rm -f "$TARGET_DIR"/surefire-reports/TEST-*.xml
"$@" "${PROPS[@]}"
status=$?

# One summary line from the Surefire reports.
tests=0 failures=0 errors=0 skipped=0
for report in "$TARGET_DIR"/surefire-reports/TEST-*.xml; do
    [ -f "$report" ] || continue
    line=$(grep -m1 '<testsuite ' "$report")
    count() { echo "$line" | sed -n "s/.* $1=\"\([0-9]*\)\".*/\1/p"; }
    tests=$((tests + $(count tests)))
    failures=$((failures + $(count failures)))
    errors=$((errors + $(count errors)))
    skipped=$((skipped + $(count skipped)))
done
echo "stuntgres-jdbc: mode=$MODE tests=$tests failures=$failures errors=$errors skipped=$skipped"
cleanup
if [ "$status" = 0 ] && [ -n "$SELECTOR" ] && [ "$tests" = 0 ]; then
    echo "run_mode: no test of $MODE mode matches TEST=$SELECTOR" >&2
    exit 4
fi
exit "$status"
```

### 10.2 The modes

| Mode | Driver under test | Database | Needs | Tests selected (tag expression) |
|---|---|---|---|---|
| `unit` | classes alone, or the shim with stand-in libraries in child JVMs | none | nothing | `unit` |
| `reference` | pgjdbc 42.7.13 | PostgreSQL 18.6, pinned image, in a container | Docker | `reference` |
| `oracle` | this driver through libpq 18.6 | the same container setup | Docker | `db & !native-only` |
| `server` | this driver through libpq 18.6 | `cmd/stuntgres`, built from the tree | Go; Docker once, for libpq | `db & !native-only` |
| `native` | this driver through libspq | the engine in the test JVM | `build/libspq/lib/libspq.so` | `db` |

A part is ready to merge when unit, reference, oracle and server mode pass (plan J10);
native mode exists after TEST-02 and is run where a part says so.

System properties a mode hands to the test JVM (all start with `stuntgres.test.`):

| Property | Modes | Value |
|---|---|---|
| `mode` | all | the mode |
| `reporoot` | all | the repository root (absolute) |
| `basedir`, `builddir` | all (from the pom) | `bindings/jdbc` and `bindings/jdbc/target` (absolute) |
| `host`, `port` | reference, oracle | `127.0.0.1` and the published port of the container |
| `host` | server | `127.0.0.1` (the port changes with each server process) |
| `user`, `password` | reference, oracle, server | `stuntgres`, `stuntgres` |
| `database` | reference, oracle | `stuntgres_reference` (used for administration only) |
| `server.binary`, `server.workdir`, `server.pool` | server | the built binary, the run's work directory, 64 |
| `native.shim`, `native.library`, `native.prefix` | oracle, server, native | the loader's test seam (8.1) |

Outside `stuntgres.test.`: `stuntgres.jdk.home` (the JDK, 3.1). The environment variable
`PGPASSFILE` is set to an empty private file in oracle and server mode (10.4).

### 10.3 Reference and oracle mode: the PostgreSQL container (TEST-01B)

The container has the settings of the Go fixture (`reference/fixture/lifecycle.go`,
function `referenceStart`): image `referenceImage` of `reference/fixture/fixture.go`,
database `stuntgres_reference`, user and password `stuntgres`,
`POSTGRES_INITDB_ARGS=--locale=C --encoding=UTF8`, server arguments
`max_prepared_transactions=100`, `log_line_prefix=timeout-oracle|%p|%c|%e|`,
`track_commit_timestamp=off`. The fixture's optional settings (`wal_level`, preloaded
libraries, the OpenSSL configuration) are not used.

The image reference is kept in `tools/oracle-image.txt` (one line); a unit test of
TEST-01B reads `reference/fixture/fixture.go` under `stuntgres.test.reporoot` and fails
when the two strings differ.

Life cycle, as `tools/oracle_container.sh` drives it:

1. **Prepare a private intent, not a sweep.** Neither a PID, label, mutable name nor
   another process's death authorizes deletion. There is no cross-invocation scan.
   The two script-global associative slots `ORACLE` and `LIBPQ18` retain their own
   private random directory/nonce, expected image/name/purpose/configuration, receipt,
   authenticated full ID, causal-resolution flag and anonymous-volume evidence.
   The existing pinned-image acquisition on a cache miss precedes metadata capture;
   it is not a new preinstalled-image prerequisite. Before submitting anything,
   write the exact single-create argv and expected metadata as data, never shell code.
2. **Create, authenticate, then start.** Submit exactly one foreground `docker create
   --cidfile ...` without `--rm`, labelled with the fresh nonce and purpose. Database
   name remains `stuntgres-jdbc-<pid>`; an extraction name includes its random nonce.
   Authenticate a complete private receipt even after a nonzero client exit.
   Without a receipt, discover candidates by nonce and authenticate exactly one
   against the private intent, pinned immutable image ID and full expected metadata.
   A mismatching receipt, partial ID, multiple/inconsistent candidates or failed
   lookup grants no authority. Publish the actual 64-hex ID before `docker start`.
   All start, exec, port, copy and container removal calls use that ID, never a name.
3. **Readiness**, a bounded poll: `docker exec <full-id> pg_isready -q -h 127.0.0.1 -U
   stuntgres -d stuntgres_reference` every 0.1 s, at most 120 s. The image's first-run
   server listens on a Unix socket only, so readiness over TCP means the final server.
4. **Verify.** `docker exec <full-id> psql -X -At ... -c "<facts query>"` must print
   `180006|UTF8|C|C|100` (version number, server encoding, collation, character type,
   `max_prepared_transactions`).
5. **Port.** `docker port <full-id> 5432/tcp`, first line, number after the last colon.
6. **Retire.** `docker rm -f -v <full-id>` owns both the authenticated container and
   its freshly allocated image-declared anonymous volumes. Confirm exact-ID and
   recorded-volume absence before clearing the slot/private record. A residual
   volume is retained evidence and failed cleanup, not permission to delete a
   replacement by its reusable name. No global volume enumeration/pruning occurs.

Both purposes explicitly declare `--network bridge`. Docker's
[bridge contract](https://docs.docker.com/engine/network/drivers/bridge/) names the
automatically created default Linux network `bridge`; this preserves the original
implicit network choice. The expected HostConfig network is fixed to `bridge`
before submission, never copied from inspection. No network is created/configured.
Database publication remains `-p 127.0.0.1::5432`; stopped extraction publishes none.

The states are `EMPTY` (no submission), `PREPARED` (private intent only), `SUBMITTED`
(the one create may exist), `OWNED` (joint authentication resolved that create),
`UNCERTAIN` (creation/removal unresolved), and `RETIRED` (all own resources absent,
local record removal pending). `resolved=1` and the authenticated ID survive removal
uncertainty; only then can a successful exact-ID absence query establish terminal
container absence. Before authentication, an empty nonce query proves **nothing**
about a delayed daemon create. Keep that intent and fail, including on name collision;
a later stop may reconcile the same intent, but never submits another create.

Parent INT/TERM handling is deferred from submission through foreground return,
reconciliation and global adoption, then restored to the existing `interrupted`
handler. Docker can cancel on a process-group signal; inherited ignored signals do
not protect it. A pending interruption cannot proceed to start/copy another resource.
Aggregate stop defers signals through **both** slots and attempts each despite errors.
Startup failure stays 3; interruption is 130 only when cleanup succeeds. Cleanup
uncertainty/failure emits a bounded diagnostic and exits 3 even though the runner
ignores `mode_stop`'s return. A zero-failure consumer summary alone is not a pass.
No finite-retirement or daemon/OS durability guarantee is asserted on unknown state.

**(measured)** Start to verified: about 0.9 s; removal 0.2 to 0.5 s; a whole reference
run with the scratch tests 2.4 s. pgjdbc connects with password authentication
(SCRAM-SHA-256 is the image's default; pgjdbc carries its own implementation).

Isolation: **a database per test class.** `ContainerBackend` keeps one administrative
pgjdbc connection (obtained with `java.sql.DriverManager` and a `jdbc:postgresql:` URL;
no `org.postgresql` import) to `stuntgres_reference`. `acquire()` runs `CREATE DATABASE
"t<NNNNN>"` (a counter, five digits); `release()` runs `DROP DATABASE "t<NNNNN>" WITH
(FORCE)`, which also ends connections a failed test left open.

| **(measured, 200 rounds)** | Reference mode | Oracle mode |
|---|---|---|
| `CREATE DATABASE` | median 9.4 ms | 9.0 ms |
| connect, create a table, insert a row, close | 8.6 ms (pgjdbc) | 9.4 ms (pq classes) |
| `DROP DATABASE ... WITH (FORCE)` | 7.1 ms | 7.3 ms |
| whole round | 26.1 ms | 26.8 ms |

So isolation costs a test class about 16.5 ms. Roles, tablespaces and other cluster-wide
objects are shared by all test classes of a run in these two modes: a test that creates
one gives it a name that contains the name of its database (`TestDatabase.name()`).

The complete files:

`tools/oracle-image.txt`:

```text
postgres:18.6-bookworm@sha256:afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c
```

`tools/oracle_container.sh`:

```sh
# oracle_container.sh - sourced; two invocation-local ownership slots, no sweeping.
ORACLE_IMAGE=$(cat "$TOOLS/oracle-image.txt")
ORACLE_LABEL=stuntgres.jdbc.pid
ORACLE_DB=stuntgres_reference
ORACLE_USER=stuntgres
ORACLE_PASSWORD=stuntgres
ORACLE_START_SECONDS=120
ORACLE_FACTS='180006|UTF8|C|C|100'
ORACLE_FACTS_SQL="SELECT current_setting('server_version_num'), current_setting('server_encoding'), datcollate, datctype, current_setting('max_prepared_transactions') FROM pg_database WHERE datname = current_database()"
if ! declare -F owned_prepare >/dev/null; then
    declare -A ORACLE=([state]=EMPTY [resolved]=0) LIBPQ18=([state]=EMPTY [resolved]=0)
fi
OWNED_SHARED='{{json .Config.Entrypoint}}|{{json .Config.User}}|'
OWNED_SHARED+='{{json .Config.WorkingDir}}|{{json .Config.ExposedPorts}}|'
OWNED_SHARED+='{{json .Config.Volumes}}'
OWNED_ENV='{{range .Config.Env}}{{println .}}{{end}}'
# Optional-key index requires Docker inspect's raw JSON map fallback.
# JSON arrays there are []interface {}; no other non-nil type is a collection.
OWNED_HOST='{{define "owned_optional_count"}}'
OWNED_HOST+='{{if eq (printf "%T" .) "<nil>"}}0'
OWNED_HOST+='{{else if eq (printf "%T" .) "[]interface {}"}}{{len .}}'
OWNED_HOST+='{{else}}invalid{{end}}{{end}}'
OWNED_HOST+='{{.HostConfig.AutoRemove}}|'
OWNED_HOST+='{{template "owned_optional_count" (index .HostConfig "Binds")}}|'
OWNED_HOST+='{{template "owned_optional_count" (index .HostConfig "Mounts")}}|'
OWNED_HOST+='{{template "owned_optional_count" (index .HostConfig "VolumesFrom")}}|'
OWNED_HOST+='{{.HostConfig.NetworkMode}}|{{.HostConfig.Privileged}}'
OWNED_PORTS='{{range $p, $b := .HostConfig.PortBindings}}{{$p}}:'
OWNED_PORTS+='{{range $b}}{{.HostIp}}:{{.HostPort}};{{end}}{{end}}'

owned_slot() {
    case ${1-} in ORACLE|LIBPQ18) return 0 ;; *) return 1 ;; esac
}

owned_prepare() {
    owned_slot "$1" || return 1
    local -n record=$1
    local purpose=$2 image=$3 dir image_id value paths
    local -a args
    [ "${record[state]}" = EMPTY ] && [ "$image" = "$ORACLE_IMAGE" ] || return 1
    case $1:$purpose in ORACLE:database|LIBPQ18:libpq18) ;; *) return 1 ;; esac
    dir=$(umask 077; mktemp -d "$TARGET_DIR/jdbc-owned-$$.XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX") ||
        return 1
    record[dir]=$dir
    record[state]=PREPARED
    record[nonce]=${dir##*/}
    record[purpose]=$purpose
    record[image]=$image
    record[cid]=$dir/cid
    record[id]=
    record[volumes]=
    record[name]=stuntgres-jdbc-$$
    [ "$purpose" = database ] || record[name]=stuntgres-jdbc-libpq18-${record[nonce]}
    if ! image_id=$(docker image inspect --format '{{.Id}}' "$image" 2>"$dir/prepare.err"); then
        docker image pull "$image" >"$dir/pull.out" 2>>"$dir/prepare.err" || return 1
        image_id=$(docker image inspect --format '{{.Id}}' "$image" 2>>"$dir/prepare.err") ||
            return 1
    fi
    [[ $image_id =~ ^sha256:[0-9a-f]{64}$ ]] || return 1
    record[image_id]=$image_id
    printf '%s\n' "$image_id" "$image" "/${record[name]}" "${record[nonce]}" "$purpose" \
        >"$dir/config" || return 1
    docker image inspect --format "$OWNED_SHARED" "$image" >>"$dir/config" \
        2>>"$dir/prepare.err" || return 1
    docker image inspect --format "$OWNED_ENV" "$image" >"$dir/image.env" \
        2>>"$dir/prepare.err" || return 1
    paths=$(docker image inspect --format \
        '{{range $p, $_ := .Config.Volumes}}{{println $p}}{{end}}' "$image" \
        2>>"$dir/prepare.err") || return 1
    printf '%s' "$paths" >"$dir/volume.paths" || return 1
    args=(container create --cidfile "${record[cid]}" --name "${record[name]}"
        --label "$ORACLE_LABEL=$$" --label "stuntgres.jdbc.intent=${record[nonce]}"
        --label "stuntgres.jdbc.kind=$purpose" --network bridge)
    if [ "$purpose" = database ]; then
        value='["-c","max_prepared_transactions=100","-c",'
        value+='"log_line_prefix=timeout-oracle|%p|%c|%e|","-c","track_commit_timestamp=off"]'
        printf '%s\n' "$value" >>"$dir/config" || return 1
        while IFS= read -r value; do
            case $value in
                POSTGRES_DB=*|POSTGRES_USER=*|POSTGRES_PASSWORD=*|POSTGRES_INITDB_ARGS=*)
                    continue ;;
            esac
            printf '%s\n' "$value" || return 1
        done <"$dir/image.env" >"$dir/expected.env" || return 1
        printf '%s\n' 'POSTGRES_DB=stuntgres_reference' 'POSTGRES_USER=stuntgres' \
            'POSTGRES_PASSWORD=stuntgres' 'POSTGRES_INITDB_ARGS=--locale=C --encoding=UTF8' \
            >>"$dir/expected.env" || return 1
        args+=(-e POSTGRES_DB=stuntgres_reference -e POSTGRES_USER=stuntgres
            -e POSTGRES_PASSWORD=stuntgres -e 'POSTGRES_INITDB_ARGS=--locale=C --encoding=UTF8'
            -p 127.0.0.1::5432 "$image" -c max_prepared_transactions=100
            -c 'log_line_prefix=timeout-oracle|%p|%c|%e|' -c track_commit_timestamp=off)
    else
        docker image inspect --format '{{json .Config.Cmd}}' "$image" >>"$dir/config" \
            2>>"$dir/prepare.err" || return 1
        cp "$dir/image.env" "$dir/expected.env" || return 1
        args+=("$image")
    fi
    printf '%s\n' 'false|0|0|0|bridge|false' >>"$dir/config" || return 1
    if [ "$purpose" = database ]; then
        printf '%s\n' '5432/tcp:127.0.0.1:;' >>"$dir/config" || return 1
    else
        printf '\n' >>"$dir/config" || return 1
    fi
    LC_ALL=C sort -o "$dir/expected.env" "$dir/expected.env" || return 1
    printf '%s\0' "${args[@]}" >"$dir/argv" || return 1
    printf '%s\n' "nonce=${record[nonce]}" "purpose=$purpose" "image=$image" \
        "image_id=$image_id" "name=${record[name]}" 'submissions=1' >"$dir/intent" || return 1
}

owned_authenticate() {
    owned_slot "$1" || return 1
    local -n record=$1
    local id=$2 dir=${record[dir]} format current paths= volumes=
    local path type volume rw driver mode
    [[ $id =~ ^[0-9a-f]{64}$ ]] || return 1
    current=$(docker image inspect --format '{{.Id}}' "${record[image]}" \
        2>>"$dir/auth.err") || return 1
    [ "$current" = "${record[image_id]}" ] || return 1
    format='{{.Id}}{{println}}{{.Image}}{{println}}{{.Config.Image}}{{println}}{{.Name}}'
    format+='{{println}}{{index .Config.Labels "stuntgres.jdbc.intent"}}'
    format+='{{println}}{{index .Config.Labels "stuntgres.jdbc.kind"}}{{println}}'
    format+="$OWNED_SHARED"'{{println}}{{json .Config.Cmd}}{{println}}'
    format+="$OWNED_HOST"'{{println}}'"$OWNED_PORTS"
    docker container inspect --format "$format" "$id" >"$dir/observed.config" \
        2>>"$dir/auth.err" || return 1
    { printf '%s\n' "$id" && cat "$dir/config"; } >"$dir/expected.config" || return 1
    cmp -s "$dir/expected.config" "$dir/observed.config" || return 1
    docker container inspect --format "$OWNED_ENV" "$id" >"$dir/observed.env" \
        2>>"$dir/auth.err" || return 1
    LC_ALL=C sort -o "$dir/observed.env" "$dir/observed.env" || return 1
    cmp -s "$dir/expected.env" "$dir/observed.env" || return 1
    format='{{range .Mounts}}{{.Destination}}|{{.Type}}|{{.Name}}|{{.RW}}|'
    format+='{{.Driver}}|{{.Mode}}{{println}}{{end}}'
    docker container inspect --format "$format" "$id" >"$dir/observed.mounts" \
        2>>"$dir/auth.err" || return 1
    while IFS='|' read -r path type volume rw driver mode; do
        [ -n "$path" ] || continue
        [ "$type|$rw|$driver|$mode" = 'volume|true|local|' ] || return 1
        [[ $volume =~ ^[0-9a-f]{64}$ ]] || return 1
        docker volume inspect "$volume" >"$dir/volume-$volume.json" \
            2>>"$dir/auth.err" || return 1
        paths+="${paths:+$'\n'}$path"
        volumes+="${volumes:+$'\n'}$volume"
    done <"$dir/observed.mounts"
    printf '%s' "$paths" >"$dir/observed.paths" || return 1
    LC_ALL=C sort -o "$dir/observed.paths" "$dir/observed.paths" || return 1
    LC_ALL=C sort -o "$dir/volume.paths" "$dir/volume.paths" || return 1
    cmp -s "$dir/volume.paths" "$dir/observed.paths" || return 1
    record[id]=$id
    record[volumes]=$volumes
    record[resolved]=1
    record[state]=OWNED
    printf '%s\n' "$id" >"$dir/authenticated.id" &&
        printf '%s' "$volumes" >"$dir/authenticated.volumes"
}

owned_reconcile() {
    owned_slot "$1" || return 1
    local -n record=$1
    local id= dir=${record[dir]} bytes
    [ "${record[resolved]}" = 0 ] || return 0
    record[state]=UNCERTAIN
    if [ -s "${record[cid]}" ]; then
        IFS= read -r -d '' id <"${record[cid]}" || :
        bytes=$(wc -c <"${record[cid]}") || return 1
        [ "$bytes" -eq "${#id}" ] || return 1
        id=${id%$'\n'}
        [[ $id =~ ^[0-9a-f]{64}$ ]] || return 1
    else
        docker container ls -aq --no-trunc \
            --filter "label=stuntgres.jdbc.intent=${record[nonce]}" \
            >"$dir/candidates" 2>>"$dir/auth.err" || return 1
        id=$(cat "$dir/candidates") || return 1
        [[ $id =~ ^[0-9a-f]{64}$ ]] || return 1
    fi
    owned_authenticate "$1" "$id"
}

owned_create() {
    owned_slot "$1" || return 1
    local -n record=$1
    local pending=0 rc resolved=0
    local -a args
    [ "${record[state]}" = PREPARED ] || return 1
    mapfile -d '' -t args <"${record[dir]}/argv" || return 1
    trap 'pending=1' INT TERM
    if ! printf '%s\n' SUBMITTED >"${record[dir]}/state"; then
        trap interrupted INT TERM
        [ "$pending" = 0 ] || interrupted
        return 1
    fi
    if [ "$pending" != 0 ]; then
        trap interrupted INT TERM
        interrupted
    fi
    record[state]=SUBMITTED
    if docker "${args[@]}" >"${record[dir]}/create.out" 2>"$TARGET_DIR/docker.err"; then
        rc=0
    else
        rc=$?
    fi
    record[create_status]=$rc
    printf '%s\n' "$rc" >"${record[dir]}/create.status" || rc=1
    cp "$TARGET_DIR/docker.err" "${record[dir]}/create.err" || rc=1
    owned_reconcile "$1" && resolved=1
    trap interrupted INT TERM
    [ "$pending" = 0 ] || interrupted
    [ "$rc" = 0 ] && [ "$resolved" = 1 ]
}

owned_stop() {
    owned_slot "$1" || return 1
    local -n record=$1
    local dir=${record[dir]-} remaining= volume failed=0
    [ "${record[state]}" != EMPTY ] || return 0
    if [ "${record[state]}" != PREPARED ] && [ "${record[state]}" != RETIRED ]; then
        if ! owned_reconcile "$1"; then
            echo "run_mode: cleanup uncertain: $1 intent=$dir id=${record[id]-unknown}" >&2
            return 1
        fi
        record[state]=UNCERTAIN
        if ! remaining=$(docker container ls -aq --no-trunc --filter "id=${record[id]}" \
            2>>"$dir/remove.err"); then
            failed=1
        elif [ "$remaining" = "${record[id]}" ]; then
            if ! docker container rm -f -v "${record[id]}" >"$dir/remove.out" \
                2>>"$dir/remove.err"; then
                echo "run_mode: removal error; reconciling $1 id=${record[id]} intent=$dir" >&2
            fi
            remaining=$(docker container ls -aq --no-trunc --filter "id=${record[id]}" \
                2>>"$dir/remove.err") || failed=1
            [ -z "$remaining" ] || failed=1
        elif [ -n "$remaining" ]; then
            failed=1
        fi
        while IFS= read -r volume; do
            [ -n "$volume" ] || continue
            remaining=$(docker volume ls --format '{{.Name}}' --filter "name=^$volume$" \
                2>>"$dir/remove.err") || failed=1
            [ -z "$remaining" ] || failed=1
        done <<<"${record[volumes]}"
        if [ "$failed" != 0 ]; then
            echo "run_mode: cleanup failed: $1 intent=$dir id=${record[id]}" >&2
            return 1
        fi
    fi
    record[state]=RETIRED
    if ! rm -rf -- "$dir"; then
        echo "run_mode: cleanup failed: $1 private record=$dir" >&2
        return 1
    fi
    record=([state]=EMPTY [resolved]=0)
}

owned_stop_all() {
    local slot pending=0 failed=0
    trap 'pending=1' INT TERM
    for slot in "$@"; do
        owned_stop "$slot" || failed=1
    done
    trap interrupted INT TERM
    if [ "$failed" != 0 ]; then
        [ "$pending" = 0 ] || echo 'run_mode: interrupted during failed cleanup' >&2
        return 1
    fi
    [ "$pending" = 0 ] || interrupted
}

container_start() {
    local err=$TARGET_DIR/docker.err deadline facts port
    command -v docker >/dev/null 2>&1 || fail_start "docker is not installed"
    owned_prepare ORACLE database "$ORACLE_IMAGE" || fail_start \
        "docker run failed: cannot prepare ownership $(cat \
            "${ORACLE[dir]-$TARGET_DIR}/prepare.err" 2>/dev/null)"
    owned_create ORACLE || fail_start "docker run failed: $(tr '\n' ' ' <"$err")"
    docker start "${ORACLE[id]}" >/dev/null 2>"$err" ||
        fail_start "docker run failed: $(tr '\n' ' ' <"$err")"
    deadline=$((SECONDS + ORACLE_START_SECONDS))
    until docker exec "${ORACLE[id]}" pg_isready -q -h 127.0.0.1 -U "$ORACLE_USER" \
        -d "$ORACLE_DB" >/dev/null 2>&1; do
        [ "$SECONDS" -lt "$deadline" ] ||
            fail_start "the PostgreSQL container was not ready in $ORACLE_START_SECONDS s"
        sleep 0.1
    done
    facts=$(docker exec "${ORACLE[id]}" psql -X -At -h 127.0.0.1 -U "$ORACLE_USER" \
        -d "$ORACLE_DB" -c "$ORACLE_FACTS_SQL" 2>"$err") ||
        fail_start "cannot query the container: $(tr '\n' ' ' <"$err")"
    [ "$facts" = "$ORACLE_FACTS" ] ||
        fail_start "the container reports $facts, expected $ORACLE_FACTS"
    port=$(docker port "${ORACLE[id]}" 5432/tcp | head -n 1 | sed 's/.*://')
    [ -n "$port" ] || fail_start "the container publishes no port"
    PROPS+=("-Dstuntgres.test.host=127.0.0.1" "-Dstuntgres.test.port=$port"
        "-Dstuntgres.test.user=$ORACLE_USER" "-Dstuntgres.test.password=$ORACLE_PASSWORD"
        "-Dstuntgres.test.database=$ORACLE_DB")
}

container_stop() {
    owned_stop_all ORACLE
}
```

`tools/mode_reference.sh`:

```sh
# mode_reference.sh - reference mode: pgjdbc against the pinned PostgreSQL image.
. "$TOOLS/oracle_container.sh"

mode_start() {
    container_start
}

mode_stop() {
    owned_stop_all ORACLE || exit 3
}
```

`tools/mode_oracle.sh`:

```sh
# mode_oracle.sh - oracle mode: this driver through libpq 18 against the pinned
# PostgreSQL image.
. "$TOOLS/oracle_container.sh"
. "$TOOLS/libpq18.sh"

mode_start() {
    libpq18_ensure
    container_start
}

mode_stop() {
    owned_stop_all ORACLE LIBPQ18 || exit 3
}
```

`src/test/java/org/stuntgres/testing/ContainerBackend.java`:

```java
package org.stuntgres.testing;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * Reference and oracle mode: the PostgreSQL container that tools/oracle_container.sh
 * started. A test class gets a database of its own, created and dropped through an
 * administrative pgjdbc connection.
 */
final class ContainerBackend implements Backend {
    private final Mode mode = Mode.current();
    private final String host = Props.require("stuntgres.test.host");
    private final int port = Integer.parseInt(Props.require("stuntgres.test.port"));
    private final String user = Props.require("stuntgres.test.user");
    private final String password = Props.require("stuntgres.test.password");
    private final AtomicInteger counter = new AtomicInteger();
    private Connection admin;

    ContainerBackend() {
    }

    private synchronized Statement statement() throws SQLException {
        if (admin == null) {
            admin = DriverManager.getConnection("jdbc:postgresql://" + host + ":" + port + "/"
                + Props.require("stuntgres.test.database"), user, password);
        }
        return admin.createStatement();
    }

    @Override
    public synchronized TestDatabase acquire() throws SQLException {
        String name = String.format("t%05d", counter.incrementAndGet());
        try (Statement statement = statement()) {
            statement.execute("CREATE DATABASE \"" + name + "\"");
        }
        return new TestDatabase(mode, host, port, name, user, password);
    }

    @Override
    public synchronized void release(TestDatabase database) throws SQLException {
        try (Statement statement = statement()) {
            statement.execute("DROP DATABASE \"" + database.name() + "\" WITH (FORCE)");
        }
    }

    @Override
    public synchronized void close() {
        if (admin != null) {
            try {
                admin.close();
            } catch (SQLException e) {
                // The container is removed by the script anyway.
            }
            admin = null;
        }
    }
}
```

### 10.4 libpq 18 for oracle and server mode (TEST-01B)

Decision: both modes use the libpq of the pinned image, version 18.6, so that the
functions libpq 16 lacks are tested and every feature flag of 4.3 is true. The host's
`/lib/x86_64-linux-gnu/libpq.so.5` (16.15 here) is not used. The fallback the part
record allowed was not needed.

**(measured, experiment 3; the same finding as CPYTHON-DESIGN-PQ)** `libpq.so.5.18`
copied out of the image does not load by itself on Ubuntu 24.04: `libldap-2.5.so.0:
cannot open shared object file`. Its other dependencies exist on the host.
`libldap-2.5.so.0` needs `liblber-2.5.so.0`, which the host also lacks. Opening
`liblber-2.5.so.0`, then `libldap-2.5.so.0`, then `libpq.so.5.18` by absolute path works
inside the JVM: the dynamic linker satisfies a `DT_NEEDED` entry from an object that is
already loaded under the same soname. Nothing is installed and no search path is
changed. That is what the dependency list of the loader's test seam is for.

`tools/libpq18.sh` copies the three files to `target/libpq18` unless
`target/libpq18/image.txt` already names the pinned image. It sources the existing
ownership helper only if absent, so sourcing oracle mode twice cannot reset a slot,
and future server mode needs no additional file or §10.5 change. Extraction uses
`owned_prepare LIBPQ18 libpq18 <image>` then the single `owned_create LIBPQ18`;
it never starts the container. Each `docker cp -L <full-id>:/usr/lib/<triplet>/<file>
target/libpq18/<file>` uses the globally authenticated extraction ID. The stamp is
published only after the three actual copies and successful shared retirement.

The libpq EXIT handler deliberately composes the known runner contract: capture
incoming status, disable its own EXIT trap, attempt extraction stop **first**, then
invoke existing runner `cleanup` even on extraction failure. Database cleanup may
itself exit 3, so the reverse ordering would lose extraction. Remembered extraction
failure also exits 3 even if runner cleanup is already `STOPPED`; otherwise preserve
the incoming status. Oracle's aggregate `mode_stop` covers direct normal/interrupt
cleanup, and this idempotent EXIT fallback also covers future server startup errors.
No permanent INT/TERM replacement or evaluation of arbitrary trap strings is used.

`<triplet>` is `x86_64-linux-gnu` or `aarch64-linux-gnu` by `uname -m` (`x86_64` was
run). It then creates the empty file `target/pgpass` with mode 0600, exports
`PGPASSFILE` (a real libpq reads the password file of the user and complains about loose
permissions) and appends the three test-seam properties. The complete file:

```sh
# libpq18.sh - sourced by mode_oracle.sh and mode_server.sh.
# libpq 18 for the modes that test the driver through a real libpq: the library of
# the pinned image and the two libraries it needs that Ubuntu 24.04 lacks, copied to
# target/libpq18. Nothing is installed and no search path is changed: the loader
# opens the three files by absolute path, dependencies first.

if ! declare -F owned_prepare >/dev/null; then
    . "$TOOLS/oracle_container.sh"
fi
LIBPQ18_FILES="liblber-2.5.so.0 libldap-2.5.so.0 libpq.so.5.18"

libpq18_stop() {
    owned_stop_all LIBPQ18
}

libpq18_exit() {
    local incoming=$? failed=0
    trap - EXIT
    libpq18_stop || failed=1
    cleanup || failed=1
    [ "$failed" = 0 ] || exit 3
    exit "$incoming"
}
trap libpq18_exit EXIT

# Copy the files unless target/libpq18/image.txt names the pinned image already,
# then append the loader's test-seam properties to PROPS.
libpq18_ensure() {
    local image dest stamp triplet file list=""
    image=$(cat "$TOOLS/oracle-image.txt")
    dest=$TARGET_DIR/libpq18
    stamp=$dest/image.txt
    case $(uname -m) in
        x86_64) triplet=x86_64-linux-gnu ;;
        aarch64) triplet=aarch64-linux-gnu ;;
        *) fail_start "no libpq 18 for $(uname -m)" ;;
    esac
    if [ ! -f "$stamp" ] || [ "$(cat "$stamp")" != "$image" ]; then
        command -v docker >/dev/null 2>&1 || fail_start "docker is not installed"
        mkdir -p "$dest"
        owned_prepare LIBPQ18 libpq18 "$image" || fail_start \
            "docker create failed: cannot prepare ownership $(cat \
                "${LIBPQ18[dir]-$TARGET_DIR}/prepare.err" 2>/dev/null)"
        owned_create LIBPQ18 ||
            fail_start "docker create failed: $(tr '\n' ' ' <"$TARGET_DIR/docker.err")"
        for file in $LIBPQ18_FILES; do
            docker cp -L "${LIBPQ18[id]}:/usr/lib/$triplet/$file" "$dest/$file" \
                >/dev/null 2>&1 || fail_start "cannot copy $file out of the image"
        done
        libpq18_stop || fail_start "cannot remove the libpq 18 extraction container"
        printf '%s' "$image" >"$stamp"
    fi
    for file in $LIBPQ18_FILES; do
        list=$list${list:+:}$dest/$file
    done
    # A real libpq reads the password file; point it at an empty private one.
    (umask 077 && : >"$TARGET_DIR/pgpass")
    export PGPASSFILE=$TARGET_DIR/pgpass
    PROPS+=("-Dstuntgres.test.native.shim=$TARGET_DIR/native/libstuntgres_jni.so"
        "-Dstuntgres.test.native.library=$list" "-Dstuntgres.test.native.prefix=PQ")
}
```

### 10.5 Server mode (TEST-01C)

Facts of the wire server that shape this mode (`cmd/stuntgres/README.md` "Operation",
`pgserver/README.md` "Configuration and ownership", `internal/serverauth/users.go`
function `Load`, `internal/serverauth/password_cost_reduced.go`):

- Accounts come from a user file with records `name:$pbkdf2-sha256$i=<n>$<salt>$<key>:
  <db1>,<db2>,...`; the file must be mode 0600. The build tag `stuntgres_reduced_kdf`
  lowers the PBKDF2 cost from 600000 to 4096 iterations for test servers. Password and
  salt of the test account are constants, so the record is a constant of the script (no
  tool is needed to compute it).
- The served databases are exactly those the user file grants; each is an engine of its
  own with its own roles. A database created with SQL cannot be connected to.
- `serve -l 127.0.0.1:0` binds an ephemeral port and prints one JSON line when ready:
  `{"tstamp":...,"severity":"INFO","message":"server started","address":"127.0.0.1:<port>","databases":[...]}`.
  SQL errors are logged to standard output too, so it goes to a file.
- Authentication is a cleartext password; pgjdbc and libpq both connect **(measured)**.

**(measured)** A server costs 3 ms and 3 MB per served database at start:

| Databases | 1 | 16 | 64 | 256 | 512 | 1024 |
|---|---|---|---|---|---|---|
| start until "server started" | 0.10 s | 0.14 s | 0.25 s | 0.83 s | 1.6 s | 3.3 s |
| resident memory | 65 MB | 106 MB | 249 MB | 830 MB | 1.6 GB | 3.1 GB |

Decision: **a rolling pool of 64 databases.** The user file grants `t000` to `t063`.
A test class gets the next unused one; when all are used the server is replaced by a
new process (same user file, 64 fresh engines; the numeric ephemeral port may repeat).
Memory stays at a quarter of a gigabyte however many test classes the suite has.
`release` does nothing: it never returns a database to the pool or resets its engine.

| **(measured, 200 rounds)** | Server mode |
|---|---|
| acquire | 0.0 ms median; 172 ms when a new server starts (every 64th) |
| connect, create a table, insert a row, close | 1.6 ms |
| whole round | 5.2 ms |

Who does what: `tools/mode_server.sh` builds the server and publishes one fresh,
invocation-private directory and its retained device/inode/descriptor identity.
`ServerBackend` alone launches and retires actual foreground `Process` generations.
Each generation has its own log, prelaunch intent and CLI JSON pidfile; only a positive
wait on that exact Java child permits its completion receipt. The shell is a bounded,
authenticated fallback, not another process owner. It never adopts another invocation's
resources. Unknown completion or launch authority retains private evidence and exits 3;
there is no promise to recover resources after abrupt loss of every owner.

```sh
# cwd: repository root
go build -tags stuntgres_reduced_kdf -o bindings/jdbc/target/stuntgres \
    ./cmd/stuntgres
target/stuntgres serve -l 127.0.0.1:0 -u <workdir>/users \
    -p <workdir>/stuntgres-<n>.pidfile > <workdir>/server-<n>.log 2>&1
```

**(measured)** The build takes about 50 s cold and well under a second when nothing
changed; a server-mode run with the scratch tests 1.8 s.

The shell prepares the account; the JVM starts servers because generations must turn
over during the run. Source unchanged `libpq18.sh` first: its EXIT composition retires
extraction before runner/server cleanup and preserves extraction failure as status 3.
There is one backend, not a helper registry, separate supervisor or second pool.

Ownership and handoff:

- Checked `umask 077; mktemp -d` creates the private 0700 directory, publishes the exact
  pathname immediately, then records device/inode and opens its directory descriptor.
  Both pathname and descriptor must still identify the original inode; symlinks and
  replacements are refused. Checked users creation/chmod grants only t000 through t063
  with mode 0600. Preparation failure retains the slot; it never adopts a collision.
- INT/TERM are deferred across preparation/publication. Before properties can reach a
  JVM, write backend.intent, prearm backend.retiring and arm the shell slot. Install
  the current-function-aware handler before consuming pending. Disarm in the actual
  pending-consumption and preparation-error branches before interrupted/fail_start.
  While the current function is mode_start, its trap also disarms: it has not returned
  and no consumer received authority. After return the same trap must NEVER disarm
  potentially live JVM authority. Confirmed private cleanup preserves130 for signals
  and3 for preparation error; cleanup uncertainty remains3.
- After handoff, a missing backend or pidfile does not prove no launch. The unique
  backend creates `backend.claim` and registers a JVM shutdown hook using the same
  nonthrowing `close` as JUnit. No second constructor or owner may launch. Failed hook
  registration, SIGKILL or abrupt owner loss cannot manufacture terminal closure.
- The ownership monitor protects only busy/launch-permission/terminal metadata. All
  Process operations, waits, probes, database/socket/log/filesystem I/O and reporting
  run unlocked. A competing acquire fails; its owner releases the brief metadata claim
  in finally. Close publishes volatile cancellation first, then polls for the claim
  outside the monitor with a monotonic bound. It never waits under the monitor.
- Launch permission reserved before close can still cross `ProcessBuilder.start`.
  Its prelaunch intent remains outstanding until that same owner retires or retains
  the child. No permission is granted after close. There is no atomic OS-start theorem.
  Startup and pre-lease checkpoints observe cancellation before exposing an endpoint.

Readiness and rolling generations:

- Retain exactly the actual `Process` returned by foreground `builder.start`, assigning
  it immediately. Create the fresh log and numbered intent before start. Failed start
  retains intent/diagnostics and failure status, never a counterfeit completion receipt.
  The single outer acquire catch retires this retained child on postlaunch checked,
  unchecked and Error failures, preserving the original primary and suppressed errors.
- Remove inherited `STUNTGRES_READY_FD` from the launch environment; the existing runner
  also sanitizes PG*/STUNTGRES_* before sourcing. No detached `start` or FD3 protocol.
  Recognize only the complete anchored INFO/server-started JSON record from this fresh
  generation's log, with loopback endpoint and the exact 64-database list. Partial,
  SQL-embedded, stale-generation or dead-process text cannot alone admit a lease.
- Use a monotonic 60-second admission budget and explicit cancellation/liveness checks.
  Reserve remaining budget for the actual authenticated pgjdbc TCP probe of t000:
  `SELECT current_database(), current_user` must return exactly t000/stuntgres, one row.
  Connection/login/socket/query/cancel timeouts are nonzero and bounded. Check current
  Process liveness, cancellation and deadline again after the probe before publishing
  ready/port. Library metadata is not connection health; no future-availability claim.
- Give t000 through t063 once each. A probe consumes no lease, release grants no reuse,
  and a dead/unready current generation fails rather than silently losing its state by
  replacement. Grant 65 follows confirmed old-child retirement and starts at fresh t000
  on a new actual generation; no assertion requires numeric port inequality.

Retirement, receipts and visible failure:

- Invalidate ready before retirement. Request graceful destroy/TERM and bounded wait
  against monotonic time; if unobserved, classify forced termination as failed abort,
  attempt force and bounded wait again. Only `waitFor` returning true is completion.
  `isAlive`, vanished PID/lock, CLI stop success and elapsed time are not substitutes.
  Publish `generation-N.complete` only after that wait. Retain the Process/capture and
  prohibit replacement if completion or receipt publication remains unconfirmed.
- One interruption history belongs to each close caller, spanning ownership waiting
  and actual retirement; unrelated callers never share/reset it. Temporarily clear
  interruption for bounded retirement, continue after InterruptedException, and restore
  status at every normal/error/early caller exit. Combined observations greater than
  one are sticky failure3 even when later wait confirms completion. Destroy/force/wait
  errors, nonzero exit, forced abort and log/receipt/reporting failures likewise block
  terminal closure, preserving original primary/suppressed failures and actual Process.
  Per-caller history allocation occurs inside close's nonthrowing Throwable boundary.
  Retain incoming interruption in a primitive so allocation/reporting failure cannot
  bypass status restoration; mark closing uncertainty before attempting diagnostics.
- Close is permanent, nonthrowing and idempotent. Repeated close can retry retained
  retirement, never erase the first failure. Ownership-wait timeout/repeated interrupts
  remain uncertain. The exclusive owner writes and atomically moves `backend.closed`
  outside the monitor, then commits terminal metadata while still busy; no duplicate
  close can observe terminal publication as finished while publication remains busy.
- The shell-prearmed `backend.retiring` guard blocks release until removed after actual
  failure-free closure and relinquishing busy. A concurrent close timeout keeps guard
  and diagnostic sticky, even if reporting fails. The guard only blocks release; its
  presence or absence NEVER proves retirement. Failed/abrupt final guard removal keeps
  uncertainty visible. Terminal receipt plus every actual-wait receipt are still needed.
- For unresolved invocation-local intents only, fallback calls this built binary's
  supported `stop -p stuntgres-N.pidfile`, capturing diagnostics. The CLI authenticates
  JSON pid/executable/start_time and lifetime lock, pins the incarnation and stops it.
  It does not reap Java's child or revoke Java launch authority. Missing, stale,
  malformed or inaccessible identity is uncertainty; fallback success alone can never
  authorize deletion. Never parse raw PID bytes or signal command-name matches.
- Armed release requires genuine `backend.closed`, every numbered intent's completion
  receipt, absent retiring guard and no `backend.failed`. Before handoff only the known
  unarmed shell state proves no backend received authority. Failed failure-marker I/O
  cannot convert missing terminal evidence or a retained guard into successful closure.
- Delete only the exact owned inode, through its retained directory FD; recheck pathname
  identity before rmdir. Clear the shell slot only after successful private retirement.
  Failed/partial deletion retains slot/diagnostic and exits 3; failed filesystem work is
  not promised to preserve every byte. Successful repeat stop is harmless. `mode_stop`
  must exit 3 on uncertainty, not return an ignored error through the existing runner.
- Consumer 0/19 survive only successful cleanup. INT and TERM independently yield 130
  only after confirmed cleanup; uncertainty or repeated cleanup interruption yields 3.
  Normal JUnit, consumer failure, JVM shutdown and group INT/TERM remain independent
  lifecycle obligations. No finite OS/I/O/daemon termination guarantee is asserted.

`tools/mode_server.sh`:

```sh
# mode_server.sh - invocation-owned server mode, sourced by run_mode.sh.
. "$TOOLS/libpq18.sh"

SERVER_POOL=64
SERVER_WORKDIR=
SERVER_ID=
SERVER_FD=
SERVER_ARMED=0
SERVER_VERIFIER='$pbkdf2-sha256$i=4096$c3R1bnRncmVzLWpkYmMtMA$'
SERVER_VERIFIER+='UpbRp90l4rST2l0vzUE9y9lS6F5yUM1/kPUl1yF19zQ'

server_identity() {
    [ -n "$SERVER_WORKDIR" ] && [ ! -L "$SERVER_WORKDIR" ] &&
        [ -d "$SERVER_WORKDIR" ] &&
        [ "$(stat -Lc '%d:%i' -- "$SERVER_WORKDIR")" = "$SERVER_ID" ] &&
        [ "$(stat -Lc '%d:%i' -- "/proc/$$/fd/$SERVER_FD")" = "$SERVER_ID" ]
}

# Called with INT/TERM deferred until the slot and descriptor are published.
server_prepare() {
    local names=t000 i
    SERVER_WORKDIR=$(umask 077; mktemp -d "$TARGET_DIR/server-XXXXXXXXXXXXXXXXXXXXXXXX") ||
        return 1
    SERVER_ID=$(stat -Lc '%d:%i' -- "$SERVER_WORKDIR") || return 1
    exec {SERVER_FD}<"$SERVER_WORKDIR" || return 1
    server_identity || return 1
    for ((i = 1; i < SERVER_POOL; i++)); do
        names=$names,$(printf 't%03d' "$i")
    done
    (umask 077; printf 'stuntgres:%s:%s\n' "$SERVER_VERIFIER" "$names" \
        >"$SERVER_WORKDIR/users") || return 1
    chmod 600 "$SERVER_WORKDIR/users" || return 1
}

# No PID parsing or raw signalling: this is only the CLI's authenticated fallback.
server_fallback() {
    local intent number failed=0
    for intent in "$SERVER_WORKDIR"/generation-*.intent; do
        [ -e "$intent" ] || continue
        number=${intent##*/generation-}
        number=${number%.intent}
        case $number in ''|*[!0-9]*) failed=1; continue ;; esac
        [ ! -L "$intent" ] && [ -f "$intent" ] || { failed=1; continue; }
        [ ! -e "$SERVER_WORKDIR/generation-$number.complete" ] || continue
        "$TARGET_DIR/stuntgres" stop -p "$SERVER_WORKDIR/stuntgres-$number.pidfile" \
            >>"$SERVER_WORKDIR/fallback.log" 2>&1 || failed=1
        # Stop success is not Java wait completion or terminal launch authority.
        failed=1
    done
    [ "$failed" = 0 ]
}

# The terminal receipt promises no future launch; each intent needs its own receipt.
server_resolved() {
    local intent number count=0 terminal
    [ ! -e "$SERVER_WORKDIR/backend.retiring" ] &&
        [ ! -L "$SERVER_WORKDIR/backend.retiring" ] || return 1
    [ ! -L "$SERVER_WORKDIR/backend.closed" ] &&
        [ -f "$SERVER_WORKDIR/backend.closed" ] || return 1
    IFS= read -r terminal <"$SERVER_WORKDIR/backend.closed" || return 1
    [[ $terminal =~ ^(0|[1-9][0-9]*)$ ]] || return 1
    for intent in "$SERVER_WORKDIR"/generation-*.intent; do
        [ -e "$intent" ] || continue
        number=${intent##*/generation-}
        number=${number%.intent}
        [[ $number =~ ^[1-9][0-9]*$ ]] || return 1
        [ "$number" -le "$terminal" ] || return 1
        [ ! -L "$intent" ] && [ -f "$intent" ] || return 1
        [ ! -L "$SERVER_WORKDIR/generation-$number.complete" ] &&
            [ -f "$SERVER_WORKDIR/generation-$number.complete" ] || return 1
        count=$((count + 1))
    done
    [ "$count" = "$terminal" ] && [ ! -e "$SERVER_WORKDIR/backend.failed" ]
}

server_clear() {
    local anchor
    [ -n "$SERVER_WORKDIR" ] || return 0
    server_identity || return 1
    if [ "$SERVER_ARMED" = 1 ]; then
        server_resolved || { server_fallback; return 1; }
    fi
    server_identity || return 1
    anchor=/proc/$$/fd/$SERVER_FD
    # Delete contents through the retained directory inode, never a replaced path.
    (shopt -s dotglob nullglob; local -a entries=("$anchor"/*)
        [ "${#entries[@]}" = 0 ] || rm -rf -- "${entries[@]}") || return 1
    server_identity || return 1
    rmdir -- "$SERVER_WORKDIR" || return 1
    exec {SERVER_FD}<&- || return 1
    SERVER_WORKDIR=
    SERVER_ID=
    SERVER_FD=
    SERVER_ARMED=0
}

mode_start() {
    local pending=0 rc=0 err
    libpq18_ensure
    command -v go >/dev/null 2>&1 || fail_start "go is not installed"
    (cd "$REPO_ROOT" && go build -tags stuntgres_reduced_kdf \
        -o "$TARGET_DIR/stuntgres" ./cmd/stuntgres) \
        >"$TARGET_DIR/go-build.err" 2>&1 || {
            err=$(tail -n 5 "$TARGET_DIR/go-build.err" | tr '\n' ' ')
            fail_start "go build ./cmd/stuntgres failed: $err"
        }
    trap 'pending=1' INT TERM
    server_prepare || rc=1
    if [ "$rc" = 0 ]; then
        # Arm before any JVM can receive the directory property, even before launch.
        (umask 077; printf 'armed\n' >"$SERVER_WORKDIR/backend.intent") || rc=1
        (umask 077; printf 'closing\n' >"$SERVER_WORKDIR/backend.retiring") || rc=1
        if [ "$rc" = 0 ]; then
            SERVER_ARMED=1
            PROPS+=("-Dstuntgres.test.server.binary=$TARGET_DIR/stuntgres"
                "-Dstuntgres.test.server.workdir=$SERVER_WORKDIR"
                "-Dstuntgres.test.server.pool=$SERVER_POOL"
                "-Dstuntgres.test.host=127.0.0.1"
                "-Dstuntgres.test.user=stuntgres" "-Dstuntgres.test.password=stuntgres")
        fi
    fi
    # A trap still running inside mode_start has not handed authority to a consumer.
    trap 'if [ "${FUNCNAME[0]-}" = mode_start ]; then SERVER_ARMED=0; fi; interrupted' INT TERM
    if [ "$pending" != 0 ]; then
        SERVER_ARMED=0
        interrupted
    fi
    if [ "$rc" != 0 ]; then
        SERVER_ARMED=0
        fail_start "cannot prepare private server evidence: $SERVER_WORKDIR"
    fi
}

mode_stop() {
    local pending=0 failed=0
    trap 'pending=$((pending + 1))' INT TERM
    server_clear || failed=1
    trap interrupted INT TERM
    [ "$pending" -lt 2 ] || failed=1
    if [ "$failed" != 0 ]; then
        echo "run_mode: server cleanup uncertain; retained $SERVER_WORKDIR" >&2
        [ "$pending" = 0 ] || echo 'run_mode: interrupted during failed server cleanup' >&2
        exit 3
    fi
    [ "$pending" = 0 ] || interrupted
    return 0
}
```

`src/test/java/org/stuntgres/testing/ServerBackend.java`:

```java
package org.stuntgres.testing;

import java.io.File;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.nio.file.StandardCopyOption;
import java.nio.file.StandardOpenOption;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Properties;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Owns the foreground server and gives each class one of 64 fresh database engines. */
final class ServerBackend implements Backend {
    private static final long START_NANOS = TimeUnit.SECONDS.toNanos(60);
    private static final long STOP_NANOS = TimeUnit.SECONDS.toNanos(30);
    private static final long ABORT_NANOS = TimeUnit.SECONDS.toNanos(5);
    private static final Pattern STARTED = Pattern.compile(
        "(?m)^\\{\\\"tstamp\\\":\\\"[^\\\"\\r\\n]+\\\",\\\"severity\\\":\\\"INFO\\\","
        + "\\\"message\\\":\\\"server started\\\","
        + "\\\"address\\\":\\\"127\\.0\\.0\\.1:(\\d{1,5})\\\","
        + "\\\"databases\\\":(\\[[^\\r\\n]*\\])\\}\\n");

    private final String binary = Props.require("stuntgres.test.server.binary");
    private final Path workdir = Paths.get(Props.require("stuntgres.test.server.workdir"));
    private final int pool = Integer.parseInt(Props.require("stuntgres.test.server.pool"));
    private final String host = Props.require("stuntgres.test.host");
    private final String user = Props.require("stuntgres.test.user");
    private final String password = Props.require("stuntgres.test.password");
    private final String databases;
    private Process process;
    private Path log;
    private Path complete;
    private boolean observed;
    private boolean ready;
    private final Object ownership = new Object();
    private boolean busy;
    private volatile boolean closed;
    private volatile boolean closeUncertain;
    private volatile boolean terminal;
    private Throwable failure;
    private int generation;
    private int used;
    private int port;

    ServerBackend() throws IOException {
        if (pool != 64 || !"127.0.0.1".equals(host)) {
            throw new IOException("server mode requires the loopback rolling64 contract");
        }
        Files.createFile(workdir.resolve("backend.claim"));
        StringBuilder names = new StringBuilder("[");
        for (int i = 0; i < pool; i++) {
            if (i != 0) {
                names.append(',');
            }
            names.append('"').append(String.format("t%03d", i)).append('"');
        }
        databases = names.append(']').toString();
        Runtime.getRuntime().addShutdownHook(
            new Thread(this::close, "jdbc-server-retirement"));
    }

    // Only claim/publication fields use this monitor; no external work runs inside it.
    private boolean claim() {
        synchronized (ownership) {
            if (busy || closed) {
                return false;
            }
            busy = true;
            return true;
        }
    }

    private void relinquish() {
        synchronized (ownership) {
            busy = false;
        }
    }

    private void reserveLaunch() throws IOException {
        boolean allowed;
        synchronized (ownership) {
            allowed = !closed;
        }
        if (!allowed) {
            throw new InterruptedIOException("server launch cancelled by close");
        }
    }

    private static Throwable merge(Throwable primary, Throwable extra) {
        if (primary == null) {
            return extra;
        }
        if (primary != extra) {
            primary.addSuppressed(extra);
        }
        return primary;
    }

    private void remember(Throwable cause) {
        failure = merge(failure, cause);
        try {
            Files.writeString(workdir.resolve("backend.failed"), failure.toString() + "\n",
                StandardCharsets.UTF_8, StandardOpenOption.CREATE, StandardOpenOption.APPEND);
        } catch (IOException | RuntimeException | Error reporting) {
            failure = merge(failure, reporting);
        }
        // An absent terminal receipt is the fallback even when reporting itself fails.
    }

    private void checkpoint(long deadline) throws IOException {
        if (closed || Thread.currentThread().isInterrupted()) {
            throw new InterruptedIOException("server startup cancelled; capture: " + log);
        }
        if (!process.isAlive()) {
            throw new IOException("server exited before admission; capture: " + log);
        }
        if (System.nanoTime() >= deadline) {
            throw new IOException("server admission timed out; capture: " + log);
        }
    }

    private int awaitReady() throws IOException {
        long deadline = System.nanoTime() + START_NANOS;
        SQLException lastProbe = null;
        for (;;) {
            try {
                checkpoint(deadline);
                String text = Files.readString(log, StandardCharsets.UTF_8);
                Matcher match = STARTED.matcher(text);
                while (match.find()) {
                    if (!databases.equals(match.group(2))) {
                        continue;
                    }
                    int candidate = Integer.parseInt(match.group(1));
                    if (candidate < 1 || candidate > 65535) {
                        throw new IOException("invalid server address; capture: " + log);
                    }
                    checkpoint(deadline);
                    // Reserve four seconds for bounded login, socket/query and close work.
                    if (deadline - System.nanoTime() < TimeUnit.SECONDS.toNanos(4)) {
                        throw new IOException("server admission budget exhausted; capture: " + log);
                    }
                    try {
                        probe(candidate);
                        checkpoint(deadline);
                        return candidate;
                    } catch (SQLException unavailable) {
                        lastProbe = unavailable;
                    }
                }
                checkpoint(deadline);
                Waits.pause(5);
            } catch (IOException startup) {
                if (lastProbe != null) {
                    startup.addSuppressed(lastProbe);
                }
                throw startup;
            }
        }
    }

    private void probe(int candidate) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("user", user);
        properties.setProperty("password", password);
        properties.setProperty("connectTimeout", "1");
        properties.setProperty("loginTimeout", "1");
        properties.setProperty("socketTimeout", "1");
        properties.setProperty("cancelSignalTimeout", "1");
        properties.setProperty("sslmode", "disable");
        properties.setProperty("gssEncMode", "disable");
        String url = "jdbc:postgresql://127.0.0.1:" + candidate + "/t000";
        try (Connection connection = DriverManager.getConnection(url, properties);
                Statement statement = connection.createStatement()) {
            statement.setQueryTimeout(1);
            try (ResultSet result = statement.executeQuery(
                    "SELECT current_database(), current_user")) {
                if (!result.next() || !"t000".equals(result.getString(1))
                        || !user.equals(result.getString(2)) || result.next()) {
                    throw new SQLException("server admission returned unexpected connection facts");
                }
            }
        }
    }

    private void spawn() throws IOException {
        Throwable retirement = retire(null);
        if (retirement != null || process != null || failure != null) {
            throw new IOException("previous server retirement failed; retained " + workdir,
                retirement == null ? failure : retirement);
        }
        generation++;
        log = workdir.resolve("server-" + generation + ".log");
        complete = workdir.resolve("generation-" + generation + ".complete");
        observed = false;
        Files.createFile(log);
        Files.createFile(workdir.resolve("generation-" + generation + ".intent"));
        ProcessBuilder builder = new ProcessBuilder(binary, "serve", "-l", "127.0.0.1:0",
            "-u", workdir.resolve("users").toString(),
            "-p", workdir.resolve("stuntgres-" + generation + ".pidfile").toString());
        builder.environment().remove("STUNTGRES_READY_FD");
        builder.redirectErrorStream(true);
        builder.redirectOutput(ProcessBuilder.Redirect.appendTo(log.toFile()));
        builder.redirectInput(new File("/dev/null"));
        reserveLaunch();
        process = builder.start();
        port = awaitReady();
        used = 0;
        ready = true;
    }

    // Only waitFor returning true establishes completion, never isAlive or a PID file.
    private Throwable awaitCompletion(long deadline, Throwable primary, int[] interrupts) {
        while (!observed && System.nanoTime() < deadline) {
            try {
                long remaining = Math.max(1, deadline - System.nanoTime());
                observed = process.waitFor(remaining, TimeUnit.NANOSECONDS);
            } catch (InterruptedException interrupted) {
                interrupts[0]++;
                if (interrupts[0] > 1) {
                    primary = merge(primary, interrupted);
                }
            } catch (RuntimeException | Error waitFailure) {
                primary = merge(primary, waitFailure);
                break;
            }
        }
        return primary;
    }

    private Throwable retire(Throwable primary) {
        if (process == null) {
            ready = false;
            return primary;
        }
        int[] interrupts = {0};
        try {
            return retire(primary, interrupts);
        } finally {
            if (interrupts[0] != 0) {
                Thread.currentThread().interrupt();
            }
        }
    }

    // One caller owns this history across ownership waiting and actual retirement.
    private Throwable retire(Throwable primary, int[] interrupts) {
        ready = false;
        if (Thread.interrupted()) {
            interrupts[0]++;
        }
        Throwable cleanup = null;
        try {
            if (process != null && !observed) {
                try {
                    process.destroy();
                } catch (RuntimeException | Error termination) {
                    cleanup = merge(cleanup, termination);
                }
                cleanup = awaitCompletion(System.nanoTime() + STOP_NANOS, cleanup, interrupts);
                if (!observed) {
                    cleanup = merge(cleanup,
                        new IOException("server required forced abort: " + log));
                    try {
                        process.destroyForcibly();
                    } catch (RuntimeException | Error abort) {
                        cleanup = merge(cleanup, abort);
                    }
                    cleanup = awaitCompletion(System.nanoTime() + ABORT_NANOS, cleanup, interrupts);
                }
            }
            if (process != null && observed) {
                if (process.exitValue() != 0) {
                    cleanup = merge(cleanup,
                        new IOException("server exited unsuccessfully: " + log));
                }
                // This receipt is permitted only after waitFor confirmed this exact Process.
                if (!Files.exists(complete)) {
                    Files.createFile(complete);
                }
                process = null;
            } else if (process != null) {
                cleanup = merge(cleanup, new IOException("server completion unconfirmed: " + log));
            }
        } catch (IOException | RuntimeException | Error unexpected) {
            cleanup = merge(cleanup, unexpected);
        } finally {
            if (Thread.interrupted()) {
                interrupts[0]++;
            }
            if (interrupts[0] > 1) {
                cleanup = merge(cleanup, new IOException("repeated interruption retiring " + log));
            }
        }
        if (cleanup != null) {
            remember(cleanup);
        }
        return cleanup == null ? primary : merge(primary, cleanup);
    }

    /**
     * Grants the next unused engine; the 65th grant follows completed retirement.
     *
     * @return one database reserved for the calling class
     * @throws IOException if startup, cancellation or ownership retirement fails
     */
    @Override
    public TestDatabase acquire() throws IOException {
        if (!claim()) {
            throw new IOException("server backend is closed or already owned");
        }
        try {
            if (closed || failure != null) {
                throw new IOException("server backend unavailable; retained " + workdir, failure);
            }
            if (Thread.currentThread().isInterrupted()) {
                throw new InterruptedIOException("server acquisition cancelled");
            }
            if (process != null && (!ready || !process.isAlive())) {
                throw new IOException("current server generation died; capture: " + log);
            }
            if (process == null || used == pool) {
                spawn();
            }
            if (closed) {
                throw new InterruptedIOException("server acquisition cancelled by close");
            }
            return new TestDatabase(Mode.SERVER, host, port, String.format("t%03d", used++),
                user, password);
        } catch (IOException | RuntimeException | Error primary) {
            remember(primary);
            retire(primary);
            throw primary;
        } finally {
            relinquish();
        }
    }

    /**
     * Does not reuse a database: its engine belongs to its first class until retirement.
     *
     * @param database the class's completed lease
     */
    @Override
    public void release(TestDatabase database) {
        // Intentionally no pool return or reset.
    }

    /** Permanently revokes launch authority; cleanup failure is retained, never thrown. */
    @Override
    public void close() {
        closed = true;
        int incoming = Thread.interrupted() ? 1 : 0;
        int[] interrupts = null;
        boolean owned = false;
        long deadline = System.nanoTime() + START_NANOS + STOP_NANOS + ABORT_NANOS;
        try {
            interrupts = new int[] {incoming};
            while (!owned) {
                synchronized (ownership) {
                    if (terminal && !busy) {
                        return;
                    }
                    if (!busy) {
                        busy = true;
                        owned = true;
                    } else if (System.nanoTime() >= deadline) {
                        closeUncertain = true;
                        return;
                    }
                }
                if (!owned) {
                    if (Thread.interrupted()) {
                        interrupts[0]++;
                    }
                    Waits.pause(5);
                }
            }
            if (interrupts[0] > 1 || closeUncertain) {
                remember(new IOException("server close ownership wait failed: " + workdir));
            }
            retire(null, interrupts);
            if (process == null && failure == null) {
                Path pending = workdir.resolve("backend.closed.pending");
                Files.writeString(pending, generation + "\n", StandardCharsets.US_ASCII,
                    StandardOpenOption.CREATE_NEW);
                Files.move(pending, workdir.resolve("backend.closed"),
                    StandardCopyOption.ATOMIC_MOVE);
                synchronized (ownership) {
                    terminal = true;
                }
            }
        } catch (Throwable closing) {
            closeUncertain = true;
            synchronized (ownership) {
                terminal = false;
            }
            if (owned) {
                try {
                    remember(closing);
                } catch (Throwable reporting) {
                    // Prearmed intent and absent terminal receipt retain uncertainty.
                }
            }
        } finally {
            int observedInterrupts = interrupts == null ? incoming : interrupts[0];
            if (Thread.interrupted()) {
                observedInterrupts++;
            }
            if (observedInterrupts > 1) {
                closeUncertain = true;
            }
            if (owned) {
                if (closeUncertain) {
                    try {
                        remember(new IOException(
                            "concurrent close remained uncertain: " + workdir));
                    } catch (Throwable reporting) {
                        // The shell-prearmed retiring guard remains authoritative.
                    }
                }
                relinquish();
                if (terminal && !closeUncertain && failure == null) {
                    try {
                        Files.deleteIfExists(workdir.resolve("backend.retiring"));
                    } catch (Throwable reporting) {
                        try {
                            remember(reporting);
                        } catch (Throwable unavailable) {
                            // A retained guard blocks deletion even if reporting fails.
                        }
                    }
                }
            }
            if (observedInterrupts != 0) {
                Thread.currentThread().interrupt();
            }
        }
    }
}
```

Differences between the stuntgres server and PostgreSQL 18.6 that the scratch tests of
this design met **(measured)**: `server_version` is `18.0` and `serverVersion()` 180000
(docs/LIBSPQ.md 5.2); the error fields `F`, `L`, `R` are absent; no `DEBUG` notices with
`client_min_messages=debug5`; a session whose client vanished while it executes
`pg_sleep` ends at once. None is a statement or call sequence that succeeds on
PostgreSQL and fails or answers differently in a way the binding or a designed test
depends on, so no engine part was needed (rule D8). Tests assert none of these.

### 10.6 Support API (BUILD-02, TEST-01A)

Package `org.stuntgres.testing` under `src/test/java`.

| Name | Part | Purpose |
|---|---|---|
| `@UnitTest` | BUILD-02 | Class annotation: tag `unit`. The class needs no database and no real target library. |
| `Mode` | BUILD-02 | Enum `UNIT`, `REFERENCE`, `ORACLE`, `SERVER`, `NATIVE`; `Mode.current()` reads `stuntgres.test.mode`. |
| `Waits.until(long timeoutMillis, String what, BooleanSupplier condition)` | BUILD-02 | Bounded wait: checks the condition every 5 ms; `AssertionError` `timed out after <n> ms waiting for <what>` when it does not hold in time. |
| `ChildJvm.run(Class<?> mainClass, Map<String, String> properties, List<String> extraClassPath, String... arguments)` | BUILD-02 | Runs a main class in a fresh JVM (same JDK, same class path with `extraClassPath` in front, `-Xcheck:jni`), waits at most 60 s, returns exit code and combined output. For code with process-wide state: the loader. |
| `@DatabaseTest` | TEST-01A | Class annotation: tag `db` and the extension. The class gets a database of its own. |
| `@ReferenceToo` | TEST-01A | Class annotation: tag `reference`. The class also runs in reference mode. |
| `@NativeOnly` | TEST-01A | Class annotation: tag `native-only`. The class runs in native mode only. |
| `TestDatabase` | TEST-01A | What a test gets: `mode()`, `host()`, `port()`, `name()`, `user()`, `password()`, `conninfo()`, `jdbcUrl()`, `connect()`, `connect(Properties)`. |
| `DatabaseExtension` | TEST-01A | Acquires the class's `TestDatabase` before its first test and releases it after its last; resolves parameters of type `TestDatabase` in constructors, lifecycle methods and test methods. |
| `Backend`, `Props` | TEST-01A | The contract of a mode's backend (`acquire`, `release`, `close`); required system properties. |

How a test gets its connection facts:

```java
@DatabaseTest
class ConnExecTest {
    @Test
    void execReturnsTheLastResult(TestDatabase db) throws Exception {
        try (PqConnection conn = PqConnection.connect(db.conninfo())) {
            ...
        }
    }
}
```

- Below the JDBC layer (this foundation) a test uses `db.conninfo()`: a libpq connection
  string built with `Conninfo` from host, port, database, user, password and
  `sslmode=disable`. It raises `IllegalStateException` in reference mode, where no libpq
  is involved.
- From JDBC-DESIGN-CORE on a test uses `db.connect()`: a `java.sql.Connection` from
  `DriverManager` for `jdbc:postgresql://<host>:<port>/<database>` in reference mode
  (pgjdbc) and `jdbc:stuntgres://<host>:<port>/<database>` otherwise, with the
  properties `user` and `password`. One test body then serves all modes. In native mode
  `<host>` is the cluster name. (JDBC-DESIGN-CORE defines the driver so that it accepts
  exactly this URL and these two properties; until the driver exists `connect()` works
  in reference mode only.)
- The database is the class's own (10.3, 10.5, 10.8). Nested test classes share the
  database of their outermost class. The extension keeps the backend of the run in
  JUnit's root store and closes it when the run ends.

The backend classes are created by name (`ContainerBackend`, `ServerBackend`,
`NativeBackend`), because each belongs to its own part; a mode whose class does not
exist yet fails with `<MODE> mode is not available yet: class <name> is missing or
cannot be created`.

The complete files of BUILD-02:

```java
package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.Tag;

/** A test class that needs neither a database nor a real target library. */
@Target(ElementType.TYPE)
@Retention(RetentionPolicy.RUNTIME)
@Tag("unit")
public @interface UnitTest {
}
```

```java
package org.stuntgres.testing;

import java.util.Locale;

/** The test mode of the run: the value of {@code make check MODE=...}. */
public enum Mode {
    /** No database and no real target library. */
    UNIT,
    /** pgjdbc against PostgreSQL 18.6. */
    REFERENCE,
    /** This driver through libpq 18 against PostgreSQL 18.6. */
    ORACLE,
    /** This driver through libpq 18 against the stuntgres wire server. */
    SERVER,
    /** This driver through libspq. */
    NATIVE;

    /**
     * Returns the mode of this JVM (system property {@code stuntgres.test.mode}).
     *
     * @return the mode; UNIT when the property is absent
     */
    public static Mode current() {
        return valueOf(System.getProperty("stuntgres.test.mode", "unit").toUpperCase(Locale.ROOT));
    }
}
```

```java
package org.stuntgres.testing;

import java.util.concurrent.locks.LockSupport;
import java.util.function.BooleanSupplier;

/** Bounded waits. Tests never sleep for a fixed time to synchronize. */
public final class Waits {
    private Waits() {
    }

    /**
     * Waits until a condition holds, checking it every few milliseconds.
     *
     * @param timeoutMillis the bound
     * @param what names the condition in the failure message
     * @param condition the condition
     * @throws AssertionError when the condition does not hold in time
     */
    public static void until(long timeoutMillis, String what, BooleanSupplier condition) {
        long deadline = System.nanoTime() + timeoutMillis * 1_000_000L;
        while (!condition.getAsBoolean()) {
            if (System.nanoTime() > deadline) {
                throw new AssertionError("timed out after " + timeoutMillis + " ms waiting for "
                    + what);
            }
            pause(5);
        }
    }

    /** One step of a bounded polling loop. */
    static void pause(long millis) {
        LockSupport.parkNanos(millis * 1_000_000L);
    }
}
```

```java
package org.stuntgres.testing;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;

/**
 * Runs a main class in a fresh JVM. Tests of code that keeps state for the whole
 * process (the native loader) use it, because the test JVM is shared by all tests.
 */
public final class ChildJvm {
    /** What a child JVM left behind. */
    public static final class Outcome {
        private final int exitCode;
        private final String output;

        Outcome(int exitCode, String output) {
            this.exitCode = exitCode;
            this.output = output;
        }

        /**
         * Returns the exit code.
         *
         * @return the exit code of the JVM
         */
        public int exitCode() {
            return exitCode;
        }

        /**
         * Returns standard output and standard error, in the order written.
         *
         * @return the text
         */
        public String output() {
            return output;
        }
    }

    private ChildJvm() {
    }

    /** Single-invocation ownership, including failures after a successful start. */
    static class Completion {
        private final long timeout;
        private final TimeUnit unit;
        private Path output;
        private Process process;
        private boolean observed;
        private boolean interrupted;
        private boolean cleaned;
        private List<Throwable> failures;

        Completion(long timeout, TimeUnit unit) {
            this.timeout = timeout;
            this.unit = unit;
        }

        void started(Process child, Path capture) throws IOException {
        }

        void terminate(Process child) {
            child.destroyForcibly();
        }

        int await(Process child) throws InterruptedException {
            return child.waitFor();
        }

        void deleteOutput(Path capture) throws IOException {
            Files.deleteIfExists(capture);
        }

        final Throwable cleanup(Throwable primary) {
            interrupted |= Thread.interrupted();
            try {
                if (!cleaned) {
                    if (process != null && !observed) {
                        retire();
                    }
                    if (process == null || observed) {
                        cleaned = true;
                        if (output != null) {
                            try {
                                deleteOutput(output);
                            } catch (IOException | RuntimeException | Error failure) {
                                remember(failure);
                            }
                        }
                    }
                }
                return result(primary);
            } finally {
                interrupted |= Thread.interrupted();
                if (interrupted) {
                    Thread.currentThread().interrupt();
                }
            }
        }

        private void retire() {
            try {
                if (process.isAlive()) {
                    terminate(process);
                }
            } catch (RuntimeException | Error failure) {
                remember(failure);
                try {
                    process.destroyForcibly();
                } catch (RuntimeException | Error fallback) {
                    remember(fallback);
                    confirmAfterFailedTermination();
                    return;
                }
            }
            boolean direct = false;
            for (;;) {
                interrupted |= Thread.interrupted();
                try {
                    if (direct) {
                        process.waitFor();
                    } else {
                        await(process);
                    }
                    if (!process.isAlive()) {
                        observed = true;
                        return;
                    }
                    remember(new IOException("waiting did not confirm child JVM completion"));
                    if (direct) {
                        unconfirmed();
                        return;
                    }
                    direct = true;
                    process.destroyForcibly();
                } catch (InterruptedException failure) {
                    interrupted = true;
                    remember(failure);
                } catch (RuntimeException | Error failure) {
                    remember(failure);
                    if (direct) {
                        unconfirmed();
                        return;
                    }
                    direct = true;
                }
            }
        }

        private void confirmAfterFailedTermination() {
            for (;;) {
                interrupted |= Thread.interrupted();
                try {
                    // A failed termination request cannot justify an unbounded live wait.
                    observed = process.waitFor(0, TimeUnit.NANOSECONDS) && !process.isAlive();
                    break;
                } catch (InterruptedException failure) {
                    interrupted = true;
                    remember(failure);
                } catch (RuntimeException | Error failure) {
                    remember(failure);
                    break;
                }
            }
            if (!observed) {
                unconfirmed();
            }
        }

        private void unconfirmed() {
            remember(new IOException("child JVM completion is unconfirmed; capture retained"));
        }

        private void remember(Throwable failure) {
            if (failures == null) {
                failures = new ArrayList<>();
            }
            for (Throwable previous : failures) {
                if (previous == failure) {
                    return;
                }
            }
            failures.add(failure);
        }

        private Throwable result(Throwable primary) {
            Throwable result = primary;
            if (failures != null) {
                for (Throwable failure : failures) {
                    if (result == null) {
                        result = failure;
                    } else if (result != failure && !containsSuppressed(result, failure)) {
                        result.addSuppressed(failure);
                    }
                }
            }
            return result;
        }

        private static boolean containsSuppressed(Throwable primary, Throwable failure) {
            for (Throwable suppressed : primary.getSuppressed()) {
                if (suppressed == failure) {
                    return true;
                }
            }
            return false;
        }
    }

    /**
     * Runs {@code mainClass} with the class path of the test JVM.
     *
     * @param mainClass the class with the main method
     * @param properties system properties of the child
     * @param extraClassPath directories or jars put in front of the class path
     * @param arguments program arguments
     * @return exit code and output
     * @throws IOException when the JVM cannot be started or does not end in 60 s
     */
    public static Outcome run(Class<?> mainClass, Map<String, String> properties,
            List<String> extraClassPath, String... arguments) throws IOException {
        return run(mainClass, properties, extraClassPath,
            new Completion(60, TimeUnit.SECONDS), arguments);
    }

    static Outcome run(Class<?> mainClass, Map<String, String> properties,
            List<String> extraClassPath, Completion completion, String... arguments)
            throws IOException {
        List<String> command = new ArrayList<>();
        command.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
        command.add("--enable-native-access=ALL-UNNAMED");
        command.add("-Xcheck:jni");
        StringBuilder classPath = new StringBuilder();
        for (String entry : extraClassPath) {
            classPath.append(entry).append(':');
        }
        classPath.append(System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path")));
        command.add("-cp");
        command.add(classPath.toString());
        for (Map.Entry<String, String> property : properties.entrySet()) {
            command.add("-D" + property.getKey() + "=" + property.getValue());
        }
        command.add(mainClass.getName());
        for (String argument : arguments) {
            command.add(argument);
        }
        Path output = Files.createTempFile("stuntgres-child-", ".out");
        completion.output = output;
        Throwable primary = null;
        try {
            ProcessBuilder builder = new ProcessBuilder(command);
            builder.redirectErrorStream(true);
            builder.redirectOutput(output.toFile());
            Process process = builder.start();
            completion.process = process;
            completion.started(process, output);
            try {
                if (!process.waitFor(completion.timeout, completion.unit)) {
                    throw new IOException("the child JVM did not end in 60 s");
                }
                completion.observed = true;
            } catch (InterruptedException e) {
                completion.interrupted = true;
                throw new IOException("interrupted while waiting for the child JVM", e);
            }
            return new Outcome(process.exitValue(),
                new String(Files.readAllBytes(output), StandardCharsets.UTF_8));
        } catch (IOException | RuntimeException | Error failure) {
            primary = failure;
            throw failure;
        } finally {
            Throwable failure = completion.cleanup(primary);
            if (primary == null && failure != null) {
                if (failure instanceof IOException checked) {
                    throw checked;
                }
                if (failure instanceof RuntimeException unchecked) {
                    throw unchecked;
                }
                if (failure instanceof Error error) {
                    throw error;
                }
                throw new IOException("could not complete child JVM cleanup", failure);
            }
        }
    }
}
```

The complete files of TEST-01A:

```java
package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Inherited;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.extension.ExtendWith;

/**
 * A test class that needs a database. The class gets isolated database state of its
 * own: declare a parameter of type {@link TestDatabase} in the constructor, a
 * lifecycle method or a test method. Runs in oracle, server and native mode, and in
 * reference mode when the class also carries {@link ReferenceToo}.
 */
@Target(ElementType.TYPE)
@Retention(RetentionPolicy.RUNTIME)
@Inherited
@Tag("db")
@ExtendWith(DatabaseExtension.class)
public @interface DatabaseTest {
}
```

```java
package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Inherited;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.Tag;

/** Marks a {@link DatabaseTest} class whose tests also run through pgjdbc in reference mode. */
@Target(ElementType.TYPE)
@Retention(RetentionPolicy.RUNTIME)
@Inherited
@Tag("reference")
public @interface ReferenceToo {
}
```

```java
package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Inherited;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.Tag;

/** Marks a {@link DatabaseTest} class that runs in native mode only. */
@Target(ElementType.TYPE)
@Retention(RetentionPolicy.RUNTIME)
@Inherited
@Tag("native-only")
public @interface NativeOnly {
}
```

```java
package org.stuntgres.testing;

/** Hands out isolated database state for the mode of the run. */
interface Backend extends AutoCloseable {
    /**
     * Creates database state no other test class sees.
     *
     * @return the facts to connect to it
     * @throws Exception when the backend cannot provide it
     */
    TestDatabase acquire() throws Exception;

    /**
     * Removes what {@link #acquire()} created.
     *
     * @param database a value {@code acquire} returned
     * @throws Exception when removal fails
     */
    void release(TestDatabase database) throws Exception;

    /** Stops the backend. Never throws; may be called twice. */
    @Override
    void close();
}
```

```java
package org.stuntgres.testing;

/** System properties the mode scripts pass to the test JVM. */
final class Props {
    private Props() {
    }

    /**
     * Returns a property the mode script must have set.
     *
     * @param name the property name
     * @return its value
     */
    static String require(String name) {
        String value = System.getProperty(name);
        if (value == null || value.isEmpty()) {
            throw new IllegalStateException("system property " + name + " is not set; run the"
                + " tests with make -C bindings/jdbc check MODE=<mode>");
        }
        return value;
    }
}
```

```java
package org.stuntgres.testing;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.pq.Conninfo;

/** Isolated database state of one test class, with the facts needed to connect to it. */
public final class TestDatabase {
    private final Mode mode;
    private final String host;
    private final int port;
    private final String name;
    private final String user;
    private final String password;

    TestDatabase(Mode mode, String host, int port, String name, String user, String password) {
        this.mode = mode;
        this.host = host;
        this.port = port;
        this.name = name;
        this.user = user;
        this.password = password;
    }

    /**
     * Returns the mode of the run.
     *
     * @return the mode
     */
    public Mode mode() {
        return mode;
    }

    /**
     * Returns the host: an address, or in native mode the cluster name.
     *
     * @return the host
     */
    public String host() {
        return host;
    }

    /**
     * Returns the port.
     *
     * @return the port
     */
    public int port() {
        return port;
    }

    /**
     * Returns the database name.
     *
     * @return the name
     */
    public String name() {
        return name;
    }

    /**
     * Returns the role to connect as.
     *
     * @return the user name
     */
    public String user() {
        return user;
    }

    /**
     * Returns the password of {@link #user()}.
     *
     * @return the password
     */
    public String password() {
        return password;
    }

    /**
     * Returns the libpq connection string for {@code org.stuntgres.pq.PqConnection}.
     * Not available in reference mode.
     *
     * @return the connection string
     */
    public String conninfo() {
        if (mode == Mode.REFERENCE) {
            throw new IllegalStateException("no libpq connection in reference mode");
        }
        return new Conninfo().add("host", host).add("port", Integer.toString(port))
            .add("dbname", name).add("user", user).add("password", password)
            .add("sslmode", "disable").toString();
    }

    /**
     * Returns the JDBC URL: pgjdbc's in reference mode, this driver's otherwise.
     *
     * @return the URL without user and password
     */
    public String jdbcUrl() {
        String scheme = mode == Mode.REFERENCE ? "postgresql" : "stuntgres";
        return "jdbc:" + scheme + "://" + host + ":" + port + "/" + name;
    }

    /**
     * Opens a JDBC connection: through pgjdbc in reference mode, through this driver
     * otherwise.
     *
     * @return a new connection; the caller closes it
     * @throws SQLException when the connection fails
     */
    public Connection connect() throws SQLException {
        return connect(new Properties());
    }

    /**
     * Opens a JDBC connection with additional properties.
     *
     * @param extra properties added to user and password
     * @return a new connection; the caller closes it
     * @throws SQLException when the connection fails
     */
    public Connection connect(Properties extra) throws SQLException {
        Properties properties = new Properties();
        properties.putAll(extra);
        properties.setProperty("user", user);
        properties.setProperty("password", password);
        return DriverManager.getConnection(jdbcUrl(), properties);
    }
}
```

```java
package org.stuntgres.testing;

import org.junit.jupiter.api.extension.BeforeAllCallback;
import org.junit.jupiter.api.extension.ExtensionContext;
import org.junit.jupiter.api.extension.ExtensionContext.Namespace;
import org.junit.jupiter.api.extension.ExtensionContext.Store;
import org.junit.jupiter.api.extension.ParameterContext;
import org.junit.jupiter.api.extension.ParameterResolver;

/**
 * Gives a {@link DatabaseTest} class its {@link TestDatabase}: acquired from the
 * backend of the mode before the first test of the class, released after the last.
 */
public final class DatabaseExtension implements BeforeAllCallback, ParameterResolver {
    private static final Namespace NAMESPACE = Namespace.create(DatabaseExtension.class);

    /** The backend of the run; closed by JUnit when the whole run ends. */
    private static final class BackendHolder implements Store.CloseableResource {
        private final Backend backend;

        BackendHolder(Backend backend) {
            this.backend = backend;
        }

        @Override
        public void close() {
            backend.close();
        }
    }

    /** The database of one class; released by JUnit when the class ends. */
    private static final class Lease implements Store.CloseableResource {
        private final Backend backend;
        private final TestDatabase database;

        Lease(Backend backend, TestDatabase database) {
            this.backend = backend;
            this.database = database;
        }

        @Override
        public void close() throws Exception {
            backend.release(database);
        }
    }

    /** Created by JUnit. */
    public DatabaseExtension() {
    }

    /** The backend class of a mode; loaded by name because each belongs to its own part. */
    private static Backend create(Mode mode) {
        String name;
        switch (mode) {
            case REFERENCE:
            case ORACLE:
                name = "ContainerBackend";
                break;
            case SERVER:
                name = "ServerBackend";
                break;
            case NATIVE:
                name = "NativeBackend";
                break;
            default:
                throw new IllegalStateException("a @DatabaseTest class cannot run in " + mode
                    + " mode");
        }
        try {
            return (Backend) Class.forName("org.stuntgres.testing." + name)
                .getDeclaredConstructor().newInstance();
        } catch (ReflectiveOperationException e) {
            throw new IllegalStateException(mode + " mode is not available yet: class " + name
                + " is missing or cannot be created", e);
        }
    }

    private static Backend backend(ExtensionContext context) {
        return context.getRoot().getStore(NAMESPACE)
            .getOrComputeIfAbsent("backend", key -> new BackendHolder(create(Mode.current())),
                BackendHolder.class).backend;
    }

    private static TestDatabase database(ExtensionContext context) {
        Backend backend = backend(context);
        return context.getStore(NAMESPACE).getOrComputeIfAbsent("database", key -> {
            try {
                return new Lease(backend, backend.acquire());
            } catch (Exception e) {
                throw new IllegalStateException("cannot create the test database", e);
            }
        }, Lease.class).database;
    }

    @Override
    public void beforeAll(ExtensionContext context) {
        database(context);
    }

    @Override
    public boolean supportsParameter(ParameterContext parameter, ExtensionContext context) {
        return parameter.getParameter().getType() == TestDatabase.class;
    }

    @Override
    public Object resolveParameter(ParameterContext parameter, ExtensionContext context) {
        return database(context);
    }
}
```

### 10.7 Tags and gates (TEST-01G)

Every test class carries exactly one of `@UnitTest` and `@DatabaseTest`; a database
class may add `@ReferenceToo` or `@NativeOnly`. A class without a tag would never run:
`TagAuditTest` (a unit test) walks `target/test-classes` and fails for a top-level class
with `@Test` methods that does not carry exactly one of the two.

There are two gates, and no other way to skip a test:

| Gate | On | Effect |
|---|---|---|
| `@Modes({Mode.A, ...})` | class or method | Runs only in the listed modes; elsewhere it is reported as skipped (`not run in <MODE> mode`). |
| `@RequiresFeature(Feature.X)` | class or method | Runs only when the loaded library has the optional function (the gate calls `NativeLoader.ensureLoaded()`); skipped in unit and reference mode (`no target library in <MODE> mode`) and when the function is absent (`the loaded library has no <member>`). |

Both are evaluated by `GateCondition`. With libpq 18 and with libspq every libpq feature
is present, so `@RequiresFeature` skips nothing in the four database modes today; it
exists for the `EXT_*` features and for a harness run against an older libpq.

**Tests of the mirrored extension API** (`org.stuntgres.PGConnection`,
`org.stuntgres.util.PGobject` and the others of plan J9). Decision: they are excluded
from reference mode (no `@ReferenceToo`), and the design part that specifies such a
class records its literal expectations from pgjdbc with scratch code, as rule D7
demands. A facade inside the harness was rejected: test code may not import
`org.postgresql`, the two APIs are distinct types in distinct packages, and several of
them are classes (`PGobject`, `PGInterval`), which a reflective proxy cannot stand in
for. Tests of `java.sql` behavior are not affected: they use `db.connect()` and run in
reference mode.

The complete files:

```java
package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.extension.ExtendWith;

/** Runs a test class or method only in the listed modes; elsewhere it is reported as skipped. */
@Target({ElementType.TYPE, ElementType.METHOD})
@Retention(RetentionPolicy.RUNTIME)
@ExtendWith(GateCondition.class)
public @interface Modes {
    /**
     * The modes the test runs in.
     *
     * @return one or more modes
     */
    Mode[] value();
}
```

```java
package org.stuntgres.testing;

import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;
import org.junit.jupiter.api.extension.ExtendWith;

/**
 * Runs a test class or method only when the loaded target library has an optional
 * function; elsewhere (and in reference mode) it is reported as skipped.
 */
@Target({ElementType.TYPE, ElementType.METHOD})
@Retention(RetentionPolicy.RUNTIME)
@ExtendWith(GateCondition.class)
public @interface RequiresFeature {
    /**
     * The feature the test needs.
     *
     * @return a constant of {@code org.stuntgres.pq.Feature}
     */
    int value();
}
```

```java
package org.stuntgres.testing;

import java.util.Arrays;
import java.util.Optional;
import org.junit.jupiter.api.extension.ConditionEvaluationResult;
import org.junit.jupiter.api.extension.ExecutionCondition;
import org.junit.jupiter.api.extension.ExtensionContext;
import org.junit.platform.commons.support.AnnotationSupport;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.NativeLoader;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqLibrary;

/** Evaluates {@link Modes} and {@link RequiresFeature}: the only skips of the suite. */
public final class GateCondition implements ExecutionCondition {
    /** Created by JUnit. */
    public GateCondition() {
    }

    @Override
    public ConditionEvaluationResult evaluateExecutionCondition(ExtensionContext context) {
        Optional<Modes> modes = AnnotationSupport.findAnnotation(context.getElement(), Modes.class);
        Mode mode = Mode.current();
        if (modes.isPresent() && !Arrays.asList(modes.get().value()).contains(mode)) {
            return ConditionEvaluationResult.disabled("not run in " + mode + " mode");
        }
        Optional<RequiresFeature> feature =
            AnnotationSupport.findAnnotation(context.getElement(), RequiresFeature.class);
        if (feature.isPresent()) {
            int wanted = feature.get().value();
            if (mode == Mode.UNIT || mode == Mode.REFERENCE) {
                return ConditionEvaluationResult.disabled("no target library in " + mode + " mode");
            }
            try {
                NativeLoader.ensureLoaded();
            } catch (PqException e) {
                throw new IllegalStateException(e);
            }
            if (!PqLibrary.hasFeature(wanted)) {
                return ConditionEvaluationResult.disabled(
                    "the loaded library has no " + Feature.name(wanted));
            }
        }
        return ConditionEvaluationResult.enabled("gates passed");
    }
}
```

```java
package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.io.IOException;
import java.lang.reflect.Method;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.List;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;

/** Every test class carries exactly one of {@link UnitTest} and {@link DatabaseTest}. */
@UnitTest
class TagAuditTest {
    @Test
    void everyTestClassIsTagged() throws Exception {
        Path root = Paths.get(System.getProperty("stuntgres.test.builddir"), "test-classes");
        List<String> wrong = new ArrayList<>();
        List<Path> files = new ArrayList<>();
        try (Stream<Path> walk = Files.walk(root)) {
            walk.filter(p -> p.toString().endsWith(".class")).forEach(files::add);
        } catch (IOException e) {
            throw new AssertionError(e);
        }
        for (Path file : files) {
            String name = root.relativize(file).toString().replace('/', '.');
            Class<?> type = Class.forName(name.substring(0, name.length() - 6), false,
                TagAuditTest.class.getClassLoader());
            if (type.getEnclosingClass() != null || !hasTests(type)) {
                continue;
            }
            int tags = (type.isAnnotationPresent(UnitTest.class) ? 1 : 0)
                + (type.isAnnotationPresent(DatabaseTest.class) ? 1 : 0);
            if (tags != 1) {
                wrong.add(type.getName());
            }
            if (type.isAnnotationPresent(UnitTest.class)
                    && (type.isAnnotationPresent(ReferenceToo.class)
                        || type.isAnnotationPresent(NativeOnly.class))) {
                wrong.add(type.getName() + " (a unit test with a database-mode tag)");
            }
        }
        assertEquals(List.of(), wrong, "test classes without exactly one of @UnitTest and"
            + " @DatabaseTest never run in the intended mode");
    }

    private static boolean hasTests(Class<?> type) {
        for (Class<?> c = type; c != null && c != Object.class; c = c.getSuperclass()) {
            for (Method method : c.getDeclaredMethods()) {
                if (method.isAnnotationPresent(Test.class)) {
                    return true;
                }
            }
        }
        for (Class<?> nested : type.getDeclaredClasses()) {
            if (hasTests(nested)) {
                return true;
            }
        }
        return false;
    }
}
```

```java
package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.fail;

import org.junit.jupiter.api.Test;
import org.stuntgres.pq.Feature;

@UnitTest
class GateConditionTest {
    @Test
    @Modes(Mode.UNIT)
    void runsInAListedMode() {
        assertEquals(Mode.UNIT, Mode.current());
    }

    @Test
    @Modes({Mode.ORACLE, Mode.NATIVE})
    void isSkippedInAnotherMode() {
        fail("a test gated to oracle and native mode ran in unit mode");
    }

    @Test
    @RequiresFeature(Feature.CLOSE_PREPARED)
    void aFeatureGateSkipsWithoutALibrary() {
        fail("a feature-gated test ran in unit mode, where no target library is loaded");
    }
}
```

`GateConditionTest` contributes two skips to every unit run from TEST-01G on: the
summary line of unit mode then ends with `skipped=2`.

### 10.8 Native mode (TEST-02)

Nothing is started: libspq runs in the test JVM. `tools/mode_native.sh` checks that
`build/libspq/lib/libspq.so` exists under the repository root (built by `make libspq`,
which LIBSPQ-BUILD-01-SKELETON provides) and points the loader's test seam at it with
prefix `SPQ`. Isolation: **a cluster per test class.** `NativeBackend.acquire()` returns
host `c<NNNNN>` (a counter), port 5432, database `test`, user `stuntgres`; libspq creates
cluster, database and role at the first connect (docs/LIBSPQ.md section 1).
`release()` calls `PqCluster.drop(host, "5432")`, which fails while a connection of the
cluster is open: a test class closes its connections, as in every mode. The cost per
class could not be measured (no libspq exists).

Both files are **not run**:

```sh
# mode_native.sh - native mode: this driver through libspq, the engine in-process.
# Nothing is started; the test JVM creates a cluster per test class and drops it.

mode_start() {
    local library=$REPO_ROOT/build/libspq/lib/libspq.so
    [ -f "$library" ] ||
        fail_start "$library does not exist; build it with 'make libspq' in the repository root"
    PROPS+=("-Dstuntgres.test.native.shim=$TARGET_DIR/native/libstuntgres_jni.so"
        "-Dstuntgres.test.native.library=$library" "-Dstuntgres.test.native.prefix=SPQ")
}

mode_stop() {
    return 0
}
```

```java
package org.stuntgres.testing;

import java.util.concurrent.atomic.AtomicInteger;
import org.stuntgres.pq.PqCluster;
import org.stuntgres.pq.PqException;

/**
 * Native mode: libspq in this process. A test class gets a cluster of its own (a host
 * name nobody else uses), which is dropped when the class ends.
 */
final class NativeBackend implements Backend {
    private static final String PORT = "5432";
    private final AtomicInteger counter = new AtomicInteger();

    NativeBackend() {
    }

    @Override
    public TestDatabase acquire() {
        String cluster = String.format("c%05d", counter.incrementAndGet());
        return new TestDatabase(Mode.NATIVE, cluster, Integer.parseInt(PORT), "test",
            "stuntgres", "stuntgres");
    }

    @Override
    public void release(TestDatabase database) throws PqException {
        PqCluster.drop(database.host(), PORT);
    }

    @Override
    public void close() {
        // Clusters are dropped one by one; nothing is left to stop.
    }
}
```

### 10.9 Stand-in libraries for unit tests (PQ-02B)

The loader and the load native method keep state for the whole process, and unit mode
has no real target library. Their tests therefore run small main classes in child JVMs
(`ChildJvm`) against stand-in libraries built from `src/test/c`:

- `fakepq.c` defines every member of the shim's function table under a chosen prefix as
  a function that returns 0, with weak linkage; another file of `src/test/c` can give a
  member a real body (`fake_cluster.c` of PQ-14A does for `Xversion` and `XclusterDrop`).
- `tools/build_test_natives.sh <arch> <sources>` compiles all sources of `src/test/c`
  into four libraries named `libspq.so` under `target/test-native/`: `full/` (all
  members, next to a copy of the shim: a complete directory for `stuntgres.native.dir`),
  `noopt/` (required members only), `broken/` (without `notifies` and `getCopyData`),
  `other/` (a second complete copy, another inode); and the class-path root
  `target/test-native/resources/` with `META-INF/native/linux-<arch>/` as a jar carries
  it (shim, `libspq.so`, `natives.sha256`). It rebuilds when a source, `sjni.h` or the
  shim is newer than its stamp. The Makefile runs it when `src/test/c` has files.

No test calls a database function of a stand-in.

The generic weak bodies are `void *(void)` and are resolution-only, including
libVersion: never call them through the typed table.03A's loader/publication tests
instead prepare fresh owned temporary targets by separately compiling the unchanged
generic source with only its SPQlibVersion token renamed, then linking a separately
compiled correctly typed int(void) companion (11.3). CLUSTER's `PqClusterTest.java`
likewise owns fresh typed temporary full/noopt targets for its ordinary and permanent
fault children, following its separate-TU recipe in 11.3: unchanged generic source,
the existing unchanged typed-version resource and the exact unchanged cluster source.
Shared `target/test-native` outputs remain symbol evidence, not callable version
fixtures. No shared fixture/builder or canonical source is changed; intentionally
missing-version/required/optional symbols remain missing.

`src/test/c/fakepq.c`:

```c
/*
 * fakepq.c - stand-in target library for the tests of the loader and of the load
 * native method. It defines the symbols of the shim's function table under the
 * prefix FAKE_PREFIX and nothing behind them: every function returns 0 unless
 * another file of src/test/c defines it (the definitions here are weak).
 *
 *   FAKE_PREFIX     symbol prefix, for example SPQ
 *   FAKE_OPTIONAL   define to add the optional functions
 *   FAKE_BROKEN     define to leave out two required functions (notifies, getCopyData)
 */
#include "sjni.h"

#define PASTE2(a, b) a##b
#define PASTE(a, b) PASTE2(a, b)
#define FAKE(name) PASTE(FAKE_PREFIX, name)
#define EXPORT __attribute__((visibility("default")))

#ifdef FAKE_BROKEN
#define notifies fake_left_out_1
#define getCopyData fake_left_out_2
#endif

/* Weak, so that another file of src/test/c can give a function a body of its own. */
#define X(name, ret, args) \
	EXPORT __attribute__((weak)) void *FAKE(name)(void); \
	void *FAKE(name)(void) { return (void *) 0; }
SJNI_REQUIRED_FUNCTIONS(X)
#ifdef FAKE_OPTIONAL
SJNI_OPTIONAL_FUNCTIONS(X)
#endif
#undef X
```

`tools/build_test_natives.sh`:

```sh
#!/bin/bash
# build_test_natives.sh ARCH SOURCE...: the stand-in libraries of the loader tests.
# Every file of src/test/c is compiled into each stand-in (fakepq.c gives every function
# of the shim's table a weak body that returns 0; other files replace single ones).
# Under target/test-native/ it builds:
#   full/libstuntgres_jni.so + full/libspq.so      a complete directory for stuntgres.native.dir
#   noopt/libspq.so                                required functions only
#   broken/libspq.so                               two required functions missing
#   other/libspq.so                                a second complete copy (another inode)
# and, as class-path root target/test-native/resources/, the same pair as the jar carries
# it: META-INF/native/linux-ARCH/{libstuntgres_jni.so,libspq.so,natives.sha256}.
set -eu
arch=$1
shift
out=target/test-native
cc=${CC:-cc}
flags="-std=c11 -Wall -Wextra -Werror -fPIC -fvisibility=hidden -shared -Isrc/main/c -I${JAVA_HOME}/include -I${JAVA_HOME}/include/linux"
src="$*"
stamp=$out/stamp
fresh=1
for file in $src src/main/c/sjni.h target/native/libstuntgres_jni.so; do
    if [ ! -f "$stamp" ] || [ "$file" -nt "$stamp" ]; then
        fresh=0
    fi
done
if [ "$fresh" = 1 ]; then
    exit 0
fi
mkdir -p "$out/full" "$out/noopt" "$out/broken" "$out/other" \
    "$out/resources/META-INF/native/linux-$arch"
$cc $flags -DFAKE_PREFIX=SPQ -DFAKE_OPTIONAL -o "$out/full/libspq.so" $src
$cc $flags -DFAKE_PREFIX=SPQ -DFAKE_OPTIONAL -DFAKE_OTHER -o "$out/other/libspq.so" $src
$cc $flags -DFAKE_PREFIX=SPQ -o "$out/noopt/libspq.so" $src
$cc $flags -DFAKE_PREFIX=SPQ -DFAKE_OPTIONAL -DFAKE_BROKEN -o "$out/broken/libspq.so" $src
cp target/native/libstuntgres_jni.so "$out/full/"
cp target/native/libstuntgres_jni.so "$out/full/libspq.so" "$out/resources/META-INF/native/linux-$arch/"
(cd "$out/resources/META-INF/native/linux-$arch" && sha256sum -- *.so >natives.sha256)
touch "$stamp"
```

`src/test/c/fake_cluster.c` (PQ-14A):

```c
/*
 * fake_cluster.c - stand-in bodies of the two extensions that need no connection,
 * for the unit tests of org.stuntgres.pq.PqCluster. Only the complete stand-in
 * (FAKE_OPTIONAL) has them.
 */
#include <stdio.h>
#include <string.h>

#include "sjni.h"

#define PASTE2(a, b) a##b
#define PASTE(a, b) PASTE2(a, b)
#define FAKE(name) PASTE(FAKE_PREFIX, name)
#define EXPORT __attribute__((visibility("default")))

#ifdef FAKE_OPTIONAL
EXPORT const char *FAKE(Xversion)(void);
EXPORT int FAKE(XclusterDrop)(const char *host, const char *port, char *errbuf, int errbufsize);

const char *
FAKE(Xversion)(void)
{
	return "0.0.0-fake";
}

/* Succeeds for every cluster except "busy", which has open connections. */
int
FAKE(XclusterDrop)(const char *host, const char *port, char *errbuf, int errbufsize)
{
	if (strcmp(host, "busy") != 0)
		return 1;
	snprintf(errbuf, (size_t) errbufsize, "cluster \"%s\" (port %s) has open connections",
			 host, port);
	return 0;
}
#endif
```

### 10.10 Layout of `src/test` and rules for tests

```
src/test/java/org/stuntgres/testing/   support API, backends, their tests
src/test/java/org/stuntgres/pq/        tests of org.stuntgres.pq (same package: they may
                                       use package-private members), probe main classes
src/test/c/                            stand-in libraries
src/test/resources/                    nothing in this foundation
```

Rules, in addition to R7 of the implementation parts:

1. One test file per part, named in 11.3; a probe main class run by `ChildJvm` is its
   own file next to the test.
2. Expectations are literals. The literals of 11.3 were observed on PostgreSQL 18.6
   through libpq 18.6 (oracle mode) and, where a test runs in reference mode, through
   pgjdbc 42.7.13.
3. Never assert: the text of `server_version`; the fields `F`, `L`, `R`; a backend pid's
   value; a port; timings other than "at least the requested wait" and generous upper
   bounds given in the test list.
4. No sleeps. Wait with `Waits.until` or with a bounded blocking call of the driver.
   Never call `System.gc()` in a loop without a pause: back-to-back collections starve
   every other thread **(measured: a thread that had to connect got 15 ms of CPU in 13
   s)**; `Waits.until(..., () -> { System.gc(); return condition; })` is the pattern.
5. A cancel is repeated until the cancelled call has returned (a request that arrives
   before the statement started has no effect).
6. A connection the test opens is closed by the test (try-with-resources). Do not call
   `close()` explicitly on a try-with-resources variable (9.1, lint).
7. Output: a passing test prints nothing.
8. Tests that need a second process-wide state (loader, JVM exit) use `ChildJvm`; they
   pass the loader's test-seam properties of the parent on to the child when the child
   needs the real library.


## 11. Steps

### 11.1 Parts

Every part lists `JDBC-DESIGN-NATIVE` as a prerequisite; the table shows the others.
JDBC-PQ-00-JNI-ERROR-CONTRACT is the bounded design/header repair, depending only on
completed DESIGN-NATIVE and HEADER, not UTIL or any consumer. The sixteen affected
unfinished owners below also depend on it **directly**, retaining every existing
capability edge. Their native production features remain unimplemented by this repair;
completed owner statuses, original plans/summaries and measured provenance stay intact.
"Size" is code + tests in lines. IDs are prefixed `JDBC-`.

| Part | Outcome | Prerequisites | Size |
|---|---|---|---|
| `BUILD-01-SKELETON` | Directory, `pom.xml`, `Makefile`, `.gitignore`, `README.md`, package-info, version resource, the three build scripts | – | 360 + 0 |
| `BUILD-02-RUNNER` | `tools/run_mode.sh`, `UnitTest`, `Mode`, `Waits`, `ChildJvm`; `make check MODE=unit` | BUILD-01 | 285 + 110 |
| `PQ-01A-CONSTANTS` | `ConnStatus`, `ExecStatus`, `TransactionStatus`, `DiagField`, `Feature` | BUILD-02 | 215 + 80 |
| `PQ-01B-VALUES` | `PqException`, `PqText`, `Conninfo`, `PqNotice`, `PqNotification` | BUILD-02 | 285 + 130 |
| `PQ-02A-HEADER` | `sjni.h`, `sjni_check.c`; the shim builds | PQ-01A, PQ-01B | 385 + 0 |
| `PQ-00-JNI-ERROR-CONTRACT` | Corrected design/header failure prerequisite only; no native-family implementation | PQ-02A | bounded repair |
| `PQ-02B-UTIL` | `sjni_util.c`, stand-in library sources and their build script | PQ-02A, PQ-00-JNI-ERROR-CONTRACT | 210 + 0 |
| `PQ-00-TARGET-LOAD-CONTRACT` | Owning design/checker coordination contract and complete future-owner templates only; no production02C/03A implementation | DESIGN-NATIVE, PQ-00-JNI-ERROR-CONTRACT, PQ-02B-UTIL | bounded foundation; exact future-owner caps1114/1450 |
| `PQ-02C-LOAD` | `sjni_load.c`, private broker C/header, `PqLibrary` | PQ-02B, PQ-00-JNI-ERROR-CONTRACT, PQ-00-TARGET-LOAD-CONTRACT | complete payload1114; cap1114 |
| `PQ-03A-LOADER` | `NativeLoader`, future extraction stub, existing probe/tests and two readable C test resources | PQ-02C, PQ-00-JNI-ERROR-CONTRACT | complete payload1447; cap1450 |
| `PQ-03B-EXTRACT` | `NativeExtractor`: extraction from the class path | PQ-03A | 205 + 110 |
| `TEST-01A-SUPPORT` | `DatabaseTest`, `ReferenceToo`, `NativeOnly`, `DatabaseExtension`, `Backend`, `Props`, `TestDatabase` | PQ-01B | 345 + 70 |
| `TEST-01G-GATES` | `Modes`, `RequiresFeature`, `GateCondition`, tag audit | PQ-03A, TEST-01A | 90 + 95 |
| `TEST-01B-CONTAINER` | Reference and oracle mode: scripts, libpq 18, `ContainerBackend` | TEST-01G | 195 + 110 |
| `TEST-01C-SERVER` | Server mode: script, `ServerBackend`, four-case `ServerModeTest` | TEST-01B | exact code597 + tests81; tmp proof1019 (164+86+769); TOTAL1697 not doubled; sole SHA-bound nonshipping769 cap (11.3) |
| `PQ-04A-CONN-BASE` | `sjni_conn.c`, `ConnBase`, stubs `HandleRelease` and `sjni_notice.c` | TEST-01C, PQ-00-JNI-ERROR-CONTRACT | 310 + 110 |
| `PQ-04B-SESSION` | `sjni_session.c`, `ConnSession`, `PqConnection`, seven stub classes | PQ-04A, PQ-00-JNI-ERROR-CONTRACT | 225 + 110 |
| `PQ-05A-RESULT-CLASS` | `PqResult` | PQ-01A, PQ-01B | 326 + 90 |
| `PQ-05B-RESULT-COPY` | `sjni_result.c`, `ResultCopy` | PQ-05A, PQ-04B, PQ-00-JNI-ERROR-CONTRACT | 270 + 150 |
| `PQ-06A-EXEC` | `sjni_exec.c`, `ConnExec` | PQ-05B, PQ-00-JNI-ERROR-CONTRACT | 130 + 170 |
| `PQ-06B-PARAMS` | `sjni_params.c`, `ConnParams` | PQ-06A, PQ-00-JNI-ERROR-CONTRACT | 180 + 160 |
| `PQ-07-PREPARED` | `sjni_prepared.c`, `ConnPrepared` | PQ-06B, PQ-00-JNI-ERROR-CONTRACT | 205 + 170 |
| `PQ-08-NOTICES` | `sjni_notice.c`, `ConnNotices` | PQ-06A, PQ-00-JNI-ERROR-CONTRACT | 135 + 120 |
| `PQ-09-CANCEL` | `sjni_cancel.c`, `PqCancel` | PQ-06A, PQ-00-JNI-ERROR-CONTRACT | 125 + 130 |
| `PQ-10-NOTIFY` | `sjni_notify.c`, `ConnNotify` | PQ-06A, PQ-00-JNI-ERROR-CONTRACT | 165 + 120 |
| `PQ-11-COPY` | `sjni_copy.c`, `ConnCopy` | PQ-06A, PQ-00-JNI-ERROR-CONTRACT | 145 + 150 |
| `PQ-12-ESCAPE` | `sjni_escape.c`, `ConnEscape` | PQ-04B, PQ-00-JNI-ERROR-CONTRACT | 145 + 110 |
| `PQ-13-CLEANER` | `HandleRelease` with a `Cleaner` | PQ-06A | 25 + 160 |
| `PQ-14A-CLUSTER` | `sjni_cluster.c`, `PqCluster`, `fake_cluster.c` | PQ-03A, PQ-00-JNI-ERROR-CONTRACT | 125 + 70 |
| `TEST-02-NATIVE` | Native mode: `mode_native.sh`, `NativeBackend` | TEST-01A, PQ-04B, PQ-14A, LIBSPQ-CABI-03-BLOCKING, LIBSPQ-CABI-14-CONTROL | 50 + 80 |
| `PQ-14B-EXT` | `sjni_ext.c`, `PqExt`; native mode only | PQ-06A, TEST-02, LIBSPQ-CABI-15-DUMP, PQ-00-JNI-ERROR-CONTRACT | 125 + 110 |
Changes against the list of the part record, all made for the size limit and for
one-owner-per-file: BUILD-01 split in two (the build files; the runner and its support
classes); PQ-01 split in two (constants; value classes); PQ-02 split in three (header and
constant checks; helpers and stand-in sources; load); PQ-03 split in two (loader;
extraction); TEST-01 split in four (support API; gates; container modes; server mode);
PQ-04 split in two; PQ-05 split in two (the pure Java class, testable in unit mode; the
copy); PQ-06 split in two (simple; parameterized); PQ-14 split in two with native mode
between them, because the cluster drop that native mode's isolation needs is itself an
extension wrapper: PQ-14A is unit-tested against a stand-in library and needs no libspq.
The original size estimates above predate the bounded failure-path corrections; they
are not permission to redesign, expand owner scope or waive selected-record size
discipline. LIBSPQ prerequisites appear
only on TEST-02 and PQ-14B (plan J4, B15).

Parallelism: after BUILD-02 the two PQ-01 parts run in parallel; PQ-05A can start as soon
as they are done; after PQ-06A the parts PQ-06B, PQ-08, PQ-09, PQ-10, PQ-11 and PQ-13 run
in parallel, PQ-12 already after PQ-04B.

### 11.2 Stub files

A stub is created by one part so that the code compiles and links, and is replaced as a
whole file by the part that owns it. A part that replaces a stub edits no other stub.

Created by PQ-03A, replaced by PQ-03B (`src/main/java/org/stuntgres/pq/NativeExtractor.java`):

```java
package org.stuntgres.pq;

import java.nio.file.Path;

/** Stub: no extraction yet. JDBC-PQ-03B-EXTRACT replaces this file. */
final class NativeExtractor {
    private NativeExtractor() {
    }

    /**
     * Extracts the native files of the class path.
     *
     * @param arch x86_64 or aarch64
     * @return the directory that holds them
     * @throws PqException kind LOAD_FAILED: extraction is not available
     */
    static Path extract(String arch) throws PqException {
        throw NativeLoader.failed("no native files for linux-" + arch + " on the class path"
            + " (META-INF/native/linux-" + arch + "/" + NativeLoader.INDEX_NAME + ") and "
            + NativeLoader.DIR_PROPERTY + " is not set");
    }
}
```

Created by PQ-04A, replaced by PQ-13 (`src/main/java/org/stuntgres/pq/HandleRelease.java`):

```java
package org.stuntgres.pq;

/** Runs the release action of a native handle once. JDBC-PQ-13-CLEANER adds collection. */
final class HandleRelease {
    private HandleRelease() {
    }

    /**
     * Registers a release action.
     *
     * @param owner the object that owns the handle
     * @param action releases the handle; must not refer to {@code owner}
     * @return a runnable that runs {@code action} now unless it already ran
     */
    static Runnable register(Object owner, Runnable action) {
        return action;
    }
}
```

Created by PQ-04A, replaced by PQ-08 (`src/main/c/sjni_notice.c`):

```c
/* sjni_notice.c - stub: notices are dropped. JDBC-PQ-08-NOTICES replaces this file. */
#include "sjni.h"

static void
receive(void *arg, const sjni_pgresult *res)
{
	(void) arg;
	(void) res;
}

void
sjni_notice_install(sjni_conn *conn)
{
	sjni_pq.setNoticeReceiver(conn->pg, receive, conn);
}

void
sjni_notice_discard(sjni_conn *conn)
{
	(void) conn;
}
```

Created by PQ-04B, each replaced by the part named in its comment
(`src/main/java/org/stuntgres/pq/ConnNotices.java`, `ConnExec.java`, `ConnParams.java`,
`ConnPrepared.java`, `ConnNotify.java`, `ConnCopy.java`, `ConnEscape.java`):

```java
package org.stuntgres.pq;

/** Notices the server sent; implemented by JDBC-PQ-08-NOTICES. */
public abstract class ConnNotices extends ConnSession {
    ConnNotices(long handle) {
        super(handle);
    }
}
```

```java
package org.stuntgres.pq;

/** Simple execution; implemented by JDBC-PQ-06A-EXEC. */
public abstract class ConnExec extends ConnNotices {
    ConnExec(long handle) {
        super(handle);
    }
}
```

```java
package org.stuntgres.pq;

/** Parameterized execution; implemented by JDBC-PQ-06B-PARAMS. */
public abstract class ConnParams extends ConnExec {
    ConnParams(long handle) {
        super(handle);
    }
}
```

```java
package org.stuntgres.pq;

/** Prepared statements; implemented by JDBC-PQ-07-PREPARED. */
public abstract class ConnPrepared extends ConnParams {
    ConnPrepared(long handle) {
        super(handle);
    }
}
```

```java
package org.stuntgres.pq;

/** Notifications; implemented by JDBC-PQ-10-NOTIFY. */
public abstract class ConnNotify extends ConnPrepared {
    ConnNotify(long handle) {
        super(handle);
    }
}
```

```java
package org.stuntgres.pq;

/** The COPY sub-protocol; implemented by JDBC-PQ-11-COPY. */
public abstract class ConnCopy extends ConnNotify {
    ConnCopy(long handle) {
        super(handle);
    }
}
```

```java
package org.stuntgres.pq;

/** Escaping and the client encoding; implemented by JDBC-PQ-12-ESCAPE. */
public abstract class ConnEscape extends ConnCopy {
    ConnEscape(long handle) {
        super(handle);
    }
}
```

**(measured)** The tree in the state after PQ-04B (all nine stubs above except
`NativeExtractor`, with `ConnBase`, `ConnSession` and `PqConnection`, and none of the
later files) compiles with `-Xlint:all -Werror`, links with `--no-undefined` and passes
`check_jni.sh`; so do the states after BUILD-01, PQ-02A and PQ-02B. The final files that
replace the stubs ran in the validation slice.

### 11.3 What each part does

Conventions for all parts:

- "Write `<file>` as in section n" means: the file is the code block of that section,
  character for character. Do not restructure it.
- Tests are written first and seen to fail (a compile error because the class does not
  exist yet counts). Test classes are in the package named by their path, carry the tag
  annotation given, and follow 10.10. `db` is the `TestDatabase` parameter; `conn` is a
  `PqConnection` (or, before PQ-04B, the object the part names) opened by the test with
  `db.conninfo()` and closed by it; `utf8("x")` means `"x".getBytes(UTF_8)`.
- "status X" means `result.status() == ExecStatus.X`.
- A literal in backticks that continues on the next line of this document has exactly
  one space at the break. Messages the library formats have two spaces after `ERROR:`,
  `NOTICE:`, `WARNING:`, `DETAIL:`, `HINT:`, `CONTEXT:` and `FATAL:` (`ERROR:  division by
  zero`); this document never breaks a line at that place.
- Commands are run from the repository root: `make -C bindings/jdbc check MODE=<mode>
  TEST=<Class>`.
- Modes that do not exist yet: until TEST-01B is merged `MODE=reference` and
  `MODE=oracle` end with `run_mode: cannot start <mode> mode: tools/mode_<mode>.sh does
  not exist yet` (exit status 3 of the script), and `MODE=server` does until TEST-01C is
  merged. For a part that is merged before them that outcome satisfies the rule "run
  every mode"; the commit body records it.


JDBC-PQ-00-JNI-ERROR-CONTRACT changes only the full authoritative blocks identified
in sections 4–7 and 9 and the direct ResultCopy test caller below. Future owners copy
those corrected blocks exactly; no alternative templates, neighboring-stub edits,
new loader policy or global R8/R9/family(b) waiver is authorized. After failure the
only JNI work is ExceptionCheck plus necessary DeleteLocalRef/documented release
operations for already-owned resources, then return; no clear/describe/rethrow, new
Java calls, caches, critical regions or descriptor access. Native cleanup is unchanged.

The sixteen directly dependent owners add the narrow regressions stated below to
their existing family tests/seams, retaining **every** original literal case, independent
expected value, capability gate and bound. Each distinct failure mechanism pairs its
real successful/library-null/zero/false witness with NULL-only failure, identical
pre-existing throwable (including PqException CALL_FAILED), failed native reporting,
exact residual CALL_FAILED `the native shim failed without an exception`, cleanup
ledger and subsequent independent success in the same JVM. Check constructors and
void region/store failures before further unsafe JNI; -Xcheck:jni must be warning-free
where the existing mode requires it. Java exception-allocation failure remains abrupt,
never a normal return. No spontaneous VM failure or full native parity is claimed.

Permanent tests use the existing binding Makefile/authorized NativeLoader and the
concrete test-only LoaderProbe fault-agent support owned by PQ-03A below. Each later
family adds a nested public static probe-main and assertions inside its existing
named test source, calls LoaderProbe.runWithFaultAgent with that class and actual
database properties, uses ordinary NativeLoader/real-library setup, arms around the
actual family boundary, disarms in finally and then demonstrates subsequent success.
No consuming family edits LoaderProbe or duplicates its interceptor. The loader
supplies the ordinary support. Only CONN-BASE, SESSION, ESCAPE, RESULT-COPY, EXEC,
CANCEL, EXT, COPY, PARAMS and PREPARED also use their own admitted private child
companions and typed controls (see their respective ownership proof subsections below).
Only this repair's isolated disposable candidate child JVM proof may load a temporary
shim directly from its proof main before the future loader exists. That exception
does not authorize production fake database calls, fault switches, global/TLS error
authority or retained proof programs. Existing loader symbol-only fixtures stay
loader-only; fake_cluster remains its original unit extension seam. Missing real
extension resources must be reported, not replaced by a stand-in database. Original
mode admission remains owner-specific, never a database pass. Consumers remain
blocked until this repair is integrated/published.

#### JDBC-BUILD-01-SKELETON

Files (under `bindings/jdbc`): `README.md`, `.gitignore`, `pom.xml`, `Makefile`,
`tools/check_jdk.sh`, `tools/check_jni.sh`, `tools/stage_natives.sh`,
`src/main/java/org/stuntgres/pq/package-info.java`,
`src/main/resources-filtered/org/stuntgres/version.properties`. Design sections: 1.2,
3.1, 3.2.

Step.

1. Create the directories. `.gitignore` is the single line `/target/`.
2. Write `pom.xml` as in 3.1, `Makefile` as in 3.2 (recipe lines start with a tab), the
   three scripts as in 3.2; make the scripts executable (`chmod +x`, and
   `git update-index --chmod=+x` after adding them).
3. `version.properties` is the single line `version=${project.version}`.
4. `package-info.java`:
   ```java
   /**
    * Java face of the native shim: the only package that declares native methods.
    * Nothing here is consumer API.
    */
   package org.stuntgres.pq;
   ```
5. `README.md`:

````markdown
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
````

This part has no JUnit test: `make check` needs `tools/run_mode.sh` of BUILD-02. It is
checked by commands (run in `bindings/jdbc`):

- `make compile` exits 0 and creates `target/classes/org/stuntgres/version.properties`
  with the line `version=0.1.0` and the directory `target/jni`.
- `make shim` exits 0 and builds nothing (there is no C file yet).
- `make jar` exits 0; `unzip -l target/stuntgres-jdbc-0.1.0.jar` lists
  `org/stuntgres/version.properties` and no `META-INF/native` entry; `unzip -p
  target/stuntgres-jdbc-0.1.0.jar META-INF/MANIFEST.MF` contains
  `Automatic-Module-Name: org.stuntgres.jdbc` and `Implementation-Version: 0.1.0`.
- `JAVA_HOME=/nonexistent make compile` prints `bindings/jdbc: no JDK found: set
  JAVA_HOME to a JDK 17 or newer (JAVA_HOME='/nonexistent')` and fails. When a JDK older
  than 17 is installed (the design host has `~/.jdks/temurin-11.0.29`), `JAVA_HOME=<it>
  make compile` prints `bindings/jdbc: JDK 17 or newer is required; <it> is version
  11.0.29` and fails.
- `make clean` removes `target`; `git status --short` then shows only the files of this
  part.
- From the repository root: `go build ./...` succeeds and `go list ./... | grep -c
  bindings/jdbc` prints 0.

#### JDBC-BUILD-02-RUNNER

Files: `tools/run_mode.sh`, `src/test/java/org/stuntgres/testing/UnitTest.java`,
`Mode.java`, `Waits.java`, `ChildJvm.java`, `SkeletonTest.java`, `WaitsTest.java`,
`ChildJvmTest.java`, `EchoProbe.java`. Design sections: 10.1, 10.6 (the four files of
BUILD-02), 10.10.

Step. Write `tools/run_mode.sh` as in 10.1 (executable) and the four support classes as
in 10.6.

Tests to write first (all `@UnitTest`, package `org.stuntgres.testing`):

`SkeletonTest`:
- `versionResourceIsFiltered`: the resource `/org/stuntgres/version.properties`, loaded
  as `java.util.Properties`, has `version` = `0.1.0`.
- `modeIsPassed`: `System.getProperty("stuntgres.test.mode")` is `unit` and
  `Mode.current() == Mode.UNIT`.
- `testsRunOnTheJdkTheMakefileChose`: `Paths.get(System.getProperty("stuntgres.jdk.home")).toRealPath()`
  equals `Paths.get(System.getProperty("java.home")).toRealPath()`, and
  `Runtime.version().feature() >= 17`.
- `buildDirectoryIsPassed`: `stuntgres.test.builddir` ends with `/bindings/jdbc/target`
  and `stuntgres.test.reporoot` is a directory that contains `go.mod`.

`WaitsTest`:
- `returnsWhenTheConditionHolds`: `Waits.until(1000, "x", () -> true)` returns.
- `pollsUntilTheConditionHolds`: a counter-based condition that is true on its fifth
  call: `Waits.until(5000, "five calls", ...)` returns and the counter is 5.
- `failsWithTheNameOfTheCondition`: `Waits.until(50, "the flag", () -> false)` throws
  `AssertionError` with the message `timed out after 50 ms waiting for the flag`.

`ChildJvmTest` with the main class `EchoProbe` (prints `prop=` +
`System.getProperty("echo.value")`, then each argument on its own line (for the argument
`pid` the pid of its JVM instead) to standard output, then `err` to standard error, and
ends with `System.exit(3)`):
- `runsAMainClassInAFreshJvm`: `ChildJvm.run(EchoProbe.class, Map.of("echo.value",
  "v1"), List.of(), "a", "b c")` has exit code 3 and output `prop=v1\na\nb c\nerr\n`.
- `childIsAnotherProcess`: `ChildJvm.run(EchoProbe.class, Map.of(), List.of(), "pid")`: the
  second output line, parsed as a number, differs from `ProcessHandle.current().pid()` of
  the test JVM.

Acceptance commands: `make -C bindings/jdbc check MODE=unit` prints
`stuntgres-jdbc: mode=unit tests=9 failures=0 errors=0 skipped=0` and exits 0;
`MODE=bogus` exits non-zero with the usage line of `run_mode.sh`; `MODE=oracle` prints
`run_mode: cannot start oracle mode: tools/mode_oracle.sh does not exist yet`;
`MODE=unit TEST=NoSuchTest` fails (Surefire: no tests matching the pattern).

Ordinary-child lifecycle regressions remain in `ChildJvmTest`; preserve both original
tests and `EchoProbe` unchanged. The package-private per-invocation `Completion` seam
varies only the test completion bound and observes or fails cleanup operations; the
public launcher retains its 60-second bound, command, diagnostics and Outcome API.
Retain the original Process before any post-start callback. A genuine timed wait
timeout or interruption and every post-start failure must terminate that owned child
as needed and actually await its terminal completion before capture or caller fixture
release. Destroy requests and liveness observations alone do not establish completion.

Use nested real-child probes with bounded loopback readiness rendezvous, independently
matched child PID/direct handle and an owned fixture. Exercise the actual short timed
Process wait and external interruption of the actual normal wait, repeated cleanup
interruptions, checked/unchecked/Error post-start primaries, termination/await hook
failures with direct original-Process recovery, and output deletion failures. Observe
actual waiting and terminal-before-output/fixture-release ordering, exact primary and
suppressed throwable identities/order, original interruption cause and restored status.
Also cover zero exit, invalid-NUL pre-start failure without child ownership, already
exited children, idempotent cleanup and successful independent public-launch recovery
after each exceptional scenario. Process cleanup failures precede output failures;
a deletion failure without an earlier primary fails the invocation rather than
returning an Outcome. Unconfirmed direct process cleanup reports failure and retains
the capture/owner, never claims safe release or a finite OS-termination guarantee.

Run selected `MODE=unit TEST=ChildJvmTest` and whole `MODE=unit` through the binding
Makefile on JDK 17 and 21; the original nine-test acceptance above is historical, not
the expanded suite count. Author regressions before the helper repair, but do not run
exceptional proofs against the old non-reaping helper merely to obtain a red result.

#### JDBC-PQ-01A-CONSTANTS

Files: `src/main/java/org/stuntgres/pq/ConnStatus.java`, `ExecStatus.java`,
`TransactionStatus.java`, `DiagField.java`, `Feature.java`,
`src/test/java/org/stuntgres/pq/ConstantsTest.java`. Design sections: 9.2.

Step. Write the five classes as in 9.2.

Tests to write first (`ConstantsTest`, `@UnitTest`): one test method per class.
- `connStatus`: `OK` 0, `BAD` 1; `name(0)` = `CONNECTION_OK`, `name(1)` =
  `CONNECTION_BAD`, `name(7)` = `CONNECTION_7`.
- `execStatus`: the thirteen values 0 to 12 in the order of 9.2; `name(2)` =
  `PGRES_TUPLES_OK`, `name(7)` = `PGRES_FATAL_ERROR`, `name(12)` = `PGRES_TUPLES_CHUNK`,
  `name(13)` = `PGRES_13`, `name(-1)` = `PGRES_-1`.
- `transactionStatus`: values 0 to 4; `name(0)` = `PQTRANS_IDLE`, `name(3)` =
  `PQTRANS_INERROR`, `name(9)` = `PQTRANS_9`.
- `diagField`: the string built from the eighteen constants cast to `char` in the order
  of 9.2 equals `SVCMDHPpqWstcdnFLR`.
- `feature`: values 0 to 12 and `COUNT` 13; `name(0)` = `closePrepared`, `name(4)` =
  `setChunkedRowsMode`, `name(5)` = `Xversion`, `name(9)` = `Xrestore`, `name(10)` =
  `XbindPortal`, `name(12)` = `XresultSuspended`.
- `headersAreGenerated`: after `make compile`, the files
  `target/jni/org_stuntgres_pq_ExecStatus.h` and `..._Feature.h` exist (path from
  `stuntgres.test.builddir`) and the first contains the line `#define
  org_stuntgres_pq_ExecStatus_TUPLES_OK 2L`.

#### JDBC-PQ-01B-VALUES

Files: `src/main/java/org/stuntgres/pq/PqException.java`, `PqText.java`,
`Conninfo.java`, `PqNotice.java`, `PqNotification.java`,
`src/test/java/org/stuntgres/pq/ValuesTest.java`. Design sections: 9.1 (Text,
Messages), 9.3.

Step. Write the five classes as in 9.3.

Tests to write first (`ValuesTest`, `@UnitTest`, same package, so the package-private
constructors and `PqText` are reachable):
- `exceptionKinds`: the ten constants have the values 1 to 10 in the order of 9.3;
  `new PqException(PqException.CLOSED, "m")` has `kind()` 5 and message `m`; the
  constructor with a cause keeps the cause; `new PqException(8, utf8("zażółć"))` has the
  message `zażółć`.
- `cstring`: `PqText.cstring("", "x")` has length 0; `cstring("zaż 😀",
  "x")` equals the bytes `7a 61 c5 bc 20 f0 9f 98 80`; `cstring("a\0b", "the statement")`
  throws kind 6 with message `the statement contains a NUL character`; `cstring("lone
  \uD800 surrogate", "x")` equals `utf8("lone ? surrogate")`.
- `checkNoNul`: passes for `{1, 2}`; throws kind 6 `parameter $2 contains a NUL
  character` for `{1, 0}` with that name.
- `decode`: `decode(utf8("abc"), 1, 2)` = `bc`; a zero length gives the empty string;
  `decode(new byte[] {'c', 'a', 'f', (byte) 0xe9}, 0, 4)` = `caf�`.
- `field`: with `packed` = `S` `ERROR` 0 `C` `22012` 0 `M` `division by zero` 0 (bytes):
  `field(packed, 'C')` = `22012`, `field(packed, 'M')` = `division by zero`,
  `field(packed, 'H')` is null; `field(new byte[0], 'C')` is null.
- `trimNewlines`: `"a\n\n"` → `a`; `"a\nb\n"` → `"a\nb"`; `""` → `""`.
- `conninfo`: `new Conninfo().add("host", "h").add("dbname", "it's").add("password",
  "a\\b").add("options", "").toString()` equals
  `host='h' dbname='it\'s' password='a\\b' options=''` (the value characters `'` and `\`
  each preceded by one backslash).
- `notice`: `new PqNotice(packed, utf8("NOTICE:  hello 42\n"))` with packed fields `S`
  `NOTICE`, `C` `00000`, `M` `hello 42`: `message()` and `toString()` = `NOTICE:  hello
  42`, `field('C')` = `00000`, `field('D')` null.
- `notification`: `new PqNotification(7, utf8("ch"), utf8(""))`: `backendPid()` 7,
  `channel()` `ch`, `payload()` empty, `toString()` = `PqNotification[7, ch, ]`.

#### JDBC-PQ-02A-HEADER

Files: `src/main/c/sjni.h`, `src/main/c/sjni_check.c`. Design sections: 4 (conventions),
4.1, 4.3 (`sjni_check.c`), 3.2 (keeping C and Java in step).

Step. Write both files as in 4.1 and 4.3. `make shim` now compiles `sjni_check.c` into
`target/native/libstuntgres_jni.so` (a library without functions) and `check_jni.sh`
passes (no native method is declared yet).

No JUnit test. Checks (in `bindings/jdbc`): `make shim` exits 0 and creates
`target/native/libstuntgres_jni.so`; `nm -D --defined-only
target/native/libstuntgres_jni.so | grep -c ' T '` prints 0; temporarily changing
`TUPLES_OK = 2` to `3` in `ExecStatus.java` makes `make shim` fail with a static
assertion that names `org_stuntgres_pq_ExecStatus_TUPLES_OK` (undo the change);
`grep -c 'X(' src/main/c/sjni.h` is at least 80; `make check MODE=unit` still passes.

#### JDBC-PQ-02B-UTIL

Files: `src/main/c/sjni_util.c`, `src/test/c/fakepq.c`, `tools/build_test_natives.sh`.
Design sections: 4.3 (`sjni_util.c`), 10.9.

Failure-contract step: copy the corrected helpers of 4.3: NULL/0 is failure even
without pending, reporting preserves pending identity and is bounded best effort;
failed region copies unwind owned storage. Its first permanent helper-failure tests
belong to PQ-03A's existing NativeLoaderTest/LoaderProbe, using the concrete support
below; UTIL adds no own JUnit file, database fake or new test family. Preserve the four
full/noopt/broken/other fixtures, weak 62/52 and broken 0 inventories, resource copies
and manifest, distinct inode copies, freshness/idempotence/no recompilation and the
existing staged allowance. Their unchanged source/build rules remain authoritative.

Step. Write the three files as in 4.3 and 10.9 (the script executable). `make
test-natives` then builds the stand-in libraries.

No JUnit test (the first users are PQ-02C and PQ-03A). Checks: `make shim` exits 0;
`make test-natives` creates `target/test-native/full/libspq.so`,
`full/libstuntgres_jni.so`, `noopt/libspq.so`, `broken/libspq.so`, `other/libspq.so` and
`resources/META-INF/native/linux-<arch>/natives.sha256`; `nm -D --defined-only
target/test-native/full/libspq.so | grep -c ' W SPQ'` prints 62, for `noopt` 52 (62 and 52
members of the function table, all weak);
`nm -D --defined-only target/test-native/broken/libspq.so | grep -c -E
'SPQ(notifies|getCopyData)$'` prints 0; a second `make test-natives` compiles nothing;
`make check MODE=unit` still passes.

#### JDBC-PQ-02C-LOAD

Files: `src/main/c/sjni_load.c`, `src/main/c/sjni_load_broker.c`,
`src/main/c/sjni_load_broker.h`, `src/main/java/org/stuntgres/pq/PqLibrary.java`.
Design sections:4.2,9.4,5.1 rows1–3. The private header is not sjni.h/public ABI.

Failure-contract step: implement boolean load0 and the exact 9.4 observers in
PqLibrary.java. Return false on any helper/native-load failure, publish path/prefix
only after both provisional native strdup copies succeed, free partial copies, and
check accessor values before any Java publication. Zero feature mask remains valid.
PQ-03A's existing NativeLoaderTest/LoaderProbe first exercise load/observer failure
through the authorized loader and concrete fault-agent support below: first failure
leaves publication absent (or prior loaded state intact), then retry succeeds;
provisional allocation cleanup and accessor failure cannot latch a partial success.
PQ-02C adds no own JUnit file. Preserve three JNI exports plus JNI_OnLoad and the one
ordinary private broker getter, unchanged ldd inventory and whole unit pass.

Step. Write all four complete owner payloads as in4.2/9.4. Aggregate1114 includes
the private header; every production file remains<=500. Consume the reviewed
JDBC-PQ-00-TARGET-LOAD-CONTRACT prerequisite, not the superseded whole-lock blocks.

No JUnit test of its own: only `NativeLoader` may call `System.load` (rule R9), so the
load is first exercised by the tests of PQ-03A, which is the next part. Checks: `make
shim` exits 0 and `check_jni.sh` passes; `nm -D --defined-only
target/native/libstuntgres_jni.so | awk '{print $3}'` prints exactly
`Java_org_stuntgres_pq_PqLibrary_features0`, `..._libVersion0`, `..._load0`,
`JNI_OnLoad` and `stuntgres_jni_load_broker_v1`; the getter is one ordinary GLOBAL
DEFAULT FUNC, not weak/data/UNIQUE/IFUNC. `ldd target/native/libstuntgres_jni.so`
lists only `linux-vdso`, `libc.so.6` and the dynamic linker;
`make check MODE=unit` still passes.

#### JDBC-PQ-03A-LOADER

Files: `src/main/java/org/stuntgres/pq/NativeLoader.java`,
`src/main/java/org/stuntgres/pq/NativeExtractor.java` (the original future stub of11.2),
`src/test/java/org/stuntgres/pq/LoaderProbe.java`,
`src/test/java/org/stuntgres/pq/NativeLoaderTest.java`,
`src/test/resources/org/stuntgres/pq/loader-fault-agent.c`,
`src/test/resources/org/stuntgres/pq/loader-version-fixture.c`.
Design sections8.1/8.2/4.2/10.9 and the exact contracts below. No additional source,
shared generator, UTIL/header/build/harness/ChildJvm edit or prerequisite is added.

The complete future owner payload measures1447 physical code/test/resource lines:
NativeLoader216 + extraction stub22 + LoaderProbe595 + NativeLoaderTest200 +
agent C405 + typed fixture C9. Aggregate cap1450 includes the approved44-line
permanent actual-wait regression; production files<=500 and
individual tests/probes<=750 remain binding. Readable C resources count as source,
not generated data or encoded Java text. No assertion or scenario is dropped to fit.

Step: consume the complete corrected NativeLoader/PqLibrary and broker protocol.
Use short per-class reserve/work/publication/finally sections, preserve interruption
outside monitors, keep shimLoaded independently after target failure, and retain all
original properties/platform/literals/ten functional tests. Failure leaves first Java
publication wholly absent or preserves previous publication; same-child recovery,
valid zero, silent native false/-1 and exact pending Throwable identity remain required.
The original future NativeExtractor22 is an intentional03A extraction stub/interface
until03B, not an already-existing complete executable owner or proof of extraction.
This foundation compiles/reviews its source as such; it does NOT execute an invented
stub as working extraction runtime. Provided-target observations are prototype-only;
no-resource/extraction runtime requiring unavailable actual owners is a real dependency,
not a mockable pass. Retain those future-owner cases and their literal expectations.

The loader baseline agent is the byte-identical405-line emitted C from the retained
full prototype, stored as `loader-fault-agent.c` (baseline SHA256
61ca45c1714da009bc2a60e3d0c52d606911d5c3dce4d002e0b4c2a867501b87).
LoaderProbe resolves its same-package resource with getResourceAsStream and copies
exact bytes to fresh owned compiler storage; missing resource fails, no fallback.
Standard unfiltered Maven test-resource copying is sufficient. No source string,
base64, generated encoding, fifth Java helper or permanent alternate runner exists.

Preserve these nested LoaderProbe support interfaces:

```java
record FailureOutcome(int exitCode, String output) { }

static FailureOutcome runWithFaultAgent(Class<?> mainClass,
        java.util.Map<String, String> properties, String... arguments)
        throws java.io.IOException;

static native void armFault(String targetClass, String targetMethod,
        String operation, int occurrence, Throwable original,
        String reportingOperation);

static native void disarmFault();
```

Only fault tests invoke the agent launcher. It copies resource bytes, compiles with
CC-or-cc/current java.home includes, C11/GNU/O2/g/Wall/Wextra/Werror/fPIC/shared and
120-second compiler deadline; child is current JDK/classpath/properties, -Xcheck:jni,
-agentpath and60-second completion bound. Capture output through files, propagate
actual failures/interruption, terminate/reap only owned processes, and delete owned
source/object/library/output artifacts on every exit, preserving primary failure.
Ordinary probes use unchanged ChildJvm and neither build nor load an agent.

The permanent ordinary loader-flight scenario has dedicated owner AND waiter
`ensureLoaded` calls. Its coordinator holds the existing target monitor until
ThreadMXBean observes the owner blocked entering PqLibrary.load, the loader's
flightOwner equals that owner, and the interrupted waiter actually waits on the
loader monitor. Require the matching monitor class/identity, Object.wait/wait0
and NativeLoader.ensureLoaded frames, and consumed interruption before release.
Observe under that real monitor; no started-only or Thread.State-only oracle.
The separate PqLibrary success/error flights retain their slow encoding rendezvous,
real target-monitor wait acknowledgement and distinct same-target success versus
different-target PqException outcomes. One nested loader wait proves neither domain
for the other. All retain final interruption, publication and flight-cleanup checks.
These scenarios use ordinary ChildJvm without an agent or production inspection hook.

Agent_OnLoad registers VMInit/ClassPrepare only; JNI-table installation is live-phase
VMInit, not OnLoad. ClassPrepare registers only actual LoaderProbe controls. Filter
actual shim map and exact declaring class/native method before pending injection;
never use filename-substring/inherited-getter confusion or unsafe metadata while
pending. Preserve operation/occurrence, reportingOperation first occurrence,
EntryPending, supplied original Throwable, :after, safe variadic forwarding,
immutable saved pointers and one-shot/unsafe-pending assertions. Disarm restores the
original table and releases original global ownership; later arm reinstalls it.
Prove correct/wrong-target eligibility, ClassPrepare registration and repeated
arm/disarm/restoration/rearm on JDK17/21. No shared/user/JDT mutation or attach.
Historical helper-ledger scratch entries are not permanent03A symbols; actual UTIL
helper instrumentation witnesses stay separately compiled and honestly scoped.

Typed temporary targets use unchanged canonical fakepq.c/sjni.h symbol lists, NOT
its generic function bodies. Compile the generic TU SEPARATELY with ONLY
`-DSPQlibVersion=SPQresolutionOnlyLibVersion`; compile the int(void) companion TU
without that macro, then link actual objects. The unused renamed weak version is
resolution-only; no incompatible external declarations of SPQlibVersion remain.
The companion can be omitted for an intentionally missing-version case. Preserve
required/optional/broken omissions, source/type/symbol provenance and exact literals.
Direct typed call AND typed dynamic lookup must independently observe expected
version, with actual nm/readelf definition selection. These harmless targets prove
loader protocol, not database/backend behavior. Real callable libpq remains pinned
18.6 (180006/features31) for its independent positive witness.

NativeLoaderTest owns fixture preparation/cleanup around the whole class: fresh
full/noopt/broken/other directories, CC/current java.home includes, captured output,
120s per compiler, actual separate generic/typed objects, full-only actual shim copy,
noopt deliberately lacking shim, distinct other inode. No classpath META-INF/native
files are created; no-resource expectations stay intact. Failure propagates without
skip and deletes only its owned root after children exit. Ordinary probes remain
no-agent. Never mutate UTIL's permanent stand-in sources or shared builder outputs.

All source/hash/argv/results and bounded instrumentation must be retained before
removing own runnable scratch. Original whole-unit/mode checks and JNI-error-domain
requirements remain. The process protocol requires independent actual provider/CAS/
removal/refcount/provenance/full-suffix/condition/unlocked-constructor/identity/
residency/failure/publication/interruption evidence described in4.2; source wiring,
Java Thread.State or a model/echo is not runtime proof. Arbitrary unknown physical
unlock ownership is outside managed recovery, as defined in4.2, never a liveness pass.
No x86-64 result certifies AArch64 runtime. Finalcheck waiver is not a pass.

`LoaderProbe` (public final class with `main`): for each argument in order: an argument
that contains `=` sets that system property; `maps` prints `mapped shims=<a>
targets=<b>` where `a` counts the lines of `/proc/self/maps` that contain ` r-xp ` and
`libstuntgres_jni`, and `b` those that contain ` r-xp ` and end with `/libspq.so`; `load`
calls `NativeLoader.ensureLoaded()` and prints `loaded prefix=<prefix> features=<thirteen
characters 0 or 1, feature 0 first> file=<file name of PqLibrary.path()>`, or, on a
`PqException`, `failed kind=<kind> message=<message>`.

Tests to write first (`NativeLoaderTest`, `@UnitTest`). `N` is
the fresh owned temporary typed-fixture root prepared by LoaderProbe; `run(properties, classPath, steps...)` calls
`ChildJvm.run(LoaderProbe.class, ...)`, asserts exit code 0 and returns the output;
`ALL` is `loaded prefix=SPQ features=1111111111111 file=libspq.so\n`.
- `nothingIsMappedBeforeTheFirstLoad`: property `stuntgres.native.dir` = `N/full`, steps
  `maps load maps`: output `mapped shims=0 targets=0\n` + `ALL` + `mapped shims=1
  targets=1\n`.
- `directoryProperty`: the same property, steps `load load`: `ALL` + `ALL`.
- `directoryPropertyMustBeAbsoluteAndComplete`: `relative/dir` → `failed kind=2
  message=cannot load the stuntgres native libraries: stuntgres.native.dir=relative/dir:
  the path is not absolute\n`; `N/noopt` → `... stuntgres.native.dir=<N>/noopt:
  libstuntgres_jni.so not found\n`.
- `optionalFunctionsBecomeFeatureFlags`: test seam with shim `N/full/libstuntgres_jni.so`
  and library `N/noopt/libspq.so`: `loaded prefix=SPQ features=0000000000000
  file=libspq.so\n`.
- `missingRequiredFunctionsAreNamedAndALaterLoadSucceedsAndStays`: seam with library
  `N/broken/libspq.so`, steps `load`, `stuntgres.test.native.library=<N>/full/libspq.so`,
  `load`, `stuntgres.test.native.library=<N>/other/libspq.so`, `load`: output `failed
  kind=2 message=cannot use <N>/broken/libspq.so: 2 required symbols are missing:
  SPQgetCopyData, SPQnotifies\n` + `ALL` + `ALL`.
- `testSeamNeedsALibrary`: seam shim set, library property absent: `failed kind=2
  message=cannot load the stuntgres native libraries: stuntgres.test.native.library is
  not set\n`.
- `missingFile`: seam with library `/nonexistent/libspq.so`: `failed kind=2
  message=cannot load /nonexistent/libspq.so: no such file\n`.
- `noNativeFilesAnywhere`: no property: `failed kind=2 message=cannot load the stuntgres
  native libraries: no native files for linux-<arch> on the class path
  (META-INF/native/linux-<arch>/natives.sha256) and stuntgres.native.dir is not set\n`
  (`<arch>` is `x86_64` when `os.arch` is `amd64`, else `os.arch`).
- `unsupportedPlatforms`: properties `os.name` = `Mac OS X`, `os.arch` = `aarch64`:
  `failed kind=3 message=stuntgres supports Linux with glibc on x86_64 and aarch64 only;
  this JVM runs on Mac OS X aarch64\n`; `os.name` = `Linux`, `os.arch` = `riscv64`: the
  same text ending `on Linux riscv64\n`.
- `muslIsRecognisedInAMemoryMap` (no child JVM): a file with the lines `7f00-7f10 r-xp
  00000000 fd:01 1 /lib/ld-musl-x86_64.so.1` and `7f20-7f30 r-xp 00000000 fd:01 2
  /usr/lib/jvm/lib/server/libjvm.so` gives `NativeLoader.usesMusl(file)` true; a file
  with `.../libc.so.6` and `/home/musl/libjvm.so` gives false; a missing file gives
  false.


The complete test/probe/resource payloads below are future-owner contracts, not
currently available production03A or an extraction-runtime implementation.

Complete future03A `LoaderProbe.java`:

```java
package org.stuntgres.pq;

import java.io.IOException;
import java.io.InputStream;
import java.lang.management.ManagementFactory;
import java.lang.reflect.Field;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.AbstractList;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

/** Child-only ordinary loader observations and native-contract assertions. */
public final class LoaderProbe {
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String TARGET = "org/stuntgres/pq/PqLibrary";

    private LoaderProbe() {
    }

    record FailureOutcome(int exitCode, String output) { }

    static native void armFault(String targetClass, String targetMethod,
        String operation, int occurrence, Throwable original, String reportingOperation);

    static native void disarmFault();

    public static void main(String[] arguments) throws Exception {
        for (String argument : arguments) {
            int equals = argument.indexOf('=');
            if (equals >= 0) {
                System.setProperty(argument.substring(0, equals), argument.substring(equals + 1));
            } else if (argument.equals("maps")) {
                int shims = 0;
                int targets = 0;
                for (String line : Files.readAllLines(Path.of("/proc/self/maps"))) {
                    if (line.contains(" r-xp ")) {
                        if (line.contains("libstuntgres_jni")) shims++;
                        if (line.endsWith("/libspq.so")) targets++;
                    }
                }
                System.out.println("mapped shims=" + shims + " targets=" + targets);
            } else if (argument.equals("load")) {
                try {
                    NativeLoader.ensureLoaded();
                    StringBuilder bits = new StringBuilder();
                    for (int i = 0; i < Feature.COUNT; i++) {
                        bits.append(PqLibrary.hasFeature(i) ? '1' : '0');
                    }
                    System.out.println("loaded prefix=" + PqLibrary.prefix() + " features="
                        + bits + " file=" + Path.of(PqLibrary.path()).getFileName());
                } catch (PqException e) {
                    System.out.println("failed kind=" + e.kind() + " message=" + e.getMessage());
                }
            } else if (argument.startsWith("protocol:")) {
                String scenario = argument.substring("protocol:".length());
                protocol(scenario);
                System.out.println("protocol " + scenario + " ok");
            } else {
                throw new IllegalArgumentException("unknown loader step: " + argument);
            }
        }
    }

    static FailureOutcome runWithFaultAgent(Class<?> mainClass,
            Map<String, String> properties, String... arguments) throws IOException {
        Path directory = Files.createTempDirectory("stuntgres-fault-agent-");
        Throwable failure = null;
        try {
            Path source = directory.resolve("fault-agent.c");
            Path agent = directory.resolve("fault-agent.so");
            copyResource("loader-fault-agent.c", source);
            Path home = Path.of(System.getProperty("java.home"));
            String cc = System.getenv("CC");
            if (cc == null || cc.isEmpty()) cc = "cc";
            List<String> compiler = List.of(cc, "-std=c11", "-D_GNU_SOURCE", "-O2", "-g",
                "-Wall", "-Wextra", "-Werror", "-fPIC", "-shared",
                "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"),
                source.toString(), "-o", agent.toString(), "-ldl", "-lpthread");
            FailureOutcome compiled = execute(compiler, directory.resolve("compiler.out"), 120);
            if (compiled.exitCode() != 0) {
                throw new IOException("fault-agent compiler exited " + compiled.exitCode()
                    + ":\n" + compiled.output());
            }
            List<String> command = new ArrayList<>();
            command.add(home.resolve("bin/java").toString());
            command.add("--enable-native-access=ALL-UNNAMED");
            command.add("-Xcheck:jni");
            command.add("-agentpath:" + agent);
            command.add("-cp");
            command.add(System.getProperty("surefire.test.class.path",
                System.getProperty("java.class.path")));
            for (Map.Entry<String, String> property : properties.entrySet()) {
                command.add("-D" + property.getKey() + "=" + property.getValue());
            }
            command.add(mainClass.getName());
            command.addAll(List.of(arguments));
            return execute(command, directory.resolve("child.out"), 60);
        } catch (IOException | RuntimeException | Error error) {
            failure = error;
            throw error;
        } finally {
            try {
                deleteTree(directory);
            } catch (IOException cleanup) {
                if (failure != null) failure.addSuppressed(cleanup);
                else throw cleanup;
            }
        }
    }

    /** Builds only loader-test targets; the ordinary child never builds or loads an agent. */
    static Path prepareFixtures() throws IOException {
        Path directory = Files.createTempDirectory("stuntgres-loader-fixtures-");
        try {
            Path base = Path.of(System.getProperty("stuntgres.test.basedir")).toAbsolutePath();
            Path build = Path.of(System.getProperty("stuntgres.test.builddir")).toAbsolutePath();
            Path source = base.resolve("src/test/c/fakepq.c");
            Path version = directory.resolve("loader-version-fixture.c");
            copyResource("loader-version-fixture.c", version);
            Path home = Path.of(System.getProperty("java.home"));
            String cc = System.getenv("CC");
            if (cc == null || cc.isEmpty()) cc = "cc";
            for (String variant : List.of("full", "noopt", "broken", "other")) {
                Path output = Files.createDirectory(directory.resolve(variant));
                Path genericObject = output.resolve("fakepq.o");
                Path versionObject = output.resolve("loader-version-fixture.o");
                List<String> flags = List.of(cc, "-std=c11", "-Wall", "-Wextra", "-Werror",
                    "-fPIC", "-fvisibility=hidden", "-I" + base.resolve("src/main/c"),
                    "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"));
                List<String> generic = new ArrayList<>(flags);
                generic.add("-DFAKE_PREFIX=SPQ");
                generic.add("-DSPQlibVersion=SPQresolutionOnlyLibVersion");
                if (!variant.equals("noopt")) generic.add("-DFAKE_OPTIONAL");
                if (variant.equals("broken")) generic.add("-DFAKE_BROKEN");
                if (variant.equals("other")) generic.add("-DFAKE_OTHER");
                generic.addAll(List.of("-c", source.toString(), "-o", genericObject.toString()));
                compileFixture(generic, output.resolve("generic.compiler.out"));
                List<String> typed = new ArrayList<>(flags);
                typed.addAll(List.of("-c", version.toString(), "-o", versionObject.toString()));
                compileFixture(typed, output.resolve("version.compiler.out"));
                compileFixture(List.of(cc, "-shared", "-Wl,--no-undefined",
                    genericObject.toString(), versionObject.toString(), "-o",
                    output.resolve("libspq.so").toString()), output.resolve("linker.out"));
            }
            Files.copy(build.resolve("native/libstuntgres_jni.so"),
                directory.resolve("full/libstuntgres_jni.so"));
            return directory;
        } catch (IOException | RuntimeException | Error failure) {
            try {
                deleteTree(directory);
            } catch (IOException cleanup) {
                failure.addSuppressed(cleanup);
            }
            throw failure;
        }
    }

    private static void compileFixture(List<String> command, Path output) throws IOException {
        FailureOutcome compiled = execute(command, output, 120);
        if (compiled.exitCode() != 0) {
            throw new IOException("loader fixture compiler/linker exited " + compiled.exitCode()
                + ":\n" + compiled.output());
        }
    }

    /** Copies a checked-in C resource verbatim; no Java text-block escape processing. */
    private static void copyResource(String name, Path target) throws IOException {
        try (InputStream source = LoaderProbe.class.getResourceAsStream(name)) {
            if (source == null) throw new IOException("missing loader test resource: " + name);
            Files.copy(source, target);
        }
    }

    static void deleteTree(Path directory) throws IOException {
        IOException cleanup = null;
        try (var files = Files.walk(directory)) {
            for (Path file : files.sorted(java.util.Comparator.reverseOrder()).toList()) {
                try {
                    Files.deleteIfExists(file);
                } catch (IOException error) {
                    if (cleanup == null) cleanup = error;
                    else cleanup.addSuppressed(error);
                }
            }
        } catch (IOException error) {
            if (cleanup == null) cleanup = error;
            else cleanup.addSuppressed(error);
        }
        if (cleanup != null) throw cleanup;
    }

    private static FailureOutcome execute(List<String> command, Path output, int seconds)
            throws IOException {
        Process process = new ProcessBuilder(command).redirectErrorStream(true)
            .redirectOutput(output.toFile()).start();
        boolean interrupted = false;
        try {
            try {
                if (!process.waitFor(seconds, TimeUnit.SECONDS)) {
                    throw new IOException("owned process did not end in " + seconds + " s");
                }
            } catch (InterruptedException e) {
                interrupted = true;
                throw new IOException("interrupted while waiting for owned process", e);
            }
            return new FailureOutcome(process.exitValue(), Files.readString(output));
        } finally {
            if (process.isAlive()) process.destroyForcibly();
            for (;;) {
                try {
                    process.waitFor();
                    break;
                } catch (InterruptedException e) {
                    interrupted = true;
                }
            }
            if (interrupted) Thread.currentThread().interrupt();
        }
    }

    @FunctionalInterface
    private interface Action {
        void run() throws Throwable;
    }

    private static Throwable capture(Action action) {
        try {
            action.run();
            return null;
        } catch (Throwable error) {
            return error;
        }
    }

    private static void check(boolean value, String message) {
        if (!value) throw new AssertionError(message);
    }

    private static Object field(Class<?> owner, String name) throws Exception {
        Field field = owner.getDeclaredField(name);
        field.setAccessible(true);
        return field.get(null);
    }

    private static String library() {
        return System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
    }

    private static boolean unpublished() {
        if (PqLibrary.isLoaded() || PqLibrary.path() != null || PqLibrary.prefix() != null
                || PqLibrary.libVersion() != 0) return false;
        for (int i = 0; i < Feature.COUNT; i++) if (PqLibrary.hasFeature(i)) return false;
        return true;
    }

    private static void absent() {
        check(!PqLibrary.isLoaded(), "failed first attempt published loaded");
        check(PqLibrary.path() == null && PqLibrary.prefix() == null, "partial path/prefix");
        check(PqLibrary.libVersion() == 0, "partial version");
        for (int i = 0; i < Feature.COUNT; i++)
            check(!PqLibrary.hasFeature(i), "partial feature " + i);
    }

    private static void published() {
        check(PqLibrary.isLoaded(), "recovery did not publish loaded");
        check(library().equals(PqLibrary.path()), "wrong published path");
        check("SPQ".equals(PqLibrary.prefix()), "wrong published prefix");
        int expectedVersion = Integer.parseInt(System.getProperty("contract.version", "0"));
        int expectedFeatures = Integer.parseInt(System.getProperty("contract.features", "8191"));
        check(PqLibrary.libVersion() == expectedVersion, "wrong checked version");
        for (int i = 0; i < Feature.COUNT; i++) {
            check(PqLibrary.hasFeature(i) == ((expectedFeatures & (1 << i)) != 0),
                "wrong checked feature " + i);
        }
    }

    private static void establishShim() throws Exception {
        String target = library();
        System.setProperty(NativeLoader.TEST_LIBRARY_PROPERTY, "/nonexistent/libspq.so");
        Throwable failure = capture(NativeLoader::ensureLoaded);
        System.setProperty(NativeLoader.TEST_LIBRARY_PROPERTY, target);
        check(failure instanceof PqException, "missing target did not fail");
        check(((PqException) failure).kind() == PqException.LOAD_FAILED, "wrong load kind");
        absent();
        check(Boolean.TRUE.equals(field(NativeLoader.class, "shimLoaded")), "shim forgotten");
        check(field(NativeLoader.class, "flightOwner") == null, "loader flight leaked");
        check(field(PqLibrary.class, "flightOwner") == null, "target flight leaked");
    }

    private static void recover() throws Exception {
        PqLibrary.load(List.of(), library(), "SPQ");
        published();
        check(field(PqLibrary.class, "flightOwner") == null, "recovery flight leaked");
    }

    private static void observers() throws Exception {
        Object value = new Object();
        check(PqLibrary.checkedRequired(value) == value, "required copied identity");
        check(PqLibrary.checkedNullable(null, PqLibrary.class) == null, "SQL null rejected");
        check(PqLibrary.checkedNullable(value, PqLibrary.class) == value, "nullable copied");
        check(PqLibrary.checkedNonnegative(0) == 0, "zero features/version rejected");
        check(PqLibrary.checkedCode(-1) == -1, "ordinary -1 code rejected");
        check(PqLibrary.checkedCode(0) == 0, "zero code rejected");
        check(PqLibrary.checkedHandle(7) == 7, "valid handle changed");
        List<Action> failures = List.of(() -> PqLibrary.checkedRequired(null),
            () -> PqLibrary.checkedNullable(PqLibrary.class, PqLibrary.class),
            () -> PqLibrary.checkedNonnegative(-1), () -> PqLibrary.checkedCode(-2),
            () -> PqLibrary.checkedHandle(0));
        for (Action action : failures) {
            Throwable error = capture(action);
            check(error instanceof PqException, "observer returned success");
            check(((PqException) error).kind() == PqException.CALL_FAILED, "observer kind");
            check(RESIDUAL.equals(error.getMessage()), "observer residual diagnostic");
        }
    }

    private static void fault(String method, String operation, boolean pending,
            boolean callFailedOriginal, boolean reportFailure) throws Exception {
        establishShim();
        Throwable original = pending ? callFailedOriginal
            ? new PqException(PqException.CALL_FAILED, "original-call-failed")
            : new IllegalStateException("original-runtime") : null;
        String path = reportFailure ? "/nonexistent/libspq.so" : library();
        List<String> dependencies = operation.startsWith("GetObjectArrayElement")
            ? List.of(System.getProperty(NativeLoader.TEST_SHIM_PROPERTY)) : List.of();
        armFault(TARGET, method, operation, 1, original, "");
        Throwable error;
        try {
            error = capture(() -> PqLibrary.load(dependencies, path, "SPQ"));
        } finally {
            disarmFault();
        }
        boolean remainedAbsent = unpublished();
        Object remainingOwner = field(PqLibrary.class, "flightOwner");
        recover();
        check(remainedAbsent, "fault partially published Java state");
        check(remainingOwner == null, "fault leaked flight");
        check(error != null, "fault returned success");
        if (pending) {
            check(error == original, "original throwable identity lost");
        } else {
            check(error instanceof PqException, "silent failure was not residual");
            check(((PqException) error).kind() == PqException.CALL_FAILED, "residual kind");
            check(RESIDUAL.equals(error.getMessage()), "residual message");
        }
        for (int i = 0; i < 256; i++) PqLibrary.load(List.of(), library(), "SPQ");
        published();
    }

    private static void eligibility() throws Exception {
        establishShim();
        Throwable original = new IllegalStateException("selected-original");
        armFault("org/stuntgres/pq/NotPqLibrary", "load0", "EntryPending", 1, original, "");
        try {
            PqLibrary.load(List.of(), library(), "SPQ");
        } finally {
            disarmFault();
        }
        published();
        armFault(TARGET, "notLoad0", "EntryPending", 1, original, "");
        try {
            PqLibrary.load(List.of(), library(), "SPQ");
        } finally {
            disarmFault();
        }
        for (int i = 0; i < 3; i++) {
            armFault(TARGET, "load0", "EntryPending", 1, original, "");
            Throwable error;
            try {
                error = capture(() -> PqLibrary.load(List.of(), library(), "SPQ"));
            } finally {
                disarmFault();
            }
            check(error == original, "rearmed selected method did not preserve identity");
            recover();
        }
        for (String accessor : List.of("features0", "libVersion0")) {
            armFault(TARGET, accessor, "EntryPending", 1, original, "");
            Throwable observed;
            try {
                PqLibrary.load(List.of(), library(), "SPQ");
                PqLibrary.load(List.of(), library(), "SPQ");
                var method = PqLibrary.class.getDeclaredMethod(accessor);
                method.setAccessible(true);
                observed = capture(() -> {
                    try {
                        method.invoke(null);
                    } catch (java.lang.reflect.InvocationTargetException e) {
                        throw e.getCause();
                    }
                });
            } finally {
                disarmFault();
            }
            check(observed == original, "published load duplicated checked " + accessor);
            recover();
        }
        String path = PqLibrary.path();
        int version = PqLibrary.libVersion();
        Throwable rejected = capture(() -> PqLibrary.load(List.of(), "/different/libspq.so", "SPQ"));
        check(rejected instanceof PqException, "different target accepted");
        check(path.equals(PqLibrary.path()) && version == PqLibrary.libVersion(),
            "later rejection changed publication");
        published();
    }

    private static void encodingAndReentry() throws Exception {
        establishShim();
        Object lock = field(PqLibrary.class, "LOCK");
        check(lock == "org.stuntgres.pq.PqLibrary/process-target-load", "noncanonical lock");
        RuntimeException original = new IllegalStateException("encoding-original");
        List<String> bad = new AbstractList<>() {
            @Override public int size() {
                check(!Thread.holdsLock(lock), "list access under Java monitor");
                throw original;
            }
            @Override public String get(int index) {
                throw new AssertionError("unexpected element access");
            }
        };
        check(capture(() -> PqLibrary.load(bad, library(), "SPQ")) == original,
            "encoding throwable identity changed");
        absent();
        check(field(PqLibrary.class, "flightOwner") == null, "encoding leaked flight");
        List<String> recursive = new AbstractList<>() {
            @Override public int size() {
                check(!Thread.holdsLock(lock), "reentry list access under monitor");
                Throwable refused = capture(() -> PqLibrary.load(List.of(), library(), "SPQ"));
                check(refused instanceof PqException, "same-thread reentry not refused");
                try {
                    check(field(PqLibrary.class, "flightOwner") == Thread.currentThread(),
                        "inner refusal cleared outer flight");
                } catch (Exception e) {
                    throw new AssertionError(e);
                }
                return 0;
            }
            @Override public String get(int index) {
                throw new AssertionError("unexpected element access");
            }
        };
        PqLibrary.load(recursive, library(), "SPQ");
        published();
    }

    private static void await(CountDownLatch latch) {
        try {
            check(latch.await(10, TimeUnit.SECONDS), "protocol latch timed out");
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new AssertionError(e);
        }
    }

    /** Observe the real monitor and owning method, not merely a thread state. */
    private static void awaitMonitor(Thread thread, Object lock, Thread.State state,
            Class<?> caller) {
        var threads = ManagementFactory.getThreadMXBean();
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
        do {
            synchronized (lock) {
                var info = threads.getThreadInfo(thread.getId(), 32);
                var monitor = info == null ? null : info.getLockInfo();
                boolean inCaller = false;
                boolean inWait = false;
                String method = caller == NativeLoader.class ? "ensureLoaded" : "load";
                if (info != null) {
                    for (StackTraceElement frame : info.getStackTrace()) {
                        inCaller |= frame.getClassName().equals(caller.getName())
                            && frame.getMethodName().equals(method);
                        inWait |= frame.getClassName().equals("java.lang.Object")
                            && (frame.getMethodName().equals("wait")
                                || frame.getMethodName().equals("wait0"));
                    }
                }
                if (info != null && info.getThreadState() == state && monitor != null
                        && monitor.getIdentityHashCode() == System.identityHashCode(lock)
                        && monitor.getClassName().equals(lock.getClass().getName()) && inCaller
                        && (state != Thread.State.WAITING || inWait && !thread.isInterrupted())) return;
            }
            Thread.yield();
        } while (System.nanoTime() < deadline);
        throw new AssertionError("did not observe " + thread.getName() + " in " + caller.getName());
    }

    private static void flights(boolean waiterFails, boolean loaderWaiter) throws Exception {
        establishShim();
        Object targetLock = field(PqLibrary.class, "LOCK");
        Object loaderLock = field(NativeLoader.class, "LOCK");
        CountDownLatch encoding = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        AtomicReference<Throwable> ownerError = new AtomicReference<>();
        AtomicReference<Throwable> waiterError = new AtomicReference<>();
        List<String> slow = new AbstractList<>() {
            @Override public int size() {
                check(!Thread.holdsLock(targetLock), "encoding under monitor");
                encoding.countDown();
                await(release);
                return 0;
            }
            @Override public String get(int index) {
                throw new AssertionError("unexpected slow element access");
            }
        };
        Thread owner = new Thread(() -> ownerError.set(capture(() -> {
            if (loaderWaiter) NativeLoader.ensureLoaded();
            else PqLibrary.load(slow, library(), "SPQ");
        })), "load-owner");
        Thread waiter = new Thread("load-waiter") {
            @Override public void interrupt() {
                if (Thread.currentThread() == this) {
                    check(!Thread.holdsLock(targetLock) && !Thread.holdsLock(loaderLock),
                        "interruption restored under monitor");
                }
                super.interrupt();
            }
            @Override public void run() {
                interrupt();
                Throwable error = capture(() -> {
                    if (loaderWaiter) NativeLoader.ensureLoaded();
                    else PqLibrary.load(List.of(), waiterFails ? "/different/libspq.so" : library(), "SPQ");
                });
                if (!isInterrupted()) error = new AssertionError("waiter interrupt status lost");
                waiterError.set(error);
            }
        };
        try {
            if (loaderWaiter) {
                // Hold only the target gate: the loader owner must release its own monitor.
                synchronized (targetLock) {
                    owner.start();
                    awaitMonitor(owner, targetLock, Thread.State.BLOCKED, PqLibrary.class);
                    synchronized (loaderLock) {
                        check(field(NativeLoader.class, "flightOwner") == owner, "loader owner not reserved");
                    }
                    waiter.start();
                    awaitMonitor(waiter, loaderLock, Thread.State.WAITING, NativeLoader.class);
                }
            } else {
                owner.start();
                await(encoding);
                synchronized (targetLock) {
                    check(field(PqLibrary.class, "flightOwner") == owner, "owner not reserved");
                }
                synchronized (loaderLock) {
                    check(field(NativeLoader.class, "flightOwner") == null, "unexpected loader owner");
                }
                waiter.start();
                awaitMonitor(waiter, targetLock, Thread.State.WAITING, PqLibrary.class);
            }
        } finally {
            release.countDown();
            owner.join(10000);
            waiter.join(10000);
        }
        check(!owner.isAlive() && !waiter.isAlive(), "flight did not complete");
        check(ownerError.get() == null, "owner failed: " + ownerError.get());
        if (waiterFails) check(waiterError.get() instanceof PqException, "waiter did not reject");
        else check(waiterError.get() == null, "waiter failed: " + waiterError.get());
        check(field(PqLibrary.class, "flightOwner") == null, "target flight remains");
        check(field(NativeLoader.class, "flightOwner") == null, "loader flight remains");
        published();
    }

    private static void shimRecovery() throws Exception {
        establishShim();
        System.setProperty(NativeLoader.TEST_SHIM_PROPERTY, "/nonexistent/shim.so");
        NativeLoader.ensureLoaded();
        published();
        check(Boolean.TRUE.equals(field(NativeLoader.class, "shimLoaded")), "shim success lost");
    }

    private static void protocol(String scenario) throws Exception {
        switch (scenario) {
            case "observers" -> observers();
            case "eligibility" -> eligibility();
            case "encoding-reentry" -> encodingAndReentry();
            case "flights-success" -> flights(false, false);
            case "flights-error" -> flights(true, false);
            case "loader-flight" -> flights(false, true);
            case "shim-recovery" -> shimRecovery();
            default -> {
                String[] fields = scenario.split("/", -1);
                check(fields.length == 5 && fields[0].equals("fault"), "unknown protocol");
                fault(fields[1], fields[2], fields[3].startsWith("pending"),
                    fields[3].equals("pending-call"), fields[4].equals("report"));
            }
        }
    }

}
```

Complete future03A `NativeLoaderTest.java`:

```java
package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.stuntgres.testing.ChildJvm;
import org.stuntgres.testing.UnitTest;

@UnitTest
class NativeLoaderTest {
    private static Path N;
    private static final String ALL = "loaded prefix=SPQ features=1111111111111 file=libspq.so\n";
    private static final String FAILED = "failed kind=2 message=";
    private static final String LOAD = "cannot load the stuntgres native libraries: ";
    @TempDir Path temporary;

    @BeforeAll
    static void prepareFixtures() throws Exception {
        N = LoaderProbe.prepareFixtures();
    }

    @AfterAll
    static void removeFixtures() throws Exception {
        if (N != null) LoaderProbe.deleteTree(N);
    }

    private String run(Map<String, String> properties, List<String> classPath,
            String... steps) throws Exception {
        ChildJvm.Outcome outcome = ChildJvm.run(LoaderProbe.class, properties, classPath, steps);
        assertEquals(0, outcome.exitCode(), outcome.output());
        return outcome.output();
    }

    private Map<String, String> directory(String name) {
        return Map.of(NativeLoader.DIR_PROPERTY, N.resolve(name).toString());
    }

    private Map<String, String> seam(String target) {
        return Map.of(NativeLoader.TEST_SHIM_PROPERTY, N.resolve("full/libstuntgres_jni.so").toString(),
            NativeLoader.TEST_LIBRARY_PROPERTY, target);
    }

    @Test
    void nothingIsMappedBeforeTheFirstLoad() throws Exception {
        assertEquals("mapped shims=0 targets=0\n" + ALL + "mapped shims=1 targets=1\n",
            run(directory("full"), List.of(), "maps", "load", "maps"));
    }

    @Test
    void directoryProperty() throws Exception {
        assertEquals(ALL + ALL, run(directory("full"), List.of(), "load", "load"));
    }

    @Test
    void directoryPropertyMustBeAbsoluteAndComplete() throws Exception {
        assertEquals(FAILED + LOAD + "stuntgres.native.dir=relative/dir: the path is not absolute\n",
            run(Map.of(NativeLoader.DIR_PROPERTY, "relative/dir"), List.of(), "load"));
        assertEquals(FAILED + LOAD + "stuntgres.native.dir=" + N
            + "/noopt: libstuntgres_jni.so not found\n",
            run(directory("noopt"), List.of(), "load"));
    }

    @Test
    void optionalFunctionsBecomeFeatureFlags() throws Exception {
        assertEquals("loaded prefix=SPQ features=0000000000000 file=libspq.so\n",
            run(seam(N.resolve("noopt/libspq.so").toString()), List.of(), "load"));
    }

    @Test
    void missingRequiredFunctionsAreNamedAndALaterLoadSucceedsAndStays() throws Exception {
        String broken = N.resolve("broken/libspq.so").toString();
        assertEquals(FAILED + "cannot use " + broken + ": 2 required symbols are missing: "
            + "SPQgetCopyData, SPQnotifies\n" + ALL + ALL,
            run(seam(broken), List.of(), "load",
                NativeLoader.TEST_LIBRARY_PROPERTY + "=" + N.resolve("full/libspq.so"), "load",
                NativeLoader.TEST_LIBRARY_PROPERTY + "=" + N.resolve("other/libspq.so"), "load"));
    }

    @Test
    void testSeamNeedsALibrary() throws Exception {
        assertEquals(FAILED + LOAD + "stuntgres.test.native.library is not set\n",
            run(Map.of(NativeLoader.TEST_SHIM_PROPERTY,
                N.resolve("full/libstuntgres_jni.so").toString()), List.of(), "load"));
    }

    @Test
    void missingFile() throws Exception {
        assertEquals(FAILED + "cannot load /nonexistent/libspq.so: no such file\n",
            run(seam("/nonexistent/libspq.so"), List.of(), "load"));
    }

    @Test
    void noNativeFilesAnywhere() throws Exception {
        String cpu = System.getProperty("os.arch");
        String arch = cpu.equals("amd64") ? "x86_64" : cpu;
        assertEquals(FAILED + LOAD + "no native files for linux-" + arch + " on the class path "
            + "(META-INF/native/linux-" + arch + "/natives.sha256) and stuntgres.native.dir is not set\n",
            run(Map.of(), List.of(), "load"));
    }

    @Test
    void unsupportedPlatforms() throws Exception {
        String text = "failed kind=3 message=stuntgres supports Linux with glibc on x86_64 "
            + "and aarch64 only; this JVM runs on ";
        assertEquals(text + "Mac OS X aarch64\n",
            run(Map.of("os.name", "Mac OS X", "os.arch", "aarch64"), List.of(), "load"));
        assertEquals(text + "Linux riscv64\n",
            run(Map.of("os.name", "Linux", "os.arch", "riscv64"), List.of(), "load"));
    }

    @Test
    void muslIsRecognisedInAMemoryMap() throws Exception {
        Path maps = temporary.resolve("maps");
        Files.writeString(maps, "7f00-7f10 r-xp 00000000 fd:01 1 /lib/ld-musl-x86_64.so.1\n"
            + "7f20-7f30 r-xp 00000000 fd:01 2 /usr/lib/jvm/lib/server/libjvm.so\n");
        assertTrue(NativeLoader.usesMusl(maps));
        Files.writeString(maps, "7f00-7f10 r-xp 00000000 fd:01 1 /lib/libc.so.6\n"
            + "7f20-7f30 r-xp 00000000 fd:01 2 /home/musl/libjvm.so\n");
        assertFalse(NativeLoader.usesMusl(maps));
        assertFalse(NativeLoader.usesMusl(temporary.resolve("missing")));
    }

    private void ordinaryProtocol(String scenario) throws Exception {
        assertEquals("protocol " + scenario + " ok\n",
            run(seam(N.resolve("full/libspq.so").toString()), List.of(), "protocol:" + scenario));
    }

    private void faultProtocol(String scenario) throws Exception {
        LoaderProbe.FailureOutcome outcome = LoaderProbe.runWithFaultAgent(LoaderProbe.class,
            seam(N.resolve("full/libspq.so").toString()), "protocol:" + scenario);
        assertEquals(0, outcome.exitCode(), outcome.output());
        assertEquals("protocol " + scenario + " ok\n", outcome.output());
    }

    @Test
    void exactObserverDomainsAndValidZero() throws Exception {
        ordinaryProtocol("observers");
    }

    @Test
    void encodingFailureReleasesAndSameThreadRefusalKeepsOuterFlight() throws Exception {
        ordinaryProtocol("encoding-reentry");
    }

    @Test
    void successfulShimSurvivesTargetFailure() throws Exception {
        ordinaryProtocol("shim-recovery");
    }

    @Test
    void concurrentPublicationAndInterruptRestorationOnEveryOutcome() throws Exception {
        ordinaryProtocol("flights-success");
        ordinaryProtocol("flights-error");
        ordinaryProtocol("loader-flight");
    }

    @Test
    void classPrepareRegistrationMethodFilterRestorationAndRearm() throws Exception {
        faultProtocol("eligibility");
    }

    @Test
    void nullOnlyInputAndAccessorFailuresDoNotPublishAndRecover() throws Exception {
        faultProtocol("fault/load0/GetObjectArrayElement/silent/input");
        for (String method : List.of("load0", "features0", "libVersion0")) {
            faultProtocol("fault/" + method + "/EntryPending/pending/input");
            faultProtocol("fault/" + method + "/EntryPending/pending-call/input");
        }
    }

    @Test
    void pendingInputHelpersPreserveOriginalAndReleaseBeforeRecovery() throws Exception {
        for (String operation : List.of("GetArrayLength", "GetArrayLength:after",
                "GetByteArrayRegion", "GetByteArrayRegion:after",
                "GetObjectArrayElement", "GetObjectArrayElement:after")) {
            faultProtocol("fault/load0/" + operation + "/pending/input");
        }
    }

    @Test
    void reportingFailureIsResidualOrPreservesExactPendingOriginal() throws Exception {
        for (String operation : List.of("FindClass", "GetMethodID", "NewByteArray",
                "NewObject", "Throw")) {
            faultProtocol("fault/load0/" + operation + "/silent/report");
        }
        for (String operation : List.of("SetByteArrayRegion", "SetByteArrayRegion:after",
                "NewObject:after")) {
            faultProtocol("fault/load0/" + operation + "/pending/report");
        }
    }
}
```

Complete future03A `loader-fault-agent.c`:

```c
/* Embedded child-only fault agent. Never linked into a production shim. */
#include <jni.h>
#include <jvmti.h>
#include <dlfcn.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdatomic.h>
#include <stdio.h>
#include <string.h>

static jvmtiEnv *ti;
/* Immutable process-lifetime function pointers keep in-flight hooks safe even
 * after table restoration. JVMTI-allocated copies are freed during install. */
static jniNativeInterface base_functions;
static const jniNativeInterface *original = &base_functions;
static atomic_int ready;
static pthread_t owner;
static int armed;
static jthrowable throwable;
struct fault { char op[64]; int nth, mode, seen, hits; };
static struct fault slots[2];
static jlong null_only, pending_injected, unsafe_pending, checks;
static jniNativeInterface forwarding;
static int table_installed;
static char target_class[256], target_method[128];
static int selected;
static void *selected_map;

static void assertion(JNIEnv *env, const char *message)
{
    if (original->ExceptionCheck(env)) return;
    jclass cls = original->FindClass(env, "java/lang/AssertionError");
    if (cls != NULL) {
        (void) original->ThrowNew(env, cls, message);
        original->DeleteLocalRef(env, cls);
    }
}

static int candidate(JNIEnv *env, void *pc)
{
    Dl_info info;
    if (!atomic_load_explicit(&ready, memory_order_acquire)
        || !pthread_equal(owner, pthread_self()) || !armed || !dladdr(pc, &info)
        || info.dli_fname == NULL) return 0;
    /* Never invoke JVMTI metadata inspection with a pending exception. A pending
     * hook can only continue the selected native invocation that injected it. */
    if (original->ExceptionCheck(env)) return selected && info.dli_fbase == selected_map;
    selected = 0;
    selected_map = NULL;
    jvmtiFrameInfo frame;
    jint count = 0;
    if ((*ti)->GetStackTrace(ti, NULL, 0, 1, &frame, &count) != JVMTI_ERROR_NONE
        || count != 1) {
        assertion(env, "cannot inspect current native method");
        return -1;
    }
    jclass declaring = NULL;
    char *signature = NULL, *method = NULL;
    jvmtiError a = (*ti)->GetMethodDeclaringClass(ti, frame.method, &declaring);
    jvmtiError b = a == JVMTI_ERROR_NONE
        ? (*ti)->GetClassSignature(ti, declaring, &signature, NULL) : a;
    jvmtiError c = b == JVMTI_ERROR_NONE
        ? (*ti)->GetMethodName(ti, frame.method, &method, NULL, NULL) : b;
    if (c == JVMTI_ERROR_NONE) {
        size_t n = strlen(target_class);
        selected = signature != NULL && strlen(signature) == n + 2
            && signature[0] == 'L' && signature[n + 1] == ';'
            && memcmp(signature + 1, target_class, n) == 0
            && method != NULL && strcmp(method, target_method) == 0;
    }
    if (signature != NULL) (void) (*ti)->Deallocate(ti, (unsigned char *) signature);
    if (method != NULL) (void) (*ti)->Deallocate(ti, (unsigned char *) method);
    if (declaring != NULL) original->DeleteLocalRef(env, declaring);
    if (c != JVMTI_ERROR_NONE) {
        assertion(env, "cannot inspect declaring native method");
        return -1;
    }
    if (selected) {
        /* Validate the actual shim object, including NativeLoader's private copy,
         * rather than accepting a filename substring or an inherited JNI symbol. */
        void *pin = dlopen(info.dli_fname, RTLD_NOW | RTLD_NOLOAD);
        Dl_info defining;
        void *entry = pin == NULL ? NULL
            : dlsym(pin, "Java_org_stuntgres_pq_PqLibrary_load0");
        selected = entry != NULL && dladdr(entry, &defining)
            && defining.dli_fbase == info.dli_fbase;
        if (pin != NULL) (void) dlclose(pin);
        if (selected) selected_map = info.dli_fbase;
    }
    return selected;
}
static int fire(JNIEnv *env, const char *op, void *pc)
{
    int eligible = candidate(env, pc);
    if (eligible < 0) return 2;
    if (!eligible) return 0;
    if (original->ExceptionCheck(env)) {
        unsafe_pending++;
        return 2; /* Fail the proof, but do not execute an unsafe real JNI call. */
    }
    for (int i = 0; i < 2; i++) {
        struct fault *f = &slots[i];
        if (strcmp(op, f->op) != 0 || ++f->seen != f->nth) continue;
        f->hits++;
        if (f->mode == 1) {
            if (!original->ExceptionCheck(env)) null_only++;
            return 1;
        }
        if (f->mode == 2 || f->mode == 3) {
            /* Mode 3 is injected AFTER a genuine successful operation. */
            if (f->mode == 2) {
                (void) original->Throw(env, throwable);
                if (original->ExceptionCheck(env)) pending_injected++;
            }
            return f->mode;
        }
    }
    return 0;
}
static void after(JNIEnv *env, int mode)
{
    if (mode == 3 && !original->ExceptionCheck(env)) {
        (void) original->Throw(env, throwable);
        if (original->ExceptionCheck(env)) pending_injected++;
    }
}
#define PC __builtin_return_address(0)
#define REF_HOOK(name, type, params, args) \
static type JNICALL hook_##name params { \
    int mode = fire(env, #name, PC); \
    if (mode == 1 || mode == 2) return NULL; \
    type result = original->name args; after(env, mode); return result; \
}
REF_HOOK(FindClass, jclass, (JNIEnv *env, const char *name), (env, name))
REF_HOOK(GetMethodID, jmethodID, (JNIEnv *env, jclass cls, const char *name, const char *sig),
         (env, cls, name, sig))
REF_HOOK(NewByteArray, jbyteArray, (JNIEnv *env, jsize n), (env, n))
REF_HOOK(NewIntArray, jintArray, (JNIEnv *env, jsize n), (env, n))
REF_HOOK(NewObjectArray, jobjectArray, (JNIEnv *env, jsize n, jclass cls, jobject init),
         (env, n, cls, init))
REF_HOOK(GetObjectArrayElement, jobject, (JNIEnv *env, jobjectArray a, jsize i), (env, a, i))

/* Ellipsis must be converted to a va_list and forwarded to the saved V variant. */
static jobject JNICALL hook_NewObject(JNIEnv *env, jclass cls, jmethodID ctor, ...)
{
    int mode = fire(env, "NewObject", PC);
    if (mode == 1 || mode == 2) return NULL;
    va_list ap;
    va_start(ap, ctor);
    jobject result = original->NewObjectV(env, cls, ctor, ap);
    va_end(ap);
    after(env, mode);
    return result;
}
static jobject JNICALL hook_NewObjectV(JNIEnv *env, jclass cls, jmethodID ctor, va_list ap)
{
    int mode = fire(env, "NewObject", PC);
    if (mode == 1 || mode == 2) return NULL;
    jobject result = original->NewObjectV(env, cls, ctor, ap);
    after(env, mode);
    return result;
}
static jobject JNICALL hook_NewObjectA(JNIEnv *env, jclass cls, jmethodID ctor, const jvalue *ap)
{
    int mode = fire(env, "NewObject", PC);
    if (mode == 1 || mode == 2) return NULL;
    jobject result = original->NewObjectA(env, cls, ctor, ap);
    after(env, mode);
    return result;
}
#define REGION_HOOK(name, arraytype, ctype) \
static void JNICALL hook_##name(JNIEnv *env, arraytype a, jsize start, jsize n, ctype *buf) { \
    int mode = fire(env, #name, PC); \
    if (mode == 1 || mode == 2) return; \
    original->name(env, a, start, n, buf); after(env, mode); \
}
REGION_HOOK(GetByteArrayRegion, jbyteArray, jbyte)
REGION_HOOK(GetIntArrayRegion, jintArray, jint)
REGION_HOOK(SetByteArrayRegion, jbyteArray, const jbyte)
REGION_HOOK(SetIntArrayRegion, jintArray, const jint)
static void JNICALL hook_SetObjectArrayElement(JNIEnv *env, jobjectArray a, jsize i, jobject obj)
{
    int mode = fire(env, "SetObjectArrayElement", PC);
    if (mode == 1 || mode == 2) return;
    original->SetObjectArrayElement(env, a, i, obj);
    after(env, mode);
}
static jsize JNICALL hook_GetArrayLength(JNIEnv *env, jarray a)
{
    int mode = fire(env, "GetArrayLength", PC);
    if (mode == 1 || mode == 2) return 0;
    jsize result = original->GetArrayLength(env, a);
    after(env, mode);
    return result;
}
static jint JNICALL hook_EnsureLocalCapacity(JNIEnv *env, jint n)
{
    int mode = fire(env, "EnsureLocalCapacity", PC);
    if (mode == 1 || mode == 2) return JNI_ERR;
    jint result = original->EnsureLocalCapacity(env, n);
    after(env, mode);
    return result;
}
static jint JNICALL hook_Throw(JNIEnv *env, jthrowable obj)
{
    int mode = fire(env, "Throw", PC);
    if (mode == 1 || mode == 2) return JNI_ERR;
    jint result = original->Throw(env, obj);
    after(env, mode);
    return result;
}
/* Inject before the candidate's first pending-entry check, not by replacing a
 * function outcome. ExceptionCheck itself is allowed while pending. */
static jboolean JNICALL hook_ExceptionCheck(JNIEnv *env)
{
    if (candidate(env, PC)) checks++;
    if (candidate(env, PC) && !original->ExceptionCheck(env)) {
        for (int i = 0; i < 2; i++) {
            struct fault *f = &slots[i];
            if (strcmp(f->op, "EntryPending") == 0 && ++f->seen == f->nth) {
                f->hits++;
                (void) original->Throw(env, throwable);
                if (original->ExceptionCheck(env)) pending_injected++;
                break;
            }
        }
    }
    return original->ExceptionCheck(env);
}
static void JNICALL on_vm_init(jvmtiEnv *jvmti, JNIEnv *env, jthread thread)
{
    (void) jvmti; (void) thread;
    jniNativeInterface *snapshot = NULL, *installed = NULL;
    if ((*ti)->GetJNIFunctionTable(ti, &snapshot) != JVMTI_ERROR_NONE ||
        (*ti)->GetJNIFunctionTable(ti, &installed) != JVMTI_ERROR_NONE) {
        if (snapshot != NULL) (void) (*ti)->Deallocate(ti, (unsigned char *) snapshot);
        if (installed != NULL) (void) (*ti)->Deallocate(ti, (unsigned char *) installed);
        jclass e = (*env)->FindClass(env, "java/lang/AssertionError");
        if (e != NULL) (*env)->ThrowNew(env, e, "GetJNIFunctionTable failed");
        return;
    }
    base_functions = *snapshot;
    if ((*ti)->Deallocate(ti, (unsigned char *) snapshot) != JVMTI_ERROR_NONE) {
        (void) (*ti)->Deallocate(ti, (unsigned char *) installed);
        jclass e = (*env)->FindClass(env, "java/lang/AssertionError");
        if (e != NULL) (*env)->ThrowNew(env, e, "Deallocate JNI snapshot failed");
        return;
    }
#define SET(name) installed->name = hook_##name
    SET(FindClass); SET(GetMethodID); SET(NewByteArray); SET(NewIntArray);
    SET(NewObjectArray); SET(GetObjectArrayElement); SET(NewObject); SET(NewObjectV);
    SET(NewObjectA); SET(GetByteArrayRegion); SET(GetIntArrayRegion);
    SET(SetByteArrayRegion); SET(SetIntArrayRegion); SET(SetObjectArrayElement);
    SET(GetArrayLength); SET(EnsureLocalCapacity); SET(Throw);
    SET(ExceptionCheck);
#undef SET
    forwarding = *installed;
    jvmtiError set = (*ti)->SetJNIFunctionTable(ti, &forwarding);
    if ((*ti)->Deallocate(ti, (unsigned char *) installed) != JVMTI_ERROR_NONE) {
        assertion(env, "Deallocate redirected JNI table failed");
        return;
    }
    if (set != JVMTI_ERROR_NONE) {
        assertion(env, "SetJNIFunctionTable failed");
        return;
    }
    table_installed = 1;
}

static int copy_control(JNIEnv *env, jstring value, char *out, size_t capacity)
{
    if (value == NULL) {
        assertion(env, "null fault control");
        return 0;
    }
    const char *text = original->GetStringUTFChars(env, value, NULL);
    if (text == NULL) return 0;
    size_t n = strlen(text);
    if (n < capacity) memcpy(out, text, n + 1);
    original->ReleaseStringUTFChars(env, value, text);
    if (n >= capacity) assertion(env, "fault control is too long");
    return n < capacity;
}

static void JNICALL arm_fault(JNIEnv *env, jclass cls, jstring target,
    jstring method, jstring operation, jint occurrence, jthrowable obj, jstring reporter)
{
    (void) cls;
    if (atomic_load_explicit(&ready, memory_order_acquire)
        && !pthread_equal(owner, pthread_self())) {
        assertion(env, "fault control changed threads");
        return;
    }
    if (armed || occurrence < 1) {
        assertion(env, "invalid or already armed fault interval");
        return;
    }
    memset(slots, 0, sizeof slots);
    if (!copy_control(env, target, target_class, sizeof target_class)
        || !copy_control(env, method, target_method, sizeof target_method)
        || !copy_control(env, operation, slots[0].op, sizeof slots[0].op)
        || !copy_control(env, reporter, slots[1].op, sizeof slots[1].op)) return;
    size_t n = strlen(slots[0].op);
    int after_mode = n >= 6 && strcmp(slots[0].op + n - 6, ":after") == 0;
    if (after_mode) slots[0].op[n - 6] = '\0';
    const char *op = slots[0].op;
    int entry = strcmp(op, "EntryPending") == 0;
    int reference = strcmp(op, "FindClass") == 0 || strcmp(op, "GetMethodID") == 0
        || strcmp(op, "NewByteArray") == 0 || strcmp(op, "NewIntArray") == 0
        || strcmp(op, "NewObjectArray") == 0 || strcmp(op, "GetObjectArrayElement") == 0
        || strcmp(op, "NewObject") == 0;
    int error = strcmp(op, "EnsureLocalCapacity") == 0 || strcmp(op, "Throw") == 0;
    int region = strcmp(op, "GetByteArrayRegion") == 0
        || strcmp(op, "GetIntArrayRegion") == 0 || strcmp(op, "SetByteArrayRegion") == 0
        || strcmp(op, "SetIntArrayRegion") == 0 || strcmp(op, "SetObjectArrayElement") == 0;
    if ((!reference && !error && !region && !entry && strcmp(op, "GetArrayLength") != 0)
        || ((after_mode || entry || region || strcmp(op, "GetArrayLength") == 0)
            && obj == NULL)) {
        assertion(env, "operation requires pending injection or is unknown");
        return;
    }
    const char *report = slots[1].op;
    if (*report != '\0' && strcmp(report, "FindClass") != 0
        && strcmp(report, "GetMethodID") != 0 && strcmp(report, "NewByteArray") != 0
        && strcmp(report, "NewObject") != 0 && strcmp(report, "Throw") != 0) {
        assertion(env, "invalid NULL/error reporting operation");
        return;
    }
    throwable = obj == NULL ? NULL : original->NewGlobalRef(env, obj);
    if (obj != NULL && throwable == NULL) return;
    if (!table_installed) {
        if ((*ti)->SetJNIFunctionTable(ti, &forwarding) != JVMTI_ERROR_NONE) {
            if (throwable != NULL) original->DeleteGlobalRef(env, throwable);
            throwable = NULL;
            assertion(env, "cannot reinstall forwarding table");
            return;
        }
        table_installed = 1;
    }
    slots[0].nth = occurrence;
    slots[0].mode = after_mode ? 3 : obj == NULL ? 1 : 2;
    slots[1].nth = 1;
    slots[1].mode = 1;
    null_only = pending_injected = unsafe_pending = checks = 0;
    selected = 0;
    armed = 1;
    if (!atomic_load_explicit(&ready, memory_order_acquire)) {
        owner = pthread_self();
        atomic_store_explicit(&ready, 1, memory_order_release);
    }
}

static void JNICALL disarm_fault(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (atomic_load_explicit(&ready, memory_order_acquire)
        && !pthread_equal(owner, pthread_self())) {
        assertion(env, "fault control changed threads");
        return;
    }
    armed = 0;
    int ok = !table_installed || (*ti)->SetJNIFunctionTable(ti, original) == JVMTI_ERROR_NONE;
    if (ok) table_installed = 0;
    if (throwable != NULL) original->DeleteGlobalRef(env, throwable);
    throwable = NULL;
    selected = 0;
    if (!ok) assertion(env, "cannot restore JNI forwarding table");
    else if (unsafe_pending != 0) assertion(env, "unsafe JNI call after pending failure");
    else if (slots[0].hits > 1 || slots[1].hits > 1)
        assertion(env, "fault interval was not one-shot");
}

static void JNICALL on_class_prepare(jvmtiEnv *jvmti, JNIEnv *env,
    jthread thread, jclass cls)
{
    (void) jvmti;
    (void) thread;
    char *signature = NULL;
    if ((*ti)->GetClassSignature(ti, cls, &signature, NULL) != JVMTI_ERROR_NONE) return;
    int probe = strcmp(signature, "Lorg/stuntgres/pq/LoaderProbe;") == 0;
    (void) (*ti)->Deallocate(ti, (unsigned char *) signature);
    if (!probe) return;
    JNINativeMethod methods[] = {
        {"armFault", "(Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;ILjava/lang/Throwable;Ljava/lang/String;)V", (void *) arm_fault},
        {"disarmFault", "()V", (void *) disarm_fault}
    };
    if (original->RegisterNatives(env, cls, methods, 2) != JNI_OK)
        assertion(env, "cannot register LoaderProbe fault controls");
}

JNIEXPORT jint JNICALL Agent_OnLoad(JavaVM *vm, char *options, void *reserved)
{
    (void) options;
    (void) reserved;
    if ((*vm)->GetEnv(vm, (void **) &ti, JVMTI_VERSION_1_2) != JNI_OK) return JNI_ERR;
    jvmtiEventCallbacks callbacks = {0};
    callbacks.VMInit = on_vm_init;
    callbacks.ClassPrepare = on_class_prepare;
    if ((*ti)->SetEventCallbacks(ti, &callbacks, sizeof callbacks) != JVMTI_ERROR_NONE
        || (*ti)->SetEventNotificationMode(ti, JVMTI_ENABLE, JVMTI_EVENT_VM_INIT, NULL)
            != JVMTI_ERROR_NONE
        || (*ti)->SetEventNotificationMode(ti, JVMTI_ENABLE, JVMTI_EVENT_CLASS_PREPARE, NULL)
            != JVMTI_ERROR_NONE) return JNI_ERR;
    return JNI_OK;
}
```

Complete future03A `loader-version-fixture.c`:

```c
/* Typed loader-only companion; every generic fakepq body remains resolution-only. */
#ifdef SPQlibVersion
#error "Compile this companion without the generic fixture symbol rename"
#endif
__attribute__((visibility("default")))
int SPQlibVersion(void)
{
    return 0;
}
```
#### JDBC-PQ-03B-EXTRACT

Files: `src/main/java/org/stuntgres/pq/NativeExtractor.java` (replaces the stub),
`src/test/java/org/stuntgres/pq/NativeExtractorTest.java`. Design sections: 8.3.

Step. Replace the stub with the file of 8.3.

Tests to write first (`NativeExtractorTest`, `@UnitTest`; `run`, `ALL` and
`LoaderProbe` as in PQ-03A; `@TempDir Path cache`; property
`stuntgres.native.cache` = `cache`). This test class prepares its own `N` with
`LoaderProbe.prepareFixtures()`; it never borrows `NativeLoaderTest`'s static state.
It also creates and owns a separate fresh temporary class-path root `R`, not an
assumed `N/resources`. Before any child starts, create
`R/META-INF/native/linux-<arch>/`, with `<arch>` = `x86_64` for `os.arch=amd64`,
otherwise `os.arch` (`x86_64` or `aarch64` on supported hosts). Copy the typed
`N/full/libspq.so` and actual `N/full/libstuntgres_jni.so` there under those names.
Write `natives.sha256` as US-ASCII: first the shim, then the target, each line
containing the lower-case SHA-256 of that copied file's bytes, two spaces, its
basename and `\n`. Use JDK `MessageDigest`, not `NativeExtractor` or its helpers.
For the existing jar smoke, keep this typed fixture root alive and pass
`LIBSPQ="$N/full/libspq.so"` to the unchanged jar target; do not use the shared
resolution-only `target/test-native/full/libspq.so` or overwrite builder output.
Pass `R` only to resource-bearing children; leave `stuntgres.native.dir` and the
private native test-seam properties unset so these children exercise extraction.
Neither this preparation nor the loader tests install resources on the shared
class path. After all owned children finish, delete owned `R` and `N` with
`LoaderProbe.deleteTree`; setup failure also cleans both, retaining the primary
failure and suppressed cleanup errors. Keep every test and assertion below:
- `resourcesAreExtractedOnceAndReused`: class path `[R]`, step `load`: `ALL`. Then:
  `cache` contains exactly one directory, its name has 32 characters; `libspq.so` in it
  has the permissions `r-x------`; `cache` has `rwx------`; the inode
  (`Files.getAttribute(file, "unix:ino")`) of `libspq.so` is the same after a second run
  that prints `ALL`; the directory holds exactly two files.
- `concurrentJvmsExtractTheSameFiles`: eight `run` calls at once (a thread pool of 8),
  each prints `ALL`; afterwards the version directory holds exactly two files.
- `corruptResourceIsRejected`: a temporary class-path root with
  `META-INF/native/linux-<arch>/` holding copies of `natives.sha256` and
  `libstuntgres_jni.so` from `R` and a file `libspq.so` with the bytes `not a library`:
  `failed kind=2 message=cannot load the stuntgres native libraries:
  META-INF/native/linux-<arch>/libspq.so does not match its checksum\n`.
  Keep this target case and repeat with a separate fresh empty cache and only the shim
  bytes corrupted (unchanged valid manifest and target); require the analogous exact
  `META-INF/native/linux-<arch>/libstuntgres_jni.so does not match its checksum\n`
  diagnostic with the same kind and prefix. For **each** orientation assert neither
  final name exists and no temporary/other owned entry remains in the version
  directory (the empty directory may remain). Run `maps load maps`: zero shim/target
  mappings both before and after rejection. Also cover both preseed orientations:
  valid cached shim with corrupt missing target, and valid cached target with corrupt
  missing shim; rejection retains the cached file's bytes, permissions and device/inode,
  creates no other final and leaves no owned temporary. Deterministically pause a
  failing extraction after staging its valid shim but before reading its corrupt
  target, let a valid peer using the identical manifest finish publication, then
  release the failing reader; require target checksum rejection, unchanged peer
  bytes/permissions/device/inodes and no owned temporary residue. Never remove cached
  or peer finals as rollback; a full cache intentionally skips resource verification.
- `incompleteIndexIsRejected`: the same root with a `natives.sha256` that has only the
  line of `libstuntgres_jni.so`: `... natives.sha256 does not list libspq.so\n`.
- `cacheMustBePrivate`: `cache` given the permissions `rwxrwxr-x` before the run:
  the output starts with `failed kind=2 message=cannot load the stuntgres native
  libraries: no directory to extract them to (` and contains ` is not a private directory
  of this user`.
- `indexFormat` (no child JVM): `NativeExtractor.readIndex` of the three lines
  `30e5b1e470772750ba7515bb7bbdea1ac5f271eaa9aee84ac6e08f557ed215bd  libspq.so`,
  `b9d00de3356b6c15422e86219a853de46ffc31aa67e2ed7f374efb9cd2f66588 *libstuntgres_jni.so`
  and `garbage` returns a map of size 2 with those two digests under `libspq.so` and
  `libstuntgres_jni.so`.
- The test `noNativeFilesAnywhere` of PQ-03A must still pass with the same text.


#### JDBC-TEST-01A-SUPPORT

Files (under `src/test/java/org/stuntgres/testing/`): `DatabaseTest.java`,
`ReferenceToo.java`, `NativeOnly.java`, `DatabaseExtension.java`, `Backend.java`,
`Props.java`, `TestDatabase.java`, `TestDatabaseTest.java`. Design sections: 10.6, 10.2.

Step. Write the seven support files as in 10.6.

Tests to write first (`TestDatabaseTest`, `@UnitTest`, same package; it builds
`TestDatabase` objects with the package-private constructor):
- `conninfo`: `new TestDatabase(Mode.ORACLE, "127.0.0.1", 5433, "t00001", "u", "p'w")
  .conninfo()` equals
  `host='127.0.0.1' port='5433' dbname='t00001' user='u' password='p\'w' sslmode='disable'`.
- `conninfoIsNotAvailableInReferenceMode`: with `Mode.REFERENCE`, `conninfo()` throws
  `IllegalStateException` with the message `no libpq connection in reference mode`.
- `jdbcUrl`: `Mode.REFERENCE` → `jdbc:postgresql://127.0.0.1:5433/t00001`;
  `Mode.ORACLE`, `Mode.SERVER` → `jdbc:stuntgres://127.0.0.1:5433/t00001`;
  `new TestDatabase(Mode.NATIVE, "c00001", 5432, "test", "stuntgres", "stuntgres")
  .jdbcUrl()` → `jdbc:stuntgres://c00001:5432/test`.
- `accessors`: `mode()`, `host()`, `port()`, `name()`, `user()`, `password()` return the
  constructor arguments.
- `requiredProperty`: `Props.require("stuntgres.test.no.such.property")` throws
  `IllegalStateException` whose message starts with `system property
  stuntgres.test.no.such.property is not set`; `Props.require("stuntgres.test.mode")`
  returns `unit`.

The extension itself is exercised by the database tests of TEST-01B and TEST-01C; in
unit mode nothing uses it.

#### JDBC-TEST-01G-GATES

Files (under `src/test/java/org/stuntgres/testing/`): `Modes.java`,
`RequiresFeature.java`, `GateCondition.java`, `GateConditionTest.java`,
`TagAuditTest.java`. Design sections: 10.7.

Step. Write the five files as in 10.7 (the two tests are given completely).

Expected: `make -C bindings/jdbc check MODE=unit TEST=GateConditionTest` prints
`tests=3 failures=0 errors=0 skipped=2`; `TEST=TagAuditTest` prints `tests=1
failures=0`; a whole unit run has `skipped=2`. To see the audit fail: remove `@UnitTest`
from `SkeletonTest` temporarily; `TagAuditTest` fails and names
`org.stuntgres.testing.SkeletonTest` (undo it).

#### JDBC-TEST-01B-CONTAINER

Files: `tools/oracle-image.txt`, `tools/oracle_container.sh`, `tools/libpq18.sh`,
`tools/mode_reference.sh`, `tools/mode_oracle.sh`,
`src/test/java/org/stuntgres/testing/ContainerBackend.java`,
`src/test/java/org/stuntgres/testing/ImageTest.java`,
`src/test/java/org/stuntgres/testing/ContainerModeTest.java`. Design sections: 10.3,
10.4, 10.2.

Step. Write the six files as in 10.3 and 10.4. The four `.sh` files are sourced, not
executed; they need no executable bit.

Tests to write first:

`ImageTest` (`@UnitTest`):
- `imageMatchesTheGoFixture`: the first line of
  `<stuntgres.test.basedir>/tools/oracle-image.txt` equals the string between the quotes
  of the line that starts with `const referenceImage = ` in
  `<stuntgres.test.reporoot>/reference/fixture/fixture.go`, and equals
  `postgres:18.6-bookworm@sha256:afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c`.

`ContainerModeTest` (`@DatabaseTest @ReferenceToo @Modes({Mode.REFERENCE,
Mode.ORACLE})`). It talks to the database through `java.sql.DriverManager` and a
`jdbc:postgresql://<host>:<port>/<name>` URL built from the `TestDatabase` accessors
(this is the harness testing itself; the pq classes that connect do not exist yet):
- `theClassHasItsOwnDatabase`: `SELECT current_database()` returns `db.name()`, which
  matches `t\d{5}`; `SELECT current_setting('server_version_num'),
  current_setting('server_encoding'), datcollate, datctype FROM pg_database WHERE datname
  = current_database()` returns `180006`, `UTF8`, `C`, `C`.
- `theDatabaseIsEmptyAndWritable`: `SELECT count(*) FROM pg_class WHERE relnamespace =
  'public'::regnamespace` is 0; `CREATE TABLE harness_probe (a int4)` succeeds.
- `referenceModeConnectsThroughTheSupportApi` (`@Modes(Mode.REFERENCE)`): `db.connect()`
  returns a connection whose `getMetaData().getDriverName()` is `PostgreSQL JDBC
  Driver` and `getDriverVersion()` is `42.7.13`; `db.conninfo()` throws
  `IllegalStateException`.
- `oracleModeLoadsLibpq18` (`@Modes(Mode.ORACLE)`): after
  `NativeLoader.ensureLoaded()`: `PqLibrary.prefix()` is `PQ`, `PqLibrary.libVersion()`
  is 180006, `hasFeature` is true for `CLOSE_PREPARED`, `CLOSE_PORTAL`, `SOCKET_POLL`,
  `CURRENT_TIME_USEC`, `CHUNKED_ROWS` and false for `EXT_VERSION` and `EXT_RESTORE`;
  `db.conninfo()` equals `host='127.0.0.1' port='<db.port()>' dbname='<db.name()>'
  user='stuntgres' password='stuntgres' sslmode='disable'`.

Acceptance commands: `MODE=reference` ends with `tests=4 failures=0 errors=0 skipped=1`
(three cases run, the oracle-only case is skipped), `MODE=oracle` with the same numbers
(the reference-only case is skipped); `MODE=unit` passes with the image test;
`MODE=reference TEST=ImageTest` exits 4 with `run_mode: no test of reference mode
matches TEST=ImageTest`; a Docker failure is a failure of the part, not a skip.
After each fully reconciled run, require every invocation-owned full container ID
and anonymous volume absent, no unresolved intent, and all foreign fixtures unchanged.
Concurrent legitimate labelled containers are allowed; global label emptiness is
not an ownership assertion. Cleanup failure overrides a successful consumer summary.

The following independent lifecycle matrix is mandatory future acceptance, not
a claim that this design repair ran JDBC or Docker. The proof owner creates and
records its own foreign fixtures: live, dead-PID-labelled, name-resembling and exact
name-collision containers, with their volumes. Compare exact full IDs, configuration,
state and volume identities before/after every case, not label counts. Never use an
unrelated user's resource as a fixture.

| Case | Independently required result |
| --- | --- |
| Missing Docker or private-record setup failure before submit | Cannot-start diagnostic/nonzero; no owned Docker ID, no deletion by name/label/PID; foreign fixtures unchanged. |
| Live/dead-PID-labelled/name-resembling foreign containers | No sweep or adoption; their IDs, state/configuration and volumes remain unchanged. |
| Exact `stuntgres-jdbc-<runner-pid>` name collision | Original `run_mode: cannot start <mode> mode: docker run failed: ...`, exit 3; never publish/remove the occupant's ID; retain submitted uncertainty rather than claiming empty-query success. |
| Successful create, before start | Private single-create intent and full expected metadata authenticate the actual 64-hex ID; publish it globally before any start/exec/port/copy/removal. |
| Failed create with authentic complete receipt | Authenticate despite nonzero status, retire that exact own container/volumes, preserve startup failure 3; never forget authority because the client failed. |
| Failed create, lost receipt, exactly one authentic nonce candidate | Jointly authenticate with private intent, expected pin/name/purpose/configuration, adopt actual ID and retire it; startup still fails 3. |
| Lost receipt and one empty nonce lookup | Fail cleanup visibly with retained UNCERTAIN intent; a delayed daemon create may still appear. Later same-intent stop can authenticate/retire it without another create; no finite empty-query window establishes cancellation. |
| Partial/extra receipt data, mismatching metadata, multiple candidates or failed lookup | No guessed adoption or deletion; retain uncertainty and fail. Labels alone are candidate discovery, never authority. |
| INT/TERM before submission | Existing runner interruption path; no new create after an observed interruption; retire any earlier own resources, exit 130 if cleanup succeeds. |
| Shell-only or process-group INT/TERM during create/reconciliation/adoption | Parent defers through foreground return/global adoption, then dispatches interruption before start/copy/another resource. Docker may cancel; either all own resources are reconciled absent or cleanup visibly fails 3 with retained intent. |
| Start failure | Original docker-run-failed startup diagnostic; retire the own stopped container and volumes, never a name occupant. |
| Readiness timeout | Original 120 s / 0.1 s poll and not-ready diagnostic, exit 3; own container/volumes absent after successful cleanup. |
| Facts query failure or mismatch | Preserve cannot-query/reported-facts diagnostics and exact expected `180006|UTF8|C|C|100`; fail and retire own resources, never fabricate facts. |
| No published port | Original no-port diagnostic/nonzero; own resources retired, no invented port/fallback. |
| Extraction cache miss | Stopped extraction container has a global authenticated ID; actual copies of all three libraries use it; stamp follows successful retirement only. |
| Each library copy failure, consumer failure or INT/TERM during copy | Preserve original failure/interrupt; extraction-first EXIT retains and retires the ID even before database startup; no cache-success stamp on failed copy. |
| Oracle failure before/after database readiness | Attempt both slots even if one stop fails; extraction cannot be skipped by an exiting database cleanup. |
| Future server error/interrupt during libpq startup | Unchanged server sourcing uses §10.4 extraction-first EXIT, then existing runner cleanup; no §10.5/runner edit or extra prerequisite. |
| Normal exit or command failure after startup | All own IDs/volumes absent, no unresolved intent, all foreign fixtures unchanged; preserve 0/original failure when cleanup succeeds. |
| Repeated container/extraction/mode stop | Safe after successful retirement; known full ID survives removal uncertainty, unresolved intent remains nonzero until genuinely reconciled; never resubmit the nonce. |
| Removal denied, daemon unavailable or interrupted removal | Visible bounded error and exit 3 unless positive exact-ID/recorded-volume absence genuinely resolves the response; retain failed/unknown ID/volume/intent evidence and attempt the other slot. Failed queries never prove absence. |
| Partial removal leaves an anonymous volume | Retain its recorded name/metadata and fail; no direct volume deletion by reusable name or success while residue remains. |
| Own ID disappears and its name is reused | Resolve only the authenticated original full ID and own volumes; preserve the replacement foreign container. |

Run the later shipping witnesses through the existing Makefile, each with the
external 900 s deadline:

```sh
timeout -k 10s 900s make -C bindings/jdbc check MODE=unit TEST=ImageTest
timeout -k 10s 900s make -C bindings/jdbc check MODE=reference TEST=ContainerModeTest
timeout -k 10s 900s make -C bindings/jdbc check MODE=oracle TEST=ContainerModeTest
timeout -k 10s 900s make -C bindings/jdbc check MODE=reference TEST=ImageTest
```

The two backend runs must actually connect with pgjdbc to pinned PostgreSQL 18.6;
the oracle-only case must actually load pinned libpq 18.6 through the production
shim's existing explicit loader seam, with every literal version/feature/conninfo
assertion above. This bypasses classpath extraction and requires no EXTRACT or
downstream native-connect prerequisite. These are real backend and library witnesses,
**not native libpq SQL-connection proof**. Missing launchers, fake Docker/PqLibrary,
mode output, unit-only success or gated-away required assertions are not substitutes.
Retain the whole unit/reference/oracle suites and the original named absent-server
allowance; that allowance is not a backend pass. Existing runtime/admission gates
remain unchanged.

Supplement, without changing the original four assertions/test counts, a separate
real two-lease `ContainerBackend` proof in the owning allowed test file or temporary
proof source: require distinct database names; create a marker in A and observe its
absence in B; release A while a pgjdbc session is open; require A absent from
`pg_database` and that session unusable while B stays writable; release B, require
its absence, then close backend twice. Use real autocommit CREATE/DROP through
`stuntgres_reference`, not a schema reset. Prepared transactions, logical slots or
subscriptions created by a test remain that test's obligations; FORCE is not an
unconditional cleanup theorem.

For lifecycle/error/signal smoke use real Docker, the actual runner (or separately
labelled extracted complete-template design proof), proof-owned sentinels and
deterministic phase barriers. Exercise the matrix including missing receipt with
one authentic candidate, ambiguous/mismatching candidates, failed lookup and empty
lookup followed by late real creation. Record actual phase, argv, immutable IDs,
volume evidence and exit status; do not mock successful Docker responses or invent
a project target that does not exist. Arrange exact-name collision only for the
proof-owned child PID. Review unreachable transport boundaries as source-grounded
design obligations, not fabricated runtime observations. An UNCERTAIN outcome is
failed acceptance, never a narrowed all-owned cleanup PASS.

#### JDBC-TEST-01C-SERVER

Files: `tools/mode_server.sh`, `src/test/java/org/stuntgres/testing/ServerBackend.java`,
`src/test/java/org/stuntgres/testing/ServerModeTest.java`. Design sections: 10.5, 10.2.
Uses, without editing, `tools/libpq18.sh` of TEST-01B. Changes nothing under `cmd/`,
`pgserver/` or `internal/`: it only builds and starts the server.

Step. Write the four-case test first and observe its preimplementation failure; copy
both complete 10.5 files exactly, without redesign/reordering or a second implementation.
No runner, helper, support API, loader, ChildJvm, build or native SQL prerequisite is added.
Existing test-placement/password-file discrepancies are outside this narrow repair;
these connection-facts witnesses do not grant a new general test-placement exception.

Tests (`ServerModeTest`, `@DatabaseTest @Modes(Mode.SERVER)`; actual database access
through `DriverManager` and `jdbc:postgresql://` as in TEST-01B, not db.connect or an
unavailable native JDBC API):
- `theClassHasItsOwnDatabase`: `SELECT current_database(), current_user` returns exactly
  one row, `db.name()` (matches `t\d{3}`) and `stuntgres`.
- `serverModeLoadsLibpq18`: real prefix `PQ`, libVersion 180006; CLOSE_PREPARED,
  CLOSE_PORTAL, SOCKET_POLL, CURRENT_TIME_USEC and CHUNKED_ROWS true; EXT_VERSION and
  EXT_RESTORE false. Exact conninfo is shown below; this is metadata, not TCP health.
- `databasesAreSeparateEngines`: `CREATE TABLE only_here (a int4)` in db; connect to
  t063 (t062 if db.name() is t063) with the same host/port/user/password. Exactly one
  row from `SELECT count(*) FROM pg_class WHERE relname = 'only_here'` contains 0.
- `databaseOutsideThePoolIsRefused`: actual connection to not_granted throws SQLException.

`src/test/java/org/stuntgres/testing/ServerModeTest.java` (complete):

```java
package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.NativeLoader;
import org.stuntgres.pq.PqLibrary;

@DatabaseTest
@Modes(Mode.SERVER)
class ServerModeTest {
    @Test
    void theClassHasItsOwnDatabase(TestDatabase db) throws Exception {
        String url = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/" + db.name();
        try (Connection connection = DriverManager.getConnection(url, db.user(), db.password());
                Statement statement = connection.createStatement();
                ResultSet result = statement.executeQuery(
                    "SELECT current_database(), current_user")) {
            assertTrue(result.next());
            assertEquals(db.name(), result.getString(1));
            assertEquals("stuntgres", result.getString(2));
            assertFalse(result.next());
        }
        assertTrue(db.name().matches("t\\d{3}"));
    }

    @Test
    void serverModeLoadsLibpq18(TestDatabase db) throws Exception {
        NativeLoader.ensureLoaded();
        assertEquals("PQ", PqLibrary.prefix());
        assertEquals(180006, PqLibrary.libVersion());
        assertTrue(PqLibrary.hasFeature(Feature.CLOSE_PREPARED));
        assertTrue(PqLibrary.hasFeature(Feature.CLOSE_PORTAL));
        assertTrue(PqLibrary.hasFeature(Feature.SOCKET_POLL));
        assertTrue(PqLibrary.hasFeature(Feature.CURRENT_TIME_USEC));
        assertTrue(PqLibrary.hasFeature(Feature.CHUNKED_ROWS));
        assertFalse(PqLibrary.hasFeature(Feature.EXT_VERSION));
        assertFalse(PqLibrary.hasFeature(Feature.EXT_RESTORE));
        assertEquals("host='127.0.0.1' port='" + db.port() + "' dbname='" + db.name()
            + "' user='stuntgres' password='stuntgres' sslmode='disable'", db.conninfo());
    }

    @Test
    void databasesAreSeparateEngines(TestDatabase db) throws Exception {
        String own = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/" + db.name();
        try (Connection connection = DriverManager.getConnection(own, db.user(), db.password());
                Statement statement = connection.createStatement()) {
            statement.execute("CREATE TABLE only_here (a int4)");
        }
        String other = "t063".equals(db.name()) ? "t062" : "t063";
        String url = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/" + other;
        try (Connection connection = DriverManager.getConnection(url, db.user(), db.password());
                Statement statement = connection.createStatement();
                ResultSet result = statement.executeQuery(
                    "SELECT count(*) FROM pg_class WHERE relname = 'only_here'")) {
            assertTrue(result.next());
            assertEquals(0, result.getInt(1));
            assertFalse(result.next());
        }
    }

    @Test
    void databaseOutsideThePoolIsRefused(TestDatabase db) {
        String url = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/not_granted";
        assertThrows(SQLException.class, () -> {
            try (Connection connection = DriverManager.getConnection(
                    url, db.user(), db.password())) {
                throw new AssertionError("ungranted database accepted: " + connection.getCatalog());
            }
        });
    }
}
```

Independent lifecycle/conservation/failure witnesses are additional obligations, not
replacements for these four cases. Exercise the actual backend and existing runner;
record full argv, exact owned directory/inode, retained child completion/receipts,
foreign before/after identity and observed status for each scenario separately:

- O01–O03: fresh 0700 preparation, checked 0600 users and all 64 grants; collision,
  symlink, mktemp/stat/open/users/chmod and partial preparation failures expose no JVM
  authority or child. Safe private cleanup or retained uncertainty yields 3. Conserved
  proof-owned live/dead-PID/name-resembling directories, symlinks and foreign processes
  remain byte-for-byte/incarnation unchanged; no cross-invocation target scan.
- O04–O08: consumer 0 and 19 preserved after successful cleanup, failure overrides with
  3; extraction EXIT runs first without hiding its failure. Preconsumer INT and TERM
  independently disarm and clean before 130; error gives 3. Armed/no-backend refuses
  deletion. Duplicate backend refuses launch. Prelaunch intents precede start; actual
  start/publication/log-read checked/unchecked/Error failures retain the genuine child,
  primary/suppressed errors and capture, expose no endpoint and retire or retain 3.
- O09–O11: partial/substrings, stale generation, started-then-failed and dead-before-ready
  logs never alone publish readiness. Use actual bounded authenticated t000/stuntgres
  query and cancellation/deadline/liveness checks before and after it. Killing the owned
  current child before pool exhaustion fails acquire without automatic replacement.
- O12–O13: actual backend grants exactly t000–t063 once; release cannot reuse them.
  Keep an old session and a table in generation 1. Grant 65 requires that exact child's
  positive wait receipt; fresh t000 has no old table and the old session fails. A new
  process/fresh engines is required, not a different numeric ephemeral port.
- O14–O17: graceful completion is distinct from forced abort/nonzero exit (failure 3).
  Incoming/single interrupt is restored; repeated interruption is sticky, never loses
  the child or resets the wait deadline. Destroy/force/wait and log/receipt I/O failures
  preserve ownership and diagnostics. Only an actual wait allows a completion receipt;
  failed publication or unconfirmed completion prevents terminal closure/replacement.
- O18–O21: nonthrowing permanent close, successful repeat, failed-repeat first-error
  retention and unlocked lifecycle I/O. Missing/malformed/stale/inaccessible/reused CLI
  identity never allows raw signalling/deletion; authenticated stop alone cannot reap
  or revoke launch authority. Armed resolution requires every actual receipt, terminal
  publication, absent guard and no failure marker. The guard never proves retirement.
  Replaced path/symlink survives; partial/delete failure retains exact slot and exits 3;
  repeated successful private retirement is harmless. Reporting failure is not success.
- O22: normal JUnit and consumer failure, JVM-only INT, JVM-only TERM, group INT and
  group TERM are distinct actual-child cases, with a genuine signal-ready barrier.
  Separately exercise actual runner INT and TERM: 130 only after confirmed cleanup,
  otherwise 3; repeated cleanup interruption gives 3. Signal only a proof-owned child
  or session/group whose authority was retained from creation, never a discovered PID.
- O23–O27: all four foundation cases and their exact metadata/SQL/conninfo assertions
  above, plus the whole unit/reference/oracle/server suites below, remain mandatory.
- O28–O29: canonical sections and the four allowed parent fields agree; original parent
  ID/status/prerequisites, common/family rules and unrelated assertions remain intact,
  with an acyclic graph and exact authorized physical allocation/style/file limits.

Use safe proof-owned denied/unwritable paths for preparation/log/receipt/delete failures,
nonexistent owned binary for start failure, actual child termination for dead generation,
and actual thread cancellation/repeated interrupts. Keep captures/original exceptions.
For OS termination/wait exception branches that cannot safely be induced, independently
review exact source conservation and say source-only, not runtime covered; no fabricated
Process or finite OS theorem. Safely reachable runtime obligations are not waived.

The THREE inherited CONTAINER L18 duties each remain real later SERVER runtime work:

- L18-E: actual SERVER startup error **before libpq startup completes**. Authenticate
  the owned extraction and full container ID; retire that full ID and recorded volumes.
  After successful cleanup retain incoming status 3; cleanup uncertainty is also 3.
  Failed copy must publish no cache-success stamp; foreign resources remain unchanged.
- L18-I: actual SERVER INT **during libpq startup**, independently. Authenticate owned
  extraction/full container ID and retire that ID plus recorded volumes. Return 130
  only after confirmed cleanup, otherwise 3. No cache-success stamp from interrupted
  copy and no change to foreign containers, volumes, processes or directories.
- L18-T: actual SERVER TERM **during libpq startup**, independently of INT. Authenticate
  owned extraction/full container ID and retire that ID plus recorded volumes. Return
  130 only after confirmed cleanup, otherwise 3; no interrupted-copy cache-success
  stamp and foreign containers/volumes/processes/directories remain unchanged.

Use the actual SERVER launcher/runner with actual owned extraction active for all three,
not helper-only/template preconsumer fixtures or the historical unavailable-owner
allowance. Preserve extraction-first cleanup; record full authenticated IDs, volumes,
status, stamp absence and foreign before/after conservation for each duty independently.

Temporary template evidence is never shipping SERVER PASS. The sole final entrypoint
remains prospective-backend-proof.py.txt under
.cswd/tmp/JDBC-TEST-01C-SERVER-OWNERSHIP-CONTRACT/.
Correction2's frozen correction-2-draft-decision-measurement-copy-map.txt and
correction-2-poststop-closure.json in that directory bind canonical147/450, unchanged
foundation81, semantic164 and basewitness86, and complete orchestration769, with qualified
decoded Backend486/witness213. Normal six use byte-exact450/86. Targeted component observers
retain actual original caught Throwable references and read actual private failure;
complete identity/type/cause/suppressed/shared/cyclic edge snapshots before/after actual
repeatclose require the same InterruptedException primary and preserved diagnostics.
Retain every actual root/node/ordered edge, including unexpected records, shared/repeated
references and cycles; stable observer-only identity IDs are not process authority.
The genuinely present suppressed IOException is observed in both snapshots; no incidental
exact graph topology/count or public graph-reporting format becomes a product contract.
This is private component evidence, not public marker graph serialization. Independently
require restored caller interruption, original destroy/wait/catch, real completion,
absent terminal, retained guard/failure/directory, successful witness JVM0 and actual
owner received incoming0 overridden by real cleanup3. The owner records its actual
received clear0, and Python records actual owner.wait status; the unchanged real
libpq18_exit/STOPPED/mode_stop composition supplies cleanup3, not a wrapper or status flag.
Prior exceptional-finalizer clear3 custody is not incoming0 override evidence.

Preserve all22 cases: semantic5 normal/idempotent/primary19/armed/replacement failures;
backend8 normal/consumer19/JVM INT/TERM/group INT/TERM/single/combined interruption;
preconsumer9 early INT/TERM/error and late-pending/late-handler/late-error INT/TERM.
The semantic caller performs real idempotent mode_stop through real extraction-first
libpq18_exit. Failed roots retain sources/capture/first traceback and ownership;
genuine foreign-child custody is independent and never substitutes product cleanup.
Actual mode_start boundaries use real helper/libpq/Go/signals/failure operations.
Pin pidfd BEFORE joint private actual Process marker/CLI/proc incarnation/direct owned-JVM
parent/fdinfo authentication. STOP/CONT uses only that authenticated descriptor; always
resume the same fd in finally, preserving control provenance, descriptor closure and
secondary errors. Keep original destroy, real Thread.interrupt and original wait/catch;
no extra product wait or fabricated Process/result. Unsupported capability is NOT_PROVEN,
without numeric-PID/name fallback or shipping dependency. Backend alone owns/reaps its
actual child; pidfd readiness and graph IDs never establish completion.
No product-format fix, graph/product-state mutation, mocked operation, hidden helper,
module or dependency is permitted. All observer/import/capture/serialization/parser/
assertion/receipt/injection/finalizer rows and copies are charged once in769.
Decoded Backend486/witness213 contain net36/127 inserted rows already charged there.
No installed SERVER files or additional active helper exists. Keep expected failure
evidence even after successful proof; no destructive destructor.
Fresh full proof and independent complete review remain required; original first/second
failures, failed sources/logs/reviews/workspaces and three distinct future actual
SERVER/L18 duties stay intact. The old failed JVM's graph was not observed; neither old
quickcheck/unit success nor old exceptional cleanup3 is corrected-proof PASS.
Timing-altered instrumentation is qualified component evidence, not uninstrumented race
or SERVER acceptance. These fixtures/source-only assessment do not discharge actual
runner/extraction-active L18-E/L18-I/L18-T or unobserved exceptional/interruption duties.

Authorized unique physical allocation:

| Source under owning tmp | Lines | Maximum width |
| --- | ---: | ---: |
| prospective-mode_server.sh.txt | 147 | 95 |
| prospective-ServerBackend.java.txt | 450 | 100 |
| prospective-ServerModeTest.java.txt | 81 | 100 |
| prospective-template-proof.py.txt | 164 | 94 |
| prospective-TemplateServerWitness.java.txt | 86 | 98 |
| prospective-backend-proof.py.txt | 769 | 99 |

Code597 (shell147 + Backend450), tests81, shipping678, separate temporary proof1019
(semantic164 + witness86 + orchestration769), TOTAL1697 INCLUDING proof, not doubled:
+154 proof-only versus1543. Main's exact authorization is
.cswd/runs/parts-20261123-181736/inbox/server-ownership-footprint-1697-disposition.md.
The SPECIFIC769-line cap applies ONLY to the sole NONSHIPPING active source
.cswd/tmp/JDBC-TEST-01C-SERVER-OWNERSHIP-CONTRACT/prospective-backend-proof.py.txt
with full body SHA256
05599d9baf88f2b43fce1036379d997a691e9bd109f77695ac9f19f5b28b72ef
and disclosed byte-exact execution copies of that body. The inert correction2 draft is
not another entrypoint. Five product/base-source hashes remain byte-exact per the frozen
map. This explicit19-line exception is not a blanket R6 waiver: all other Java/C500,
test750 and repository reference-test hard750 limits remain unchanged, as do <=100
columns, zero TABs, four spaces and relevant Javadocs. Canonical Java450/futuretest81 and
decoded486/213 fit their unchanged applicable caps. Historical1070/1397/1543 allocations
are history, not active authority. No compression, relocation/split, assertion/case
deletion, hidden module, source-only allowance, native SQL/EXTRACT prerequisite,
shipping implementation/CLI shim or finite OS/memory theorem supplies acceptance.
Any actual further readable need requires prospective disposition before overrun.

Acceptance commands (later SERVER owner; whole suites must not be narrowed):

```sh
timeout -k 10s 900s make -C bindings/jdbc check MODE=server TEST=ServerModeTest
for mode in unit reference oracle server; do
    timeout -k 10s 900s make -C bindings/jdbc check MODE="$mode" || exit
done
```

Each exits 0 with `stuntgres-jdbc: mode=<mode> tests=<n> failures=0 errors=0 skipped=<n>`;
all four SERVER methods run, while ContainerModeTest is skipped by its existing gate,
not disabled. Actual `tools/run_mode.sh server '' -- COMMAND` lifecycle runs preserve
consumer 0/19 only after successful exact private retirement; uncertain cleanup exits 3.
Confirm actual-child retirement, terminal/completion receipts and exact owned inode
removal, plus foreign conservation. Global process or directory emptiness is not proof.

Go build/full-suite admission follows docs/DEVELOPMENT: acquire the common lock before
starting each deadline, release per command, never remove it; keep normal Go defaults:

```sh
common=$(git rev-parse --path-format=absolute --git-common-dir)
flock "$common/verification.lock" timeout -k 10s 900s \
    systemd-run --user --scope -p MemoryMax=48G -p MemorySwapMax=0 go build ./...
flock "$common/verification.lock" timeout -k 10s 1800s \
    systemd-run --user --scope -p MemoryMax=48G -p MemorySwapMax=0 make quickcheck
```

Build exits 0; quickcheck shows no new failure against the captured starting baseline.
The single-package CLI build inside mode_start stays plain Go without a new runtime
lock/systemd dependency. Do not run racecheck/refcheck/make race/finalcheck; instructed
finalcheck WAIVED is not PASS. No native SQL, CLUSTER or EXTRACT prerequisite is added.

#### JDBC-PQ-00-CONN-OWNERSHIP-FIXTURE

This prerequisite owns only the child-only extension to `LoaderProbe.java`, the exact-hit
disarm check in `loader-fault-agent.c`, and the test resource `conn-base-fault-fixture.c`.
Only the connection-base owner uses `LoaderProbe.runWithConnOwnershipFixture` with its
actual `sjni_conn.c` and generated-header directory. The child uses ordinary
`NativeLoader.ensureLoaded` and the admitted provider/backend properties; only the
private test-shim path changes. No production edits, direct loading from the proof,
stand-in provider, additional agent or interception in the ordinary shim is admitted.

Call `beginConnOwnership` and `endConnOwnership` on one platform thread, around one
connection lifecycle or the separate zero-status control; close a successful handle
and always end in `finally`. Do not overlap with raw fault arming. Use the fixed
connection fault selectors, prebuild the original pending throwable when required,
and assert its identity. `validateConnOwnership` checks exact ordered acquisition
and retirement; assert each scenario's remaining typed rows independently before
child/peer/lease teardown. Tokens identify the actual acquired conninfo copy,
wrapper and PGconn in that generation; release rows follow the real calls on those
objects. The receipt contains no raw identities or payloads. A missing, duplicate
or mismatched release invalidates the proof; the seam does not manufacture cleanup.
Notice discard records the actual invocation and return, not notice resources
the stub does not own. Require one selected hit and a
fresh unarmed successful interval in the same JVM after each fault.

#### JDBC-PQ-04A-CONN-BASE

Files: `src/main/c/sjni_conn.c`, `src/main/java/org/stuntgres/pq/ConnBase.java`,
`src/main/java/org/stuntgres/pq/HandleRelease.java` (stub of 11.2),
`src/main/c/sjni_notice.c` (stub of 11.2),
`src/test/java/org/stuntgres/pq/ConnBaseTest.java`. Design sections: 5.1 rows 4 to 7,
5.2, 7.1, 9.1, 9.5 (`ConnBase`), 9.6 (first paragraph).

Failure-contract step: reject zero connect handle before status; checked status and
required message run within the existing once-only finish finally. Timeout reports
CONNECT_FAILED=9 `timeout expired` at native origin; no blanket CALL_FAILED remap.
Add ConnBaseTest faults for zero, status/message failure, timeout origin and identical
pending CALL_FAILED; reject/finish acquired connections exactly once. Keep all seven
oracle/server cases and their <10 s bound/diagnostics; both stubs remain unchanged.
Use the connection ownership fixture above for these faults: require acquired
status failure (silent and pending) distinct from the zero-handle control, real
BAD diagnostics with required conversion faults, and the quiet-peer timeout at
the native reporter. Validate matching releases in CONNECT on native unwind and
in FINISH after a Java handoff, including socketless BAD and close twice with no
second JNI finish. This proof does not replace the separate controlled wait
component check below or any oracle/server case.

Step. Write `sjni_conn.c` as in 5.2, `ConnBase.java` as in 9.5 and the two stubs as in
11.2.

Tests to write first (`ConnBaseTest`, `@DatabaseTest`, package `org.stuntgres.pq`).
`PqConnection` does not exist yet: the test file declares
`private static final class Conn extends ConnBase { Conn(long h) { super(h); } }` and
opens with `new Conn(ConnBase.open(db.conninfo(), 0))`.
- `connectAndClose`: `status()` is `ConnStatus.OK`; `errorMessage()` is empty;
  `isClosed()` false; after `close()` it is true; a second `close()` does nothing.
- `methodsAfterClose`: after `close()`, `status()` and `errorMessage()` each throw
  `PqException` kind 5 with the message `the connection is closed`.
- `unknownDatabase`: `ConnBase.open(db.conninfo().replace("dbname='" + db.name() + "'",
  "dbname='no_such_db'"), 0)` throws kind 9;
  the message starts with `connection to server at "127.0.0.1", port ` and ends with
  ` failed: FATAL:  database "no_such_db" does not exist`.
- `malformedConninfo`: `ConnBase.open("this is not a conninfo", 0)` throws kind 9 with
  the message `missing "=" after "this" in connection info string`.
- `nulInConninfo`: `ConnBase.open("host=a\0b", 0)` throws kind 6 `the connection string
  contains a NUL character`.
- `timeLimit`: `ConnBase.open("host=10.255.255.1 port=5432 dbname=x user=x", 300)`
  throws kind 9 with the message `timeout expired`, not earlier than 300 ms and within
  5 s (measure with `System.nanoTime`). When the host has a route that refuses the
  address at once, the message is libpq's refusal text instead: accept kind 9 with any
  message in less than 300 ms as well.
- `manyConnections`: 20 connections opened and closed in a loop all have status OK.
- `nothingIsPrintedForAStartupNotice` is not tested here (it needs `takeNotices`, PQ-08).

Run in oracle and server mode.

Additive polling-contract cases in the same `ConnBaseTest`, in both oracle and
server modes; each case, including subprocess cleanup, must take less than 10 s.
Keep the original seven cases (including the external `timeLimit` case), all
existing diagnostics, and the separate JNI failure/ownership proofs unchanged.

- `Long.MAX_VALUE`: use `new Conn(ConnBase.open(db.conninfo(), Long.MAX_VALUE))` on
  the actual isolated `TestDatabase` lease. Require prompt success with
  `ConnStatus.OK` and normal close.
- Quiet startup peer: open through `ConnBase.open` with a 300 ms polling budget,
  numeric loopback and an ephemeral port, with `sslmode=disable gssencmode=disable`.
  Require the peer to accept and consume a real PostgreSQL startup request, send no
  response and withhold close. Require exact kind 9 `timeout expired`, no handle,
  not earlier than 300 ms and within 5 s (measure with `System.nanoTime`). Observe
  client EOF on the same accepted stream before peer close or client process exit.
  Bound accept, read and join; no sleeps or external route dependence. A refusal
  or EOF due to teardown does not count. Also require an independent successful
  connection to the real lease; the quiet peer is not a replacement for a backend.
- Controlled native component check: from the same test file, compile and link the
  actual shipping `sjni_conn.c` and generated JNI declarations in isolation in a
  temporary directory. Use only test-executable interposition/observation for wait
  faults; induce a non-`EINTR` poll failure and an invalid descriptor (`POLLNVAL`,
  even with a ready bit). Assert no `connectPoll` advancement, exactly one native
  cleanup, the exact kind 9 `connection poll failed` reporting attempt and zero
  return. This is not an actual JNI propagation proof or a real backend run, and
  does not replace either. Retain no new file/resource, production hook or shared
  fault-agent change; apply the existing R6 limits and R8 stop/report rule.

Connection-base proof footprint (JDBC-PQ-00-CONN-BASE-PROOF-FOOTPRINT):
For JDBC-PQ-04A-CONN-BASE alone, the R8 limit is 742 physical rows in
`ConnBaseTest.java` and 1073 total with the 331 rows of the four frozen blocks.
This exception applies only to the exact reviewed test bytes, including the
embedded component and guard (SHA-256
`0c68ad6f859dfa5fe9682aa3f2da2da9bf5f681773afe5efc9f172dc5f793a0a`).
R6, the five paths and all other limits are unchanged. This test alone may use
Linux util-linux `setsid --wait` and the binding's Bash to supervise its own
foreground JVM, compiler and component processes. Check the direct guard's
identity before starting a payload. Guard the test JVM's lifetime pipe and use
a relative timeout backstop; use one monotonic case clock for the 7.5 s work
cutoff and the 9.5 s direct-retirement cutoff. On EOF, expiry or failure,
signal only the owned group, preserve interruption and report unconfirmed
retirement with private artifacts retained. A signal or direct guard exit
on abort does not prove group-wide reaping. Measure each passing case below
10 s including cleanup. Run the standalone quiet case under the ordinary
shim, separate from the actual-owner fixture. On return, verify the queued
loopback startup frame and same-stream EOF before closing the peer or exiting
the child; validate the complete ownership receipt before closing the owner
case's peer. Keep all diagnostics, proof cases, JDK/backend modes and checks.
If the exact bytes or approved supervision do not work, stop under R8; do not
change the binding, widen the exception or substitute an unverified proof.

Later disposition (JDBC-PQ-00-CONN-BASE-CLEAN-LAUNCH): the historical approval
above remains unchanged. For the test-local clean-launch repair, approve only
the exact measured `ConnBaseTest.java` capture (SHA-256
`cbe6e7c9783c1686efdcd9079eb9b990de5fa942e5587b24f57114f4bc918dfa`):
30267 bytes, 750 physical test rows (+33/−25, net +8) and 1081 total with
the same 331 frozen production rows. The longest changed row is 100 columns.
This is not a general allowance; any further test byte change requires a new
measured disposition. The five paths, other limits, proofs and checks are unchanged.

After a zero payload exit, kill and join the owned watcher `%1` in one Bash
parsed input unit: `kill -KILL %1 || exit "$?"; wait %1 2>/dev/null; [[ $? == 137 ]] || exit 125`.
Only the watcher wait's stderr is redirected. Keeping kill and wait in one unit
prevents job notification or cleanup at a parse boundary between them. Require
the literal Linux wait status 137 before clearing the EXIT trap. The identity
gate, lifetime pipe, deadlines and abort policy above are unchanged; an aborted
run with unconfirmed retirement retains its private artifacts. The historical
failure's capture bytes and cause remain unknown.

Only after the guard returns zero, sample the private merged stdout/stderr up
to the expected ASCII marker length plus one byte (one byte for component
silence). Check the work deadline after sampling and compare exact bytes, with
no filtering. A short prefix mismatches at its end; extras after an exact marker
mismatch at the marker length. Report only the fixed phase, zero-based mismatch
offset and sample length, never captured bytes, argv or lease inputs. Normal
retirement still removes the private tree on mismatch. The lease-free synthetic
case requires rejection of extra stderr after the exact marker, reports
`synthetic: mismatch byte 29, sample 30`, and checks private tree removal.

#### JDBC-PQ-00-CONN-BASE-OWNER-HANDOFF

Write `ConnBaseConstructionTest` first (`@DatabaseTest`, `org.stuntgres.pq`;
Oracle and Server), with only the package-local §9.5 allocation-error seam before
red. In each isolated real lease, call the existing `LoaderProbe` connection owner
fixture directly, using its per-process bounded waits. Pass only the private 0600
lease path under a 0700 directory; the child reads and unlinks it before normal
loading. Require prefix `PQ`, version `180006` and quiet `-Xcheck:jni`.

In one unarmed interval, require genuine nonzero checked OK acquisition, no owner
return and the exact prebuilt error object. Before teardown, require an exact typed
matched FINISH receipt: provider finish, same-wrapper notice discard and wrapper
free once in that order. A separate fresh unarmed interval in the same child uses
the ordinary `(long)` constructor: OK and empty diagnostic before close, closed
after close, one matched finish despite a second close. Validate both complete
ordered traces, not aggregate counts. Before the guard, only the exact invalid
healthy CONNECT/STATUS trace missing all FINISH rows, with the same error/no-return
and successful ordinary control, permits `connection construction missing FINISH\n`
(fixed JUnit failure `connection construction: checked handle was not finished`).
Accept only `connection construction checked\n` after a zero exit; both have a
literal final LF. Reject extra output without echoing it.
Preserve `ConnBaseTest` and its separate launch supervision unchanged. Run both
tests on JDK 17 and 21 in Oracle and Server through the binding Makefile.

#### JDBC-PQ-04B-SESSION

Files: `src/main/c/sjni_session.c`, `src/main/java/org/stuntgres/pq/ConnSession.java`,
`PqConnection.java`, the seven stubs of 11.2 (`ConnNotices.java`, `ConnExec.java`,
`ConnParams.java`, `ConnPrepared.java`, `ConnNotify.java`, `ConnCopy.java`,
`ConnEscape.java`), `src/test/java/org/stuntgres/pq/PqConnectionTest.java`. Design
sections: 5.1 rows 8 to 11, 5.3, 9.5.

Failure-contract step: parameterStatus0 returns Object; observe ConnSession.class
before absent-null/cast. Scalars fail with -1, not BAD=1, UNKNOWN=4 or valid zero.
Add PqConnectionTest paired absent/known-value conversion-failure witnesses and valid
scalar-domain checks. Keep all six original cases/closed checks/parameters/version/PID;
PqConnection constructors and all seven stub blocks remain unchanged.

Step. Write `sjni_session.c` as in 5.3, `ConnSession.java` and `PqConnection.java` as
in 9.5 and the seven stubs as in 11.2.

Tests to write first (`PqConnectionTest`, `@DatabaseTest`):
- `sessionFacts`: `transactionStatus()` is `TransactionStatus.IDLE`; `serverVersion()`
  is at least 180000; `backendPid()` is positive; `parameterStatus("server_encoding")`
  is `UTF8`; `parameterStatus("client_encoding")` is `UTF8`;
  `parameterStatus("standard_conforming_strings")` is `on`;
  `parameterStatus("no_such_parameter")` is null; `parameterStatus("server_version")`
  is not null.
- `parameterNameWithNul`: `parameterStatus("a\0b")` throws kind 6 `the parameter name
  contains a NUL character`.
- `twoConnectionsAreTwoSessions`: two connections to `db` have different `backendPid()`.
- `connectWithTimeLimit`: `PqConnection.connect(db.conninfo(), 10000)` has status OK.
- `closedConnection`: after `close()`, `transactionStatus()`, `parameterStatus("x")`,
  `serverVersion()` and `backendPid()` each throw kind 5 `the connection is closed`.
- `connectFailure`: as `unknownDatabase` of PQ-04A through `PqConnection.connect`.

Run in oracle and server mode.

##### SESSION ownership proof (JDBC-PQ-00-SESSION-OWNERSHIP-FIXTURE)

Use the nested `PqConnectionTest` probe main and the actual class lease.
`SessionFaultFixture.run` builds a private child shim from the actual SESSION
and utility translation units and the generated JNI declarations. Only that
link observes the parameter-name allocation, the provider call and conversion.
It uses the ordinary `NativeLoader` and unchanged `LoaderProbe.runWithFaultAgent`.
Pass only the private shim and the admitted libpq 18.6 (`PQ`, `180006`) properties
to the child, and hand off the lease through a private file unlinked before loading.
No production interception, alternate provider or additional family scope is admitted.

The synchronous compiler command has a 120-second execution wait. A reaped,
zero-status exit permits normal workspace deletion. On timeout, interruption or
nonzero exit, request termination of the direct compiler and its sampled
descendants, and observe direct reap and sampled exits separately within one
five-second monotonic cleanup budget. Preserve the primary diagnosis and cause,
suppress cleanup diagnostics, and restore any interrupt. A descendant snapshot
cannot account for late forks or reparented processes; even confirmed exits for
the whole sample do not authorize deletion after abort or abnormal exit. Report
and retain the absolute private compiler workspace, including its compiler log.
No lease file or proof child is created in that case.

On the probe platform thread, bracket exactly one real parameter invocation with
`begin` and `end`; the separate scalar reporter bracket has zero parameter calls.
End in `finally` after return or catch; suppress cleanup errors on a primary
failure rather than replacing it. The receipt captures the scenario from the
thread's successful `begin`; it is not inferred from the recorded facts.
Validate that exact scenario before checking the next generation and the
sequences. The name ledger records these ordered facts:

| Scenario | Ordered name ledger | Ordered JNI reference facts |
| --- | --- | --- |
| `KNOWN`, `OUTPUT_NULL` | `ENTER ACQUIRE PRESENT OWNER_FREE CONVERT RETURN` | None |
| `ABSENT` | `ENTER ACQUIRE ABSENT OWNER_FREE RETURN` | None |
| `INPUT_PENDING` | `ENTER ACQUIRE HELPER_FREE RETURN` | None |
| `OUTPUT_PENDING` | `ENTER ACQUIRE PRESENT OWNER_FREE CONVERT RETURN` | `CREATE STORE DELETE` |
| `ZERO_REPORT`, `ZERO_THROW` | `ENTER RETURN` | None |
| `ZERO_SCALAR_THROW` | None | None |

`ACQUIRE`, `HELPER_FREE` and `OWNER_FREE` carry `NAME`; other actions carry `NONE`.
The helper retirement follows the failed real input copy. Owner retirement follows
the real provider call and finishes before converting its borrowed result. A free
row means the actual matching `free` returned, not merely that a free was attempted.
For output pending, the agent matches the genuine local array and store, records
store only after it succeeds, injects the original throwable, and records deletion
only after forwarding the exact pending `DeleteLocalRef`. It makes no metadata
lookup or unsafe JNI call while pending. No address, provider payload or credential
appears in the receipt.

Prove `UTF8` and genuine absence independently; a silent `NewByteArray` failure
is exact residual kind 8, not absence and not a reporter call. Use
`GetByteArrayRegion:after` for input and `SetByteArrayRegion:after` for output;
the input tripwire is `NewByteArray`, and both output tripwires are `FindClass`.
Check pending throwable identity for input and independently for both an ordinary
output throwable and a prebuilt `CALL_FAILED` with a distinct message.
Exercise the actual private zero-handle native entries (not the public closed
guard): require CLOSED without a fault, then suppress their real `Throw`.
Require the raw parameter class token or scalar `-1`, respectively, and the
exact kind-8 residual via `checkedNullable` or `checkedNonnegative`. Contrast
that with real pre-startup BAD (`BAD=1`, `UNKNOWN=4`, version and PID zero).
Each injected failure requires exactly one selected hit, no unexpected secondary
hit, and a fresh independent unarmed success in the same child on the real lease.
Reject missing, duplicate, mismatched, reordered or replayed evidence against the
same validator using corruptions of actual captured receipts.
Also reject a genuine `KNOWN` receipt as `OUTPUT_NULL` and a genuine `ZERO_REPORT`
receipt as `ZERO_THROW`, even though each pair has identical counts and facts.

Qualify in both Oracle (pinned PostgreSQL 18.6) and real Server leases, under
JDK 17 and 21 with warning-free `-Xcheck:jni`. Before the SESSION owner ships,
qualification may extract only the byte-exact authoritative SESSION sources in
disposable storage, with provenance and cleanup; it is not an owner test pass.

#### JDBC-PQ-05A-RESULT-CLASS

Files: `src/main/java/org/stuntgres/pq/PqResult.java`,
`src/test/java/org/stuntgres/pq/PqResultTest.java`. Design sections: 6.1.

Step. Write `PqResult.java` as in 6.1.

Tests to write first (`PqResultTest`, `@UnitTest`, same package: it calls the
package-private constructor). Fixture `R`: status 2, command status `SELECT 2`, command
tuples `2`, OID 0, 2 columns, 2 rows; field names `xy` (bytes); field meta
`{1, 16384, 1, 23, 4, -1, 0,  2, 16384, 2, 25, -1, -1, 0}`; data `1one2` (bytes); ends
`{1, 4, 5, ~5}`; no parameter types, empty error fields and message.
- `header`: `status()` 2; `commandStatus()` `SELECT 2`; `commandTuples()` `2`;
  `oidValue()` 0; `columnCount()` 2; `rowCount()` 2.
- `fields`: `fieldName(0)` `x`, `fieldName(1)` `y`; `fieldIndex("y")` 1,
  `fieldIndex("Y")` -1; `tableOid(0)` 16384; `tableColumn(1)` 2; `typeOid(0)` 23,
  `typeOid(1)` 25; `typeSize(0)` 4, `typeSize(1)` -1; `typeModifier(0)` -1; `format(1)`
  0.
- `values`: `string(0, 0)` `1`; `string(0, 1)` `one`; `string(1, 0)` `2`; `isNull(1, 1)`
  true and `string(1, 1)`, `bytes(1, 1)` null; `length(0, 1)` 3; `offset(0, 1)` 1;
  `offset(1, 0)` 4; `length(1, 1)` 0; `bytes(0, 1)` equals `utf8("one")` and is a copy
  (changing it does not change `string(0, 1)`); `data()` has length 5.
- `nullAgainstEmpty`: one row, two columns, data empty, ends `{0, ~0}`: `isNull(0, 0)`
  false with `string(0, 0)` empty and `bytes(0, 0)` of length 0; `isNull(0, 1)` true.
- `nullFirst`: ends `{~0, 3}`, data `abc`: `isNull(0, 0)` true; `string(0, 1)` `abc`;
  `offset(0, 1)` 0.
- `outOfRange`: `string(2, 0)`, `string(0, 2)`, `fieldName(2)`, `isNull(-1, 0)` each
  throw `IndexOutOfBoundsException`.
- `unsignedOid`: a result with OID `-1` (bits) has `oidValue()` 4294967295.
- `describeResult`: parameter types `{23, 25}`: `parameterCount()` 2,
  `parameterType(1)` 25.
- `errorResult`: status 7, error fields packed `S` `ERROR` 0 `V` `ERROR` 0 `C` `22012` 0
  `M` `division by zero` 0, message `ERROR:  division by zero\n`: `sqlState()` `22012`;
  `errorField(DiagField.MESSAGE_PRIMARY)` `division by zero`;
  `errorField(DiagField.MESSAGE_HINT)` null; `errorMessage()` `ERROR:  division by
  zero`; for `R`: `sqlState()` null and `errorMessage()` empty.
- `nonBmpAndMalformedText`: data `f0 9f 98 80` gives a string of length 2 equal to
  `"😀"`; data `63 61 66 e9` gives `caf�` while `bytes` returns the four
  bytes.

Run in unit mode.

#### JDBC-PQ-05B-RESULT-COPY

Files: `src/main/c/sjni_result.c`, `src/main/java/org/stuntgres/pq/ResultCopy.java`,
`src/test/java/org/stuntgres/pq/ResultCopyTest.java`. Design sections: 5.1 row 12, 6.2,
6.3, 6.1 ("Things to know").

Failure-contract step: converter owns/clears every nonnull result exactly once,
including pending entry; check every required allocation/lookup/constructor and void
region write, free all native temporary buffers, never return partial objects.
ResultCopy.exec is the checked package seam, exec0 is private; direct tests cannot
bypass checking. Add ResultCopyTest lookup/byte/int-array/region/NewObject faults,
NULL versus empty, one-clear ownership and recovery; retain all nine original
oracle/server cases, cells/fields/metadata/Unicode/large/many values and warning-free
-Xcheck:jni. Prove one-clear and temporary ownership with the ownership proof below
in one added ownership case only, not in the nine ordinary tests.

##### RESULT-COPY ownership proof (JDBC-PQ-00-RESULT-COPY-OWNERSHIP-FIXTURE)

The fixture owns only `src/test/java/org/stuntgres/pq/ResultCopyFaultFixture.java` and
`src/test/resources/org/stuntgres/pq/result-copy-fault-fixture.c`. The ownership case
calls `ResultCopyFaultFixture.run(Probe.class, db.conninfo())` on its real Oracle or
Server class lease. `run` builds a private 0700 child link from the actual
`sjni_result.c`, `sjni_util.c` and generated `ResultCopy` header (forced-include
mappings only; no source, provider table, allocator or JVMTI change), writes a 0600
one-shot lease and uses unchanged `LoaderProbe.runWithFaultAgent`, ordinary
`NativeLoader`, current-JDK `-Xcheck:jni` and admitted libpq 18.6 (`PQ`, `180006`).
The probe passes its only argument to `readLease`, which unlinks it; no conninfo enters
argv or output. A failed or uncertain compiler or launcher retirement keeps the
workspace.

On the probe's platform thread `begin(Scenario, handle, original)` and `end()` bracket
exactly one checked `ResultCopy.exec(handle, sql)`; keep the owner reachable through
`end`. `end` disarms, then returns a detached receipt; `validate(receipt, scenario,
previous)` requires that scenario, generation `previous + 1` and one invocation, and
compares the exact ordered facts: entry, SQL copy acquisition, helper or owner free,
genuine exec result or NULL, converter guard clean or pending, first assembly access,
names/meta, stage/index and packed-diagnostic acquisition and completed matching
frees, pending regions, constructor NULL or nonnull, completed matching clear and the
return/pending state. Symbolic tokens replace addresses. Check the Java result or the
caught throwable separately: the same prebuilt original by identity, exact residual
CALL_FAILED for silent faults, and `the command failed: no connection to the server`
for the real refusal on the genuine BAD connection from `openBad` (close it).
`EntryPending` 5 on nonempty SQL is the acquired-result case (SQL freed, pending guard,
one clear, no assembly); occurrence 1 is not a substitute. A wrong-method arm must
leave the full clean ledger. The closed `Scenario` table names every fault: input,
capacity, lookups, byte/int arrays, byte/int regions, packed diagnostic, constructor
and the reporter operations. After each fault the probe validates an unarmed `ROWS`
receipt on a freshly opened connection, and rejects mutated copies of actual receipts
(missing, duplicate or mismatched retirement, wrong phase or scenario, replayed or
future generation). Pre-parent qualification with disposable §6.2 copies is not the
owner's test, runtime pass or acceptance.

Step. Write both files as in 6.2.

Tests to write first (`ResultCopyTest`, `@DatabaseTest`; `x(sql)` is
`ResultCopy.exec(conn.handle(), utf8(sql))` on a `PqConnection`):
- `rowsAndFields`: `x("SELECT 1 AS a")`: status TUPLES_OK, command status `SELECT 1`,
  command tuples `1`, 1 column, 1 row, `fieldName(0)` `a`, `typeOid(0)` 23,
  `typeSize(0)` 4, `typeModifier(0)` -1, `format(0)` 0, `tableOid(0)` 0,
  `tableColumn(0)` 0, `string(0, 0)` `1`.
- `tableColumns`: after `x("CREATE TABLE t (x int4, y text)")` (status COMMAND_OK,
  command status `CREATE TABLE`, command tuples empty) and `x("INSERT INTO t VALUES (1,
  'one'), (2, NULL)")` (COMMAND_OK, `INSERT 0 2`, tuples `2`): `x("SELECT x, y FROM t
  ORDER BY x")` has command status `SELECT 2`, columns `x` (type 23, size 4,
  `tableColumn` 1, `tableOid` not 0) and `y` (type 25, size -1, `tableColumn` 2), rows
  `1`, `one` and `2`, NULL.
- `lastResultOfAString`: `x("SELECT 1; SELECT 2 AS two")` has `fieldName(0)` `two` and
  value `2`.
- `emptyStatement`: `x("")` has status EMPTY_QUERY, 0 columns, 0 rows, empty command
  status.
- `errorFields`: `x("SELECT 1/0")`: status FATAL_ERROR; fields `S` `ERROR`, `V` `ERROR`,
  `C` `22012`, `M` `division by zero`; `errorMessage()` `ERROR:  division by zero`; no
  columns, no rows. `x("SELECT * FROM nope")`: `C` `42P01`, `M` `relation "nope" does not
  exist`, `P` `15`; `errorMessage()` is the three lines `ERROR:  relation "nope" does not
  exist`, `LINE 1: SELECT * FROM nope` and a line of 22 spaces followed by `^`.
  `x("SELEC 1")`: `C` `42601`, `M` `syntax error at or near "SELEC"`, `P` `1`.
- `nullAgainstEmpty`: `x("SELECT ''::text AS e, NULL::text AS n, ' '::text AS sp")`:
  `string(0, 0)` empty and not null, `isNull(0, 1)`, `string(0, 2)` one space.
- `text`: `x("SELECT '😀' AS \"col😀\"")`: `fieldName(0)` is
  `col` followed by the emoji, `fieldIndex` finds it, the value is the emoji and
  `bytes(0, 0)` is `f0 9f 98 80`.
- `largeValue`: `x("SELECT repeat('x', 10485760) AS big, 'tail' AS t")`: `length(0, 0)`
  10485760, every byte `x`, `string(0, 1)` `tail`, `offset(0, 1)` 10485760.
- `manyRows`: `x("SELECT i, CASE WHEN i % 3 = 0 THEN NULL ELSE repeat('y', i % 50) END
  FROM generate_series(1, 10000) AS g(i)")`: 10000 rows; for every row `string(r, 0)` is
  `r + 1` in decimal, and column 1 is NULL exactly when `(r + 1) % 3 == 0`, else
  `(r + 1) % 50` letters `y`.
- `describeLikeResultHasNoRows` is covered by PQ-07.
- `nulInStatement` is covered by PQ-06A (the check is in `ConnExec`).

Run in oracle and server mode.

#### JDBC-PQ-06A-EXEC

Files: `src/main/c/sjni_exec.c`, `src/main/java/org/stuntgres/pq/ConnExec.java`
(replaces the stub), `src/test/java/org/stuntgres/pq/ConnExecTest.java`. Design
sections: 5.1 rows 13 and 14, 5.4, 9.5 (`exec`, `sendQuery`, `getResult`, `execAll`).

Failure-contract step: ResultCopy.exec checks blocking results; sendQuery0 uses
1/0/-1 and getResult0 returns Object with ConnExec.class failure token. Add
ConnExecTest library-refusal versus shim-failure diagnostics and result-two conversion
fault: execAll must throw, never return one-item success. Normal two results and
repeated end null stay positive witnesses; all ten original COPY-stop/error-middle/
lost/closed cases and exact diagnostics remain unchanged.

##### EXEC ownership proof (JDBC-PQ-00-EXEC-OWNERSHIP-FIXTURE)

The fixture owns only `src/test/java/org/stuntgres/pq/ExecFaultFixture.java` and
`src/test/resources/org/stuntgres/pq/exec-fault-fixture.c`. One added case of
`ConnExecTest` calls `ExecFaultFixture.run(Probe.class, db.conninfo())` from its nested
public static probe on the real Oracle or Server class lease; the ten ordinary tests stay
on the ordinary shim. `run` admits only `stuntgres.test.mode` `oracle` or `server`, the
binding's base and build directories, prefix `PQ` and the exact absolute
`target/libpq18` chain `liblber-2.5.so.0`, `libldap-2.5.so.0`, `libpq.so.5.18` whose
`image.txt` matches `tools/oracle-image.txt`. It builds a private 0700 child link: the
actual `sjni_exec.c`, `sjni_result.c` and `sjni_util.c` are each compiled with
`-include exec-fault-fixture.c` and only their mode `EXEC_FIXTURE_EXEC`,
`EXEC_FIXTURE_RESULT` or `EXEC_FIXTURE_UTIL` (macro mappings of the existing call sites;
no source, provider, allocator, loader or JVMTI change), against the generated
`ConnExec`/`ResultCopy` headers and a `javac --release 17 -Xlint:all -Werror -h` fixture
header, then linked once with the companion and the actual load, broker, conn, notice
and session sources (C11, `-Wall -Wextra -Werror`, `-fvisibility=hidden`,
`--no-undefined`); a version map keeps the renamed bodies `exec_fixture_send_body` and
`exec_fixture_get_body` local, so only the original JNI names, `load0` and the fixture's
`begin0`/`end0` are exported. Ordinary `ResultCopy.exec0` is unchanged and can never
populate an EXEC receipt (inside an interval it invalidates it). `run` writes a 0600
one-shot lease and calls unchanged `LoaderProbe.runWithFaultAgent` with the ordinary
shim/provider/prefix properties plus the mode, and the lease path as the only argument;
the probe passes it to `readLease`, which unlinks it before reading and before ordinary
`NativeLoader.ensureLoaded()`. No conninfo enters argv, properties or output. The probe
checks `PqLibrary.prefix()` `PQ`, `libVersion()` `180006` and `path()` the admitted
`libpq.so.5.18` (provider facts, not server provenance). A failed or uncertain compiler
or launcher retirement keeps the workspace.

On the probe's platform thread `begin(Scenario, handle, original)` binds the live
borrowed handle and its real `PGconn`, then arms only the scenario's fault through
`LoaderProbe.armFault("org/stuntgres/pq/ConnExec", method, operation, occurrence,
original, "")`; `end()` disarms in the caller's `finally` and returns a detached
`Receipt(scenario, generation, invocations, events)` of `Event(Action, Resource, token,
detail)`; a failed arm or disarm abandons the interval (no receipt) and keeps the primary
failure. Keep the connection reachable through `end()`; open and close it outside the
interval. The wire is `generation, scenario, invocations`, then `action, resource,
token, detail` per event, at most 64 events and 5 actual JNI invocations. Tokens number
real acquisitions (SQL copy, provider result, names/meta, stage/index, packed) from 1
across the interval; no address leaves native code. Native state is sticky invalid on a
foreign thread or handle, an unrelated converter/provider call, a mismatched, duplicate,
late or unowned free or clear (never forwarded), overflow or unretired exit; nothing is
swept. `validate(receipt, scenario, previous)` requires that scenario, generation
`previous + 1`, the scenario's invocation count and the exact ordered facts composed
independently in Java. With `S(n,d)` = send entry, SQL acquisition of n bytes, provider
send d on that token, completed caller free, return d; `N` = get entry, actual provider
NULL, return 0; `R(q)` = get entry, provider result, clean guard, first accessor
assembly, names 1/meta 28 then their frees, stage 65536/index 4 then their frees, packed
1 and its free, constructor q, clean clear, return 1 (q = 1) or the exact declaring
class token 2 (q = 0):

| Scenario | Checked calls (fault) | Receipt |
| --- | --- | --- |
| `SEND_ACCEPT` | `sendQuery("SELECT 1")` | 1; `S(9,1)` |
| `SEND_REFUSE` | `sendQuery("SELECT 2")` with SELECT 1 outstanding | 1; `S(9,0)` |
| `SEND_ENTRY` | `sendQuery("SELECT 1")` (`sendQuery0` `EntryPending` 1) | 1; entry, pending, return -1 |
| `SEND_REGION` | same (`GetByteArrayRegion:after` 1) | 1; entry, SQL 9, copied-pending, helper free (pending), pending, -1 |
| `SEND_OOM` | same; the scoped SQL shim malloc fails | 1; entry, failed SQL 9 (token 0), report 1, pending, -1 |
| `SEND_REPORT_NULL` | same plus `FindClass` 1 silent | 1; entry, failed SQL 9, report 0, -1 |
| `TWO_ROWS` | `execAll("SELECT 11 AS a; SELECT 22 AS b")`, `getResult()` | 5; `S(31,1)`, `R(1)`, `R(1)`, `N`, `N` |
| `EMPTY` | `execAll("")` | 3; `S(1,1)`, `R(1)`, `N` |
| `RESULT_PENDING` | `sendQuery("SELECT 11 AS a")`, `getResult()` (`getResult0` `EntryPending` 2) | 2; `S(15,1)`, entry, result, pending guard, pending clear, pending, 2 |
| `RESULT_TWO_NULL` | `execAll` of TWO_ROWS (`NewObject` 2 silent) | 3; `S(31,1)`, `R(1)`, `R(0)` |
| `RESULT_REGION` | as RESULT_PENDING (`SetIntArrayRegion:after` 2) | 2; `S(15,1)`, entry, result, guard, assembly, names/meta, stage/index, index region pending, pending stage/index frees, pending clear, pending, 2 |
| `END` | one `getResult()` on an idle connection | 1; `N` |

Occurrence 2 is the acquired-result guard (occurrence 1 is the handle check) and the ends
store (1 is metadata). Check the Java outcome separately: normal return, exact
`CALL_FAILED` `sending the statement failed: another command is already in progress`
(then drain the original value `1` outside the interval), the same prebuilt original by
identity (including a `PqException` CALL_FAILED original for `SEND_REGION`), exact
`OUT_OF_MEMORY` `out of memory in the native shim (9 bytes)`, exact residual CALL_FAILED
`the native shim failed without an exception` for silent faults (never a one-item list),
two TUPLES_OK rows `a` 11 and `b` 22 then null, one nonnull EMPTY_QUERY, and null. Run
`SEND_ACCEPT`, `SEND_REFUSE`, `END`, `TWO_ROWS`, `EMPTY`, then each fault on a fresh
connection followed by an unarmed `TWO_ROWS` on another fresh connection in the same
child, and reject mutated copies of actual receipts (missing, duplicate or mismatched SQL
free, swapped, missing or early clears, temporary retirement, guard or return detail,
count, scenario, an appended third get, replayed or future generation). The parent's
`pg_terminate_backend` refusal stays an ordinary independent test. Pre-parent
qualification with disposable 5.4/9.5 copies is not the owner's test, runtime pass or
acceptance.

Step. Write `sjni_exec.c` as in 5.4 and `ConnExec.java` as in 9.5.

Tests to write first (`ConnExecTest`, `@DatabaseTest`):
- `execReturnsTheLastResult`: `conn.exec("SELECT 1; SELECT 2 AS two")`: TUPLES_OK,
  `fieldName(0)` `two`, value `2`.
- `everyResultOfAString`: `conn.execAll("SELECT 1 AS a; CREATE TEMP TABLE t (x int4, y
  text); INSERT INTO t VALUES (1, 'one'), (2, NULL); SELECT x, y FROM t ORDER BY x")`
  returns four results: TUPLES_OK `SELECT 1` with value `1`; COMMAND_OK `CREATE TABLE`;
  COMMAND_OK `INSERT 0 2` with command tuples `2`; TUPLES_OK `SELECT 2` with rows `1`,
  `one` and `2`, NULL. `transactionStatus()` afterwards is IDLE.
- `errorInTheMiddleEndsTheString`: `conn.execAll("SELECT 1; SELECT 1/0; SELECT 3")`
  returns two results: TUPLES_OK with `1`, then FATAL_ERROR with SQLSTATE `22012`.
- `emptyString`: `conn.execAll("")` returns one result with status EMPTY_QUERY.
- `sendAndCollectByHand`: `sendQuery("SELECT 1; SELECT 2")`; `getResult()` twice gives
  values `1` and `2`; a third `getResult()` is null; a fourth is null too.
- `transactionStatusFollowsTheSession`: after `exec("BEGIN")`: INTRANS; after
  `exec("SELECT 1/0")`: INERROR; after `exec("ROLLBACK")`: IDLE.
- `nulInStatement`: `exec("SELECT '\0'")` and `sendQuery("SELECT '\0'")` throw kind 6
  `the statement contains a NUL character`; the connection still answers `SELECT 1`.
- `loneSurrogateBecomesQuestionMark`: `exec("SELECT 'lone \uD800 surrogate'")` returns
  `lone ? surrogate`.
- `lostConnection`: a second connection `victim`; `conn.exec("SELECT
  pg_terminate_backend(" + victim.backendPid() + ")")` returns `t`; then
  `victim.exec("SELECT 1")` either returns a FATAL_ERROR result or throws kind 8;
  afterwards `victim.status()` is BAD; a further `victim.exec("SELECT 1")` throws kind 8
  with the message `the command failed: no connection to the server`, and
  `victim.sendQuery("SELECT 1")` throws kind 8 with `sending the statement failed: no
  connection to the server`.
- `closedConnection`: after `close()`, `exec`, `sendQuery`, `getResult` and `execAll`
  throw kind 5 `the connection is closed`.

Run in oracle and server mode.

#### JDBC-PQ-06B-PARAMS

Files: `src/main/c/sjni_params.c`, `src/main/java/org/stuntgres/pq/ConnParams.java`
(replaces the stub), `src/test/java/org/stuntgres/pq/ConnParamsTest.java`. Design
sections: 5.1 row 15, 5.5, 9.5 (`execParams`, `checkParams`).

Failure-contract step: zero params before failure; a NULL element is SQL NULL only
without pending; check void byte/int regions and free partially loaded params before
return, never call library after input-copy failure. Required execParams result is
checked. Add ConnParamsTest element/region faults, no-library-call and partial-cleanup
ownership plus recovery; retain all twelve original typed/untyped/binary/NULL/empty/
validation/large/many/server-error cases and exact messages.

##### PARAMS ownership proof (JDBC-PQ-00-PARAMS-OWNERSHIP-FIXTURE)

Add one Oracle/Server case to `ConnParamsTest` without moving its twelve ordinary
cases to the fixture. Its nested public static `Probe.main` calls
`ParamsFaultFixture.probe(args, PqConnection::execParams)`; the case calls
`ParamsFaultFixture.verify(ParamsFaultFixture.run(Probe.class, db.conninfo()))` on
the actual class lease. The bridge lets the fixture compile before the owner lands,
but the checked owner API, not a direct JNI call, supplies the measured invocation.

Only `src/test/java/org/stuntgres/pq/ParamsFaultFixture.java` and
`src/test/resources/org/stuntgres/pq/params-fault-fixture.c` implement the private
proof. Compile §5.5's exact `sjni_params.c`, shipped `sjni_util.c` and
`sjni_result.c` as separate C11 objects with warnings as errors and only the matching
fixture observation for each object. Use the generated JNI declarations; localize
the renamed owner body and keep the original JNI entry and result domain. Link
the unchanged loader and required connection support. Neither the shipping shim
nor its provider table changes. The actual loader and unchanged `LoaderProbe`
run the child on the current JDK under `-Xcheck:jni`; admit only the absolute pinned
libpq 18.6 dependency-first chain and Oracle/Server modes. Pass a private one-shot
lease path, unlink before reading the lease and loading the shim, and admit no
proof on uncertain process or workspace retirement.

Each interval borrows one live handle on the probe platform thread and admits one
`execParams0` call. Independent native receipts track actual SQL, values, lengths,
arena, OID and format acquisitions, copies and completed matching frees using
symbolic identities. On dispatch they check the same `PGconn`, the actual argument
arrays (including NULL, nonnull empty, lengths, OIDs and formats) and text result
format. A genuine acquired result is passed to the original converter only after
all input frees, and must match one completed provider clear. Genuine provider NULL,
converter NULL and nonnull results are distinct; no receipt contains native addresses.

Use mixed text and binary parameters, inferred and explicit OIDs, SQL NULL and
nonnull empty, plus genuine empty-query and SQL-error results. An observed bad
connection gives the exact `CALL_FAILED` `the command failed: no connection to the
server`. Inject pending at the first- and second-pass element reads, after the binary
parameter copy, after each int-region copy, and at the acquired-result guard. Keep
the original throwable by identity. Input failures do not enter the provider or
publish a result. Fail the scoped format allocation after the prior inputs are owned;
check exact `OUT_OF_MEMORY` `out of memory in the native shim (16 bytes)` and its
silent-reporting counterpart. The latter and the silent result constructor give exact
`CALL_FAILED` `the native shim failed without an exception`; only the constructor
path has an acquired result and a matching clear.

Detach and validate the bounded ordered receipt against each scenario and generation;
reject altered receipts, unexpected events, live-at-return resources and replay. No
fixture cleanup may stand in for the original owner's release. Disarm in `finally`;
after each injection require an independent successful checked call on a fresh
connection in the same child. Pre-parent qualification may privately stage only the
exact hash-recorded §5.5 and §9.5 payloads and one disposable selector; it does not
establish the owning test, ordinary PARAMS acceptance or native parity.

Step. Write `sjni_params.c` as in 5.5 and `ConnParams.java` as in 9.5.

Tests to write first (`ConnParamsTest`, `@DatabaseTest`):
- `typedAndUntyped`: `execParams("SELECT $1::int4 + 1 AS n, $2::text AS t, $3::text IS
  NULL AS isnull, $4::text AS empty", new int[] {23, 0, 0, 25}, {utf8("41"),
  utf8("zażółć 😀"), null, new byte[0]}, null)`:
  TUPLES_OK, column types 23, 25, 16, 25, values `42`, the same text, `t`, and an empty
  non-null string.
- `serverDecidesTypes`: `execParams("SELECT $1 AS untyped", null, {utf8("x")}, null)`:
  column type 25, value `x`.
- `noParameters`: `execParams("SELECT 7", null, new byte[0][], null)` returns `7`.
- `nullAgainstEmpty`: `execParams("SELECT $1::text IS NULL, $2::text IS NULL, $2::text =
  ''", null, {null, new byte[0]}, null)`: `t`, `f`, `t`.
- `conversionErrorIsAResult`: `exec("CREATE TEMP TABLE t (x int4, y text)")`, then
  `execParams("INSERT INTO t VALUES ($1, $2)", null, {utf8("abc"), null}, null)`:
  FATAL_ERROR, SQLSTATE `22P02`, primary message `invalid input syntax for type integer:
  "abc"`, context `unnamed portal parameter $1 = '...'`.
- `binaryFormat`: `execParams("SELECT $1 + 1", new int[] {23}, {{0, 0, 1, 0}}, new int[]
  {1})` returns `257`.
- `nulInATextParameterIsRefused`: `execParams("SELECT $1", null, {{'a', 0, 'b'}}, null)`
  throws kind 6 `parameter $1 contains a NUL character`.
- `nulInABinaryParameterReachesTheServer`: the same value with formats `{1}` for
  `SELECT $1::text`: FATAL_ERROR, SQLSTATE `22021`, primary message `invalid byte
  sequence for encoding "UTF8": 0x00`, context `unnamed portal parameter $1`.
- `argumentChecks`: types `{1, 2}` for one value: kind 6 `got 2 parameter types for 1
  values`; formats `{0, 0}` for one value: `got 2 parameter formats for 1 values`;
  format 2: `parameter $1 has format 2 (0 or 1 expected)`; 65536 values (each
  `utf8("1")`): `too many parameters: 65536 (the limit is 65535)`.
- `largeParameter`: a 10485760-byte value of the letters `a` to `z` repeating:
  `execParams("SELECT length($1::text), md5($1::text), $1::text", ...)`: `10485760`,
  `d3344b5243db57263ef171b989c41be4`, and the value byte for byte.
- `manyParameters`: 1000 values, value `i` the decimal text of `i` (0 to 999), for the
  statement `SELECT $1::int4 + $1000::int4, $2::int4, $3::int4, ..., $999::int4` (every
  parameter is used): TUPLES_OK with 999 columns, the first value `999`, the last `998`.
- `parameterCountMismatchIsAResult`: `execParams("SELECT 1", null, new byte[65535][],
  null)` (65535 SQL NULLs for a statement without placeholders): FATAL_ERROR, SQLSTATE
  `08P01`, primary message `bind message supplies 65535 parameters, but prepared
  statement "" requires 0`; the connection stays usable.

Run in oracle and server mode.

#### JDBC-PQ-07-PREPARED

Files: `src/main/c/sjni_prepared.c`, `src/main/java/org/stuntgres/pq/ConnPrepared.java`
(replaces the stub), `src/test/java/org/stuntgres/pq/ConnPreparedTest.java`. Design
sections: 5.1 rows 16 to 19, 5.6, 9.5.

Failure-contract step: all four Java results use checkedRequired. Types-region
failure frees types/name/SQL once; execPrepared frees partial params before return.
Add ConnPreparedTest required-result faults for each entry and types/params cleanup;
keep all seven original describe/unknown-close/unnamed/syntax/duplicate/binary/
argument cases and feature gates; server errors remain PqResult.

##### PREPARED ownership proof (JDBC-PQ-00-PREPARED-OWNERSHIP-FIXTURE)

Add one Oracle/Server case with `@RequiresFeature(Feature.CLOSE_PREPARED)` to
`ConnPreparedTest` without moving its seven ordinary cases to the fixture. Its nested
public static `Probe.main` calls `PreparedFaultFixture.probe(args,
PqConnection::prepare, PqConnection::execPrepared, PqConnection::describePrepared,
PqConnection::closePrepared)`; the case calls
`PreparedFaultFixture.verify(PreparedFaultFixture.run(Probe.class, db.conninfo()))` on
the actual class lease. The bridge lets the fixture compile before the owner lands,
but the four checked owner methods, not direct JNI calls, supply each measured call.

Only `src/test/java/org/stuntgres/pq/PreparedFaultFixture.java` and
`src/test/resources/org/stuntgres/pq/prepared-fault-fixture.c` implement the private
proof. Compile §5.6's exact `sjni_prepared.c`, the integrated `sjni_params.c`, shipped
`sjni_result.c` and `sjni_util.c` as separate C11 objects with warnings as errors and
only the matching fixture observation for each object. Use the generated JNI
declarations; localize the four renamed owner bodies behind the original JNI entries
and keep the result domain. Link the unchanged loader and required connection support.
Neither the shipping shim nor its provider table changes; a thread-local typed view
observes the four provider calls, `clear` and `ntuples`. The actual loader and
unchanged `LoaderProbe` run the child on the current JDK under `-Xcheck:jni`; admit
only the absolute pinned libpq 18.6 dependency-first chain and Oracle/Server modes.
Pass a private one-shot lease path, unlink before reading the lease and loading the
shim, and admit no proof on uncertain process or workspace retirement.

Each interval borrows one live handle on the probe platform thread and admits one call
of one named entry. Native receipts track the actual name, SQL, type, value, length,
arena and format acquisitions, copies and completed matching frees with symbolic
identities, and attribute each free to `sjni_params_free` or the owner. On dispatch
they check the same `PGconn` and the actual arguments: prepare's name, SQL and requested
OIDs 23/23/25/25; execPrepared's name, the mixed text/binary/SQL NULL/nonnull empty
vectors with their arena, lengths and formats, no OIDs and text result format; the
name of describe and close. A genuine acquired result is passed to the original
converter only after all input frees, and must match one completed provider clear.
Genuine provider NULL, converter NULL and nonnull results are distinct; no receipt
contains native addresses.

Per entry, measure success, a genuine diagnostic result (duplicate prepare `42P05`;
missing execute and describe `26000`; closing a missing name gives COMMAND_OK) and an
observed bad connection, which gives the exact `CALL_FAILED` `the command failed: no
connection to the server` with no clear. Its silent reporter lookup, and the silent
result constructor, give exact `CALL_FAILED` `the native shim failed without an
exception`; only the constructor path has an acquired result and a matching clear.
Inject pending at the acquired-result guard of each entry (the 10th, 16th, 5th and
5th ExceptionCheck of prepare, execute, describe and close), after prepare's types
region with name, SQL and OIDs owned, and after execute's binary arena copy, before
the formats allocation. Keep the original throwable by identity. Input failures do not
enter the provider; the owner frees types, name and SQL, and for execute the shared
helper frees values, lengths and arena before the caller frees the name.

Detach and validate the bounded ordered receipt against each scenario and generation;
reject altered receipts, unexpected events, live-at-return resources and replay. No
fixture cleanup may stand in for the original owner's release. Disarm in `finally`;
after each injection require an independent successful call of the same entry on a
fresh connection in the same child. Pre-parent qualification may privately stage only
the exact hash-recorded §5.6 and §9.5 payloads and one disposable selector; it does
not establish the owning test, ordinary PREPARED acceptance or native parity.

Step. Write `sjni_prepared.c` as in 5.6 and `ConnPrepared.java` as in 9.5.

Tests to write first (`ConnPreparedTest`, `@DatabaseTest`; setup per test: `CREATE TEMP
TABLE t (x int4, y text)` and `INSERT INTO t VALUES (1, 'one'), (2, NULL)`):
- `prepareDescribeExecuteClose`: `prepare("s1", "SELECT $1::int4 AS a, $2 AS b, x FROM t
  WHERE x > $1", new int[] {0, 25})`: COMMAND_OK with an empty command status.
  `describePrepared("s1")`: COMMAND_OK, 0 rows, columns `a` (23), `b` (25), `x` (23,
  `tableColumn` 1), `parameterCount()` 2 with types 23 and 25.
  `execPrepared("s1", {utf8("1"), utf8("b")}, null)`: TUPLES_OK `SELECT 1`, one row `1`,
  `b`, `2`. `closePrepared("s1")`: COMMAND_OK. `execPrepared("s1", ...)` again:
  FATAL_ERROR, SQLSTATE `26000`, message `prepared statement "s1" does not exist`.
- `closeUnknownIsNotAnError`: `closePrepared("never_existed")` is COMMAND_OK;
  `describePrepared("never_existed")` is FATAL_ERROR `26000` with `prepared statement
  "never_existed" does not exist`.
- `unnamedStatement`: `prepare("", "SELECT $1::int4 * 2", null)` then `execPrepared("",
  {utf8("21")}, null)` returns `42`.
- `prepareErrorIsAResult`: `prepare("bad", "SELEC 1", null)`: FATAL_ERROR `42601`.
- `duplicateName`: preparing `s2` twice: the second is FATAL_ERROR `42P05`, message
  `prepared statement "s2" already exists`.
- `binaryParameter`: `prepare("s3", "SELECT $1::int4 + 1", new int[] {23})`;
  `execPrepared("s3", {{0, 0, 1, 0}}, new int[] {1})` returns `257`.
- `argumentChecks`: a statement name with a NUL: kind 6 `the statement name contains a
  NUL character`; a text value with a NUL: `parameter $1 contains a NUL character`.
- The two tests that call `closePrepared` carry
  `@RequiresFeature(Feature.CLOSE_PREPARED)`; with libpq 18 and libspq nothing is skipped.

Run in oracle and server mode.

#### JDBC-PQ-08-NOTICES

Files: `src/main/c/sjni_notice.c` (replaces the stub),
`src/main/java/org/stuntgres/pq/ConnNotices.java` (replaces the stub),
`src/test/java/org/stuntgres/pq/ConnNoticesTest.java`,
`src/test/java/org/stuntgres/pq/NoticeProbe.java`. Design sections: 5.1 row 20, 7.2,
9.5 (`takeNotices`).

Failure-contract step: drainNotices0 uses ConnNotices.class for failure, ordinary
null only for a truly empty queue. Check both stores before unlink/free. Add
ConnNoticesTest empty positive witness paired with class/array/field/message/store
faults, including second item: throw rather than publish partial/empty success;
already committed prefix stays consumed, current/remainder stays queued. Receiver
allocation-loss policy is unchanged. Retain seven oracle cases/one existing server
skip, full fields/order/isolation/startup warning and no extra stderr.

Step. Write `sjni_notice.c` as in 7.2 and `ConnNotices.java` as in 9.5.

Tests to write first (`ConnNoticesTest`, `@DatabaseTest`):
- `noticeAndWarning`: `exec("DO $$ BEGIN RAISE NOTICE 'hello %', 42; RAISE WARNING
  'careful' USING HINT = 'a hint', DETAIL = 'a detail'; END $$")` is COMMAND_OK with
  command status `DO`; `takeNotices()` has two elements. First: fields `S` `NOTICE`, `V`
  `NOTICE`, `C` `00000`, `M` `hello 42`, `W` `PL/pgSQL function inline_code_block line 1
  at RAISE`; `message()` `NOTICE:  hello 42`. Second: `S` `WARNING`, `C` `01000`, `M`
  `careful`, `D` `a detail`, `H` `a hint`; `message()` is the three lines
  `WARNING:  careful`, `DETAIL:  a detail`, `HINT:  a hint`.
- `takeEmptiesTheQueue`: a second `takeNotices()` returns an empty list; with no notice
  at all the list is empty.
- `noticesOfSeveralCallsAccumulateInOrder`: three `DO` blocks raising `one`, `two`,
  `three`, then one `takeNotices()`: three notices with those primary messages in that
  order.
- `noticesBelongToTheirConnection`: a notice raised on one connection is not returned by
  another connection's `takeNotices()`.
- `manyNotices`: `DO $$ BEGIN FOR i IN 1..1000 LOOP RAISE NOTICE 'n%', i; END LOOP; END
  $$`: 1000 notices, the first `n1`, the last `n1000`.
- `closedConnection`: `takeNotices()` after `close()` throws kind 5.
- `aWarningAtSessionStartIsQueuedNotPrinted` (`@Modes(Mode.ORACLE)`): on the test's
  connection run `ALTER ROLE stuntgres IN DATABASE "<db.name()>" SET
  default_text_search_config = 'no_such_config'`; then run `NoticeProbe` in a child JVM
  (`ChildJvm.run` with the three `stuntgres.test.native.*` properties of the parent and
  the argument `db.conninfo()`). `NoticeProbe` connects, prints `notices=<n>` and each
  notice's `message()` on its own line. Expected output, exactly, two lines: `notices=1`
  and
  `WARNING:  invalid value for parameter "default_text_search_config": "no_such_config"`.
  The child's standard error is part of the output, so a warning printed by the library
  would appear as an extra line. The setting is scoped to the test's own database.

Run in oracle and server mode.

#### JDBC-PQ-09-CANCEL

Files: `src/main/c/sjni_cancel.c`, `src/main/java/org/stuntgres/pq/PqCancel.java`,
`src/test/java/org/stuntgres/pq/PqCancelTest.java`. Design sections: 5.1 rows 21 to 23,
7.3, 9.6 (`PqCancel`) as corrected by `JDBC-PQ-00-CANCEL-LIFETIME-CONTRACT`.

Failure-contract step: guard zero acquisition before new PqCancel; observe
PqCancel.class before null success or library error decoding, preserving original
trimmed diagnostic. Add PqCancelTest idle/post-close positive success versus failed
error-conversion and zero-acquisition faults. Retain six bounded oracle/server cases,
exact 57014 diagnostic, idempotence, two handles and independent cancel-object locking;
freeCancel0 remains infallible/allocation-free.

Step. Write both files as in 7.3 and 9.6.

Tests to write first (`PqCancelTest`, `@DatabaseTest`):
- `cancelFromASecondThread`: `PqCancel cancel = PqCancel.of(conn)`; a thread runs
  `conn.exec("SELECT pg_sleep(30)")` and stores the result in an `AtomicReference`; the
  test thread calls `Waits.until(20000, "the cancelled statement", () -> {
  cancel.cancel(); return ref.get() != null; })`; then joins the thread. The result is
  FATAL_ERROR, SQLSTATE `57014`, primary message `canceling statement due to user
  request`; the whole test takes less than 10 s; afterwards `conn.exec("SELECT 'still
  here'")` returns `still here` and `transactionStatus()` is IDLE.
- `cancelWhenIdleDoesNothing`: `cancel.cancel()` returns; `conn.exec("SELECT 2")` returns
  `2`.
- `closeIsIdempotentAndCancelAfterCloseFails`: `close()` twice (on a plain variable);
  `cancel()` then throws kind 5 `the cancel handle is closed`.
- `handleOutlivesItsConnection`: `conn.close()`, then `cancel.cancel()` returns normally
  (measured in oracle and server mode: the request reaches the server, which ignores
  it), and `cancel.close()` works.
- `ofAClosedConnection`: `PqCancel.of(conn)` after `conn.close()` throws kind 5 `the
  connection is closed`.
- `twoHandlesOfOneConnection`: both can cancel; closing one leaves the other usable.

Run in oracle and server mode.

##### CANCEL ownership proof (JDBC-PQ-00-CANCEL-OWNERSHIP-FIXTURE)

Keep the six ordinary `PqCancelTest` cases on the ordinary shim. A separate case of that
same test class uses `CancelFaultFixture.run(Probe.class, db)` with its nested public
static probe main, running only in Oracle and Server mode on both supported JDKs. This is
the permanent owner's fault regression; the prerequisite's disposable qualification
does not replace it or prove the six cases, cancellation of an active query, or native
libspq parity. The only companion files are `src/test/java/org/stuntgres/pq/CancelFaultFixture.java`
and `src/test/resources/org/stuntgres/pq/cancel-fault-fixture.c`.

`run` accepts the owned `TestDatabase` lease of the matching binding mode, prefix `PQ`
and the canonical absolute `target/libpq18` chain `liblber-2.5.so.0`, `libldap-2.5.so.0`,
`libpq.so.5.18` whose `image.txt` matches `tools/oracle-image.txt`. It builds a private
0700 shim workspace using current-JDK generated JNI headers (`--release 17 -Xlint:all
-Werror`). Only actual `sjni_cancel.c` is compiled with `-DCANCEL_FIXTURE_OWNER` and
the preincluded companion: its three JNI bodies are renamed and kept local in the
private link, and its three provider entries use typed local wrappers. The genuine
loader and dependencies, `sjni_throw_conn` and `sjni_new_bytes` are linked unchanged.
No mutation of the shipping shim's function table, provider replacement, libc hook
or second JNI interceptor. Build C11 with warnings as errors and no unresolved
symbols. A failed or unconfirmed compiler/child retirement retains its workspace.

Pass only a path to the private 0600 one-shot connection lease to unchanged
`LoaderProbe.runWithFaultAgent`, with the ordinary shim/provider properties and mode;
no credentials in argv, properties or output. The child must unlink the lease through
`readLease` before reading and before ordinary `NativeLoader.ensureLoaded()`, call
`requireProvider()` to check loaded path, `PQ` and `180006`, and open one owned
session. This checks client provenance, not the server version. Keep that session
reachable across each interval; close it only in the final post-connection-close leg
(or on failure outside the interval). No foreign or alternate session, substitute
protocol traffic, production fault switch or resource exhaustion.

On the child platform thread `begin(Scenario, conn.handle(), original)` binds the
fixed bounded interval to that session. The original throwable is supplied only in
the indicated pending cases. The existing agent arms only the listed JNI fault at
occurrence 1. Always call `end()` in cleanup, which disarms and detaches the receipt;
a failed arm or disarm abandons the interval rather than yielding evidence. The
boundary requires an exact connection and actual acquired pointer, admits at most one
live cancel handle per interval and never forwards wrong or duplicate releases. A
release event is recorded only after the matching genuine provider call returns.
No sweeping or late forwarding can turn incorrect ownership into a receipt.

`validate(Receipt, Scenario, previousGeneration)` requires exactly the next positive
generation, exact owner-entry count and ordered symbolic events: genuine get and
returned pointer, refused get and zero, genuine dispatch and actual return, typed
dispatch refusal, and matching completed release. The recoveries must each have their
own fresh receipt, not a repeated release from a preceding interval. Native cancel
returns have four disjoint observations: NULL, bytes, declaring-class token without
pending, and that token with pending. Native get returns distinguish real acquisition
from zero, with or without pending. No native address is a receipt token.

| Scenario | Checked path and expected result |
| --- | --- |
| `IDLE` | Owned genuine get, genuine idle cancel (native NULL), close, repeated close with no extra release. |
| `POST_CONNECTION_CLOSE` | Acquire before closing the connection; genuine cancel still returns native NULL, and free occurs once. `of` on the closed connection is CLOSED `the connection is closed` and never enters native get. Use last. |
| `CLOSED` | Genuine get/cancel/close, repeat close, then `cancel()` is CLOSED `the cancel handle is closed`; no late native invocation. |
| `DISPATCH_ERROR` | One typed refusal fills the ordinary buffer with `fixture cancel dispatch refused` plus two line feeds and NUL; real conversion yields CALL_FAILED `the cancel request failed: fixture cancel dispatch refused`. |
| `DISPATCH_NULL` | Same refusal, `cancel0` `NewByteArray` NULL-only; exact residual CALL_FAILED `the native shim failed without an exception`, never NULL success. |
| `DISPATCH_REGION` | Same refusal, `cancel0` `SetByteArrayRegion:after`; caller gets the identical prebuilt throwable, including a CALL_FAILED original. |
| `CANCEL_ENTRY` | `cancel0` `EntryPending`; same original by identity, no provider dispatch on that entry. |
| `GET_REFUSE` | Typed get returns NULL without acquiring; real reporting yields CALL_FAILED `creating the cancel handle failed: no error message` on the healthy connection. |
| `GET_REFUSE_NULL` | Same get refusal, `getCancel0` `NewByteArray` NULL-only in real reporting; exact residual CALL_FAILED. |
| `GET_REFUSE_REGION` | Same get refusal, `getCancel0` `SetByteArrayRegion:after` in real reporting; original identity. |
| `GET_ENTRY` | `getCancel0` `EntryPending`; original identity and no provider get. |

In each cancel failure interval, use the *same* handle for a subsequent genuine
cancel and free it exactly once; that distinguishes retaining ownership from failure
that consumes it. No get failure publishes a wrapper or releases a handle. After
each refusal or injection, independently acquire, cancel and release a new handle in
an `IDLE` interval on the same session, and assert usability. Separate Java behavior
from the receipts and verify the child's entire output is free of JNI warnings.
Qualification also rejects missing, duplicate and wrong-token release evidence,
stale generations and spurious dispatch in guarded entries.

#### JDBC-PQ-10-NOTIFY

Files: `src/main/c/sjni_notify.c`, `src/main/java/org/stuntgres/pq/ConnNotify.java`
(replaces the stub), `src/test/java/org/stuntgres/pq/ConnNotifyTest.java`, and
`bindings/jdbc/pom.xml` solely to remove the ten-line temporary
`default-testCompile` execution introduced to exclude
`org/stuntgres/pq/NotifyFaultFixture.java`. Remove that entire `<execution>`,
including its comment, `<testExclude>`, and enclosing `<testExcludes>` and
`<configuration>`; keep the ordinary Maven `testCompile` binding with no
replacement execution or configuration. This is a local exception to the
later-part POM freeze in §1.1 F3 and the BUILD-01 complete-POM instruction in
§3.1, not a transfer of BUILD-01 ownership (§1.2). No other POM or Makefile
change is authorized. Design sections: 5.1 row 24, 7.4, 9.5 (`notifies`).

Failure-contract step: check the required notification array before length/list
conversion; check constructors/stores before another JNI call, release every detached
notification on failure, never publish a partial array. Add ConnNotifyTest empty-array
positive witness against allocation/construction/store faults and ownership/recovery.
All six ordering/channel/payload/PID/timeout/cross-session/wait/not-listening/closed
cases and their original literals/bounds remain.

Step. Write `sjni_notify.c` as in 7.4 and `ConnNotify.java` as in 9.5.

Tests to write first (`ConnNotifyTest`, `@DatabaseTest`):
- `ownNotifications`: `exec("LISTEN ch")`; `exec("NOTIFY ch, 'p1'; NOTIFY ch")`;
  `notifies(0)` returns two notifications: channel `ch`, payloads `p1` and empty, both
  with `backendPid()` equal to `conn.backendPid()`. A second `notifies(0)` is empty.
- `waitTimesOut`: with nothing pending, `notifies(200)` returns an empty list after at
  least 200 ms (and less than 5 s).
- `notificationFromAnotherSession`: `other.exec("NOTIFY ch, 'from other'")` on a second
  connection; `conn.notifies(10000)` returns one notification, payload `from other`,
  `backendPid()` equal to `other.backendPid()`.
- `waitEndsWhenANotificationArrives`: a thread calls `conn.notifies(20000)` and stores
  the list; the test thread then runs `other.exec("NOTIFY ch, 'late'")` and joins the
  thread with a bound of 15 s. The list has one element with payload `late`. (Whichever
  comes first, the wait or the `NOTIFY`, the result is the same: no synchronization is
  needed.)
- `notListening`: `other.exec("NOTIFY nobody, 'x'")` for a channel `conn` does not
  listen to: `conn.notifies(100)` is empty.
- `closedConnection`: `notifies(0)` after `close()` throws kind 5.

Timing witnesses (in addition to the six cases):

- In each Oracle/Server × JDK 17/21 cell, use the separately authorized permanent
  fixture to observe real descriptor wait entry with `Long.MAX_VALUE` before a second
  owned session sends and commits a distinct notification. Assert exact channel,
  payload and sender PID, one matching real retirement, and completion within the
  bounded 15 s join rather than waiting out the first `INT_MAX` chunk. Do not use
  sleep, concurrent close or a new hook to arrange wait entry.
- In separate controlled full-entry checks, verify zero does not sample the clock,
  fetch a descriptor or poll, `Long.MIN_VALUE` always polls with `-1` and no clock,
  and `Long.MAX_VALUE` first clamps to `INT_MAX`. For a 200 ms timeout starting at
  100.999 ms, a sample at 101.001 ms must request 200 ms; at 300.001 ms the wait must
  still have 1 ms left, and at 300.999 ms it must expire without another poll.
- Demonstrate that a capped chunk, repeated `EINTR`, and eligible readiness followed
  by empty intake all retain the original budget; distinguish later delivery from
  expiry without repolling at expiry. An eligible event already returned at expiry
  must reach the provider before another clock check.
- Distinguish start and elapsed clock failures, non-EINTR poll failure, negative
  descriptor, `POLLNVAL` (including mixed masks), and empty or unexpected masks from
  valid `POLLERR`/`POLLHUP` that reach provider intake. Assert the waiting versus
  reading diagnostics and zero or once-only matching retirements as appropriate.
  These checks do not replace the required-array, fault, pending-exception and
  recovery witnesses or the existing mode and JDK admissions.

##### NOTIFY ownership and wait proof (JDBC-PQ-00-NOTIFY-OWNERSHIP-FIXTURE)

Only this fixture prerequisite owns `src/test/java/org/stuntgres/pq/NotifyFaultFixture.java`
and `src/test/resources/org/stuntgres/pq/notify-fault-fixture.c`. The parent's existing
`ConnNotifyTest` supplies the public nested probe and invokes `NotifyFaultFixture.run`
with its actual Oracle or Server class lease. The six ordinary cases use the ordinary
shim and keep their original literals and bounds. Do not add any other parent file,
production hook, general-purpose observer, alternate provider, or loading authority.
Keep the exclusion while the stub is integrated. The parent removes exactly that
exclusion-only execution in the same integrated commit as the standard
`ConnNotify.notifies(long)` (§9.5), the `ConnNotify.notifies0` JNI entry in
`src/main/c/sjni_notify.c` (§5.1 row 24 and §7.4), and the authorized
`ConnNotifyTest` that directly consumes the fixture. Keep the tests-first
missing-owner failure separate from the passing cutover runs. Clean separately
before each Oracle/Server × JDK 17/21 run. In each cell retain the command,
working directory, exit status, selected JDK, and fresh ordinary Maven
`testCompile` input and output records for `NotifyFaultFixture.java` and
`ConnNotifyTest.java` and their newly generated test classes; the main and JNI
outputs must also come from that clean build. Require strict-warning success
and fresh Surefire XML identifying all six ordinary cases and the actual
fixture-consuming case, each passed and not skipped, with the mode, actual
fork and child JDK, and backend identity recorded separately. The fixture case
must check the returned child exit and complete outcome of the existing
`LoaderProbe` `-Xcheck:jni` child, including its sealed receipts, independently
checked Java result and absence of warnings. Retain corroborating child evidence
without logging private lease contents. No reflection, compiler filter, stale
output, fixture bypass or relaxed gate; prerequisite qualification, private
`javac` alone, alternate runners, and reference/native runs do not count for
these cells. This gate is additive; all timing, ownership, recovery, descriptor
and other existing acceptance gates still apply.

The private link force-includes the companion only for the actual `sjni_notify.c`
against the generated JNI declarations. The renamed exact body remains local; the link
uses the unchanged loader, broker, connection, session, notice, ResultCopy and utility
sources and the binding's warning-as-error flags. The existing `LoaderProbe` launches
the current JDK with `-Xcheck:jni`. The probe uses `openLease` to unlink its private,
one-shot lease before loading through ordinary `NativeLoader`, and verifies the exact
admitted `PQ` chain and version `180006`. A fixture receipt is not server provenance;
Oracle is pinned PostgreSQL 18.6 and Server is actual `cmd/stuntgres`.

On one platform thread, `invoke` brackets one checked `listener.notifies` call,
with a typed expected flow, raw disposition and detached count. It restores controls
before checking outcomes or recovering. The native entry binds the borrowed listener
and its actual provider connection. Each real nonnull `PQnotifies` return gets a
distinct FIFO token backed by the live address; only a matching completed real
`PQfreemem` retires that token before native return. Reject a missing, foreign, duplicate
or late release; never sweep a leak. A dequeue miss or a Java assertion does not prove
retirement. Independently check the sealed trace and the checked Java list or failure;
an invalid receipt never approves an otherwise correct result. The unarmed path goes
straight through to the same provider and OS.

Pair a nonnull empty result with exact residual CALL_FAILED for silent array, byte
array and constructor failures. With two distinct real deliveries, both nodes retire
on success and on conversion failure, which cannot return a partial array. Entry
pending leaves the original batch drainable; pending constructor and store failures
preserve the supplied object, including after a later genuine operation. Prove actual
provider read failure separately from suppressed native reporting. Preserve the
provider's reading diagnostic and trailing-LF trim; suppressed clean reporting gives
the exact residual and a supplied pending throwable keeps its identity. After each
fault, verify fresh delivery and retirement on the same healthy listener or, after
irrecoverable read failure, a separate healthy owned listener.

`awaitPoll` gates the separate owned sender on the generation's real poll call boundary
after the empty intake and genuine descriptor lookup. Require the actual poll result,
intake and matching release for real positive-max delivery; separately measure a
genuine quiet timeout. The handoff does not claim when the kernel scheduled the thread.
Use only the finite typed clock/poll inputs for controlled retries, budgets, masks and
wait failures. Controlled delivery can require genuinely readable SQL data before
returning a scripted mask; neither that mask nor a controlled clock is real OS
evidence. No same-listener concurrent use or descriptor reads, writes or closes.

The negative-descriptor guard of §7.4 ships unchanged and is evidenced at component
level only. In pinned libpq 18.6 an absent socket, or a read that detects transport
loss and drops the socket, fails `PQconsumeInput` and takes the reading path. On
ordinary owned-session input, `PQnotifies` then parses buffered data without dropping
the socket; only fatal protocol or allocation failures abandon the connection, and
neither is an admitted route. No supported single-owner route therefore reaches an
actual negative `PQsocket` after a successful empty intake, and no full-entry
negative-descriptor run is required. The existing controlled evidence from the
JDBC-PQ-00-NOTIFY-POLL-CONTRACT design probe satisfies the negative-descriptor case
of the timing witnesses: after one empty intake and one descriptor lookup it reports
CALL_FAILED `waiting for notifications failed: invalid socket descriptor` with no
poll and zero retirements. The parent does not rerun it. This fixture forwards
`PQsocket` unchanged and admits no descriptor override. Failure of consume on an
already-closed socket proves the reading path, not the guard. Fixture qualification
in Oracle/Server on JDK 17 and 21 is not parent runtime acceptance.

Run in oracle and server mode.

#### JDBC-PQ-11-COPY

Files: `src/main/c/sjni_copy.c`, `src/main/java/org/stuntgres/pq/ConnCopy.java`
(replaces the stub), `src/test/java/org/stuntgres/pq/ConnCopyTest.java`. Design
sections: 5.1 rows 25 to 27, 7.5, 9.5.

Failure-contract step: -2-coded shim input failure is checked before original
library outcomes; output observes ConnCopy.class before EOF. Add ConnCopyTest EOF
against row-copy/reporting failure, input -2 against original library -1, immediate
region cleanup and acquired-row freemem exactly once plus recovery. Retain all seven
original exact bytes/counts/NULLs/errors/zero-input/subsequent-SQL/argument/closed cases.

Step. Write `sjni_copy.c` as in 7.5 and `ConnCopy.java` as in 9.5.

Tests to write first (`ConnCopyTest`, `@DatabaseTest`; setup: `CREATE TEMP TABLE t (x
int4, y text)`):
- `copyIn`: `execAll("COPY t FROM STDIN")` returns one result, status COPY_IN, 2 columns
  with empty names; `putCopyData(utf8("10\tten\n11\t\\N\n"), 0, length)`;
  `putCopyEnd(null)`; `getResult()` is COMMAND_OK with command status `COPY 2` and
  command tuples `2`; the next `getResult()` is null; `SELECT count(*) FROM t` is `2`.
- `copyInInPieces`: the same 13 bytes sent as `putCopyData(rows, 0, 4)`,
  `putCopyData(rows, 4, 0)`, `putCopyData(rows, 4, 5)`, `putCopyData(rows, 9, 4)`: again
  `COPY 2`, and `SELECT count(*), min(y) FROM t` returns `2` and `ten`.
- `copyOut`: after inserting `(1, 'one'), (2, NULL)`: `execAll("COPY (SELECT x, y FROM t
  ORDER BY x) TO STDOUT")` returns one COPY_OUT result; `getCopyData()` returns
  `utf8("1\tone\n")`, then `utf8("2\t\\N\n")`, then null; `getResult()` is COMMAND_OK
  `COPY 2`; the next is null.
- `copyFail`: `execAll("COPY t FROM STDIN")`, `putCopyEnd("stop it")`: `getResult()` is
  FATAL_ERROR, SQLSTATE `57014`, primary message `COPY from stdin failed: stop it`,
  context `COPY t, line 1`; the next `getResult()` is null and `transactionStatus()` is
  IDLE.
- `statementsAfterTheCopyInOneString`: `execAll("COPY t FROM STDIN; SELECT 5")` stops at
  the COPY_IN result; after `putCopyEnd(null)`, `getResult()` gives COMMAND_OK `COPY 0`,
  then TUPLES_OK with `5`, then null.
- `argumentChecks`: `putCopyData(new byte[4], 2, 3)` throws
  `IndexOutOfBoundsException`; `putCopyEnd("a\0b")` throws kind 6 `the error message
  contains a NUL character` (run inside a COPY, then end it with `putCopyEnd("x")`).
- `closedConnection`: the three methods after `close()` throw kind 5.

Run in oracle and server mode.

##### COPY ownership proof (JDBC-PQ-00-COPY-OWNERSHIP-FIXTURE)

After the fixture is published, `ConnCopyTest` launches its nested probe with
`CopyFaultFixture.run(Probe.class, db.conninfo())` on its class lease. The probe
opens and unlinks the one-shot lease via `readLease` and uses ordinary
`NativeLoader` with pinned libpq 18.6 (`PQ`, `180006`). The COPY-only private
companion (`src/test/java/org/stuntgres/pq/CopyFaultFixture.java` and
`src/test/resources/org/stuntgres/pq/copy-fault-fixture.c`) is force-included
into private builds of the actual `sjni_copy.c` and live `sjni_util.c`,
observing their call sites without changing those sources or the existing
`LoaderProbe` fault agent. Matched calls reach the real provider unchanged; a
mismatched call is not forwarded and invalidates the interval. Run this proof in
Oracle and Server on both JDK 17 and 21 with clean `-Xcheck:jni`.

On one platform thread with a live borrowed handle, bracket each single actual
call with `begin` and `end`, retiring the interval in `finally` without replacing
an original failure. Validate the bounded detached receipt against the expected
operation, fault, phase, and next generation. Match the actual input allocation
through the region read to the completed helper or owner free, before return.
Distinguish real input refusals (-1) from shim failures (-2), post-read pending
identity, and actual native OOM reporting or silent lookup failure. Check that
null completion owns no buffer and an open zero-length slice never enters JNI.

For real COPY OUT, match the actual positive blocking provider row and length
through conversion to exactly one completed provider `freemem` before return,
including silent row-array allocation failure and pending after the real store.
Require separate genuine EOF and idle refusal receipts with no owned row, and
observe the actual reporter operation and `ConnCopy.class` marker on refusal,
including silent lookup failure. Assert the exact residual CALL_FAILED or
original throwable, terminal results, and independent healthy recovery alongside
the receipts. Reject wrong, missing, duplicated, late, or stale detached
receipts without simulating provider results. Qualification with the frozen
templates in a disposable binding admits only this test support; it does not
replace or pass any of the parent's seven permanent cases.

#### JDBC-PQ-12-ESCAPE

Files: `src/main/c/sjni_escape.c`, `src/main/java/org/stuntgres/pq/ConnEscape.java`
(replaces the stub), `src/test/java/org/stuntgres/pq/ConnEscapeTest.java`. Design
sections: 5.1 rows 28 to 30, 5.7, 9.5.

Failure-contract step: required quote conversion is checked before decode; escaped
buffers are freemem'd even when conversion fails. Encoding -2 shim failure is observed
before library -1/0. Add ConnEscapeTest quote conversion/cleanup, encoding domains
and recovery; keep all six exact quotes/Unicode/NUL/encoding/closed cases. This family
remains runnable before ConnExec; tests use no statement.

##### ESCAPE ownership proof (JDBC-PQ-00-ESCAPE-OWNERSHIP-FIXTURE)

After the fixture is reviewed, integrated and published, the nested probe in
`ConnEscapeTest` uses `EscapeFaultFixture.run` on the actual class lease. It builds
the private child link from the actual ESCAPE and utility translation units and
generated declarations. It uses the unchanged `LoaderProbe.runWithFaultAgent`,
ordinary `NativeLoader`, and admitted libpq 18.6 (`PQ`, `180006`) in Oracle and
Server mode. The probe calls `EscapeFaultFixture.readLease` to unlink the private
lease file before loading. No shipping hook or alternate provider is admitted.

On the probe's platform thread, `begin` and `end` bracket one actual quote or
encoding invocation; retire in `finally` without replacing an original failure.
Use `validate` against the expected typed order and next generation. For each
quote, the provider receives the live input copy, whose exact C free completes
before conversion; the exact provider output goes to one completed `PQfreemem`
before native return, including silent conversion NULL and pending store faults.
A pending input copy exception keeps its identity and retires that same copy
through the helper without provider dispatch. Real encoding returns `0`/`-1`
with matching input retirement; a refused encoding-name allocation exercises
actual shim reporting and `-2`, without provider dispatch or a fictitious free.
Keep genuine provider NULL, entry pending and native zero-handle defenses
distinct. After each injected failure independently succeed on the same live
connection, unarmed. No addresses, provider payloads or credentials enter the
receipt. Fixture qualification from the frozen source blocks is not the owning
test, runtime or gates of this part.

Step. Write `sjni_escape.c` as in 5.7 and `ConnEscape.java` as in 9.5.

Tests to write first (`ConnEscapeTest`, `@DatabaseTest`; Java source notation):
- `literal`: `escapeLiteral("it's a \\ test")` equals `" E'it''s a \\\\ test'"`;
  `escapeLiteral("")` equals `"''"`; `escapeLiteral("plain")` equals `"'plain'"`;
  `escapeLiteral("😀")` equals `"'😀'"`.
- `identifier`: `escapeIdentifier("a\"b")` equals `"\"a\"\"b\""`;
  `escapeIdentifier("Mixed Case")` equals `"\"Mixed Case\""`.
- `nul`: `escapeLiteral("a\0b")` throws kind 6 `the text contains a NUL character`;
  `escapeIdentifier("a\0b")` throws kind 6 `the identifier contains a NUL character`.
- `clientEncoding`: `clientEncoding()` is `UTF8`; after `setClientEncoding("LATIN1")` it
  is `LATIN1`; after `setClientEncoding("UTF8")` it is `UTF8` again.
- `unknownEncoding`: `setClientEncoding("NOPE")` throws kind 8; the message starts with
  `setting the client encoding failed: ` and contains `NOPE`; `clientEncoding()` is
  still `UTF8` and the connection has status OK.
- `closedConnection`: the four methods after `close()` throw kind 5.

Run in oracle and server mode. (`ConnExec` may still be a stub when this part runs: the
tests use no statement.)

#### JDBC-PQ-13-CLEANER

Files: `src/main/java/org/stuntgres/pq/HandleRelease.java` (replaces the stub),
`src/test/java/org/stuntgres/pq/HandleReleaseTest.java`,
`src/test/java/org/stuntgres/pq/ExitProbe.java`. Design sections: 9.1 (Handles,
Reachability), 9.6.

Step. Replace the stub with the file of 9.6.

Tests to write first (`HandleReleaseTest`, `@DatabaseTest`; `alive(pids)` is `SELECT
count(*) FROM pg_stat_activity WHERE pid IN (<pids>)` on a second connection `watcher`):
- `aForgottenConnectionIsFinished`: a helper method opens a connection, returns its
  `backendPid()` and drops the reference; `alive(pid)` is `1` right after; then
  `Waits.until(20000, "the cleaner", () -> { System.gc(); return
  alive(pid).equals("0"); })`.
- `aCallInProgressKeepsItsConnection`: a thread runs
  `PqConnection.connect(db.conninfo()).exec("SELECT pg_sleep(1.5), 'finished'")` without
  keeping the connection in a variable; the test thread calls `Waits.until(20000, "the
  statement", () -> { System.gc(); return done.get(); })`; the result is TUPLES_OK.
- `closeThenCollect`: close a connection explicitly and drop the reference; then run the
  wait of `aForgottenConnectionIsFinished` for another, forgotten connection. It passes:
  the cleaner runs for both objects and the closed handle is not freed again.
- `releaseActionRunsOnce` (no database needed, but in this class): a counter-incrementing
  `Runnable` registered with `HandleRelease.register(new Object(), action)`: running the
  returned runnable three times leaves the counter at 1.
- `jvmExitWithOpenConnections`: run `ExitProbe` in a child JVM (seam properties passed
  on) with the arguments `db.conninfo()` and `return`, then again with `exit`.
  `ExitProbe` opens three connections, prints `pids <a> <b> <c>`, starts a transaction
  that creates a table on the first, blocks a daemon thread in `SELECT pg_sleep(300)` on
  the third, waits (spinning on a query of `pg_stat_activity`) until that statement is
  active, registers a shutdown hook that prints `hook ran`, prints `ending by <how>` and
  returns from `main` or calls `System.exit(0)`. Expected: exit code 0; the output lines
  after the first are `ending by <how>` and `hook ran`; `Waits.until(10000, ...)` sees
  `alive(a, b)` reach `0`; `SELECT count(*) FROM pg_class WHERE relname = 'left_open'`
  is `0`. Do not assert anything about session `c` (PostgreSQL keeps it until the sleep
  ends); end it with `SELECT pg_terminate_backend(c)`.

Run in oracle and server mode.

#### JDBC-PQ-14A-CLUSTER

Files: `src/main/c/sjni_cluster.c`, `src/main/java/org/stuntgres/pq/PqCluster.java`,
`src/test/c/fake_cluster.c`, `src/test/java/org/stuntgres/pq/PqClusterTest.java`,
`src/test/java/org/stuntgres/pq/ClusterProbe.java`. Design sections: 5.1 rows 31 and
32, 5.8, 9.7, 10.9.

Failure-contract step: version is required; drop observes PqCluster.class before
null success/library-error decode. Add PqClusterTest pre-call host/port copy and
failed-error conversion faults versus success, with cleanup and exact ordinary error.
Preserve both original unit cases/exact probe output/unsupported text and the two
strong SPQXversion/SPQXclusterDrop symbols. fake_cluster.c is unchanged and is only the
existing extension unit seam, never a stand-in database implementation.

Step. Write `sjni_cluster.c` as in 5.8, `PqCluster.java` as in 9.7 and
`fake_cluster.c` as in 10.9. `tools/build_test_natives.sh` picks the new C file up by
itself. Its shared `target/test-native/full/libspq.so` retains the original two-strong-
symbol `nm` acceptance; shared outputs are symbol evidence only, not callable version
fixtures. Do not load their generic libVersion bodies or rewrite those shared bytes.

`ClusterProbe` (main class): prints `version=<PqCluster.version()>` or `version failed
kind=<kind> message=<message>`; then for each argument calls `PqCluster.drop(argument,
"5432")` and prints `dropped <argument>` or `drop failed kind=<kind> message=<message>`.

Tests to write first (`PqClusterTest`, `@UnitTest`; child JVMs with the test seam: shim
`N/full/libstuntgres_jni.so`, library as named). `N` is a fresh absolute owned temporary
root prepared inside the already-owned `PqClusterTest.java`, with `full/` and `noopt/`
directories. Both original `ChildJvm` cases below and all permanent fault children use
these typed targets, not the shared `target/test-native` libraries. No new permanent
source, resource, helper, framework or loader API is authorized.

Let `B` be the absolute `bindings/jdbc` directory, `J` the current child's `java.home`,
`V` either `full` or `noopt`, and `CC` the nonempty `CC` environment value or `cc`.
Copy the existing `B/src/test/resources/org/stuntgres/pq/loader-version-fixture.c`
resource bytes verbatim into `N`, retaining its comment and literal return value;
never generate a Java-escaped C text block. For each variant use three separate
compiler processes and actual object files, never one compilation whose rename
options reach multiple inputs. Each compilation uses `CC -std=c11 -Wall -Wextra
-Werror -fPIC -fvisibility=hidden` and `-I<B>/src/main/c -I<J>/include
-I<J>/include/linux`, with paths substituted as individual arguments:

1. Compile unchanged `B/src/test/c/fakepq.c` with `-DFAKE_PREFIX=SPQ` and
   `-DSPQlibVersion=SPQresolutionOnlyLibVersion`, adding `-DFAKE_OPTIONAL` only for
   `full`, then `-c SOURCE -o N/V/fakepq.o`. The rename reaches only this generic TU;
   its weak `SPQresolutionOnlyLibVersion` and all other generic bodies are never
   called. Do not add `FAKE_BROKEN` or `FAKE_OTHER`.
2. Compile the copied unchanged typed-version resource with `-c SOURCE -o
   N/V/loader-version-fixture.o`, without the `SPQlibVersion` rename or any generic
   prefix/optional flags. It alone supplies strong default-visible
   `int SPQlibVersion(void)`, returning literal **0** in both variants. This is a test
   fixture value, never actual libspq/runtime version provenance; no incompatible
   companion declaration is authorized.
3. Compile the exact unchanged `B/src/test/c/fake_cluster.c` with `-DFAKE_PREFIX=SPQ`,
   adding `-DFAKE_OPTIONAL` only for `full`, then `-c SOURCE -o N/V/fake_cluster.o`.
   Only this TU supplies full's strong default-visible
   `const char *SPQXversion(void)` and
   `int SPQXclusterDrop(const char *, const char *, char *, int)` bodies; noopt defines
   neither extension. No version rename is applied to this TU.

Link those actual three objects with `CC -shared -Wl,--no-undefined N/V/fakepq.o
N/V/loader-version-fixture.o N/V/fake_cluster.o -o N/V/libspq.so`. No inline shared-
source patch, generic-function invocation, wrong-body `dlsym` fallback or replacement
typed implementation is permitted. Completed `LoaderProbe.prepareFixtures()` remains
loader-only, unchanged and insufficient for cluster behavior; reuse only its compiler
pattern, existing resource bytes and authorized fault API, not prior source/evidence.

Copy the actual built `B/target/native/libstuntgres_jni.so` into
`N/full/libstuntgres_jni.so`, never a substitute shim. Both ordinary and fault
children use `-Dstuntgres.test.native.shim=N/full/libstuntgres_jni.so`,
`-Dstuntgres.test.native.library=N/V/libspq.so` and
`-Dstuntgres.test.native.prefix=SPQ`. Only `NativeLoader` calls `System.load`;
`PqLibrary` retains typed publication and the existing declaring-Class,
`checkedRequired` and `checkedNullable` observer domains. Ordinary probes remain
agent-free; fault probes use existing `LoaderProbe.runWithFaultAgent`,
`armFault`/`disarmFault`, current JDK/classpath, `-Xcheck:jni` and unchanged deadlines/API.

Preparation failure cleans partial owned output. Keep `N` and all required objects,
libraries and the actual shim alive until every ordinary/fault child has finished
and been reaped, including failed/timed-out children. Bound compiler/linker processes
to 120 seconds and retain the existing 60-second fault-child bound. On every exit
remove only owned temporary resources, suppress cleanup failures onto the primary
failure and preserve interrupt status. Never delete shared outputs, caches, foreign
files or previous evidence. Deleting fixture files afterward neither unloads nor
declares freed any process-resident target/loader resource.

After the five owning sources exist, CLUSTER's normal proof must independently
observe a direct typed `int SPQlibVersion(void)` call and a `dlsym` call through
`int (*)(void)` for both full/noopt, each expecting fixture **0**. Retain actual
compile/link argv, unchanged source/resource hashes, separate-object linkage and
`nm -D --defined-only`/`readelf -Ws` definition evidence for objects and final
libraries: the strong typed version comes from the companion, the renamed weak
generic body is never invoked, full's strong typed extensions come solely from
`fake_cluster.o`, and noopt exports neither extension. A zero result, successful
load, symbol name, header or old loader pass alone is insufficient ABI provenance.
This admission correction executes or claims no future runtime/native proof; all
original output, permanent fault/ownership/recovery and JDK17/21 gates remain.

The two original cases retain exit status 0 and exact whole captured output,
including terminal LF; passing JUnit runs do not print the captured child output:
- `versionAndDropAgainstTheStandIn`: library `N/full/libspq.so`, arguments `c1 busy`:
  output `version=0.0.0-fake\ndropped c1\ndrop failed kind=8 message=dropping the
  cluster failed: cluster "busy" (port 5432) has open connections\n`.
- `aLibraryWithoutTheExtensions`: library `N/noopt/libspq.so`, argument `c1`: output
  `version failed kind=10 message=the loaded library does not provide SPQXversion\ndrop
  failed kind=10 message=the loaded library does not provide SPQXclusterDrop\n`.

Run in unit mode. Against libspq the two methods are exercised by TEST-02.

#### JDBC-TEST-02-NATIVE

Files: `tools/mode_native.sh`, `src/test/java/org/stuntgres/testing/NativeBackend.java`,
`src/test/java/org/stuntgres/testing/NativeModeTest.java`. Design sections: 10.8, 10.2.
Needs `build/libspq/lib/libspq.so` (`make libspq` in the repository root).

Step. Write the two files as in 10.8. They were not run by the design: if one of them
does not work as written against the real libspq, fix it within these files and say so
in the commit body; a fault outside them is a stop condition.

Tests to write first (`NativeModeTest`, `@DatabaseTest @NativeOnly`):
- `nativeModeLoadsLibspq`: after `NativeLoader.ensureLoaded()`: `PqLibrary.prefix()` is
  `SPQ`; all ten features are present; `PqCluster.version()` is `0.1.0`.
- `theClassHasItsOwnCluster`: `db.host()` matches `c\d{5}`, `db.port()` is 5432,
  `db.name()` is `test`; `PqConnection.connect(db.conninfo())` has status OK and
  `parameterStatus("server_encoding")` is `UTF8`.
- `clustersShareNothing`: create a table through a connection to `db`; a connection to
  another cluster (the conninfo of `db` with `host` replaced by `db.host() + "x"`) does
  not see it (`SELECT count(*) FROM pg_class WHERE relname = ...` is `0`); close that
  connection and `PqCluster.drop(db.host() + "x", "5432")` succeeds.
- `dropFailsWhileConnected`: with a connection to the other cluster open,
  `PqCluster.drop` throws kind 8 whose message starts with `dropping the cluster failed:
  `; after closing the connection it succeeds; a second drop succeeds too (CABI 3.2: a
  cluster that never existed counts as dropped).

Acceptance commands: `make libspq` in the repository root, then `make -C bindings/jdbc
check MODE=native` passes and prints the summary line; `MODE=unit`, `reference`,
`oracle`, `server` still pass (the class is not selected there). Without the library the
run ends with `run_mode: cannot start native mode: <root>/build/libspq/lib/libspq.so does
not exist; build it with 'make libspq' in the repository root`.

After this part every `@DatabaseTest` class of the suite that is not gated runs in
native mode too. A test that passes in oracle mode and fails in native mode without a
fault of the binding is a libspq or engine gap: report it (R8); do not change the test.

#### JDBC-PQ-14B-EXT

Files: `src/main/c/sjni_ext.c`, `src/main/java/org/stuntgres/pq/PqExt.java`,
`src/test/java/org/stuntgres/pq/PqExtTest.java`. Design sections: 5.1 rows 33 to 35,
5.8, 9.7.

Failure-contract step: reset/restore private ints distinguish library 1/0 from shim
-1; dump Object distinguishes library-failure null from PqExt.class failure. Add
PqExtTest tri-state/domain and dump conversion faults, binary input cleanup and
subsequent recovery, retaining original library diagnostics. Keep four native cases
and oracle/server one-run/four-skipped outcomes. Real native-family execution belongs
to this future owner, not the repair's representative candidate proof.

Step. Write the complete templates as in 5.8 and 9.7. Feature and live handle checks
precede the Java null check; null never enters `restore0`, acquires a native copy
or calls the provider. The nonnull empty and binary paths in 5.8 are unchanged.
Run null-input assertions only with the corrected template, never with an older
candidate. Design qualification does not replace the owning runtime checks.

Tests to write first (`PqExtTest`, `@DatabaseTest`):
- `withoutTheExtensions` (`@Modes({Mode.ORACLE, Mode.SERVER})`): `PqExt.reset(conn)`,
  `PqExt.dump(conn)` and `PqExt.restore(conn, new byte[0])` each throw kind 10 with the
  messages `the loaded library does not provide PQXreset`, `... PQXdump`, `...
  PQXrestore`. Passing null to restore gives the same exact kind 10 and message.
- `resetRemovesData` (`@Modes(Mode.NATIVE)`): create a table and a row; `PqExt.reset`;
  `SELECT count(*) FROM pg_class WHERE relname = '<table>'` is `0`; the connection is
  still usable.
- `dumpAndRestore` (`@Modes(Mode.NATIVE)`): create table `d (a int4)` with rows 1 and 2;
  `byte[] dump = PqExt.dump(conn)` is not empty. On that same live EXT-capable
  connection, `PqExt.restore(conn, null)` throws kind 6 with `the dump is null`;
  `SELECT sum(a) FROM d` still gives `3`. Then `DROP TABLE d`, restore the saved
  nonnull dump and require `SELECT sum(a) FROM d` to give `3` again.
- `restoreOfGarbageFails` (`@Modes(Mode.NATIVE)`): `PqExt.restore(conn, utf8("not a
  dump"))` throws kind 8 whose message starts with `restoring the database failed: `;
  the connection stays usable.
- `closedConnection` (`@Modes(Mode.NATIVE)`): the three methods on a closed connection
  throw kind 5. Restore with either an empty array or null gives the exact
  `the connection is closed` message.

Acceptance commands: `MODE=native TEST=PqExtTest` passes; `MODE=oracle TEST=PqExtTest`
and `MODE=server TEST=PqExtTest` pass with the native-only cases skipped.

##### EXT ownership proof (JDBC-PQ-00-EXT-OWNERSHIP-FIXTURE)

`ExtFaultFixture.java` and `ext-fault-fixture.c` are the private EXT companion,
not the EXT implementation. Build the original `sjni_ext.c` and `sjni_util.c`
as separate objects with the companion's source-local controls; include only
the ordinary same-link loader and support needed by the probe. The child uses
`LoaderProbe.runWithFaultAgent`, `NativeLoader` and the actual absolute worktree
libspq admitted as `SPQ` by Native Harness. No provider or production hook is
replaced. Only the child consumes the private one-shot lease; close its last
connection and drop its own cluster before exit.

Each receipt is for one JNI entry on the current platform thread and a borrowed
live connection. Pair the actual provider result with the raw shim exit, not
just the exception caught by Java. A real dump refusal has null/zero outputs
and no conversion or retirement. A success, including a pristine zero-length
dump, has a live buffer and exactly one completed `SPQfreemem` on that pointer.
Check completion after empty/nonempty materialization, silent `NewByteArray`,
and the genuine `SetByteArrayRegion:after` fault. On the last path the actual
JNI array local is created, written and deleted before the provider buffer is
freed. The shim failure token is the exact incoming declaring-class reference,
not the provider's null. Preserve the original busy diagnostic separately.

On restore, capture all real copy bytes under a fixed bound, including embedded
zero and high bytes. Check the delivered length, matching acquired pointer and
one completed caller free after genuine provider `1` and `0`, separately from
the real refusal diagnostic. A completed `GetByteArrayRegion:after` fault frees
that same copy in the helper and never calls `SPQXrestore`; the selected allocation
denial and separately silent reporter lookup also never dispatch or free an
unacquired copy. Restore's empty input still owns a one-byte terminator allocation
and passes length zero. Reset success/refusal and pending entry distinguish
native `1`, `0` and `-1`. Check pending throwable identity, including a prebuilt
`CALL_FAILED`, exact residual fallback, and an independent healthy operation
after every fault. Use `ExceptionOccurred` only to observe pending without
triggering the agent's entry check; immediately delete its temporary local.
Receipts contain symbolic identities, not addresses. Validate the complete
ordered receipt and reject mutations; no cleanup sweep can turn a leak into proof.

Qualify the companion separately with the exact 5.8/9.7 templates in an owned
disposable native-mode binding on JDK 17 and 21. Record actual retirement and
non-dispatch, raw outcomes and independent state/error assertions, and
`-Xcheck:jni` output without suppressing the Go-runtime signal diagnostics
(section 2.1). This evidence does not implement or accept the parent's three
files or replace any of its four native cases or Oracle/Server skip checks.


## 12. Experiments behind this design

All experiments ran on 2026-11-11 on the tree at commit `0c704a82ce`. Commands and
output are in `.cswd/tmp/JDBC-DESIGN-NATIVE/log.txt`; the sources are next to it:
`gate/` (experiment 1), `slice/bindings/jdbc` (the scratch tree: the build files, the
shim, `org.stuntgres.pq` and the harness of this document, with the observing tests
`SliceObserveTest`, `TextObserveTest`, `CleanerObserveTest`, `ExtraObserveTest`,
`ReferenceObserveTest`), `exp2/`, `exp4.sh`, `exp5/`, `exp10.sh`, `exp-tests/`, and the
observed values in `exp9-observed-<mode>-jdk<n>.txt`. `slice-sources.tgz` is the scratch
tree as an archive. The scratch code is a check of this document, not a starting point:
parts write their files from the sections named in 11.3.

| # | Question | Observation | Consequence |
|---|---|---|---|
| 1 | Do a Go c-shared library and HotSpot coexist? | 86 runs of 60 s on JDK 17.0.13 and 21.0.6 with two libraries: millions of signal-based exceptions, every collector, thread dumps, JFR, `-Xcheck:jni`, `-Xrs`, three kinds of exit, with and without blocked signals: all correct. | Section 2. No remedy needed. |
| 2 | Does the `dlopen`/`dlsym` design work from JNI? | Yes, with `RTLD_NOW` and `RTLD_LOCAL`; missing optional symbols become flags, missing required ones are named; nothing is mapped before the first connect; a second class loader needs its own shim file and shares the target; a second copy of the target is refused. Extraction of a 94.7 MB library: 0.43 s once, 0.06 s afterwards. | 4.2, 8. |
| 3 | Can libpq 18 of the pinned image be loaded in the JVM without touching the system? | Yes: open `liblber-2.5.so.0`, `libldap-2.5.so.0`, then `libpq.so.5.18` by absolute path. | 10.4; dependencies in the load method. |
| 4 | Container life cycle as the harness drives it. | Start to verified about 0.9 s; removed after a pass, a failure, SIGINT and SIGTERM; a killed run is swept by the next; pgjdbc connects. | 10.1, 10.3. |
| 5 | `cmd/stuntgres` the same way; isolation cost. | 3 ms and 3 MB per served database; rolling pool of 64: 5.2 ms per test class; PostgreSQL: 16.5 ms per class for create and drop; pgjdbc and libpq both connect to the server; no engine gap. | 10.3, 10.5. |
| 6 | One JNI call per value or one copy? | Copy 0.56 to 0.58 ms against 3.9 to 5.1 ms for 100,000 values. | Section 6. |
| 7 | Text. | Non-BMP text round-trips in parameters, statement text and column names; an unpaired surrogate becomes `?` (pgjdbc too); NUL in a statement: pgjdbc gets the server error `08P01` (`insufficient data left in message`), this layer raises BAD_ARGUMENT; NUL in a parameter: pgjdbc gets `22021`, reproducible here only in binary format; 10 MiB values both ways; empty string and NULL are distinct everywhere; non-UTF-8 bytes decode to U+FFFD. | 5.5, 9.1, 9.3. For JDBC-DESIGN-CORE and -TYPES: the two pgjdbc answers to NUL characters are recorded in log.txt (experiment 9, reference observations). |
| 8 | Offline Maven build. | Clean build and all modes with `mvn -o` on both JDKs with the pinned plugins; `-q` hides compiler warnings; the host's `mvn` pins its own JDK; selection by `TEST=` and by tag both apply; `make jar` works. | Section 3. |
| 9 | Validation slice. | The scratch pq classes connect, read every result of a statement string, run parameterized and prepared statements, read error fields, drain notices, cancel `pg_sleep` from a second thread, receive notifications, copy in and out, in oracle and server mode under `-Xcheck:jni` on both JDKs with identical observations (except the server's version and the fields `F`, `L`, `R`); the same statements ran through pgjdbc in reference mode. | 11.3 literals. |
| 10 | Notices while the session starts. | `PQconnectdb` prints them to `stderr`; `connectStart` + receiver + `connectPoll` queues them; pgjdbc reports them as connection warnings. | 5.2, 7.2. Open point for libspq. |
| 11 | Forgotten connections; JVM exit. | The cleaner finishes a forgotten connection within milliseconds of a collection; a call in progress keeps its connection; exit with open connections is clean. | 9.1, 9.6. |

Findings that changed the design (also listed in 1.1): connect through
`connectStart`/`connectPoll` with the receiver installed first, and never poll a
descriptor that is not ready; parameter formats; the JDK property of the pom; warn-level
Maven output instead of `-q`; the extra exception kinds; the split of the stand-in
library into weak defaults and per-part overrides.

Not measured: anything that needs libspq (native mode, `PqExt`, `PqCluster` against the
real library, the cost of a cluster per test class, startup notices of libspq); JDK 24
and later (restricted native access); `aarch64`; musl; a result beyond 2 GiB; virtual
threads.

Open points reported with this design:

1. **libspq: notices during session start go to `stderr`** (7.2). The binding cannot
   install a receiver before `SPQconnectStart` has completed the connection.
2. **No SQLSTATE for a failed connection attempt** (9.3): the library gives only text.
   JDBC-DESIGN-CORE needs a rule for the SQLSTATE of `CONNECT_FAILED`.
3. **NUL characters** (experiment 7): pgjdbc's observable answers (`08P01` for a
   statement, `22021` for a parameter) are server errors that this layer can reproduce
   only for parameters, in binary format. JDBC-DESIGN-TYPES and -CORE decide what the
   driver reports.
