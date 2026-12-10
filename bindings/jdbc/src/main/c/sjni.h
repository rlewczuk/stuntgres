/*
 * sjni.h - private header of the stuntgres JNI shim (libstuntgres_jni.so).
 *
 * The shim has no link-time dependency on libspq or libpq and includes none of their
 * headers. The types, constants and prototypes below restate the part of the C ABI
 * the shim uses (docs/design/LIBSPQ-CABI.md sections 2 and 3). A real libpq 18 has
 * the same ABI under the symbol prefix "PQ" instead of "SPQ".
 *
 * PQ-02A supplied the complete header. JDBC-PQ-00-JNI-ERROR-CONTRACT repairs
 * only its private failure contract and adds the existing CONNECT_FAILED kind.
 * Later families implement these declarations; additional library functions are
 * resolved with sjni_symbol(), not by editing the header.
 */
#ifndef SJNI_H
#define SJNI_H

#include <stdatomic.h>
#include <stddef.h>
#include <stdint.h>
#include <time.h>

#include <jni.h>

/* ---- library types (LIBSPQ-CABI 2.1) ---- */

typedef struct sjni_pg_conn sjni_pgconn;		/* SPGconn / PGconn */
typedef struct sjni_pg_result sjni_pgresult;	/* SPGresult / PGresult */
typedef struct sjni_pg_cancel sjni_pgcancel;	/* SPGcancel / PGcancel */
typedef unsigned int sjni_oid;					/* SPQOid / Oid */

typedef struct sjni_pgnotify					/* SPGnotify / PGnotify */
{
	char	   *relname;
	int			be_pid;
	char	   *extra;
	struct sjni_pgnotify *next;
} sjni_pgnotify;

typedef void (*sjni_notice_receiver) (void *arg, const sjni_pgresult *res);

/* ---- enumerator values (LIBSPQ-CABI 2.2); sjni_check.c ties them to Java ---- */

enum
{
	SJNI_CONNECTION_OK = 0,
	SJNI_CONNECTION_BAD = 1
};

enum
{
	SJNI_POLLING_FAILED = 0,
	SJNI_POLLING_READING = 1,
	SJNI_POLLING_WRITING = 2,
	SJNI_POLLING_OK = 3
};

enum
{
	SJNI_RES_EMPTY_QUERY = 0,
	SJNI_RES_COMMAND_OK = 1,
	SJNI_RES_TUPLES_OK = 2,
	SJNI_RES_COPY_OUT = 3,
	SJNI_RES_COPY_IN = 4,
	SJNI_RES_BAD_RESPONSE = 5,
	SJNI_RES_NONFATAL_ERROR = 6,
	SJNI_RES_FATAL_ERROR = 7,
	SJNI_RES_COPY_BOTH = 8,
	SJNI_RES_SINGLE_TUPLE = 9,
	SJNI_RES_PIPELINE_SYNC = 10,
	SJNI_RES_PIPELINE_ABORTED = 11,
	SJNI_RES_TUPLES_CHUNK = 12
};

enum
{
	SJNI_TRANS_IDLE = 0,
	SJNI_TRANS_ACTIVE = 1,
	SJNI_TRANS_INTRANS = 2,
	SJNI_TRANS_INERROR = 3,
	SJNI_TRANS_UNKNOWN = 4
};

/* The 18 error field codes (LIBSPQ-CABI 2.3), in the order they are packed. */
#define SJNI_DIAG_FIELDS(X) \
	X(SEVERITY, 'S') \
	X(SEVERITY_NONLOCALIZED, 'V') \
	X(SQLSTATE, 'C') \
	X(MESSAGE_PRIMARY, 'M') \
	X(MESSAGE_DETAIL, 'D') \
	X(MESSAGE_HINT, 'H') \
	X(STATEMENT_POSITION, 'P') \
	X(INTERNAL_POSITION, 'p') \
	X(INTERNAL_QUERY, 'q') \
	X(CONTEXT, 'W') \
	X(SCHEMA_NAME, 's') \
	X(TABLE_NAME, 't') \
	X(COLUMN_NAME, 'c') \
	X(DATATYPE_NAME, 'd') \
	X(CONSTRAINT_NAME, 'n') \
	X(SOURCE_FILE, 'F') \
	X(SOURCE_LINE, 'L') \
	X(SOURCE_FUNCTION, 'R')

/* ---- function table ---- */

