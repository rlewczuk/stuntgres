package org.stuntgres.pq;

/** A notification delivered by NOTIFY. Immutable. */
public final class PqNotification {
    private final int backendPid;
    private final String channel;
    private final String payload;

    /** Called by the shim (sjni_notify.c). */
    PqNotification(int backendPid, byte[] channel, byte[] payload) {
        this.backendPid = backendPid;
        this.channel = PqText.decode(channel, 0, channel.length);
        this.payload = PqText.decode(payload, 0, payload.length);
    }

    /**
     * Returns the process id of the notifying session.
     *
     * @return the backend pid
     */
    public int backendPid() {
        return backendPid;
    }

    /**
     * Returns the channel name.
     *
     * @return the name
     */
    public String channel() {
        return channel;
    }

    /**
     * Returns the payload.
     *
     * @return the payload; empty when none was given
     */
    public String payload() {
        return payload;
    }

    @Override
    public String toString() {
        return "PqNotification[" + backendPid + ", " + channel + ", " + payload + "]";
    }
}
