/* sjni_prepared.c - prepare, execute prepared, describe, close. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnPrepared.h"

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_prepare0(JNIEnv *env, jclass cls, jlong handle,
											jbyteArray jname, jbyteArray jsql, jintArray jtypes)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *name = NULL;
	char	   *sql = NULL;
	sjni_oid   *types = NULL;
	int			count = 0;
	sjni_pgresult *res;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return NULL;
	if ((sql = sjni_dup_bytes(env, jsql, NULL)) == NULL)
		goto fail;
	if (jtypes != NULL && (count = (*env)->GetArrayLength(env, jtypes)) > 0)
	{
		if ((types = sjni_alloc(env, (size_t) count * sizeof *types)) == NULL)
			goto fail;
		(*env)->GetIntArrayRegion(env, jtypes, 0, count, (jint *) types);
		if ((*env)->ExceptionCheck(env))
			goto fail;
	}
	res = sjni_pq.prepare(conn->pg, name, sql, count, types);
	free(name);
	free(sql);
	free(types);
	return sjni_result_to_java(env, conn, res);

fail:
	free(types);
	free(name);
	free(sql);
	return NULL;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_execPrepared0(JNIEnv *env, jclass cls, jlong handle,
												 jbyteArray jname, jobjectArray jvalues,
												 jintArray jformats)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_params params;
	sjni_pgresult *res;
	char	   *name;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return NULL;
	if (!sjni_params_load(env, NULL, jvalues, jformats, &params))
	{
		sjni_params_free(&params);
		free(name);
		return NULL;
	}
	res = sjni_pq.execPrepared(conn->pg, name, params.count, params.values, params.lengths,
							   params.formats, 0);
	sjni_params_free(&params);
	free(name);
	return sjni_result_to_java(env, conn, res);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_describePrepared0(JNIEnv *env, jclass cls, jlong handle,
													 jbyteArray jname)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgresult *res;
	char	   *name;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return NULL;
	res = sjni_pq.describePrepared(conn->pg, name);
	free(name);
	return sjni_result_to_java(env, conn, res);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_closePrepared0(JNIEnv *env, jclass cls, jlong handle,
												  jbyteArray jname)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgresult *res;
	char	   *name;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if (sjni_pq.closePrepared == NULL)
	{
		sjni_throw(env, SJNI_KIND_CALL_FAILED, "the loaded library has no closePrepared");
		return NULL;
	}
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return NULL;
	res = sjni_pq.closePrepared(conn->pg, name);
	free(name);
	return sjni_result_to_java(env, conn, res);
}
