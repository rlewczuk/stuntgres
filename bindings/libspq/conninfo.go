//go:build libspq && cgo && linux

package main

/*
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"
*/
import "C"

import "stuntgres/bindings/libspq/spq"

func cOptionString(s *string) *C.char {
	if s == nil {
		return nil
	}
	return C.CString(*s)
}

func cOptions(options []spq.Option) *C.SPQconninfoOption {
	out := C.spq_conninfo_new(C.int(len(options)))
	if out == nil {
		return nil
	}
	for i := range options {
		o := &options[i]
		// Each field owns its allocation, even when Go pointer cells alias.
		C.spq_conninfo_set(out, C.int(i), C.CString(o.Keyword),
			cOptionString(o.EnvVar), cOptionString(o.Compiled), cOptionString(o.Val),
			C.CString(o.Label), C.CString(o.DispChar), C.int(o.DispSize))
	}
	return out
}

//export spqgo_conninfo_parse
func spqgo_conninfo_parse(conninfo *C.char, errmsg **C.char) (o *C.SPQconninfoOption) {
	defer func() {
		if recover() != nil {
			o = nil
		}
	}()
	options, err := spq.ParseConninfo(goString(conninfo))
	if err != nil {
		if errmsg != nil {
			*errmsg = C.CString(err.Error() + "\n")
		}
		return nil
	}
	return cOptions(options)
}

//export spqgo_conndefaults
func spqgo_conndefaults() (o *C.SPQconninfoOption) {
	defer func() {
		if recover() != nil {
			o = nil
		}
	}()
	return cOptions(spq.DefaultOptions())
}

//export spqgo_conninfo
func spqgo_conninfo(h C.uintptr_t) (o *C.SPQconninfoOption) {
	defer func() {
		if recover() != nil {
			o = nil
		}
	}()
	return cOptions(lookup(h).Conninfo())
}
