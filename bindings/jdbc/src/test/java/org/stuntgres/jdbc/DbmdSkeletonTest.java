package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class DbmdSkeletonTest {
    @Test
    void sameObject(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Connection other = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertInstanceOf(PgDatabaseMetaData.class, metadata);
            assertSame(metadata, connection.getMetaData());
            assertNotSame(metadata, other.getMetaData());
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        Connection unused = db.connect();
        unused.close();
        assertSqlState("08003", unused::getMetaData);

        Connection cached = db.connect();
        try (cached) {
            cached.getMetaData();
        }
        assertSqlState("08003", cached::getMetaData);
    }

    @Test
    void rootDeclaresEveryMethod() throws NoSuchMethodException {
        Class<DatabaseMetaDataRoot> root = DatabaseMetaDataRoot.class;
        assertEquals(177, root.getDeclaredMethods().length);
        for (Method method : DatabaseMetaData.class.getMethods()) {
            if (Modifier.isAbstract(method.getModifiers())) {
                assertEquals(method.getReturnType(), root.getDeclaredMethod(
                        method.getName(), method.getParameterTypes()).getReturnType());
            }
        }
        assertEquals(DatabaseMetaData.class,
                PgDatabaseMetaData.class.getMethod("getMaxLogicalLobSize").getDeclaringClass());
        assertEquals(DatabaseMetaData.class,
                PgDatabaseMetaData.class.getMethod("supportsSharding").getDeclaringClass());
        assertEquals(boolean.class, root.getDeclaredMethod("supportsRefCursors").getReturnType());
        DatabaseMetaDataRoot instance = new DatabaseMetaDataRoot() { };
        assertSqlState(SQLFeatureNotSupportedException.class, "0A000", instance::supportsRefCursors);
    }

    @Test
    void rootDriverVersionRejections() throws NoSuchMethodException {
        DatabaseMetaDataRoot root = new DatabaseMetaDataRoot() { };
        assertDriverVersionRejection("getDriverMajorVersion", root::getDriverMajorVersion,
                "Method org.stuntgres.jdbc.PgDatabaseMetaData.getDriverMajorVersion()"
                        + " is not yet implemented.");
        assertDriverVersionRejection("getDriverMinorVersion", root::getDriverMinorVersion,
                "Method org.stuntgres.jdbc.PgDatabaseMetaData.getDriverMinorVersion()"
                        + " is not yet implemented.");
    }

    private static void assertDriverVersionRejection(String name, Executable call, String message)
            throws NoSuchMethodException {
        Method method = DatabaseMetaDataRoot.class.getDeclaredMethod(name);
        int modifiers = method.getModifiers();
        assertEquals(int.class, method.getReturnType());
        assertEquals(0, method.getExceptionTypes().length);
        assertTrue(Modifier.isPublic(modifiers));
        assertFalse(Modifier.isFinal(modifiers));
        assertFalse(Modifier.isAbstract(modifiers));
        assertFalse(Modifier.isStatic(modifiers));
        UnsupportedOperationException failure =
                assertThrowsExactly(UnsupportedOperationException.class, call);
        assertNull(failure.getCause());
        assertEquals(message, failure.getMessage());
    }

    @Test
    void chainOrder() {
        List<Class<?>> parents = List.of(DbmdUdt.class, DbmdColumnPrivileges.class,
                DbmdTablePrivileges.class, DbmdFunctionColumns.class, DbmdFunctions.class,
                DbmdProcedureColumns.class, DbmdProcedures.class, DbmdTypeInfo.class,
                DbmdIndexes.class, DbmdForeignKeys.class, DbmdKeys.class, DbmdColumns.class,
                DbmdTables.class, DbmdSchemas.class, DbmdKeywords.class, DbmdIdentifiers.class,
                DbmdLimits.class, DbmdTxnFeatures.class, DbmdSqlFeatures.class, DbmdCore.class,
                DatabaseMetaDataRoot.class, Object.class);
        Class<?> current = PgDatabaseMetaData.class;
        for (Class<?> parent : parents) {
            assertSame(parent, current.getSuperclass());
            current = parent;
        }
    }
}
