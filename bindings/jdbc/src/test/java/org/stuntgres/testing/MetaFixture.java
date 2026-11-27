package org.stuntgres.testing;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Statement;

/** Loads the shared catalog fixture into each test class's isolated database. */
public final class MetaFixture {
    private static final String RESOURCE = "dbmd-fixture.sql";

    private MetaFixture() {
    }

    /**
     * Loads the fixture on a fresh autocommit connection, then closes it.
     *
     * @param db the test class's database
     * @throws SQLException if the connection or fixture SQL fails
     * @throws IOException if the fixture cannot be read or a statement is unterminated
     */
    public static void load(TestDatabase db) throws SQLException, IOException {
        InputStream resource = MetaFixture.class.getResourceAsStream(RESOURCE);
        if (resource == null) {
            throw new IOException("Missing fixture resource " + RESOURCE);
        }
        try (BufferedReader reader = new BufferedReader(
                    new InputStreamReader(resource, StandardCharsets.UTF_8.newDecoder()));
                Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            loadStatements(reader, statement);
        }
    }

    private static void loadStatements(BufferedReader reader, Statement statement)
            throws SQLException, IOException {
        StringBuilder sql = new StringBuilder();
        int lineNumber = 0;
        int startLine = 0;
        for (String line; (line = reader.readLine()) != null; ) {
            lineNumber++;
            if (sql.isEmpty()) {
                if (line.isBlank()) {
                    continue;
                }
                startLine = lineNumber;
            }
            sql.append(line);
            if (line.endsWith(";")) {
                execute(statement, sql.toString(), startLine);
                sql.setLength(0);
            } else {
                sql.append('\n');
            }
        }
        if (!sql.isEmpty()) {
            throw new IOException(RESOURCE + ":" + startLine + ": unterminated statement:\n" + sql);
        }
    }

    private static void execute(Statement statement, String sql, int startLine)
            throws SQLException {
        try {
            statement.execute(sql);
        } catch (SQLException failure) {
            // Roles are cluster-wide; another class can already have created either role.
            String state = failure.getSQLState();
            if (("42710".equals(state) || "23505".equals(state))
                    && (sql.equals("CREATE ROLE md_reader;")
                        || sql.equals("CREATE ROLE md_writer;"))) {
                return;
            }
            failure.addSuppressed(new SQLException(RESOURCE + ":" + startLine
                    + ": failed statement:\n" + sql));
            throw failure;
        }
    }

    /**
     * Creates {@code md_temp} on the supplied session, leaving the connection open.
     *
     * @param connection the connection that will read the temporary table's metadata
     * @throws SQLException if the temporary table cannot be created
     */
    public static void createTemp(Connection connection) throws SQLException {
        try (Statement statement = connection.createStatement()) {
            statement.execute("CREATE TEMP TABLE md_temp (a integer PRIMARY KEY)");
        }
    }
}
