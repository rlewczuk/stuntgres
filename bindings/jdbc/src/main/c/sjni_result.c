/* sjni_result.c - one library result becomes one org.stuntgres.pq.PqResult. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ResultCopy.h"

#define STAGE_BYTES 65536		/* staging buffer of the value copy */
#define META_INTS 7				/* ints per field in fieldMeta */

/* Library strings may be NULL (the column names of a COPY result are). */
static const char *
text(const char *s)
{
	return s ? s : "";
}

/* Copy every value into data and every cell's end offset into ends. */
static int
copy_cells(JNIEnv *env, const sjni_pgresult *res, int rows, int cols,
		   jbyteArray data, jintArray ends)
{
	char	   *stage = sjni_alloc(env, STAGE_BYTES);
	jint	   *index;
	size_t		ncells = (size_t) rows * (size_t) cols;
	size_t		cell = 0;
	jsize		flushed = 0;	/* bytes already in data */
	jsize		staged = 0;		/* bytes waiting in stage */

	if (stage == NULL)
		return 0;
	index = sjni_alloc(env, (ncells ? ncells : 1) * sizeof *index);
	if (index == NULL)
	{
		free(stage);
		return 0;
	}
	for (int r = 0; r < rows; r++)
	{
		for (int c = 0; c < cols; c++, cell++)
		{
			int			len;

			if (sjni_pq.getisnull(res, r, c))
			{
				index[cell] = ~(flushed + staged);
				continue;
			}
			len = sjni_pq.getlength(res, r, c);
			if (len > STAGE_BYTES - staged)
			{
				if (staged > 0)
				{
					(*env)->SetByteArrayRegion(env, data, flushed, staged, (const jbyte *) stage);
					if ((*env)->ExceptionCheck(env))
						goto fail;
					flushed += staged;
					staged = 0;
				}
				if (len > STAGE_BYTES)
				{
					(*env)->SetByteArrayRegion(env, data, flushed, len,
											   (const jbyte *) sjni_pq.getvalue(res, r, c));
					if ((*env)->ExceptionCheck(env))
						goto fail;
					flushed += len;
					len = 0;
				}
			}
			if (len > 0)
			{
				memcpy(stage + staged, sjni_pq.getvalue(res, r, c), (size_t) len);
				staged += len;
			}
			index[cell] = flushed + staged;
		}
	}
	if (staged > 0)
	{
		(*env)->SetByteArrayRegion(env, data, flushed, staged, (const jbyte *) stage);
		if ((*env)->ExceptionCheck(env))
			goto fail;
	}
	if (ncells > 0)
	{
		(*env)->SetIntArrayRegion(env, ends, 0, (jsize) ncells, index);
		if ((*env)->ExceptionCheck(env))
			goto fail;
	}
	free(stage);
	free(index);
	return 1;

fail:
	free(stage);
	free(index);
	return 0;
}

/* Build the field arrays: names concatenated, META_INTS ints per field. */
static int
copy_fields(JNIEnv *env, const sjni_pgresult *res, int cols,
			jbyteArray *names_out, jintArray *meta_out)
{
	size_t		total = 0;
	char	   *names;
	jint	   *meta;
	size_t		used = 0;
	int			ok = 0;

	for (int c = 0; c < cols; c++)
		total += strlen(text(sjni_pq.fname(res, c)));
	names = sjni_alloc(env, total);
	if (names == NULL)
		return 0;
	meta = sjni_alloc(env, (size_t) (cols ? cols : 1) * META_INTS * sizeof *meta);
	if (meta == NULL)
	{
		free(names);
		return 0;
	}
	for (int c = 0; c < cols; c++)
	{
		const char *name = text(sjni_pq.fname(res, c));
		size_t		n = strlen(name);
		jint	   *m = meta + (size_t) c * META_INTS;

		memcpy(names + used, name, n);
		used += n;
		m[0] = (jint) used;
		m[1] = (jint) sjni_pq.ftable(res, c);
		m[2] = sjni_pq.ftablecol(res, c);
		m[3] = (jint) sjni_pq.ftype(res, c);
		m[4] = sjni_pq.fsize(res, c);
		m[5] = sjni_pq.fmod(res, c);
		m[6] = sjni_pq.fformat(res, c);
	}
	*names_out = sjni_new_bytes(env, names, total);
	if (*names_out == NULL)
		goto done;
	*meta_out = (*env)->NewIntArray(env, cols * META_INTS);
	if (*meta_out == NULL)
		goto done;
	if (cols > 0)
	{
		(*env)->SetIntArrayRegion(env, *meta_out, 0, cols * META_INTS, meta);
		if ((*env)->ExceptionCheck(env))
			goto done;
	}
	ok = 1;
done:
	free(names);
	free(meta);
	return ok;
}

