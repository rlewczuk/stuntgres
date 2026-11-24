package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.lang.reflect.Constructor;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.nio.file.Files;
import java.nio.file.Path;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class PreparedRootTest {
    @Test
    void methodCount() throws NoSuchMethodException {
        assertEquals(58, PreparedRoot.class.getDeclaredMethods().length);
        int kind = Modifier.PUBLIC | Modifier.ABSTRACT | Modifier.STATIC;
        for (Method api : PreparedStatement.class.getDeclaredMethods()) {
            Method method = PreparedRoot.class.getDeclaredMethod(api.getName(),
                    api.getParameterTypes());
            assertEquals(api.getReturnType(), method.getReturnType(), api::toString);
            assertArrayEquals(new Class<?>[] {SQLException.class}, method.getExceptionTypes(),
                    api::toString);
            assertEquals(Modifier.PUBLIC, method.getModifiers() & kind, api::toString);
            assertEquals(api.isAnnotationPresent(Deprecated.class),
                    method.isAnnotationPresent(Deprecated.class), api::toString);
        }
        for (Method api : Statement.class.getMethods()) {
            assertEquals(PgStatement.class.getMethod(api.getName(), api.getParameterTypes()),
                    PreparedRoot.class.getMethod(api.getName(), api.getParameterTypes()),
                    api::toString);
        }
    }

    @Test
    void chainOrder() throws NoSuchMethodException {
        List<Class<?>> chain = new ArrayList<>(List.of(PgPreparedStatement.class, PsFeatures.class));
        List<String> features = new ArrayList<>();
        Class<?> parent = PsFeatures.class.getSuperclass();
        while (parent != null && parent != PsMetaData.class) {
            chain.add(parent);
            features.add(parent.getName());
            parent = parent.getSuperclass();
        }
        assertEquals(PsMetaData.class, parent, "PsFeatures must extend the CORE chain");
        if (!features.isEmpty()) {
            assertEquals(List.of("org.stuntgres.jdbc.PsXml", "org.stuntgres.jdbc.PsLobs"), features);
        }
        chain.addAll(List.of(PsMetaData.class, PsBatch.class, PsObjectSetters.class,
                PsStreamSetters.class, PsDateTimeSetters.class, PsBasicSetters.class,
                PsCore.class, PreparedRoot.class, PgStatement.class));
        int visibility = Modifier.PUBLIC | Modifier.PROTECTED | Modifier.PRIVATE;
        int kind = visibility | Modifier.ABSTRACT | Modifier.FINAL;
        for (int i = 0; i < chain.size() - 1; i++) {
            Class<?> stage = chain.get(i);
            assertEquals(chain.get(i + 1), stage.getSuperclass(), stage::getName);
            assertEquals(i == 0 ? Modifier.PUBLIC : Modifier.ABSTRACT,
                    stage.getModifiers() & kind, stage::getName);
            Class<?>[] interfaces = i == 0 || stage == PreparedRoot.class
                    ? new Class<?>[] {PreparedStatement.class} : new Class<?>[0];
            assertArrayEquals(interfaces, stage.getInterfaces(), stage::getName);
            assertEquals(1, stage.getDeclaredConstructors().length, stage::getName);
            Constructor<?> constructor = stage.getDeclaredConstructor(PgConnection.class,
                    String.class, int.class, int.class, int.class, String[].class);
            assertEquals(0, constructor.getModifiers() & visibility, stage::getName);
            assertArrayEquals(new Class<?>[] {SQLException.class},
                    constructor.getExceptionTypes(), stage::getName);
            if (i == 0 || stage == PreparedRoot.class) {
                assertEquals(0, stage.getDeclaredFields().length, stage::getName);
            }
            if (i == 0) {
                assertTrue(Arrays.stream(stage.getDeclaredMethods())
                        .allMatch(method -> method.isSynthetic() && method.isBridge()),
                        stage::getName);
            }
        }
    }

    @Test
    void bodiesReject() throws IOException {
        String source = Files.readString(Path.of(System.getProperty("stuntgres.test.basedir"),
                "src/main/java/org/stuntgres/jdbc/PreparedRoot.java"));
        Map<String, Pattern> remaining = new HashMap<>();
        for (Method api : PreparedStatement.class.getDeclaredMethods()) {
            String types = Arrays.stream(api.getParameterTypes()).map(Class::getSimpleName)
                    .collect(Collectors.joining(", "));
            String signature = api.getName() + "(" + types + ")";
            remaining.put(signature, Pattern.compile("\\{\\s*throw\\s+Errors\\s*\\.\\s*"
                    + "notImplemented\\s*\\(\\s*PgPreparedStatement\\s*\\.\\s*class\\s*,\\s*"
                    + Pattern.quote("\"" + signature + "\"") + "\\s*\\)\\s*;\\s*\\}"));
        }

        // Only the generated method form is in scope; skip comments when finding headers.
        Matcher method = Pattern.compile("//[^\\r\\n]*|/\\*(?s:.*?)\\*/|"
                + "\\bpublic\\s+\\w+\\s+(\\w+)\\s*\\(([^()]*)\\)\\s*throws\\s+SQLException\\s*")
                .matcher(source);
        Pattern block = Pattern.compile("\\{[^{}]*\\}");
        while (method.find()) {
            if (method.group(1) == null) {
                continue;
            }
            String types = method.group(2).replaceAll("\\s+\\w+\\s*(?=,|$)", "")
                    .replaceAll("\\s+", "").replace(",", ", ");
            String signature = method.group(1) + "(" + types + ")";
            Pattern expected = remaining.remove(signature);
            assertNotNull(expected, "Unexpected or duplicate declaration: " + signature);
            Matcher body = block.matcher(source).region(method.end(), source.length());
            assertTrue(body.lookingAt(), "Expected a single flat block: " + signature);
            assertTrue(expected.matcher(body.group()).matches(),
                    () -> signature + ": " + body.group());
            method.region(body.end(), source.length());
        }
        assertTrue(remaining.isEmpty(), () -> "Missing declarations: " + remaining.keySet());
    }
}
