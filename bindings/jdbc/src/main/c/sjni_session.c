/* sjni_session.c - facts about the session: transaction status, parameters, ids. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnSession.h"

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnSession_transactionStatus0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	return conn == NULL ? -1 : sjni_pq.transactionStatus(conn->pg);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnSession_parameterStatus0(JNIEnv *env, jclass cls, jlong handle,
												jbyteArray jname)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *name;
	const char *value;
	jbyteArray out;

	if (conn == NULL)
		return (jobject) cls;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return (jobject) cls;
	value = sjni_pq.parameterStatus(conn->pg, name);
	free(name);
	if (value == NULL)
		return NULL;
	out = sjni_new_bytes(env, value, strlen(value));
	return out == NULL ? (jobject) cls : (jobject) out;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnSession_serverVersion0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	return conn == NULL ? -1 : sjni_pq.serverVersion(conn->pg);
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnSession_backendPid0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	return conn == NULL ? -1 : sjni_pq.backendPID(conn->pg);
}
