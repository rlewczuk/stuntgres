package org.stuntgres.largeobject;

import java.io.IOException;
import java.io.OutputStream;
import java.sql.SQLException;

/**
 * A buffered output stream to one large object.
 *
 * <p>Bytes are collected in a fixed buffer and written when it is full, on
 * {@link #flush()} and on {@link #close()}. Closing the stream closes the large object;
 * a later write or flush fails with an {@link IOException}.
 */
public class BlobOutputStream extends OutputStream {
    /** The buffer size used when none is given. */
    private static final int DEFAULT_BUFFER_SIZE = 512 * 1024;

    /** The object this stream writes. */
    private final LargeObject lo;
    /** The fixed buffer that holds bytes until they are sent. */
    private final byte[] buffer;
    /** The number of bytes at the start of the buffer waiting to be sent. */
    private int used;
    /** Whether this stream has been closed. */
    private boolean closed;

    /**
     * Creates a stream over a large object with the default buffer.
     *
     * @param lo the large object to write
     */
    public BlobOutputStream(LargeObject lo) {
        this(lo, DEFAULT_BUFFER_SIZE);
    }

    /**
     * Creates a stream over a large object with the given buffer.
     *
     * @param lo the large object to write
     * @param bufferSize the buffer size in bytes; zero or less buffers one byte
     */
    public BlobOutputStream(LargeObject lo, int bufferSize) {
        this.lo = lo;
        this.buffer = new byte[Math.max(bufferSize, 1)];
    }

    /**
     * Writes the buffered bytes to the object, leaving the buffer empty even when the
     * write fails.
     *
     * @throws IOException when the write fails
     */
    private void send() throws IOException {
        if (used == 0) {
            return;
        }
        int count = used;
        used = 0;
        try {
            lo.write(buffer, 0, count);
        } catch (SQLException problem) {
            throw new IOException("Failed to write to the large object.", problem);
        }
    }

    /**
     * Writes one byte, sending the buffer first when it is full.
     *
     * @param b the byte
     * @throws IOException when the stream is closed or the write fails
     */
    @Override
    public void write(int b) throws IOException {
        if (closed) {
            throw new IOException("The stream is closed.");
        }
        if (used == buffer.length) {
            send();
        }
        buffer[used] = (byte) b;
        used++;
    }

    /**
     * Writes a range of the array, sending the buffer whenever it fills.
     *
     * @param b the source bytes
     * @param off the first source index
     * @param len the number of bytes to write
     * @throws IOException when the stream is closed or the write fails
     * @throws IndexOutOfBoundsException when the range is invalid
     */
    @Override
    public void write(byte[] b, int off, int len) throws IOException {
        if (closed) {
            throw new IOException("The stream is closed.");
        }
        if (off < 0 || len < 0 || off > b.length - len) {
            throw new IndexOutOfBoundsException();
        }
        while (len > 0) {
            if (used == buffer.length) {
                send();
            }
            int count = Math.min(len, buffer.length - used);
            System.arraycopy(b, off, buffer, used, count);
            used += count;
            off += count;
            len -= count;
        }
    }

    /**
     * Sends the buffered bytes to the object.
     *
     * @throws IOException when the stream is closed or the write fails
     */
    @Override
    public void flush() throws IOException {
        if (closed) {
            throw new IOException("The stream is closed.");
        }
        send();
    }

    /**
     * Sends the buffered bytes, closes the large object and closes this stream; a
     * second call does nothing. Failures from sending and closing are combined, and the
     * object is closed only once.
     *
     * @throws IOException when sending or closing fails; the first failure is thrown
     */
    @Override
    public void close() throws IOException {
        if (closed) {
            return;
        }
        IOException failure = null;
        try {
            send();
        } catch (IOException problem) {
            failure = problem;
        }
        try {
            lo.close();
        } catch (SQLException problem) {
            IOException wrapped = new IOException(
                    "Failed to close the large object " + lo.getLongOID() + ".", problem);
            if (failure == null) {
                failure = wrapped;
            } else {
                failure.addSuppressed(wrapped);
            }
        } finally {
            closed = true;
        }
        if (failure != null) {
            throw failure;
        }
    }
}