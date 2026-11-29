package org.stuntgres.largeobject;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Arrays;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.util.ByteStreamTarget;
import org.stuntgres.util.ByteStreamWriter;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * A handle to one PostgreSQL large object over the SQL functions of {@code pg_catalog}.
 * Every method runs one prepared statement; the descriptor lives as long as its
 * transaction. Closing is idempotent.
 */
public class LargeObject implements AutoCloseable {
    /** Seek from the start of the object. */
    public static final int SEEK_SET = 0;
    /** Seek from the current position. */
    public static final int SEEK_CUR = 1;
    /** Seek from the end of the object. */
    public static final int SEEK_END = 2;
    private static final String SQL_OPEN = "SELECT pg_catalog.lo_open(?::oid, ?)";
    private static final String SQL_CLOSE = "SELECT pg_catalog.lo_close(?)";
    private static final String SQL_READ = "SELECT pg_catalog.loread(?, ?)";
    private static final String SQL_WRITE = "SELECT pg_catalog.lowrite(?, ?)";
    private static final String SQL_SEEK = "SELECT pg_catalog.lo_lseek64(?, ?, ?)";
    private static final String SQL_TELL = "SELECT pg_catalog.lo_tell64(?)";
    private static final String SQL_TRUNCATE = "SELECT pg_catalog.lo_truncate64(?, ?)";
    private static final byte[] EMPTY_BYTE_ARRAY = new byte[0];
    private static final int WRITE_CHUNK_SIZE = 1024 * 1024;
    private static final int DEFAULT_STREAM_BUFFER_SIZE = 512 * 1024;
    private final BaseConnection connection;
    private final long oid;
    private final int mode;
    private final int fd;
    private final boolean commitOnClose;
    private BlobOutputStream os;
    private boolean closed;

    /**
     * Opens the object with the given mode inside the connection's transaction.
     * @param connection the connection holding the transaction
     * @param oid the object identifier
     * @param mode PostgreSQL's {@code INV_READ}, {@code INV_WRITE} or both
     * @param commitOnClose whether {@link #close()} commits the transaction
     * @throws SQLException when the object cannot be opened or the connection fails
     */
    public LargeObject(BaseConnection connection, long oid, int mode, boolean commitOnClose)
            throws SQLException {
        this.connection = connection;
        this.oid = oid;
        this.mode = mode;
        this.commitOnClose = commitOnClose;
        this.fd = queryInt(SQL_OPEN, statement -> {
            statement.setLong(1, oid);
            statement.setInt(2, mode);
        });
    }

    @FunctionalInterface
    private interface Binder {
        void bind(PreparedStatement statement) throws SQLException;
    }

    /**
     * Opens a second descriptor at position zero; it never commits on close.
     * @return the new handle, which the caller closes
     * @throws SQLException when the object is closed ({@code 55000}) or cannot be opened
     */
    public LargeObject copy() throws SQLException {
        checkClosed();
        return new LargeObject(connection, oid, mode, false);
    }

    /**
     * Returns the object identifier as an {@code int}.
     * @return the object identifier, narrowed to 32 bits
     * @deprecated use {@link #getLongOID()} instead
     */
    @Deprecated
    public int getOID() {
        return (int) oid;
    }

    /** Returns the object identifier.
     * @return the object identifier
     */
    public long getLongOID() {
        return oid;
    }

    /**
     * Flushes the cached output stream, closes the descriptor, and commits when requested;
     * a second call does nothing, and nothing is committed after a failure.
     * @throws SQLException when the flush, close or commit fails
     */
    @Override
    public void close() throws SQLException {
        if (closed) {
            return;
        }
        SQLException failure = null;
        BlobOutputStream stream = os;
        if (stream != null) {
            try {
                stream.flush();
            } catch (IOException problem) {
                failure = new PSQLException("Failed to flush the large object output stream.",
                        PSQLState.DATA_ERROR, problem);
            } finally {
                os = null;
            }
        }
        closed = true;
        try {
            execute(SQL_CLOSE, statement -> statement.setInt(1, fd));
        } catch (SQLException problem) {
            if (failure == null) {
                failure = problem;
            } else {
                failure.addSuppressed(problem);
            }
        }
        if (failure == null && commitOnClose) {
            connection.commit();
        }
        if (failure != null) {
            throw failure;
        }
    }

    /**
     * Reads up to the given number of bytes at the current position.
     * @param len the number of bytes to request
     * @return the bytes read; empty at the end of the object
     * @throws SQLException when the object is closed ({@code 55000}) or the read fails
     */
    public byte[] read(int len) throws SQLException {
        checkClosed();
        return queryBytes(SQL_READ, statement -> {
            statement.setInt(1, fd);
            statement.setInt(2, len);
        });
    }

