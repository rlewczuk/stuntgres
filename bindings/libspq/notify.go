//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

import "unsafe"

//export spqgo_notifies
func spqgo_notifies(h C.uintptr_t, conn *C.SPGconn) (n *C.SPGnotify) {
	defer func() {
		if recover() != nil {
			n = nil
		}
	}()
	c := lookup(h)
	defer queueNotices(conn, c)
	notification := c.Notifies()
	if notification == nil {
		return nil
	}
	channel := C.CString(notification.Channel)
	payload := C.CString(notification.Payload)
	n = C.spq_notify_new(channel, C.int(notification.BackendPID), payload)
	C.free(unsafe.Pointer(channel))
	C.free(unsafe.Pointer(payload))
	return n
}
