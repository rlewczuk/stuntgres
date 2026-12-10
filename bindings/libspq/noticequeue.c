#include "spq_int.h"

int
SPQXsetNoticeQueue(SPGconn *conn, int enable)
{
	int			old;

	if (conn == NULL)
		return 0;
	old = conn->notice_queue;
	conn->notice_queue = enable != 0;
	return old;
}

SPGresult *
SPQXnextNotice(SPGconn *conn)
{
	return spq_pop_notice(conn);
}
