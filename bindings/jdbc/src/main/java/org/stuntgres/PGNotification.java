package org.stuntgres;

/** A notification the server sent on a listened channel. */
public interface PGNotification {
    /**
     * Returns the name of the channel the notification was sent on.
     *
     * @return the channel name
     */
    String getName();

    /**
     * Returns the process id of the backend that sent the notification.
     *
     * @return the backend process id
     */
    int getPID();

    /**
     * Returns the payload of the notification.
     *
     * @return the payload; an empty string when the sender gave none
     */
    String getParameter();
}
