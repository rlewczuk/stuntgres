package catalog

import (
	"stuntgres/internal/engine/ids"
)

// DependencyPurpose distinguishes written references from execution and
// constant-input captures that are not necessarily part of the written SQL.
type DependencyPurpose uint8

const (
	DefinitionDependency DependencyPurpose = iota
	AggregateSupportDependency
	OperandDependency
	// DerivedColumnDependency retains a relation attribute used only to
	// execute an omitted routine argument or materialize a whole-row value.
	DerivedColumnDependency
)

func (p DependencyPurpose) Valid() bool {
	return p == DefinitionDependency || p == AggregateSupportDependency || p == OperandDependency || p == DerivedColumnDependency
}

type ExpressionDependency struct {
	Ref      ids.ObjectRef
	Revision ids.DefinitionRevision
	Purpose  DependencyPurpose
}
