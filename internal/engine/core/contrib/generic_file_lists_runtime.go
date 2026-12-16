package contrib

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
)

// genericFileHost is the statement host of generic_file.
type genericFileHost[A Authority] interface {
	Host[A]
	// GenericFileAuthority is the routine principal's pg_read_server_files
	// membership and the data and log directories, after settings admission.
	GenericFileAuthority() (dataDirectory, logDirectory string, privileged bool, err error)
	// InquiryCatalog is the owner-validated catalog inquiry snapshot.
	InquiryCatalog() (catalog.Read, error)
}

// GenericFileList uses the executing expression principal, not the preparing
// session. Lock order is Engine -> Settings -> Session, matching setting reads.
func (rt Runtime[A, H]) GenericFileList(kind functions.GenericFileListKind, dirname string) error {
	if kind.Name() == "" {
		return fmt.Errorf("stuntgres: invalid generic file listing kind")
	}
	if kind != functions.GenericFileDir {
		return functions.GenericFileListUnsupported(kind)
	}
	if err := checkGenericFilePath(rt.Host, dirname); err != nil {
		return err
	}
	return functions.GenericFileListUnsupported(kind)
}

// checkGenericFilePath borrows current authority in Engine -> Settings -> Session order.
func checkGenericFilePath[A Authority](h genericFileHost[A], dirname string) error {
	dataDirectory, logDirectory, privileged, err := h.GenericFileAuthority()
	if err != nil {
		return err
	}
	if _, err := functions.CheckGenericFileListPath(dirname, dataDirectory, logDirectory, privileged); err != nil {
		return err
	}
	return nil
}
