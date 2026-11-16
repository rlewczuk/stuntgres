package table

import (
	"context"
	"iter"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
)

// DropPass is the part of a drop pass that the table decisions
// (DropDependencyReader) and the view decisions (view.DropReader) both use:
// the catalog the pass started from, the descriptors it reads, and the
// replacements and removals it stages. *core.DropProvider implements it.
// Callers hold nothing; none of these methods takes Engine.Mu or waits.
type DropPass interface {
	// EvolutionReader reads the staged replacement and removal of a
	// descriptor.
	index.EvolutionReader

	// Context is the context the pass runs under.
	Context() context.Context
	BaseRead() catalog.Read
	// InputRelations enumerates the relations entering the pass; it may omit
	// the other descriptors.
	InputRelations() iter.Seq2[ids.ObjectAddress, catalog.Descriptor]
	// Descriptor reads address through the pass, recording it as observed.
	Descriptor(ids.ObjectAddress) catalog.Descriptor
	// Replace stages d in place of the descriptor at its address.
	Replace(catalog.Descriptor) error
	// Revision is the next definition revision of a descriptor the pass
	// replaces.
	Revision(ids.DefinitionRevision) (ids.DefinitionRevision, error)
}
