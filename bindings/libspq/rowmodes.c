#include "spq_int.h"
#include "_cgo_export.h"

int
SPQsetSingleRowMode(SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_set_single_row_mode(conn->handle);
}

int
SPQsetChunkedRowsMode(SPGconn *conn, int chunkSize)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_set_chunked_rows_mode(conn->handle, chunkSize);
}
