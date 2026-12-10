//go:build libspq && cgo && linux

package main

/*
#include "spq_int.h"
*/
import "C"

import (
	"unsafe"

	"stuntgres/bindings/libspq/spq"
)

func newCResult(hooks *C.struct_spq_hooks, r *spq.Result) *C.SPGresult {
	res := C.spq_result_new(hooks, C.int(r.Status()), C.int(r.ClientEncoding()))
	if res == nil {
		return nil
	}
	ok := true
	if fields := r.Fields(); len(fields) > 0 {
		ok = C.spq_result_set_fields(res, C.int(len(fields))) != 0
		for i := 0; ok && i < len(fields); i++ {
			f := fields[i]
			ok = C.spq_result_set_field(res, C.int(i), C.CString(f.Name), C.SPQOid(f.TableOID),
				C.int(f.ColumnID), C.int(f.Format), C.SPQOid(f.TypeOID), C.int(f.TypeSize),
				C.int(f.TypeMod)) != 0
		}
	}
	if types := r.ParamTypes(); ok && len(types) > 0 {
		ok = C.spq_result_set_params(res, C.int(len(types)), (*C.SPQOid)(unsafe.Pointer(&types[0]))) != 0
	}
	if ok {
		count, countOK := r.CmdTuples()
		cmdStatus := r.CmdStatus()
		ok = C.spq_result_set_command(res, (*C.char)(unsafe.Pointer(unsafe.StringData(cmdStatus))),
			C.size_t(len(cmdStatus)), C.CString(count), boolInt(countOK),
			C.SPQOid(r.OidValue()), boolInt(r.Binary()), boolInt(r.Suspended())) != 0
	}
	if ok && (r.Status() == spq.FatalError || r.Status() == spq.NonfatalError) {
		var query *C.char
		if q := r.ErrorQuery(); q != "" {
			query = C.CString(q)
		}
		ok = C.spq_result_set_error(res, C.CString(r.ErrorMessage()), query) != 0
		if errFields := r.ErrorFields(); ok && len(errFields) > 0 {
			ok = C.spq_result_set_error_fields(res, C.int(len(errFields))) != 0
			for i := 0; ok && i < len(errFields); i++ {
				f := errFields[i]
				ok = C.spq_result_set_error_field(res, C.int(i), C.char(f.Code),
					C.CString(f.Value)) != 0
			}
		}
	}
	if ok {
		data := r.RowData()
		var p *C.char
		if len(data) > 0 {
			p = (*C.char)(unsafe.Pointer(&data[0]))
		}
		ok = C.spq_result_load_rows(res, p, C.size_t(len(data)), C.int(r.NTuples())) != 0
	}
	if !ok {
		C.SPQclear(res)
		return nil
	}
	return res
}
