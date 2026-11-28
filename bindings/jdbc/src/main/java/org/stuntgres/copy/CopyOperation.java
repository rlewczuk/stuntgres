package org.stuntgres.copy;

import java.sql.SQLException;

/** A COPY operation in progress; obtained from {@code BaseConnection.startCopy}. */
public interface CopyOperation {
    /**
     * Returns the number of fields of the copied data.
     *
     * @return the field count
     */
    int getFieldCount();

    /**
     * Returns the overall data format.
     *
     * @return 0 for text, 1 for binary
     */
    int getFormat();

    /**
     * Returns the data format of one field.
     *
     * @param field the zero-based field index
     * @return 0 for text, 1 for binary
     */
    int getFieldFormat(int field);

    /**
     * Returns whether the operation is still running.
     *
     * @return true until the operation ended, failed or was cancelled
     */
    boolean isActive();

    /**
     * Returns the number of rows handled so far.
     *
     * @return -1 while the count is unknown; after the end the row count of the COPY
     *         command tag
     */
    long getHandledRowCount();

    /**
     * Cancels the operation.
     *
     * @throws SQLException when the operation is not active ({@code 55000}) or the
     *         cancellation fails
     */
    void cancelCopy() throws SQLException;
}
