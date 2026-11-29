package org.stuntgres.copy;

import java.io.IOException;
import java.io.OutputStream;
import java.sql.SQLException;
import org.stuntgres.PGConnection;
import org.stuntgres.util.ByteStreamWriter;

/**
 * An output stream over a COPY FROM STDIN operation.
 *
 * <p>The stream buffers row data in a byte array of the requested size (65536 by
 * default) and sends it with {@link CopyIn#writeToCopy(byte[], int, int)} when the array
 * is full, on {@link #flush()}, or when the copy ends. {@link #close()} sends the
 * remaining buffer and ends the operation; {@link #endCopy()} may also be called
 * directly. The copy metadata, state and cancel methods delegate.
 *
 * <p>Stream methods wrap an {@link SQLException} in an {@link IOException} and fail
 * after {@link #close()}; the delegated copy methods keep using the operation.
 */
public class PGCopyOutputStream extends OutputStream implements CopyIn {
    private static final int DEFAULT_BUFFER_SIZE = 65536;
    private final CopyIn op;
    private final byte[] copyBuffer;
    private final byte[] singleByte = new byte[1];
    private int at;
    private boolean closed;

    /**
     * Starts a COPY FROM STDIN operation on the connection.
     *
     * @param connection the connection whose COPY API starts the operation
     * @param sql the COPY FROM STDIN statement
     * @throws SQLException when the operation cannot be started
     */
    public PGCopyOutputStream(PGConnection connection, String sql) throws SQLException {
        this(connection, sql, DEFAULT_BUFFER_SIZE);
    }

    /**
     * Starts a COPY FROM STDIN operation on the connection.
     *
     * @param connection the connection whose COPY API starts the operation
     * @param sql the COPY FROM STDIN statement
     * @param bufferSize the number of bytes buffered before a send
     * @throws SQLException when the operation cannot be started
     */
    public PGCopyOutputStream(PGConnection connection, String sql, int bufferSize)
            throws SQLException {
        this(connection.getCopyAPI().copyIn(sql), bufferSize);
    }

    /**
     * Writes to an existing COPY FROM STDIN operation with the default buffer size.
     *
     * @param op the operation to write to
     */
    public PGCopyOutputStream(CopyIn op) {
        this(op, DEFAULT_BUFFER_SIZE);
    }

    /**
     * Writes to an existing COPY FROM STDIN operation.
     *
     * @param op the operation to write to; no state check is performed
     * @param bufferSize the number of bytes buffered before a send
     */
    public PGCopyOutputStream(CopyIn op, int bufferSize) {
        this.op = op;
        this.copyBuffer = new byte[bufferSize];
    }

    private void checkClosed() throws IOException {
        if (closed) {
            throw new IOException("Cannot use a closed COPY output stream.");
        }
    }

    /**
     * Writes one byte, buffering it for the next send.
     *
     * @param b the byte to write, in the range 0 to 255
     * @throws IOException when the byte is out of range, the stream is closed or the
     *         operation fails
     */
    @Override
    public void write(int b) throws IOException {
        checkClosed();
        if (b < 0 || b > 255) {
            throw new IOException("A COPY byte must be between 0 and 255, got " + b + ".");
        }
        singleByte[0] = (byte) b;
        write(singleByte, 0, 1);
    }

    /**
     * Writes a whole buffer, buffering it for the next send.
     *
     * @param b the bytes to write
     * @throws IOException when the stream is closed or the operation fails
     */
    @Override
    public void write(byte[] b) throws IOException {
        write(b, 0, b.length);
    }

    /**
     * Writes a range of a buffer, buffering it for the next send.
     *
     * @param b the buffer holding the bytes
     * @param off the first byte to write
     * @param siz the number of bytes to write
     * @throws IOException when the stream is closed or the operation fails
     */
    @Override
    public void write(byte[] b, int off, int siz) throws IOException {
        checkClosed();
        try {
            writeToCopy(b, off, siz);
        } catch (SQLException problem) {
            throw new IOException("Writing to the COPY operation failed.", problem);
        }
    }

