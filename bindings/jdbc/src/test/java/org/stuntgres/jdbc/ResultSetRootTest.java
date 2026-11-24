package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.lang.reflect.Type;
import java.lang.reflect.TypeVariable;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.Wrapper;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGResultSetMetaData;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ResultSetRootTest {
    private static final int RESULT_METHODS = 195;
    private static final int METADATA_METHODS = 23;
    private static final int ACCESS = Modifier.PUBLIC | Modifier.PROTECTED | Modifier.PRIVATE;
    private static final Pattern GENERATED_METHOD = Pattern.compile(
            "(?:@Override\\s+(?:@Deprecated\\s+)?|@Deprecated\\s+@Override\\s+)"
                    + "public\\s+(?:<\\s*T\\s*>\\s*)?\\w+(?:\\s*\\[\\s*])?\\s+"
                    + "(?<name>\\w+)\\s*\\((?<parameters>[^(){}]*)\\)"
                    + "\\s*throws\\s+SQLException\\s*\\{(?<body>[^{}]*)}");

    @Test
    void methodCounts() throws NoSuchMethodException {
        assertInventory(ResultSet.class, ResultSetRoot.class, RESULT_METHODS, Set.of(
                "updateObject(int, Object, SQLType)", "updateObject(int, Object, SQLType, int)",
                "updateObject(String, Object, SQLType)",
                "updateObject(String, Object, SQLType, int)"), Set.of(
                "getUnicodeStream(int)", "getUnicodeStream(String)",
                "getBigDecimal(int, int)", "getBigDecimal(String, int)"));
        assertInventory(ResultSetMetaData.class, ResultSetMetaDataRoot.class, METADATA_METHODS,
                Set.of(), Set.of());
    }

    @Test
    void bodiesReject() throws IOException {
        assertBodies(ResultSet.class, ResultSetRoot.class, PgResultSet.class, RESULT_METHODS);
        assertBodies(ResultSetMetaData.class, ResultSetMetaDataRoot.class,
                PgResultSetMetaData.class, METADATA_METHODS);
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

        assertStubs(ResultSetRoot.class, result, RsCore.class, RsScroll.class, RsColumns.class,
                RsTextGetters.class, RsNumberGetters.class, RsDateTimeGetters.class,
                RsObjectGetters.class, RsReadOnlyUpdates.class);
        assertRoot(ResultSetRoot.class, ResultSet.class);

        Class<?>[] metadata = {PgConnection.class, ResultData.class};
        assertLeaf(PgResultSetMetaData.class, RsmdCatalog.class, metadata,
                ResultSetMetaData.class, PGResultSetMetaData.class);
        assertStubs(ResultSetMetaDataRoot.class, metadata, RsmdBasic.class, RsmdCatalog.class);
        assertRoot(ResultSetMetaDataRoot.class, ResultSetMetaData.class, PGResultSetMetaData.class);
    }

    private static void assertInventory(Class<?> api, Class<?> root, int count,
            Set<String> expectedDefaults, Set<String> expectedDeprecated)
            throws NoSuchMethodException {
        assertEquals(count, root.getDeclaredMethods().length, root::getName);
        Set<String> defaults = new HashSet<>();
        Set<String> deprecated = new HashSet<>();
        for (Method expected : apiMethods(api).toList()) {
            String key = signature(expected);
            Method actual = root.getDeclaredMethod(
                    expected.getName(), expected.getParameterTypes());
            assertTrue(Modifier.isPublic(actual.getModifiers()), key);
            assertFalse(Modifier.isStatic(actual.getModifiers()), key);
            assertEquals(expected.getReturnType(), actual.getReturnType(), key);
            assertEquals(expected.getGenericReturnType().getTypeName(),
                    actual.getGenericReturnType().getTypeName(), key);
            assertEquals(typeNames(expected.getGenericParameterTypes()),
                    typeNames(actual.getGenericParameterTypes()), key);
            TypeVariable<Method>[] expectedVariables = expected.getTypeParameters();
            TypeVariable<Method>[] actualVariables = actual.getTypeParameters();
            assertEquals(typeNames(expectedVariables), typeNames(actualVariables), key);
            for (int i = 0; i < expectedVariables.length; i++) {
                assertEquals(typeNames(expectedVariables[i].getBounds()),
                        typeNames(actualVariables[i].getBounds()), key);
            }
            if (expected.isDefault()) {
                defaults.add(key);
            }
            if (actual.isAnnotationPresent(Deprecated.class)) {
                deprecated.add(key);
            }
        }
        assertEquals(expectedDefaults, defaults, root::getName);
        assertEquals(expectedDeprecated, deprecated, root::getName);
    }

    private static Stream<Method> apiMethods(Class<?> api) {
        return Stream.concat(Arrays.stream(api.getDeclaredMethods()),
                        Arrays.stream(Wrapper.class.getDeclaredMethods()))
                .filter(method -> Modifier.isPublic(method.getModifiers())
                        && !Modifier.isStatic(method.getModifiers()));
    }

    private static List<String> typeNames(Type[] types) {
        return Arrays.stream(types).map(Type::getTypeName).toList();
    }

    private static String signature(Method method) {
        return Arrays.stream(method.getParameterTypes()).map(Class::getSimpleName)
                .collect(Collectors.joining(", ", method.getName() + "(", ")"));
    }

    private static void assertBodies(Class<?> api, Class<?> root, Class<?> leaf, int count)
            throws IOException {
        String file = root.getSimpleName() + ".java";
        Path path = Path.of(System.getProperty("stuntgres.test.basedir"),
                "src/main/java/org/stuntgres/jdbc", file);
        String source = Files.readString(path, StandardCharsets.UTF_8).stripTrailing();
        Matcher declaration = Pattern.compile("(?m)^\\h*abstract\\s+class\\s+"
                + root.getSimpleName() + "\\b[^{}]*\\{").matcher(source);
        assertTrue(declaration.find(), "Missing class declaration in " + file);
        assertTrue(source.endsWith("}"), "Missing final class brace in " + file);

        Set<String> remaining = apiMethods(api).map(ResultSetRootTest::signature)
                .collect(Collectors.toSet());
        assertEquals(count, remaining.size(), file);
        Matcher method = GENERATED_METHOD.matcher(source);
        Pattern rejection = Pattern.compile(
                "\\s*throw\\s+Errors\\s*\\.\\s*notImplemented\\s*\\(\\s*"
                + leaf.getSimpleName() + "\\s*\\.\\s*class\\s*,\\s*\"([^\"]*)\"\\s*\\)\\s*;\\s*");
        int cursor = declaration.end();
        int end = source.length() - 1;
        while (cursor < end) {
            if (Character.isWhitespace(source.charAt(cursor))) {
                cursor++;
                continue;
            }
            method.region(cursor, end);
            assertTrue(method.lookingAt(), file + ": unexpected member at offset " + cursor);
            String key = method.group("name") + "(" + erasedParameters(method.group("parameters"))
                    + ")";
            assertTrue(remaining.remove(key), file + ": unexpected or duplicate method " + key);
            String body = method.group("body");
            Matcher statement = rejection.matcher(body);
            assertTrue(statement.matches(),
                    () -> file + ": unexpected body for " + key + ": " + body);
            assertEquals(key, statement.group(1), file + ": rejection signature for " + key);
            cursor = method.end();
        }
        assertTrue(remaining.isEmpty(), () -> file + ": missing methods " + remaining);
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

    private static void assertLeaf(Class<?> leaf, Class<?> parent, Class<?>[] parameters,
            Class<?>... interfaces) throws NoSuchMethodException {
        assertTrue(Modifier.isPublic(leaf.getModifiers()), leaf::getName);
        assertTrue(Modifier.isFinal(leaf.getModifiers()), leaf::getName);
        assertEquals(parent, leaf.getSuperclass(), leaf::getName);
        assertArrayEquals(interfaces, leaf.getInterfaces(), leaf::getName);
        assertPackageConstructor(leaf, parameters);
    }

    private static void assertRoot(Class<?> root, Class<?>... interfaces)
            throws NoSuchMethodException {
        assertAbstract(root);
        assertEquals(Object.class, root.getSuperclass(), root::getName);
        assertArrayEquals(interfaces, root.getInterfaces(), root::getName);
        assertPackageConstructor(root);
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
}
