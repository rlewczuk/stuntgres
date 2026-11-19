//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

import (
	"unsafe"

	"stuntgres/bindings/libspq/spq"
)

//export spqgo_format_error
func spqgo_format_error(res *C.SPGresult, verbosity, showContext C.int) (s *C.char) {
	defer func() {
		if recover() != nil {
			s = nil
		}
	}()
	stored := unsafe.Slice(res.errFields, int(res.nerrFields))
	fields := make([]spq.ErrorField, len(stored))
	for i, f := range stored {
		fields[i] = spq.ErrorField{Code: byte(f.code), Value: C.GoString(f.value)}
	}
	query := goString(res.errQuery)
	return C.CString(spq.FormatError(fields, query, int(res.client_encoding),
		res.status == C.SPGRES_FATAL_ERROR, spq.Verbosity(verbosity),
		spq.ContextVisibility(showContext)))
}

//export spqgo_set_error_verbosity
func spqgo_set_error_verbosity(h C.uintptr_t, v C.int) (old C.int) {
	defer func() {
		if recover() != nil {
			old = C.SPQERRORS_DEFAULT
		}
	}()
	return C.int(lookup(h).SetErrorVerbosity(spq.Verbosity(v)))
}

//export spqgo_set_error_context_visibility
func spqgo_set_error_context_visibility(h C.uintptr_t, v C.int) (old C.int) {
	defer func() {
		if recover() != nil {
			old = C.SPQSHOW_CONTEXT_ERRORS
		}
	}()
	return C.int(lookup(h).SetErrorContextVisibility(spq.ContextVisibility(v)))
}
