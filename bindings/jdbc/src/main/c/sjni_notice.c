/* sjni_notice.c - stub: notices are dropped. JDBC-PQ-08-NOTICES replaces this file. */
#include "sjni.h"

static void
receive(void *arg, const sjni_pgresult *res)
{
	(void) arg;
	(void) res;
}

void
sjni_notice_install(sjni_conn *conn)
{
	sjni_pq.setNoticeReceiver(conn->pg, receive, conn);
}

void
sjni_notice_discard(sjni_conn *conn)
{
	(void) conn;
}
