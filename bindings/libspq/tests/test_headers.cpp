#include <climits>
#include <cstddef>
#include <type_traits>

#include "doctest.h"
#include "libspq-fe.h"
#include "libspq-ext.h"

/* Enumerator values of docs/design/LIBSPQ-CABI.md 2.2. */
/* SPQConnStatusType */
static_assert(SPQ_CONNECTION_OK == 0, "SPQ_CONNECTION_OK");
static_assert(SPQ_CONNECTION_BAD == 1, "SPQ_CONNECTION_BAD");
static_assert(SPQ_CONNECTION_STARTED == 2, "SPQ_CONNECTION_STARTED");
static_assert(SPQ_CONNECTION_MADE == 3, "SPQ_CONNECTION_MADE");
static_assert(SPQ_CONNECTION_AWAITING_RESPONSE == 4, "SPQ_CONNECTION_AWAITING_RESPONSE");
static_assert(SPQ_CONNECTION_AUTH_OK == 5, "SPQ_CONNECTION_AUTH_OK");
static_assert(SPQ_CONNECTION_SETENV == 6, "SPQ_CONNECTION_SETENV");
static_assert(SPQ_CONNECTION_SSL_STARTUP == 7, "SPQ_CONNECTION_SSL_STARTUP");
static_assert(SPQ_CONNECTION_NEEDED == 8, "SPQ_CONNECTION_NEEDED");
static_assert(SPQ_CONNECTION_CHECK_WRITABLE == 9, "SPQ_CONNECTION_CHECK_WRITABLE");
static_assert(SPQ_CONNECTION_CONSUME == 10, "SPQ_CONNECTION_CONSUME");
static_assert(SPQ_CONNECTION_GSS_STARTUP == 11, "SPQ_CONNECTION_GSS_STARTUP");
static_assert(SPQ_CONNECTION_CHECK_TARGET == 12, "SPQ_CONNECTION_CHECK_TARGET");
static_assert(SPQ_CONNECTION_CHECK_STANDBY == 13, "SPQ_CONNECTION_CHECK_STANDBY");
static_assert(SPQ_CONNECTION_ALLOCATED == 14, "SPQ_CONNECTION_ALLOCATED");
static_assert(SPQ_CONNECTION_AUTHENTICATING == 15, "SPQ_CONNECTION_AUTHENTICATING");

/* SPQPostgresPollingStatusType */
static_assert(SPGRES_POLLING_FAILED == 0, "SPGRES_POLLING_FAILED");
static_assert(SPGRES_POLLING_READING == 1, "SPGRES_POLLING_READING");
static_assert(SPGRES_POLLING_WRITING == 2, "SPGRES_POLLING_WRITING");
static_assert(SPGRES_POLLING_OK == 3, "SPGRES_POLLING_OK");
static_assert(SPGRES_POLLING_ACTIVE == 4, "SPGRES_POLLING_ACTIVE");

/* SPQExecStatusType */
static_assert(SPGRES_EMPTY_QUERY == 0, "SPGRES_EMPTY_QUERY");
static_assert(SPGRES_COMMAND_OK == 1, "SPGRES_COMMAND_OK");
static_assert(SPGRES_TUPLES_OK == 2, "SPGRES_TUPLES_OK");
static_assert(SPGRES_COPY_OUT == 3, "SPGRES_COPY_OUT");
static_assert(SPGRES_COPY_IN == 4, "SPGRES_COPY_IN");
static_assert(SPGRES_BAD_RESPONSE == 5, "SPGRES_BAD_RESPONSE");
static_assert(SPGRES_NONFATAL_ERROR == 6, "SPGRES_NONFATAL_ERROR");
static_assert(SPGRES_FATAL_ERROR == 7, "SPGRES_FATAL_ERROR");
static_assert(SPGRES_COPY_BOTH == 8, "SPGRES_COPY_BOTH");
static_assert(SPGRES_SINGLE_TUPLE == 9, "SPGRES_SINGLE_TUPLE");
static_assert(SPGRES_PIPELINE_SYNC == 10, "SPGRES_PIPELINE_SYNC");
static_assert(SPGRES_PIPELINE_ABORTED == 11, "SPGRES_PIPELINE_ABORTED");
static_assert(SPGRES_TUPLES_CHUNK == 12, "SPGRES_TUPLES_CHUNK");

