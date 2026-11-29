package org.stuntgres.copy;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.Reader;
import java.io.Writer;
import java.nio.charset.StandardCharsets;
import java.sql.SQLException;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.util.ByteStreamWriter;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The COPY API of one connection.
 *
 * <p>A manager only keeps its connection; each operation runs through the connection's
 * COPY state. Use the connection's {@code getCopyAPI()} method to obtain one.
 */
public class CopyManager {
    private static final int DEFAULT_BUFFER_SIZE = 65536;

    private final BaseConnection connection;

    /**
     * Creates the manager for a connection.
     *
     * <p>The constructor only keeps the connection; it performs no state check.
     *
     * @param connection the connection COPY operations run on
     */
    public CopyManager(BaseConnection connection) throws SQLException {
        this.connection = connection;
    }

    /**
     * Starts a COPY FROM STDIN operation.
     *
     * @param sql the COPY statement
     * @return the operation the caller writes rows to
     * @throws SQLException when the statement fails, another copy is active, the
     *         connection is closed, or the statement copies in the other direction
     *         ({@code 42809})
     */
    public CopyIn copyIn(String sql) throws SQLException {
        CopyOperation operation = connection.startCopy(sql);
        if (operation instanceof CopyIn) {
            return (CopyIn) operation;
        }
        throw wrongDirection(operation, "CopyIn");
    }

    /**
     * Starts a COPY TO STDOUT operation.
     *
     * @param sql the COPY statement
     * @return the operation the caller reads rows from
     * @throws SQLException when the statement fails, another copy is active, the
     *         connection is closed, or the statement copies in the other direction
     *         ({@code 42809})
     */
    public CopyOut copyOut(String sql) throws SQLException {
        CopyOperation operation = connection.startCopy(sql);
        if (operation instanceof CopyOut) {
            return (CopyOut) operation;
        }
        throw wrongDirection(operation, "CopyOut");
    }

    /**
     * Copies the characters of a reader with the default buffer size.
     *
     * @param sql the COPY FROM STDIN statement
     * @param from the character source
     * @return the number of rows the server reports as handled
     * @throws SQLException when starting, sending or ending the copy fails
     * @throws IOException when reading from the source fails
     */
    public long copyIn(String sql, Reader from) throws SQLException, IOException {
        return copyIn(sql, from, DEFAULT_BUFFER_SIZE);
    }

    /**
     * Copies the characters of a reader in chunks of the given size.
     *
     * <p>Each chunk is encoded as UTF-8 before it is sent.
     *
     * @param sql the COPY FROM STDIN statement
     * @param from the character source
     * @param bufferSize the number of characters per chunk
     * @return the number of rows the server reports as handled
     * @throws SQLException when starting, sending or ending the copy fails
     * @throws IOException when reading from the source fails
     */
    public long copyIn(String sql, Reader from, int bufferSize)
            throws SQLException, IOException {
        CopyIn in = copyIn(sql);
        try {
            char[] chars = new char[bufferSize];
            int read;
            while ((read = from.read(chars)) >= 0) {
                if (read > 0) {
                    byte[] bytes = new String(chars, 0, read).getBytes(StandardCharsets.UTF_8);
                    in.writeToCopy(bytes, 0, bytes.length);
                }
            }
            return in.endCopy();
        } catch (SQLException | IOException | RuntimeException | Error primary) {
            cancel(in, primary);
            throw primary;
        }
    }

    /**
     * Copies the bytes of an input stream with the default buffer size.
     *
     * @param sql the COPY FROM STDIN statement
     * @param from the byte source
     * @return the number of rows the server reports as handled
     * @throws SQLException when starting, sending or ending the copy fails
     * @throws IOException when reading from the source fails
     */
    public long copyIn(String sql, InputStream from) throws SQLException, IOException {
        return copyIn(sql, from, DEFAULT_BUFFER_SIZE);
    }

