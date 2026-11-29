package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.BatchUpdateException;
import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Types;
import java.util.List;
import java.util.Properties;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class CallBatchTest {
    @BeforeAll
    static void fixtures(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection,
                    "CREATE SCHEMA call02b_batch",
                    "CREATE TABLE IF NOT EXISTS call02b_batch.procedure_rows (id int)",
                    "CREATE OR REPLACE PROCEDURE call02b_batch.add_plain(v integer) "
                            + "LANGUAGE plpgsql AS $$ BEGIN INSERT INTO "
                            + "call02b_batch.procedure_rows VALUES (v); END $$",
                    "CREATE TABLE IF NOT EXISTS call02b_batch.key_rows "
                            + "(id int PRIMARY KEY)",
                    "CREATE OR REPLACE PROCEDURE call02b_batch.add_key(v integer) "
                            + "LANGUAGE plpgsql AS $$ BEGIN INSERT INTO "
                            + "call02b_batch.key_rows VALUES (v); END $$",
                    "CREATE OR REPLACE FUNCTION call02b_batch.f_ret(v integer) RETURNS "
                            + "integer LANGUAGE sql AS 'SELECT v + 1'",
                    "CREATE OR REPLACE PROCEDURE call02b_batch.p_out(OUT v integer) "
                            + "LANGUAGE plpgsql AS $$ BEGIN v := 42; END $$");
        }
    }

    private static Connection connect(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("escapeSyntaxCallMode", "select");
        return db.connect(properties);
    }

    @Test
    void procedureBatch(TestDatabase db) throws SQLException {
        try (Connection connection = connect(db)) {
            // pgjdbc 42.7.13 maps the empty CALL command tag to -1
            // (CommandCompleteParser.java:45-50, recorded 2026-11-29); JDBC-CORE.md 7.2
            // (1407-1409) maps an empty command tag to 0. Oracle and server are this
            // driver, so the CALL batch counts 0 there.
            int count = db.mode() == Mode.REFERENCE ? -1 : 0;
            try (CallableStatement call =
                    connection.prepareCall("call call02b_batch.add_plain(?)")) {
                for (int value = 1; value <= 3; value++) {
                    call.setInt(1, value);
                    call.addBatch();
                }
                assertArrayEquals(new int[] {count, count, count}, call.executeBatch());
                for (int value = 4; value <= 6; value++) {
                    call.setInt(1, value);
                    call.addBatch();
                }
                assertArrayEquals(new long[] {count, count, count}, call.executeLargeBatch());
            }
            assertEquals(List.of(List.of("1"), List.of("2"), List.of("3"),
                    List.of("4"), List.of("5"), List.of("6")),
                    rows(connection, "SELECT id FROM call02b_batch.procedure_rows ORDER BY id"));
        }
    }

    @Test
    void functionBatch(TestDatabase db) throws SQLException {
        try (Connection connection = connect(db)) {
            try (CallableStatement call =
                    connection.prepareCall("{call call02b_batch.f_ret(?)}")) {
                for (int value = 1; value <= 3; value++) {
                    call.setInt(1, value);
                    call.addBatch();
                }
                // The CALL escape is a select in this mode; its row is dropped and counts 0
                // (JDBC-CORE.md 8.1).
                assertArrayEquals(new int[] {0, 0, 0}, call.executeBatch());
            }
        }
    }

    @Test
    @Modes({Mode.REFERENCE, Mode.ORACLE})
    void batchWithOut(TestDatabase db) throws SQLException {
        try (Connection connection = connect(db)) {
            try (CallableStatement call =
                    connection.prepareCall("call call02b_batch.p_out(?)")) {
                call.registerOutParameter(1, Types.INTEGER);
                call.addBatch();
                call.addBatch();
                call.addBatch();
                if (db.mode() == Mode.REFERENCE) {
                    // pgjdbc 42.7.13 defect: SimpleParameterList.copy() loses the OUT flag
                    // while the value is null, so executeBatch raises IllegalArgumentException
                    // ("can't getV3Length() on a null parameter"; probe.out). Design 3.2
                    // sends the void placeholder, CORE 8.1 drops the returned row.
                    // Server mode is excluded: the engine elides the void CALL argument
                    // (probe/engine-matrix.diff).
                    assertThrows(IllegalArgumentException.class, call::executeBatch);
                } else {
                    // Oracle: PostgreSQL 18.6 keeps the void placeholder and returns the
                    // row; design 3.2 registers it and CORE 8.1 drops it, so every entry
                    // counts 0.
                    assertArrayEquals(new int[] {0, 0, 0}, call.executeBatch());
                }
            }
        }
    }

    @Test
    void failingEntry(TestDatabase db) throws SQLException {
        try (Connection connection = connect(db); Connection peer = db.connect()) {
            try (CallableStatement call =
                    connection.prepareCall("call call02b_batch.add_key(?)")) {
                call.setInt(1, 1);
                call.addBatch();
                call.setInt(1, 1);
                call.addBatch();
                call.setInt(1, 2);
                call.addBatch();
                BatchUpdateException failure = assertSqlState(
                        BatchUpdateException.class, "23505", call::executeBatch);
                assertArrayEquals(new int[] {-3, -3, -3}, failure.getUpdateCounts());
                SQLException cause = assertInstanceOf(SQLException.class, failure.getCause());
                assertEquals("23505", cause.getSQLState());
                assertEquals("23505", failure.getNextException().getSQLState());
                assertEquals("0", queryString(peer,
                        "SELECT count(*) FROM call02b_batch.key_rows"));
            }
        }
    }
}