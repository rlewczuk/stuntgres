package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Array;
import java.sql.Connection;
import java.sql.ParameterMetaData;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class PsMetaDataTest {
    @BeforeAll
    static void createTable(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            statement.executeUpdate("CREATE TABLE t (id integer, n text)");
        }
    }

    @Test
    void metaDataBeforeExecution(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement(
                        "SELECT 1 AS a, 'x'::text AS b")) {
            ResultSetMetaData meta = statement.getMetaData();
            assertNotNull(meta);
            assertEquals(2, meta.getColumnCount());
            assertEquals("a", meta.getColumnName(1));
            assertEquals("b", meta.getColumnName(2));
            assertEquals(Types.INTEGER, meta.getColumnType(1));
            assertEquals(Types.VARCHAR, meta.getColumnType(2));
            assertEquals("int4", meta.getColumnTypeName(1));
            assertEquals("text", meta.getColumnTypeName(2));
            assertEquals("java.lang.Integer", meta.getColumnClassName(1));
            assertEquals("java.lang.String", meta.getColumnClassName(2));
        }
    }

    @Test
    void metaDataWithParameters(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT id, n FROM t WHERE id = ?")) {
                ResultSetMetaData meta = statement.getMetaData();
                assertNotNull(meta);
                assertEquals(2, meta.getColumnCount());
                assertEquals("id", meta.getColumnName(1));
                assertEquals("n", meta.getColumnName(2));
                assertEquals(Types.INTEGER, meta.getColumnType(1));
                assertEquals(Types.VARCHAR, meta.getColumnType(2));
                assertEquals("int4", meta.getColumnTypeName(1));
                assertEquals("text", meta.getColumnTypeName(2));
                assertEquals("java.lang.Integer", meta.getColumnClassName(1));
                assertEquals("java.lang.String", meta.getColumnClassName(2));

                ParameterMetaData parameters = statement.getParameterMetaData();
                assertEquals(1, parameters.getParameterCount());
                assertEquals(Types.INTEGER, parameters.getParameterType(1));
                assertEquals("int4", parameters.getParameterTypeName(1));
                assertEquals("java.lang.Integer", parameters.getParameterClassName(1));
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setInt(1, 7);
                ResultSetMetaData meta = statement.getMetaData();
                assertNotNull(meta);
                assertEquals(1, meta.getColumnCount());
                assertEquals(Types.INTEGER, meta.getColumnType(1));
                assertEquals("int4", meta.getColumnTypeName(1));
                assertEquals(Types.INTEGER,
                        statement.getParameterMetaData().getParameterType(1));
            }
        }
    }

    @Test
    void noResultSet(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement(
                        "INSERT INTO t(id, n) VALUES (?, ?)")) {
            assertNull(statement.getMetaData());
            statement.setInt(1, 99);
            statement.setString(2, "x");
            assertEquals(1, statement.executeUpdate());
            assertNull(statement.getMetaData());
        }
    }

    @Test
    void metaDataAfterExecution(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement(
                        "SELECT id, n FROM t WHERE id = ?")) {
            statement.setInt(1, 1);
            try (ResultSet rows = statement.executeQuery()) {
                ResultSetMetaData meta = rows.getMetaData();
                assertEquals(2, meta.getColumnCount());
                assertEquals("id", meta.getColumnName(1));
                assertEquals("n", meta.getColumnName(2));
                assertEquals(Types.INTEGER, meta.getColumnType(1));
                assertEquals(Types.VARCHAR, meta.getColumnType(2));
                assertEquals("int4", meta.getColumnTypeName(1));
                assertEquals("text", meta.getColumnTypeName(2));
                assertEquals("java.lang.Integer", meta.getColumnClassName(1));
                assertEquals("java.lang.String", meta.getColumnClassName(2));
                assertSame(meta, statement.getMetaData());
            }
            ResultSetMetaData described = statement.getMetaData();
            assertNotNull(described);
            assertEquals(2, described.getColumnCount());
            assertEquals("id", described.getColumnName(1));
            assertEquals(Types.INTEGER, described.getColumnType(1));
        }
    }

    @Test
    void parameterCountAndTypes(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement(
                        "SELECT ?::int4, ?::text")) {
            ParameterMetaData meta = statement.getParameterMetaData();
            assertEquals(2, meta.getParameterCount());
            assertEquals(Types.INTEGER, meta.getParameterType(1));
            assertEquals(Types.VARCHAR, meta.getParameterType(2));
            assertEquals("int4", meta.getParameterTypeName(1));
            assertEquals("text", meta.getParameterTypeName(2));
            assertEquals("java.lang.Integer", meta.getParameterClassName(1));
            assertEquals("java.lang.String", meta.getParameterClassName(2));
        }
    }

    @Test
    void inferredFromColumns(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement(
                        "INSERT INTO t(id, n) VALUES (?, ?)")) {
            ParameterMetaData meta = statement.getParameterMetaData();
            assertEquals(2, meta.getParameterCount());
            assertEquals(Types.INTEGER, meta.getParameterType(1));
            assertEquals("int4", meta.getParameterTypeName(1));
            assertEquals("java.lang.Integer", meta.getParameterClassName(1));
            assertEquals(Types.VARCHAR, meta.getParameterType(2));
            assertEquals("text", meta.getParameterTypeName(2));
            assertEquals("java.lang.String", meta.getParameterClassName(2));
        }
    }

    @Test
    void constants(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement(
                        "SELECT ?::int4, ?::text")) {
            ParameterMetaData meta = statement.getParameterMetaData();
            for (int index = 1; index <= 2; index++) {
                assertEquals(ParameterMetaData.parameterModeIn,
                        meta.getParameterMode(index));
                assertEquals(ParameterMetaData.parameterNullableUnknown,
                        meta.isNullable(index));
                assertEquals(0, meta.getPrecision(index));
                assertEquals(0, meta.getScale(index));
            }
            assertTrue(meta.isSigned(1));
            assertFalse(meta.isSigned(2));
            assertSame(meta, meta.unwrap(ParameterMetaData.class));
            assertTrue(meta.isWrapperFor(ParameterMetaData.class));
            assertFalse(meta.isWrapperFor(Array.class));
            assertSqlState(null, () -> meta.unwrap(Array.class));
        }
    }

    @Test
    void badIndex(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement(
                        "SELECT ?::int4, ?::text")) {
            ParameterMetaData meta = statement.getParameterMetaData();
            assertEquals(2, meta.getParameterCount());
            assertAll(
                    () -> assertSqlState("22023", () -> meta.getParameterType(0)),
                    () -> assertSqlState("22023", () -> meta.getParameterType(3)));
        }
    }

    @Test
    void noBegin(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT ?::int4")) {
                assertNotNull(statement.getMetaData());
                assertEquals(1, statement.getParameterMetaData().getParameterCount());
            }
            connection.setTransactionIsolation(Connection.TRANSACTION_SERIALIZABLE);
            assertEquals(Connection.TRANSACTION_SERIALIZABLE,
                    connection.getTransactionIsolation());
        }
    }

    @Test
    void inFailedTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            connection.setAutoCommit(false);
            assertSqlState("42P01",
                    () -> statement.execute("SELECT * FROM psmeta_absent"));
            try (PreparedStatement prepared =
                    connection.prepareStatement("SELECT ?::int4")) {
                assertSqlState("25P02", () -> prepared.getMetaData());
                assertSqlState("25P02", () -> prepared.getParameterMetaData());
            }
            connection.rollback();
        }
    }

    @Test
    void severalStatements(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement(
                        "SELECT ?::int4; SELECT ?::text")) {
            ParameterMetaData parameters = statement.getParameterMetaData();
            assertEquals(2, parameters.getParameterCount());
            assertEquals(Types.INTEGER, parameters.getParameterType(1));
            assertEquals(Types.VARCHAR, parameters.getParameterType(2));
            assertEquals("int4", parameters.getParameterTypeName(1));
            assertEquals("text", parameters.getParameterTypeName(2));
            assertEquals("java.lang.Integer", parameters.getParameterClassName(1));
            assertEquals("java.lang.String", parameters.getParameterClassName(2));

            ResultSetMetaData meta = statement.getMetaData();
            assertNotNull(meta);
            assertEquals(1, meta.getColumnCount());
            assertEquals(Types.INTEGER, meta.getColumnType(1));
        }
    }
}