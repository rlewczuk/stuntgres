package expr

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// RoutineReference is opaque selected-declaration metadata. The OID is only an
// identity/debug token; catalog lifetime and permission authority belong to the
// engine's existing captured-reference manifests and fresh admission view.
type RoutineReference interface {
	RoutineOID() uint32
}

// RoutineRecipeReference borrows the defining stored recipe of a grafted node.
// Its identity token is not execution or catalog permission authority.
type RoutineRecipeReference interface {
	RoutineRecipeOID() uint32
}

// RoutineProvider names the builtin bind families that may select a builtin
// routine declaration. A declaration lists its providers as a bit set; a
// family names its own provider when it asks for routine identity. The
// association describes an implemented declaration, not an execution
// capability. The functions package defines the family constants; the type is
// here so that catalog routine declarations and functions share it.
type RoutineProvider uint64

// Info is the metadata every bound expression carries. Nodes embed it to
// implement the metadata half of Expr. Callers supply generation-owned usages
// and provenance.
type FoldSourceOccurrence struct {
	Frame           uint32
	Position, Input parser.Position
}

type Info struct {
	Usage    sqltype.Usage
	Pos      parser.Position
	Property Properties
	// Occurrence identifies an analysis expansion within its immutable source.
	// It is assigned by the binder, never by execution traversal.
	Occurrence  uint32
	Source      FoldSourceOccurrence
	UnknownNull bool
	// Only genuine scalar REGCLASS constants carry captured relation authority.
	RegclassRef                   ids.ObjectRef
	CollationConflict             bool
	CollationExplicit             parser.Position
	CollationLeft, CollationRight sqltype.CollationRef
	CollationConflictPos          parser.Position
	RoutineReference              RoutineReference
	RoutineRecipeReference        RoutineRecipeReference // Borrowed immutable defining recipe of a grafted stored node.
	// ReleaseTree is producer-captured PostgreSQL analysis metadata. It is
	// independent of native presentation and executable provider authority.
	ReleaseTree *sqltype.NodeTreePayload
}

func (i Info) ResultUsage() sqltype.Usage                         { return i.Usage }
func (i Info) SourcePosition() parser.Position                    { return i.Pos }
func (i Info) Properties() Properties                             { return i.Property }
func (i Info) CollationIndeterminate() bool                       { return i.CollationConflict }
func (i Info) ExplicitCollation() parser.Position                 { return i.CollationExplicit }
func (i Info) CallRoutineReference() RoutineReference             { return i.RoutineReference }
func (i Info) CallRoutineRecipeReference() RoutineRecipeReference { return i.RoutineRecipeReference }

// EnterRoutine is called only at an owning kernel's actual postargument body
// boundary. Internal suboperations without a selected declaration are not calls.
func (i Info) EnterRoutine(c Context, inputs []sqltype.Value) (sqltype.RoutineBodyToken, error) {
	if i.RoutineReference == nil {
		return sqltype.RoutineBodyToken{}, nil
	}
	return c.FunctionEnterRoutine(i.RoutineReference, i.RoutineRecipeReference, i.RoutineBodyInputs(inputs))
}

// RoutineBodyInputs copies entry value facts without retaining the argument
// buffer. Source-specific fused owners may add their retained demand facts.
func (i Info) RoutineBodyInputs(inputs []sqltype.Value) RoutineBodyInputs {
	facts := RoutineBodyInputs{Count: len(inputs), Occurrence: i.Occurrence, Source: i.Source}
	if len(inputs) != 0 {
		facts.First = inputs[0].Type()
	}
	if len(inputs) > 1 {
		facts.Second = inputs[1].Type()
	}
	for at := range inputs {
		facts.HasNull = facts.HasNull || inputs[at].IsNull()
	}
	return facts
}
func (i Info) PostgresNodeTree() *sqltype.NodeTreePayload { return i.ReleaseTree }
func (i Info) FoldOccurrence() uint32                     { return i.Occurrence }
func (i Info) FoldSource() FoldSourceOccurrence           { return i.Source }
func (i Info) ImplicitCollationConflict() (sqltype.CollationRef, sqltype.CollationRef, parser.Position) {
	return i.CollationLeft, i.CollationRight, i.CollationConflictPos
}

// InfoOf copies the metadata of node, so a wrapper keeps its diagnostic
// provenance. Routine references are copied when node exposes them.
// UnknownNull and RegclassRef are not part of Expr and stay zero.
func InfoOf(node Expr) Info {
	left, right, position := node.ImplicitCollationConflict()
	info := Info{
		Usage:                node.ResultUsage(),
		Pos:                  node.SourcePosition(),
		Property:             node.Properties(),
		CollationConflict:    node.CollationIndeterminate(),
		CollationExplicit:    node.ExplicitCollation(),
		CollationLeft:        left,
		CollationRight:       right,
		CollationConflictPos: position,
	}
	if source, ok := node.(interface {
		PostgresNodeTree() *sqltype.NodeTreePayload
	}); ok {
		info.ReleaseTree = source.PostgresNodeTree()
	}
	if source, ok := node.(interface{ FoldOccurrence() uint32 }); ok {
		info.Occurrence = source.FoldOccurrence()
	}
	if source, ok := node.(interface{ FoldSource() FoldSourceOccurrence }); ok {
		info.Source = source.FoldSource()
	}
	if call, ok := node.(interface {
		CallRoutineReference() RoutineReference
	}); ok {
		info.RoutineReference = call.CallRoutineReference()
	}
	if call, ok := node.(interface {
		CallRoutineRecipeReference() RoutineRecipeReference
	}); ok {
		info.RoutineRecipeReference = call.CallRoutineRecipeReference()
	}
	return info
}
