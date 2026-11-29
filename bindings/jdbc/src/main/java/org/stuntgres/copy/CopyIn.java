package org.stuntgres.copy;

import java.sql.SQLException;
import org.stuntgres.util.ByteStreamWriter;

/**
 * A COPY operation that sends rows from the client to the server.
 *
 * <p>The caller writes the row data with {@link #writeToCopy(byte[], int, int)} or
 * {@link #writeToCopy(ByteStreamWriter)} and finishes the operation with
 * {@link #endCopy()}. The data must use the formats reported by
 * {@link CopyOperation#getFormat()} and {@link CopyOperation#getFieldFormat(int)}.
 * An operation that should not run to completion is stopped with
 * {@link #cancelCopy()}.
 */
public interface CopyIn extends CopyOperation {
    /**
     * Sends a range of a row buffer to the server.
     *
     * @param buf the buffer holding the data
     * @param off the first byte to send
     * @param siz the number of bytes to send
     * @throws SQLException when the operation is not active ({@code 55000}) or the
     *         data cannot be sent
     */
    void writeToCopy(byte[] buf, int off, int siz) throws SQLException;

    /**
     * Sends the payload of the given writer to the server.
     *
     * @param from the payload source
     * @throws SQLException when the operation is not active ({@code 55000}), the writer
     *         fails ({@code 08006}) or the data cannot be sent
     */
    void writeToCopy(ByteStreamWriter from) throws SQLException;

    /**
     * Makes the data written so far available to the server.
     *
     * @throws SQLException when the operation is not active ({@code 55000}) or flushing
     *         fails
     */
    void flushCopy() throws SQLException;

    /**
     * Ends the copy and returns the number of rows the server reports as handled.
     *
     * @return the row count of the COPY command tag, or -1 when the tag has no count
     * @throws SQLException when the operation is not active ({@code 55000}), the server
     *         rejects the data or ending fails
     */
    long endCopy() throws SQLException;
}