/* SPGTransactionStatusType */
static_assert(SPQTRANS_IDLE == 0, "SPQTRANS_IDLE");
static_assert(SPQTRANS_ACTIVE == 1, "SPQTRANS_ACTIVE");
static_assert(SPQTRANS_INTRANS == 2, "SPQTRANS_INTRANS");
static_assert(SPQTRANS_INERROR == 3, "SPQTRANS_INERROR");
static_assert(SPQTRANS_UNKNOWN == 4, "SPQTRANS_UNKNOWN");

/* SPGVerbosity */
static_assert(SPQERRORS_TERSE == 0, "SPQERRORS_TERSE");
static_assert(SPQERRORS_DEFAULT == 1, "SPQERRORS_DEFAULT");
static_assert(SPQERRORS_VERBOSE == 2, "SPQERRORS_VERBOSE");
static_assert(SPQERRORS_SQLSTATE == 3, "SPQERRORS_SQLSTATE");

/* SPGContextVisibility */
static_assert(SPQSHOW_CONTEXT_NEVER == 0, "SPQSHOW_CONTEXT_NEVER");
static_assert(SPQSHOW_CONTEXT_ERRORS == 1, "SPQSHOW_CONTEXT_ERRORS");
static_assert(SPQSHOW_CONTEXT_ALWAYS == 2, "SPQSHOW_CONTEXT_ALWAYS");

/* SPGPing */
static_assert(SPQPING_OK == 0, "SPQPING_OK");
static_assert(SPQPING_REJECT == 1, "SPQPING_REJECT");
static_assert(SPQPING_NO_RESPONSE == 2, "SPQPING_NO_RESPONSE");
static_assert(SPQPING_NO_ATTEMPT == 3, "SPQPING_NO_ATTEMPT");

/* Field codes of 2.3. */
static_assert(SPG_DIAG_SEVERITY == 'S', "SPG_DIAG_SEVERITY");
static_assert(SPG_DIAG_SEVERITY_NONLOCALIZED == 'V', "SPG_DIAG_SEVERITY_NONLOCALIZED");
static_assert(SPG_DIAG_SQLSTATE == 'C', "SPG_DIAG_SQLSTATE");
static_assert(SPG_DIAG_MESSAGE_PRIMARY == 'M', "SPG_DIAG_MESSAGE_PRIMARY");
static_assert(SPG_DIAG_MESSAGE_DETAIL == 'D', "SPG_DIAG_MESSAGE_DETAIL");
static_assert(SPG_DIAG_MESSAGE_HINT == 'H', "SPG_DIAG_MESSAGE_HINT");
static_assert(SPG_DIAG_STATEMENT_POSITION == 'P', "SPG_DIAG_STATEMENT_POSITION");
static_assert(SPG_DIAG_INTERNAL_POSITION == 'p', "SPG_DIAG_INTERNAL_POSITION");
static_assert(SPG_DIAG_INTERNAL_QUERY == 'q', "SPG_DIAG_INTERNAL_QUERY");
static_assert(SPG_DIAG_CONTEXT == 'W', "SPG_DIAG_CONTEXT");
static_assert(SPG_DIAG_SCHEMA_NAME == 's', "SPG_DIAG_SCHEMA_NAME");
static_assert(SPG_DIAG_TABLE_NAME == 't', "SPG_DIAG_TABLE_NAME");
static_assert(SPG_DIAG_COLUMN_NAME == 'c', "SPG_DIAG_COLUMN_NAME");
static_assert(SPG_DIAG_DATATYPE_NAME == 'd', "SPG_DIAG_DATATYPE_NAME");
static_assert(SPG_DIAG_CONSTRAINT_NAME == 'n', "SPG_DIAG_CONSTRAINT_NAME");
static_assert(SPG_DIAG_SOURCE_FILE == 'F', "SPG_DIAG_SOURCE_FILE");
static_assert(SPG_DIAG_SOURCE_LINE == 'L', "SPG_DIAG_SOURCE_LINE");
static_assert(SPG_DIAG_SOURCE_FUNCTION == 'R', "SPG_DIAG_SOURCE_FUNCTION");

/* Scalar macros of 2.3. */
static_assert(SPQ_QUERY_PARAM_MAX_LIMIT == 65535, "SPQ_QUERY_PARAM_MAX_LIMIT");
static_assert(SPQInvalidOid == 0, "SPQInvalidOid");
static_assert(SPQ_OID_MAX == UINT_MAX, "SPQ_OID_MAX");

