package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;

/** Notices the server sent while this connection ran commands. */
public abstract class ConnNotices extends ConnSession {
    ConnNotices(long handle) {
        super(handle);
    }

    /**
     * Removes and returns the notices received since the last call, oldest first.
     * Call it after every command that can produce notices.
     *
     * @return the notices; an empty list when there are none
     * @throws PqException kind CLOSED
     */
    public final List<PqNotice> takeNotices() throws PqException {
        try {
            byte[][] raw = (byte[][]) PqLibrary.checkedNullable(
                drainNotices0(handle()), ConnNotices.class);
            if (raw == null) {
                return Collections.emptyList();
            }
            List<PqNotice> notices = new ArrayList<>(raw.length / 2);
            for (int i = 0; i < raw.length; i += 2) {
                notices.add(new PqNotice(raw[i], raw[i + 1]));
            }
            return notices;
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native Object drainNotices0(long handle) throws PqException;
}
