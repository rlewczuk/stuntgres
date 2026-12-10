package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.OutputStream;
import java.sql.Blob;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.largeobject.LargeObject;
import org.stuntgres.largeobject.LargeObjectManager;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Shared state of a JDBC large-object value: the connection, the object identifier,
 * the lazily opened descriptor and the descriptors owned by streams. The class is
 * package-private and does not implement {@link Blob} or {@code Clob}; the concrete
 * public classes do.
 */
abstract class LobBase {
    private static final int SCAN_CHUNK = 8192;

    private final BaseConnection connection;
    private final long oid;
    private LargeObject currentLo;
    private boolean currentLoIsWriteable;
    private List<LargeObject> subLOs = new ArrayList<>();

    /**
     * Creates the shared state without opening the object.
     *
     * @param connection the connection the object lives in
     * @param oid the object identifier
     */
    LobBase(BaseConnection connection, long oid) {
        this.connection = connection;
        this.oid = oid;
    }

    /**
     * Closes the current descriptor and every sub-descriptor; a second call does nothing.
     * The state is cleared first, so a failing close still leaves the object freed.
     *
     * @throws SQLException if a close fails
     */
    public void free() throws SQLException {
        LargeObject current = currentLo;
        List<LargeObject> subs = subLOs;
        currentLo = null;
        currentLoIsWriteable = false;
        subLOs = null;
        SQLException failure = null;
        if (current != null) {
            try {
                current.close();
            } catch (SQLException problem) {
                failure = problem;
            }
        }
        if (subs != null) {
            for (LargeObject sub : subs) {
                try {
                    sub.close();
                } catch (SQLException problem) {
                    if (failure == null) {
                        failure = problem;
                    } else {
                        Errors.suppress(failure, problem);
                    }
                }
            }
        }
        if (failure != null) {
            throw failure;
        }
    }

    /**
     * Raises 55000 after {@link #free()}.
     *
     * @throws SQLException with SQLState 55000 when the object was freed
     */
    final void checkFreed() throws SQLException {
        if (subLOs == null) {
            throw new PSQLException("This large object was freed.",
                    PSQLState.OBJECT_NOT_IN_STATE);
        }
    }

    /**
     * Returns the object identifier.
     *
     * @return the object identifier
     */
    final long oid() {
        return oid;
    }

    /**
     * Truncates the object to the given length.
     *
     * @param len the new length
     * @throws SQLException if the length is negative or the server fails
     */
    public void truncate(long len) throws SQLException {
        checkFreed();
        if (len < 0) {
            throw new PSQLException("Cannot truncate a large object to a negative length.",
                    PSQLState.INVALID_PARAMETER_VALUE);
        }
        lo(true).truncate64(len);
    }

    /**
     * Returns the object's length.
     *
     * @return the length in bytes
     * @throws SQLException if the object was freed or the server fails
     */
    public long length() throws SQLException {
        checkFreed();
        return lo(false).size64();
    }

    /**
     * Reads a range starting at a 1-based position.
     *
     * @param pos the 1-based position
     * @param length the maximum number of bytes to read
     * @return the bytes read, possibly fewer than requested
     * @throws SQLException if the position is invalid or the server fails
     */
    public byte[] getBytes(long pos, int length) throws SQLException {
        assertPosition(pos);
        LargeObject object = lo(false);
        object.seek64(pos - 1, LargeObject.SEEK_SET);
        return object.read(length);
    }

    /**
     * Returns a stream over the whole object.
     *
     * @return a stream over a descriptor of its own
     * @throws SQLException if the object was freed or the server fails
     */
    public InputStream getBinaryStream() throws SQLException {
        checkFreed();
        LargeObject sub = lo(false).copy();
        addSubLO(sub);
        sub.seek64(0, LargeObject.SEEK_SET);
        return sub.getInputStream();
    }