    /**
     * Reads up to {@code len} bytes into a range of the buffer with one server call.
     * @param buf the destination buffer
     * @param off the first destination index
     * @param len the maximum number of bytes to read
     * @return the number of bytes copied, zero at the end of the object
     * @throws SQLException when the object is closed ({@code 55000}) or the read fails
     */
    public int read(byte[] buf, int off, int len) throws SQLException {
        byte[] bytes = read(len);
        int count = Math.min(len, bytes.length);
        System.arraycopy(bytes, 0, buf, off, count);
        return count;
    }

    /**
     * Writes the whole array at the current position.
     * @param buf the bytes to write
     * @throws SQLException when the object is closed ({@code 55000}) or the write fails
     */
    public void write(byte[] buf) throws SQLException {
        write(buf, 0, buf.length);
    }

    /**
     * Writes a range of the array in chunks of at most one MiB.
     * @param buf the source bytes
     * @param off the first source index
     * @param len the number of bytes to write
     * @throws SQLException when the object is closed ({@code 55000}) or the write fails
     * @throws IndexOutOfBoundsException when the range is invalid
     */
    public void write(byte[] buf, int off, int len) throws SQLException {
        checkClosed();
        if (off < 0 || len < 0 || off > buf.length - len) {
            throw new IndexOutOfBoundsException();
        }
        for (int at = off; at < off + len; at += WRITE_CHUNK_SIZE) {
            lowrite(Arrays.copyOfRange(buf, at, Math.min(at + WRITE_CHUNK_SIZE, off + len)));
        }
    }

    /**
     * Writes exactly {@code getLength()} bytes of the writer in chunks of at most one MiB.
     * A longer writer is refused; a shorter one is padded with zero bytes.
     * @param writer the payload source
     * @throws SQLException when the object is closed ({@code 55000}), the writer fails
     *         ({@code 58030}) or a write fails
     */
    public void write(ByteStreamWriter writer) throws SQLException {
        checkClosed();
        WriterTarget target = new WriterTarget(writer.getLength());
        try {
            writer.writeTo(target);
        } catch (IOException problem) {
            if (target.failure != null) {
                target.failure.addSuppressed(problem);
                throw target.failure;
            }
            throw new PSQLException("Failed to read the data to write.",
                    PSQLState.IO_ERROR, problem);
        }
        target.finish();
    }

    /**
     * Moves the position relative to the given origin, using a 32-bit offset.
     * @param pos the offset
     * @param ref {@link #SEEK_SET}, {@link #SEEK_CUR} or {@link #SEEK_END}
     * @throws SQLException when the object is closed ({@code 55000}) or the seek fails
     */
    public void seek(int pos, int ref) throws SQLException {
        checkClosed();
        queryLong(SQL_SEEK, statement -> {
            statement.setInt(1, fd);
            statement.setLong(2, pos);
            statement.setInt(3, ref);
        });
    }

    /**
     * Moves the position relative to the given origin, using a 64-bit offset.
     * @param pos the offset
     * @param ref {@link #SEEK_SET}, {@link #SEEK_CUR} or {@link #SEEK_END}
     * @throws SQLException when the object is closed ({@code 55000}) or the seek fails
     */
    public void seek64(long pos, int ref) throws SQLException {
        checkClosed();
        queryLong(SQL_SEEK, statement -> {
            statement.setInt(1, fd);
            statement.setLong(2, pos);
            statement.setInt(3, ref);
        });
    }

    /**
     * Moves the position to an absolute 32-bit offset.
     * @param pos the new position from the start
     * @throws SQLException when the object is closed ({@code 55000}) or the seek fails
     */
    public void seek(int pos) throws SQLException {
        seek(pos, SEEK_SET);
    }

    /**
     * Returns the current position as an {@code int}.
     * @return the position, narrowed to 32 bits
     * @throws SQLException when the object is closed ({@code 55000}) or the query fails
     */
    public int tell() throws SQLException {
        return (int) tell64();
    }

    /**
     * Returns the current position.
     * @return the position
     * @throws SQLException when the object is closed ({@code 55000}) or the query fails
     */
    public long tell64() throws SQLException {
        checkClosed();
        return queryLong(SQL_TELL, statement -> statement.setInt(1, fd));
    }

    /**
     * Returns the size as an {@code int}, leaving the position where it was.
     * @return the size, narrowed to 32 bits
     * @throws SQLException when the object is closed ({@code 55000}) or the query fails
     */
    public int size() throws SQLException {
        return (int) size64();
    }

    /**
     * Returns the size, leaving the position where it was.
     * @return the size
     * @throws SQLException when the object is closed ({@code 55000}) or the query fails
     */
    public long size64() throws SQLException {
        checkClosed();
        long position = tell64();
        seek64(0, SEEK_END);
        long size = tell64();
        seek64(position, SEEK_SET);
        return size;
    }

    /**
     * Truncates or extends the object to the given length, using a 32-bit length.
     * @param len the new length
     * @throws SQLException when the object is closed ({@code 55000}) or the truncate fails
     */
    public void truncate(int len) throws SQLException {
        truncate64(len);
    }

