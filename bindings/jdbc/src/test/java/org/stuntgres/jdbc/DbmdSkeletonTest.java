package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.util.List;
import org.junit.jupiter.api.Test;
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
    void jdkDefaultsStayInherited() throws NoSuchMethodException {
        assertEquals(DatabaseMetaData.class,
                PgDatabaseMetaData.class.getMethod("getMaxLogicalLobSize").getDeclaringClass());
        assertEquals(DatabaseMetaData.class,
                PgDatabaseMetaData.class.getMethod("supportsSharding").getDeclaringClass());
    }

    @Test
    void chainOrder() {
        List<Class<?>> parents = List.of(DbmdUdt.class, DbmdColumnPrivileges.class,
                DbmdTablePrivileges.class, DbmdFunctionColumns.class, DbmdFunctions.class,
                DbmdProcedureColumns.class, DbmdProcedures.class, DbmdTypeInfo.class,
                DbmdIndexes.class, DbmdForeignKeys.class, DbmdKeys.class, DbmdColumns.class,
                DbmdTables.class, DbmdSchemas.class, DbmdKeywords.class, DbmdIdentifiers.class,
                DbmdLimits.class, DbmdTxnFeatures.class, DbmdSqlFeatures.class, DbmdCore.class,
                Object.class);
        Class<?> current = PgDatabaseMetaData.class;
        for (Class<?> parent : parents) {
            assertSame(parent, current.getSuperclass());
            current = parent;
        }
    }
}
