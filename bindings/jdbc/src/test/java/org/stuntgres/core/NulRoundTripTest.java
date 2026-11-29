package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/**
 * The NUL cases of the setter table (design section 12 R3): the setter accepts a NUL
 * text, and a bare parameter and an INSERT into a text column answer SQLState 22021 in
 * every mode. The COALESCE integer context is recorded per mode (decision 1).
 */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class NulRoundTripTest {
    private static final String NUL = "a\u0000b";   // recorded form, PsBasicSettersTest.java:240

    @Test
    void bareParameter(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            assertDoesNotThrow(() -> statement.setString(1, NUL));
            assertSqlState("22021", statement::executeQuery);
        }
    }

    @Test
    void insertIntoText(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE nul_text (v text)");
            try (PreparedStatement statement =
                    connection.prepareStatement("INSERT INTO nul_text (v) VALUES (?)")) {
                statement.setString(1, NUL);
                assertSqlState("22021", statement::executeUpdate);
            }
        }
    }

    @Test
    void unspecifiedInIntegerContext(TestDatabase db) throws SQLException {
        // TYPES 12 R3 records this context instead of fixing it: pgjdbc sends the NUL
        // in text format and the server answers 22021, while this driver sends a
        // binary-format value (TYPES 8.1) and int4recv answers 08P01 (decision 1).
        String state = Mode.current() == Mode.REFERENCE ? "22021" : "08P01";
        Properties properties = new Properties();
        properties.setProperty("stringtype", "unspecified");
        try (Connection connection = db.connect(properties);
                PreparedStatement statement =
                        connection.prepareStatement("SELECT COALESCE(?, NULL::int4)")) {
            statement.setString(1, NUL);
            assertSqlState(state, statement::executeQuery);
        }
    }
}
