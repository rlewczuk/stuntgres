package org.stuntgres.util;

import java.io.OutputStream;

/** The destination of a {@link ByteStreamWriter} payload. */
public interface ByteStreamTarget {
    /**
     * Returns the stream the payload is written to.
     *
     * @return the stream
     */
    OutputStream getOutputStream();
}
