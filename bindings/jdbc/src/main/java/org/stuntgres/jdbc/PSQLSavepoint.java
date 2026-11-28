package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.Savepoint;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** A savepoint of this driver: an unnamed id or a named identifier of one connection. */
public class PSQLSavepoint implements Savepoint {
    private static final String UNNAMED_PREFIX = "JDBC_SAVEPOINT_";

    private final boolean named;
    private final int id;
    private final String name;
    private boolean valid = true;

    /**
     * Creates an unnamed savepoint.
     *
     * @param id the id of the savepoint in its connection
     */
    public PSQLSavepoint(int id) {
        named = false;
        this.id = id;
        name = null;
    }

    /**
     * Creates a named savepoint.
     *
     * @param name the name of the savepoint
     */
    public PSQLSavepoint(String name) {
        named = true;
        id = -1;
        this.name = name;
    }

    @Override
    public int getSavepointId() throws SQLException {
        checkValid();
        if (named) {
            throw new PSQLException("A named savepoint has no id.",
                    PSQLState.WRONG_OBJECT_TYPE);
        }
        return id;
    }

    @Override
    public String getSavepointName() throws SQLException {
        checkValid();
        if (!named) {
            throw new PSQLException("An unnamed savepoint has no name.",
                    PSQLState.WRONG_OBJECT_TYPE);
        }
        return name;
    }

    /** Marks this savepoint released: every later accessor raises {@code 3B000}. */
    public void invalidate() {
        valid = false;
    }

    /**
     * Returns the savepoint as the SQL identifier used in its connection.
     *
     * @return {@code JDBC_SAVEPOINT_<id>} for an unnamed savepoint, otherwise the name
     *     as a quoted identifier
     * @throws SQLException when the savepoint has been released
     */
    public String getPGName() throws SQLException {
        checkValid();
        if (named) {
            return quote(name);
        }
        return UNNAMED_PREFIX + id;
    }

    // Validity precedes the named/unnamed check: a released savepoint is 3B000 either way.
    private void checkValid() throws SQLException {
        if (!valid) {
            throw new PSQLException("The savepoint has been released.",
                    PSQLState.INVALID_SAVEPOINT_SPECIFICATION);
        }
    }

    private static String quote(String name) {
        return '"' + name.replace("\"", "\"\"") + '"';
    }
}