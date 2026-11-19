//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

import "unsafe"

//export spqgo_put_copy_data
func spqgo_put_copy_data(h C.uintptr_t, conn *C.SPGconn, buffer *C.char, nbytes C.int) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = -1
		}
	}()
	c := lookup(h)
	defer queueNotices(conn, c)
	var data []byte
	if buffer != nil && nbytes > 0 {
		// PutCopyData copies this borrowed view before enqueueing it.
		data = unsafe.Slice((*byte)(unsafe.Pointer(buffer)), int(nbytes))
	}
	return C.int(c.PutCopyData(data))
}

//export spqgo_put_copy_end
func spqgo_put_copy_end(h C.uintptr_t, errormsg *C.char) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = -1
		}
	}()
	return C.int(lookup(h).PutCopyEnd(optString(errormsg)))
}

//export spqgo_get_copy_data
func spqgo_get_copy_data(h C.uintptr_t, conn *C.SPGconn, buffer **C.char) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = -2
		}
	}()
	c := lookup(h)
	defer queueNotices(conn, c)
	row, n := c.GetCopyData()
	if n > 0 {
		p := C.malloc(C.size_t(n) + 1)
		out := unsafe.Slice((*byte)(p), n+1)
		copy(out[:n], row)
		out[n] = 0
		*buffer = (*C.char)(p)
	}
	return C.int(n)
}
