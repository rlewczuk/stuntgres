package org.stuntgres.util;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.ByteBuffer;
import java.nio.channels.Channels;
import java.nio.channels.WritableByteChannel;

/**
 * A {@link ByteStreamWriter} over the bytes remaining in a {@link ByteBuffer}.
 *
 * <p>The length is the buffer's remaining byte count when the writer is constructed.
 * Heap buffers are written with one array write; direct and read-only buffers are
 * written through a channel. The target stream is never closed.
 */
public class ByteBufferByteStreamWriter implements ByteStreamWriter {
    private final ByteBuffer buf;
    private final int length;

    /**
     * Creates a writer for the bytes remaining in the buffer.
     *
     * @param buf the buffer; its remaining bytes are the payload
     */
    public ByteBufferByteStreamWriter(ByteBuffer buf) {
        this.buf = buf;
        this.length = buf.remaining();
    }

    /**
     * Returns the buffer's remaining byte count at construction time.
     *
     * @return the payload length in bytes
     */
    @Override
    public int getLength() {
        return length;
    }

    /**
     * Writes the remaining bytes to the target without closing its stream.
     *
     * @param target the destination
     * @throws IOException when writing fails
     */
    @Override
    public void writeTo(ByteStreamTarget target) throws IOException {
        OutputStream out = target.getOutputStream();
        if (buf.hasArray()) {
            out.write(buf.array(), buf.arrayOffset() + buf.position(), buf.remaining());
            return;
        }
        WritableByteChannel channel = Channels.newChannel(out);
        channel.write(buf);
        // The channel wraps the caller's stream: closing it would close that stream.
    }
}