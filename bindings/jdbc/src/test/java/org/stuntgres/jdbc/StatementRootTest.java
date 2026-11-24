package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.lang.reflect.Array;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.Statement;
import java.util.Arrays;
import java.util.List;
import java.util.Set;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class StatementRootTest {
    @Test
    void everyMethodIsRejected() {
        StatementRoot root = new StatementRoot() { };
        for (Method method : StatementRoot.class.getDeclaredMethods()) {
            Class<?>[] types = method.getParameterTypes();
            Object[] args = new Object[types.length];
            for (int i = 0; i < types.length; i++) {
                if (types[i].isPrimitive()) {
                    args[i] = Array.get(Array.newInstance(types[i], 1), 0);
                }
            }
            String parameters = Arrays.stream(types).map(Class::getSimpleName)
                    .collect(Collectors.joining(", "));
            String message = "Method org.stuntgres.jdbc.PgStatement." + method.getName()
                    + "(" + parameters + ") is not yet implemented.";
            SQLFeatureNotSupportedException failure = assertSqlState(
                    SQLFeatureNotSupportedException.class, "0A000", () -> {
                        try {
                            method.invoke(root, args);
                        } catch (InvocationTargetException wrapper) {
                            throw wrapper.getTargetException();
                        }
                    });
            assertEquals(message, failure.getMessage());
        }
    }

    @Test
    void methodCount() throws NoSuchMethodException {
        assertEquals(52, StatementRoot.class.getDeclaredMethods().length);
        Set<String> inherited = Set.of("enquoteLiteral", "enquoteIdentifier",
                "isSimpleIdentifier", "enquoteNCharLiteral");
        for (Method api : Statement.class.getMethods()) {
            Method method = StatementRoot.class.getMethod(api.getName(), api.getParameterTypes());
            Class<?> owner = inherited.contains(api.getName())
                    ? Statement.class : StatementRoot.class;
            assertEquals(owner, method.getDeclaringClass(), method::toString);
            assertTrue(Modifier.isPublic(method.getModifiers()), method::toString);
        }
    }

    @Test
    void chainOrder() {
        List<Class<?>> expected = List.of(StmtFeatures.class, StmtExtensions.class, StmtKeys.class,
                StmtBatch.class, StmtCancel.class, StmtLimits.class, StmtResults.class,
                StmtExecute.class, StmtRun.class, StmtCore.class, StatementRoot.class,
                Object.class);
        Class<?> current = PgStatement.class;
        for (Class<?> parent : expected) {
            assertEquals(parent, current.getSuperclass());
            current = parent;
        }
    }
}
