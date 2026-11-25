/* sjni_params.c - parameter arrays and parameterized execution. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnParams.h"

int
sjni_params_load(JNIEnv *env, jintArray types, jobjectArray values, jintArray formats,
				 sjni_params *p)
{
	size_t		total = 0;
	size_t		used = 0;
	int			count;

	memset(p, 0, sizeof *p);
	if ((*env)->ExceptionCheck(env))
		return 0;
	count = (*env)->GetArrayLength(env, values);
	p->count = count;
	if (count == 0)
		return 1;
	if ((size_t) count > SIZE_MAX / sizeof *p->values ||
		(size_t) count > SIZE_MAX / sizeof *p->lengths)
		goto too_large;
	p->values = sjni_alloc(env, (size_t) count * sizeof *p->values);
	if (p->values == NULL)
		return 0;
	p->lengths = sjni_alloc(env, (size_t) count * sizeof *p->lengths);
	if (p->lengths == NULL)
		return 0;
	for (int i = 0; i < count; i++)
	{
		jbyteArray	item = (jbyteArray) (*env)->GetObjectArrayElement(env, values, i);
		jsize		length;

		if (item == NULL)
		{
			if ((*env)->ExceptionCheck(env))
				return 0;
			p->lengths[i] = -1;
			continue;
		}
		length = (*env)->GetArrayLength(env, item);
		(*env)->DeleteLocalRef(env, item);
		p->lengths[i] = length;
		if ((size_t) length >= SIZE_MAX - total)
			goto too_large;
		total += (size_t) length + 1;
	}
	p->arena = sjni_alloc(env, total);
	if (p->arena == NULL)
		return 0;
	for (int i = 0; i < count; i++)
	{
		jbyteArray	item = (jbyteArray) (*env)->GetObjectArrayElement(env, values, i);
		jsize		length;
		char	   *dest;

		if (item == NULL)
		{
			if ((*env)->ExceptionCheck(env))
				return 0;
			if (p->lengths[i] != -1)
				goto shape_mismatch;
			p->values[i] = NULL;
			p->lengths[i] = 0;
			continue;
		}
		length = (*env)->GetArrayLength(env, item);
		if (p->lengths[i] < 0 || p->lengths[i] != length ||
			used > total || (size_t) length >= total - used)
		{
			(*env)->DeleteLocalRef(env, item);
			goto shape_mismatch;
		}
		dest = p->arena + used;
		if (length > 0)
			(*env)->GetByteArrayRegion(env, item, 0, length, (jbyte *) dest);
		(*env)->DeleteLocalRef(env, item);
		if ((*env)->ExceptionCheck(env))
			return 0;
		dest[length] = '\0';
		p->values[i] = dest;
		used += (size_t) length + 1;
	}
	if (types != NULL)
	{
		if ((size_t) count > SIZE_MAX / sizeof *p->types)
			goto too_large;
		p->types = sjni_alloc(env, (size_t) count * sizeof *p->types);
		if (p->types == NULL)
			return 0;
		(*env)->GetIntArrayRegion(env, types, 0, count, (jint *) p->types);
		if ((*env)->ExceptionCheck(env))
			return 0;
	}
	if (formats != NULL)
	{
		if ((size_t) count > SIZE_MAX / sizeof *p->formats)
			goto too_large;
		p->formats = sjni_alloc(env, (size_t) count * sizeof *p->formats);
		if (p->formats == NULL)
			return 0;
		(*env)->GetIntArrayRegion(env, formats, 0, count, (jint *) p->formats);
		if ((*env)->ExceptionCheck(env))
			return 0;
	}
	return 1;

too_large:
	sjni_throw(env, SJNI_KIND_TOO_LARGE, "the parameter arrays are too large");
	return 0;

shape_mismatch:
	sjni_throw(env, SJNI_KIND_CALL_FAILED,
			   "parameter shape or arena capacity disagrees with measurement");
	return 0;
}

void
sjni_params_free(sjni_params *p)
{
	free(p->types);
	free((void *) p->values);
	free(p->lengths);
	free(p->formats);
	free(p->arena);
	memset(p, 0, sizeof *p);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnParams_execParams0(JNIEnv *env, jclass cls, jlong handle,
										   jbyteArray jsql, jintArray jtypes,
										   jobjectArray jvalues, jintArray jformats)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_params params;
	sjni_pgresult *res;
	char	   *sql;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((sql = sjni_dup_bytes(env, jsql, NULL)) == NULL)
		return NULL;
	if (!sjni_params_load(env, jtypes, jvalues, jformats, &params))
	{
		sjni_params_free(&params);
		free(sql);
		return NULL;
	}
	res = sjni_pq.execParams(conn->pg, sql, params.count, params.types, params.values,
							 params.lengths, params.formats, 0);
	sjni_params_free(&params);
	free(sql);
	return sjni_result_to_java(env, conn, res);
}
