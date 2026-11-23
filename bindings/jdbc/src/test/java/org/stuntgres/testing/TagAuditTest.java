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
