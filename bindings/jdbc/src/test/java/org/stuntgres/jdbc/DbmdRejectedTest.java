package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class DbmdRejectedTest {
    @Test
    void rejected(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> metadata.getSuperTypes(null, null, null));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> metadata.getSuperTables(null, null, null));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> metadata.getAttributes(null, null, null, null));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> metadata.getPseudoColumns(null, null, null, null));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    metadata::getRowIdLifetime);
        }
    }

    @Test
    void jdkDefaults(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertEquals(0L, metadata.getMaxLogicalLobSize());
            assertFalse(metadata.supportsSharding());
        }
    }
}
