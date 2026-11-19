//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

//export spqgo_send_query
func spqgo_send_query(h C.uintptr_t, query *C.char) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	return boolInt(c.SendQuery(optString(query)))
}

//export spqgo_get_result
func spqgo_get_result(h C.uintptr_t, conn *C.SPGconn, wouldBlock *C.int) (res *C.SPGresult) {
	defer func() {
		if recover() != nil {
			res = nil
			*wouldBlock = 0
		}
	}()
	c := lookup(h)
	defer queueNotices(conn, c)
	r, wb := c.GetResult()
	*wouldBlock = boolInt(wb)
	if r == nil {
		return nil
	}
	return newCResult(&conn.hooks, r)
}
