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

// goPairs copies the NULL-terminated keys and their parallel, nullable values.
func goPairs(keywords, values **C.char) (k, v []string) {
	if keywords == nil {
		return nil, nil
	}
	width := unsafe.Sizeof(*keywords)
	n := 0
	for *(**C.char)(unsafe.Add(unsafe.Pointer(keywords), uintptr(n)*width)) != nil {
		n++
	}
	k, v = make([]string, n), make([]string, n)
	keys := unsafe.Slice(keywords, n)
	var vals []*C.char
	if values != nil {
		vals = unsafe.Slice(values, n)
	}
	for i, key := range keys {
		k[i] = goString(key)
		if values != nil {
			v[i] = goString(vals[i])
		}
	}
	return k, v
}

//export spqgo_connect_start
func spqgo_connect_start(conn *C.SPGconn, conninfo *C.char) {
	defer func() { _ = recover() }()
	c := spq.ConnectStart(goString(conninfo))
	defer queueNotices(conn, c)
	attach(conn, c)
}

//export spqgo_connect_params
func spqgo_connect_params(conn *C.SPGconn, keywords, values **C.char, expand, start C.int) {
	defer func() { _ = recover() }()
	k, v := goPairs(keywords, values)
	var c *spq.Conn
	if start != 0 {
		c = spq.ConnectStartParams(k, v, expand != 0)
	} else {
		c = spq.ConnectParams(k, v, expand != 0)
	}
	defer queueNotices(conn, c)
	attach(conn, c)
}

//export spqgo_connect_poll
func spqgo_connect_poll(h C.uintptr_t) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = C.int(C.SPGRES_POLLING_FAILED)
		}
	}()
	return C.int(lookup(h).ConnectPoll())
}

//export spqgo_reset
func spqgo_reset(h C.uintptr_t, conn *C.SPGconn) {
	defer func() { _ = recover() }()
	c := lookup(h)
	defer queueNotices(conn, c)
	c.Reset()
}

//export spqgo_ping
func spqgo_ping(conninfo *C.char) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = C.int(C.SPQPING_NO_ATTEMPT)
		}
	}()
	return C.int(spq.Ping(goString(conninfo)))
}

//export spqgo_ping_params
func spqgo_ping_params(keywords, values **C.char, expand C.int) (rc C.int) {
	defer func() {
		if recover() != nil {
			rc = C.int(C.SPQPING_NO_ATTEMPT)
		}
	}()
	k, v := goPairs(keywords, values)
	return C.int(spq.PingParams(k, v, expand != 0))
}
