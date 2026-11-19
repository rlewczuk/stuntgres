//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

//export spqgo_set_single_row_mode
func spqgo_set_single_row_mode(h C.uintptr_t) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	return boolInt(lookup(h).SetSingleRowMode())
}

//export spqgo_set_chunked_rows_mode
func spqgo_set_chunked_rows_mode(h C.uintptr_t, n C.int) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	return boolInt(lookup(h).SetChunkedRowsMode(int(n)))
}
