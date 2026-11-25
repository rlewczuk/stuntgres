/* sjni_notice.c - the notice queue of a connection. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnNotices.h"

/* Called by the library on the thread that is inside a call for this connection. */
static void
receive(void *arg, const sjni_pgresult *res)
{
	sjni_conn  *conn = arg;
	const char *message = sjni_pq.resultErrorMessage(res);
	size_t		fields_len = sjni_pack_fields(res, NULL);
	size_t		message_len = message ? strlen(message) : 0;
	sjni_notice *notice = malloc(sizeof *notice + fields_len + message_len);

	if (notice == NULL)
	{
		conn->notice_lost++;
		return;
	}
	notice->next = NULL;
	notice->fields_len = (int) fields_len;
	notice->message_len = (int) message_len;
	sjni_pack_fields(res, notice->data);
	if (message_len > 0)
		memcpy(notice->data + fields_len, message, message_len);
	if (conn->notice_tail != NULL)
		conn->notice_tail->next = notice;
	else
		conn->notice_head = notice;
	conn->notice_tail = notice;
	conn->notice_count++;
}

void
sjni_notice_install(sjni_conn *conn)
{
	sjni_pq.setNoticeReceiver(conn->pg, receive, conn);
}

void
sjni_notice_discard(sjni_conn *conn)
{
	while (conn->notice_head != NULL)
	{
		sjni_notice *next = conn->notice_head->next;

		free(conn->notice_head);
		conn->notice_head = next;
	}
	conn->notice_tail = NULL;
	conn->notice_count = 0;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnNotices_drainNotices0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	jobjectArray out;
	jclass		bytes_class;
	int			count;

	if (conn == NULL)
		return (jobject) cls;
	if (conn->notice_count == 0)
		return NULL;
	count = conn->notice_count;
	if ((bytes_class = (*env)->FindClass(env, "[B")) == NULL)
		return (jobject) cls;
	if ((out = (*env)->NewObjectArray(env, 2 * count, bytes_class, NULL)) == NULL)
		return (jobject) cls;
	for (int i = 0; i < count; i++)
	{
		sjni_notice *notice = conn->notice_head;
		jbyteArray	fields = sjni_new_bytes(env, notice->data, (size_t) notice->fields_len);
		jbyteArray	message = NULL;

		if (fields == NULL)
			return (jobject) cls;
		message = sjni_new_bytes(env, notice->data + notice->fields_len,
								 (size_t) notice->message_len);
		if (message == NULL)
			goto item_fail;
		(*env)->SetObjectArrayElement(env, out, 2 * i, fields);
		if ((*env)->ExceptionCheck(env))
			goto item_fail;
		(*env)->SetObjectArrayElement(env, out, 2 * i + 1, message);
		if ((*env)->ExceptionCheck(env))
			goto item_fail;
		(*env)->DeleteLocalRef(env, fields);
		(*env)->DeleteLocalRef(env, message);
		conn->notice_head = notice->next;
		if (conn->notice_head == NULL)
			conn->notice_tail = NULL;
		conn->notice_count--;
		free(notice);
		continue;

item_fail:
		(*env)->DeleteLocalRef(env, fields);
		if (message != NULL)
			(*env)->DeleteLocalRef(env, message);
		return (jobject) cls;
	}
	return out;
}
