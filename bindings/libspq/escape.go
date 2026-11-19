//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include "spq_int.h"
*/
import "C"

import (
	"unsafe"

	"stuntgres/bindings/libspq/spq"
)

// escapeInput borrows C storage only for the synchronous owner call. The C
// wrappers bound n before entry; owners neither mutate nor retain this view.
func escapeInput(src unsafe.Pointer, n C.size_t) []byte {
	return unsafe.Slice((*byte)(src), int(n))
}

// escapeAlloc returns independent malloc storage, including an initialized NUL
// beyond the payload even when the payload is empty or contains zero bytes.
func escapeAlloc(data []byte) unsafe.Pointer {
	p := C.malloc(C.size_t(len(data) + 1))
	out := unsafe.Slice((*byte)(p), len(data)+1)
	copy(out, data)
	out[len(data)] = 0
	return p
}

//export spqgo_escape_string_conn
func spqgo_escape_string_conn(h C.uintptr_t, to *C.char, from *C.char, n C.size_t, errorOut *C.int) (rc C.size_t) {
	defer func() {
		if recover() != nil {
			rc = 0
			*to = 0
			if errorOut != nil {
				*errorOut = 1
			}
		}
	}()
	data, ok := lookup(h).EscapeStringConn(escapeInput(unsafe.Pointer(from), n))
	out := unsafe.Slice((*byte)(unsafe.Pointer(to)), len(data)+1)
	copy(out, data)
	out[len(data)] = 0
	if errorOut != nil {
		*errorOut = boolInt(!ok)
	}
	return C.size_t(len(data))
}

//export spqgo_escape_string
func spqgo_escape_string(to *C.char, from *C.char, n C.size_t) (rc C.size_t) {
	defer func() {
		if recover() != nil {
			rc = 0
			*to = 0
		}
	}()
	data := spq.EscapeStringStatic(escapeInput(unsafe.Pointer(from), n))
	out := unsafe.Slice((*byte)(unsafe.Pointer(to)), len(data)+1)
	copy(out, data)
	out[len(data)] = 0
	return C.size_t(len(data))
}

//export spqgo_escape_literal
func spqgo_escape_literal(h C.uintptr_t, from *C.char, n C.size_t, identifier C.int) (rc *C.char) {
	defer func() {
		if recover() != nil {
			rc = nil
		}
	}()
	c := lookup(h)
	input := escapeInput(unsafe.Pointer(from), n)
	var data []byte
	var ok bool
	if identifier != 0 {
		data, ok = c.EscapeIdentifier(input)
	} else {
		data, ok = c.EscapeLiteral(input)
	}
	if !ok {
		return nil
	}
	return (*C.char)(escapeAlloc(data))
}

//export spqgo_escape_bytea
func spqgo_escape_bytea(h C.uintptr_t, from *C.uchar, n C.size_t, toLength *C.size_t) (rc *C.uchar) {
	defer func() {
		if recover() != nil {
			rc = nil
		}
	}()
	input := escapeInput(unsafe.Pointer(from), n)
	var data []byte
	if h == 0 {
		data = spq.EscapeByteaStatic(input)
	} else {
		data = lookup(h).EscapeByteaConn(input)
	}
	result := (*C.uchar)(escapeAlloc(data))
	if toLength != nil {
		*toLength = C.size_t(len(data) + 1)
	}
	return result
}

//export spqgo_unescape_bytea
func spqgo_unescape_bytea(from *C.uchar, n C.size_t, retbuflen *C.size_t) (rc *C.uchar) {
	defer func() {
		if recover() != nil {
			rc = nil
		}
	}()
	data := spq.UnescapeBytea(escapeInput(unsafe.Pointer(from), n))
	result := (*C.uchar)(escapeAlloc(data))
	if retbuflen != nil {
		*retbuflen = C.size_t(len(data))
	}
	return result
}
