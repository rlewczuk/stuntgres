//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

import "stuntgres/bindings/libspq/spq"

//export spqgo_client_encoding
func spqgo_client_encoding(h C.uintptr_t) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = -1
		}
	}()
	return C.int(lookup(h).ClientEncoding())
}

//export spqgo_client_encoding_statement
func spqgo_client_encoding_statement(encoding *C.char) (s *C.char) {
	defer func() {
		if recover() != nil {
			s = nil
		}
	}()
	stmt, ok := spq.ClientEncodingStatement(goString(encoding))
	if !ok {
		return nil
	}
	return C.CString(stmt)
}

//export spqgo_encoding_to_char
func spqgo_encoding_to_char(id C.int) (s *C.char) {
	defer func() {
		if recover() != nil {
			s = nil
		}
	}()
	return C.CString(spq.EncodingToChar(int(id)))
}

//export spqgo_char_to_encoding
func spqgo_char_to_encoding(name *C.char) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = -1
		}
	}()
	return C.int(spq.CharToEncoding(goString(name)))
}
