/* sjni_util.c - helpers shared by every file of the shim. */
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

struct sjni_api sjni_pq;

void
sjni_throw(JNIEnv *env, int kind, const char *fmt,...)
{
	char		text[2048];
	va_list		ap;
	jclass		cls = NULL;
	jmethodID	ctor;
	jbyteArray	bytes = NULL;
	jobject		exc = NULL;
	int			n;

	if ((*env)->ExceptionCheck(env))
		return;
	va_start(ap, fmt);
	n = vsnprintf(text, sizeof text, fmt, ap);
	va_end(ap);
	if (n < 0)
		n = 0;
	if ((size_t) n >= sizeof text)
		n = (int) sizeof text - 1;
	while (n > 0 && text[n - 1] == '\n')
		n--;

	cls = (*env)->FindClass(env, "org/stuntgres/pq/PqException");
	if (cls == NULL)
		goto done;
	ctor = (*env)->GetMethodID(env, cls, "<init>", "(I[B)V");
	if (ctor == NULL)
		goto done;
	bytes = (*env)->NewByteArray(env, n);
	if (bytes == NULL)
		goto done;
	if (n > 0)
	{
		(*env)->SetByteArrayRegion(env, bytes, 0, n, (const jbyte *) text);
		if ((*env)->ExceptionCheck(env))
			goto done;
	}
	exc = (*env)->NewObject(env, cls, ctor, (jint) kind, bytes);
	if ((*env)->ExceptionCheck(env) || exc == NULL)
		goto done;
	if ((*env)->Throw(env, (jthrowable) exc) != JNI_OK)
		goto done;

done:
	if (exc != NULL)
		(*env)->DeleteLocalRef(env, exc);
	if (bytes != NULL)
		(*env)->DeleteLocalRef(env, bytes);
	if (cls != NULL)
		(*env)->DeleteLocalRef(env, cls);
}

void
sjni_throw_conn(JNIEnv *env, sjni_conn *conn, const char *what)
{
	const char *message;

	if ((*env)->ExceptionCheck(env))
		return;
	message = sjni_pq.errorMessage(conn->pg);
	if (message == NULL || message[0] == '\0')
		message = "no error message";
	sjni_throw(env, SJNI_KIND_CALL_FAILED, "%s failed: %s", what, message);
}

void *
sjni_alloc(JNIEnv *env, size_t size)
{
	void	   *p;

	if ((*env)->ExceptionCheck(env))
		return NULL;
	p = malloc(size ? size : 1);
	if (p == NULL)
		sjni_throw(env, SJNI_KIND_OUT_OF_MEMORY,
				   "out of memory in the native shim (%zu bytes)", size);
	return p;
}

char *
sjni_dup_bytes(JNIEnv *env, jbyteArray array, jsize *len)
{
	jsize		n;
	char	   *copy;

	if ((*env)->ExceptionCheck(env))
		return NULL;
	n = (*env)->GetArrayLength(env, array);
	copy = sjni_alloc(env, (size_t) n + 1);
	if (copy == NULL)
		return NULL;
	if (n > 0)
	{
		(*env)->GetByteArrayRegion(env, array, 0, n, (jbyte *) copy);
		if ((*env)->ExceptionCheck(env))
		{
			free(copy);
			return NULL;
		}
	}
	copy[n] = '\0';
	if (len != NULL)
		*len = n;
	return copy;
}

jbyteArray
sjni_new_bytes(JNIEnv *env, const char *data, size_t len)
{
	jbyteArray	array;

	if ((*env)->ExceptionCheck(env))
		return NULL;
	if (len > SJNI_MAX_ARRAY)
	{
		sjni_throw(env, SJNI_KIND_TOO_LARGE,
				   "a value of %zu bytes does not fit in a Java array", len);
		return NULL;
	}
	array = (*env)->NewByteArray(env, (jsize) len);
	if (array == NULL)
		return NULL;
	if (len > 0)
	{
		(*env)->SetByteArrayRegion(env, array, 0, (jsize) len, (const jbyte *) data);
		if ((*env)->ExceptionCheck(env))
		{
			(*env)->DeleteLocalRef(env, array);
			return NULL;
		}
	}
	return array;
}

sjni_conn *
sjni_conn_of(JNIEnv *env, jlong handle)
{
	if ((*env)->ExceptionCheck(env))
		return NULL;
	if (handle == 0)
	{
		sjni_throw(env, SJNI_KIND_CLOSED, "the connection is closed");
		return NULL;
	}
	return (sjni_conn *) (intptr_t) handle;
}

size_t
sjni_pack_fields(const sjni_pgresult *res, char *out)
{
	static const char codes[] = {
#define X(name, code) code,
		SJNI_DIAG_FIELDS(X)
#undef X
	};
	size_t		used = 0;

	for (size_t i = 0; i < sizeof codes; i++)
	{
		const char *value = sjni_pq.resultErrorField(res, codes[i]);
		size_t		n;

		if (value == NULL)
			continue;
		n = strlen(value);
		if (out != NULL)
		{
			out[used] = codes[i];
			memcpy(out + used + 1, value, n + 1);
		}
		used += n + 2;
	}
	return used;
}
