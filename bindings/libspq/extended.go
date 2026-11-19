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

func goParams(n C.int, values **C.char, lengths, formats *C.int) []spq.Param {
	if n <= 0 || n > spq.MaxParams {
		return nil // spq reports the range error from nParams itself
	}
	params := make([]spq.Param, int(n))
	var vs []*C.char
	var ls, fs []C.int
	if values != nil {
		vs = unsafe.Slice(values, int(n))
	}
	if lengths != nil {
		ls = unsafe.Slice(lengths, int(n))
	}
	if formats != nil {
		fs = unsafe.Slice(formats, int(n))
	}
	for i := range params {
		p := &params[i]
		p.Binary = fs != nil && fs[i] != 0
		switch {
		case vs == nil || vs[i] == nil:
			p.Null = true
		case !p.Binary:
			p.Value = C.GoBytes(unsafe.Pointer(vs[i]), C.int(C.strlen(vs[i])))
		case ls == nil:
			p.LengthMissing = true
		case ls[i] > 0:
			p.Value = C.GoBytes(unsafe.Pointer(vs[i]), ls[i])
		default:
			p.Value = []byte{}
		}
	}
	return params
}

func goOids(n C.int, types *C.SPQOid) []uint32 {
	if types == nil || n <= 0 || n > spq.MaxParams {
		return nil
	}
	oids := make([]uint32, int(n))
	for i, oid := range unsafe.Slice(types, int(n)) {
		oids[i] = uint32(oid)
	}
	return oids
}

//export spqgo_send_query_params
func spqgo_send_query_params(h C.uintptr_t, command *C.char, nParams C.int, paramTypes *C.SPQOid, paramValues **C.char, paramLengths, paramFormats *C.int, resultFormat C.int) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	return boolInt(c.SendQueryParams(optString(command), int(nParams), goOids(nParams, paramTypes), goParams(nParams, paramValues, paramLengths, paramFormats), int(resultFormat)))
}

//export spqgo_send_prepare
func spqgo_send_prepare(h C.uintptr_t, stmtName, query *C.char, nParams C.int, paramTypes *C.SPQOid) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	return boolInt(c.SendPrepare(optString(stmtName), optString(query), int(nParams), goOids(nParams, paramTypes)))
}

//export spqgo_send_query_prepared
func spqgo_send_query_prepared(h C.uintptr_t, stmtName *C.char, nParams C.int, paramValues **C.char, paramLengths, paramFormats *C.int, resultFormat C.int) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	return boolInt(c.SendQueryPrepared(optString(stmtName), int(nParams), goParams(nParams, paramValues, paramLengths, paramFormats), int(resultFormat)))
}

//export spqgo_send_describe
func spqgo_send_describe(h C.uintptr_t, kind C.int, name *C.char) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	if kind == 'S' {
		return boolInt(c.SendDescribePrepared(goString(name)))
	}
	return boolInt(c.SendDescribePortal(goString(name)))
}

//export spqgo_send_close
func spqgo_send_close(h C.uintptr_t, kind C.int, name *C.char) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = 0
		}
	}()
	c := lookup(h)
	if kind == 'S' {
		return boolInt(c.SendClosePrepared(goString(name)))
	}
	return boolInt(c.SendClosePortal(goString(name)))
}