    /**
     * Truncates or extends the object to the given length; new bytes are zero.
     * @param len the new length
     * @throws SQLException when the object is closed ({@code 55000}) or the truncate fails
     */
    public void truncate64(long len) throws SQLException {
        checkClosed();
        execute(SQL_TRUNCATE, statement -> {
            statement.setInt(1, fd);
            statement.setLong(2, len);
        });
    }

    /** Returns an input stream over the object; owned by LOB-02-STREAMS.
     * @return the stream
     * @throws SQLException when the object is closed ({@code 55000})
     */
    public InputStream getInputStream() throws SQLException {
        checkClosed();
        return new BlobInputStream(this);
    }

    /** Returns an input stream with the default 512 KiB buffer; owned by LOB-02-STREAMS.
     * @param limit the maximum number of bytes to read
     * @return the stream
     * @throws SQLException when the object is closed ({@code 55000})
     */
    public InputStream getInputStream(long limit) throws SQLException {
        checkClosed();
        return new BlobInputStream(this, DEFAULT_STREAM_BUFFER_SIZE, limit);
    }

    /** Returns an input stream with the given buffer size; owned by LOB-02-STREAMS.
     * @param bufferSize the buffer size in bytes
     * @param limit the maximum number of bytes to read
     * @return the stream
     * @throws SQLException when the object is closed ({@code 55000})
     */
    public InputStream getInputStream(int bufferSize, long limit) throws SQLException {
        checkClosed();
        return new BlobInputStream(this, bufferSize, limit);
    }

    /**
     * Returns the cached output stream of the object.
     * @return the stream
     * @throws SQLException when the object is closed ({@code 55000})
     */
    public OutputStream getOutputStream() throws SQLException {
        checkClosed();
        if (os == null) {
            os = new BlobOutputStream(this);
        }
        return os;
    }

    private void checkClosed() throws SQLException {
        if (closed) {
            throw new PSQLException("The large object is closed.",
                    PSQLState.OBJECT_NOT_IN_STATE);
        }
    }

    private long queryLong(String sql, Binder binder) throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement(sql)) {
            binder.bind(statement);
            try (ResultSet result = statement.executeQuery()) {
                result.next();
                return result.getLong(1);
            }
        }
    }

    private int queryInt(String sql, Binder binder) throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement(sql)) {
            binder.bind(statement);
            try (ResultSet result = statement.executeQuery()) {
                result.next();
                return result.getInt(1);
            }
        }
    }

    private byte[] queryBytes(String sql, Binder binder) throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement(sql)) {
            binder.bind(statement);
            try (ResultSet result = statement.executeQuery()) {
                result.next();
                byte[] value = result.getBytes(1);
                return value == null ? EMPTY_BYTE_ARRAY : value;
            }
        }
    }

    private void execute(String sql, Binder binder) throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement(sql)) {
            binder.bind(statement);
            try (ResultSet result = statement.executeQuery()) {
                result.next();
            }
        }
    }

    private void lowrite(byte[] data) throws SQLException {
        execute(SQL_WRITE, statement -> {
            statement.setInt(1, fd);
            statement.setBytes(2, data);
        });
    }

    private final class WriterTarget extends OutputStream implements ByteStreamTarget {
        private final int length;
        private final byte[] buffer;
        private int used;
        private int written;
        private SQLException failure;

        private WriterTarget(int length) {
            this.length = length;
            this.buffer = new byte[Math.min(WRITE_CHUNK_SIZE, Math.max(length, 1))];
        }

        @Override
        public OutputStream getOutputStream() {
            return this;
        }

        @Override
        public void write(int value) throws IOException {
            checkCapacity(1);
            buffer[used] = (byte) value;
            used++;
            written++;
            if (used == buffer.length) {
                flushChunk();
            }
        }

        @Override
        public void write(byte[] data, int off, int len) throws IOException {
            if (off < 0 || len < 0 || off > data.length - len) {
                throw new IndexOutOfBoundsException();
            }
            checkCapacity(len);
            for (int at = off, end = off + len; at < end;) {
                int count = Math.min(end - at, buffer.length - used);
                System.arraycopy(data, at, buffer, used, count);
                used += count;
                written += count;
                at += count;
                if (used == buffer.length) {
                    flushChunk();
                }
            }
        }

        private void checkCapacity(int count) throws IOException {
            if (written + count > length) {
                throw new IOException("The writer supplies more than the declared " + length
                        + " bytes.");
            }
        }

        private void flushChunk() throws IOException {
            if (used == 0) {
                return;
            }
            byte[] chunk = Arrays.copyOf(buffer, used);
            used = 0;
            try {
                lowrite(chunk);
            } catch (SQLException problem) {
                failure = problem;
                throw new IOException("Failed to write the large object data.", problem);
            }
        }

        private void finish() throws SQLException {
            try {
                while (written < length) {
                    write(0);
                }
                flushChunk();
            } catch (IOException problem) {
                if (failure != null) {
                    failure.addSuppressed(problem);
                    throw failure;
                }
                throw new PSQLException("Failed to read the data to write.",
                        PSQLState.IO_ERROR, problem);
            }
        }
    }
}
