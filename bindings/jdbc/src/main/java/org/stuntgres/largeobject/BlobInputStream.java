package org.stuntgres.largeobject;

import java.io.IOException;
import java.io.InputStream;

/** An input stream over a large object. Owned by LOB-02-STREAMS. */
public class BlobInputStream extends InputStream {
    /**
     * Creates a stream with the default buffer.
     *
     * @param lo the large object to read
     */
    public BlobInputStream(LargeObject lo) {
    }

    /**
     * Creates a stream with the given buffer size.
     *
     * @param lo the large object to read
     * @param bufferSize the buffer size in bytes
     */
    public BlobInputStream(LargeObject lo, int bufferSize) {
    }

    /**
     * Creates a stream with the given buffer size and read limit.
     *
     * @param lo the large object to read
     * @param bufferSize the buffer size in bytes
     * @param limit the maximum number of bytes to read
     */
    public BlobInputStream(LargeObject lo, int bufferSize, long limit) {
    }

    /**
     * Reads one byte.
     *
     * @return the byte, or -1 at the end
     * @throws IOException always until LOB-02-STREAMS implements the stream
     */
    @Override
    public int read() throws IOException {
        throw new IOException("The large object input stream is not implemented yet.");
    }
}
