package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.lang.reflect.Array;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.SQLClientInfoException;
import java.sql.SQLFeatureNotSupportedException;
import java.util.Arrays;
import java.util.List;
import java.util.Set;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ConnectionRootTest {
    @Test
    void everyMethodIsRejected() {
        ConnectionRoot root = new ConnectionRoot() { };
        int ordinary = 0;
        int clientInfo = 0;
        for (Method method : ConnectionRoot.class.getDeclaredMethods()) {
            Class<?>[] types = method.getParameterTypes();
            Object[] args = new Object[types.length];
            for (int i = 0; i < types.length; i++) {
                if (types[i].isPrimitive()) {
                    args[i] = Array.get(Array.newInstance(types[i], 1), 0);
                }
            }
            String parameters = Arrays.stream(types).map(Class::getSimpleName)
                    .collect(Collectors.joining(", "));
            String message = "Method org.stuntgres.jdbc.PgConnection." + method.getName()
                    + "(" + parameters + ") is not yet implemented.";
            Executable call = () -> {
                try {
                    method.invoke(root, args);
                } catch (InvocationTargetException failure) {
                    throw failure.getTargetException();
                }
            };
            if (method.getName().equals("setClientInfo")) {
                SQLClientInfoException failure = assertSqlState(
                        SQLClientInfoException.class, "0A000", call);
                assertEquals(message, failure.getMessage());
                Throwable cause = failure.getCause();
                assertNotNull(cause, message);
                SQLFeatureNotSupportedException original = assertSqlState(
                        SQLFeatureNotSupportedException.class, "0A000", () -> { throw cause; });
                assertEquals(message, original.getMessage());
                clientInfo++;
            } else {
                assertEquals(message, assertSqlState(
                        SQLFeatureNotSupportedException.class, "0A000", call).getMessage());
                ordinary++;
            }
        }
        assertEquals(52, ordinary);
        assertEquals(2, clientInfo);
    }

    @Test
    void methodCount() {
        Method[] methods = ConnectionRoot.class.getDeclaredMethods();
        assertEquals(54, methods.length);
        Set<String> defaults = Set.of("beginRequest", "endRequest", "setShardingKey",
                "setShardingKeyIfValid");
        for (Method method : methods) {
            assertTrue(Modifier.isPublic(method.getModifiers()), method::toString);
            assertFalse(defaults.contains(method.getName()), method::toString);
        }
    }

    @Test
    void chainOrder() {
        List<Class<?>> expected = List.of(ConnFeatures.class, ConnControl.class,
                ConnNotifications.class, ConnCopyState.class, ConnXml.class, ConnLobs.class,
                ConnCalls.class, ConnVersionCheck.class, ConnFeatureRoot.class,
                ConnMetaData.class, ConnExtensions.class, ConnFactories.class,
                ConnArrays.class, ConnValid.class, ConnSettings.class, ConnAutosave.class,
                ConnSavepoints.class, ConnTxnOptions.class, ConnTxn.class, ConnOwnSql.class,
                ConnCore.class, ConnectionRoot.class, Object.class);
        Class<?> current = PgConnection.class;
        for (Class<?> parent : expected) {
            assertEquals(parent, current.getSuperclass());
            current = parent;
        }
    }
}
