package org.stuntgres.largeobject;

import java.io.IOException;
import java.io.InputStream;
import java.sql.SQLException;

/**
 * A buffered input stream over one large object.
 *
 * <p>The stream reads through a byte buffer whose default size is 512 KiB. An optional
 * limit counts from the position the large object had when the stream first touched it.
 * Marking remembers a position, resetting seeks back to it, and skipping seeks forward.
 * Closing the stream closes the large object.
 */
public class BlobInputStream extends InputStream {
    /** The buffer size used when none is given. */
    private static final int DEFAULT_BUFFER_SIZE = 512 * 1024;

    /** The object this stream reads. */
    private final LargeObject lo;
    /** The largest number of bytes requested in one read; zero ends the stream. */
    private final int maxBufferSize;
    /** The number of bytes the stream may return, or -1 for no limit. */
    private final long limit;
    /** Whether the starting position has been recorded. */
    private boolean initialized;
    /** The object position the stream started at. */
    private long origin;
    /** The number of bytes handed to the caller, counted from the start of the object. */
    private long position;
    /** The object position a reset returns to. */
    private long markPosition;
    /** The most recent buffer contents, or null when nothing is buffered. */
    private byte[] buffer;
    /** The number of bytes already taken from the buffer. */
    private int bufferPosition;
    /** The number of bytes the buffer holds. */
    private int bufferLength;
    /** Whether this stream has been closed. */
    private boolean closed;

    /**
     * Creates a stream over a large object with the default buffer and no limit.
     *
     * @param lo the large object to read
     */
    public BlobInputStream(LargeObject lo) {
        this(lo, DEFAULT_BUFFER_SIZE, -1);
    }

    /**
     * Creates a stream over a large object with the given buffer and no limit.
     *
     * @param lo the large object to read
     * @param bufferSize the buffer size in bytes; zero or less reads nothing
     */
    public BlobInputStream(LargeObject lo, int bufferSize) {
        this(lo, bufferSize, -1);
    }

    /**
     * Creates a stream over a large object with the given buffer and limit.
     *
     * @param lo the large object to read
     * @param bufferSize the buffer size in bytes; zero or less reads nothing
     * @param limit the maximum number of bytes to read, counted from the object position
     *        at the first operation, or -1 for no limit
     */
    public BlobInputStream(LargeObject lo, int bufferSize, long limit) {
        this.lo = lo;
        this.maxBufferSize = Math.max(bufferSize, 0);
        this.limit = limit;
    }

    /**
     * Records the starting position on first use; a failure leaves the stream able to
     * retry.
     *
     * @throws IOException when the position cannot be read
     */
    private void initialize() throws IOException {
        if (initialized) {
            return;
        }
        try {
            origin = lo.tell64();
        } catch (SQLException problem) {
            throw new IOException("Failed to get the large object position.", problem);
        }
        position = origin;
        markPosition = origin;
        initialized = true;
    }

    /** Returns the bytes still available before the limit, or {@code Long.MAX_VALUE}. */
    private long remaining() {
        return limit == -1 ? Long.MAX_VALUE : limit - (position - origin);
    }

    /** Refills the buffer from the object within the limit. */
    private void fill() throws IOException {
        buffer = null;
        bufferPosition = 0;
        bufferLength = 0;
        if (maxBufferSize == 0 || remaining() <= 0) {
            return;
        }
        int want = (int) Math.min((long) maxBufferSize, remaining());
        try {
            buffer = lo.read(want);
        } catch (SQLException problem) {
            throw new IOException("Failed to read from the large object.", problem);
        }
        bufferLength = buffer.length;
    }

    /**
     * Reads one byte.
     *
     * @return the byte as an integer from 0 to 255, or -1 at the limit or end
     * @throws IOException when the stream is closed or the read fails
     */
    @Override
    public int read() throws IOException {
        if (closed) {
            throw new IOException("The stream is closed.");
        }
        initialize();
        if (remaining() <= 0) {
            return -1;
        }
        if (bufferPosition >= bufferLength) {
            fill();
            if (bufferPosition >= bufferLength) {
                return -1;
            }
        }
        position++;
        return buffer[bufferPosition++] & 0xFF;
    }

