//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

//export spqgo_consume_input
func spqgo_consume_input(h C.uintptr_t, conn *C.SPGconn) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	defer queueNotices(conn, c)
	return boolInt(c.ConsumeInput())
}

//export spqgo_is_busy
func spqgo_is_busy(h C.uintptr_t, conn *C.SPGconn) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	defer queueNotices(conn, c)
	return boolInt(c.IsBusy())
}

//export spqgo_flush
func spqgo_flush(h C.uintptr_t) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = -1
		}
	}()
	return C.int(lookup(h).Flush())
}

//export spqgo_set_nonblocking
func spqgo_set_nonblocking(h C.uintptr_t, arg C.int) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = -1
		}
	}()
	return C.int(lookup(h).SetNonblocking(arg != 0))
}

//export spqgo_is_nonblocking
func spqgo_is_nonblocking(h C.uintptr_t) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	return boolInt(lookup(h).IsNonblocking())
}
