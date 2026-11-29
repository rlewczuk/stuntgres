package org.stuntgres.copy;

import java.sql.SQLException;

/**
 * A COPY operation that receives rows from the server.
 *
 * <p>The caller reads row data until {@link #readFromCopy()} returns {@code null}, which
 * marks the end of the operation and makes
 * {@link CopyOperation#getHandledRowCount()} available. An operation that should not run
 * to completion is stopped with {@link #cancelCopy()}.
 */
public interface CopyOut extends CopyOperation {
    /**
     * Reads the next chunk of row data, waiting until a chunk is available.
     *
     * @return the next chunk, or {@code null} when the copy is finished
     * @throws SQLException when the operation is not active ({@code 55000}) or reading
     *         fails
     */
    byte[] readFromCopy() throws SQLException;

    /**
     * Reads the next chunk of row data.
     *
     * <p>The {@code block} argument does not change the behavior: this driver offers only
     * the blocking read, so the method waits until a chunk is available in both forms.
     *
     * @param block whether the read may wait for data; ignored
     * @return the next chunk, or {@code null} when the copy is finished
     * @throws SQLException when the operation is not active ({@code 55000}) or reading
     *         fails
     */
    byte[] readFromCopy(boolean block) throws SQLException;
}