    /**
     * Reads bytes into a range of the array.
     *
     * @param b the destination buffer
     * @param off the first destination index
     * @param len the maximum number of bytes to read
     * @return the number of bytes read, zero when {@code len} is zero, or -1 at the
     *         limit or end
     * @throws IOException when the stream is closed or the read fails
     * @throws IndexOutOfBoundsException when the range is invalid
     */
    @Override
    public int read(byte[] b, int off, int len) throws IOException {
        if (len == 0) {
            return 0;
        }
        if (closed) {
            throw new IOException("The stream is closed.");
        }
        if (off < 0 || len < 0 || off > b.length - len) {
            throw new IndexOutOfBoundsException();
        }
        initialize();
        if (remaining() <= 0) {
            return -1;
        }
        int want = (int) Math.min((long) len, remaining());
        int copied = 0;
        while (copied < want) {
            if (bufferPosition >= bufferLength) {
                fill();
                if (bufferPosition >= bufferLength) {
                    break;
                }
            }
            int count = Math.min(want - copied, bufferLength - bufferPosition);
            System.arraycopy(buffer, bufferPosition, b, off + copied, count);
            bufferPosition += count;
            copied += count;
            position += count;
        }
        return copied == 0 ? -1 : copied;
    }

    /**
     * Skips bytes by seeking the object forward.
     *
     * @param n the number of bytes to skip
     * @return the number of bytes skipped: zero for a non-positive request or at the
     *         limit, otherwise the request bounded by the limit and the position range
     * @throws IOException when the stream is closed or the seek fails
     */
    @Override
    public long skip(long n) throws IOException {
        if (n <= 0) {
            return 0;
        }
        if (closed) {
            throw new IOException("The stream is closed.");
        }
        initialize();
        long skipped = limit == -1 ? n : Math.min(n, remaining());
        if (skipped <= 0) {
            return 0;
        }
        skipped = Math.min(skipped, Long.MAX_VALUE - position);
        long target = position + skipped;
        try {
            lo.seek64(target, LargeObject.SEEK_SET);
        } catch (SQLException problem) {
            throw new IOException("Failed to seek in the large object.", problem);
        }
        position = target;
        buffer = null;
        bufferPosition = 0;
        bufferLength = 0;
        return skipped;
    }

    /**
     * Remembers the current position for {@link #reset()}.
     *
     * <p>The read limit is ignored, and a closed stream is left unchanged.
     *
     * @param readlimit the ignored read-ahead limit
     */
    @Override
    public void mark(int readlimit) {
        if (closed) {
            return;
        }
        try {
            initialize();
            markPosition = position;
        } catch (IOException ignored) {
            // The next read, skip or reset reports the failure.
        }
    }

    /**
     * Seeks back to the position remembered by {@link #mark(int)}, or to the position
     * the stream started at when no mark was set.
     *
     * @throws IOException when the stream is closed or the seek fails
     */
    @Override
    public void reset() throws IOException {
        if (closed) {
            throw new IOException("The stream is closed.");
        }
        initialize();
        try {
            lo.seek64(markPosition, LargeObject.SEEK_SET);
        } catch (SQLException problem) {
            throw new IOException("Failed to seek in the large object.", problem);
        }
        position = markPosition;
        buffer = null;
        bufferPosition = 0;
        bufferLength = 0;
    }

    /**
     * Reports that marking is supported.
     *
     * @return always {@code true}
     */
    @Override
    public boolean markSupported() {
        return true;
    }

    /**
     * Closes this stream and the large object; a second call does nothing.
     *
     * @throws IOException when closing the large object fails
     */
    @Override
    public void close() throws IOException {
        if (closed) {
            return;
        }
        closed = true;
        try {
            lo.close();
        } catch (SQLException problem) {
            throw new IOException("Failed to close the large object.", problem);
        }
    }
}