    /**
     * Sends the buffered bytes and flushes the operation; the copy stays open.
     *
     * @throws IOException when the stream is closed or the operation fails
     */
    @Override
    public void flush() throws IOException {
        checkClosed();
        try {
            op.writeToCopy(copyBuffer, 0, at);
            at = 0;
            op.flushCopy();
        } catch (SQLException problem) {
            throw new IOException("Flushing the COPY operation failed.", problem);
        }
    }

    /**
     * Sends the buffered bytes and ends the copy, or only marks the stream closed when
     * the operation is no longer active; a second close does nothing.
     *
     * @throws IOException when ending the copy fails
     */
    @Override
    public void close() throws IOException {
        if (closed) {
            return;
        }
        if (op.isActive()) {
            try {
                endCopy();
            } catch (SQLException problem) {
                throw new IOException("Ending the COPY operation on close failed.", problem);
            }
        }
        closed = true;
    }

    /**
     * Buffers a range of row data, sending the current buffer first when the range
     * would not fit; a range larger than the buffer is sent directly.
     *
     * @param b the buffer holding the row data
     * @param off the first byte to send
     * @param siz the number of bytes to send
     * @throws SQLException when the operation is not active or sending fails
     */
    @Override
    public void writeToCopy(byte[] b, int off, int siz) throws SQLException {
        if (at > 0 && siz > copyBuffer.length - at) {
            op.writeToCopy(copyBuffer, 0, at);
            at = 0;
        }
        if (siz > copyBuffer.length) {
            op.writeToCopy(b, off, siz);
        } else {
            System.arraycopy(b, off, copyBuffer, at, siz);
            at += siz;
        }
    }

    /**
     * Sends the buffered bytes, then the payload of the given writer.
     *
     * @param from the payload source
     * @throws SQLException when the operation is not active or sending fails
     */
    @Override
    public void writeToCopy(ByteStreamWriter from) throws SQLException {
        if (at > 0) {
            op.writeToCopy(copyBuffer, 0, at);
            at = 0;
        }
        op.writeToCopy(from);
    }

    /**
     * Flushes the operation.
     *
     * @throws SQLException when the operation is not active or flushing fails
     */
    @Override
    public void flushCopy() throws SQLException {
        op.flushCopy();
    }

    /**
     * Sends the buffered bytes, ends the copy and returns the handled row count.
     *
     * <p>The buffer position is not reset, so a later write is buffered for the now
     * inactive operation.
     *
     * @return the row count of the COPY command tag, or -1 when the tag has no count
     * @throws SQLException when the operation is not active, the server rejects the data
     *         or ending fails
     */
    @Override
    public long endCopy() throws SQLException {
        if (at > 0) {
            op.writeToCopy(copyBuffer, 0, at);
        }
        op.endCopy();
        return op.getHandledRowCount();
    }

    /**
     * Cancels the copy operation.
     *
     * @throws SQLException when the operation is not active or cancelling fails
     */
    @Override
    public void cancelCopy() throws SQLException {
        op.cancelCopy();
    }

    /**
     * Returns the number of fields of the copied data.
     *
     * @return the field count
     */
    @Override
    public int getFieldCount() {
        return op.getFieldCount();
    }

    /**
     * Returns the overall data format.
     *
     * @return 0 for text, 1 for binary
     */
    @Override
    public int getFormat() {
        return op.getFormat();
    }

    /**
     * Returns the data format of one field.
     *
     * @param field the zero-based field index
     * @return 0 for text, 1 for binary
     */
    @Override
    public int getFieldFormat(int field) {
        return op.getFieldFormat(field);
    }

    /**
     * Returns whether the stream holds a running copy operation.
     *
     * @return true while the operation is active and the stream is not closed
     */
    @Override
    public boolean isActive() {
        return !closed && op.isActive();
    }

    /**
     * Returns the number of rows the server reports as handled.
     *
     * @return -1 while the count is unknown, otherwise the row count
     */
    @Override
    public long getHandledRowCount() {
        return op.getHandledRowCount();
    }
}