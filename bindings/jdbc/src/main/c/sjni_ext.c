/* sjni_ext.c - the SPQX extensions on a connection: reset, dump, restore. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_PqExt.h"

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqExt_reset0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	if (conn == NULL)
		return -1;
	return sjni_pq.Xreset(conn->pg) ? 1 : 0;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_PqExt_dump0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *buffer = NULL;
	size_t		length = 0;
	jbyteArray	out;

	if (conn == NULL)
		return (jobject) cls;
	if (!sjni_pq.Xdump(conn->pg, &buffer, &length))
		return NULL;
	out = sjni_new_bytes(env, buffer, length);
	sjni_pq.freemem(buffer);
	return out == NULL ? (jobject) cls : (jobject) out;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqExt_restore0(JNIEnv *env, jclass cls, jlong handle, jbyteArray jdump)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *dump;
	jsize		length;
	int			ok;

	(void) cls;
	if (conn == NULL)
		return -1;
	if ((dump = sjni_dup_bytes(env, jdump, &length)) == NULL)
		return -1;
	ok = sjni_pq.Xrestore(conn->pg, dump, (size_t) length);
	free(dump);
	return ok ? 1 : 0;
}
