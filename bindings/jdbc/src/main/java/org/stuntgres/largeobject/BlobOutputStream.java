package org.stuntgres.largeobject;

import java.io.IOException;
import java.io.OutputStream;

/** An output stream to a large object. Owned by LOB-02-STREAMS. */
public class BlobOutputStream extends OutputStream {
    /**
     * Creates a stream with the default buffer.
     *
     * @param lo the large object to write
     */
    public BlobOutputStream(LargeObject lo) {
    }

    /**
     * Creates a stream with the given buffer size.
     *
     * @param lo the large object to write
     * @param bufferSize the buffer size in bytes
     */
    public BlobOutputStream(LargeObject lo, int bufferSize) {
    }

    /**
     * Writes one byte.
     *
     * @param b the byte
     * @throws IOException always until LOB-02-STREAMS implements the stream
     */
    @Override
    public void write(int b) throws IOException {
        throw new IOException("The large object output stream is not implemented yet.");
    }
}
