//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

//export spqgo_exec_start
func spqgo_exec_start(h C.uintptr_t, conn *C.SPGconn, wouldBlock *C.int) (rc C.int) {
	defer recoverAsBlocking(&rc, wouldBlock)
	c := lookup(h)
	defer queueNotices(conn, c)
	ready, wb := c.ExecStart()
	*wouldBlock = boolInt(wb)
	return boolInt(ready)
}

//export spqgo_exec_finish
func spqgo_exec_finish(h C.uintptr_t, conn *C.SPGconn, wouldBlock *C.int) (res *C.SPGresult) {
	defer recoverAsBlocking(&res, wouldBlock)
	c := lookup(h)
	defer queueNotices(conn, c)
	r, wb := c.ExecFinish()
	*wouldBlock = boolInt(wb)
	if r == nil {
		return nil
	}
	return newCResult(&conn.hooks, r)
}
