package contrib

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// pageinspectHost is the statement host of pageinspect.
type pageinspectHost[A Authority] interface {
	Host[A]
	// CapturePageinspectPresentationLocked prepares symbolic output for typed
	// GiST inspection, whose TEXT result doesn't express the nested types.
	CapturePageinspectPresentationLocked(auth A) (index.Presentation, error)
}

func captureGistPageinspect[A Authority](h pageinspectHost[A], n plan.InstalledPageinspectExpr, ref ids.ObjectRef, target *catalog.Relation) (exec.PageinspectDescriptor, error) {
	h.LockOwnerEngine()
	read, presentation, err := readmitGistPageinspectLocked(h, n, ref, target)
	h.UnlockOwnerEngine()
	if err != nil {
		return exec.PageinspectDescriptor{}, err
	}

	// ColumnListsSQL validates the index against this read, including the
	// current access method, opclass identities and stored expressions.
	keys, includes, err := index.ColumnListsSQL(h.Context(), read, target, presentation)
	if err != nil {
		return exec.PageinspectDescriptor{}, err
	}
	definition := target.SQLIndex
	parent := read.MustRelation(definition.Parent)
	keyCount := len(definition.Keys)
	columns := make([]sqltype.GistStoredColumn, keyCount+len(definition.Include))
	for i, key := range definition.Keys {
		usage, err := index.KeyUsage(parent, key)
		if err != nil {
			return exec.PageinspectDescriptor{}, err
		}
		columns[i], err = sqltype.BindGistStoredColumn(usage, key.Class, read.LookupType)
		if err != nil {
			return exec.PageinspectDescriptor{}, err
		}
	}
	for i, attribute := range definition.Include {
		slot := parent.IndexForAttribute(attribute)
		if slot < 0 {
			return exec.PageinspectDescriptor{}, ids.ErrCatalogReplaced
		}
		columns[keyCount+i], err = sqltype.GistIncludeColumn(parent.Columns[slot].Usage)
		if err != nil {
			return exec.PageinspectDescriptor{}, err
		}
	}
	descriptor, err := sqltype.OwnedGistStoredDescriptor(columns, keyCount, keys, includes)
	if err != nil {
		return exec.PageinspectDescriptor{}, err
	}
	return exec.PageinspectDescriptor{Gist: descriptor, Catalog: read}, nil
}

func readmitGistPageinspectLocked[A Authority](h pageinspectHost[A], n plan.InstalledPageinspectExpr, ref ids.ObjectRef, target *catalog.Relation) (catalog.Read, index.Presentation, error) {
	auth, err := readmitPageinspectLocked(h, n, ref, target)
	if err != nil {
		return catalog.Read{}, index.Presentation{}, err
	}
	if target.RelationKind != catalog.IndexRelation || target.SQLIndex == nil {
		return catalog.Read{}, index.Presentation{}, sqlstate.New("42809", fmt.Sprintf("\"%s\" is not an index", target.Name()))
	}
	if target.SQLIndex.MethodIdentity() != catalog.GistMethod.OID() {
		return catalog.Read{}, index.Presentation{}, sqlstate.New("42809", fmt.Sprintf("\"%s\" is not a GiST index", target.Name()))
	}
	presentation, err := h.CapturePageinspectPresentationLocked(auth)
	return auth.Access().Catalog, presentation, err
}
