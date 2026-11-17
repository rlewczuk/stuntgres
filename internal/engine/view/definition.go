package view

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
)

// FreezeDefinitionInput carries the arguments of FreezeDefinition.
type FreezeDefinitionInput struct {
	Allocator   ddl.Allocator
	CatalogView catalog.Read
	Owner       ids.SessionToken
	Syntax      *parser.Select
	Binding     analyze.Binding
	Barrier     bool
	Invoker     bool
	Rule        ids.OID
	Kind        catalog.RelationKind
	Temporary   bool
}

// FreezeDefinition freezes a view query read through catalogView, with
// owner's temporary objects. Both ordinary and materialized views freeze the
// same bound identities and renderer metadata; only ordinary views execute
// this definition when read. A zero rule allocates a new identity for a newly
// created relation.
func FreezeDefinition(in FreezeDefinitionInput) (*stored.View, error) {
	rule := in.Rule
	temporaryMessage := "temporary views are unsupported"
	if in.Kind == catalog.MaterializedViewRelation {
		temporaryMessage = "materialized views must not use temporary tables or views"
	}
	temporaryConsumer := in.Kind == catalog.ViewRelation && in.Temporary
	if rule == 0 {
		var err error
		rule, err = in.Allocator.AllocateOID()
		if err != nil {
			return nil, err
		}
	}
	return stored.FreezeQueryPresentation(in.CatalogView, in.Owner, in.Syntax, in.Binding, in.Barrier, in.Invoker, rule, temporaryMessage, temporaryConsumer)
}
