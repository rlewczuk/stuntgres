//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

//export spqgo_send_bind_portal
func spqgo_send_bind_portal(h C.uintptr_t, portalName, stmtName *C.char, nParams C.int, paramValues **C.char, paramLengths, paramFormats *C.int, resultFormat C.int) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	return boolInt(c.SendBindPortal(optString(portalName), optString(stmtName), int(nParams), goParams(nParams, paramValues, paramLengths, paramFormats), int(resultFormat)))
}

//export spqgo_send_execute_portal
func spqgo_send_execute_portal(h C.uintptr_t, portalName *C.char, maxRows C.int) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	return boolInt(c.SendExecutePortal(optString(portalName), int(maxRows)))
}