/*
 * X(member, return type, parameter list). The symbol is <prefix><member>:
 * SPQconnectdb in libspq, PQconnectdb in libpq. Enum results are declared int.
 */
#define SJNI_REQUIRED_FUNCTIONS(X) \
	X(connectStart, sjni_pgconn *, (const char *conninfo)) \
	X(connectPoll, int, (sjni_pgconn *conn)) \
	X(finish, void, (sjni_pgconn *conn)) \
	X(status, int, (const sjni_pgconn *conn)) \
	X(transactionStatus, int, (const sjni_pgconn *conn)) \
	X(errorMessage, char *, (const sjni_pgconn *conn)) \
	X(parameterStatus, const char *, (const sjni_pgconn *conn, const char *paramName)) \
	X(serverVersion, int, (const sjni_pgconn *conn)) \
	X(backendPID, int, (const sjni_pgconn *conn)) \
	X(socket, int, (const sjni_pgconn *conn)) \
	X(setClientEncoding, int, (sjni_pgconn *conn, const char *encoding)) \
	X(libVersion, int, (void)) \
	X(sendQuery, int, (sjni_pgconn *conn, const char *query)) \
	X(getResult, sjni_pgresult *, (sjni_pgconn *conn)) \
	X(consumeInput, int, (sjni_pgconn *conn)) \
	X(exec, sjni_pgresult *, (sjni_pgconn *conn, const char *query)) \
	X(execParams, sjni_pgresult *, (sjni_pgconn *conn, const char *command, int nParams, \
		const sjni_oid *paramTypes, const char *const *paramValues, const int *paramLengths, \
		const int *paramFormats, int resultFormat)) \
	X(prepare, sjni_pgresult *, (sjni_pgconn *conn, const char *stmtName, const char *query, \
		int nParams, const sjni_oid *paramTypes)) \
	X(execPrepared, sjni_pgresult *, (sjni_pgconn *conn, const char *stmtName, int nParams, \
		const char *const *paramValues, const int *paramLengths, const int *paramFormats, \
		int resultFormat)) \
	X(describePrepared, sjni_pgresult *, (sjni_pgconn *conn, const char *stmt)) \
	X(resultStatus, int, (const sjni_pgresult *res)) \
	X(ntuples, int, (const sjni_pgresult *res)) \
	X(nfields, int, (const sjni_pgresult *res)) \
	X(fname, char *, (const sjni_pgresult *res, int field_num)) \
	X(ftable, sjni_oid, (const sjni_pgresult *res, int field_num)) \
	X(ftablecol, int, (const sjni_pgresult *res, int field_num)) \
	X(fformat, int, (const sjni_pgresult *res, int field_num)) \
	X(ftype, sjni_oid, (const sjni_pgresult *res, int field_num)) \
	X(fsize, int, (const sjni_pgresult *res, int field_num)) \
	X(fmod, int, (const sjni_pgresult *res, int field_num)) \
	X(getvalue, char *, (const sjni_pgresult *res, int tup_num, int field_num)) \
	X(getlength, int, (const sjni_pgresult *res, int tup_num, int field_num)) \
	X(getisnull, int, (const sjni_pgresult *res, int tup_num, int field_num)) \
	X(nparams, int, (const sjni_pgresult *res)) \
	X(paramtype, sjni_oid, (const sjni_pgresult *res, int param_num)) \
	X(cmdStatus, char *, (sjni_pgresult *res)) \
	X(cmdTuples, char *, (sjni_pgresult *res)) \
	X(oidValue, sjni_oid, (const sjni_pgresult *res)) \
	X(clear, void, (sjni_pgresult *res)) \
	X(freemem, void, (void *ptr)) \
	X(resultErrorMessage, char *, (const sjni_pgresult *res)) \
	X(resultErrorField, char *, (const sjni_pgresult *res, int fieldcode)) \
	X(setNoticeReceiver, sjni_notice_receiver, (sjni_pgconn *conn, sjni_notice_receiver proc, \
		void *arg)) \
	X(escapeLiteral, char *, (sjni_pgconn *conn, const char *str, size_t len)) \
	X(escapeIdentifier, char *, (sjni_pgconn *conn, const char *str, size_t len)) \
	X(getCancel, sjni_pgcancel *, (sjni_pgconn *conn)) \
	X(cancel, int, (sjni_pgcancel *cancel, char *errbuf, int errbufsize)) \
	X(freeCancel, void, (sjni_pgcancel *cancel)) \
	X(putCopyData, int, (sjni_pgconn *conn, const char *buffer, int nbytes)) \
	X(putCopyEnd, int, (sjni_pgconn *conn, const char *errormsg)) \
	X(getCopyData, int, (sjni_pgconn *conn, char **buffer, int async)) \
	X(notifies, sjni_pgnotify *, (sjni_pgconn *conn))

