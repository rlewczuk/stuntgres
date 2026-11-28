package org.stuntgres.util;

import java.io.IOException;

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
}