static jobject
build(JNIEnv *env, sjni_pgresult *res)
{
	int			rows = sjni_pq.ntuples(res);
	int			cols = sjni_pq.nfields(res);
	int			nparams = sjni_pq.nparams(res);
	uint64_t	ncells = (uint64_t) rows * (uint64_t) cols;
	uint64_t	total = 0;
	const char *str;
	char	   *packed;
	size_t		packed_len;
	jclass		cls;
	jmethodID	ctor;
	jobject		result;
	jbyteArray	command_status,
				command_tuples,
				names = NULL,
				data,
				error_fields,
				error_message;
	jintArray	meta = NULL,
				ends,
				param_types;

	if (ncells > SJNI_MAX_ARRAY)
	{
		sjni_throw(env, SJNI_KIND_TOO_LARGE,
				   "the result has %d rows of %d columns: too many values for a Java array",
				   rows, cols);
		return NULL;
	}
	for (int r = 0; r < rows; r++)
		for (int c = 0; c < cols; c++)
			if (!sjni_pq.getisnull(res, r, c))
				total += (uint64_t) sjni_pq.getlength(res, r, c);
	if (total > SJNI_MAX_ARRAY)
	{
		sjni_throw(env, SJNI_KIND_TOO_LARGE,
				   "the result holds %llu bytes of values: too large for a Java array",
				   (unsigned long long) total);
		return NULL;
	}

	if ((*env)->EnsureLocalCapacity(env, 16) != 0)
		return NULL;
	str = text(sjni_pq.cmdStatus(res));
	if ((command_status = sjni_new_bytes(env, str, strlen(str))) == NULL)
		return NULL;
	str = text(sjni_pq.cmdTuples(res));
	if ((command_tuples = sjni_new_bytes(env, str, strlen(str))) == NULL)
		return NULL;
	if (!copy_fields(env, res, cols, &names, &meta))
		return NULL;
	if ((data = (*env)->NewByteArray(env, (jsize) total)) == NULL)
		return NULL;
	if ((ends = (*env)->NewIntArray(env, (jsize) ncells)) == NULL)
		return NULL;
	if (!copy_cells(env, res, rows, cols, data, ends))
		return NULL;

	if ((param_types = (*env)->NewIntArray(env, nparams)) == NULL)
		return NULL;
	for (int i = 0; i < nparams; i++)
	{
		jint		oid = (jint) sjni_pq.paramtype(res, i);

		(*env)->SetIntArrayRegion(env, param_types, i, 1, &oid);
		if ((*env)->ExceptionCheck(env))
			return NULL;
	}

	packed_len = sjni_pack_fields(res, NULL);
	if ((packed = sjni_alloc(env, packed_len)) == NULL)
		return NULL;
	sjni_pack_fields(res, packed);
	error_fields = sjni_new_bytes(env, packed, packed_len);
	free(packed);
	if (error_fields == NULL)
		return NULL;
	str = text(sjni_pq.resultErrorMessage(res));
	if ((error_message = sjni_new_bytes(env, str, strlen(str))) == NULL)
		return NULL;

	if ((cls = (*env)->FindClass(env, "org/stuntgres/pq/PqResult")) == NULL)
		return NULL;
	ctor = (*env)->GetMethodID(env, cls, "<init>", "(I[B[BIII[B[I[B[I[I[B[BZ)V");
	if (ctor == NULL)
		return NULL;
	result = (*env)->NewObject(env, cls, ctor,
							 (jint) sjni_pq.resultStatus(res), command_status, command_tuples,
							 (jint) sjni_pq.oidValue(res), (jint) cols, (jint) rows,
							 names, meta, data, ends, param_types, error_fields, error_message,
							 (jboolean) (sjni_pq.XresultSuspended != NULL
										 && sjni_pq.XresultSuspended(res) != 0));
	if ((*env)->ExceptionCheck(env))
		return NULL;
	return result;
}

jobject
sjni_result_to_java(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res)
{
	jobject		result = NULL;

	if ((*env)->ExceptionCheck(env))
		goto done;
	if (res == NULL)
	{
		sjni_throw_conn(env, conn, "the command");
		return NULL;
	}
	result = build(env, res);
done:
	if (res != NULL)
		sjni_pq.clear(res);
	return result;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ResultCopy_exec0(JNIEnv *env, jclass cls, jlong handle, jbyteArray jsql)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *sql;
	sjni_pgresult *res;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if ((sql = sjni_dup_bytes(env, jsql, NULL)) == NULL)
		return NULL;
	res = sjni_pq.exec(conn->pg, sql);
	free(sql);
	return sjni_result_to_java(env, conn, res);
}
