package org.stuntgres.util;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.ByteBuffer;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ByteStreamWriterTest {
    private static final class RecordingStream extends ByteArrayOutputStream {
        private boolean closed;

        @Override
        public void close() throws IOException {
            closed = true;
            super.close();
        }
    }

    private static byte[] write(ByteStreamWriter writer, RecordingStream target)
            throws IOException {
        writer.writeTo(() -> target);
        return target.toByteArray();
    }

    private static ByteBuffer directBuffer(byte... values) {
        ByteBuffer buffer = ByteBuffer.allocateDirect(values.length);
        buffer.put(values);
        buffer.flip();
        return buffer;
    }

    @Test
    void singleBufferUsesTheBufferWriter() throws IOException {
        ByteBuffer buffer = ByteBuffer.wrap(new byte[] {10, 20, 30});
        buffer.position(1);
        ByteStreamWriter writer = ByteStreamWriter.of(buffer);
        assertInstanceOf(ByteBufferByteStreamWriter.class, writer);
        assertEquals(2, writer.getLength());
        RecordingStream target = new RecordingStream();
        assertArrayEquals(new byte[] {20, 30}, write(writer, target));
    }

    @Test
    void heapBuffersWriteInOrder() throws IOException {
        ByteStreamWriter writer = ByteStreamWriter.of(
                ByteBuffer.wrap(new byte[] {1, 2, 3}),
                ByteBuffer.wrap(new byte[] {4, 5}));
        assertEquals(5, writer.getLength());
        RecordingStream target = new RecordingStream();
        assertArrayEquals(new byte[] {1, 2, 3, 4, 5}, write(writer, target));
    }

    @Test
    void directAndReadOnlyBuffersWriteInOrder() throws IOException {
        ByteStreamWriter writer = ByteStreamWriter.of(
                ByteBuffer.wrap(new byte[] {1, 2, 3}),
                directBuffer((byte) 6, (byte) 7),
                ByteBuffer.wrap(new byte[] {8, 9}).asReadOnlyBuffer());
        assertEquals(7, writer.getLength());
        RecordingStream target = new RecordingStream();
        assertArrayEquals(new byte[] {1, 2, 3, 6, 7, 8, 9}, write(writer, target));
    }

    @Test
    void emptyPayloadWritesNothing() throws IOException {
        ByteStreamWriter writer = ByteStreamWriter.of();
        assertEquals(0, writer.getLength());
        RecordingStream target = new RecordingStream();
        assertArrayEquals(new byte[0], write(writer, target));
        assertFalse(target.closed);
    }

    @Test
    void targetStreamStaysOpen() throws IOException {
        ByteStreamWriter writer = ByteStreamWriter.of(
                ByteBuffer.wrap(new byte[] {1}),
                directBuffer((byte) 2));
        RecordingStream target = new RecordingStream();
        write(writer, target);
        assertFalse(target.closed);
        assertEquals(2, target.size());
    }

    @Test
    void lengthIsMemoized() {
        ByteBuffer first = ByteBuffer.wrap(new byte[] {1, 2, 3});
        ByteBuffer second = ByteBuffer.wrap(new byte[] {4, 5});
        ByteStreamWriter multiple = ByteStreamWriter.of(first, second);
        assertEquals(5, multiple.getLength());
        first.position(2);
        assertEquals(5, multiple.getLength());
        ByteBuffer singleBuffer = ByteBuffer.wrap(new byte[] {1, 2, 3});
        ByteStreamWriter single = ByteStreamWriter.of(singleBuffer);
        assertEquals(3, single.getLength());
        singleBuffer.position(1);
        assertEquals(3, single.getLength());
    }
}