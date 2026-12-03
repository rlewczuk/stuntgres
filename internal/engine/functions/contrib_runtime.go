package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// ContribRuntime is what the contrib and generic file function nodes of this
// package call on the statement: pg_ls_dir and the other directory lists,
// pg_read_file, pg_ls_tmpdir, pgrowlocks, connectby, crosstab and
// verify_heapam.
type ContribRuntime interface {
	// The generic file calls borrow statement-local role and settings
	// authority; they never inspect the host filesystem.
	GenericFileList(GenericFileListKind, string) error
	GenericFileRead(GenericFileReadKind, string, int64, bool) error
	GenericFileTmpdir(uint32) error
	Pgrowlocks(string, *sqltype.Descriptor) ([]sqltype.Value, error)
	Connectby(ConnectbyRequest) ([]sqltype.Value, error)
	TablefuncCrosstab(string, string, bool, *sqltype.Descriptor) ([]sqltype.Value, error)
	VerifyHeapam([6]sqltype.Value, *sqltype.Descriptor) ([]sqltype.Value, error)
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
