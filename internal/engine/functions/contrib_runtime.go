package functions

import "stuntgres/internal/engine/expr"

// ContribRuntime is what the contrib and generic file function nodes of this
// package call on the statement: pg_ls_dir and the other directory lists,
// pg_read_file, pg_ls_tmpdir, pgrowlocks, connectby, crosstab and
// verify_heapam.
type ContribRuntime interface {
	GenericFileListRuntime
	GenericFileReadRuntime
	GenericFileTmpdirRuntime
	PgrowlocksRuntime
	ConnectbyRuntime
	TablefuncCrosstabRuntime
	VerifyHeapamRuntime
}

// ContribHost is a function host that hands out its ContribRuntime without
// allocating.
type ContribHost interface{ Contrib() ContribRuntime }

// contribRuntime is the ContribRuntime of c's function host; false when c has
// no live statement.
func contribRuntime(c expr.Context) (ContribRuntime, bool) {
	host, ok := c.FunctionHost().(ContribHost)
	if !ok {
		return nil, false
	}
	return host.Contrib(), true
}
