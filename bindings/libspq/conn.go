//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

import (
	"runtime/cgo"

	"stuntgres/bindings/libspq/spq"
)

const _ = uint(spq.LibVersion - 180006) // version.c returns 180006
const _ = uint(180006 - spq.LibVersion)

// A duplicate map key is a compile error: this fails unless spq.Version is "0.1.0",
// the string version.c returns.
var _ = map[bool]struct{}{false: {}, spq.Version == "0.1.0": {}}

func lookup(h C.uintptr_t) *spq.Conn {
	return cgo.Handle(h).Value().(*spq.Conn)
}

func attach(conn *C.SPGconn, c *spq.Conn) {
	conn.handle = C.uintptr_t(cgo.NewHandle(c))
}

func goString(s *C.char) string {
	if s == nil {
		return ""
	}
	return C.GoString(s)
}

func optString(s *C.char) *string {
	if s == nil {
		return nil
	}
	value := C.GoString(s)
	return &value
}

func boolInt(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

//export spqgo_connect
func spqgo_connect(conn *C.SPGconn, conninfo *C.char) {
	defer recoverQuietly()
	c := spq.Connect(goString(conninfo))
	defer queueNotices(conn, c)
	attach(conn, c)
}

//export spqgo_finish
func spqgo_finish(h C.uintptr_t) {
	defer recoverQuietly()
	lookup(h).Close()
	cgo.Handle(h).Delete()
}

//export spqgo_conn_int
func spqgo_conn_int(h C.uintptr_t, which C.int) (rc C.int) {
	defer recoverAs(&rc, connIntFailure(which))
	c := lookup(h)
	switch which {
	case C.SPQ_INT_STATUS:
		return C.int(c.Status())
	case C.SPQ_INT_TRANSACTION_STATUS:
		return C.int(c.TransactionStatus())
	case C.SPQ_INT_PROTOCOL_VERSION:
		return C.int(c.ProtocolVersion())
	case C.SPQ_INT_SERVER_VERSION:
		return C.int(c.ServerVersion())
	case C.SPQ_INT_BACKEND_PID:
		return C.int(c.BackendPID())
	case C.SPQ_INT_SOCKET:
		return C.int(c.Socket())
	case C.SPQ_INT_CANCEL_FD:
		return C.int(c.CancelFD())
	default:
		return 0
	}
}

// connIntFailure is the value spqgo_conn_int returns for which after a panic.
func connIntFailure(which C.int) C.int {
	switch which {
	case C.SPQ_INT_STATUS:
		return C.SPQ_CONNECTION_BAD
	case C.SPQ_INT_TRANSACTION_STATUS:
		return C.SPQTRANS_UNKNOWN
	case C.SPQ_INT_SOCKET, C.SPQ_INT_CANCEL_FD:
		return -1
	default:
		return 0
	}
}

//export spqgo_conn_string
func spqgo_conn_string(h C.uintptr_t, which C.int) (s *C.char) {
	defer recoverAs(&s, nil)
	c := lookup(h)
	switch which {
	case C.SPQ_STR_ERROR:
		return C.CString(c.ErrorMessage())
	case C.SPQ_STR_DB:
		return C.CString(c.DB())
	case C.SPQ_STR_USER:
		return C.CString(c.User())
	case C.SPQ_STR_PASS:
		return C.CString(c.Password())
	case C.SPQ_STR_HOST:
		return C.CString(c.Host())
	case C.SPQ_STR_PORT:
		return C.CString(c.Port())
	case C.SPQ_STR_OPTIONS:
		return C.CString(c.Options())
	default:
		return nil
	}
}

//export spqgo_parameter_status
func spqgo_parameter_status(h C.uintptr_t, name *C.char) (s *C.char) {
	defer recoverAs(&s, nil)
	c := lookup(h)
	value, ok := c.ParameterStatus(goString(name))
	if !ok {
		return nil
	}
	return C.CString(value)
}