    /**
     * Returns a stream that writes at a 1-based position.
     *
     * @param pos the 1-based position
     * @return a stream over a descriptor of its own
     * @throws SQLException if the position is invalid or the server fails
     */
    public OutputStream setBinaryStream(long pos) throws SQLException {
        assertPosition(pos);
        LargeObject sub = lo(true).copy();
        addSubLO(sub);
        sub.seek64(pos - 1, LargeObject.SEEK_SET);
        return sub.getOutputStream();
    }

    /**
     * Finds a pattern at or after a 1-based start. The returned position is relative to
     * the start, and a partial match is not retried at its mismatching byte.
     *
     * @param pattern the bytes to find
     * @param start the 1-based position to start at
     * @return the relative position, or -1 when absent
     * @throws SQLException if the start is invalid or the server fails
     */
    public long position(byte[] pattern, long start) throws SQLException {
        assertPosition(start, pattern.length);
        if (pattern.length == 0) {
            return -1;
        }
        LargeObject object = lo(false);
        object.seek64(start - 1, LargeObject.SEEK_SET);
        int matched = 0;
        long candidate = 1;
        long position = 1;
        while (true) {
            byte[] chunk = object.read(SCAN_CHUNK);
            if (chunk.length == 0) {
                return -1;
            }
            for (byte value : chunk) {
                if (value == pattern[matched]) {
                    if (matched == 0) {
                        candidate = position;
                    }
                    matched++;
                    if (matched == pattern.length) {
                        return candidate;
                    }
                } else {
                    matched = 0;
                }
                position++;
            }
        }
    }

    /**
     * Finds another blob's bytes at or after a 1-based start.
     *
     * @param pattern the blob whose bytes are searched for
     * @param start the 1-based position to start at
     * @return the relative position, or -1 when absent
     * @throws SQLException if the start is invalid or the server fails
     */
    public long position(Blob pattern, long start) throws SQLException {
        return position(pattern.getBytes(1, (int) pattern.length()), start);
    }

    /**
     * Validates a 1-based position.
     *
     * @param pos the position
     * @throws SQLException with SQLState 22023 when the position is out of range
     */
    void assertPosition(long pos) throws SQLException {
        assertPosition(pos, 0);
    }

    /**
     * Validates a 1-based position and a following length.
     *
     * @param pos the position
     * @param len the number of bytes after the position
     * @throws SQLException with SQLState 22023 when the range is out of bounds
     */
    void assertPosition(long pos, long len) throws SQLException {
        checkFreed();
        if (pos < 1) {
            throw new PSQLException("Large object positions start at 1.",
                    PSQLState.INVALID_PARAMETER_VALUE);
        }
        if (pos - 1 > Integer.MAX_VALUE - len) {
            throw new PSQLException("A large object position cannot exceed 2147483647.",
                    PSQLState.INVALID_PARAMETER_VALUE);
        }
    }

    /**
     * Records a descriptor owned by a stream so {@link #free()} closes it. The caller
     * has already checked the freed state.
     *
     * @param subLo the descriptor to record
     */
    void addSubLO(LargeObject subLo) {
        subLOs.add(subLo);
    }

    /**
     * Returns the shared descriptor, opening or reopening it for the requested mode.
     *
     * @param forWrite whether the caller intends to write
     * @return the shared descriptor
     * @throws SQLException if the object was freed or autocommit refuses the open
     */
    final LargeObject lo(boolean forWrite) throws SQLException {
        checkFreed();
        if (currentLo == null) {
            LargeObjectManager manager = connection.getLargeObjectAPI();
            currentLo = manager.open(oid, forWrite ? LargeObjectManager.READWRITE
                    : LargeObjectManager.READ);
            currentLoIsWriteable = forWrite;
            return currentLo;
        }
        if (forWrite && !currentLoIsWriteable) {
            long position = currentLo.tell64();
            LargeObjectManager manager = connection.getLargeObjectAPI();
            LargeObject writeable = manager.open(oid, LargeObjectManager.READWRITE);
            subLOs.add(currentLo);
            currentLo = writeable;
            currentLoIsWriteable = true;
            if (position != 0) {
                writeable.seek64(position, LargeObject.SEEK_SET);
            }
        }
        return currentLo;
    }
}