/*
 * Optional functions, in feature-bit order (bit 0 first): libpq 17 and 18 additions
 * and the SPQX extensions. A missing one leaves its pointer NULL.
 */
#define SJNI_OPTIONAL_FUNCTIONS(X) \
	X(closePrepared, sjni_pgresult *, (sjni_pgconn *conn, const char *stmt)) \
	X(closePortal, sjni_pgresult *, (sjni_pgconn *conn, const char *portal)) \
	X(socketPoll, int, (int sock, int forRead, int forWrite, int64_t end_time)) \
	X(getCurrentTimeUSec, int64_t, (void)) \
	X(setChunkedRowsMode, int, (sjni_pgconn *conn, int chunkSize)) \
	X(Xversion, const char *, (void)) \
	X(XclusterDrop, int, (const char *host, const char *port, char *errbuf, int errbufsize)) \
	X(Xreset, int, (sjni_pgconn *conn)) \
	X(Xdump, int, (sjni_pgconn *conn, char **buffer, size_t *length)) \
	X(Xrestore, int, (sjni_pgconn *conn, const char *buffer, size_t length)) \
	X(XbindPortal, sjni_pgresult *, (sjni_pgconn *conn, const char *portalName, \
		const char *stmtName, int nParams, const char *const *paramValues, \
		const int *paramLengths, const int *paramFormats, int resultFormat)) \
	X(XexecutePortal, sjni_pgresult *, (sjni_pgconn *conn, const char *portalName, int maxRows)) \
	X(XresultSuspended, int, (const sjni_pgresult *res))

/* Feature bit numbers: SJNI_FEATURE_closePrepared = 0, ... in the order above. */
enum
{
#define X(name, ret, args) SJNI_FEATURE_##name,
	SJNI_OPTIONAL_FUNCTIONS(X)
#undef X
	SJNI_FEATURE_COUNT
};

struct sjni_api
{
#define X(name, ret, args) ret (*name) args;
	SJNI_REQUIRED_FUNCTIONS(X)
	SJNI_OPTIONAL_FUNCTIONS(X)
#undef X
};

/*
 * The functions of the loaded library. Defined in sjni_util.c, filled by the load
 * native method (sjni_load.c); read only after sjni_require_loaded() said yes.
 */
extern struct sjni_api sjni_pq;

/* ---- kinds of org.stuntgres.pq.PqException (tied to Java by sjni_check.c) ---- */

enum
{
	SJNI_KIND_NOT_LOADED = 1,
	SJNI_KIND_LOAD_FAILED = 2,
	SJNI_KIND_UNSUPPORTED_PLATFORM = 3,
	SJNI_KIND_OUT_OF_MEMORY = 4,
	SJNI_KIND_CLOSED = 5,
	SJNI_KIND_BAD_ARGUMENT = 6,
	SJNI_KIND_TOO_LARGE = 7,
	SJNI_KIND_CALL_FAILED = 8,
	SJNI_KIND_CONNECT_FAILED = 9
};

/* Largest Java array the shim allocates (bytes or elements). */
#define SJNI_MAX_ARRAY 0x7FFFFFF7

/* ---- connection wrapper ---- */

/* One queued notice: fields_len bytes of packed fields, then message_len bytes. */
typedef struct sjni_notice
{
	struct sjni_notice *next;
	int			fields_len;
	int			message_len;
	char		data[];
} sjni_notice;

/* What a Java connection handle points to. */
typedef struct sjni_conn
{
	sjni_pgconn *pg;			/* never NULL between connect and finish */
	sjni_notice *notice_head;	/* oldest queued notice or NULL */
	sjni_notice *notice_tail;
	int			notice_count;
	int			notice_lost;	/* notices dropped because malloc failed */
} sjni_conn;

/* ---- helpers: sjni_load.c ---- */

/* 1 when a library is loaded. */
int			sjni_is_loaded(void);

/* 1 when loaded and no exception pending; otherwise 0. Best-effort NOT_LOADED. */
int			sjni_require_loaded(JNIEnv *env);

