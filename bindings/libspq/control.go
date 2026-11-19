//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

import "stuntgres/bindings/libspq/spq"

//export spqgo_cluster_drop
func spqgo_cluster_drop(host, port *C.char) (errmsg *C.char) {
	defer func() {
		if recover() != nil {
			errmsg = C.CString("libspq: internal error")
		}
	}()
	if err := spq.DropCluster(goString(host), goString(port)); err != nil {
		return C.CString(err.Error())
	}
	return nil
}

//export spqgo_reset_database
func spqgo_reset_database(h C.uintptr_t) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	return boolInt(lookup(h).ResetDatabase())
}
