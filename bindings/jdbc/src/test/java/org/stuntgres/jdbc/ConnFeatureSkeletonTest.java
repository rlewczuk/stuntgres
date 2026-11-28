package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.reflect.Constructor;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.Connection;
import java.sql.SQLException;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGConnection;
import org.stuntgres.PGNotification;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.copy.CopyManager;
import org.stuntgres.largeobject.LargeObjectManager;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ConnFeatureSkeletonTest {
    private static final Class<?>[] SQL_EXCEPTION = {SQLException.class};

    @Test
    void chainOrder() {
        List<Class<?>> expected = List.of(ConnFeatures.class, ConnControl.class,
                ConnNotifications.class, ConnCopyState.class, ConnXml.class, ConnLobs.class,
                ConnCalls.class, ConnVersionCheck.class, ConnFeatureRoot.class,
                ConnMetaData.class);
        Class<?> current = PgConnection.class;
        for (Class<?> parent : expected) {
            assertEquals(parent, current.getSuperclass());
            current = parent;
        }
    }

    @Test
    void interfaces() throws NoSuchMethodException {
        assertTrue(BaseConnection.class.isAssignableFrom(PgConnection.class));
        assertTrue(PGConnection.class.isAssignableFrom(PgConnection.class));
        assertArrayEquals(new Class<?>[] {PGConnection.class, Connection.class},
                BaseConnection.class.getInterfaces());
        declaration("getNotifications", PGNotification[].class);
        declaration("getNotifications", PGNotification[].class, int.class);
        declaration("getCopyAPI", CopyManager.class);
        declaration("getLargeObjectAPI", LargeObjectManager.class);
        declaration("resetDatabase", void.class);
        declaration("dump", byte[].class);
        declaration("restore", void.class, byte[].class);
        Method alterUserPassword = declaration("alterUserPassword", void.class,
                String.class, char[].class, String.class);
        assertTrue(alterUserPassword.isDefault(), "alterUserPassword");
        assertFalse(Modifier.isAbstract(alterUserPassword.getModifiers()), "alterUserPassword");
        assertArrayEquals(SQL_EXCEPTION, alterUserPassword.getExceptionTypes(),
                "alterUserPassword");
    }

    @Test
    void publicStubs() throws NoSuchMethodException {
        assertTrue(Modifier.isPublic(CopyManager.class.getModifiers()));
        assertTrue(Modifier.isPublic(LargeObjectManager.class.getModifiers()));
        Constructor<CopyManager> copy = CopyManager.class.getConstructor(BaseConnection.class);
        assertTrue(Modifier.isPublic(copy.getModifiers()), "CopyManager");
        assertArrayEquals(SQL_EXCEPTION, copy.getExceptionTypes(), "CopyManager");
        Constructor<LargeObjectManager> lobs =
                LargeObjectManager.class.getConstructor(BaseConnection.class);
        assertTrue(Modifier.isPublic(lobs.getModifiers()), "LargeObjectManager");
        assertArrayEquals(SQL_EXCEPTION, lobs.getExceptionTypes(), "LargeObjectManager");
    }

    private static Method declaration(String name, Class<?> returnType, Class<?>... parameters)
            throws NoSuchMethodException {
        Method method = PGConnection.class.getDeclaredMethod(name, parameters);
        assertEquals(returnType, method.getReturnType(), name);
        return method;
    }
}