/* Function-like macros of 2.3, unevaluated. */
static_assert(std::is_same<decltype(SPQatooid("1")), SPQOid>::value, "SPQatooid yields SPQOid");
static_assert(std::is_same<decltype(SPQfreeNotify(static_cast<void *>(nullptr))), void>::value,
              "SPQfreeNotify yields void");

/* Scalar types. */
static_assert(std::is_same<SPQOid, unsigned int>::value, "SPQOid is unsigned int");
static_assert(sizeof(SPQOid) == 4, "SPQOid is 4 bytes");
static_assert(sizeof(spg_usec_time_t) == 8, "spg_usec_time_t is 8 bytes");
static_assert(sizeof(spg_int64) == 8, "spg_int64 is 8 bytes");

/* SPGnotify layout. */
static_assert(offsetof(SPGnotify, relname) == 0, "SPGnotify.relname first");
static_assert(offsetof(SPGnotify, relname) < offsetof(SPGnotify, be_pid), "SPGnotify order");
static_assert(offsetof(SPGnotify, be_pid) < offsetof(SPGnotify, extra), "SPGnotify order");
static_assert(offsetof(SPGnotify, extra) < offsetof(SPGnotify, next), "SPGnotify order");
static_assert(std::is_same<decltype(SPGnotify::relname), char *>::value, "SPGnotify.relname");
static_assert(std::is_same<decltype(SPGnotify::be_pid), int>::value, "SPGnotify.be_pid");
static_assert(std::is_same<decltype(SPGnotify::extra), char *>::value, "SPGnotify.extra");
static_assert(std::is_same<decltype(SPGnotify::next), SPGnotify *>::value, "SPGnotify.next");

/* SPQconninfoOption layout. */
static_assert(offsetof(SPQconninfoOption, keyword) == 0, "SPQconninfoOption.keyword first");
static_assert(offsetof(SPQconninfoOption, keyword) < offsetof(SPQconninfoOption, envvar), "SPQconninfoOption order");
static_assert(offsetof(SPQconninfoOption, envvar) < offsetof(SPQconninfoOption, compiled), "SPQconninfoOption order");
static_assert(offsetof(SPQconninfoOption, compiled) < offsetof(SPQconninfoOption, val), "SPQconninfoOption order");
static_assert(offsetof(SPQconninfoOption, val) < offsetof(SPQconninfoOption, label), "SPQconninfoOption order");
static_assert(offsetof(SPQconninfoOption, label) < offsetof(SPQconninfoOption, dispchar), "SPQconninfoOption order");
static_assert(offsetof(SPQconninfoOption, dispchar) < offsetof(SPQconninfoOption, dispsize), "SPQconninfoOption order");
static_assert(std::is_same<decltype(SPQconninfoOption::keyword), char *>::value, "SPQconninfoOption.keyword");
static_assert(std::is_same<decltype(SPQconninfoOption::envvar), char *>::value, "SPQconninfoOption.envvar");
static_assert(std::is_same<decltype(SPQconninfoOption::compiled), char *>::value, "SPQconninfoOption.compiled");
static_assert(std::is_same<decltype(SPQconninfoOption::val), char *>::value, "SPQconninfoOption.val");
static_assert(std::is_same<decltype(SPQconninfoOption::label), char *>::value, "SPQconninfoOption.label");
static_assert(std::is_same<decltype(SPQconninfoOption::dispchar), char *>::value, "SPQconninfoOption.dispchar");
static_assert(std::is_same<decltype(SPQconninfoOption::dispsize), int>::value, "SPQconninfoOption.dispsize");

/* Callback types. */
static_assert(std::is_same<SPQnoticeReceiver, void (*)(void *, const SPGresult *)>::value, "SPQnoticeReceiver");
static_assert(std::is_same<SPQnoticeProcessor, void (*)(void *, const char *)>::value, "SPQnoticeProcessor");

TEST_CASE("headers: constants") {
    CHECK(SPQInvalidOid == 0);
    CHECK(SPQ_OID_MAX == UINT_MAX);
    CHECK(SPQ_QUERY_PARAM_MAX_LIMIT == 65535);
    CHECK(SPQatooid("4294967295") == SPQ_OID_MAX);
    CHECK(SPQatooid("23") == 23u);
}