    /**
     * Copies the bytes of an input stream in chunks of the given size.
     *
     * @param sql the COPY FROM STDIN statement
     * @param from the byte source
     * @param bufferSize the number of bytes per chunk
     * @return the number of rows the server reports as handled
     * @throws SQLException when starting, sending or ending the copy fails
     * @throws IOException when reading from the source fails
     */
    public long copyIn(String sql, InputStream from, int bufferSize)
            throws SQLException, IOException {
        CopyIn in = copyIn(sql);
        try {
            byte[] bytes = new byte[bufferSize];
            int read;
            while ((read = from.read(bytes)) >= 0) {
                if (read > 0) {
                    in.writeToCopy(bytes, 0, read);
                }
            }
            return in.endCopy();
        } catch (SQLException | IOException | RuntimeException | Error primary) {
            cancel(in, primary);
            throw primary;
        }
    }

    /**
     * Copies the payload of a byte stream writer.
     *
     * <p>The {@link IOException} is declared to match the mirrored signature; a failing
     * payload is reported by the operation itself as {@code 08006}.
     *
     * @param sql the COPY FROM STDIN statement
     * @param from the payload source
     * @return the number of rows the server reports as handled
     * @throws SQLException when starting, sending or ending the copy fails
     * @throws IOException declared for the mirrored signature; this method does not
     *         throw it directly
     */
    public long copyIn(String sql, ByteStreamWriter from) throws SQLException, IOException {
        CopyIn in = copyIn(sql);
        try {
            in.writeToCopy(from);
            return in.endCopy();
        } catch (SQLException | RuntimeException | Error primary) {
            cancel(in, primary);
            throw primary;
        }
    }

    /**
     * Copies the rows of a COPY TO STDOUT operation to a writer.
     *
     * <p>Each row is decoded as UTF-8. The destination is neither flushed nor closed.
     *
     * @param sql the COPY TO STDOUT statement
     * @param to the character destination
     * @return the number of rows the server reported as handled
     * @throws SQLException when starting, reading or ending the copy fails
     * @throws IOException when writing to the destination fails
     */
    public long copyOut(String sql, Writer to) throws SQLException, IOException {
        CopyOut out = copyOut(sql);
        try {
            byte[] row;
            while ((row = out.readFromCopy()) != null) {
                to.write(new String(row, StandardCharsets.UTF_8));
            }
            return out.getHandledRowCount();
        } catch (SQLException | IOException | RuntimeException | Error primary) {
            cancel(out, primary);
            throw primary;
        }
    }

    /**
     * Copies the rows of a COPY TO STDOUT operation to an output stream.
     *
     * <p>The destination is neither flushed nor closed.
     *
     * @param sql the COPY TO STDOUT statement
     * @param to the byte destination
     * @return the number of rows the server reported as handled
     * @throws SQLException when starting, reading or ending the copy fails
     * @throws IOException when writing to the destination fails
     */
    public long copyOut(String sql, OutputStream to) throws SQLException, IOException {
        CopyOut out = copyOut(sql);
        try {
            byte[] row;
            while ((row = out.readFromCopy()) != null) {
                to.write(row);
            }
            return out.getHandledRowCount();
        } catch (SQLException | IOException | RuntimeException | Error primary) {
            cancel(out, primary);
            throw primary;
        }
    }

    private static PSQLException wrongDirection(CopyOperation operation, String requested) {
        PSQLException wrong = new PSQLException(
                "Requested " + requested + " but got " + operation.getClass().getName(),
                PSQLState.WRONG_OBJECT_TYPE);
        cancel(operation, wrong);
        return wrong;
    }

    private static void cancel(CopyOperation operation, Throwable primary) {
        try {
            if (operation.isActive()) {
                operation.cancelCopy();
            }
        } catch (Throwable secondary) {
            if (secondary != primary) {
                try {
                    primary.addSuppressed(secondary);
                } catch (Throwable ignored) {
                    // Suppression is best effort; the primary is rethrown.
                }
            }
        }
    }
}