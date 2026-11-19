//go:build libspq && cgo && linux

package main

/*
#include "spq_int.h"
*/
import "C"

import "unsafe"

//export spqgo_dump
func spqgo_dump(h C.uintptr_t, buffer **C.char, length *C.size_t) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	data, ok := lookup(h).Dump()
	if !ok {
		return 0
	}
	p := (*C.char)(escapeAlloc(data))
	*buffer = p
	if length != nil {
		*length = C.size_t(len(data))
	}
	return 1
}

//export spqgo_restore
func spqgo_restore(h C.uintptr_t, buffer *C.char, length C.size_t) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	var data []byte
	if buffer != nil && length != 0 {
		data = C.GoBytes(unsafe.Pointer(buffer), C.int(length))
	}
	return boolInt(lookup(h).Restore(data))
}
