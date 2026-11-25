/* sjni_exec.c - sending a statement string and collecting each of its results. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnExec.h"

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnExec_sendQuery0(JNIEnv *env, jclass cls, jlong handle, jbyteArray jsql)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *sql;
	int			ok;

	(void) cls;
	if (conn == NULL)
		return -1;
	if ((sql = sjni_dup_bytes(env, jsql, NULL)) == NULL)
		return -1;
	ok = sjni_pq.sendQuery(conn->pg, sql);
	free(sql);
	return ok;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnExec_getResult0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgresult *res;
	jobject		out;

	if (conn == NULL)
		return (jobject) cls;
	res = sjni_pq.getResult(conn->pg);
	if (res == NULL)
		return NULL;
	out = sjni_result_to_java(env, conn, res);
	return out == NULL ? (jobject) cls : out;
}
