import java.io.File;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Timestamp;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Properties;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.regex.Pattern;
import org.stuntgres.Stuntgres;
import org.stuntgres.pq.PqLibrary;

/**
 * Smoke test of the JDBC jar on its own (JDBC-FEATURES 13.4): {@code make jdbc-check}
 * runs it in source-file mode with {@code build/jdbc/stuntgres-jdbc-<version>.jar} as
 * the only class path entry, without the binding's class directory or test harness.
 *
 * <p>In order: loading {@link org.stuntgres.Driver} maps no native library, a connection
 * through {@link DriverManager} answers a typed prepared statement and commits and rolls
 * back with autocommit off, the two native files are mapped from the extraction
 * directory, two threads with a connection each run 200 statements, and a second class
 * loader over the same jar loads its own copy of the driver and connects. The clusters
 * are dropped and {@code jar smoke: ok} is printed; any failure prints its stack trace
 * and exits 1.
 */
public final class JarSmoke {
    private static final String MAPS = "/proc/self/maps";
    private static final String SHIM_NAME = "libstuntgres_jni.so";
    private static final String LIBRARY_NAME = "libspq.so";
    private static final String TYPED_QUERY =
            "SELECT CAST(? AS int4) AS n, CAST(? AS text) AS t, CAST(? AS timestamp) AS ts";
    private static final String ONE_INT = "SELECT CAST(? AS int4)";
    private static final int THREADS = 2;
    private static final int THREAD_STATEMENTS = 200;
    private static final long THREAD_TIMEOUT_SECONDS = 120;
    private static final Pattern EXTRACTION_DIRECTORY = Pattern.compile("[0-9a-f]{32}");

    private JarSmoke() {
    }

    /**
     * Runs the smoke test.
     *
     * @param arguments ignored
     */
    public static void main(String[] arguments) {
        try {
            run();
        } catch (Throwable failure) {
            failure.printStackTrace();
            System.exit(1);
        }
        System.out.println("jar smoke: ok");
    }

    private static void run() throws Exception {
        Class.forName("org.stuntgres.Driver");
        require(!maps().contains(SHIM_NAME) && !maps().contains(LIBRARY_NAME),
                "loading org.stuntgres.Driver mapped a native library");

        String cluster = uniqueClusterName();
        String url = "jdbc:stuntgres://" + cluster + ":5432/postgres";
        try {
            connectAndQuery(url);
            extractionDirectory();
            twoThreads(url);
            secondClassLoader(url);
        } finally {
            Stuntgres.dropCluster(cluster);
        }
    }

    private static String uniqueClusterName() {
        long process = ProcessHandle.current().pid();
        String suffix = Long.toHexString(System.nanoTime()).toLowerCase(Locale.ROOT);
        return "jar-smoke-" + process + "-" + suffix.substring(suffix.length() - 8);
    }

    /** One connection: a typed prepared statement, then commit and rollback. */
    private static void connectAndQuery(String url) throws SQLException {
        try (Connection connection = DriverManager.getConnection(url)) {
            try (Statement statement = connection.createStatement()) {
                statement.executeUpdate("CREATE TABLE jar_smoke (n int4)");
            }
            Timestamp when = Timestamp.valueOf("2024-01-02 03:04:05");
            try (PreparedStatement query = connection.prepareStatement(TYPED_QUERY)) {
                query.setInt(1, 42);
                query.setString(2, "smoke");
                query.setTimestamp(3, when);
                try (ResultSet rows = query.executeQuery()) {
                    require(rows.next(), "the typed query returned no row");
                    require(rows.getInt(1) == 42, "int result: " + rows.getInt(1));
                    require("smoke".equals(rows.getString(2)),
                            "text result: " + rows.getString(2));
                    require(when.equals(rows.getTimestamp(3)),
                            "timestamp result: " + rows.getTimestamp(3));
                    require(!rows.next(), "the typed query returned a second row");
                }
            }
            connection.setAutoCommit(false);
            insert(connection, 1);
            connection.commit();
            insert(connection, 2);
            connection.rollback();
            connection.setAutoCommit(true);
            try (Statement statement = connection.createStatement();
                    ResultSet rows = statement.executeQuery("SELECT count(*) FROM jar_smoke")) {
                require(rows.next(), "the count query returned no row");
                int count = rows.getInt(1);
                require(count == 1, "after commit and rollback the table holds " + count
                        + " rows instead of 1");
            }
        }
    }

    private static void insert(Connection connection, int value) throws SQLException {
        try (PreparedStatement insert =
                connection.prepareStatement("INSERT INTO jar_smoke VALUES (?)")) {
            insert.setInt(1, value);
            insert.executeUpdate();
        }
    }

