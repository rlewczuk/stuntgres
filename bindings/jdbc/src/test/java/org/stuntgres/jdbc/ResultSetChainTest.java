package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.lang.reflect.Modifier;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGResultSetMetaData;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ResultSetChainTest {
    private static final int ACCESS = Modifier.PUBLIC | Modifier.PROTECTED | Modifier.PRIVATE;
    private static final Pattern REJECTED_METHOD = Pattern.compile(
            "(?:@Override\\s+)?public\\s+(?:<\\s*T\\s*>\\s*)?[\\w.]+(?:\\s*\\[\\s*])?\\s+"
                    + "(?<name>\\w+)\\s*\\((?<parameters>[^(){}]*)\\)"
                    + "\\s*throws\\s+SQLException\\s*\\{\\s*throw\\s+Errors\\s*\\.\\s*notImplemented\\s*\\("
                    + "\\s*(?<owner>\\w+)\\s*\\.\\s*class\\s*,\\s*\"(?<text>[^\"]*)\"\\s*\\)\\s*;\\s*}");

    @Test
    void bodiesReject() throws IOException {
        Map<Class<?>, Integer> rejected = Map.of(PgConnection.class, 4, PgStatement.class, 2,
                PgPreparedStatement.class, 16, PgCallableStatement.class, 96,
                PgResultSet.class, 57, PgDatabaseMetaData.class, 5);
        for (Map.Entry<Class<?>, Integer> entry : rejected.entrySet()) {
            assertBodies(entry.getKey(), entry.getValue());
        }
    }

    @Test
    void chainOrder() throws NoSuchMethodException {
        Class<?>[] result = {StmtCore.class, PgConnection.class, ResultData.class,
                int.class, int.class, int.class, int.class, int.class};
        assertLeaf(PgResultSet.class, RsFeatures.class, result, ResultSet.class);
        assertAbstract(RsFeatures.class);
        assertPackageConstructor(RsFeatures.class, result);

        List<String> features = new ArrayList<>();
        Class<?> parent = RsFeatures.class.getSuperclass();
        while (parent != null && parent != RsReadOnlyUpdates.class) {
            features.add(parent.getName());
            parent = parent.getSuperclass();
        }
        assertEquals(RsReadOnlyUpdates.class, parent, "RsFeatures must extend the CORE chain");
        if (!features.isEmpty()) {
            assertEquals(List.of("RsUpdInsert", "RsUpdRows", "RsUpdValues", "RsUpdatable",
                    "RsRefCursor", "RsXml", "RsLobs").stream()
                    .map(name -> "org.stuntgres.jdbc." + name).toList(), features);
        }

        assertRoot(RsCore.class, result, ResultSet.class);
        assertStubs(RsCore.class, result, RsScroll.class, RsColumns.class,
                RsTextGetters.class, RsNumberGetters.class, RsDateTimeGetters.class,
                RsObjectGetters.class, RsReadOnlyUpdates.class);

        Class<?>[] metadata = {PgConnection.class, ResultData.class};
        assertLeaf(PgResultSetMetaData.class, RsmdCatalog.class, metadata,
                ResultSetMetaData.class, PGResultSetMetaData.class);
        assertRoot(RsmdBasic.class, metadata, ResultSetMetaData.class, PGResultSetMetaData.class);
        assertStubs(RsmdBasic.class, metadata, RsmdCatalog.class);
    }

    private static void assertLeaf(Class<?> leaf, Class<?> parent, Class<?>[] parameters,
            Class<?>... interfaces) throws NoSuchMethodException {
        assertTrue(Modifier.isPublic(leaf.getModifiers()), leaf::getName);
        assertTrue(Modifier.isFinal(leaf.getModifiers()), leaf::getName);
        assertEquals(parent, leaf.getSuperclass(), leaf::getName);
        assertArrayEquals(interfaces, leaf.getInterfaces(), leaf::getName);
        assertPackageConstructor(leaf, parameters);
    }

    private static void assertRoot(Class<?> root, Class<?>[] parameters, Class<?>... interfaces)
            throws NoSuchMethodException {
        assertAbstract(root);
        assertEquals(Object.class, root.getSuperclass(), root::getName);
        assertArrayEquals(interfaces, root.getInterfaces(), root::getName);
        assertPackageConstructor(root, parameters);
    }

    private static void assertStubs(Class<?> root, Class<?>[] parameters, Class<?>... stubs)
            throws NoSuchMethodException {
        Class<?> parent = root;
        for (Class<?> stub : stubs) {
            assertEquals(parent, stub.getSuperclass(), stub::getName);
            assertAbstract(stub);
            assertPackageConstructor(stub, parameters);
            parent = stub;
        }
    }

    private static void assertAbstract(Class<?> type) {
        assertEquals(Modifier.ABSTRACT, type.getModifiers() & (ACCESS | Modifier.ABSTRACT),
                type::getName);
    }

    private static void assertPackageConstructor(Class<?> type, Class<?>... parameters)
            throws NoSuchMethodException {
        assertEquals(0, type.getDeclaredConstructor(parameters).getModifiers() & ACCESS,
                type::getName);
    }

    private static void assertBodies(Class<?> leaf, int count) throws IOException {
        String file = leaf.getSimpleName() + ".java";
        Path path = Path.of(System.getProperty("stuntgres.test.basedir"),
                "src/main/java/org/stuntgres/jdbc", file);
        String source = Files.readString(path, StandardCharsets.UTF_8);
        Matcher method = REJECTED_METHOD.matcher(source);
        int found = 0;
        while (method.find()) {
            String key = method.group("name") + "(" + erasedParameters(method.group("parameters"))
                    + ")";
            assertEquals(leaf.getSimpleName(), method.group("owner"), file + ": owner of " + key);
            assertEquals(key, method.group("text"), file + ": rejection signature for " + key);
            found++;
        }
        assertEquals(count, found, file + ": rejected methods");
        assertEquals(count, source.split("Errors\\.notImplemented\\(", -1).length - 1,
                file + ": rejections outside the generated form");
    }

    private static String erasedParameters(String parameters) {
        StringBuilder erased = new StringBuilder();
        int depth = 0;
        for (int i = 0; i < parameters.length(); i++) {
            char next = parameters.charAt(i);
            if (next == '<') {
                depth++;
            } else if (next == '>') {
                depth--;
            } else if (depth == 0) {
                erased.append(next);
            }
        }
        String typesAndNames = erased.toString();
        if (typesAndNames.isBlank()) {
            return "";
        }
        return Arrays.stream(typesAndNames.split(",", -1))
                .map(parameter -> parameter.strip().replaceFirst("\\s+\\S+$", "")
                        .replaceAll("\\s+", ""))
                .collect(Collectors.joining(", "));
    }
}