/* dlsym of <prefix><name> in the loaded library, NULL when absent or not loaded. */
void	   *sjni_symbol(const char *name);

/* ---- helpers: sjni_util.c ---- */

/* Best-effort PqException(kind, message); preserves an existing pending throwable.
 * Reporting may fail without a pending exception: callers must return failure. */
void		sjni_throw(JNIEnv *env, int kind, const char *fmt,...)
			__attribute__((format(printf, 3, 4)));

/* Best-effort CALL_FAILED with the connection's message; preserves pending identity. */
void		sjni_throw_conn(JNIEnv *env, sjni_conn *conn, const char *what);

/* malloc (at least one byte); NULL on pending entry or failure, with or without
 * a pending exception. Allocation failure attempts OUT_OF_MEMORY reporting. */
void	   *sjni_alloc(JNIEnv *env, size_t size);

/*
 * NUL-terminated malloc copy of a Java byte[] (never NULL here); *len gets the
 * length only on success when len is not NULL. NULL means failure, with or without
 * a pending exception; a failed region copy frees the provisional copy.
 */
char	   *sjni_dup_bytes(JNIEnv *env, jbyteArray array, jsize *len);

/* New byte[] copy (empty success is nonnull); NULL means failure, with or without
 * a pending exception. Preserves pending identity; never publishes a partial copy. */
jbyteArray	sjni_new_bytes(JNIEnv *env, const char *data, size_t len);

/* Borrow the wrapper; NULL on pending entry or handle 0 (best-effort CLOSED).
 * NULL means failure even without a pending exception; never releases the handle. */
sjni_conn  *sjni_conn_of(JNIEnv *env, jlong handle);

/*
 * Pack the error fields of res: for every code of SJNI_DIAG_FIELDS that is present,
 * the code byte, the value bytes and one NUL. Returns the size; writes when out is
 * not NULL (out must have room for the size a call with NULL returned).
 */
size_t		sjni_pack_fields(const sjni_pgresult *res, char *out);

/* Return values of sjni_wait_poll(). */
#define SJNI_POLL_READY       1		/* poll returned > 0; *revents_out set */
#define SJNI_POLL_TIMEOUT     0		/* monotonic deadline expired */
#define SJNI_POLL_CLOCK_ERROR (-1)	/* clock_gettime(CLOCK_MONOTONIC) failed */
#define SJNI_POLL_BAD_FD      (-2)	/* socket_fn returned < 0 */
#define SJNI_POLL_ERROR       (-3)	/* poll() failed (errno != EINTR); *errno_out set */

int			sjni_wait_poll(const sjni_pgconn *pg,
						   int (*socket_fn)(const sjni_pgconn *),
						   int cache_fd, short events,
						   jlong timeout_ms, const struct timespec *start,
						   short *revents_out, int *errno_out);

/* ---- helpers: sjni_result.c ---- */

/*
 * Own res at entry and clear every nonnull res exactly once, including pending entry.
 * NULL res attempts CALL_FAILED with the connection's message unless already pending.
 * Return a complete PqResult or NULL failure, with or without a pending exception.
 */
jobject		sjni_result_to_java(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res);

/* ---- helpers: sjni_notice.c ---- */

/* Install the notice receiver of the shim on a fresh connection. */
void		sjni_notice_install(sjni_conn *conn);

/* Free every queued notice (called by finish). */
void		sjni_notice_discard(sjni_conn *conn);

/* ---- helpers: sjni_params.c ---- */

/*
 * Parameter arrays of execParams and execPrepared. sjni_params_load fills p from
 * the Java arrays (types and formats may be NULL). It zeroes p before any failure;
 * 0 means failure with or without a pending exception. The caller must always call
 * sjni_params_free after failure; it safely releases a half-filled struct.
 */
typedef struct sjni_params
{
	int			count;
	sjni_oid   *types;			/* NULL when the Java array was null */
	const char **values;		/* count pointers; a NULL entry is SQL NULL */
	int		   *lengths;		/* count lengths in bytes */
	int		   *formats;		/* NULL (all text) when the Java array was null */
	char	   *arena;			/* backing store of the values, NUL after each */
} sjni_params;

int			sjni_params_load(JNIEnv *env, jintArray types, jobjectArray values,
							 jintArray formats, sjni_params *p);
void		sjni_params_free(sjni_params *p);

#endif							/* SJNI_H */
