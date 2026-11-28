package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Properties;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.JdbcAsserts;
import org.stuntgres.testing.MetaFixture;
import org.stuntgres.testing.MetaRows;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Compares {@code getTypeInfo} with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdTypeInfoTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/typeinfo.txt";

    private static final String[] BUILTIN_TYPES = {
        "bool", "bit", "int2", "int4", "int8", "oid", "float4", "float8", "numeric", "money",
        "char", "bpchar", "varchar", "text", "name", "bytea", "date", "time", "timetz",
        "timestamp", "timestamptz", "interval", "uuid", "json", "jsonb", "xml", "varbit"
    };

    private static final String[] BUILTIN_ARRAYS = {
        "_bool", "_bit", "_int2", "_int4", "_int8", "_oid", "_float4", "_float8", "_numeric",
        "_money", "_char", "_bpchar", "_varchar", "_text", "_name", "_bytea", "_date", "_time",
        "_timetz", "_timestamp", "_timestamptz", "_interval", "_uuid", "_json", "_jsonb",
        "_xml", "_varbit"
    };

    private static final String[] FIXTURE_TYPES = { "mood", "pair", "posint", "rng", "alltypes" };

    private static final String[] SERIAL_TYPES = { "serial", "bigserial", "smallserial" };

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void builtins(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            kept(db, BUILTIN_TYPES, BUILTIN_ARRAYS)
                    .assertSection(EXPECTATIONS, "builtins", types(connection));
        }
    }

    @Test
    void fixtureTypes(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            // alltypes is a table row type and must not appear.
            kept(db, FIXTURE_TYPES).assertSection(EXPECTATIONS, "fixture", types(connection));
        }
    }

    @Test
    void serials(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            kept(db, SERIAL_TYPES).assertSection(EXPECTATIONS, "serials", types(connection));
        }
    }

    @Test
    void sorted(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                ResultSet rows = types(connection)) {
            // pgjdbc stable-sorts the whole in-memory result by SQL type code; rows of one
            // code keep the order the statement produced.
            int previous = Integer.MIN_VALUE;
            while (rows.next()) {
                int code = rows.getInt("DATA_TYPE");
                assertTrue(code >= previous,
                        rows.getString("TYPE_NAME") + " (" + code + ") after " + previous);
                previous = code;
            }
        }
    }

    @Test
    void hideUnprivileged(TestDatabase db) throws SQLException, IOException {
        Properties extra = new Properties();
        extra.setProperty("hideUnprivilegedObjects", "true");
        try (Connection connection = db.connect(extra)) {
            JdbcAsserts.update(connection, "SET ROLE md_reader");
            kept(db, BUILTIN_TYPES, BUILTIN_ARRAYS, FIXTURE_TYPES)
                    .assertSection(EXPECTATIONS, "hideUnprivileged", types(connection));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException failure = assertSqlState("25P02", metadata::getTypeInfo);
            assertEquals("PSQLException", failure.getClass().getSimpleName(), "getTypeInfo");
            connection.rollback();
            kept(db, BUILTIN_TYPES, BUILTIN_ARRAYS)
                    .assertSection(EXPECTATIONS, "builtins", metadata.getTypeInfo());
        }
    }

    private static MetaRows kept(TestDatabase db, String[]... groups) {
        int count = 0;
        for (String[] group : groups) {
            count += group.length;
        }
        String[] names = new String[count];
        int offset = 0;
        for (String[] group : groups) {
            System.arraycopy(group, 0, names, offset, group.length);
            offset += group.length;
        }
        return MetaRows.of(db).keep("TYPE_NAME", names);
    }

    private static ResultSet types(Connection connection) throws SQLException {
        return connection.getMetaData().getTypeInfo();
    }
}