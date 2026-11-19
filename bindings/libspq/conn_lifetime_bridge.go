//go:build libspq && cgo && linux && libspqtest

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

type lifetimeConn struct{ c *C.SPGconn }

func lifetimeConnect(conninfo string) *lifetimeConn {
	text := C.CString(conninfo)
	defer C.free(unsafe.Pointer(text))
	return &lifetimeConn{c: C.SPQconnectdb(text)}
}

func (c *lifetimeConn) goConn() *spq.Conn    { return lookup(c.c.handle) }
func (c *lifetimeConn) status() int          { return int(C.SPQstatus(c.c)) }
func (c *lifetimeConn) socket() int          { return int(C.SPQsocket(c.c)) }
func (c *lifetimeConn) errorMessage() string { return C.GoString(C.SPQerrorMessage(c.c)) }

func (c *lifetimeConn) cancelFD() int {
	if C.spq_conn_usable(c.c) == 0 {
		return -1
	}
	return int(spqgo_conn_int(c.c.handle, C.SPQ_INT_CANCEL_FD))
}

func (c *lifetimeConn) finish() {
	C.SPQfinish(c.c)
	c.c = nil
}
