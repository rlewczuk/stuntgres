package org.stuntgres;

import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

/** Cluster control behind a real libpq: every method raises 0A000. */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER})
class ClusterControlUnsupportedTest {
    @Test
    void unsupported(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PGConnection pg = (PGConnection) connection;
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> Stuntgres.nativeVersion());
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> Stuntgres.dropCluster("c99999"));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> pg.resetDatabase());
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> pg.dump());
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> pg.restore(new byte[] {1}));
            // The client-side argument guard precedes the feature gate (JDBC-FEATURES 11.1).
            assertSqlState(PSQLException.class, "22023", () -> pg.restore(null));
        }
    }
}