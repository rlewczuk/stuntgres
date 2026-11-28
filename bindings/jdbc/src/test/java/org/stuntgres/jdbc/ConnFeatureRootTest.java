package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;

import java.sql.SQLFeatureNotSupportedException;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGConnection;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnFeatureRootTest {
    @Test
    void transactionStatus(TestDatabase db) throws Exception {
        PgConnection connection = (PgConnection) db.connect();
        try {
            assertEquals(TransactionStatus.IDLE, connection.transactionStatus());
            connection.setAutoCommit(false);
            assertEquals("1", queryString(connection, "SELECT 1"));
            assertEquals(TransactionStatus.INTRANS, connection.transactionStatus());
            assertSqlState("22012", () -> queryString(connection, "SELECT 1/0"));
            assertEquals(TransactionStatus.INERROR, connection.transactionStatus());
        } finally {
            connection.close();
        }
        assertSqlState("08003", () -> connection.transactionStatus());
    }

    @Test
    void alterUserPassword(TestDatabase db) throws Exception {
        try (PgConnection connection = (PgConnection) db.connect()) {
            PGConnection pg = connection;
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> pg.alterUserPassword("nobody", "secret".toCharArray(), null));
        }
    }
}
