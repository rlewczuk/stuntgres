/* sjni_check.c - compile-time ties between sjni.h and the Java constants. */
#include "sjni.h"
#include "org_stuntgres_pq_ConnStatus.h"
#include "org_stuntgres_pq_DiagField.h"
#include "org_stuntgres_pq_ExecStatus.h"
#include "org_stuntgres_pq_Feature.h"
#include "org_stuntgres_pq_PqException.h"
#include "org_stuntgres_pq_TransactionStatus.h"

#define SAME(java, c) _Static_assert((java) == (c), #java " differs from " #c)

SAME(org_stuntgres_pq_ConnStatus_OK, SJNI_CONNECTION_OK);
SAME(org_stuntgres_pq_ConnStatus_BAD, SJNI_CONNECTION_BAD);

SAME(org_stuntgres_pq_ExecStatus_EMPTY_QUERY, SJNI_RES_EMPTY_QUERY);
SAME(org_stuntgres_pq_ExecStatus_COMMAND_OK, SJNI_RES_COMMAND_OK);
SAME(org_stuntgres_pq_ExecStatus_TUPLES_OK, SJNI_RES_TUPLES_OK);
SAME(org_stuntgres_pq_ExecStatus_COPY_OUT, SJNI_RES_COPY_OUT);
SAME(org_stuntgres_pq_ExecStatus_COPY_IN, SJNI_RES_COPY_IN);
SAME(org_stuntgres_pq_ExecStatus_BAD_RESPONSE, SJNI_RES_BAD_RESPONSE);
SAME(org_stuntgres_pq_ExecStatus_NONFATAL_ERROR, SJNI_RES_NONFATAL_ERROR);
SAME(org_stuntgres_pq_ExecStatus_FATAL_ERROR, SJNI_RES_FATAL_ERROR);
SAME(org_stuntgres_pq_ExecStatus_COPY_BOTH, SJNI_RES_COPY_BOTH);
SAME(org_stuntgres_pq_ExecStatus_SINGLE_TUPLE, SJNI_RES_SINGLE_TUPLE);
SAME(org_stuntgres_pq_ExecStatus_PIPELINE_SYNC, SJNI_RES_PIPELINE_SYNC);
SAME(org_stuntgres_pq_ExecStatus_PIPELINE_ABORTED, SJNI_RES_PIPELINE_ABORTED);
SAME(org_stuntgres_pq_ExecStatus_TUPLES_CHUNK, SJNI_RES_TUPLES_CHUNK);

SAME(org_stuntgres_pq_TransactionStatus_IDLE, SJNI_TRANS_IDLE);
SAME(org_stuntgres_pq_TransactionStatus_ACTIVE, SJNI_TRANS_ACTIVE);
SAME(org_stuntgres_pq_TransactionStatus_INTRANS, SJNI_TRANS_INTRANS);
SAME(org_stuntgres_pq_TransactionStatus_INERROR, SJNI_TRANS_INERROR);
SAME(org_stuntgres_pq_TransactionStatus_UNKNOWN, SJNI_TRANS_UNKNOWN);

#define X(name, code) SAME(org_stuntgres_pq_DiagField_##name, code);
SJNI_DIAG_FIELDS(X)
#undef X

SAME(org_stuntgres_pq_Feature_CLOSE_PREPARED, SJNI_FEATURE_closePrepared);
SAME(org_stuntgres_pq_Feature_CLOSE_PORTAL, SJNI_FEATURE_closePortal);
SAME(org_stuntgres_pq_Feature_SOCKET_POLL, SJNI_FEATURE_socketPoll);
SAME(org_stuntgres_pq_Feature_CURRENT_TIME_USEC, SJNI_FEATURE_getCurrentTimeUSec);
SAME(org_stuntgres_pq_Feature_CHUNKED_ROWS, SJNI_FEATURE_setChunkedRowsMode);
SAME(org_stuntgres_pq_Feature_EXT_VERSION, SJNI_FEATURE_Xversion);
SAME(org_stuntgres_pq_Feature_EXT_CLUSTER_DROP, SJNI_FEATURE_XclusterDrop);
SAME(org_stuntgres_pq_Feature_EXT_RESET, SJNI_FEATURE_Xreset);
SAME(org_stuntgres_pq_Feature_EXT_DUMP, SJNI_FEATURE_Xdump);
SAME(org_stuntgres_pq_Feature_EXT_RESTORE, SJNI_FEATURE_Xrestore);
SAME(org_stuntgres_pq_Feature_EXT_BIND_PORTAL, SJNI_FEATURE_XbindPortal);
SAME(org_stuntgres_pq_Feature_EXT_EXECUTE_PORTAL, SJNI_FEATURE_XexecutePortal);
SAME(org_stuntgres_pq_Feature_EXT_RESULT_SUSPENDED, SJNI_FEATURE_XresultSuspended);
SAME(org_stuntgres_pq_Feature_COUNT, SJNI_FEATURE_COUNT);

SAME(org_stuntgres_pq_PqException_NOT_LOADED, SJNI_KIND_NOT_LOADED);
SAME(org_stuntgres_pq_PqException_LOAD_FAILED, SJNI_KIND_LOAD_FAILED);
SAME(org_stuntgres_pq_PqException_UNSUPPORTED_PLATFORM, SJNI_KIND_UNSUPPORTED_PLATFORM);
SAME(org_stuntgres_pq_PqException_OUT_OF_MEMORY, SJNI_KIND_OUT_OF_MEMORY);
SAME(org_stuntgres_pq_PqException_CLOSED, SJNI_KIND_CLOSED);
SAME(org_stuntgres_pq_PqException_BAD_ARGUMENT, SJNI_KIND_BAD_ARGUMENT);
SAME(org_stuntgres_pq_PqException_TOO_LARGE, SJNI_KIND_TOO_LARGE);
SAME(org_stuntgres_pq_PqException_CALL_FAILED, SJNI_KIND_CALL_FAILED);
