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
	SPGresult  *res;

	if (conn == NULL || conn->notices_head == NULL)
		return NULL;
	res = conn->notices_head;
	conn->notices_head = res->next;
	if (conn->notices_head == NULL)
		conn->notices_tail = NULL;
	res->next = NULL;
	return res;
}
