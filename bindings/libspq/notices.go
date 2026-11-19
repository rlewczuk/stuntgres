//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

import "stuntgres/bindings/libspq/spq"

func queueNotices(conn *C.SPGconn, c *spq.Conn) {
	for _, n := range c.TakeNotices() {
		res := newCResult(&conn.hooks, n)
		if res != nil {
			C.spq_conn_queue_notice(conn, res)
		}
	}
}
