/*
 * libspq-fe.h
 *	  Public interface of libspq, the C binding of the embedded stuntgres engine.
 *	  See docs/LIBSPQ.md. Names follow libpq with an added S prefix.
 */
#ifndef LIBSPQ_FE_H
#define LIBSPQ_FE_H

#include <limits.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

#ifdef __cplusplus
extern "C"
{
#endif

#if defined(__GNUC__)
#define SPQ_API __attribute__((visibility("default")))
#else
#define SPQ_API
#endif

/* Object identifiers. */
typedef unsigned int SPQOid;

#ifdef __cplusplus
#define SPQInvalidOid		(SPQOid(0))
#else
#define SPQInvalidOid		((SPQOid) 0)
#endif
#define SPQ_OID_MAX  UINT_MAX
#define SPQatooid(x) ((SPQOid) strtoul((x), NULL, 10))

typedef int64_t spg_int64;
typedef int64_t spg_usec_time_t;

/* Field codes for SPQresultErrorField. */
#define SPG_DIAG_SEVERITY                  'S'
#define SPG_DIAG_SEVERITY_NONLOCALIZED     'V'
#define SPG_DIAG_SQLSTATE                  'C'
#define SPG_DIAG_MESSAGE_PRIMARY           'M'
#define SPG_DIAG_MESSAGE_DETAIL            'D'
#define SPG_DIAG_MESSAGE_HINT              'H'
#define SPG_DIAG_STATEMENT_POSITION        'P'
#define SPG_DIAG_INTERNAL_POSITION         'p'
#define SPG_DIAG_INTERNAL_QUERY            'q'
#define SPG_DIAG_CONTEXT                   'W'
#define SPG_DIAG_SCHEMA_NAME               's'
#define SPG_DIAG_TABLE_NAME                't'
#define SPG_DIAG_COLUMN_NAME               'c'
#define SPG_DIAG_DATATYPE_NAME             'd'
#define SPG_DIAG_CONSTRAINT_NAME           'n'
#define SPG_DIAG_SOURCE_FILE               'F'
#define SPG_DIAG_SOURCE_LINE               'L'
#define SPG_DIAG_SOURCE_FUNCTION           'R'

/* Largest number of parameters of one command. */
#define SPQ_QUERY_PARAM_MAX_LIMIT 65535

typedef enum
{
	SPQ_CONNECTION_OK = 0,
	SPQ_CONNECTION_BAD,
	SPQ_CONNECTION_STARTED,
	SPQ_CONNECTION_MADE,
	SPQ_CONNECTION_AWAITING_RESPONSE,
	SPQ_CONNECTION_AUTH_OK,
	SPQ_CONNECTION_SETENV,
	SPQ_CONNECTION_SSL_STARTUP,
	SPQ_CONNECTION_NEEDED,
	SPQ_CONNECTION_CHECK_WRITABLE,
	SPQ_CONNECTION_CONSUME,
	SPQ_CONNECTION_GSS_STARTUP,
	SPQ_CONNECTION_CHECK_TARGET,
	SPQ_CONNECTION_CHECK_STANDBY,
	SPQ_CONNECTION_ALLOCATED,
	SPQ_CONNECTION_AUTHENTICATING
} SPQConnStatusType;

typedef enum
{
	SPGRES_POLLING_FAILED = 0,
	SPGRES_POLLING_READING,
	SPGRES_POLLING_WRITING,
	SPGRES_POLLING_OK,
	SPGRES_POLLING_ACTIVE
} SPQPostgresPollingStatusType;

typedef enum
{
	SPGRES_EMPTY_QUERY = 0,
	SPGRES_COMMAND_OK,
	SPGRES_TUPLES_OK,
	SPGRES_COPY_OUT,
	SPGRES_COPY_IN,
	SPGRES_BAD_RESPONSE,
	SPGRES_NONFATAL_ERROR,
	SPGRES_FATAL_ERROR,
	SPGRES_COPY_BOTH,
	SPGRES_SINGLE_TUPLE,
	SPGRES_PIPELINE_SYNC,
	SPGRES_PIPELINE_ABORTED,
	SPGRES_TUPLES_CHUNK
} SPQExecStatusType;

typedef enum
{
	SPQTRANS_IDLE = 0,
	SPQTRANS_ACTIVE,
	SPQTRANS_INTRANS,
	SPQTRANS_INERROR,
	SPQTRANS_UNKNOWN
} SPGTransactionStatusType;

typedef enum
{
	SPQERRORS_TERSE = 0,
	SPQERRORS_DEFAULT,
	SPQERRORS_VERBOSE,
	SPQERRORS_SQLSTATE
} SPGVerbosity;

typedef enum
{
	SPQSHOW_CONTEXT_NEVER = 0,
	SPQSHOW_CONTEXT_ERRORS,
	SPQSHOW_CONTEXT_ALWAYS
} SPGContextVisibility;

typedef enum
{
	SPQPING_OK = 0,
	SPQPING_REJECT,
	SPQPING_NO_RESPONSE,
	SPQPING_NO_ATTEMPT
} SPGPing;

typedef struct spg_conn SPGconn;
typedef struct spg_result SPGresult;
typedef struct spg_cancel SPGcancel;

/* One notification; release with SPQfreemem. */
typedef struct spgNotify
{
	char	   *relname;
	int			be_pid;
	char	   *extra;
	struct spgNotify *next;
} SPGnotify;

/* One connection option; arrays end with a NULL keyword. */
typedef struct _SPQconninfoOption
{
	char	   *keyword;
	char	   *envvar;
	char	   *compiled;
	char	   *val;
	char	   *label;
	char	   *dispchar;
	int			dispsize;
} SPQconninfoOption;

typedef void (*SPQnoticeReceiver) (void *arg, const SPGresult *res);
typedef void (*SPQnoticeProcessor) (void *arg, const char *message);

/* Connect */
SPQ_API extern SPGconn *SPQconnectdb(const char *conninfo);
SPQ_API extern SPGconn *SPQconnectdbParams(const char *const *keywords, const char *const *values, int expand_dbname);
SPQ_API extern SPGconn *SPQconnectStart(const char *conninfo);
SPQ_API extern SPGconn *SPQconnectStartParams(const char *const *keywords, const char *const *values, int expand_dbname);
SPQ_API extern SPQPostgresPollingStatusType SPQconnectPoll(SPGconn *conn);
SPQ_API extern void SPQfinish(SPGconn *conn);
SPQ_API extern void SPQreset(SPGconn *conn);
SPQ_API extern SPGPing SPQping(const char *conninfo);
SPQ_API extern SPGPing SPQpingParams(const char *const *keywords, const char *const *values, int expand_dbname);

/* Connection options */
SPQ_API extern SPQconninfoOption *SPQconninfoParse(const char *conninfo, char **errmsg);
SPQ_API extern SPQconninfoOption *SPQconndefaults(void);
SPQ_API extern SPQconninfoOption *SPQconninfo(SPGconn *conn);
SPQ_API extern void SPQconninfoFree(SPQconninfoOption *connOptions);

/* Status */
SPQ_API extern SPQConnStatusType SPQstatus(const SPGconn *conn);
SPQ_API extern SPGTransactionStatusType SPQtransactionStatus(const SPGconn *conn);
SPQ_API extern char *SPQerrorMessage(const SPGconn *conn);
SPQ_API extern char *SPQdb(const SPGconn *conn);
SPQ_API extern char *SPQuser(const SPGconn *conn);
SPQ_API extern char *SPQpass(const SPGconn *conn);
SPQ_API extern char *SPQhost(const SPGconn *conn);
SPQ_API extern char *SPQport(const SPGconn *conn);
SPQ_API extern char *SPQoptions(const SPGconn *conn);
SPQ_API extern const char *SPQparameterStatus(const SPGconn *conn, const char *paramName);
SPQ_API extern int SPQprotocolVersion(const SPGconn *conn);
SPQ_API extern int SPQserverVersion(const SPGconn *conn);
SPQ_API extern int SPQbackendPID(const SPGconn *conn);
SPQ_API extern int SPQsocket(const SPGconn *conn);
SPQ_API extern int SPQclientEncoding(const SPGconn *conn);
SPQ_API extern int SPQsetClientEncoding(SPGconn *conn, const char *encoding);
SPQ_API extern int SPQlibVersion(void);
SPQ_API extern int SPQisthreadsafe(void);
SPQ_API extern const char *spg_encoding_to_char(int encoding);
SPQ_API extern int spg_char_to_encoding(const char *name);

/* Nonblocking execution */
SPQ_API extern int SPQsendQuery(SPGconn *conn, const char *query);
SPQ_API extern int SPQsendQueryParams(SPGconn *conn, const char *command, int nParams, const SPQOid *paramTypes, const char *const *paramValues, const int *paramLengths, const int *paramFormats, int resultFormat);
SPQ_API extern int SPQsendPrepare(SPGconn *conn, const char *stmtName, const char *query, int nParams, const SPQOid *paramTypes);
SPQ_API extern int SPQsendQueryPrepared(SPGconn *conn, const char *stmtName, int nParams, const char *const *paramValues, const int *paramLengths, const int *paramFormats, int resultFormat);
SPQ_API extern int SPQsendDescribePrepared(SPGconn *conn, const char *stmt);
SPQ_API extern int SPQsendDescribePortal(SPGconn *conn, const char *portal);
SPQ_API extern int SPQsendClosePrepared(SPGconn *conn, const char *stmt);
SPQ_API extern int SPQsendClosePortal(SPGconn *conn, const char *portal);
SPQ_API extern SPGresult *SPQgetResult(SPGconn *conn);
SPQ_API extern int SPQconsumeInput(SPGconn *conn);
SPQ_API extern int SPQisBusy(SPGconn *conn);
SPQ_API extern int SPQflush(SPGconn *conn);
SPQ_API extern int SPQsetnonblocking(SPGconn *conn, int arg);
SPQ_API extern int SPQisnonblocking(const SPGconn *conn);
SPQ_API extern int SPQsocketPoll(int sock, int forRead, int forWrite, spg_usec_time_t end_time);
SPQ_API extern spg_usec_time_t SPQgetCurrentTimeUSec(void);

/* Row-by-row retrieval */
SPQ_API extern int SPQsetSingleRowMode(SPGconn *conn);
SPQ_API extern int SPQsetChunkedRowsMode(SPGconn *conn, int chunkSize);

/* Blocking execution */
SPQ_API extern SPGresult *SPQexec(SPGconn *conn, const char *query);
SPQ_API extern SPGresult *SPQexecParams(SPGconn *conn, const char *command, int nParams, const SPQOid *paramTypes, const char *const *paramValues, const int *paramLengths, const int *paramFormats, int resultFormat);
SPQ_API extern SPGresult *SPQprepare(SPGconn *conn, const char *stmtName, const char *query, int nParams, const SPQOid *paramTypes);
SPQ_API extern SPGresult *SPQexecPrepared(SPGconn *conn, const char *stmtName, int nParams, const char *const *paramValues, const int *paramLengths, const int *paramFormats, int resultFormat);
SPQ_API extern SPGresult *SPQdescribePrepared(SPGconn *conn, const char *stmt);
SPQ_API extern SPGresult *SPQdescribePortal(SPGconn *conn, const char *portal);
SPQ_API extern SPGresult *SPQclosePrepared(SPGconn *conn, const char *stmt);
SPQ_API extern SPGresult *SPQclosePortal(SPGconn *conn, const char *portal);

/* Results */
SPQ_API extern SPQExecStatusType SPQresultStatus(const SPGresult *res);
SPQ_API extern char *SPQresStatus(SPQExecStatusType status);
SPQ_API extern int SPQntuples(const SPGresult *res);
SPQ_API extern int SPQnfields(const SPGresult *res);
SPQ_API extern int SPQbinaryTuples(const SPGresult *res);
SPQ_API extern char *SPQfname(const SPGresult *res, int field_num);
SPQ_API extern int SPQfnumber(const SPGresult *res, const char *field_name);
SPQ_API extern SPQOid SPQftable(const SPGresult *res, int field_num);
SPQ_API extern int SPQftablecol(const SPGresult *res, int field_num);
SPQ_API extern int SPQfformat(const SPGresult *res, int field_num);
SPQ_API extern SPQOid SPQftype(const SPGresult *res, int field_num);
SPQ_API extern int SPQfsize(const SPGresult *res, int field_num);
SPQ_API extern int SPQfmod(const SPGresult *res, int field_num);
SPQ_API extern char *SPQgetvalue(const SPGresult *res, int tup_num, int field_num);
SPQ_API extern int SPQgetlength(const SPGresult *res, int tup_num, int field_num);
SPQ_API extern int SPQgetisnull(const SPGresult *res, int tup_num, int field_num);
SPQ_API extern int SPQnparams(const SPGresult *res);
SPQ_API extern SPQOid SPQparamtype(const SPGresult *res, int param_num);
SPQ_API extern char *SPQcmdStatus(SPGresult *res);
SPQ_API extern char *SPQcmdTuples(SPGresult *res);
SPQ_API extern SPQOid SPQoidValue(const SPGresult *res);
SPQ_API extern size_t SPQresultMemorySize(const SPGresult *res);
SPQ_API extern void SPQclear(SPGresult *res);
SPQ_API extern void SPQfreemem(void *ptr);

/* Errors and notices */
SPQ_API extern char *SPQresultErrorMessage(const SPGresult *res);
SPQ_API extern char *SPQresultErrorField(const SPGresult *res, int fieldcode);
SPQ_API extern char *SPQresultVerboseErrorMessage(const SPGresult *res, SPGVerbosity verbosity, SPGContextVisibility show_context);
SPQ_API extern SPGVerbosity SPQsetErrorVerbosity(SPGconn *conn, SPGVerbosity verbosity);
SPQ_API extern SPGContextVisibility SPQsetErrorContextVisibility(SPGconn *conn, SPGContextVisibility show_context);
SPQ_API extern SPQnoticeReceiver SPQsetNoticeReceiver(SPGconn *conn, SPQnoticeReceiver proc, void *arg);
SPQ_API extern SPQnoticeProcessor SPQsetNoticeProcessor(SPGconn *conn, SPQnoticeProcessor proc, void *arg);

/* Escaping */
SPQ_API extern char *SPQescapeLiteral(SPGconn *conn, const char *str, size_t len);
SPQ_API extern char *SPQescapeIdentifier(SPGconn *conn, const char *str, size_t len);
SPQ_API extern size_t SPQescapeStringConn(SPGconn *conn, char *to, const char *from, size_t length, int *error);
SPQ_API extern size_t SPQescapeString(char *to, const char *from, size_t length);
SPQ_API extern unsigned char *SPQescapeByteaConn(SPGconn *conn, const unsigned char *from, size_t from_length, size_t *to_length);
SPQ_API extern unsigned char *SPQescapeBytea(const unsigned char *from, size_t from_length, size_t *to_length);
SPQ_API extern unsigned char *SPQunescapeBytea(const unsigned char *strtext, size_t *retbuflen);

/* Cancel */
SPQ_API extern SPGcancel *SPQgetCancel(SPGconn *conn);
SPQ_API extern int SPQcancel(SPGcancel *cancel, char *errbuf, int errbufsize);
SPQ_API extern void SPQfreeCancel(SPGcancel *cancel);

/* COPY */
SPQ_API extern int SPQputCopyData(SPGconn *conn, const char *buffer, int nbytes);
SPQ_API extern int SPQputCopyEnd(SPGconn *conn, const char *errormsg);
SPQ_API extern int SPQgetCopyData(SPGconn *conn, char **buffer, int async);

/* Notifications */
SPQ_API extern SPGnotify *SPQnotifies(SPGconn *conn);

#define SPQfreeNotify(ptr) SPQfreemem(ptr)

#ifdef __cplusplus
}
#endif

#endif							/* LIBSPQ_FE_H */