    /**
     * Both native files are mapped, and only from one extraction directory: the content
     * directory of the jar's {@code natives.sha256} (JDBC-NATIVE 8.3).
     */
    private static void extractionDirectory() throws Exception {
        require(System.getProperty("stuntgres.native.dir") == null,
                "stuntgres.native.dir is set; the smoke test needs the extraction of the jar");
        Path library = Path.of(PqLibrary.path()).toAbsolutePath();
        require(LIBRARY_NAME.equals(library.getFileName().toString()),
                "the loaded target library is not " + LIBRARY_NAME + ": " + library);
        Path directory = library.getParent();
        Path shim = directory.resolve(SHIM_NAME);
        require(EXTRACTION_DIRECTORY.matcher(directory.getFileName().toString()).matches(),
                "the native files are not in an extraction directory: " + directory);
        require(Files.isRegularFile(library) && Files.isRegularFile(shim),
                "the extraction directory does not hold both native files: " + directory);

        Set<String> libraries = mappedPaths(LIBRARY_NAME);
        Set<String> shims = mappedPaths(SHIM_NAME);
        require(libraries.equals(Set.of(library.toString())),
                LIBRARY_NAME + " is mapped from " + libraries);
        require(shims.equals(Set.of(shim.toString())),
                SHIM_NAME + " is mapped from " + shims);
    }

    /** Two threads, each with its own connection, 200 statements. */
    private static void twoThreads(String url) throws Exception {
        ExecutorService pool = Executors.newFixedThreadPool(THREADS, runnable -> {
            Thread thread = new Thread(runnable, "jar-smoke");
            thread.setDaemon(true);
            return thread;
        });
        try {
            List<Future<?>> results = new ArrayList<>();
            for (int thread = 1; thread <= THREADS; thread++) {
                int seed = thread;
                results.add(pool.submit(() -> {
                    runStatements(url, seed);
                    return null;
                }));
            }
            for (Future<?> result : results) {
                result.get(THREAD_TIMEOUT_SECONDS, TimeUnit.SECONDS);
            }
        } finally {
            pool.shutdownNow();
        }
    }

    private static void runStatements(String url, int seed) throws SQLException {
        try (Connection connection = DriverManager.getConnection(url);
                PreparedStatement query = connection.prepareStatement(ONE_INT)) {
            for (int i = 0; i < THREAD_STATEMENTS; i++) {
                int value = seed * 1000 + i;
                query.setInt(1, value);
                try (ResultSet rows = query.executeQuery()) {
                    require(rows.next(), "thread " + seed + " got no row for " + value);
                    int actual = rows.getInt(1);
                    require(actual == value,
                            "thread " + seed + " got " + actual + " for " + value);
                }
            }
        }
    }

    /** A second class loader over the same jar loads its own driver and connects. */
    private static void secondClassLoader(String url) throws Exception {
        URL jar = jarUrl();
        ClassLoader platform = ClassLoader.getPlatformClassLoader();
        try (URLClassLoader loader = new URLClassLoader(new URL[] {jar}, platform)) {
            Class<?> driverClass = Class.forName("org.stuntgres.Driver", true, loader);
            require(driverClass.getClassLoader() == loader,
                    "the second class loader did not load its own driver: "
                            + driverClass.getClassLoader());
            java.sql.Driver driver =
                    (java.sql.Driver) driverClass.getDeclaredConstructor().newInstance();
            try (Connection connection = driver.connect(url, new Properties())) {
                require(connection != null, "the second loader's driver refused " + url);
                try (PreparedStatement query = connection.prepareStatement(ONE_INT)) {
                    query.setInt(1, 7);
                    try (ResultSet rows = query.executeQuery()) {
                        require(rows.next() && rows.getInt(1) == 7,
                                "the second loader's query failed");
                    }
                }
            }
        }
    }

    private static URL jarUrl() throws Exception {
        String classPath = System.getProperty("java.class.path", "");
        for (String entry : classPath.split(Pattern.quote(File.pathSeparator))) {
            if (entry.endsWith(".jar")) {
                return Path.of(entry).toAbsolutePath().toUri().toURL();
            }
        }
        throw new IllegalStateException("no jar on the class path: " + classPath);
    }

    private static String maps() throws Exception {
        return Files.readString(Path.of(MAPS), StandardCharsets.UTF_8);
    }

    /** The distinct file names of the mapped file with the given name. */
    private static Set<String> mappedPaths(String name) throws Exception {
        Set<String> paths = new LinkedHashSet<>();
        for (String line : maps().lines().toList()) {
            int space = line.lastIndexOf(' ');
            if (space < 0) {
                continue;
            }
            String path = line.substring(space + 1);
            if (path.equals(name) || path.endsWith("/" + name)) {
                paths.add(path);
            }
        }
        return paths;
    }

    private static void require(boolean condition, String message) {
        if (!condition) {
            throw new IllegalStateException(message);
        }
    }
}