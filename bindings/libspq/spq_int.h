/*
 * spq_int.h
 *	  Private declarations shared by the C files and the cgo preambles of
 *	  bindings/libspq. Not installed.
 */
#ifndef SPQ_INT_H
#define SPQ_INT_H

#include <stddef.h>
#include <stdint.h>

#include "libspq-fe.h"
#include "libspq-ext.h"

#define SPQ_CMDSTATUS_LEN 64

/* Selectors of spqgo_conn_string and indexes of spg_conn.str. */
enum spq_str
{
	SPQ_STR_ERROR = 0,
	SPQ_STR_DB,
	SPQ_STR_USER,
	SPQ_STR_PASS,
	SPQ_STR_HOST,
	SPQ_STR_PORT,
	SPQ_STR_OPTIONS,
	SPQ_STR_COUNT
};

/* Selectors of spqgo_conn_int. */
enum spq_int
{
	SPQ_INT_STATUS = 0,
	SPQ_INT_TRANSACTION_STATUS,
	SPQ_INT_PROTOCOL_VERSION,
	SPQ_INT_SERVER_VERSION,
	SPQ_INT_BACKEND_PID,
	SPQ_INT_SOCKET,
	SPQ_INT_CANCEL_FD
};

/* Notice hooks of a connection; a result keeps the copy it was created with. */
struct spq_hooks
{
	SPQnoticeReceiver noticeRec;
	void	   *noticeRecArg;
	SPQnoticeProcessor noticeProc;
	void	   *noticeProcArg;
};

/* One cached SPQparameterStatus value. */
struct spq_param
{
	struct spq_param *next;
	char	   *name;
	char	   *value;
};

struct spg_conn
{
	uintptr_t	handle;			/* runtime/cgo.Handle of the *spq.Conn; 0 when
								 * the object was built without entering Go */
	struct spq_hooks hooks;
	int			notice_queue;	/* 1: notices stay queued (SPQXsetNoticeQueue) */
	SPGresult  *notices_head;	/* notices handed over by Go, oldest first */
	SPGresult  *notices_tail;
	char	   *str[SPQ_STR_COUNT];	/* strings returned by accessors */
	struct spq_param *params;
};

struct spq_field
{
	char	   *name;
	SPQOid		tableid;
	int			columnid;
	int			format;
	SPQOid		typid;
	int			typlen;
	int			atttypmod;
};

struct spq_errfield
{
	char		code;
	char	   *value;
};

struct spq_cell
{
	int			len;			/* -1 for SQL NULL */
	char	   *value;			/* NUL-terminated; null_field for SQL NULL */
};

struct spg_result
{
	SPQExecStatusType status;
	int			ntups;
	int			nfields;
	int			nparams;
	int			binary;
	int			client_encoding;
	int			suspended;		/* SPQXresultSuspended; 0 otherwise */
	struct spq_field *fields;	/* nfields entries */
	SPQOid	   *paramTypes;		/* nparams entries */
	struct spq_cell *cells;		/* ntups * nfields entries, row-major */
	char	   *data;			/* copy of the DataRow bodies; cells point into it */
	char		cmdStatus[SPQ_CMDSTATUS_LEN];
	char	   *cmdTuples;		/* row count as text, "" when the tag has none */
	int			cmdTuplesOk;	/* 0: the tag could not be interpreted */
	SPQOid		oidValue;
	char	   *errMsg;			/* formatted message, NULL when none */
	char	   *errQuery;		/* query text kept for position display, or NULL */
	struct spq_errfield *errFields;
	int			nerrFields;
	size_t		memsize;		/* bytes allocated for this result */
	struct spq_hooks hooks;
	SPGresult  *next;			/* link in spg_conn.notices_* */
	char		null_field[1];	/* the value of every SQL NULL: "" */
};

struct spg_cancel
{
	int			fd;				/* owned duplicate of the current Go cancel writer */
};

/* guard.c */
extern const char spq_child_message[];
extern int	spq_in_child(void);

/* conn.c */
extern SPGconn *spq_conn_alloc(void);
extern int	spq_conn_usable(const SPGconn *conn);

/* notices.c */
extern void spq_default_hooks(struct spq_hooks *hooks);
extern void spq_conn_queue_notice(SPGconn *conn, SPGresult *res);
extern SPGresult *spq_pop_notice(SPGconn *conn);
extern void spq_deliver_notices(SPGconn *conn);
extern void spq_discard_notices(SPGconn *conn);
extern void spq_internal_notice(const struct spq_hooks *hooks, const char *fmt,...)
			__attribute__((format(printf, 2, 3)));

/* result.c: builders called from Go. Each returns 1, or 0 when out of memory or
 * given inconsistent data. char * arguments documented as "owned" were allocated
 * with malloc by the caller and belong to the result afterwards, also on failure. */
extern SPGresult *spq_result_new(const struct spq_hooks *hooks, int status, int client_encoding);
extern int	spq_result_set_fields(SPGresult *res, int nfields);
extern int	spq_result_set_field(SPGresult *res, int i, char *name_owned, SPQOid tableid, int columnid,
								 int format, SPQOid typid, int typlen, int atttypmod);
extern int	spq_result_set_params(SPGresult *res, int nparams, const SPQOid *types);
extern int	spq_result_set_command(SPGresult *res, const char *cmdStatus, size_t cmdStatusLen,
								   char *cmdTuples_owned, int cmdTuplesOk, SPQOid oidValue,
								   int binary, int suspended);
extern int	spq_result_set_error(SPGresult *res, char *message_owned, char *query_owned);
extern int	spq_result_set_error_fields(SPGresult *res, int nfields);
extern int	spq_result_set_error_field(SPGresult *res, int i, char code, char *value_owned);
extern int	spq_result_load_rows(SPGresult *res, const char *data, size_t len, int ntups);

/* query.c */
extern int	spq_wait_readable(SPGconn *conn);
extern int	spq_wait_again(SPGconn *conn, int would_block);

/* exec.c */
extern int	spq_exec_begin(SPGconn *conn);
extern SPGresult *spq_exec_finish_sent(SPGconn *conn, int sent);

/* conninfo.c: builders called from Go; strings are owned as above */
extern SPQconninfoOption *spq_conninfo_new(int n);
extern void spq_conninfo_set(SPQconninfoOption *options, int i, char *keyword_owned, char *envvar_owned,
							 char *compiled_owned, char *val_owned, char *label_owned,
							 char *dispchar_owned, int dispsize);

/* notify.c: builder called from Go; the strings are copied */
extern SPGnotify *spq_notify_new(const char *relname, int be_pid, const char *extra);

#endif							/* SPQ_INT_H */
