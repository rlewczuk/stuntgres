package org.stuntgres.pq;

import java.util.List;

/** Reports notices queued when an ordinary child connection starts. */
public final class NoticeProbe {
    private NoticeProbe() {
    }

    /** Prints the notice count and one formatted message per notice. */
    public static void main(String[] args) throws PqException {
        try (var conn = PqConnection.connect(args[0])) {
            List<PqNotice> notices = conn.takeNotices();
            System.out.println("notices=" + notices.size());
            for (PqNotice notice : notices) {
                System.out.println(notice.message());
            }
        }
    }
}
