package org.stuntgres.jdbc;

import org.stuntgres.PGNotification;

/** One notification received from the server; immutable. */
final class NotificationImpl implements PGNotification {
    private final String name;
    private final int pid;
    private final String parameter;

    /**
     * Creates a notification.
     *
     * @param name the channel name
     * @param pid the backend process id of the notifying session
     * @param parameter the payload; an empty string when the sender gave none
     */
    NotificationImpl(String name, int pid, String parameter) {
        this.name = name;
        this.pid = pid;
        this.parameter = parameter;
    }

    /**
     * Returns the name of the channel the notification was sent on.
     *
     * @return the channel name
     */
    @Override
    public String getName() {
        return name;
    }

    /**
     * Returns the process id of the backend that sent the notification.
     *
     * @return the backend process id
     */
    @Override
    public int getPID() {
        return pid;
    }

    /**
     * Returns the payload of the notification.
     *
     * @return the payload; an empty string when the sender gave none
     */
    @Override
    public String getParameter() {
        return parameter;
    }
}