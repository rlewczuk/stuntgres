package org.stuntgres.util;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.ByteBuffer;
import java.nio.channels.Channels;
import java.nio.channels.WritableByteChannel;

/** A byte payload of known length that a COPY or large-object write consumes. */
public interface ByteStreamWriter {
    /**
     * Returns the number of bytes {@link #writeTo} writes.
     *
     * @return the length in bytes
     */
    int getLength();

    /**
     * Writes the payload to the target.
     *
     * @param target the destination
     * @throws IOException when writing fails
     */
    void writeTo(ByteStreamTarget target) throws IOException;

    /**
     * Returns a writer over the remaining bytes of the buffers, concatenated in order.
     *
     * <p>The length is the sum of the buffers' remaining byte counts when the writer is
     * constructed. Heap buffers are written with array writes; direct and read-only
     * buffers are written through a channel. The target stream is never closed. The
     * caller must not modify the buffers after construction.
     *
     * @param buffers the buffers; their remaining bytes are the payload
     * @return the writer
     */
    static ByteStreamWriter of(ByteBuffer... buffers) {
        return buffers.length == 1
                ? new ByteBufferByteStreamWriter(buffers[0])
                : multiple(buffers);
    }

    // An interface member type is implicitly public static, so a private nested class is
    // illegal. The multiple-buffer writer is therefore anonymous: no new driver type.
    private static ByteStreamWriter multiple(ByteBuffer[] buffers) {
        int sum = 0;
        for (ByteBuffer buffer : buffers) {
            sum += buffer.remaining();
        }
        int length = sum;
        return new ByteStreamWriter() {
            @Override
            public int getLength() {
                return length;
            }

            @Override
            public void writeTo(ByteStreamTarget target) throws IOException {
                OutputStream out = target.getOutputStream();
                WritableByteChannel channel = null;
                for (ByteBuffer buffer : buffers) {
                    if (buffer.hasArray()) {
                        out.write(buffer.array(),
                                buffer.arrayOffset() + buffer.position(), buffer.remaining());
                    } else {
                        if (channel == null) {
                            channel = Channels.newChannel(out);
                        }
                        while (buffer.hasRemaining()) {
                            channel.write(buffer);
                        }
                    }
                }
                // Do not close the channel: it wraps the caller's stream.
            }
        };
    }
}
