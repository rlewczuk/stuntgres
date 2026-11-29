package org.stuntgres.copy;

import java.io.IOException;
import java.io.InputStream;
import java.sql.SQLException;
import java.util.Arrays;
import org.stuntgres.PGConnection;

/**
 * An input stream over a COPY TO STDOUT operation.
 *
 * <p>The stream serves reads from the current row, fetching the next row through
 * {@link CopyOut#readFromCopy()} when it is used up; {@link #available()} is therefore
 * the rest of the current row. The copy metadata, state and cancel methods delegate.
 *
 * <p>Stream methods wrap an {@link SQLException} in an {@link IOException} and fail
 * after {@link #close()}; the delegated copy methods keep using the operation.
 */
public class PGCopyInputStream extends InputStream implements CopyOut {
    private final CopyOut op;
    private byte[] buf;
    private int at;
    private int len;
    private boolean closed;

    /**
     * Starts a COPY TO STDOUT operation on the connection.
     *
     * @param connection the connection whose COPY API starts the operation
     * @param sql the COPY TO STDOUT statement
     * @throws SQLException when the operation cannot be started
     */
    public PGCopyInputStream(PGConnection connection, String sql) throws SQLException {
        this(connection.getCopyAPI().copyOut(sql));
    }

    /**
     * Reads from an existing COPY TO STDOUT operation.
     *
     * @param op the operation to read from; no state check is performed
     */
    public PGCopyInputStream(CopyOut op) {
        this.op = op;
    }

    // Fetches the next row when the current one is used up. The end of the data is
    // remembered with at == -1 so the inactive operation is never asked again.
    private byte[] fill() throws SQLException {
        if (at == -1) {
            return null;
        }
        if (at >= len) {
            buf = op.readFromCopy();
            if (buf == null) {
                at = -1;
                return null;
            }
            at = 0;
            len = buf.length;
        }
        return buf;
    }

    // The stream-method view of fill(): an operation failure becomes an IOException.
    private byte[] fillBuffer() throws IOException {
        try {
            return fill();
        } catch (SQLException problem) {
            throw new IOException("Reading the next row of the copy failed.", problem);
        }
    }

    private void checkClosed() throws IOException {
        if (closed) {
            throw new IOException("Cannot use a closed COPY input stream.");
        }
    }

    /**
     * Returns the bytes left in the current row, or zero before the first read and at
     * the end of the copy.
     *
     * @return the bytes available without fetching another row
     * @throws IOException when the stream is closed
     */
    @Override
    public int available() throws IOException {
        checkClosed();
        return buf != null ? len - at : 0;
    }

    /**
     * Reads one byte of the copy.
     *
     * @return the byte value, or -1 at the end of the copy
     * @throws IOException when the stream is closed or the operation fails
     */
    @Override
    public int read() throws IOException {
        checkClosed();
        byte[] data = fillBuffer();
        return data != null ? (data[at++] & 0xFF) : -1;
    }

    /**
     * Reads up to {@code b.length} bytes of the copy into the buffer.
     *
     * @param b the destination buffer
     * @return the number of bytes read, or -1 at the end of the copy
     * @throws IOException when the stream is closed or the operation fails
     */
    @Override
    public int read(byte[] b) throws IOException {
        return read(b, 0, b.length);
    }

    /**
     * Reads up to {@code siz} bytes into a range of a buffer, filling across rows.
     *
     * @param b the destination buffer
     * @param off the first position in the buffer
     * @param siz the maximum number of bytes to read
     * @return the number of bytes read, or -1 when the copy ended before a byte
     * @throws IOException when the stream is closed or the operation fails
     */
    @Override
    public int read(byte[] b, int off, int siz) throws IOException {
        checkClosed();
        int got = 0;
        byte[] data = fillBuffer();
        for (; got < siz && data != null; data = fillBuffer()) {
            int length = Math.min(siz - got, len - at);
            System.arraycopy(data, at, b, off + got, length);
            at += length;
            got += length;
        }
        return got == 0 && data == null ? -1 : got;
    }

    /**
     * Returns the unread rest of the current row, fetching the next row when the
     * current one is used up.
     *
     * @return the row remainder or next row, or {@code null} at the end of the copy
     * @throws SQLException when the operation is not active or reading fails
     */
    @Override
    public byte[] readFromCopy() throws SQLException {
        byte[] data = fill();
        if (data == null) {
            return null;
        }
        byte[] result = at > 0 ? Arrays.copyOfRange(data, at, len) : data;
        at = len;
        return result;
    }

    /**
     * Returns the unread rest of the current row as one chunk.
     *
     * <p>The {@code block} argument is ignored because only the blocking read exists.
     *
     * @param block whether the read may wait for data; ignored
     * @return the chunk, or {@code null} at the end of the copy
     * @throws SQLException when the operation is not active or reading fails
     */
    @Override
    public byte[] readFromCopy(boolean block) throws SQLException {
        return readFromCopy();
    }

    /**
     * Closes the stream, cancelling an active operation; a second close does nothing.
     *
     * @throws IOException when cancelling the operation fails
     */
    @Override
    public void close() throws IOException {
        if (closed) {
            return;
        }
        if (op.isActive()) {
            try {
                op.cancelCopy();
            } catch (SQLException problem) {
                throw new IOException("Cancelling the copy on close failed.", problem);
            }
        }
        closed = true;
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